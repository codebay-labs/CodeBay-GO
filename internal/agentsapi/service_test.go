package agentsapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/indexdb"
)

const projectID = "11111111-1111-1111-1111-111111111111"

func newService(t *testing.T) *Service {
	t.Helper()
	store, err := indexdb.Open(filepath.Join(t.TempDir(), "i.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := New(store)
	svc.now = func() time.Time { return time.Unix(1700000000, 0).UTC() }
	return svc
}

// claudeFixture writes one project directory with an index entry, which is the
// cheapest store the Claude adapter reads.
func claudeFixture(t *testing.T) (home, project string) {
	t.Helper()
	home = t.TempDir()
	project = filepath.Join(home, "work", "app")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	flattened := "-" + strings.ReplaceAll(strings.TrimPrefix(filepath.ToSlash(project), "/"), "/", "-")
	encoded := filepath.Join(home, ".claude", "projects", flattened)
	if err := os.MkdirAll(encoded, 0o755); err != nil {
		t.Fatal(err)
	}
	index := map[string]any{"entries": []map[string]any{{
		"sessionId":   "sess-1",
		"fullPath":    filepath.Join(encoded, "sess-1.jsonl"),
		"firstPrompt": "fix the login flow",
		"projectPath": project,
		"modified":    "2026-10-20T10:00:00Z",
	}}}
	data, _ := json.Marshal(index)
	if err := os.WriteFile(filepath.Join(encoded, "sessions-index.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return home, project
}

func scanParams(t *testing.T, home, project string) json.RawMessage {
	t.Helper()
	enabled := true
	params := map[string]any{
		"project_id":   projectID,
		"project_path": project,
		"agents": map[string]any{
			"claudeCode": map[string]any{
				"enabled":       enabled,
				"sessions_root": filepath.Join(home, ".claude", "projects"),
			},
		},
	}
	b, _ := json.Marshal(params)
	return b
}

func TestScanWritesIndex(t *testing.T) {
	home, project := claudeFixture(t)
	svc := newService(t)
	got, err := svc.Scan(context.Background(), scanParams(t, home, project))
	if err != nil {
		t.Fatal(err)
	}
	result := got.(ScanResult)
	if result.Sessions != 1 || result.Scanned != 1 {
		t.Fatalf("result %+v", result)
	}
	rows, err := svc.store.Load(context.Background(), projectID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "sess-1" || rows[0].Title != "fix the login flow" {
		t.Fatalf("indexed %+v", rows)
	}
}

func TestScanIsIdempotent(t *testing.T) {
	home, project := claudeFixture(t)
	svc := newService(t)
	for i := 0; i < 2; i++ {
		if _, err := svc.Scan(context.Background(), scanParams(t, home, project)); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := svc.store.Load(context.Background(), projectID, nil, 10)
	if len(rows) != 1 {
		t.Fatalf("rescan duplicated rows: %+v", rows)
	}
}

func TestScanRequiresProject(t *testing.T) {
	svc := newService(t)
	_, err := svc.Scan(context.Background(), json.RawMessage(`{"project_id":"x"}`))
	if err == nil {
		t.Fatal("expected invalid params")
	}
}

func TestKindsListsBuiltins(t *testing.T) {
	svc := newService(t)
	got, err := svc.Kinds(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	if m["count"] != 6 {
		t.Fatalf("kinds %+v", m)
	}
}

func TestArchivedSessionIsNotResurrectedByScan(t *testing.T) {
	home, project := claudeFixture(t)
	svc := newService(t)
	if _, err := svc.Scan(context.Background(), scanParams(t, home, project)); err != nil {
		t.Fatal(err)
	}
	rows, _ := svc.store.Load(context.Background(), projectID, nil, 10)
	if len(rows) != 1 {
		t.Fatal("fixture not indexed")
	}
	if err := svc.store.Archive(context.Background(), rows[0], time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Scan(context.Background(), scanParams(t, home, project)); err != nil {
		t.Fatal(err)
	}
	rows, _ = svc.store.Load(context.Background(), projectID, nil, 10)
	if len(rows) != 0 {
		t.Fatalf("archived session came back: %+v", rows)
	}
}
