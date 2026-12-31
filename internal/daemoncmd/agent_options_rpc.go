package daemoncmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/agentsapi"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
)

const (
	// optionsRefreshTimeout bounds one temporary ACP options session.
	optionsRefreshTimeout = 18 * time.Second
	// optionsCloseTimeout bounds teardown of the temporary options session.
	optionsCloseTimeout = 2 * time.Second
	// internalSubBuffer caps queued broadcasts for in-process subscribers.
	internalSubBuffer = 128
)

// registerAgentOptionsRPCs wires the Agent Catalog / Member Options surface and
// the transitional desktop cache RPCs. The cache RPCs are LocalOnly by design:
// they exist so the Phase-2 desktop client can migrate off direct sqlite access
// and must never be reachable from a paired device.
func registerAgentOptionsRPCs(reg *rpc.Registry, h *handler) {
	reg.RegisterWithMeta(protocol.MethodAgentCatalogGet, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), h.handleAgentCatalogGet)
	reg.RegisterWithMeta(protocol.MethodAgentCatalogSave, rpc.LocalOnlyMeta(true, true), h.handleAgentCatalogSave)
	reg.RegisterWithMeta(protocol.MethodAgentOptions, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead, protocol.ScopeRuntimeRead), h.handleAgentOptions)

	// Transitional Phase-2 desktop-only cache RPCs. LocalOnly metadata keeps
	// them off the paired-device surface; the quota table stays owned by the
	// quota coordinator and is rejected here.
	reg.RegisterWithMeta(protocol.MethodCacheGet, rpc.LocalOnlyMeta(false, true), h.handleCacheGet)
	reg.RegisterWithMeta(protocol.MethodCachePut, rpc.LocalOnlyMeta(true, true), h.handleCachePut)
	reg.RegisterWithMeta(protocol.MethodCacheDelete, rpc.LocalOnlyMeta(true, true), h.handleCacheDelete)
	reg.RegisterWithMeta(protocol.MethodCacheDeletePrefix, rpc.LocalOnlyMeta(true, true), h.handleCacheDeletePrefix)
}

// optionsSession is the projection of a live ACP session used to backfill empty
// model, thought-level and mode choices.
type optionsSession struct {
	Agent       string             `json:"agent"`
	CWD         string             `json:"cwd"`
	Config      []acp.ConfigOption `json:"config"`
	Modes       []acp.ModeOption   `json:"modes"`
	CurrentMode string             `json:"current_mode"`
}

// internalEvent is one broadcast forwarded to an in-process subscriber.
type internalEvent struct {
	kind    string
	payload json.RawMessage
}

// internalSub receives handler broadcasts in-process so the options refresh
// flow can observe a temporary ACP session without opening a second IPC
// connection. Delivery never blocks producers and dropped events are acceptable
// because the refresh flow only needs the latest state transition.
type internalSub struct {
	id     int
	mu     sync.Mutex
	kinds  map[string]bool
	events chan internalEvent
	closed bool
}

func (s *internalSub) deliver(ev internalEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.kinds[ev.kind] {
		return
	}
	select {
	case s.events <- ev:
	default:
	}
}

func (s *internalSub) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.events)
}

// subscribeInternalEvents installs a buffered broadcast subscription and
// returns it; callers must remove it with unsubscribeInternalEvents.
func (h *handler) subscribeInternalEvents(kinds ...string) *internalSub {
	want := make(map[string]bool, len(kinds))
	for _, kind := range kinds {
		want[kind] = true
	}
	sub := &internalSub{kinds: want, events: make(chan internalEvent, internalSubBuffer)}
	h.subMu.Lock()
	if h.internalSubs == nil {
		h.internalSubs = map[int]*internalSub{}
	}
	h.internalSubSeq++
	sub.id = h.internalSubSeq
	h.internalSubs[sub.id] = sub
	h.subMu.Unlock()
	return sub
}

func (h *handler) unsubscribeInternalEvents(sub *internalSub) {
	if sub == nil {
		return
	}
	h.subMu.Lock()
	if h.internalSubs != nil {
		delete(h.internalSubs, sub.id)
	}
	h.subMu.Unlock()
	sub.close()
}

// notifyInternalSubs fans one marshaled broadcast out to in-process
// subscribers. It must be called after the payload marshals and before or after
// the hub publish; either way subscribers observe the same order as hub clients.
func (h *handler) notifyInternalSubs(kind string, raw json.RawMessage) {
	h.subMu.Lock()
	if len(h.internalSubs) == 0 {
		h.subMu.Unlock()
		return
	}
	subs := make([]*internalSub, 0, len(h.internalSubs))
	for _, sub := range h.internalSubs {
		subs = append(subs, sub)
	}
	h.subMu.Unlock()
	for _, sub := range subs {
		sub.deliver(internalEvent{kind: kind, payload: raw})
	}
}

// loadCatalogEntry decodes one cache entry into a Catalog. A missing entry,
// invalid JSON or an empty value reports ok=false.
func (h *handler) loadCatalogEntry(table, key string) (agentopts.Catalog, bool) {
	if h.remoteCache == nil {
		return agentopts.Catalog{}, false
	}
	raw, found := h.remoteCache.Get(table, key)
	if !found || strings.TrimSpace(raw) == "" {
		return agentopts.Catalog{}, false
	}
	var cat agentopts.Catalog
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		return agentopts.Catalog{}, false
	}
	return cat, true
}

// loadMergedCatalog reads the persistent member catalog and, when workDir is
// set, the per-workspace cover catalog, then combines them with
// agentopts.LoadMerged. A nil shared cache behaves like an empty cache.
func (h *handler) loadMergedCatalog(remote, agentKind, workDir string) (agentopts.Catalog, bool) {
	kind := strings.TrimSpace(agentKind)
	if kind == "" {
		return agentopts.Catalog{}, false
	}
	member, memberOK := h.loadCatalogEntry(agentopts.TableMemberOptions, agentopts.MemberOptionsKey(remote, kind))
	memberOK = memberOK && member.Usable()
	if !memberOK {
		member = agentopts.Catalog{}
	}
	var cover agentopts.Catalog
	coverOK := false
	if dir := strings.TrimSpace(workDir); dir != "" {
		cover, coverOK = h.loadCatalogEntry(agentopts.TableCatalog, agentopts.CatalogKey(remote, kind, dir))
		coverOK = coverOK && len(cover.Config) > 0
		if !coverOK {
			cover = agentopts.Catalog{}
		}
	}
	return agentopts.LoadMerged(member, memberOK, cover, coverOK)
}

// loadCoverCatalog reads only the per-workspace cover catalog. It never falls
// back to the shared member options, so cover pre-start cannot reuse menus
// learned in a different workspace.
func (h *handler) loadCoverCatalog(remote, agentKind, workDir string) (agentopts.Catalog, bool) {
	kind := strings.TrimSpace(agentKind)
	dir := strings.TrimSpace(workDir)
	if kind == "" || dir == "" {
		return agentopts.Catalog{}, false
	}
	cover, ok := h.loadCatalogEntry(agentopts.TableCatalog, agentopts.CatalogKey(remote, kind, dir))
	if !ok || len(cover.Config) == 0 {
		return agentopts.Catalog{}, false
	}
	return cover, true
}

// saveMemberCatalog merges cat into the persistent per-(remote, kind) catalog
// and writes it back. It is the single writer path used by catalog.save and by
// options refresh.
func (h *handler) saveMemberCatalog(remote, agentKind string, cat agentopts.Catalog) agentopts.Catalog {
	prev, prevOK := h.loadCatalogEntry(agentopts.TableMemberOptions, agentopts.MemberOptionsKey(remote, agentKind))
	if !prevOK || !prev.Usable() {
		prev = agentopts.Catalog{}
	}
	merged := agentopts.Merge(prev, cat)
	if h.remoteCache != nil {
		if encoded, err := json.Marshal(merged); err == nil {
			h.remoteCache.Put(agentopts.TableMemberOptions, agentopts.MemberOptionsKey(remote, agentKind), string(encoded))
		}
	}
	return merged
}

// saveCoverCatalog merges cat into the per-(remote, kind, work_dir) cover
// catalog and writes it back.
func (h *handler) saveCoverCatalog(remote, agentKind, workDir string, cat agentopts.Catalog) agentopts.Catalog {
	prev, prevOK := h.loadCatalogEntry(agentopts.TableCatalog, agentopts.CatalogKey(remote, agentKind, workDir))
	if !prevOK || len(prev.Config) == 0 {
		prev = agentopts.Catalog{}
	}
	merged := agentopts.Merge(prev, cat)
	if h.remoteCache != nil {
		if encoded, err := json.Marshal(merged); err == nil {
			h.remoteCache.Put(agentopts.TableCatalog, agentopts.CatalogKey(remote, agentKind, workDir), string(encoded))
		}
	}
	return merged
}

func decodeAgentOptionsParams(raw json.RawMessage, out any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return nil
}

// handleAgentCatalogGet answers agent.catalog.get: it returns the merged
// member/cover catalog, optionally only when fresh enough to skip a pre-start.
// CoverOnly restricts the lookup to the fresh per-workspace cover catalog.
func (h *handler) handleAgentCatalogGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.CatalogGetParams
	if err := decodeAgentOptionsParams(raw, &p); err != nil {
		return nil, err
	}
	if p.CoverOnly {
		cover, ok := h.loadCoverCatalog(p.Remote, p.AgentKind, p.WorkDir)
		if !ok || !cover.Fresh(time.Now()) {
			return agentopts.CatalogGetResult{Catalog: agentopts.Catalog{}, Cached: false, Fresh: false}, nil
		}
		return agentopts.CatalogGetResult{Catalog: cover, Cached: true, Fresh: true}, nil
	}
	cat, ok := h.loadMergedCatalog(p.Remote, p.AgentKind, p.WorkDir)
	if !ok {
		return agentopts.CatalogGetResult{Catalog: agentopts.Catalog{}, Cached: false, Fresh: false}, nil
	}
	fresh := cat.Fresh(time.Now())
	if p.FreshOnly && !fresh {
		return agentopts.CatalogGetResult{Catalog: agentopts.Catalog{}, Cached: false, Fresh: false}, nil
	}
	return agentopts.CatalogGetResult{Catalog: cat, Cached: true, Fresh: fresh}, nil
}

// handleAgentCatalogSave answers agent.catalog.save. An unusable catalog is a
// no-op that still returns the currently merged catalog, matching the
// historical saveCachedCatalog behavior.
func (h *handler) handleAgentCatalogSave(_ context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.CatalogSaveParams
	if err := decodeAgentOptionsParams(raw, &p); err != nil {
		return nil, err
	}
	remote := strings.TrimSpace(p.Remote)
	kind := strings.TrimSpace(p.AgentKind)
	workDir := strings.TrimSpace(p.WorkDir)
	if kind == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "agent_kind is required")
	}
	if h.remoteCache == nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "remote cache is unavailable")
	}
	cat := p.Catalog
	if cat.At == 0 {
		cat.At = time.Now().Unix()
	}
	if !cat.Usable() {
		merged, _ := h.loadMergedCatalog(remote, kind, workDir)
		return agentopts.CatalogSaveResult{Catalog: merged}, nil
	}
	mergedMember := h.saveMemberCatalog(remote, kind, cat)
	if p.SaveCover && workDir != "" {
		h.saveCoverCatalog(remote, kind, workDir, cat)
	}
	return agentopts.CatalogSaveResult{Catalog: mergedMember}, nil
}

// handleAgentOptions answers agent.options: the daemon-owned aggregation of
// workspaces, hosts, engines, cached catalog, live session fallback and local
// skills for the desktop and mobile clients.
func (h *handler) handleAgentOptions(ctx context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.OptionsRequest
	if err := decodeAgentOptionsParams(raw, &p); err != nil {
		return nil, err
	}
	remote := strings.TrimSpace(p.Remote)
	agentKind := strings.TrimSpace(p.AgentKind)
	workDir := strings.TrimSpace(p.WorkDir)
	selectedModel := strings.TrimSpace(p.Model)

	resp := agentopts.OptionsResponse{
		Remote:     remote,
		AgentKind:  agentKind,
		WorkDir:    workDir,
		Workspaces: []agentopts.WorkspaceOption{},
		Hosts:      []agentopts.HostOption{},
		Engines:    agentopts.BuildEngineOptions(nil, builtinEngineSpecs()),
		Models:     []agentopts.ChoiceOption{},
		Thoughts:   []agentopts.ChoiceOption{},
		Modes:      []agentopts.ChoiceOption{},
		Skills:     []agentopts.SkillOption{},
	}

	// 1. Registered workspaces and their remotes become hosts.
	hostMap := map[string]agentopts.HostOption{}
	addHost := func(host string) {
		name := strings.TrimSpace(host)
		if name == "" {
			return
		}
		if _, exists := hostMap[name]; !exists {
			hostMap[name] = agentopts.HostOption{Host: name}
		}
	}
	if h.projectsStore != nil {
		projects, err := h.projectsStore.Load()
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInternal, "load projects: %v", err)
		}
		for _, project := range projects {
			if len(resp.Workspaces) < agentopts.MaxWorkspaces {
				resp.Workspaces = append(resp.Workspaces, agentopts.WorkspaceOption{
					ID:     project.ID,
					Name:   project.Name,
					Path:   project.Path,
					Remote: strings.TrimSpace(project.Remote),
				})
			}
			addHost(project.Remote)
		}
	}

	// 2. Best-effort hosts from channel members and remote SSH status.
	if h.channels != nil {
		if store := h.channels.Store(); store != nil {
			if list, err := store.ListChannels(); err == nil {
				for _, channel := range list {
					for _, member := range channel.Members {
						addHost(member.Remote)
					}
				}
			}
		}
	}
	var remoteStatus any
	if h.remoteStatusFn != nil {
		remoteStatus = h.remoteStatusFn()
	} else if h.remoteBridge != nil {
		remoteStatus = h.remoteBridge.Status()
	}
	if statuses, ok := remoteStatus.(map[string]hostrouter.HostStatus); ok {
		for host, status := range statuses {
			name := strings.TrimSpace(status.Host)
			if name == "" {
				name = strings.TrimSpace(host)
			}
			if name == "" {
				continue
			}
			hostMap[name] = agentopts.HostOption{
				Host:         name,
				Connected:    status.Connected,
				Reconnecting: status.Reconnecting,
				Error:        agentopts.ClipText(strings.TrimSpace(status.Error), agentopts.MaxSkillDescBytes),
			}
		}
	}
	hostNames := make([]string, 0, len(hostMap))
	for host := range hostMap {
		hostNames = append(hostNames, host)
	}
	sort.Strings(hostNames)
	if len(hostNames) > agentopts.MaxHosts {
		hostNames = hostNames[:agentopts.MaxHosts]
	}
	for _, host := range hostNames {
		resp.Hosts = append(resp.Hosts, hostMap[host])
	}

	// 3. Engines and context-engine readiness. A remote request never probes
	// local engines, settings or skills: it reports the cached host inventory.
	var localSettings map[string]any
	if remote == "" {
		if h.settingsStore != nil {
			if doc, err := h.settingsStore.Load(); err == nil {
				localSettings = doc.Values
			}
		}
		resp.Engines, resp.Bili = h.localEngineOptions(ctx, localSettings)
	} else {
		resp.Bili = agentopts.BiliOptionStatus{Unknown: true}
		if h.remoteCache != nil {
			if rawInstalls, found := h.remoteCache.Get(agentopts.TableMemberAgents, "ssh:"+remote); found {
				var installs map[string]string
				if json.Unmarshal([]byte(rawInstalls), &installs) == nil {
					resp.Engines = agentopts.BuildEngineOptions(installs, builtinEngineSpecs())
					resp.EnginesCached = true
				}
			}
		}
	}

	// 4. Cached models / thoughts / modes.
	cat, hasCat := h.loadMergedCatalog(remote, agentKind, workDir)
	if hasCat {
		resp.Cached = true
		resp.CatalogAt = cat.At
	}

	// 5. Explicit refresh via a temporary local ACP session.
	if p.Refresh {
		switch {
		case remote != "":
			resp.RefreshError = "remote refresh requires desktop connection"
		case agentKind == "" || workDir == "":
			resp.RefreshError = "agent_kind and work_dir are required to refresh options"
		default:
			caller, _ := protocol.CallerFromContext(ctx)
			if caller != nil && caller.Kind == protocol.CallerPairedDevice {
				resp.RefreshError = "refresh requires the desktop app"
			} else if h.agents == nil || h.agentsAPI == nil {
				resp.RefreshError = "agent runtime is unavailable"
			} else {
				refreshed, err := h.refreshLocalCatalog(ctx, agentKind, workDir, selectedModel, localSettings)
				if err != nil {
					resp.RefreshError = agentopts.ClipText(err.Error(), agentopts.MaxSkillDescBytes)
				} else {
					cat = h.saveMemberCatalog("", agentKind, refreshed)
					hasCat = true
					resp.Refreshed = true
					resp.Cached = false
					resp.CatalogAt = cat.At
				}
			}
		}
	}

	modelOpt, _ := acp.FindConfig(cat.Config, "model")
	models := agentopts.ChoiceOptionsFromConfig(modelOpt.Options)
	thoughts, modelThoughts := agentopts.Thoughts(cat, selectedModel)
	modes, currentMode := agentopts.ModeChoices(cat.Config, cat.Modes, cat.CurrentMode)

	// 6. Best-effort fallback from active local ACP sessions.
	if remote == "" && agentKind != "" && (len(models) == 0 || len(thoughts) == 0 || len(modes) == 0) {
		if sessions, err := h.listOptionSessions(ctx); err == nil && len(sessions) > 0 {
			cleanWorkDir := strings.TrimRight(workDir, "/")
			matchesCWD := func(sess optionsSession) bool {
				return cleanWorkDir != "" && strings.TrimRight(strings.TrimSpace(sess.CWD), "/") == cleanWorkDir
			}
			sort.SliceStable(sessions, func(i, j int) bool {
				return matchesCWD(sessions[i]) && !matchesCWD(sessions[j])
			})
			for _, sess := range sessions {
				if strings.TrimSpace(sess.Agent) != agentKind {
					continue
				}
				if len(models) == 0 {
					if opt, ok := acp.FindConfig(sess.Config, "model"); ok && len(opt.Options) > 0 {
						models = agentopts.ChoiceOptionsFromConfig(opt.Options)
					}
				}
				if len(thoughts) == 0 {
					if opt, ok := acp.FindConfig(sess.Config, "thought_level"); ok && len(opt.Options) > 0 {
						thoughts = agentopts.ChoiceOptionsFromConfig(opt.Options)
					}
				}
				if len(modes) == 0 {
					sessionModes, sessionCurrent := agentopts.ModeChoices(sess.Config, sess.Modes, sess.CurrentMode)
					if len(sessionModes) > 0 {
						modes = sessionModes
						if currentMode == "" {
							currentMode = sessionCurrent
						}
					}
				}
				if len(models) > 0 && len(thoughts) > 0 && len(modes) > 0 {
					break
				}
			}
		}
	}

	resp.Models = models
	resp.Thoughts = thoughts
	resp.ModelThoughts = modelThoughts
	resp.Modes = modes
	resp.CurrentMode = currentMode

	// 7. Local skill discovery (never run local skills.list for a remote host).
	if remote == "" && agentKind != "" {
		skills := h.skillsAPI
		if skills == nil {
			skills = skillsapi.New()
		}
		params, err := json.Marshal(skillsapi.Params{Agent: agentKind, WorkDir: workDir})
		if err == nil {
			if res, err := skills.List(ctx, params); err == nil {
				if result, ok := res.(skillsapi.Result); ok {
					for _, skill := range result.Skills {
						if len(resp.Skills) >= agentopts.MaxSkills {
							break
						}
						resp.Skills = append(resp.Skills, agentopts.SkillOption{
							Name:        skill.Name,
							Description: agentopts.ClipText(strings.TrimSpace(skill.Description), agentopts.MaxSkillDescBytes),
							Scope:       skill.Scope,
						})
					}
				}
			}
		}
	}

	return resp, nil
}

// builtinEngineSpecs describes the built-in engines in menu order.
func builtinEngineSpecs() []agentopts.EngineSpec {
	kinds := launch.BuiltinKinds()
	specs := make([]agentopts.EngineSpec, 0, len(kinds))
	for _, kind := range kinds {
		name := string(kind)
		if agent, err := launch.Builtin(kind); err == nil && strings.TrimSpace(agent.Name) != "" {
			name = agent.Name
		}
		specs = append(specs, agentopts.EngineSpec{Kind: string(kind), Name: name})
	}
	return specs
}

// localEngineOptions probes this host's engines and context-engine readiness.
func (h *handler) localEngineOptions(ctx context.Context, values map[string]any) ([]agentopts.EngineOption, agentopts.BiliOptionStatus) {
	contextEngine := acpservice.ContextEngineFromValues(values)
	engines := agentopts.BuildEngineOptions(nil, builtinEngineSpecs())
	bili := agentopts.BiliOptionStatus{ContextEngine: contextEngine}

	probed := false
	if h.agentsAPI != nil {
		params, err := json.Marshal(agentsapi.KindsParams{Agents: agentSettingsFromValues(values)})
		if err == nil {
			if res, err := h.agentsAPI.Kinds(ctx, params); err == nil {
				if encoded, err := json.Marshal(res); err == nil {
					var decoded struct {
						Installed map[string]string   `json:"installed"`
						Bili      *bilicontext.Status `json:"bili"`
					}
					if json.Unmarshal(encoded, &decoded) == nil {
						engines = agentopts.BuildEngineOptions(decoded.Installed, builtinEngineSpecs())
						if decoded.Bili != nil {
							bili = agentopts.BiliOptionStatus{
								ContextEngine:  contextEngine,
								NodeInstalled:  decoded.Bili.NodeInstalled,
								BiliInstalled:  decoded.Bili.BiliInstalled,
								Ready:          decoded.Bili.Ready,
								Running:        decoded.Bili.Running,
								EffectiveReady: contextEngine == acpservice.ContextEngineBuiltin || decoded.Bili.Ready,
							}
							probed = true
						}
					}
				}
			}
		}
	}
	if probed {
		return engines, bili
	}

	// Fallback: probe the context manager directly. When even that is
	// unavailable, report the readiness implied by the configured engine alone.
	var status bilicontext.Status
	available := false
	if h.optionsBiliStatusFn != nil {
		status, available = h.optionsBiliStatusFn(ctx)
	} else {
		status = bilicontext.NewManager(filepath.Join(paths.DataDir(), "bili")).Status(ctx)
		available = true
	}
	if available {
		return engines, agentopts.BiliOptionStatus{
			ContextEngine:  contextEngine,
			NodeInstalled:  status.NodeInstalled,
			BiliInstalled:  status.BiliInstalled,
			Ready:          status.Ready,
			Running:        status.Running,
			EffectiveReady: contextEngine == acpservice.ContextEngineBuiltin || status.Ready,
		}
	}
	return engines, agentopts.BiliOptionStatus{
		ContextEngine:  contextEngine,
		EffectiveReady: contextEngine == acpservice.ContextEngineBuiltin,
		Unknown:        contextEngine != acpservice.ContextEngineBuiltin,
	}
}

// listOptionSessions lists live ACP sessions for the fallback choice backfill.
func (h *handler) listOptionSessions(ctx context.Context) ([]optionsSession, error) {
	if h.optionsListSessions != nil {
		return h.optionsListSessions(ctx)
	}
	if h.agents == nil {
		return nil, nil
	}
	res, err := h.agents.List(ctx, nil)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	var out struct {
		Sessions []optionsSession `json:"sessions"`
	}
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

// refreshLocalCatalog starts a temporary local ACP session, waits for its first
// usable meta event and returns the learned catalog.
func (h *handler) refreshLocalCatalog(ctx context.Context, agentKind, workDir, selectedModel string, values map[string]any) (agentopts.Catalog, error) {
	agent, err := launch.Builtin(launch.Kind(agentKind))
	if err != nil {
		return agentopts.Catalog{}, errors.New("unknown agent kind: " + agentKind)
	}
	settings := launchSettingsForKind(values, agentKind)
	argv := h.resolveOptionArgv(ctx, agent, settings)
	if len(argv) == 0 {
		argv, err = agent.ACPCommand(settings)
		if err != nil {
			return agentopts.Catalog{}, err
		}
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tempID := "chan:mobile-opt-" + hex.EncodeToString(rnd[:])

	waitCtx := ctx
	var cancel context.CancelFunc
	if _, ok := ctx.Deadline(); !ok {
		waitCtx, cancel = context.WithTimeout(ctx, optionsRefreshTimeout)
		defer cancel()
	}

	// Subscribe before starting so no early meta or failure event is missed.
	sub := h.subscribeInternalEvents(
		protocol.EventAgentMeta,
		protocol.EventAgentStatus,
		protocol.EventAgentRequest,
		protocol.EventAgentElicit,
		protocol.EventAgentExit,
	)
	defer h.unsubscribeInternalEvents(sub)

	startParams := acpservice.StartParams{
		ID:        tempID,
		ProjectID: "ch:options",
		Agent:     agentKind,
		Cwd:       workDir,
		Argv:      argv,
		Model:     selectedModel,
		Version:   "1",
	}
	if h.optionsStart != nil {
		if err := h.optionsStart(waitCtx, startParams); err != nil {
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return agentopts.Catalog{}, errors.New("loading options timed out")
			}
			return agentopts.Catalog{}, err
		}
	} else {
		rawStart, err := json.Marshal(startParams)
		if err != nil {
			return agentopts.Catalog{}, err
		}
		if _, err := h.agents.Start(waitCtx, rawStart); err != nil {
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return agentopts.Catalog{}, errors.New("loading options timed out")
			}
			return agentopts.Catalog{}, err
		}
	}
	defer func() {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), optionsCloseTimeout)
		defer cancelClose()
		if h.optionsClose != nil {
			h.optionsClose(closeCtx, tempID)
			return
		}
		if h.agents == nil {
			return
		}
		rawClose, _ := json.Marshal(map[string]string{"id": tempID})
		_, _ = h.agents.Close(closeCtx, rawClose)
	}()

	ready := false
	for {
		select {
		case <-waitCtx.Done():
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) || ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return agentopts.Catalog{}, ctx.Err()
				}
				return agentopts.Catalog{}, errors.New("loading options timed out")
			}
			return agentopts.Catalog{}, errors.New("loading options timed out")
		case ev, ok := <-sub.events:
			if !ok {
				return agentopts.Catalog{}, errors.New("event subscription closed")
			}
			switch ev.kind {
			case protocol.EventAgentMeta:
				var meta acpservice.MetaEvent
				if json.Unmarshal(ev.payload, &meta) != nil || meta.ID != tempID {
					continue
				}
				if !ready && len(meta.Config) == 0 && len(meta.Modes) == 0 {
					continue
				}
				return agentopts.Catalog{
					At:          time.Now().Unix(),
					Config:      meta.Config,
					Modes:       meta.Modes,
					CurrentMode: meta.CurrentMode,
					Commands:    meta.Commands,
				}, nil
			case protocol.EventAgentStatus:
				var status acpservice.StatusEvent
				if json.Unmarshal(ev.payload, &status) != nil || status.ID != tempID {
					continue
				}
				if status.Status == acpservice.StatusReady {
					ready = true
				}
				if status.Status == acpservice.StatusFailed {
					msg := strings.TrimSpace(status.Error)
					if msg == "" {
						msg = "could not start agent"
					}
					return agentopts.Catalog{}, errors.New(msg)
				}
			case protocol.EventAgentRequest, protocol.EventAgentElicit, protocol.EventAgentExit:
				var head struct {
					ID string `json:"id"`
				}
				if json.Unmarshal(ev.payload, &head) != nil || head.ID != tempID {
					continue
				}
				return agentopts.Catalog{}, errors.New("initialize the agent in a session before loading options")
			}
		}
	}
}

// resolveOptionArgv asks the agent API to resolve the ACP command line, falling
// back to the static launcher command when the API is unavailable or fails.
func (h *handler) resolveOptionArgv(ctx context.Context, agent launch.Agent, settings launch.Settings) []string {
	if h.agentsAPI == nil {
		return nil
	}
	params, err := json.Marshal(agentsapi.ResolveParams{
		ACP: true,
		Request: launch.Request{
			Agent:    agent,
			Settings: settings,
		},
	})
	if err != nil {
		return nil
	}
	res, err := h.agentsAPI.Resolve(ctx, params)
	if err != nil {
		return nil
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return nil
	}
	var out struct {
		Argv []string `json:"argv"`
	}
	if json.Unmarshal(encoded, &out) != nil || len(out.Argv) == 0 {
		return nil
	}
	return out.Argv
}

// agentSettingsFromValues maps host settings to agents.list executable
// overrides, matching the historical bridge mapping.
func agentSettingsFromValues(values map[string]any) map[string]agentsapi.AgentSettings {
	agentsMap := agentEntriesFromValues(values)
	if len(agentsMap) == 0 {
		return nil
	}
	out := make(map[string]agentsapi.AgentSettings)
	for _, kind := range launch.BuiltinKinds() {
		name := string(kind)
		entry, ok := agentsMap[name]
		if !ok {
			continue
		}
		var override agentsapi.AgentSettings
		if executable, ok := entry["executablePath"].(string); ok && strings.TrimSpace(executable) != "" {
			value := strings.TrimSpace(executable)
			override.ExecutablePath = &value
		}
		if extra := stringSliceFromValues(entry["extraArguments"]); len(extra) > 0 {
			override.ExtraArguments = extra
		}
		if override.ExecutablePath != nil || len(override.ExtraArguments) > 0 {
			out[name] = override
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// launchSettingsForKind reads the ACP launch overrides for one agent kind.
func launchSettingsForKind(values map[string]any, agentKind string) launch.Settings {
	var settings launch.Settings
	entry := agentEntriesFromValues(values)[agentKind]
	if entry == nil {
		return settings
	}
	if executable, ok := entry["executablePath"].(string); ok {
		settings.ExecutablePath = strings.TrimSpace(executable)
	}
	settings.ExtraArguments = stringSliceFromValues(entry["extraArguments"])
	return settings
}

// agentEntriesFromValues reads the "agents" settings value. The settings store
// encodes it as Swift name/object pairs ([]any with alternating kind string and
// object); older callers and tests may pass a plain map instead, so both shapes
// are accepted.
func agentEntriesFromValues(values map[string]any) map[string]map[string]any {
	if len(values) == 0 {
		return nil
	}
	switch raw := values["agents"].(type) {
	case map[string]any:
		out := make(map[string]map[string]any, len(raw))
		for kind, entry := range raw {
			if object, ok := entry.(map[string]any); ok {
				out[kind] = object
			}
		}
		return out
	case []any:
		out := make(map[string]map[string]any)
		for i := 0; i+1 < len(raw); i += 2 {
			kind, ok := raw[i].(string)
			if !ok {
				continue
			}
			if entry, ok := raw[i+1].(map[string]any); ok {
				out[kind] = entry
			}
		}
		return out
	default:
		return nil
	}
}

func stringSliceFromValues(raw any) []string {
	switch list := raw.(type) {
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if value, ok := item.(string); ok {
				out = append(out, value)
			}
		}
		return out
	case []string:
		return append([]string(nil), list...)
	default:
		return nil
	}
}

// validateCacheTarget checks the generic cache RPC table/key pair. The quota
// snapshot table is reserved for quota.* and must never be touched here.
func (h *handler) validateCacheTarget(tbl, key, keyField string) (*remotecache.Store, error) {
	tbl = strings.TrimSpace(tbl)
	if tbl == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "tbl is required")
	}
	if strings.TrimSpace(key) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "%s is required", keyField)
	}
	if tbl == agentopts.TableQuotaSnapshot {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "quota_snap_v4 is managed by quota.*")
	}
	if h.remoteCache == nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "remote cache is unavailable")
	}
	return h.remoteCache, nil
}

func (h *handler) handleCacheGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.CacheGetParams
	if err := decodeAgentOptionsParams(raw, &p); err != nil {
		return nil, err
	}
	cache, err := h.validateCacheTarget(p.Table, p.Key, "key")
	if err != nil {
		return nil, err
	}
	value, found := cache.Get(p.Table, p.Key)
	return agentopts.CacheGetResult{Value: value, Found: found}, nil
}

func (h *handler) handleCachePut(_ context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.CachePutParams
	if err := decodeAgentOptionsParams(raw, &p); err != nil {
		return nil, err
	}
	cache, err := h.validateCacheTarget(p.Table, p.Key, "key")
	if err != nil {
		return nil, err
	}
	if len(p.Value) > agentopts.MaxCacheValueBytes {
		return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "value exceeds %d bytes", agentopts.MaxCacheValueBytes)
	}
	cache.Put(p.Table, p.Key, p.Value)
	return agentopts.CacheOKResult{OK: true}, nil
}

func (h *handler) handleCacheDelete(_ context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.CacheDeleteParams
	if err := decodeAgentOptionsParams(raw, &p); err != nil {
		return nil, err
	}
	cache, err := h.validateCacheTarget(p.Table, p.Key, "key")
	if err != nil {
		return nil, err
	}
	cache.Delete(p.Table, p.Key)
	return agentopts.CacheOKResult{OK: true}, nil
}

// handleCacheDeletePrefix deletes every key in one table that starts with the
// prefix. The prefix must be non-empty: an empty prefix would wipe the whole
// table and is almost always a caller bug.
func (h *handler) handleCacheDeletePrefix(_ context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.CacheDeletePrefixParams
	if err := decodeAgentOptionsParams(raw, &p); err != nil {
		return nil, err
	}
	cache, err := h.validateCacheTarget(p.Table, p.Prefix, "prefix")
	if err != nil {
		return nil, err
	}
	deleted := 0
	for _, key := range cache.Keys(p.Table) {
		if strings.HasPrefix(key, p.Prefix) {
			cache.Delete(p.Table, key)
			deleted++
		}
	}
	return agentopts.CacheDeletePrefixResult{Deleted: deleted}, nil
}
