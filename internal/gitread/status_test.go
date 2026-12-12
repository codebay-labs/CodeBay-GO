package gitread

import (
	"os"
	"path/filepath"
	"testing"
)

// Fixtures are NUL-separated because that is what the reads ask git for: paths may
// contain spaces, so a newline-joined fixture would test a format git never prints.

// records joins records the way -z does: NUL after each, including the last.
func records(lines ...string) string {
	out := ""
	for _, line := range lines {
		out += line + "\x00"
	}
	return out
}

var statusFixture = records(
	"# branch.oid 6addb9b7c753aa12cdc6c0f22d7c7fe4b43ec8eb",
	"# branch.head main",
	"# branch.upstream origin/main",
	"# branch.ab +1 -2",
	"1 MM N... 100644 100644 100644 4cb29ea 6addb9b a.txt",
	"1 .M N... 100644 100644 100644 1165eb3 1165eb3 blob.bin",
	// A staged rename: destination here, source in the next chunk.
	"2 R. N... 100644 100644 100644 587be6b 587be6b R100 renamed.txt",
	"moved.txt",
	"u UU N... 100644 100644 100644 100644 6addb9b ba2906d e45c9c2 conflict.txt",
	"? untracked.txt",
	"1 .M N... 100644 100644 100644 aaaaaaa aaaaaaa docs/my notes.md",
)

func TestParseStatus(t *testing.T) {
	status := ParseStatus(statusFixture)
	if status.Branch != "main" {
		t.Errorf("branch = %q, want main", status.Branch)
	}
	if status.Upstream != "origin/main" {
		t.Errorf("upstream = %q, want origin/main", status.Upstream)
	}
	if status.Ahead != 1 || status.Behind != 2 {
		t.Errorf("ahead/behind = %d/%d, want 1/2", status.Ahead, status.Behind)
	}
	if status.DetachedOID != "6addb9b7c753aa12cdc6c0f22d7c7fe4b43ec8eb" {
		t.Errorf("oid = %q", status.DetachedOID)
	}
	// a.txt contributes two rows, so six records are seven changes.
	if len(status.Changes) != 7 {
		t.Fatalf("changes = %d, want 7", len(status.Changes))
	}

	want := []struct {
		path     string
		kind     ChangeKind
		area     Area
		original string
	}{
		{"a.txt", Modified, Staged, ""},
		{"a.txt", Modified, Unstaged, ""},
		{"blob.bin", Modified, Unstaged, ""},
		{"renamed.txt", Renamed, Staged, "moved.txt"},
		{"conflict.txt", Unmerged, Conflicted, ""},
		{"untracked.txt", Untracked, UntrackedArea, ""},
		{"docs/my notes.md", Modified, Unstaged, ""},
	}
	if len(want) != len(status.Changes) {
		t.Fatalf("want table has %d rows, got %d", len(want), len(status.Changes))
	}
	for index, expected := range want {
		got := status.Changes[index]
		if got.Path != expected.path || got.Kind != expected.kind ||
			got.Area != expected.area || got.OriginalPath != expected.original {
			t.Errorf("row %d = %+v, want %+v", index, got, expected)
		}
	}
	// A rename source is never its own row.
	for _, change := range status.Changes {
		if change.Path == "moved.txt" {
			t.Error("the rename source was listed as its own change")
		}
	}
	// Both rows of a staged-then-edited file carry the same path and differ only by
	// area.
	if status.Changes[0].Path != status.Changes[1].Path ||
		status.Changes[0].Area == status.Changes[1].Area {
		t.Error("the two a.txt rows are not told apart by area")
	}
}

func TestParseStatusEdgeShapes(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		branch  string
		changes int
	}{
		{name: "detached", text: records("# branch.oid 6addb9b", "# branch.head (detached)", "? new.txt"),
			changes: 1},
		{name: "clean", text: records("# branch.head main"), branch: "main"},
		// "!" is an ignored file, never asked for; a newer git's shape is skipped
		// rather than failing the read.
		{name: "unknown records", branch: "main", changes: 1,
			text: records("# branch.head main", "! build/",
				"1 .M N... 100644 100644 100644 a a a.txt")},
		// The source chunk is missing: still a row, without a source.
		{name: "rename without source", changes: 1,
			text: records("2 R. N... 100644 100644 100644 a a R100 b.txt")},
		{name: "type change and copy", changes: 2, text: records(
			"1 T. N... 100644 100644 100644 a a link.txt",
			"1 C. N... 100644 100644 100644 a a copy.txt")},
		{name: "empty", text: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status := ParseStatus(tc.text)
			if status.Branch != tc.branch {
				t.Errorf("branch = %q, want %q", status.Branch, tc.branch)
			}
			if len(status.Changes) != tc.changes {
				t.Errorf("changes = %d, want %d", len(status.Changes), tc.changes)
			}
		})
	}
}

func TestParseNumstat(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		key    string
		added  *int
		bin    bool
		absent string
	}{
		{name: "counts", text: records("1\t0\ta.txt"), key: "a.txt", added: intp(1)},
		{name: "binary is not zero", text: records("-\t-\tblob.bin"), key: "blob.bin", bin: true},
		// "<added>\t<removed>\t", then source, then destination: keyed by where it went.
		{name: "rename triplet", text: records("0\t0\t", "moved.txt", "renamed.txt"),
			key: "renamed.txt", added: intp(0), absent: "moved.txt"},
		// A path may contain tabs, which the split must not eat.
		{name: "tab in path", text: records("3\t1\todd\tname.txt"), key: "odd\tname.txt",
			added: intp(3)},
		{name: "empty", text: ""},
		// Destination missing: nothing to key by, so the record is dropped whole.
		{name: "truncated rename", text: records("0\t0\t", "moved.txt")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			table := ParseNumstat(tc.text)
			if tc.key == "" {
				if len(table) != 0 {
					t.Fatalf("table = %+v, want empty", table)
				}
				return
			}
			entry, ok := table[tc.key]
			if !ok {
				t.Fatalf("%q is missing from %+v", tc.key, table)
			}
			if entry.Binary != tc.bin {
				t.Errorf("binary = %v, want %v", entry.Binary, tc.bin)
			}
			if !sameInt(entry.Added, tc.added) {
				t.Errorf("added = %v, want %v", entry.Added, tc.added)
			}
			if tc.absent != "" {
				if _, listed := table[tc.absent]; listed {
					t.Errorf("%q is keyed as a change", tc.absent)
				}
			}
		})
	}
}

func TestUntrackedLines(t *testing.T) {
	tests := []struct {
		name     string
		contents []byte
		want     *int
		binary   bool
	}{
		{name: "trailing newline", contents: []byte("one\ntwo\nthree\n"), want: intp(3)},
		{name: "no trailing newline", contents: []byte("one\ntwo"), want: intp(2)},
		{name: "empty", contents: nil, want: intp(0)},
		{name: "blank lines count", contents: []byte("\n\n\n"), want: intp(3)},
		{name: "nul byte is binary", contents: []byte{'b', 'i', 'n', 0, 1, 2}, binary: true},
		{name: "invalid utf8 is binary", contents: []byte{0x61, 0xff, 0xfe, 0x62}, binary: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "count.txt")
			if err := os.WriteFile(path, tc.contents, 0o644); err != nil {
				t.Fatal(err)
			}
			lines, binary := UntrackedLines(path)
			if !sameInt(lines, tc.want) {
				t.Errorf("lines = %v, want %v", lines, tc.want)
			}
			if binary != tc.binary {
				t.Errorf("binary = %v, want %v", binary, tc.binary)
			}
		})
	}
}

func TestUntrackedLinesRefusals(t *testing.T) {
	big := make([]byte, UntrackedCountLimit+1)
	if lines, binary := UntrackedLines(writeTemp(t, "big.txt", big)); lines != nil || binary {
		t.Errorf("an oversized file reported lines = %v binary = %v", lines, binary)
	}
	if lines, _ := UntrackedLines(filepath.Join(t.TempDir(), "absent.txt")); lines != nil {
		t.Errorf("a missing file reported %d lines", *lines)
	}
	if lines, _ := UntrackedLines(t.TempDir()); lines != nil {
		t.Errorf("a directory reported %d lines", *lines)
	}
}

func writeTemp(t *testing.T, name string, contents []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func intp(value int) *int { return &value }

func sameInt(got, want *int) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return *got == *want
}
