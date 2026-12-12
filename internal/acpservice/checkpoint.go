package acpservice

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// captureCheckpoint snapshots the worktree (tracked + untracked, excluding
// gitignored files) into a git tree object using a temporary index file. The
// repository's real index, refs, and reflog are never touched.
func captureCheckpoint(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	root, err := gitTopLevel(ctx, dir)
	if err != nil || root == "" {
		return ""
	}
	tmp, err := os.CreateTemp("", "codebay-acp-idx-*")
	if err != nil {
		return ""
	}
	idxPath := tmp.Name()
	_ = tmp.Close()
	// Remove the empty placeholder so git creates a fresh binary index file.
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	if err := runGit(ctx, root, env, "add", "-A"); err != nil {
		return ""
	}
	out, err := runGitOut(ctx, root, env, "write-tree")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// revertToCheckpoint restores the worktree to the exact state captured in
// treeHash, removing untracked files created after the checkpoint while leaving
// ignored files and .git untouched.
func revertToCheckpoint(ctx context.Context, dir, treeHash string) error {
	if dir == "" || strings.TrimSpace(treeHash) == "" {
		return errors.New("checkpoint is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	root, err := gitTopLevel(ctx, dir)
	if err != nil {
		return err
	}
	// List all non-ignored files currently present in the worktree.
	curOut, err := runGitOut(ctx, root, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	// List all files present in the target tree.
	treeOut, err := runGitOut(ctx, root, nil, "ls-tree", "-r", "-z", "--name-only", treeHash)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, p := range strings.Split(treeOut, "\x00") {
		if p != "" {
			keep[p] = true
		}
	}
	// Restore files from treeHash using a temporary index so we don't clobber
	// the user's staged changes unnecessarily before checkout-index.
	tmp, err := os.CreateTemp("", "codebay-acp-revert-*")
	if err != nil {
		return err
	}
	idxPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	if err := runGit(ctx, root, env, "read-tree", treeHash); err != nil {
		return err
	}
	if err := runGit(ctx, root, env, "checkout-index", "-a", "-f"); err != nil {
		return err
	}
	// Remove files that were added after the checkpoint.
	for _, rel := range strings.Split(curOut, "\x00") {
		if rel == "" || keep[rel] {
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(rel))
		_ = os.Remove(abs)
	}
	return nil
}

// turnDiffPatch computes the unified diff between treeHash and the current
// worktree (including untracked files).
func turnDiffPatch(ctx context.Context, dir, treeHash string) (string, error) {
	if dir == "" || strings.TrimSpace(treeHash) == "" {
		return "", errors.New("checkpoint is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	root, err := gitTopLevel(ctx, dir)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "codebay-acp-diff-*")
	if err != nil {
		return "", err
	}
	idxPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	if err := runGit(ctx, root, env, "add", "-A"); err != nil {
		return "", err
	}
	return runGitOut(ctx, root, env, "diff", "--cached", treeHash)
}

func gitTopLevel(ctx context.Context, dir string) (string, error) {
	out, err := runGitOut(ctx, dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func runGit(ctx context.Context, dir string, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

func runGitOut(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return stdout.String(), nil
}
