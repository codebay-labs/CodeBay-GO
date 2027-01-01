// Package daemoncmd is the --daemon half of the codebay binary: the session
// daemon owns the client protocol, the PTYs, and the temporary grids. It runs
// in its own process so sessions outlive the window.
package daemoncmd

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentsapi"
	"github.com/codebay-labs/codebay-go/internal/aiapi"
	"github.com/codebay-labs/codebay-go/internal/attention"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/contextlaunch"
	"github.com/codebay-labs/codebay-go/internal/cron"
	"github.com/codebay-labs/codebay-go/internal/daemon"
	"github.com/codebay-labs/codebay-go/internal/diffnotes"
	"github.com/codebay-labs/codebay-go/internal/diffnotesapi"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/filesapi"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/lock"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/power"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/projectsapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/sessionapi"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/settingsapi"
	"github.com/codebay-labs/codebay-go/internal/shellenv"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
	"github.com/codebay-labs/codebay-go/internal/systemapi"
	"github.com/codebay-labs/codebay-go/internal/tabs"
	"github.com/codebay-labs/codebay-go/internal/tabsapi"
	"github.com/codebay-labs/codebay-go/internal/verifyapi"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/codebay-labs/codebay-go/internal/workspaceapi"
)

// Run serves the remote/standalone daemon on socket until SIGINT/SIGTERM and
// never returns normally. Independent pairing requires an explicit mesh configuration.
func Run(socket string) {
	serve(socket, false)
}

// RunLocal serves the app-managed local daemon on socket until SIGINT/SIGTERM.
// The desktop daemon also supports pairing without mesh configuration.
func RunLocal(socket string) {
	serve(socket, true)
}

func serve(socket string, localPairing bool) {
	if socket == "" {
		socket = paths.DaemonSocket()
	}
	// A daemon owns a data directory, not a socket: a second daemon must
	// never open shared stores even if a different build/socket is requested.
	h, err := lock.AcquireDaemonOwner(paths.DataDir(), paths.RuntimeDir(), socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, "daemon:", err)
		os.Exit(1)
	}
	defer h.Release()

	// A daemon reached over SSH gets a non-interactive PATH, which lacks the
	// toolchains a login shell adds. Without this, an acceptance check or a
	// capability probe on a remote host reports "not installed" for a program
	// that is there — a lie the router would then act on.
	shellenv.Apply()

	host := daemon.NewHost()
	reg := daemon.NewRegistry(host)
	host.OnOutput = reg.FeedAt
	host.OnExit = reg.Exit

	// The index is opened once, at startup: it is the only writer, and a failure
	// here is a configuration problem worth refusing to serve over.
	index, err := indexdb.Open(paths.SessionIndex())
	if err != nil {
		fmt.Fprintln(os.Stderr, "daemon: session index:", err)
		os.Exit(1)
	}
	defer index.Close()

	projectStore := projects.Open(paths.ProjectsFile())
	tabStore := tabs.Open(paths.TerminalTabsFile())
	workspaceStore := workspace.Open(paths.WorkspaceFile())
	diffnotesStore := diffnotes.Open(paths.DiffNotesFile())

	settingsStore := settings.Open(paths.SettingsFile())
	daemonHandler := newHandler(reg, host, index, projectStore, tabStore, workspaceStore, diffnotesStore, settingsStore)
	if daemonHandler.metaErr != nil {
		fmt.Fprintln(os.Stderr, "daemon: rpc init:", daemonHandler.metaErr)
		os.Exit(1)
	}
	exe, _ := os.Executable()
	contextEng := contextengine.New(contextengine.Options{Dir: filepath.Join(paths.DataDir(), "contextengine"), Exe: exe})
	daemonHandler.contextEngine = contextEng
	daemonHandler.agents.SetContextEngine(acpservice.NewBuiltinContextEngine(contextEng))
	backend := daemonHandler.mobileBackend()
	backend.MeshProjects = daemonHandler.mesh.projects
	backend.Mesh = daemonHandler.mesh.mobile
	backend.SelfAvatar = func() string {
		doc, err := settingsStore.Load()
		if err != nil {
			return ""
		}
		ui, _ := doc.Values["ui"].(map[string]any)
		key, _ := ui["channelAvatar"].(string)
		return key
	}
	daemonHandler.pairing = newPairingController(pairingDeps{
		sessionFile:      filepath.Join(paths.DataDir(), "phone-pairing.json"),
		enabled:          localPairing,
		tailscale:        chatbridge.NewCLITailscale(),
		backend:          backend,
		upstreamTimeout:  chatbridge.DefaultUpstreamTimeout,
		tailscaleTimeout: chatbridge.DefaultTailscaleTimeout,
	})
	daemonHandler.pairing.installScopeRevokedHandler(daemonHandler.handleScopeRevoked)
	if err := daemonHandler.mesh.start(localPairing); err != nil {
		fmt.Fprintln(os.Stderr, "daemon: mesh:", err)
		os.Exit(1)
	}
	reg.OnAttention = func(info daemon.Info, sig attention.Signal) {
		daemonHandler.broadcast(protocol.EventSessionAttention, map[string]any{
			"session": info, "reason": sig.Reason,
			"raised": sig.Kind == attention.SignalNeedsAttention,
		})
	}
	reg.OnExit = func(info daemon.Info, code int32, signal int) {
		daemonHandler.broadcast(protocol.EventSessionExit, map[string]any{
			"session": info, "code": code, "signal": signal,
		})
	}
	srv, err := ipc.Listen(socket, daemonHandler)
	if err != nil {
		fmt.Fprintln(os.Stderr, "daemon:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "daemon: listening on", socket)
	if daemonHandler.pairing != nil {
		daemonHandler.pairing.Resume()
	}

	// The loopback listener is opt-in: binding a port is a decision the user makes,
	// not one the daemon makes for them. CODEBAY_RPC_ADDR="127.0.0.1:7100" turns it
	// on, and the token file is created on first use.
	// Only the Unix IPC socket may manage pairing or read its QR payload. The
	// optional TCP and WebSocket listeners share this handler for everything
	// else, but refuse the pairing RPCs even after normal authentication.
	restrictedOptionalHandler := restrictPairingRPCs(daemonHandler)
	loopback, err := loopbackListener(restrictedOptionalHandler)
	if err != nil {
		fmt.Fprintln(os.Stderr, "daemon:", err)
		os.Exit(1)
	}
	if loopback != nil {
		defer loopback.Close()
	}
	// A browser cannot open a TCP socket, so a web client needs this one; it
	// carries the same binary frames over a WebSocket on the same port range.
	webSocket, err := webSocketListener(restrictedOptionalHandler)
	if err != nil {
		fmt.Fprintln(os.Stderr, "daemon:", err)
		os.Exit(1)
	}
	if webSocket != nil {
		defer webSocket.Close()
	}

	cronCtx, cronCancel := context.WithCancel(context.Background())
	if daemonHandler.cron != nil {
		daemonHandler.cron.Start(cronCtx)
	}

	stop := make(chan struct{})
	go tickLoop(reg, daemonHandler, stop)

	var stopOnce sync.Once
	stopDaemon := make(chan struct{})
	daemonHandler.stop = func() { stopOnce.Do(func() { close(stopDaemon) }) }
	select {
	case <-shutdownSignal():
	case <-stopDaemon:
	}
	daemonHandler.mesh.close()
	if daemonHandler.pairing != nil {
		daemonHandler.pairing.Shutdown()
	}
	close(stop)
	cronCancel()
	if daemonHandler.cron != nil {
		daemonHandler.cron.Stop()
	}
	if daemonHandler.power != nil {
		daemonHandler.power.Close()
	}
	// Ending the agents before the socket lets clients still read the last
	// status and exit events.
	daemonHandler.agents.CloseAll()
	if daemonHandler.contextEngine != nil {
		_ = daemonHandler.contextEngine.Close()
	}
	if daemonHandler.channels != nil {
		daemonHandler.channels.Close()
	}
	daemonHandler.runShutdownHooks()
	if daemonHandler.idem != nil {
		_ = daemonHandler.idem.Close()
	}
	// Hanging up the PTYs before the socket lets clients still read the EXIT frame.
	host.CloseAll()
	srv.Close()
	if daemonHandler.quota != nil {
		_ = daemonHandler.quota.Close()
	}
	if daemonHandler.remoteCache != nil {
		_ = daemonHandler.remoteCache.Close()
	}
}

func tickLoop(reg *daemon.Registry, h *handler, stop <-chan struct{}) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	ticks := 0
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			ticks++
			daemon.Tick(reg.All(), time.Now(), daemon.DefaultQuiet)
			// Expired idempotency rows are also cleaned lazily on claim; this
			// hourly sweep bounds the table for keys that are never retried.
			if h != nil && h.idem != nil && ticks%3600 == 0 {
				_, _ = h.idem.PurgeExpired()
			}
			if h != nil && h.power != nil {
				if h.agents != nil {
					h.power.SetActive("acp", h.agents.RunningCount())
				}
				if h.channels != nil && h.channels.Hub() != nil {
					h.power.SetActive("channels", h.channels.Hub().RunningCount())
				}
				if h.cron != nil {
					h.power.SetActive("cron", h.cron.RunningCount())
				}
			}
		}
	}
}

func preventSleepEnabled(store *settings.Store) bool {
	if store == nil {
		return true
	}
	doc, err := store.Load()
	if err != nil {
		return true
	}
	if raw, ok := doc.Values["general.preventSleepWhileAgentRunning"]; ok {
		if b, ok := raw.(bool); ok {
			return b
		}
	}
	return true
}

func disabledMachineHosts(store *settings.Store) []string {
	if store == nil {
		return nil
	}
	doc, err := store.Load()
	if err != nil {
		return nil
	}
	switch v := doc.Values["projectDisabledMachineHosts"].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// handler speaks the daemon's protocol: JSON for control, raw bytes for the
// data plane.
type handler struct {
	reg           *daemon.Registry
	host          *daemon.Host
	rpc           *rpc.Registry
	hub           *rpc.Hub
	agents        *acpservice.Service
	agentsAPI     *agentsapi.Service
	channels      *channelsapi.Service
	remoteBridge  *hostrouter.Router
	hosts         *hostService
	quota         *quotaCoordinator
	remoteCache   *remotecache.Store
	projectsStore *projects.Store
	settingsStore *settings.Store
	skillsAPI     *skillsapi.Service
	cron          *cron.Scheduler
	power         *power.Guard
	mesh          *meshManager
	pairing       *pairingController
	contextEngine *contextengine.Engine
	idem          *rpc.IdempotencyStore
	stop          func()

	mu    sync.Mutex
	conns map[string]*connState

	// evRing keeps recent broadcasts for polling clients: an exec-per-call
	// transport cannot hold a subscription open, so it asks for what it missed.
	// status events and stream deltas live in separate rings so long agent
	// output cannot evict the state window a reconnecting client needs.
	instanceID          string
	evMu                sync.Mutex
	eventWake           chan struct{}
	evSeq               uint64
	evRing              []ringEvent
	deltaRing           []ringEvent
	statusEvictedMaxSeq uint64
	deltaEvictedMaxSeq  uint64

	// authMu guards the transport attribution maps. Connections are local IPC
	// unless the optional loopback listener marks them; deviceConns tracks live
	// paired-device connections for immediate scope-revocation disconnects.
	authMu      sync.Mutex
	optional    map[string]bool
	deviceConns map[string]deviceConn

	// options seams let tests exercise refresh and host aggregation without
	// launching real agent subprocesses; nil selects the production path.
	optionsStart        func(ctx context.Context, params acpservice.StartParams) error
	optionsClose        func(ctx context.Context, tempID string)
	optionsListSessions func(ctx context.Context) ([]optionsSession, error)
	remoteStatusFn      func() any
	subMu               sync.Mutex
	internalSubs        map[int]*internalSub
	internalSubSeq      int
	shutdownMu          sync.Mutex
	shutdownHooks       []func()

	metaErr error
}

// onShutdown registers cleanup for a service created by an RPC hook. Hooks run
// once in registration order during daemon shutdown.
func (h *handler) onShutdown(fn func()) {
	if fn == nil {
		return
	}
	h.shutdownMu.Lock()
	h.shutdownHooks = append(h.shutdownHooks, fn)
	h.shutdownMu.Unlock()
}

func (h *handler) runShutdownHooks() {
	h.shutdownMu.Lock()
	hooks := append([]func(){}, h.shutdownHooks...)
	h.shutdownHooks = nil
	h.shutdownMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}

type ringEvent struct {
	seq     uint64
	typ     string
	payload json.RawMessage
	body    []byte
}

type connState struct {
	send func(ipc.Frame) bool
	done chan struct{}

	mu       sync.Mutex
	attached map[string]string // session id → client id
}

func newHandler(reg *daemon.Registry, host *daemon.Host, index *indexdb.Store, projectStore *projects.Store, tabStore *tabs.Store, workspaceStore *workspace.Store, diffnotesStore *diffnotes.Store, settingsStore *settings.Store) *handler {
	h := &handler{reg: reg, host: host, conns: map[string]*connState{},
		rpc: rpc.NewRegistry(), hub: rpc.NewHub(), power: power.NewGuard("CodeBay Go agent turn running"),
		instanceID: protocol.NewInstanceID()}
	h.power.SetEnabled(preventSleepEnabled(settingsStore))
	system := systemapi.NewWithInstance(h.rpc, h.hub, ipc.ProtocolVersion, h.instanceID)
	h.rpc.RegisterWithMeta("describe", rpc.PublicMeta(true), system.Describe)
	h.rpc.RegisterWithMeta(protocol.MethodDaemonDescribe, rpc.PublicMeta(true), system.Describe)
	h.rpc.RegisterWithMeta(protocol.MethodPing, rpc.PublicMeta(true), func(context.Context, json.RawMessage) (any, error) {
		return map[string]bool{"pong": true}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodVersion, rpc.PublicMeta(true), func(context.Context, json.RawMessage) (any, error) {
		return map[string]any{"protocol": ipc.ProtocolVersion, "epoch": reg.Epoch()}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodDaemonSingleWriter, rpc.LocalOnlyMeta(false, true), func(context.Context, json.RawMessage) (any, error) {
		return map[string]bool{"single_writer": true}, nil
	})
	h.rpc.RegisterWithMeta("daemon.power", rpc.LocalOnlyMeta(false, true), func(context.Context, json.RawMessage) (any, error) {
		return h.power.Status(), nil
	})
	// daemon.shutdown lets a newer build retire this one once it is idle: a
	// daemon has no owner to outlive, so nothing else would ever stop it.
	h.rpc.RegisterWithMeta("daemon.shutdown", rpc.LocalOnlyMeta(true, false), func(context.Context, json.RawMessage) (any, error) {
		if h.stop != nil {
			go func() {
				time.Sleep(50 * time.Millisecond)
				h.stop()
			}()
		}
		return map[string]bool{"ok": true}, nil
	})
	skillsAPI := skillsapi.New()
	h.skillsAPI = skillsAPI
	h.rpc.RegisterWithMeta(protocol.MethodSkillsList, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead), skillsAPI.List)

	verifyAPI := verifyapi.New()
	h.rpc.RegisterWithMeta(protocol.MethodVerifyRun, rpc.ScopedMeta(true, true, protocol.ScopeTerminalUse), verifyAPI.Run)

	// The temporary audit baseline must never be returned through a public RPC.
	audit := snapshot.DefaultAuditor
	h.rpc.RegisterWithMeta("snapshot.audit.begin", rpc.LocalOnlyMeta(false, true), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			Directory string `json:"directory"`
			Tree      string `json:"tree"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		id, err := audit.BeginTree(ctx, p.Directory, p.Tree)
		return map[string]string{"id": id}, err
	})
	h.rpc.RegisterWithMeta("snapshot.audit.finish", rpc.LocalOnlyMeta(false, true), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			ID   string `json:"id"`
			Tree string `json:"tree"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return audit.FinishTree(ctx, p.ID, p.Tree), nil
	})
	h.rpc.RegisterWithMeta("snapshot.audit.discard", rpc.LocalOnlyMeta(false, true), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		audit.Discard(p.ID)
		return map[string]bool{"ok": true}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodSnapshotCapture, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			Directory string `json:"directory"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || strings.TrimSpace(p.Directory) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
		}
		tree, err := snapshot.Capture(ctx, p.Directory)
		if err != nil {
			return nil, err
		}
		return map[string]any{"tree": tree}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodSnapshotRevert, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			Directory string `json:"directory"`
			Tree      string `json:"tree"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || strings.TrimSpace(p.Directory) == "" || strings.TrimSpace(p.Tree) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and tree are required")
		}
		return snapshot.Revert(ctx, p.Directory, p.Tree)
	})
	h.rpc.RegisterWithMeta(protocol.MethodSnapshotDiff, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			Directory string `json:"directory"`
			FromTree  string `json:"from_tree"`
			ToTree    string `json:"to_tree,omitempty"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || strings.TrimSpace(p.Directory) == "" || strings.TrimSpace(p.FromTree) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and from_tree are required")
		}
		patch, err := snapshot.Diff(ctx, p.Directory, p.FromTree, p.ToTree)
		if err != nil {
			return nil, err
		}
		return map[string]any{"patch": patch}, nil
	})

	sessions := sessionapi.New(index)
	h.rpc.RegisterWithMeta(protocol.MethodSessionsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessions.List)
	h.rpc.RegisterWithMeta(protocol.MethodSessionsSearch, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessions.Search)
	h.rpc.RegisterWithMeta(protocol.MethodSessionsArchive, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), sessions.Archive)
	h.rpc.RegisterWithMeta("index.status", rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessions.Status)

	var hostInventoryMu sync.Mutex
	refreshHostInventory := func() {
		hostInventoryMu.Lock()
		defer hostInventoryMu.Unlock()
		if h.remoteBridge != nil {
			h.remoteBridge.SyncInventory(h.knownHostInventory(settingsStore, projectStore), disabledMachineHosts(settingsStore))
		}
	}

	projectAPI := projectsapi.New(projectStore, index)
	projectAPI.SetBroadcast(h.broadcast)
	h.rpc.RegisterWithMeta(protocol.MethodProjectsList, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead), projectAPI.List)
	h.rpc.RegisterWithMeta(protocol.MethodProjectsAdd, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, raw json.RawMessage) (any, error) {
		result, err := projectAPI.Add(ctx, raw)
		if err == nil && h.remoteBridge != nil {
			refreshHostInventory()
		}
		return result, err
	})
	h.rpc.RegisterWithMeta(protocol.MethodProjectsRemove, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, raw json.RawMessage) (any, error) {
		result, err := projectAPI.Remove(ctx, raw)
		if err == nil && h.remoteBridge != nil {
			refreshHostInventory()
		}
		return result, err
	})
	h.rpc.RegisterWithMeta(protocol.MethodProjectsRename, rpc.LocalOnlyMeta(true, false), projectAPI.Rename)
	h.rpc.RegisterWithMeta(protocol.MethodProjectsRelocate, rpc.LocalOnlyMeta(true, false), projectAPI.Relocate)
	h.rpc.RegisterWithMeta(protocol.MethodProjectsTouch, rpc.LocalOnlyMeta(true, true), projectAPI.Touch)
	h.rpc.RegisterWithMeta(protocol.MethodProjectsSetGroup, rpc.LocalOnlyMeta(true, false), projectAPI.SetGroupPath)
	h.rpc.RegisterWithMeta(protocol.MethodProjectsSetRemote, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, raw json.RawMessage) (any, error) {
		result, err := projectAPI.SetRemote(ctx, raw)
		if err == nil && h.remoteBridge != nil {
			refreshHostInventory()
		}
		return result, err
	})
	h.rpc.RegisterWithMeta(protocol.MethodProjectsSetSharing, rpc.LocalOnlyMeta(true, false), projectAPI.SetSharing)
	h.rpc.RegisterWithMeta(protocol.MethodProjectsSetGitRepos, rpc.LocalOnlyMeta(true, false), projectAPI.SetGitRepos)

	tabAPI := tabsapi.New(tabStore)
	tabAPI.SetBroadcast(h.broadcast)
	h.rpc.RegisterWithMeta(protocol.MethodTabsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), tabAPI.List)
	h.rpc.RegisterWithMeta(protocol.MethodTabsSave, rpc.LocalOnlyMeta(true, true), tabAPI.Save)
	h.rpc.RegisterWithMeta(protocol.MethodTabsReorder, rpc.LocalOnlyMeta(true, true), tabAPI.Reorder)
	h.rpc.RegisterWithMeta(protocol.MethodTabsRemoveWorkspace, rpc.LocalOnlyMeta(true, true), tabAPI.RemoveWorkspace)

	workspaceAPI := workspaceapi.New(workspaceStore)
	workspaceAPI.SetBroadcast(h.broadcast)
	h.rpc.RegisterWithMeta(protocol.MethodWorkspaceGet, rpc.LocalOnlyMeta(false, true), workspaceAPI.Get)
	h.rpc.RegisterWithMeta(protocol.MethodWorkspaceSave, rpc.LocalOnlyMeta(true, true), workspaceAPI.Save)

	diffnotesAPI := diffnotesapi.New(diffnotesStore)
	diffnotesAPI.SetBroadcast(h.broadcast)
	h.rpc.RegisterWithMeta(protocol.MethodDiffnotesList, rpc.LocalOnlyMeta(false, true), diffnotesAPI.List)
	h.rpc.RegisterWithMeta(protocol.MethodDiffnotesAdd, rpc.LocalOnlyMeta(true, false), diffnotesAPI.Add)
	h.rpc.RegisterWithMeta(protocol.MethodDiffnotesDelete, rpc.LocalOnlyMeta(true, false), diffnotesAPI.Delete)
	h.rpc.RegisterWithMeta(protocol.MethodDiffnotesClear, rpc.LocalOnlyMeta(true, true), diffnotesAPI.Clear)

	agents := agentsapi.New(index)
	h.agentsAPI = agents
	h.rpc.RegisterWithMeta(protocol.MethodAgentsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agents.Kinds)
	h.rpc.RegisterWithMeta(protocol.MethodAgentsScan, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agents.Scan)
	h.rpc.RegisterWithMeta(protocol.MethodAgentsResolve, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agents.Resolve)

	// ACP sessions: the agent runs in this daemon so closing the window does
	// not end a conversation, the same promise a terminal session makes.
	h.agents = acpservice.New(func(kind string, payload any) {
		if h.channels != nil {
			h.channels.OnAgentEvent(kind, payload)
		}
		h.broadcast(kind, payload)
	})
	h.agents.SetMirrorLoader(func() contextlaunch.MirrorConfig {
		if settingsStore == nil {
			return contextlaunch.MirrorConfig{}
		}
		doc, err := settingsStore.Load()
		if err != nil {
			return contextlaunch.MirrorConfig{}
		}
		return contextlaunch.MirrorConfigFromValues(doc.Values)
	})
	h.rpc.RegisterWithMeta(channelmcp.Method, rpc.LocalOnlyMeta(true, false), h.agents.MCP.Exchange)
	h.rpc.RegisterWithMeta(protocol.MethodAgentStart, rpc.LocalOnlyMeta(true, false), h.agents.Start)
	h.rpc.RegisterWithMeta(protocol.MethodAgentPrompt, rpc.LocalOnlyMeta(true, false), h.agents.Prompt)
	h.rpc.RegisterWithMeta(protocol.MethodAgentApprove, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), func(ctx context.Context, params json.RawMessage) (any, error) {
		if err := h.requireApprovalCaller(ctx, params); err != nil {
			return nil, err
		}
		if h.channels != nil {
			if handled, res, err := h.channels.Approve(ctx, params); handled {
				return res, err
			}
		}
		return h.agents.Approve(ctx, params)
	})
	h.rpc.RegisterWithMeta(protocol.MethodAgentCancel, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.channels != nil {
			if err := h.channels.RequirePairedChannelOwner(ctx, raw); err != nil {
				return nil, err
			}
		}
		return h.agents.Cancel(ctx, raw)
	})
	h.rpc.RegisterWithMeta(protocol.MethodAgentClose, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), func(ctx context.Context, raw json.RawMessage) (any, error) {
		if h.channels != nil {
			if err := h.channels.RequirePairedChannelOwner(ctx, raw); err != nil {
				return nil, err
			}
		}
		return h.agents.Close(ctx, raw)
	})
	h.rpc.RegisterWithMeta(protocol.MethodAgentList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), h.agents.List)
	h.rpc.RegisterWithMeta(protocol.MethodAgentSetConfig, rpc.LocalOnlyMeta(true, false), h.agents.SetConfig)
	h.rpc.RegisterWithMeta(protocol.MethodAgentSetPolicies, rpc.LocalOnlyMeta(true, false), h.agents.SetPolicies)
	h.rpc.RegisterWithMeta(protocol.MethodAgentAutoApprove, rpc.LocalOnlyMeta(true, false), h.agents.SetAutoApprove)
	h.rpc.RegisterWithMeta(protocol.MethodAgentPendingPerm, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), h.agents.PendingPerm)
	h.rpc.RegisterWithMeta(protocol.MethodAgentQueue, rpc.LocalOnlyMeta(true, false), h.agents.Queue)
	h.rpc.RegisterWithMeta(protocol.MethodAgentSteer, rpc.LocalOnlyMeta(true, false), h.agents.Steer)
	h.rpc.RegisterWithMeta(protocol.MethodAgentElicit, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), func(ctx context.Context, params json.RawMessage) (any, error) {
		if h.channels != nil {
			if handled, res, err := h.channels.Elicit(ctx, params); handled {
				return res, err
			}
		}
		return h.agents.Elicit(ctx, params)
	})
	h.rpc.RegisterWithMeta(protocol.MethodAgentStderr, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), h.agents.Stderr)
	h.rpc.RegisterWithMeta(protocol.MethodAgentRevert, rpc.LocalOnlyMeta(true, false), h.agents.Revert)
	h.rpc.RegisterWithMeta(protocol.MethodAgentTurnDiff, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), h.agents.TurnDiff)

	filesAPI := filesapi.New(files.New())
	filesapi.RegisterDesktop(h.rpc)
	h.rpc.RegisterWithMeta(protocol.MethodFilesList, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.List)
	h.rpc.RegisterWithMeta(protocol.MethodFilesListDir, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.ListDir)
	h.rpc.RegisterWithMeta(protocol.MethodFilesSearch, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.Search)
	h.rpc.RegisterWithMeta(protocol.MethodFilesRead, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.Read)
	h.rpc.RegisterWithMeta(protocol.MethodFilesWrite, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Write)
	h.rpc.RegisterWithMeta(protocol.MethodFilesStat, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.Stat)
	h.rpc.RegisterWithMeta(protocol.MethodFilesRemove, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Remove)
	h.rpc.RegisterWithMeta(protocol.MethodFilesRename, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Rename)
	h.rpc.RegisterWithMeta(protocol.MethodFilesMkdir, rpc.ScopedMeta(true, true, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Mkdir)
	h.rpc.RegisterWithMeta(protocol.MethodFilesCopy, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Copy)
	h.rpc.RegisterWithMeta(protocol.MethodFilesPreview, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.Preview)

	var settingsEffectsMu sync.Mutex
	syncSettingsSideEffects := func() {
		settingsEffectsMu.Lock()
		defer settingsEffectsMu.Unlock()
		if h.power != nil {
			h.power.SetEnabled(preventSleepEnabled(settingsStore))
		}
		if h.remoteBridge != nil {
			refreshHostInventory()
		}
		if h.channels != nil {
			go h.channels.PrewarmRemotes()
		}
	}
	settingsAPI := settingsapi.New(settingsStore)
	broadcastSettings := func() { h.broadcast(protocol.EventSettingsChanged, map[string]any{}) }
	h.rpc.RegisterWithMeta(protocol.MethodSettingsGet, rpc.LocalOnlyMeta(false, true), settingsAPI.Get)
	h.rpc.RegisterWithMeta(protocol.MethodSettingsPatch, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		res, err := settingsAPI.Patch(ctx, params)
		if err == nil {
			if h.mesh != nil {
				h.mesh.withdraw(ctx)
			}
			syncSettingsSideEffects()
			broadcastSettings()
		}
		return res, err
	})
	h.rpc.RegisterWithMeta(protocol.MethodSettingsReplace, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		res, err := settingsAPI.Replace(ctx, params)
		if err == nil {
			if h.mesh != nil {
				h.mesh.withdraw(ctx)
			}
			syncSettingsSideEffects()
			broadcastSettings()
		}
		return res, err
	})
	h.rpc.RegisterWithMeta(settingsapi.MethodMarkMigrated, rpc.LocalOnlyMeta(true, true), func(ctx context.Context, params json.RawMessage) (any, error) {
		res, err := settingsAPI.MarkMigrated(ctx, params)
		if err == nil {
			broadcastSettings()
		}
		return res, err
	})

	aiService := aiapi.New()
	h.rpc.RegisterWithMeta(protocol.MethodAIComplete, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		return aiService.Complete(ctx, params)
	})
	h.rpc.RegisterWithMeta(protocol.MethodAIKeyStatus, rpc.LocalOnlyMeta(false, true), aiService.KeyStatus)
	h.rpc.RegisterWithMeta(protocol.MethodAIKeySet, rpc.LocalOnlyMeta(true, true), aiService.KeySet)
	h.rpc.RegisterWithMeta(protocol.MethodAICompletion, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		return aiService.Completion(ctx, params)
	})
	h.rpc.RegisterWithMeta(protocol.MethodAIInlineEdit, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		return aiService.InlineEdit(ctx, params)
	})

	// One shared remote cache is opened for the whole daemon and reused by the
	// quota coordinator, the catalog/options service and the transitional
	// desktop cache RPCs. Opening failures degrade gracefully.
	if cache, cacheErr := remotecache.Open(paths.RemoteCacheDB()); cacheErr != nil {
		fmt.Fprintln(os.Stderr, "daemon: remote cache disabled:", cacheErr)
	} else {
		h.remoteCache = cache
	}
	h.projectsStore = projectStore
	h.settingsStore = settingsStore
	h.quota = newQuotaCoordinator(quota.NewService(), quota.NewStore(), h.remoteCache, settingsStore, projectStore,
		func() quotaRemoteBridge {
			if h.remoteBridge == nil {
				return nil
			}
			return h.remoteBridge
		}, h.broadcast, nil)
	// The handler owns the shared cache and closes it once during shutdown.
	h.quota.releaseCacheOwnership()
	registerQuotaRPCs(h.rpc, h.quota)
	registerAgentOptionsRPCs(h.rpc, h)

	// Polling transport: one exec per call cannot hold a stream, so terminals
	// pull output ranges and event subscribers pull what they missed.
	h.rpc.RegisterWithMeta("session.poll", rpc.ScopedMeta(false, true, protocol.ScopeTerminalUse), func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			ID     string `json:"id"`
			Offset int64  `json:"offset"`
			Cols   int    `json:"cols"`
			Rows   int    `json:"rows"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
		}
		return h.reg.Poll(p.ID, p.Offset, p.Cols, p.Rows)
	})
	// Subscriptions and polling are available to every authenticated caller,
	// including paired devices granted only a subset of scopes (for example
	// quota:read). Authentication still enforces live pairing and the current
	// scope revision, and EventVisibleTo filters every replayed and live event
	// per kind, so a narrow device can never observe data outside its scopes.
	h.rpc.RegisterWithMeta("events.poll", rpc.PublicMeta(true), func(ctx context.Context, params json.RawMessage) (any, error) {
		caller, ok := protocol.CallerFromContext(ctx)
		if !ok || caller == nil {
			return nil, protocol.Errorf(protocol.CodeUnauthorized, "caller context is missing")
		}
		res, err := h.pollEvents(caller, params)
		if err != nil {
			return nil, err
		}
		// A replay that cannot fit in one frame must degrade into an explicit
		// resync handshake rather than fail with payload_too_large or truncate.
		if pr, ok := res.(pollResult); ok && !responseFitsFrame(rpc.RequestIDFromContext(ctx), pr) {
			pr.ResyncRequired = true
			pr.ResyncReason = protocol.ResyncBufferOverflow
			pr.Events = nil
			return pr, nil
		}
		return res, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodAttentionAck, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), func(_ context.Context, params json.RawMessage) (any, error) {
		var body struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &body); err != nil || body.ID == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
		}
		if !reg.AckAttention(body.ID) {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "no session %q", body.ID)
		}
		return map[string]any{"acknowledged": body.ID}, nil
	})
	h.rpc.RegisterWithMeta("session.threshold", rpc.ScopedMeta(true, true, protocol.ScopeTerminalUse), func(_ context.Context, params json.RawMessage) (any, error) {
		var body struct {
			ID      string `json:"id"`
			Seconds int    `json:"seconds"`
		}
		if err := json.Unmarshal(params, &body); err != nil || body.ID == "" || body.Seconds <= 0 {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "id and seconds are required")
		}
		if !reg.ConfigureThreshold(body.ID, time.Duration(body.Seconds)*time.Second) {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "no session %q", body.ID)
		}
		return map[string]any{"id": body.ID, "seconds": body.Seconds}, nil
	})

	gitReads, gitWrites := h.registerGitRPCs()

	// The host router owns all remote SSH transport and exposes hosts.* RPCs
	// even when the channels service is unavailable. Channel callbacks are wired
	// lazily through h.channels.
	h.hosts = newHostService(h, settingsStore, projectStore)
	h.remoteBridge = h.hosts.router
	h.registerHostRPCs()
	h.onShutdown(func() { h.remoteBridge.Close() })
	h.remoteBridge.SyncDisabledHosts(disabledMachineHosts(settingsStore))

	if chSvc, err := channelsapi.New(channelsapi.Options{
		DBPath:     paths.ChannelsDB(),
		FeishuPath: paths.ChannelsDB() + ".feishu",
		Agents:     h.agents,
		GitRead:    gitReads,
		GitWrite:   gitWrites,
		Settings:   settingsStore,
		Broadcast:  h.broadcast,
		Projects:   projectStore,
	}); err == nil {
		h.channels = chSvc
		chSvc.SetRemoteBridge(h.remoteBridge)
		chSvc.Register(h.rpc)
		go chSvc.PrewarmRemotes()
	} else {
		fmt.Fprintln(os.Stderr, "daemon: channels service disabled:", err)
	}

	if cronStore, err := cron.OpenStore(paths.DataDir()); err == nil {
		h.cron = cron.NewScheduler(cronStore, channelCronDeliverer{h: h}, func(rec cron.RunRecord) {
			h.broadcast(protocol.EventCronRun, rec)
		})
		h.cron.SetOnChange(func() {
			h.broadcast(protocol.EventCronChanged, map[string]any{})
		})
		if h.channels != nil && h.channels.Hub() != nil {
			h.channels.Hub().SetCronManager(h.cron)
		}
		h.registerCronRPCs()
	} else {
		fmt.Fprintln(os.Stderr, "daemon: cron scheduler disabled:", err)
	}
	h.registerPairingRPCs()
	h.registerMesh()
	h.registerLSPRPCs()
	h.registerVFSRPCs()
	for _, m := range chatbridge.MobileProjections {
		h.rpc.RegisterWithMeta(m.Method(), rpc.ScopedMeta(m.Write, !m.Write, m.Scope), func(ctx context.Context, raw json.RawMessage) (any, error) {
			return m.Run(ctx, raw, rpc.IdempotencyKeyFromContext(ctx))
		})
	}
	// Every control-plane call is authenticated and authorized by method
	// metadata. An undeclared or invalid method fails closed in the middleware.
	h.rpc.Use(rpc.AuthMiddleware(h.rpc, h.deviceSnapshot))
	// Host routing runs after authentication so a paired device without the
	// method scopes is rejected before any remote daemon is contacted, and
	// before idempotency so forwarded calls keep the caller's request identity.
	h.rpc.Use(rpc.HostRouteMiddleware(h.rpc, h.hosts))
	var idemErr error
	if idemStore, err := rpc.OpenIdempotencyStore(paths.RPCIdempotencyDB()); err == nil {
		h.idem = idemStore
		h.rpc.Use(rpc.IdempotencyMiddleware(h.rpc, idemStore, time.Now))
	} else {
		// Idempotency is part of the write contract, so an unavailable ledger
		// must fail daemon startup instead of silently accepting unkeyed paired
		// writes.
		idemErr = fmt.Errorf("open rpc idempotency store: %w", err)
	}
	h.metaErr = h.rpc.ValidateAllMeta()
	if h.metaErr == nil {
		h.metaErr = idemErr
	}
	return h
}

// applyDaemonProxy refreshes the shared transport's proxy choice from settings
// before an outbound AI or quota request. The daemon lives in its own process,
// so it cannot rely on the window's Configure call.
func applyDaemonProxy(store *settings.Store) {
	if store == nil {
		return
	}
	doc, err := store.Load()
	if err != nil {
		return
	}
	_ = proxyconfig.Configure(proxyconfig.FromValues(doc.Values))
}

// broadcast publishes one event to every subscriber, dropping a client whose
// queue is gone rather than stalling the producer.
func (h *handler) broadcast(kind string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.notifyInternalSubs(kind, raw)
	h.evMu.Lock()
	seq := h.rpc.NextSeq()
	targets, body, err := h.hub.PublishRawAt(seq, h.instanceID, kind, raw)
	if err != nil {
		h.evMu.Unlock()
		return
	}
	h.evSeq = seq
	h.appendEventLocked(seq, kind, raw, body)
	if h.eventWake != nil {
		close(h.eventWake)
		h.eventWake = nil
	}
	h.evMu.Unlock()
	for _, connID := range targets {
		cs := h.conn(connID)
		if cs == nil {
			h.hub.Unsubscribe(connID)
			continue
		}
		cs.send(ipc.Frame{Type: ipc.TypeRPC, Payload: body})
	}
}

func (h *handler) Open(c ipc.Conn) func() {
	cs := &connState{send: c.Send, done: make(chan struct{}), attached: map[string]string{}}
	h.mu.Lock()
	h.conns[c.ID] = cs
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.conns, c.ID)
		h.mu.Unlock()
		h.unmarkConn(c.ID)
		h.hub.Unsubscribe(c.ID)
		close(cs.done)
		for id, client := range cs.take() {
			h.reg.Detach(id, client)
		}
	}
}

func (h *handler) Handle(from string, f ipc.Frame) ([]ipc.Frame, error) {
	switch f.Type {
	case ipc.TypeHello:
		return h.hello(f)
	case ipc.TypeList:
		out, err := json.Marshal(h.reg.Infos())
		if err != nil {
			return nil, err
		}
		return []ipc.Frame{{Type: ipc.TypeList, Payload: out}}, nil
	case ipc.TypeSpawn:
		return h.spawn(f)
	case ipc.TypeAttach:
		return h.attach(from, f)
	case ipc.TypeAck:
		return nil, h.ack(from, f)
	case ipc.TypeInput:
		return nil, h.input(f)
	case ipc.TypeResize:
		return nil, h.resize(f)
	case ipc.TypeKill:
		return h.kill(f)
	case ipc.TypeRPC:
		if frame, handled := h.subscribe(from, f); handled {
			return []ipc.Frame{frame}, nil
		}
		ctx := protocol.WithCaller(context.Background(), h.callerForConn(from))
		return []ipc.Frame{{Type: ipc.TypeRPC, Payload: h.rpc.Handle(ctx, f.Payload)}}, nil
	}
	return nil, fmt.Errorf("daemon: unsupported frame type %d", f.Type)
}

func (h *handler) hello(f ipc.Frame) ([]ipc.Frame, error) {
	var req struct {
		Min uint8 `json:"min"`
		Max uint8 `json:"max"`
	}
	if err := json.Unmarshal(f.Payload, &req); err != nil {
		return nil, err
	}
	if req.Min == 0 {
		req.Min = 1
	}
	version, _, err := ipc.Negotiate(req.Min, req.Max, ipc.ProtocolVersion)
	if err != nil {
		return nil, err
	}
	out, _ := json.Marshal(map[string]any{"version": version, "epoch": h.reg.Epoch()})
	return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: out}}, nil
}

func (h *handler) spawn(f ipc.Frame) ([]ipc.Frame, error) {
	var spec daemon.Spec
	if err := json.Unmarshal(f.Payload, &spec); err != nil {
		return nil, err
	}
	if len(spec.Argv) == 0 {
		return nil, errors.New("spawn: empty argv")
	}
	id, err := h.reg.Spawn(spec)
	if err != nil {
		return nil, err
	}
	pid := 0
	if s := h.reg.Session(id); s != nil {
		pid = s.Pid
	}
	h.broadcast(protocol.EventSessionCreated, map[string]any{"id": id, "pid": pid})
	out, _ := json.Marshal(map[string]any{"id": id, "pid": pid})
	return []ipc.Frame{{Type: ipc.TypeSpawn, Payload: out}}, nil
}

func (h *handler) attach(from string, f ipc.Frame) ([]ipc.Frame, error) {
	cs := h.conn(from)
	if cs == nil {
		return nil, errors.New("attach: unknown connection")
	}
	var req daemon.AttachRequest
	if err := json.Unmarshal(f.Payload, &req); err != nil {
		return nil, err
	}
	if req.ID == "" {
		return nil, errors.New("attach: empty session id")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	// The PTY has to be the writer's size before the snapshot describes it.
	if req.Writer() {
		_ = h.host.Resize(req.ID, uint16(req.Rows), uint16(req.Cols))
	}
	snap, ch, client, err := h.reg.AttachClient(req)
	if err != nil {
		return nil, err
	}
	cs.mu.Lock()
	old := cs.attached[req.ID]
	cs.attached[req.ID] = client
	cs.mu.Unlock()
	if old != "" {
		h.reg.Detach(req.ID, old)
	}
	// The snapshot shares the peer's queue with live frames, so it goes first and
	// the client can add the offsets up.
	if !cs.send(snap.Frame()) {
		h.reg.Detach(req.ID, client)
		return nil, nil
	}
	// A client that attaches after the title was scanned never sees the frame
	// that carried it, and activity would stay unknown for its whole life.
	if s := h.reg.Session(req.ID); s != nil {
		if title, activity := s.CurrentTitle(); title != "" {
			cs.send(daemon.TitleFrame(s.ID, title, activity))
		}
		// The same for a notice raised before this client attached.
		if frame, ok := s.AttentionFrame(); ok {
			cs.send(frame)
		}
	}
	go h.forward(cs, ch)
	return nil, nil
}

func (h *handler) forward(cs *connState, ch <-chan ipc.Frame) {
	for {
		select {
		case <-cs.done:
			return
		case f, ok := <-ch:
			if !ok {
				return
			}
			if !cs.send(f) {
				return
			}
		}
	}
}

func (h *handler) ack(from string, f ipc.Frame) error {
	var req struct {
		ID    string `json:"id"`
		Bytes int64  `json:"bytes"`
	}
	if err := json.Unmarshal(f.Payload, &req); err != nil {
		return err
	}
	cs := h.conn(from)
	if cs == nil {
		return nil
	}
	h.reg.Ack(req.ID, cs.clientOf(req.ID), req.Bytes)
	return nil
}

func (h *handler) input(f ipc.Frame) error {
	id, body := splitID(f.Payload)
	if id == "" {
		return errors.New("input: missing session id")
	}
	if h.reg.Session(id) == nil {
		return fmt.Errorf("no session %q", id)
	}
	_ = h.host.Input(id, body)
	return nil
}

func (h *handler) resize(f ipc.Frame) error {
	id, body := splitID(f.Payload)
	if id == "" || len(body) != 4 {
		return errors.New("resize: want a session id and 4 bytes")
	}
	_ = h.host.Resize(id, binary.BigEndian.Uint16(body[0:2]), binary.BigEndian.Uint16(body[2:4]))
	return nil
}

func (h *handler) kill(f ipc.Frame) ([]ipc.Frame, error) {
	id, _ := splitID(f.Payload)
	if id == "" {
		return nil, errors.New("kill: missing session id")
	}
	if h.reg.Session(id) == nil {
		return nil, fmt.Errorf("no session %q", id)
	}
	h.reg.Kill(id)
	return []ipc.Frame{{Type: ipc.TypeKill, Payload: []byte(id)}}, nil
}

func (h *handler) conn(id string) *connState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[id]
}

func (cs *connState) clientOf(session string) string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.attached[session]
}

func (cs *connState) take() map[string]string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	out := cs.attached
	cs.attached = map[string]string{}
	return out
}

func splitID(p []byte) (string, []byte) {
	for i := 0; i < len(p); i++ {
		if p[i] == 0 {
			return string(p[:i]), p[i+1:]
		}
	}
	return string(p), nil
}

// webSocketListener starts the WebSocket listener when the environment asks for
// one, and returns nil when it does not.
func webSocketListener(h ipc.Handler) (*http.Server, error) {
	addr := strings.TrimSpace(os.Getenv("CODEBAY_WS_ADDR"))
	if addr == "" {
		return nil, nil
	}
	token, err := ipc.LoadToken(paths.DataDir())
	if err != nil {
		return nil, err
	}
	srv, err := ipc.ListenWebSocket(addr, token, h)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(os.Stderr, "daemon: websocket on", addr, "(token in", ipc.TokenFileName+")")
	return srv, nil
}

// loopbackListener starts the TCP listener when the environment asks for one, and
// returns nil when it does not.
func loopbackListener(h ipc.Handler) (*ipc.Server, error) {
	addr := strings.TrimSpace(os.Getenv("CODEBAY_RPC_ADDR"))
	if addr == "" {
		return nil, nil
	}
	token, err := ipc.LoadToken(paths.DataDir())
	if err != nil {
		return nil, err
	}
	srv, err := ipc.ListenLoopback(addr, token, h)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(os.Stderr, "daemon: listening on", addr, "(token in", ipc.TokenFileName+")")
	return srv, nil
}

type channelCronDeliverer struct {
	h *handler
}

func (d channelCronDeliverer) ActiveCronRuns() map[string]int {
	if d.h == nil || d.h.channels == nil || d.h.channels.Hub() == nil {
		return nil
	}
	return d.h.channels.Hub().ActiveCronRuns()
}

func (d channelCronDeliverer) DeliverCronJob(ctx context.Context, job cron.Job, now time.Time) (cron.DeliveryResult, error) {
	if d.h == nil || d.h.channels == nil || d.h.channels.Hub() == nil || d.h.channels.Store() == nil {
		return cron.DeliveryResult{}, errors.New("channels service is unavailable")
	}
	hub := d.h.channels.Hub()
	store := d.h.channels.Store()
	topicID := strings.TrimSpace(job.TopicID)
	if job.Mode == cron.ModeIsolated {
		title := fmt.Sprintf("[定时] %s · %s", job.Name, now.Format("01-02 15:04"))
		top, err := store.CreateTopic(channels.Topic{
			ChannelID: job.ChannelID,
			Title:     title,
			Kind:      channels.TopicGeneral,
		})
		if err != nil {
			return cron.DeliveryResult{}, err
		}
		topicID = top.ID
	} else if topicID == "" {
		tid, err := store.DefaultTopicID(job.ChannelID)
		if err != nil {
			return cron.DeliveryResult{}, err
		}
		topicID = tid
	}
	msg, err := hub.SendExternalMessage(ctx, channels.InboundMessage{
		ChannelID:  job.ChannelID,
		TopicID:    topicID,
		SenderID:   "cron:" + job.ID,
		SenderName: "定时任务 · " + job.Name,
		Source:     "cron",
		Text:       job.Prompt,
		Members:    job.Members,
	})
	if err != nil {
		return cron.DeliveryResult{}, err
	}
	return cron.DeliveryResult{TopicID: msg.TopicID, MessageID: msg.ID}, nil
}

func (h *handler) registerCronRPCs() {
	h.rpc.RegisterWithMeta(protocol.MethodCronList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), func(context.Context, json.RawMessage) (any, error) {
		jobs := h.cron.ListJobs()
		if jobs == nil {
			jobs = []cron.Job{}
		}
		return map[string]any{"jobs": jobs}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodCronSave, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			Job cron.Job `json:"job"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
		saved, err := h.cron.SaveJob(p.Job)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
		}
		return map[string]any{"job": saved}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodCronDelete, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || p.ID == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
		}
		if err := h.cron.DeleteJob(p.ID); err != nil {
			return nil, err
		}
		return map[string]any{"id": p.ID, "deleted": true}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodCronToggle, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || p.ID == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
		}
		job, err := h.cron.ToggleJob(p.ID, p.Enabled)
		if err != nil {
			return nil, err
		}
		return map[string]any{"job": job}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodCronRunNow, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || p.ID == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
		}
		rec, err := h.cron.RunNow(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"run": rec}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodCronRuns, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			JobID string `json:"job_id,omitempty"`
			Limit int    `json:"limit,omitempty"`
		}
		if len(raw) > 0 && string(raw) != "null" {
			_ = json.Unmarshal(raw, &p)
		}
		runs := h.cron.ListRuns(p.JobID, p.Limit)
		if runs == nil {
			runs = []cron.RunRecord{}
		}
		return map[string]any{"runs": runs}, nil
	})
}
