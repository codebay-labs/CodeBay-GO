package app

import (
	"strings"

	"github.com/egoist/mygo/ui/editor"
)

// editorFont is the font the reader and the diff viewer draw with: the family
// settings.json names, or the design stack's first installed family when the
// key is empty, and its size. The stack is the terminal's, so the two surfaces
// open in the same face.
func (a *App) editorFont() editor.Font {
	family := strings.TrimSpace(settingsString(a.settingsValues, "editor", "fontName"))
	if family == "" {
		family = defaultMonoFamily()
	}
	return editor.Font{
		Family: family,
		Size:   float32(settingsFloat(a.settingsValues, 13, "editor", "fontSize")),
	}
}

// editorLineHeight is the height of the editor's lines, as a multiple of the
// font's size.
func (a *App) editorLineHeight() float32 {
	return float32(settingsFloat(a.settingsValues, 1.5, "editor", "lineHeight"))
}

// editorTabSize is how many columns a tab and a level of indentation take: 0
// leaves it to the language, as the editor does.
func (a *App) editorTabSize() int {
	return settingsInt(a.settingsValues, 0, "editor", "tabSize")
}

// editorLineNumbers maps the stored gutter mode onto the editor's; an absent or
// unknown value numbers lines absolutely, the editor's own default.
func (a *App) editorLineNumbers() editor.LineNumbers {
	switch settingsString(a.settingsValues, "editor", "lineNumbers") {
	case "relative":
		return editor.LineNumbersRelative
	case "off":
		return editor.LineNumbersOff
	}
	return editor.LineNumbersOn
}

// editorCursorShape maps the stored caret shape onto the editor's; an absent or
// unknown value is the bar the editor draws by default.
func (a *App) editorCursorShape() editor.CursorShape {
	switch settingsString(a.settingsValues, "editor", "cursorStyle") {
	case "block":
		return editor.CursorBlock
	case "underline":
		return editor.CursorUnderline
	}
	return editor.CursorBar
}

// editorWhitespace maps where spaces and tabs show; an absent or unknown value
// shows them within selections, the editor's own default.
func (a *App) editorWhitespace() editor.Whitespace {
	switch settingsString(a.settingsValues, "editor", "showWhitespace") {
	case "none":
		return editor.WhitespaceNone
	case "all":
		return editor.WhitespaceAll
	}
	return editor.WhitespaceSelection
}

// applyEditorOptions copies the editor group of settings.json onto a reader
// state. The stored settings name what to show, while the state turns the
// editor's defaults off, so the two "no" switches are inverted here. SoftWrap
// is the reader's own state — its header toggles it — and is left to the caller.
func (a *App) applyEditorOptions(state *editor.State) {
	state.Font = a.editorFont()
	state.LineHeight = a.editorLineHeight()
	state.TabSize = a.editorTabSize()
	state.LineNumbers = a.editorLineNumbers()
	state.CursorShape = a.editorCursorShape()
	state.Whitespace = a.editorWhitespace()
	state.NoActiveLine = !settingsBool(a.settingsValues, true, "editor", "highlightActiveLine")
	state.NoAutoClose = !settingsBool(a.settingsValues, true, "editor", "autoCloseBrackets")
	state.NoIndentGuides = !settingsBool(a.settingsValues, true, "editor", "indentGuides")
	// Language servers answer in Markdown; the card sets it as IDEA's
	// Quick Documentation does.
	state.RenderHover = a.ideaHover
}

// editorAutosave reports whether the reader saves its edits once typing stops;
// ⌘S saves whatever the setting says.
func (a *App) editorAutosave() bool {
	return settingsBool(a.settingsValues, true, "editor", "autosave")
}

// editorLSP reports whether the reader may start language servers for the
// files it opens.
func (a *App) editorLSP() bool {
	return settingsBool(a.settingsValues, true, "editor", "lsp")
}

// syncReaderWrap copies the stored soft-wrap choice into the reader when it
// first opens a file, and again whenever the settings page changes it. A toggle
// made in the reader's header writes the setting itself, so the two do not
// fight: readerWrapSetting is the value this last adopted.
func (a *App) syncReaderWrap() {
	wrap := settingsBool(a.settingsValues, false, "editor", "softWrap")
	if a.readerWrapSeeded && wrap == a.readerWrapSetting {
		return
	}
	a.readerWrap = wrap
	a.readerWrapSetting = wrap
	a.readerWrapSeeded = true
}

// toggleReaderWrap flips the reader's soft wrap, remembers the choice in the
// app, and writes it to settings.json so the next file opens the same way.
func (a *App) toggleReaderWrap() {
	a.readerWrap = !a.readerWrap
	if a.reader != nil {
		a.reader.SoftWrap = a.readerWrap
	}
	a.readerWrapSetting = a.readerWrap
	a.readerWrapSeeded = true
	a.persistEditorSetting([]string{"editor", "softWrap"}, a.readerWrap)
}

// persistEditorSetting writes one editor value through the settings store and
// keeps the app's copy of the tree. A missing store or a refused write must not
// take the reader down with it: the failure shows in the status bar, and the
// reader keeps the choice it already made in memory.
func (a *App) persistEditorSetting(path []string, value any) {
	if a.settingsStore == nil {
		return
	}
	doc, err := a.settingsStore.Patch(settingsPatch(path, value))
	if err != nil {
		a.err = err.Error()
		return
	}
	a.settingsValues = doc.Values
}
