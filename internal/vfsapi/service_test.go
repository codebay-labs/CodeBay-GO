package vfsapi

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type fakeForward struct {
	mu     sync.Mutex
	done   chan struct{}
	closed bool
	stops  int
}

func newFakeForward() *fakeForward {
	return &fakeForward{done: make(chan struct{})}
}

func (f *fakeForward) Done() <-chan struct{} { return f.done }

func (f *fakeForward) Stop() {
	f.mu.Lock()
	f.stops++
	if !f.closed {
		f.closed = true
		close(f.done)
	}
	f.mu.Unlock()
}

func (f *fakeForward) drop() {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.done)
	}
	f.mu.Unlock()
}

func (f *fakeForward) stopCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stops
}

type fwdCall struct {
	host string
	sock string
	addr string
}

type fakeSSH struct {
	mu sync.Mutex

	nonEmpty   bool
	socketWait chan struct{} // when set, test -S blocks until closed or ctx done
	socketOK   bool
	mountOK    bool
	mountLog   string
	ensureErr  error
	fwdErr     error
	runHook    func(script string) (string, error, bool)

	calls        []string
	forwards     []*fakeForward
	fwdCalls     []fwdCall
	cleanupCount int
}

func (f *fakeSSH) Run(ctx context.Context, host, script string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, script)
	nonEmpty := f.nonEmpty
	socketWait := f.socketWait
	socketOK := f.socketOK
	mountOK := f.mountOK
	mountLog := f.mountLog
	hook := f.runHook
	if strings.Contains(script, "fusermount3") {
		f.cleanupCount++
	}
	f.mu.Unlock()
	if hook != nil {
		if out, err, handled := hook(script); handled {
			return out, err
		}
	}
	switch {
	case strings.Contains(script, "CBVFS_NONEMPTY"):
		if nonEmpty {
			return "CBVFS_NONEMPTY\n", nil
		}
		return "CBVFS_EMPTY\n", nil
	case strings.HasPrefix(script, "test -S"):
		if socketWait != nil {
			select {
			case <-socketWait:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		if socketOK {
			return "CBVFS_READY\n", nil
		}
		return "", nil
	case strings.HasPrefix(script, "nohup "):
		return "CBVFS_STARTED\n", nil
	case strings.HasPrefix(script, "grep -F"):
		if mountOK {
			return "CBVFS_READY\n", nil
		}
		return "", nil
	case strings.Contains(script, "tail -3"):
		return mountLog, nil
	}
	return "", nil
}

func (f *fakeSSH) ReverseForward(ctx context.Context, host, remoteSocket, localAddr string) (Forward, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fwdCalls = append(f.fwdCalls, fwdCall{host: host, sock: remoteSocket, addr: localAddr})
	if f.fwdErr != nil {
		return nil, f.fwdErr
	}
	fw := newFakeForward()
	f.forwards = append(f.forwards, fw)
	return fw, nil
}

func (f *fakeSSH) EnsureVFSBinary(ctx context.Context, host string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ensureErr != nil {
		return "", f.ensureErr
	}
	return "~/.codebay/codebay-go", nil
}

func (f *fakeSSH) lastForward(t *testing.T) *fakeForward {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.forwards) == 0 {
		t.Fatal("no forward was opened")
	}
	return f.forwards[len(f.forwards)-1]
}

func (f *fakeSSH) callsMatching(sub string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

type eventLog struct {
	mu     sync.Mutex
	events []protocol.VFSStatus
}

func (e *eventLog) broadcast(kind string, payload any) {
	if kind != protocol.EventVFSStatusChanged {
		return
	}
	st, ok := payload.(protocol.VFSStatus)
	if !ok {
		return
	}
	e.mu.Lock()
	e.events = append(e.events, st)
	e.mu.Unlock()
}

func (e *eventLog) snapshot() []protocol.VFSStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]protocol.VFSStatus, len(e.events))
	copy(out, e.events)
	return out
}

func (e *eventLog) states() []protocol.VFSState {
	out := []protocol.VFSState{}
	for _, ev := range e.snapshot() {
		out = append(out, ev.State)
	}
	return out
}

func (e *eventLog) hasState(st protocol.VFSState) bool {
	for _, ev := range e.snapshot() {
		if ev.State == st {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func newTestService(t *testing.T, ssh SSH) (*Service, *eventLog) {
	t.Helper()
	events := &eventLog{}
	svc := New(Options{
		SSH:           ssh,
		Broadcast:     events.broadcast,
		Timeout:       2 * time.Second,
		ProbeInterval: 2 * time.Millisecond,
		SocketWait:    40 * time.Millisecond,
		MountWait:     40 * time.Millisecond,
	})
	t.Cleanup(svc.Close)
	return svc, events
}

func TestMountLifecycle(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{socketOK: true, mountOK: true}
	svc, events := newTestService(t, ssh)
	params := protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/my-app", Mirror: mirror}

	st, err := svc.Mount(context.Background(), params)
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if st.State != protocol.VFSStateMounted {
		t.Fatalf("state = %q, want mounted (err=%q reason=%q)", st.State, st.Error, st.Reason)
	}
	if st.Host != "dev-server" || st.Path != "/srv/my-app" || st.Mirror != mirror {
		t.Fatalf("unexpected status: %+v", st)
	}
	if got := events.states(); len(got) != 2 || got[0] != protocol.VFSStateMounting || got[1] != protocol.VFSStateMounted {
		t.Fatalf("events = %v, want [mounting mounted]", got)
	}

	ssh.mu.Lock()
	fwdCalls := append([]fwdCall{}, ssh.fwdCalls...)
	ssh.mu.Unlock()
	if len(fwdCalls) != 1 {
		t.Fatalf("forward calls = %d, want 1", len(fwdCalls))
	}
	wantSock := "/tmp/cbvfs-proj-1.sock"
	if fwdCalls[0].host != "dev-server" || fwdCalls[0].sock != wantSock {
		t.Fatalf("forward = %+v, want host dev-server sock %s", fwdCalls[0], wantSock)
	}
	if !strings.HasPrefix(fwdCalls[0].addr, "127.0.0.1:") {
		t.Fatalf("forward local addr = %q, want loopback TCP", fwdCalls[0].addr)
	}
	if ssh.callsMatching("--vfs-agent '/tmp/cbvfs-proj-1.sock' '/srv/my-app'") == 0 {
		t.Fatalf("agent was not started with the expected args: %v", ssh.calls)
	}

	list, err := svc.List(context.Background())
	if err != nil || len(list.Mounts) != 1 || list.Mounts[0].State != protocol.VFSStateMounted {
		t.Fatalf("List = %+v, err=%v", list, err)
	}
	got, err := svc.Status(context.Background(), protocol.VFSStatusParams{ProjectID: "proj-1"})
	if err != nil || got.State != protocol.VFSStateMounted {
		t.Fatalf("Status = %+v, err=%v", got, err)
	}

	// Mounting the same project again is idempotent and reuses the tunnel.
	st, err = svc.Mount(context.Background(), params)
	if err != nil || st.State != protocol.VFSStateMounted {
		t.Fatalf("second Mount = %+v, err=%v", st, err)
	}
	ssh.mu.Lock()
	nFwd := len(ssh.fwdCalls)
	ssh.mu.Unlock()
	if nFwd != 1 {
		t.Fatalf("second Mount opened another tunnel: %d forwards", nFwd)
	}
}

func TestMountMirrorMissing(t *testing.T) {
	ssh := &fakeSSH{socketOK: true, mountOK: true}
	svc, events := newTestService(t, ssh)
	st, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: "/nonexistent/mirror-dir"})
	if err != nil {
		t.Fatalf("Mount returned RPC error: %v", err)
	}
	if st.State != protocol.VFSStateError || st.Reason != ReasonMirrorMissing {
		t.Fatalf("status = %+v, want error/mirror_missing", st)
	}
	if ssh.callsMatching("ls -A") != 0 {
		t.Fatalf("remote was contacted despite a missing local mirror")
	}
	if !events.hasState(protocol.VFSStateError) {
		t.Fatalf("events = %v, want an error event", events.states())
	}
	// The failure state persists until unmount clears it.
	got, _ := svc.Status(context.Background(), protocol.VFSStatusParams{ProjectID: "proj-1"})
	if got.State != protocol.VFSStateError || got.Reason != ReasonMirrorMissing {
		t.Fatalf("Status after failure = %+v", got)
	}
}

func TestMountMirrorNotDir(t *testing.T) {
	file := t.TempDir() + "/plain-file"
	if err := writeFile(file, "x"); err != nil {
		t.Fatal(err)
	}
	ssh := &fakeSSH{socketOK: true, mountOK: true}
	svc, _ := newTestService(t, ssh)
	st, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: file})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if st.State != protocol.VFSStateError || st.Reason != ReasonMirrorNotDir {
		t.Fatalf("status = %+v, want error/mirror_not_dir", st)
	}
}

func TestMountRemoteNonEmpty(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{nonEmpty: true, socketOK: true, mountOK: true}
	svc, _ := newTestService(t, ssh)
	st, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: mirror})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if st.State != protocol.VFSStateError || st.Reason != ReasonRemoteNonEmpty {
		t.Fatalf("status = %+v, want error/remote_nonempty", st)
	}
	ssh.mu.Lock()
	nFwd := len(ssh.fwdCalls)
	ssh.mu.Unlock()
	if nFwd != 0 {
		t.Fatalf("tunnel opened for a non-empty mountpoint")
	}
}

func TestMountTunnelTimeoutStopsForward(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{socketOK: false, mountOK: true}
	svc, _ := newTestService(t, ssh)
	st, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: mirror})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if st.State != protocol.VFSStateError || st.Reason != ReasonTunnelTimeout {
		t.Fatalf("status = %+v, want error/tunnel_timeout", st)
	}
	if got := ssh.lastForward(t).stopCount(); got == 0 {
		t.Fatalf("forward was not stopped on tunnel timeout")
	}
}

func TestMountAgentFailureStopsForward(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{socketOK: true, mountOK: false, mountLog: "fuse: mount failed"}
	svc, _ := newTestService(t, ssh)
	st, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: mirror})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if st.State != protocol.VFSStateError || st.Reason != ReasonMountFailed {
		t.Fatalf("status = %+v, want error/mount_failed", st)
	}
	if !strings.Contains(st.Error, "fuse: mount failed") {
		t.Fatalf("error = %q, want remote log tail", st.Error)
	}
	if got := ssh.lastForward(t).stopCount(); got == 0 {
		t.Fatalf("forward was not stopped on mount failure")
	}
}

func TestMountTunnelOpenFailure(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{socketOK: true, mountOK: true, fwdErr: errors.New("forward refused")}
	svc, _ := newTestService(t, ssh)
	st, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: mirror})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if st.State != protocol.VFSStateError || st.Reason != ReasonTunnelFailed || !strings.Contains(st.Error, "forward refused") {
		t.Fatalf("status = %+v, want error/tunnel_failed", st)
	}
}

func TestTunnelDropMarksDisconnected(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{socketOK: true, mountOK: true}
	svc, events := newTestService(t, ssh)
	if _, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: mirror}); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	ssh.lastForward(t).drop()
	waitFor(t, "disconnected state", func() bool {
		st, _ := svc.Status(context.Background(), protocol.VFSStatusParams{ProjectID: "proj-1"})
		return st.State == protocol.VFSStateDisconnected && st.Reason == ReasonConnectionDropped
	})
	if !events.hasState(protocol.VFSStateDisconnected) {
		t.Fatalf("events = %v, want disconnected event", events.states())
	}
	// Dropping the tunnel must not send a remote cleanup script (host may be gone).
	list, _ := svc.List(context.Background())
	if len(list.Mounts) != 1 || list.Mounts[0].State != protocol.VFSStateDisconnected {
		t.Fatalf("List = %+v, want disconnected status", list)
	}
}

func TestUnmountCleansUpAndEmitsUnmounted(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{socketOK: true, mountOK: true}
	svc, events := newTestService(t, ssh)
	if _, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: mirror}); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	fwd := ssh.lastForward(t)
	before := ssh.callsMatching("fusermount3")
	if err := svc.Unmount(context.Background(), protocol.VFSUnmountParams{ProjectID: "proj-1"}); err != nil {
		t.Fatalf("Unmount: %v", err)
	}
	if fwd.stopCount() == 0 {
		t.Fatalf("forward was not stopped on unmount")
	}
	if after := ssh.callsMatching("fusermount3"); after <= before {
		t.Fatalf("remote cleanup did not run (before=%d after=%d)", before, after)
	}
	if !events.hasState(protocol.VFSStateUnmounted) {
		t.Fatalf("events = %v, want unmounted", events.states())
	}
	list, _ := svc.List(context.Background())
	if len(list.Mounts) != 0 {
		t.Fatalf("List after unmount = %+v, want empty", list)
	}
	got, _ := svc.Status(context.Background(), protocol.VFSStatusParams{ProjectID: "proj-1"})
	if got.State != protocol.VFSStateUnmounted {
		t.Fatalf("Status after unmount = %+v", got)
	}
	// Unmounting twice is harmless.
	if err := svc.Unmount(context.Background(), protocol.VFSUnmountParams{ProjectID: "proj-1"}); err != nil {
		t.Fatalf("second Unmount: %v", err)
	}
}

func TestUnmountCancelsMountingAttempt(t *testing.T) {
	mirror := t.TempDir()
	block := make(chan struct{})
	defer close(block)
	ssh := &fakeSSH{socketWait: block, socketOK: true, mountOK: true}
	svc, events := newTestService(t, ssh)

	done := make(chan protocol.VFSStatus, 1)
	go func() {
		st, _ := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: mirror})
		done <- st
	}()
	waitFor(t, "mounting state", func() bool {
		st, _ := svc.Status(context.Background(), protocol.VFSStatusParams{ProjectID: "proj-1"})
		return st.State == protocol.VFSStateMounting
	})
	if err := svc.Unmount(context.Background(), protocol.VFSUnmountParams{ProjectID: "proj-1"}); err != nil {
		t.Fatalf("Unmount: %v", err)
	}
	select {
	case st := <-done:
		if st.State != protocol.VFSStateError || st.Reason != ReasonCanceled {
			t.Fatalf("canceled mount status = %+v, want error/canceled", st)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Mount did not return after Unmount canceled it")
	}
	waitFor(t, "unmounted state", func() bool {
		list, _ := svc.List(context.Background())
		return len(list.Mounts) == 0
	})
	if !events.hasState(protocol.VFSStateUnmounted) {
		t.Fatalf("events = %v, want unmounted", events.states())
	}
	if ssh.callsMatching("nohup ") != 0 {
		t.Fatalf("agent was started for a canceled mount")
	}
}

func TestRemountReplacesTunnel(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{socketOK: true, mountOK: true}
	svc, _ := newTestService(t, ssh)
	if _, err := svc.Mount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/old", Mirror: mirror}); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	first := ssh.lastForward(t)
	st, err := svc.Remount(context.Background(), protocol.VFSMountParams{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/new", Mirror: mirror})
	if err != nil {
		t.Fatalf("Remount: %v", err)
	}
	if st.State != protocol.VFSStateMounted || st.Path != "/srv/new" {
		t.Fatalf("remount status = %+v", st)
	}
	if first.stopCount() == 0 {
		t.Fatalf("old tunnel was not stopped by remount")
	}
	if got := ssh.lastForward(t); got == first {
		t.Fatalf("remount reused the old tunnel")
	}
}

func TestMountValidation(t *testing.T) {
	mirror := t.TempDir()
	ssh := &fakeSSH{socketOK: true, mountOK: true}
	svc, _ := newTestService(t, ssh)
	cases := []protocol.VFSMountParams{
		{ProjectID: "", Host: "dev-server", Path: "/srv/app", Mirror: mirror},
		{ProjectID: "../evil", Host: "dev-server", Path: "/srv/app", Mirror: mirror},
		{ProjectID: "a/b", Host: "dev-server", Path: "/srv/app", Mirror: mirror},
		{ProjectID: "proj-1", Host: "", Path: "/srv/app", Mirror: mirror},
		{ProjectID: "proj-1", Host: "-oProxyCommand=x", Path: "/srv/app", Mirror: mirror},
		{ProjectID: "proj-1", Host: "dev server", Path: "/srv/app", Mirror: mirror},
		{ProjectID: "proj-1", Host: "dev-server", Path: "relative", Mirror: mirror},
		{ProjectID: "proj-1", Host: "dev-server", Path: "/srv/app", Mirror: "relative"},
	}
	for _, c := range cases {
		if _, err := svc.Mount(context.Background(), c); err == nil {
			t.Errorf("Mount(%+v) succeeded, want invalid_params", c)
		} else {
			var pe *protocol.Error
			if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
				t.Errorf("Mount(%+v) err = %v, want invalid_params", c, err)
			}
		}
	}
	if err := svc.Unmount(context.Background(), protocol.VFSUnmountParams{ProjectID: "../x"}); err == nil {
		t.Errorf("Unmount with unsafe project id succeeded")
	}
	if _, err := svc.Status(context.Background(), protocol.VFSStatusParams{ProjectID: ".."}); err == nil {
		t.Errorf("Status with unsafe project id succeeded")
	}
	if len(ssh.calls) != 0 {
		t.Fatalf("invalid requests reached SSH: %v", ssh.calls)
	}
}

func TestConcurrentProjectsMountIndependently(t *testing.T) {
	mirrorA := t.TempDir()
	mirrorB := t.TempDir()
	ssh := &fakeSSH{socketOK: true, mountOK: true}
	svc, _ := newTestService(t, ssh)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, p := range []protocol.VFSMountParams{
		{ProjectID: "proj-a", Host: "dev-server", Path: "/srv/a", Mirror: mirrorA},
		{ProjectID: "proj-b", Host: "dev-server", Path: "/srv/b", Mirror: mirrorB},
	} {
		wg.Add(1)
		go func(p protocol.VFSMountParams) {
			defer wg.Done()
			st, err := svc.Mount(context.Background(), p)
			if err != nil {
				errs <- err
				return
			}
			if st.State != protocol.VFSStateMounted {
				errs <- errors.New("not mounted: " + string(st.State))
			}
		}(p)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent mount: %v", err)
	}
	list, _ := svc.List(context.Background())
	if len(list.Mounts) != 2 {
		t.Fatalf("List = %+v, want 2 mounts", list)
	}
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
