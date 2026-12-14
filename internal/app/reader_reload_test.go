package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestApplyReaderTextResetsCleanBuffer: a clean buffer takes the disk text and
// stays clean -- Reset keeps the caret, the saved version follows the reset.
func TestApplyReaderTextResetsCleanBuffer(t *testing.T) {
	a := &App{}
	tab := &readerTab{projectID: "p1", path: "a.txt", loaded: true,
		state: &editor.State{Buffer: editor.NewBuffer("old\n")}}
	tab.saved = tab.state.Buffer.Version()
	a.readerTabs = []*readerTab{tab}
	a.applyReaderText(tab, files.Text{Path: "a.txt", Text: "new\n", ModTime: 42})
	if tab.text.Text != "new\n" || tab.modTime != 42 || tab.conflict {
		t.Fatalf("clean reload = %+v conflict=%v", tab.text, tab.conflict)
	}
	if tab.state.Buffer.String() != "new\n" {
		t.Fatalf("buffer not reset: %q", tab.state.Buffer.String())
	}
	if tab.saved != tab.state.Buffer.Version() {
		t.Fatal("saved version not pinned after reset")
	}
}

// TestApplyReaderTextKeepsDirtyBuffer: unsaved edits are never overwritten by
// a reload; the change waits on the banner instead.
func TestApplyReaderTextKeepsDirtyBuffer(t *testing.T) {
	a := &App{}
	tab := &readerTab{projectID: "p1", path: "a.txt", loaded: true,
		text:  files.Text{Path: "a.txt", Text: "old\n"},
		state: &editor.State{Buffer: editor.NewBuffer("old\n")}}
	tab.saved = tab.state.Buffer.Version()
	tab.state.Buffer.Reset("mine\n") // an edit: version moves past saved
	a.readerTabs = []*readerTab{tab}
	a.applyReaderText(tab, files.Text{Path: "a.txt", Text: "theirs\n", ModTime: 9})
	if !tab.conflict || tab.diskText.Text != "theirs\n" {
		t.Fatalf("dirty reload did not banner: conflict=%v disk=%+v", tab.conflict, tab.diskText)
	}
	if tab.state.Buffer.String() != "mine\n" {
		t.Fatalf("edits clobbered: %q", tab.state.Buffer.String())
	}
	if tab.text.Text != "old\n" {
		t.Fatalf("shown text replaced under edits: %q", tab.text.Text)
	}
}

// TestWriteTabRefusesStaleDisk: a save whose buffer predates a disk change
// must banner, not clobber whoever wrote the file.
func TestWriteTabRefusesStaleDisk(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{projectList: []projects.Project{{ID: "p1", Path: root}}, activeProject: "p1"}
	tab := &readerTab{projectID: "p1", path: "a.txt", loaded: true, modTime: 1,
		state: &editor.State{Buffer: editor.NewBuffer("mine\n")}}
	a.readerTabs = []*readerTab{tab}
	a.writeTab(tab, "mine\n", tab.state.Buffer.Version())
	waitFor(t, func() bool { return tab.conflict }, "stale disk write not refused")
	data, err := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil || string(data) != "disk\n" {
		t.Fatalf("disk clobbered: %q err=%v", data, err)
	}
}
