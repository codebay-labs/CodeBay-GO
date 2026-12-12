package agentadapters

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

func TestAntigravityScanFiltersAndIndexes(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id text PRIMARY KEY,
		title text NOT NULL DEFAULT "",
		preview text NOT NULL DEFAULT "",
		step_count integer NOT NULL DEFAULT 0,
		last_modified_time datetime NOT NULL,
		workspace_uris text NOT NULL,
		status text NOT NULL DEFAULT "",
		parent_conversation_id text NOT NULL DEFAULT "",
		nesting_depth integer NOT NULL DEFAULT 0,
		last_user_input_time datetime NOT NULL
	)`)
	if err != nil {
		t.Fatal(err)
	}

	insert := `INSERT INTO conversation_summaries
		(conversation_id, title, preview, step_count, last_modified_time, workspace_uris, parent_conversation_id, nesting_depth, last_user_input_time)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
	rows := [][]any{
		// Matching titled session.
		{"conv-1", "Fix ACP config", "Fix ACP config", 6, "2026-12-12 01:07:58.469572+00:00", `["file:///Users/wu/Proj"]`, "", 0, "2026-12-12 01:07:55+00:00"},
		// Matching untitled session falls back to preview, matched via subdirectory.
		{"conv-2", "", "检查登录重试", 2, "2026-12-11 15:40:21+00:00", `["file:///Users/wu/Proj/sub"]`, "", 0, "2026-12-11 15:40:11+00:00"},
		// Empty cover session (step_count = 0) must be skipped.
		{"conv-empty", "", "", 0, "0001-01-01 00:00:00+00:00", `["file:///Users/wu/Proj"]`, "", 0, "0001-01-01 00:00:00+00:00"},
		// Subagent child conversation must be skipped.
		{"conv-child", "Subagent", "Subagent", 4, "2026-12-12 02:00:00+00:00", `["file:///Users/wu/Proj"]`, "conv-1", 1, "2026-12-12 02:00:00+00:00"},
		// Unrelated project must be skipped.
		{"conv-other", "Other", "Other", 4, "2026-12-12 03:00:00+00:00", `["file:///Users/wu/Other"]`, "", 0, "2026-12-12 03:00:00+00:00"},
	}
	for _, r := range rows {
		if _, err := db.Exec(insert, r...); err != nil {
			t.Fatal(err)
		}
	}

	adapter := NewAntigravity()
	got, err := adapter.Scan(context.Background(), Project{ID: "p1", Path: "/Users/wu/Proj"}, Settings{SessionsRoot: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d sessions (%+v), want 2", len(got), got)
	}
	if got[0].ID != "conv-1" || got[0].Title != "Fix ACP config" || got[0].Agent != agentsession.Antigravity {
		t.Fatalf("first session = %+v", got[0])
	}
	if got[0].RawMeta[agentsession.StorageScopeKey] != agentsession.SharedStorageScope {
		t.Fatalf("expected shared storage scope, got %+v", got[0].RawMeta)
	}
	if got[1].ID != "conv-2" || got[1].Title != "检查登录重试" || got[1].RawMeta["cwd"] != "/Users/wu/Proj/sub" {
		t.Fatalf("second session = %+v", got[1])
	}
}
