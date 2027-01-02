package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestMachineDialogSoft9LayoutAndBack(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		theme := "light"
		if dark {
			theme = "dark"
		}
		tst.Run(theme, func(tst *testing.T) {
			home := tst.TempDir()
			tst.Setenv("HOME", home)
			tst.Setenv("USERPROFILE", home)
			if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0700); err != nil {
				tst.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host dev-server build-host staging\n"), 0600); err != nil {
				tst.Fatal(err)
			}
			root, pr := dockTestRepo(tst)
			a := dockTestApp(tst, pr, root)
			if dark {
				a.palette = Dark()
				a.appearance = "dark"
			} else {
				a.palette = Light()
				a.appearance = "light"
			}
			a.activeMode = workspace.Code
			a.railCollapsed = false
			tt := ui.NewTester(a.View, 1280, 820)
			tt.SetDark(dark)
			settle := func() { tt.Frame(); tt.Advance(230 * time.Millisecond); tt.Frame() }
			click := func(label string) {
				tst.Helper()
				if err := tt.Click(label); err != nil {
					tst.Fatalf("click %q: %v texts=%v", label, err, tt.Texts())
				}
				settle()
			}
			capture := func(name string) {
				if dir := os.Getenv("CODEBAY_MACHINE_CAPTURE"); dir != "" {
					f, err := os.Create(filepath.Join(dir, name+"-"+theme+".png"))
					if err != nil {
						tst.Fatal(err)
					}
					defer f.Close()
					if err := png.Encode(f, tt.Image()); err != nil {
						tst.Fatal(err)
					}
				}
			}
			settle()
			chooseDesktopManagement(tst, tt, t("管理机器与项目", "Manage machines & projects"))
			settle()
			backLabel := t("返回工作台", "Back to Studio")
			back, ok := tt.AccessNamed(backLabel)
			if a.mode() != workspace.Projects || !ok || back.Bounds.W < 150 || back.Bounds.H < 32 || !tt.HasExactText(backLabel) {
				tst.Fatalf("back affordance not a labeled full row: %+v", back.Bounds)
			}
			capture("machine-sidebar")
			click(t("添加机器", "Add machine"))
			if !tt.HasText(t("添加远程机器", "Add remote machine")) || !tt.HasText(t("加入工作空间组网", "Join workspace mesh")) {
				tst.Fatal("missing add dialog")
			}
			nameLabel := t("显示名称", "Display name")
			hostLabel := t("SSH 目标", "SSH destination")
			host, ok := tt.AccessByRole(ui.RoleTextField, hostLabel)
			if !ok || host.Role != ui.RoleTextField {
				tst.Fatalf("host input missing: %+v", host)
			}
			tt.ClickAt(ui.Point{X: host.Bounds.X + host.Bounds.W/2, Y: host.Bounds.Y + host.Bounds.H/2})
			settle()
			tt.Type("example")
			settle()
			// Opening the machine form must not tie its input focus to project updates.
			a.projectList = append(a.projectList, projects.Project{ID: "extra", Name: "Example docs", Path: tst.TempDir()})
			settle()
			tt.Type("-host")
			settle()
			if a.uiSt().machineDraft != "example-host" {
				tst.Fatalf("project refresh lost input focus; got %q", a.uiSt().machineDraft)
			}
			click("dev-server")
			if a.uiSt().machineDraft != "dev-server" {
				tst.Fatal("SSH alias no longer applies")
			}
			click(nameLabel)
			tt.Type("Example dev")
			settle()
			capture("machine-add")
			tt.Resize(520, 580)
			settle()
			for _, label := range []string{t("关闭", "Close"), t("取消", "Cancel"), t("添加并连接", "Add and connect")} {
				x, ok := tt.AccessNamed(label)
				if !ok || x.Bounds.X < 0 || x.Bounds.Y < 0 || x.Bounds.X+x.Bounds.W > 520 || x.Bounds.Y+x.Bounds.H > 580 {
					tst.Fatalf("narrow dialog clipped %s: %+v", label, x.Bounds)
				}
			}
			capture("machine-add-narrow")
			click(t("关闭", "Close"))
			if a.uiSt().machineOpen {
				tst.Fatal("header X did not close form")
			}
			tt.Resize(1280, 820)
			settle()
			a.openEditMachineDialog("dev-server")
			settle()
			if !tt.HasText(t("编辑远程机器", "Edit remote machine")) || !tt.HasText(t("启用此机器", "Enable this machine")) || a.uiSt().machineDraft != "dev-server" {
				tst.Fatal("missing edit variant")
			}
			capture("machine-edit")
			tt.Key(0, ui.KeyEscape)
			settle()
			if a.uiSt().machineOpen {
				tst.Fatal("Escape did not close edit dialog")
			}
			click(backLabel)
			if a.mode() != workspace.Code || a.uiSt().machineOpen {
				tst.Fatal("back action did not return to Studio")
			}
		})
	}
}
