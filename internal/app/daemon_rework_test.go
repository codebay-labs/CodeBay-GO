package app

import (
	"context"
	"debug/elf"
	"debug/macho"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// waitAppFrames pumps a headless Tester until cond holds or the timeout
// expires. It is used for flows whose RPCs run on background goroutines.
func waitAppFrames(tst *testing.T, tt *ui.Tester, cond func() bool, desc string, timeout time.Duration) {
	tst.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	tst.Fatalf("timed out waiting for %s", desc)
}

// warmTerminalLibrary points the native terminal loader at a library already
// cached in the user's real home directory when one exists, so the test does
// not depend on a fresh network download after TestMain moved HOME.
func warmTerminalLibrary(tst *testing.T) {
	tst.Helper()
	if os.Getenv("MYGO_GHOSTTY_VT") != "" || originalTestHome == "" {
		return
	}
	patterns := []string{
		filepath.Join(originalTestHome, "Library", "Caches", "mygo", "natives", "*", "libghostty-vt.dylib"),
		filepath.Join(originalTestHome, ".cache", "mygo", "natives", "*", "libghostty-vt.so"),
	}
	var candidates []string
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		candidates = append(candidates, matches...)
	}
	for _, candidate := range candidates {
		if !terminalLibraryMatchesArch(candidate) {
			continue
		}
		tst.Setenv("MYGO_GHOSTTY_VT", candidate)
		return
	}
}

// terminalLibraryMatchesArch reports whether path is a native terminal
// library built for the architecture running the test binary. The user cache
// may hold libraries for several architectures.
func terminalLibraryMatchesArch(path string) bool {
	switch runtime.GOOS {
	case "darwin":
		f, err := macho.Open(path)
		if err != nil {
			return false
		}
		defer f.Close()
		switch runtime.GOARCH {
		case "arm64":
			return f.Cpu == macho.CpuArm64
		case "amd64":
			return f.Cpu == macho.CpuAmd64
		}
	case "linux":
		f, err := elf.Open(path)
		if err != nil {
			return false
		}
		defer f.Close()
		switch runtime.GOARCH {
		case "arm64":
			return f.Machine == elf.EM_AARCH64
		case "amd64":
			return f.Machine == elf.EM_X86_64
		}
	default:
		return true
	}
	return false
}

// fakeControlAgent returns a control client whose call socket answers every
// RPC with a coded error, so optional background sync calls exit immediately.
func fakeControlAgent(t *testing.T) *agentClient {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		serverConn.Close()
		clientConn.Close()
	})
	go func() {
		for {
			frame, err := ipc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if frame.Type != ipc.TypeRPC {
				continue
			}
			reply := []byte(`{"error":{"code":"internal_error","message":"stub control plane"}}`)
			if err := ipc.WriteFrame(serverConn, ipc.Frame{Type: ipc.TypeRPC, Payload: reply}); err != nil {
				return
			}
		}
	}()
	return newAgentClientForTest(ipc.NewClient(clientConn))
}

// fakeShellDaemonDialer answers each dial with a fresh fake daemon that
// reports one live shell session, so restoreTabs can attach it.
func fakeShellDaemonDialer(t *testing.T) daemonDialer {
	return func(ctx context.Context) (*daemonClient, error) {
		clientConn, serverConn := net.Pipe()
		t.Cleanup(func() { serverConn.Close() })
		go func() {
			fake := newFakeDaemon(serverConn)
			fake.listAgent = "shell"
			fake.deferExit = true
			fake.run(t)
		}()
		return newDaemonClient(ctx, clientConn)
	}
}

// TestDaemonUseRestoresLiveShellTabWithoutDeadlock drives the real useDaemon
// startup path through a headless Tester with a live shell session waiting in
// the daemon. The snapshot fetch and tab restoration must complete without a
// UI-thread self-wait on a nested post.
func TestDaemonUseRestoresLiveShellTabWithoutDeadlock(tst *testing.T) {
	// Keep HOME on the package TestMain scratch directory so the terminal
	// library cache is shared with the other terminal tests, and isolate only
	// the data directory for this test's daemon.
	tst.Setenv("CODEBAY_DATA_DIR", tst.TempDir())
	warmTerminalLibrary(tst)
	if err := terminal.Load(); err != nil {
		tst.Skipf("terminal library: %v", err)
	}
	d := testDaemonForDataDir(paths.DataDir())
	ctx := context.Background()
	const projectID = "11111111-1111-4111-8111-111111111111"
	if err := d.call(ctx, protocol.MethodProjectsAdd, map[string]any{
		"id": projectID, "name": "demo", "path": "/tmp/demo",
	}, nil); err != nil {
		tst.Fatalf("seed project: %v", err)
	}
	if err := d.call(ctx, protocol.MethodTabsSave, map[string]any{
		"workspace": "/tmp/demo",
		"tabs": []map[string]any{{
			"id": "tab-1", "projectID": projectID, "workspacePath": "/tmp/demo",
			"order": 0, "daemonSessionID": "sess-1",
		}},
	}, nil); err != nil {
		tst.Fatalf("seed tabs: %v", err)
	}

	state := New()
	state.localRPCFn = d.call
	state.daemonDialHook = func(ctx context.Context, _ string) (*daemonClient, error) {
		return fakeShellDaemonDialer(tst)(ctx)
	}
	state.agentDialHook = func(string, func(protocol.Event)) (*agentClient, error) {
		return fakeControlAgent(tst), nil
	}
	st := state.daemonState()
	st.probeFn = func(context.Context) daemonSnapshot {
		return daemonSnapshot{Probed: true, Running: true, Socket: state.socket()}
	}

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	state.useDaemon()
	defer func() {
		state.runs.CloseAll()
		if state.agentRPC != nil {
			state.agentRPC.Close()
		}
		if state.daemon != nil {
			state.daemon.closeAll()
		}
	}()

	waitAppFrames(tst, tt, func() bool {
		list := state.runs.List()
		return len(list) == 1 && list[0].DaemonID() == "sess-1"
	}, "restore live shell tab through useDaemon", 8*time.Second)
}

// TestDaemonColdStartShowsStartingStateUntilDaemonReady covers the real startup
// order: Attach runs before SetupPlatform's initDaemon, so the first frame must
// show the starting state rather than an offline error, and must recover once
// the daemon comes up.
func TestDaemonColdStartShowsStartingStateUntilDaemonReady(tst *testing.T) {
	settingsTestHome(tst)
	d := testDaemonForDataDir(paths.DataDir())
	ctx := context.Background()
	if err := d.call(ctx, protocol.MethodProjectsAdd, map[string]any{
		"id": "11111111-1111-4111-8111-111111111111", "name": "Harbor", "path": "/tmp/harbor",
	}, nil); err != nil {
		tst.Fatalf("seed project: %v", err)
	}

	// Simulate the production launch order where no control plane exists when
	// Attach runs: disable the test factory until the daemon path has started.
	savedFactory := localRPCFactory
	localRPCFactory = nil
	defer func() { localRPCFactory = savedFactory }()

	state := New()
	state.Attach(nil)
	if !state.daemonStarting || state.daemonUnavailable {
		tst.Fatalf("after Attach: starting=%v unavailable=%v, want starting only", state.daemonStarting, state.daemonUnavailable)
	}
	tt := ui.NewTester(state.View, 1280, 820)
	defer state.runs.CloseAll()
	tt.Frame()
	startingText := t("正在启动本地 Daemon…", "Starting the local daemon…")
	if _, ok := tt.Find(startingText); !ok {
		tst.Fatalf("first frame missing accessible startup splash %q", startingText)
	}

	state.localRPCFn = d.call
	state.agentDialHook = func(string, func(protocol.Event)) (*agentClient, error) {
		return fakeControlAgent(tst), nil
	}
	var dials atomic.Int32
	state.daemonDialHook = func(ctx context.Context, socket string) (*daemonClient, error) {
		if dials.Add(1) == 1 {
			return nil, errors.New("daemon not up yet")
		}
		return fakeShellDaemonDialer(tst)(ctx)
	}
	state.daemonProbeHook = func(string) daemonProbe { return daemonProbe{} }
	state.daemonStartHook = func(string) error { return nil }
	st := state.daemonState()
	st.probeFn = func(context.Context) daemonSnapshot {
		return daemonSnapshot{Probed: true, Running: true, Socket: state.socket()}
	}
	defer func() {
		if state.agentRPC != nil {
			state.agentRPC.Close()
		}
		if state.daemon != nil {
			state.daemon.closeAll()
		}
	}()

	state.initDaemon()
	waitAppFrames(tst, tt, func() bool {
		return !state.daemonStarting && !state.daemonUnavailable && state.daemonAvailable()
	}, "cold start to reach ready", 8*time.Second)
	// Backend readiness must not wait for the visual hold.
	tt.Advance(brandSplashMinDuration)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if _, ok := tt.Find(startingText); ok {
		tst.Fatalf("ready frame still shows starting state: %q", joined)
	}
	if strings.Contains(joined, t("无法连接本地 Daemon", "Local daemon unavailable")) {
		tst.Fatalf("ready frame shows offline diagnostics: %q", joined)
	}
	if !strings.Contains(joined, "Harbor") {
		tst.Fatalf("ready frame missing restored project; texts = %q", joined)
	}
}

// TestDaemonOfflineRetryShowsStartingState proves the offline diagnostic action gives
// visible feedback while the daemon is being brought back.
func TestDaemonOfflineRetryShowsStartingState(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	state.daemonUnavailable = true
	state.daemonStarting = false
	state.daemonDownReason = "offline"
	state.agentDisconnected = true
	st := state.daemonState()
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	st.restartFn = func(context.Context, bool) (daemonSnapshot, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-gate
		return daemonSnapshot{Probed: true, Running: true}, nil
	}
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	if err := tt.Click(t("重试启动", "Retry start")); err != nil {
		tst.Fatalf("click retry start: %v", err)
	}
	<-started
	startingText := t("正在启动本地 Daemon…", "Starting the local daemon…")
	waitAppFrames(tst, tt, func() bool {
		return strings.Contains(strings.Join(tt.Texts(), "\n"), startingText)
	}, "starting state while retry runs", 3*time.Second)
	if !state.daemonStarting {
		tst.Fatal("daemonStarting must stay true until the retry finishes")
	}
	close(gate)
	waitAppFrames(tst, tt, func() bool {
		return !state.daemonStarting && !state.daemonUnavailable && !st.restarting
	}, "retry to finish", 3*time.Second)
}

// TestDaemonUnavailableFailsClosedWithStaleLinks proves stale transport
// pointers cannot keep serving RPCs once the window has marked the daemon
// unavailable.
func TestDaemonUnavailableFailsClosedWithStaleLinks(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	state.localRPCFn = nil
	state.daemon = newDaemonTransport(func(context.Context) (*daemonClient, error) {
		return nil, errors.New("dial failed")
	})
	state.agentRPC = fakeControlAgent(tst)
	defer state.agentRPC.Close()
	if !state.daemonAvailable() {
		tst.Fatal("expected a control-plane link before the failure")
	}
	state.markDaemonUnavailable(errors.New("connection lost"))
	if state.daemonAvailable() {
		tst.Fatal("daemonAvailable must be false after markDaemonUnavailable even with non-nil links")
	}
	if err := state.saveSetting([]string{"language"}, "en"); !errors.Is(err, errLocalDaemonUnavailable) {
		tst.Fatalf("saveSetting error = %v, want errLocalDaemonUnavailable", err)
	}
	if err := state.daemonCallNow(protocol.MethodSettingsGet, map[string]any{}, nil); !errors.Is(err, errLocalDaemonUnavailable) {
		tst.Fatalf("daemonCallNow error = %v, want errLocalDaemonUnavailable", err)
	}
}
