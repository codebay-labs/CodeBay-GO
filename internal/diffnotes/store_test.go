package diffnotes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"
)

func note(path, text string, line int) Note {
	return Note{
		Path:    path,
		Side:    1,
		Line:    line,
		Text:    text,
		Created: time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC),
	}
}

func TestLoadLegacyJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diff-notes.json")
	legacy := `{
  "backend/api/main.go": [
    {"path":"backend/api/main.go","side":1,"line":12,"text":"rename this","created":"2026-10-21T10:00:00Z","extra":"ignored"}
  ],
  "frontend/web/index.ts": [
    {"path":"frontend/web/index.ts","side":0,"line":3,"text":"legacy note","created":"2025-01-02T03:04:05Z"}
  ]
}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Open(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("loaded %d paths, want 2: %+v", len(got), got)
	}
	wantFirst := Note{
		Path: "backend/api/main.go", Side: 1, Line: 12, Text: "rename this",
		Created: time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC),
	}
	if !reflect.DeepEqual(got["backend/api/main.go"], []Note{wantFirst}) {
		t.Fatalf("legacy notes = %+v, want %+v", got["backend/api/main.go"], []Note{wantFirst})
	}
	second := got["frontend/web/index.ts"]
	if len(second) != 1 || second[0].Text != "legacy note" || second[0].Side != 0 || second[0].Line != 3 {
		t.Fatalf("second path = %+v", second)
	}
}

func TestMissingAndCorruptFilesReadAsEmpty(t *testing.T) {
	dir := t.TempDir()
	missing := Open(filepath.Join(dir, "nope", "diff-notes.json"))
	got, err := missing.Load()
	if err != nil || len(got) != 0 {
		t.Fatalf("missing file: got %+v err %v, want empty nil", got, err)
	}

	corruptPath := filepath.Join(dir, "diff-notes.json")
	if err := os.WriteFile(corruptPath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Open(corruptPath).Load()
	if err != nil || len(got) != 0 {
		t.Fatalf("corrupt file: got %+v err %v, want empty nil", got, err)
	}

	// A corrupt file is replaced by the next successful save rather than
	// blocking the user from adding notes again.
	store := Open(corruptPath)
	if _, err := store.Add("a.go", note("a.go", "new", 1)); err != nil {
		t.Fatalf("add over corrupt file: %v", err)
	}
	got, err = Open(corruptPath).Load()
	if err != nil || len(got["a.go"]) != 1 {
		t.Fatalf("reloaded after overwrite: got %+v err %v", got, err)
	}
}

func TestAddAppendsIndexesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "diff-notes.json")
	store := Open(path)
	if store.Path() != path {
		t.Fatalf("Path() = %q, want %q", store.Path(), path)
	}
	first, err := store.Add("a.go", note("a.go", "one", 1))
	if err != nil || first != 0 {
		t.Fatalf("first add = %d, %v; want 0, nil", first, err)
	}
	second, err := store.Add("a.go", note("a.go", "two", 2))
	if err != nil || second != 1 {
		t.Fatalf("second add = %d, %v; want 1, nil", second, err)
	}
	other, err := store.Add("b.go", note("b.go", "other", 3))
	if err != nil || other != 0 {
		t.Fatalf("other add = %d, %v; want 0, nil", other, err)
	}

	reloaded, err := Open(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded["a.go"]) != 2 || reloaded["a.go"][0].Text != "one" || reloaded["a.go"][1].Text != "two" {
		t.Fatalf("a.go notes = %+v", reloaded["a.go"])
	}
	if len(reloaded["b.go"]) != 1 || reloaded["b.go"][0].Text != "other" {
		t.Fatalf("b.go notes = %+v", reloaded["b.go"])
	}

	// The file must be valid JSON in the legacy map[string][]Note shape.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string][]Note
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("saved file is not legacy JSON: %v", err)
	}
	if len(decoded["a.go"]) != 2 {
		t.Fatalf("decoded a.go = %+v", decoded["a.go"])
	}
	if runtime.GOOS != "windows" {
		// Notes are private: the file must be 0600 and its directory 0700.
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("file mode = %o, want 600", mode)
		}
		dirInfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if mode := dirInfo.Mode().Perm(); mode != 0o700 {
			t.Fatalf("dir mode = %o, want 700", mode)
		}
	}
}

func TestLoadReturnsCopy(t *testing.T) {
	store := Open(filepath.Join(t.TempDir(), "diff-notes.json"))
	if _, err := store.Add("a.go", note("a.go", "one", 1)); err != nil {
		t.Fatal(err)
	}
	got, _ := store.Load()
	got["a.go"][0].Text = "mutated"
	delete(got, "a.go")
	again, _ := store.Load()
	if len(again["a.go"]) != 1 || again["a.go"][0].Text != "one" {
		t.Fatalf("internal state mutated through Load copy: %+v", again)
	}
}

func TestDeleteIndexRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diff-notes.json")
	store := Open(path)
	for _, text := range []string{"one", "two", "three"} {
		if _, err := store.Add("a.go", note("a.go", text, 1)); err != nil {
			t.Fatal(err)
		}
	}
	// Out-of-range positions are no-ops, not errors.
	if err := store.Delete("a.go", -1); err != nil {
		t.Fatalf("negative delete: %v", err)
	}
	if err := store.Delete("a.go", 3); err != nil {
		t.Fatalf("too-large delete: %v", err)
	}
	if err := store.Delete("missing.go", 0); err != nil {
		t.Fatalf("missing path delete: %v", err)
	}
	got, _ := store.Load()
	if len(got["a.go"]) != 3 {
		t.Fatalf("out-of-range delete changed notes: %+v", got["a.go"])
	}

	if err := store.Delete("a.go", 1); err != nil {
		t.Fatal(err)
	}
	got, _ = store.Load()
	if len(got["a.go"]) != 2 || got["a.go"][0].Text != "one" || got["a.go"][1].Text != "three" {
		t.Fatalf("after middle delete: %+v", got["a.go"])
	}

	if err := store.Delete("a.go", 0); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete("a.go", 0); err != nil {
		t.Fatal(err)
	}
	got, _ = store.Load()
	if _, ok := got["a.go"]; ok {
		t.Fatalf("empty path key survived: %+v", got)
	}
	raw, _ := os.ReadFile(path)
	var decoded map[string][]Note
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["a.go"]; ok {
		t.Fatalf("empty path key persisted: %s", raw)
	}
}

func TestClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diff-notes.json")
	store := Open(path)
	if _, err := store.Add("a.go", note("a.go", "one", 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add("a.go", note("a.go", "two", 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add("b.go", note("b.go", "keep", 1)); err != nil {
		t.Fatal(err)
	}
	if err := store.Clear("a.go"); err != nil {
		t.Fatal(err)
	}
	got, _ := store.Load()
	if _, ok := got["a.go"]; ok {
		t.Fatalf("a.go survived clear: %+v", got)
	}
	if len(got["b.go"]) != 1 {
		t.Fatalf("clear touched b.go: %+v", got)
	}
	// Clearing an absent path is a no-op.
	if err := store.Clear("missing.go"); err != nil {
		t.Fatal(err)
	}
}

func TestFailedSaveRollsBackMemory(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	path := filepath.Join(dataDir, "diff-notes.json")
	store := Open(path)
	if _, err := store.Add("a.go", note("a.go", "one", 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add("a.go", note("a.go", "two", 2)); err != nil {
		t.Fatal(err)
	}

	// Move the directory away and put a regular file in its place, so the next
	// atomic write cannot create its temp sibling.
	moved := filepath.Join(root, "data-moved")
	if err := os.Rename(dataDir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataDir, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Add("a.go", note("a.go", "three", 3)); err == nil {
		t.Fatal("add succeeded despite blocked directory")
	}
	if err := store.Delete("a.go", 0); err == nil {
		t.Fatal("delete succeeded despite blocked directory")
	}
	if err := store.Clear("a.go"); err == nil {
		t.Fatal("clear succeeded despite blocked directory")
	}
	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got["a.go"]) != 2 || got["a.go"][0].Text != "one" || got["a.go"][1].Text != "two" {
		t.Fatalf("in-memory notes not rolled back: %+v", got["a.go"])
	}
}

func TestFailedFirstAddLeavesNoEmptyKey(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "blocked")
	if err := os.WriteFile(blocker, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := Open(filepath.Join(blocker, "diff-notes.json"))
	if _, err := store.Add("a.go", note("a.go", "one", 1)); err == nil {
		t.Fatal("add under a file parent succeeded")
	}
	got, err := store.Load()
	if err != nil || len(got) != 0 {
		t.Fatalf("failed first add left state: %+v err %v", got, err)
	}
}

func TestConcurrentAdds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diff-notes.json")
	store := Open(path)
	const n = 24
	var wg sync.WaitGroup
	indices := make(chan int, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			index, err := store.Add("a.go", note("a.go", "note", i+1))
			if err != nil {
				errs <- err
				return
			}
			indices <- index
		}(i)
	}
	wg.Wait()
	close(indices)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent add: %v", err)
	}
	seen := map[int]bool{}
	for index := range indices {
		if index < 0 || index >= n || seen[index] {
			t.Fatalf("bad or duplicate index %d", index)
		}
		seen[index] = true
	}
	reloaded, err := Open(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded["a.go"]) != n {
		t.Fatalf("persisted %d notes, want %d", len(reloaded["a.go"]), n)
	}
}
