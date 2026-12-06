package acpservice

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	_ "modernc.org/sqlite"
)

// OpenCode 2.x replays nothing on load, so reopening must fold the on-disk
// session_message rows back into a timeline the tab can draw.
func TestOpenCodeHistoryFoldsTheStoredTranscript(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	root := filepath.Join(dir, "opencode")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE session_message (id TEXT, session_id TEXT, type TEXT, seq INTEGER, data TEXT)`); err != nil {
		t.Fatal(err)
	}
	rows := []struct{ kind, data string }{
		{"user", `{"text":"你好","files":[]}`},
		{"assistant", `{"content":[{"type":"reasoning","text":"greet back"},{"type":"text","text":"你好！"},{"type":"tool","id":"call_1","name":"shell","state":{"status":"completed","input":{"command":"ls"},"content":[{"type":"text","text":"a.go"}]}}]}`},
		{"idle", `{"outcome":"succeeded"}`},
	}
	for i, r := range rows {
		if _, err := db.Exec(`INSERT INTO session_message VALUES (?,?,?,?,?)`, "m"+string(rune('0'+i)), "ses_x", r.kind, i, r.data); err != nil {
			t.Fatal(err)
		}
	}
	updates := opencodeHistoryUpdates("/nonexistent-home", "ses_x")
	tl := acp.NewTimeline()
	for _, u := range updates {
		tl.Apply(u)
	}
	var kinds []string
	for _, e := range tl.Entries {
		kinds = append(kinds, e.Kind)
	}
	want := []string{acp.EntryUser, acp.EntryThought, acp.EntryAgent, acp.EntryTool}
	if len(kinds) != len(want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("kinds = %v, want %v", kinds, want)
		}
	}
	if tl.Entries[0].Text != "你好" || tl.Entries[2].Text != "你好！" {
		t.Fatalf("text lost: %+v", tl.Entries)
	}
	tool := tl.Entries[3].Tool
	if tool == nil || tool.Status != "completed" || tool.Output != "a.go" {
		t.Fatalf("tool fold = %+v", tool)
	}
}
