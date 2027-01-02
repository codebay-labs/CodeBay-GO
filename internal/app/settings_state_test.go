package app

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/settings"
)

func TestSettingsPagesAreDistinctPages(t *testing.T) {
	if len(settingsPages) != 17 {
		t.Fatalf("pages = %d, want 17", len(settingsPages))
	}
	grouped := map[string]bool{}
	for _, group := range settingsNavigationGroups() {
		for _, key := range group.keys {
			if grouped[key] {
				t.Fatalf("duplicate navigation key %q", key)
			}
			grouped[key] = true
		}
	}
	if len(grouped) != len(settingsPages) {
		t.Fatalf("navigation groups missing pages: %v", grouped)
	}
	keys := map[string]bool{}
	titles := map[string]bool{}
	for _, page := range settingsPages {
		title := page.title()
		if page.key == "" || title == "" {
			t.Errorf("page %+v has an empty field", page)
		}
		if keys[page.key] {
			t.Errorf("duplicate page key %q", page.key)
		}
		if titles[title] {
			t.Errorf("duplicate page title %q", title)
		}
		keys[page.key] = true
		titles[title] = true
	}
}

func TestSettingsValueReadsEveryNumberKind(t *testing.T) {
	values := map[string]any{
		"fromDisk":  json.Number("13.5"),
		"asFloat":   float64(2.5),
		"asInt":     int(7),
		"asInt64":   int64(9),
		"nested":    map[string]any{"deep": json.Number("42")},
		"wrongType": "12",
		"nullValue": nil,
	}
	cases := []struct {
		name  string
		path  []string
		float float64
		wantF float64
		int   int
		wantI int
	}{
		{"json number", []string{"fromDisk"}, 0, 13.5, 0, 13},
		{"float64", []string{"asFloat"}, 0, 2.5, 0, 2},
		{"int", []string{"asInt"}, 0, 7, 0, 7},
		{"int64", []string{"asInt64"}, 0, 9, 0, 9},
		{"nested", []string{"nested", "deep"}, 0, 42, 0, 42},
		{"missing falls back", []string{"nope"}, 1.5, 1.5, 3, 3},
		{"wrong type falls back", []string{"wrongType"}, 1.5, 1.5, 3, 3},
		{"null falls back", []string{"nullValue"}, 1.5, 1.5, 3, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := settingsFloat(values, tc.float, tc.path...); got != tc.wantF {
				t.Errorf("settingsFloat = %v, want %v", got, tc.wantF)
			}
			if got := settingsInt(values, tc.int, tc.path...); got != tc.wantI {
				t.Errorf("settingsInt = %v, want %v", got, tc.wantI)
			}
		})
	}
}

func TestSettingsStringAndBool(t *testing.T) {
	values := map[string]any{
		"name":   "claude",
		"on":     true,
		"nested": map[string]any{"piece": "x"},
	}
	if got := settingsString(values, "name"); got != "claude" {
		t.Errorf("settingsString = %q", got)
	}
	if got := settingsString(values, "missing"); got != "" {
		t.Errorf("missing string = %q, want empty", got)
	}
	if got := settingsString(values, "nested", "piece"); got != "x" {
		t.Errorf("nested string = %q", got)
	}
	if !settingsBool(values, false, "on") {
		t.Error("settingsBool(on) = false")
	}
	if !settingsBool(values, true, "missing") {
		t.Error("settingsBool fell back to false, want true")
	}
	if settingsBool(values, false, "name") {
		t.Error("a string read as bool should fall back")
	}
}

func TestSettingsPatchNestsThePath(t *testing.T) {
	cases := []struct {
		name  string
		path  []string
		value any
		want  map[string]any
	}{
		{"one key", []string{"language"}, "en", map[string]any{"language": "en"}},
		{"two keys", []string{"terminal", "fontSize"}, 14.0,
			map[string]any{"terminal": map[string]any{"fontSize": 14.0}}},
		{"three keys", []string{"terminal", "themes", "light"}, "nord",
			map[string]any{"terminal": map[string]any{"themes": map[string]any{"light": "nord"}}}},
		{"nil removes", []string{"terminal", "fontName"}, nil,
			map[string]any{"terminal": map[string]any{"fontName": nil}}},
		{"empty path", nil, "x", map[string]any{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := settingsPatch(tc.path, tc.value); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("settingsPatch = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestSettingsChoiceRoundTrip(t *testing.T) {
	choices := []settingsChoice{
		{"跟随系统", ""},
		{"简体中文", "zh-Hans"},
		{"English", "en"},
	}
	if got := settingsChoiceLabels(choices); !reflect.DeepEqual(got, []string{"跟随系统", "简体中文", "English"}) {
		t.Errorf("labels = %v", got)
	}
	if got := settingsChoiceLabel(choices, ""); got != "跟随系统" {
		t.Errorf("empty value label = %q", got)
	}
	if got := settingsChoiceLabel(choices, "zh-Hans"); got != "简体中文" {
		t.Errorf("zh-Hans label = %q", got)
	}
	if got := settingsChoiceLabel(choices, "zh-Hant"); got != "zh-Hant" {
		t.Errorf("unknown value label = %q, want itself", got)
	}
	if value, ok := settingsChoiceValue(choices, "跟随系统"); !ok || value != "" {
		t.Errorf("跟随系统 = %q, %v", value, ok)
	}
	if _, ok := settingsChoiceValue(choices, "Klingon"); ok {
		t.Error("unknown label reported a value")
	}
}

func TestSettingsWithAgentFieldTouchesOneAgent(t *testing.T) {
	values := map[string]any{
		"agents": []any{
			"claudeCode", map[string]any{
				"kind": "claudeCode", "isEnabled": false,
				"extraArguments": []any{"--verbose"}, "futureKey": "kept",
			},
			"codex", map[string]any{"kind": "codex", "isEnabled": true},
		},
	}

	updated := settingsWithAgentField(values, "claudeCode", "isEnabled", true)
	if entry := settingsAgentEntry(map[string]any{"agents": updated}, "claudeCode"); entry["isEnabled"] != true {
		t.Errorf("claudeCode isEnabled = %v", entry["isEnabled"])
	}
	if entry := settingsAgentEntry(map[string]any{"agents": updated}, "codex"); entry["isEnabled"] != true {
		t.Errorf("codex was touched: %v", entry["isEnabled"])
	}
	claude := settingsAgentEntry(map[string]any{"agents": updated}, "claudeCode")
	if claude["futureKey"] != "kept" {
		t.Errorf("unknown agent key lost: %v", claude["futureKey"])
	}
	if !reflect.DeepEqual(claude["extraArguments"], []any{"--verbose"}) {
		t.Errorf("extraArguments lost: %v", claude["extraArguments"])
	}

	cleared := settingsWithAgentField(values, "claudeCode", "isEnabled", nil)
	if _, ok := settingsAgentEntry(map[string]any{"agents": cleared}, "claudeCode")["isEnabled"]; ok {
		t.Error("nil value did not remove the field")
	}

	added := settingsWithAgentField(values, "omp", "executablePath", "/opt/bin/omp")
	if entry := settingsAgentEntry(map[string]any{"agents": added}, "omp"); entry["executablePath"] != "/opt/bin/omp" {
		t.Errorf("missing agent was not appended: %v", entry)
	}
}

func TestSettingsClamp(t *testing.T) {
	cases := []struct {
		value, lo, hi, want float64
	}{
		{8, 3, 60, 8},
		{0, 3, 60, 3},
		{99, 3, 60, 60},
		{0.6, 0.1, 1, 0.6},
	}
	for _, tc := range cases {
		if got := settingsClamp(tc.value, tc.lo, tc.hi); got != tc.want {
			t.Errorf("settingsClamp(%v, %v, %v) = %v, want %v", tc.value, tc.lo, tc.hi, got, tc.want)
		}
	}
}

func TestSettingsHotkeyLabel(t *testing.T) {
	cases := []struct {
		name      string
		keyCode   int
		modifiers int
		want      string
	}{
		{"option space is the default", 49, 2048, "⌥Space"},
		{"command option", 49, 256 | 2048, "⌥⌘Space"},
		{"no modifier", 36, 0, "Return"},
		{"control shift", 36, 4096 | 512, "⌃⇧Return"},
		{"unknown key code", 7, 0, "键码 7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := settingsHotkeyLabel(tc.keyCode, tc.modifiers); got != tc.want {
				t.Errorf("settingsHotkeyLabel = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSettingsPatchesKeepUnknownKeysAndMarkers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := `{
  "schemaNote": "unknown top-level key",
  "agentOptInMigrated": true,
  "terminal": {"fontSize": 13, "clientExtension": "keep me"},
  "agents": ["claudeCode", {"kind": "claudeCode", "isEnabled": false, "clientKey": 7}]
}`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	store := settings.Open(path)
	doc, err := store.Patch(settingsPatch([]string{"terminal", "fontSize"}, 15.0))
	if err != nil {
		t.Fatalf("patch font size: %v", err)
	}
	if _, err := store.Patch(map[string]any{
		"agents": settingsWithAgentField(doc.Values, "claudeCode", "isEnabled", true),
	}); err != nil {
		t.Fatalf("patch agents: %v", err)
	}

	final, err := store.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := settingsFloat(final.Values, 0, "terminal", "fontSize"); got != 15 {
		t.Errorf("terminal.fontSize = %v, want 15", got)
	}
	if got := settingsString(final.Values, "schemaNote"); got != "unknown top-level key" {
		t.Errorf("unknown top-level key = %q", got)
	}
	if got := settingsString(final.Values, "terminal", "clientExtension"); got != "keep me" {
		t.Errorf("unknown nested key = %q", got)
	}
	if got := settingsBool(final.Values, false, "agentOptInMigrated"); !got {
		t.Error("a migration marker was touched")
	}
	entry := settingsAgentEntry(final.Values, "claudeCode")
	if entry["isEnabled"] != true {
		t.Errorf("isEnabled = %v, want true", entry["isEnabled"])
	}
	if entry["clientKey"] != float64(7) && entry["clientKey"] != json.Number("7") && entry["clientKey"] != 7 {
		t.Errorf("unknown agent key = %v", entry["clientKey"])
	}
}

// writePNG saves one rendered frame, for the throwaway harnesses that look at
// the window by eye.
func writePNG(t *testing.T, path string, img interface{ Bounds() image.Rectangle }) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img.(*image.RGBA)); err != nil {
		t.Fatal(err)
	}
}
