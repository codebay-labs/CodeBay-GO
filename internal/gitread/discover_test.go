package gitread

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func makeFakeRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func repoNames(list []DiscoveredRepo) []string {
	out := make([]string, len(list))
	for i, r := range list {
		out[i] = r.Name
	}
	return out
}

func TestDiscoverReposDepthAndIgnores(t *testing.T) {
	root := t.TempDir()
	makeFakeRepo(t, filepath.Join(root, "alpha"))
	makeFakeRepo(t, filepath.Join(root, "alpha", "nested")) // inside repo: must not be discovered
	makeFakeRepo(t, filepath.Join(root, "group", "beta"))
	makeFakeRepo(t, filepath.Join(root, "g1", "g2", "deep"))
	makeFakeRepo(t, filepath.Join(root, "node_modules", "pkg"))
	makeFakeRepo(t, filepath.Join(root, ".hidden", "secret"))
	makeFakeRepo(t, filepath.Join(root, "skipme", "ignored"))

	// Default depth (0 -> 2)
	got := DiscoverRepos(root, 0, nil, []string{"skipme"})
	want := []string{"alpha", "group/beta"}
	if !reflect.DeepEqual(repoNames(got), want) {
		t.Fatalf("default depth repos = %v, want %v", repoNames(got), want)
	}

	// Depth 1
	got1 := DiscoverRepos(root, 1, nil, nil)
	if !reflect.DeepEqual(repoNames(got1), []string{"alpha"}) {
		t.Fatalf("depth=1 repos = %v, want [alpha]", repoNames(got1))
	}

	// Depth 3 discovers g1/g2/deep
	got3 := DiscoverRepos(root, 3, nil, []string{"skipme"})
	want3 := []string{"alpha", "g1/g2/deep", "group/beta"}
	if !reflect.DeepEqual(repoNames(got3), want3) {
		t.Fatalf("depth=3 repos = %v, want %v", repoNames(got3), want3)
	}
}

func TestDiscoverReposCustomOverridesAutoScan(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	makeFakeRepo(t, filepath.Join(root, "alpha"))
	makeFakeRepo(t, filepath.Join(root, "g1", "g2", "deep"))
	makeFakeRepo(t, filepath.Join(other, "ext"))
	_ = os.MkdirAll(filepath.Join(root, "not-a-repo"), 0o755)

	parsed := ParseCustomRepos("g1/g2/deep\nnot-a-repo, " + filepath.Join(other, "ext") + "\n\ng1/g2/deep")
	got := DiscoverRepos(root, 2, parsed, nil)
	want := []string{"g1/g2/deep", "ext"}
	if !reflect.DeepEqual(repoNames(got), want) {
		t.Fatalf("custom repos = %v, want %v", repoNames(got), want)
	}
	if len(got) != 2 || got[1].Path != filepath.Join(other, "ext") {
		t.Fatalf("unexpected custom repo paths: %+v", got)
	}
}

func TestDiscoverReposRootCheckout(t *testing.T) {
	root := t.TempDir()
	makeFakeRepo(t, root)
	makeFakeRepo(t, filepath.Join(root, "sub"))
	got := DiscoverRepos(root, 2, nil, nil)
	if len(got) != 1 || got[0].Path != root {
		t.Fatalf("root checkout repos = %+v, want [%s]", got, root)
	}
}

func TestNormalizeRepoScanDepth(t *testing.T) {
	cases := []struct{ in, want int }{
		{-1, DefaultRepoScanDepth},
		{0, DefaultRepoScanDepth},
		{1, 1},
		{2, 2},
		{5, 5},
		{99, MaxRepoScanDepth},
	}
	for _, tc := range cases {
		if got := NormalizeRepoScanDepth(tc.in); got != tc.want {
			t.Fatalf("NormalizeRepoScanDepth(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
