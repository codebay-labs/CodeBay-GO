package contextlaunch

import "testing"

func TestCodexWireModelNamesDoNotExpandOfficialCatalog(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{`"provider-a/flash"`, "provider-a/flash"}, {"provider-a/flash", "provider-a/flash"}, {"gpt-6.3-astra", "gpt-6.3-astra"}, {`["gateway","provider-a/flash"]`, ""}, {"provider-a/../flash", ""}, {"provider-a//flash", ""}, {"https://provider-a/flash", ""}} {
		if got := CodexWireModelName(tc.input); got != tc.want {
			t.Fatalf("%q: got %q want %q", tc.input, got, tc.want)
		}
	}
	if CodexModelName("provider-a/flash") != "" {
		t.Fatal("qualified id must not widen official catalog resolver")
	}
}
