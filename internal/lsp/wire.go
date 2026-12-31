package lsp

import (
	"bytes"
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func WireRange(r Range) protocol.LSPRange {
	return protocol.LSPRange{Start: protocol.LSPPosition(r.Start), End: protocol.LSPPosition(r.End)}
}
func EditorRange(r protocol.LSPRange) Range {
	return Range{Start: Position(r.Start), End: Position(r.End)}
}
func EditorEdit(e protocol.LSPTextEdit) TextEdit {
	return TextEdit{Range: EditorRange(e.Range), NewText: e.NewText}
}
func WireEdits(es []TextEdit) []protocol.LSPTextEdit {
	var out []protocol.LSPTextEdit
	for _, e := range es {
		out = append(out, protocol.LSPTextEdit{Range: WireRange(e.Range), NewText: e.NewText})
	}
	return out
}

// WireCompletion converts a completion item, flattening
// documentation and snippet details into fields an editor can consume without
// parsing LSP JSON.
func WireCompletion(item CompletionItem) protocol.LSPCompletionItem {
	out := protocol.LSPCompletionItem{
		Label:               item.Label,
		Kind:                item.Kind,
		Tags:                append([]int(nil), item.Tags...),
		Detail:              CompletionDetail(item),
		Documentation:       CompletionDocumentation(item),
		Deprecated:          item.Deprecated,
		Preselect:           item.Preselect,
		SortText:            item.SortText,
		FilterText:          item.FilterText,
		InsertText:          item.InsertText,
		InsertTextFormat:    item.InsertTextFormat,
		Text:                CompletionText(item),
		Data:                append(json.RawMessage(nil), item.Data...),
		AdditionalTextEdits: WireEdits(item.AdditionalTextEdits),
	}
	if snippet, ok := CompletionSnippetRaw(item); ok {
		out.Snippet = snippet
	}
	if item.LabelDetails.Detail != "" || item.LabelDetails.Description != "" {
		out.LabelDetails = &protocol.LSPCompletionLabelDetails{
			Detail:      item.LabelDetails.Detail,
			Description: item.LabelDetails.Description,
		}
	}
	if edit := completionTextEdit(item.TextEdit); edit != nil {
		out.TextEdit = edit
	}
	return out
}

// completionTextEdit decodes a completion item's text edit, which may be a
// plain TextEdit or an InsertReplaceEdit.
func completionTextEdit(raw json.RawMessage) *protocol.LSPTextEdit {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var plain struct {
		Range   *Range `json:"range"`
		NewText string `json:"newText"`
	}
	if err := json.Unmarshal(trimmed, &plain); err == nil && plain.Range != nil {
		edit := protocol.LSPTextEdit{Range: WireRange(*plain.Range), NewText: plain.NewText}
		return &edit
	}
	var insertReplace struct {
		NewText string `json:"newText"`
		Insert  *Range `json:"insert"`
		Replace *Range `json:"replace"`
	}
	if err := json.Unmarshal(trimmed, &insertReplace); err == nil {
		rng := insertReplace.Replace
		if rng == nil {
			rng = insertReplace.Insert
		}
		if rng != nil {
			edit := protocol.LSPTextEdit{Range: WireRange(*rng), NewText: insertReplace.NewText}
			return &edit
		}
	}
	return nil
}

// EditorCompletion converts a wire item back for completion resolve.
func EditorCompletion(item protocol.LSPCompletionItem) CompletionItem {
	out := CompletionItem{
		Label:            item.Label,
		Kind:             item.Kind,
		Tags:             append([]int(nil), item.Tags...),
		Detail:           item.Detail,
		Deprecated:       item.Deprecated,
		Preselect:        item.Preselect,
		SortText:         item.SortText,
		FilterText:       item.FilterText,
		InsertText:       item.InsertText,
		InsertTextFormat: item.InsertTextFormat,
		Data:             append(json.RawMessage(nil), item.Data...),
	}
	if item.Documentation != "" {
		out.Documentation, _ = json.Marshal(item.Documentation)
	}
	if item.LabelDetails != nil {
		out.LabelDetails.Detail = item.LabelDetails.Detail
		out.LabelDetails.Description = item.LabelDetails.Description
	}
	if out.InsertText == "" && item.Text != "" {
		out.InsertText = item.Text
	}
	if out.InsertTextFormat == 0 && item.Snippet != "" {
		out.InsertTextFormat = 2
	}
	if item.TextEdit != nil {
		if raw, err := json.Marshal(struct {
			Range   Range  `json:"range"`
			NewText string `json:"newText"`
		}{Range: EditorRange(item.TextEdit.Range), NewText: item.TextEdit.NewText}); err == nil {
			out.TextEdit = raw
		}
	}
	for _, edit := range item.AdditionalTextEdits {
		out.AdditionalTextEdits = append(out.AdditionalTextEdits, EditorEdit(edit))
	}
	return out
}
