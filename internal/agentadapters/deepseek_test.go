package agentadapters

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

// makeDeepSeekSession writes one session directory plus its projcache record
// under a dsh home, which is $DSH_HOME rather than the user's home.
func makeDeepSeekSession(f *fixture, home, slug, id string, title string, turns int, modified time.Time) string {
	f.t.Helper()
	dir := filepath.Join(home, "sessions", slug, id)
	// Fake compressed bytes: the scanner must never decompress the log.
	log := f.writeFile(filepath.Join(dir, "session.v3.jsonl.zstd"), "\x28\xb5\x2f\xfd")
	f.touch(log, modified)
	if title == "" {
		return log
	}
	metadata, err := json.Marshal(map[string]any{
		"version": 7,
		"record": map[string]any{
			"identity": map[string]any{"createdAt": 1_736_923_200_000.0, "cwd": "/Users/example/Demo"},
			"rows": map[string]any{
				"title":        map[string]any{"val": title},
				"sessionStats": map[string]any{"val": map[string]any{"turns": turns}},
			},
		},
	})
	if err != nil {
		f.t.Fatalf("marshal metadata: %v", err)
	}
	f.writeFile(filepath.Join(home, "storages", "session_projcache", "sessions", id+".json"), string(metadata))
	return log
}

func TestDeepSeekReadsTitleAndTurnsFromProjcache(t *testing.T) {
	f := newFixture(t)
	modified := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	dshHome := filepath.Join(f.home, ".dsh")
	log := makeDeepSeekSession(f, dshHome, "--Users-example-Demo--", "session-abc-123", "写一个登录页", 4, modified)
	makeDeepSeekSession(f, dshHome, "--Users-example-Other--", "session-xyz", "别的项目", 2, modified)

	sessions := mustScan(t, NewDeepSeek(), Project{ID: testProjectID, Path: "/Users/example/Demo"}, f.settings())
	session := singleSession(t, sessions)
	if session.ID != "session-abc-123" || session.Title != "写一个登录页" {
		t.Fatalf("session = %+v", session)
	}
	if session.MessageCount == nil || *session.MessageCount != 4 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
	if !session.LastActiveAt.Equal(modified) {
		t.Fatalf("lastActiveAt = %v, want %v", session.LastActiveAt, modified)
	}
	if session.FileURL == nil || session.FileURL.Path() != log {
		t.Fatalf("fileURL = %v", session.FileURL)
	}
	if session.RawMeta["createdAt"] == "" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}
}

func TestDeepSeekFallsBackToTheDirectoryID(t *testing.T) {
	f := newFixture(t)
	makeDeepSeekSession(f, filepath.Join(f.home, ".dsh"), "--Users-example-Demo--", "0c7f91dc-e84b-47d1", "", 0, time.Now())

	session := singleSession(t, mustScan(t, NewDeepSeek(), Project{ID: testProjectID, Path: "/Users/example/Demo"}, f.settings()))
	if session.ID != "0c7f91dc-e84b-47d1" || session.Title != "0c7f91dc-e84b-47d1" {
		t.Fatalf("session = %+v", session)
	}
	if session.MessageCount != nil {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
}

func TestDeepSeekSlugFingerprintIgnoresDashesAndDots(t *testing.T) {
	f := newFixture(t)
	makeDeepSeekSession(f, filepath.Join(f.home, ".dsh"), "--Users-wu-xiaoduo-05-test", "session-1", "", 0, time.Now())

	match := mustScan(t, NewDeepSeek(), Project{ID: testProjectID, Path: "/Users/wu/xiaoduo/05.test"}, f.settings())
	if len(match) != 1 {
		t.Fatalf("sessions = %d", len(match))
	}
	nearMiss := mustScan(t, NewDeepSeek(), Project{ID: testProjectID, Path: "/Users/wu/xiaoduo/05-test-2"}, f.settings())
	if len(nearMiss) != 0 {
		t.Fatalf("near miss = %+v", nearMiss)
	}
}

func TestDeepSeekHonorsDSHHomeAndSkipsEmptyDirectories(t *testing.T) {
	f := newFixture(t)
	dshHome := filepath.Join(f.root, "dsh")
	makeDeepSeekSession(f, dshHome, "--Users-example-Demo--", "session-1", "标题", 3, time.Now())
	f.mkdir(filepath.Join(dshHome, "sessions", "--Users-example-Demo--", "session-empty"))

	settings := f.settings()
	settings.DSHHome = dshHome
	session := singleSession(t, mustScan(t, NewDeepSeek(), Project{ID: testProjectID, Path: "/Users/example/Demo"}, settings))
	if session.ID != "session-1" {
		t.Fatalf("session = %+v", session)
	}
	if paths := NewDeepSeek().WatchPaths(settings); len(paths) != 2 {
		t.Fatalf("watch paths = %v", paths)
	}
}
