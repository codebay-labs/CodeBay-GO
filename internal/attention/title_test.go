package attention

import "testing"

func adopt(t *testing.T, raw string, agent *Agent) (Adoption, bool) {
	t.Helper()
	return Adopt(raw, agent)
}

func TestBrailleFrameIsWorking(t *testing.T) {
	a, ok := adopt(t, "\u280B Fix the parser", &Agent{ShortName: "claude"})
	if !ok || a.Activity != ActivityWorking || a.Title != "Fix the parser" {
		t.Fatalf("got %+v ok=%v", a, ok)
	}
}

func TestQuarterCircleFrameIsWorking(t *testing.T) {
	if got := ActivityOf("\u25D0 Refactor", &Agent{ShortName: "claude"}); got != ActivityWorking {
		t.Fatalf("got %q", got)
	}
}

func TestAnimationCollapsesToOneLabel(t *testing.T) {
	frames := []string{"\u280B", "\u2819", "\u2839", "\u2838"}
	for _, f := range frames {
		if got := DisplayLabel(f + " Claude Code"); got != "Claude Code" {
			t.Errorf("frame %q: got %q", f, got)
		}
	}
}

func TestClaudeIdleMarker(t *testing.T) {
	a, ok := adopt(t, "\u2733 Claude Code", &Agent{ShortName: "claude"})
	if !ok || a.Activity != ActivityIdle || a.Title != "Claude Code" {
		t.Fatalf("got %+v ok=%v", a, ok)
	}
}

func TestNamedAgentWithoutStatusIsIdle(t *testing.T) {
	if got := ActivityOf("Codex", &Agent{ShortName: "codex"}); got != ActivityIdle {
		t.Errorf("Codex: got %q", got)
	}
	if got := ActivityOf("Claude Code \u2014 my-app", &Agent{ShortName: "claude"}); got != ActivityIdle {
		t.Errorf("named without status: got %q", got)
	}
}

func TestActionRequiredWaits(t *testing.T) {
	if got := ActivityOf("Codex - action required", &Agent{ShortName: "codex"}); got != ActivityWaiting {
		t.Errorf("action required: got %q", got)
	}
	if got := ActivityOf("Claude Code: waiting for approval", &Agent{ShortName: "claude"}); got != ActivityWaiting {
		t.Errorf("waiting for approval: got %q", got)
	}
}

func TestGeminiWaitingGlyph(t *testing.T) {
	if got := ActivityOf("\u270B", nil); got != ActivityWaiting {
		t.Fatalf("got %q", got)
	}
}

func TestPlainShellTitleIsNotAdopted(t *testing.T) {
	for _, title := range []string{"~/src/codebay", "zsh", "", "   "} {
		if _, ok := adopt(t, title, nil); ok {
			t.Errorf("adopted shell title %q", title)
		}
	}
}

func TestGluedNamesAreNotIdentity(t *testing.T) {
	for _, title := range []string{"~/src/codex-fork", "~/src/openclaude-old", "timestamp ready"} {
		if _, ok := adopt(t, title, nil); ok {
			t.Errorf("adopted glued title %q", title)
		}
	}
}

func TestKeywordsNeedIdentity(t *testing.T) {
	for _, title := range []string{"ready", "thinking about lunch"} {
		if _, ok := adopt(t, title, nil); ok {
			t.Errorf("adopted keyword title %q", title)
		}
	}
}

func TestManagementTitleIsIgnored(t *testing.T) {
	if _, ok := adopt(t, "claude agents", &Agent{ShortName: "claude"}); ok {
		t.Fatal("adopted a management title")
	}
}

func TestCustomAgentIsRecognized(t *testing.T) {
	agent := &Agent{ShortName: "mybot", CustomID: "mybot"}
	a, ok := adopt(t, "mybot ready", agent)
	if !ok || a.Activity != ActivityIdle {
		t.Fatalf("got %+v ok=%v", a, ok)
	}
	if _, ok := adopt(t, "mybot ready", nil); ok {
		t.Fatal("custom agent recognized without the launched kind")
	}
}

func TestPiBrandIsRecognized(t *testing.T) {
	a, ok := adopt(t, "π - my-session - tmp", &Agent{ShortName: "pi"})
	if !ok || a.Activity != ActivityIdle || a.Title != "π - my-session" {
		t.Fatalf("got %+v ok=%v", a, ok)
	}
}

func TestPiDirectoryTitleIsNotAdopted(t *testing.T) {
	for _, title := range []string{"π - CodeBay", "Pi - CodeBay", "π -"} {
		if _, ok := adopt(t, title, &Agent{ShortName: "pi"}); ok {
			t.Errorf("adopted directory title %q", title)
		}
	}
}

func TestPiNameKeepsItsOwnSeparators(t *testing.T) {
	a, _ := adopt(t, "π - release - notes - tmp", &Agent{ShortName: "pi"})
	if a.Title != "π - release - notes" {
		t.Fatalf("got %q", a.Title)
	}
}

func TestOMPStateMarkers(t *testing.T) {
	cases := map[string]Activity{
		"π > tmp":                  ActivityIdle,
		"π : refactor the parser":  ActivityWorking,
		"π ! approve this command": ActivityWaiting,
	}
	for title, want := range cases {
		if got := ActivityOf(title, nil); got != want {
			t.Errorf("%q: got %q, want %q", title, got, want)
		}
	}
}

func TestLeftmostMarkerWins(t *testing.T) {
	if got := ActivityOf("π > release | π : note", nil); got != ActivityIdle {
		t.Fatalf("got %q", got)
	}
}

func TestPiSpinnerStillWorks(t *testing.T) {
	a, ok := adopt(t, "\u280B π - my-session - codebay", &Agent{ShortName: "pi"})
	if !ok || a.Activity != ActivityWorking || a.Title != "π - my-session" {
		t.Fatalf("got %+v ok=%v", a, ok)
	}
}

func TestPiNameIsNotAState(t *testing.T) {
	a, ok := adopt(t, "π - waiting for review - tmp", &Agent{ShortName: "pi"})
	if !ok || a.Title != "π - waiting for review" || a.Activity != ActivityIdle {
		t.Fatalf("got %+v ok=%v", a, ok)
	}
}

func TestUndelimitedMarkerIsNotABrand(t *testing.T) {
	if got := ActivityOf("π-handler", nil); got != ActivityUnknown {
		t.Errorf("activity of π-handler = %q", got)
	}
	if _, ok := adopt(t, "π-handler", nil); ok {
		t.Error("adopted π-handler")
	}
}
