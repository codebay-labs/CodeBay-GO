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
type lazyFake struct {
	mu    sync.Mutex
	asked []string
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
		f.mu.Unlock()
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
	a.remotes = map[string]*remoteBackend{"h": {host: "h", transport: transport, staleChecked: true}}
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
