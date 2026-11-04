package agentadapters

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rolloutHead(id, cwd string) string {
	return `{"timestamp":"2025-02-01T10:00:00.000Z","type":"session_meta","payload":{"id":"` + id +
		`","cwd":"` + cwd + `","timestamp":"2025-02-01T10:00:00.000Z"}}`
}

func rolloutMessage(role, text string) string {
	block := "output_text"
	if role == "user" {
		block = "input_text"
	}
	return `{"timestamp":"2025-02-01T10:05:00.000Z","type":"response_item","payload":{"type":"message","role":"` +
		role + `","content":[{"type":"` + block + `","text":"` + text + `"}]}}`
}

func TestCodexRoutesByHeaderCwd(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".codex", "sessions")
	f.writeFile(filepath.Join(root, "2025", "02", "01", "rollout-a.jsonl"),
		strings.Join([]string{
			rolloutHead("inside", "/Users/example/Demo/packages/app"),
			rolloutMessage("user", "帮我重构这个模块"),
			rolloutMessage("assistant", "好的"),
		}, "\n"))
	f.writeFile(filepath.Join(root, "2025", "02", "02", "rollout-b.jsonl"),
		strings.Join([]string{rolloutHead("outside", "/Users/example/Other"), rolloutMessage("user", "别处")}, "\n"))

	sessions := mustScan(t, NewCodex(), Project{ID: testProjectID, Path: "/Users/example/Demo"}, f.settings())
	session := singleSession(t, sessions)
	if session.ID != "inside" || session.Title != "帮我重构这个模块" {
		t.Fatalf("session = %+v", session)
	}
	if session.MessageCount == nil || *session.MessageCount != 2 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
	if session.RawMeta["cwd"] != "/Users/example/Demo/packages/app" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}
}

func TestCodexFallsBackToRolloutFileName(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".codex", "sessions", "2025", "02", "01")
	file := f.writeFile(filepath.Join(root, "rollout-2025-02-01T10-00-00-abc.jsonl"),
		`{"type":"session_meta","payload":{"cwd":"/Users/example/Demo"}}`)
	modified := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	f.touch(file, modified)

	session := singleSession(t, mustScan(t, NewCodex(), Project{ID: testProjectID, Path: "/Users/example/Demo"}, f.settings()))
	if session.ID != "2025-02-01T10-00-00-abc" {
		t.Fatalf("id = %q", session.ID)
	}
	if session.Title != "Demo" {
		t.Fatalf("title = %q", session.Title)
	}
	if !session.LastActiveAt.Equal(modified) {
		t.Fatalf("lastActiveAt = %v, want %v", session.LastActiveAt, modified)
	}
}

func TestCodexSkipsARolloutWithoutCwd(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".codex", "sessions", "2025", "02", "01")
	f.writeFile(filepath.Join(root, "rollout-x.jsonl"), `{"type":"session_meta","payload":{"id":"x"}}`)

	if sessions := mustScan(t, NewCodex(), Project{ID: testProjectID, Path: "/Users/example/Demo"}, f.settings()); len(sessions) != 0 {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestCodexScanIsBoundedByTheScanWindow(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".codex", "sessions", "2025", "02", "01")
	filler := strings.Repeat(`{"type":"response_item","payload":{"type":"other"}}`+"\n", 80_000)
	file := f.writeFile(filepath.Join(root, "rollout-big.jsonl"),
		strings.Join([]string{rolloutHead("big", "/Users/example/Demo"), rolloutMessage("user", "大文件标题"), filler}, "\n"))
	f.touch(file, time.Now())

	sessions := mustScan(t, NewCodex(), Project{ID: testProjectID, Path: "/Users/example/Demo"}, f.settings())
	session := singleSession(t, sessions)
	if session.Title != "大文件标题" {
		t.Fatalf("title = %q", session.Title)
	}
	if session.MessageCount == nil || *session.MessageCount > 10 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
}

func TestCodexHeaderCacheIsBoundedAndTracksTheFile(t *testing.T) {
	f := newFixture(t)
	path := f.writeFile(filepath.Join(f.root, "rollout-c.jsonl"), rolloutHead("one", "/Users/example/Demo"))

	cache := newCodexHeaderCache(2)
	if header, ok := cache.header(path, fileInfo(t, path)); !ok || header.id != "one" {
		t.Fatalf("header = %+v, %v", header, ok)
	}
	// A rewritten head with a new modification time must not reuse the entry.
	f.writeFile(path, rolloutHead("two", "/Users/example/Demo"))
	later := time.Now().Add(2 * time.Second)
	f.touch(path, later)
	if header, ok := cache.header(path, fileInfo(t, path)); !ok || header.id != "two" {
		t.Fatalf("header = %+v, %v", header, ok)
	}

	for index := 0; index < 6; index++ {
		extra := f.writeFile(filepath.Join(f.root, "rollout-many-"+string(rune('a'+index))+".jsonl"),
			rolloutHead("many", "/Users/example/Demo"))
		cache.header(extra, fileInfo(t, extra))
	}
	if len(cache.entries) > 2 {
		t.Fatalf("cache entries = %d, want <= 2", len(cache.entries))
	}
}

func TestCodexWatchPaths(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(filepath.Join(f.home, ".codex", "sessions"))
	paths := NewCodex().WatchPaths(f.settings())
	if len(paths) != 1 || paths[0] != root {
		t.Fatalf("watch paths = %v", paths)
	}
}
