package projectsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

func newService(t *testing.T) *Service {
	svc, _ := newServiceWithIndex(t)
	return svc
}

// newServiceWithIndex also hands back the index, so a test can prove removal
// takes the project's rows with it.
func newServiceWithIndex(t *testing.T) (*Service, *indexdb.Store) {
	t.Helper()
	index, err := indexdb.Open(filepath.Join(t.TempDir(), "session-index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	return New(projects.Open(filepath.Join(t.TempDir(), "projects.json")), index), index
}

func TestAddListRemove(t *testing.T) {
	s := newService(t)
	id := "11111111-1111-1111-1111-111111111111"
	body := json.RawMessage(`{"id":"` + id + `","name":"app","path":"/tmp/app"}`)
	if _, err := s.Add(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.(map[string]any)["count"] != 1 {
		t.Fatalf("list %+v", got)
	}
	if _, err := s.Remove(context.Background(), json.RawMessage(`{"id":"`+id+`"}`)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.List(context.Background(), nil)
	if got.(map[string]any)["count"] != 0 {
		t.Fatalf("remove failed: %+v", got)
	}
}

func TestAddRequiresPath(t *testing.T) {
	s := newService(t)
	if _, err := s.Add(context.Background(), json.RawMessage(`{"id":"x"}`)); err == nil {
		t.Fatal("expected invalid params")
	}
}

func TestAddDefaultsNameToPath(t *testing.T) {
	s := newService(t)
	body := json.RawMessage(`{"id":"11111111-1111-1111-1111-111111111111","path":"/tmp/only-path"}`)
	if _, err := s.Add(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	list, _ := s.store.Load()
	if len(list) != 1 || list[0].Name != "/tmp/only-path" {
		t.Fatalf("list %+v", list)
	}
	if list[0].CreatedAt.IsZero() {
		t.Fatal("createdAt not stamped")
	}
}

func TestRenameRelocateTouchGroup(t *testing.T) {
	s := newService(t)
	id := "11111111-1111-1111-1111-111111111111"
	if _, err := s.Add(context.Background(), json.RawMessage(`{"id":"`+id+`","name":"a","path":"/tmp/a"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rename(context.Background(), json.RawMessage(`{"id":"`+id+`","name":"b"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Relocate(context.Background(), json.RawMessage(`{"id":"`+id+`","path":"/tmp/b"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Touch(context.Background(), json.RawMessage(`{"id":"`+id+`","at":"2026-10-21T10:00:00Z"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGroupPath(context.Background(), json.RawMessage(`{"id":"`+id+`","group_path":"/tmp"}`)); err != nil {
		t.Fatal(err)
	}
	list, _ := s.store.Load()
	if list[0].Name != "b" || list[0].Path != "/tmp/b" || list[0].GroupPath == nil {
		t.Fatalf("list %+v", list[0])
	}
	if list[0].BookmarkData != nil {
		t.Fatal("relocate kept the old bookmark")
	}
}

func TestTouchRejectsBadTime(t *testing.T) {
	s := newService(t)
	if _, err := s.Touch(context.Background(), json.RawMessage(`{"id":"x","at":"yesterday"}`)); err == nil {
		t.Fatal("bad time accepted")
	}
}

func TestRemoveDropsTheProjectsIndexedRows(t *testing.T) {
	svc, index := newServiceWithIndex(t)
	id := "11111111-1111-1111-1111-111111111111"
	ctx := context.Background()
	if _, err := svc.Add(ctx, json.RawMessage(`{"id":"`+id+`","name":"app","path":"/tmp/app"}`)); err != nil {
		t.Fatal(err)
	}
	session := agentsession.AgentSession{
		ID: "s1", Agent: "claudeCode", ProjectID: id, Title: "one",
		LastActiveAt: time.Unix(1700000000, 0).UTC(),
	}
	stamp := time.Unix(1700000000, 0).UTC()
	if err := index.Upsert(ctx, []agentsession.AgentSession{session}, "claudeCode", stamp); err != nil {
		t.Fatal(err)
	}
	if rows, err := index.Load(ctx, id, nil, 0); err != nil || len(rows) != 1 {
		t.Fatalf("seed rows %v err %v", rows, err)
	}
	if _, err := svc.Remove(ctx, json.RawMessage(`{"id":"`+id+`"}`)); err != nil {
		t.Fatal(err)
	}
	rows, err := index.Load(ctx, id, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows survived removal: %+v", rows)
	}
}
