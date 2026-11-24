package editor

import (
	"fmt"
	"strings"
	"testing"
)

// The documentation of the completion chosen sits beside the rows of the
// list, below the line being completed: however long it is, the rows keep
// their nine lines, and choosing one with other documentation does not
// move them.
func TestCompletionDocumentationSitsBesideTheRows(t *testing.T) {
	nl := string([]byte{10})
	text := "// filler" + nl + "// filler" + nl + "func a() {" + nl + "\t." + nl + "}" + nl
	ct := newEditorTest(t, "swift", text)
	long := strings.Repeat("Adds an action to perform when the given value changes. ", 12)
	items := make([]Completion, 20)
	for i := range items {
		doc := long
		if i == 1 {
			doc = "Short."
		}
		items[i] = Completion{Label: fmt.Sprintf("onChange%02d", i), Detail: "View", Documentation: doc}
	}
	ct.st.ShowCompletions(-1, items)
	ct.tt.Frame()
	if !ct.st.CompletionMenuOpen() {
		t.Fatal("the list did not open")
	}
	// Nine whole rows, not the three the documentation used to leave.
	for i := 0; i < 9; i++ {
		r, ok := ct.tt.Find(fmt.Sprintf("onChange%02d", i))
		if !ok || r.H <= 0 {
			t.Fatalf("row %d is %+v (found %v)", i, r, ok)
		}
	}
	// Below the line being completed.
	caret, ok := ct.st.ed.caretRect(ct.st.ed.primary().head)
	if !ok {
		t.Fatal("no caret rect")
	}
	first, ok := ct.tt.Find("onChange00")
	if !ok {
		t.Fatal("the first row is not shown")
	}
	if first.Y < caret.Y+caret.H-1 {
		t.Fatalf("the list starts at %v, above the caret line that ends at %v", first.Y, caret.Y+caret.H)
	}
	// The documentation is beside the rows, not under them.
	docs, ok := ct.tt.Find(long)
	if !ok {
		t.Fatal("the documentation of the choice is not shown")
	}
	if docs.X < first.X+first.W-1 {
		t.Fatalf("the documentation starts at x=%v, not beside the rows that end at %v", docs.X, first.X+first.W)
	}
	if lh := float32(ct.st.ed.view.lineHeight); docs.H > 9*lh {
		t.Fatalf("the documentation is %v high, want at most nine lines of %v", docs.H, lh)
	}
	// Another choice, with shorter documentation, leaves the rows where
	// they were.
	ct.run(MoveDown)
	ct.tt.Frame()
	short, ok := ct.tt.Find("Short.")
	if !ok {
		t.Fatal("the documentation of the second choice is not shown")
	}
	if short.Y != docs.Y {
		t.Fatalf("the documentation moved from y=%v to y=%v", docs.Y, short.Y)
	}
	moved, ok := ct.tt.Find("onChange00")
	if !ok {
		t.Fatal("the first row is not shown after choosing another")
	}
	if moved.Y != first.Y || moved.X != first.X {
		t.Fatalf("the rows moved from %+v to %+v", first, moved)
	}
}
