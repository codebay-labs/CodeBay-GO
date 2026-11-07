package app

import "testing"

// TestPaletteLineFoldsLongTitles keeps a row on one line: session titles carry
// newlines and command output, which would otherwise run over the rows below.
func TestPaletteLineFoldsLongTitles(t *testing.T) {
	cases := map[string]string{
		"one\ntwo":                  "one two",
		"  spaced \t out  ":         "spaced out",
		"line one\nline two\nthree": "line one line two three",
	}
	for in, want := range cases {
		if got := paletteLine(in); got != want {
			t.Fatalf("paletteLine(%q) = %q, want %q", in, got, want)
		}
	}

	long := ""
	for i := 0; i < paletteTitleLimit+40; i++ {
		long += "字"
	}
	got := []rune(paletteLine(long))
	if len(got) != paletteTitleLimit+1 || got[len(got)-1] != '…' {
		t.Fatalf("a long title kept %d runes of %d, want a cap with an ellipsis", len(got), len([]rune(long)))
	}
}
