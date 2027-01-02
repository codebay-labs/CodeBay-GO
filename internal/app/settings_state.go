package app

import (
	"encoding/json"
	"fmt"
)

// settingsPageSpec is one entry of the settings sheet's page list.
type settingsPageSpec struct {
	key string
	zh  string
	en  string
}

// title is read per frame, so a language switch reaches the sheet's menu.
func (p settingsPageSpec) title() string { return t(p.zh, p.en) }

// settingsPageIndex is the page with key, or the first page when unknown.
func settingsPageIndex(key string) int {
	// Preserve links from older builds.
	if key == "feishu" {
		key = "im"
	}
	for i, page := range settingsPages {
		if page.key == key {
			return i
		}
	}
	return 0
}

// settingsPages is the sheet's page list, in display order.
var settingsPages = []settingsPageSpec{
	{"general", "通用", "General"},
	{"agents", "Agents", "Agents"},
	{"terminal", "终端", "Terminal"},
	{"editor", "编辑器", "Editor"},
	{"lsp", "语言服务", "Language Servers"},
	{"notifications", "通知", "Notifications"},
	{"im", "IM 设置", "IM Settings"},
	{"chat", "聊天与协作", "Chat & Collaboration"},
	{"ai", "AI", "AI"},
	{"projects", "项目", "Projects"},
	{"advanced", "高级", "Advanced"},
	{"daemon", "后台服务", "Background service"},
	{"mesh", "工作空间 Mesh", "Workspace Mesh"},
	{"pairing", "手机配对", "Phone pairing"},
	{"quota", "订阅与额度", "Subscriptions & quota"},
	{"tasks", "后台任务与日志", "Tasks & logs"},
	{"inbox", "通知中心", "Notification center"},
}

// Display ordering follows Sage Soft9. Keep stable page indices for existing
// deep links and persisted window flows while grouping the actual navigation.
type settingsNavGroup struct {
	title string
	keys  []string
}

func settingsNavigationGroups() []settingsNavGroup {
	return []settingsNavGroup{
		{t("工作空间", "Workspace"), []string{"daemon", "mesh", "pairing", "quota"}},
		{t("偏好设置", "Preferences"), []string{"general", "notifications", "im", "chat", "agents", "ai", "editor", "terminal", "lsp", "projects", "advanced"}},
		{t("运行记录", "Activity"), []string{"tasks", "inbox"}},
	}
}
func settingsDisplayTitle(page settingsPageSpec) string {
	switch page.key {
	case "general":
		return t("通用与外观", "General & appearance")
	case "notifications":
		return t("通知与提醒", "Notifications & reminders")
	case "ai":
		return t("AI 与补全", "AI & completion")
	case "projects":
		return t("项目与 Git", "Projects & Git")
	default:
		return page.title()
	}
}

// settingsValue walks path through nested objects; a missing or mistyped key
// answers nil.
func settingsValue(values map[string]any, path ...string) any {
	var current any = values
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = object[key]
	}
	return current
}

// settingsString reads a string at path, or "".
func settingsString(values map[string]any, path ...string) string {
	text, _ := settingsValue(values, path...).(string)
	return text
}

// settingsBool reads a bool at path, or def.
func settingsBool(values map[string]any, def bool, path ...string) bool {
	value, ok := settingsValue(values, path...).(bool)
	if !ok {
		return def
	}
	return value
}

// settingsFloat reads a number at path, or def. Numbers arrive as json.Number
// from disk and as Go numbers after a patch, so both read the same.
func settingsFloat(values map[string]any, def float64, path ...string) float64 {
	switch number := settingsValue(values, path...).(type) {
	case json.Number:
		if value, err := number.Float64(); err == nil {
			return value
		}
	case float64:
		return number
	case float32:
		return float64(number)
	case int:
		return float64(number)
	case int64:
		return float64(number)
	}
	return def
}

// settingsInt reads an integer at path, or def.
func settingsInt(values map[string]any, def int, path ...string) int {
	switch number := settingsValue(values, path...).(type) {
	case json.Number:
		if value, err := number.Int64(); err == nil {
			return int(value)
		}
		if value, err := number.Float64(); err == nil {
			return int(value)
		}
	case float64:
		return int(number)
	case int:
		return number
	case int64:
		return int(number)
	}
	return def
}

// settingsPatch nests value under path for Patch, which merges objects.
func settingsPatch(path []string, value any) map[string]any {
	if len(path) == 0 {
		return map[string]any{}
	}
	patch := map[string]any{path[len(path)-1]: value}
	for i := len(path) - 2; i >= 0; i-- {
		patch = map[string]any{path[i]: patch}
	}
	return patch
}

// settingsChoice is one drop-down option: the value persisted and its label.
type settingsChoice struct {
	label string
	value string
}

// settingsChoiceLabels lists the labels of choices.
func settingsChoiceLabels(choices []settingsChoice) []string {
	labels := make([]string, len(choices))
	for i, choice := range choices {
		labels[i] = choice.label
	}
	return labels
}

// settingsChoiceLabel is the label of value; an unknown value shows as itself
// so a hand-edited file is not silently relabelled.
func settingsChoiceLabel(choices []settingsChoice, value string) string {
	for _, choice := range choices {
		if choice.value == value {
			return choice.label
		}
	}
	return value
}

// settingsChoiceValue is the value the labelled choice stores.
func settingsChoiceValue(choices []settingsChoice, label string) (string, bool) {
	for _, choice := range choices {
		if choice.label == label {
			return choice.value, true
		}
	}
	return "", false
}

// settingsKeepValue is the encoder of a select whose value is written as is.
func settingsKeepValue(value string) any { return value }

// settingsAgentEntry is kind's object in the pairs-encoded agents array.
func settingsAgentEntry(values map[string]any, kind string) map[string]any {
	list, _ := values["agents"].([]any)
	for i := 0; i+1 < len(list); i += 2 {
		if name, ok := list[i].(string); ok && name == kind {
			if entry, ok := list[i+1].(map[string]any); ok {
				return entry
			}
		}
	}
	return map[string]any{}
}

// settingsWithAgentField returns the whole agents array with one agent's field
// set. Patch cannot reach inside an array, so the array is replaced; a nil
// value removes the field. Other agents and unknown keys are copied.
func settingsWithAgentField(values map[string]any, kind, field string, value any) []any {
	current, _ := values["agents"].([]any)
	out := make([]any, 0, len(current)+2)
	found := false
	for i := 0; i+1 < len(current); i += 2 {
		name, _ := current[i].(string)
		entry, _ := current[i+1].(map[string]any)
		if name == kind {
			found = true
			replaced := make(map[string]any, len(entry)+1)
			for key, item := range entry {
				replaced[key] = item
			}
			if value == nil {
				delete(replaced, field)
			} else {
				replaced[field] = value
			}
			entry = replaced
		}
		out = append(out, name, entry)
	}
	if !found {
		entry := map[string]any{"kind": kind}
		if value != nil {
			entry[field] = value
		}
		out = append(out, kind, entry)
	}
	return out
}

// settingsClamp keeps value inside lo..hi.
func settingsClamp(value, lo, hi float64) float64 {
	if value < lo {
		return lo
	}
	if value > hi {
		return hi
	}
	return value
}

// Carbon modifier bits, as settings.json stores them.
const (
	settingsModCommand = 256
	settingsModShift   = 512
	settingsModOption  = 2048
	settingsModControl = 4096
)

// settingsKeyNames names the key codes worth showing in a hotkey.
var settingsKeyNames = map[int]string{
	49: "Space", 36: "Return", 48: "Tab", 53: "Esc", 51: "Delete",
	123: "←", 124: "→", 125: "↓", 126: "↑",
}

// settingsHotkeyLabel renders a stored hotkey as the chord macOS shows.
func settingsHotkeyLabel(keyCode, modifiers int) string {
	label := ""
	if modifiers&settingsModControl != 0 {
		label += "⌃"
	}
	if modifiers&settingsModOption != 0 {
		label += "⌥"
	}
	if modifiers&settingsModShift != 0 {
		label += "⇧"
	}
	if modifiers&settingsModCommand != 0 {
		label += "⌘"
	}
	name, ok := settingsKeyNames[keyCode]
	if !ok {
		name = fmt.Sprintf("键码 %d", keyCode)
	}
	return label + name
}

// settingsTerminalThemes are the terminal palettes settings.json may name, in
// the order the Swift client lists them.
var settingsTerminalThemes = []settingsChoice{
	{"light", "light"},
	{"dark", "dark"},
	{"acrylic-dark", "acrylic-dark"},
	{"april", "april"},
	{"april-dark", "april-dark"},
	{"ayu-dark", "ayu-dark"},
	{"ayu-light", "ayu-light"},
	{"catppuccin-mocha", "catppuccin-mocha"},
	{"dracula", "dracula"},
	{"floating-card", "floating-card"},
	{"glass-dark", "glass-dark"},
	{"glass-light", "glass-light"},
	{"gruvbox-dark", "gruvbox-dark"},
	{"monokai-classic", "monokai-classic"},
	{"newsprint", "newsprint"},
	{"night", "night"},
	{"nord", "nord"},
	{"one-dark", "one-dark"},
	{"one-light", "one-light"},
	{"owl", "owl"},
	{"paper", "paper"},
	{"pink", "pink"},
	{"rose-pine", "rose-pine"},
	{"seafoam-pastel", "seafoam-pastel"},
	{"solarized-dark", "solarized-dark"},
	{"solarized-light", "solarized-light"},
	{"tokyo-night", "tokyo-night"},
}
