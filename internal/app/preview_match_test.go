package app

import "testing"

// TestFirstMatchLine proves the reader lands on the line that holds the query.
func TestFirstMatchLine(t *testing.T) {
	text := "# Title\n\nRun the thing twice.\nTwice more.\n"
	line, ok := firstMatchLine(text, "twice")
	if !ok || line != 2 {
		t.Fatalf("line = %d ok = %v, want line 2", line, ok)
	}
	if _, ok := firstMatchLine(text, "absent"); ok {
		t.Fatal("a word that is not there matched")
	}
	if _, ok := firstMatchLine(text, "  "); ok {
		t.Fatal("a blank needle matched")
	}
}
