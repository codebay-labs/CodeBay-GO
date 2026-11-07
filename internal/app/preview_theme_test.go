package app

import (
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

// TestReaderThemePaintsTheCard proves the reader is drawn on the column's ground
// — the terminal theme's own colour — rather than the editor's grey.
func TestReaderThemePaintsTheCard(t *testing.T) {
	state := &App{palette: Light()}
	editorState := &editor.State{}
	state.applyReaderTheme(editorState)
	if editorState.Theme == nil {
		t.Fatal("the reader has no theme")
	}
	if editorState.Theme.Background != state.terminalGround() {
		t.Fatalf("background = %v, want the column's %v", editorState.Theme.Background, state.terminalGround())
	}
}

// TestReaderHighlightMarksTheMatchedLine proves the content match leaves one
// background on that line, and none when there is no match.
func TestReaderHighlightMarksTheMatchedLine(t *testing.T) {
	state := &App{palette: Light(), previewMatchLine: 2}
	editorState := &editor.State{}
	state.applyReaderHighlight(editorState)
	if len(editorState.LineBackgrounds) != 1 {
		t.Fatalf("backgrounds = %v, want one", editorState.LineBackgrounds)
	}
	mark := editorState.LineBackgrounds[0]
	if mark.First != 2 || mark.Last != 2 {
		t.Fatalf("mark = %+v, want line 2 only", mark)
	}

	state.previewMatchLine = -1
	state.applyReaderHighlight(editorState)
	if len(editorState.LineBackgrounds) != 0 {
		t.Fatalf("backgrounds = %v, want none", editorState.LineBackgrounds)
	}
}
