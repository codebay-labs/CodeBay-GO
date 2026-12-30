package chatbridge

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
)

const (
	memberOptionsRefreshTimeout = 18 * time.Second
	maxWorkspaceOptions         = 200
	maxHostOptions              = 100
	maxSkillOptions             = 200
	maxSkillDescBytes           = 256
	memberAgentsCacheTable      = "channel-agents"
	memberOptionsCacheTable     = "member-options"
	coverCatalogCacheTable      = "catalog"
)

// MemberOptionsRequest captures query parameters for GET /v1/member-options.
type MemberOptionsRequest struct {
	Remote    string
	AgentKind string
	WorkDir   string
	Model     string
	Refresh   bool
}

// WorkspaceOption describes one registered desktop workspace.
type WorkspaceOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"`
}

// HostOption summarizes one known execution host (local or SSH).
type HostOption struct {
	Host         string `json:"host"`
	Connected    bool   `json:"connected"`
	Reconnecting bool   `json:"reconnecting,omitempty"`
	Error        string `json:"error,omitempty"`
}

// EngineOption describes one built-in agent engine and whether it is detected.
type EngineOption struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
}

// BiliOptionStatus reports context-engine readiness for the requested host.
type BiliOptionStatus struct {
	ContextEngine  string `json:"context_engine,omitempty"`
	NodeInstalled  bool   `json:"node_installed,omitempty"`
	BiliInstalled  bool   `json:"bili_installed,omitempty"`
	Ready          bool   `json:"ready,omitempty"`
	Running        bool   `json:"running,omitempty"`
	EffectiveReady bool   `json:"effective_ready,omitempty"`
	Unknown        bool   `json:"unknown,omitempty"`
}

// ChoiceOption is one model, thinking-level, or permission-mode choice.
type ChoiceOption struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
}

// SkillOption describes one discovered agent skill.
type SkillOption struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Scope       string `json:"scope,omitempty"`
}

// MemberOptionsResponse is the payload of GET /v1/member-options.
type MemberOptionsResponse struct {
	Remote        string                    `json:"remote,omitempty"`
	AgentKind     string                    `json:"agent_kind,omitempty"`
	WorkDir       string                    `json:"work_dir,omitempty"`
	Workspaces    []WorkspaceOption         `json:"workspaces"`
	Hosts         []HostOption              `json:"hosts"`
	Engines       []EngineOption            `json:"engines"`
	EnginesCached bool                      `json:"engines_cached,omitempty"`
	Bili          BiliOptionStatus          `json:"bili"`
	Models        []ChoiceOption            `json:"models"`
	Thoughts      []ChoiceOption            `json:"thoughts"`
	ModelThoughts map[string][]ChoiceOption `json:"model_thoughts,omitempty"`
	Modes         []ChoiceOption            `json:"modes"`
	CurrentMode   string                    `json:"current_mode,omitempty"`
	Skills        []SkillOption             `json:"skills"`
	CatalogAt     int64                     `json:"catalog_at,omitempty"`
	Cached        bool                      `json:"cached,omitempty"`
	Refreshed     bool                      `json:"refreshed,omitempty"`
	RefreshError  string                    `json:"refresh_error,omitempty"`
}

type memberOptionsBackend interface {
	memberOptions(ctx context.Context, req MemberOptionsRequest) (MemberOptionsResponse, error)
}

type cachedAgentCatalog struct {
	At            int64                        `json:"at"`
	Config        []acp.ConfigOption           `json:"config"`
	Modes         []acp.ModeOption             `json:"modes"`
	CurrentMode   string                       `json:"current_mode"`
	Commands      []acp.Command                `json:"commands"`
	ModelThoughts map[string][]acp.ConfigValue `json:"model_thoughts,omitempty"`
}

func memberOptionsCacheKey(remote, kind string) string {
	return strings.TrimSpace(remote) + "|" + strings.TrimSpace(kind)
}

func catalogCacheKey(remote, kind, dir string) string {
	return strings.TrimSpace(remote) + "|" + strings.TrimSpace(kind) + "|" + strings.TrimSpace(dir)
}

func mergeCachedCatalog(prev, next cachedAgentCatalog) cachedAgentCatalog {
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

func openCacheSQLite(path string, readOnly bool) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("empty cache path")
	}
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(2000)")
	if readOnly {
		q.Set("mode", "ro")
	}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func readCacheValue(cachePath, tbl, key string) (string, bool) {
	db, err := openCacheSQLite(cachePath, true)
	if err != nil {
		return "", false
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(`SELECT v FROM kv WHERE tbl=? AND k=?`, tbl, key).Scan(&v); err != nil {
		return "", false
	}
	return v, true
}

func writeCacheValue(cachePath, tbl, key, val string) {
	db, err := openCacheSQLite(cachePath, false)
	if err != nil {
		return
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS kv (
		tbl TEXT NOT NULL, k TEXT NOT NULL, v TEXT NOT NULL, at INTEGER NOT NULL,
		PRIMARY KEY (tbl, k))`); err != nil {
		return
	}
	_, _ = db.Exec(`INSERT INTO kv(tbl,k,v,at) VALUES(?,?,?,?)
		ON CONFLICT(tbl,k) DO UPDATE SET v=excluded.v, at=excluded.at`,
		tbl, key, val, time.Now().UnixMilli())
}

func loadCachedCatalog(cachePath, remote, kind, workDir string) (cachedAgentCatalog, bool) {
	if strings.TrimSpace(cachePath) == "" || strings.TrimSpace(kind) == "" {
		return cachedAgentCatalog{}, false
	}
	var cached cachedAgentCatalog
	ok := false
	if raw, found := readCacheValue(cachePath, memberOptionsCacheTable, memberOptionsCacheKey(remote, kind)); found {
		if json.Unmarshal([]byte(raw), &cached) == nil && (len(cached.Config) > 0 || len(cached.Modes) > 0) {
			ok = true
		}
	}
	if strings.TrimSpace(workDir) != "" {
		if raw, found := readCacheValue(cachePath, coverCatalogCacheTable, catalogCacheKey(remote, kind, workDir)); found {
			var cover cachedAgentCatalog
			if json.Unmarshal([]byte(raw), &cover) == nil && len(cover.Config) > 0 && (!ok || cover.At > cached.At) {
				cached = mergeCachedCatalog(cached, cover)
				ok = true
			}
		}
	}
	return cached, ok
}

func saveCachedCatalog(cachePath, remote, kind string, next cachedAgentCatalog) cachedAgentCatalog {
	kind = strings.TrimSpace(kind)
	if kind == "" || (len(next.Config) == 0 && len(next.Modes) == 0) {
		return next
	}
	if next.At == 0 {
		next.At = time.Now().Unix()
	}
	prev, _ := loadCachedCatalog(cachePath, remote, kind, "")
	merged := mergeCachedCatalog(prev, next)
	if strings.TrimSpace(cachePath) != "" {
		if raw, err := json.Marshal(merged); err == nil {
			writeCacheValue(cachePath, memberOptionsCacheTable, memberOptionsCacheKey(remote, kind), string(raw))
		}
	}
	return merged
}

func choiceOptionsFromConfig(values []acp.ConfigValue) []ChoiceOption {
	if len(values) == 0 {
		return []ChoiceOption{}
	}
	out := make([]ChoiceOption, 0, len(values))
	for _, v := range values {
		name := strings.TrimSpace(v.Name)
		if name == "" {
			name = acp.HumanValue(v.Value)
		}
		out = append(out, ChoiceOption{
			Value:       v.Value,
			Name:        name,
			Description: clipChatText(strings.TrimSpace(v.Description), maxSkillDescBytes, false),
			Group:       strings.TrimSpace(firstNonEmpty(v.GroupName, v.Group)),
		})
	}
	return out
}

func modeChoicesFromCatalog(config []acp.ConfigOption, modes []acp.ModeOption, currentMode string) ([]ChoiceOption, string) {
	for _, opt := range config {
		if (opt.Category == "mode" || opt.ID == "mode") && len(opt.Options) > 0 {
			return choiceOptionsFromConfig(opt.Options), opt.CurrentValue
		}
	}
	if len(modes) > 0 {
		out := make([]ChoiceOption, 0, len(modes))
		for _, m := range modes {
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = acp.HumanValue(m.ID)
			}
			out = append(out, ChoiceOption{
				Value:       m.ID,
				Name:        name,
				Description: clipChatText(strings.TrimSpace(m.Description), maxSkillDescBytes, false),
			})
		}
		return out, currentMode
	}
	return []ChoiceOption{}, currentMode
}

func thoughtsFromCatalog(cat cachedAgentCatalog, selectedModel string) ([]ChoiceOption, map[string][]ChoiceOption) {
	var modelThoughts map[string][]ChoiceOption
	if len(cat.ModelThoughts) > 0 {
		modelThoughts = make(map[string][]ChoiceOption, len(cat.ModelThoughts))
		for k, opts := range cat.ModelThoughts {
			modelThoughts[k] = choiceOptionsFromConfig(opts)
		}
	}
	selected := strings.TrimSpace(selectedModel)
	if selected != "" && len(cat.ModelThoughts[selected]) > 0 {
		return choiceOptionsFromConfig(cat.ModelThoughts[selected]), modelThoughts
	}
	thoughtOpt, _ := acp.FindConfig(cat.Config, "thought_level")
	return choiceOptionsFromConfig(thoughtOpt.Options), modelThoughts
}

func buildEngineOptions(installed map[string]string) []EngineOption {
	kinds := launch.BuiltinKinds()
	out := make([]EngineOption, 0, len(kinds))
	for _, k := range kinds {
		ag, err := launch.Builtin(k)
		if err != nil {
			continue
		}
		kind := string(k)
		_, ok := installed[kind]
		out = append(out, EngineOption{Kind: kind, Name: ag.Name, Installed: ok})
	}
	return out
}

func settingsMap(raw map[string]any, keys ...string) map[string]any {
	cur := raw
	for _, k := range keys {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func agentSettingsFromValues(values map[string]any) map[string]map[string]any {
	agentsMap := settingsMap(values, "agents")
	if len(agentsMap) == 0 {
		return nil
	}
	out := make(map[string]map[string]any)
	for _, k := range launch.BuiltinKinds() {
		kind := string(k)
		entry, ok := agentsMap[kind].(map[string]any)
		if !ok {
			continue
		}
		overrides := make(map[string]any)
		if exe, ok := entry["executablePath"].(string); ok && strings.TrimSpace(exe) != "" {
			overrides["executable_path"] = strings.TrimSpace(exe)
		}
		if args, ok := entry["extraArguments"].([]any); ok && len(args) > 0 {
			extra := make([]string, 0, len(args))
			for _, item := range args {
				if s, ok := item.(string); ok {
					extra = append(extra, s)
				}
			}
			if len(extra) > 0 {
				overrides["extra_arguments"] = extra
			}
		}
		if len(overrides) > 0 {
			out[kind] = overrides
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func launchSettingsForKind(values map[string]any, kind string) launch.Settings {
	var st launch.Settings
	entry := settingsMap(values, "agents", kind)
	if entry == nil {
		return st
	}
	if exe, ok := entry["executablePath"].(string); ok {
		st.ExecutablePath = strings.TrimSpace(exe)
	}
	if args, ok := entry["extraArguments"].([]any); ok {
		for _, item := range args {
			if s, ok := item.(string); ok {
				st.ExtraArguments = append(st.ExtraArguments, s)
			}
		}
	}
	return st
}

func (b *IPCBackend) memberOptions(ctx context.Context, req MemberOptionsRequest) (MemberOptionsResponse, error) {
	remote := strings.TrimSpace(req.Remote)
	agentKind := strings.TrimSpace(req.AgentKind)
	workDir := strings.TrimSpace(req.WorkDir)
	selectedModel := strings.TrimSpace(req.Model)

	resp := MemberOptionsResponse{
		Remote:     remote,
		AgentKind:  agentKind,
		WorkDir:    workDir,
		Workspaces: []WorkspaceOption{},
		Hosts:      []HostOption{},
		Engines:    buildEngineOptions(nil),
		Models:     []ChoiceOption{},
		Thoughts:   []ChoiceOption{},
		Modes:      []ChoiceOption{},
		Skills:     []SkillOption{},
	}

	hostMap := map[string]HostOption{}
	addHost := func(host string) {
		h := strings.TrimSpace(host)
		if h == "" {
			return
		}
		if _, exists := hostMap[h]; !exists {
			hostMap[h] = HostOption{Host: h}
		}
	}

	// 1. Registered workspaces.
	var projRes struct {
		Projects []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Path   string `json:"path"`
			Remote string `json:"remote"`
		} `json:"projects"`
	}
	if err := b.call(ctx, protocol.MethodProjectsList, struct{}{}, &projRes); err != nil {
		return MemberOptionsResponse{}, err
	}
	for _, pr := range projRes.Projects {
		if len(resp.Workspaces) < maxWorkspaceOptions {
			resp.Workspaces = append(resp.Workspaces, WorkspaceOption{
				ID:     pr.ID,
				Name:   pr.Name,
				Path:   pr.Path,
				Remote: strings.TrimSpace(pr.Remote),
			})
		}
		addHost(pr.Remote)
	}

	// 2. Best-effort hosts from channels and remote SSH status.
	var mobileChannels []wireChannel
	if err := b.call(ctx, protocol.MethodChannelsList, map[string]any{"mobile": true}, &mobileChannels); err == nil {
		for _, ch := range mobileChannels {
			for _, m := range ch.Members {
				addHost(m.Remote)
			}
		}
	}
	var remoteStatus map[string]HostOption
	if err := b.call(ctx, protocol.MethodChannelsRemoteStatus, struct{}{}, &remoteStatus); err == nil {
		for host, st := range remoteStatus {
			h := strings.TrimSpace(firstNonEmpty(st.Host, host))
			if h == "" {
				continue
			}
			hostMap[h] = HostOption{
				Host:         h,
				Connected:    st.Connected,
				Reconnecting: st.Reconnecting,
				Error:        clipChatText(strings.TrimSpace(st.Error), maxSkillDescBytes, false),
			}
		}
	}
	hostNames := make([]string, 0, len(hostMap))
	for h := range hostMap {
		hostNames = append(hostNames, h)
	}
	sort.Strings(hostNames)
	if len(hostNames) > maxHostOptions {
		hostNames = hostNames[:maxHostOptions]
	}
	for _, h := range hostNames {
		resp.Hosts = append(resp.Hosts, hostMap[h])
	}

	// 3. Engines and context-engine readiness (never impersonate a remote host with local probes).
	var localSettings map[string]any
	if remote == "" {
		var settingsRes struct {
			Settings map[string]any `json:"settings"`
		}
		if err := b.call(ctx, protocol.MethodSettingsGet, struct{}{}, &settingsRes); err == nil {
			localSettings = settingsRes.Settings
		}
		contextEngine := acpservice.ContextEngineFromValues(localSettings)
		agentParams := map[string]any{}
		if overrides := agentSettingsFromValues(localSettings); len(overrides) > 0 {
			agentParams["agents"] = overrides
		}
		var agentsRes struct {
			Installed map[string]string   `json:"installed"`
			Bili      *bilicontext.Status `json:"bili"`
		}
		if err := b.call(ctx, protocol.MethodAgentsList, agentParams, &agentsRes); err == nil {
			resp.Engines = buildEngineOptions(agentsRes.Installed)
			if agentsRes.Bili != nil {
				resp.Bili = BiliOptionStatus{
					ContextEngine:  contextEngine,
					NodeInstalled:  agentsRes.Bili.NodeInstalled,
					BiliInstalled:  agentsRes.Bili.BiliInstalled,
					Ready:          agentsRes.Bili.Ready,
					Running:        agentsRes.Bili.Running,
					EffectiveReady: contextEngine == acpservice.ContextEngineBuiltin || agentsRes.Bili.Ready,
				}
			}
		}
		if agentsRes.Bili == nil {
			var bili bilicontext.Status
			if err := b.call(ctx, protocol.MethodBiliStatus, struct{}{}, &bili); err == nil {
				resp.Bili = BiliOptionStatus{
					ContextEngine:  contextEngine,
					NodeInstalled:  bili.NodeInstalled,
					BiliInstalled:  bili.BiliInstalled,
					Ready:          bili.Ready,
					Running:        bili.Running,
					EffectiveReady: contextEngine == acpservice.ContextEngineBuiltin || bili.Ready,
				}
			} else {
				resp.Bili = BiliOptionStatus{
					ContextEngine:  contextEngine,
					EffectiveReady: contextEngine == acpservice.ContextEngineBuiltin,
					Unknown:        contextEngine != acpservice.ContextEngineBuiltin,
				}
			}
		}
	} else {
		resp.Bili = BiliOptionStatus{Unknown: true}
		if raw, found := readCacheValue(b.CachePath, memberAgentsCacheTable, "ssh:"+remote); found {
			var installs map[string]string
			if json.Unmarshal([]byte(raw), &installs) == nil {
				resp.Engines = buildEngineOptions(installs)
				resp.EnginesCached = true
			}
		}
	}

	// 4. Cached models / thoughts / modes.
	cat, hasCat := loadCachedCatalog(b.CachePath, remote, agentKind, workDir)
	if hasCat {
		resp.Cached = true
		resp.CatalogAt = cat.At
	}

	// 5. Explicit refresh via a temporary local ACP session.
	if req.Refresh {
		if remote != "" {
			resp.RefreshError = "remote refresh requires desktop connection"
		} else if agentKind == "" || workDir == "" {
			resp.RefreshError = "agent_kind and work_dir are required to refresh options"
		} else {
			refreshed, err := b.refreshLocalMemberOptions(ctx, agentKind, workDir, selectedModel, localSettings)
			if err != nil {
				resp.RefreshError = clipChatText(err.Error(), maxSkillDescBytes, false)
			} else {
				cat = saveCachedCatalog(b.CachePath, "", agentKind, refreshed)
				hasCat = true
				resp.Refreshed = true
				resp.Cached = false
				resp.CatalogAt = cat.At
			}
		}
	}

	modelOpt, _ := acp.FindConfig(cat.Config, "model")
	models := choiceOptionsFromConfig(modelOpt.Options)
	thoughts, modelThoughts := thoughtsFromCatalog(cat, selectedModel)
	modes, currentMode := modeChoicesFromCatalog(cat.Config, cat.Modes, cat.CurrentMode)

	// 6. Best-effort fallback from active local ACP sessions.
	if remote == "" && agentKind != "" && (len(models) == 0 || len(thoughts) == 0 || len(modes) == 0) {
		var listRes struct {
			Sessions []struct {
				Agent       string             `json:"agent"`
				Cwd         string             `json:"cwd"`
				Config      []acp.ConfigOption `json:"config"`
				Modes       []acp.ModeOption   `json:"modes"`
				CurrentMode string             `json:"current_mode"`
			} `json:"sessions"`
		}
		if err := b.call(ctx, protocol.MethodAgentList, struct{}{}, &listRes); err == nil {
			cleanWorkDir := strings.TrimRight(workDir, "/")
			// Sort matching cwd sessions first.
			sort.SliceStable(listRes.Sessions, func(i, j int) bool {
				mi := cleanWorkDir != "" && strings.TrimRight(strings.TrimSpace(listRes.Sessions[i].Cwd), "/") == cleanWorkDir
				mj := cleanWorkDir != "" && strings.TrimRight(strings.TrimSpace(listRes.Sessions[j].Cwd), "/") == cleanWorkDir
				return mi && !mj
			})
			for _, sess := range listRes.Sessions {
				if strings.TrimSpace(sess.Agent) != agentKind {
					continue
				}
				if len(models) == 0 {
					if opt, ok := acp.FindConfig(sess.Config, "model"); ok && len(opt.Options) > 0 {
						models = choiceOptionsFromConfig(opt.Options)
					}
				}
				if len(thoughts) == 0 {
					if opt, ok := acp.FindConfig(sess.Config, "thought_level"); ok && len(opt.Options) > 0 {
						thoughts = choiceOptionsFromConfig(opt.Options)
					}
				}
				if len(modes) == 0 {
					ms, cur := modeChoicesFromCatalog(sess.Config, sess.Modes, sess.CurrentMode)
					if len(ms) > 0 {
						modes = ms
						if currentMode == "" {
							currentMode = cur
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
		var skillRes skillsapi.Result
		params := skillsapi.Params{Agent: agentKind, WorkDir: workDir}
		if err := b.call(ctx, protocol.MethodSkillsList, params, &skillRes); err == nil {
			for _, sk := range skillRes.Skills {
				if len(resp.Skills) >= maxSkillOptions {
					break
				}
				resp.Skills = append(resp.Skills, SkillOption{
					Name:        sk.Name,
					Description: clipChatText(strings.TrimSpace(sk.Description), maxSkillDescBytes, false),
					Scope:       sk.Scope,
				})
			}
		}
	}

	return resp, nil
}

func (b *IPCBackend) refreshLocalMemberOptions(ctx context.Context, agentKind, workDir, selectedModel string, localSettings map[string]any) (cachedAgentCatalog, error) {
	if b.Dispatch != nil {
		return cachedAgentCatalog{}, ErrLocalOnly
	}
	if strings.TrimSpace(b.Socket) == "" {
		return cachedAgentCatalog{}, ErrUnavailable
	}
	agent, err := launch.Builtin(launch.Kind(agentKind))
	if err != nil {
		return cachedAgentCatalog{}, ErrInvalid
	}
	settings := launchSettingsForKind(localSettings, agentKind)
	var argv []string
	var resolveRes struct {
		Argv []string `json:"argv"`
	}
	resolveReq := map[string]any{
		"acp": true,
		"request": map[string]any{
			"agent":    map[string]any{"Kind": agentKind, "Name": agent.Name, "Executable": agent.Executable},
			"settings": map[string]any{"ExecutablePath": settings.ExecutablePath, "ExtraArguments": settings.ExtraArguments},
		},
	}
	if err := b.call(ctx, protocol.MethodAgentsResolve, resolveReq, &resolveRes); err == nil && len(resolveRes.Argv) > 0 {
		argv = resolveRes.Argv
	} else {
		argv, err = agent.ACPCommand(settings)
		if err != nil {
			return cachedAgentCatalog{}, err
		}
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tempID := "chan:mobile-opt-" + hex.EncodeToString(rnd[:])

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(memberOptionsRefreshTimeout)
	}
	var dialer net.Dialer
	subConn, err := dialer.DialContext(ctx, "unix", b.Socket)
	if err != nil {
		return cachedAgentCatalog{}, classifyCallError(ctx, err)
	}
	defer subConn.Close()
	if err := subConn.SetDeadline(deadline); err != nil {
		return cachedAgentCatalog{}, ErrUnavailable
	}
	stopSub := context.AfterFunc(ctx, func() { _ = subConn.Close() })
	defer stopSub()

	subClient := ipc.NewClient(subConn)
	subReq, err := json.Marshal(struct {
		ID     string                   `json:"id"`
		Method string                   `json:"method"`
		Params protocol.SubscribeParams `json:"params"`
	}{
		ID:     "chatbridge-opt-sub",
		Method: "events.subscribe",
		Params: protocol.SubscribeParams{
			Kinds: []string{
				protocol.EventAgentMeta,
				protocol.EventAgentStatus,
				protocol.EventAgentRequest,
				protocol.EventAgentElicit,
				protocol.EventAgentExit,
			},
		},
	})
	if err != nil {
		return cachedAgentCatalog{}, ErrUpstream
	}
	subFrames, err := subClient.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: subReq}, func(t ipc.Type) bool {
		return t == ipc.TypeRPC || t == ipc.TypeError
	})
	if err != nil {
		return cachedAgentCatalog{}, classifyCallError(ctx, err)
	}
	if len(subFrames) == 0 || subFrames[len(subFrames)-1].Type == ipc.TypeError {
		return cachedAgentCatalog{}, ErrUpstream
	}
	var subResp struct {
		Error *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(subFrames[len(subFrames)-1].Payload, &subResp); err != nil || subResp.Error != nil {
		return cachedAgentCatalog{}, ErrUpstream
	}

	// Start the temporary session only after events.subscribe has been confirmed.
	startParams := acpservice.StartParams{
		ID:        tempID,
		ProjectID: "ch:options",
		Agent:     agentKind,
		Cwd:       workDir,
		Argv:      argv,
		Model:     selectedModel,
		Version:   "1",
	}
	if err := b.call(ctx, protocol.MethodAgentStart, startParams, nil); err != nil {
		return cachedAgentCatalog{}, err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = b.call(closeCtx, protocol.MethodAgentClose, map[string]any{"id": tempID}, nil)
	}()

	ready := false
	for {
		frame, err := subClient.Read()
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return cachedAgentCatalog{}, errors.New("loading options timed out")
			}
			return cachedAgentCatalog{}, classifyCallError(ctx, err)
		}
		if frame.Type != ipc.TypeRPC {
			continue
		}
		var ev protocol.Event
		if json.Unmarshal(frame.Payload, &ev) != nil || ev.Type == "" {
			continue
		}
		switch ev.Type {
		case protocol.EventAgentMeta:
			var meta acpservice.MetaEvent
			if json.Unmarshal(ev.Payload, &meta) != nil || meta.ID != tempID {
				continue
			}
			if !ready && len(meta.Config) == 0 && len(meta.Modes) == 0 {
				continue
			}
			return cachedAgentCatalog{
				At:          time.Now().Unix(),
				Config:      meta.Config,
				Modes:       meta.Modes,
				CurrentMode: meta.CurrentMode,
				Commands:    meta.Commands,
			}, nil
		case protocol.EventAgentStatus:
			var st acpservice.StatusEvent
			if json.Unmarshal(ev.Payload, &st) != nil || st.ID != tempID {
				continue
			}
			if st.Status == acpservice.StatusReady {
				ready = true
			}
			if st.Status == acpservice.StatusFailed {
				msg := strings.TrimSpace(st.Error)
				if msg == "" {
					msg = "could not start agent"
				}
				return cachedAgentCatalog{}, errors.New(msg)
			}
		case protocol.EventAgentRequest, protocol.EventAgentElicit, protocol.EventAgentExit:
			var head struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(ev.Payload, &head) != nil || head.ID != tempID {
				continue
			}
			return cachedAgentCatalog{}, errors.New("initialize the agent in a session before loading options")
		}
	}
}

func (s *Server) handleMemberOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, map[string]bool{
		"remote":     true,
		"agent_kind": true,
		"work_dir":   true,
		"model":      true,
		"refresh":    true,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	req := MemberOptionsRequest{
		Remote:    strings.TrimSpace(q["remote"]),
		AgentKind: strings.TrimSpace(q["agent_kind"]),
		WorkDir:   strings.TrimSpace(q["work_dir"]),
		Model:     strings.TrimSpace(q["model"]),
	}
	if !validTextField(req.Remote, maxFieldValueBytes, true, false) ||
		!validTextField(req.AgentKind, maxFieldValueBytes, true, false) ||
		!validTextField(req.WorkDir, maxFieldWorkDirBytes, true, false) ||
		!validTextField(req.Model, maxFieldValueBytes, true, false) {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	if raw, ok := q["refresh"]; ok {
		switch raw {
		case "1", "true":
			req.Refresh = true
		case "0", "false", "":
			req.Refresh = false
		default:
			writeError(w, http.StatusBadRequest, "invalid refresh")
			return
		}
	}
	backend, ok := s.backend.(memberOptionsBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	timeout := s.upstreamTimeout
	if req.Refresh && timeout >= DefaultUpstreamTimeout {
		timeout = memberOptionsRefreshTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	resp, err := backend.memberOptions(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, resp, maxMemberResponseBytes)
}
