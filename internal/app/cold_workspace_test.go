package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceSaveColdRPCDoesNotBlockUIAndKeepsLatest(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var saved []workspace.Mode
	a := &App{win: &mygo.Window{}, workspaces: map[string]workspace.State{"p": {Mode: workspace.Code}}}
	a.SetLocalRPC(func(ctx context.Context, method string, p, out any) error {
		if method != protocol.MethodWorkspaceSave {
			return nil
		}
		snapshot := p.(map[string]any)["workspace"].(workspace.States)
		mu.Lock()
		first := len(saved) == 0
		saved = append(saved, snapshot["p"].Mode)
		mu.Unlock()
		if first {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
	began := time.Now()
	a.saveWorkspaces()
	if time.Since(began) > 50*time.Millisecond {
		t.Fatal("workspace save blocked the caller")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("save didn't start")
	}
	a.workspaces["p"] = workspace.State{Mode: workspace.Agent}
	a.saveWorkspaces()
	a.workspaces["p"] = workspace.State{Mode: workspace.Git}
	a.saveWorkspaces()
	close(release)
	if !a.workspaceWriter.wait(time.Second) {
		t.Fatal("save didn't drain")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(saved) != 2 || saved[0] != workspace.Code || saved[1] != workspace.Git {
		t.Fatalf("coalesced saves=%v", saved)
	}
}

func TestRemoteGitReadsDoNotBootstrapDaemon(t *testing.T) {
	var connects atomic.Int32
	a := &App{settingsValues: map[string]any{machineHostsKey: []any{"fixture"}}, palette: Light()}
	a.SetLocalRPC(func(ctx context.Context, method string, p, out any) error {
		switch method {
		case protocol.MethodHostsStatus:
			*out.(*protocol.HostStatus) = protocol.HostStatus{Host: "fixture", Known: true, State: protocol.HostStateDisconnected}
			return nil
		case protocol.MethodHostsConnect:
			connects.Add(1)
			time.Sleep(20 * time.Millisecond)
			*out.(*protocol.HostStatus) = protocol.HostStatus{Host: "fixture", Known: true, State: protocol.HostStateFailed, Error: &protocol.HostError{Code: protocol.CodeHostUnavailable, Message: "fixture architecture probe failed", Reason: "connect_failed"}}
			return nil
		}
		if method == protocol.MethodGitStatus {
			return protocol.Errorf(protocol.CodeHostUnavailable, "fixture SSH data channel unavailable")
		}
		return errors.New("no additional fixture RPC")
	})
	ctx, cancel := context.WithTimeout(backgroundGit(context.Background()), 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 58; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := a.gitForProject(projects.Project{Remote: "fixture", Path: fmt.Sprintf("/repo/%d", i)}).ReadStatus(ctx, fmt.Sprintf("/repo/%d", i))
			if !hostScanUnavailable(err) {
				t.Errorf("expected shared SSH failure, got %v", err)
			}
		}(i)
	}
	wg.Wait()
	if connects.Load() != 0 {
		t.Fatalf("58 read-only repo failures bootstrapped daemon %d times", connects.Load())
	}
}

func TestRemoteBackgroundGitPeakOneAndCancelQueued(t *testing.T) {
	var peak, active, calls atomic.Int32
	b := &remoteBackend{host: "fixture"}
	b.lastAlive.Store(time.Now().UnixNano())
	a := &App{remotes: map[string]*remoteBackend{"fixture": b}}
	a.SetLocalRPC(func(ctx context.Context, method string, p, out any) error {
		n := active.Add(1)
		defer active.Add(-1)
		calls.Add(1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		select {
		case <-time.After(5 * time.Millisecond):
			return json.Unmarshal([]byte(`{"repositoryRoot":"/fixture","branch":"main"}`), out)
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	ctx, cancel := context.WithTimeout(backgroundGit(context.Background()), 40*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 58; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = a.gitForProject(projects.Project{Remote: "fixture", Path: "/fixture"}).ReadStatus(ctx, "/fixture")
		}()
	}
	wg.Wait()
	if peak.Load() != 1 || calls.Load() >= 58 {
		t.Fatalf("peak=%d calls=%d", peak.Load(), calls.Load())
	}
}

// Use the same openWorkbenchTab and ensurePanels entrypoints the real Git and
// Explorer UI call, while the cache RPC is intentionally held.
func TestColdGitAndExplorerClickKeepsUIResponsive(t *testing.T) {
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	project := projects.Project{ID: "p", Name: "fixture", Path: "/fixture", Remote: "fixture"}
	a := &App{palette: Light(), projectList: []projects.Project{project}, activeProject: project.ID, activeMode: workspace.Projects, settingsValues: map[string]any{machineHostsKey: []any{"fixture"}}}
	a.remoteCache = newDaemonCache(a)
	a.SetLocalRPC(func(ctx context.Context, method string, p, out any) error {
		switch method {
		case protocol.MethodCacheGet:
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			*out.(*agentopts.CacheGetResult) = agentopts.CacheGetResult{}
			return nil
		case protocol.MethodHostsStatus:
			*out.(*protocol.HostStatus) = protocol.HostStatus{Host: "fixture", Known: true, Disabled: true, State: protocol.HostStateDisabled}
			return nil
		}
		return errors.New("offline fixture")
	})
	var frames atomic.Int32
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		ui.OnFrame(func(ui.Frame) bool { frames.Add(1); return true })
		ui.Column().Children(func() {
			ui.Button("Open Git fixture").OnClick(func() { a.openWorkbenchTab() })
			ui.Button("Open Explorer fixture").OnClick(func() { a.ensurePanels(project) })
		})
	}, 600, 400)
	tt.Frame()
	start := time.Now()
	if err := tt.Click("Open Git fixture"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Open Explorer fixture"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("cold UI blocked %v", elapsed)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("cold cache request did not run")
		}
	}
	count := frames.Load()
	tt.Frame()
	if frames.Load() <= count {
		t.Fatal("UI heartbeat stalled while cache IPC was blocked")
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if !a.workbench.loading && !a.panelsFor(project.ID).loading {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("background load did not resolve")
}

func TestUnifiedFooterTaskIndicatorIncludesSSHAndKeepsStopInPanel(t *testing.T) {
	settingsTestHome(t)
	old := uiLanguage()
	setUILanguage("zh-Hans")
	defer setUILanguage(old)
	a := &App{palette: Light(), activeMode: workspace.Git, remoteStates: map[string]*remoteConnState{"fixture": {connecting: true, step: "checking", frac: .3}}}
	var canceled atomic.Bool
	a.startBgTask("同步文件", "fixture", 1, nil)
	scan := a.startBgTask("扫描 Git 仓库", "fixture", 58, func() { canceled.Store(true) })
	a.updateBgTask(scan, "repo", 7, 58, "")
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		a.workspaceFooterBar()
		a.bgTasksOverlay()
	}, 800, 600)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("3 个后台任务") || !tt.HasText("7/58") || tt.HasText("正在检查远端…") || tt.HasText("checking") {
		t.Fatalf("footer must have single combined task summary: %v", tt.Texts())
	}
	if err := tt.Click("扫描 Git 仓库"); err != nil {
		t.Fatal(err)
	}
	destination := settingsTaskDestination(t, a, "tasks")
	if !destination.HasText("SSH fixture") || !destination.HasText("同步文件") || !destination.HasText("正在检查远端…") || destination.HasText("checking") {
		t.Fatalf("settings task center missing separate SSH/Git/file tasks: %v", destination.Texts())
	}
	// SSH updates in place even though the number of connecting hosts does not change.
	a.remoteProgress("fixture", .5, "uploading component")
	destination.Frame()
	destination.Frame()
	if !destination.HasText("正在上传远端组件") || destination.HasText("正在检查远端…") {
		t.Fatalf("settings task center did not refresh SSH progress: %v", destination.Texts())
	}
	if err := destination.Click("停止"); err != nil {
		t.Fatal(err)
	}
	if !canceled.Load() {
		t.Fatal("settings task center stop did not cancel selected scan")
	}
	tt.Resize(430, 600)
	tt.Frame()

}
