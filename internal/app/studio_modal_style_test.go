package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestStudioModalSoft9Surface(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		theme := "light"
		if dark {
			theme = "dark"
		}
		root, project := dockTestRepo(tst)
		a := dockTestApp(tst, project, root)
		if dark {
			a.palette = Dark()
			a.appearance = "dark"
		}
		st := a.dockSt()
		repo := &wbRepo{project: project, root: root, branch: "main", loaded: true}
		a.workbench = &workbench{loaded: true, repos: []*wbRepo{repo}, allRepos: []*wbRepo{repo}}
		cases := []struct {
			name, title, primary string
			open                 func()
			draw                 func()
			isOpen               func() bool
		}{
			{"file-create", t("新建文件", "New File"), t("创建", "Create"), func() { st.createOpen = true; st.createName = "example.go" }, a.fileCreateDialog, func() bool { return st.createOpen }},
			{"worktree", t("新建工作树", "New Worktree"), t("创建工作树", "Create Worktree"), func() { st.worktreeOpen = true; st.worktreeName = "example"; st.worktreeBranch = "feat/example" }, a.newWorktreeDialog, func() bool { return st.worktreeOpen }},
			{"git-tag", t("新建标签", "New Tag"), t("创建标签", "Create Tag"), func() {
				a.workbench.newTag = &wbNewTagDialog{open: true, repo: repo, revision: "abcdef1", name: "v1.0.0", message: "Example version"}
			}, a.wbNewTagModal, func() bool { return a.workbench.newTag != nil && a.workbench.newTag.open }},
			{"symbol-rename", t("重命名符号", "Rename symbol"), t("重命名", "Rename"), func() { a.renameOpen = true; a.renameDraft = "newName" }, a.renameSymbolDialogView, func() bool { return a.renameOpen }},
		}
		for _, tc := range cases {
			tst.Run(theme+"/"+tc.name, func(tst *testing.T) {
				tc.open()
				tt := ui.NewTester(func() { a.bindUIContext(); tc.draw() }, 640, 600)
				tt.SetDark(dark)
				tt.Frame()
				tt.Advance(220 * time.Millisecond)
				tt.Frame()
				if !tt.HasExactText(tc.title) {
					tst.Fatalf("missing title: %v", tt.Texts())
				}
				close, ok := tt.AccessByRole(ui.RoleButton, t("关闭", "Close"))
				if !ok || close.Bounds.W < 24 || close.Bounds.H < 24 {
					tst.Fatalf("missing standard close: %v", close.Bounds)
				}
				for _, label := range []string{t("取消", "Cancel"), tc.primary} {
					x, ok := tt.AccessByRole(ui.RoleButton, label)
					if !ok || x.Bounds.W < 24 || x.Bounds.H < 26 || x.Bounds.X+x.Bounds.W > 640 || x.Bounds.Y+x.Bounds.H > 600 {
						tst.Fatalf("clipped %s: %+v", label, x.Bounds)
					}
				}
				if dir := os.Getenv("CODEBAY_STUDIO_MODAL_CAPTURE"); dir != "" {
					f, e := os.Create(filepath.Join(dir, tc.name+"-"+theme+".png"))
					if e != nil {
						tst.Fatal(e)
					}
					if e := png.Encode(f, tt.Image()); e != nil {
						f.Close()
						tst.Fatal(e)
					}
					f.Close()
				}
				tt.ClickAt(ui.Point{X: close.Bounds.X + close.Bounds.W/2, Y: close.Bounds.Y + close.Bounds.H/2})
				tt.Frame()
				tt.Advance(220 * time.Millisecond)
				tt.Frame()
				if tc.isOpen() {
					tst.Fatal("close X did not dismiss form")
				}
			})
		}
	}
}
