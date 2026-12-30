package app

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// agentCatalog is the menu config a cover session learned. The daemon owns the
// persisted copy and the merge rules; this alias keeps the desktop code on the
// shared wire shape.
type agentCatalog = agentopts.Catalog

// catalogFreshFor is the freshness window for cover catalogs.
const catalogFreshFor = agentopts.FreshFor

func catalogKey(remote, kind, dir string) string { return agentopts.CatalogKey(remote, kind, dir) }

// catalogRPC runs one agent.catalog.* RPC with the short cache timeout.
func (a *App) catalogRPC(method string, params, out any) bool {
	call := a.rpcFunc()
	if call == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), daemonCacheRPCTimeout)
	defer cancel()
	return call(ctx, method, params, out) == nil
}

// loadCatalog returns the cached menus while they are fresh; a stale or absent
// catalog means the cover must pre-start a session to learn them again.
func (a *App) loadCatalog(remote, kind, dir string) (agentCatalog, bool) {
	if strings.TrimSpace(kind) == "" {
		return agentCatalog{}, false
	}
	var out agentopts.CatalogGetResult
	if !a.catalogRPC(protocol.MethodAgentCatalogGet, agentopts.CatalogGetParams{
		Remote: remote, AgentKind: kind, WorkDir: dir, FreshOnly: true, CoverOnly: true,
	}, &out) {
		return agentCatalog{}, false
	}
	if !out.Cached || !out.Fresh || len(out.Catalog.Config) == 0 {
		return agentCatalog{}, false
	}
	return out.Catalog, true
}

// loadMergedCatalog returns the daemon-merged options (member-options plus
// cover catalog) for one (remote, agent kind, work_dir) triple. Unlike cover
// catalogs, member option caches stay usable across restarts until refreshed
// explicitly or updated by a live session.
func (a *App) loadMergedCatalog(remote, kind, dir string) (agentCatalog, bool) {
	if strings.TrimSpace(kind) == "" {
		return agentCatalog{}, false
	}
	var out agentopts.CatalogGetResult
	if !a.catalogRPC(protocol.MethodAgentCatalogGet, agentopts.CatalogGetParams{
		Remote: remote, AgentKind: kind, WorkDir: dir, FreshOnly: false,
	}, &out) {
		return agentCatalog{}, false
	}
	if !out.Cached || !out.Catalog.Usable() {
		return agentCatalog{}, false
	}
	return out.Catalog, true
}

func (a *App) saveCatalog(tab *Tab, e acpservice.MetaEvent) {
	if len(e.Config) == 0 {
		return
	}
	cat := agentCatalog{
		At: time.Now().Unix(), Config: e.Config, Modes: e.Modes,
		CurrentMode: e.CurrentMode, Commands: e.Commands,
	}
	a.saveCatalogRPC(tab.remote, tab.AgentKind, tab.WorkspacePath, cat, true)
}

// saveCatalogRPC persists one catalog through the daemon, which is the single
// writer of the remote cache and its merge rules. saveCover stores the
// per-workspace cover copy in addition to the merged member options.
func (a *App) saveCatalogRPC(remote, kind, dir string, cat agentCatalog, saveCover bool) agentCatalog {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return cat
	}
	if cat.At == 0 {
		cat.At = time.Now().Unix()
	}
	var out agentopts.CatalogSaveResult
	if !a.catalogRPC(protocol.MethodAgentCatalogSave, agentopts.CatalogSaveParams{
		Remote: remote, AgentKind: kind, WorkDir: dir, Catalog: cat, SaveCover: saveCover,
	}, &out) {
		return cat
	}
	if !out.Catalog.Usable() {
		return cat
	}
	return out.Catalog
}

func memberOptionsCacheKey(remote, kind string) string {
	return agentopts.MemberOptionsKey(remote, kind)
}

// loadMemberOptionsCache returns the persistent daemon cache of models, thinking
// levels, and permission modes for one (remote, agent) pair.
func (a *App) loadMemberOptionsCache(remote, kind string) (agentCatalog, bool) {
	return a.loadMergedCatalog(remote, kind, "")
}

// saveMemberOptionsCache persists the latest options learned for (remote, kind)
// through the daemon and returns the merged catalog.
func (a *App) saveMemberOptionsCache(remote, kind string, next agentCatalog) agentCatalog {
	kind = strings.TrimSpace(kind)
	if kind == "" || !next.Usable() {
		return next
	}
	if next.At == 0 {
		next.At = time.Now().Unix()
	}
	return a.saveCatalogRPC(remote, kind, "", next, false)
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
