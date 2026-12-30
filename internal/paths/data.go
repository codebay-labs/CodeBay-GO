package paths

import "path/filepath"

// SessionIndex is the metadata index every client reads. It lives beside the
// user's settings, not in Caches: Caches may be purged and this file is the
// only record of which sessions were archived.
func SessionIndex() string { return filepath.Join(DataDir(), "session-index.sqlite") }

// SettingsFile is the preference tree every client reads and writes.
func SettingsFile() string { return filepath.Join(DataDir(), "settings.json") }

// ProjectsFile is the project list shared by every client.
func ProjectsFile() string { return filepath.Join(DataDir(), "projects.json") }

// TerminalTabsFile is the tab order shared by every client.
func TerminalTabsFile() string { return filepath.Join(DataDir(), "terminal-tabs.json") }

// WorkspaceFile is the per-project workspace state: the work mode, the open
// files, the patch and the session tab each project was left on.
func WorkspaceFile() string { return filepath.Join(DataDir(), "workspace-state.json") }

// DiffNotesFile is the review notes the desktop app attaches to diff lines.
// The legacy app wrote the same file in the same shape, so daemon and app share
// one store without migration.
func DiffNotesFile() string { return filepath.Join(DataDir(), "diff-notes.json") }

// ChannelsDB stores project collaboration channels, member rosters, and group
// message timelines.
func ChannelsDB() string { return filepath.Join(DataDir(), "channels.sqlite") }

// RPCIdempotencyDB stores the write-operation idempotency ledger used by the
// daemon RPC middleware, so retries survive daemon restarts.
func RPCIdempotencyDB() string { return filepath.Join(DataDir(), "rpc-idempotency.sqlite") }

// RemoteCacheDB is the daemon-owned sqlite cache for remote and stale reads
// such as quota snapshots. Clients and bridges read through daemon RPCs so one
// store remains the single source of truth across processes.
func RemoteCacheDB() string { return filepath.Join(DataDir(), "remote-cache.sqlite") }
