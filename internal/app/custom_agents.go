package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentadapters"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// customAgent is one user-defined agent, as settings.json stores it. The fields
// it does not need are left out of the struct rather than carried around.
type customAgent struct {
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	SymbolName          string          `json:"symbolName,omitempty"`
	AccentHex           string          `json:"accentHex,omitempty"`
	Summary             string          `json:"summary,omitempty"`
	ExecutableName      string          `json:"executableName,omitempty"`
	NewSessionArguments []string        `json:"newSessionArguments,omitempty"`
	ResumeArguments     []string        `json:"resumeArguments,omitempty"`
	SessionsDirectory   string          `json:"sessionsDirectory,omitempty"`
	Scope               string          `json:"scope,omitempty"`
	WatchDirectories    []string        `json:"watchDirectories,omitempty"`
	HomepageURL         string          `json:"homepageURL,omitempty"`
	FileExtensions      []string        `json:"fileExtensions,omitempty"`
	IDFields            []string        `json:"idFields,omitempty"`
	TitleFields         []string        `json:"titleFields,omitempty"`
	SQLite              json.RawMessage `json:"sqlite,omitempty"`
}

// customAgentKind is the AgentKind raw value a definition gets.
func customAgentKind(id string) string { return "custom:" + id }

// customAgents reads the definitions out of the settings tree.
func (a *App) customAgents() []customAgent {
	raw, _ := a.settingsValues["customAgents"].([]any)
	out := make([]customAgent, 0, len(raw))
	for _, item := range raw {
		encoded, err := json.Marshal(item)
		if err != nil {
			continue
		}
		var definition customAgent
		if err := json.Unmarshal(encoded, &definition); err != nil || definition.ID == "" {
			continue
		}
		out = append(out, definition)
	}
	return out
}

// customAgentFor finds a definition by id.
func (a *App) customAgentFor(id string) (customAgent, bool) {
	for _, definition := range a.customAgents() {
		if definition.ID == id {
			return definition, true
		}
	}
	return customAgent{}, false
}

// scanDefinitions hands the scanner the definitions it cannot know by itself.
func (a *App) scanDefinitions() []agentadapters.CustomAgentDefinition {
	definitions := a.customAgents()
	out := make([]agentadapters.CustomAgentDefinition, 0, len(definitions))
	for _, definition := range definitions {
		out = append(out, agentadapters.CustomAgentDefinition{
			ID:                definition.ID,
			Name:              definition.Name,
			SessionsDirectory: definition.SessionsDirectory,
			Scope:             agentadapters.CustomScope(definition.Scope),
			WatchDirectories:  definition.WatchDirectories,
			FileExtensions:    definition.FileExtensions,
			IDFields:          definition.IDFields,
			TitleFields:       definition.TitleFields,
		})
	}
	return out
}

// launchAgent resolves a kind to a built-in agent or a custom definition.
func (a *App) launchAgent(kind string) (launch.Agent, error) {
	if id, ok := strings.CutPrefix(kind, "custom:"); ok {
		definition, found := a.customAgentFor(id)
		if !found {
			return launch.Agent{}, fmt.Errorf(t("自定义 Agent %q 不存在", "Custom agent %q does not exist"), id)
		}
		template := launch.Template{
			Executable:      definition.ExecutableName,
			NewArguments:    definition.NewSessionArguments,
			ResumeArguments: definition.ResumeArguments,
		}
		if template.Executable == "" {
			return launch.Agent{}, fmt.Errorf(t("自定义 Agent %q 没有配置可执行文件", "Custom agent %q has no executable configured"), definition.Name)
		}
		return launch.CustomAgent(launch.Kind(customAgentKind(id)), definition.Name, template), nil
	}
	return launch.Builtin(launch.Kind(kind))
}

// saveCustomAgent writes one definition into settings.json, replacing a
// definition of the same id: a re-install keeps the sessions it already found.
func (a *App) saveCustomAgent(definition customAgent) error {
	encoded, err := json.Marshal(definition)
	if err != nil {
		return err
	}
	var object map[string]any
	if err := json.Unmarshal(encoded, &object); err != nil {
		return err
	}
	current, _ := a.settingsValues["customAgents"].([]any)
	list := make([]any, 0, len(current)+1)
	replaced := false
	for _, item := range current {
		if existing, ok := item.(map[string]any); ok {
			id, _ := existing["id"].(string)
			if id == definition.ID {
				if !replaced {
					list = append(list, object)
					replaced = true
				}
				continue
			}
		}
		list = append(list, item)
	}
	if !replaced {
		list = append(list, object)
	}
	return a.saveSetting([]string{"customAgents"}, list)
}

// accentOf reads a definition's hex accent, falling back to the brand blue the
// Swift editor offers first.
func (d customAgent) accentOf() ui.Color {
	cleaned := strings.TrimPrefix(strings.TrimSpace(d.AccentHex), "#")
	if len(cleaned) == 6 {
		var value uint32
		if _, err := fmt.Sscanf(cleaned, "%06x", &value); err == nil {
			return hex(value)
		}
	}
	return hex(0x3B82F6)
}

// customAgentDefs reads the definitions out of a settings tree, for callers that
// have the values but no App.
func customAgentDefs(values map[string]any) []customAgent {
	raw, _ := values["customAgents"].([]any)
	out := make([]customAgent, 0, len(raw))
	for _, item := range raw {
		encoded, err := json.Marshal(item)
		if err != nil {
			continue
		}
		var definition customAgent
		if err := json.Unmarshal(encoded, &definition); err != nil || definition.ID == "" {
			continue
		}
		out = append(out, definition)
	}
	return out
}

// slugForAgent is the id a new definition gets from its name.
func slugForAgent(name string) string {
	var out strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
			lastDash = false
		case !lastDash:
			out.WriteByte('-')
			lastDash = true
		}
	}
	if slug := strings.Trim(out.String(), "-"); slug != "" {
		return slug
	}
	return "agent"
}
