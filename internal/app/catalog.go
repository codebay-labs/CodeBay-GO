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
	a.applyPermissionPrefToCover(tab, remote, kind)
	return true
}

func permPrefKey(remote, kind string) string { return remote + "|" + kind }

// loadPermissionPref returns the last permission choice the user made for one
// (remote, agentKind) pair so new sessions inherit it automatically.
func (a *App) loadPermissionPref(remote, kind string) (*acpservice.PendingPermission, bool) {
	if a.remoteCache == nil || kind == "" {
		return nil, false
	}
	raw, ok := a.remoteCache.Get("perm_pref", permPrefKey(remote, kind))
	if !ok {
		return nil, false
	}
	var p acpservice.PendingPermission
	if json.Unmarshal([]byte(raw), &p) != nil || p.Kind == "" {
		return nil, false
	}
	return &p, true
}

// savePermissionPref persists the user's permission selection for (remote, kind).
func (a *App) savePermissionPref(remote, kind string, perm acpservice.PendingPermission) {
	if a.remoteCache == nil || kind == "" || perm.Kind == "" {
		return
	}
	raw, err := json.Marshal(perm)
	if err != nil {
		return
	}
	a.remoteCache.Put("perm_pref", permPrefKey(remote, kind), string(raw))
}

// applyPermissionPrefToCover reflects a stored permission preference onto a
// cover tab's menus so the button shows what the new session will start with.
func (a *App) applyPermissionPrefToCover(tab *Tab, remote, kind string) {
	if tab == nil {
		return
	}
	pref, ok := a.loadPermissionPref(remote, kind)
	if !ok {
		return
	}
	switch pref.Kind {
	case "auto_approve":
		tab.agentAutoApprove = pref.Enabled
	case "mode":
		if pref.Value == "" {
			return
		}
		for _, m := range tab.agentModes {
			if m.ID == pref.Value {
				tab.agentCurrentMode = pref.Value
				if tab.pendingConfig == nil {
					tab.pendingConfig = map[string]string{}
				}
				tab.pendingConfig["mode"] = pref.Value
				return
			}
		}
		if opt, found := acp.FindConfig(tab.agentConfig, "mode"); found {
			for _, v := range opt.Options {
				if v.Value == pref.Value {
					for i := range tab.agentConfig {
						if tab.agentConfig[i].ID == opt.ID {
							tab.agentConfig[i].CurrentValue = pref.Value
						}
					}
					if tab.pendingConfig == nil {
						tab.pendingConfig = map[string]string{}
					}
					tab.pendingConfig[opt.ID] = pref.Value
					return
				}
			}
		}
	case "config":
		if pref.Value == "" {
			return
		}
		for i := range tab.agentConfig {
			opt := tab.agentConfig[i]
			if opt.ID == pref.ConfigID || (pref.ConfigID == "" && (opt.Category == "mode" || opt.ID == "mode")) {
				for _, v := range opt.Options {
					if v.Value == pref.Value {
						tab.agentConfig[i].CurrentValue = pref.Value
						if tab.pendingConfig == nil {
							tab.pendingConfig = map[string]string{}
						}
						tab.pendingConfig[opt.ID] = pref.Value
						return
					}
				}
			}
		}
	}
}
