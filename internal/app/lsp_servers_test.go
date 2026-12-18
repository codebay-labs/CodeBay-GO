package app

import (
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// A directory of projects runs one server per project: the card lists them
// named after the project, and a file borrows the server of the project that
// holds it rather than whichever server the map yields first.
func TestLSPServersFollowTheirProject(t *testing.T) {
	spec := lsp.SpecForPath("x.go")
	if spec == nil {
		t.Fatal("no Go server")
	}
	container := t.TempDir()
	base := filepath.Join(container, "base")
	zhike := filepath.Join(container, "zhike")
	workspace := func(key, root string) *lspWorkspace {
		return &lspWorkspace{key: key, spec: spec, root: root, client: &lsp.Client{}}
	}
	a := &App{lspSpaces: map[string]*lspWorkspace{
		"container": workspace("container", container),
		"base":      workspace("base", base),
		"zhike":     workspace("zhike", zhike),
	}}

	rows := a.lspServerRows()
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	want := []string{filepath.Base(container), "base", "zhike"}
	for i, row := range rows {
		if row.folder != want[i] || row.name != spec.Name || row.language != spec.LanguageID {
			t.Fatalf("row %d = %+v, want %s", i, row, want[i])
		}
	}

	file := filepath.Join(zhike, "cmd", "main.go")
	if got := a.runningWorkspaceFor(spec, file, ""); got == nil || got.root != zhike {
		t.Fatalf("zhike file used %v, want its own server", got)
	}
	if got := a.runningWorkspaceFor(spec, filepath.Join(base, "main.go"), ""); got == nil || got.root != base {
		t.Fatalf("base file used %v, want its own server", got)
	}
	// A file outside every project has no own server: the deepest root answers,
	// always the same one.
	outside := filepath.Join(t.TempDir(), "grep.go")
	first := a.runningWorkspaceFor(spec, outside, "")
	if first == nil {
		t.Fatal("outside file got no server")
	}
	for i := 0; i < 20; i++ {
		if got := a.runningWorkspaceFor(spec, outside, ""); got != first {
			t.Fatalf("outside file chose %q then %q", first.root, got.root)
		}
	}
}

// Restarting a server from the card stops it, forgets it, and clears what the
// tabs were told about it, so the file starts it again on the next frame.
func TestRestartLSPWorkspaceForgetsIt(t *testing.T) {
	spec := lsp.SpecForPath("x.go")
	workspace := &lspWorkspace{key: "gopls\x00/tmp/base", spec: spec, root: t.TempDir()}
	tab := &readerTab{path: "main.go", lspWorkspace: workspace, lspOpen: true, lspVersion: 4}
	a := &App{
		lspSpaces:  map[string]*lspWorkspace{workspace.key: workspace},
		readerTabs: []*readerTab{tab},
	}
	a.restartLSPWorkspace(workspace)
	if a.lspSpaces[workspace.key] != nil {
		t.Fatal("the stopped server is still in the map")
	}
	if tab.lspWorkspace != nil || tab.lspOpen || tab.lspVersion != 0 {
		t.Fatalf("tab still claims the server: %+v", tab)
	}
}
