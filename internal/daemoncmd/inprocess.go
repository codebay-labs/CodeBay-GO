package daemoncmd

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/agentsapi"
	"github.com/codebay-labs/codebay-go/internal/aiapi"
	"github.com/codebay-labs/codebay-go/internal/diffnotes"
	"github.com/codebay-labs/codebay-go/internal/diffnotesapi"
	"github.com/codebay-labs/codebay-go/internal/filesapi"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/projectsapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/sessionapi"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/settingsapi"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
	"github.com/codebay-labs/codebay-go/internal/systemapi"
	"github.com/codebay-labs/codebay-go/internal/tabs"
	"github.com/codebay-labs/codebay-go/internal/tabsapi"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/codebay-labs/codebay-go/internal/workspaceapi"
)

// ErrInProcessClosed is returned when a call arrives after Close.
var ErrInProcessClosed = errors.New("daemoncmd: in-process control plane is closed")

// InProcess is a lightweight daemon control plane that answers local desktop
// RPCs inside the caller's process. Headless fixtures and tests use it so they
// exercise the same local handlers and authentication middleware as the daemon
// without a socket, a child process, or any background daemon subsystem
// (channels, cron, remote SSH, power guard or pairing).
type InProcess struct {
	mu          sync.RWMutex
	reg         *rpc.Registry
	index       *indexdb.Store
	quota       *quotaCoordinator
	remoteCache *remotecache.Store
	hosts       *hostrouter.Router
	closed      bool
}

// NewInProcess opens the configured local data files and registers only the
// local desktop data surface. It starts no goroutines and opens no channel,
// cron, relay or idempotency database; callers must call Close.
func NewInProcess() (*InProcess, error) {
	index, err := indexdb.Open(paths.SessionIndex())
	if err != nil {
		return nil, err
	}
	reg := rpc.NewRegistry()
	filesapi.RegisterDesktop(reg)
	noBroadcast := func(string, any) {}

	system := systemapi.NewWithInstance(reg, rpc.NewHub(), ipc.ProtocolVersion, protocol.NewInstanceID())
	reg.RegisterWithMeta("describe", rpc.PublicMeta(true), system.Describe)
	reg.RegisterWithMeta(protocol.MethodDaemonDescribe, rpc.PublicMeta(true), system.Describe)
	reg.RegisterWithMeta(protocol.MethodPing, rpc.PublicMeta(true), func(context.Context, json.RawMessage) (any, error) {
		return map[string]bool{"pong": true}, nil
	})
	reg.RegisterWithMeta(protocol.MethodVersion, rpc.PublicMeta(true), func(context.Context, json.RawMessage) (any, error) {
		return map[string]any{"protocol": ipc.ProtocolVersion}, nil
	})

	sessions := sessionapi.New(index)
	reg.RegisterWithMeta(protocol.MethodSessionsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessions.List)
	reg.RegisterWithMeta(protocol.MethodSessionsSearch, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessions.Search)
	reg.RegisterWithMeta(protocol.MethodSessionsArchive, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), sessions.Archive)
	reg.RegisterWithMeta("index.status", rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessions.Status)

	projectStore := projects.Open(paths.ProjectsFile())
	projectAPI := projectsapi.New(projectStore, index)
	projectAPI.SetBroadcast(noBroadcast)
	reg.RegisterWithMeta(protocol.MethodProjectsList, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead), projectAPI.List)
	reg.RegisterWithMeta(protocol.MethodProjectsAdd, rpc.LocalOnlyMeta(true, false), projectAPI.Add)
	reg.RegisterWithMeta(protocol.MethodProjectsRemove, rpc.LocalOnlyMeta(true, false), projectAPI.Remove)
	reg.RegisterWithMeta(protocol.MethodProjectsRename, rpc.LocalOnlyMeta(true, false), projectAPI.Rename)
	reg.RegisterWithMeta(protocol.MethodProjectsRelocate, rpc.LocalOnlyMeta(true, false), projectAPI.Relocate)
	reg.RegisterWithMeta(protocol.MethodProjectsTouch, rpc.LocalOnlyMeta(true, true), projectAPI.Touch)
	reg.RegisterWithMeta(protocol.MethodProjectsSetGroup, rpc.LocalOnlyMeta(true, false), projectAPI.SetGroupPath)
	reg.RegisterWithMeta(protocol.MethodProjectsSetRemote, rpc.LocalOnlyMeta(true, false), projectAPI.SetRemote)
	reg.RegisterWithMeta(protocol.MethodProjectsSetSharing, rpc.LocalOnlyMeta(true, false), projectAPI.SetSharing)
	reg.RegisterWithMeta(protocol.MethodProjectsSetGitRepos, rpc.LocalOnlyMeta(true, false), projectAPI.SetGitRepos)

	tabAPI := tabsapi.New(tabs.Open(paths.TerminalTabsFile()))
	tabAPI.SetBroadcast(noBroadcast)
	reg.RegisterWithMeta(protocol.MethodTabsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), tabAPI.List)
	reg.RegisterWithMeta(protocol.MethodTabsSave, rpc.LocalOnlyMeta(true, true), tabAPI.Save)
	reg.RegisterWithMeta(protocol.MethodTabsReorder, rpc.LocalOnlyMeta(true, true), tabAPI.Reorder)
	reg.RegisterWithMeta(protocol.MethodTabsRemoveWorkspace, rpc.LocalOnlyMeta(true, true), tabAPI.RemoveWorkspace)

	workspaceAPI := workspaceapi.New(workspace.Open(paths.WorkspaceFile()))
	workspaceAPI.SetBroadcast(noBroadcast)
	reg.RegisterWithMeta(protocol.MethodWorkspaceGet, rpc.LocalOnlyMeta(false, true), workspaceAPI.Get)
	reg.RegisterWithMeta(protocol.MethodWorkspaceSave, rpc.LocalOnlyMeta(true, true), workspaceAPI.Save)

	diffnotesAPI := diffnotesapi.New(diffnotes.Open(paths.DiffNotesFile()))
	diffnotesAPI.SetBroadcast(noBroadcast)
	reg.RegisterWithMeta(protocol.MethodDiffnotesList, rpc.LocalOnlyMeta(false, true), diffnotesAPI.List)
	reg.RegisterWithMeta(protocol.MethodDiffnotesAdd, rpc.LocalOnlyMeta(true, false), diffnotesAPI.Add)
	reg.RegisterWithMeta(protocol.MethodDiffnotesDelete, rpc.LocalOnlyMeta(true, false), diffnotesAPI.Delete)
	reg.RegisterWithMeta(protocol.MethodDiffnotesClear, rpc.LocalOnlyMeta(true, true), diffnotesAPI.Clear)

	agents := agentsapi.New(index)
	reg.RegisterWithMeta(protocol.MethodAgentsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agents.Kinds)
	reg.RegisterWithMeta(protocol.MethodAgentsScan, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agents.Scan)
	reg.RegisterWithMeta(protocol.MethodAgentsResolve, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agents.Resolve)

	settingsStore := settings.Open(paths.SettingsFile())
	settingsAPI := settingsapi.New(settingsStore)
	reg.RegisterWithMeta(protocol.MethodSettingsGet, rpc.LocalOnlyMeta(false, true), settingsAPI.Get)
	reg.RegisterWithMeta(protocol.MethodSettingsPatch, rpc.LocalOnlyMeta(true, false), settingsAPI.Patch)
	reg.RegisterWithMeta(protocol.MethodSettingsReplace, rpc.LocalOnlyMeta(true, false), settingsAPI.Replace)
	reg.RegisterWithMeta(settingsapi.MethodMarkMigrated, rpc.LocalOnlyMeta(true, true), settingsAPI.MarkMigrated)

	// The AI surface keeps the same local-only metadata as the daemon. The
	// in-process plane shares the local data directory and settings, so its key
	// store and outbound proxy follow the same files as the daemon.
	aiService := aiapi.New()
	reg.RegisterWithMeta(protocol.MethodAIComplete, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		return aiService.Complete(ctx, params)
	})
	reg.RegisterWithMeta(protocol.MethodAIKeyStatus, rpc.LocalOnlyMeta(false, true), aiService.KeyStatus)
	reg.RegisterWithMeta(protocol.MethodAIKeySet, rpc.LocalOnlyMeta(true, true), aiService.KeySet)
	reg.RegisterWithMeta(protocol.MethodAICompletion, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		return aiService.Completion(ctx, params)
	})
	reg.RegisterWithMeta(protocol.MethodAIInlineEdit, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		return aiService.InlineEdit(ctx, params)
	})

	quotaCache, err := remotecache.Open(paths.RemoteCacheDB())
	if err != nil {
		_ = index.Close()
		return nil, err
	}
	quotaCoord := newQuotaCoordinator(quota.NewService(), quota.NewStore(), quotaCache, settingsStore, projectStore, nil, noBroadcast, nil)
	quotaCoord.releaseCacheOwnership()
	registerQuotaRPCs(reg, quotaCoord)
	// The in-process plane has no ACP runtime, channels or remote bridge, but
	// it serves the same catalog, options and transitional cache RPCs against
	// its shared cache and local stores. Refresh reports a controlled error.
	optionsHandler := &handler{
		remoteCache:   quotaCache,
		projectsStore: projectStore,
		settingsStore: settingsStore,
		agentsAPI:     agents,
		skillsAPI:     skillsapi.New(),
		rpc:           reg,
	}
	registerAgentOptionsRPCs(reg, optionsHandler)

	// The in-process plane has no SSH transport, but it registers the same
	// hosts.* metadata shape as the daemon so metadata and contract checks stay
	// uniform. With no configured hosts every host-addressed call fails with
	// host_unavailable instead of touching the network.
	hostSvc := &hostService{broadcast: noBroadcast}
	hostSvc.router = hostrouter.New(hostrouter.Options{PulseInterval: -1})
	optionsHandler.hosts = hostSvc
	optionsHandler.registerHostRPCs()

	reg.Use(rpc.AuthMiddleware(reg, nil))
	reg.Use(rpc.HostRouteMiddleware(reg, hostSvc))
	if err := reg.ValidateAllMeta(); err != nil {
		_ = index.Close()
		_ = quotaCoord.Close()
		_ = quotaCache.Close()
		return nil, err
	}
	return &InProcess{reg: reg, index: index, quota: quotaCoord, remoteCache: quotaCache, hosts: hostSvc.router}, nil
}

// Close releases the stores held by the in-process control plane and makes
// further calls fail with ErrInProcessClosed.
func (p *InProcess) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.index != nil {
		_ = p.index.Close()
		p.index = nil
	}
	if p.quota != nil {
		_ = p.quota.Close()
		p.quota = nil
	}
	if p.remoteCache != nil {
		_ = p.remoteCache.Close()
		p.remoteCache = nil
	}
	if p.hosts != nil {
		p.hosts.Close()
		p.hosts = nil
	}
}

// Call runs one local control-plane RPC and decodes its result into out. It
// goes through the registry's middleware chain as a local IPC caller, so
// authentication and validation behave as they do in the daemon.
func (p *InProcess) Call(ctx context.Context, method string, params, out any) error {
	var rawParams json.RawMessage
	if params != nil {
		encoded, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = encoded
	}
	payload, err := json.Marshal(protocol.Request{ID: json.RawMessage("1"), Method: method, Params: rawParams})
	if err != nil {
		return err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return ErrInProcessClosed
	}
	local := protocol.WithCaller(ctx, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	respBytes := p.reg.Handle(local, payload)
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out == nil || len(resp.Result) == 0 {
		return nil
	}
	return json.Unmarshal(resp.Result, out)
}
