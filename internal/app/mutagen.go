package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// defaultSyncIgnore are the globs Mutagen always skips: large regenerable dirs,
// macOS metadata, and git's transient locks. Decision (research doc §4): .git
// itself syncs both ways, but a lock must never cross machines and strand the
// other side with "another git process seems to be running".
var defaultSyncIgnore = []string{
	"node_modules", ".venv", ".cache", "dist", "build",
	// The Go module cache is regenerable and enormous (22GB / ~690k files on a
	// real machine); left in, the first scan alone stalls the session for tens
	// of minutes before anything reaches the server.
	"pkg/mod",
	// mygo's helper/toolchain cache: 3.0GB on a real machine, pure local
	// build state; uploading it saturates the uplink and starves interactive ssh.
	".build-helpers",
	".DS_Store", "._*", ".git/**/*.lock", ".git/index.lock",
}

// syncSessionName is the Mutagen session name for a project, stable across runs.
func syncSessionName(id string) string { return "cb-" + id }

// buildSyncArgs is pure: the argv for "mutagen sync create", Mac alpha (the local
// mirror) authoritative over the server beta.
//
// ponytail: two-way-resolved + bidirectional .git means a concurrent commit on
// both ends lets the Mac overwrite the server's commit (research doc §4.1). The
// upgrade path is two-way-safe + a conflict UI if that ceiling is hit in practice.
//
// ponytail: mutagen's ssh inherits the ssh config ControlMaster, so bulk transfer
// shares one TCP connection with the app's ssh commands (head-of-line blocking).
// Sharing is deliberate: password-auth hosts can only authenticate through the
// master the app already established. Upgrade path: key-auth hosts + a dedicated
// mutagen connection (ControlMaster=no) if interactive latency ever hurts again.
func buildSyncArgs(p projects.Project, ignore []string) []string {
	args := []string{
		"sync", "create",
		"--name=" + syncSessionName(p.ID),
		"--sync-mode=two-way-resolved",
		"--ignore-vcs=false",
		"--symlink-mode=portable",
		"--default-file-mode=0644",
		"--default-directory-mode=0755",
		// portable = native recursive watch when available (FSEvents on macOS,
		// which needs the cgo-built CLI from the Makefile), polling otherwise.
		"--watch-mode=portable",
		// Compress the wire: an uncompressed initial staging of a source tree
		// saturates the uplink and starves interactive ssh (12s for a bare
		// "ssh host echo ok" while staging). deflate cuts text bytes several-fold.
		"--compression=deflate",
	}
	for _, g := range ignore {
		if g = strings.TrimSpace(g); g != "" {
			args = append(args, "--ignore="+g)
		}
	}
	// Mutagen's ssh endpoint is scp-like ("host:/path"). An "ssh://" URL is
	// misparsed by its transport (it dials literal host "ssh" on port 22), which
	// surfaced as "unable to handshake with agent: ... Connection refused".
	beta := p.Remote + ":" + p.Path // Path is absolute and starts with /
	return append(args, p.LocalMirror, beta)
}

// defaultLocalMirror places a project's Mac mirror under the configured root.
func defaultLocalMirror(root, name string) string { return filepath.Join(root, name) }

// bundledMutagen locates the MIT mutagen CLI shipped in the app bundle: inside
// Resources first, then the repo tree for dev runs. Built from source by
// make build (see docs/research/2026-12-08-mutagen-embedding.md, Route B), so
// there is no brew dependency and no SSPL component.
func bundledMutagen() string {
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "..", "Resources", "mutagen")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, rel := range []string{"resources/mutagen", "../../resources/mutagen"} {
		if _, err := os.Stat(rel); err == nil {
			return rel
		}
	}
	return ""
}

// mutagenDataDir isolates CodeBay's mutagen daemon (data, IPC socket, lock) from
// any mutagen the user runs themselves. The CLI auto-starts a daemon here.
func mutagenDataDir() string { return filepath.Join(homeDir(), ".codebay", "mutagen") }

// mutagenBin prefers the bundled MIT binary, then one on PATH (dev convenience).
func mutagenBin() (string, error) {
	if p := bundledMutagen(); p != "" {
		return p, nil
	}
	if bin, err := exec.LookPath("mutagen"); err == nil {
		return bin, nil
	}
	return "", fmt.Errorf("mutagen not bundled; run make build")
}

// mutagenCommand is the single point every mutagen invocation routes through: it
// resolves the binary and pins MUTAGEN_DATA_DIRECTORY so the auto-started daemon
// is CodeBay's own, isolated from the user's ~/.mutagen. The agent bundle sits
// next to the binary (Resources/mutagen-agents.tar.gz), where mutagen finds it.
func mutagenCommand(ctx context.Context, args ...string) (*exec.Cmd, error) {
	bin, err := mutagenBin()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "MUTAGEN_DATA_DIRECTORY="+mutagenDataDir())
	return cmd, nil
}

// mirrorRoot resolves the Mac mirror root: the configured directory with ~
// expanded, or ~/CodeBayMirrors when unset.
func (a *App) mirrorRoot() string {
	root := strings.TrimSpace(settingsString(a.settingsValues, "remote", "mirrorRoot"))
	if root == "" {
		return filepath.Join(homeDir(), "CodeBayMirrors")
	}
	if root == "~" || strings.HasPrefix(root, "~/") {
		root = filepath.Join(homeDir(), strings.TrimPrefix(root, "~"))
	}
	return root
}

// syncIgnoreList combines the built-in defaults with the user's extra globs.
func (a *App) syncIgnoreList() []string {
	out := append([]string(nil), defaultSyncIgnore...)
	for _, g := range strings.Split(settingsString(a.settingsValues, "remote", "syncIgnore"), ",") {
		if g = strings.TrimSpace(g); g != "" {
			out = append(out, g)
		}
	}
	return out
}

// syncStatus returns the raw "mutagen sync list <session>" text, or "" when the
// session does not exist (mutagen exits non-zero). Used for idempotent create.
func syncStatus(session string) (string, error) {
	if session == "" {
		return "", nil
	}
	cmd, err := mutagenCommand(context.Background(), "sync", "list", session)
	if err != nil {
		return "", err
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// flushProjectSync forces pending changes across before a remote command runs.
func flushProjectSync(ctx context.Context, session string) error {
	if session == "" {
		return nil
	}
	cmd, err := mutagenCommand(ctx, "sync", "flush", session)
	if err != nil {
		return err
	}
	return cmd.Run()
}

// terminateProjectSync flushes then removes a session, used when a project is
// removed. App quit only flushes: the background Mutagen daemon keeps the
// mirror alive so Mac edits still reach the server while the app is closed.
func terminateProjectSync(ctx context.Context, session string) error {
	if session == "" {
		return nil
	}
	if cmd, err := mutagenCommand(ctx, "sync", "flush", session); err == nil {
		_ = cmd.Run()
	}
	cmd, err := mutagenCommand(ctx, "sync", "terminate", session)
	if err != nil {
		return err
	}
	return cmd.Run()
}

// createProjectSync establishes the Mac<->server mirror for a remote project.
// Idempotent: an existing session is left alone. Call it off the main thread;
// UI state changes go through a.post.
func (a *App) createProjectSync(p projects.Project) {
	if p.Remote == "" || !settingsBool(a.settingsValues, false, "remote", "sharedDirEnabled") {
		return
	}
	mirror := p.LocalMirror
	if mirror == "" {
		mirror = defaultLocalMirror(a.mirrorRoot(), p.Name)
	}
	if err := os.MkdirAll(mirror, 0o755); err != nil {
		a.post(func() { a.err = err.Error() })
		return
	}
	p.LocalMirror = mirror
	session := syncSessionName(p.ID)
	if existing, _ := syncStatus(session); existing != "" {
		_ = a.projectsStore.SetSync(p.ID, mirror, session)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// Mutagen's own ssh reads ~/.ssh/config and rides the same ControlMaster the
	// app authenticates via askpass; without a live master it cannot supply the
	// password and the agent handshake dies with "Permission denied".
	if err := ensureSSHMaster(ctx, p.Remote, a.remoteConnectTimeout()); err != nil {
		a.post(func() { a.err = err.Error() })
		return
	}
	// Mutagen only creates a missing beta root after the first scan+transition,
	// so on a big alpha the directory stays absent for a long time. Create it up
	// front: the server side is visible immediately even while scanning.
	if _, err := sshOutput(ctx, p.Remote, "mkdir -p "+shellQuote(p.Path)); err != nil {
		a.post(func() { a.err = fmt.Sprintf("create remote dir %s: %v", p.Path, err) })
		return
	}
	args := buildSyncArgs(p, a.syncIgnoreList())
	cmd, err := mutagenCommand(ctx, args...)
	if err != nil {
		a.post(func() { a.err = err.Error() })
		return
	}
	if out, cerr := cmd.CombinedOutput(); cerr != nil {
		msg := fmt.Sprintf("mutagen sync create: %v: %s", cerr, strings.TrimSpace(string(out)))
		a.post(func() { a.err = msg })
		return
	}
	_ = a.projectsStore.SetSync(p.ID, mirror, session)
	_ = flushProjectSync(ctx, session)
	a.post(func() { a.reload() })
}
