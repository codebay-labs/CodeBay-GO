package ai

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, directory, name, contents string) {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitRun(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = directory
	command.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=CodeBay Tests", "GIT_AUTHOR_EMAIL=tests@example.com",
		"GIT_COMMITTER_NAME=CodeBay Tests", "GIT_COMMITTER_EMAIL=tests@example.com",
		"GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func newRepository(t *testing.T, subjects ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not installed: %v", err)
	}
	root := t.TempDir()
	gitRun(t, root, "init", "-b", "main")
	writeFile(t, root, "README.md", "demo\n")
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "commit", "-m", "chore: seed")
	for _, subject := range subjects {
		writeFile(t, root, "note.txt", subject+"\n")
		gitRun(t, root, "add", "-A")
		gitRun(t, root, "commit", "-m", subject)
	}
	return root
}

func TestReadContextReadsTheRepository(t *testing.T) {
	root := newRepository(t, "feat(ai): add a client", "fix(ai): trim the reply")

	got := ReadContext(context.Background(), root)
	if got.Branch != "main" {
		t.Errorf("branch = %q", got.Branch)
	}
	if !filepath.IsAbs(got.ProjectPath) {
		t.Errorf("project path is not absolute: %q", got.ProjectPath)
	}
	// Newest first, which is the order git prints.
	if len(got.RecentCommitSubjects) < 2 || got.RecentCommitSubjects[0] != "fix(ai): trim the reply" {
		t.Fatalf("subjects = %v", got.RecentCommitSubjects)
	}
	if len(got.RecentCommitSubjects) > RecentCommitLimit {
		t.Errorf("subjects = %v, past the limit", got.RecentCommitSubjects)
	}
	if strings.Join(got.InstructionFiles, ",") != "README.md" {
		t.Errorf("instruction files = %v", got.InstructionFiles)
	}
	joined := strings.Join(got.Lines(), "\n")
	for _, want := range []string{"Project path: " + root, "Branch: main", "chore: seed", "README.md"} {
		if !strings.Contains(joined, want) {
			t.Errorf("lines are missing %q:\n%s", want, joined)
		}
	}
}

func TestReadContextNamesInstructionFilesWithoutReadingThem(t *testing.T) {
	directory := t.TempDir()
	writeFile(t, directory, "AGENTS.md", "# Rules\nBe careful.\n")
	writeFile(t, directory, "CLAUDE.md", "claude\n")
	writeFile(t, directory, ".cursorrules", "cursor\n")
	writeFile(t, directory, "docs/notes.md", "nested\n")

	got := ReadContext(context.Background(), directory)
	want := "AGENTS.md,CLAUDE.md,.cursorrules"
	if strings.Join(got.InstructionFiles, ",") != want {
		t.Errorf("instruction files = %v, want %s", got.InstructionFiles, want)
	}
	rendered := strings.Join(got.Lines(), "\n")
	if strings.Contains(rendered, "Be careful") {
		t.Errorf("the request carries file contents:\n%s", rendered)
	}
	if !strings.Contains(rendered, "AGENTS.md") {
		t.Errorf("the request does not name the file:\n%s", rendered)
	}
}

func TestReadContextDegradesOutsideARepository(t *testing.T) {
	directory := t.TempDir()
	writeFile(t, directory, "README.md", "not a repository\n")

	got := ReadContext(context.Background(), directory)
	if got.Branch != "" || len(got.RecentCommitSubjects) != 0 {
		t.Errorf("a plain directory produced git facts: %+v", got)
	}
	if len(got.InstructionFiles) != 1 {
		t.Errorf("instruction files = %v", got.InstructionFiles)
	}
	if got := ReadContext(context.Background(), "  "); !got.IsEmpty() {
		t.Errorf("context = %+v, want empty", got)
	}
	if lines := (Context{}).Lines(); len(lines) != 0 {
		t.Errorf("lines = %v", lines)
	}
}
