package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/acp"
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
	// running mirrors the daemon's session map: a start for a live id answers
	// busy, a close removes it, so retry tests see the real collision.
	mu      sync.Mutex
	running map[string]bool
	closed  chan string
	// listSessions is the agent.list answer, for the stale-session sweep.
	listSessions []map[string]any
	// archived records sessions.archive params; sessionsList answers
	// sessions.list and listed reports that a reload asked for it.
	archived     chan map[string]any
	sessionsList []map[string]any
	listed       chan struct{}
	// listTerminals answers the LIST frame, so a retire test can hold a live
	// terminal in the fake daemon.
	listTerminals []map[string]any
	// verify answers verify.run: the exit code and output a topic's acceptance
	// check reports. Nil answers a pass.
	verify *verifyAnswer
	// policySets counts agent.setPolicies calls, so a test can prove a rule edit
	// reached a live session.
	policySets    atomic.Int32
	memberUpdates chan protocol.Request
}

// verifyAnswer is one canned acceptance verdict.
type verifyAnswer struct {
	ExitCode int
	Output   string
}

func (s *startServer) Handle(_ string, f ipc.Frame) ([]ipc.Frame, error) {
	if f.Type == ipc.TypeHello {
		welcome, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: welcome}}, nil
	}
	if f.Type == ipc.TypeList {
		rows, _ := json.Marshal(s.listTerminals)
		return []ipc.Frame{{Type: ipc.TypeList, Payload: rows}}, nil
	}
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
		id, _ := params["id"].(string)
		s.mu.Lock()
		if s.running == nil {
			s.running = map[string]bool{}
		}
		if s.running[id] {
			s.mu.Unlock()
			return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, protocol.Errorf(protocol.CodeBusy, "session %q is already running", id))}}, nil
		}
		s.running[id] = true
		s.mu.Unlock()
		select {
		case s.started <- params:
		default:
		}
		result = map[string]any{"id": id, "status": "starting"}
	case protocol.MethodSessionsArchive:
		var params map[string]any
		_ = json.Unmarshal(req.Params, &params)
		if s.archived != nil {
			select {
			case s.archived <- params:
			default:
			}
		}
		result = map[string]any{"archived": params["id"]}
	case protocol.MethodSessionsList:
		if s.listed != nil {
			select {
			case s.listed <- struct{}{}:
			default:
			}
		}
		result = map[string]any{"sessions": s.sessionsList, "count": len(s.sessionsList)}
	case protocol.MethodAgentSetPolicies:
		s.policySets.Add(1)
		result = map[string]any{}
	case protocol.MethodVerifyRun:
		ans := verifyAnswer{Output: "ok"}
		if s.verify != nil {
			ans = *s.verify
		}
		result = map[string]any{"exit_code": ans.ExitCode, "output": ans.Output}
	case protocol.MethodAgentSetConfig, protocol.MethodAgentAutoApprove:
		if s.memberUpdates != nil {
			s.memberUpdates <- req
		}
		result = map[string]any{"pending_requests": 0}
	case protocol.MethodAgentList:
		result = map[string]any{"sessions": s.listSessions}
	case protocol.MethodAgentClose:
		var params map[string]any
		_ = json.Unmarshal(req.Params, &params)
		id, _ := params["id"].(string)
		s.mu.Lock()
		delete(s.running, id)
		s.mu.Unlock()
		if s.closed != nil {
			select {
			case s.closed <- id:
			default:
			}
		}
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)}}, nil
}

func TestStartACPSessionSendsTheOfficialCommand(t *testing.T) {
	// Hermetic home: no profile patch to overlay.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DSH_HOME", "")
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
		settingsValues: map[string]any{
			"agents": []any{"deepSeek", map[string]any{"kind": "deepSeek", "isEnabled": true, "acpMode": true}},
			"proxy":  map[string]any{"mode": "custom", "url": "http://127.0.0.1:7890"},
		},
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
		env, _ := params["env"].([]any)
		joined := ""
		for _, entry := range env {
			if s, ok := entry.(string); ok {
				joined += s + "\n"
			}
		}
		if !strings.Contains(joined, "HTTPS_PROXY=http://127.0.0.1:7890") || !strings.Contains(joined, "NO_PROXY=localhost,127.0.0.1,::1") {
			t.Fatalf("local agent env missing custom proxy: %q", joined)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent.start was never sent")
	}
	tabs := a.runs.List()
	if len(tabs) != 1 || !tabs[0].IsAgent() {
		t.Fatalf("tabs %+v", tabs)
	}
}

// TestSweepClosesOnlyDeadRunSessions pins the orphan sweep: the daemon outlives
// app runs, so last run's sessions still hold their provider session and would
// stall a reopened conversation. Only sessions older than this process close.
func TestSweepClosesOnlyDeadRunSessions(t *testing.T) {
	state := homeTestApp(t)
	dir, err := os.MkdirTemp("/tmp", "codebay-sweep-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{
		started: make(chan map[string]any, 1),
		closed:  make(chan string, 4),
		listSessions: []map[string]any{
			{"id": "tab-old", "started_at": state.processStart.Add(-time.Hour).UnixMilli()},
			{"id": "tab-new", "started_at": state.processStart.Add(time.Hour).UnixMilli()},
		},
	}
	listener, err := ipc.Listen(filepath.Join(dir, "d.sock"), server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "d.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	state.sweepStaleAgentSessions(client)
	select {
	case id := <-server.closed:
		if id != "tab-old" {
			t.Fatalf("closed %q, want the dead run's tab-old", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the sweep must close the dead run's session")
	}
	select {
	case id := <-server.closed:
		t.Fatalf("the sweep closed this run's session %q", id)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestSnapshotReplacesEntries pins the client half of the replay coalescing:
// one snapshot event swaps the whole timeline instead of per-chunk folding.
func TestSnapshotReplacesEntries(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/tmp", "openCode", "OpenCode", "")
	payload, _ := json.Marshal(acpservice.SnapshotEvent{ID: tab.ID, Entries: []acp.Entry{
		{Kind: acp.EntryUser, Text: "hello history"},
		{Kind: acp.EntryAgent, Text: "old reply"},
	}})
	state.applyAgentEvent(protocol.Event{Type: protocol.EventAgentSnapshot, Payload: payload})
	if len(tab.agentEntries) != 2 || tab.agentEntries[1].Text != "old reply" {
		t.Fatalf("entries %+v", tab.agentEntries)
	}
	if tab.cover {
		t.Fatal("a snapshot must leave the cover behind")
	}
}
