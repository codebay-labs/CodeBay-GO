package osc

import "testing"

func TestTitlesSurviveStatusGlyphs(t *testing.T) {
	glyphs := []string{"\u2733", "\u2726", "\u270B", "\u2802", "\u25D2", "\u25C7"}
	for _, g := range glyphs {
		s := &Scanner{}
		var got []string
		s.Feed([]byte("\x1b]0;"+g+" Reviewing\x07"), func(v string) { got = append(got, v) })
		if len(got) != 1 || got[0] != g+" Reviewing" {
			t.Errorf("glyph %q: got %q", g, got)
		}
	}
}

func TestTitleSurvivesEverySplit(t *testing.T) {
	full := []byte("\x1b]0;\u2733 Reviewing\x07")
	for cut := 0; cut <= len(full); cut++ {
		s := &Scanner{}
		var got []string
		s.Feed(full[:cut], func(v string) { got = append(got, v) })
		s.Feed(full[cut:], func(v string) { got = append(got, v) })
		if len(got) != 1 || got[0] != "\u2733 Reviewing" {
			t.Fatalf("cut at %d: got %q", cut, got)
		}
	}
}

func TestOnlyOsc0And2AreTitles(t *testing.T) {
	s := &Scanner{}
	var got []string
	s.Feed([]byte("\x1b]7;file:///tmp\x07\x1b]2;real title\x07"), func(v string) { got = append(got, v) })
	if len(got) != 1 || got[0] != "real title" {
		t.Fatalf("got %q", got)
	}
}
