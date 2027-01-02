package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func initRepoWithBareRemote(t *testing.T, workspaceDir, name string) (repoDir, bareDir string) {
	t.Helper()
	bareDir = filepath.Join(t.TempDir(), name+".git")
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dockGit(t, bareDir, "init", "--bare", "-b", "main")

	repoDir = filepath.Join(workspaceDir, name)
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dockGit(t, repoDir, "init", "-b", "main")
	dockGit(t, repoDir, "config", "user.name", "IDEA Test")
	dockGit(t, repoDir, "config", "user.email", "idea@test.local")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dockGit(t, repoDir, "add", "README.md")
	dockGit(t, repoDir, "commit", "-m", "init "+name)
	dockGit(t, repoDir, "remote", "add", "origin", bareDir)
	dockGit(t, repoDir, "push", "-u", "origin", "main")
	return repoDir, bareDir
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestMultiRepoCommitAndPushDialog verifies the end-to-end IDEA multi-repo
// flow: discovering child repos, staging in both, Commit and Push opening the
// 3-column Push Commits modal with both repos, and pushing to both bare remotes.
func TestMultiRepoCommitAndPushDialog(t *testing.T) {
	wsDir := t.TempDir()
	repoA, bareA := initRepoWithBareRemote(t, wsDir, "svc-a")
	repoB, bareB := initRepoWithBareRemote(t, wsDir, "svc-b")

	// Modify and stage one file in each repository.
	if err := os.WriteFile(filepath.Join(repoA, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dockGit(t, repoA, "add", "a.go")
	if err := os.WriteFile(filepath.Join(repoB, "b.go"), []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dockGit(t, repoB, "add", "b.go")

	project := projects.Project{ID: "ws-1", Name: "MultiWS", Path: wsDir}
	state := New()
	state.palette = Light()
	state.projectList = []projects.Project{project}
	state.activeProject = project.ID
	state.activeMode = workspace.Git
	state.openWorkbenchTab()

	tt := ui.NewTester(state.View, 1360, 860)
	dockWait(t, "multi-repo workbench discovery", func() bool {
		tt.Frame()
		// The repo headers come from the merged log, which loads after the
		// repos themselves; the tree is empty until its first frame shows it.
		return state.workbench != nil && state.workbench.loaded && len(state.workbench.repos) == 2 &&
			tt.HasText("svc-a") && tt.HasText("svc-b")
	})

	if !tt.HasText("svc-a") || !tt.HasText("svc-b") {
		t.Fatalf("multi-repo commit tree missing repos; texts = %v", tt.Texts())
	}

	// Commit and Push across both repos simultaneously.
	state.workbench.draft = "feat: coordinated multi-repo update"
	state.wbCommit(true)

	dockWait(t, "multi-repo commit and push dialog open", func() bool {
		tt.Frame()
		// The commit finishes on a worker goroutine: the state can flip to the
		// loaded push dialog after this frame rendered, so wait for a frame that
		// actually shows the dialog rather than trusting the state alone.
		return tt.HasText("推送提交") && state.workbench.push != nil && len(state.workbench.push.entries) == 2 &&
			!state.workbench.push.entries[0].loading && !state.workbench.push.entries[1].loading
	})

	if !tt.HasText("推送提交") {
		t.Fatalf("push dialog did not render; texts = %v", tt.Texts())
	}
	for _, entry := range state.workbench.push.entries {
		if !entry.checked {
			t.Fatalf("expected repo %s to be pre-checked after Commit & Push", entry.repo.displayName())
		}
		if len(entry.commits) != 1 {
			t.Fatalf("repo %s outgoing commits = %d, want 1", entry.repo.displayName(), len(entry.commits))
		}
	}

	// Execute Push across both repos and verify bare remotes received the commit.
	state.wbExecutePush(state.workbench.push)
	dockWait(t, "multi-repo push finish", func() bool {
		tt.Frame()
		return state.workbench.push == nil && !state.workbench.busy
	})

	if got := gitOutput(t, bareA, "log", "-1", "--format=%s", "main"); got != "feat: coordinated multi-repo update" {
		t.Fatalf("bareA HEAD = %q, want coordinated commit", got)
	}
	if got := gitOutput(t, bareB, "log", "-1", "--format=%s", "main"); got != "feat: coordinated multi-repo update" {
		t.Fatalf("bareB HEAD = %q, want coordinated commit", got)
	}
}

// TestPreviewDiffAndFileChain verifies IDEA Preview Diff and prev/next file stepping.
func TestPreviewDiffAndFileChain(t *testing.T) {
	wsDir := t.TempDir()
	repoA, _ := initRepoWithBareRemote(t, wsDir, "app-a")
	if err := os.WriteFile(filepath.Join(repoA, "README.md"), []byte("changed A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoA, "extra.txt"), []byte("line 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	project := projects.Project{ID: "p-preview", Name: "app-a", Path: repoA}
	state := New()
	state.palette = Light()
	state.projectList = []projects.Project{project}
	state.activeProject = project.ID
	state.activeMode = workspace.Git
	state.openWorkbenchTab()

	tt := ui.NewTester(state.View, 1360, 860)
	dockWait(t, "workbench loaded", func() bool {
		tt.Frame()
		return state.workbench != nil && state.workbench.loaded && len(state.workbench.repos) == 1
	})

	repo := state.workbench.repos[0]
	if len(repo.changes) < 2 {
		t.Fatalf("expected >=2 changes, got %d", len(repo.changes))
	}
	state.openWBPreviewDiff(repo.project, repo.changes[0])
	dockWait(t, "preview diff loaded", func() bool {
		tt.Frame()
		return state.workbench.mainView == wbViewPreviewDiff && state.diff != nil
	})
	if len(state.diffChain) < 2 {
		t.Fatalf("diffChain = %d, want >=2", len(state.diffChain))
	}
	firstTitle := state.diffTitle
	state.stepDiffChain(1)
	if state.diffTitle == firstTitle {
		t.Fatalf("stepDiffChain(1) kept same file %q", firstTitle)
	}
}

// TestWideGitLogAndUpdateModal verifies the 3-column IDEA Git Log, Update Project
// dialog, and Stash manager view render cleanly without panics.
func TestWideGitLogAndUpdateModal(t *testing.T) {
	wsDir := t.TempDir()
	_, _ = initRepoWithBareRemote(t, wsDir, "repo-one")
	_, _ = initRepoWithBareRemote(t, wsDir, "repo-two")

	project := projects.Project{ID: "ws-log", Name: "LogWS", Path: wsDir}
	state := New()
	state.palette = Light()
	state.projectList = []projects.Project{project}
	state.activeProject = project.ID
	state.activeMode = workspace.Git
	state.openWorkbenchTab()

	tt := ui.NewTester(state.View, 1360, 860)
	dockWait(t, "multi-repo log loaded", func() bool {
		tt.Frame()
		return state.workbench != nil && state.workbench.log != nil && state.workbench.log.loaded && len(state.workbench.log.entries) >= 2
	})
	tt.Frame()

	if err := tt.Click("提交历史"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasText("init repo-one") || !tt.HasText("init repo-two") {
		t.Fatalf("aggregated multi-repo log missing commits; texts = %v", tt.Texts())
	}

	// Open Update Project dialog.
	state.openWBUpdateModal()
	tt.Frame()
	if !tt.HasText("更新项目") {
		t.Fatalf("Update Project dialog missing; texts = %v", tt.Texts())
	}
	state.workbench.update.open = false
	state.workbench.update = nil

	// Switch to Stash view.
	state.workbench.mainView = wbViewStash
	tt.Frame()
	if !tt.HasText("贮藏管理") {
		t.Fatalf("Stash manager view missing; texts = %v", tt.Texts())
	}
}

// TestWorkbenchClosesWhenSwitchingActivityMode verifies that leaving Git mode
// on the activity rail hides the Git workbench group completely and shows the
// target mode's own front tab, while returning to Git restores the workbench.
func TestWorkbenchClosesWhenSwitchingActivityMode(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	tab := state.runs.OpenAgent(project.ID, root, "openCode", "OpenCode", "会话 A")
	state.setActiveRun(tab.ID)

	state.switchMode(workspace.Git)
	if !state.workbenchOpen || state.frontKind() != "workbench" {
		t.Fatalf("entering Git mode: workbenchOpen=%v front=%q", state.workbenchOpen, state.frontKind())
	}

	state.switchMode(workspace.Agent)
	if state.frontKind() != "run" {
		t.Fatalf("leaving Git mode for Agent: front=%q, want run", state.frontKind())
	}

	state.switchMode(workspace.Git)
	if !state.workbenchOpen || state.frontKind() != "workbench" {
		t.Fatalf("returning to Git mode: workbenchOpen=%v front=%q", state.workbenchOpen, state.frontKind())
	}

	state.switchMode(workspace.Code)
	if state.frontKind() == "workbench" {
		t.Fatalf("leaving Git mode for Code still showed workbench: front=%q", state.frontKind())
	}
}

// TestCommitTreeUniformIndent verifies the tree disclosure chevrons and rows
// step strictly by wbTreeIndentStep per nesting level across Group -> Repo -> Dir -> File.
func TestCommitTreeUniformIndent(t *testing.T) {
	if wbTreePad(1)-wbTreePad(0) != wbTreeIndentStep ||
		wbTreePad(2)-wbTreePad(1) != wbTreeIndentStep ||
		wbTreePad(3)-wbTreePad(2) != wbTreeIndentStep {
		t.Fatalf("non-uniform tree indent: %v %v %v %v", wbTreePad(0), wbTreePad(1), wbTreePad(2), wbTreePad(3))
	}
	state := New()
	state.palette = Light()
	p := projects.Project{ID: "ws", Name: "WS", Path: t.TempDir()}
	r := projects.Project{ID: "ws", Name: "xddoc", Path: filepath.Join(p.Path, "xddoc")}
	state.projectList = []projects.Project{p}
	state.activeProject = p.ID
	state.workbench = &workbench{
		loaded:   true,
		treeMode: true,
		repos: []*wbRepo{
			{
				project: r,
				root:    r.Path,
				branch:  "main",
				loaded:  true,
				changes: []protocol.GitFileChange{
					{Path: "assets/2026-Q4/doc.md", Kind: protocol.GitChangeUntracked, Area: protocol.GitAreaUntracked},
					{Path: "README.md", Kind: protocol.GitChangeModified, Area: protocol.GitAreaUnstaged},
				},
			},
		},
	}
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(300)).Children(func() {
			state.wbCommitTree()
		})
	}, 300, 400)
	tt.Frame()
	group, ok0 := tt.Find("xddoc")
	dir, ok2 := tt.Find("assets/2026-Q4/")
	file, ok3 := tt.Find("doc.md")
	if !ok0 || !ok2 || !ok3 {
		t.Fatalf("missing tree nodes; texts = %v", tt.Texts())
	}
	if !(group.X < dir.X && dir.X < file.X) {
		t.Fatalf("tree text X not strictly increasing: group=%.1f dir=%.1f file=%.1f", group.X, dir.X, file.X)
	}
}

// TestGitLogListScrollsAndKeepsFooterVisible proves the middle Git Log list
// and left branches tree constrain themselves to the full app viewport
// (keeping the footer visible) and actually scroll on wheel/touchpad events.
func TestGitLogListScrollsAndKeepsFooterVisible(t *testing.T) {
	state := New()
	state.palette = Light()
	p := projects.Project{ID: "ws", Name: "WS", Path: t.TempDir()}
	repo := &wbRepo{project: p, root: p.Path, branch: "main", loaded: true}
	state.projectList = []projects.Project{p}
	state.activeProject = p.ID

	entries := make([]wbLogEntry, 80)
	for i := range entries {
		entries[i] = wbLogEntry{
			repo: repo,
			commit: protocol.GitCommit{
				Hash:       strings.Repeat("a", 36) + string(rune('a'+(i/26))) + string(rune('a'+(i%26))) + "00",
				Subject:    "commit-item-" + string(rune('0'+(i/10))) + string(rune('0'+(i%10))),
				AuthorName: "tester",
			},
		}
	}
	branches := make([]protocol.GitBranch, 60)
	for i := range branches {
		branches[i] = protocol.GitBranch{
			Name:   "origin/feature-branch-" + string(rune('0'+(i/10))) + string(rune('0'+(i%10))),
			Remote: true,
		}
	}
	state.workbench = &workbench{
		loaded: true,
		repos:  []*wbRepo{repo},
		log: &wbLog{
			repo:         p.Path,
			repoKey:      repo.key(),
			multi:        true,
			loaded:       true,
			entries:      entries,
			branches:     branches,
			selected:     0,
			showBranches: true,
			showDetails:  true,
		},
	}
	// Seed the workbench before switching modes or opening its tab:
	// ensureModeState opens the tab and ensureWorkbench would otherwise start
	// a real background scan that repaints and overwrites this fixture.
	state.switchMode(workspace.Git)
	state.openWorkbenchTab()

	const winW, winH = 1280, 620
	tt := ui.NewTester(state.View, winW, winH)
	tt.Frame()

	footer, ok := tt.Find("已加载 80 条提交")
	if !ok {
		t.Fatalf("footer missing; texts = %v", tt.Texts())
	}
	if footer.Y+footer.H > winH+1 {
		t.Fatalf("footer pushed off-screen: Y=%.1f H=%.1f winH=%d", footer.Y, footer.H, winH)
	}

	first0, last0 := state.workbench.log.listState.Visible()
	if first0 != 0 || last0 <= 0 {
		t.Fatalf("unexpected initial visible range: [%d,%d]", first0, last0)
	}
	row1, ok := tt.Find("commit-item-01")
	if !ok {
		t.Fatalf("commit-item-01 missing; texts = %v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: row1.X + 40, Y: row1.Y + 10})
	tt.Scroll(ui.Point{X: row1.X + 40, Y: row1.Y + 10}, 0, 400)
	tt.Frame()
	first1, last1 := state.workbench.log.listState.Visible()
	if first1 <= first0 || last1 <= last0 {
		t.Fatalf("commit list did not scroll: before=[%d,%d] after=[%d,%d]", first0, last0, first1, last1)
	}
	if _, ok := tt.Find("commit-item-01"); ok {
		t.Fatalf("commit-item-01 still visible after scrolling down 400px")
	}

	// Verify the left Branches tree scrolls too.
	br0, ok := tt.Find("origin/feature-branch-00")
	if !ok {
		t.Fatalf("origin/feature-branch-00 missing")
	}
	brBeforeY := br0.Y
	tt.MoveTo(ui.Point{X: br0.X + 20, Y: br0.Y + 40})
	tt.Scroll(ui.Point{X: br0.X + 20, Y: br0.Y + 40}, 0, 300)
	tt.Frame()
	if brAfter, ok := tt.Find("origin/feature-branch-00"); ok && brAfter.Y >= brBeforeY {
		t.Fatalf("branches tree did not scroll: stayed at Y=%.1f (before %.1f)", brAfter.Y, brBeforeY)
	}
}

// TestGitLogFilterMenusOpenOnLeftClick verifies that all Git Log filter buttons
// (Repo, Author, Date, Log Options) open their popover menus on a primary left
// click (PopoverMenuButton), not only on right-click.
func TestGitLogFilterMenusOpenOnLeftClick(t *testing.T) {
	state := New()
	state.palette = Light()
	p := projects.Project{ID: "ws", Name: "WS", Path: t.TempDir()}
	r1 := &wbRepo{project: projects.Project{ID: "ws", Name: "repo-a", Path: filepath.Join(p.Path, "repo-a")}, root: filepath.Join(p.Path, "repo-a"), branch: "main", loaded: true}
	r2 := &wbRepo{project: projects.Project{ID: "ws", Name: "repo-b", Path: filepath.Join(p.Path, "repo-b")}, root: filepath.Join(p.Path, "repo-b"), branch: "main", loaded: true}
	state.projectList = []projects.Project{p}
	state.activeProject = p.ID
	// Seed the workbench before switching modes or opening its tab:
	// ensureModeState opens the tab and ensureWorkbench would otherwise start
	// a real background scan that repaints and overwrites this fixture.
	state.workbench = &workbench{
		loaded: true,
		repos:  []*wbRepo{r1, r2},
		log: &wbLog{
			multi:  true,
			loaded: true,
			entries: []wbLogEntry{
				{repo: r1, commit: protocol.GitCommit{Hash: "1111111", Subject: "init", AuthorName: "Alice"}},
			},
			showBranches: true,
			showDetails:  true,
		},
	}
	state.switchMode(workspace.Git)
	state.openWorkbenchTab()

	tt := ui.NewTester(state.View, 1280, 720)
	tt.Frame()

	checks := []struct {
		button string
		expect string
	}{
		{"仓库: 全部 (2) ▾", "全部仓库 (2)"},
		{"作者 ▾", "全部作者"},
		{"日期 ▾", "近 7 天"},
		{"日志选项", "隐藏 Merge 提交"},
	}
	menuOpen := func() bool {
		for _, node := range tt.AccessAll() {
			if node.Role == ui.RoleMenu {
				return true
			}
		}
		return false
	}
	for _, tc := range checks {
		if err := tt.Click(tc.button); err != nil {
			t.Fatalf("clicking %q failed: %v", tc.button, err)
		}
		tt.Frame()
		if !menuOpen() || !tt.HasText(tc.expect) {
			t.Fatalf("left-clicking %q did not open popover menu containing %q; texts = %v", tc.button, tc.expect, tt.Texts())
		}
		// Tester.CloseMenu only closes native system menus; a drawn menu is
		// dismissed like a user does, with Escape.
		tt.Key(0, ui.KeyEscape)
		tt.Advance(220 * time.Millisecond)
		if menuOpen() {
			t.Fatalf("Escape did not close the popover opened by %q", tc.button)
		}
	}
}

func TestGitLogClickSelectsCommitAndInlineDiff(t *testing.T) {
	root, p := dockTestRepo(t)
	old := strings.TrimSpace(dockGit(t, root, "rev-parse", "HEAD"))
	if err := os.WriteFile(filepath.Join(root, "next.txt"), []byte("new\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dockGit(t, root, "add", "next.txt")
	dockGit(t, root, "commit", "-m", "newer")
	head := strings.TrimSpace(dockGit(t, root, "rev-parse", "HEAD"))
	for _, multi := range []bool{true, false} {
		name := "single"
		if multi {
			name = "all"
		}
		t.Run(name, func(t *testing.T) {
			state := New()
			state.palette = Light()
			state.projectList = []projects.Project{p}
			state.activeProject = p.ID
			repo := &wbRepo{project: p, root: root, branch: "main", loaded: true}
			log := &wbLog{multi: multi, loaded: true, selected: 0, showDetails: true, showBranches: true, graphWidth: 32, entries: []wbLogEntry{
				{repo: repo, commit: protocol.GitCommit{Hash: head, Subject: "newer"}},
				{repo: repo, commit: protocol.GitCommit{Hash: old, Subject: "older", Refs: []string{"feature/example"}, AuthorName: "author-two"}},
			}}
			if !multi {
				log.repo = root
				log.repoKey = repo.key()
			}
			state.workbench = &workbench{loaded: true, repos: []*wbRepo{repo}, log: log, detailsWidth: 320}
			state.switchMode(workspace.Git)
			state.openWorkbenchTab()
			tt := ui.NewTester(state.View, 1360, 830)
			tt.Frame()
			for _, step := range []struct {
				label string
				index int
				path  string
			}{{"older", 1, "README.md"}, {"newer", 0, "next.txt"}, {"feature/example", 1, "README.md"}} {
				if err := tt.Click(step.label); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				hash := log.entries[step.index].commit.Hash
				if log.selected != step.index || log.detail == nil || log.detail.hash != hash {
					t.Fatalf("clicked %q selected=%d detail=%+v", step.label, log.selected, log.detail)
				}
				waitForCondition(t, tt, func() bool {
					return log.detail.inlineDiff != nil && log.detail.inlinePath == step.path && tt.HasText(wbShortHash(hash)) && tt.HasText(step.path)
				}, "commit files and inline diff")
			}
			if state.commitActive != nil {
				t.Fatal("single click opened a commit tab")
			}
			tab := state.commitTabFor(p, old)
			tab.meta = &log.entries[1].commit
			author, ok := tt.Find("author-two")
			if !ok {
				t.Fatal("missing author cell")
			}
			tt.ClickCount(ui.Point{X: author.X + 5, Y: author.Y + author.H/2}, 2)
			tt.Frame()
			if state.commitActive != tab {
				t.Fatal("double click did not open the selected commit")
			}
		})
	}
}
