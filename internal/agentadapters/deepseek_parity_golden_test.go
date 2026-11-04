package agentadapters

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// The client scans the dsh store itself. Both sides must derive one record from one
// directory; the matching client tests are in
// Tests/CodeBayAgentsTests/DeepSeekAdapterTests.swift.
const deepSeekSlug = "-tmp-dsh-demo"

// writeDeepSeekStore lays out <home>/sessions/<slug>/<id>/session0.jsonl.zstd plus
// the optional projcache entry.
func writeDeepSeekStore(t *testing.T, home, id string, cache map[string]any) {
	t.Helper()
	dir := filepath.Join(home, "sessions", deepSeekSlug, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "session0.jsonl.zstd")
	if err := os.WriteFile(log, []byte("log"), 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(log, past, past); err != nil {
		t.Fatal(err)
	}
	if cache == nil {
		return
	}
	cacheDir := filepath.Join(home, "storages", "session_projcache", "sessions")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"record": cache})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, id+".json"), body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func scanDeepSeek(t *testing.T, home string) []agentsession.AgentSession {
	t.Helper()
	f := newFixture(t)
	settings := f.settings()
	settings.DSHHome = home
	sessions, err := NewDeepSeek().Scan(
		context.Background(), Project{ID: testProjectID, Path: "/tmp/dsh/demo"}, settings)
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

// A directory with no projcache entry is still a session, titled by its id.
func TestDeepSeekSessionWithoutCacheFallsBackToTheID(t *testing.T) {
	home := t.TempDir()
	writeDeepSeekStore(t, home, "aaaa-bbbb", nil)

	sessions := scanDeepSeek(t, home)
	if len(sessions) != 1 {
		t.Fatalf("scanned %d sessions, want 1", len(sessions))
	}
	session := sessions[0]
	if session.ID != "aaaa-bbbb" || session.Title != "aaaa-bbbb" {
		t.Fatalf("session = %+v", session)
	}
	if session.Agent != agentsession.DeepSeek {
		t.Fatalf("agent = %q", session.Agent)
	}
	if session.MessageCount != nil {
		t.Fatalf("messageCount = %v, want nil", session.MessageCount)
	}
	if session.RawMeta["format"] != "dsh-session-directory" {
		t.Fatalf("format = %q", session.RawMeta["format"])
	}
}

// The cache supplies the title and the turn count; its absence is normal, since
// dsh prunes and rewrites it.
func TestDeepSeekCacheSuppliesTitleAndTurns(t *testing.T) {
	home := t.TempDir()
	writeDeepSeekStore(t, home, "cccc-dddd", map[string]any{
		"identity": map[string]any{"createdAt": float64(1772354460000)},
		"rows": map[string]any{
			"title":        map[string]any{"val": "Fix the parser"},
			"sessionStats": map[string]any{"val": map[string]any{"turns": float64(7)}},
		},
	})

	sessions := scanDeepSeek(t, home)
	if len(sessions) != 1 {
		t.Fatalf("scanned %d sessions, want 1", len(sessions))
	}
	session := sessions[0]
	if session.Title != "Fix the parser" {
		t.Fatalf("title = %q", session.Title)
	}
	if session.MessageCount == nil || *session.MessageCount != 7 {
		t.Fatalf("messageCount = %v, want 7", session.MessageCount)
	}
	// Epoch seconds, as the client writes this field.
	if got := session.RawMeta["createdAt"]; got != "1772354460" {
		t.Fatalf("createdAt = %q, want 1772354460", got)
	}
}

// An empty title in the cache is not a title: the id stands in.
func TestDeepSeekEmptyCacheTitleFallsBackToTheID(t *testing.T) {
	home := t.TempDir()
	writeDeepSeekStore(t, home, "eeee-ffff", map[string]any{
		"rows": map[string]any{"title": map[string]any{"val": "   "}},
	})

	sessions := scanDeepSeek(t, home)
	if len(sessions) != 1 {
		t.Fatalf("scanned %d sessions, want 1", len(sessions))
	}
	if sessions[0].Title != "eeee-ffff" {
		t.Fatalf("title = %q, want the id", sessions[0].Title)
	}
}
