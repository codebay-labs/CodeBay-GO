package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/lsp"
)

func TestRemoteLSPCommandExpandsPathAndFallback(t *testing.T) {
	spec := &lsp.ServerSpec{
		ID:      "python",
		Command: "basedpyright-langserver",
		Args:    []string{"--stdio"},
		Fallback: &lsp.ServerSpec{
			ID:      "pyright",
			Command: "pyright-langserver",
			Args:    []string{"--stdio"},
			Fallback: &lsp.ServerSpec{
				ID:      "pylsp",
				Command: "pylsp",
			},
		},
	}
	exec := lsp.Executable{Spec: spec, Command: spec.Command, Args: spec.Args}
	cmd := remoteLSPCommand("devbox", exec, "/srv/app")
	joined := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"/usr/local/go/bin",
		"$HOME/.local/bin",
		"GOTOOLCHAIN",
		"basedpyright-langserver",
		"pyright-langserver",
		"pylsp",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("remoteLSPCommand missing %q in:\n%s", want, joined)
		}
	}
}

func TestComputeIncrementalChangeASCIIAndCJK(t *testing.T) {
	if _, ok := computeIncrementalChange("same", "same"); ok {
		t.Fatal("identical text should not produce a change")
	}
	cases := []struct {
		oldText, newText string
		text             string
		start, end       int
	}{
		{"abc", "abcd", "d", 3, 3},
		{"abcd", "abc", "", 3, 4},
		{"bc", "abc", "a", 0, 0},
		{"aéx", "aééx", "é", 2, 2},
		{"名称 := 1", "名称 := 42", "42", 6, 7},
	}
	for _, tc := range cases {
		change, ok := computeIncrementalChange(tc.oldText, tc.newText)
		if !ok || change.Range == nil {
			t.Fatalf("expected incremental change for %q -> %q", tc.oldText, tc.newText)
		}
		if change.Text != tc.text {
			t.Fatalf("%q -> %q text = %q, want %q", tc.oldText, tc.newText, change.Text, tc.text)
		}
		if change.Range.Start.Line != 0 || change.Range.Start.Character != tc.start || change.Range.End.Line != 0 || change.Range.End.Character != tc.end {
			t.Fatalf("%q -> %q range = %+v, want chars %d..%d", tc.oldText, tc.newText, change.Range, tc.start, tc.end)
		}
	}

	change, ok := computeIncrementalChange("package main\nfunc main() {\n\tx := 1\n}\n", "package main\nfunc main() {\n\tx := 42\n}\n")
	if !ok || change.Range == nil {
		t.Fatal("expected incremental change")
	}
	if change.Range.Start.Line != 2 || change.Text != "42" {
		t.Fatalf("got range=%+v text=%q, want line 2 text 42", change.Range, change.Text)
	}

	cjkOld := "名称 := \"你好世界\"\n"
	cjkNew := "名称 := \"你好代码\"\n"
	cjkChange, ok := computeIncrementalChange(cjkOld, cjkNew)
	if !ok || cjkChange.Range == nil {
		t.Fatal("expected CJK incremental change")
	}
	if cjkChange.Text != "代码" {
		t.Fatalf("CJK incremental text = %q, want 代码", cjkChange.Text)
	}
}

func TestDropRemoteLSPWorkspacesResetsAffectedTabs(t *testing.T) {
	app := &App{
		lspSpaces: map[string]*lspWorkspace{
			"remote-a\x00go\x00/srv/a": {key: "remote-a\x00go\x00/srv/a", host: "remote-a"},
			"local\x00go\x00/tmp/b":    {key: "local\x00go\x00/tmp/b", host: ""},
		},
	}
	remoteTab := &readerTab{
		lspWorkspace: app.lspSpaces["remote-a\x00go\x00/srv/a"],
		lspOpen:      true,
		lspURI:       "file:///srv/a/main.go",
	}
	localTab := &readerTab{
		lspWorkspace: app.lspSpaces["local\x00go\x00/tmp/b"],
		lspOpen:      true,
		lspURI:       "file:///tmp/b/main.go",
	}
	app.readerTabs = []*readerTab{remoteTab, localTab}

	app.dropRemoteLSPWorkspaces("remote-a")

	if _, exists := app.lspSpaces["remote-a\x00go\x00/srv/a"]; exists {
		t.Fatal("remote-a workspace should be evicted")
	}
	if _, exists := app.lspSpaces["local\x00go\x00/tmp/b"]; !exists {
		t.Fatal("local workspace should remain")
	}
	if remoteTab.lspWorkspace != nil || remoteTab.lspOpen {
		t.Fatal("remote tab LSP state should be reset")
	}
	if localTab.lspWorkspace == nil || !localTab.lspOpen {
		t.Fatal("local tab LSP state should remain intact")
	}
}

func TestCrossFileCompletionHistoryAndWordAccept(t *testing.T) {
	app := &App{}
	tabA := &readerTab{projectID: "proj1", path: "a.go"}
	tabB := &readerTab{projectID: "proj1", path: "b.go"}
	app.appendCompletionEdit("proj1", completion.Edit{Path: tabA.path, StartLine: 1, Old: []string{"old"}, New: []string{"new"}})
	editsB := app.completionEdits(app.completionState(tabB), tabB, "")
	if len(editsB) != 1 || editsB[0].Path != "a.go" {
		t.Fatalf("expected tab B to see tab A's project edit, got %+v", editsB)
	}

	state := &editor.State{Buffer: editor.NewBuffer("func f() {\n\t")}
	state.Select(len("func f() {\n\t"), len("func f() {\n\t"))
	tabB.state = state
	c := app.completionState(tabB)
	c.inlineText = "return nil"
	c.inlineOffset = state.Cursor()
	c.inlineVer = state.Buffer.Version()

	if !app.acceptCompletionWord(tabB, state) {
		t.Fatal("expected Cmd+Right to accept first word")
	}
	if got := state.Buffer.String(); got != "func f() {\n\treturn" {
		t.Fatalf("buffer after first word = %q", got)
	}
	if c.inlineText != " nil" {
		t.Fatalf("remaining inlineText = %q, want %q", c.inlineText, " nil")
	}
}
