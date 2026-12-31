package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestPrepareSharedMirrorValidation covers the Mac folder rules: the default
// folder is created on demand, tilde paths expand, and custom paths must
// already exist as folders so a typo never mounts an empty directory.
func TestPrepareSharedMirrorValidation(t *testing.T) {
	settingsTestHome(t)
	t.Setenv("CODEBAY_DATA_DIR", t.TempDir())
	a := &App{}

	got, err := a.prepareSharedMirror("", "demo", "")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(a.mirrorRoot(), "demo")
	if got != want {
		t.Fatalf("default mirror = %q, want %q", got, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("default mirror not created: %v", err)
	}

	custom := filepath.Join(homeDir(), "custom")
	if err := os.MkdirAll(custom, 0755); err != nil {
		t.Fatal(err)
	}
	got, err = a.prepareSharedMirror("~/custom", "demo", "")
	if err != nil || got != custom {
		t.Fatalf("tilde mirror = %q, %v; want %q", got, err, custom)
	}

	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := a.prepareSharedMirror(missing, "demo", ""); err == nil {
		t.Fatal("missing custom mirror accepted")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("custom mirror must not be auto-created")
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.prepareSharedMirror(file, "demo", ""); err == nil {
		t.Fatal("file mirror accepted")
	}
	if _, err := a.prepareSharedMirror("relative/mirror", "demo", ""); err == nil {
		t.Fatal("relative mirror accepted")
	}
}

// TestSharedMirrorAvoidsDuplicateDefaultsAndOwnership proves two projects with
// the same name get distinct default folders, an explicit folder owned by
// another project is rejected, and a project can keep its own folder.
func TestSharedMirrorAvoidsDuplicateDefaultsAndOwnership(t *testing.T) {
	settingsTestHome(t)
	t.Setenv("CODEBAY_DATA_DIR", t.TempDir())
	root := filepath.Join(homeDir(), "CodeBayMirrors")
	firstMirror := filepath.Join(root, "api")
	a := &App{projectList: []projects.Project{
		{ID: "p1", Name: "first", Path: "/srv/api", Remote: "host1", Shared: true, LocalMirror: firstMirror},
		{ID: "p2", Name: "api", Path: "/srv/api", Remote: "host2"},
	}}

	got, err := a.prepareSharedMirror("", "api", "p2")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "api-2")
	if got != want {
		t.Fatalf("duplicate-name default mirror = %q, want %q", got, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("suffixed default mirror not created: %v", err)
	}

	if _, err := a.prepareSharedMirror(firstMirror, "api", "p2"); err == nil || !strings.Contains(err.Error(), "first") {
		t.Fatalf("occupied mirror error = %v, want owner name", err)
	}
	if err := os.MkdirAll(firstMirror, 0755); err != nil {
		t.Fatal(err)
	}
	if got, err := a.prepareSharedMirror(firstMirror, "first", "p1"); err != nil || got != firstMirror {
		t.Fatalf("own mirror rejected: %q, %v", got, err)
	}
}

// vfsRPCStub records VFS RPCs and lets each test return a scripted status.
type vfsRPCStub struct {
	mu       sync.Mutex
	calls    []string
	params   []protocol.VFSMountParams
	mount    protocol.VFSStatus
	mountErr error
	onMount  func(ctx context.Context, out *protocol.VFSStatus) error
	mounts   []protocol.VFSStatus
}

func (s *vfsRPCStub) call(ctx context.Context, method string, params, out any) error {
	s.mu.Lock()
	s.calls = append(s.calls, method)
	mountParams, _ := params.(protocol.VFSMountParams)
	if method == protocol.MethodVFSMount || method == protocol.MethodVFSRemount {
		s.params = append(s.params, mountParams)
	}
	onMount, mountErr := s.onMount, s.mountErr
	st, list := s.mount, append([]protocol.VFSStatus{}, s.mounts...)
	s.mu.Unlock()
	switch method {
	case protocol.MethodVFSMount, protocol.MethodVFSRemount:
		if onMount != nil {
			return onMount(ctx, out.(*protocol.VFSStatus))
		}
		if mountErr != nil {
			return mountErr
		}
		status := st
		if status.ProjectID == "" {
			status = protocol.VFSStatus{ProjectID: mountParams.ProjectID, Host: mountParams.Host, Path: mountParams.Path, Mirror: mountParams.Mirror, State: protocol.VFSStateMounted}
		}
		*out.(*protocol.VFSStatus) = status
	case protocol.MethodVFSUnmount:
		return nil
	case protocol.MethodVFSList:
		*out.(*protocol.VFSListResult) = protocol.VFSListResult{Mounts: list}
	case protocol.MethodSettingsGet, protocol.MethodProjectsList, protocol.MethodWorkspaceGet,
		protocol.MethodDiffnotesList, protocol.MethodTabsList:
		// Snapshot reads used by loadLocalSnapshot in reconciliation tests.
	default:
		return errors.New("unexpected method " + method)
	}
	return nil
}

// methods returns the VFS RPC calls only; snapshot refreshes triggered by
// status updates also issue settings/projects/workspace reads.
func (s *vfsRPCStub) methods() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.calls))
	for _, method := range s.calls {
		if strings.HasPrefix(method, "vfs.") {
			out = append(out, method)
		}
	}
	return out
}

func (s *vfsRPCStub) mountParamsList() []protocol.VFSMountParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.VFSMountParams{}, s.params...)
}

// TestMountProjectVFSMissingMirrorState proves a daemon-reported missing Mac
// folder becomes a visible error state and clears on unmount.
func TestMountProjectVFSMissingMirrorState(t *testing.T) {
	a := &App{started: true}
	mirror := filepath.Join(t.TempDir(), "missing")
	stub := &vfsRPCStub{mount: protocol.VFSStatus{
		ProjectID: "p1", Host: "host.invalid", Path: "/srv/demo",
		Mirror: mirror,
		State:  protocol.VFSStateError, Reason: protocol.VFSReasonMirrorMissing,
		Error: "shared folder does not exist",
	}}
	a.localRPCFn = stub.call
	p := projects.Project{
		ID:          "p1",
		Name:        "demo",
		Path:        "/srv/demo",
		Remote:      "host.invalid",
		Shared:      true,
		LocalMirror: mirror,
	}
	a.mountProjectVFS(p)
	status, errMsg := a.projectVFSStatus("p1")
	if status != vfsStatusError || errMsg == "" || a.err == "" {
		t.Fatalf("missing mirror state = %q %q err=%q", status, errMsg, a.err)
	}
	if !strings.Contains(a.err, "共享目录") || !strings.Contains(a.err, p.LocalMirror) {
		t.Fatalf("error does not name the shared folder: %q", a.err)
	}
	got := stub.mountParamsList()
	if len(got) != 1 || got[0].ProjectID != "p1" || got[0].Host != "host.invalid" || got[0].Path != "/srv/demo" || got[0].Mirror != p.LocalMirror {
		t.Fatalf("vfs.mount params = %+v", got)
	}
	a.unmountProjectVFS("p1")
	if status, _ := a.projectVFSStatus("p1"); status != "" {
		t.Fatalf("unmount left state %q", status)
	}
	if methods := stub.methods(); len(methods) != 2 || methods[0] != protocol.MethodVFSMount || methods[1] != protocol.MethodVFSUnmount {
		t.Fatalf("rpc calls = %v, want [vfs.mount vfs.unmount]", methods)
	}
}

// TestMountProjectVFSDaemonUnavailable proves the desktop never mounts shared
// folders on its own: without a daemon link the project fails visibly.
func TestMountProjectVFSDaemonUnavailable(t *testing.T) {
	savedFactory := localRPCFactory
	localRPCFactory = nil
	defer func() { localRPCFactory = savedFactory }()
	a := &App{started: true}
	p := projects.Project{ID: "p1", Path: "/srv/demo", Remote: "host.invalid", Shared: true, LocalMirror: t.TempDir()}
	a.mountProjectVFS(p)
	status, errMsg := a.projectVFSStatus("p1")
	if status != vfsStatusError || !strings.Contains(errMsg, "Daemon") || a.err == "" {
		t.Fatalf("daemon-unavailable state = %q %q err=%q", status, errMsg, a.err)
	}
}

// TestMountProjectVFSUnsharedUnmounts proves turning sharing off tears the
// daemon mount down instead of leaving a stale share behind.
func TestMountProjectVFSUnsharedUnmounts(t *testing.T) {
	a := &App{started: true}
	stub := &vfsRPCStub{}
	a.localRPCFn = stub.call
	stub.mounts = []protocol.VFSStatus{{ProjectID: "p1", State: protocol.VFSStateMounted}}
	if err := a.loadLocalSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if status, _ := a.projectVFSStatus("p1"); status != vfsStatusMounted {
		t.Fatalf("snapshot status = %q, want mounted", status)
	}
	a.unmountProjectVFS("p1")
	if methods := stub.methods(); len(methods) < 2 || methods[0] != protocol.MethodVFSList || methods[1] != protocol.MethodVFSUnmount {
		t.Fatalf("rpc calls = %v", methods)
	}
	a.mountProjectVFS(projects.Project{ID: "p2", Path: "/srv/x", Remote: "host", Shared: false, LocalMirror: "/tmp/x"})
	if methods := stub.methods(); methods[len(methods)-1] != protocol.MethodVFSUnmount {
		t.Fatalf("unshared project did not unmount: %v", methods)
	}
}

// TestVFSStatusEventsDriveUIStates proves vfs.status.changed events update the
// mirrored state and surface disconnect errors without polling.
func TestVFSStatusEventsDriveUIStates(t *testing.T) {
	a := &App{}
	emit := func(st protocol.VFSStatus) {
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		a.applyLocalEvent(protocol.Event{Type: protocol.EventVFSStatusChanged, Payload: raw})
	}
	emit(protocol.VFSStatus{ProjectID: "p1", Host: "dev-server", Path: "/srv/app", Mirror: "/work/mirror", State: protocol.VFSStateMounting})
	if status, _ := a.projectVFSStatus("p1"); status != vfsStatusMounting {
		t.Fatalf("mounting event status = %q", status)
	}
	emit(protocol.VFSStatus{ProjectID: "p1", Host: "dev-server", Path: "/srv/app", Mirror: "/work/mirror", State: protocol.VFSStateMounted})
	if status, _ := a.projectVFSStatus("p1"); status != vfsStatusMounted {
		t.Fatalf("mounted event status = %q", status)
	}
	emit(protocol.VFSStatus{ProjectID: "p1", State: protocol.VFSStateDisconnected, Reason: protocol.VFSReasonConnectionDropped, Error: "tunnel exited"})
	status, errMsg := a.projectVFSStatus("p1")
	if status != vfsStatusDisconnected || !strings.Contains(errMsg, "重新挂载") || a.err == "" {
		t.Fatalf("disconnected state = %q %q err=%q", status, errMsg, a.err)
	}
	emit(protocol.VFSStatus{ProjectID: "p1", State: protocol.VFSStateUnmounted})
	if status, _ := a.projectVFSStatus("p1"); status != "" {
		t.Fatalf("unmounted event left state %q", status)
	}
	if !isLocalDataEvent(protocol.Event{Type: protocol.EventVFSStatusChanged}) {
		t.Fatal("vfs event is not classified as a local data event")
	}
}

// TestVFSMountStaleResultIgnoredAfterUnmount proves a mount RPC that finishes
// after the user unmounted cannot resurrect a stale mounted state.
func TestVFSMountStaleResultIgnoredAfterUnmount(t *testing.T) {
	a := &App{started: true}
	entered := make(chan struct{})
	release := make(chan struct{})
	stub := &vfsRPCStub{}
	stub.onMount = func(ctx context.Context, out *protocol.VFSStatus) error {
		close(entered)
		<-release
		*out = protocol.VFSStatus{ProjectID: "p1", Host: "dev-server", Path: "/srv/app", Mirror: "/work/mirror", State: protocol.VFSStateMounted}
		return nil
	}
	a.localRPCFn = stub.call
	p := projects.Project{ID: "p1", Path: "/srv/app", Remote: "dev-server", Shared: true, LocalMirror: "/work/mirror"}
	done := make(chan struct{})
	go func() {
		a.mountProjectVFS(p)
		close(done)
	}()
	<-entered
	a.unmountProjectVFS("p1")
	close(release)
	<-done
	if status, _ := a.projectVFSStatus("p1"); status != "" {
		t.Fatalf("stale mount result resurrected state %q", status)
	}
}

// TestVFSRemountUsesDaemonRPC proves manual retry goes through vfs.remount and
// installs the returned status.
func TestVFSRemountUsesDaemonRPC(t *testing.T) {
	a := &App{started: true}
	stub := &vfsRPCStub{}
	a.localRPCFn = stub.call
	p := projects.Project{ID: "p1", Path: "/srv/app", Remote: "dev-server", Shared: true, LocalMirror: "/work/mirror"}
	a.remountProjectVFS(p)
	waitFor(t, func() bool {
		st, _ := a.projectVFSStatus("p1")
		return st == vfsStatusMounted
	}, "remount to reach mounted")
	methods := stub.methods()
	if len(methods) != 1 || methods[0] != protocol.MethodVFSRemount {
		t.Fatalf("rpc calls = %v, want [vfs.remount]", methods)
	}
	if got := stub.mountParamsList(); len(got) != 1 || got[0].Host != "dev-server" || got[0].Path != "/srv/app" || got[0].Mirror != "/work/mirror" {
		t.Fatalf("vfs.remount params = %+v", got)
	}
}

// TestVFSSnapshotReconcilesStaleEntries proves startup/reconnect restores the
// daemon's mounts and drops local states the daemon no longer tracks.
func TestVFSSnapshotReconcilesStaleEntries(t *testing.T) {
	a := &App{
		started: true,
		projectList: []projects.Project{
			{ID: "p1", Name: "a", Path: "/srv/a", Remote: "dev-server", Shared: true, LocalMirror: "/work/a"},
			{ID: "p2", Name: "b", Path: "/srv/b", Remote: "dev-server", Shared: true, LocalMirror: "/work/b"},
		},
	}
	a.vfsStates = map[string]vfsProjectState{
		"p2": {Status: vfsStatusMounted, Host: "dev-server", Path: "/srv/b", Mirror: "/work/b"},
		"p3": {Status: vfsStatusError, Err: "old failure"},
	}
	stub := &vfsRPCStub{mounts: []protocol.VFSStatus{
		{ProjectID: "p1", Host: "dev-server", Path: "/srv/a", Mirror: "/work/a", State: protocol.VFSStateMounted},
		{ProjectID: "p4", Host: "dev-server", Path: "/srv/d", Mirror: "/work/d", State: protocol.VFSStateDisconnected, Reason: protocol.VFSReasonConnectionDropped, Error: "tunnel exited"},
	}}
	a.localRPCFn = stub.call
	if err := a.loadLocalSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, _ := a.projectVFSStatus("p1"); st != vfsStatusMounted {
		t.Fatalf("p1 = %q, want mounted", st)
	}
	if st, _ := a.projectVFSStatus("p2"); st != "" {
		t.Fatalf("stale p2 state survived snapshot reconcile: %q", st)
	}
	if st, _ := a.projectVFSStatus("p3"); st != "" {
		t.Fatalf("stale p3 state survived snapshot reconcile: %q", st)
	}
	if st, msg := a.projectVFSStatus("p4"); st != vfsStatusDisconnected || !strings.Contains(msg, "重新挂载") {
		t.Fatalf("p4 = %q %q, want disconnected with retry hint", st, msg)
	}
	_ = time.Second
}

// TestCommitProjectSettingsRejectsMissingMirror proves invalid shared-folder
// input keeps the settings dialog open and leaves the saved project untouched.
func TestCommitProjectSettingsRejectsMissingMirror(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	settingsTestHome(t)
	a := &App{
		started:       true,
		activeProject: "p2",
	}
	wireTestRPC(t, a)
	p := projects.Project{ID: "p1", Name: "srv", Path: "/home/u/proj", Remote: "host.invalid"}
	addTestProject(t, p)
	a.projectList = []projects.Project{p}
	a.beginProjectSettings(p)
	st := a.uiSt()
	st.setShared = true
	st.setMirror = filepath.Join(dir, "missing")
	if a.commitProjectSettings() {
		t.Fatal("settings accepted a missing mirror")
	}
	if st.settingsID != "p1" {
		t.Fatalf("dialog closed on invalid input: %+v", st)
	}
	if got, _ := a.project("p1"); got.Shared || got.LocalMirror != "" {
		t.Fatalf("project changed on invalid input: %+v", got)
	}
	if a.err == "" {
		t.Fatal("missing error message")
	}
}

// TestProjectVFSStatusTextMapsStates covers the user-visible labels for every
// shared-directory state.
func TestProjectVFSStatusTextMapsStates(t *testing.T) {
	a := &App{palette: PaletteFor("light", false)}
	a.vfsStates = map[string]vfsProjectState{
		"p1": {Status: vfsStatusMounted},
		"p2": {Status: vfsStatusMounting},
		"p3": {Status: vfsStatusError, Err: "boom"},
		"p4": {Status: vfsStatusDisconnected},
	}
	for id, want := range map[string]string{
		"p1": "已挂载",
		"p2": "挂载中",
		"p3": "挂载失败",
		"p4": "连接已断开",
		"p5": "未挂载",
	} {
		label, detail, _ := a.projectVFSStatusText(projects.Project{ID: id})
		if label != want || detail == "" {
			t.Fatalf("%s label = %q detail=%q, want %q", id, label, detail, want)
		}
	}
}

func TestClosingRemoteUIKeepsDaemonVFSMount(t *testing.T) {
	a := &App{vfsStates: map[string]vfsProjectState{
		"p1": {Status: vfsStatusMounted, Host: "dev-server"},
	}}
	stub := &vfsRPCStub{}
	a.localRPCFn = stub.call
	a.closeRemotes()
	if len(stub.methods()) != 0 {
		t.Fatalf("closing UI called daemon: %v", stub.methods())
	}
	if st, _ := a.projectVFSStatus("p1"); st != vfsStatusMounted {
		t.Fatalf("mount state = %q", st)
	}
}
