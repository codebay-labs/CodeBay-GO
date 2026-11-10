package dshembed

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const providerPatch = `# CodeBay test patch
- id: llm-pi-ai # magpie
  config:
    providers:
      - id: pi-ai
        baseUrl: https://example.invalid
- id: agent-default-model # magpie
  config:
    provider: pi-ai
    model: cheap
`

const nestedPatch = `# comment before the entries
- insert:
    - id: codebay-embed
      name: "@codebay/dsh-embed"
- id: llm-pi-ai
  config:
    providers: []
`

func TestSplitPatchSegments(t *testing.T) {
	segments := splitPatchSegments(nestedPatch)
	if len(segments) != 2 {
		t.Fatalf("got %d segments, want 2: %+v", len(segments), segments)
	}
	// A top-level "insert:" entry has no id of its own; only "id:" entries are
	// named. Both still split as separate entries.
	if segments[0].id != "" {
		t.Fatalf("first segment id = %q, want empty", segments[0].id)
	}
	if !strings.HasPrefix(segments[0].text, "- insert:") {
		t.Fatalf("first segment is not the insert entry: %q", segments[0].text)
	}
	if !strings.Contains(segments[0].text, `name: "@codebay/dsh-embed"`) {
		t.Fatalf("nested line was dropped: %q", segments[0].text)
	}
	if segments[1].id != "llm-pi-ai" {
		t.Fatalf("second segment id = %q, want llm-pi-ai", segments[1].id)
	}

	empty := splitPatchSegments("# only a comment\n[]\n")
	if len(empty) != 0 {
		t.Fatalf("template patch produced segments: %+v", empty)
	}
}

// writePatch writes a profile patch file under root/profiles/<name>/.
func writePatch(t *testing.T, root, profile, content string) string {
	t.Helper()
	dir := filepath.Join(root, "profiles", profile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "cordis.patch.yml")
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestProviderSegments(t *testing.T) {
	t.Run("first complete profile wins", func(t *testing.T) {
		root := t.TempDir()
		writePatch(t, root, "dsh-tui", "- id: llm-pi-ai\n  config:\n    providers: []\n")
		webRequested := writePatch(t, root, "web", providerPatch)
		writePatch(t, root, "desktop", providerPatch)

		segments, source, warning := providerSegments(filepath.Join(root, "profiles"))
		if warning != "" {
			t.Fatalf("unexpected warning: %s", warning)
		}
		if source != webRequested {
			t.Fatalf("source = %q, want %q", source, webRequested)
		}
		if len(segments) != 2 {
			t.Fatalf("got %d segments, want 2", len(segments))
		}
		if !strings.Contains(segments[0], "- id: llm-pi-ai") {
			t.Fatalf("first segment is not llm-pi-ai: %q", segments[0])
		}
		if !strings.Contains(segments[1], "- id: agent-default-model") {
			t.Fatalf("second segment is not agent-default-model: %q", segments[1])
		}
		if !strings.Contains(segments[0], "baseUrl: https://example.invalid") {
			t.Fatalf("nested provider settings were not copied: %q", segments[0])
		}
	})

	t.Run("profile missing one entry is skipped", func(t *testing.T) {
		root := t.TempDir()
		writePatch(t, root, "dsh-tui", "- id: llm-pi-ai\n  config: {}\n")
		writePatch(t, root, "web", "- id: llm-pi-ai\n  config: {}\n")
		desktop := writePatch(t, root, "desktop", providerPatch)

		segments, source, warning := providerSegments(filepath.Join(root, "profiles"))
		if warning != "" {
			t.Fatalf("unexpected warning: %s", warning)
		}
		if source != desktop {
			t.Fatalf("source = %q, want %q", source, desktop)
		}
		if len(segments) != 2 {
			t.Fatalf("got %d segments, want 2", len(segments))
		}
	})

	t.Run("no usable profile warns", func(t *testing.T) {
		root := t.TempDir()
		writePatch(t, root, "web", "# no providers here\n[]\n")

		segments, _, warning := providerSegments(filepath.Join(root, "profiles"))
		if len(segments) != 0 {
			t.Fatalf("unexpected segments: %+v", segments)
		}
		if warning == "" {
			t.Fatal("expected a warning when no profile defines the providers")
		}
		if !strings.Contains(warning, "llm-pi-ai") || !strings.Contains(warning, "agent-default-model") {
			t.Fatalf("warning does not name the entries: %s", warning)
		}
	})
}

func TestAppendPatchSegments(t *testing.T) {
	segments := splitPatchSegments(providerPatch)
	var texts []string
	for _, segment := range segments {
		texts = append(texts, segment.text)
	}

	t.Run("template marker is replaced", func(t *testing.T) {
		content, added := appendPatchSegments("# template\n[]\n", texts)
		if !added {
			t.Fatal("expected the segments to be appended")
		}
		for _, line := range strings.Split(content, "\n") {
			if strings.TrimSpace(line) == "[]" {
				t.Fatalf("empty-array marker survived:\n%s", content)
			}
		}
		if strings.Count(content, "- id: llm-pi-ai") != 1 || strings.Count(content, "- id: agent-default-model") != 1 {
			t.Fatalf("segments were not appended once each:\n%s", content)
		}
	})

	t.Run("second run is a no-op", func(t *testing.T) {
		first, _ := appendPatchSegments("[]\n", texts)
		second, added := appendPatchSegments(first, texts)
		if added {
			t.Fatalf("duplicate append:\n%s", second)
		}
		if second != first {
			t.Fatalf("content changed on a no-op append:\n%s\n---\n%s", first, second)
		}
	})

	t.Run("existing entry is preserved", func(t *testing.T) {
		existing := "# hand edited\n- id: agent-default-model\n  config:\n    model: mine\n[]\n"
		content, added := appendPatchSegments(existing, texts)
		if !added {
			t.Fatal("expected the missing entry to be appended")
		}
		if !strings.Contains(content, "model: mine") {
			t.Fatalf("hand-written entry was dropped:\n%s", content)
		}
		if strings.Count(content, "- id: agent-default-model") != 1 {
			t.Fatalf("agent-default-model was duplicated:\n%s", content)
		}
		if strings.Count(content, "- id: llm-pi-ai") != 1 {
			t.Fatalf("llm-pi-ai was not appended:\n%s", content)
		}
	})
}

func writePackageJSON(t *testing.T, dir, content string) string {
	t.Helper()
	name := filepath.Join(dir, "package.json")
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestAppendBundle(t *testing.T) {
	dir := t.TempDir()
	pkg := writePackageJSON(t, dir, `{
  "name": "codebay",
  "dependencies": {},
  "dsh": {
    "profile": {
      "bundles": ["@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app"]
    }
  }
}`)

	if err := appendBundle(pkg); err != nil {
		t.Fatal(err)
	}
	if err := appendBundle(pkg); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(pkg)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Dependencies map[string]string `json:"dependencies"`
		DSH          struct {
			Profile struct {
				Bundles []string `json:"bundles"`
			} `json:"profile"`
		} `json:"dsh"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("package.json is not valid JSON: %v\n%s", err, raw)
	}
	bundles := doc.DSH.Profile.Bundles
	if len(bundles) != 3 {
		t.Fatalf("bundles = %v, want 3 entries", bundles)
	}
	if bundles[len(bundles)-1] != pluginPackageName {
		t.Fatalf("plugin is not last: %v", bundles)
	}
	if strings.Count(string(raw), pluginPackageName) != 1 {
		t.Fatalf("plugin listed more than once:\n%s", raw)
	}
	if doc.Dependencies == nil {
		t.Fatalf("dependencies field was dropped:\n%s", raw)
	}
}

func TestAppendBundleCreatesShape(t *testing.T) {
	dir := t.TempDir()
	pkg := writePackageJSON(t, dir, `{"name": "codebay"}`)

	if err := appendBundle(pkg); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pkg)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		DSH struct {
			Profile struct {
				Bundles []string `json:"bundles"`
			} `json:"profile"`
		} `json:"dsh"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("package.json is not valid JSON: %v\n%s", err, raw)
	}
	if len(doc.DSH.Profile.Bundles) != 1 || doc.DSH.Profile.Bundles[0] != pluginPackageName {
		t.Fatalf("dsh.profile.bundles = %v, want [%s]", doc.DSH.Profile.Bundles, pluginPackageName)
	}
}

func TestMarkerCurrent(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "current", raw: `{"version":1,"pluginVersion":"0.4.1","dsh":"0.2.2-rc.1"}`, want: true},
		{name: "old schema", raw: `{"version":0,"pluginVersion":"0.2.0"}`, want: false},
		{name: "old plugin", raw: `{"version":1,"pluginVersion":"0.4.0"}`, want: false},
		{name: "garbage", raw: `not json`, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, markerFile), []byte(tt.raw), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := markerCurrent(dir); got != tt.want {
				t.Fatalf("markerCurrent(%s) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}

	missing := t.TempDir()
	if markerCurrent(missing) {
		t.Fatal("a profile without a marker must not be current")
	}
}

func TestMaterializePlugin(t *testing.T) {
	root := t.TempDir()
	profiles := filepath.Join(root, "profiles")
	writePatch(t, root, "web", providerPatch)

	dir := filepath.Join(profiles, "codebay")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	patch := filepath.Join(dir, "cordis.patch.yml")
	if err := os.WriteFile(patch, []byte("# CodeBay profile\n[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := writePackageJSON(t, dir, `{"name":"codebay","dependencies":{},"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base"]}}}`)

	if warning, err := materializePlugin(dir, profiles, "0.2.2-rc.1"); err != nil || warning != "" {
		t.Fatalf("materializePlugin() = %q, %v", warning, err)
	}

	if !markerCurrent(dir) {
		t.Fatal("marker was not written")
	}
	raw, err := os.ReadFile(filepath.Join(dir, markerFile))
	if err != nil {
		t.Fatal(err)
	}
	var got marker
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("marker is not JSON: %v", err)
	}
	if got.Version != markerVersion || got.PluginVersion != pluginVersion || got.DSH != "0.2.2-rc.1" {
		t.Fatalf("marker = %+v", got)
	}

	if !pluginInstalled(dir) {
		t.Fatal("plugin files or node_modules link are missing")
	}
	client, err := os.ReadFile(filepath.Join(dir, "plugins", "@codebay", "dsh-embed", "lib", "client.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(client), "__CODEBAY_DSH__") {
		t.Fatal("embedded client.js does not look like the embed plugin")
	}
	linked, err := os.ReadFile(filepath.Join(pluginLink(dir), "lib", "client.js"))
	if err != nil {
		t.Fatalf("node_modules link is not readable: %v", err)
	}
	if string(linked) != string(client) {
		t.Fatal("node_modules link points at different content")
	}

	if _, err := os.Stat(patch + ".bak"); err != nil {
		t.Fatalf("patch backup missing: %v", err)
	}
	patchContent, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	text := string(patchContent)
	for _, want := range []string{"- id: llm-pi-ai", "- id: agent-default-model", "pi-ai",
		"- id: ui-settings-general", `welcomeNoticeVersion: "2026-09-28.1"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("patch does not contain %q:\n%s", want, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "[]" {
			t.Fatalf("template marker survived:\n%s", text)
		}
	}

	pkgContent, err := os.ReadFile(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(pkgContent), pluginPackageName) != 1 {
		t.Fatalf("bundle entry missing or duplicated:\n%s", pkgContent)
	}

	// A missing node_modules link must be detected, so the next Ensure repairs it.
	if err := os.RemoveAll(pluginLink(dir)); err != nil {
		t.Fatal(err)
	}
	if pluginInstalled(dir) {
		t.Fatal("pluginInstalled() = true without the node_modules link")
	}

	// A second run must not duplicate anything, so a user can rerun CodeBay
	// without growing the profile.
	if _, err := materializePlugin(dir, profiles, "0.2.2-rc.1"); err != nil {
		t.Fatal(err)
	}
	if !pluginInstalled(dir) {
		t.Fatal("plugin link was not restored")
	}
	again, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != text {
		t.Fatalf("second materialization changed the patch:\n%s\n---\n%s", text, again)
	}
	pkgAgain, err := os.ReadFile(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if string(pkgAgain) != string(pkgContent) {
		t.Fatalf("second materialization changed package.json:\n%s\n---\n%s", pkgContent, pkgAgain)
	}
}

func TestAppendProviderEntriesCreatesMissingPatch(t *testing.T) {
	root := t.TempDir()
	profiles := filepath.Join(root, "profiles")
	writePatch(t, root, "web", providerPatch)

	dir := filepath.Join(profiles, "codebay")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	patch := filepath.Join(dir, "cordis.patch.yml")
	if warning, err := appendProviderEntries(patch, profiles); err != nil || warning != "" {
		t.Fatalf("appendProviderEntries() = %q, %v", warning, err)
	}
	raw, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "- id: llm-pi-ai") {
		t.Fatalf("patch was not created with the provider entries:\n%s", raw)
	}
}

func TestAppendProviderEntriesWarnsWithoutProfiles(t *testing.T) {
	root := t.TempDir()
	profiles := filepath.Join(root, "profiles")
	dir := filepath.Join(profiles, "codebay")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if warning, err := appendProviderEntries(filepath.Join(dir, "cordis.patch.yml"), profiles); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if warning == "" {
		t.Fatal("expected a warning when no template profile exists")
	}
}

func TestCopyTree(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "lib", "client.js"), []byte("client"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "copy")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "lib", "client.js"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "client" {
		t.Fatalf("copied content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "package.json")); err != nil {
		t.Fatalf("top-level file was not copied: %v", err)
	}
}

func TestMaterializePluginWithoutProviders(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "profiles", "codebay")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writePackageJSON(t, dir, `{"name":"codebay"}`)
	patch := filepath.Join(dir, "cordis.patch.yml")
	if err := os.WriteFile(patch, []byte("# template\n[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	warning, err := materializePlugin(dir, filepath.Join(root, "profiles"), "")
	if err != nil {
		t.Fatal(err)
	}
	if warning == "" {
		t.Fatal("expected a warning when no template profile provides the providers")
	}
	if markerCurrent(dir) {
		t.Fatal("marker must not be written while the provider copy is missing")
	}
	if !pluginInstalled(dir) {
		t.Fatal("the plugin must still be materialized")
	}
}

func TestMaterializePluginAcceptsExistingProviderEntries(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "profiles", "codebay")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writePackageJSON(t, dir, `{"name":"codebay"}`)
	patch := filepath.Join(dir, "cordis.patch.yml")
	if err := os.WriteFile(patch, []byte("# hand written\n"+providerPatch), 0o644); err != nil {
		t.Fatal(err)
	}

	warning, err := materializePlugin(dir, filepath.Join(root, "profiles"), "")
	if err != nil {
		t.Fatal(err)
	}
	if warning != "" {
		t.Fatalf("unexpected warning: %s", warning)
	}
	if !markerCurrent(dir) {
		t.Fatal("marker was not written for a profile that already has the providers")
	}
	raw, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), "- id: llm-pi-ai") != 1 {
		t.Fatalf("existing provider entry was duplicated:\n%s", raw)
	}
}

// An embedded view cannot stop on the product preview notice: the profile is
// born with that copy version already acknowledged.
func TestMaterializeWritesWelcomeNotice(t *testing.T) {
	root := t.TempDir()
	profiles := filepath.Join(root, "profiles")
	dir := filepath.Join(profiles, "codebay")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	patch := filepath.Join(dir, "cordis.patch.yml")
	if err := os.WriteFile(patch, []byte("# CodeBay profile\n[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writePackageJSON(t, dir, `{"name":"codebay","dependencies":{},"dsh":{"profile":{"bundles":[]}}}`)

	if _, err := materializePlugin(dir, profiles, "0.2.2-rc.1"); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{"- id: ui-settings-general", "name: \"@deepseek-ai/dsh-client-ui-settings-general\"", `welcomeNoticeVersion: "2026-09-28.1"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("patch does not pre-acknowledge the notice (%q missing):\n%s", want, text)
		}
	}
}

// The acknowledgement is the user's once made: a version already in the patch
// (for example one the page wrote) must survive materialization untouched.
func TestAppendWelcomeNoticeKeepsAnExistingVersion(t *testing.T) {
	dir := t.TempDir()
	patch := filepath.Join(dir, "cordis.patch.yml")
	existing := "- id: ui-settings-general\n  name: \"@deepseek-ai/dsh-client-ui-settings-general\"\n  config:\n    welcomeNoticeVersion: \"2027-01-01.1\"\n"
	if err := os.WriteFile(patch, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := appendWelcomeNotice(patch); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(patch)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != existing {
		t.Fatalf("appendWelcomeNotice() rewrote an existing acknowledgement:\n%s", raw)
	}
}
