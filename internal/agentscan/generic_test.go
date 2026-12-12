package agentscan

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

const testProjectID = "2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E"

func writeFixture(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestScanNDJSON(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "session.jsonl", `{"type":"message","role":"user","content":"hello","timestamp":1736923200000}
{"type":"message","role":"assistant","content":"hi","timestamp":1736923260000}`)

	sessions := NewGenericScanner().ScanRecursive(dir, ScanOptions{
		ProjectID:          testProjectID,
		Agent:              agentsession.Codex,
		IDFields:           []IDField{IDFileStem},
		TitleFields:        []TitleField{TitleFirstUser},
		TimestampFields:    []TimestampField{TimestampUnixMilli},
		MessageCountFields: []MessageCountField{MessageCountFieldMessageCount},
	})
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d", len(sessions))
	}
	session := sessions[0]
	if session.ID != "session" {
		t.Fatalf("id = %q", session.ID)
	}
	if !session.LastActiveAt.Equal(time.Unix(1_736_923_260, 0)) {
		t.Fatalf("lastActiveAt = %v", session.LastActiveAt)
	}
	// No title key and no messages array, so the file name wins.
	if session.Title != "session.jsonl" {
		t.Fatalf("title = %q", session.Title)
	}
	if session.MessageCount != nil {
		t.Fatalf("messageCount = %v", *session.MessageCount)
	}
	if session.RawMeta["format"] != "jsonl" || session.RawMeta["scanner"] != "generic" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}
	if session.FileURL == nil || filepath.Base(session.FileURL.Path()) != "session.jsonl" {
		t.Fatalf("fileURL = %v", session.FileURL)
	}
	wantIdentity := "codex:" + testProjectID + ":session"
	if session.StableIdentity() != wantIdentity {
		t.Fatalf("identity = %q", session.StableIdentity())
	}
}

func TestIDComesFromHeaderNotTail(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "session.jsonl", `{"type":"session","id":"01a09f9f-5188-77b8-acd0-7387c4ee257f","timestamp":"2026-09-14T11:13:33.576Z"}
{"type":"message","id":"e6eae6af","timestamp":"2026-09-14T11:17:20.000Z"}
{"type":"custom","customType":"session_exit","id":"fb7b9c22","timestamp":"2026-09-14T11:17:25.039Z"}`)

	sessions := NewGenericScanner().ScanRecursive(dir, ScanOptions{
		ProjectID:       testProjectID,
		Agent:           agentsession.OMP,
		IDFields:        []IDField{IDSessionID, IDID, IDFileStem},
		TitleFields:     []TitleField{TitleTitle},
		TimestampFields: []TimestampField{TimestampISO8601},
	})
	if len(sessions) != 1 || sessions[0].ID != "01a09f9f-5188-77b8-acd0-7387c4ee257f" {
		t.Fatalf("sessions = %+v", sessions)
	}
	if got := sessions[0].LastActiveAt.UTC().Format(time.RFC3339Nano); got != "2026-09-14T11:17:25.039Z" {
		t.Fatalf("lastActiveAt = %s", got)
	}
}

func TestFileStemUUIDGuard(t *testing.T) {
	dir := t.TempDir()
	content := `{"type":"message","id":"fb7b9c22","timestamp":"2026-09-14T11:17:25.039Z"}`
	uuid := "01a09f9f-5188-77b8-acd0-7387c4ee257f"
	writeFixture(t, dir, "2026-09-14T11-13-33-576Z_"+uuid+".jsonl", content)
	writeFixture(t, dir, "notes_sidebar.jsonl", content)

	sessions := NewGenericScanner().ScanRecursive(dir, ScanOptions{
		ProjectID:       testProjectID,
		Agent:           agentsession.OMP,
		IDFields:        []IDField{IDSessionHeaderID, IDFileStemUUID, IDFileStem},
		TitleFields:     []TitleField{TitleTitle},
		TimestampFields: []TimestampField{TimestampISO8601},
	})
	ids := map[string]bool{}
	for _, session := range sessions {
		ids[session.ID] = true
	}
	if len(ids) != 2 || !ids[uuid] || !ids["notes_sidebar"] {
		t.Fatalf("ids = %v", ids)
	}
}

func TestTitleAndMaxMessageCount(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "titled.jsonl", `{"messages":[{"role":"user","content":"first line\nsecond line"}],"messageCount":5,"timestamp":"2026-09-14T11:17:25.039Z"}
{"messageCount":9}`)

	sessions := NewGenericScanner().ScanRecursive(dir, ScanOptions{
		ProjectID:          testProjectID,
		Agent:              agentsession.OMP,
		IDFields:           []IDField{IDFileStem},
		TitleFields:        []TitleField{TitleTitle},
		TimestampFields:    []TimestampField{TimestampISO8601},
		MessageCountFields: []MessageCountField{MessageCountFieldMessageCount},
	})
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d", len(sessions))
	}
	// The first line of the first user message titles the session.
	if sessions[0].Title != "first line" {
		t.Fatalf("title = %q", sessions[0].Title)
	}
	if sessions[0].MessageCount == nil || *sessions[0].MessageCount != 9 {
		t.Fatalf("messageCount = %v", sessions[0].MessageCount)
	}
}

func TestTimestampFallsBackToMtime(t *testing.T) {
	dir := t.TempDir()
	path := writeFixture(t, dir, "stamped.json", `{"id":"x"}`)
	mtime := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}

	sessions := NewGenericScanner().ScanRecursive(dir, ScanOptions{
		ProjectID:       testProjectID,
		Agent:           agentsession.DeepSeek,
		IDFields:        []IDField{IDID},
		TimestampFields: []TimestampField{TimestampISO8601},
	})
	if len(sessions) != 1 || sessions[0].LastActiveAt.Unix() != mtime.Unix() {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestOversizedFileIsSkipped(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "large.jsonl", string(bytes.Repeat([]byte{' '}, MaxFileBytes+1)))

	sessions := NewGenericScanner().ScanRecursive(dir, ScanOptions{
		ProjectID: testProjectID,
		Agent:     agentsession.Codex,
		IDFields:  []IDField{IDFileStem},
	})
	if len(sessions) != 0 {
		t.Fatalf("sessions = %d", len(sessions))
	}
}

func TestSinceSkipsOldFiles(t *testing.T) {
	dir := t.TempDir()
	old := writeFixture(t, dir, "old.jsonl", `{"id":"old","timestamp":1}`)
	fresh := writeFixture(t, dir, "fresh.jsonl", `{"id":"fresh","timestamp":2}`)
	now := time.Now()
	if err := os.Chtimes(old, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fresh, now, now); err != nil {
		t.Fatal(err)
	}
	cursor := now.Add(-time.Hour)

	sessions := NewGenericScanner().ScanRecursive(dir, ScanOptions{
		ProjectID:       testProjectID,
		Agent:           agentsession.OMP,
		IDFields:        []IDField{IDID, IDFileStem},
		TimestampFields: []TimestampField{TimestampUnixSeconds},
		Since:           &cursor,
	})
	if len(sessions) != 1 || sessions[0].ID != "fresh" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestCacheKeyTracksModificationTime(t *testing.T) {
	dir := t.TempDir()
	path := writeFixture(t, dir, "cached.json", `{"title":"one"}`)

	scanner := NewGenericScanner()
	opts := ScanOptions{
		ProjectID:       testProjectID,
		Agent:           agentsession.Codex,
		IDFields:        []IDField{IDFileStem},
		TitleFields:     []TitleField{TitleTitle},
		TimestampFields: []TimestampField{TimestampISO8601},
	}
	if got := scanner.ScanRecursive(dir, opts); len(got) != 1 || got[0].Title != "one" {
		t.Fatalf("first scan = %+v", got)
	}
	if len(scanner.cache) != 1 {
		t.Fatalf("cache entries = %d", len(scanner.cache))
	}

	// Same length, new modification time: the cached parse must not be reused.
	writeFixture(t, dir, "cached.json", `{"title":"two"}`)
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if got := scanner.ScanRecursive(dir, opts); len(got) != 1 || got[0].Title != "two" {
		t.Fatalf("second scan = %+v", got)
	}
}

func TestOversizedParseIsNotCached(t *testing.T) {
	dir := t.TempDir()
	var lines []byte
	for i := 0; i < MaxObjectsPerFile; i++ {
		lines = append(lines, []byte(`{"type":"message","id":"m"}`)...)
		lines = append(lines, '\n')
	}
	writeFixture(t, dir, "many.jsonl", string(lines))

	scanner := NewGenericScanner()
	opts := ScanOptions{
		ProjectID:       testProjectID,
		Agent:           agentsession.OMP,
		IDFields:        []IDField{IDSessionID, IDID, IDFileStem},
		TimestampFields: []TimestampField{TimestampISO8601},
	}
	for run := 0; run < 2; run++ {
		if got := scanner.ScanRecursive(dir, opts); len(got) != 1 {
			t.Fatalf("run %d sessions = %d", run, len(got))
		}
	}
	if len(scanner.cache) != 0 {
		t.Fatalf("oversized parse was cached: %d entries", len(scanner.cache))
	}
}

func TestJSONArrayDocument(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "list.json", `[{"id":"a","timestamp":"2026-09-14T11:00:00Z"},{"id":"b","timestamp":"2026-09-14T12:00:00Z"}]`)

	// An array document is one transcript recorded as a list, not one session
	// per object.
	sessions := NewGenericScanner().ScanRecursive(dir, ScanOptions{
		ProjectID:       testProjectID,
		Agent:           agentsession.ClaudeCode,
		IDFields:        []IDField{IDID},
		TimestampFields: []TimestampField{TimestampISO8601},
	})
	if len(sessions) != 1 || sessions[0].ID != "a" {
		t.Fatalf("sessions = %+v", sessions)
	}
	if got := sessions[0].LastActiveAt.UTC().Format(time.RFC3339); got != "2026-09-14T12:00:00Z" {
		t.Fatalf("lastActiveAt = %s", got)
	}
}
