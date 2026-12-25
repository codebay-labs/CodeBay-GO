package app

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// agentCatalog is the menu config a cover session learned, kept on disk so a
// later app run shows models and effort instantly. Same shape as openidea's
// persisted catalogs: per remote+agent+workspace, fresh for a quarter hour.
type agentCatalog struct {
	At            int64                        `json:"at"`
	Config        []acp.ConfigOption           `json:"config"`
	Modes         []acp.ModeOption             `json:"modes"`
	CurrentMode   string                       `json:"current_mode"`
	Commands      []acp.Command                `json:"commands"`
	ModelThoughts map[string][]acp.ConfigValue `json:"model_thoughts,omitempty"`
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
	cat := agentCatalog{
		At: time.Now().Unix(), Config: e.Config, Modes: e.Modes,
		CurrentMode: e.CurrentMode, Commands: e.Commands,
	}
	raw, err := json.Marshal(cat)
	if err != nil {
		return
	}
	a.remoteCache.Put("catalog", catalogKey(tab.remote, tab.AgentKind, tab.WorkspacePath), string(raw))
	a.saveMemberOptionsCache(tab.remote, tab.AgentKind, cat)
}

func memberOptionsCacheKey(remote, kind string) string {
	return permPrefKey(strings.TrimSpace(remote), strings.TrimSpace(kind))
}

// mergeAgentCatalog folds fresh options into the cached catalog for one
// (remote, agent) pair while keeping per-model thought levels learned across
// models.
func mergeAgentCatalog(prev, next agentCatalog) agentCatalog {
	out := prev
	if next.At > 0 {
		out.At = next.At
	} else if out.At == 0 {
		out.At = time.Now().Unix()
	}
	if len(next.Config) > 0 {
		out.Config = next.Config
	}
	if len(next.Modes) > 0 {
		out.Modes = next.Modes
		out.CurrentMode = next.CurrentMode
	} else if _, hasModeCfg := acp.FindConfig(next.Config, "mode"); hasModeCfg {
		out.Modes = nil
		out.CurrentMode = next.CurrentMode
	}
	if len(next.Commands) > 0 {
		out.Commands = next.Commands
	}
	if len(prev.ModelThoughts) > 0 || len(next.ModelThoughts) > 0 {
		merged := make(map[string][]acp.ConfigValue, len(prev.ModelThoughts)+len(next.ModelThoughts))
		for k, v := range prev.ModelThoughts {
			merged[k] = append([]acp.ConfigValue(nil), v...)
		}
		for k, v := range next.ModelThoughts {
			merged[k] = append([]acp.ConfigValue(nil), v...)
		}
		out.ModelThoughts = merged
	}
	if modelOpt, ok := acp.FindConfig(next.Config, "model"); ok && modelOpt.CurrentValue != "" {
		if thoughtOpt, ok := acp.FindConfig(next.Config, "thought_level"); ok && len(thoughtOpt.Options) > 0 {
			if out.ModelThoughts == nil {
				out.ModelThoughts = map[string][]acp.ConfigValue{}
			}
			out.ModelThoughts[modelOpt.CurrentValue] = append([]acp.ConfigValue(nil), thoughtOpt.Options...)
		}
	}
	return out
}

// loadMemberOptionsCache returns the persistent local cache of models, thinking
// levels, and permission modes for one (remote, agent) pair. Unlike cover
// catalogs, member option caches stay usable across app restarts until
// refreshed explicitly or updated by a live session.
func (a *App) loadMemberOptionsCache(remote, kind string) (agentCatalog, bool) {
	if a.remoteCache == nil || strings.TrimSpace(kind) == "" {
		return agentCatalog{}, false
	}
	raw, ok := a.remoteCache.Get("member-options", memberOptionsCacheKey(remote, kind))
	if !ok {
		return agentCatalog{}, false
	}
	var c agentCatalog
	if json.Unmarshal([]byte(raw), &c) != nil || (len(c.Config) == 0 && len(c.Modes) == 0) {
		return agentCatalog{}, false
	}
	return c, true
}

// saveMemberOptionsCache persists the latest options learned for (remote, kind)
// and returns the merged catalog.
func (a *App) saveMemberOptionsCache(remote, kind string, next agentCatalog) agentCatalog {
	kind = strings.TrimSpace(kind)
	if kind == "" || (len(next.Config) == 0 && len(next.Modes) == 0) {
		return next
	}
	if next.At == 0 {
		next.At = time.Now().Unix()
	}
	prev, _ := a.loadMemberOptionsCache(remote, kind)
	merged := mergeAgentCatalog(prev, next)
	if a.remoteCache != nil {
		if raw, err := json.Marshal(merged); err == nil {
			a.remoteCache.Put("member-options", memberOptionsCacheKey(remote, kind), string(raw))
		}
	}
	return merged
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
	agentName := kind
	if agent, err := launch.Builtin(launch.Kind(kind)); err == nil && agent.Name != "" {
		agentName = agent.Name
	}
	// Preserve any draft composed before the cover was attached, matching startACPSessionOn.
	if !tab.IsAgent() && tab.ID == a.activeTab {
		tab.agentDraft += a.draft
		tab.agentAttachments = append(tab.agentAttachments, a.draftImages...)
		tab.agentPasted = append(tab.agentPasted, a.draftPasted...)
		a.agentAddFiles(tab, a.draftAttachments)
		a.draft, a.draftAttachments, a.draftImages, a.draftPasted = "", nil, nil, nil
	}
	if a.runs != nil {
		a.runs.AttachCover(tab, kind, agentName)
	} else {
		tab.kind = tabKindAgent
		tab.AgentKind = kind
		tab.AgentName = agentName
		tab.cover = true
	}
	tab.remote = remote
	tab.WorkspacePath = dir
	tab.agentConfig = c.Config
	tab.agentModes = c.Modes
	tab.agentCurrentMode = c.CurrentMode
	tab.agentCommands = c.Commands
	tab.agentStatus = acpservice.StatusReady
	a.coverError = ""
	a.coverStartedAt = time.Time{}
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
