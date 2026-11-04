package agentadapters

import (
	"os"
	"path/filepath"
	"testing"
)

func customDefinition(directory string) CustomAgentDefinition {
	return CustomAgentDefinition{
		ID:                "aider",
		Name:              "Aider",
		SessionsDirectory: directory,
	}
}

func writeCustomSession(f *fixture, dir, name, id, title string) string {
	f.t.Helper()
	return f.writeFile(filepath.Join(dir, name),
		`{"type":"session","id":"`+id+`","title":"`+title+`"}`+"\n"+
			`{"type":"message","role":"user","text":"hello"}`)
}

func TestCustomReadsATemplateThatNamesTheProject(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(f.path("store"))
	project := Project{ID: testProjectID, Path: "/tmp/Demo App"}
	writeCustomSession(f, filepath.Join(root, "-tmp-Demo-App"), "session-42.jsonl", "session-42", "Fix the failing CI")

	adapter := NewCustom(customDefinition(filepath.Join(root, "{project-slug}")))
	sessions := mustScan(t, adapter, project, f.settings())
	session := singleSession(t, sessions)
	if session.ID != "session-42" || session.Title != "Fix the failing CI" {
		t.Fatalf("session = %+v", session)
	}
	if session.Agent != agentSessionKind("aider") {
		t.Fatalf("agent = %q", session.Agent)
	}
}

func TestCustomMatchesOnlyTheProjectsOwnChild(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(f.path("store"))
	writeCustomSession(f, filepath.Join(root, "demo"), "a.jsonl", "session-a", "A")
	writeCustomSession(f, filepath.Join(root, "other"), "b.jsonl", "session-b", "B")
	adapter := NewCustom(customDefinition(root))

	demo := mustScan(t, adapter, Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings())
	if len(demo) != 1 || demo[0].ID != "session-a" {
		t.Fatalf("demo = %+v", demo)
	}
	other := mustScan(t, adapter, Project{ID: testProjectID, Path: "/tmp/other"}, f.settings())
	if len(other) != 1 || other[0].ID != "session-b" {
		t.Fatalf("other = %+v", other)
	}
	stranger := mustScan(t, adapter, Project{ID: testProjectID, Path: "/tmp/stranger"}, f.settings())
	if len(stranger) != 0 {
		t.Fatalf("stranger = %+v", stranger)
	}
}

func TestCustomReadsAFlatDirectoryAndItsTopLevelOnly(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(f.path("store"))
	writeCustomSession(f, root, "flat.jsonl", "session-flat", "Flat")
	writeCustomSession(f, filepath.Join(root, "elsewhere"), "deep.jsonl", "session-deep", "Deep")

	adapter := NewCustom(customDefinition(root))
	sessions := mustScan(t, adapter, Project{ID: testProjectID, Path: "/tmp/unrelated"}, f.settings())
	if len(sessions) != 1 || sessions[0].ID != "session-flat" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestCustomSharedScopeReadsEverything(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(f.path("store"))
	writeCustomSession(f, filepath.Join(root, "one"), "a.jsonl", "session-a", "A")
	writeCustomSession(f, filepath.Join(root, "two"), "b.jsonl", "session-b", "B")

	definition := customDefinition(root)
	definition.Scope = ScopeShared
	sessions := mustScan(t, NewCustom(definition), Project{ID: testProjectID, Path: "/tmp/any"}, f.settings())
	if len(sessions) != 2 {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestCustomOverrideIsStillPerProject(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(f.path("override"))
	writeCustomSession(f, filepath.Join(root, "demo"), "a.jsonl", "session-a", "A")
	writeCustomSession(f, filepath.Join(root, "other"), "b.jsonl", "session-b", "B")

	settings := f.settings()
	settings.SessionsRoot = root
	adapter := NewCustom(customDefinition("~/nowhere/{project-slug}"))
	sessions := mustScan(t, adapter, Project{ID: testProjectID, Path: "/tmp/demo"}, settings)
	if len(sessions) != 1 || sessions[0].ID != "session-a" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestCustomNamedFieldsAndExtensions(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(f.path("store", "demo"))
	f.writeFile(filepath.Join(root, "chat.log"),
		`{"conversation":"conv-9","heading":"命名键里的标题","when":"2026-09-14T11:00:00Z"}`)

	definition := customDefinition(f.path("store"))
	definition.Scope = ScopeShared
	definition.FileExtensions = []string{"log"}
	definition.IDFields = []string{"conversation"}
	definition.TitleFields = []string{"heading"}

	session := singleSession(t, mustScan(t, NewCustom(definition), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings()))
	if session.ID != "conv-9" || session.Title != "命名键里的标题" {
		t.Fatalf("session = %+v", session)
	}
}

func TestCustomKeepsUnknownPlaceholders(t *testing.T) {
	values := map[string]string{placeholderProject: "/tmp/demo", placeholderProjectSlug: "-tmp-demo"}
	if got := substitute("{project}/{{unknown}}/{project-slug}", values); got != "/tmp/demo/{{unknown}}/-tmp-demo" {
		t.Fatalf("substitute = %q", got)
	}
}

func TestCustomStaticPrefixAndWatchPaths(t *testing.T) {
	prefix := staticPrefix("~/agent/sessions/{project-slug}")
	if prefix != "~/agent/sessions" {
		t.Fatalf("prefix = %q", prefix)
	}
	if got := staticPrefix("/srv/agents"); got != "/srv/agents" {
		t.Fatalf("absolute prefix = %q", got)
	}
	if got := staticPrefix("{project-slug}"); got != "" {
		t.Fatalf("token-only prefix = %q", got)
	}

	f := newFixture(t)
	adapter := NewCustom(CustomAgentDefinition{
		ID:                "aider",
		SessionsDirectory: f.path("agent", "sessions") + "/{project-slug}",
		WatchDirectories:  []string{f.path("agent", "index")},
	})
	paths := adapter.WatchPaths(f.settings())
	if len(paths) != 2 {
		t.Fatalf("watch paths = %v", paths)
	}
	if paths[0] != f.path("agent", "sessions") || paths[1] != f.path("agent", "index") {
		t.Fatalf("watch paths = %v", paths)
	}
}

func TestCustomSymlinkedRootStillMatches(t *testing.T) {
	f := newFixture(t)
	real := f.mkdir(f.path("real"))
	writeCustomSession(f, real, "flat.jsonl", "session-flat", "Flat")
	link := f.path("link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	adapter := NewCustom(customDefinition(link))
	sessions := mustScan(t, adapter, Project{ID: testProjectID, Path: "/tmp/unrelated"}, f.settings())
	if len(sessions) != 1 || sessions[0].ID != "session-flat" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

// A definition that names a store but no table or id column is incomplete, so the
// database is not read and neither is the folder the definition also points at.
func TestCustomIncompleteSQLiteDefinitionScansNothing(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(f.path("store"))
	writeCustomSession(f, root, "flat.jsonl", "session-flat", "Flat")

	definition := customDefinition(root)
	definition.SQLite = []byte(`{"database":"~/agent/history.db"}`)
	if sessions := mustScan(t, NewCustom(definition), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings()); len(sessions) != 0 {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestCustomKindFallsBackToTheName(t *testing.T) {
	adapter := NewCustom(CustomAgentDefinition{Name: "My  Agent!"})
	if got := adapter.Kind().Raw(); got != "custom:my-agent" {
		t.Fatalf("kind = %q", got)
	}
	if got := definitionSlug("!!!"); got != "agent" {
		t.Fatalf("kind = %q", got)
	}
}
