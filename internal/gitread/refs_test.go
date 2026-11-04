package gitread

import (
	"strings"
	"testing"
)

// Everything the branch table shows is either a parse of git's own output or a
// number git printed, and both fail quietly when they are wrong.

const porcelainFixture = `worktree /Users/alice/src/demo
HEAD 1a2b3c4d5e6f7890a1b2c3d4e5f67890abcdef12
branch refs/heads/main

worktree /Users/alice/src/demo-feature
HEAD 9f8e7d6c5b4a39281706f5e4d3c2b1a099887766
branch refs/heads/feature/login

worktree /Users/alice/src/demo-detached
HEAD 00112233445566778899aabbccddeeff00112233
detached
locked not mounted

worktree /Users/alice/src/demo-gone
HEAD ffeeddccbbaa99887766554433221100ffeeddcc
branch refs/heads/stale
prunable gitdir file points to non-existent location

`

func TestParseWorktrees(t *testing.T) {
	entries := ParseWorktrees(porcelainFixture)
	wantPaths := []string{
		"/Users/alice/src/demo",
		"/Users/alice/src/demo-feature",
		"/Users/alice/src/demo-detached",
		"/Users/alice/src/demo-gone",
	}
	if len(entries) != len(wantPaths) {
		t.Fatalf("entries = %d, want %d", len(entries), len(wantPaths))
	}
	// The first entry is the main worktree: git prints no distinct field for it.
	for index, want := range wantPaths {
		if entries[index].Path != want {
			t.Errorf("entry %d path = %q, want %q", index, entries[index].Path, want)
		}
	}
	if entries[0].Branch != "main" || entries[1].Branch != "feature/login" {
		t.Errorf("branches = %q / %q", entries[0].Branch, entries[1].Branch)
	}
	if entries[0].Bare || entries[0].Prunable {
		t.Error("the main worktree is bare or prunable")
	}
	// git also reports "locked" here; nothing reads it, so the parse walks past it.
	if entries[2].Branch != "" || entries[2].Prunable {
		t.Errorf("detached entry = %+v", entries[2])
	}
	if !entries[3].Prunable || entries[3].Branch != "stale" {
		t.Errorf("stale entry = %+v", entries[3])
	}
}

func TestParseWorktreesEdgeShapes(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		count int
		last  string
	}{
		// The last record may end with its own newline rather than a blank line.
		{name: "no trailing blank", text: strings.TrimRight(porcelainFixture, "\n "),
			count: 4, last: "/Users/alice/src/demo-gone"},
		// The next entry's "worktree" line ends the previous one whether or not git
		// printed the blank line between them.
		{name: "missing blank",
			text:  "worktree /a\nHEAD 1\nbranch refs/heads/a\nworktree /b\nHEAD 2\n",
			count: 2, last: "/b"},
		{name: "empty", count: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entries := ParseWorktrees(tc.text)
			if len(entries) != tc.count {
				t.Fatalf("entries = %d, want %d", len(entries), tc.count)
			}
			if tc.count > 0 && entries[tc.count-1].Path != tc.last {
				t.Errorf("last path = %q, want %q", entries[tc.count-1].Path, tc.last)
			}
		})
	}
	// A bare repository has no working directory and no branch to report.
	bare := ParseWorktrees("worktree /srv/repo.git\nHEAD 1a2b3c\nbare\n\n")
	if len(bare) != 1 || !bare[0].Bare || bare[0].Branch != "" {
		t.Errorf("bare entry = %+v", bare)
	}
}

func TestParseUpstreamTrack(t *testing.T) {
	tests := []struct {
		text   string
		ahead  int
		behind int
		gone   bool
	}{
		{text: ""},
		{text: "[gone]", gone: true},
		{text: "[ahead 2]", ahead: 2},
		{text: "[behind 3]", behind: 3},
		{text: "[ahead 2, behind 3]", ahead: 2, behind: 3},
		{text: "  [ahead 1]  ", ahead: 1},
		// An unparsed shape degrades to "nothing to report".
		{text: "[something else]"},
		{text: "ahead 4"},
	}
	for _, tc := range tests {
		got := ParseUpstreamTrack(tc.text)
		if got.Ahead != tc.ahead || got.Behind != tc.behind || got.Gone != tc.gone {
			t.Errorf("%q = %+v, want +%d -%d gone %v", tc.text, got, tc.ahead, tc.behind, tc.gone)
		}
	}
}

func TestParseBranches(t *testing.T) {
	// Six NUL-separated fields, exactly as BranchFormat asks for.
	text := joinLines(
		fields("main", "refs/heads/main", "origin/main", "[ahead 2, behind 1]",
			"first commit", "2026-02-14T15:30:12+08:00"),
		fields("feature/login", "refs/heads/feature/login", "origin/feature/login", "[gone]",
			"add the login screen", "2026-02-13T09:00:00Z"),
		fields("topic", "refs/heads/topic", "", "", "loose ends", ""),
		fields("origin/main", "refs/remotes/origin/main", "", "", "first commit",
			"2026-02-14T15:30:12+08:00"),
		fields("origin/HEAD", "refs/remotes/origin/HEAD", "", "", "first commit", ""),
	)
	branches := ParseBranches(text, []Worktree{
		{Path: "/Users/alice/src/demo", Branch: "main"},
		{Path: "/Users/alice/src/demo-feature", Branch: "feature/login"},
	}, []string{"main"})

	// Four branches, not five: origin/HEAD is a symbolic ref, not a branch. Local
	// first, then remotes, each alphabetical.
	names := branchNames(branches)
	if want := "feature/login,main,topic,origin/main"; strings.Join(names, ",") != want {
		t.Fatalf("branches = %v, want %s", names, want)
	}

	main := branches[1]
	if main.Ahead != 2 || main.Behind != 1 || main.Upstream != "origin/main" {
		t.Errorf("main drift = %+v", main)
	}
	if main.Subject != "first commit" || main.CheckedOutAt != "/Users/alice/src/demo" {
		t.Errorf("main = %+v", main)
	}
	if !main.MergedIntoTarget || main.Remote {
		t.Errorf("main merged = %v remote = %v", main.MergedIntoTarget, main.Remote)
	}
	if main.CommittedAt == nil || main.CommittedAt.Year() != 2026 {
		t.Errorf("main date = %v", main.CommittedAt)
	}

	login := branches[0]
	if !login.UpstreamGone || login.CheckedOutAt != "/Users/alice/src/demo-feature" {
		t.Errorf("login = %+v", login)
	}

	if topic := branches[2]; topic.Upstream != "" || topic.CheckedOutAt != "" ||
		topic.CommittedAt != nil {
		t.Errorf("topic = %+v, want no upstream, no checkout and no date", topic)
	}
	if !branches[3].Remote {
		t.Error("origin/main is not marked remote")
	}
}

func TestParseBranchesEdgeShapes(t *testing.T) {
	if branches := ParseBranches("", nil, nil); len(branches) != 0 {
		t.Errorf("branches = %v, want none", branches)
	}
	// Fewer than six fields is a shape this build does not model.
	short := "refs/heads/main" + "\x00" + "refs/heads/main" + "\x00"
	if branches := ParseBranches(short, nil, nil); len(branches) != 0 {
		t.Errorf("branches = %v, want none", branches)
	}
}

func TestParseMerged(t *testing.T) {
	merged := ParseMerged("main\nfeature/login\n\n  topic  \n")
	if want := "main,feature/login,topic"; strings.Join(merged, ",") != want {
		t.Errorf("merged = %v, want %s", merged, want)
	}
}

// fields joins one for-each-ref record's fields with NUL, as the format asks.
func fields(values ...string) string { return strings.Join(values, "\x00") }

func joinLines(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func branchNames(branches []Branch) []string {
	names := make([]string, 0, len(branches))
	for _, branch := range branches {
		names = append(names, branch.Name)
	}
	return names
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}
