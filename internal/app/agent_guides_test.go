package app

import "testing"

// TestAgentVersionVerdicts keeps the compatibility rule honest: the boundary is
// inclusive, a pre-release sorts below its release, and an absent CLI is missing
// rather than unsupported.
func TestAgentVersionVerdicts(t *testing.T) {
	if compareVersions("v2.1.292", "2.0.0") <= 0 {
		t.Fatal("2.1.292 should be newer than 2.0.0")
	}
	if compareVersions("2.0.0", "2.0.0") != 0 {
		t.Fatal("equal versions compare unequal")
	}
	if compareVersions("0.2.0-rc.2", "0.2.0") >= 0 {
		t.Fatal("a pre-release should sort below its release")
	}
	if compareVersions("1.18.34", "2.0.0") >= 0 {
		t.Fatal("1.18.34 should be older than 2.0.0")
	}

	if verdict, _ := agentCompatibility("claudecode", ""); verdict != "missing" {
		t.Fatalf("verdict = %q, want missing", verdict)
	}
	if verdict, required := agentCompatibility("claudecode", "v2.1.292"); verdict != "supported" || required != "2.0.0" {
		t.Fatalf("verdict=%q required=%q", verdict, required)
	}
	if verdict, _ := agentCompatibility("claudecode", "v1.0.0"); verdict != "below" {
		t.Fatalf("verdict = %q, want below", verdict)
	}
	if _, ok := agentGuideFor("not-an-agent"); ok {
		t.Fatal("an unknown kind should have no guide")
	}
}
