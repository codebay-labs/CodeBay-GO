package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo/ui"
)

func TestSSHProgressElapsedAndTerminalAreStable(t *testing.T) {
	a := &App{palette: Light()}
	host := "fixture"
	started := time.Now().Add(-37 * time.Second).Truncate(time.Millisecond)
	st := protocol.HostStatus{Host: host, Attempt: 4, State: protocol.HostStateConnecting, Connecting: true, Progress: protocol.HostProgress{Step: "checking architecture", Frac: .3, StartedAtMS: started.UnixMilli()}}
	if !a.applyHostStatus(host, st) {
		t.Fatal("initial status rejected")
	}
	tasks := a.remoteBackgroundTasks()
	if len(tasks) != 1 || !tasks[0].StartedAt.Equal(started) {
		t.Fatalf("task=%+v", tasks)
	}
	// Progress changes cannot reset the task's duration.
	data, _ := json.Marshal(hostProgressPayload{Host: host, Attempt: 4, Step: "checking binary", Frac: .4, StartedAtMS: started.UnixMilli()})
	a.applyHostEvent(protocol.Event{Type: protocol.EventHostProgress, Payload: data})
	tasks = a.remoteBackgroundTasks()
	if len(tasks) != 1 || !tasks[0].StartedAt.Equal(started) || tasks[0].Detail != tr("正在检查远端组件", "Checking remote component") {
		t.Fatalf("updated task=%+v", tasks)
	}
	a.bgTaskState().open = true
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		a.workspaceFooterBar()
		a.bgTasksOverlay()
	}, 700, 500)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("37s") {
		t.Fatalf("elapsed task not rendered: %v", tt.Texts())
	}
	// Use real interval values without sleeping a UI fixture for many seconds.
	a.remotesMu.Lock()
	a.remoteStates[host].startedAt = started.Add(-2 * time.Second)
	a.remotesMu.Unlock()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("39s") {
		t.Fatalf("elapsed did not update: %v", tt.Texts())
	}
	a.applyHostStatus(host, protocol.HostStatus{Host: host, Attempt: 4, State: protocol.HostStateFailed, Error: &protocol.HostError{Reason: "connect_failed", Message: "fixture refusal"}})
	a.applyHostEvent(protocol.Event{Type: protocol.EventHostProgress, Payload: data})
	if a.applyHostStatus(host, st) {
		t.Fatal("late connecting snapshot accepted after terminal failure")
	}
	if len(a.remoteBackgroundTasks()) != 0 {
		t.Fatal("late progress resurrected failed attempt")
	}
	fresh := st
	fresh.Attempt = 5
	fresh.Progress.StartedAtMS = time.Now().UnixMilli()
	a.applyHostStatus(host, fresh)
	if tasks = a.remoteBackgroundTasks(); len(tasks) != 1 || time.Since(tasks[0].StartedAt) > time.Second {
		t.Fatal("new attempt did not start its own clock")
	}
	a.applyHostStatus(host, protocol.HostStatus{Host: host, Attempt: 5, State: protocol.HostStateConnected, Connected: true})
	ready, _ := json.Marshal(hostProgressPayload{Host: host, Attempt: 5, Step: "ready", Frac: 1})
	a.applyHostEvent(protocol.Event{Type: protocol.EventHostProgress, Payload: ready})
	if len(a.remoteBackgroundTasks()) != 0 {
		t.Fatal("ready progress resurrected connected attempt")
	}
}

func TestSSHMirrorDaemonInstanceResetAllowsNewAttemptAndRejectsOldRPC(t *testing.T) {
	a := &App{}
	host := "fixture"
	a.applyHostStatus(host, protocol.HostStatus{Host: host, Attempt: 9, State: protocol.HostStateConnecting, Connecting: true})
	oldEpoch := a.remoteEpoch
	// Instance change resets attempts, not the user's registered machines.
	a.resetRemoteHostMirrors()
	if !a.applyHostStatus(host, protocol.HostStatus{Host: host, Attempt: 1, State: protocol.HostStateConnected, Connected: true}) {
		t.Fatal("new daemon attempt rejected")
	}
	if a.applyHostStatusEpoch(host, protocol.HostStatus{Host: host, Attempt: 9, State: protocol.HostStateConnecting, Connecting: true}, &oldEpoch) {
		t.Fatal("obsolete RPC snapshot accepted")
	}
	if connecting, _ := a.remoteConnection(host); connecting {
		t.Fatal("old daemon resurrected checking")
	}
}
