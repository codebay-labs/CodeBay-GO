package app

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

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
