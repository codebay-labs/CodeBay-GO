package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestEditorGroupHasContractDefaults pins a fresh install to the editor group
// the contract names: key spelling, type and default, all of them.
func TestEditorGroupHasContractDefaults(t *testing.T) {
	doc, err := openStore(t).Load()
	if err != nil {
		t.Fatal(err)
	}
	editor, ok := doc.Values["editor"].(map[string]any)
	if !ok {
		t.Fatalf("editor group missing: %v", doc.Values)
	}
	// An absent font name means the system's monospaced family, so it is the one
	// key with no default to fill.
	if value, present := editor["fontName"]; present {
		t.Errorf("editor.fontName was defaulted to %v, want absent", value)
	}
	want := map[string]string{
		"fontSize":            "13",
		"lineHeight":          "1.5",
		"tabSize":             "0",
		"softWrap":            "false",
		"lineNumbers":         "\"on\"",
		"cursorStyle":         "\"bar\"",
		"highlightActiveLine": "true",
		"showWhitespace":      "\"selection\"",
		"indentGuides":        "true",
		"autoCloseBrackets":   "true",
		"autosave":            "true",
	}
	for key, text := range want {
		if got := jsonText(t, editor[key]); got != text {
			t.Errorf("editor.%s = %s, want %s", key, got, text)
		}
	}
}

// TestEditorGroupFillsSwiftFileDefaults covers the file the Swift client left
// alone: loading it must add the editor group without touching what is there.
func TestEditorGroupFillsSwiftFileDefaults(t *testing.T) {
	doc, err := copyFixture(t, "swift-settings.json").Load()
	if err != nil {
		t.Fatal(err)
	}
	editor, ok := doc.Values["editor"].(map[string]any)
	if !ok {
		t.Fatalf("editor group missing: %v", doc.Values)
	}
	if got := jsonText(t, editor["fontSize"]); got != "13" {
		t.Fatalf("editor.fontSize = %s, want 13", got)
	}
	if got := jsonText(t, editor["lineHeight"]); got != "1.5" {
		t.Fatalf("editor.lineHeight = %s, want 1.5", got)
	}
	if got := jsonText(t, editor["tabSize"]); got != "0" {
		t.Fatalf("editor.tabSize = %s, want 0", got)
	}
	if editor["lineNumbers"] != "on" || editor["cursorStyle"] != "bar" || editor["showWhitespace"] != "selection" {
		t.Fatalf("editor choices = %v", editor)
	}
	if value := editor["softWrap"]; value != false {
		t.Fatalf("editor.softWrap = %v, want false", value)
	}
	if _, present := editor["fontName"]; present {
		t.Fatalf("editor.fontName was defaulted over the Swift file: %v", editor["fontName"])
	}
}

// TestEditorWrongTypesAreRejected keeps a mistyped patch out of settings.json,
// as every other known key is kept out.
func TestEditorWrongTypesAreRejected(t *testing.T) {
	for name, patch := range map[string]map[string]any{
		"editor group": {"editor": "not an object"},
		"fontSize":     {"editor": map[string]any{"fontSize": "big"}},
		"lineHeight":   {"editor": map[string]any{"lineHeight": true}},
		"tabSize":      {"editor": map[string]any{"tabSize": 1.5}},
		"softWrap":     {"editor": map[string]any{"softWrap": "yes"}},
		"autosave":     {"editor": map[string]any{"autosave": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := copyFixture(t, "swift-settings.json").Patch(patch); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

// TestEditorBadTypeInFileIsCorrupt is the disk side of the same rule: a file
// this side cannot trust is reported and left alone.
func TestEditorBadTypeInFileIsCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := "{\"editor\":{\"fontSize\":\"big\"}}"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path).Load(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v, want ErrCorrupt", err)
	}
	if got := string(readFile(t, path)); got != original {
		t.Fatalf("the corrupt file was rewritten: %s", got)
	}
}

// TestEditorUnknownKeysSurvive proves the group belongs to both clients: keys
// this side does not know keep their value in memory and on disk.
func TestEditorUnknownKeysSurvive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := "{\"editor\":{\"fontSize\":15,\"clientExtension\":\"keep me\"}}"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	store := Open(path)
	doc, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	editor := doc.Values["editor"].(map[string]any)
	if editor["clientExtension"] != "keep me" {
		t.Fatalf("unknown editor key lost on load: %v", editor)
	}
	if got := jsonText(t, editor["fontSize"]); got != "15" {
		t.Fatalf("editor.fontSize = %s, want 15", got)
	}
	if _, err := store.Patch(map[string]any{"editor": map[string]any{"lineHeight": 1.8}}); err != nil {
		t.Fatal(err)
	}
	written, err := DecodeObject(readFile(t, path))
	if err != nil {
		t.Fatal(err)
	}
	editor = written["editor"].(map[string]any)
	if editor["clientExtension"] != "keep me" {
		t.Fatalf("unknown editor key lost on write: %v", editor)
	}
	if got := jsonText(t, editor["fontSize"]); got != "15" {
		t.Fatalf("patch dropped a sibling: %v", editor)
	}
	if got := jsonText(t, editor["lineHeight"]); got != "1.8" {
		t.Fatalf("editor.lineHeight = %s, want 1.8", got)
	}
}
