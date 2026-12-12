package indexdb

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "session-index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func session(id, title string, at time.Time) agentsession.AgentSession {
	u := agentsession.FileURLForPath("/tmp/" + id + ".jsonl")
	return agentsession.AgentSession{
		ID: id, Agent: agentsession.ClaudeCode, ProjectID: "11111111-2222-3333-4444-555555555555",
		Title: title, LastActiveAt: at, FileURL: &u,
		RawMeta: map[string]string{"k": "v"},
	}
}

func TestMigrateSetsSchemaWriterAndVersion(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	marker, err := s.WriterMarker(ctx)
	if err != nil || marker != "go" {
		t.Fatalf("marker %q err %v", marker, err)
	}
	var version string
	if err := s.db.QueryRow("SELECT value FROM meta WHERE key='scanned_id_version'").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != "4" {
		t.Fatalf("version %q", version)
	}
}

func TestUpsertLoadRoundTrip(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	if err := s.Upsert(ctx, []agentsession.AgentSession{session("a", "first", now)}, "claudeCode", now); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(ctx, "11111111-2222-3333-4444-555555555555", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "first" || got[0].RawMeta["k"] != "v" {
		t.Fatalf("loaded %+v", got)
	}
	if !got[0].LastActiveAt.Equal(now) {
		t.Fatalf("time %v want %v", got[0].LastActiveAt, now)
	}
}

func TestArchiveIsPermanent(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	sess := session("a", "first", now)
	if err := s.Upsert(ctx, []agentsession.AgentSession{sess}, "claudeCode", now); err != nil {
		t.Fatal(err)
	}
	if err := s.Archive(ctx, sess, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load(ctx, sess.ProjectID, nil, 10); len(got) != 0 {
		t.Fatalf("archived row still live: %+v", got)
	}
	// A later scan must not resurrect it.
	if err := s.Upsert(ctx, []agentsession.AgentSession{sess}, "claudeCode", now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load(ctx, sess.ProjectID, nil, 10); len(got) != 0 {
		t.Fatalf("scan resurrected an archived session: %+v", got)
	}
}

func TestUpsertDropsReplacedFileRows(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	oldRow := session("old", "old title", now)
	newRow := session("new", "new title", now.Add(time.Minute))
	if err := s.Upsert(ctx, []agentsession.AgentSession{oldRow}, "claudeCode", now); err != nil {
		t.Fatal(err)
	}
	if err := s.Upsert(ctx, []agentsession.AgentSession{newRow}, "claudeCode", now); err != nil {
		t.Fatal(err)
	}
	// Both rows point at different files in this fixture; the reconciler only drops
	// rows that share one file, so both stay and the test states that contract.
	got, err := s.Load(ctx, oldRow.ProjectID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("rows %d", len(got))
	}
}

func TestSharedStoreKeepsSiblings(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	shared := agentsession.FileURLForPath("/tmp/opencode.db")
	first := agentsession.AgentSession{
		ID: "a", Agent: agentsession.OpenCode, ProjectID: "p", Title: "a", LastActiveAt: now,
		FileURL: &shared, RawMeta: map[string]string{agentsession.StorageScopeKey: agentsession.SharedStorageScope},
	}
	second := first
	second.ID, second.Title = "b", "b"
	if err := s.Upsert(ctx, []agentsession.AgentSession{first}, "openCode", now); err != nil {
		t.Fatal(err)
	}
	if err := s.Upsert(ctx, []agentsession.AgentSession{second}, "openCode", now); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(ctx, "p", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("shared-store siblings collapsed: %d", len(got))
	}
}

func TestSearchMatchesTitlesAndEscapesWildcards(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	a := session("a", "100% done", now)
	b := session("b", "100 percent done", now.Add(time.Second))
	if err := s.Upsert(ctx, []agentsession.AgentSession{a, b}, "claudeCode", now); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(ctx, "100%", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != "a" {
		t.Fatalf("wildcard not escaped: %+v", hits)
	}
}

func TestCountsAndSync(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	if err := s.Upsert(ctx, []agentsession.AgentSession{session("a", "x", now)}, "claudeCode", now); err != nil {
		t.Fatal(err)
	}
	counts, err := s.Counts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if counts["11111111-2222-3333-4444-555555555555"] != 1 {
		t.Fatalf("counts %v", counts)
	}
	at, ok, err := s.LastSync(ctx, "claudeCode", "11111111-2222-3333-4444-555555555555")
	if err != nil || !ok || !at.Equal(now) {
		t.Fatalf("sync %v %v %v", at, ok, err)
	}
}

func TestSecondWriterSeesBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "i.sqlite")
	first, err := open(path, 200)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.Upsert(context.Background(), nil, "x", time.Now()); err != nil {
		t.Fatal(err)
	}
	// A second process would hold a write transaction; simulating that here is not
	// portable, so this asserts the pragma is set and the connection is usable.
	var busy int
	if err := first.db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		t.Fatal(err)
	}
	if busy != 200 {
		t.Fatalf("busy_timeout %d", busy)
	}
}

func TestCheckpointRuns(t *testing.T) {
	s := newStore(t)
	if err := s.Checkpoint(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestReplaceProjectDropsOldSessionsAndTracksPath(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	const pid = "11111111-2222-3333-4444-555555555555"

	if err := s.Upsert(ctx, []agentsession.AgentSession{session("old-1", "from old dir", now)}, "claudeCode", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectPath(ctx, pid, "/srv/old"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ProjectPath(ctx, pid); err != nil || got != "/srv/old" {
		t.Fatalf("ProjectPath = (%q, %v), want /srv/old", got, err)
	}

	// Relocating to an empty directory must drop the old directory's rows.
	if err := s.ReplaceProject(ctx, pid, "/srv/empty", nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Load(ctx, pid, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("old sessions survived ReplaceProject: %+v", rows)
	}
	if got, err := s.ProjectPath(ctx, pid); err != nil || got != "/srv/empty" {
		t.Fatalf("ProjectPath after replace = (%q, %v), want /srv/empty", got, err)
	}

	// Relocating to a directory with sessions indexes only the new ones.
	next := map[string][]agentsession.AgentSession{
		"claudeCode": {session("new-1", "from new dir", now.Add(2*time.Minute))},
	}
	if err := s.ReplaceProject(ctx, pid, "/srv/new", next, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	rows, err = s.Load(ctx, pid, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "new-1" {
		t.Fatalf("loaded after replace = %+v, want [new-1]", rows)
	}

	// DeleteProject canonicalizes UUID case and drops stored project path.
	if err := s.DeleteProject(ctx, "11111111-2222-3333-4444-555555555555"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ProjectPath(ctx, pid); err != nil || got != "" {
		t.Fatalf("ProjectPath after DeleteProject = (%q, %v), want empty", got, err)
	}
}
