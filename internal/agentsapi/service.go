// Package agentsapi exposes the agent scan over the control plane: one scan
// writes through the index store, which stays the only writer of that file.
package agentsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentadapters"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers agents.* methods.
type Service struct {
	store *indexdb.Store
	now   func() time.Time
}

// New returns a service writing into store.
func New(store *indexdb.Store) *Service {
	return &Service{store: store, now: time.Now}
}

// AgentSettings is one agent's overrides, the subset a scan needs. A missing
// agent uses the adapter's default root.
type AgentSettings struct {
	Enabled        *bool    `json:"enabled,omitempty"`
	SessionsRoot   *string  `json:"sessions_root,omitempty"`
	ExecutablePath *string  `json:"executable_path,omitempty"`
	ExtraArguments []string `json:"extra_arguments,omitempty"`
}

// ScanParams is the request body of agents.scan.
type ScanParams struct {
	ProjectID string `json:"project_id"`
	// Home overrides the user directory a scan reads; empty uses this process's.
	Home        string                   `json:"home,omitempty"`
	ProjectPath string                   `json:"project_path"`
	Worktrees   []string                 `json:"worktrees,omitempty"`
	Agents      map[string]AgentSettings `json:"agents,omitempty"`
	Since       *time.Time               `json:"since,omitempty"`
	// Replace drops any rows previously indexed under ProjectID before writing
	// this scan's sessions, used when the project points at a new directory.
	Replace bool `json:"replace,omitempty"`
	// ExcludeSessionIDs lists provider session IDs owned by Channels members so
	// scans do not index them into standalone Agent session lists.
	ExcludeSessionIDs []string `json:"exclude_session_ids,omitempty"`
}

// ScanResult is what one scan found and what failed. A failed agent is listed
// separately: a scan that hides its errors leaves the user with silent gaps.
type ScanResult struct {
	Sessions int      `json:"sessions"`
	Scanned  int      `json:"scanned"`
	Errors   []string `json:"errors,omitempty"`
	SyncedAt string   `json:"synced_at"`
}

// Scan answers agents.scan: read every enabled store, then write the index.
func (s *Service) Scan(ctx context.Context, raw json.RawMessage) (any, error) {
	var p ScanParams
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if p.ProjectID == "" || p.ProjectPath == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "project_id and project_path are required")
	}

	registry := agentadapters.NewRegistry()
	registry.SettingsFor = func(kind agentsession.AgentKind) agentadapters.Settings {
		override := p.Agents[string(kind)]
		settings := agentadapters.Settings{Since: p.Since, Home: p.Home}
		settings.Enabled = override.Enabled
		if override.SessionsRoot != nil {
			settings.SessionsRoot = *override.SessionsRoot
		}
		return settings
	}

	project := agentadapters.Project{ID: p.ProjectID, Path: p.ProjectPath, Worktrees: p.Worktrees}
	result, err := registry.Scan(ctx, project, agentadapters.Settings{Since: p.Since, Home: p.Home})
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "scan: %v", err)
	}

	scannedAt := s.now()
	cleanPath := filepath.Clean(p.ProjectPath)
	prevPath, pathErr := s.store.ProjectPath(ctx, p.ProjectID)
	pathChanged := pathErr == nil && prevPath != "" && prevPath != cleanPath

	excluded := make(map[string]bool, len(p.ExcludeSessionIDs))
	for _, id := range p.ExcludeSessionIDs {
		if id = strings.TrimSpace(id); id != "" {
			excluded[id] = true
		}
	}

	byAgent := map[string][]agentsession.AgentSession{}
	kept := 0
	for _, session := range result.Sessions {
		if excluded[strings.TrimSpace(session.ID)] || channels.IsChannelSessionTitle(session.Title) {
			continue
		}
		key := string(session.Agent)
		byAgent[key] = append(byAgent[key], session)
		kept++
	}
	written := 0
	if p.Replace || pathChanged {
		if err := s.store.ReplaceProject(ctx, p.ProjectID, cleanPath, byAgent, scannedAt); err != nil {
			return nil, protocol.Errorf(protocol.CodeInternal, "replace project index: %v", err)
		}
		written = kept
	} else {
		kinds := make([]string, 0, len(byAgent))
		for kind := range byAgent {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		for _, rawKind := range kinds {
			if err := s.store.Upsert(ctx, byAgent[rawKind], rawKind, scannedAt); err != nil {
				return nil, protocol.Errorf(protocol.CodeInternal, "index %s: %v", rawKind, err)
			}
			written += len(byAgent[rawKind])
		}
		if err := s.store.SetProjectPath(ctx, p.ProjectID, cleanPath); err != nil {
			return nil, protocol.Errorf(protocol.CodeInternal, "record project path: %v", err)
		}
	}

	out := ScanResult{
		Sessions: written,
		Scanned:  kept,
		SyncedAt: scannedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
	for _, scanErr := range result.Errors {
		out.Errors = append(out.Errors, scanErr.Error())
	}
	return out, nil
}

// ResolveParams is the request body of agents.resolve: the same request a
// local launch would run, resolved against this server's PATH and directories.
type ResolveParams struct {
	Request launch.Request  `json:"request"`
	Prompt  string          `json:"prompt,omitempty"`
	Session *launch.Session `json:"session,omitempty"`
	ACP     bool            `json:"acp,omitempty"`
}

// Resolve answers agents.resolve. The daemon is the only place that can see the
// server's executables and project directories, so both terminal launches and
// ACP commands are assembled here, never on the client.
func (s *Service) Resolve(ctx context.Context, raw json.RawMessage) (any, error) {
	var p ResolveParams
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if p.Request.Agent.Kind == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "request.agent is required")
	}
	if p.ACP {
		argv, err := p.Request.Agent.ACPCommand(p.Request.Settings)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
		}
		return map[string]any{"argv": argv}, nil
	}
	var (
		spec launch.Spec
		err  error
	)
	if p.Session != nil {
		spec, err = launch.Resume(p.Request, *p.Session)
	} else {
		spec, err = launch.New(p.Request, p.Prompt)
	}
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	}
	return map[string]any{"spec": spec}, nil
}

// KindsParams is the optional request body of agents.list. Agents supplies the
// per-agent executable overrides this host uses when resolving CLIs.
type KindsParams struct {
	Agents map[string]AgentSettings `json:"agents,omitempty"`
}

// Kinds is the built-in order every client shows, for a picker that must not
// guess it. When asked, it also reports which built-ins resolve to an
// executable on this host, so pickers can offer only what can actually run.
func (s *Service) Kinds(ctx context.Context, raw json.RawMessage) (any, error) {
	var p KindsParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
	}
	resolver := launch.Machine{}.Resolver()
	kinds := make([]string, 0, 6)
	installed := make(map[string]string)
	for _, kind := range agentadapters.NewRegistry().Builtins() {
		name := string(kind.Kind())
		kinds = append(kinds, name)
		agent, err := launch.Builtin(launch.Kind(name))
		if err != nil {
			continue
		}
		executable := agent.Executable
		if override := p.Agents[name].ExecutablePath; override != nil && strings.TrimSpace(*override) != "" {
			executable = strings.TrimSpace(*override)
		}
		if path, err := resolver.Resolve(executable); err == nil {
			installed[name] = path
		}
	}

	bili := bilicontext.NewManager(filepath.Join(paths.DataDir(), "bili")).Status(ctx)
	return map[string]any{"kinds": kinds, "count": len(kinds), "installed": installed, "bili": bili}, nil
}

// trim is the one normalization this package applies to ids: a stray newline
// from a JSON editor must not create a second project.
func trim(value string) string { return strings.TrimSpace(value) }
