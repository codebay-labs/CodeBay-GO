package gitread

import (
	"context"
	"strings"
	"testing"
)

func TestBlameNamesTheLastCommitOfEachLine(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)

	// One line from the first commit, one added by a second author, so the file
	// has two origins to tell apart.
	repo.write("README.md", "one\nTWO\nthree\n")
	repo.git("config", "user.name", "Second Author")
	repo.git("commit", "-am", "change the second line")

	lines, err := reader.Blame(context.Background(), repo.root, "README.md")
	if err != nil {
		t.Fatalf("blame: %v", err)
	}
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	for index, line := range lines {
		if line.Line != index+1 {
			t.Errorf("line %d = %d", index, line.Line)
		}
		if len(line.Hash) != 40 {
			t.Errorf("line %d hash = %q", index+1, line.Hash)
		}
		if line.Time.IsZero() {
			t.Errorf("line %d has no time", index+1)
		}
	}
	if lines[0].Summary != "first" {
		t.Errorf("first line summary = %q", lines[0].Summary)
	}
	if lines[1].Summary != "change the second line" {
		t.Errorf("second line summary = %q", lines[1].Summary)
	}
	if lines[1].Author != "Second Author" {
		t.Errorf("second line author = %q", lines[1].Author)
	}
	if lines[0].Author != "CodeBay Tests" {
		t.Errorf("first line author = %q", lines[0].Author)
	}
}

func TestParseBlameReadsPorcelain(t *testing.T) {
	text := strings.Join([]string{
		"0123456789012345678901234567890123456789 1 1 1",
		"author Ada",
		"author-time 1600000000",
		"summary first commit",
		"filename a.go",
		"	package a",
		"^89abcdef0123456789abcdef0123456789abcdef 2 2 1",
		"author Grace",
		"author-time 1600000100",
		"summary second commit",
		"filename a.go",
		"	func main() {}",
	}, "\n")
	lines := ParseBlame(text)
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	if lines[0].Line != 1 || lines[0].Hash != "0123456789012345678901234567890123456789" {
		t.Errorf("line 0 = %+v", lines[0])
	}
	if lines[1].Line != 2 || lines[1].Hash != "89abcdef0123456789abcdef0123456789abcdef" {
		t.Errorf("line 1 = %+v", lines[1])
	}
	if lines[1].Author != "Grace" || lines[1].Summary != "second commit" {
		t.Errorf("line 1 author/summary = %+v", lines[1])
	}
}
