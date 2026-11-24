package completion

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// recentEditWindow is how long after an edit the developer still counts as
// editing that spot, and so as wanting the next edit rather than a continuation.
const recentEditWindow = 8 * time.Second

// Signal is what a trigger shows the router: what was edited, where the caret
// is, and why the prediction is being asked for.
type Signal struct {
	Now              time.Time
	LastEdit         Edit
	HasEdit          bool
	CursorLine       int
	CursorText       string
	JustAccepted     bool
	Invoked          bool
	PreferNESInvoked bool
}

// Decide picks the prediction that runs: the next edit when the developer is in
// the middle of changing something, a continuation when they are writing on.
func Decide(mode Mode, signal Signal) Mode {
	switch mode {
	case ModeFIM:
		return ModeFIM
	case ModeNES:
		return ModeNES
	}
	if signal.JustAccepted {
		return ModeNES
	}
	if signal.Invoked && signal.PreferNESInvoked {
		return ModeNES
	}
	if signal.HasEdit && signal.Now.Sub(signal.LastEdit.At) < recentEditWindow {
		// A replacement, or an edit on another line, is the middle of a change.
		if len(signal.LastEdit.Old) > 0 || signal.LastEdit.StartLine != signal.CursorLine {
			return ModeNES
		}
		// An empty line under a line just edited usually wants its content.
		if strings.TrimSpace(signal.CursorText) == "" && signal.LastEdit.StartLine == signal.CursorLine-1 {
			return ModeNES
		}
	}
	return ModeFIM
}

// AtLineEnd reports whether the caret ends its line, where a continuation is
// exactly what the line has next.
func AtLineEnd(text string, cursor int) bool {
	cursor = min(max(cursor, 0), len(text))
	after := text[cursor:]
	if next := strings.IndexByte(after, '\n'); next >= 0 {
		after = after[:next]
	}
	return strings.TrimSpace(after) == ""
}

// FIMAllowed reports whether a continuation makes sense at the caret: at the end
// of a line, or inside an identifier. Elsewhere a suggestion would be noise.
func FIMAllowed(text string, cursor int) bool {
	return AtLineEnd(text, cursor) || identifierAt(text, cursor) || identifierAt(text, cursor-1)
}

func identifierAt(text string, offset int) bool {
	if offset < 0 || offset >= len(text) {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(text[:offset+1])
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
