package app

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// The import a completion adds lands on the offsets of the text the list was
// asked for: line and character of the server's answer, not bytes.
func TestCompletionEditsMapTheImportToAnOffset(t *testing.T) {
	nl := string([]byte{10})
	quote := string([]byte{34})
	text := "package main" + nl + nl + "func main() {" + nl + "	fmt." + nl + "}" + nl
	edits := completionEdits(text, []lsp.TextEdit{{
		Range:   lsp.Range{Start: lsp.Position{Line: 1, Character: 0}, End: lsp.Position{Line: 1, Character: 0}},
		NewText: nl + "import " + quote + "fmt" + quote + nl,
	}})
	if len(edits) != 1 {
		t.Fatalf("got %d edits, want one", len(edits))
	}
	if at := len("package main" + nl); edits[0].Start != at || edits[0].End != at {
		t.Fatalf("the import goes at %d..%d, want %d", edits[0].Start, edits[0].End, at)
	}
	// An edit past the end of the text is clamped, not written out of range.
	far := completionEdits(text, []lsp.TextEdit{{
		Range:   lsp.Range{Start: lsp.Position{Line: 99, Character: 0}, End: lsp.Position{Line: 99, Character: 4}},
		NewText: "x",
	}})
	if len(far) != 1 || far[0].Start != len(text) || far[0].End != len(text) {
		t.Fatalf("an out-of-range edit became %+v, want it clamped to %d", far, len(text))
	}
}
