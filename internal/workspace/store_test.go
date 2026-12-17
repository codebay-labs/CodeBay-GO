package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace-state.json")
	store := Open(path)

	states, err := store.Load()
	if err != nil || len(states) != 0 {
		t.Fatalf("missing file: states=%v err=%v", states, err)
	}

	want := States{
		"p1": {Mode: Code, ChannelID: "channel", TopicID: "topic", File: "main.go", Open: []string{"main.go", "app.go"}, Tab: "t1", DockWidth: 300},
		"p2": {Mode: Git, DockCollapsed: true},
	}
	if err := store.Save(want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: got %+v want %+v", got, want)
	}

	// A corrupt file must report an error, not silently drop the state.
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("corrupt file: want error")
	}
}
