package contextlaunch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const dshWindowPatch = `- id: llm-pi-ai
  config:
    providers:
      magpie:
        defaultMaxTokens: 512
        models:
          - id: provider-a/flash
            contextWindow: 1000000
          - id: provider-a/flash-bailian
            contextWindow: 870000
            maxTokens: 2048
      another:
        models:
          - id: provider-a/flash
            contextWindow: 272000
`

func TestReadDSHModelWindow(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".dsh")
	profile := filepath.Join(root, "profiles", "acp", "cordis.patch.yml")
	if err := os.MkdirAll(filepath.Dir(profile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, []byte(dshWindowPatch), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home}
	argv := []string{"dsh", "--profile=acp"}
	wrapped, _ := json.Marshal(`["magpie","provider-a/flash"]`)
	for _, tc := range []struct {
		model             string
		window, maxOutput int
	}{
		{`["magpie","provider-a/flash"]`, 1000000, 0},
		{string(wrapped), 1000000, 0},
		{`["magpie","provider-a/flash-bailian"]`, 870000, 2048},
		{`["another","provider-a/flash"]`, 272000, 0},
		{`["unknown","provider-a/flash"]`, 0, 0},
		{`["magpie","flash"]`, 0, 0},
		{`provider-a/flash`, 0, 0},
		{`["magpie","provider-a/flash","extra"]`, 0, 0},
	} {
		w, m := ReadDSHModelWindow(argv, env, tc.model)
		if w != tc.window || m != tc.maxOutput {
			t.Fatalf("selector %q: got %d/%d, want %d/%d", tc.model, w, m, tc.window, tc.maxOutput)
		}
	}
	// Explicit DSH_HOME wins over the process/launch HOME and last overlay wins.
	overlay := filepath.Join(home, "overlay.yml")
	if err := os.WriteFile(overlay, []byte(strings.ReplaceAll(dshWindowPatch, "1000000", "4000")), 0600); err != nil {
		t.Fatal(err)
	}
	got, out := ReadDSHModelWindow(append(argv, "--patch", overlay), []string{"HOME=/nonexistent", "DSH_HOME=" + root}, `["magpie","provider-a/flash"]`)
	if got != 4000 || out != 0 {
		t.Fatalf("effective overlay: %d/%d", got, out)
	}
	if w, _ := ReadDSHModelWindow(append(argv, "--patch", overlay, "--patch", overlay), env, `["magpie","provider-a/flash"]`); w != 0 {
		t.Fatal("ambiguous duplicate patch accepted")
	}
	if w, _ := ReadDSHModelWindow(append(argv, "--patch", "relative.yml"), env, `["magpie","provider-a/flash"]`); w != 0 {
		t.Fatal("relative patch guessed from wrong cwd")
	}
	if w, _ := ReadDSHModelWindow([]string{"ssh", "remote", "dsh", "--profile", "acp"}, env, `["magpie","provider-a/flash"]`); w != 0 {
		t.Fatal("remote executor used local config")
	}
}

func TestReadDSHModelWindowInvalidConfig(t *testing.T) {
	root := t.TempDir()
	profile := filepath.Join(root, "profiles", "acp", "cordis.patch.yml")
	if err := os.MkdirAll(filepath.Dir(profile), 0700); err != nil {
		t.Fatal(err)
	}
	argv, env := []string{"dsh", "--profile", "acp"}, []string{"DSH_HOME=" + root}
	for name, body := range map[string]string{
		"quoted":             strings.Replace(dshWindowPatch, "1000000", `"1000000"`, 1),
		"float":              strings.Replace(dshWindowPatch, "1000000", `1000000.0`, 1),
		"env":                strings.Replace(dshWindowPatch, "1000000", `${DSH_WINDOW}`, 1),
		"too_large":          strings.Replace(dshWindowPatch, "1000000", `9999999999`, 1),
		"negative":           strings.Replace(dshWindowPatch, "1000000", `-1`, 1),
		"duplicate_model":    strings.Replace(dshWindowPatch, "          - id: provider-a/flash-bailian", "          - id: provider-a/flash\n            contextWindow: 4000\n          - id: provider-a/flash-bailian", 1),
		"duplicate_field":    strings.Replace(dshWindowPatch, "contextWindow: 1000000", "contextWindow: 1000000\n            contextWindow: 4000", 1),
		"duplicate_entry":    dshWindowPatch + dshWindowPatch,
		"multiple_documents": dshWindowPatch + "---\n" + dshWindowPatch,
		"override":           strings.Replace(dshWindowPatch, "        defaultMaxTokens: 512", "        modelOverrides:\n          provider-a/flash:\n            contextWindow: 4000\n        defaultMaxTokens: 512", 1),
		"missing":            strings.Replace(dshWindowPatch, "            contextWindow: 1000000\n", "", 1),
		"invalid_output":     strings.Replace(dshWindowPatch, "contextWindow: 1000000", "contextWindow: 1000000\n            maxTokens: 1000001", 1),
		"merge":              strings.Replace(dshWindowPatch, "            contextWindow: 1000000", "            <<: {contextWindow: 1000000}", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(profile, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			if w, m := ReadDSHModelWindow(argv, env, `["magpie","provider-a/flash"]`); w != 0 || m != 0 {
				t.Fatalf("unsafe window %d/%d from %s", w, m, name)
			}
		})
	}
	if err := os.WriteFile(profile, []byte(dshWindowPatch), 0600); err != nil {
		t.Fatal(err)
	}
	if w, _ := ReadDSHModelWindow(append(argv, "--patch", filepath.Join(root, "absent.yml")), env, `["magpie","provider-a/flash"]`); w != 0 {
		t.Fatal("missing explicit overlay ignored")
	}
}
