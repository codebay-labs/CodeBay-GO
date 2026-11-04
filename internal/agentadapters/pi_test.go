package agentadapters

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

func piTranscript(id, cwd string, lines ...string) string {
	all := append([]string{`{"type":"session","id":"` + id + `","cwd":"` + cwd + `","timestamp":"2026-09-14T11:13:33.576Z"}`}, lines...)
	return strings.Join(all, "\n")
}

func TestPiTitlesFromSessionInfoThenFirstUserMessage(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".pi", "agent", "sessions")
	named := "2026-09-14T11-13-33-576Z_" + testUUID
	f.writeFile(filepath.Join(root, "--tmp-demo--", named+".jsonl"),
		piTranscript("named", "/tmp/demo",
			`{"type":"session_info","name":"我起的名字"}`,
			`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"第一条消息"}]}}`))
	unnamed := "2026-09-14T11-14-33-576Z_01a09f9f-5188-77b8-acd0-7387c4ee257e"
	f.writeFile(filepath.Join(root, "--tmp-demo--", unnamed+".jsonl"),
		piTranscript("unnamed", "/tmp/demo",
			`{"type":"model_change","model":"x"}`,
			`{"type":"message","message":{"role":"user","content":"纯文本的第一条"}}`))

	sessions := mustScan(t, NewPi(), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings())
	if len(sessions) != 2 {
		t.Fatalf("sessions = %+v", sessions)
	}
	titles := map[string]string{}
	for _, session := range sessions {
		titles[session.ID] = session.Title
	}
	if titles["named"] != "我起的名字" {
		t.Fatalf("titles = %v", titles)
	}
	if titles["unnamed"] != "纯文本的第一条" {
		t.Fatalf("titles = %v", titles)
	}
}

func TestPiRoutesByCwdAndKeepsTheSessionPath(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".pi", "agent", "sessions")
	name := "2026-09-14T11-13-33-576Z_" + testUUID
	path := f.writeFile(filepath.Join(root, "--opt-app--", name+".jsonl"), piTranscript("inside", "/opt/app"))
	f.writeFile(filepath.Join(root, "--opt-other--", "2026-09-14T11-15-33-576Z_01a09f9f-5188-77b8-acd0-7387c4ee257e.jsonl"),
		piTranscript("outside", "/opt/other"))

	settings := f.settings()
	session := singleSession(t, mustScan(t, NewPi(), Project{ID: testProjectID, Path: "/opt/app"}, settings))
	if session.ID != "inside" {
		t.Fatalf("session = %+v", session)
	}
	if session.RawMeta["sessionPath"] != path {
		t.Fatalf("sessionPath = %q", session.RawMeta["sessionPath"])
		// The client names these the same way, so one transcript carries one set of
		// values whichever side scanned it.
		if session.RawMeta["format"] != "pi-jsonl" || session.RawMeta["scanner"] != "pi" {
			t.Fatalf("format/scanner = %v", session.RawMeta)
		}
	}
	want := launch.SessionDirectory(launch.Pi, root, "/opt/app", settings.machine())
	if session.RawMeta["resumeDirectory"] != want {
		t.Fatalf("resumeDirectory = %q, want %q", session.RawMeta["resumeDirectory"], want)
	}
}

func TestPiUsesFileStemAndMtimeWithoutHeader(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.home, ".pi", "agent", "sessions")
	name := "2026-09-14T11-13-33-576Z_" + testUUID
	path := f.writeFile(filepath.Join(root, "--tmp-demo--", name+".jsonl"),
		`{"type":"session","cwd":"/tmp/demo","id":"`+testUUID+`"}`)
	modified := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	f.touch(path, modified)

	session := singleSession(t, mustScan(t, NewPi(), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings()))
	if session.ID != testUUID {
		t.Fatalf("id = %q", session.ID)
	}
	if session.Title != name {
		t.Fatalf("title = %q", session.Title)
	}
	if !session.LastActiveAt.Equal(modified) {
		t.Fatalf("lastActiveAt = %v, want %v", session.LastActiveAt, modified)
	}
}

func TestPiHonorsSessionDirVariables(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.root, "pi-store")
	f.writeFile(filepath.Join(root, "--tmp-demo--", "2026-09-14T11-13-33-576Z_"+testUUID+".jsonl"),
		piTranscript("own", "/tmp/demo"))

	settings := f.settings()
	settings.Env["PI_SESSION_DIR"] = root
	if session := singleSession(t, mustScan(t, NewPi(), Project{ID: testProjectID, Path: "/tmp/demo"}, settings)); session.ID != "own" {
		t.Fatalf("session = %+v", session)
	}
	if paths := NewPi().WatchPaths(settings); len(paths) != 1 || paths[0] != root {
		t.Fatalf("watch paths = %v", paths)
	}
}
