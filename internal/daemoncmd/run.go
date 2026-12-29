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
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/cron"
	"github.com/codebay-labs/codebay-go/internal/daemon"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/filesapi"
	"github.com/codebay-labs/codebay-go/internal/gitapi"
	"github.com/codebay-labs/codebay-go/internal/gitwriteapi"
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
	"github.com/codebay-labs/codebay-go/internal/remotessh"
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
)

// Run serves the remote/standalone daemon on socket until SIGINT/SIGTERM and
// never returns normally. It never starts the Tailscale QR pairing listener.
func Run(socket string) {
	serve(socket, false)
}

// RunLocal serves the app-managed local daemon on socket until SIGINT/SIGTERM.
// Only this local daemon can host the Android QR pairing listener on demand.
func RunLocal(socket string) {
	serve(socket, true)
}

func serve(socket string, localPairing bool) {
	if socket == "" {
		socket = paths.DaemonSocket()
	}
	// A daemon per socket: two builds may run at once while the previous
	// build's sessions are still alive, and one lock would refuse the second.
	lockName := "daemon.lock"
	if socket != paths.DaemonSocket() {
		lockName = strings.TrimSuffix(filepath.Base(socket), ".sock") + ".lock"
	}
	h, err := lock.AcquireNamed(paths.RuntimeDir(), lockName)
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

	settingsStore := settings.Open(paths.SettingsFile())
	daemonHandler := newHandler(reg, host, index, projectStore, tabStore, settingsStore)
	exe, _ := os.Executable()
	contextEng := contextengine.New(contextengine.Options{Dir: filepath.Join(paths.DataDir(), "contextengine"), Exe: exe})
	daemonHandler.contextEngine = contextEng
	daemonHandler.agents.SetContextEngine(acpservice.NewBuiltinContextEngine(contextEng))
	if localPairing {
		backend := chatbridge.NewIPCBackend(socket, chatbridge.DefaultUpstreamTimeout)
		backend.CachePath = filepath.Join(paths.DataDir(), "remote-cache.sqlite")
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
			enabled:          true,
			tailscale:        chatbridge.NewCLITailscale(),
			backend:          backend,
			upstreamTimeout:  chatbridge.DefaultUpstreamTimeout,
			tailscaleTimeout: chatbridge.DefaultTailscaleTimeout,
		})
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
	// Hanging up the PTYs before the socket lets clients still read the EXIT frame.
	host.CloseAll()
	srv.Close()
}

func tickLoop(reg *daemon.Registry, h *handler, stop <-chan struct{}) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			daemon.Tick(reg.All(), time.Now(), daemon.DefaultQuiet)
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
	channels      *channelsapi.Service
	remoteBridge  *remotessh.Bridge
	cron          *cron.Scheduler
	power         *power.Guard
	pairing       *pairingController
	contextEngine *contextengine.Engine
	stop          func()

	mu    sync.Mutex
	conns map[string]*connState

	// evRing keeps recent broadcasts for polling clients: an exec-per-call
	// transport cannot hold a subscription open, so it asks for what it missed.
	evMu   sync.Mutex
	evSeq  int64
	evRing []ringEvent
}

type ringEvent struct {
	seq  int64
	body []byte
}

type connState struct {
	send func(ipc.Frame) bool
	done chan struct{}

	mu       sync.Mutex
	attached map[string]string // session id → client id
}

func newHandler(reg *daemon.Registry, host *daemon.Host, index *indexdb.Store, projectStore *projects.Store, tabStore *tabs.Store, settingsStore *settings.Store) *handler {
	h := &handler{reg: reg, host: host, conns: map[string]*connState{},
		rpc: rpc.NewRegistry(), hub: rpc.NewHub(), power: power.NewGuard("CodeBay Go agent turn running")}
	h.power.SetEnabled(preventSleepEnabled(settingsStore))
	system := systemapi.New(h.rpc, h.hub, ipc.ProtocolVersion)
	h.rpc.Register("describe", system.Describe)
	h.rpc.Register(protocol.MethodPing, func(context.Context, json.RawMessage) (any, error) {
		return map[string]bool{"pong": true}, nil
	})
	h.rpc.Register(protocol.MethodVersion, func(context.Context, json.RawMessage) (any, error) {
		return map[string]any{"protocol": ipc.ProtocolVersion, "epoch": reg.Epoch()}, nil
	})
	h.rpc.Register("daemon.power", func(context.Context, json.RawMessage) (any, error) {
		return h.power.Status(), nil
	})
	// daemon.shutdown lets a newer build retire this one once it is idle: a
	// daemon has no owner to outlive, so nothing else would ever stop it.
	h.rpc.Register("daemon.shutdown", func(context.Context, json.RawMessage) (any, error) {
		if h.stop != nil {
			go func() {
				time.Sleep(50 * time.Millisecond)
				h.stop()
			}()
		}
		return map[string]bool{"ok": true}, nil
	})
	skillsAPI := skillsapi.New()
	h.rpc.Register(protocol.MethodSkillsList, skillsAPI.List)

	verifyAPI := verifyapi.New()
	h.rpc.Register(protocol.MethodVerifyRun, verifyAPI.Run)

	h.rpc.Register(protocol.MethodSnapshotCapture, func(ctx context.Context, raw json.RawMessage) (any, error) {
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
	h.rpc.Register(protocol.MethodSnapshotRevert, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			Directory string `json:"directory"`
			Tree      string `json:"tree"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || strings.TrimSpace(p.Directory) == "" || strings.TrimSpace(p.Tree) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and tree are required")
		}
		return snapshot.Revert(ctx, p.Directory, p.Tree)
	})
	h.rpc.Register(protocol.MethodSnapshotDiff, func(ctx context.Context, raw json.RawMessage) (any, error) {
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
	h.rpc.Register(protocol.MethodSessionsList, sessions.List)
	h.rpc.Register(protocol.MethodSessionsSearch, sessions.Search)
	h.rpc.Register(protocol.MethodSessionsArchive, sessions.Archive)
	h.rpc.Register("index.status", sessions.Status)

	projectAPI := projectsapi.New(projectStore, index)
	h.rpc.Register(protocol.MethodProjectsList, projectAPI.List)
	h.rpc.Register(protocol.MethodProjectsAdd, projectAPI.Add)
	h.rpc.Register(protocol.MethodProjectsRemove, projectAPI.Remove)
	h.rpc.Register(protocol.MethodProjectsRename, projectAPI.Rename)
	h.rpc.Register(protocol.MethodProjectsRelocate, projectAPI.Relocate)
	h.rpc.Register(protocol.MethodProjectsTouch, projectAPI.Touch)
	h.rpc.Register(protocol.MethodProjectsSetGroup, projectAPI.SetGroupPath)

	tabAPI := tabsapi.New(tabStore)
	h.rpc.Register(protocol.MethodTabsList, tabAPI.List)
	h.rpc.Register(protocol.MethodTabsSave, tabAPI.Save)
	h.rpc.Register("tabs.reorder", tabAPI.Reorder)
	h.rpc.Register(protocol.MethodTabsRemoveWorkspace, tabAPI.RemoveWorkspace)

	agents := agentsapi.New(index)
	h.rpc.Register(protocol.MethodAgentsList, agents.Kinds)
	h.rpc.Register(protocol.MethodAgentsScan, agents.Scan)
	h.rpc.Register(protocol.MethodAgentsResolve, agents.Resolve)

	// ACP sessions: the agent runs in this daemon so closing the window does
	// not end a conversation, the same promise a terminal session makes.
	h.agents = acpservice.New(func(kind string, payload any) {
		if h.channels != nil {
			h.channels.OnAgentEvent(kind, payload)
		}
		h.broadcast(kind, payload)
	})
	h.agents.SetMirrorLoader(func() bilicontext.MirrorConfig {
		if settingsStore == nil {
			return bilicontext.MirrorConfig{}
		}
		doc, err := settingsStore.Load()
		if err != nil {
			return bilicontext.MirrorConfig{}
		}
		return bilicontext.MirrorConfigFromValues(doc.Values)
	})
	h.rpc.Register(protocol.MethodBiliStatus, h.agents.BiliStatus)
	h.rpc.Register(protocol.MethodBiliInstall, h.agents.BiliInstall)
	h.rpc.Register(channelmcp.Method, h.agents.MCP.Exchange)
	h.rpc.Register(protocol.MethodAgentStart, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p acpservice.StartParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
		// Old clients send billion_context without context_engine. Leave the
		// field empty so the legacy billion-context path stays selected instead
		// of silently applying this host's current setting.
		adjusted, _ := json.Marshal(p)
		return h.agents.Start(ctx, adjusted)
	})
	h.rpc.Register(protocol.MethodAgentPrompt, h.agents.Prompt)
	h.rpc.Register(protocol.MethodAgentApprove, func(ctx context.Context, params json.RawMessage) (any, error) {
		if h.channels != nil {
			if handled, res, err := h.channels.Approve(ctx, params); handled {
				return res, err
			}
		}
		return h.agents.Approve(ctx, params)
	})
	h.rpc.Register(protocol.MethodAgentCancel, h.agents.Cancel)
	h.rpc.Register(protocol.MethodAgentClose, h.agents.Close)
	h.rpc.Register(protocol.MethodAgentList, h.agents.List)
	h.rpc.Register(protocol.MethodAgentSetConfig, h.agents.SetConfig)
	h.rpc.Register(protocol.MethodAgentSetPolicies, h.agents.SetPolicies)
	h.rpc.Register(protocol.MethodAgentAutoApprove, h.agents.SetAutoApprove)
	h.rpc.Register(protocol.MethodAgentPendingPerm, h.agents.PendingPerm)
	h.rpc.Register(protocol.MethodAgentQueue, h.agents.Queue)
	h.rpc.Register(protocol.MethodAgentSteer, h.agents.Steer)
	h.rpc.Register(protocol.MethodAgentElicit, func(ctx context.Context, params json.RawMessage) (any, error) {
		if h.channels != nil {
			if handled, res, err := h.channels.Elicit(ctx, params); handled {
				return res, err
			}
		}
		return h.agents.Elicit(ctx, params)
	})
	h.rpc.Register(protocol.MethodAgentStderr, h.agents.Stderr)
	h.rpc.Register(protocol.MethodAgentRevert, h.agents.Revert)
	h.rpc.Register(protocol.MethodAgentTurnDiff, h.agents.TurnDiff)

	filesAPI := filesapi.New(files.New())
	h.rpc.Register(protocol.MethodFilesList, filesAPI.List)
	h.rpc.Register(protocol.MethodFilesListDir, filesAPI.ListDir)
	h.rpc.Register(protocol.MethodFilesSearch, filesAPI.Search)
	h.rpc.Register(protocol.MethodFilesRead, filesAPI.Read)
	h.rpc.Register(protocol.MethodFilesWrite, filesAPI.Write)
	h.rpc.Register(protocol.MethodFilesStat, filesAPI.Stat)
	h.rpc.Register(protocol.MethodFilesRemove, filesAPI.Remove)
	h.rpc.Register(protocol.MethodFilesRename, filesAPI.Rename)
	h.rpc.Register(protocol.MethodFilesMkdir, filesAPI.Mkdir)
	h.rpc.Register(protocol.MethodFilesCopy, filesAPI.Copy)
	h.rpc.Register(protocol.MethodFilesPreview, filesAPI.Preview)

	syncSettingsSideEffects := func() {
		if h.power != nil {
			h.power.SetEnabled(preventSleepEnabled(settingsStore))
		}
		if h.remoteBridge != nil {
			h.remoteBridge.SyncDisabledHosts(disabledMachineHosts(settingsStore))
		}
		if h.channels != nil {
			go h.channels.PrewarmRemotes()
		}
	}
	settingsAPI := settingsapi.New(settingsStore)
	h.rpc.Register(protocol.MethodSettingsGet, settingsAPI.Get)
	h.rpc.Register(protocol.MethodSettingsPatch, func(ctx context.Context, params json.RawMessage) (any, error) {
		res, err := settingsAPI.Patch(ctx, params)
		if err == nil {
			syncSettingsSideEffects()
		}
		return res, err
	})
	h.rpc.Register(protocol.MethodSettingsReplace, func(ctx context.Context, params json.RawMessage) (any, error) {
		res, err := settingsAPI.Replace(ctx, params)
		if err == nil {
			syncSettingsSideEffects()
		}
		return res, err
	})
	h.rpc.Register(settingsapi.MethodMarkMigrated, settingsAPI.MarkMigrated)

	aiService := aiapi.New()
	h.rpc.Register(protocol.MethodAIComplete, func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		return aiService.Complete(ctx, params)
	})

	quotaSvc := quota.NewService()
	h.rpc.Register(protocol.MethodQuotaSnapshot, func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		var p struct {
			Custom []quota.CustomSource `json:"custom,omitempty"`
			Force  bool                 `json:"force,omitempty"`
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
			}
		}
		return quotaSvc.Snapshot(ctx, p.Custom, p.Force), nil
	})
	h.rpc.Register(protocol.MethodQuotaTest, func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		var p struct {
			Source quota.CustomSource `json:"source"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
		return quotaSvc.TestCustom(ctx, p.Source), nil
	})

	// Polling transport: one exec per call cannot hold a stream, so terminals
	// pull output ranges and event subscribers pull what they missed.
	h.rpc.Register("session.poll", func(_ context.Context, params json.RawMessage) (any, error) {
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
	h.rpc.Register("events.poll", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Since int64 `json:"since"`
		}
		_ = json.Unmarshal(params, &p)
		h.evMu.Lock()
		defer h.evMu.Unlock()
		out := struct {
			Seq    int64             `json:"seq"`
			Events []json.RawMessage `json:"events"`
		}{Seq: h.evSeq}
		for _, e := range h.evRing {
			if e.seq > p.Since {
				out.Events = append(out.Events, e.body)
			}
		}
		return out, nil
	})
	h.rpc.Register(protocol.MethodAttentionAck, func(_ context.Context, params json.RawMessage) (any, error) {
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
	h.rpc.Register("session.threshold", func(_ context.Context, params json.RawMessage) (any, error) {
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

	var gitWrites *gitwriteapi.Service
	if writes, err := gitwriteapi.New(); err == nil {
		gitWrites = writes
		h.rpc.Register(protocol.MethodGitStage, writes.Stage)
		h.rpc.Register(protocol.MethodGitUnstage, writes.Unstage)
		h.rpc.Register(protocol.MethodGitCommit, writes.Commit)
		h.rpc.Register("git.discard.plan", writes.PlanDiscard)
		h.rpc.Register("git.plan.apply", writes.Apply)
		h.rpc.Register("workspaces.create", writes.AddWorktree)
		h.rpc.Register("workspaces.remove.plan", writes.PlanRemoveWorktree)
		h.rpc.Register("branches.create", writes.CreateBranch)
		h.rpc.Register("branches.checkout", writes.Checkout)
		h.rpc.Register(protocol.MethodBranchesRename, writes.RenameBranch)
		h.rpc.Register(protocol.MethodBranchesFetch, writes.Fetch)
		h.rpc.Register(protocol.MethodBranchesDeletePlan, writes.PlanDeleteBranch)
		h.rpc.Register(protocol.MethodWorkspacesPrune, writes.PruneWorktrees)
		h.rpc.Register("branches.fastForward", writes.MergeFastForward)
	} else {
		fmt.Fprintln(os.Stderr, "daemon: git writes disabled:", err)
	}

	// Git is optional: a machine without git still serves sessions, and only
	// these methods report the missing executable.
	var gitReads *gitapi.Service
	if git, err := gitapi.New(); err == nil {
		gitReads = git
		h.rpc.Register("git.run", git.Run)
		h.rpc.Register("git.repos", git.Repos)
		h.rpc.Register(protocol.MethodGitStatus, git.Status)
		h.rpc.Register(protocol.MethodGitDiff, git.Diff)
		h.rpc.Register(protocol.MethodBranchesList, git.Branches)
		h.rpc.Register(protocol.MethodWorkspacesList, git.Worktrees)
	} else {
		fmt.Fprintln(os.Stderr, "daemon: git reads disabled:", err)
	}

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
		remoteBridge := remotessh.NewBridge(remotessh.Options{
			Settings:       settingsStore,
			OnEvent:        chSvc.OnAgentEvent,
			OnTool:         chSvc.Hub().ChannelTool,
			OnInputChanged: chSvc.NotifyTopic,
		})
		h.remoteBridge = remoteBridge
		remoteBridge.SyncDisabledHosts(disabledMachineHosts(settingsStore))
		chSvc.SetRemoteBridge(remoteBridge)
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

// subscribe intercepts events.subscribe: only this connection's handler knows
// which socket is asking, and the hub is keyed by connection.
func (h *handler) subscribe(from string, f ipc.Frame) (ipc.Frame, bool) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(f.Payload, &req); err != nil || req.Method != "events.subscribe" {
		return ipc.Frame{}, false
	}
	var params protocol.SubscribeParams
	if len(req.Params) > 0 && string(req.Params) != "null" {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil,
				protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err))}, true
		}
	}
	kinds := params.Kinds
	if len(kinds) == 0 {
		kinds = append([]string(nil), systemapi.Events...)
	}
	known := map[string]bool{}
	for _, event := range systemapi.Events {
		known[event] = true
	}
	for _, kind := range kinds {
		if !known[kind] {
			return ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil,
				protocol.Errorf(protocol.CodeInvalidParams, "unknown event %q", kind))}, true
		}
	}
	h.hub.Subscribe(from, kinds)
	body, _ := json.Marshal(protocol.SubscribeResult{Kinds: kinds})
	return ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, json.RawMessage(body), nil)}, true
}

// broadcast publishes one event to every subscriber, dropping a client whose
// queue is gone rather than stalling the producer.
func (h *handler) broadcast(kind string, payload any) {
	targets, body, err := h.hub.Publish(h.rpc, kind, payload)
	if err != nil {
		return
	}
	h.evMu.Lock()
	h.evSeq++
	h.evRing = append(h.evRing, ringEvent{seq: h.evSeq, body: body})
	if len(h.evRing) > 512 {
		h.evRing = h.evRing[len(h.evRing)-512:]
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
		return []ipc.Frame{{Type: ipc.TypeRPC, Payload: h.rpc.Handle(context.Background(), f.Payload)}}, nil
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
	h.rpc.Register(protocol.MethodCronList, func(context.Context, json.RawMessage) (any, error) {
		jobs := h.cron.ListJobs()
		if jobs == nil {
			jobs = []cron.Job{}
		}
		return map[string]any{"jobs": jobs}, nil
	})
	h.rpc.Register(protocol.MethodCronSave, func(_ context.Context, raw json.RawMessage) (any, error) {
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
	h.rpc.Register(protocol.MethodCronDelete, func(_ context.Context, raw json.RawMessage) (any, error) {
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
	h.rpc.Register(protocol.MethodCronToggle, func(_ context.Context, raw json.RawMessage) (any, error) {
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
	h.rpc.Register(protocol.MethodCronRunNow, func(ctx context.Context, raw json.RawMessage) (any, error) {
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
	h.rpc.Register(protocol.MethodCronRuns, func(_ context.Context, raw json.RawMessage) (any, error) {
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
