package app

import "testing"

// TestFontStackResolves keeps the default family honest: the terminal never
// falls back to nothing, and the design stack is what "empty" means.
func TestFontStackResolves(t *testing.T) {
	if got := defaultMonoFamily(); got == "" {
		t.Fatal("the default family is empty")
	}
	if !isDesignFamily("JetBrains Mono") || !isDesignFamily("sf mono") {
		t.Fatal("the design stack should hold the Swift app's families")
	}
	if isDesignFamily("Comic Sans MS") {
		t.Fatal("a family outside the stack matched")
	}
	// A query that matches nothing returns nothing rather than everything.
	if matches := matchingMonoFamilies("zzz-not-a-font"); len(matches) != 0 {
		t.Fatalf("matches = %v, want none", matches)
	}
	if matches := matchingMonoFamilies(""); len(matches) > 6 {
		t.Fatalf("the empty query offered %d families, want at most 6", len(matches))
	}
}
