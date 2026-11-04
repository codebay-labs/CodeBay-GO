package agentadapters

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEncodeClaudeProjectPath(t *testing.T) {
	cases := []struct{ path, want string }{
		{"/Users/example/My App", "-Users-example-My App"},
		{"/Users/wu/xiaoduo/05.test", "-Users-wu-xiaoduo-05-test"},
		{"/Users/wu/xiaoduo/01.workspace/keban", "-Users-wu-xiaoduo-01-workspace-keban"},
		{"/tmp/demo", "-tmp-demo"},
		// A Windows project flattens its drive colon wherever the scan runs.
		{"C:/Users/example/Demo", "C--Users-example-Demo"},
	}
	for _, tc := range cases {
		if got := EncodeClaudeProjectPath(tc.path, ""); got != tc.want {
			t.Errorf("EncodeClaudeProjectPath(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestClaudeIndexCarriesIDTitleAndMtimeFallback(t *testing.T) {
	f := newFixture(t)
	project := Project{ID: testProjectID, Path: "/Users/example/Demo"}
	dir := f.mkdir(f.path("home", ".claude", "projects", "-Users-example-Demo"))
	f.writeFile(filepath.Join(dir, "sessions-index.json"), `{"version":1,"entries":[
{"sessionId":"abc-123","firstPrompt":"写一个登录页","fileMtime":1700000000000,"messageCount":12,"projectPath":"/Users/example/Demo"},
{"sessionId":"other","firstPrompt":"另一个项目","projectPath":"/Users/example/Other"}
]}`)

	sessions := mustScan(t, NewClaude(), project, f.settings())
	session := singleSession(t, sessions)
	if session.ID != "abc-123" || session.Title != "写一个登录页" {
		t.Fatalf("session = %+v", session)
	}
	if session.MessageCount == nil || *session.MessageCount != 12 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
	if want := time.Unix(1_700_000_000, 0); !session.LastActiveAt.Equal(want) {
		t.Fatalf("lastActiveAt = %v, want %v", session.LastActiveAt, want)
	}
	if session.RawMeta["format"] != "claude-index" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}
}

func TestClaudeTranscriptOverridesIndexEntryWithSameID(t *testing.T) {
	f := newFixture(t)
	project := Project{ID: testProjectID, Path: "/Users/example/Demo"}
	dir := f.mkdir(f.path("home", ".claude", "projects", "-Users-example-Demo"))
	f.writeFile(filepath.Join(dir, "sessions-index.json"), `{"entries":[
{"sessionId":"abc","firstPrompt":"索引里的旧标题","fileMtime":1700000000000,"projectPath":"/Users/example/Demo"}]}`)
	f.writeFile(filepath.Join(dir, "abc.jsonl"), strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"写一个登录页"},"cwd":"/Users/example/Demo","timestamp":"2025-01-15T10:30:00.000+08:00","sessionId":"abc"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"好的"}]},"cwd":"/Users/example/Demo","timestamp":"2025-01-15T10:31:00.000+08:00","sessionId":"abc"}`,
	}, "\n"))

	session := singleSession(t, mustScan(t, NewClaude(), project, f.settings()))
	if session.ID != "abc" {
		t.Fatalf("id = %q", session.ID)
	}
	if session.Title != "写一个登录页" {
		t.Fatalf("title = %q", session.Title)
	}
	if session.MessageCount == nil || *session.MessageCount != 2 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
	if session.RawMeta["format"] != "jsonl" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}
}

func TestClaudeTranscriptFallsBackToFileStemAndMtime(t *testing.T) {
	f := newFixture(t)
	project := Project{ID: testProjectID, Path: "/Users/example/Demo"}
	dir := f.mkdir(f.path("home", ".claude", "projects", "-Users-example-Demo"))
	file := f.writeFile(filepath.Join(dir, "9f2c1a.jsonl"),
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"没有 sessionId"}]}}`)
	modified := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	f.touch(file, modified)

	session := singleSession(t, mustScan(t, NewClaude(), project, f.settings()))
	if session.ID != "9f2c1a.jsonl" {
		t.Fatalf("id = %q", session.ID)
	}
	if session.Title != "没有 sessionId" {
		t.Fatalf("title = %q", session.Title)
	}
	if !session.LastActiveAt.Equal(modified) {
		t.Fatalf("lastActiveAt = %v, want %v", session.LastActiveAt, modified)
	}
}

func TestClaudeTitleFallbacks(t *testing.T) {
	if got := claudeTitle("重构 auth 模块", "/tmp/foo", "x.jsonl"); got != "重构 auth 模块" {
		t.Fatalf("title = %q", got)
	}
	if got := claudeTitle("  \n", "/tmp/MyProject", "x.jsonl"); got != "MyProject" {
		t.Fatalf("title = %q", got)
	}
	if got := claudeTitle("", "/", "session.jsonl"); got != "session.jsonl" {
		t.Fatalf("title = %q", got)
	}
}

func TestClaudeIgnoresOtherProjectsAndCancelledScan(t *testing.T) {
	f := newFixture(t)
	project := Project{ID: testProjectID, Path: "/Users/example/Demo"}
	dir := f.mkdir(f.path("home", ".claude", "projects", "-Users-example-Demo"))
	f.writeFile(filepath.Join(dir, "a.jsonl"), `{"type":"user","sessionId":"a"}`)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewClaude().Scan(ctx, project, f.settings()); err == nil {
		t.Fatal("cancelled scan returned no error")
	}
	// Another project's directory is never read, so this scan finds nothing.
	other := Project{ID: testProjectID, Path: "/Users/example/Other"}
	if sessions := mustScan(t, NewClaude(), other, f.settings()); len(sessions) != 0 {
		t.Fatalf("sessions = %d", len(sessions))
	}
}

func TestClaudeFallsBackToASuffixedDirectory(t *testing.T) {
	f := newFixture(t)
	// A directory named with an older encoding: the same path, minus its prefix.
	dir := f.mkdir(f.path("home", ".claude", "projects", "work-Users-example-Demo"))
	f.writeFile(filepath.Join(dir, "a.jsonl"),
		`{"type":"user","message":{"role":"user","content":"旧编码"},"sessionId":"abc"}`)

	session := singleSession(t, mustScan(t, NewClaude(), Project{ID: testProjectID, Path: "/Users/example/Demo"}, f.settings()))
	if session.ID != "abc" || session.Title != "旧编码" {
		t.Fatalf("session = %+v", session)
	}
}

func TestClaudeWatchPaths(t *testing.T) {
	f := newFixture(t)
	root := f.mkdir(f.path("home", ".claude", "projects"))
	paths := NewClaude().WatchPaths(f.settings())
	if len(paths) != 1 || paths[0] != root {
		t.Fatalf("watch paths = %v", paths)
	}
}
