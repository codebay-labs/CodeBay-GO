package editor

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Cmd over a name marks it as IntelliJ marks what a Cmd+click would open: its
// text in the link color, under a hairline bar that spans it, and both go when
// Cmd does.
func TestCmdUnderline(t *testing.T) {
	const text = "func main() {\n\thello()\n}\n"
	ct := newEditorTest(t, "go", text+"|")
	ct.st.Theme = &Theme{Background: ui.RGB(255, 255, 255), Text: ui.RGB(0, 0, 0), Cursor: ui.RGB(0, 0, 255), Link: ui.RGB(0, 0, 255)}
	ct.st.OnDefinition = func(int) {}
	tt, ed := ct.tt, &ct.st.ed
	tt.Frame()

	off := strings.Index(text, "hello")
	if off < 0 {
		t.Fatal("the text lost hello")
	}
	start, end, ok := ed.cmdName(off + 2)
	if !ok || start != off || end != off+len("hello") {
		t.Fatalf("Cmd over hello named %d..%d (%v), wanted %d..%d", start, end, ok, off, off+len("hello"))
	}
	if _, _, ok := ed.cmdName(off - 1); ok {
		t.Fatal("an indent under Cmd got a name")
	}
	u, ok := ed.cmdUnderline(start, end)
	if !ok {
		t.Fatal("hello has no underline")
	}
	if u.H != 1 {
		t.Fatalf("the bar is %v high, wanted a hairline", u.H)
	}

	cr, ok := ed.caretRect(off)
	if !ok {
		t.Fatal("hello has no rect")
	}
	scale := func() float32 { return float32(tt.Image().Bounds().Dx()) / 600 }
	// under reports the bar, a run of the link color on its row.
	under := func() bool {
		img := tt.Image()
		s := scale()
		c := img.RGBAAt(int((ed.textX+cr.X+2)*s), int((cr.Y+cr.H-1)*s))
		return c.B > 200 && c.R < 60
	}
	// inked reports any pixel of the name drawn in the link color.
	inked := func() bool {
		img := tt.Image()
		s := scale()
		x0, x1 := int((ed.textX+u.X)*s)-1, int((ed.textX+u.X+u.W)*s)+1
		y0, y1 := int(cr.Y*s), int((cr.Y+cr.H)*s)
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				c := img.RGBAAt(x, y)
				if c.B > 150 && c.R < 100 {
					return true
				}
			}
		}
		return false
	}
	if inked() {
		t.Fatal("hello is already a link before Cmd")
	}
	tt.MoveWith(ui.Cmd, ed.textX+cr.X+1, cr.Y+cr.H/2)
	tt.Frame()
	if !under() {
		t.Fatal("Cmd over hello drew no underline")
	}
	if !inked() {
		t.Fatal("Cmd over hello did not color it as a link")
	}
	// Letting go of Cmd where the pointer rests takes both away, as the
	// modifier event alone redraws.
	tt.HoldModifiers(0)
	tt.Frame()
	if under() {
		t.Fatal("the underline stayed after Cmd went")
	}
	if inked() {
		t.Fatal("hello stayed a link after Cmd went")
	}
}