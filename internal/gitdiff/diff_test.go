package gitdiff

import (
	"strings"
	"testing"
)

// Getting the patch parser wrong is quiet: a dropped hunk looks like a file that
// did not change, and a wrong line number is one nobody checks against the file.

const twoHunks = `diff --git a/Sources/App.swift b/Sources/App.swift
index 4cb29ea..6addb9b 100644
--- a/Sources/App.swift
+++ b/Sources/App.swift
@@ -1,4 +1,5 @@
 import Foundation
-let greeting = "hello"
+let greeting = "good morning"
+let farewell = "bye"
 
 print(greeting)
@@ -20,3 +21,2 @@ func main() {
 let a = 1
-let b = 2
 let c = 3
`

func TestParseUnifiedHunks(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		hunks     int
		oldStarts []int
		newStarts []int
		truncated bool
	}{
		{name: "two hunks", text: twoHunks, hunks: 2, oldStarts: []int{1, 20}, newStarts: []int{1, 21}},
		{name: "empty patch", text: "", hunks: 0},
		{name: "complete single hunk", hunks: 1, oldStarts: []int{1}, newStarts: []int{1},
			text: "diff --git a/ok.txt b/ok.txt\n--- a/ok.txt\n+++ b/ok.txt\n@@ -1,2 +1,2 @@\n a\n-b\n+c\n"},
		{name: "cut off mid-print", hunks: 1, oldStarts: []int{1}, newStarts: []int{1}, truncated: true,
			text: "diff --git a/big.txt b/big.txt\n--- a/big.txt\n+++ b/big.txt\n" +
				"@@ -1,2 +1,2 @@\n a\n-b\n+c\n@@ -50,4 +50,4 @@\n x\n-y\n+z\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			patch := ParseUnified("", tc.text)
			if len(patch.Hunks) != tc.hunks {
				t.Fatalf("hunks = %d, want %d", len(patch.Hunks), tc.hunks)
			}
			if patch.Truncated != tc.truncated {
				t.Errorf("truncated = %v, want %v", patch.Truncated, tc.truncated)
			}
			for index, want := range tc.oldStarts {
				if got := patch.Hunks[index].OldStart; !sameNumber(got, intp(want)) {
					t.Errorf("hunk %d old start = %v, want %d", index, deref(got), want)
				}
			}
			for index, want := range tc.newStarts {
				if got := patch.Hunks[index].NewStart; !sameNumber(got, intp(want)) {
					t.Errorf("hunk %d new start = %v, want %d", index, deref(got), want)
				}
			}
		})
	}
}

func TestParseUnifiedSections(t *testing.T) {
	patch := ParseUnified("Sources/App.swift", twoHunks)
	if patch.Hunks[0].Section != "" {
		t.Errorf("first section = %q, want empty", patch.Hunks[0].Section)
	}
	if got := patch.Hunks[1].Section; got != "func main() {" {
		t.Errorf("second section = %q", got)
	}
	if got := patch.Hunks[1].Header; got != "@@ -20,3 +21,2 @@ func main() {" {
		t.Errorf("header = %q", got)
	}
}

func TestParseUnifiedLineKindsAndNumbers(t *testing.T) {
	lines := ParseUnified("Sources/App.swift", twoHunks).Hunks[0].Lines
	wantKinds := []LineKind{Context, Removed, Added, Added, Context, Context}
	if len(lines) != len(wantKinds) {
		t.Fatalf("lines = %d, want %d", len(lines), len(wantKinds))
	}
	for index, want := range wantKinds {
		if lines[index].Kind != want {
			t.Errorf("line %d kind = %v, want %v", index, lines[index].Kind, want)
		}
	}
	if lines[0].Text != " import Foundation" {
		t.Errorf("context text = %q", lines[0].Text)
	}
	if lines[1].Text != "-let greeting = \"hello\"" {
		t.Errorf("removed text = %q", lines[1].Text)
	}

	tests := []struct {
		line    int
		old     *int
		newLine *int
	}{
		{0, intp(1), intp(1)},
		{1, intp(2), nil},
		{2, nil, intp(2)},
		{3, nil, intp(3)},
		{4, intp(3), intp(4)},
	}
	for _, tc := range tests {
		got := lines[tc.line]
		if !sameNumber(got.OldNumber, tc.old) || !sameNumber(got.NewNumber, tc.newLine) {
			t.Errorf("line %d numbers = %v/%v, want %v/%v", tc.line,
				deref(got.OldNumber), deref(got.NewNumber), deref(tc.old), deref(tc.newLine))
		}
	}
}

func TestParseUnifiedTotals(t *testing.T) {
	diff := ParseUnified("Sources/App.swift", twoHunks)
	if got := diff.AddedLines(); got != 2 {
		t.Errorf("added = %d, want 2", got)
	}
	if got := diff.RemovedLines(); got != 2 {
		t.Errorf("removed = %d, want 2", got)
	}
	if got := len(diff.Hunks); got != 2 {
		t.Errorf("hunks = %d, want 2", got)
	}
	if diff.HasNoTextualChanges() {
		t.Error("a patch with hunks has textual changes")
	}
}

func TestParseUnifiedNoNewlineMarker(t *testing.T) {
	text := "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n" +
		"@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+c\n\\ No newline at end of file\n"
	patch := ParseUnified("", text)
	if len(patch.Hunks) != 1 {
		t.Fatalf("hunks = %d", len(patch.Hunks))
	}
	lines := patch.Hunks[0].Lines
	if len(lines) != 5 {
		t.Fatalf("lines = %d, want 5", len(lines))
	}
	if lines[2].Kind != NoNewline || lines[4].Kind != NoNewline {
		t.Fatalf("marker kinds = %v/%v", lines[2].Kind, lines[4].Kind)
	}
	if !sameNumber(lines[2].OldNumber, lines[1].OldNumber) ||
		!sameNumber(lines[2].NewNumber, lines[1].NewNumber) {
		t.Error("the marker is not numbered like the line above it")
	}
	if patch.Truncated {
		t.Error("a complete patch was reported as cut off")
	}
}

func TestParseUnifiedBinary(t *testing.T) {
	text := "diff --git a/Assets/logo.png b/Assets/logo.png\nindex 1165eb3..1f03219 100644\n" +
		"Binary files a/Assets/logo.png and b/Assets/logo.png differ\n"
	patch := ParseUnified("", text)
	if !patch.Binary || len(patch.Hunks) != 0 {
		t.Fatalf("binary = %v, hunks = %d", patch.Binary, len(patch.Hunks))
	}
	if !patch.Binary {
		t.Error("the patch lost its binary flag")
	}
}

func TestParseUnifiedRename(t *testing.T) {
	text := "diff --git a/old/name.swift b/new/name.swift\nsimilarity index 100%\n" +
		"rename from old/name.swift\nrename to new/name.swift\n"
	patch := ParseUnified("", text)
	if patch.OriginalPath != "old/name.swift" {
		t.Errorf("original path = %q", patch.OriginalPath)
	}
	if len(patch.Hunks) != 0 {
		t.Errorf("hunks = %d, want 0", len(patch.Hunks))
	}
	if !ParseUnified("new/name.swift", text).HasNoTextualChanges() {
		t.Error("a pure rename has no textual changes")
	}
}

func TestParseUnifiedCopyFrom(t *testing.T) {
	if got := ParseUnified("", "diff --git a/a b/b\ncopy from a\ncopy to b\n").OriginalPath; got != "a" {
		t.Errorf("original path = %q, want a", got)
	}
}

func TestParseUnifiedNewFile(t *testing.T) {
	text := "diff --git a/scratch.txt b/scratch.txt\nnew file mode 100644\n--- /dev/null\n" +
		"+++ b/scratch.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n"
	patch := ParseUnified("", text)
	if len(patch.Hunks) != 1 {
		t.Fatalf("hunks = %d", len(patch.Hunks))
	}
	hunk := patch.Hunks[0]
	if !sameNumber(hunk.OldStart, intp(0)) {
		t.Errorf("old start = %v, want 0", deref(hunk.OldStart))
	}
	for index, line := range hunk.Lines {
		if line.Kind != Added || line.OldNumber != nil {
			t.Errorf("line %d kind = %v old = %v", index, line.Kind, deref(line.OldNumber))
		}
	}
	if !sameNumber(hunk.Lines[0].NewNumber, intp(1)) {
		t.Errorf("first new number = %v", deref(hunk.Lines[0].NewNumber))
	}
}

func TestParseUnifiedCombinedDiff(t *testing.T) {
	// One range per parent, and no single pair of line numbers for a gutter.
	text := "diff --cc conflict.txt\nindex 1111111,2222222..3333333\n--- a/conflict.txt\n" +
		"+++ b/conflict.txt\n@@@ -1,2 -1,2 +1,5 @@@\n  context\n++ours\n+-theirs\n"
	patch := ParseUnified("", text)
	if len(patch.Hunks) != 1 {
		t.Fatalf("hunks = %d", len(patch.Hunks))
	}
	hunk := patch.Hunks[0]
	if hunk.OldStart != nil || hunk.NewStart != nil {
		t.Errorf("combined hunk kept numbers: %v/%v", deref(hunk.OldStart), deref(hunk.NewStart))
	}
	for index, line := range hunk.Lines {
		if line.OldNumber != nil || line.NewNumber != nil {
			t.Errorf("line %d kept numbers", index)
		}
	}
	if patch.Truncated {
		t.Error("combined diff reported as truncated")
	}
}

func TestParseHunkHeader(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		old     *int
		oldN    *int
		newLine *int
		newN    *int
		section string
	}{
		{name: "single line ranges", line: "@@ -5 +5 @@",
			old: intp(5), oldN: intp(1), newLine: intp(5), newN: intp(1)},
		{name: "with section", line: "@@ -12,7 +14,9 @@ func foo()",
			old: intp(12), oldN: intp(7), newLine: intp(14), newN: intp(9), section: "func foo()"},
		{name: "malformed", line: "@@ nonsense @@"},
		{name: "combined", line: "@@@ -1,2 -1,2 +1,3 @@@"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseHunkHeader(tc.line)
			if !sameNumber(got.OldStart, tc.old) || !sameNumber(got.OldCount, tc.oldN) ||
				!sameNumber(got.NewStart, tc.newLine) || !sameNumber(got.NewCount, tc.newN) {
				t.Errorf("ranges = %v,%v/%v,%v", deref(got.OldStart), deref(got.OldCount),
					deref(got.NewStart), deref(got.NewCount))
			}
			if got.Section != tc.section {
				t.Errorf("section = %q, want %q", got.Section, tc.section)
			}
		})
	}
}

func TestParseUnifiedSkipsUnmodelledHeaders(t *testing.T) {
	text := "diff --git a/a b/a\nindex 111..222 100644\n--- a/a\n+++ b/a\n" +
		"@@ -1,1 +1,2 @@\n a\n+plus\n"
	patch := ParseUnified("", text)
	if len(patch.Hunks) != 1 || len(patch.Hunks[0].Lines) != 2 {
		t.Fatalf("hunks = %d lines = %d", len(patch.Hunks), len(patch.Hunks[0].Lines))
	}
}

func TestParseUnifiedCutInsideLastLine(t *testing.T) {
	// The ceiling landed inside the last line, so the hunk never reached its
	// declared count.
	patch := ParseUnified("", "diff --git a/big b/big\n--- a/big\n+++ b/big\n"+
		"@@ -1,3 +1,3 @@\n one\n-two\n+t")
	if !patch.Truncated {
		t.Fatal("expected truncation")
	}
	if len(patch.Hunks) != 0 {
		t.Errorf("hunks = %d, want the incomplete one dropped", len(patch.Hunks))
	}
}

func TestParseUnifiedMultipleFilesKeepHunksSeparate(t *testing.T) {
	text := strings.Join([]string{
		"diff --git a/a b/a", "--- a/a", "+++ b/a", "@@ -1,1 +1,1 @@", "-x", "+y",
		"diff --git a/b b/b", "--- a/b", "+++ b/b", "@@ -7,1 +7,1 @@", "-p", "+q",
	}, "\n") + "\n"
	patch := ParseUnified("", text)
	if len(patch.Hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(patch.Hunks))
	}
	if !sameNumber(patch.Hunks[1].OldStart, intp(7)) {
		t.Errorf("second hunk start = %v", deref(patch.Hunks[1].OldStart))
	}
}

func intp(value int) *int { return &value }

func deref(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func sameNumber(got, want *int) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return *got == *want
}
