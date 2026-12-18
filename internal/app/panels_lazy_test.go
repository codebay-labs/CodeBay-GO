package app

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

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
	fake := &lazyFake{}
	// A short socket dir: macOS caps unix paths near 104 bytes.
	dir, err := os.MkdirTemp("", "cblazy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := dir + "/d.sock"
	listener, err := ipc.Listen(socket, fake)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return dialDaemon(ctx, socket)
	})
	a := &App{}
	a.remotes = map[string]*remoteBackend{"h": {host: "h", transport: transport, staleChecked: true}}
	project := projects.Project{ID: "p1", Path: "/srv/xiaoduo", Remote: "h"}
	data := a.panelsFor(project.ID)
	a.ensureLazyDir(project, data, "")
	waitFor(t, func() bool { return data.lazy[""] != nil }, "root level never arrived")
	if len(data.lazy[""]) != 2 || data.lazy[""][0].Name != "keban" {
		t.Fatalf("root level = %v", data.lazy[""])
	}
	a.ensureLazyDir(project, data, "keban")
	waitFor(t, func() bool { return data.lazy["keban"] != nil }, "keban level never arrived")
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

// lazyHarness wires a bare App to a lazyFake daemon over a loopback socket.
func lazyHarness(t *testing.T) (*lazyFake, *App, projects.Project) {
	t.Helper()
	fake := &lazyFake{}
	dir, err := os.MkdirTemp("", "cblazy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := dir + "/d.sock"
	listener, err := ipc.Listen(socket, fake)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return dialDaemon(ctx, socket)
	})
	a := &App{}
	a.remotes = map[string]*remoteBackend{"h": {host: "h", transport: transport, staleChecked: true}}
	return fake, a, projects.Project{ID: "p1", Path: "/srv/xiaoduo", Remote: "h"}
}

// TestRefreshKeepsOldTreeWhileLoading: a refresh must not blank the loaded
// tree -- the old rows stay until the fresh answer swaps in.
func TestRefreshKeepsOldTreeWhileLoading(t *testing.T) {
	_, a, project := lazyHarness(t)
	old := a.panelsFor(project.ID)
	old.loaded = true
	old.lazy = map[string][]files.Entry{"": {{Name: "old.go"}}}
	a.refreshPanels(project)
	if got := a.panels[project.ID]; !got.loaded || got.lazy[""] == nil {
		t.Fatalf("refresh blanked the tree: loaded=%v lazy=%v", got.loaded, got.lazy)
	}
	waitFor(t, func() bool {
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
		d := a.panels[project.ID]
		return d == old && !d.loading && d.lazy["keban"] != nil
	}, "open level was dropped by the refresh")
	if d := a.panels[project.ID]; d.lazy["closed"] != nil {
		t.Fatalf("unopened level survived: %v", d.lazy["closed"])
	}
	waitFor(t, func() bool {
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
