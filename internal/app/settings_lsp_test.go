package app

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// TestSettingsLSPPageListsTheServers proves the page names the built-ins, says
// what each takes, and keeps the way in for a server nobody ships.
func TestSettingsLSPPageListsTheServers(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.OpenSettingsPageForRender(settingsPageIndex("lsp"))
	tt := ui.NewTester(state.SettingsViewForRender(), 720, 640)
	tt.Frame()

	for _, want := range []string{
		"语言服务", "常见语言", "gopls", "typescript-language-server", "clangd",
		"自定义服务器", "添加语言服务器", "手动安装",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the language server page lacks %q; texts = %v", want, tt.Texts())
		}
	}
}

// TestCustomLSPServersRoundTrip covers the settings shape both ways, including
// the row the page must drop: no command, nothing to start.
func TestCustomLSPServersRoundTrip(t *testing.T) {
	values := map[string]any{"lsp": map[string]any{"servers": []any{
		map[string]any{
			"id": "swift", "name": "sourcekit-lsp", "command": "/usr/bin/sourcekit-lsp",
			"args":       []any{"-log"},
			"extensions": []any{"SWIFT", ".h"},
			"languageId": "swift",
		},
		// No command: the resolver could not start it, so the page has no use
		// for it either.
		map[string]any{"extensions": []any{".zig"}},
	}}}
	servers := lspSettingsServers(values)
	if len(servers) != 1 {
		t.Fatalf("servers = %+v, want the one with a command", servers)
	}
	if got, want := servers[0].Extensions, []string{".swift", ".h"}; !reflect.DeepEqual(got, want) {
		t.Errorf("extensions = %v, want %v", got, want)
	}
	if got, want := servers[0].Args, []string{"-log"}; !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
	again := lspSettingsServers(map[string]any{"lsp": map[string]any{"servers": lspServersValue(servers)}})
	if !reflect.DeepEqual(servers, again) {
		t.Fatalf("written list reads back as %+v, want %+v", again, servers)
	}
}

// TestApplyCustomLSPResolvesBeforeBuiltins proves a hand-added server is what
// an editor opened later reaches for, even on an extension nothing shipped.
func TestApplyCustomLSPResolvesBeforeBuiltins(t *testing.T) {
	settingsTestHome(t)
	defer lsp.SetCustom(nil)
	state := New()
	state.settingsValues = map[string]any{"lsp": map[string]any{"servers": []any{map[string]any{
		"id": "swift", "name": "sourcekit-lsp", "command": "sourcekit-lsp",
		"extensions": []any{".swift"}, "languageId": "swift",
	}}}}
	state.applyCustomLSP()

	spec := lsp.SpecForPath("/tmp/App.swift")
	if spec == nil || spec.ID != "swift" {
		t.Fatalf("SpecForPath(.swift) = %+v, want the custom server", spec)
	}
	if got := lsp.LanguageIDForPath("/tmp/App.swift"); got != "swift" {
		t.Fatalf("language = %q, want swift", got)
	}
	if spec := lsp.SpecForPath("/tmp/main.go"); spec == nil || spec.ID != "gopls" {
		t.Fatalf("a built-in extension should still resolve: %+v", spec)
	}
}
