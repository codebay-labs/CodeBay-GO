package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestRestoreTabClosesOnFailedReopen checks a launch-time restore that cannot
// reopen closes its tab: no empty shell, no orphan session left on screen.
func TestRestoreTabClosesOnFailedReopen(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	tab := state.runs.OpenAgent(project.ID, root, "openCode", "OpenCode", "old")
	tab.restore = true
	payload, _ := json.Marshal(acpservice.StatusEvent{ID: tab.ID, Status: acpservice.StatusFailed, Error: "cannot reopen the session: refused"})
	state.applyAgentEvent(protocol.Event{Type: protocol.EventAgentStatus, Payload: payload})
	if state.runs.Get(tab.ID) != nil {
		t.Fatal("a failed restore left its empty tab behind")
	}
}

// startServer answers just enough of the daemon's control plane for a start:
// the event subscription and agent.start.
type startServer struct {
	started chan map[string]any
	// failStarts makes the next N agent.start calls fail, for retry tests.
	failStarts atomic.Int32
}

func (s *startServer) Handle(_ string, f ipc.Frame) ([]ipc.Frame, error) {
	if f.Type != ipc.TypeRPC {
		return nil, nil
	}
	var req protocol.Request
	if err := json.Unmarshal(f.Payload, &req); err != nil {
		return nil, nil
	}
	var result any = map[string]any{}
	switch req.Method {
	case "events.subscribe":
		result = protocol.SubscribeResult{}
	case protocol.MethodAgentStart:
		var params map[string]any
		_ = json.Unmarshal(req.Params, &params)
		if n := s.failStarts.Load(); n > 0 {
			s.failStarts.Add(-1)
			return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, errors.New("fake start refusal"))}}, nil
		}
		select {
		case s.started <- params:
		default:
		}
		result = map[string]any{"id": params["id"], "status": "starting"}
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)}}, nil
}

func TestStartACPSessionSendsTheOfficialCommand(t *testing.T) {
	// Hermetic home: no desktop profile patch to overlay.
	t.Setenv("HOME", t.TempDir())
	// A unix socket path is limited to ~104 bytes on macOS, which t.TempDir
	// can exceed; /tmp keeps the test portable.
	dir, err := os.MkdirTemp("/tmp", "codebay-agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "daemon.sock")
	server := &startServer{started: make(chan map[string]any, 1)}
	listener, err := ipc.Listen(socket, server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	client, err := dialAgentClient(socket, func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	a := &App{
		runs:     NewSessions(func(f func()) { f() }, func() terminal.Options { return terminal.Options{} }),
		agentRPC: client,
		settingsValues: map[string]any{"agents": []any{
			"deepSeek", map[string]any{"kind": "deepSeek", "isEnabled": true, "acpMode": true},
		}},
		projectList: []projects.Project{{ID: "p1", Name: "demo", Path: "/tmp"}},
	}
	project := projects.Project{ID: "p1", Name: "demo", Path: "/tmp"}
	a.startACPSession(project, launch.DeepSeek, "/tmp", "hello", "", false)

	select {
	case params := <-server.started:
		if params["project_id"] != "p1" || params["prompt"] != "hello" {
			t.Fatalf("params %+v", params)
		}
		argv, _ := params["argv"].([]any)
		want := []any{"dsh", "--profile", "acp"}
		if !reflect.DeepEqual(argv, want) {
			t.Fatalf("argv %v, want %v", argv, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent.start was never sent")
	}
	tabs := a.runs.List()
	if len(tabs) != 1 || !tabs[0].IsAgent() {
		t.Fatalf("tabs %+v", tabs)
	}
}
