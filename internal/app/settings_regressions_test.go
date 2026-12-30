package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

func settingsPageTester(t *testing.T, page string, values map[string]any) (*App, *ui.Tester) {
	t.Helper()
	settingsTestHome(t)
	state := New()
	state.settingsValues = values
	state.OpenSettingsPageForRender(settingsPageIndex(page))
	tt := ui.NewTester(bindTestView(state, state.SettingsViewForRender()), 1060, 720)
	tt.Frame()
	return state, tt
}

func TestSettingsTestNotificationShowsResult(t *testing.T) {
	old := platform.notifyOK
	platform.notifyOK = false
	t.Cleanup(func() { platform.notifyOK = old })
	_, tt := settingsPageTester(t, "notifications", map[string]any{})
	if err := tt.Click("发送测试通知"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText("当前构建不支持系统通知") {
		t.Fatalf("notification result did not appear; texts=%v", tt.Texts())
	}
}

func TestAISettingsKeyRowSwitchesAfterSaveAndRemove(t *testing.T) {
	_, tt := settingsPageTester(t, "ai", map[string]any{})
	var field *ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && strings.Contains(info.Placeholder, "sk-") {
			item := info
			field = &item
			break
		}
	}
	if field == nil {
		t.Fatalf("API key field missing: %+v", tt.AccessAll())
	}
	tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H/2})
	tt.Type("sk-test-value")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText("sk-••••••••") || tt.HasText("保存") {
		t.Fatalf("saved key row did not switch; texts=%v", tt.Texts())
	}
	if got := ai.KeyStoreIn(paths.DataDir()).Load(); got != "sk-test-value" {
		t.Fatalf("stored key = %q", got)
	}
	if err := tt.Click("移除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if tt.HasText("sk-••••••••") {
		t.Fatalf("removed key row still shows saved pill; texts=%v", tt.Texts())
	}
	if got := ai.KeyStoreIn(paths.DataDir()).Load(); got != "" {
		t.Fatalf("key still stored after remove: %q", got)
	}
}

func TestLSPSettingsSearchFiltersTheList(t *testing.T) {
	_, tt := settingsPageTester(t, "lsp", map[string]any{})
	var field *ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && strings.Contains(info.Placeholder, "搜索语言") {
			item := info
			field = &item
			break
		}
	}
	if field == nil {
		t.Fatalf("LSP search field missing: %+v", tt.AccessAll())
	}
	if field.Bounds.W < 100 {
		t.Fatalf("LSP search width = %.1f, want >= 100", field.Bounds.W)
	}
	if !tt.HasText("TypeScript") {
		t.Skip("TypeScript language group unavailable")
	}
	tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H/2})
	tt.Type("rust")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Rust") {
		t.Errorf("matching Rust language hidden after search")
	}
	if tt.HasText("TypeScript") {
		t.Errorf("non-matching TypeScript language still in the filtered result")
	}
}

func TestSettingsInputsKeepUsableWidths(t *testing.T) {
	for _, page := range []string{"general", "agents", "terminal", "editor", "lsp", "notifications", "im", "ai", "projects", "advanced"} {
		_, tt := settingsPageTester(t, page, map[string]any{})
		for _, info := range tt.AccessAll() {
			if info.Role != ui.RoleTextField {
				continue
			}
			if info.Bounds.W < 80 && info.Bounds.H > 0 {
				t.Errorf("%s: input %q width = %.1f, want >= 80", page, info.Placeholder, info.Bounds.W)
			}
		}
	}
}
func TestSettingsFontChipsFollowTheTypedFilter(t *testing.T) {
	_, tt := settingsPageTester(t, "editor", map[string]any{})
	var field *ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Placeholder == defaultMonoFamily() {
			item := info
			field = &item
			break
		}
	}
	if field == nil {
		t.Fatalf("font field missing")
	}
	var chip string
	for _, name := range matchingMonoFamilies("") {
		if !strings.EqualFold(name, defaultMonoFamily()) && tt.HasText(name) {
			chip = name
			break
		}
	}
	if chip == "" {
		t.Skip("no installed font chip besides the default")
	}
	tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H/2})
	tt.Type("zzz-not-a-font")
	tt.Frame()
	tt.Frame()
	if tt.HasText(chip) {
		t.Fatalf("stale font chip %q survived a filter that matches nothing; texts=%v", chip, tt.Texts())
	}
	if !tt.HasText("系统默认") && !tt.HasText("System") {
		t.Fatalf("default font chip disappeared with the typed filter; texts=%v", tt.Texts())
	}
}
