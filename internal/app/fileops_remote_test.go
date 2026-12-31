package app

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// fileOpsFake answers the files.* write methods and records what crossed the
// wire, so a test can prove a remote operation hit the server, not this Mac.
type fileOpsFake struct {
	mu          sync.Mutex
	calls       []string
	statMissing bool
	removeFail  bool
	removeCode  string
}

func (f *fileOpsFake) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fileOpsFake) saw(s string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == s {
			return true
		}
	}
	return false
}

func (f *fileOpsFake) Handle(_ string, fr ipc.Frame) ([]ipc.Frame, error) {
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
	var p struct {
		Path string `json:"path"`
		From string `json:"from"`
		To   string `json:"to"`
	}
	_ = json.Unmarshal(req.Params, &p)
	var result any = map[string]bool{"ok": true}
	var respErr error
	switch req.Method {
	case protocol.MethodFilesStat:
		f.record("stat:" + p.Path)
		if f.statMissing {
			respErr = protocol.Errorf(protocol.CodeNotFound, "gone")
		} else {
			result = files.Info{Name: p.Path}
		}
	case protocol.MethodFilesRemove:
		f.record("remove:" + p.Path)
		if f.removeFail {
			code := f.removeCode
			if code == "" {
				code = protocol.CodeInternal
			}
			respErr = protocol.Errorf(code, "refused")
		}
	case protocol.MethodFilesRename:
		f.record("rename:" + p.From + ">" + p.To)
	case protocol.MethodFilesMkdir:
		f.record("mkdir:" + p.Path)
	case protocol.MethodFilesCopy:
		f.record("copy:" + p.From + ">" + p.To)
	case protocol.MethodFilesWrite:
		f.record("write:" + p.Path)
	case protocol.MethodFilesListDir:
		result = []files.Entry{}
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, respErr)}}, nil
}

func fileOpsHarness(t *testing.T, fake *fileOpsFake) (*App, projects.Project) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cbops")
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
	a.remotes = map[string]*remoteBackend{"h": {host: "h", transport: transport}}
	wireTestHostRoute(a)
	return a, projects.Project{ID: "p1", Path: "/srv/remote-only", Remote: "h"}
}

// waitRemoteFileOp waits until the fileOp callback has finished and reported
// the wanted outcome. The post callback updates dock state under stateMu, so
// every read of those fields goes through the same lock.
func waitRemoteFileOp(t *testing.T, a *App, failed bool, msg string) {
	t.Helper()
	waitFor(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		st := a.dockSt()
		return !st.busy && st.failed == failed
	}, msg)
}

// TestRemoteDeleteCallsRemoveRPC: the delete must cross the wire and only then
// close the tabs -- the old os.RemoveAll path reported a success that never
// touched the server.
func TestRemoteDeleteCallsRemoveRPC(t *testing.T) {
	fake := &fileOpsFake{}
	a, project := fileOpsHarness(t, fake)
	tab := &readerTab{projectID: "p1", path: "x.go"}
	a.readerTabs = []*readerTab{tab}
	a.deleteEntry(project, "x.go")
	waitFor(t, func() bool { return fake.saw("remove:x.go") }, "remove never crossed the wire")
	waitRemoteFileOp(t, a, false, "delete never finished")
	a.stateMu.Lock()
	failed, status, tabs := a.dockSt().failed, a.dockSt().status, len(a.readerTabs)
	a.stateMu.Unlock()
	if failed {
		t.Fatalf("delete failed: %q", status)
	}
	if tabs != 0 {
		t.Fatalf("deleted file kept %d tab(s)", tabs)
	}
}

// TestRemoteDeleteFailureKeepsTab: a refused server delete must report red and
// leave the open tab alone.
func TestRemoteDeleteFailureKeepsTab(t *testing.T) {
	fake := &fileOpsFake{removeFail: true}
	a, project := fileOpsHarness(t, fake)
	tab := &readerTab{projectID: "p1", path: "x.go"}
	a.readerTabs = []*readerTab{tab}
	a.deleteEntry(project, "x.go")
	waitRemoteFileOp(t, a, true, "failure never reported")
	a.stateMu.Lock()
	kept := len(a.readerTabs) == 1 && a.readerTabs[0] == tab
	a.stateMu.Unlock()
	if !kept {
		t.Fatalf("failed delete closed the tab")
	}
}

// TestOldDaemonMethodNotFoundShowsError: a daemon without the new methods must
// surface the refusal, not fake a success.
func TestOldDaemonMethodNotFoundShowsError(t *testing.T) {
	fake := &fileOpsFake{removeFail: true, removeCode: protocol.CodeMethodNotFound}
	a, project := fileOpsHarness(t, fake)
	a.deleteEntry(project, "x.go")
	waitRemoteFileOp(t, a, true, "stale daemon never reported")
}

// TestRemoteRenameRekeysTabsAndDirs: a server rename carries the open tab and
// the expanded folders to the new path.
func TestRemoteRenameRekeysTabsAndDirs(t *testing.T) {
	fake := &fileOpsFake{statMissing: true}
	a, project := fileOpsHarness(t, fake)
	a.openDirs = map[string]bool{"old": true}
	tab := &readerTab{projectID: "p1", path: "old/x.go"}
	a.readerTabs = []*readerTab{tab}
	a.renameEntry(project, "old/x.go", "y.go")
	waitFor(t, func() bool { return fake.saw("rename:old/x.go>old/y.go") }, "rename never crossed the wire")
	waitRemoteFileOp(t, a, false, "rename never finished")
	a.stateMu.Lock()
	path, open := tab.path, a.openDirs["old"]
	a.stateMu.Unlock()
	if path != "old/y.go" {
		t.Fatalf("tab path = %q, want old/y.go", path)
	}
	if !open {
		t.Fatal("expanded folder lost")
	}
}

// TestRemoteCreateCallsMkdir: a new folder on a remote project is made on the
// server, not on this Mac.
func TestRemoteCreateCallsMkdir(t *testing.T) {
	fake := &fileOpsFake{statMissing: true}
	a, project := fileOpsHarness(t, fake)
	a.createEntry(project, "sub", "d", true)
	waitFor(t, func() bool { return fake.saw("mkdir:sub/d") }, "mkdir never crossed the wire")
	waitRemoteFileOp(t, a, false, "create never finished")
	if _, err := os.Stat("/srv/remote-only"); err == nil {
		t.Fatal("create touched this Mac's filesystem")
	}
}

// TestRemoteDuplicateCopiesOnServer: duplicate picks a free name over Stat and
// copies server-side, no bytes through the window.
func TestRemoteDuplicateCopiesOnServer(t *testing.T) {
	fake := &fileOpsFake{statMissing: true}
	a, project := fileOpsHarness(t, fake)
	a.duplicateEntry(project, "x.go", false)
	waitFor(t, func() bool { return fake.saw("copy:x.go>x copy.go") }, "copy never crossed the wire")
	waitRemoteFileOp(t, a, false, "duplicate never finished")
}

// TestRemotePasteCopiesOnServer: the in-app clipboard pastes through the
// server's copy, into the folder the menu was opened on.
func TestRemotePasteCopiesOnServer(t *testing.T) {
	fake := &fileOpsFake{statMissing: true}
	a, project := fileOpsHarness(t, fake)
	a.fileClip = &fileClipEntry{projectID: "p1", rel: "x.go"}
	a.pasteEntry(project, "dst")
	waitFor(t, func() bool { return fake.saw("copy:x.go>dst/x.go") }, "paste never crossed the wire")
	waitRemoteFileOp(t, a, false, "paste never finished")
	a.stateMu.Lock()
	open := a.openDirs["dst"]
	a.stateMu.Unlock()
	if !open {
		t.Fatal("paste target not opened")
	}
}

func TestFileSavedToastLeavesComposerAlone(tst *testing.T) {
	a := &App{status: "existing"}
	a.notifyFileSaved("remote-transfer", "docs/example.html")
	if a.status != "existing" || len(a.pendingToasts) != 1 {
		tst.Fatalf("status=%q toasts=%v", a.status, a.pendingToasts)
	}
	toast := a.pendingToasts[0]
	if toast.ID != "remote-transfer" || toast.Title != t("已保存 example.html", "Saved example.html") || toast.Timeout <= 0 {
		tst.Fatalf("unexpected save feedback: %+v", toast)
	}
}
