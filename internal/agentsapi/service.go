// Package agentsapi exposes the agent scan over the control plane: one scan
// writes through the index store, which stays the only writer of that file.
package agentsapi

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentadapters"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/launch"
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
	Home        string                                `json:"home,omitempty"`
	ProjectPath string                                `json:"project_path"`
	Worktrees   []string                              `json:"worktrees,omitempty"`
	Agents      map[string]AgentSettings              `json:"agents,omitempty"`
	Custom      []agentadapters.CustomAgentDefinition `json:"custom,omitempty"`
	Since       *time.Time                            `json:"since,omitempty"`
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
	for _, definition := range p.Custom {
		registry.AddCustom(definition)
	}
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
	byAgent := map[agentsession.AgentKind][]agentsession.AgentSession{}
	for _, session := range result.Sessions {
		byAgent[session.Agent] = append(byAgent[session.Agent], session)
	}
	kinds := make([]string, 0, len(byAgent))
	for kind := range byAgent {
		kinds = append(kinds, string(kind))
	}
	sort.Strings(kinds)
	written := 0
	for _, rawKind := range kinds {
		kind := agentsession.AgentKind(rawKind)
		if err := s.store.Upsert(ctx, byAgent[kind], rawKind, scannedAt); err != nil {
			return nil, protocol.Errorf(protocol.CodeInternal, "index %s: %v", rawKind, err)
		}
		written += len(byAgent[kind])
	}

	out := ScanResult{
		Sessions: written,
		Scanned:  len(result.Sessions),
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
	// This daemon is already the server: a remoteHost left in the settings
	// would wrap the command in another ssh and run it on the wrong machine.
	p.Request.Settings.RemoteHost = ""
	p.Request.Settings.RemoteCwd = ""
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

// Kinds is the built-in order every client shows, for a picker that must not
// guess it.
func (s *Service) Kinds(context.Context, json.RawMessage) (any, error) {
	kinds := make([]string, 0, 6)
	for _, kind := range agentadapters.NewRegistry().Builtins() {
		kinds = append(kinds, string(kind.Kind()))
	}

	return map[string]any{"kinds": kinds, "count": len(kinds)}, nil
}

// trim is the one normalization this package applies to ids: a stray newline
// from a JSON editor must not create a second project.
func trim(value string) string { return strings.TrimSpace(value) }
