package gitread

import (
	"context"
	"path/filepath"
	"testing"
)

func TestParseRemotes(t *testing.T) {
	// A remote prints twice — fetch then push — and a remote with its own push URL
	// prints two different ones, so the first line for a name is the fetch URL.
	// A URL is a free-form string and can hold a space, so only the tab and the
	// direction suffix may be used to split.
	text := joinLines(
		"origin\tgit@example.com:team/demo.git (fetch)",
		"origin\tgit@example.com:team/demo-push.git (push)",
		"upstream\t/work/my repo/demo.git (fetch)",
		"upstream\t/work/my repo/demo.git (push)",
	)

	remotes := ParseRemotes(text)
	want := []Remote{
		{Name: "origin", URL: "git@example.com:team/demo.git"},
		{Name: "upstream", URL: "/work/my repo/demo.git"},
	}
	if len(remotes) != len(want) {
		t.Fatalf("remotes = %v, want %d entries", remotes, len(want))
	}
	for index := range want {
		if remotes[index] != want[index] {
			t.Errorf("remote %d = %v, want %v", index, remotes[index], want[index])
		}
	}
}

func TestRemotesAgainstARealRepository(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)

	remotes, err := reader.Remotes(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("remotes: %v", err)
	}
	if len(remotes) != 0 {
		t.Errorf("a fresh repository has remotes: %v", remotes)
	}

	fetch := filepath.Join(t.TempDir(), "demo.git")
	repo.git("remote", "add", "origin", fetch)
	repo.git("remote", "set-url", "--push", "origin", fetch+"-push")
	remotes, err = reader.Remotes(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("remotes: %v", err)
	}
	if len(remotes) != 1 || remotes[0].Name != "origin" || remotes[0].URL != fetch {
		t.Errorf("remotes = %v, want origin at %q", remotes, fetch)
	}
}

func TestParseTags(t *testing.T) {
	// Four %1f-separated fields: the last says whether the ref names a tag object
	// or the commit itself.
	text := joinLines(
		"v1.0.0\x1f9f8e7d6c5b4a39281706f5e4d3c2b1a099887766\x1fthe first release\x1ftag",
		"light\x1f00112233445566778899aabbccddeeff00112233\x1fa commit subject\x1fcommit",
	)

	tags := ParseTags(text)
	want := []Tag{
		{
			Name: "v1.0.0", Hash: "9f8e7d6c5b4a39281706f5e4d3c2b1a099887766",
			Message: "the first release", Annotated: true,
		},
		{
			Name: "light", Hash: "00112233445566778899aabbccddeeff00112233",
			Message: "a commit subject", Annotated: false,
		},
	}
	if len(tags) != len(want) {
		t.Fatalf("tags = %v, want %d entries", tags, len(want))
	}
	for index := range want {
		if tags[index] != want[index] {
			t.Errorf("tag %d = %+v, want %+v", index, tags[index], want[index])
		}
	}
}

func TestTagsAgainstARealRepository(t *testing.T) {
	repo := newRepository(t)
	repo.git("tag", "-a", "v1.0.0", "-m", "the first release")
	repo.git("tag", "light")
	reader := gitOrSkip(t)

	tags, err := reader.Tags(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("tags: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("tags = %v, want 2", tags)
	}
	// for-each-ref prints refs in ref order.
	if tags[0].Name != "light" || tags[1].Name != "v1.0.0" {
		t.Fatalf("tags = %v, want light then v1.0.0", tags)
	}
	if tags[0].Annotated {
		t.Error("a lightweight tag reports a tag object")
	}
	if tags[0].Message != "first" {
		t.Errorf("lightweight message = %q, want the commit subject", tags[0].Message)
	}
	if tags[0].Hash != repo.revParse("HEAD") {
		t.Errorf("lightweight hash = %q, want the commit", tags[0].Hash)
	}
	if !tags[1].Annotated {
		t.Error("an annotated tag does not report a tag object")
	}
	if tags[1].Message != "the first release" {
		t.Errorf("annotated message = %q", tags[1].Message)
	}
	if tags[1].Hash != repo.revParse("v1.0.0") {
		t.Errorf("annotated hash = %q, want the tag object", tags[1].Hash)
	}
}
