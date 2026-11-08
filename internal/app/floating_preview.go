package app

import (
	"strings"
)

// previewLine is the last line of output a session printed, which the capsule
// shows under the pointer. The terminal keeps the whole screen and scrollback,
// so the last non-blank line is taken from its end.
func previewLine(tab *Tab, limit int) string {
	if tab == nil || tab.Term() == nil {
		return ""
	}
	text := tab.Term().Text()
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(stripANSI(lines[i]))
		if line == "" {
			continue
		}
		runes := []rune(line)
		if limit > 0 && len(runes) > limit {
			return string(runes[len(runes)-limit:])
		}
		return line
	}
	return ""
}

// stripANSI drops escape sequences a program may leave in the text: the
// terminal lays them out, but the preview is plain text.
func stripANSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	// inCSI marks a sequence between ESC [ and its final byte, which is the
	// letter at 0x40..0x7e that ends it: the parameter bytes before that are
	// digits and ';' and must go too, or a preview would read "32mgreen".
	inCSI := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inCSI:
			if c >= 0x40 && c <= 0x7e {
				inCSI = false
			}
		case c == 0x1b:
			// ESC [ starts a CSI; any other escape drops its next byte alone.
			if i+1 < len(s) && s[i+1] == '[' {
				inCSI = true
				i++
			} else if i+1 < len(s) {
				i++
			}
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}
