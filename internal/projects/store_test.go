package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	return Open(filepath.Join(t.TempDir(), "projects.json"))
}

var (
	t0 = time.Date(2026, 10, 21, 8, 0, 0, 0, time.UTC)
	t1 = time.Date(2026, 10, 21, 9, 30, 0, 0, time.UTC)
)

func makeProject(id, name string) Project {
	return Project{ID: id, Name: name, Path: "/tmp/" + name, CreatedAt: t0}
}

func TestMissingFileIsEmpty(t *testing.T) {
	got, err := openStore(t).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestAddRenameTouchReorder(t *testing.T) {
	s := openStore(t)
	a := makeProject("11111111-1111-1111-1111-111111111111", "a")
	b := makeProject("22222222-2222-2222-2222-222222222222", "b")
	if err := s.Add(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(b); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(a); err != nil {
		t.Fatal(err)
	}
	list, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != a.ID {
		t.Fatalf("duplicate add changed order: %+v", list)
	}
	if err := s.Rename(b.ID, "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := s.Touch(a.ID, t1); err != nil {
		t.Fatal(err)
	}
	list, _ = s.Load()
	if list[1].Name != "renamed" || list[0].LastOpenedAt == nil || !list[0].LastOpenedAt.Equal(t1) {
		t.Fatalf("mutations not applied: %+v", list)
	}
}

func TestTouchDoesNotRegressRecentOrder(t *testing.T) {
	s := openStore(t)
	p := makeProject("11111111-1111-1111-1111-111111111111", "project")
	if err := s.Add(p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := s.Touch(p.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := s.Touch(p.ID, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	list, err := s.Load()
	if err != nil || len(list) != 1 || list[0].LastOpenedAt == nil || !list[0].LastOpenedAt.Equal(now) {
		t.Fatal(list, err)
	}
}

func TestRemoveIsNoOpForUnknown(t *testing.T) {
	s := openStore(t)
	if err := s.Remove("33333333-3333-3333-3333-333333333333"); err != nil {
		t.Fatal(err)
	}
}

func TestSwiftShapeOnDisk(t *testing.T) {
	s := openStore(t)
	p := makeProject("11111111-1111-1111-1111-111111111111", "x")
	p.BookmarkData = []byte{0x01, 0x02}
	group := "/tmp"
	p.GroupPath = &group
	if err := s.Add(p); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		`  "id": "11111111-1111-1111-1111-111111111111",`,
		`  "createdAt": "2026-10-21T08:00:00Z",`,
		`  "bookmarkData": "AQI=",`,
		`  "groupPath": "/tmp"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in:\n%s", want, text)
		}
	}
	if strings.HasSuffix(text, "\n") {
		t.Fatal("trailing newline differs from Foundation")
	}
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
}

func TestReadsSwiftWrittenFile(t *testing.T) {
	s := openStore(t)
	swift := `[
  {
    "id" : "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
    "name" : "legacy",
    "path" : "/tmp/legacy",
    "createdAt" : "2026-01-02T03:04:05Z"
  }
]`
	if err := os.WriteFile(s.Path(), []byte(swift), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE" {
		t.Fatalf("got %+v", list)
	}
	if list[0].LastOpenedAt != nil || list[0].GroupPath != nil {
		t.Fatalf("optional fields not nil: %+v", list[0])
	}
}

func TestNonUUIDIDPassesThrough(t *testing.T) {
	s := openStore(t)
	if err := os.WriteFile(s.Path(), []byte(`[{"id":"not-a-uuid","name":"n","path":"/p","createdAt":"2026-01-02T03:04:05Z","future":1}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "not-a-uuid" {
		t.Fatalf("got %+v", list)
	}
}

// TestRemoteSurvivesSave guards the Swift-shape writer: the remote destination
// must round-trip, or a remote project reloads as a local one and reads nothing.
func TestRemoteSurvivesSave(t *testing.T) {
	s := openStore(t)
	p := makeProject("33333333-3333-3333-3333-333333333333", "srv")
	p.Path = "/home/wujianhua/xiaoduo"
	p.Remote = "127.0.0.1:2200"
	if err := s.Add(p); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Remote != p.Remote {
		t.Fatalf("remote lost on save: %+v", got)
	}
}

// TestSetSharing guards the shared-directory fields: the flag and Mac folder
// must round-trip through the Swift-shape writer, or a remote project loses
// its mount on reload.
func TestSetSharing(t *testing.T) {
	s := openStore(t)
	p := makeProject("44444444-4444-4444-4444-444444444444", "srv")
	p.Path = "/home/u/proj"
	p.Remote = "user@host"
	if err := s.Add(p); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSharing(p.ID, true, "/Users/u/CodeBayMirrors/srv"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Shared || got[0].LocalMirror != "/Users/u/CodeBayMirrors/srv" {
		t.Fatalf("sharing fields lost on save: %+v", got)
	}
	data, _ := os.ReadFile(s.Path())
	for _, want := range []string{`"shared": true`, `"localMirror": "/Users/u/CodeBayMirrors/srv"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %s in:\n%s", want, data)
		}
	}
	if err := s.SetSharing(p.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Load()
	if got[0].Shared || got[0].LocalMirror != "" {
		t.Fatalf("clear failed: %+v", got[0])
	}
}

func TestSetGitRepos(t *testing.T) {
	s := openStore(t)
	p := makeProject("55555555-5555-5555-5555-555555555555", "ws")
	if err := s.Add(p); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGitRepos(p.ID, []string{" backend/a ", "frontend/b", "backend/a", ""}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].GitRepos) != 2 || got[0].GitRepos[0] != "backend/a" || got[0].GitRepos[1] != "frontend/b" {
		t.Fatalf("gitRepos lost or not cleaned: %+v", got)
	}
	data, _ := os.ReadFile(s.Path())
	if !strings.Contains(string(data), `"gitRepos"`) {
		t.Fatalf("missing gitRepos key in:\n%s", data)
	}
	if err := s.SetGitRepos(p.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Load()
	if len(got[0].GitRepos) != 0 {
		t.Fatalf("clearing gitRepos failed: %+v", got[0].GitRepos)
	}
}
