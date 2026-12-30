package protocol

import "time"

// AgentSettings is one agent's overrides, the subset a scan needs. A missing
// agent uses the adapter's default root.
type AgentSettings struct {
	Enabled        *bool    `json:"enabled,omitempty"`
	SessionsRoot   *string  `json:"sessions_root,omitempty"`
	ExecutablePath *string  `json:"executable_path,omitempty"`
	ExtraArguments []string `json:"extra_arguments,omitempty"`
}

// ScanParams is the request body of agents.scan. It lives in the protocol
// package so desktop clients can call agents.scan without importing daemon
// internals.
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
