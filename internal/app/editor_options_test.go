package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// TestEditorFontReadsSettings reads the editor group the way settings.json
// stores it: numbers from disk arrive as json.Number, numbers patched in from a
// form as float64, and both must read the same.
func TestEditorFontReadsSettings(t *testing.T) {
	for name, size := range map[string]any{"json.Number": json.Number("15"), "float64": float64(15)} {
		t.Run(name, func(t *testing.T) {
			state := &App{settingsValues: map[string]any{"editor": map[string]any{
				"fontName":   "JetBrains Mono",
				"fontSize":   size,
				"lineHeight": float64(1.8),
				"tabSize":    json.Number("2"),
			}}}
			font := state.editorFont()
			if font.Family != "JetBrains Mono" {
				t.Errorf("editorFont().Family = %q, want JetBrains Mono", font.Family)
			}
			if font.Size != 15 {
				t.Errorf("editorFont().Size = %v, want 15", font.Size)
			}
			if got := state.editorLineHeight(); got != float32(1.8) {
				t.Errorf("editorLineHeight() = %v, want 1.8", got)
			}
			if got := state.editorTabSize(); got != 2 {
				t.Errorf("editorTabSize() = %d, want 2", got)
			}
		})
	}
}

// TestEditorDefaults pins the contract's defaults: an absent editor group reads
// as the editor's own defaults, never as zero values.
func TestEditorDefaults(t *testing.T) {
	state := &App{}
	font := state.editorFont()
	if font.Family != defaultMonoFamily() {
		t.Errorf("editorFont().Family = %q, want the design stack's %q", font.Family, defaultMonoFamily())
	}
	if font.Size != 13 {
		t.Errorf("editorFont().Size = %v, want 13", font.Size)
	}
	if got := state.editorLineHeight(); got != float32(1.5) {
		t.Errorf("editorLineHeight() = %v, want 1.5", got)
	}
	if got := state.editorTabSize(); got != 0 {
		t.Errorf("editorTabSize() = %d, want 0", got)
	}
	if got := state.editorLineNumbers(); got != editor.LineNumbersOn {
		t.Errorf("editorLineNumbers() = %v, want LineNumbersOn", got)
	}
	if got := state.editorCursorShape(); got != editor.CursorBar {
		t.Errorf("editorCursorShape() = %v, want CursorBar", got)
	}
	if got := state.editorWhitespace(); got != editor.WhitespaceSelection {
		t.Errorf("editorWhitespace() = %v, want WhitespaceSelection", got)
	}
	if !state.editorAutosave() {
		t.Error("editorAutosave() = false by default, want true")
	}
	ed := &editor.State{}
	state.applyEditorOptions(ed)
	if ed.NoActiveLine || ed.NoAutoClose || ed.NoIndentGuides {
		t.Errorf("defaults turned off what should show: NoActiveLine=%v NoAutoClose=%v NoIndentGuides=%v",
			ed.NoActiveLine, ed.NoAutoClose, ed.NoIndentGuides)
	}
}

// TestEditorEnumSettings maps every stored spelling onto the editor's own
// enums, and falls back on the editor's default for anything unknown.
func TestEditorEnumSettings(t *testing.T) {
	lineNumbers := map[string]editor.LineNumbers{
		"on": editor.LineNumbersOn, "relative": editor.LineNumbersRelative, "off": editor.LineNumbersOff,
		"": editor.LineNumbersOn, "weird": editor.LineNumbersOn,
	}
	for value, want := range lineNumbers {
		state := &App{settingsValues: map[string]any{"editor": map[string]any{"lineNumbers": value}}}
		if got := state.editorLineNumbers(); got != want {
			t.Errorf("lineNumbers %q = %v, want %v", value, got, want)
		}
	}
	cursors := map[string]editor.CursorShape{
		"bar": editor.CursorBar, "block": editor.CursorBlock, "underline": editor.CursorUnderline,
		"": editor.CursorBar, "caret": editor.CursorBar,
	}
	for value, want := range cursors {
		state := &App{settingsValues: map[string]any{"editor": map[string]any{"cursorStyle": value}}}
		if got := state.editorCursorShape(); got != want {
			t.Errorf("cursorStyle %q = %v, want %v", value, got, want)
		}
	}
	whitespace := map[string]editor.Whitespace{
		"none": editor.WhitespaceNone, "selection": editor.WhitespaceSelection, "all": editor.WhitespaceAll,
		"": editor.WhitespaceSelection, "trailing": editor.WhitespaceSelection,
	}
	for value, want := range whitespace {
		state := &App{settingsValues: map[string]any{"editor": map[string]any{"showWhitespace": value}}}
		if got := state.editorWhitespace(); got != want {
			t.Errorf("showWhitespace %q = %v, want %v", value, got, want)
		}
	}
}

// TestApplyEditorOptions copies the whole editor group onto a reader state. The
// three displayed-by-default features are stored as what to show, so the state's
// inverted "No" switches have to come out the other way round.
func TestApplyEditorOptions(t *testing.T) {
	state := &App{settingsValues: map[string]any{"editor": map[string]any{
		"fontName":            "Menlo",
		"fontSize":            json.Number("16"),
		"lineHeight":          float64(1.9),
		"tabSize":             json.Number("8"),
		"lineNumbers":         "relative",
		"cursorStyle":         "block",
		"showWhitespace":      "all",
		"highlightActiveLine": false,
		"autoCloseBrackets":   false,
		"indentGuides":        false,
	}}}
	ed := &editor.State{SoftWrap: true}
	state.applyEditorOptions(ed)
	if ed.Font.Family != "Menlo" || ed.Font.Size != 16 {
		t.Errorf("Font = %+v, want Menlo at 16", ed.Font)
	}
	if ed.LineHeight != float32(1.9) {
		t.Errorf("LineHeight = %v, want 1.9", ed.LineHeight)
	}
	if ed.TabSize != 8 {
		t.Errorf("TabSize = %d, want 8", ed.TabSize)
	}
	if ed.LineNumbers != editor.LineNumbersRelative {
		t.Errorf("LineNumbers = %v, want relative", ed.LineNumbers)
	}
	if ed.CursorShape != editor.CursorBlock {
		t.Errorf("CursorShape = %v, want block", ed.CursorShape)
	}
	if ed.Whitespace != editor.WhitespaceAll {
		t.Errorf("Whitespace = %v, want all", ed.Whitespace)
	}
	if !ed.NoActiveLine {
		t.Error("highlightActiveLine false did not set NoActiveLine")
	}
	if !ed.NoAutoClose {
		t.Error("autoCloseBrackets false did not set NoAutoClose")
	}
	if !ed.NoIndentGuides {
		t.Error("indentGuides false did not set NoIndentGuides")
	}
	// SoftWrap belongs to the reader's header, not to this function.
	if !ed.SoftWrap {
		t.Error("applyEditorOptions cleared the reader's own SoftWrap")
	}
}

// TestEditorAutosaveSetting proves the reader's autosave switch reads the
// setting, and that a switched-off reader starts no save timer.
func TestEditorAutosaveSetting(t *testing.T) {
	state := &App{settingsValues: map[string]any{"editor": map[string]any{"autosave": false}}}
	if state.editorAutosave() {
		t.Error("editorAutosave() = true, want false")
	}
	state.previewPath = "note.md"
	reader := &editor.State{Buffer: editor.NewBuffer("old")}
	state.reader, state.readerPath = reader, "note.md"
	state.readerSaved = reader.Buffer.Version()
	reader.Buffer.Set("new text")
	state.autosavePreview()
	if !state.readerDirtyAt.IsZero() {
		t.Fatal("autosave is off, but a dirty buffer started the save timer")
	}
}

// TestSyncReaderWrap checks the soft-wrap handshake: the setting seeds the
// reader's header toggle, a later change in the settings page is followed, and a
// toggle made in the header is not undone by the next frame.
func TestSyncReaderWrap(t *testing.T) {
	store := settings.Open(filepath.Join(t.TempDir(), "settings.json"))
	state := &App{settingsStore: store}
	setWrap := func(wrap bool) {
		t.Helper()
		if _, err := store.Patch(map[string]any{"editor": map[string]any{"softWrap": wrap}}); err != nil {
			t.Fatalf("patch softWrap %v: %v", wrap, err)
		}
		doc, err := store.Load()
		if err != nil {
			t.Fatalf("load settings: %v", err)
		}
		state.settingsValues = doc.Values
	}

	setWrap(true)
	state.syncReaderWrap()
	if !state.readerWrap {
		t.Fatal("the stored softWrap true did not seed the reader")
	}
	if !state.readerWrapSetting || !state.readerWrapSeeded {
		t.Fatal("syncReaderWrap did not record the value it adopted")
	}

	// The settings page turns it off while a file is open: the reader follows.
	setWrap(false)
	state.syncReaderWrap()
	if state.readerWrap {
		t.Fatal("the reader kept wrapping after the setting was turned off")
	}

	// The header toggles it on and writes the setting itself: syncing must not
	// undo that toggle on the next frame.
	state.toggleReaderWrap()
	if !state.readerWrap {
		t.Fatal("toggleReaderWrap did not turn wrapping on")
	}
	setWrap(true)
	state.syncReaderWrap()
	if !state.readerWrap {
		t.Fatal("syncing undid the header's toggle")
	}
}

// TestPreviewEditorAppliesEditorSettings builds the reader the way the window
// does, from App state alone, and checks the editor group reaches it. A later
// settings change applies to the state already on screen instead of building a
// second one, so the scroll position and the caret survive the change.
func TestPreviewEditorAppliesEditorSettings(t *testing.T) {
	state := &App{
		palette:     Light(),
		preview:     files.Text{Text: "package main\n\nfunc main() {}\n", Lines: 3},
		previewPath: "main.go",
		settingsValues: map[string]any{"editor": map[string]any{
			"fontName":            "Menlo",
			"fontSize":            json.Number("16"),
			"lineHeight":          float64(1.8),
			"tabSize":             json.Number("2"),
			"softWrap":            true,
			"lineNumbers":         "relative",
			"cursorStyle":         "underline",
			"showWhitespace":      "none",
			"highlightActiveLine": false,
			"autoCloseBrackets":   false,
			"indentGuides":        false,
		}},
	}
	ed := state.previewEditor()
	if ed == nil {
		t.Fatal("previewEditor returned nil")
	}
	if ed.Font.Family != "Menlo" || ed.Font.Size != 16 {
		t.Errorf("reader Font = %+v, want Menlo at 16", ed.Font)
	}
	if ed.LineHeight != float32(1.8) {
		t.Errorf("reader LineHeight = %v, want 1.8", ed.LineHeight)
	}
	if ed.TabSize != 2 {
		t.Errorf("reader TabSize = %d, want 2", ed.TabSize)
	}
	if !ed.SoftWrap {
		t.Error("the stored softWrap did not reach the reader")
	}
	if ed.LineNumbers != editor.LineNumbersRelative {
		t.Errorf("reader LineNumbers = %v, want relative", ed.LineNumbers)
	}
	if ed.CursorShape != editor.CursorUnderline {
		t.Errorf("reader CursorShape = %v, want underline", ed.CursorShape)
	}
	if ed.Whitespace != editor.WhitespaceNone {
		t.Errorf("reader Whitespace = %v, want none", ed.Whitespace)
	}
	if !ed.NoActiveLine || !ed.NoAutoClose || !ed.NoIndentGuides {
		t.Errorf("reader options: NoActiveLine=%v NoAutoClose=%v NoIndentGuides=%v, want all true",
			ed.NoActiveLine, ed.NoAutoClose, ed.NoIndentGuides)
	}

	// The settings page changes the size while the same file is open.
	state.settingsValues = map[string]any{"editor": map[string]any{
		"fontSize":   json.Number("18"),
		"lineHeight": float64(1.8),
		"tabSize":    json.Number("2"),
		"softWrap":   true,
	}}
	again := state.previewEditor()
	if again != ed {
		t.Fatal("previewEditor built a new reader state instead of updating the open one")
	}
	if again.Font.Size != 18 {
		t.Errorf("reader Font.Size = %v after the setting changed, want 18", again.Font.Size)
	}
}
