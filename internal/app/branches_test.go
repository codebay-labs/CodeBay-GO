package app

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestBranchMeta(t *testing.T) {
	cases := []struct {
		name    string
		branch  protocol.GitBranch
		current bool
		want    string
	}{
		{"current wins", protocol.GitBranch{Name: "main", Ahead: 2}, true, "当前"},
		{"drift is drawn, not written", protocol.GitBranch{Name: "feat/x", Ahead: 2, Behind: 1}, false, ""},
		{"upstream gone", protocol.GitBranch{Name: "feat/x", UpstreamGone: true}, false, "上游已删除"},
		{"checked out elsewhere", protocol.GitBranch{Name: "feat/x", CheckedOutAt: "/tmp/wt"}, false, "已检出"},
		{"merged", protocol.GitBranch{Name: "feat/x", MergedIntoTarget: true}, false, "已合并"},
		{"remote stays quiet", protocol.GitBranch{Name: "origin/feat/x", Remote: true}, false, ""},
		{"still unmerged", protocol.GitBranch{Name: "feat/x"}, false, "未合并"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := branchMeta(tc.branch, tc.current); got != tc.want {
				t.Fatalf("branchMeta = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBranchImpactLines(t *testing.T) {
	merged := strings.Join(branchImpactLines(protocol.GitBranch{Name: "feat/x", Subject: "Add the thing"}, false), "\n")
	if !strings.Contains(merged, "分支：feat/x") || !strings.Contains(merged, "已全部进入") || !strings.Contains(merged, "Add the thing") {
		t.Fatalf("merged impact = %q", merged)
	}
	forced := strings.Join(branchImpactLines(protocol.GitBranch{Name: "feat/x"}, true), "\n")
	if !strings.Contains(forced, "全部进入") || !strings.Contains(forced, "还没有") {
		t.Fatalf("forced impact = %q", forced)
	}
}

func TestDockBranchFlows(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)

	state.createBranch(project, "feat/x")
	dockWait(t, "the new branch", func() bool {
		return dockGitOK(root, "show-ref", "--verify", "refs/heads/feat/x")
	})
	dockWaitPanels(t, state, project, root, "main")

	state.checkoutBranch(project, protocol.GitBranch{Name: "feat/x"})
	dockWait(t, "the checkout", func() bool {
		branch, ok := testCurrentBranch(t, state, root)
		return ok && branch == "feat/x"
	})
	dockWaitPanels(t, state, project, root, "feat/x")

	// A commit only this branch has makes git's safe delete refuse, so the plan
	// is made again with force and the confirmation says what that means.
	if err := os.WriteFile(filepath.Join(root, "feature.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dockGit(t, root, "add", "-A")
	dockGit(t, root, "commit", "-m", "feature work")
	state.checkoutBranch(project, protocol.GitBranch{Name: "main"})
	dockWait(t, "the checkout back to main", func() bool {
		branch, ok := testCurrentBranch(t, state, root)
		return ok && branch == "main"
	})
	dockWaitPanels(t, state, project, root, "main")

	state.askDeleteBranch(project, protocol.GitBranch{Name: "feat/x", Subject: "feature work"})
	dockWait(t, "the deletion confirmation", func() bool { return state.dockSt().confirm.open })
	confirm := state.dockSt().confirm
	if confirm.title != "删除分支？" || confirm.action != "确认删除" {
		t.Fatalf("confirmation = %+v", confirm)
	}
	if confirm.warning == "" {
		t.Fatal("an unmerged branch was confirmed without a warning")
	}
	state.applyDockConfirm()
	dockWait(t, "the branch to go", func() bool {
		return !dockGitOK(root, "show-ref", "--verify", "refs/heads/feat/x")
	})
}

// A remote row checks out as a local branch that tracks it, not as a detached
// HEAD at the remote tip.
func TestRemoteBranchChecksOutLocalTrackingBranch(t *testing.T) {
	root, project := dockTestRepo(t)
	dockGit(t, root, "remote", "add", "origin", root)
	dockGit(t, root, "update-ref", "refs/remotes/origin/feat/x", "HEAD")
	state := dockTestApp(t, project, root)

	state.checkoutBranch(project, protocol.GitBranch{Name: "origin/feat/x", Remote: true})
	dockWait(t, "the tracking checkout", func() bool {
		branch, ok := testCurrentBranch(t, state, root)
		return ok && branch == "feat/x"
	})
	if upstream := strings.TrimSpace(dockGit(t, root, "rev-parse", "--abbrev-ref", "feat/x@{upstream}")); upstream != "origin/feat/x" {
		t.Fatalf("upstream = %q, want origin/feat/x", upstream)
	}
}

func TestDockConfirmTokenExpiry(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	dockGit(t, root, "branch", "feat/expire")

	st := state.dockSt()
	st.confirm = dockConfirm{
		// A token the daemon never issued stands in for an expired or already
		// consumed confirmation; the daemon answers token_unknown and the UI
		// must ask for a fresh action without touching the repository.
		token: "stale-plan-token", writer: state.gitForProject(project), project: project,
		done: "已删除分支。", failure: "删除分支失败",
	}
	state.applyDockConfirm()
	dockWait(t, "the stale plan notice", func() bool {
		st := state.dockSt()
		return !st.busy && st.failed && strings.Contains(st.status, "失效")
	})
	if !dockGitOK(root, "show-ref", "--verify", "refs/heads/feat/expire") {
		t.Fatal("a stale plan deleted the branch anyway")
	}
}

// testCurrentBranch asks the daemon for the checked-out branch, mirroring what
// the UI reads after a checkout.
func testCurrentBranch(t *testing.T, a *App, dir string) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	branch, ok, err := a.git().CurrentBranch(ctx, dir)
	if err != nil {
		return "", false
	}
	return branch, ok
}

// TestDockFacesSmoke walks the two faces the way the user does, with the git
// facts seeded so the test does not race the background reads.
func TestDockFacesSmoke(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.panels[project.ID] = &panelData{
		loaded: true, root: root, branch: "main",
		worktrees: []protocol.GitWorktree{
			{Path: root, Branch: "main"},
			{Path: "/tmp/demo-wt", Branch: "feat/wt"},
		},
	}
	st := state.dockSt()
	st.branches[project.ID] = &branchPanel{loaded: true, branches: []protocol.GitBranch{
		{Name: "main", CheckedOutAt: root, MergedIntoTarget: true},
		{Name: "feat/x", Ahead: 2, Behind: 1, Upstream: "origin/feat/x"},
	}}

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	for _, want := range []string{"工作树", "main", "feat/wt"} {
		if !tt.HasText(want) {
			t.Fatalf("worktree face lacks %q; texts = %v", want, tt.Texts())
		}
	}
	// The header plus is the only new-worktree control now; its label is
	// accessible rather than drawn.
	if _, ok := tt.Find("新建工作树"); !ok {
		t.Fatalf("header plus lost its label; texts = %v", tt.Texts())
	}

	// The face picker is a menu; the test picks the face directly and checks
	// that the face renders, which is what this suite is about.
	state.dockSt().branchesOpen = true
	tt.Frame()
	if !state.dockSt().branchesOpen {
		t.Fatal("the branch sheet did not open")
	}
	// The drift arrows are drawn icons now, so the row reports its two counts
	// as their own labels rather than one string.
	for _, want := range []string{"分支", "feat/x", "当前", "2", "1", "新建分支", "快进 main", "Fetch"} {
		if !tt.HasText(want) {
			t.Fatalf("branch face lacks %q; texts = %v", want, tt.Texts())
		}
	}

	// The branch rows live in the sheet now, so the forms they open are driven
	// through their state: a stacked modal cannot take a synthetic click.
	state.dockSt().branchesOpen = false
	tt.Frame()

	st.renameOpen = true
	st.renameFrom = "feat/x"
	st.renameDraft = "feat/x"
	tt.Frame()
	if !tt.HasText("重命名分支") {
		t.Fatalf("rename form is missing: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if state.dockSt().renameOpen {
		t.Fatal("取消 did not close the rename form")
	}

	// The reusable confirmation draws the plan's Impact and closes on a choice.
	st.confirm = dockConfirm{
		open: true, title: "删除分支？", action: "确认删除",
		details: []string{"分支：feat/x"}, warning: "强制删除会失去分支名。",
	}
	tt.Frame()
	if !tt.HasText("删除分支？") || !tt.HasText("分支：feat/x") {
		t.Fatalf("confirmation is missing: %v", tt.Texts())
	}
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	if state.dockSt().confirm.open {
		t.Fatal("the confirmation stayed open")
	}

	// A project outside a repository says so on both faces.
	state.panels[project.ID] = &panelData{loaded: true}
	state.dockFace = 0
	tt.Frame()
	if !tt.HasText("不是 git 仓库。") {
		t.Fatalf("worktree face lacks the empty state: %v", tt.Texts())
	}
	state.dockSt().branchesOpen = true
	tt.Frame()
	if !tt.HasText("不是 git 仓库。") {
		t.Fatalf("branch sheet lacks the empty state: %v", tt.Texts())
	}
}

// TestRenderDockScreens draws the two faces for a visual check. It is opt-in:
// a normal test run has nothing to look at.
func TestRenderDockScreens(t *testing.T) {
	if os.Getenv("CODEBAY_RENDER") == "" {
		t.Skip("set CODEBAY_RENDER=1 to draw the dock screens")
	}
	root, project := dockTestRepo(t)
	dockGit(t, root, "branch", "feat/login")
	worktree := filepath.Join(t.TempDir(), "feat-wt")
	dockGit(t, root, "worktree", "add", "-b", "feat/wt", worktree, "HEAD")

	state := dockTestApp(t, project, root)
	state.panels[project.ID] = &panelData{}
	state.ShowDockFaceForRender(0)
	_ = ui.Render(state.View, 1280, 820, 2)
	time.Sleep(3 * time.Second)
	dockRenderPNG(t, "/tmp/codebay-go-worktrees.png", state)

	state.OpenBranchesForRender()
	_ = ui.Render(state.View, 1280, 820, 2)
	time.Sleep(3 * time.Second)
	dockRenderPNG(t, "/tmp/codebay-go-branches.png", state)

	st := state.dockSt()
	st.confirm = dockConfirm{
		open: true, title: "删除工作树？", action: "确认删除",
		details: []string{"路径：~/.worktrees/demo-feat-wt", "分支：feat/wt", "没有未提交的改动。"},
	}
	dockRenderPNG(t, "/tmp/codebay-go-dock-confirm.png", state)

	st.confirm = dockConfirm{}
	st.worktreeName, st.worktreeBranch, st.worktreeOpen = "feat-login", "feat/login", true
	state.ShowDockFaceForRender(0)
	dockRenderPNG(t, "/tmp/codebay-go-worktree-dialog.png", state)
}

func dockRenderPNG(t *testing.T, path string, state *App) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, ui.Render(state.View, 1280, 820, 2)); err != nil {
		t.Fatal(err)
	}
}

// TestCodeDockShowsAgent keeps the grouped Git list out of the editor.
func TestCodeDockShowsAgent(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.activeMode = workspace.Code
	second := projects.Project{ID: "second", Name: "second", Path: root + "-second"}
	state.workbench = &workbench{loaded: true, repos: []*wbRepo{
		{project: project, root: root, branch: "main", loaded: true,
			changes: []protocol.GitFileChange{{Path: "a.go", Area: protocol.GitAreaUnstaged, Kind: protocol.GitChangeModified}}},
		{project: second, root: second.Path, branch: "dev", loaded: true,
			changes: []protocol.GitFileChange{{Path: "b.go", Area: protocol.GitAreaStaged, Kind: protocol.GitChangeModified}}},
	}}
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	for _, absent := range []string{"辅助面板", "辅助信息 · 不替代主导航", "查找引用"} {
		if tt.HasText(absent) {
			t.Fatalf("code dock shows %q; texts = %v", absent, tt.Texts())
		}
	}
	if !tt.HasText("历史会话") || tt.HasText("展开 Agent 到全宽") || !tt.HasText("一张白纸，从哪儿下笔？") || tt.HasText("second") {
		t.Fatalf("unexpected editor dock: %v", tt.Texts())
	}
	// Exercise the remaining grouped changes view in the Git dock.
	state.activeMode = workspace.Git
	tt = ui.NewTester(func() { state.codeGitFace(state.panels[project.ID]) }, 480, 600)
	tt.Frame()
	if tt.HasText("a.go") {
		t.Fatal("groups must start collapsed")
	}
	head, ok := tt.Find(filepath.Base(root))
	if !ok {
		t.Fatalf("no group header; texts = %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: head.X + head.W/2, Y: head.Y + head.H/2})
	tt.Frame()
	row, ok := tt.Find("a.go")
	if !ok {
		t.Fatalf("expanding the group hid its file; texts = %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	dockWait(t, "the middle diff tab", func() bool {
		return state.diffActive != nil && state.diffActive.change.Path == "a.go"
	})
}

// TestDockFollowsFrontTab checks the dock serves each Activity Rail group's
// front tab -- Agent session dock in Agent mode, file history dock for a Git
// diff tab in Git mode -- and that a history row opens the commit's own patch.
func TestDockFollowsFrontTab(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.activeMode = workspace.Agent
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	tab := state.runs.OpenAgent(project.ID, root, "openCode", "OpenCode", "OpenCode")
	state.setActiveRun(tab.ID)
	tt.Frame()
	if !tt.HasText("本轮会话还没有改动。") {
		t.Fatalf("agent tab in front did not get the session dock: %v", tt.Texts())
	}
	if tt.HasText("提交辅助") {
		t.Fatalf("the commit assist face is still drawn: %v", tt.Texts())
	}

	state.switchMode(workspace.Git)
	state.openDiff(project, protocol.GitFileChange{Path: "README.md", Kind: protocol.GitChangeModified, Area: protocol.GitAreaUnstaged})
	dockWait(t, "the file history", func() bool {
		tt.Frame()
		return tt.HasText("init")
	})
	if !tt.HasText("文件历史") {
		t.Fatalf("diff tab in front did not get the history dock: %v", tt.Texts())
	}
	row, ok := tt.Find("init")
	if !ok {
		t.Fatalf("no history row; texts = %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	dockWait(t, "the commit patch", func() bool {
		tt.Frame()
		// Wait for the patch's own load: its post repaints the tab, and a
		// click still in flight would land on the frame before the repaint.
		return state.diffActive != nil && state.diffActive.commit != "" && !state.diffPending
	})
	// The history search filters on subject and body alike. A slow runner can
	// lose the click's focus to a frame still settling, so take the focus and
	// type until the field accepts it rather than trusting one click.
	dockWait(t, "the history search to filter", func() bool {
		if !tt.Focused("搜索提交") {
			if err := tt.Click("搜索提交"); err != nil {
				return false
			}
			tt.Frame()
		}
		if !tt.Focused("搜索提交") {
			return false
		}
		tt.Type("zzz-no-such-commit")
		tt.Frame()
		return tt.HasText("没有匹配的提交。") && !tt.HasText("init")
	})
	state.dockSt().histQuery = ""
	tt.Frame()
	if !tt.HasText("init") {
		t.Fatalf("clearing the search did not restore the history: %v", tt.Texts())
	}

	state.openPreview(project.ID, "README.md")
	tt.Frame()
	tt.Advance(paneSlideDuration)
	tt.Frame()
	// The modern Studio focuses the first opened file and collapses the Agent
	// split by default. Reveal it through the actual toolbar before checking
	// that the correct Code dock (not the now-hidden Git history) is rendered.
	if state.mode() != workspace.Code || state.readerActive == nil || state.readerActive.path != "README.md" || !state.editorCollapsed || tt.HasText("文件历史") {
		t.Fatalf("reader did not open the focused Code workspace: %v", tt.Texts())
	}
	if err := tt.Click("切换 Agent 侧边栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(paneSlideDuration)
	tt.Frame()
	if state.editorCollapsed || !tt.HasText("历史会话") || tt.HasText("文件历史") {
		t.Fatalf("reader tab in front did not get the code dock: %v", tt.Texts())
	}
	// History and expand controls share one row.
	head, ok := tt.Find("历史会话")
	shut, ok2 := tt.Find("展开 Agent 到全宽")
	if !ok || !ok2 {
		t.Fatalf("missing history or expand; texts = %v", tt.Texts())
	}
	if d := (head.Y + head.H/2) - (shut.Y + shut.H/2); d > 2 || d < -2 {
		t.Fatalf("history and expand sit on different rows: %v vs %v", head.Y, shut.Y)
	}
}

// TestCommitAndBranchTabs checks commits and branches open as middle tabs with
// their own dock: a commit shows its branch relation, a branch its commit log,
// and closing falls back like the other tab kinds.
func TestCommitAndBranchTabs(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.activeMode = workspace.Git
	state.openWorkbenchTab() // the rail's Git button opens the tab
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	page, err := state.gitForProject(project).Log(context.Background(), root, protocol.GitLogOptions{Limit: 1})
	if err != nil || len(page.Commits) == 0 {
		t.Fatalf("no seed commit: %v", err)
	}
	hash := page.Commits[0].Hash

	state.openCommitTab(project, hash)
	// The dock slides open from the workbench (which hides it); the headless
	// clock stands still unless advanced, so settle the 180ms slide first.
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	dockWait(t, "the commit tab's branch relation", func() bool {
		tt.Frame()
		return tt.HasText("分支关系") && tt.HasText("包含此提交的分支")
	})
	if state.frontKind() != "commit" {
		t.Fatalf("front = %q, want commit", state.frontKind())
	}

	state.openBranchTab(project, protocol.GitBranch{Name: "main"})
	dockWait(t, "the branch tab's log", func() bool {
		tt.Frame()
		return tt.HasText("提交记录") && tt.HasText("init")
	})
	if state.frontKind() != "branch" {
		t.Fatalf("front = %q, want branch", state.frontKind())
	}
	row, ok := tt.Find("init")
	if !ok {
		t.Fatalf("no commit row; texts = %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	dockWait(t, "the commit tab from a log row", func() bool {
		return state.frontKind() == "commit"
	})

	state.closeFrontTab() // ⌘W closes the commit tab, not the session behind it
	tt.Frame()
	if state.frontKind() != "branch" || !tt.HasText("提交记录") {
		t.Fatalf("closing the commit tab did not fall back to the branch: %q", state.frontKind())
	}
	state.closeFrontTab()
	tt.Frame()
	if state.frontKind() != "workbench" {
		t.Fatalf("closing every git tab did not fall back to the workbench: %q", state.frontKind())
	}
	state.closeFrontTab() // ⌘W closes the workbench tab like any other
	tt.Frame()
	if state.frontKind() != "" || !tt.HasText("打开 Git 工作台") {
		t.Fatalf("⌘W on the workbench left front = %q without the empty page", state.frontKind())
	}
	state.openWorkbenchTab()
	tt.Frame()
	if state.frontKind() != "workbench" {
		t.Fatalf("reopening the workbench left front = %q", state.frontKind())
	}
}

// TestMultiRepoSameBranchNameIndependentTabsAndCheckout keeps same-name branch
// tabs independent when discovered sub-repositories share a parent project ID.
func TestMultiRepoSameBranchNameIndependentTabsAndCheckout(t *testing.T) {
	base := t.TempDir()
	pathA := filepath.Join(base, "service-a")
	pathB := filepath.Join(base, "service-b")
	for _, dir := range []string{pathA, pathB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	repoA := &wbRepo{
		project: projects.Project{ID: "ws-1", Name: "service-a", Path: pathA},
		root:    pathA,
		branch:  "main",
		loaded:  true,
	}
	repoB := &wbRepo{
		project: projects.Project{ID: "ws-1", Name: "service-b", Path: pathB},
		root:    pathB,
		branch:  "feat/login",
		loaded:  true,
	}
	a := &App{
		palette: Light(),
		panels:  map[string]*panelData{},
		workbench: &workbench{
			loaded:   true,
			allRepos: []*wbRepo{repoA, repoB},
			repos:    []*wbRepo{repoA, repoB},
		},
	}
	// Simulate service-a having just checked out main while service-b stays on
	// its own branch; panels only know the workspace group's shared branch.
	a.panelsFor("ws-1").branch = "main"

	a.openBranchTab(repoA.project, protocol.GitBranch{Name: "main"})
	a.openBranchTab(repoB.project, protocol.GitBranch{Name: "main"})
	dockWait(t, "the branch tab loads", func() bool {
		return len(a.branchTabs) == 2 && !a.branchTabs[0].loading && !a.branchTabs[1].loading
	})
	if len(a.branchTabs) != 2 {
		t.Fatalf("branch tabs = %d, want 2 independent tabs", len(a.branchTabs))
	}
	if a.branchActive == nil || a.branchActive.project.Path != repoB.project.Path {
		t.Fatalf("active branch tab = %+v, want service-b", a.branchActive)
	}
	if got := a.projectCurrentBranch(repoA.project); got != "main" {
		t.Fatalf("service-a current branch = %q, want main", got)
	}
	if got := a.projectCurrentBranch(repoB.project); got != "feat/login" {
		t.Fatalf("service-b current branch = %q, want feat/login", got)
	}

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		a.branchTabView()
	}, 900, 600)
	tt.Frame()
	tt.Frame()
	checkoutLabel := tr("检出", "Check out")
	if _, ok := tt.Find(checkoutLabel); !ok {
		t.Fatalf("checkout button missing; texts = %v", tt.Texts())
	}
	found := false
	for _, info := range tt.AccessAll() {
		if info.Name == checkoutLabel {
			found = true
			if info.Disabled {
				t.Fatal("service-b's main tab disabled checkout because service-a is on main")
			}
		}
	}
	if !found {
		t.Fatalf("checkout button not accessible; access = %+v", tt.AccessAll())
	}
}

// TestWorkbenchIsATab checks the compact Git workbench uses the tab strip
// only when detail tabs exist. Its chip switches back, its cross closes it,
// and the empty page reopens it without replacing the repository state.
func TestWorkbenchIsATab(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.activeMode = workspace.Git
	state.openWorkbenchTab()
	workbench := state.workbench
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	if state.frontKind() != "workbench" || !tt.HasText("变更") ||
		!tt.HasText("提交历史") || !tt.HasText("分支") || tt.HasText("工作台标签页") {
		t.Fatalf("standalone workbench must use compact navigation: front=%q texts=%v", state.frontKind(), tt.Texts())
	}

	page, err := state.gitForProject(project).Log(context.Background(), root, protocol.GitLogOptions{Limit: 1})
	if err != nil || len(page.Commits) == 0 {
		t.Fatalf("no seed commit: %v", err)
	}
	state.openCommitTab(project, page.Commits[0].Hash)
	tt.Frame()
	if state.frontKind() != "commit" {
		t.Fatalf("front = %q, want commit", state.frontKind())
	}
	// The detail tab reveals the actual Git tab strip; find its current
	// bounds, not a stale coordinate from the collapsed single-tab view.
	if err := tt.Click("工作台标签页"); err != nil {
		t.Fatalf("detail tab missing workbench chip: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if state.frontKind() != "workbench" || state.workbench != workbench {
		t.Fatalf("clicking the workbench chip left front = %q", state.frontKind())
	}
	if err := tt.Click("关闭工作台"); err != nil {
		t.Fatalf("close workbench chip: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if state.frontKind() != "commit" || state.workbenchOpen || state.commitActive == nil {
		t.Fatalf("closing workbench must preserve its sibling commit, front=%q", state.frontKind())
	}
	state.closeCommitTab(state.commitActive)
	tt.Frame()
	if state.frontKind() != "" || !tt.HasText("Git 工作台已关闭") {
		t.Fatalf("closing last detail left front = %q without the empty page", state.frontKind())
	}
	if err := tt.Click("打开 Git 工作台"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.frontKind() != "workbench" || state.workbench != workbench || tt.HasText("工作台标签页") {
		t.Fatalf("the empty page button failed to restore compact workbench, front=%q", state.frontKind())
	}
	// The standalone workspace must still support the existing close shortcut,
	// even though it no longer renders a redundant tab cross by default.
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if state.frontKind() != "" || !tt.HasText("Git 工作台已关闭") {
		t.Fatalf("closing standalone workbench by shortcut failed, front=%q", state.frontKind())
	}
}

// TestWorkbenchTabNeverJumpsAheadOfSessions verifies Activity Rail group
// isolation: Agent mode's strip shows only session tabs; Git shows only its
// compact workbench navigation, then restores the original session through
// the Studio workbench entry.
func TestWorkbenchTabNeverJumpsAheadOfSessions(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "顺序探针会话")
	state.setActiveRun(tab.ID)
	state.openWorkbenchTab()
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	if _, ok := tt.Find("顺序探针会话"); !ok {
		t.Fatalf("session tab missing from Agent strip; texts = %v", tt.Texts())
	}
	if _, ok := tt.Find("工作台标签页"); ok {
		t.Fatal("Git workbench chip leaked into Agent strip")
	}

	state.switchMode(workspace.Git)
	tt.Frame()
	if state.frontKind() != "workbench" || !tt.HasText("变更") || !tt.HasText("提交历史") || !tt.HasText("分支") || tt.HasText("工作台标签页") {
		t.Fatalf("Git compact workbench missing or redundant chip visible; texts = %v", tt.Texts())
	}
	if _, ok := tt.Find("顺序探针会话"); ok {
		t.Fatal("Agent session tab leaked into Git workspace")
	}
	if err := tt.Click("工作台"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.mode() != workspace.Code || state.activeTab != tab.ID || state.runs.Get(tab.ID) != tab || !tt.HasText("顺序探针会话") || tt.HasText("工作台标签页") {
		t.Fatalf("returning to Studio workbench lost or reordered the active session; texts = %v", tt.Texts())
	}
}
