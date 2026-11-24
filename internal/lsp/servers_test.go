package lsp

import "testing"

// TestCommonLanguagesResolve pins the catalog the settings page advertises:
// every language VS Code handles out of the box has a server here, with the
// language id its client expects.
func TestCommonLanguagesResolve(t *testing.T) {
	cases := []struct {
		path, id, language string
	}{
		{"/tmp/App.swift", "sourcekit-lsp", "swift"},
		{"/tmp/Main.java", "jdtls", "java"},
		{"/tmp/Program.cs", "csharp-ls", "csharp"},
		{"/tmp/app.rb", "ruby-lsp", "ruby"},
		{"/tmp/index.php", "intelephense", "php"},
		{"/tmp/Main.kt", "kotlin-language-server", "kotlin"},
		{"/tmp/init.lua", "lua-language-server", "lua"},
		{"/tmp/main.zig", "zls", "zig"},
		{"/tmp/Main.hs", "haskell-language-server", "haskell"},
		{"/tmp/main.dart", "dart", "dart"},
		{"/tmp/run.sh", "bash-language-server", "shellscript"},
		{"/tmp/ci.yaml", "yaml-language-server", "yaml"},
		{"/tmp/tsconfig.json", "json-language-server", "json"},
		{"/tmp/settings.jsonc", "json-language-server", "jsonc"},
		{"/tmp/index.html", "html-language-server", "html"},
		{"/tmp/site.scss", "css-language-server", "scss"},
		{"/tmp/README.md", "marksman", "markdown"},
		{"/tmp/App.vue", "vue-language-server", "vue"},
		{"/tmp/App.svelte", "svelte-language-server", "svelte"},
		{"/tmp/main.tf", "terraform-ls", "terraform"},
		{"/tmp/config.toml", "taplo", "toml"},
	}
	for _, tc := range cases {
		spec := SpecForPath(tc.path)
		if spec == nil || spec.ID != tc.id {
			t.Errorf("SpecForPath(%s) = %+v, want %s", tc.path, spec, tc.id)
			continue
		}
		if got := LanguageIDForPath(tc.path); got != tc.language {
			t.Errorf("LanguageIDForPath(%s) = %q, want %q", tc.path, got, tc.language)
		}
	}
}

// TestEverySpecIsOfferable guards the catalog: a spec without an install hint
// cannot open the missing-server prompt, and one without extensions or a
// command can never be started.
func TestEverySpecIsOfferable(t *testing.T) {
	seen := map[string]bool{}
	for _, spec := range Specs() {
		if seen[spec.ID] {
			t.Fatalf("duplicate spec id %q", spec.ID)
		}
		seen[spec.ID] = true
		if spec.ID == "" || spec.Name == "" || spec.Command == "" {
			t.Errorf("spec %+v lacks id, name or command", spec)
		}
		if len(spec.Extensions) == 0 {
			t.Errorf("spec %q handles no extension", spec.ID)
		}
		if InstallHint(spec) == "" {
			t.Errorf("spec %q has no install hint, so nothing can prompt for it", spec.ID)
		}
		if len(spec.InstallCommand) > 0 && spec.InstallCommand[0] == "" {
			t.Errorf("spec %q has an empty installer argv", spec.ID)
		}
	}
}
