package app

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestFreshInstallHasNoEnabledAgent is the state a new machine starts in: no
// switch is on, so the first launch needs the setup pass.
func TestFreshInstallHasNoEnabledAgent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	state := New()
	state.reload()

	for _, kind := range launch.BuiltinKinds() {
		if state.agentEnabled(string(kind)) {
			t.Errorf("%s is enabled on a fresh install", kind)
		}
	}

	project := projects.Project{ID: "p1", Name: "demo", Path: t.TempDir()}
	state.startSessions(project, []string{string(launch.Claude)}, "", "")
	t.Logf("start error: %q", state.err)
	if state.err == "" {
		t.Fatal("starting a session on a fresh install was allowed")
	}
}

// TestEnableAgentsPersists is the setup pass: the installed agents are switched
// on and the marker keeps a later all-off choice from being re-enabled.
func TestEnableAgentsPersists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	state := New()
	state.reload()
	state.enableAgents([]string{string(launch.Claude), string(launch.Codex)})

	reloaded := New()
	reloaded.reload()
	if !reloaded.agentEnabled(string(launch.Claude)) || !reloaded.agentEnabled(string(launch.Codex)) {
		t.Fatal("the enabled agents did not survive a reload")
	}
	if reloaded.agentEnabled(string(launch.OMP)) {
		t.Fatal("an agent that was not enabled came back on")
	}
	if !settingsBool(reloaded.settingsValues, false, "agentSetupOffered") {
		t.Fatal("the setup marker was not recorded")
	}
}

// TestEnsureAgentsConfiguredRespectsAnAllOffChoice: once setup ran, switching
// everything off is a decision, not a fresh install.
func TestEnsureAgentsConfiguredRespectsAnAllOffChoice(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	state := New()
	state.reload()
	state.enableAgents([]string{string(launch.Claude)})

	// Turn it back off, as the settings page would.
	agents := settingsWithAgentField(state.settingsValues, string(launch.Claude), "isEnabled", false)
	if err := state.saveSetting([]string{"agents"}, agents); err != nil {
		t.Fatal(err)
	}
	state.ensureAgentsConfigured()
	if state.agentEnabled(string(launch.Claude)) {
		t.Fatal("the setup pass re-enabled an agent after an explicit all-off choice")
	}
}

// TestComposerSkipsDisabledAgents keeps the composer's menu to what can start.
func TestComposerSkipsDisabledAgents(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	state := New()
	state.reload()
	state.enableAgents([]string{string(launch.Claude)})
	state.draftAgent = string(launch.Codex)

	if got := state.enabledBuiltinKinds(); len(got) != 1 || got[0] != string(launch.Claude) {
		t.Fatalf("enabled = %v", got)
	}
	if got := state.draftAgentKind(); got != string(launch.Claude) {
		t.Fatalf("composer starts %q, want the enabled agent", got)
	}
}

// TestComposerDropsAgentDisabledOnAnotherServer pins the project switch crash:
// a pick made in one project's scope must not be carried into a server that
// disabled that agent, or the cover pre-start reports "not enabled" for an
// agent the user never chose there.
func TestComposerDropsAgentDisabledOnAnotherServer(t *testing.T) {
	local := map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true},
		"deepSeek", map[string]any{"kind": "deepSeek", "isEnabled": true},
	}}
	remote := map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": false},
		"deepSeek", map[string]any{"kind": "deepSeek", "isEnabled": true},
	}}
	state := &App{
		activeProject:  "orb",
		settingsValues: local,
		draftAgents:    []string{"openCode"},
		projectList: []projects.Project{
			{ID: "local", Name: "local"},
			{ID: "orb", Name: "DSH", Remote: "orb"},
		},
		remotes: map[string]*remoteBackend{"orb": {settings: remote}},
	}
	if got := state.draftAgentKind(); got != string(launch.DeepSeek) {
		t.Fatalf("composer starts %q, want the agent enabled on this server", got)
	}
	if got := state.composerAgents(); len(got) != 1 || got[0] != string(launch.DeepSeek) {
		t.Fatalf("composer agents = %v, want only the server's enabled agent", got)
	}
}
