package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestGitWorkbenchEmptyStates(tst *testing.T) {
	for _, tc := range []struct {
		name string
		repo *wbRepo
		want string
	}{
		{"clean", &wbRepo{loaded: true}, t("工作区干净。", "Working tree clean.")},
		{"unmatched", &wbRepo{loaded: true, changes: []protocol.GitFileChange{{Path: "main.go", Area: protocol.GitAreaUnstaged}}}, t("没有匹配的文件。", "No matching files.")},
		{"pending", &wbRepo{loading: true}, t("读取仓库…", "Reading repositories…")},
		{"failed", &wbRepo{loaded: true, err: "offline", project: projects.Project{Name: "api"}}, "api: offline"},
	} {
		tst.Run(tc.name, func(tt *testing.T) {
			a := &App{palette: Light(), gitSearch: "missing", workbench: &workbench{loaded: true, changedOnly: true, repos: []*wbRepo{tc.repo}}}
			uiTest := ui.NewTester(a.wbCommitTree, 400, 360)
			uiTest.Frame()
			if !uiTest.HasText(tc.want) || (tc.name != "clean" && uiTest.HasText(t("工作区干净。", "Working tree clean."))) {
				tt.Fatalf("unexpected tree: %v", uiTest.Texts())
			}
		})
	}
}

func TestGitWorkbenchFilteredStageAndReview(tst *testing.T) {
	prev := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prev) })
	root := tst.TempDir()
	api, _ := initRepoWithBareRemote(tst, root, "api")
	web, _ := initRepoWithBareRemote(tst, root, "web")
	for _, path := range []string{filepath.Join(api, "match.go"), filepath.Join(api, "other.go"), filepath.Join(web, "web.go")} {
		if err := os.WriteFile(path, []byte("package fixture\n"), 0644); err != nil {
			tst.Fatal(err)
		}
	}
	pr := projects.Project{ID: "example", Path: root, Name: "example"}
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{pr}
	a.activeProject = pr.ID
	a.activeMode = workspace.Git
	a.openWorkbenchTab()
	tt := ui.NewTester(a.View, 1360, 860)
	st := a.workbench
	dockWait(tst, "two checkouts", func() bool {
		tt.Frame()
		return st.loaded && !st.loading && len(st.repos) == 2 && tt.HasText("match.go")
	})
	a.gitSearch = " MATCH.go "
	tt.Frame()
	tt.Frame()
	if !tt.HasText("match.go") || tt.HasText("other.go") || tt.HasText("web.go") {
		tst.Fatalf("filtered tree: %v", tt.Texts())
	}
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatalf("click %s: %v, texts=%v", label, err, tt.Texts())
		}
		tt.Frame()
		tt.Advance(220 * time.Millisecond)
		tt.Frame()
	}
	batch := func(label string) {
		tst.Helper()
		click("Git 选项")
		rev := st.treeRevision
		click(label)
		dockWait(tst, label, func() bool { tt.Frame(); return st.treeRevision >= rev+2 })
	}
	batch("暂存匹配的 1 个文件")
	if gitOutput(tst, api, "diff", "--cached", "--name-only") != "match.go" || gitOutput(tst, web, "diff", "--cached", "--name-only") != "" {
		tst.Fatal("batch included hidden paths")
	}
	// Even with search active, the explicitly named All action stages the
	// complete current repository scope; matching unstage must then leave the
	// invisible paths staged in both checkouts.
	batch("全部暂存 · 2 个仓库")
	batch("取消暂存匹配的 1 个文件")
	if gitOutput(tst, api, "diff", "--cached", "--name-only") != "other.go" || gitOutput(tst, web, "diff", "--cached", "--name-only") != "web.go" {
		tst.Fatal("matching unstage modified excluded index paths")
	}
	batch("暂存匹配的 1 个文件")
	// Keep the search active: review should show all actual staged files
	// and explicitly explain that search is not a commit scope.
	st.draft = "shared"
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("提交到 2 个仓库") || !tt.HasText("other.go") || !tt.HasText("文件搜索不限制提交，每个所选仓库会提交全部暂存文件。") {
		tst.Fatalf("review missing: %v", tt.Texts())
	}
	click("选择仓库 web")
	// Repeated review shortcuts cannot reset previously excluded repositories
	// or submit an index without explicit confirmation.
	tt.Key(ui.Cmd|ui.Shift, ui.KeyEnter)
	tt.Frame()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("提交到 1 个仓库") {
		tst.Fatalf("selection count: %v", tt.Texts())
	}
	click("提交说明 api")
	tt.Type("api only")
	tt.Frame()
	for _, r := range st.repos {
		if r.displayName() == "api" && st.review[r.key()].message != "api only" {
			tst.Fatal("review message input did not update repository draft")
		}
		if r.displayName() == "web" && st.review[r.key()].message != "" {
			tst.Fatal("review message input leaked to another repository")
		}
	}
	captureSoft9ReviewTest(tst, tt, "soft9-review-multi-repo")
	click("提交并推送…")
	dockWait(tst, "push only the selected repo", func() bool {
		tt.Frame()
		return st.push != nil && len(st.push.entries) > 0 && !st.push.entries[0].loading && !st.loading
	})
	if len(st.push.entries) != 1 || st.push.entries[0].repo.displayName() != "api" || !st.push.entries[0].checked {
		tst.Fatal("push includes unselected checkout")
	}
	if gitOutput(tst, api, "log", "-1", "--format=%s") != "api only" || gitOutput(tst, web, "diff", "--cached", "--name-only") != "web.go" {
		tst.Fatal("review changed excluded index or lost message override")
	}
}

func TestGitWorkbenchReviewScopeAndRetry(tst *testing.T) {
	makeRepo := func(name string) *wbRepo {
		return &wbRepo{project: projects.Project{Name: name, Path: name}, branch: "main", loaded: true, changes: []protocol.GitFileChange{{Path: name + ".go", Area: protocol.GitAreaStaged}}}
	}
	api, web, worker := makeRepo("api"), makeRepo("web"), makeRepo("worker")
	worker.project.Remote = "dev-server"
	st := &workbench{loaded: true, repos: []*wbRepo{api, web}, allRepos: []*wbRepo{api, web, worker}, draft: "shared"}
	a := &App{palette: Light(), workbench: st}
	a.wbOpenReview()
	tt := ui.NewTester(func() { a.bindUIContext(); a.wbCommitForm() }, 640, 820)
	tt.Frame()
	if !tt.HasText(t("范围外已暂存，不会提交 · ", "Staged outside scope, excluded · ")+a.wbRepoScopeLabel(worker)) || len(a.wbCommitTargets()) != 2 {
		tst.Fatalf("outside repository not marked: %v", tt.Texts())
	}
	if err := tt.Click(t("文件详情 ", "File details ") + "api"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if tt.HasText("api.go") || !tt.HasText("web.go") {
		tst.Fatalf("collapse affected wrong repo: %v", tt.Texts())
	}
	st.review[web.key()].message = "web change"
	if st.commitMessage(web) != "web change" || st.commitMessage(api) != "shared" {
		tst.Fatal("message override leaked across checkouts")
	}
	st.failedRepos = map[string]bool{web.key(): true}
	fresh := makeRepo("web")
	st.repos = []*wbRepo{api, fresh}
	if targets := a.wbRetryTargets(); len(targets) != 1 || targets[0] != fresh || st.commitMessage(fresh) != "web change" {
		tst.Fatalf("stale or expanded retry: %v", targets)
	}
	st.review[web.key()].selected = false
	if len(a.wbRetryTargets()) != 0 {
		tst.Fatal("retry ignored deselection")
	}
	fresh.changes = append(fresh.changes, protocol.GitFileChange{Area: protocol.GitAreaConflicted, Path: "conflict.go"})
	if a.wbCommitFormSnapshot(st).hasConflict {
		tst.Fatal("excluded conflict blocked other repos")
	}
	st.review[web.key()].selected = true
	if !a.wbCommitFormSnapshot(st).hasConflict {
		tst.Fatal("selected conflict not detected")
	}
}
