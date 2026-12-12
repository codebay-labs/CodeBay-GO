package agentadapters

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// Registry is the adapter set a scan or a watch registration runs against.
type Registry struct {
	builtins []Adapter
	custom   []Adapter
	// SettingsFor resolves one agent's own settings; nil uses the scan-wide
	// value. Per-agent settings are what carry each agent's Enabled flag and
	// store override.
	SettingsFor func(agentsession.AgentKind) Settings
}

// NewRegistry returns the built-ins in display order. Custom definitions are
// added with AddCustom, which is what a settings file carries.
func NewRegistry() *Registry {
	return &Registry{builtins: []Adapter{
		NewClaude(),
		NewCodex(),
		NewOpenCode(),
		NewDeepSeek(),
		NewAntigravity(),
		NewOMP(),
		NewPi(),
	}}
}

// Builtins are the built-in adapters in agent display order.
func (r *Registry) Builtins() []Adapter { return append([]Adapter(nil), r.builtins...) }

// AddCustom registers one custom agent. A definition naming neither an id nor a
// name is skipped: it would resolve to the same fallback kind as every other
// incomplete one.
func (r *Registry) AddCustom(definition CustomAgentDefinition) {
	if definition.ID == "" && strings.TrimSpace(definition.Name) == "" {
		return
	}
	r.custom = append(r.custom, NewCustom(definition))
}

// Adapters is every adapter the registry scans, built-ins first.
func (r *Registry) Adapters() []Adapter {
	return append(append([]Adapter(nil), r.builtins...), r.custom...)
}

// AdapterFor resolves one kind; a custom kind resolves through its definition.
func (r *Registry) AdapterFor(kind agentsession.AgentKind) (Adapter, bool) {
	for _, adapter := range r.Adapters() {
		if adapter.Kind() == kind {
			return adapter, true
		}
	}
	return nil, false
}

// ScanResult is what one enabled agent answered for one project.
type ScanResult struct {
	Sessions []agentsession.AgentSession
	// Errors is one entry per failed adapter: a broken store must not hide the
	// sessions the working ones found.
	Errors []error
}

// Scan runs every enabled adapter over the project and its worktrees, then
// dedupes by agent, project and id, keeping the newest record.
func (r *Registry) Scan(ctx context.Context, project Project, settings Settings) (ScanResult, error) {
	if err := contextErr(ctx); err != nil {
		return ScanResult{}, err
	}
	scopes := ScanScopes(project)
	byIdentity := map[string]agentsession.AgentSession{}
	var result ScanResult

	for _, adapter := range r.Adapters() {
		agentSettings := r.settingsFor(adapter.Kind(), settings)
		if !agentSettings.IsEnabled() {
			continue
		}
		for _, scope := range scopes {
			if err := contextErr(ctx); err != nil {
				return ScanResult{}, err
			}
			found, err := adapter.Scan(ctx, scope, agentSettings)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Errorf("%s (%s): %w", scope.Path, adapter.Kind(), err))
				break
			}
			for _, session := range found {
				identity := session.StableIdentity()
				if existing, ok := byIdentity[identity]; ok && !session.LastActiveAt.After(existing.LastActiveAt) {
					continue
				}
				byIdentity[identity] = session
			}
		}
	}

	result.Sessions = make([]agentsession.AgentSession, 0, len(byIdentity))
	for _, session := range byIdentity {
		result.Sessions = append(result.Sessions, session)
	}
	sortSessions(result.Sessions)
	return result, result.Err()
}

// Err joins the per-adapter failures into one message; nil when every adapter
// answered.
func (r ScanResult) Err() error {
	if len(r.Errors) == 0 {
		return nil
	}
	messages := make([]string, 0, len(r.Errors))
	for _, err := range r.Errors {
		messages = append(messages, err.Error())
	}
	return errors.New("agentadapters: " + strings.Join(messages, "; "))
}

// WatchPaths is every enabled adapter's watch list, deduped.
func (r *Registry) WatchPaths(settings Settings) []string {
	var paths []string
	for _, adapter := range r.Adapters() {
		agentSettings := r.settingsFor(adapter.Kind(), settings)
		if !agentSettings.IsEnabled() {
			continue
		}
		paths = append(paths, adapter.WatchPaths(agentSettings)...)
	}
	return watchList(paths...)
}

// settingsFor is the agent's own settings when the registry resolves them.
func (r *Registry) settingsFor(kind agentsession.AgentKind, fallback Settings) Settings {
	if r.SettingsFor == nil {
		return fallback
	}
	return r.SettingsFor(kind)
}

// ScanScopes is the project itself plus one stand-in per worktree: the same
// project with another path, so a worktree's sessions stay filed under the
// owning project.
func ScanScopes(project Project) []Project {
	scopes := []Project{project}
	for _, worktree := range project.Worktrees {
		if worktree == "" {
			continue
		}
		scoped := project
		scoped.Path = worktree
		scopes = append(scopes, scoped)
	}
	return scopes
}
