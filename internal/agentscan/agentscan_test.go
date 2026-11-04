package agentscan

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParseTimestamp(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"2026-09-14T11:13:33.576Z", "2026-09-14T11:13:33.576Z"},
		{"2026-09-14T11:13:33Z", "2026-09-14T11:13:33Z"},
		{"2026-09-14T19:13:33.576+08:00", "2026-09-14T11:13:33.576Z"},
		{"2026-09-14T19:13:33+08:00", "2026-09-14T11:13:33Z"},
		{" 2026-09-14T11:13:33Z ", "2026-09-14T11:13:33Z"},
	}
	for _, tc := range cases {
		when, ok := ParseTimestamp(tc.raw)
		if !ok {
			t.Fatalf("%q did not parse", tc.raw)
		}
		if got := when.UTC().Format(time.RFC3339Nano); got != tc.want {
			t.Fatalf("%q parsed as %s, want %s", tc.raw, got, tc.want)
		}
	}
	for _, raw := range []string{"", "not-a-time", "2026-09-14", "2026-09-14T11:13:33"} {
		if _, ok := ParseTimestamp(raw); ok {
			t.Fatalf("%q should not parse", raw)
		}
	}
}

func TestUnixTimestamp(t *testing.T) {
	seconds := UnixTimestamp(1_736_923_260)
	millis := UnixTimestamp(1_736_923_260_000)
	if !seconds.Equal(millis) || seconds.Unix() != 1_736_923_260 {
		t.Fatalf("unix units: %v vs %v", seconds, millis)
	}
	// Exactly 1e12 is seconds, not milliseconds: 1e12 seconds is year 33658.
	boundary := UnixTimestamp(1e12)
	if boundary.Unix() != 1_000_000_000_000 {
		t.Fatalf("1e12 read as ms: %v", boundary)
	}
}

func TestReadWindow(t *testing.T) {
	content := "{\"a\":1}\n{\"b\":2}\n{\"c\":3}\n"
	reader := bytes.NewReader([]byte(content))

	full, ok := ReadWindow(reader, 0, len(content))
	if !ok || full.Cut || full.End != int64(len(content)) || full.Text != content {
		t.Fatalf("full window = %+v, %v", full, ok)
	}
	short, ok := ReadWindow(reader, 0, len(content)+10)
	if !ok || short.Cut || short.Text != content {
		t.Fatalf("short read = %+v, %v", short, ok)
	}
	cut, ok := ReadWindow(reader, 0, 12)
	if !ok || !cut.Cut || cut.Text != "{\"a\":1}" || cut.End != 12 {
		t.Fatalf("cut window = %+v, %v", cut, ok)
	}
	if _, ok := ReadWindow(reader, int64(len(content)), 8); ok {
		t.Fatal("read past the end must fail")
	}
}

func TestReadWindowKeepsUTF8Valid(t *testing.T) {
	// "a" + two bytes of the three-byte é: the limit splits the rune.
	content := "a" + strings.Repeat("é", 2) + "\n"
	reader := bytes.NewReader([]byte(content))
	window, ok := ReadWindow(reader, 0, 2)
	if !ok {
		t.Fatal("window missing")
	}
	if !utf8.ValidString(window.Text) || window.Text != "a\uFFFD" {
		t.Fatalf("split rune decoded as %q", window.Text)
	}
}

func TestReadHeadAndEndOfLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	content := "one\ntwo\nthree"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	head, ok := ReadHead(path, 4)
	if !ok || head != "one\n" {
		t.Fatalf("head = %q, %v", head, ok)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if end, ok := EndOfLine(file, 1, 100); !ok || end != 4 {
		t.Fatalf("first end = %d, %v", end, ok)
	}
	if end, ok := EndOfLine(file, 5, 100); !ok || end != 8 {
		t.Fatalf("second end = %d, %v", end, ok)
	}
	if _, ok := EndOfLine(file, 9, 2); ok {
		t.Fatal("line longer than the skip limit must fail")
	}
	if _, ok := EndOfLine(file, 9, 100); ok {
		t.Fatal("an unterminated last line has no end")
	}
}

func TestUUIDFromFileName(t *testing.T) {
	uuid := "01a09f9f-5188-77b8-acd0-7387c4ee257f"
	cases := []struct {
		path string
		want string
		ok   bool
	}{
		{"/x/2026-09-14T11-13-33-576Z_" + uuid + ".jsonl", uuid, true},
		{"/x/2026-09-14T11-13-33-576Z_" + strings.ToUpper(uuid) + ".jsonl", strings.ToUpper(uuid), true},
		{"/x/notes_sidebar.jsonl", "", false},
		{"/x/2026-09-14T11-13-33-576Z_not-a-uuid.jsonl", "", false},
		{"/x/" + uuid + ".jsonl.zst", "", false},
	}
	for _, tc := range cases {
		got, ok := UUIDFromFileName(tc.path)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("%q -> %q, %v", tc.path, got, ok)
		}
	}
}

func TestProjectPathContains(t *testing.T) {
	host := ProjectPath{}
	cases := []struct {
		cwd, project string
		want         bool
	}{
		{"/tmp/demo", "/tmp/demo", true},
		{"/tmp/demo/", "/tmp/demo", true},
		{"/tmp/demo/apps/web", "/tmp/demo", true},
		{"/tmp/demo/apps/../web", "/tmp/demo", true},
		{"/tmp/demo2", "/tmp/demo", false},
		{"/tmp", "/tmp/demo", false},
		{"/tmp/demo/../other", "/tmp/demo", false},
		{"", "/tmp/demo", false},
	}
	for _, tc := range cases {
		if got := host.Contains(tc.cwd, tc.project); got != tc.want {
			t.Fatalf("%q in %q = %v", tc.cwd, tc.project, got)
		}
	}
	windows := ProjectPath{Clean: func(path string) string { return path }, Sep: '\\'}
	if !windows.Contains(`C:\demo\apps\web`, `C:\demo`) {
		t.Fatal("windows child path not matched")
	}
	if windows.Contains(`C:\demo2`, `C:\demo`) {
		t.Fatal("windows sibling matched")
	}
}
