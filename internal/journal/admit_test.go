package journal

import "testing"

func TestAdmitStopsAtLastCompleteSequence(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"plain text", 10},
		{"hello\x1b[38;5;208mwor", 19},
		{"osc-open\x1b]0;title", 8},
		{"trail\x1b[38;5;208", 5},
	}
	for _, c := range cases {
		a := &Admitter{}
		if got := a.Feed([]byte(c.in)); got != c.want {
			t.Errorf("Feed(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestAdmitIsPerCall(t *testing.T) {
	a := &Admitter{}
	a.Feed([]byte("abcdef"))
	// A second call must report the admissible prefix of *this* buffer, not a
	// running total; a stale `last` silently halves the accounted offset.
	if got := a.Feed([]byte("x\x1b[38")); got != 1 {
		t.Fatalf("second Feed = %d, want 1", got)
	}
}
