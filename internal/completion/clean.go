package completion

import (
	"strings"
)

// CleanFIM turns a continuation reply into the text to show, or "" to show
// nothing: fences and an echoed marker go, a one-line answer loses its newline,
// a repeated prefix or suffix is dropped, and whitespace alone is no answer.
func CleanFIM(out, prefix, suffix string, single bool) string {
	out = stripFenceLines(out)
	out = strings.ReplaceAll(out, CursorMarker, "")
	if single {
		if newline := strings.IndexByte(out, '\n'); newline >= 0 {
			out = out[:newline]
		}
	}
	// A chat model continuing a file often starts by writing the beginning of
	// the line it is on again ("func " after a "func " already typed); the
	// caret already has that text, so keeping it would double it.
	if prefix != "" {
		line := prefix
		if at := strings.LastIndexByte(prefix, '\n'); at >= 0 {
			line = prefix[at+1:]
		}
		out = trimLineEcho(out, line)
	}
	// The model sometimes repeats what already follows the caret, e.g. a ")"
	// that is right there; keeping it would duplicate the character.
	for n := min(len(out), len(suffix)); n > 0; n-- {
		if strings.HasSuffix(out, suffix[:n]) {
			out = out[:len(out)-n]
			break
		}
	}
	// An answer that only repeats what is already typed is no answer either.
	if prefix != "" && out != "" && strings.HasSuffix(prefix, out) {
		return ""
	}
	if strings.TrimSpace(out) == "" {
		return ""
	}
	return out
}

// CleanNES turns a next-edit reply into the region it rewrote. With stop set on
// the closing tag, only the opening tag and the newline after it have to go; the
// rest is kept byte for byte, because it is compared against the region.
func CleanNES(out string) string {
	out = stripFenceLines(out)
	if at := strings.Index(out, "<edit>"); at >= 0 && strings.TrimSpace(out[:at]) == "" {
		out = out[at+len("<edit>"):]
		out = strings.TrimPrefix(out, "\r\n")
		out = strings.TrimPrefix(out, "\n")
	}
	if at := strings.LastIndex(out, "</edit>"); at >= 0 {
		out = out[:at]
	}
	return strings.ReplaceAll(out, CursorMarker, "")
}

// trimLineEcho drops from an insertion a leading repeat of the text the caret
// already has on its line. Short and mid-word matches are left alone: an answer
// of "n" after a "return n" is a coincidence, not an echo.
func trimLineEcho(insertion, before string) string {
	for n := min(len(insertion), len(before)); n > 0; n-- {
		echo := before[len(before)-n:]
		if !strings.HasPrefix(insertion, echo) {
			continue
		}
		// One letter alone proves nothing; a separator (".", ")") does.
		if n == 1 && !strings.ContainsRune(".)]}:;,", rune(echo[0])) {
			continue
		}
		// Repeating the tail of a word is a coincidence, not an echo.
		if n < len(before) && isWordByte(before[len(before)-n-1]) && isWordByte(echo[0]) {
			continue
		}
		return insertion[n:]
	}
	return insertion
}

// isWordByte reports whether b can be part of an identifier.
func isWordByte(b byte) bool {
	return b == '_' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

// stripFenceLines removes markdown fences a chat model wraps code in, language
// tag and all, without touching code that merely contains backticks.
func stripFenceLines(out string) string {
	if !strings.Contains(out, "```") {
		return out
	}
	lines := Lines(out)
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}
