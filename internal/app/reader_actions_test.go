package app

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// TestApplyTextEdits applies a rename's edits from the end, so an earlier
// edit's longer replacement cannot move a later edit's offsets.
func TestApplyTextEdits(t *testing.T) {
	text := "one\ntwo\nthree"
	edits := []lsp.TextEdit{
		{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 3}}, NewText: "first"},
		{Range: lsp.Range{Start: lsp.Position{Line: 1, Character: 0}, End: lsp.Position{Line: 1, Character: 3}}, NewText: "second"},
		{Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 0}, End: lsp.Position{Line: 2, Character: 5}}, NewText: "third"},
	}
	got, ok := applyTextEdits(text, edits)
	if !ok || got != "first\nsecond\nthird" {
		t.Fatalf("applyTextEdits = %q, %v", got, ok)
	}

	// Two edits on one line are applied right to left.
	got, ok = applyTextEdits("a.b.c", []lsp.TextEdit{
		{Range: lsp.Range{Start: lsp.Position{Character: 2}, End: lsp.Position{Character: 3}}, NewText: "B"},
		{Range: lsp.Range{Start: lsp.Position{Character: 4}, End: lsp.Position{Character: 5}}, NewText: "C"},
	})
	if !ok || got != "a.B.C" {
		t.Fatalf("same-line edits = %q, %v", got, ok)
	}

	if _, ok := applyTextEdits("a\nb\nc", []lsp.TextEdit{{
		Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 1}, End: lsp.Position{Line: 0}},
	}}); ok {
		t.Fatal("reversed range was accepted")
	}
}

// TestRunningWorkspaceFor reuses the server already indexing a language, so a
// jump into the standard library or a dependency does not start a second one.
func TestRunningWorkspaceFor(t *testing.T) {
	goSpec := &lsp.ServerSpec{ID: "gopls", Extensions: []string{".go"}}
	tsSpec := &lsp.ServerSpec{ID: "tsserver", Extensions: []string{".ts", ".tsx"}}
	goSpace := &lspWorkspace{spec: goSpec, root: "/p", client: &lsp.Client{}}
	tsSpace := &lspWorkspace{spec: tsSpec, root: "/p", client: &lsp.Client{}}
	a := &App{lspSpaces: map[string]*lspWorkspace{"p|gopls": goSpace, "p|tsserver": tsSpace}}

	if got := a.runningWorkspaceFor(goSpec, "/usr/local/go/src/fmt/print.go", ""); got != goSpace {
		t.Fatalf("go file matched %v", got)
	}
	if got := a.runningWorkspaceFor(tsSpec, "/p/a.TSX", ""); got != tsSpace {
		t.Fatalf("uppercase extension matched %v", got)
	}
	if got := a.runningWorkspaceFor(goSpec, "/p/a.py", ""); got != nil {
		t.Fatalf("python file matched %v", got)
	}
	if got := a.runningWorkspaceFor(goSpec, "/p/notes", ""); got != nil {
		t.Fatalf("extensionless file matched %v", got)
	}

	// A workspace still starting has no spec yet; it must not match or panic.
	a.lspSpaces["p|starting"] = &lspWorkspace{}
	if got := a.runningWorkspaceFor(goSpec, "/p/a.go", ""); got != goSpace {
		t.Fatalf("empty workspace broke matching: %v", got)
	}
}
