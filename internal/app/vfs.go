package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/cbvfsserver"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// vfsMount is one live shared-directory mount: the Mac sftp server, the ssh -R
// tunnel exposing it as a unix socket on the server, and the remote paths. The
// remote FUSE agent is not owned here: it exits by itself once unmounted.
type vfsMount struct {
	srv  *cbvfsserver.Server
	fwd  *exec.Cmd
	host string
	mnt  string
	sock string
}

// ponytail: every VFS op costs one ssh RTT, so rg/git over the mount are slow on
// purpose (zero-copy, zero first transfer). Upgrade path: run rg/git on the
// server side, or add readdirplus/attr caching if traversal ever hurts.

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

// mountProjectVFS brings up the shared-directory mount for a remote project.
// Call off the main thread; UI errors go through a.post.
func (a *App) mountProjectVFS(p projects.Project) {
	if p.Remote == "" || !p.Shared || p.LocalMirror == "" {
		return
	}
	a.unmountProjectVFS(p.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fail := func(err error) { a.post(func() { a.err = err.Error() }) }
	// The local server first: a missing Mac folder fails here, before any ssh
	// handshake is spent on a mount that cannot exist.
	srv, err := cbvfsserver.New(p.LocalMirror)
	if err != nil {
		fail(err)
		return
	}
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
	// A previous app run may have left a mount and socket behind; clear both so
	// ssh -R can bind and the agent mounts fresh.
	_, _ = sshOutput(ctx, p.Remote, "fusermount3 -u "+shellQuote(p.Path)+" 2>/dev/null; fusermount -u "+shellQuote(p.Path)+" 2>/dev/null; rm -f "+shellQuote(sock))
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
	if !waitRemoteMarker(ctx, p.Remote, "test -S "+shellQuote(sock)+" && echo CBVFS_READY", 40) {
		_ = fwd.Process.Kill()
		rollback(fmt.Errorf("ssh -R socket never appeared: %s", strings.TrimSpace(fwdErr.String())))
		return
	}
	if _, err := sshOutput(ctx, p.Remote, "nohup "+bin+" "+shellQuote(sock)+" "+shellQuote(p.Path)+" >/tmp/cbvfs-"+p.ID+".log 2>&1 & echo CBVFS_STARTED"); err != nil {
		_ = fwd.Process.Kill()
		rollback(err)
		return
	}
	if !waitRemoteMarker(ctx, p.Remote, "grep -F "+shellQuote(" "+p.Path+" ")+" /proc/mounts >/dev/null && echo CBVFS_READY", 20) {
		log, _ := sshOutput(ctx, p.Remote, "tail -3 /tmp/cbvfs-"+p.ID+".log")
		_ = fwd.Process.Kill()
		rollback(fmt.Errorf("%s%s", t("服务器挂载失败：", "the server mount failed: "), strings.TrimSpace(log)))
		return
	}
	a.vfsMu.Lock()
	if a.vfs == nil {
		a.vfs = map[string]*vfsMount{}
	}
	a.vfs[p.ID] = &vfsMount{srv: srv, fwd: fwd, host: p.Remote, mnt: p.Path, sock: sock}
	a.vfsMu.Unlock()
	a.post(func() { a.reload() })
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

// unmountProjectVFS tears the mount down: remote unmount (the agent then exits),
// tunnel kill, Mac server close. Best-effort: a dead server must not block quit.
func (a *App) unmountProjectVFS(id string) {
	a.vfsMu.Lock()
	m := a.vfs[id]
	delete(a.vfs, id)
	a.vfsMu.Unlock()
	if m == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = sshOutput(ctx, m.host, "fusermount3 -u "+shellQuote(m.mnt)+" 2>/dev/null; fusermount -u "+shellQuote(m.mnt)+" 2>/dev/null; rm -f "+shellQuote(m.sock))
	if m.fwd.Process != nil {
		_ = m.fwd.Process.Kill()
	}
	_ = m.srv.Close()
}

// defaultLocalMirror places a project's suggested Mac folder under the root.
func defaultLocalMirror(root, name string) string { return filepath.Join(root, name) }

// mirrorRoot is the suggested Mac folder root in the shared-directory dialog.
func (a *App) mirrorRoot() string { return filepath.Join(homeDir(), "CodeBayMirrors") }
