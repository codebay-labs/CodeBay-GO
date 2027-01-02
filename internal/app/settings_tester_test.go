package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// settingsTestHome points every data-directory rule at one temp directory.
func settingsTestHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "local"))
}

func TestSettingsSheetSmoke(t *testing.T) {
	settingsTestHome(t)
	state := New()
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Key(ui.Cmd, ui.KeyComma)
	tt.Frame()
	if !state.settingsOpen {
		t.Fatal("⌘, did not open the sheet")
	}
	st := ui.NewTester(state.settingsWindowView, 720, 640)
	st.Frame()
	texts := st.Texts()
	for _, want := range []string{"通用", "外观", "终端", "通知", "AI", "Agents", "项目", "高级"} {
		found := false
		for _, text := range texts {
			if text == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing %q; texts = %v", want, texts)
		}
	}
	if err := st.Click("项目"); err != nil {
		t.Fatal(err)
	}
	st.Frame()
	if err := st.Click("自动扫描会话"); err != nil {
		t.Fatal(err)
	}
	st.Frame()
	doc, err := settings.Open(paths.SettingsFile()).Load()
	if err != nil {
		t.Fatal(err)
	}
	if doc.Values["autoScan"] != false {
		t.Errorf("autoScan = %v, want false after the click", doc.Values["autoScan"])
	}

	if err := st.Click("通用"); err != nil {
		t.Fatal(err)
	}
	st.Frame()
	if !st.HasText("浅色") {
		t.Fatalf("appearance row missing; texts = %v", st.Texts())
	}

	tt.Key(ui.Cmd, ui.KeyComma)
	tt.Frame()
	if state.settingsOpen {
		t.Fatal("⌘, did not close the sheet")
	}
	tt.Key(0, ui.KeyEscape)
}

func TestSettingsWriteFailureShowsInFooter(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a read-only directory does not refuse writes here")
	}
	settingsTestHome(t)
	file := paths.SettingsFile()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := New()
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Key(ui.Cmd, ui.KeyComma)
	tt.Frame()
	if err := os.Chmod(filepath.Dir(file), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(file), 0o755) })
	st := ui.NewTester(state.settingsWindowView, 720, 640)
	if err := st.Click("项目"); err != nil {
		t.Fatal(err)
	}
	st.Frame()
	if err := st.Click("自动扫描会话"); err != nil {
		t.Fatal(err)
	}
	st.Frame()
	for _, text := range st.Texts() {
		if strings.HasPrefix(text, "保存失败") {
			return
		}
	}
	t.Fatalf("no write error in the footer: %v", st.Texts())
}

func TestSettingsTitleClearsTheTrafficLights(t *testing.T) {
	settingsTestHome(t)
	state := New()
	st := ui.NewTester(state.settingsWindowView, settingsWindowWidth, settingsWindowHeight)
	st.Frame()
	r, ok := st.Find("CodeBay Go")
	if !ok {
		t.Fatal("settings title missing")
	}
	if r.X < 80 {
		t.Fatalf("settings title starts at x=%v, want at least 80 DIPs clear of the traffic lights", r.X)
	}
}

func TestSettingsLiveAppearance(t *testing.T) {
	settingsTestHome(t)
	state := New()
	st := ui.NewTester(state.settingsWindowView, 1060, 720)
	st.Frame()
	for _, tc := range []struct{ label, mode string }{{"深色", "dark"}, {"浅色", "light"}} {
		if err := st.Click(tc.label); err != nil {
			t.Fatal(err)
		}
		st.Frame()
		doc, err := settings.Open(paths.SettingsFile()).Load()
		if err != nil {
			t.Fatal(err)
		}
		if doc.Values["appearance"] != tc.mode || state.palette.Dark != (tc.mode == "dark") || state.settingsPainted != state.settingsSkin() {
			t.Fatalf("appearance=%v dark=%t painted=%s want=%s", doc.Values["appearance"], state.palette.Dark, state.settingsPainted, state.settingsSkin())
		}
	}
}

// Settings now scroll the same full-width form as Soft9. Bring a real
// visible control into the content viewport before clicking it.
func scrollSettingsControl(tst *testing.T, tt *ui.Tester, label string, height float32) {
	tst.Helper()
	for i := 0; i < 5; i++ {
		r, ok := tt.Find(label)
		if !ok {
			tst.Fatalf("settings control %q missing", label)
		}
		y := r.Y + r.H/2
		if y >= 70 && y <= height-28 {
			return
		}
		tt.Scroll(ui.Point{X: 500, Y: height - 80}, 0, y-height*.6)
		tt.Frame()
	}
	if r, ok := tt.Find(label); !ok || r.Y+r.H/2 < 53 || r.Y+r.H/2 > height-12 {
		tst.Fatalf("settings control %q unreachable: %+v", label, r)
	}
}

func TestSettingsRetiredIconSelectors(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	state.setSettingsValues(map[string]any{"channelIcon": "A5", "trayIcon": "wave"})
	st := ui.NewTester(state.settingsWindowView, 900, 840)
	st.Frame()
	for _, label := range []string{
		t("群聊图标", "Group icon"), t("状态栏图标", "Menu bar icon"),
		t("海湾蓝", "Bay Blue"), t("薄荷青", "Lagoon"), t("玫瑰紫", "Orchid"),
		t("日落橙", "Sunset"), t("线框三点", "Outline"), t("双阶海浪", "Wave"),
	} {
		if st.HasText(label) {
			tst.Fatalf("retired icon selector is still present: %s", label)
		}
	}
	if state.settingsValues["channelIcon"] != "A5" || state.settingsValues["trayIcon"] != "wave" {
		tst.Fatal("opening Settings should not rewrite existing saved icon preferences")
	}
}

func TestSettingsChannelFooterStyleRemoved(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	st := ui.NewTester(state.settingsWindowView, 980, 760)
	for _, key := range []string{"general", "chat"} {
		state.navigateSettingsPage(settingsPageIndex(key))
		st.Frame()
		for _, label := range []string{t("极简底栏", "Minimal footer"), t("产物芯片 + 悬停操作", "Deliverables + hover bar"), t("消息底栏样式", "Message footer style")} {
			if st.HasText(label) {
				tst.Fatalf("retired style %q visible on %s", label, key)
			}
		}
	}
}

func TestSettingsWindowCmdWClosesSettings(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	state.settingsOpen = true
	st := ui.NewTester(state.settingsWindowView, 720, 640)
	st.Frame()
	st.Key(ui.Cmd, ui.KeyW)
	st.Frame()
	if state.settingsOpen {
		tst.Fatal("expected Cmd+W to close settings window")
	}
}

// TestSettingsSoft9NavigationVisual uses only the isolated settings store and
// actual window routes. The prototype's groups and search must remain real.
func TestSettingsSoft9NavigationVisual(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		tst.Run(name, func(tst *testing.T) {
			settingsTestHome(tst)
			a := New()
			a.settingsLoadOnce()
			a.settingsOpen = true
			if dark {
				a.appearance = "dark"
				a.palette = Dark()
				a.settingsValues["appearance"] = "dark"
			} else {
				a.appearance = "light"
				a.palette = Light()
				a.settingsValues["appearance"] = "light"
			}
			tt := ui.NewTester(a.settingsWindowView, 980, 720)
			tt.SetDark(dark)
			tt.Frame()
			for _, want := range []string{"工作空间", "偏好设置", "运行记录", "后台服务", "手机配对", "订阅与额度", "通用与外观", "通知与提醒", "项目与 Git", "后台任务与日志", "通知中心", "启动与工作区", "使用习惯", "亮 / 暗色会同时切换窗口、三栏与终端配色。"} {
				if !tt.HasText(want) {
					tst.Fatalf("missing %q in %v", want, tt.Texts())
				}
			}
			captureSoft9ReviewTest(tst, tt, "round19-general-"+name)
			if err := tt.Click(t("聊天与协作", "Chat & Collaboration")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if a.settingsPage != settingsPageIndex("chat") || !tt.HasText(t("实时预览", "Live preview")) {
				tst.Fatal("chat page routing lost")
			}
			captureSoft9ReviewTest(tst, tt, "round19-chat-"+name)
			var query *ui.AccessInfo
			for _, access := range tt.AccessAll() {
				if access.Role == ui.RoleTextField && access.Placeholder == t("搜索设置", "Search settings") {
					current := access
					query = &current
					break
				}
			}
			if query == nil {
				tst.Fatalf("search field missing: %v", tt.AccessAll())
			}
			tt.ClickAt(ui.Point{X: query.Bounds.X + query.Bounds.W/2, Y: query.Bounds.Y + query.Bounds.H/2})
			tt.Type("通知")
			tt.Frame()
			if tt.HasText("后台服务") || !tt.HasText("通知与提醒") || !tt.HasText("通知中心") {
				tst.Fatalf("sidebar filter lost: %v", tt.Texts())
			}
			if err := tt.Click(t("通知", "Notifications")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if a.settingsPage != settingsPageIndex("notifications") || a.settingsSearch != "" || !tt.HasText(t("提醒方式", "Reminder methods")) {
				tst.Fatal("notification route or filter reset failed")
			}
			captureSoft9ReviewTest(tst, tt, "round19-notifications-"+name)
			tt.Resize(760, 620)
			tt.Frame()
			tt.Frame()
			captureSoft9ReviewTest(tst, tt, "round19-notifications-narrow-"+name)
			if err := tt.Click(t("关闭设置", "Close settings")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if a.settingsOpen {
				tst.Fatal("header close did not dismiss settings")
			}
		})
	}
}
