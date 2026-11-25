package editor

import (
	"fmt"
	"strings"
	"testing"
)

// The list opens below the line being completed, and stays there and inside
// the window where the caret leaves it no room to the right: it moves along
// the caret, never above it nor to the window's left edge.
func TestCompletionStaysBelowTheCaretAtTheWindowEdge(t *testing.T) {
	nl := string([]byte{10})
	// A long line pushes the caret to the right of the window the tester
	// opens, so the list is wider than the room after it.
	text := "func a() {" + nl + "\t" + strings.Repeat("call(", 8) + "Add|" + nl + "}" + nl
	ct := newEditorTest(t, "swift", text)
	long := strings.Repeat("Adds an action to perform when the given value changes. ", 6)
	items := make([]Completion, 12)
	for i := range items {
		items[i] = Completion{
			Label:         fmt.Sprintf("AddCustom%02d", i),
			Detail:        "func(definition agentadapters.CustomAgentDefinition)",
			Documentation: long,
		}
	}
	ct.st.ShowCompletions(-1, items)
	ct.tt.Frame()
	first, ok := ct.tt.Find("AddCustom00")
	if !ok {
		t.Fatal("the list did not open")
	}
	caret, ok := ct.st.ed.caretRect(ct.st.ed.primary().head)
	if !ok {
		t.Fatal("no caret rect")
	}
	// Below the caret line, not above it.
	if first.Y < caret.Y+caret.H-1 {
		t.Fatalf("the list starts at y=%v, above the caret line that ends at %v", first.Y, caret.Y+caret.H)
	}
	// Inside the window, and beside the caret's column, not at the
	// window's left edge: the list spans the caret along its width.
	w, h := float32(600), float32(400)
	docs, ok := ct.tt.Find(long)
	if !ok {
		t.Fatal("the documentation of the choice is not shown")
	}
	panelRight := docs.X + docs.W
	panelLeft := first.X - 4
	if panelRight > w {
		t.Fatalf("the list ends at x=%v, outside the window %v wide", panelRight, w)
	}
	if panelLeft < 4 || first.Y+first.H > h {
		t.Fatalf("the list is at %+v, outside the window %vx%v", first, w, h)
	}
	if caret.X < panelLeft || caret.X > panelRight {
		t.Fatalf("the list spans x=%v..%v, away from the caret at x=%v", panelLeft, panelRight, caret.X)
	}
}
