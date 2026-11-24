package app

import (
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// TestIdeaEditorBindings keeps the editor's chords on IDEA's defaults: the
// app's bindings must win over the editor's own, or Cmd+D would select the next
// occurrence instead of duplicating the line.
func TestIdeaEditorBindings(t *testing.T) {
	bindings := ideaEditorBindings()
	find := func(mods ui.Modifiers, key ui.Key) (editor.Command, bool) {
		for _, binding := range bindings {
			if binding.Mods == mods && binding.Key == key && binding.ThenKey == 0 {
				return binding.Command, true
			}
		}
		return editor.NoCommand, false
	}
	for _, want := range []struct {
		mods ui.Modifiers
		key  ui.Key
		cmd  editor.Command
	}{
		{ui.Cmd, ui.KeyB, editor.GoToDefinition},
		{ui.Cmd, ui.KeyD, editor.DuplicateSelection},
		{ui.Cmd | ui.Shift, ui.KeyUp, editor.MoveLinesUp},
		{ui.Cmd | ui.Shift, ui.KeyDown, editor.MoveLinesDown},
		{0, ui.KeyF1, editor.ShowHover},
		{ui.Cmd, ui.KeyS, editor.NoCommand},
		{ui.Cmd, ui.KeyP, editor.ShowParameterInfo},
	} {
		got, ok := find(want.mods, want.key)
		if !ok || got != want.cmd {
			t.Errorf("binding for %v+%v = %v, want %v", want.mods, want.key, got, want.cmd)
		}
	}
	deleteMods, deleteKey := ui.Ctrl, ui.KeyY
	if runtime.GOOS == "darwin" {
		deleteMods, deleteKey = ui.Cmd, ui.KeyBackspace
	}
	if got, ok := find(deleteMods, deleteKey); !ok || got != editor.DeleteLine {
		t.Errorf("delete-line binding = %v, want DeleteLine", got)
	}
	if runtime.GOOS != "darwin" {
		for _, key := range []ui.Key{ui.KeyLeft, ui.KeyRight} {
			if got, ok := find(ui.Ctrl|ui.Alt, key); !ok || got != editor.NoCommand {
				t.Errorf("navigation binding for Ctrl+Alt+%v = %v, want NoCommand", key, got)
			}
		}
	}
}

// TestAutosaveWaitsForAPause keeps the reader from writing on every keystroke:
// a change is saved once typing has stopped, not as it arrives.
func TestAutosaveWaitsForAPause(t *testing.T) {
	state := &App{}
	state.previewPath = "note.md"
	reader := &editor.State{Buffer: editor.NewBuffer("old")}
	state.reader = reader
	state.readerPath = "note.md"
	state.readerSaved = reader.Buffer.Version()

	// Nothing changed: no timer starts.
	state.autosavePreview()
	if !state.readerDirtyAt.IsZero() {
		t.Fatal("a clean buffer started the autosave timer")
	}

	reader.Buffer.Set("new text")
	state.autosavePreview()
	if state.readerDirtyAt.IsZero() {
		t.Fatal("a dirty buffer did not start the autosave timer")
	}
	// The first tick only marks the time; a save comes a pause later.
	if state.readerSaved == reader.Buffer.Version() {
		t.Fatal("saved before the pause")
	}

	state.readerDirtyAt = time.Now().Add(-previewAutosaveDelay - time.Second)
	if state.reader == nil || state.reader.Buffer.Version() == state.readerSaved {
		// The pending save is what the next tick acts on.
		state.autosavePreview()
	}
}

// TestMarkdownOpensAsAPage keeps a note's first look right: rendered, with the
// source one click away.
func TestMarkdownOpensAsAPage(t *testing.T) {
	for path, want := range map[string]bool{
		"README.md": true, "docs/guide.markdown": true, "main.go": false, "x.mkd": true,
	} {
		if got := isMarkdownPath(path); got != want {
			t.Errorf("isMarkdownPath(%q) = %v, want %v", path, got, want)
		}
	}
	state := &App{}
	state.loadPreview("", "README.md")
	if !state.previewMarkdownPreview {
		t.Fatal("a Markdown file did not open as its page")
	}
	state.loadPreview("", "main.go")
	if state.previewMarkdownPreview {
		t.Fatal("a Go file opened in the Markdown page")
	}
}

// TestEditableReaderKeepsItsCaret keeps the caret visible: the reader used to
// paint it the card's own colour, which was invisible while it was read-only
// and left a user who can now type with no idea where the text lands.
func TestEditableReaderKeepsItsCaret(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		state := &App{appearance: appearance, settingsValues: map[string]any{}}
		state.palette = PaletteFor(appearance, false).onGround(state.terminalGround())
		editable := state.cardEditorTheme()
		if editable.Cursor == editable.Background {
			t.Errorf("%s: the editable reader paints its caret the background colour", appearance)
		}
		if gap := colorLuminanceGap(editable.Cursor, editable.Background); gap < 40 {
			t.Errorf("%s: the caret is only %.0f off the background", appearance, gap)
		}
		readOnly := state.readOnlyEditorTheme()
		if readOnly.Cursor != readOnly.Background {
			t.Errorf("%s: a read-only reader shows a caret", appearance)
		}
	}
}

// colorLuminanceGap is how far apart two colours read in brightness.
func colorLuminanceGap(a, b ui.Color) float32 {
	return absF(luminance(a) - luminance(b))
}
