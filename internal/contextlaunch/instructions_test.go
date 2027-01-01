package contextlaunch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestInstructionPatchPreservesDSHProfile(t *testing.T) {
	original := []byte(`- id: llm-pi-ai
  config:
    unrelated: leave-out
- id: system-prompt
  name: '@deepseek-ai/dsh-system-prompt'
  config:
    personaPrefix: original
    personaSuffix: existing
    includeRuntimeContext: false
    toolOrder: [read, write]
`)
	patch, err := instructionPatch(original, "extra")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		ID     string
		Config map[string]any
	}
	if err := yaml.Unmarshal(patch, &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].ID != "system-prompt" || strings.Contains(string(patch), "leave-out") {
		t.Fatal("unrelated config copied")
	}
	c := entries[0].Config
	if c["personaPrefix"] != "original" || c["personaSuffix"] != "existing\n\nextra" || c["includeRuntimeContext"] != false || len(c["toolOrder"].([]any)) != 2 {
		t.Fatal("DSH configuration not preserved")
	}
	if _, err := instructionPatch([]byte(strings.Replace(string(original), "personaSuffix: existing", "personaSuffix: {dynamic: true}", 1)), "extra"); err == nil {
		t.Fatal("dynamic suffix overwritten")
	}
}

func TestOpenCodeInstructionsAreIsolated(t *testing.T) {
	source, dir := t.TempDir(), t.TempDir()
	for file, data := range map[string]string{"AGENTS.md": "original", "opencode.json": "{}"} {
		if err := os.WriteFile(filepath.Join(source, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	env, err := openCodeInstructions(dir, t.TempDir(), []string{"OPENCODE_CONFIG_DIR=" + source, "OPENCODE_CONFIG=overlay"}, "extra")
	if err != nil {
		if os.IsPermission(err) {
			t.Skip("symlinks unavailable")
		}
		t.Fatal(err)
	}
	m, _ := envToMap(env)
	if m["OPENCODE_CONFIG_DIR"] != dir || m["OPENCODE_CONFIG"] != "overlay" {
		t.Fatal("provider overlay lost")
	}
	for file, want := range map[string]string{filepath.Join(dir, "AGENTS.md"): "original\n\nextra", filepath.Join(source, "AGENTS.md"): "original", filepath.Join(dir, "opencode.json"): "{}"} {
		raw, err := os.ReadFile(file)
		if err != nil || string(raw) != want {
			t.Fatal("unexpected config content", err)
		}
	}
}

func TestOMPInstructionsKeepExistingAppend(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "custom.md")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"omp", "acp", "--append-system-prompt=custom.md"}, {"omp", "acp", "--append-system-prompt", "original"}} {
		prep, err := ompInstructions(dir, PreparedAgent{Argv: args}, "extra")
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimPrefix(prep.Argv[len(args)-1], "--append-system-prompt=")
		if prep.Cleanup != nil {
			raw, err := os.ReadFile(got)
			prep.Cleanup()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(got); !os.IsNotExist(err) {
				t.Fatal("temporary prompt not removed")
			}
			got = string(raw)
		}
		if got != "original\n\nextra" {
			t.Fatal("OMP prompt lost user text")
		}
		if raw, err := os.ReadFile(source); err != nil || string(raw) != "original" {
			t.Fatal("changed source prompt")
		}
	}
}
