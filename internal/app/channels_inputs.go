package app

import (
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type channelQuestionField struct {
	name, title, description, kind string
	options                        []string
	required                       bool
}

// A question's controls follow its actual schema. Never send invented option
// labels or a generic "answer" value for a known but unsupported schema.
func channelQuestionFields(raw json.RawMessage) ([]channelQuestionField, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return []channelQuestionField{{name: "answer", title: t("回答", "Answer"), kind: "string", required: true}}, true
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Type        string   `json:"type"`
			Enum        []string `json:"enum"`
			Items       *struct {
				Enum []string `json:"enum"`
			} `json:"items"`
		} `json:"properties"`
	}
	if json.Unmarshal(raw, &schema) != nil {
		return nil, false
	}
	if len(schema.Properties) == 0 {
		return nil, false
	}
	if len(schema.Properties) > 20 {
		return nil, false
	}
	var keys []string
	for key := range schema.Properties {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out []channelQuestionField
	for _, key := range keys {
		f := schema.Properties[key]
		v := channelQuestionField{name: key, title: f.Title, description: f.Description, kind: f.Type, options: f.Enum, required: slices.Contains(schema.Required, key)}
		if v.title == "" {
			v.title = key
		}
		switch v.kind {
		case "", "string":
			v.kind = "string"
		case "boolean":
			v.options = []string{"true", "false"}
		case "array":
			if f.Items == nil || len(f.Items.Enum) == 0 {
				return nil, false
			}
			v.options = f.Items.Enum
		case "number", "integer":
		default:
			return nil, false
		}
		if len(v.options) > 30 {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

func channelQuestionContent(fields []channelQuestionField, draft map[string]string) (map[string]any, bool) {
	out := map[string]any{}
	for _, field := range fields {
		val, exists := draft[field.name]
		if !exists || strings.TrimSpace(val) == "" {
			if field.required {
				return nil, false
			}
			continue
		}
		switch field.kind {
		case "boolean":
			if val != "true" && val != "false" {
				return nil, false
			}
			out[field.name] = val == "true"
		case "array":
			var vals []string
			if json.Unmarshal([]byte(val), &vals) != nil || (len(vals) == 0 && field.required) {
				return nil, false
			}
			for _, v := range vals {
				if !slices.Contains(field.options, v) {
					return nil, false
				}
			}
			out[field.name] = vals
		case "number":
			n, e := strconv.ParseFloat(val, 64)
			if e != nil {
				return nil, false
			}
			out[field.name] = n
		case "integer":
			n, e := strconv.ParseInt(val, 10, 64)
			if e != nil {
				return nil, false
			}
			out[field.name] = n
		default:
			if len(field.options) > 0 && !slices.Contains(field.options, val) {
				return nil, false
			}
			out[field.name] = val
		}
	}
	return out, true
}

func (a *App) channelQuestionActions(item channelPendingApproval) {
	if item.Elicit == nil {
		return
	}
	req := item.Elicit
	draft := item.ElicitDraft
	if draft == nil {
		draft = map[string]string{}
	}
	fields, supported := channelQuestionFields(req.Request.RequestedSchema)
	p := a.palette
	ui.Text(req.Request.Message).Style(style.Width(style.Fill), style.FontSize(channelReadingFont), style.TextColor(p.Ink), style.MaxLines(8))
	busy := a.channelInputSending(item, req.ID, true)
	answer := func(action string, content map[string]any) {
		a.channelElicitRequest(item.ChannelID, item.TopicID, item.MemberID, req.ID, action, content)
	}
	if supported && len(fields) == 1 && len(fields[0].options) > 0 && fields[0].kind != "array" {
		f := fields[0]
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(7)).Children(func() {
			for _, option := range f.options {
				ui.Button(option).Style(style.Height(30), style.FontSize(actionFont)).Disabled(busy).OnClick(func() {
					if v, ok := channelQuestionContent(fields, map[string]string{f.name: option}); ok {
						answer("accept", v)
					}
				})
			}
			ui.Button(t("跳过", "Decline")).Style(style.Height(30), style.FontSize(actionFont)).Disabled(busy).OnClick(func() { answer("decline", nil) })
		})
		return
	}
	if supported {
		changed := ui.NewSignal(uint64(0))
		for _, field := range fields {
			f := field
			ui.Text(f.title).Style(style.FontSize(actionFont), style.FontWeight(550), style.TextColor(p.Muted))
			if len(f.options) > 0 {
				ui.DynamicOn(changed.Get, func(uint64) {
					ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6)).Children(func() {
						for _, option := range f.options {
							var vals []string
							if f.kind == "array" {
								_ = json.Unmarshal([]byte(draft[f.name]), &vals)
							}
							selected := draft[f.name] == option || slices.Contains(vals, option)
							panelChoice(p, option, selected, regularChoice).Disabled(busy).OnClick(func() {
								if f.kind == "array" {
									if selected {
										vals = slices.DeleteFunc(vals, func(v string) bool { return v == option })
									} else {
										vals = append(vals, option)
									}
									raw, _ := json.Marshal(vals)
									draft[f.name] = string(raw)
								} else {
									draft[f.name] = option
								}
								changed.Update(func(v uint64) uint64 { return v + 1 })
							})
						}
					})
				})
			} else {
				sg := ui.NewSignal(draft[f.name])
				ui.Watch(sg.Get, func(value, _ string) { draft[f.name] = value; changed.Update(func(v uint64) uint64 { return v + 1 }) })
				ui.TextInputBase(sg).Placeholder(f.description).Style(style.Width(style.Fill), style.FontSize(channelReadingFont), style.Radius(8), style.Padding(7, 9), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline))
			}
		}
		ui.DynamicOn(changed.Get, func(uint64) {
			_, valid := channelQuestionContent(fields, draft)
			ui.Row().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
				panelPrimaryButton(t("提交回答", "Submit answer")).Style(style.Height(30), style.FontSize(actionFont)).Disabled(busy || !valid).OnClick(func() {
					if v, ok := channelQuestionContent(fields, draft); ok {
						answer("accept", v)
					}
				})
				ui.Button(t("跳过", "Decline")).Style(style.Height(30), style.FontSize(actionFont)).Disabled(busy).OnClick(func() { answer("decline", nil) })
			})
		})
	} else {
		ui.Text(t("此问题类型暂不支持，无法安全提交。", "Unsupported question schema; cannot submit safely.")).Style(style.FontSize(actionFont), style.TextColor(p.Amber))
		ui.Button(t("跳过", "Decline")).Disabled(busy).OnClick(func() { answer("decline", nil) })
	}
}
