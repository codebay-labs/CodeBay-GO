package feishu

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
)

const (
	paragraphMaxRunes = 1500
	paragraphMaxBytes = 4500
	cardMaxRunes      = 6000
	cardMaxBytes      = 18000
	maxMessageCards   = 6
)

var sensitive = regexp.MustCompile(`(?i)(bearer\s+|(?:password|passwd|secret|token|api[_-]?key|authorization|cookie)["']?\s*[:=]\s*["']?|sk-|ghp_)[^\s"',}]+`)

func redact(v string) string {
	if strings.Contains(v, "PRIVATE KEY-----") {
		return "已隐藏敏感信息"
	}
	return sensitive.ReplaceAllString(v, "••••")
}
func truncateRunes(v string, limit int) string {
	runes := []rune(v)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return v
}
func clean(v string) string { return truncateRunes(redact(v), 1500) }

// Account for Go's encoding/json escaping so cards stay under Feishu's 30 KB limit.
func jsonRuneLen(r rune) int {
	switch r {
	case '"', '\\', '\n', '\r', '\t':
		return 2
	case '<', '>', '&', '\u2028', '\u2029':
		return 6
	}
	if r < 0x20 {
		return 6
	}
	if n := utf8.RuneLen(r); n > 0 {
		return n
	}
	return 3
}
func measureJSON(text string) (int, int) {
	rCount, bCount := 0, 0
	for _, r := range text {
		rCount++
		bCount += jsonRuneLen(r)
	}
	return rCount, bCount
}
func findSplitPoint(runes []rune, start, end int) (int, int) {
	length := end - start
	paraMin := start + length/2
	for i := end - 1; i > start && i-1 >= paraMin; i-- {
		if runes[i] == '\n' && runes[i-1] == '\n' && i-1 > start {
			next := i + 1
			for next < end && runes[next] == '\n' {
				next++
			}
			return i - 1, next
		}
	}
	lineMin := start + (length*40)/100
	for i := end - 1; i > start && i >= lineMin; i-- {
		if runes[i] == '\n' {
			return i, i + 1
		}
	}
	spaceMin := start + (length*60)/100
	for i := end - 1; i > start && i >= spaceMin; i-- {
		if runes[i] == ' ' || runes[i] == '\t' {
			return i, i + 1
		}
	}
	return end, end
}
func splitChunks(text string, maxRunes, maxJSONBytes int) []string {
	if text == "" {
		return nil
	}
	runes := []rune(text)
	var out []string
	for start := 0; start < len(runes); {
		rCount, bCount := 0, 0
		end := start
		for end < len(runes) {
			rl := jsonRuneLen(runes[end])
			if end > start && (rCount+1 > maxRunes || bCount+rl > maxJSONBytes) {
				break
			}
			rCount++
			bCount += rl
			end++
		}
		if end == len(runes) {
			out = append(out, string(runes[start:end]))
			break
		}
		split, next := findSplitPoint(runes, start, end)
		out = append(out, string(runes[start:split]))
		start = next
	}
	return out
}
func fitText(text string, maxRunes, maxJSONBytes int, suffix string) (string, bool) {
	rTotal, bTotal := measureJSON(text)
	if rTotal <= maxRunes && bTotal <= maxJSONBytes {
		return text, false
	}
	sr, sb := measureJSON(suffix)
	limR := max(0, maxRunes-sr)
	limB := max(0, maxJSONBytes-sb)
	runes := []rune(text)
	rCount, bCount, end := 0, 0, 0
	for end < len(runes) {
		rl := jsonRuneLen(runes[end])
		if rCount+1 > limR || bCount+rl > limB {
			break
		}
		rCount++
		bCount += rl
		end++
	}
	if end == 0 {
		return suffix, true
	}
	lineMin := (end * 60) / 100
	for i := end - 1; i > 0 && i >= lineMin; i-- {
		if runes[i] == '\n' {
			end = i
			break
		}
	}
	return strings.TrimRight(string(runes[:end]), "\r\n") + suffix, true
}
func plain(text string) obj     { return obj{"tag": "plain_text", "content": clean(text)} }
func paragraph(text string) obj { return obj{"tag": "div", "text": plain(text)} }
func rawParagraph(text string) obj {
	return obj{"tag": "div", "text": obj{"tag": "plain_text", "content": text}}
}
func paragraphs(redacted string) []obj {
	chunks := splitChunks(redacted, paragraphMaxRunes, paragraphMaxBytes)
	elems := make([]obj, 0, len(chunks))
	for _, chunk := range chunks {
		elems = append(elems, rawParagraph(chunk))
	}
	return elems
}
func button(key, op, label, style string) obj {
	return obj{"tag": "button", "text": plain(label), "type": style, "behaviors": []obj{{"type": "callback", "value": obj{"key": key, "op": op}}}}
}
func buildCard(title, color string, elements []obj) obj {
	return obj{"schema": "2.0", "config": obj{"update_multi": true}, "header": obj{"template": color, "title": plain(title)}, "body": obj{"elements": elements}}
}
func card(title, color, body string, extra ...obj) obj {
	return buildCard(title, color, append([]obj{paragraph(body)}, extra...))
}
func messageCards(title, color, body string) []obj {
	redacted := redact(body)
	if strings.TrimSpace(redacted) == "" {
		return nil
	}
	pages := splitChunks(redacted, cardMaxRunes, cardMaxBytes)
	if len(pages) > maxMessageCards {
		pages = pages[:maxMessageCards]
		last, _ := fitText(pages[len(pages)-1], cardMaxRunes, cardMaxBytes, "\n…（内容过长，剩余部分请在 CodeBay 查看）")
		pages[len(pages)-1] = last
	}
	cards := make([]obj, 0, len(pages))
	for i, page := range pages {
		pageTitle := title
		if len(pages) > 1 {
			pageTitle = fmt.Sprintf("%s (%d/%d)", title, i+1, len(pages))
		}
		cards = append(cards, buildCard(pageTitle, color, paragraphs(page)))
	}
	return cards
}
func rootCard(title, color, status, preview string, extra ...obj) obj {
	elements := []obj{paragraph(status)}
	if strings.TrimSpace(preview) != "" {
		body, _ := fitText(redact(preview), cardMaxRunes, cardMaxBytes, "\n…（完整内容见话题回复）")
		elements = append(elements, paragraphs(body)...)
	}
	elements = append(elements, extra...)
	return buildCard(title, color, elements)
}

type field struct {
	Type, Title, Description string
	Enum                     []string
	Items                    *field
}
type schema struct {
	Properties map[string]field
	Required   []string
}

func fields(raw []byte) (schema, []string) {
	var f schema
	if json.Unmarshal(raw, &f) != nil || len(f.Properties) > 10 {
		return f, nil
	}
	var names []string
	for name, p := range f.Properties {
		if p.Type == "array" {
			if p.Items == nil || len(p.Items.Enum) == 0 {
				return f, nil
			}
			p.Enum = p.Items.Enum
		} else if p.Type != "string" && p.Type != "boolean" && p.Type != "" {
			return f, nil
		}
		if p.Type == "boolean" {
			p.Enum = []string{"true", "false"}
		}
		f.Properties[name] = p
		names = append(names, name)
	}
	sort.Strings(names)
	return f, names
}
func form(key string, raw []byte) obj {
	schema, names := fields(raw)
	if len(names) == 0 {
		return nil
	}
	var elems []obj
	for i, name := range names {
		p := schema.Properties[name]
		label := p.Title
		if label == "" {
			label = name
		}
		if p.Description != "" {
			label += " · " + p.Description
		}
		elems = append(elems, paragraph(label))
		input := obj{"tag": "input", "name": fmt.Sprintf("f%d", i), "required": slices.Contains(schema.Required, name), "placeholder": plain("请输入回答")}
		if len(p.Enum) > 0 {
			input["tag"] = "select_static"
			input["placeholder"] = plain("请选择")
			if p.Type == "array" {
				input["tag"] = "multi_select_static"
			}
			choices := []obj{}
			for j, v := range p.Enum {
				choices = append(choices, obj{"text": plain(v), "value": fmt.Sprint(j)})
			}
			input["options"] = choices
		}
		elems = append(elems, input)
	}
	submit := button(key, "answer", "提交回答", "primary")
	submit["name"] = "submit"
	submit["form_action_type"] = "submit"
	return obj{"tag": "form", "name": "questions", "elements": append(elems, submit)}
}
func answers(raw []byte, values obj) (obj, error) {
	schema, names := fields(raw)
	bad := errors.New("invalid answer")
	if len(names) == 0 {
		return nil, bad
	}
	out := obj{}
	for i, name := range names {
		p := schema.Properties[name]
		v := values[fmt.Sprintf("f%d", i)]
		if v == nil || v == "" {
			if slices.Contains(schema.Required, name) {
				return nil, bad
			}
			continue
		}
		if len(p.Enum) == 0 {
			text, ok := v.(string)
			if !ok || len(text) > 16000 {
				return nil, bad
			}
			out[name] = text
			continue
		}
		ids := []any{v}
		if p.Type == "array" {
			var ok bool
			ids, ok = v.([]any)
			if !ok || len(ids) == 0 {
				return nil, bad
			}
		}
		selected := []string{}
		for _, id := range ids {
			for j, choice := range p.Enum {
				if id == fmt.Sprint(j) {
					selected = append(selected, choice)
					break
				}
			}
		}
		if len(selected) != len(ids) {
			return nil, bad
		}
		switch p.Type {
		case "array":
			out[name] = selected
		case "boolean":
			out[name] = selected[0] == "true"
		default:
			out[name] = selected[0]
		}
	}
	return out, nil
}
func prompt(key, member string, p acpservice.PendingInput) obj {
	end := " · " + p.Expires.Local().Format(time.DateTime) + " 前有效"
	if r := p.Permission; r != nil {
		body := r.ToolCall.Title + "\n" + string(r.ToolCall.RawInput)
		var buttons []obj
		for _, o := range r.Options {
			if o.Kind == "allow_once" && clean(body) == body && len(r.ToolCall.RawInput) > 0 {
				buttons = append(buttons, button(key, o.Kind, "允许一次", "primary"))
			}
			if o.Kind == "reject_once" {
				buttons = append(buttons, button(key, o.Kind, "拒绝", "danger"))
			}
		}
		if clean(body) != body || len(r.ToolCall.RawInput) == 0 {
			body = "详情不完整或含敏感信息，请在桌面审批。\n" + body
		}
		return card(member+" · 待审批"+end, "orange", body, buttons...)
	}
	body := p.Question.Message
	var extra []obj
	if f := form(key, p.Question.RequestedSchema); f != nil {
		extra = append(extra, f)
	} else {
		body += "\n请在桌面填写此问题。"
	}
	extra = append(extra, button(key, "decline", "取消回答", "default"))
	return card(member+" · 待回答"+end, "blue", body, extra...)
}
