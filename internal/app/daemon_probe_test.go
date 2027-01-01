package app

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// probeServer answers the handshake and the calls the compatibility probe and
// the cleanup make, with the method set a test gives it.
type probeServer struct {
	methods []string
	stopped chan struct{}
}

func (s *probeServer) Handle(_ string, f ipc.Frame) ([]ipc.Frame, error) {
	switch f.Type {
	case ipc.TypeHello:
		body, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: body}}, nil
	case ipc.TypeList:
		return []ipc.Frame{{Type: ipc.TypeList, Payload: []byte("[]")}}, nil
	case ipc.TypeRPC:
		var req protocol.Request
		if err := json.Unmarshal(f.Payload, &req); err != nil {
			return nil, nil
		}
		var result any = map[string]any{}
		switch req.Method {
		case "describe":
			result = protocol.DescribeResult{Methods: s.methods}
		case "agent.list":
			result = map[string]any{"sessions": []any{}}
		case "daemon.shutdown":
			select {
			case s.stopped <- struct{}{}:
			default:
			}
			result = map[string]bool{"ok": true}
		}
		return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)}}, nil
	}
	return nil, nil
}

func testSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "codebay-probe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "daemon.sock")
}

func TestProbeDaemonReportsAnOldMethodSet(t *testing.T) {
	socket := testSocket(t)
	server := &probeServer{methods: []string{"ping", "describe", protocol.MethodAgentStart}, stopped: make(chan struct{}, 1)}
	listener, err := ipc.Listen(socket, server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	probe := probeDaemon(socket)
	if !probe.running {
		t.Fatal("a listening daemon must be reported running")
	}
	if probe.acp {
		t.Fatal("a daemon missing newer ACP methods (agent.queue / agent.pendingPermission) must not claim ACP")
	}

	server.methods = append([]string{"ping", "describe"}, localRequiredMethods...)
	probe = probeDaemon(socket)
	if !probe.running || !probe.acp {
		t.Fatalf("a daemon with all required methods must report running+acp, got %+v", probe)
	}
	if probe.staleChannels {
		t.Fatalf("a daemon without channels.list must not be flagged staleChannels, got %+v", probe)
	}

	server.methods = append([]string{"ping", "describe", protocol.MethodChannelsList}, localRequiredMethods...)
	probe = probeDaemon(socket)
	if !probe.running || !probe.acp || !probe.staleChannels {
		t.Fatalf("a daemon with channels.list but missing deliverables must report staleChannels, got %+v", probe)
	}

	server.methods = append(server.methods, channelDeliverableMethods...)
	probe = probeDaemon(socket)
	if !probe.running || !probe.acp || !probe.staleChannels {
		t.Fatalf("a daemon missing channels.remote.status must report staleChannels, got %+v", probe)
	}

	server.methods = append(server.methods, protocol.MethodChannelsRemoteStatus)
	probe = probeDaemon(socket)
	if !probe.running || !probe.acp || probe.staleChannels {
		t.Fatalf("a daemon with deliverables and channels.remote.status must not report staleChannels, got %+v", probe)
	}
}

func TestChooseLocalDaemonBlocksLegacyWithoutStoppingIt(t *testing.T) {
	socket := testSocket(t)
	server := &probeServer{
		methods: []string{"ping", "describe", "agent.list", "daemon.shutdown"},
		stopped: make(chan struct{}, 1),
	}
	listener, err := ipc.Listen(socket, server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	got, running, err := chooseLocalDaemon(filepath.Dir(socket), probeDaemon)
	if err == nil || running || got != socket {
		t.Fatalf("legacy daemon should block startup: %q %v %v", got, running, err)
	}
	if !probeDaemon(socket).running {
		t.Fatal("legacy daemon was disconnected")
	}
	select {
	case <-server.stopped:
		t.Fatal("legacy daemon received an unsolicited shutdown")
	default:
	}
}

func TestChooseLocalDaemonBlocksTwoLiveOwners(t *testing.T) {
	defaultSocket := testSocket(t)
	legacySocket := filepath.Join(filepath.Dir(defaultSocket), "daemon-oldbuild.sock")
	server := func(methods []string) *probeServer {
		return &probeServer{methods: methods, stopped: make(chan struct{}, 1)}
	}
	current := server(append([]string{"describe"}, localRequiredMethods...))
	old := server([]string{"describe", "daemon.shutdown"})
	for path, svc := range map[string]*probeServer{defaultSocket: current, legacySocket: old} {
		listener, err := ipc.Listen(path, svc)
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
	}
	if _, running, err := chooseLocalDaemon(filepath.Dir(defaultSocket), probeDaemon); err == nil || running {
		t.Fatalf("multiple active sockets should block startup, running=%v err=%v", running, err)
	}
	for _, svc := range []*probeServer{current, old} {
		select {
		case <-svc.stopped:
			t.Fatal("unexpected shutdown")
		default:
		}
	}
}

func TestChooseLocalDaemonUsesOneCompatibleBuildOwner(t *testing.T) {
	defaultSocket := testSocket(t)
	legacySocket := filepath.Join(filepath.Dir(defaultSocket), "daemon-oldbuild.sock")
	server := &probeServer{methods: append([]string{"describe"}, localRequiredMethods...), stopped: make(chan struct{}, 1)}
	listener, err := ipc.Listen(legacySocket, server)
	if err != nil {
		t.Fatal(err)
	}
	got, running, err := chooseLocalDaemon(filepath.Dir(defaultSocket), probeDaemon)
	if err != nil || !running || got != legacySocket {
		t.Fatalf("one compatible owner: %q %v %v", got, running, err)
	}
	listener.Close()
	got, running, err = chooseLocalDaemon(filepath.Dir(defaultSocket), probeDaemon)
	if err != nil || running || got != defaultSocket {
		t.Fatalf("no owner: %q %v %v", got, running, err)
	}
}

func TestDaemonStartupAndRetryFailClosedOnLegacyOwner(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.daemonProbeHook = func(string) daemonProbe { return daemonProbe{running: true} }
	started := false
	state.daemonStartHook = func(string) error { started = true; return nil }
	state.initDaemon()
	if started || !state.daemonUnavailable || state.daemonStarting || !strings.Contains(state.daemonDownReason, tLangDaemonLegacy()) {
		t.Fatalf("legacy startup must park offline without starting: %v %v %q", started, state.daemonStarting, state.daemonDownReason)
	}
	if _, _, err := state.restartLocalDaemonProcess(state.socket(), true); err == nil {
		t.Fatal("offline retry must not adopt or stop incompatible owner")
	}
}

func tLangDaemonLegacy() string { return t("旧版 Daemon", "An older daemon") }

func TestSettingsLoadDuringDaemonStartupDoesNotSeedEmptySnapshot(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	// TestMain supplies a fixture RPC globally; production has no link before
	// the daemon comes up. Exercise the actual unavailable gate explicitly.
	state.daemonStarting = true
	state.daemonUnavailable = true
	state.settingsLoadOnce()
	if state.err != "" || state.settingsValues != nil {
		tst.Fatalf("startup produced false error or empty settings: %q %v", state.err, state.settingsValues)
	}
}

func TestProbeDaemonTreatsUnknownHandshakeAsLive(t *testing.T) {
	socket := testSocket(t)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()
	probe := probeDaemon(socket)
	<-done
	if !probe.running || probe.acp {
		t.Fatalf("unknown listener must block a second writer: %+v", probe)
	}
}
