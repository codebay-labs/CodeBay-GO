package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/cbvfsserver"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

type vfsStatus string

const (
	vfsStatusMounting     vfsStatus = "mounting"
	vfsStatusMounted      vfsStatus = "mounted"
	vfsStatusDisconnected vfsStatus = "disconnected"
	vfsStatusError        vfsStatus = "error"
)

// vfsProjectState is the shared-directory state of one project. Kept apart
// from the live mount so the UI can show failures after the mount is gone.
type vfsProjectState struct {
	Status vfsStatus
	Err    string
	Host   string
	Path   string
	Mirror string
}

// vfsMount is one live shared-directory mount: the Mac sftp server, the ssh -R
// tunnel exposing it as a unix socket on the server, and the remote paths. The
// remote FUSE agent is not owned here: it exits by itself once unmounted.
type vfsMount struct {
	srv    *cbvfsserver.Server
	fwd    *exec.Cmd
	host   string
	mnt    string
	sock   string
	mirror string
	done   chan struct{}
}

// ponytail: zero-copy, zero first transfer; metadata is cached for 1s in
// cbvfsagent, but bulk reads still cost one ssh RTT per request. Upgrade path:
// run rg/git on the server side if traversal ever becomes the bottleneck.

// bundledVFSAgent locates the static linux agent in the bundle, then the repo.
func bundledVFSAgent(arch string) string {
	name := "cbvfsagent-linux-" + arch
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "..", "Resources", name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, rel := range []string{"resources/" + name, "../../resources/" + name} {
		if _, err := os.Stat(rel); err == nil {
			return rel
		}
	}
	return ""
}

// installVFSAgent ships the agent once per binary version (sha-checked), the
// same trick installRemoteDaemon uses for the server daemon. No root, no package
// manager: /dev/fuse is 0666 and fusermount3 setuid on mainstream distros.
func (a *App) installVFSAgent(ctx context.Context, host string) (string, error) {
	out, err := sshOutput(ctx, host, "uname -m")
	if err != nil {
		return "", err
	}
	arch := "amd64"
	if strings.Contains(out, "aarch64") || strings.Contains(out, "arm64") {
		arch = "arm64"
	}
	local := bundledVFSAgent(arch)
	if local == "" {
		return "", fmt.Errorf("%s", t("安装包里缺少 cbvfsagent，请先 make build", "the bundle carries no cbvfsagent; run make build first"))
	}
	data, err := os.ReadFile(local)
	if err != nil {
		return "", err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	const bin = "~/.codebay/cbvfsagent"
	if remote, err := remoteFileSHA(ctx, host, bin); err == nil && remote == sum {
		return bin, nil
	}
	const tmp = "/tmp/cbvfsagent-install"
	if err := scpRemoteFile(ctx, host, local, tmp); err != nil {
		return "", err
	}
	out, err = sshOutputUntil(ctx, host, `mkdir -p "$HOME/.codebay" && mv -f /tmp/cbvfsagent-install "$HOME/.codebay/cbvfsagent" && chmod +x "$HOME/.codebay/cbvfsagent" && echo INSTALLED`, "INSTALLED")
	if err != nil || !strings.Contains(out, "INSTALLED") {
		return "", fmt.Errorf("%s%v (out=%q)", t("服务器安装 cbvfsagent 失败：", "the server failed to install cbvfsagent: "), err, out)
	}
	return bin, nil
}

func (a *App) projectVFSLock(id string) *sync.Mutex {
	a.vfsMu.Lock()
	defer a.vfsMu.Unlock()
	if a.vfsLocks == nil {
		a.vfsLocks = map[string]*sync.Mutex{}
	}
	mu := a.vfsLocks[id]
	if mu == nil {
		mu = &sync.Mutex{}
		a.vfsLocks[id] = mu
	}
	return mu
}

// setProjectVFSState records the visible state and repaints. Invalidating does
// not need post(), so callers already holding stateMu cannot deadlock.
func (a *App) setProjectVFSState(id string, next *vfsProjectState) {
	a.vfsMu.Lock()
	var old vfsProjectState
	hadOld := false
	if a.vfsStates != nil {
		old, hadOld = a.vfsStates[id]
	}
	changed := false
	if next == nil {
		if hadOld {
			delete(a.vfsStates, id)
			changed = true
		}
	} else if !hadOld || old != *next {
		if a.vfsStates == nil {
			a.vfsStates = map[string]vfsProjectState{}
		}
		a.vfsStates[id] = *next
		changed = true
	}
	a.vfsMu.Unlock()
	if changed {
		a.invalidateMainWindow()
	}
}

// projectVFSStatus returns the current shared-directory state of project id.
func (a *App) projectVFSStatus(id string) (vfsStatus, string) {
	a.vfsMu.Lock()
	defer a.vfsMu.Unlock()
	st, ok := a.vfsStates[id]
	if !ok {
		return "", ""
	}
	return st.Status, st.Err
}

// vfsProjectIDs lists every project with a live or in-flight mount so callers
// never iterate a map that unmount may mutate.
func (a *App) vfsProjectIDs() []string {
	a.vfsMu.Lock()
	defer a.vfsMu.Unlock()
	seen := map[string]bool{}
	var ids []string
	for id := range a.vfs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for id := range a.vfsStates {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// prepareSharedMirror validates the Mac folder chosen for sharing. An empty
// value means the default ~/CodeBayMirrors/<name>, which is created on demand;
// a custom path must already exist so a typo never mounts an empty directory.
func (a *App) prepareSharedMirror(raw, name, excludeID string) (string, error) {
	defaultPath := filepath.Clean(a.uniqueDefaultMirror(name, excludeID))
	m := strings.TrimSpace(raw)
	if m == "" {
		m = defaultPath
	}
	if m == "~" || strings.HasPrefix(m, "~/") {
		m = filepath.Join(homeDir(), strings.TrimPrefix(m, "~"))
	}
	if !filepath.IsAbs(m) {
		return "", fmt.Errorf("%s", t("共享目录需要 Mac 上的绝对路径", "A shared directory needs an absolute Mac folder"))
	}
	m = filepath.Clean(m)
	if owner := a.projectUsingMirror(m, excludeID); owner != "" {
		return "", fmt.Errorf("%s%s", t("该共享目录已被项目占用：", "That shared folder is already used by project: "), owner)
	}
	info, err := os.Stat(m)
	if errors.Is(err, os.ErrNotExist) {
		if m != defaultPath {
			return "", fmt.Errorf("%s%s", t("共享目录不存在：", "Shared folder does not exist: "), m)
		}
		if err := os.MkdirAll(m, 0o755); err != nil {
			return "", fmt.Errorf("%s%v", t("无法创建共享目录：", "Cannot create the shared folder: "), err)
		}
		return m, nil
	}
	if err != nil {
		return "", fmt.Errorf("%s%v", t("无法读取共享目录：", "Cannot read the shared folder: "), err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s%s", t("共享目录不是文件夹：", "Shared path is not a folder: "), m)
	}
	return m, nil
}

// uniqueDefaultMirror returns ~/CodeBayMirrors/<name>, adding -2, -3… when
// another project already owns that Mac folder (for example two remote
// projects with the same name on different hosts).
func (a *App) uniqueDefaultMirror(name, excludeID string) string {
	used := map[string]bool{}
	for _, p := range a.projectList {
		if p.ID == excludeID || p.LocalMirror == "" {
			continue
		}
		used[filepath.Clean(p.LocalMirror)] = true
	}
	root := a.mirrorRoot()
	candidate := defaultLocalMirror(root, name)
	for i := 2; used[filepath.Clean(candidate)]; i++ {
		candidate = defaultLocalMirror(root, fmt.Sprintf("%s-%d", name, i))
	}
	return candidate
}

// projectUsingMirror names the project already pointing at mirror, excluding
// excludeID (the project being edited). Empty means the folder is free.
func (a *App) projectUsingMirror(mirror, excludeID string) string {
	target := filepath.Clean(mirror)
	for _, p := range a.projectList {
		if p.ID == excludeID || p.LocalMirror == "" {
			continue
		}
		if filepath.Clean(p.LocalMirror) == target {
			return p.Name
		}
	}
	return ""
}

// mountProjectVFS brings up the shared-directory mount for a remote project.
// Call off the main thread; UI errors go through a.post. It is idempotent for
// the same host/path/mirror so re-selecting a project never drops a live mount.
func (a *App) mountProjectVFS(p projects.Project) {
	if p.Remote == "" || !p.Shared || p.LocalMirror == "" {
		a.unmountProjectVFS(p.ID)
		return
	}
	mu := a.projectVFSLock(p.ID)
	mu.Lock()
	defer mu.Unlock()

	state := vfsProjectState{Host: p.Remote, Path: p.Path, Mirror: p.LocalMirror}
	a.vfsMu.Lock()
	existing := a.vfs[p.ID]
	a.vfsMu.Unlock()
	if existing != nil && existing.host == p.Remote && existing.mnt == p.Path && existing.mirror == p.LocalMirror {
		alive := false
		if existing.done != nil {
			select {
			case <-existing.done:
			default:
				alive = true
			}
		}
		if alive {
			state.Status = vfsStatusMounted
			a.setProjectVFSState(p.ID, &state)
			return
		}
	}
	a.unmountProjectVFSLocked(p.ID)

	fail := func(err error) {
		msg := err.Error()
		st := state
		st.Status = vfsStatusError
		st.Err = msg
		a.setProjectVFSState(p.ID, &st)
		a.post(func() { a.err = msg })
	}

	// The local server first: a missing Mac folder fails here, before any ssh
	// handshake is spent on a mount that cannot exist.
	info, err := os.Stat(p.LocalMirror)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fail(fmt.Errorf("%s%s", t("共享目录不存在：", "Shared folder does not exist: "), p.LocalMirror))
		} else {
			fail(fmt.Errorf("%s%v", t("无法读取共享目录：", "Cannot read the shared folder: "), err))
		}
		return
	}
	if !info.IsDir() {
		fail(fmt.Errorf("%s%s", t("共享目录不是文件夹：", "Shared path is not a folder: "), p.LocalMirror))
		return
	}
	srv, err := cbvfsserver.New(p.LocalMirror)
	if err != nil {
		fail(err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	a.vfsMu.Lock()
	if a.vfsCancels == nil {
		a.vfsCancels = map[string]context.CancelFunc{}
	}
	a.vfsCancels[p.ID] = cancel
	a.vfsMu.Unlock()
	defer func() {
		a.vfsMu.Lock()
		delete(a.vfsCancels, p.ID)
		a.vfsMu.Unlock()
	}()
	state.Status = vfsStatusMounting
	a.setProjectVFSState(p.ID, &state)

	// Password-auth hosts authenticate through the askpass helper, exactly like
	// the -L websocket tunnel; the master only carries execs.
	if err := ensureSSHMaster(ctx, p.Remote, a.remoteConnectTimeout()); err != nil {
		_ = srv.Close()
		fail(err)
		return
	}
	rollback := func(err error) { _ = srv.Close(); fail(err) }
	bin, err := a.installVFSAgent(ctx, p.Remote)
	if err != nil {
		rollback(err)
		return
	}
	sock := "/tmp/cbvfs-" + p.ID + ".sock"
	q := shellQuote(p.Path)
	// A previous app run may have left a mount and socket behind; clear both so
	// ssh -R can bind and the agent mounts fresh.
	_, _ = sshOutput(ctx, p.Remote, "fusermount3 -u "+q+" 2>/dev/null; fusermount -u "+q+" 2>/dev/null; rm -f "+shellQuote(sock))
	// Refuse to mount over an existing server directory: FUSE would shadow its
	// files, making them look deleted until the share is unmounted.
	out, err := sshOutput(ctx, p.Remote, "if [ -d "+q+" ] && [ -n \"$(ls -A "+q+" 2>/dev/null)\" ]; then echo CBVFS_NONEMPTY; else echo CBVFS_EMPTY; fi")
	if err != nil {
		rollback(err)
		return
	}
	if strings.Contains(out, "CBVFS_NONEMPTY") {
		rollback(fmt.Errorf("%s", fmt.Sprintf(t("服务器挂载点不是空目录，已取消共享挂载：%s（请先清空该目录或换一个空目录）", "The server mount point is not empty; sharing was not mounted: %s (empty it or pick an empty folder first)"), p.Path)))
		return
	}
	_, port, err := net.SplitHostPort(srv.Addr())
	if err != nil {
		rollback(err)
		return
	}
	// Own connection, like the -L websocket tunnel: a mux client hands -R to the
	// master, so killing fwd would leave the master forwarding the socket to a
	// dead Mac port — every later mount then dies on the sftp version packet.
	fwdArgs := sshForwardArgsBase(p.Remote)
	dest := fwdArgs[len(fwdArgs)-1]
	fwdArgs = append([]string{}, fwdArgs[:len(fwdArgs)-1]...)
	fwdArgs = append(fwdArgs, "-o", "ExitOnForwardFailure=yes", "-o", "ControlPath=none", "-N", "-R", sock+":127.0.0.1:"+port)
	fwd := exec.Command("ssh", append(fwdArgs, dest)...)
	sshAskpassEnv(fwd, p.Remote)
	var fwdErr bytes.Buffer
	fwd.Stderr = &fwdErr
	if err := fwd.Start(); err != nil {
		rollback(err)
		return
	}
	stopFwd := func() {
		if fwd.Process != nil {
			_ = fwd.Process.Kill()
			_ = fwd.Wait()
		}
	}
	if !waitRemoteMarker(ctx, p.Remote, "test -S "+shellQuote(sock)+" && echo CBVFS_READY", 40) {
		stopFwd()
		rollback(fmt.Errorf("ssh -R socket never appeared: %s", strings.TrimSpace(fwdErr.String())))
		return
	}
	if _, err := sshOutput(ctx, p.Remote, "nohup "+bin+" "+shellQuote(sock)+" "+q+" >/tmp/cbvfs-"+p.ID+".log 2>&1 & echo CBVFS_STARTED"); err != nil {
		stopFwd()
		rollback(err)
		return
	}
	if !waitRemoteMarker(ctx, p.Remote, "grep -F "+shellQuote(" "+p.Path+" ")+" /proc/mounts >/dev/null && echo CBVFS_READY", 20) {
		log, _ := sshOutput(ctx, p.Remote, "tail -3 /tmp/cbvfs-"+p.ID+".log")
		stopFwd()
		rollback(fmt.Errorf("%s%s", t("服务器挂载失败：", "the server mount failed: "), strings.TrimSpace(log)))
		return
	}
	m := &vfsMount{srv: srv, fwd: fwd, host: p.Remote, mnt: p.Path, sock: sock, mirror: p.LocalMirror, done: make(chan struct{})}
	a.vfsMu.Lock()
	if a.vfs == nil {
		a.vfs = map[string]*vfsMount{}
	}
	a.vfs[p.ID] = m
	a.vfsMu.Unlock()
	state.Status = vfsStatusMounted
	a.setProjectVFSState(p.ID, &state)
	go a.watchProjectVFS(p.ID, m)
	a.post(func() { a.reload() })
}

// watchProjectVFS notices a dropped ssh -R tunnel and flips the project into a
// retryable disconnected state instead of leaving an EIO mount on the server.
func (a *App) watchProjectVFS(id string, m *vfsMount) {
	err := m.fwd.Wait()
	close(m.done)
	a.vfsMu.Lock()
	current := a.vfs[id] == m
	if current {
		delete(a.vfs, id)
	}
	a.vfsMu.Unlock()
	if !current {
		return
	}
	_ = m.srv.Close()
	msg := t("共享目录连接已断开，请在项目菜单里重新挂载", "Shared directory connection dropped; remount it from the project menu")
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		msg = fmt.Sprintf("%s (%v)", msg, err)
	}
	a.setProjectVFSState(id, &vfsProjectState{Status: vfsStatusDisconnected, Err: msg, Host: m.host, Path: m.mnt, Mirror: m.mirror})
	a.post(func() { a.err = msg })
}

// remountProjectVFS forces a fresh mount for a project, canceling any in-flight
// attempt first. It never blocks the render thread.
func (a *App) remountProjectVFS(p projects.Project) {
	go func() {
		a.unmountProjectVFS(p.ID)
		a.mountProjectVFS(p)
	}()
}

// waitRemoteMarker polls a remote probe until it prints CBVFS_READY (250ms).
func waitRemoteMarker(ctx context.Context, host, script string, tries int) bool {
	for i := 0; i < tries; i++ {
		if out, err := sshOutput(ctx, host, script); err == nil && strings.Contains(out, "CBVFS_READY") {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return false
}

// unmountProjectVFS tears the mount down: cancel a pending mount, wait for the
// per-project lock, remote unmount (the agent then exits), tunnel kill, Mac
// server close. Best-effort: a dead server must not block quit.
func (a *App) unmountProjectVFS(id string) {
	a.vfsMu.Lock()
	if cancel := a.vfsCancels[id]; cancel != nil {
		cancel()
	}
	a.vfsMu.Unlock()
	mu := a.projectVFSLock(id)
	mu.Lock()
	defer mu.Unlock()
	a.unmountProjectVFSLocked(id)
}

func (a *App) unmountProjectVFSLocked(id string) {
	a.vfsMu.Lock()
	m := a.vfs[id]
	delete(a.vfs, id)
	a.vfsMu.Unlock()
	if m != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = sshOutput(ctx, m.host, "fusermount3 -u "+shellQuote(m.mnt)+" 2>/dev/null; fusermount -u "+shellQuote(m.mnt)+" 2>/dev/null; rm -f "+shellQuote(m.sock))
		cancel()
		if m.fwd.Process != nil {
			_ = m.fwd.Process.Kill()
		}
		_ = m.srv.Close()
	}
	a.setProjectVFSState(id, nil)
}

// defaultLocalMirror places a project's suggested Mac folder under the root.
func defaultLocalMirror(root, name string) string { return filepath.Join(root, name) }

// mirrorRoot is the suggested Mac folder root in the shared-directory dialog.
func (a *App) mirrorRoot() string { return filepath.Join(homeDir(), "CodeBayMirrors") }
