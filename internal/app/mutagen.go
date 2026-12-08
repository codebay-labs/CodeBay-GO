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
func buildSyncArgs(p projects.Project, ignore []string) []string {
	args := []string{
		"sync", "create",
		"--name=" + syncSessionName(p.ID),
		"--sync-mode=two-way-resolved",
		"--ignore-vcs=false",
		"--symlink-mode=portable",
		"--default-file-mode=0644",
		"--default-directory-mode=0755",
		"--watch-mode=portable",
	}
	for _, g := range ignore {
		if g = strings.TrimSpace(g); g != "" {
			args = append(args, "--ignore="+g)
		}
	}
	beta := "ssh://" + p.Remote + p.Path // Path is absolute and starts with /
	return append(args, p.LocalMirror, beta)
}

// defaultLocalMirror places a project's Mac mirror under the configured root.
func defaultLocalMirror(root, name string) string { return filepath.Join(root, name) }

// ensureMutagen locates the mutagen CLI, or returns the brew install guidance.
// The official binary carries SSPL components; the core is MIT (research doc §2).
func ensureMutagen(ctx context.Context) (string, error) {
	if bin, err := exec.LookPath("mutagen"); err == nil {
		return bin, nil
	}
	return "", fmt.Errorf("mutagen not found; install it with: brew install mutagen-io/mutagen/mutagen")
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
	bin, err := exec.LookPath("mutagen")
	if err != nil {
		return "", err
	}
	out, err := exec.Command(bin, "sync", "list", session).Output()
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
	bin, err := exec.LookPath("mutagen")
	if err != nil {
		return err
	}
	return exec.CommandContext(ctx, bin, "sync", "flush", session).Run()
}

// terminateProjectSync flushes then removes a session, used when a project is
// removed. App quit only flushes: the background Mutagen daemon keeps the
// mirror alive so Mac edits still reach the server while the app is closed.
func terminateProjectSync(ctx context.Context, session string) error {
	if session == "" {
		return nil
	}
	bin, err := exec.LookPath("mutagen")
	if err != nil {
		return err
	}
	_ = exec.CommandContext(ctx, bin, "sync", "flush", session).Run()
	return exec.CommandContext(ctx, bin, "sync", "terminate", session).Run()
}

// createProjectSync establishes the Mac<->server mirror for a remote project.
// Idempotent: an existing session is left alone. Call it off the main thread;
// UI state changes go through a.post.
func (a *App) createProjectSync(p projects.Project) {
	if p.Remote == "" || !settingsBool(a.settingsValues, false, "remote", "sharedDirEnabled") {
		return
	}
	bin, err := ensureMutagen(context.Background())
	if err != nil {
		a.post(func() { a.err = err.Error() })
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
	args := buildSyncArgs(p, a.syncIgnoreList())
	if out, cerr := exec.CommandContext(ctx, bin, args...).CombinedOutput(); cerr != nil {
		msg := fmt.Sprintf("mutagen sync create: %v: %s", cerr, strings.TrimSpace(string(out)))
		a.post(func() { a.err = msg })
		return
	}
	_ = a.projectsStore.SetSync(p.ID, mirror, session)
	_ = flushProjectSync(ctx, session)
	a.post(func() { a.reload() })
}
