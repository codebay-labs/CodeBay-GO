package lspapi

import (
	"fmt"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// lspConfig is the part of settings.json the language server manager owns: the
// user's custom servers and per-language overrides.
type lspConfig struct {
	servers   []*lsp.ServerSpec
	languages map[string]lsp.LanguageSettings
}

// parseSettingsConfig reads the lsp subtree out of a settings document. Rows
// without a command or an extension are dropped, matching what the settings
// page writes.
func parseSettingsConfig(values map[string]any) lspConfig {
	cfg := lspConfig{languages: map[string]lsp.LanguageSettings{}}
	root, _ := values["lsp"].(map[string]any)
	if root == nil {
		return cfg
	}
	if rows, ok := root["servers"].([]any); ok {
		for _, item := range rows {
			object, ok := item.(map[string]any)
			if !ok {
				continue
			}
			setting := protocol.LSPServerSetting{
				ID:         strings.TrimSpace(anyString(object["id"])),
				Name:       strings.TrimSpace(anyString(object["name"])),
				Command:    strings.TrimSpace(anyString(object["command"])),
				Args:       anyStrings(object["args"]),
				Extensions: normalizeExtensions(anyStrings(object["extensions"])),
				LanguageID: strings.TrimSpace(anyString(object["languageId"])),
			}
			spec, err := specFromSetting(setting)
			if err != nil {
				continue
			}
			cfg.servers = append(cfg.servers, spec)
		}
	}
	if raw, ok := root["languages"].(map[string]any); ok {
		for key, item := range raw {
			object, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name := strings.TrimSpace(key)
			if name == "" {
				continue
			}
			cfg.languages[name] = lsp.LanguageSettings{
				Server:        strings.TrimSpace(anyString(object["server"])),
				Command:       strings.TrimSpace(anyString(object["command"])),
				Args:          anyStrings(object["args"]),
				Env:           validEnv(anyStrings(object["env"])),
				Formatter:     strings.TrimSpace(anyString(object["formatter"])),
				FormatCommand: strings.TrimSpace(anyString(object["formatCommand"])),
			}
		}
	}
	return cfg
}

// specFromSetting validates one custom server row and turns it into the
// resolver's spec. The defaults mirror what the settings page produced: the
// first extension names the language, and the id is derived from extension and
// command when absent.
func specFromSetting(setting protocol.LSPServerSetting) (*lsp.ServerSpec, error) {
	command := strings.TrimSpace(setting.Command)
	if command == "" {
		return nil, fmt.Errorf("custom language server needs a command")
	}
	extensions := normalizeExtensions(setting.Extensions)
	if len(extensions) == 0 {
		return nil, fmt.Errorf("custom language server needs at least one file extension")
	}
	name := strings.TrimSpace(setting.Name)
	if name == "" {
		name = command
	}
	languageID := strings.TrimSpace(setting.LanguageID)
	if languageID == "" {
		languageID = strings.TrimPrefix(extensions[0], ".")
	}
	id := strings.TrimSpace(setting.ID)
	if id == "" {
		id = "custom-" + strings.TrimPrefix(extensions[0], ".") + "-" + command
	}
	return &lsp.ServerSpec{
		ID:          id,
		Name:        name,
		Command:     command,
		Args:        append([]string(nil), setting.Args...),
		Extensions:  extensions,
		LanguageID:  languageID,
		RootMarkers: []string{".git"},
	}, nil
}

// normalizeServerSettings validates and normalizes rows received over RPC and
// returns both the specs to run and the settings shape to persist.
func normalizeServerSettings(rows []protocol.LSPServerSetting) ([]*lsp.ServerSpec, []protocol.LSPServerSetting, error) {
	if len(rows) > maxCustomServers {
		return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("too many custom language servers (max %d)", maxCustomServers), nil)
	}
	specs := make([]*lsp.ServerSpec, 0, len(rows))
	normalized := make([]protocol.LSPServerSetting, 0, len(rows))
	seenIDs := map[string]bool{}
	for index, row := range rows {
		if len(row.Command) > maxSettingText || len(row.Name) > maxSettingText || len(row.ID) > maxSettingText || len(row.LanguageID) > maxSettingText {
			return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("custom language server %d has a field that is too long", index), nil)
		}
		if len(row.Args) > maxSettingList || len(row.Extensions) > maxSettingList {
			return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("custom language server %d has too many arguments or extensions", index), nil)
		}
		for _, arg := range row.Args {
			if len(arg) > maxSettingText {
				return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("custom language server %d has an argument that is too long", index), nil)
			}
		}
		spec, err := specFromSetting(row)
		if err != nil {
			return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("custom language server %d: %v", index, err), nil)
		}
		if seenIDs[spec.ID] {
			return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("duplicate custom language server id %q", spec.ID), nil)
		}
		seenIDs[spec.ID] = true
		specs = append(specs, spec)
		normalized = append(normalized, protocol.LSPServerSetting{
			ID:         spec.ID,
			Name:       spec.Name,
			Command:    spec.Command,
			Args:       append([]string(nil), spec.Args...),
			Extensions: append([]string(nil), spec.Extensions...),
			LanguageID: spec.LanguageID,
		})
	}
	return specs, normalized, nil
}

// normalizeLanguageSettings validates per-language overrides. Empty fields
// mean "as shipped", so an empty block is kept as-is and only sanitized.
func normalizeLanguageSettings(input map[string]protocol.LSPLanguageSettings) (map[string]lsp.LanguageSettings, map[string]protocol.LSPLanguageSettings, error) {
	if len(input) > maxLanguageSettings {
		return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("too many language overrides (max %d)", maxLanguageSettings), nil)
	}
	settings := make(map[string]lsp.LanguageSettings, len(input))
	persisted := make(map[string]protocol.LSPLanguageSettings, len(input))
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := input[key]
		name := strings.TrimSpace(key)
		if name == "" || len(name) > maxSettingText {
			return nil, nil, codedError(protocol.CodeInvalidParams, "language override key is empty or too long", nil)
		}
		if len(value.Args) > maxSettingList || len(value.Env) > maxSettingList {
			return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("language %q has too many arguments or environment entries", name), nil)
		}
		for _, entry := range value.Env {
			if !validEnvEntry(entry) {
				return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("language %q has an invalid environment entry %q (want NAME=VALUE)", name, entry), nil)
			}
		}
		if len(value.Command) > maxSettingText || len(value.FormatCommand) > maxSettingText || len(value.Server) > maxSettingText || len(value.Formatter) > maxSettingText {
			return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("language %q has a field that is too long", name), nil)
		}
		if !validServerChoice(value.Server) {
			return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("language %q has an invalid server selector %q", name, value.Server), nil)
		}
		for _, arg := range value.Args {
			if len(arg) > maxSettingText {
				return nil, nil, codedError(protocol.CodeInvalidParams, fmt.Sprintf("language %q has an argument that is too long", name), nil)
			}
		}
		clean := protocol.LSPLanguageSettings{
			Server:        strings.TrimSpace(value.Server),
			Command:       strings.TrimSpace(value.Command),
			Args:          append([]string(nil), value.Args...),
			Env:           validEnv(value.Env),
			Formatter:     strings.TrimSpace(value.Formatter),
			FormatCommand: strings.TrimSpace(value.FormatCommand),
		}
		settings[name] = lsp.LanguageSettings{
			Server:        clean.Server,
			Command:       clean.Command,
			Args:          clean.Args,
			Env:           clean.Env,
			Formatter:     clean.Formatter,
			FormatCommand: clean.FormatCommand,
		}
		persisted[name] = clean
	}
	return settings, persisted, nil
}

// settingsFromLanguageSettings converts resolved settings back to the DTO the
// settings page edits.
func settingsFromLanguageSettings(settings lsp.LanguageSettings) protocol.LSPLanguageSettings {
	return protocol.LSPLanguageSettings{
		Server:        settings.Server,
		Command:       settings.Command,
		Args:          append([]string(nil), settings.Args...),
		Env:           append([]string(nil), settings.Env...),
		Formatter:     settings.Formatter,
		FormatCommand: settings.FormatCommand,
	}
}

func normalizeExtensions(list []string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, item := range list {
		ext := strings.ToLower(strings.TrimSpace(item))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if seen[ext] {
			continue
		}
		seen[ext] = true
		out = append(out, ext)
	}
	return out
}

var validEnvName = func(name string) bool {
	if name == "" {
		return false
	}
	for index, r := range name {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '_':
		case index > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// validServerChoice reports whether a per-language server selector is usable:
// empty (as shipped), "auto", "none", or a whitespace-free server id.
func validServerChoice(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed == "auto" || trimmed == "none" {
		return true
	}
	for _, r := range trimmed {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validEnvEntry(entry string) bool {
	name, _, ok := strings.Cut(entry, "=")
	return ok && validEnvName(strings.TrimSpace(name))
}

func validEnv(list []string) []string {
	out := make([]string, 0, len(list))
	for _, entry := range list {
		if validEnvEntry(entry) {
			out = append(out, entry)
		}
	}
	return out
}

func anyString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func anyStrings(value any) []string {
	switch list := value.(type) {
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	case []string:
		return append([]string(nil), list...)
	default:
		return nil
	}
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func equalExecutables(left, right lsp.Executable) bool {
	return left.Command == right.Command && equalStrings(left.Args, right.Args) && equalStrings(left.Env, right.Env)
}
