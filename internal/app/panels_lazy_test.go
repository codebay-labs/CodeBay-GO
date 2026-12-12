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
