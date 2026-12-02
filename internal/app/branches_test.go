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

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
)

func TestBranchMeta(t *testing.T) {
	cases := []struct {
		name    string
		branch  gitread.Branch
		current bool
		want    string
	}{
		{"current wins", gitread.Branch{Name: "main", Ahead: 2}, true, "当前"},
		{"drift is drawn, not written", gitread.Branch{Name: "feat/x", Ahead: 2, Behind: 1}, false, ""},
		{"upstream gone", gitread.Branch{Name: "feat/x", UpstreamGone: true}, false, "上游已删除"},
		{"checked out elsewhere", gitread.Branch{Name: "feat/x", CheckedOutAt: "/tmp/wt"}, false, "已检出"},
		{"merged", gitread.Branch{Name: "feat/x", MergedIntoTarget: true}, false, "已合并"},
		{"remote stays quiet", gitread.Branch{Name: "origin/feat/x", Remote: true}, false, ""},
		{"still unmerged", gitread.Branch{Name: "feat/x"}, false, "未合并"},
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
	merged := strings.Join(branchImpactLines(gitread.Branch{Name: "feat/x", Subject: "Add the thing"}, false), "\n")
	if !strings.Contains(merged, "分支：feat/x") || !strings.Contains(merged, "已全部进入") || !strings.Contains(merged, "Add the thing") {
		t.Fatalf("merged impact = %q", merged)
	}
	forced := strings.Join(branchImpactLines(gitread.Branch{Name: "feat/x"}, true), "\n")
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

	state.checkoutBranch(project, gitread.Branch{Name: "feat/x"})
	dockWait(t, "the checkout", func() bool {
		branch, ok := gitread.CurrentBranch(root)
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
	state.checkoutBranch(project, gitread.Branch{Name: "main"})
	dockWait(t, "the checkout back to main", func() bool {
		branch, ok := gitread.CurrentBranch(root)
		return ok && branch == "main"
	})
	dockWaitPanels(t, state, project, root, "main")

	state.askDeleteBranch(project, gitread.Branch{Name: "feat/x", Subject: "feature work"})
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

	state.checkoutBranch(project, gitread.Branch{Name: "origin/feat/x", Remote: true})
	dockWait(t, "the tracking checkout", func() bool {
		branch, ok := gitread.CurrentBranch(root)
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

	writer, err := gitwrite.New()
	if err != nil {
		t.Fatal(err)
	}
	writer.PlanTTL = time.Millisecond
	plan, err := writer.PlanDeleteBranch(context.Background(), root, "feat/expire", false)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)

	st := state.dockSt()
	st.confirm = dockConfirm{
		token: plan.Token, writer: writer, project: project,
		done: "已删除分支。", failure: "删除分支失败",
	}
	state.applyDockConfirm()
	dockWait(t, "the expiry notice", func() bool {
		st := state.dockSt()
		return !st.busy && st.failed && strings.Contains(st.status, "过期")
	})
	if !dockGitOK(root, "show-ref", "--verify", "refs/heads/feat/expire") {
		t.Fatal("an expired plan deleted the branch anyway")
	}
}

// TestDockFacesSmoke walks the two faces the way the user does, with the git
// facts seeded so the test does not race the background reads.
func TestDockFacesSmoke(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.panels[project.ID] = &panelData{
		loaded: true, root: root, branch: "main",
		worktrees: []gitread.Worktree{
			{Path: root, Branch: "main"},
			{Path: "/tmp/demo-wt", Branch: "feat/wt"},
		},
	}
	st := state.dockSt()
	st.branches[project.ID] = &branchPanel{loaded: true, branches: []gitread.Branch{
		{Name: "main", CheckedOutAt: root, MergedIntoTarget: true},
		{Name: "feat/x", Ahead: 2, Behind: 1, Upstream: "origin/feat/x"},
	}}

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	for _, want := range []string{"工作树", "main", "feat/wt", "新建工作树"} {
		if !tt.HasText(want) {
			t.Fatalf("worktree face lacks %q; texts = %v", want, tt.Texts())
		}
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
