package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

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
		t.Fatalf("a daemon with channels.list but missing channels.side.* must report staleChannels, got %+v", probe)
	}

	server.methods = append(server.methods, channelSideMethods...)
	probe = probeDaemon(socket)
	if !probe.running || !probe.acp || !probe.staleChannels {
		t.Fatalf("a daemon missing channels.remote.status must report staleChannels, got %+v", probe)
	}

	server.methods = append(server.methods, protocol.MethodChannelsRemoteStatus)
	probe = probeDaemon(socket)
	if !probe.running || !probe.acp || probe.staleChannels {
		t.Fatalf("a daemon with channels.side.* and channels.remote.status must not report staleChannels, got %+v", probe)
	}
}

func TestStopIdleDaemonStopsOnlyACleanOne(t *testing.T) {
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

	stopIdleDaemon(socket)
	select {
	case <-server.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("an idle daemon was not told to stop")
	}
}
