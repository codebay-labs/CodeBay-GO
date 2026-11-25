package editor

import (
	"strings"
	"testing"
)

// Picking a completion that carries an import writes both in one go, as a
// language server offers the members of a package the file does not import.
func TestCompletionWritesTheImportItCarries(t *testing.T) {
	nl := string([]byte{10})
	quote := string([]byte{34})
	clean := "package main" + nl + nl + "func main() {" + nl + "	fmt." + nl + "}" + nl
	marked := "package main" + nl + nl + "func main() {" + nl + "	fmt.|" + nl + "}" + nl
	ct := newEditorTest(t, "go", marked)
	caret := strings.Index(clean, "fmt.") + len("fmt.")
	at := len("package main" + nl)
	ct.st.ShowCompletions(caret, []Completion{{
		Label:      "Println",
		Detail:     "func (from " + quote + "fmt" + quote + ")",
		Insert:     "Println",
		Additional: []Edit{{Start: at, End: at, Text: nl + "import " + quote + "fmt" + quote + nl}},
	}})
	ct.tt.Frame()
	if !ct.st.CompletionMenuOpen() {
		t.Fatal("the list did not open")
	}
	if !ct.st.Run(Tab) {
		t.Fatal("Tab did not accept the completion")
	}
	ct.tt.Frame()
	want := "package main" + nl + nl + "import " + quote + "fmt" + quote + nl + nl + "func main() {" + nl + "	fmt.Println" + nl + "}" + nl
	if got := ct.st.Buffer.String(); got != want {
		t.Fatalf("buffer:"+nl+"%s"+nl+"want:"+nl+"%s"+nl, got, want)
	}
	// The caret stays after the word, not after the import written above it.
	if sel := ct.st.Selection(); sel.Head != strings.Index(want, "fmt.Println")+len("fmt.Println") {
		t.Fatalf("caret at %d, want after the word it completed", sel.Head)
	}
}

// An import whose text was typed above it moves with the text, so the list
// still imports the right place after a keystroke.
func TestCompletionImportFollowsTheText(t *testing.T) {
	nl := string([]byte{10})
	quote := string([]byte{34})
	clean := "package main" + nl + nl + "func main() {" + nl + "	fmt." + nl + "}" + nl
	marked := "package main" + nl + nl + "func main() {" + nl + "	fmt.|" + nl + "}" + nl
	ct := newEditorTest(t, "go", marked)
	caret := strings.Index(clean, "fmt.") + len("fmt.")
	at := len("package main" + nl)
	ct.st.ShowCompletions(caret, []Completion{{
		Label:      "Println",
		Insert:     "Println",
		Additional: []Edit{{Start: at, End: at, Text: nl + "import " + quote + "fmt" + quote + nl}},
	}})
	ct.tt.Frame()
	// A new line above the caret moves the import's offset down by its size.
	ct.st.SetSelections(Selection{Anchor: at + 1, Head: at + 1})
	ct.st.Insert("// heading" + nl)
	ct.tt.Frame()
	ct.st.SetSelections(Selection{Anchor: caret + len("// heading" + nl), Head: caret + len("// heading" + nl)})
	if !ct.st.Run(Tab) {
		t.Fatal("Tab did not accept the completion after typing above it")
	}
	got := ct.st.Buffer.String()
	if !strings.Contains(got, "import "+quote+"fmt"+quote) {
		t.Fatalf("no import written:"+nl+"%s", got)
	}
	if !strings.Contains(got, "fmt.Println") {
		t.Fatalf("no call written:"+nl+"%s", got)
	}
}
