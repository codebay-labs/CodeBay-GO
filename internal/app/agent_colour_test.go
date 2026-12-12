package app

import "testing"

// TestAgentMarkColours pins the marks to the Swift app's AgentAccent table: these
// are the agents' own hues, not the chrome palette's roles.
func TestAgentMarkColours(t *testing.T) {
	light := Light()
	cases := map[string]uint32{
		"claudeCode": 0xD97757,
		"codex":      0x10A37F,
		"openCode":   0x18181B,
		"deepSeek":    0x4D6BFE,
		"antigravity": 0x4285F4,
		"omp":         0xF59E0B,
		"pi":         0xF09082,
	}
	for kind, want := range cases {
		if got := agentColor(light, agentKind(kind)); got != hex(want) {
			t.Fatalf("%s mark = %v, want %06X", kind, got, want)
		}
	}

	// The near-black mark needs the light end in a dark window, or it vanishes.
	dark := Dark()
	if got := agentColor(dark, agentKind("openCode")); got == hex(0x18181B) {
		t.Fatal("the openCode mark stays near black in the dark window")
	}
	if AgentIcon("antigravity") == nil {
		t.Fatal("expected embedded antigravity.svg icon to parse")
	}
}
