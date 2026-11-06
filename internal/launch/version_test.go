package launch

import "testing"

// TestParseVersion covers the shapes CLIs actually print.
func TestParseVersion(t *testing.T) {
	cases := map[string]string{
		"2.1.292 (Claude Code)": "v2.1.292",
		"codex-cli 0.162.1":     "v0.162.1",
		"v1.3.0":                "v1.3.0",
		"opencode 2.0.32\nmore": "v2.0.32",
		"dsh 0.2.0-rc.2":        "v0.2.0-rc.2",
	}
	for input, want := range cases {
		got, err := ParseVersion(input)
		if err != nil {
			t.Fatalf("%q: %v", input, err)
		}
		if got != want {
			t.Fatalf("%q = %q, want %q", input, got, want)
		}
	}
	for _, input := range []string{"", "no numbers here", "usage: cli [options]"} {
		if _, err := ParseVersion(input); err == nil {
			t.Fatalf("%q should have no version", input)
		}
	}
}
