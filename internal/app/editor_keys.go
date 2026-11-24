package app

import (
	"runtime"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// ideaEditorBindings are the IntelliJ IDEA code-editing chords the app adds
// to the editor. They come before the editor's Zed defaults, so the same keys
// do the thing an IDEA user's hands already know; Cmd is Control outside
// macOS.
func ideaEditorBindings() []editor.Binding {
	bindings := []editor.Binding{
		// Go to declaration, duplicate line/selection, and move the line up
		// or down without cutting it first.
		{Mods: ui.Cmd, Key: ui.KeyB, Command: editor.GoToDefinition},
		{Mods: ui.Cmd, Key: ui.KeyD, Command: editor.DuplicateSelection},
		{Mods: ui.Cmd | ui.Shift, Key: ui.KeyUp, Command: editor.MoveLinesUp},
		{Mods: ui.Cmd | ui.Shift, Key: ui.KeyDown, Command: editor.MoveLinesDown},
		// Quick documentation, as F1 in IDEA.
		{Mods: 0, Key: ui.KeyF1, Command: editor.ShowHover},
		// Keep Cmd+S for the app's save, and Cmd+P for parameter info, as
		// the editor's defaults would eat them.
		{Mods: ui.Cmd, Key: ui.KeyS, Command: editor.NoCommand},
		{Mods: ui.Cmd, Key: ui.KeyP, Command: editor.ShowParameterInfo},
	}
	if runtime.GOOS == "darwin" {
		return append(bindings, editor.Binding{Mods: ui.Cmd, Key: ui.KeyBackspace, Command: editor.DeleteLine})
	}
	// Ctrl+Alt+Left/Right are the app's back and forward outside macOS; the
	// editor's default would move by subword instead.
	return append(bindings,
		editor.Binding{Mods: ui.Ctrl, Key: ui.KeyY, Command: editor.DeleteLine},
		editor.Binding{Mods: ui.Ctrl | ui.Alt, Key: ui.KeyLeft, Command: editor.NoCommand},
		editor.Binding{Mods: ui.Ctrl | ui.Alt, Key: ui.KeyRight, Command: editor.NoCommand},
	)
}
