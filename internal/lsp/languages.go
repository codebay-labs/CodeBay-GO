package lsp

import (
	"path/filepath"
	"strings"
	"sync"
)

// LanguageSettings is what the settings page keeps for one language: which
// server serves it, how that server starts, and how its files are formatted.
// An empty field means "as shipped".
type LanguageSettings struct {
	Server        string   // "auto", a server id, or "none"
	Command       string   // executable override, empty searches PATH
	Args          []string // extra arguments, appended to the spec's own
	Env           []string // KEY=VALUE handed to the process
	Formatter     string   // "lsp", "command", or "off"
	FormatCommand string   // the command, with {file} replaced by the path
}

var (
	languageMu       sync.RWMutex
	languageSettings = map[string]LanguageSettings{}
)

// SetLanguages replaces the per-language settings. Keys are language ids, as
// ServerSpec.LanguageID spells them: "go", "python", "typescript".
func SetLanguages(settings map[string]LanguageSettings) {
	languageMu.Lock()
	defer languageMu.Unlock()
	if settings == nil {
		settings = map[string]LanguageSettings{}
	}
	languageSettings = settings
}

// SettingsForLanguage is what the user chose for a language, or the empty
// settings that mean "as shipped".
func SettingsForLanguage(language string) LanguageSettings {
	languageMu.RLock()
	defer languageMu.RUnlock()
	return languageSettings[language]
}

// SettingsForPath is SettingsForLanguage for the language that handles path.
func SettingsForPath(path string) LanguageSettings {
	return SettingsForLanguage(LanguageKeyForPath(path))
}

// LanguageKeyForPath is the language id that handles path, ignoring the server
// choice: formatting and the settings page need the language even when its
// server is switched off.
func LanguageKeyForPath(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if spec := customSpecFor(ext); spec != nil {
		return spec.LanguageID
	}
	if spec := builtinSpecFor(ext); spec != nil {
		return spec.LanguageID
	}
	return ""
}

// builtinSpecFor is the shipped server that takes ext, before any choice the
// user made.
func builtinSpecFor(ext string) *ServerSpec {
	for _, spec := range serverSpecs {
		for _, candidate := range spec.Extensions {
			if candidate == ext {
				return spec
			}
		}
	}
	return nil
}

// LanguageGroup is one language on the settings page: the servers that can
// serve it and the extensions it covers.
type LanguageGroup struct {
	Key        string
	Name       string
	Extensions []string
	Candidates []*ServerSpec // primary first, then its fallbacks
}

// Server is the candidate with id; "" and "auto" answer the primary.
func (g LanguageGroup) Server(id string) *ServerSpec {
	if len(g.Candidates) == 0 {
		return nil
	}
	if id == "" || id == "auto" {
		return g.Candidates[0]
	}
	for _, spec := range g.Candidates {
		if spec.ID == id {
			return spec
		}
	}
	return nil
}

// Groups lists the languages the shipped servers cover, in the order the page
// shows them.
func Groups() []LanguageGroup {
	groups := make([]LanguageGroup, 0, len(serverSpecs))
	index := map[string]int{}
	for _, spec := range serverSpecs {
		at, seen := index[spec.LanguageID]
		if !seen {
			at = len(groups)
			index[spec.LanguageID] = at
			groups = append(groups, LanguageGroup{Key: spec.LanguageID, Name: LanguageName(spec.LanguageID)})
		}
		for current := spec; current != nil; current = current.Fallback {
			groups[at].Candidates = append(groups[at].Candidates, current)
			groups[at].Extensions = appendUnique(groups[at].Extensions, current.Extensions)
		}
	}
	return groups
}

// GroupByKey is the group with that language id.
func GroupByKey(key string) (LanguageGroup, bool) {
	for _, group := range Groups() {
		if group.Key == key {
			return group, true
		}
	}
	return LanguageGroup{}, false
}

// LanguageName is the page title of a language id.
func LanguageName(key string) string {
	if name, ok := languageNames[key]; ok {
		return name
	}
	if key == "" {
		return ""
	}
	return strings.ToUpper(key[:1]) + key[1:]
}

// languageNames are the spellings the settings page uses for the language ids
// the servers declare.
var languageNames = map[string]string{
	"go":          "Go",
	"typescript":  "TypeScript / JavaScript",
	"python":      "Python",
	"rust":        "Rust",
	"c":           "C / C++",
	"swift":       "Swift",
	"java":        "Java",
	"csharp":      "C#",
	"ruby":        "Ruby",
	"php":         "PHP",
	"kotlin":      "Kotlin",
	"lua":         "Lua",
	"zig":         "Zig",
	"haskell":     "Haskell",
	"dart":        "Dart",
	"shellscript": "Shell",
	"yaml":        "YAML",
	"json":        "JSON",
	"html":        "HTML",
	"css":         "CSS",
	"markdown":    "Markdown",
	"vue":         "Vue",
	"svelte":      "Svelte",
	"terraform":   "Terraform",
	"toml":        "TOML",
}

// appendUnique adds the strings of extra that list does not hold yet.
func appendUnique(list, extra []string) []string {
	for _, item := range extra {
		found := false
		for _, held := range list {
			if held == item {
				found = true
				break
			}
		}
		if !found {
			list = append(list, item)
		}
	}
	return list
}
