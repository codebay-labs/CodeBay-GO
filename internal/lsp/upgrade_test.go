package lsp

import (
	"encoding/json"
	"testing"
)

func TestServerCapabilitiesSyncKindAndInlayHints(t *testing.T) {
	var sc ServerCapabilities
	if got := sc.SyncKind(); got != 1 {
		t.Fatalf("empty SyncKind = %d, want 1", got)
	}
	if sc.HasInlayHints() {
		t.Fatal("empty HasInlayHints should be false")
	}

	sc.TextDocumentSync = json.RawMessage(`2`)
	if got := sc.SyncKind(); got != 2 {
		t.Fatalf("numeric SyncKind = %d, want 2", got)
	}
	sc.TextDocumentSync = json.RawMessage(`{"openClose":true,"change":2}`)
	if got := sc.SyncKind(); got != 2 {
		t.Fatalf("object SyncKind = %d, want 2", got)
	}
	sc.InlayHintProvider = json.RawMessage(`{"resolveProvider":true}`)
	if !sc.HasInlayHints() {
		t.Fatal("object InlayHintProvider should report true")
	}
	sc.InlayHintProvider = json.RawMessage(`false`)
	if sc.HasInlayHints() {
		t.Fatal("false InlayHintProvider should report false")
	}
}

func TestCompletionSnippetRaw(t *testing.T) {
	item := CompletionItem{
		Label:            "Printf",
		InsertText:       "Printf(${1:format}, ${2:args})$0",
		InsertTextFormat: 2,
	}
	raw, ok := CompletionSnippetRaw(item)
	if !ok || raw != item.InsertText {
		t.Fatalf("CompletionSnippetRaw = (%q, %v), want (%q, true)", raw, ok, item.InsertText)
	}
	plain := CompletionItem{Label: "Println", InsertText: "Println", InsertTextFormat: 1}
	if _, ok := CompletionSnippetRaw(plain); ok {
		t.Fatal("plain item should not be treated as snippet")
	}
}

func TestParseInlayHintsAndLabel(t *testing.T) {
	raw := json.RawMessage(`[
		{"position":{"line":3,"character":10},"label":"ctx: ","kind":2,"paddingRight":true},
		{"position":{"line":4,"character":8},"label":[{"value":"string"}],"kind":1,"paddingLeft":true}
	]`)
	hints := ParseInlayHints(raw)
	if len(hints) != 2 {
		t.Fatalf("got %d hints, want 2", len(hints))
	}
	if got := InlayHintLabel(hints[0].Label); got != "ctx: " {
		t.Fatalf("label[0] = %q, want %q", got, "ctx: ")
	}
	if got := InlayHintLabel(hints[1].Label); got != "string" {
		t.Fatalf("label[1] = %q, want %q", got, "string")
	}
}

func TestParseDocumentAndWorkspaceSymbols(t *testing.T) {
	hier := json.RawMessage(`[
		{
			"name": "Server",
			"kind": 23,
			"range": {"start":{"line":10,"character":0},"end":{"line":30,"character":1}},
			"selectionRange": {"start":{"line":10,"character":5},"end":{"line":10,"character":11}},
			"children": [
				{
					"name": "Start",
					"kind": 6,
					"range": {"start":{"line":15,"character":0},"end":{"line":20,"character":1}},
					"selectionRange": {"start":{"line":15,"character":16},"end":{"line":15,"character":21}}
				}
			]
		}
	]`)
	syms := ParseDocumentSymbols(hier, "file:///app/server.go")
	if len(syms) != 2 {
		t.Fatalf("got %d symbols, want 2", len(syms))
	}
	if syms[0].Name != "Server" || syms[1].Name != "Start" || syms[1].ContainerName != "Server" {
		t.Fatalf("unexpected flattened symbols: %+v", syms)
	}

	ws := json.RawMessage(`[
		{"name":"HandleRequest","kind":12,"containerName":"api","location":{"uri":"file:///app/api.go","range":{"start":{"line":5,"character":0},"end":{"line":5,"character":13}}}}
	]`)
	wsSyms := ParseWorkspaceSymbols(ws)
	if len(wsSyms) != 1 || wsSyms[0].Name != "HandleRequest" || wsSyms[0].ContainerName != "api" {
		t.Fatalf("unexpected workspace symbols: %+v", wsSyms)
	}

	zero := json.RawMessage(`[{"name":"Empty","kind":13,"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"selectionRange":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}}}]`)
	docSyms := ParseDocumentSymbols(zero, "file:///app/empty.go")
	if len(docSyms) != 1 || docSyms[0].Name != "Empty" || docSyms[0].URI != "file:///app/empty.go" {
		t.Fatalf("zero-range document symbol was not parsed: %+v", docSyms)
	}
}
