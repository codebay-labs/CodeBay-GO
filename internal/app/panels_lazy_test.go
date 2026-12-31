package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// lazyFake answers files.listDir one level at a time and records which levels
// were asked for, so a test can prove the whole tree never crossed the wire.
type lazyReply struct {
	gate    chan struct{}
	entries []files.Entry
	err     error
}
type lazyFake struct {
	mu      sync.Mutex
	asked   []string
	replies map[string][]lazyReply
}

func (f *lazyFake) Handle(_ string, fr ipc.Frame) ([]ipc.Frame, error) {
	if fr.Type == ipc.TypeHello {
		welcome, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: welcome}}, nil
	}
	if fr.Type != ipc.TypeRPC {
		return nil, nil
	}
	var req protocol.Request
	if err := json.Unmarshal(fr.Payload, &req); err != nil {
		return nil, nil
	}
	var result any = map[string]any{}
	if req.Method == protocol.MethodFilesListDir {
		var p struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(req.Params, &p)
		f.mu.Lock()
		f.asked = append(f.asked, p.Path)
		var staged *lazyReply
		if queue := f.replies[p.Path]; len(queue) > 0 {
			value := queue[0]
			staged = &value
			f.replies[p.Path] = queue[1:]
		}
		f.mu.Unlock()
		if staged != nil {
			if staged.gate != nil {
				<-staged.gate
			}
			return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, staged.entries, staged.err)}}, nil
		}
		if p.Path == "" {
			result = []files.Entry{{Name: "keban", Dir: true}, {Name: "AGENT.md"}}
		} else {
			result = []files.Entry{{Name: "x.go"}}
		}
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)}}, nil
}

// TestRemoteExplorerTransfersOpenedLevelsOnly proves the lazy browse fetches
// the root and the opened folder, never the whole tree.
func TestRemoteExplorerTransfersOpenedLevelsOnly(t *testing.T) {
	fake, a, project := lazyHarness(t)
	data := a.panelsFor(project.ID)
	a.ensureLazyDir(project, data, "")
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return data.lazy[""] != nil
	}, "root level never arrived")
	if len(data.lazy[""]) != 2 || data.lazy[""][0].Name != "keban" {
		t.Fatalf("root level = %v", data.lazy[""])
	}
	a.ensureLazyDir(project, data, "keban")
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return data.lazy["keban"] != nil
	}, "keban level never arrived")
	if len(data.lazy["keban"]) != 1 || data.lazy["keban"][0].Name != "x.go" {
		t.Fatalf("keban level = %v", data.lazy["keban"])
	}
	// A second open of the same level must not re-transfer it.
	a.ensureLazyDir(project, data, "keban")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.asked) != 2 || fake.asked[0] != "" || fake.asked[1] != "keban" {
		t.Fatalf("asked levels = %v, want [ keban]", fake.asked)
	}
}

func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(msg)
}

// lazyHarness wires a bare App to a lazyFake daemon over an in-memory connection.
func lazyHarness(t *testing.T) (*lazyFake, *App, projects.Project) {
	t.Helper()
	fake := &lazyFake{}
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			for {
				frame, err := ipc.ReadFrame(server)
				if err != nil {
					return
				}
				replies, err := fake.Handle("", frame)
				if err != nil {
					return
				}
				for _, reply := range replies {
					if ipc.WriteFrame(server, reply) != nil {
						return
					}
				}
			}
		}()
		return newDaemonClient(ctx, client)
	})
	t.Cleanup(transport.closeAll)
	a := &App{}
	a.remotes = map[string]*remoteBackend{"h": {host: "h", transport: transport}}
	wireTestHostRoute(a)
	return fake, a, projects.Project{ID: "p1", Path: "/srv/xiaoduo", Remote: "h"}
}

// TestRefreshKeepsOldTreeWhileLoading: a refresh must not blank the loaded
// tree -- the old rows stay until the fresh answer swaps in.
func TestRefreshKeepsOldTreeWhileLoading(t *testing.T) {
	_, a, project := lazyHarness(t)
	old := a.panelsFor(project.ID)
	old.loaded = true
	old.lazy = map[string][]files.Entry{"": {{Name: "old.go"}}}
	a.stateMu.Lock()
	a.refreshPanels(project)
	got := a.panels[project.ID]
	loaded, hasRoot := got.loaded, got.lazy[""] != nil
	a.stateMu.Unlock()
	if !loaded || !hasRoot {
		t.Fatalf("refresh blanked the tree: loaded=%v lazy=%v", loaded, hasRoot)
	}
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()

		d := a.panels[project.ID]
		return d == old && !d.loading && len(d.lazy[""]) == 2
	}, "fresh root never swapped in")
}

// TestRefreshRetainsOpenLazyLevels: open folders keep their rows across the
// swap and re-ship in the background; unopened levels are dropped.
func TestRefreshRetainsOpenLazyLevels(t *testing.T) {
	fake, a, project := lazyHarness(t)
	a.openDirs = map[string]bool{"keban": true}
	old := a.panelsFor(project.ID)
	old.loaded = true
	old.lazy = map[string][]files.Entry{
		"":       {{Name: "keban", Dir: true}},
		"keban":  {{Name: "x.go"}},
		"closed": {{Name: "gone.go"}},
	}
	a.refreshPanels(project)
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()

		d := a.panels[project.ID]
		return d == old && !d.loading && d.lazy["keban"] != nil
	}, "open level was dropped by the refresh")
	a.stateMu.Lock()
	closed := a.panels[project.ID].lazy["closed"]
	a.stateMu.Unlock()
	if closed != nil {
		t.Fatalf("unopened level survived: %v", closed)
	}
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()

		if old.lazyBusy["keban"] {
			return false
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for _, p := range fake.asked {
			if p == "keban" {
				return true
			}
		}
		return false
	}, "open level never re-fetched")
}

// TestLocalExplorerLazyLoadsAllSiblingsAndHiddenEntries proves local projects
// browse lazily level-by-level: all sibling repos, empty directories, and
// dotfiles/dot-dirs appear while .git and .DS_Store stay hidden.
func TestLocalExplorerLazyLoadsAllSiblingsAndHiddenEntries(t *testing.T) {
	root := t.TempDir()
	front := filepath.Join(root, "xiaoduo-front")
	for _, dir := range []string{
		".config",
		".docs",
		".idea",
		".git",
		"empty-dir",
		"fe-client-ipa",
		"front-xd-keban",
		"xiaoduo-front-ums",
	} {
		if err := os.MkdirAll(filepath.Join(front, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{".DS_Store", "AGENTS.md", "fe-client-ipa/package.json"} {
		if err := os.WriteFile(filepath.Join(front, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{palette: Light(), openDirs: map[string]bool{}}
	project := projects.Project{ID: "local-p", Path: root}
	data := a.panelsFor(project.ID)
	a.ensurePanels(project)
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return data.loaded && data.lazy[""] != nil
	}, "local root lazy listing never arrived")

	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			a.fileRows(project, data)
		})
	}, 360, 600)
	tt.Frame()
	if err := tt.Click("xiaoduo-front"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return data.lazy["xiaoduo-front"] != nil
	}, "xiaoduo-front level never loaded")
	tt.Frame()
	for _, want := range []string{".config", ".docs", ".idea", "empty-dir", "fe-client-ipa", "front-xd-keban", "xiaoduo-front-ums", "AGENTS.md"} {
		if !tt.HasText(want) {
			t.Fatalf("missing entry %q; texts = %v", want, tt.Texts())
		}
	}
	for _, noise := range []string{".git", ".DS_Store"} {
		if tt.HasText(noise) {
			t.Fatalf("noise entry %q should stay hidden; texts = %v", noise, tt.Texts())
		}
	}
}

func TestExplorerDirectoryLoadingInlineAndRetry(test *testing.T) {
	for _, dark := range []bool{false, true} {
		test.Run(themeLabel(dark), func(tst *testing.T) {
			fake, a, project := lazyHarness(tst)
			a.palette = PaletteFor("", dark)
			data := a.panelsFor(project.ID)
			data.loaded = true
			data.lazy = map[string][]files.Entry{"": {{Name: "alpha", Dir: true}, {Name: "omega", Dir: true}}}
			first, second, third := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := func(c chan struct{}) {
				select {
				case <-c:
				default:
					close(c)
				}
			}
			tst.Cleanup(func() { release(first); release(second); release(third); data.cancelLazyDirs("", true) })
			fake.mu.Lock()
			fake.replies = map[string][]lazyReply{"alpha": {{gate: first, entries: []files.Entry{{Name: "stale.go"}}}, {gate: second, err: protocol.Errorf(protocol.CodeInvalidParams, "fixture denied")}, {gate: third, entries: []files.Entry{{Name: "fresh.go"}}}}}
			fake.mu.Unlock()
			tt := ui.NewTester(func() {
				a.bindUIContext()
				ui.Current().SetTheme(a.palette.Theme())
				ui.Column().Style(s.Width(s.Fill), s.Background(a.palette.Drawer)).Children(func() { a.fileRows(project, data) })
			}, 320, 400)
			tt.Frame()
			get := func(label string) ui.Rect {
				tst.Helper()
				r, ok := tt.Find(label)
				if !ok {
					tst.Fatalf("missing %q: %v", label, tt.Texts())
				}
				return r
			}
			click := func(label string) {
				tst.Helper()
				if err := tt.Click(label); err != nil {
					tst.Fatal(err)
				}
				tt.Frame()
			}
			pump := func(cond func() bool, msg string) {
				tst.Helper()
				deadline := time.Now().Add(4 * time.Second)
				for time.Now().Before(deadline) {
					tt.Frame()
					if cond() {
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				tst.Fatal(msg)
			}
			asked := func(n int) bool { fake.mu.Lock(); defer fake.mu.Unlock(); return len(fake.asked) >= n }
			label := t("读取中…", "Loading…")
			original := get("omega")
			click("alpha")
			pump(func() bool { return asked(1) }, "first read did not start")
			alpha, spin := get("alpha"), get(label)
			if spin.X <= alpha.X+alpha.W-12 || spin.X+spin.W > 320 || spin.Y < alpha.Y-5 || spin.Y+spin.H > alpha.Y+alpha.H+5 {
				tst.Fatalf("spinner not trailing on same row: alpha=%+v spin=%+v", alpha, spin)
			}
			if got := get("omega"); got.Y != original.Y {
				tst.Fatalf("pending read shifted sibling: %+v -> %+v", original, got)
			}
			// A rendered spinner should have non-background pixels in its own bounds.
			img := tt.Image()
			var ink int
			for y := int(spin.Y); y < int(spin.Y+spin.H); y++ {
				for x := int(spin.X); x < int(spin.X+spin.W); x++ {
					if !homeNear(homePixel(img, x, y), a.palette.Drawer) {
						ink++
					}
				}
			}
			if ink == 0 {
				tst.Fatal("spinner missing from rendered pixels")
			}
			click("alpha")
			if data.lazyBusy["alpha"] || tt.HasExactText(label) {
				tst.Fatal("collapse did not clear cancelled request and spinner")
			}
			click("alpha")
			if !data.lazyBusy["alpha"] {
				tst.Fatal("reopen did not start new request")
			}
			release(first)
			pump(func() bool { return asked(2) }, "second read did not start")
			if tt.HasText("stale.go") {
				tst.Fatal("old cancelled reply replaced new read")
			}
			get(label)
			release(second)
			retry := t("读取失败，重试", "Read failed, retry")
			pump(func() bool { return tt.HasExactText(retry) }, "failure did not stay visible inline")
			if data.lazyErrors["alpha"] == nil || tt.HasExactText(label) {
				tst.Fatal("failure hidden as empty directory")
			}
			if got := get("omega"); got.Y != original.Y {
				tst.Fatalf("failure shifted sibling: %+v", got)
			}
			click(retry)
			pump(func() bool { return asked(3) }, "retry did not start")
			release(third)
			pump(func() bool { return tt.HasText("fresh.go") }, "fresh child never arrived")
			if tt.HasExactText(label) || tt.HasExactText(retry) || tt.HasText("stale.go") {
				tst.Fatal("terminal state still shows busy/error or stale child")
			}
		})
	}
}

func TestExplorerRootEmptyAndHostSwitch(tst *testing.T) {
	fake, a, project := lazyHarness(tst)
	a.palette = Light()
	data := a.panelsFor(project.ID)
	data.loaded = true
	data.lazy = map[string][]files.Entry{}
	rootGate, childGate := make(chan struct{}), make(chan struct{})
	release := func(c chan struct{}) {
		select {
		case <-c:
		default:
			close(c)
		}
	}
	tst.Cleanup(func() { release(rootGate); release(childGate); data.cancelLazyDirs("", true) })
	fake.mu.Lock()
	fake.replies = map[string][]lazyReply{"": {{gate: rootGate, entries: nil}}, "alpha": {{gate: childGate, entries: []files.Entry{{Name: "first-host.go"}}}}}
	fake.mu.Unlock()
	other := projects.Project{ID: "p2", Path: "/other", Remote: "other-host"}
	otherData := a.panelsFor(other.ID)
	otherData.loaded = true
	otherData.lazy = map[string][]files.Entry{"": {{Name: "alpha", Dir: true}}, "alpha": {{Name: "second-host.go"}}}
	active := false
	tt := ui.NewTester(func() {
		a.bindUIContext()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			watchUI(func() bool { return active }, func(second bool) {
				if second {
					a.fileRows(other, otherData)
				} else {
					a.fileRows(project, data)
				}
			})
		})
	}, 320, 400)
	tt.Frame()
	label := t("读取中…", "Loading…")
	if r, ok := tt.Find(label); !ok || r.X < 60 || r.X > 250 {
		tst.Fatalf("initial root loading is not centered: %+v %v", r, ok)
	}
	pump := func(cond func() bool, msg string) {
		tst.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			if cond() {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		tst.Fatal(msg)
	}
	release(rootGate)
	pump(func() bool { return data.lazy[""] != nil && !tt.HasExactText(label) }, "empty root failed to settle")
	if len(data.lazy[""]) != 0 {
		tst.Fatal("empty root gained placeholder entries")
	}
	data.lazy[""] = []files.Entry{{Name: "alpha", Dir: true}}
	tt.Frame()
	if err := tt.Click("alpha"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	pump(func() bool { fake.mu.Lock(); defer fake.mu.Unlock(); return len(fake.asked) >= 2 }, "first host child did not start")
	active = true
	tt.Frame()
	pump(func() bool { return tt.HasText("second-host.go") }, "second host tree not visible")
	if tt.HasExactText(label) {
		tst.Fatal("first host loading leaked into selected second host")
	}
	release(childGate)
	pump(func() bool { return data.lazy["alpha"] != nil }, "first host read did not settle")
	if tt.HasText("first-host.go") || !tt.HasText("second-host.go") {
		tst.Fatal("late first host response replaced the second host")
	}
}
