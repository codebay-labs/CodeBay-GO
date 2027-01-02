package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestEditorPatch pins the conversion the diff viewer depends on: the hunk
// lines keep their +/- prefixes and the counts the editor numbers the gutter
// from are the sides' own.
func TestEditorPatch(t *testing.T) {
	oldStart, newStart := 10, 10
	patch := &protocol.GitDiffPatch{
		Path: "a.go",
		Hunks: []protocol.GitDiffHunk{{
			OldStart: &oldStart,
			NewStart: &newStart,
			Section:  "func main()",
			Lines: []protocol.GitDiffLine{
				{Kind: protocol.GitDiffContext, Text: " one"},
				{Kind: protocol.GitDiffRemoved, Text: "-two"},
				{Kind: protocol.GitDiffAdded, Text: "+TWO"},
				{Kind: protocol.GitDiffNoNewline, Text: "\\ No newline at end of file"},
				{Kind: protocol.GitDiffContext, Text: " three"},
			},
		}},
	}
	got := editorPatch(patch)
	if got.OldName != "a.go" || got.NewName != "a.go" {
		t.Fatalf("names = %q/%q", got.OldName, got.NewName)
	}
	if len(got.Hunks) != 1 {
		t.Fatalf("hunks = %d", len(got.Hunks))
	}
	h := got.Hunks[0]
	if h.OldStart != 10 || h.NewStart != 10 || h.Section != "func main()" {
		t.Errorf("hunk header = %d/%d %q", h.OldStart, h.NewStart, h.Section)
	}
	if h.OldLines != 3 || h.NewLines != 3 {
		t.Errorf("line counts = %d/%d, want 3/3", h.OldLines, h.NewLines)
	}
	want := []string{" one", "-two", "+TWO", " three"}
	if len(h.Lines) != len(want) {
		t.Fatalf("lines = %v", h.Lines)
	}
	for i := range want {
		if h.Lines[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, h.Lines[i], want[i])
		}
	}
}

// TestWBHunkPatch pins the standalone patch a stage button writes: one file,
// one hunk, and the ranges git recomputes from the lines.
func TestWBHunkPatch(t *testing.T) {
	oldStart, newStart := 10, 10
	patch := &protocol.GitDiffPatch{Path: "a.go", Hunks: []protocol.GitDiffHunk{{
		OldStart: &oldStart,
		NewStart: &newStart,
		Section:  "func main()",
		Lines: []protocol.GitDiffLine{
			{Kind: protocol.GitDiffContext, Text: " one"},
			{Kind: protocol.GitDiffRemoved, Text: "-two"},
			{Kind: protocol.GitDiffAdded, Text: "+TWO"},
			{Kind: protocol.GitDiffContext, Text: " three"},
		},
	}}}
	got, err := wbHunkPatch(patch, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n" +
		"@@ -10,3 +10,3 @@ func main()\n one\n-two\n+TWO\n three\n"
	if string(got) != want {
		t.Errorf("patch = %q, want %q", got, want)
	}
	if _, err := wbHunkPatch(patch, 1); err == nil {
		t.Error("an out-of-range hunk was accepted")
	}
}

// TestWBHunkPatchQuotesPaths covers the header a path with a space needs.
func TestWBHunkPatchQuotesPaths(t *testing.T) {
	oldStart, newStart := 1, 1
	patch := &protocol.GitDiffPatch{Path: "a b.go", Hunks: []protocol.GitDiffHunk{{
		OldStart: &oldStart,
		NewStart: &newStart,
		Lines:    []protocol.GitDiffLine{{Kind: protocol.GitDiffContext, Text: " x"}},
	}}}
	got, err := wbHunkPatch(patch, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "diff --git \"a/a b.go\" \"b/a b.go\"\n") {
		t.Errorf("unquoted header: %q", got)
	}
}

// TestEditorPatchWithoutStarts covers a hunk with no ranges: the viewer needs
// a start of at least 1 to number from.
func TestEditorPatchWithoutStarts(t *testing.T) {
	patch := &protocol.GitDiffPatch{Path: "new.go", Hunks: []protocol.GitDiffHunk{{Lines: []protocol.GitDiffLine{
		{Kind: protocol.GitDiffAdded, Text: "+x"},
	}}}}
	got := editorPatch(patch)
	if got.Hunks[0].OldStart != 1 || got.Hunks[0].NewStart != 1 {
		t.Errorf("starts = %d/%d", got.Hunks[0].OldStart, got.Hunks[0].NewStart)
	}
	if got.Hunks[0].OldLines != 0 || got.Hunks[0].NewLines != 1 {
		t.Errorf("counts = %d/%d", got.Hunks[0].OldLines, got.Hunks[0].NewLines)
	}
}

// TestSplitLineAndColumn pins the suffix rules editors and grep print.
func TestSplitLineAndColumn(t *testing.T) {
	tests := []struct {
		link string
		path string
		line int
	}{
		{"main.go", "main.go", 0},
		{"main.go:12", "main.go", 12},
		{"src/main.go:12:3", "src/main.go", 12},
		{"/tmp/a:b.go", "/tmp/a:b.go", 0},
	}
	for _, tc := range tests {
		path, line := splitLineAndColumn(tc.link)
		if path != tc.path || line != tc.line {
			t.Errorf("%q = %q/%d, want %q/%d", tc.link, path, line, tc.path, tc.line)
		}
	}
}

func TestDiffControlsFollowClicks(tst *testing.T) {
	settingsTestHome(tst)
	for _, preview := range []bool{false, true} {
		a := &App{palette: Light(), diffTitle: "demo.txt", diffPending: true}
		tt := ui.NewTester(func() { ui.Column().Children(func() { a.diffViewCore(preview) }); a.desktopActionSheetOverlay() }, 1200, 600)
		tt.Frame()
		a.diffPending = false
		a.diffErr = "fixture read failed"
		tt.Frame()
		if !tt.HasText(a.diffErr) {
			tst.Fatalf("stale loading view: %v", tt.Texts())
		}
		a.diffErr = ""
		one := 1
		a.diff = &protocol.GitDiffPatch{Path: a.diffTitle, Hunks: []protocol.GitDiffHunk{{OldStart: &one, NewStart: &one, Lines: []protocol.GitDiffLine{{Kind: protocol.GitDiffRemoved, Text: "-old"}, {Kind: protocol.GitDiffAdded, Text: "+new"}}}}}
		tt.Frame()
		click := func(label string) {
			tst.Helper()
			if err := tt.Click(label); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
		}
		click(t("并排显示（点击切换为统一）", "Side by side (click for unified)"))
		if preview {
			click(t("差异选项", "Diff options"))
		}
		click(t("换行", "Wrap lines"))
		if a.diffState.Layout != editor.DiffUnified || !a.diffState.Wrap {
			tst.Fatal("viewer retained old layout or wrap")
		}
		a.diffNotice = "fixture notice"
		tt.Frame()
		if !tt.HasText(a.diffNotice) {
			tst.Fatal("notice did not appear")
		}
	}
}
