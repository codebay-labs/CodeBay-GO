package snapshot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	run("init")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")
	return dir
}

func TestCaptureDiffRevertAndUndo(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)

	// Ignored file must survive revert untouched.
	ignoredPath := filepath.Join(dir, "ignored.log")
	if err := os.WriteFile(ignoredPath, []byte("keep-me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	before, err := Capture(ctx, dir)
	if err != nil || before == "" {
		t.Fatalf("Capture before failed: %q %v", before, err)
	}

	// Simulate an agent turn modifying a tracked file and adding a nested untracked file.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(dir, "sub", "new.txt")
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	after, err := Capture(ctx, dir)
	if err != nil || after == "" || after == before {
		t.Fatalf("Capture after failed: %q %v", after, err)
	}

	// Diff tree-to-tree and tree-to-worktree.
	patch1, err := Diff(ctx, dir, before, after)
	if err != nil || !strings.Contains(patch1, "-v1") || !strings.Contains(patch1, "+v2") || !strings.Contains(patch1, "sub/new.txt") {
		t.Fatalf("unexpected tree-to-tree diff: %v\n%s", err, patch1)
	}
	patch2, err := Diff(ctx, dir, before, "")
	if err != nil || !strings.Contains(patch2, "+v2") {
		t.Fatalf("unexpected tree-to-worktree diff: %v\n%s", err, patch2)
	}

	// Revert back to before.
	res, err := Revert(ctx, dir, before)
	if err != nil {
		t.Fatalf("Revert failed: %v", err)
	}
	if res.UndoTree != after {
		t.Fatalf("expected UndoTree=%q, got %q", after, res.UndoTree)
	}
	gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(gotA) != "v1\n" {
		t.Fatalf("expected a.txt restored to v1, got %q", string(gotA))
	}
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Fatalf("expected nested file removed, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(nested)); !os.IsNotExist(err) {
		t.Fatalf("expected empty parent subdir pruned, stat err=%v", err)
	}
	gotIgnored, err := os.ReadFile(ignoredPath)
	if err != nil || string(gotIgnored) != "keep-me\n" {
		t.Fatalf("ignored file was altered: %q %v", string(gotIgnored), err)
	}

	// Undo the revert using UndoTree.
	if _, err := Revert(ctx, dir, res.UndoTree); err != nil {
		t.Fatalf("Undo revert failed: %v", err)
	}
	gotA2, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(gotA2) != "v2\n" {
		t.Fatalf("expected a.txt restored to v2 after undo, got %q", string(gotA2))
	}
	gotNested, err := os.ReadFile(nested)
	if err != nil || string(gotNested) != "hello\n" {
		t.Fatalf("expected nested file restored after undo: %q %v", string(gotNested), err)
	}
}

func TestCaptureNonGitDir(t *testing.T) {
	dir := t.TempDir()
	if _, err := Capture(context.Background(), dir); err != ErrNotGitRepo {
		t.Fatalf("expected ErrNotGitRepo, got %v", err)
	}
	if got := CaptureBestEffort(context.Background(), dir); got != "" {
		t.Fatalf("expected empty hash for non-git dir, got %q", got)
	}
}

func TestRejectsInvalidTreeHash(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	for _, bad := range []string{"--help", "--all", "-n", "not-hex", "1234"} {
		if _, err := Revert(ctx, dir, bad); err == nil {
			t.Errorf("Revert accepted invalid hash %q", bad)
		}
		if _, err := Diff(ctx, dir, bad, ""); err == nil {
			t.Errorf("Diff(from) accepted invalid hash %q", bad)
		}
	}
	valid, err := Capture(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Diff(ctx, dir, valid, "--output=/tmp/pwn"); err == nil {
		t.Errorf("Diff(to) accepted invalid hash")
	}
}

func TestRevertFileDirectorySwap(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)

	// Scenario A: file replaced by directory.
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("file-content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgFile := filepath.Join(dir, "pkg", "item.txt")
	if err := os.MkdirAll(filepath.Dir(pkgFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pkgFile, []byte("nested-item\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := Capture(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	// Swap target file -> directory target/child.txt.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "child.txt"), []byte("child\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Scenario B: directory pkg replaced by regular file pkg.
	if err := os.RemoveAll(filepath.Join(dir, "pkg")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg"), []byte("blocking-file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := Revert(ctx, dir, snap); err != nil {
		t.Fatalf("Revert across file<->dir swaps failed: %v", err)
	}
	gotTarget, err := os.ReadFile(target)
	if err != nil || string(gotTarget) != "file-content\n" {
		t.Fatalf("target not restored as file: %q err=%v", string(gotTarget), err)
	}
	gotPkg, err := os.ReadFile(pkgFile)
	if err != nil || string(gotPkg) != "nested-item\n" {
		t.Fatalf("pkg/item.txt not restored: %q err=%v", string(gotPkg), err)
	}
}
