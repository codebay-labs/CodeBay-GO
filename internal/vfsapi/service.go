// Package vfsapi owns the shared-directory mount lifecycle for remote projects.
// It runs inside the daemon so one mount is shared by every window and stale
// mounts survive UI reloads instead of depending on a single window's process.
package vfsapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/cbvfsserver"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Forward is one live reverse SSH tunnel exposing a local TCP listener on the
// remote host through a unix socket.
type Forward interface {
	// Done closes when the underlying tunnel process exits.
	Done() <-chan struct{}
	// Stop tears the tunnel down; it is safe to call more than once.
	Stop()
}

// SSH is the narrow view of the host router that the VFS service needs.
type SSH interface {
	// Run executes a remote script on host and returns its stdout.
	Run(ctx context.Context, host, script string) (string, error)
	// ReverseForward opens ssh -R remoteSocket:localAddr on host.
	ReverseForward(ctx context.Context, host, remoteSocket, localAddr string) (Forward, error)
	// EnsureVFSBinary makes sure the remote binary carrying --vfs-agent is up
	// to date and returns a shell-usable executable path (for example
	// "~/.codebay/codebay-go").
	EnsureVFSBinary(ctx context.Context, host string) (bin string, err error)
}

// Options configures the VFS service. Only SSH is required.
type Options struct {
	SSH       SSH
	Broadcast func(kind string, payload any)
	// Timeout bounds one mount attempt. Defaults to three minutes.
	Timeout time.Duration
	// ProbeInterval is the poll cadence while waiting for the remote socket
	// and mount markers. Defaults to 250ms.
	ProbeInterval time.Duration
	// SocketWait bounds how long the remote unix socket may take to appear.
	SocketWait time.Duration
	// MountWait bounds how long the remote FUSE mount may take to appear.
	MountWait time.Duration
	// Logf receives best-effort diagnostics. Optional.
	Logf func(format string, args ...any)
}

// Stable machine-readable reasons attached to error statuses.
// Reason aliases the shared protocol constants so daemon and desktop agree on
// the machine-readable failure codes.
const (
	ReasonMirrorMissing       = protocol.VFSReasonMirrorMissing
	ReasonMirrorNotDir        = protocol.VFSReasonMirrorNotDir
	ReasonRemoteNonEmpty      = protocol.VFSReasonRemoteNonEmpty
	ReasonAgentInstallFailed  = protocol.VFSReasonAgentInstallFailed
	ReasonAgentStartFailed    = protocol.VFSReasonAgentStartFailed
	ReasonTunnelFailed        = protocol.VFSReasonTunnelFailed
	ReasonTunnelTimeout       = protocol.VFSReasonTunnelTimeout
	ReasonMountFailed         = protocol.VFSReasonMountFailed
	ReasonSSHFailed           = protocol.VFSReasonSSHFailed
	ReasonServerFailed        = protocol.VFSReasonServerFailed
	ReasonConnectionDropped   = protocol.VFSReasonConnectionDropped
	ReasonCanceled            = protocol.VFSReasonCanceled
	ReasonRemoteCleanupFailed = protocol.VFSReasonRemoteCleanup
)

// liveMount is one successful mount: local SFTP server, reverse tunnel, and
// the remote paths it serves.
type liveMount struct {
	projectID string
	host      string
	path      string
	mirror    string
	sock      string
	srv       *cbvfsserver.Server
	fwd       Forward
	stopOnce  sync.Once
}

func (m *liveMount) stop() {
	m.stopOnce.Do(func() {
		if m.fwd != nil {
			m.fwd.Stop()
		}
		if m.srv != nil {
			_ = m.srv.Close()
		}
	})
}

func (m *liveMount) alive() bool {
	if m == nil || m.fwd == nil {
		return false
	}
	select {
	case <-m.fwd.Done():
		return false
	default:
		return true
	}
}

// Service tracks every mount by project ID.
type Service struct {
	opts Options
	// baseCtx bounds reverse tunnels so they outlive the RPC request that
	// created them; Close cancels it.
	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu      sync.Mutex
	mounts  map[string]*liveMount
	states  map[string]protocol.VFSStatus
	cancels map[string]context.CancelFunc
	locks   map[string]*sync.Mutex
}

// New builds a VFS service. It never spawns anything until Mount is called.
func New(opts Options) *Service {
	if opts.Timeout <= 0 {
		opts.Timeout = 3 * time.Minute
	}
	if opts.ProbeInterval <= 0 {
		opts.ProbeInterval = 250 * time.Millisecond
	}
	if opts.SocketWait <= 0 {
		opts.SocketWait = 10 * time.Second
	}
	if opts.MountWait <= 0 {
		opts.MountWait = 5 * time.Second
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Service{
		opts:       opts,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		mounts:     map[string]*liveMount{},
		states:     map[string]protocol.VFSStatus{},
		cancels:    map[string]context.CancelFunc{},
		locks:      map[string]*sync.Mutex{},
	}
}

func (s *Service) lockFor(id string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	mu := s.locks[id]
	if mu == nil {
		mu = &sync.Mutex{}
		s.locks[id] = mu
	}
	return mu
}

func (s *Service) setState(st protocol.VFSStatus) {
	if st.ProjectID == "" {
		return
	}
	s.mu.Lock()
	if st.State == protocol.VFSStateUnmounted {
		delete(s.states, st.ProjectID)
	} else {
		s.states[st.ProjectID] = st
	}
	s.mu.Unlock()
	if s.opts.Broadcast != nil {
		s.opts.Broadcast(protocol.EventVFSStatusChanged, st)
	}
}

func (s *Service) currentState(id string) (protocol.VFSStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[id]
	return st, ok
}

func validProjectID(id string) bool {
	if id == "" || len(id) > 80 || strings.Contains(id, "..") {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func validateMountRequest(p protocol.VFSMountParams) (protocol.VFSMountParams, error) {
	if !validProjectID(p.ProjectID) {
		return p, protocol.Errorf(protocol.CodeInvalidParams, "invalid project id")
	}
	host := strings.TrimSpace(p.Host)
	if host == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(host, " \t\r\n\x00") {
		return p, protocol.Errorf(protocol.CodeInvalidParams, "invalid host")
	}
	path := filepath.Clean(p.Path)
	if !filepath.IsAbs(path) || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\x00\r\n") {
		return p, protocol.Errorf(protocol.CodeInvalidParams, "remote path must be absolute")
	}
	mirror := filepath.Clean(p.Mirror)
	if !filepath.IsAbs(mirror) || strings.ContainsAny(mirror, "\x00\r\n") {
		return p, protocol.Errorf(protocol.CodeInvalidParams, "shared folder must be an absolute path")
	}
	return protocol.VFSMountParams{ProjectID: p.ProjectID, Host: host, Path: path, Mirror: mirror}, nil
}

// shellQuote returns a POSIX single-quoted literal safe for remote scripts.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (s *Service) probe(ctx context.Context, host, script string, wait time.Duration, want string) bool {
	deadline := time.Now().Add(wait)
	for {
		if out, err := s.opts.SSH.Run(ctx, host, script); err == nil && strings.Contains(out, want) {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(s.opts.ProbeInterval):
		}
	}
}

// Mount brings up the shared-directory mount for a project and waits for it to
// reach a terminal state (mounted, error, or canceled). Expected remote
// failures are returned as an error VFSStatus instead of a Go error so clients
// keep the per-project failure state; only malformed requests return errors.
func (s *Service) Mount(ctx context.Context, raw protocol.VFSMountParams) (protocol.VFSStatus, error) {
	p, err := validateMountRequest(raw)
	if err != nil {
		return protocol.VFSStatus{}, err
	}
	if s.opts.SSH == nil {
		return protocol.VFSStatus{}, protocol.Errorf(protocol.CodeInternal, "vfs ssh backend unavailable")
	}
	mu := s.lockFor(p.ProjectID)
	mu.Lock()
	defer mu.Unlock()

	if existing := s.liveMount(p.ProjectID); existing != nil && existing.host == p.Host && existing.path == p.Path && existing.mirror == p.Mirror && existing.alive() {
		st := protocol.VFSStatus{ProjectID: p.ProjectID, Host: p.Host, Path: p.Path, Mirror: p.Mirror, State: protocol.VFSStateMounted}
		s.setState(st)
		return st, nil
	}
	s.unmountLocked(p.ProjectID)

	attemptCtx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	s.mu.Lock()
	s.cancels[p.ProjectID] = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.cancels, p.ProjectID)
		s.mu.Unlock()
	}()

	base := protocol.VFSStatus{ProjectID: p.ProjectID, Host: p.Host, Path: p.Path, Mirror: p.Mirror}
	fail := func(reason, msg string) (protocol.VFSStatus, error) {
		if errors.Is(attemptCtx.Err(), context.Canceled) {
			reason = ReasonCanceled
			msg = "mount canceled"
		}
		st := base
		st.State = protocol.VFSStateError
		st.Reason = reason
		st.Error = msg
		s.setState(st)
		return st, nil
	}

	info, err := os.Stat(p.Mirror)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fail(ReasonMirrorMissing, "shared folder does not exist")
		}
		return fail(ReasonMirrorMissing, err.Error())
	}
	if !info.IsDir() {
		return fail(ReasonMirrorNotDir, "shared path is not a folder")
	}

	base.State = protocol.VFSStateMounting
	s.setState(base)

	srv, err := cbvfsserver.New(p.Mirror)
	if err != nil {
		return fail(ReasonServerFailed, err.Error())
	}
	cleanup := func() { _ = srv.Close() }
	failThen := func(reason, msg string) (protocol.VFSStatus, error) {
		cleanup()
		return fail(reason, msg)
	}

	sock := "/tmp/cbvfs-" + p.ProjectID + ".sock"
	qPath := shellQuote(p.Path)
	qSock := shellQuote(sock)
	// A previous daemon run may have left a mount and socket behind; clear both
	// so ssh -R can bind and the agent mounts fresh.
	_, _ = s.opts.SSH.Run(attemptCtx, p.Host, "fusermount3 -u "+qPath+" 2>/dev/null; fusermount -u "+qPath+" 2>/dev/null; rm -f "+qSock)

	bin, err := s.opts.SSH.EnsureVFSBinary(attemptCtx, p.Host)
	if err != nil {
		return failThen(ReasonAgentInstallFailed, err.Error())
	}

	// Refuse to mount over an existing server directory: FUSE would shadow its
	// files, making them look deleted until the share is unmounted.
	out, err := s.opts.SSH.Run(attemptCtx, p.Host, "if [ -d "+qPath+" ] && [ -n \"$(ls -A "+qPath+" 2>/dev/null)\" ]; then echo CBVFS_NONEMPTY; else echo CBVFS_EMPTY; fi")
	if err != nil {
		return failThen(ReasonSSHFailed, err.Error())
	}
	if strings.Contains(out, "CBVFS_NONEMPTY") {
		return failThen(ReasonRemoteNonEmpty, "server mount point is not empty")
	}

	localAddr, err := localTCPAddr(srv.Addr())
	if err != nil {
		return failThen(ReasonServerFailed, err.Error())
	}
	// The tunnel must outlive this RPC request, so it is tied to the service
	// context and torn down explicitly by unmount or Close.
	fwd, err := s.opts.SSH.ReverseForward(s.baseCtx, p.Host, sock, localAddr)
	if err != nil {
		return failThen(ReasonTunnelFailed, err.Error())
	}
	stopFwd := func() {
		if fwd != nil {
			fwd.Stop()
		}
	}
	if !s.probe(attemptCtx, p.Host, "test -S "+qSock+" && echo CBVFS_READY", s.opts.SocketWait, "CBVFS_READY") {
		stopFwd()
		return failThen(ReasonTunnelTimeout, "ssh reverse socket never appeared")
	}
	if _, err := s.opts.SSH.Run(attemptCtx, p.Host, "nohup "+bin+" --vfs-agent "+qSock+" "+qPath+" >/tmp/cbvfs-"+p.ProjectID+".log 2>&1 & echo CBVFS_STARTED"); err != nil {
		stopFwd()
		return failThen(ReasonAgentStartFailed, err.Error())
	}
	if !s.probe(attemptCtx, p.Host, "grep -F "+shellQuote(" "+p.Path+" ")+" /proc/mounts >/dev/null && echo CBVFS_READY", s.opts.MountWait, "CBVFS_READY") {
		logTail, _ := s.opts.SSH.Run(attemptCtx, p.Host, "tail -3 /tmp/cbvfs-"+p.ProjectID+".log")
		stopFwd()
		return failThen(ReasonMountFailed, strings.TrimSpace(logTail))
	}

	live := &liveMount{projectID: p.ProjectID, host: p.Host, path: p.Path, mirror: p.Mirror, sock: sock, srv: srv, fwd: fwd}
	s.mu.Lock()
	s.mounts[p.ProjectID] = live
	s.mu.Unlock()
	st := base
	st.State = protocol.VFSStateMounted
	s.setState(st)
	go s.watch(live)
	return st, nil
}

// watch turns a dropped reverse tunnel into a visible retryable state instead
// of leaving an EIO mount on the remote host.
func (s *Service) watch(m *liveMount) {
	<-m.fwd.Done()
	s.mu.Lock()
	current := s.mounts[m.projectID] == m
	if current {
		delete(s.mounts, m.projectID)
	}
	s.mu.Unlock()
	if !current {
		return
	}
	m.stop()
	st := protocol.VFSStatus{
		ProjectID: m.projectID,
		Host:      m.host,
		Path:      m.path,
		Mirror:    m.mirror,
		State:     protocol.VFSStateDisconnected,
		Reason:    ReasonConnectionDropped,
		Error:     "shared directory connection dropped",
	}
	s.setState(st)
}

func (s *Service) liveMount(id string) *liveMount {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mounts[id]
}

// Unmount tears a project's mount down (canceling a pending mount first). It is
// idempotent and best-effort: a dead remote host never blocks teardown.
func (s *Service) Unmount(ctx context.Context, raw protocol.VFSUnmountParams) error {
	if !validProjectID(raw.ProjectID) {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid project id")
	}
	s.cancelPending(raw.ProjectID)
	mu := s.lockFor(raw.ProjectID)
	mu.Lock()
	defer mu.Unlock()
	_, had := s.currentState(raw.ProjectID)
	hadLive := s.liveMount(raw.ProjectID) != nil
	s.unmountLocked(raw.ProjectID)
	if had || hadLive {
		s.setState(protocol.VFSStatus{ProjectID: raw.ProjectID, State: protocol.VFSStateUnmounted})
	}
	return nil
}

// Remount tears down any existing or pending mount and mounts again. It blocks
// until the new attempt reaches a terminal state.
func (s *Service) Remount(ctx context.Context, raw protocol.VFSMountParams) (protocol.VFSStatus, error) {
	p, err := validateMountRequest(raw)
	if err != nil {
		return protocol.VFSStatus{}, err
	}
	s.cancelPending(p.ProjectID)
	mu := s.lockFor(p.ProjectID)
	mu.Lock()
	s.unmountLocked(p.ProjectID)
	mu.Unlock()
	return s.Mount(ctx, p)
}

func (s *Service) cancelPending(id string) {
	s.mu.Lock()
	cancel := s.cancels[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// unmountLocked requires the per-project lock.
func (s *Service) unmountLocked(id string) {
	s.mu.Lock()
	m := s.mounts[id]
	delete(s.mounts, id)
	s.mu.Unlock()
	if m == nil {
		return
	}
	m.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if s.opts.SSH != nil {
		qPath := shellQuote(m.path)
		qSock := shellQuote(m.sock)
		_, _ = s.opts.SSH.Run(ctx, m.host, "fusermount3 -u "+qPath+" 2>/dev/null; fusermount -u "+qPath+" 2>/dev/null; rm -f "+qSock)
	}
}

// List returns every known mount state, including past failures, sorted by
// project ID for stable UI updates.
func (s *Service) List(ctx context.Context) (protocol.VFSListResult, error) {
	s.mu.Lock()
	out := make([]protocol.VFSStatus, 0, len(s.states))
	for _, st := range s.states {
		out = append(out, st)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ProjectID < out[j].ProjectID })
	return protocol.VFSListResult{Mounts: out}, nil
}

// Status returns one project's state; unknown projects report unmounted.
func (s *Service) Status(ctx context.Context, raw protocol.VFSStatusParams) (protocol.VFSStatus, error) {
	if !validProjectID(raw.ProjectID) {
		return protocol.VFSStatus{}, protocol.Errorf(protocol.CodeInvalidParams, "invalid project id")
	}
	if st, ok := s.currentState(raw.ProjectID); ok {
		return st, nil
	}
	return protocol.VFSStatus{ProjectID: raw.ProjectID, State: protocol.VFSStateUnmounted}, nil
}

// Close cancels pending mounts and tears down every live mount. It is called
// during daemon shutdown.
func (s *Service) Close() {
	s.baseCancel()
	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.cancels))
	for _, c := range s.cancels {
		cancels = append(cancels, c)
	}
	ids := make([]string, 0, len(s.mounts))
	for id := range s.mounts {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, c := range cancels {
		c()
	}
	for _, id := range ids {
		mu := s.lockFor(id)
		mu.Lock()
		s.unmountLocked(id)
		mu.Unlock()
	}
}

func localTCPAddr(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("unexpected sftp listen address: %w", err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	if n, err := strconv.Atoi(port); err != nil || n <= 0 {
		return "", fmt.Errorf("unexpected sftp listen port: %s", port)
	}
	return net.JoinHostPort(host, port), nil
}
