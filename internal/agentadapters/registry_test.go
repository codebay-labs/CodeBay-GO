package agentadapters

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

func agentSessionKind(id string) agentsession.AgentKind { return agentsession.CustomKind(id) }

func TestScanScopesKeepTheProjectIdentity(t *testing.T) {
	project := Project{ID: testProjectID, Path: "/tmp/demo"}
	scopes := ScanScopes(Project{ID: testProjectID, Path: "/tmp/demo", Worktrees: []string{"/tmp/demo-feature", "/tmp/demo-fix"}})
	if len(scopes) != 3 {
		t.Fatalf("scopes = %+v", scopes)
	}
	for _, scope := range scopes {
		if scope.ID != project.ID {
			t.Fatalf("scope = %+v", scope)
		}
	}
	if scopes[0].Path != "/tmp/demo" || scopes[1].Path != "/tmp/demo-feature" || scopes[2].Path != "/tmp/demo-fix" {
		t.Fatalf("scopes = %+v", scopes)
	}
	if len(ScanScopes(project)) != 1 {
		t.Fatal("a project without worktrees must scan once")
	}
}

func TestRegistryListsBuiltinsInDisplayOrder(t *testing.T) {
	registry := NewRegistry()
	kinds := []agentsession.AgentKind{}
	for _, adapter := range registry.Builtins() {
		kinds = append(kinds, adapter.Kind())
	}
	want := []agentsession.AgentKind{
		agentsession.ClaudeCode, agentsession.Codex, agentsession.OpenCode,
		agentsession.DeepSeek, agentsession.Antigravity, agentsession.OMP, agentsession.Pi,
	}
	if len(kinds) != len(want) {
		t.Fatalf("kinds = %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("kinds = %v", kinds)
		}
	}
	// OpenCode has no store reader yet, so it answers with no sessions.
	if sessions, err := registry.Builtins()[2].Scan(context.Background(), Project{ID: testProjectID}, Settings{}); err != nil || len(sessions) != 0 {
		t.Fatalf("opencode = %+v, %v", sessions, err)
	}
}

func TestRegistryDedupesByIdentityKeepingTheNewest(t *testing.T) {
	registry := &Registry{builtins: []Adapter{
		fixedAdapter{kind: agentsession.Codex, sessions: []agentsession.AgentSession{
			fakeSession("s1", testProjectID, time.Unix(100, 0), "旧"),
			fakeSession("s2", testProjectID, time.Unix(300, 0), "别的"),
		}},
		fixedAdapter{kind: agentsession.Codex, sessions: []agentsession.AgentSession{
			fakeSession("s1", testProjectID, time.Unix(200, 0), "新"),
		}},
	}}
	result, err := registry.Scan(context.Background(), Project{ID: testProjectID, Path: "/tmp/demo"}, Settings{})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(result.Sessions) != 2 {
		t.Fatalf("sessions = %+v", result.Sessions)
	}
	if result.Sessions[0].ID != "s2" || result.Sessions[1].ID != "s1" || result.Sessions[1].Title != "新" {
		t.Fatalf("sessions = %+v", result.Sessions)
	}
}

func TestRegistryKeepsGoingAfterAFailedAdapter(t *testing.T) {
	registry := &Registry{builtins: []Adapter{
		failingAdapter{kind: agentsession.ClaudeCode},
		fixedAdapter{kind: agentsession.Codex, sessions: []agentsession.AgentSession{
			fakeSession("s1", testProjectID, time.Unix(100, 0), "标题"),
		}},
	}}
	result, err := registry.Scan(context.Background(), Project{ID: testProjectID, Path: "/tmp/demo"}, Settings{})
	if err == nil {
		t.Fatal("a failed adapter must be reported")
	}
	if len(result.Sessions) != 1 || result.Sessions[0].ID != "s1" {
		t.Fatalf("sessions = %+v", result.Sessions)
	}
	if len(result.Errors) != 1 || !errors.Is(result.Errors[0], errBoom) {
		t.Fatalf("errors = %v", result.Errors)
	}
}

func TestRegistryHonorsCancellationAndPerAgentEnabled(t *testing.T) {
	f := newFixture(t)
	registry := NewRegistry()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := registry.Scan(ctx, Project{ID: testProjectID, Path: "/tmp/demo"}, Settings{}); err == nil {
		t.Fatal("cancelled scan returned no error")
	}

	disabled := false
	base := f.settings()
	registry.SettingsFor = func(kind agentsession.AgentKind) Settings {
		agentSettings := base
		if kind == agentsession.Codex {
			agentSettings.Enabled = &disabled
		}
		return agentSettings
	}
	for _, adapter := range registry.Adapters() {
		if adapter.Kind() != agentsession.Codex {
			continue
		}
		settings := registry.settingsFor(adapter.Kind(), Settings{})
		if settings.IsEnabled() {
			t.Fatal("codex must be disabled for this registry")
		}
	}
	for _, path := range registry.WatchPaths(f.settings()) {
		if strings.Contains(path, ".codex") {
			t.Fatalf("disabled agent is watched: %v", path)
		}
	}
}

func TestRegistryScansWorktreesUnderTheOwningProject(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".claude", "projects")
	f.writeFile(filepath.Join(root, "-tmp-demo-feature", "a.jsonl"),
		`{"type":"user","message":{"role":"user","content":"工作树"},"cwd":"/tmp/demo-feature","sessionId":"wt"}`)
	project := Project{ID: testProjectID, Path: "/tmp/demo", Worktrees: []string{"/tmp/demo-feature"}}

	result, err := NewRegistry().Scan(context.Background(), project, f.settings())
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(result.Sessions) != 1 || result.Sessions[0].ID != "wt" {
		t.Fatalf("sessions = %+v", result.Sessions)
	}
	if result.Sessions[0].ProjectID != testProjectID {
		t.Fatalf("projectID = %q", result.Sessions[0].ProjectID)
	}
}

func TestRegistryAddCustomSkipsADefinitionWithoutAnID(t *testing.T) {
	registry := NewRegistry()
	registry.AddCustom(CustomAgentDefinition{Name: ""})
	if len(registry.custom) != 0 {
		t.Fatalf("custom adapters = %d", len(registry.custom))
	}
	registry.AddCustom(CustomAgentDefinition{ID: "aider", Name: "Aider"})
	if len(registry.custom) != 1 {
		t.Fatalf("custom adapters = %d", len(registry.custom))
	}
	if _, ok := registry.AdapterFor(agentSessionKind("aider")); !ok {
		t.Fatal("custom kind did not resolve")
	}
	if _, ok := registry.AdapterFor(agentsession.ClaudeCode); !ok {
		t.Fatal("builtin kind did not resolve")
	}
	if _, ok := registry.AdapterFor(agentSessionKind("missing")); ok {
		t.Fatal("unknown kind resolved")
	}
}

var errBoom = errors.New("boom")

type fixedAdapter struct {
	kind     agentsession.AgentKind
	sessions []agentsession.AgentSession
}

func (a fixedAdapter) Kind() agentsession.AgentKind { return a.kind }
func (a fixedAdapter) Scan(context.Context, Project, Settings) ([]agentsession.AgentSession, error) {
	return a.sessions, nil
}
func (a fixedAdapter) WatchPaths(Settings) []string { return nil }

type failingAdapter struct{ kind agentsession.AgentKind }

func (a failingAdapter) Kind() agentsession.AgentKind { return a.kind }
func (a failingAdapter) Scan(context.Context, Project, Settings) ([]agentsession.AgentSession, error) {
	return nil, errBoom
}
func (a failingAdapter) WatchPaths(Settings) []string { return nil }

func fakeSession(id, projectID string, when time.Time, title string) agentsession.AgentSession {
	return agentsession.AgentSession{
		ID:           id,
		Agent:        agentsession.Codex,
		ProjectID:    projectID,
		Title:        title,
		LastActiveAt: when,
	}
}
