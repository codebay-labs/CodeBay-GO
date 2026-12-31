package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// dockTestRepo makes a repository with one commit on main. Every write lands
// in the temp directory, never in a checkout someone is working in.
func dockTestRepo(t *testing.T) (string, projects.Project) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dockGit(t, root, "init", "-b", "main")
	dockGit(t, root, "config", "user.email", "dock@example.com")
	dockGit(t, root, "config", "user.name", "Dock Test")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dockGit(t, root, "add", "-A")
	dockGit(t, root, "commit", "-m", "init")
	return root, projects.Project{ID: "dock-project", Name: "demo", Path: root}
}

func dockGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return string(output)
}

func dockGitOK(dir string, args ...string) bool {
	command := exec.Command("git", args...)
	command.Dir = dir
	return command.Run() == nil
}

// dockTestApp is an App with one project and its git facts already read.
func dockTestApp(t *testing.T, project projects.Project, root string) *App {
	t.Helper()
	state := &App{
		palette:       Light(),
		appearance:    "system",
		sessions:      map[string][]agentsession.AgentSession{},
		expanded:      map[string]bool{},
		loading:       map[string]bool{},
		panels:        map[string]*panelData{},
		railWidth:     railWidth,
		projectList:   []projects.Project{project},
		activeProject: project.ID,
	}
	state.runs = NewSessions(state.post, state.terminalOptions)
	state.panels[project.ID] = &panelData{loaded: true, root: root, branch: "main"}
	return state
}

// dockWait polls cond until it holds or the test gives up.
func dockWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// dockWaitPanels waits for a write to finish and the re-read it starts. The
// refresh is stale-while-revalidate, so the facts waited for must be the
// post-write ones: the old panel keeps showing until the fresh load swaps.
func dockWaitPanels(t *testing.T, state *App, project projects.Project, root, branch string) {
	t.Helper()
	dockWait(t, "the dock to re-read "+branch, func() bool {
		data := state.panelsFor(project.ID)
		// dockBegin refuses the next write while one runs, so a caller that
		// starts another action has to know this one ended first.
		return !state.dockSt().busy && !data.loading && data.loaded && data.root == root && data.branch == branch
	})
}

func TestWorktreePathNaming(t *testing.T) {
	root := filepath.Join(t.TempDir(), "CodeBay")
	want := filepath.Join(filepath.Dir(root), ".worktrees", "CodeBay-feat-login")
	if got := worktreePath(root, "feat/login"); got != want {
		t.Fatalf("worktreePath = %q, want %q", got, want)
	}
	if err := os.MkdirAll(want, 0o755); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(filepath.Dir(root), ".worktrees", "CodeBay-feat-login-2")
	if got := (&App{}).availableWorktreePath("", root, "feat/login"); got != second {
		t.Fatalf("availableWorktreePath = %q, want %q", got, second)
	}
}

func TestWorktreeImpactLines(t *testing.T) {
	lines := strings.Join(worktreeImpactLines(dockImpact(2, 1, 0, "feat/wt")), "\n")
	for _, want := range []string{"路径：", "分支：feat/wt", "未提交：3 个文件"} {
		if !strings.Contains(lines, want) {
			t.Fatalf("impact lines %q lack %q", lines, want)
		}
	}
	clean := strings.Join(worktreeImpactLines(dockImpact(0, 0, 0, "")), "\n")
	if !strings.Contains(clean, "没有未提交的改动") || !strings.Contains(clean, "游离 HEAD") {
		t.Fatalf("clean impact lines = %q", clean)
	}
}

// dockImpact builds the counts a removal plan would report.
func dockImpact(tracked, untracked, conflicted int, branch string) protocol.GitImpact {
	return protocol.GitImpact{
		Tracked: tracked, Untracked: untracked, Conflicted: conflicted,
		WorktreePath: "/tmp/demo", WorktreeBranch: branch,
	}
}

func TestDockWorktreeAddAndRemove(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)

	state.createWorktree(project, "feature", "feat/feature")
	path := filepath.Join(filepath.Dir(root), ".worktrees", filepath.Base(root)+"-feature")
	dockWait(t, "the new worktree", func() bool { return !(&App{}).pathTaken("", path) })
	dockWait(t, "the add to finish", func() bool {
		st := state.dockSt()
		return !st.busy && !st.failed && strings.Contains(st.status, "已新建工作树")
	})
	dockWaitPanels(t, state, project, root, "main")
	if !dockGitOK(root, "show-ref", "--verify", "refs/heads/feat/feature") {
		t.Fatal("the add did not create the branch")
	}
	// The re-read ships the worktree list; the old panel shows none until it
	// swaps, so wait for the post-write fact itself.
	dockWait(t, "the worktree list", func() bool {
		return len(state.panelsFor(project.ID).worktrees) == 2
	})

	// A dirty worktree is planned again with force, and the confirmation says so.
	dirty := filepath.Join(path, "dirty.txt")
	if err := os.WriteFile(dirty, []byte("scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state.askRemoveWorktree(project, path)
	dockWait(t, "the removal confirmation", func() bool { return state.dockSt().confirm.open })
	confirm := state.dockSt().confirm
	if confirm.title != "删除工作树？" {
		t.Fatalf("confirmation title = %q", confirm.title)
	}
	if details := strings.Join(confirm.details, "\n"); !strings.Contains(details, "未提交") {
		t.Fatalf("confirmation details = %q", details)
	}
	if confirm.warning == "" {
		t.Fatal("a dirty worktree was confirmed without a warning")
	}

	state.applyDockConfirm()
	dockWait(t, "the worktree to go", func() bool { return !(&App{}).pathTaken("", path) })
	dockWait(t, "the removal to finish", func() bool {
		st := state.dockSt()
		return !st.busy && !st.failed && strings.Contains(st.status, "已删除工作树")
	})
	if list := dockGit(t, root, "worktree", "list", "--porcelain"); strings.Contains(list, path) {
		t.Fatalf("worktree still registered:\n%s", list)
	}
	dockWaitPanels(t, state, project, root, "main")

	// The main checkout is the project itself, so it is refused before a plan.
	state.askRemoveWorktree(project, root)
	dockWait(t, "the main-worktree refusal", func() bool {
		st := state.dockSt()
		return st.failed && strings.Contains(st.status, "主工作树")
	})
}
