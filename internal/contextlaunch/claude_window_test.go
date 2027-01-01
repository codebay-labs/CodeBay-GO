package contextlaunch

import "testing"

func TestClaudeDeclaredModelWindow(t *testing.T) {
	for _, tc := range []struct{ selected, wire string }{
		{"provider-a/deepseek-fixture[1m]", "provider-a/deepseek-fixture"},
		{`"provider-a/deepseek-fixture[1m]"`, "provider-a/deepseek-fixture"},
		{"vendor/deepseek-fixture[1m]", "vendor/deepseek-fixture"},
		{"claude-sonnet-4-6[1m]", "claude-sonnet-4-6"},
		{"default[1m]", ""},
		{"sonnet[1m]", ""},
		{"opus[1m]", ""},
		{"claude-opus-4-6-latest[1m]", ""},
		{"deepseek-fixture[1m]", ""},
		{"provider-a/deepseek-fixture", ""},
		{"provider-a/deepseek-fixture[200k]", ""},
		{"provider-a/deepseek-fixture[1m][1m]", ""},
		{"provider-a/../deepseek-fixture[1m]", ""},
		{"/deepseek-fixture[1m]", ""},
		{"provider-a//deepseek-fixture[1m]", ""},
		{"provider-a/deepseek-fixture [1m]", ""},
		{"provider-a/deepseek-fixture\n[1m]", ""},
		{"provider-a/deepseek-fixture[1M]", ""},
		{`["provider-a","deepseek-fixture[1m]"]`, ""},
	} {
		wire, window := ClaudeDeclaredModelWindow(tc.selected)
		wantWindow := 0
		if tc.wire != "" {
			wantWindow = 1_000_000
		}
		if wire != tc.wire || window != wantWindow {
			t.Errorf("selector %q: got %q/%d, want %q/%d", tc.selected, wire, window, tc.wire, wantWindow)
		}
	}
}
