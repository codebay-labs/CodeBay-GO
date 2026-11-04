package agentadapters

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

const testUUID = "01a09f9f-5188-77b8-acd0-7387c4ee257f"

func ompTranscript(id, cwd, title string) string {
	return strings.Join([]string{
		`{"type":"session","id":"` + id + `","cwd":"` + cwd + `","timestamp":"2026-09-14T11:13:33.576Z"}`,
		`{"type":"message","role":"user","text":"hello"}`,
		`{"type":"title","title":"` + title + `"}`,
	}, "\n")
}

func TestOMPRoutesByHeaderCwdNotSlug(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".omp", "agent", "sessions")
	f.writeFile(filepath.Join(root, "-tmp", "2026-09-14T11-13-33-576Z_"+testUUID+".jsonl"),
		ompTranscript("inside", "/tmp/demo", "重构标题"))
	f.writeFile(filepath.Join(root, "-tmp", "2026-09-14T11-14-33-576Z_"+"01a09f9f-5188-77b8-acd0-7387c4ee257e"+".jsonl"),
		ompTranscript("outside", "/tmp/other", "别处"))

	session := singleSession(t, mustScan(t, NewOMP(), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings()))
	if session.ID != "inside" || session.Title != "重构标题" {
		t.Fatalf("session = %+v", session)
	}
	if session.RawMeta["sessionPath"] == "" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}
	// The client names these the same way, so one transcript carries one set of
	// values whichever side scanned it.
	if session.RawMeta["format"] != "omp-jsonl" || session.RawMeta["scanner"] != "omp" {
		t.Fatalf("format/scanner = %v", session.RawMeta)
	}
	if session.MessageCount != nil {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
}

func TestOMPIgnoresNestedSubagentTranscripts(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".omp", "agent", "sessions")
	f.writeFile(filepath.Join(root, "-tmp", "subagent", "2026-09-14T11-13-33-576Z_"+testUUID+".jsonl"),
		ompTranscript("nested", "/tmp/demo", "子代理"))

	if sessions := mustScan(t, NewOMP(), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings()); len(sessions) != 0 {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestOMPResumeDirectoryUsesLaunchRule(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".omp", "agent", "sessions")
	f.writeFile(filepath.Join(root, "-tmp", "2026-09-14T11-13-33-576Z_"+testUUID+".jsonl"),
		ompTranscript("inside", "/tmp/demo", "标题"))

	settings := f.settings()
	session := singleSession(t, mustScan(t, NewOMP(), Project{ID: testProjectID, Path: "/tmp/demo"}, settings))
	want := launch.SessionDirectory(launch.OMP, root, "/tmp/demo", settings.machine())
	if session.RawMeta["resumeDirectory"] != want {
		t.Fatalf("resumeDirectory = %q, want %q", session.RawMeta["resumeDirectory"], want)
	}
	if session.RawMeta["sessionPath"] != session.FileURL.Path() {
		t.Fatalf("sessionPath = %q", session.RawMeta["sessionPath"])
	}
}

func TestOMPHonorsSessionDirOverride(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.root, "omp-store")
	f.writeFile(filepath.Join(root, "--tmp-demo--", "2026-09-14T11-13-33-576Z_"+testUUID+".jsonl"),
		ompTranscript("inside", "/tmp/demo", "标题"))

	settings := f.settings()
	settings.Env["OMP_SESSION_DIR"] = root
	session := singleSession(t, mustScan(t, NewOMP(), Project{ID: testProjectID, Path: "/tmp/demo"}, settings))
	if session.ID != "inside" {
		t.Fatalf("session = %+v", session)
	}
}

func TestOMPProbeReachesPastAnOversizedRecord(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".omp", "agent", "sessions")
	huge := strings.Repeat("x", 80*1024)
	path := f.writeFile(filepath.Join(root, "-tmp", "2026-09-14T11-13-33-576Z_"+testUUID+".jsonl"),
		`{"type":"session","id":"probe","cwd":"/tmp/demo"}`+"\n"+
			`{"type":"message","role":"user","text":"`+huge+`"}`+"\n"+
			`{"type":"title","title":"很长的系统提示之后"}`)

	session := singleSession(t, mustScan(t, NewOMP(), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings()))
	if session.ID != "probe" {
		t.Fatalf("session = %+v", session)
	}
	// The title record sits behind an 80 KB line, past the first window.
	if session.Title != "很长的系统提示之后" {
		t.Fatalf("title = %q", session.Title)
	}
	if !strings.HasPrefix(session.FileURL.Path(), filepath.Dir(path)) {
		t.Fatalf("fileURL = %v", session.FileURL)
	}
}

func TestOMPSkipsForeignFileNamesAndOldFiles(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".omp", "agent", "sessions")
	f.writeFile(filepath.Join(root, "-tmp", "notes.jsonl"), ompTranscript("notes", "/tmp/demo", "不是会话"))
	old := f.writeFile(filepath.Join(root, "-tmp", "2026-09-14T11-13-33-576Z_"+testUUID+".jsonl"),
		ompTranscript("old", "/tmp/demo", "旧的"))
	past := time.Now().Add(-48 * time.Hour)
	f.touch(old, past)
	cursor := time.Now().Add(-24 * time.Hour)
	settings := f.settings()
	settings.Since = &cursor

	if sessions := mustScan(t, NewOMP(), Project{ID: testProjectID, Path: "/tmp/demo"}, settings); len(sessions) != 0 {
		t.Fatalf("sessions = %+v", sessions)
	}
}
