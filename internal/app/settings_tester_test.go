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

func TestSettingsChannelIcons(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	st := ui.NewTester(state.settingsWindowView, 720, 640)
	st.Frame()
	if state.channelIcon().id != "A1" || len(channelIcons) != 4 {
		tst.Fatal("expected four variants with A1 selected")
	}
	for _, icon := range channelIcons {
		label := t(icon.zh, icon.en)
		if icon.svg() == nil || icon.svg() == Chrome("channels") || !st.HasText(label) || st.HasText(icon.id) {
			tst.Fatalf("unexpected preview for %s: texts=%v", icon.id, st.Texts())
		}
		if err := st.Click(label); err != nil {
			tst.Fatal(err)
		}
		st.Frame()
		if state.channelIcon().id != icon.id || !st.HasText(label) {
			tst.Fatalf("selection %s not applied: %v", icon.id, st.Texts())
		}
	}
	reopened := New()
	reopened.settingsLoadOnce()
	if reopened.channelIcon().id != "A5" {
		tst.Fatal("channel icon selection did not persist")
	}
	for _, invalid := range []string{"A2", "unknown"} {
		reopened.settingsValues["channelIcon"] = invalid
		if reopened.channelIcon().id != "A1" {
			tst.Fatalf("selection %q should fall back to A1", invalid)
		}
	}
}

func TestSettingsTrayIcons(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	st := ui.NewTester(state.settingsWindowView, 720, 640)
	st.Frame()
	if state.trayIcon().id != "outline" || len(trayIconStyles) != 2 {
		tst.Fatal("expected two variants with outline selected")
	}
	for _, icon := range trayIconStyles {
		if icon.svg() == nil || len(icon.pngBytes()) == 0 {
			tst.Fatalf("missing assets for %s", icon.id)
		}
		label := t(icon.zh, icon.en)
		if !st.HasText(label) {
			tst.Fatalf("missing preview for %s", icon.id)
		}
		if err := st.Click(label); err != nil {
			tst.Fatal(err)
		}
		st.Frame()
		if state.trayIcon().id != icon.id {
			tst.Fatalf("selection %s not applied: got %s", icon.id, state.trayIcon().id)
		}
	}
	reopened := New()
	reopened.settingsLoadOnce()
	if reopened.trayIcon().id != "wave" {
		tst.Fatal("tray icon selection did not persist")
	}
	for _, invalid := range []string{"bay", "unknown"} {
		reopened.settingsValues["trayIcon"] = invalid
		if reopened.trayIcon().id != "outline" {
			tst.Fatalf("selection %q should fall back to outline", invalid)
		}
	}
}

func TestSettingsChannelFooterStyle(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	st := ui.NewTester(state.settingsWindowView, 720, 760)
	st.Frame()
	if state.channelFooterStyle() != channelFooterStyleMinimal {
		tst.Fatalf("expected default minimal style, got %q", state.channelFooterStyle())
	}
	if err := st.Click(t("产物芯片 + 悬停操作", "Deliverables + hover bar")); err != nil {
		tst.Fatalf("click deliverables option: %v; texts=%v", err, st.Texts())
	}
	st.Frame()
	if state.channelFooterStyle() != channelFooterStyleDeliverables {
		tst.Fatalf("selection not applied: got %q", state.channelFooterStyle())
	}
	reopened := New()
	reopened.settingsLoadOnce()
	if reopened.channelFooterStyle() != channelFooterStyleDeliverables {
		tst.Fatalf("footer style did not persist: got %q", reopened.channelFooterStyle())
	}
	reopened.settingsValues["channelFooterStyle"] = "unknown"
	if reopened.channelFooterStyle() != channelFooterStyleMinimal {
		tst.Fatalf("invalid selection should fall back to minimal, got %q", reopened.channelFooterStyle())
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
