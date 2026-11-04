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
	texts := tt.Texts()
	for _, want := range []string{"设置", "通用", "外观", "终端", "通知", "AI", "Agents", "悬浮窗", "关于", "自动扫描会话"} {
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
	if err := tt.Click("自动扫描会话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	doc, err := settings.Open(paths.SettingsFile()).Load()
	if err != nil {
		t.Fatal(err)
	}
	if doc.Values["autoScan"] != false {
		t.Errorf("autoScan = %v, want false after the click", doc.Values["autoScan"])
	}

	if err := tt.Click("外观"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("浅色") {
		t.Fatalf("appearance page missing; texts = %v", tt.Texts())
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
	if err := tt.Click("自动扫描会话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "保存失败") {
			return
		}
	}
	t.Fatalf("no write error in the footer: %v", tt.Texts())
}
