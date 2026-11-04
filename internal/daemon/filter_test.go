package daemon

import "testing"

func TestTitleStripNeverTouchesScreenText(t *testing.T) {
	full := append([]byte("ab"), []byte("\x1b]0;\u2733 Claude Code\x07")...)
	full = append(full, []byte("cd\x1b]2;\u2726 working\x1b\\ef")...)
	want := "abcdef"
	for cut := 0; cut <= len(full); cut++ {
		var s titleStrip
		head := s.Strip(full[:cut])
		tail := s.Strip(full[cut:])
		got := string(head) + string(tail)
		if got != want {
			t.Fatalf("cut %d: got %q, want %q", cut, got, want)
		}
	}
}

func TestTitleStripKeepsOtherEscapes(t *testing.T) {
	var s titleStrip
	got := string(s.Strip([]byte("\x1b[31mred\x1b[0m")))
	if got != "\x1b[31mred\x1b[0m" {
		t.Fatalf("got %q", got)
	}
}
