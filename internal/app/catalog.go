package app

import (
	"encoding/json"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
)

// agentCatalog is the menu config a cover session learned, kept on disk so a
// later app run shows models and effort instantly. Same shape as openidea's
// persisted catalogs: per remote+agent+workspace, fresh for a quarter hour.
type agentCatalog struct {
	At          int64              `json:"at"`
	Config      []acp.ConfigOption `json:"config"`
	Modes       []acp.ModeOption   `json:"modes"`
	CurrentMode string             `json:"current_mode"`
	Commands    []acp.Command      `json:"commands"`
}

const catalogFreshFor = 15 * time.Minute

func catalogKey(remote, kind, dir string) string { return remote + "|" + kind + "|" + dir }

// loadCatalog returns the cached menus while they are fresh; a stale or absent
// catalog means the cover must pre-start a session to learn them again.
func (a *App) loadCatalog(remote, kind, dir string) (agentCatalog, bool) {
	if a.remoteCache == nil {
		return agentCatalog{}, false
	}
	raw, ok := a.remoteCache.Get("catalog", catalogKey(remote, kind, dir))
	if !ok {
		return agentCatalog{}, false
	}
	var c agentCatalog
	if json.Unmarshal([]byte(raw), &c) != nil || len(c.Config) == 0 {
		return agentCatalog{}, false
	}
	if time.Since(time.Unix(c.At, 0)) > catalogFreshFor {
		return agentCatalog{}, false
	}
	return c, true
}

func (a *App) saveCatalog(tab *Tab, e acpservice.MetaEvent) {
	if a.remoteCache == nil || len(e.Config) == 0 {
		return
	}
	raw, err := json.Marshal(agentCatalog{
		At: time.Now().Unix(), Config: e.Config, Modes: e.Modes,
		CurrentMode: e.CurrentMode, Commands: e.Commands,
	})
	if err != nil {
		return
	}
	a.remoteCache.Put("catalog", catalogKey(tab.remote, tab.AgentKind, tab.WorkspacePath), string(raw))
}

// coverFromCatalog fills a session-less cover's menus from a fresh catalog and
// reports whether the pre-start can be skipped entirely.
func (a *App) coverFromCatalog(tab *Tab, remote, kind, dir string) bool {
	if tab.agentSession != "" || len(tab.agentConfig) > 0 {
		return false
	}
	c, ok := a.loadCatalog(remote, kind, dir)
	if !ok {
		return false
	}
	tab.agentConfig = c.Config
	tab.agentModes = c.Modes
	tab.agentCurrentMode = c.CurrentMode
	tab.agentCommands = c.Commands
	tab.agentStatus = acpservice.StatusReady
	return true
}
