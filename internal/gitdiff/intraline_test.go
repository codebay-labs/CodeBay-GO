package gitdiff

import (
	"strings"
	"testing"
)

// Intraline is bounded work on attacker-shaped input: a minified line is longer
// than a screen, so the walk's ceiling is a correctness property too.

func spansEqual(got []Span, want []Span) bool {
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

// marked is the text a set of spans covers, which is what a reader sees banded.
func marked(text string, spans []Span) []string {
	runes := []rune(text)
	out := make([]string, 0, len(spans))
	for _, span := range spans {
		out = append(out, string(runes[span.Start:span.End]))
	}
	return out
}

func TestIntralineMarkerSkipped(t *testing.T) {
	// Marker and all, so offsets index the strings as handed over.
	const removed = `-let greeting = "hello"`
	const added = `+let greeting = "good morning"`
	got := Intraline(removed, added)
	if !spansEqual(got.Removed, []Span{{Start: 17, End: 22}}) {
		t.Errorf("removed spans = %v", got.Removed)
	}
	if !spansEqual(got.Added, []Span{{Start: 17, End: 29}}) {
		t.Errorf("added spans = %v", got.Added)
	}
	if spans := marked(removed, got.Removed); spans[0] != "hello" {
		t.Errorf("marked %q, want hello", spans[0])
	}
}

func TestIntralineMarkerItselfNeverMarked(t *testing.T) {
	got := Intraline("-alpha", "+beta")
	for _, span := range append(append([]Span{}, got.Removed...), got.Added...) {
		if span.Start == 0 {
			t.Errorf("span %v marks the marker character", span)
		}
	}
}

func TestIntralineIdentical(t *testing.T) {
	if got := Intraline(" same line", " same line"); !got.IsEmpty() {
		t.Errorf("identical lines marked: %v", got)
	}
}

func TestIntralinePureInsertion(t *testing.T) {
	// A missing middle on one side is one run there and nothing on the other.
	got := Intraline("-f(a, b)", "+f(a, b, c)")
	if !spansEqual(got.Removed, nil) {
		t.Errorf("removed spans = %v, want none", got.Removed)
	}
	if spans := marked("+f(a, b, c)", got.Added); len(spans) != 1 || spans[0] != ", c" {
		t.Errorf("marked %q, want [, c]", spans)
	}
}

func TestIntralineSingleWordChange(t *testing.T) {
	got := Intraline(" oldValue = compute(a)", " newValue = compute(a)")
	if spans := marked(" oldValue = compute(a)", got.Removed); len(spans) != 1 || spans[0] != "old" {
		t.Fatalf("removed marked %q, want [old]", spans)
	}
	if spans := marked(" newValue = compute(a)", got.Added); len(spans) != 1 || spans[0] != "new" {
		t.Errorf("added marked %q, want [new]", spans)
	}
}

func TestIntralineSeveralRuns(t *testing.T) {
	got := Intraline(" call(alpha, beta)", " call(gamma, delta)")
	if len(got.Removed) != 2 || len(got.Added) != 2 {
		t.Fatalf("runs = %v / %v, want two each", got.Removed, got.Added)
	}
}

func TestIntralineResynchronises(t *testing.T) {
	// A word that turns up again a token or two later resynchronises the walk, so
	// the text between the two matches is not banded.
	got := Intraline(" set(a, b, c)", " set(a, q, b, c)")
	for _, span := range marked(" set(a, b, c)", got.Removed) {
		if strings.Contains(span, "b") || strings.Contains(span, "c") {
			t.Errorf("unchanged text marked on the removed side: %q", span)
		}
	}
	if len(got.Added) != 1 {
		t.Fatalf("added runs = %v, want one insertion", got.Added)
	}
}

func TestIntralineBareLineWithoutMarker(t *testing.T) {
	// A caller passing a bare line still gets offsets that index it.
	got := Intraline("alpha", "beta")
	if len(got.Removed) != 1 || got.Removed[0].Start != 0 {
		t.Errorf("removed spans = %v", got.Removed)
	}
}

func TestIntralineBoundedOnLongPair(t *testing.T) {
	// Past the ceiling the whole middle is banded rather than walked: one
	// pathological pair must not stall a panel.
	got := Intraline(" "+strings.Repeat("a", maxWalkedCharacters),
		" "+strings.Repeat("b", maxWalkedCharacters))
	if len(got.Removed) != 1 || len(got.Added) != 1 {
		t.Fatalf("runs = %v / %v, want one each", got.Removed, got.Added)
	}
	if got.Removed[0].End-got.Removed[0].Start != maxWalkedCharacters {
		t.Errorf("removed run length = %d", got.Removed[0].End-got.Removed[0].Start)
	}
}

func TestIntralineUnicodeOffsetsAreCharacters(t *testing.T) {
	// Character offsets, not bytes: one accented letter is two bytes, which would
	// put every span after it in the wrong place.
	got := Intraline("-héllo wörld", "+héllo wérld")
	if len(got.Removed) != 1 || len(got.Added) != 1 {
		t.Fatalf("runs = %v / %v", got.Removed, got.Added)
	}
	if spans := marked("-héllo wörld", got.Removed); spans[0] != "ö" {
		t.Errorf("removed marked %q, want ö", spans[0])
	}
	if spans := marked("+héllo wérld", got.Added); spans[0] != "é" {
		t.Errorf("added marked %q, want é", spans[0])
	}
}

func TestIntralineLongPairUnderCeilingIsWalked(t *testing.T) {
	// Walked, not banded whole: a shared prefix of a hundred characters comes back
	// unmarked, which the ceiling path could not produce.
	prefix := " " + strings.Repeat("x", 100)
	got := Intraline(prefix+" alpha", prefix+" beta")
	if len(got.Removed) != 1 || len(got.Added) != 1 {
		t.Fatalf("runs = %v / %v", got.Removed, got.Added)
	}
	if got.Removed[0].Start <= len(prefix) {
		t.Errorf("removed run starts at %d, inside the common prefix", got.Removed[0].Start)
	}
}

func TestIntralineEmptyPair(t *testing.T) {
	if got := Intraline("", ""); !got.IsEmpty() {
		t.Errorf("empty pair marked %v", got)
	}
}
