package tabs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	return Open(filepath.Join(t.TempDir(), "terminal-tabs.json"))
}

func tab(id, project, workspace string, order int) Tab {
	session := "sess-" + id
	return Tab{
		ID: id, ProjectID: project, WorkspacePath: workspace,
		Number: order, Order: order, SessionID: &session,
	}
}

func TestMissingFileIsEmpty(t *testing.T) {
	strips, err := openStore(t).Load()
	if err != nil || len(strips) != 0 {
		t.Fatalf("strips %+v err %v", strips, err)
	}
}

func TestReplaceNeedsNoPriorFile(t *testing.T) {
	s := openStore(t)
	workspace := "/tmp/ws"
	if err := s.Replace(workspace, []Tab{tab("11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "", 1)}); err != nil {
		t.Fatal(err)
	}
	strips, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(strips[workspace]) != 1 || strips[workspace][0].WorkspacePath != workspace {
		t.Fatalf("strips %+v", strips)
	}
}

func TestSwiftShapeOnDisk(t *testing.T) {
	s := openStore(t)
	workspace := "/tmp/ws"
	if err := s.Replace(workspace, []Tab{tab("11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", workspace, 3)}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		`"workspacePath": "/tmp/ws"`,
		`"number": 3`,
		`"sessionID": "sess-11111111-1111-1111-1111-111111111111"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in:\n%s", want, text)
		}
	}
	if strings.HasSuffix(text, "\n") {
		t.Fatal("trailing newline differs from Foundation")
	}
	var strips map[string]any
	if err := json.Unmarshal(data, &strips); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateLegacyUUIDKeys(t *testing.T) {
	s := openStore(t)
	const projectID = "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	legacy := map[string]any{projectID: []map[string]any{{
		"id":        "11111111-1111-1111-1111-111111111111",
		"projectID": projectID,
		"number":    1,
	}}}
	data, _ := json.Marshal(legacy)
	if err := os.WriteFile(s.Path(), data, 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := s.Migrate(map[string]string{projectID: "/tmp/project"})
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("migration reported no change")
	}
	strips, _ := s.Load()
	list := strips["/tmp/project"]
	if len(list) != 1 {
		t.Fatalf("strips %+v", strips)
	}
	if list[0].WorkspacePath != "/tmp/project" {
		t.Fatalf("workspacePath not filled: %+v", list[0])
	}
	if list[0].Order < 1 {
		t.Fatalf("order not assigned: %+v", list[0])
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	s := openStore(t)
	const projectID = "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	if err := s.Replace("/tmp/project", []Tab{tab("11111111-1111-1111-1111-111111111111", projectID, "/tmp/project", 2)}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.Migrate(map[string]string{projectID: "/tmp/project"})
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("second migration rewrote the file")
	}
}

func TestReorderKeepsUnknownIDsOut(t *testing.T) {
	s := openStore(t)
	a := tab("11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "/tmp/ws", 1)
	b := tab("33333333-3333-3333-3333-333333333333", "22222222-2222-2222-2222-222222222222", "/tmp/ws", 2)
	if err := s.Replace("/tmp/ws", []Tab{a, b}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reorder([]string{b.ID, a.ID, "99999999-9999-9999-9999-999999999999"}); err != nil {
		t.Fatal(err)
	}
	strips, _ := s.Load()
	list := strips["/tmp/ws"]
	if len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("order not applied: %+v", list)
	}
}

func TestRemoveWorkspace(t *testing.T) {
	s := openStore(t)
	if err := s.Replace("/tmp/ws", []Tab{tab("11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "/tmp/ws", 1)}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveWorkspace("/tmp/ws"); err != nil {
		t.Fatal(err)
	}
	strips, _ := s.Load()
	if len(strips) != 0 {
		t.Fatalf("strips %+v", strips)
	}
}

func TestDaemonHandleRoundTrip(t *testing.T) {
	s := openStore(t)
	generation := uint32(7)
	daemonID := "d-1"
	t1 := tab("11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "/tmp/ws", 1)
	t1.DaemonSessionID = &daemonID
	t1.DaemonGeneration = &generation
	if err := s.Replace("/tmp/ws", []Tab{t1}); err != nil {
		t.Fatal(err)
	}
	strips, _ := s.Load()
	got := strips["/tmp/ws"][0]
	if got.DaemonSessionID == nil || *got.DaemonSessionID != daemonID {
		t.Fatalf("daemon id lost: %+v", got)
	}
	if got.DaemonGeneration == nil || *got.DaemonGeneration != generation {
		t.Fatalf("daemon generation lost: %+v", got)
	}
}
