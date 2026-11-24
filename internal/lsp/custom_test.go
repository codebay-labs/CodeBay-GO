package lsp

import "testing"

// TestCustomSpecOverridesBuiltin proves a hand-added server wins its extension
// and gives it back when the list is cleared.
func TestCustomSpecOverridesBuiltin(t *testing.T) {
	defer SetCustom(nil)
	SetCustom([]*ServerSpec{{
		ID: "swift", Name: "sourcekit-lsp", Command: "sourcekit-lsp",
		Extensions: []string{".EXAMPLE"}, LanguageID: "example",
	}})
	if spec := SpecForPath("/tmp/custom.EXAMPLE"); spec == nil || spec.ID != "swift" {
		t.Fatalf("SpecForPath = %+v, want the custom server", spec)
	}
	if got := LanguageIDForPath("/tmp/custom.EXAMPLE"); got != "example" {
		t.Fatalf("language = %q, want example", got)
	}
	SetCustom(nil)
	if spec := SpecForPath("/tmp/custom.EXAMPLE"); spec != nil {
		t.Fatalf("cleared custom list still answers: %+v", spec)
	}
	if spec := SpecForPath("/tmp/main.go"); spec == nil || spec.ID != "gopls" {
		t.Fatalf("built-ins stopped resolving: %+v", spec)
	}
}
