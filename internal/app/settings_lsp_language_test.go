package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// TestLSPLanguageSettingsReachTheResolver proves the block the page writes is
// what the resolver reads: the server, the command line and the formatter.
func TestLSPLanguageSettingsReachTheResolver(t *testing.T) {
	settingsTestHome(t)
	t.Cleanup(func() { lsp.SetLanguages(nil) })
	state := New()
	state.settingsValues = map[string]any{"lsp": map[string]any{"languages": map[string]any{
		"typescript": map[string]any{
			"server":        "typescript",
			"command":       "/opt/node/bin/typescript-language-server",
			"args":          []any{"--log-level", "4"},
			"env":           []any{"NODE_PATH=/opt/node_modules"},
			"formatter":     "command",
			"formatCommand": "prettier --stdin-filepath {file}",
		},
	}}}
	state.applyLSP()

	settings := lsp.SettingsForPath("/tmp/App.ts")
	if settings.Server != "typescript" || settings.Formatter != "command" || settings.FormatCommand == "" {
		t.Fatalf("the page block did not reach the resolver: %+v", settings)
	}
	if got, want := settings.Args, []string{"--log-level", "4"}; !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
	if got, want := settings.Env, []string{"NODE_PATH=/opt/node_modules"}; !reflect.DeepEqual(got, want) {
		t.Errorf("env = %v, want %v", got, want)
	}
	executable, ok := lsp.Find(lsp.SpecForPath("/tmp/App.ts"))
	if !ok || executable.Command != "/opt/node/bin/typescript-language-server" {
		t.Fatalf("executable = %+v ok = %v", executable, ok)
	}
	if got, want := executable.Args, []string{"--stdio", "--log-level", "4"}; !reflect.DeepEqual(got, want) {
		t.Errorf("started with %v, want the spec arguments then the configured ones: %v", got, want)
	}
	plan := state.formatPlanFor(&readerTab{path: "/tmp/App.ts"})
	if plan.kind != "command" || plan.command == "" {
		t.Fatalf("format plan = %+v, want the configured command", plan)
	}
}

// TestLSPEnvListSplitsLines covers the two ways the field is typed, and drops
// what is not a variable at all.
func TestLSPEnvListSplitsLines(t *testing.T) {
	newline := string([]byte{10})
	text := "GOROOT=/opt/go" + newline + "GOPATH=/opt/go/work,GOFLAGS=-mod=mod" + newline + "nonsense" + newline + newline
	got := lspEnvList(text)
	want := []string{"GOROOT=/opt/go", "GOPATH=/opt/go/work", "GOFLAGS=-mod=mod"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lspEnvList = %v, want %v", got, want)
	}
}

// TestFormatThroughCommandRunsTheFormatter proves the outside formatter reads
// the buffer and answers the text to keep, with {file} filled in.
func TestFormatThroughCommandRunsTheFormatter(t *testing.T) {
	ctx := t.Context()
	got, err := (&App{}).formatThroughCommand(ctx, "", "/usr/bin/tr a-z A-Z", "/tmp/notes.go", "func main() {}"+string([]byte{10}))
	if err != nil {
		t.Fatalf("formatThroughCommand: %v", err)
	}
	if want := "FUNC MAIN() {}" + string([]byte{10}); got != want {
		t.Fatalf("formatted = %q, want %q", got, want)
	}
	named, err := (&App{}).formatThroughCommand(ctx, "", "/usr/bin/basename {file}", "/tmp/notes.go", "body")
	if err != nil {
		t.Fatalf("formatThroughCommand with {file}: %v", err)
	}
	if strings.TrimSpace(named) != "notes.go" {
		t.Fatalf("the {file} argument = %q, want the file name", named)
	}
	if _, err := (&App{}).formatThroughCommand(ctx, "", "/usr/bin/false", "/tmp/notes.go", "body"); err == nil {
		t.Fatalf("a formatter that fails must say so rather than empty the file")
	}
}

// TestLanguageEditorSavesTheBlock drives the form the way the window does: the
// page opened for one language, the fields, then Save.
func TestLanguageEditorSavesTheBlock(tst *testing.T) {
	settingsTestHome(tst)
	tst.Cleanup(func() { lsp.SetLanguages(nil) })
	state := New()
	state.settingsValues = map[string]any{}
	state.applyLSP()
	state.OpenSettingsPageForRender(settingsPageIndex("lsp"))
	state.openLSPLanguageEditor("go")
	if state.lspLanguage == nil {
		tst.Fatalf("the language form did not open")
	}
	state.lspLanguage.command = "/opt/sdk/go/bin/gopls"
	state.lspLanguage.env = "GOROOT=/opt/sdk/go" + string([]byte{10}) + "GOPATH=/opt/sdk/go/work"
	state.lspLanguage.args = "-remote=auto"
	tt := ui.NewTester(state.SettingsViewForRender(), settingsWindowWidth, settingsWindowHeight)
	tt.Frame()
	if !tt.HasText("Go") {
		tst.Fatalf("the form lacks its language name; texts = %v", tt.Texts())
	}
	if err := tt.Click(t("保存", "Save")); err != nil {
		tst.Fatalf("the form has no Save button: %v", err)
	}
	tt.Frame()
	if state.lspLanguage == nil || state.lspLanguage.key != "go" {
		tst.Fatalf("Save left the detail pane without its draft")
	}
	if state.lspLanguage.command != "/opt/sdk/go/bin/gopls" {
		tst.Fatalf("the reopened draft has command %q, want the saved one", state.lspLanguage.command)
	}
	settings := lsp.SettingsForLanguage("go")
	if settings.Command != "/opt/sdk/go/bin/gopls" {
		tst.Fatalf("command = %q", settings.Command)
	}
	if got, want := settings.Args, []string{"-remote=auto"}; !reflect.DeepEqual(got, want) {
		tst.Errorf("args = %v, want %v", got, want)
	}
	if got, want := settings.Env, []string{"GOROOT=/opt/sdk/go", "GOPATH=/opt/sdk/go/work"}; !reflect.DeepEqual(got, want) {
		tst.Errorf("env = %v, want %v", got, want)
	}
}

// TestSettingsLSPPageListsTheLanguages proves every language the servers cover
// is one row of the page, with its way into the form.
func TestSettingsLSPPageListsTheLanguages(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.OpenSettingsPageForRender(settingsPageIndex("lsp"))
	tt := ui.NewTester(state.SettingsViewForRender(), settingsWindowWidth, settingsWindowHeight)
	tt.Frame()
	for _, want := range []string{"语言", "Go", "Python", "TypeScript / JavaScript", "自动", "可执行文件", "启动参数", "环境变量", "格式化器", "保存"} {
		if !tt.HasText(want) {
			t.Fatalf("the page lacks %q; texts = %v", want, tt.Texts())
		}
	}
}
