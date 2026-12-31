package app

import (
	"context"
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"os"
	"sync"
	"testing"
)

func TestMachineLifecycleRetainsHistoryButFiltersActiveProjects(t *testing.T) {
	a := &App{settingsValues: map[string]any{machineHostsKey: []any{"valid", "disabled"}, disabledMachineHostsKey: []any{"disabled"}}, projectList: []projects.Project{{ID: "disabled-project", Remote: "disabled"}, {ID: "orphan-project", Remote: "orphan"}, {ID: "valid-project", Remote: "valid"}, {ID: "local-project"}}, activeProject: "disabled-project"}
	a.reconcileActiveProject()
	if a.activeProject == "disabled-project" || a.activeProject == "orphan-project" {
		t.Fatal("unavailable project retained as active")
	}
	if got := a.activeProjects(); len(got) != 2 {
		t.Fatalf("active projects = %v", got)
	}
	if len(a.projectList) != 4 {
		t.Fatal("historical projects deleted")
	}
	if a.remoteBackendFor("disabled") != nil || a.remoteBackendFor("orphan") != nil {
		t.Fatal("unavailable remote returned backend")
	}
	done := false
	a.scanProjectAsync(a.projectList[0], func() { done = true })
	if !done {
		t.Fatal("disabled scan not short-circuited")
	}
	a.settingsValues[disabledMachineHostsKey] = []any{}
	if got := a.activeProjects(); len(got) != 3 {
		t.Fatalf("re-enabled projects = %v", got)
	}
}

type machineStopFixture struct {
	mu             sync.Mutex
	closed, killed []string
}

func (f *machineStopFixture) Handle(_ string, frame ipc.Frame) ([]ipc.Frame, error) {
	switch frame.Type {
	case ipc.TypeHello:
		b, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: b}}, nil
	case ipc.TypeKill:
		f.mu.Lock()
		f.killed = append(f.killed, string(frame.Payload))
		f.mu.Unlock()
		return []ipc.Frame{{Type: ipc.TypeKill, Payload: frame.Payload}}, nil
	case ipc.TypeRPC:
		var req protocol.Request
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, err
		}
		if req.Method == protocol.MethodAgentClose {
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(req.Params, &p)
			f.mu.Lock()
			f.closed = append(f.closed, p.ID)
			f.mu.Unlock()
		}
		return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, map[string]any{}, nil)}}, nil
	}
	return nil, nil
}
func TestDisableStopsOnlyExistingOwnedDesktopTabs(t *testing.T) {
	dir, err := os.MkdirTemp("", "cb-stop")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := dir + "/d.sock"
	fixture := &machineStopFixture{}
	listener, err := ipc.Listen(socket, fixture)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) { return dialDaemon(ctx, socket) })
	defer transport.closeAll()
	conn, err := dialDaemon(context.Background(), socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	runs := NewSessions(nil, nil)
	agent := runs.OpenAgent("p", "/fixture", "codex", "Codex", "owned")
	agent.remote = "off"
	agent.agentStatus = "ready"
	other := runs.OpenAgent("q", "/fixture", "codex", "Codex", "other")
	other.remote = "other"
	other.agentStatus = "ready"
	pty := &Tab{ID: "pty-ui", ProjectID: "p", remote: "off", daemon: newDaemonConn(conn, "pty-owned")}
	runs.tabs = append(runs.tabs, pty)
	a := &App{runs: runs, remotes: map[string]*remoteBackend{"off": {host: "off", transport: transport}}}
	a.stopMachineTabs("offline")
	a.stopMachineTabs("off")
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.closed) != 1 || fixture.closed[0] != agent.ID || len(fixture.killed) != 1 || fixture.killed[0] != "pty-owned" {
		t.Fatalf("wrong remote shutdown targets: %v %v", fixture.closed, fixture.killed)
	}
	if other.agentStatus != "ready" || !pty.exited || agent.agentStatus != "closed" {
		t.Fatal("unexpected local terminal states")
	}
	a.settingsValues = map[string]any{disabledMachineHostsKey: []any{"off"}}
	if len(a.mainTabs()) != 1 || len(a.allMainTabs()) != 3 {
		t.Fatal("disabled tabs were not hidden without dropping history")
	}
}
