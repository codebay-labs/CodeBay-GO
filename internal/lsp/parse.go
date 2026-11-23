package lsp

import (
	"encoding/json"
	"strings"
)

// ParseCompletions reads either a CompletionList or a bare array of items.
func ParseCompletions(raw json.RawMessage) []CompletionItem {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var list CompletionList
	if err := json.Unmarshal(raw, &list); err == nil && (list.Items != nil || list.IsIncomplete) {
		return list.Items
	}
	var items []CompletionItem
	if err := json.Unmarshal(raw, &items); err == nil {
		return items
	}
	return nil
}

// CompletionText is the text an item inserts. A server may send a text edit
// instead of insertText; its new text wins, because it has already worked out
// what the replacement is.
func CompletionText(item CompletionItem) string {
	if len(item.TextEdit) > 0 && string(item.TextEdit) != "null" {
		var edit struct {
			NewText string `json:"newText"`
		}
		if err := json.Unmarshal(item.TextEdit, &edit); err == nil && edit.NewText != "" {
			return snippetToPlain(edit.NewText)
		}
	}
	if item.InsertText != "" {
		return snippetToPlain(item.InsertText)
	}
	return item.Label
}

// CompletionDetail is what the list dims after an item: its detail, or the
// label details newer servers send separately.
func CompletionDetail(item CompletionItem) string {
	if item.Detail != "" {
		return item.Detail
	}
	if item.LabelDetails.Detail != "" {
		return item.LabelDetails.Detail
	}
	return item.LabelDetails.Description
}

// CompletionDocumentation turns an item's documentation, which is either a
// string or MarkupContent, into plain text.
func CompletionDocumentation(item CompletionItem) string { return markupText(item.Documentation) }

// snippetToPlain removes the placeholder syntax an item uses when a server
// ignores snippetSupport. The first choice of each placeholder is kept.
func snippetToPlain(text string) string {
	if !strings.ContainsAny(text, "$\\") {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '\\' && i+1 < len(text) && (text[i+1] == '$' || text[i+1] == '}') {
			b.WriteByte(text[i+1])
			i++
			continue
		}
		if c != '$' {
			b.WriteByte(c)
			continue
		}
		if i+1 < len(text) && text[i+1] == '{' {
			// ${1:default} or ${TM_FILENAME:default}: keep the default.
			end := matchingBrace(text, i+1)
			if end < 0 {
				continue
			}
			inner := text[i+2 : end]
			if colon := strings.IndexByte(inner, ':'); colon >= 0 {
				b.WriteString(inner[colon+1:])
			}
			i = end
			continue
		}
		// $1 or $TM_FILENAME: a placeholder with no default.
		j := i + 1
		for j < len(text) && (text[j] == '_' || text[j] >= '0' && text[j] <= '9' ||
			text[j] >= 'a' && text[j] <= 'z' || text[j] >= 'A' && text[j] <= 'Z') {
			j++
		}
		i = j - 1
	}
	return b.String()
}

func matchingBrace(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// ParseHover turns a hover's contents into text the editor can show. Marked
// strings keep their code's language as a fence so a later Markdown hover
// still reads; the editor shows it plainly.
func ParseHover(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var hover Hover
	if err := json.Unmarshal(raw, &hover); err != nil {
		return ""
	}
	return markupText(hover.Contents)
}

// markupText reads a MarkupContent, a MarkedString, an array of either, or a
// plain string.
func markupText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var markup MarkupContent
	if err := json.Unmarshal(raw, &markup); err == nil && (markup.Value != "" || markup.Kind != "") {
		return markup.Value
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err == nil {
		var out []string
		for _, part := range parts {
			if value := markupText(part); value != "" {
				out = append(out, value)
			}
		}
		return strings.Join(out, "\n\n")
	}
	var marked MarkedString
	if err := json.Unmarshal(raw, &marked); err == nil && marked.Value != "" {
		return marked.Value
	}
	return ""
}

// ParseDefinition reads a definition answer: a Location, an array of them, or
// LocationLinks. The selection range is what a jump should select.
func ParseDefinition(raw json.RawMessage) []Location {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil {
		parts = []json.RawMessage{raw}
	}
	out := make([]Location, 0, len(parts))
	for _, part := range parts {
		var link LocationLink
		if err := json.Unmarshal(part, &link); err == nil && link.TargetURI != "" {
			rng := link.TargetSelectionRange
			if rng.Start == (Position{}) && rng.End == (Position{}) {
				rng = link.TargetRange
			}
			out = append(out, Location{URI: link.TargetURI, Range: rng})
			continue
		}
		var location Location
		if err := json.Unmarshal(part, &location); err == nil && location.URI != "" {
			out = append(out, location)
		}
	}
	return out
}

// ParseFormatting reads the edits of a formatting answer.
func ParseFormatting(raw json.RawMessage) []TextEdit {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var edits []TextEdit
	if err := json.Unmarshal(raw, &edits); err != nil {
		return nil
	}
	return edits
}
