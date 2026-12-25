package files

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// project builds a directory with one git-visible file, one ignored file and one
// hidden directory.
func project(t *testing.T, withGit bool) string {
	t.Helper()
	root := t.TempDir()
	write(t, filepath.Join(root, "README.md"), "# title\n")
	write(t, filepath.Join(root, "src", "main.go"), "package main\n")
	write(t, filepath.Join(root, ".gitignore"), "ignored.txt\n")
	write(t, filepath.Join(root, "ignored.txt"), "ignored\n")
	write(t, filepath.Join(root, ".hidden", "secret.txt"), "hidden\n")
	if withGit {
		runGit(t, root, "init", "-q")
	}
	return root
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListUsesGitignoreWhenGitAnswers(t *testing.T) {
	root := project(t, true)
	service := New()
	if service.git == nil {
		t.Skip("git not installed")
	}
	tree, err := service.List(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Truncated {
		t.Fatal("truncated on a tiny tree")
	}
	if contains(tree.Paths, "ignored.txt") {
		t.Fatalf("gitignore not respected: %v", tree.Paths)
	}
	if !contains(tree.Paths, "README.md") || !contains(tree.Paths, "src/main.go") {
		t.Fatalf("missing files: %v", tree.Paths)
	}
}

func TestListFallsBackToWalking(t *testing.T) {
	root := project(t, false)
	write(t, filepath.Join(root, ".DS_Store"), "ds")
	write(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "module.exports = {}\n")
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	service := &Service{}
	tree, err := service.List(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(tree.Paths, ".hidden/secret.txt") || !contains(tree.Paths, ".gitignore") {
		t.Fatalf("hidden entries should be listed: %v", tree.Paths)
	}
	for _, noise := range []string{".git/HEAD", ".DS_Store", "node_modules/pkg/index.js"} {
		if contains(tree.Paths, noise) {
			t.Fatalf("noise entry leaked into walk: %q in %v", noise, tree.Paths)
		}
	}
	// Without git there is no ignore semantics: the fallback walk lists what is on
	// disk, noise directories aside.
	if !contains(tree.Paths, "ignored.txt") {
		t.Fatalf("fallback should list every visible file: %v", tree.Paths)
	}
	if !contains(tree.Paths, "README.md") {
		t.Fatalf("missing README: %v", tree.Paths)
	}
}

func TestListRejectsAMissingDirectory(t *testing.T) {
	service := &Service{}
	if _, err := service.List(context.Background(), filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("expected an error")
	}
}

func TestSearchMatchesNamesAndContents(t *testing.T) {
	root := project(t, false)
	service := &Service{}
	matches, err := service.Search(context.Background(), root, "readme", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches.Name) != 1 || matches.Name[0] != "README.md" {
		t.Fatalf("name matches %v", matches.Name)
	}
	matches, err = service.Search(context.Background(), root, "package main", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches.Content) != 1 || matches.Content[0] != "src/main.go" {
		t.Fatalf("content matches %v", matches.Content)
	}
}

func TestSearchEmptyQueryFindsNothing(t *testing.T) {
	root := project(t, false)
	matches, err := (&Service{}).Search(context.Background(), root, "   ", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches.Name)+len(matches.Content) != 0 {
		t.Fatalf("matches %+v", matches)
	}
}

func TestReadReturnsText(t *testing.T) {
	root := project(t, false)
	text, err := (&Service{}).Read(context.Background(), root, "README.md")
	if err != nil {
		t.Fatal(err)
	}
	if text.Binary || text.Text != "# title\n" || text.Lines != 2 {
		t.Fatalf("text %+v", text)
	}
}

func TestReadFlagsBinary(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "blob.bin"), []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := (&Service{}).Read(context.Background(), root, "blob.bin")
	if err != nil {
		t.Fatal(err)
	}
	if !text.Binary || text.Text != "" {
		t.Fatalf("binary not flagged: %+v", text)
	}
}

// TestReadReadsAnEmptyFile keeps a file created but not yet written readable:
// zero bytes read is its text, not an EOF the reader shows in red.
func TestReadReadsAnEmptyFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "test.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := (&Service{}).Read(context.Background(), root, "test.go")
	if err != nil {
		t.Fatalf("a new empty file read as an error: %v", err)
	}
	if text.Binary || text.Text != "" || text.Bytes != 0 {
		t.Fatalf("empty file read as %+v", text)
	}
}

func TestReadRefusesEscapingPaths(t *testing.T) {
	root := project(t, false)
	for _, path := range []string{"../outside.txt", "/etc/passwd", "src/../../outside"} {
		if _, err := (&Service{}).Read(context.Background(), root, path); err == nil {
			t.Fatalf("%q escaped the root", path)
		}
	}
}

func contains(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
}

// TestWalkCeilingCutsLeavesNotTopLevelDirs pins the breadth-first order: a huge
// repository early in the alphabet must not swallow the siblings the sidebar
// draws at the workspace root.
func TestWalkCeilingCutsLeavesNotTopLevelDirs(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 4; i++ {
		write(t, filepath.Join(root, "a", fmt.Sprintf("f%d.txt", i)), "x")
	}
	for i := 0; i < 40; i++ {
		write(t, filepath.Join(root, "a", "deep", fmt.Sprintf("g%d.txt", i)), "x")
	}
	write(t, filepath.Join(root, "z", "keep.txt"), "x")
	paths, truncated := walk(root, 5)
	if !truncated {
		t.Fatal("ceiling not reached")
	}
	if !contains(paths, "z/keep.txt") {
		t.Fatalf("top-level sibling swallowed by the ceiling: %v", paths)
	}
}

// TestListDirShipsOneLevel pins the lazy browser's unit: one ReadDir, hidden
// entries kept, VCS/OS noise skipped, symlinks resolved, and escaping paths refused.
func TestListDirShipsOneLevel(t *testing.T) {
	root := project(t, false)
	write(t, filepath.Join(root, ".DS_Store"), "ds")
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	realDir := filepath.Join(t.TempDir(), "linked-target")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	service := New()
	entries, err := service.ListDir(context.Background(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
		if e.Name == "src" && !e.Dir {
			t.Fatal("src not marked as a directory")
		}
		if e.Name == "linkdir" && !e.Dir {
			t.Fatal("symlink to directory not marked as a directory")
		}
		if e.Name == "README.md" && e.Dir {
			t.Fatal("README.md marked as a directory")
		}
	}
	want := []string{".gitignore", ".hidden", "README.md", "ignored.txt", "linkdir", "src"}
	if len(names) != len(want) {
		t.Fatalf("names = %v, want %v (hidden kept, .git/.DS_Store skipped)", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("names = %v, want %v", names, want)
		}
	}
	inner, err := service.ListDir(context.Background(), root, "src")
	if err != nil || len(inner) != 1 || inner[0].Name != "main.go" {
		t.Fatalf("inner = %v, err = %v", inner, err)
	}
	if _, err := service.ListDir(context.Background(), root, "../"); err == nil {
		t.Fatal("escaping path accepted")
	}
}
