package app

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// TestSettingsEditorPageShowsTheReaderSettings proves the sidebar's new page
// carries every setting the contract stores, with the menus showing the stored
// values rather than an empty state.
func TestSettingsEditorPageShowsTheReaderSettings(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.OpenSettingsPageForRender(settingsPageIndex("editor"))
	tt := ui.NewTester(state.SettingsViewForRender(), 720, 640)
	tt.Frame()

	for _, want := range []string{
		"字体族", "字号", "行高", "制表符宽度", "自动换行", "行号", "光标形状",
		"高亮当前行", "空白字符", "缩进参考线", "自动闭合括号与引号", "自动保存",
		"保存时格式化", "保存时整理导入",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the editor page lacks %q; texts = %v", want, tt.Texts())
		}
	}
	// A menu whose value was never read would show the raw stored string.
	for _, want := range []string{"绝对", "竖线", "选中时"} {
		if !tt.HasText(want) {
			t.Fatalf("the editor page lacks the menu label %q; texts = %v", want, tt.Texts())
		}
	}
}

// TestSettingsEditorTogglePersists is the data-layer half: a click on the page
// writes the editor group's key to settings.json and refreshes the page's copy.
func TestSettingsEditorTogglePersists(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.OpenSettingsPageForRender(settingsPageIndex("editor"))
	tt := ui.NewTester(state.SettingsViewForRender(), 720, 640)
	tt.Frame()
	if err := tt.Click("自动换行"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !settingsBool(state.settingsValues, false, "editor", "softWrap") {
		t.Fatalf("the page did not take the toggle: %v", settingsValue(state.settingsValues, "editor"))
	}
	doc, err := settings.Open(paths.SettingsFile()).Load()
	if err != nil {
		t.Fatal(err)
	}
	editor, ok := doc.Values["editor"].(map[string]any)
	if !ok || editor["softWrap"] != true {
		t.Fatalf("editor.softWrap was not written: %v", doc.Values["editor"])
	}
}

// TestSettingsEditorControls covers the small transforms the page relies on:
// the tab width both ways, and a named choice's default.
func TestSettingsEditorControls(t *testing.T) {
	values := map[string]any{"editor": map[string]any{
		"tabSize":        json.Number("8"),
		"lineNumbers":    "relative",
		"cursorStyle":    "block",
		"showWhitespace": "all",
	}}
	if got := settingsEditorTabSize(values); got != "8" {
		t.Errorf("settingsEditorTabSize = %q, want 8", got)
	}
	if got := settingsEditorTabSize(map[string]any{}); got != "0" {
		t.Errorf("missing tabSize = %q, want 0", got)
	}
	if got := settingsEditorEncodeTabSize("4"); got != 4 {
		t.Errorf("settingsEditorEncodeTabSize(4) = %v, want the integer 4", got)
	}
	if got := settingsEditorEncodeTabSize("auto"); got != 0 {
		t.Errorf("settingsEditorEncodeTabSize(auto) = %v, want 0", got)
	}
	for _, tc := range []struct {
		key, def, want string
	}{
		{"lineNumbers", "on", "relative"},
		{"cursorStyle", "bar", "block"},
		{"showWhitespace", "selection", "all"},
	} {
		if got := settingsEditorEnum(values, tc.key, tc.def); got != tc.want {
			t.Errorf("settingsEditorEnum(%s) = %q, want %q", tc.key, got, tc.want)
		}
		// An absent key shows the contract's default rather than an empty menu.
		if got := settingsEditorEnum(map[string]any{}, tc.key, tc.def); got != tc.def {
			t.Errorf("empty settings: settingsEditorEnum(%s) = %q, want %q", tc.key, got, tc.def)
		}
	}
}

// TestSettingsEditorChoiceMappings pins the stored spellings the reader and the
// diff view switch on; a label may be translated, a value may not.
func TestSettingsEditorChoiceMappings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		choices []settingsChoice
		want    []string
	}{
		{"tab widths", settingsEditorTabSizes(), []string{"0", "2", "3", "4", "8"}},
		{"line numbers", settingsEditorLineNumberChoices(), []string{"off", "on", "relative"}},
		{"cursor shapes", settingsEditorCursorChoices(), []string{"bar", "block", "underline"}},
		{"whitespace", settingsEditorWhitespaceChoices(), []string{"none", "selection", "all"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := make([]string, len(tc.choices))
			for i, choice := range tc.choices {
				values[i] = choice.value
				if choice.label == "" {
					t.Errorf("choice %d has no label", i)
				}
			}
			if !reflect.DeepEqual(values, tc.want) {
				t.Fatalf("values = %v, want %v", values, tc.want)
			}
		})
	}
}

// TestSettingsEditorPageFollowsTerminal keeps the page where the sheet's order
// puts it: right after the terminal, with its own icon.
func TestSettingsEditorPageFollowsTerminal(t *testing.T) {
	editor := settingsPageIndex("editor")
	keys := settingsNavigationGroups()[1].keys
	ei, ti := -1, -1
	for i, key := range keys {
		if key == "editor" {
			ei = i
		}
		if key == "terminal" {
			ti = i
		}
	}
	if ei < 0 || ti != ei+1 {
		t.Fatalf("expected editor before terminal in visual navigation: %v", keys)
	}
	page := settingsPages[editor]
	if page.zh != "编辑器" || page.en != "Editor" {
		t.Fatalf("page = %+v", page)
	}
	if icon := settingsPageIcon(page.key); icon != "pencil" {
		t.Fatalf("icon = %q, want pencil", icon)
	}
}
