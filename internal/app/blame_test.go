package app

import (
	"testing"
)

// TestStartBlameReadsTheCommittedUser covers the annotate read end to end: the
// line's author and the file's repository path come back, the view toggles off,
// and a file outside the project keeps the gutter menu away.
func TestStartBlameReadsTheCommittedUser(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	tab := &readerTab{projectID: project.ID, path: "README.md"}
	state.readerTabs = []*readerTab{tab}
	state.readerActive = tab

	state.startBlame(tab)
	dockWait(t, "the annotate view", func() bool {
		state.stateMu.Lock()
		defer state.stateMu.Unlock()
		return state.blameVisible(tab)
	})

	state.stateMu.Lock()
	defer state.stateMu.Unlock()
	if state.blame.rel != "README.md" {
		t.Fatalf("blame rel = %q, want README.md", state.blame.rel)
	}
	line, ok := state.blame.byLine[1]
	if !ok {
		t.Fatalf("no annotate entry for line 1: %v", state.blame.byLine)
	}
	if line.Author != "Dock Test" || line.Summary != "init" {
		t.Fatalf("line 1 = %+v, want Dock Test's init commit", line)
	}

	state.toggleBlame(tab)
	if state.blame != nil {
		t.Fatal("toggleBlame left the annotate view open")
	}

	external := &readerTab{projectID: project.ID, external: true, path: "README.md"}
	state.readerGutterPress(external, 1)
	if state.gutterMenuOpen {
		t.Fatal("a file outside the project opened the gutter menu")
	}
}
