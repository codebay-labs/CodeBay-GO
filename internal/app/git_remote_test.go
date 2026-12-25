package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestWBDiscoverReposLocal checks one folder with many checkouts: the children
// are the rows, and a folder that is itself a checkout stays a single row.
func TestWBDiscoverReposLocal(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		if err := os.MkdirAll(filepath.Join(dir, name, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "group", "gamma", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "g1", "g2", "deep", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	list, err := a.wbDiscoverRepos(context.Background(), projects.Project{ID: "p", Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].Name != "alpha" || list[1].Name != "beta" || list[2].Name != "group/gamma" {
		t.Fatalf("repos = %+v, want alpha, beta, group/gamma (max 2 levels)", list)
	}
	// Explicit user-specified repositories override automatic scanning (even depth > 2).
	list, err = a.wbDiscoverRepos(context.Background(), projects.Project{ID: "p", Path: dir, GitRepos: []string{"g1/g2/deep"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "g1/g2/deep" {
		t.Fatalf("custom repos = %+v, want [g1/g2/deep]", list)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	list, err = a.wbDiscoverRepos(context.Background(), projects.Project{ID: "p", Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Path != dir {
		t.Fatalf("self-repo list = %+v, want the folder itself", list)
	}
}
