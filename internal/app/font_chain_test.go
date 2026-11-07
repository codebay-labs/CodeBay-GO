package app

import (
	"strings"
	"testing"
)

// TestMonoFamilyChainKeepsTheChosenFontFirst proves the terminal's font setting
// is a list: the chosen family leads, and a fallback follows only when it is
// installed here.
func TestMonoFamilyChainKeepsTheChosenFontFirst(t *testing.T) {
	chain := monoFamilyChain("Menlo")
	parts := strings.Split(chain, ", ")
	if len(parts) == 0 || parts[0] != "Menlo" {
		t.Fatalf("chain = %q, want Menlo first", chain)
	}
	installed := map[string]bool{}
	for _, family := range allInstalledFamilies() {
		installed[strings.ToLower(family)] = true
	}
	for _, part := range parts[1:] {
		if !installed[strings.ToLower(part)] {
			t.Fatalf("chain names %q, which is not installed", part)
		}
	}
	// The same family twice would make the chain pointless.
	seen := map[string]bool{}
	for _, part := range parts {
		key := strings.ToLower(part)
		if seen[key] {
			t.Fatalf("chain repeats %q: %s", part, chain)
		}
		seen[key] = true
	}
	// An empty setting still produces a usable list.
	if chain := monoFamilyChain(""); chain == "" {
		t.Fatal("an empty setting produced no font")
	}
}
