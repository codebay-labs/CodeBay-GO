package completion

import "strings"

// Lines splits text into lines. A CRLF's carriage return stays on its line, so
// offsets and bytes remain exact.
func Lines(text string) []string { return strings.Split(text, "\n") }

// LineStart is the offset of a line's first byte, len(text) past the last line.
func LineStart(text string, line int) int {
	if line <= 0 {
		return 0
	}
	offset := 0
	for i := 0; i < line; i++ {
		next := strings.IndexByte(text[offset:], '\n')
		if next < 0 {
			return len(text)
		}
		offset += next + 1
	}
	return offset
}

// LineOf is the line a byte offset falls on.
func LineOf(text string, offset int) int {
	offset = min(max(offset, 0), len(text))
	line := 0
	for i := 0; i < offset; i++ {
		if text[i] == '\n' {
			line++
		}
	}
	return line
}

// Around is the text a continuation request carries: whole lines before the
// caret and whole lines after it, each cut to its configured budget.
func Around(text string, cursor int, cfg FIMConfig) (prefix, suffix string) {
	cursor = min(max(cursor, 0), len(text))
	line := LineOf(text, cursor)
	lines := Lines(text)

	prefixLines := max(cfg.PrefixLines, 1)
	first := max(line-prefixLines+1, 0)
	start := LineStart(text, first)
	if cfg.PrefixChars > 0 && cursor-start > cfg.PrefixChars {
		start = LineStart(text, LineOf(text, cursor-cfg.PrefixChars))
	}
	prefix = text[start:cursor]

	suffixLines := max(cfg.SuffixLines, 1)
	last := min(line+suffixLines-1, len(lines)-1)
	end := LineStart(text, last+1)
	if cfg.SuffixChars > 0 && end-cursor > cfg.SuffixChars {
		end = LineStart(text, LineOf(text, min(cursor+cfg.SuffixChars, len(text))))
		if end <= cursor {
			end = min(cursor+cfg.SuffixChars, len(text))
		}
	}
	suffix = text[cursor:end]
	return prefix, suffix
}

// SingleLine reports whether the caret's line asks for a one-line continuation:
// it has text after the caret, or its line does not open a block.
func SingleLine(text string, cursor int) bool {
	cursor = min(max(cursor, 0), len(text))
	start := LineStart(text, LineOf(text, cursor))
	end := len(text)
	if next := strings.IndexByte(text[cursor:], '\n'); next >= 0 {
		end = cursor + next
	}
	if strings.TrimRight(text[cursor:end], " \t\r") != "" {
		return true
	}
	before := strings.TrimRight(text[start:cursor], " \t")
	if before == "" {
		// A blank line inside a block continues it; one outside starts at the top.
		if start == 0 {
			return true
		}
		previous := strings.TrimSpace(text[LineStart(text, LineOf(text, start-1)):start])
		return !opensBlock(previous)
	}
	return !opensBlock(before)
}

// opensBlock reports whether a line's last character invites the code that
// follows to be more than one line.
func opensBlock(line string) bool {
	if line == "" {
		return false
	}
	last := line[len(line)-1]
	return strings.ContainsRune("{(:=", rune(last))
}

// Region is the text a next-edit prediction may rewrite, the read-only context
// around it, and where the caret sits inside it.
type Region struct {
	StartLine int
	EndLine   int
	Text      string
	Cursor    int
	Before    string
	After     string
}

// NextEditRegion takes the whole lines around the caret that a prediction may
// rewrite, and the context lines before and after them.
func NextEditRegion(text string, cursor int, cfg NESConfig) Region {
	cursor = min(max(cursor, 0), len(text))
	line := LineOf(text, cursor)
	lines := Lines(text)

	startLine := max(line-max(cfg.RegionUp, 0), 0)
	endLine := min(line+max(cfg.RegionDown, 0), len(lines)-1)
	if endLine < startLine {
		endLine = startLine
	}
	// A region ending at a final newline has no last line of its own: the
	// newline belongs to the file, not to the region the model rewrites.
	if endLine > startLine && lines[endLine] == "" {
		endLine--
	}
	region := Region{
		StartLine: startLine,
		EndLine:   endLine,
		Text:      strings.Join(lines[startLine:endLine+1], "\n"),
		Cursor:    cursor - LineStart(text, startLine),
	}
	if above := max(cfg.ContextBefore, 0); above > 0 {
		region.Before = strings.Join(lines[max(startLine-above, 0):startLine], "\n")
	}
	if below := max(cfg.ContextAfter, 0); below > 0 {
		region.After = strings.Join(lines[endLine+1:min(endLine+1+below, len(lines))], "\n")
	}
	return region
}
