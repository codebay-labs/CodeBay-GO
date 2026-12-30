package contextengine

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// addDialogue shares the tool plan, persistence and recovery path. Only
// ordinary text before the latest user turn is eligible. Never rewrite
// signatures, media, tool envelopes, system messages or server references.
func (p *parsedRequest) addDialogue(items []json.RawMessage, field string) {
	if !p.Main || !p.CanRewrite {
		return
	}
	latest := len(items)
	keys := map[string]bool{}
	for _, u := range p.Units {
		keys[u.Key] = true
	}
	for i := len(items) - 1; i >= 0; i-- {
		var msg map[string]json.RawMessage
		if json.Unmarshal(items[i], &msg) != nil {
			continue
		}
		role := rawString(msg, "role")
		if latest == len(items) {
			if role == "user" && !toolReply(msg[field]) {
				latest = i
				p.taskIndex = i
				p.Query, _ = dialogueText(msg[field])
			}
			continue
		}
		if role != "user" && role != "assistant" && role != "model" {
			continue
		}
		if typ := rawString(msg, "type"); typ != "" && typ != "message" {
			continue
		}
		safe := true
		for k := range msg {
			switch k {
			case "role", "type", "content", "parts", "name", "status":
			default:
				safe = false
			}
		}
		if !safe {
			continue
		}
		text, replace := dialogueText(msg[field])
		if replace == nil || strings.Contains(text, "[context-engine]") || EstimateTokens(text) < 32 {
			continue
		}
		key := fmt.Sprintf("dialogue:%d:%s", i, role)
		if keys[key] {
			continue
		}
		u := &foldUnit{Key: key, Batch: -1 - i, Pos: i, Text: text, Tokens: EstimateTokens(text), Foldable: true, Dialogue: true}
		u.Apply = func(s string) { msg[field] = replace(s); items[i] = marshalJSON(msg) }
		p.Units = append(p.Units, u)
		p.Batches = append(p.Batches, &foldBatch{ID: u.Batch, Order: i, Expected: 1, Complete: true, AllText: true, Units: []*foldUnit{u}})
	}
	sort.SliceStable(p.Units, func(i, j int) bool { return p.Units[i].Pos < p.Units[j].Pos })
}

func dialogueText(raw json.RawMessage) (string, func(string) json.RawMessage) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, func(v string) json.RawMessage { return marshalJSON(v) }
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		return "", nil
	}
	var texts []string
	for _, part := range parts {
		switch rawString(part, "type") {
		case "", "text", "input_text", "output_text":
		default:
			return "", nil
		}
		for k, v := range part {
			switch k {
			case "type", "text":
			case "annotations":
				if string(v) != "[]" {
					return "", nil
				}
			default:
				return "", nil
			}
		}
		text := rawString(part, "text")
		if text == "" {
			return "", nil
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n"), func(v string) json.RawMessage { parts[0]["text"] = marshalJSON(v); return marshalJSON(parts[:1]) }
}

// compactHistory keeps a recovery handle even when a full preview would
// cost more than the message. A model can replace previews with a synthesis.
func compactHistory(ref string, u *foldUnit) string {
	var preview string
	if u.Dialogue {
		preview = dialoguePreview(ref, u.Text)
	} else {
		preview = sourcePreview(ref, u.Text)
		if preview == "" {
			preview = makeSummary(ref, u.Text)
		}
	}
	// Never replace a short decision with a bare pointer merely to save a
	// few tokens. Longer messages may need a denser, fact-first preview.
	if u.Dialogue && EstimateTokens(preview) >= u.Tokens*3/4 && important.MatchString(u.Text) {
		for _, line := range splitLines(u.Text) {
			if important.MatchString(line) {
				return "[context-engine] ref=" + ref + " " + truncateRunes(strings.TrimSpace(line), min(200, u.Tokens/2))
			}
		}
	}
	if EstimateTokens(preview) >= u.Tokens*3/4 {
		preview = "[context-engine] ref=" + ref
		if u.Tokens >= 100 {
			preview += " " + truncateRunes(u.Text, 64) + " … " + tailText(u.Text, 48)
		}
	}
	return preview
}

func tailText(text string, n int) string {
	r := []rune(text)
	return string(r[max(0, len(r)-n):])
}

// candidate keeps visible dialogue available for model-directed compression
// without persisting a second copy of every conversation. Only selected
// candidates are committed with the summary.
type candidate struct {
	entry planEntry
	row   contentRow
}

func visibleCandidates(session string, units []*foldUnit, applied map[string]string) []candidate {
	start := 0
	for i, u := range units {
		if _, ok := applied[u.Key]; ok {
			start = i + 1
		}
	}
	var result []candidate
	remaining := 1 << 20
	for _, u := range units[start:] {
		if !u.Dialogue || !u.Foldable || u.Tokens < 100 || len(u.Text) > remaining {
			continue
		}
		hash := sha256Hex(u.Text)
		ref := contentID(session, u.Key, hash)
		summary := compactHistory(ref, u)
		entry := planEntry{Key: u.Key, ContentID: ref, OriginalHash: hash, TextHash: sha256Hex(summary), Text: summary, OrigTokens: u.Tokens, SummaryTokens: EstimateTokens(summary), Active: true}
		row := contentRow{ID: ref, SessionID: session, CallID: u.Key, ContentHash: hash, Raw: u.Text, LineCount: len(splitLines(u.Text)), Summary: summary}
		result = append(result, candidate{entry, row})
		remaining -= len(u.Text)
		if len(result) == 128 {
			break
		}
	}
	return result
}

// A synthetic user envelope containing only results is part of the
// current turn. A mixed envelope may include a new user instruction.
func toolReply(raw json.RawMessage) bool {
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if rawString(part, "type") != "tool_result" && part["functionResponse"] == nil {
			return false
		}
	}
	return true
}
