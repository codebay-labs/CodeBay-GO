// Package snapshot captures, diffs, and restores lightweight git-tree workspace
// checkpoints without touching the repository's real index, refs, or reflog.
package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrNotGitRepo reports that the target directory is not inside a git worktree.
var ErrNotGitRepo = errors.New("snapshot: directory is not a git repository")

// RevertResult describes the outcome of restoring a workspace to a tree hash.
type RevertResult struct {
	RestoredTree string   `json:"restored_tree"`
	UndoTree     string   `json:"undo_tree,omitempty"`
	RemovedFiles []string `json:"removed_files,omitempty"`
}

// Capture snapshots the worktree at dir (tracked + untracked, excluding
// gitignored files) into a git tree object using a temporary index file.
// The repository's real index, refs, and reflog are never touched.
func Capture(ctx context.Context, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("snapshot: directory is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	root, err := gitTopLevel(ctx, dir)
	if err != nil || root == "" {
		return "", ErrNotGitRepo
	}
	tmp, err := os.CreateTemp("", "codebay-snap-idx-*")
	if err != nil {
		return "", err
	}
	idxPath := tmp.Name()
	_ = tmp.Close()
	// Remove the empty placeholder so git creates a fresh binary index file.
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	if err := runGit(ctx, root, env, "add", "-A"); err != nil {
		return "", err
	}
	out, err := runGitOut(ctx, root, env, "write-tree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// CaptureBestEffort captures a tree hash and returns "" on any error (e.g.
// non-git directories or missing git binary).
func CaptureBestEffort(ctx context.Context, dir string) string {
	hash, err := Capture(ctx, dir)
	if err != nil {
		return ""
	}
	return hash
}

func validateTreeHash(hash string) error {
	h := strings.TrimSpace(hash)
	if len(h) != 40 && len(h) != 64 {
		return errors.New("snapshot: invalid git tree hash")
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return errors.New("snapshot: invalid git tree hash")
		}
	}
	return nil
}

// Revert restores the worktree at dir to the exact state captured in treeHash,
// removing untracked files created after the checkpoint while leaving ignored
// files and .git untouched. Before modifying any file, it captures a safety
// undo snapshot of the current worktree and returns its hash in UndoTree.
func Revert(ctx context.Context, dir, treeHash string) (RevertResult, error) {
	treeHash = strings.TrimSpace(treeHash)
	if strings.TrimSpace(dir) == "" || treeHash == "" {
		return RevertResult{}, errors.New("snapshot: directory and tree hash are required")
	}
	if err := validateTreeHash(treeHash); err != nil {
		return RevertResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	root, err := gitTopLevel(ctx, dir)
	if err != nil || root == "" {
		return RevertResult{}, ErrNotGitRepo
	}
	// Verify the target tree exists before touching the worktree.
	treeOut, err := runGitOut(ctx, root, nil, "ls-tree", "-r", "-z", "--name-only", treeHash)
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "Not a valid object name") || strings.Contains(msg, "not a tree object") {
			return RevertResult{}, fmt.Errorf("snapshot: target tree %s not found (may have been pruned by git gc): %w", treeHash, err)
		}
		return RevertResult{}, err
	}
	// Capture a pre-revert safety snapshot so the user can undo the revert.
	undoTree := CaptureBestEffort(ctx, root)

	// List all non-ignored files currently present in the worktree.
	curOut, err := runGitOut(ctx, root, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return RevertResult{}, err
	}
	keep := map[string]bool{}
	var keepList []string
	for _, p := range strings.Split(treeOut, "\x00") {
		if p != "" {
			keep[p] = true
			keepList = append(keepList, p)
		}
	}
	// Remove files added after the checkpoint first so file<->directory swaps
	// do not block checkout-index.
	var removed []string
	for _, rel := range strings.Split(curOut, "\x00") {
		if rel == "" || keep[rel] {
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.Remove(abs); err == nil {
			removed = append(removed, rel)
			pruneEmptyParents(root, filepath.Dir(abs))
		}
	}
	// Clear any remaining directory/file type conflicts on paths we are about to restore.
	clearTypeConflicts(root, keepList)

	tmp, err := os.CreateTemp("", "codebay-snap-revert-*")
	if err != nil {
		return RevertResult{}, err
	}
	idxPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	if err := runGit(ctx, root, env, "read-tree", treeHash); err != nil {
		return RevertResult{}, err
	}
	if err := runGit(ctx, root, env, "checkout-index", "-a", "-f"); err != nil {
		return RevertResult{}, err
	}
	return RevertResult{
		RestoredTree: treeHash,
		UndoTree:     undoTree,
		RemovedFiles: removed,
	}, nil
}

// Diff computes the unified diff between fromTree and toTree. When toTree is
// empty, it diffs fromTree against the current worktree (including untracked files).
func Diff(ctx context.Context, dir, fromTree, toTree string) (string, error) {
	fromTree = strings.TrimSpace(fromTree)
	toTree = strings.TrimSpace(toTree)
	if strings.TrimSpace(dir) == "" || fromTree == "" {
		return "", errors.New("snapshot: directory and fromTree are required")
	}
	if err := validateTreeHash(fromTree); err != nil {
		return "", err
	}
	if toTree != "" {
		if err := validateTreeHash(toTree); err != nil {
			return "", err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	root, err := gitTopLevel(ctx, dir)
	if err != nil || root == "" {
		return "", ErrNotGitRepo
	}
	if toTree != "" {
		return runGitOut(ctx, root, nil, "diff", fromTree, toTree)
	}
	tmp, err := os.CreateTemp("", "codebay-snap-diff-*")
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
	return runGitOut(ctx, root, env, "diff", "--cached", fromTree)
}

func clearTypeConflicts(root string, keepList []string) {
	cleanRoot := filepath.Clean(root)
	for _, rel := range keepList {
		slash := filepath.ToSlash(rel)
		parts := strings.Split(slash, "/")
		if len(parts) == 0 || parts[0] == ".git" {
			continue
		}
		// Any ancestor that must be a directory cannot currently be a file/symlink.
		cur := cleanRoot
		for _, seg := range parts[:len(parts)-1] {
			cur = filepath.Join(cur, seg)
			info, err := os.Lstat(cur)
			if err != nil {
				break
			}
			if !info.IsDir() {
				_ = os.Remove(cur)
				break
			}
		}
		// If the target file path itself is currently a directory (e.g. empty dir
		// left behind), remove it so checkout-index can write the file.
		target := filepath.Join(cleanRoot, filepath.FromSlash(rel))
		if info, err := os.Lstat(target); err == nil && info.IsDir() {
			_ = os.Remove(target)
		}
	}
}

func pruneEmptyParents(root, dir string) {
	cleanRoot := filepath.Clean(root)
	cur := filepath.Clean(dir)
	for cur != cleanRoot && strings.HasPrefix(cur, cleanRoot+string(filepath.Separator)) {
		if filepath.Base(cur) == ".git" {
			return
		}
		entries, err := os.ReadDir(cur)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(cur); err != nil {
			return
		}
		cur = filepath.Dir(cur)
	}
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
