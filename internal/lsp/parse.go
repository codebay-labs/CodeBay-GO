package lsp

import (
	"encoding/json"
	"strings"
	"unicode/utf16"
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

// CompletionSnippetRaw returns the raw LSP snippet string when the item uses
// snippet insert format (InsertTextFormat == 2) and contains snippet syntax.
func CompletionSnippetRaw(item CompletionItem) (string, bool) {
	if item.InsertTextFormat != 2 {
		return "", false
	}
	raw := item.InsertText
	if len(item.TextEdit) > 0 && string(item.TextEdit) != "null" {
		var edit struct {
			NewText string `json:"newText"`
		}
		if err := json.Unmarshal(item.TextEdit, &edit); err == nil && edit.NewText != "" {
			raw = edit.NewText
		}
	}
	if raw == "" || !strings.Contains(raw, "$") {
		return "", false
	}
	return raw, true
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
	return hoverText(ParseHoverMarkdown(raw))
}

// ParseHoverMarkdown is the hover's Markdown as the server wrote it, fences
// kept: a view that renders Markdown wants the source, not its plain text.
func ParseHoverMarkdown(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	// Callers pass either the hover itself or the contents it carries, as a
	// decoded Hover already holds them apart.
	var hover Hover
	if err := json.Unmarshal(raw, &hover); err == nil && len(hover.Contents) > 0 {
		return strings.TrimSpace(markupText(hover.Contents))
	}
	return strings.TrimSpace(markupText(raw))
}

// hoverText is the contents as the editor shows them plainly: fences and
// rules are Markdown machinery its tooltip does not draw.
func hoverText(text string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || trimmed == "---" || trimmed == "***" {
			continue
		}
		if trimmed == "" && len(out) > 0 && out[len(out)-1] == "" {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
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

// ParseSignature reads a signature help answer into the one signature the
// caret is in and the parameter being typed.
func ParseSignature(raw json.RawMessage) Signature {
	if len(raw) == 0 || string(raw) == "null" {
		return Signature{}
	}
	var help SignatureHelp
	if err := json.Unmarshal(raw, &help); err != nil || len(help.Signatures) == 0 {
		return Signature{}
	}
	idx := help.ActiveSignature
	if idx < 0 || idx >= len(help.Signatures) {
		idx = 0
	}
	info := help.Signatures[idx]
	out := Signature{Label: info.Label, Documentation: markupText(info.Documentation)}
	param := -1
	if info.ActiveParameter != nil {
		param = *info.ActiveParameter
	} else if help.ActiveParameter != nil {
		param = *help.ActiveParameter
	}
	if param >= 0 && param < len(info.Parameters) {
		out.Parameter = signatureParameterLabel(info.Parameters[param].Label, info.Label)
	}
	return out
}

// signatureParameterLabel reads a parameter's label: a string, or the
// UTF-16 offsets of it in the signature's label.
func signatureParameterLabel(raw json.RawMessage, signature string) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var span []int
	if err := json.Unmarshal(raw, &span); err != nil || len(span) != 2 {
		return ""
	}
	units := utf16.Encode([]rune(signature))
	start, end := span[0], span[1]
	if start < 0 || end < start || start > len(units) {
		return ""
	}
	end = min(end, len(units))
	return string(utf16.Decode(units[start:end]))
}

// ParseWorkspaceEdit reads a rename's edits.
func ParseWorkspaceEdit(raw json.RawMessage) WorkspaceEdit {
	if len(raw) == 0 || string(raw) == "null" {
		return WorkspaceEdit{}
	}
	var edit WorkspaceEdit
	if err := json.Unmarshal(raw, &edit); err != nil {
		return WorkspaceEdit{}
	}
	return edit
}

// ParseCodeActions reads the fixes a server offers.
func ParseCodeActions(raw json.RawMessage) []CodeAction {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var actions []CodeAction
	if err := json.Unmarshal(raw, &actions); err != nil {
		return nil
	}
	return actions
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

// ParseInlayHints reads a textDocument/inlayHint response.
func ParseInlayHints(raw json.RawMessage) []InlayHint {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var hints []InlayHint
	if err := json.Unmarshal(raw, &hints); err != nil {
		return nil
	}
	return hints
}

// InlayHintLabel renders an InlayHint.Label (either a string or []InlayHintLabelPart).
func InlayHintLabel(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Value)
		}
		return b.String()
	}
	return ""
}

// ParseDocumentSymbols flattens either hierarchical DocumentSymbol[] or flat SymbolInformation[].
func ParseDocumentSymbols(raw json.RawMessage, uri string) []Symbol {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	type docSym struct {
		Name           string   `json:"name"`
		Detail         string   `json:"detail"`
		Kind           int      `json:"kind"`
		Range          Range    `json:"range"`
		SelectionRange Range    `json:"selectionRange"`
		Children       []docSym `json:"children"`
	}
	var hierarchical []docSym
	var probe []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil || len(probe) == 0 {
		return nil
	}
	if _, hasLocation := probe[0]["location"]; !hasLocation && json.Unmarshal(raw, &hierarchical) == nil {
		var out []Symbol
		var walk func(items []docSym, container string)
		walk = func(items []docSym, container string) {
			for _, item := range items {
				rng := item.SelectionRange
				if rng == (Range{}) {
					rng = item.Range
				}
				out = append(out, Symbol{
					Name:          item.Name,
					Detail:        item.Detail,
					Kind:          item.Kind,
					ContainerName: container,
					URI:           uri,
					Range:         rng,
				})
				if len(item.Children) > 0 {
					walk(item.Children, item.Name)
				}
			}
		}
		walk(hierarchical, "")
		return out
	}
	return ParseWorkspaceSymbols(raw)
}

// ParseWorkspaceSymbols reads SymbolInformation[] or WorkspaceSymbol[].
func ParseWorkspaceSymbols(raw json.RawMessage) []Symbol {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var items []struct {
		Name          string   `json:"name"`
		Kind          int      `json:"kind"`
		ContainerName string   `json:"containerName"`
		Location      Location `json:"location"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	out := make([]Symbol, 0, len(items))
	for _, item := range items {
		if item.Name == "" || item.Location.URI == "" {
			continue
		}
		out = append(out, Symbol{
			Name:          item.Name,
			Kind:          item.Kind,
			ContainerName: item.ContainerName,
			URI:           item.Location.URI,
			Range:         item.Location.Range,
		})
	}
	return out
}
