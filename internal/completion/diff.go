package completion

import "strings"

// Middle is the part two line lists differ in: the common lines at the top and
// the bottom are dropped, the rest is the block that changed.
type Middle struct {
	OldStart, OldEnd int
	NewStart, NewEnd int
}

// MiddleDiff finds the block two line lists differ in.
func MiddleDiff(oldLines, newLines []string) Middle {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	return Middle{
		OldStart: prefix,
		OldEnd:   len(oldLines) - suffix,
		NewStart: prefix,
		NewEnd:   len(newLines) - suffix,
	}
}

// Changed is how many lines the block spans, as the rewrite guard counts them.
func (m Middle) Changed() int {
	return max(m.OldEnd-m.OldStart, m.NewEnd-m.NewStart)
}

// Unchanged reports a prediction that changes nothing.
func (m Middle) Unchanged() bool {
	return m.OldStart == m.OldEnd && m.NewStart == m.NewEnd
}

// Rewrite reports whether a prediction changes too much of its region to be the
// small, high-confidence edit a next-edit prediction may make.
func (m Middle) Rewrite(maxChangedLines, regionLines int) bool {
	changed := m.Changed()
	if maxChangedLines > 0 && changed > maxChangedLines {
		return true
	}
	return regionLines > 0 && changed*100 > regionLines*60
}

// Apply turns the block into one byte edit of text. regionStartLine is the line
// the region began at; the lines the block spans are replaced as whole lines, so
// indentation and line endings outside them stay untouched.
func Apply(text string, regionStartLine int, oldLines, newLines []string) (start, end int, replacement string, ok bool) {
	middle := MiddleDiff(oldLines, newLines)
	if middle.Unchanged() || len(oldLines) == 0 {
		return 0, 0, "", false
	}
	lines := Lines(text)
	from := regionStartLine + middle.OldStart
	to := regionStartLine + middle.OldEnd
	if from < 0 || from > len(lines)-1 || to > len(lines) {
		return 0, 0, "", false
	}
	start = LineStart(text, from)
	if to < len(lines) {
		end = LineStart(text, to)
	} else {
		end = len(text)
	}
	inserted := newLines[middle.NewStart:min(middle.NewEnd, len(newLines))]
	replacement = strings.Join(inserted, "\n")
	if to < len(lines) && len(inserted) > 0 {
		replacement += "\n"
	}
	return start, end, replacement, true
}

// Change is the edit between two versions of a text, as whole lines: it is what
// the edit history keeps after a burst of typing.
func Change(before, after string) (Edit, bool) {
	if before == after {
		return Edit{}, false
	}
	prefix := 0
	for prefix < len(before) && prefix < len(after) && before[prefix] == after[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(before)-prefix && suffix < len(after)-prefix &&
		before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	oldText := before[prefix : len(before)-suffix]
	newText := after[prefix : len(after)-suffix]
	if strings.TrimSpace(oldText) == "" && strings.TrimSpace(newText) == "" {
		return Edit{}, false // indentation alone says nothing about intent
	}
	beforeLines := Lines(before)
	afterLines := Lines(after)
	startLine := LineOf(before, prefix)
	endLine := startLine + strings.Count(oldText, "\n")
	if oldText != "" && strings.HasSuffix(oldText, "\n") {
		endLine--
	}
	newStart := LineOf(after, prefix)
	newEnd := newStart + strings.Count(newText, "\n")
	if newText != "" && strings.HasSuffix(newText, "\n") {
		newEnd--
	}
	var old, added []string
	if oldText != "" {
		old = beforeLines[min(startLine, len(beforeLines)-1):min(endLine+1, len(beforeLines))]
	}
	if newText != "" {
		added = afterLines[min(newStart, len(afterLines)-1):min(newEnd+1, len(afterLines))]
	}
	if len(old) > maxHistoryLines || len(added) > maxHistoryLines {
		return Edit{}, false // a mass change is not an edit the history can describe
	}
	return Edit{StartLine: startLine, Old: old, New: added}, true
}

const maxHistoryLines = 200
