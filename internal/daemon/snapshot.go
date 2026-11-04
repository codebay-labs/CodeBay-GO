package daemon

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/vt"
)

// Serialize renders the visible screen as bytes a client's own emulator can
// replay to reach the same state.
//
// Render() alone is not enough: it separates lines with a bare LF, carries no
// cursor position, and says nothing about the alternate screen.
func Serialize(e *vt.SafeEmulator) string {
	var b strings.Builder
	if e.IsAltScreen() {
		b.WriteString("\x1b[?1049h")
	}
	b.WriteString("\x1b[H\x1b[2J")
	b.WriteString(strings.ReplaceAll(e.Render(), "\n", "\r\n"))
	p := e.CursorPosition()
	fmt.Fprintf(&b, "\x1b[%d;%dH", p.Y+1, p.X+1)
	return b.String()
}
