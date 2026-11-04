// Package gitdiff parses unified patches. It never runs git and never flattens a
// patch into view rows.
package gitdiff

import (
	"strconv"
	"strings"
)

// LineKind is a patch line's side.
type LineKind int

const (
	// Context is a line both sides share.
	Context LineKind = iota
	// Added is a "+" line.
	Added
	// Removed is a "-" line.
	Removed
	// NoNewline is git's "\ No newline at end of file" marker.
	NoNewline
)

// Line is one line of a hunk, marker included, so a copy reads as a patch.
type Line struct {
	Kind      LineKind
	Text      string
	OldNumber *int
	NewNumber *int
}

// Hunk is one @@ block. OldStart and NewStart are nil when the header was not the
// plain two-range form a combined diff does not have.
type Hunk struct {
	Index    int
	Header   string
	OldStart *int
	NewStart *int
	// Section is whatever git printed after the closing @@.
	Section string
	Lines   []Line
}

// Patch is a parsed unified diff, attributed to the path it was asked about.
type Patch struct {
	Path         string
	OriginalPath string
	Binary       bool
	// Truncated reports that the last hunk was cut off mid-print and dropped.
	Truncated bool
	Hunks     []Hunk
}

// AddedLines is every line the patch adds.
func (p Patch) AddedLines() int { return p.count(Added) }

// RemovedLines is every line the patch removes.
func (p Patch) RemovedLines() int { return p.count(Removed) }

// HasNoTextualChanges is true for a mode-only change or a pure rename: a file git
// reports without a patch has nothing to draw.
func (p Patch) HasNoTextualChanges() bool { return !p.Binary && len(p.Hunks) == 0 }

func (p Patch) count(kind LineKind) int {
	total := 0
	for _, hunk := range p.Hunks {
		for _, line := range hunk.Lines {
			if line.Kind == kind {
				total++
			}
		}
	}
	return total
}

// ParseUnified parses a unified patch for path.
//
// Header lines it does not model are skipped rather than treated as an error, and
// an unfinished last hunk is dropped: every hunk declares how many lines it
// covers, so half a hunk is detectable and its gutter numbers would lie about a
// file nobody finished reading.
func ParseUnified(path, text string) Patch {
	patch := Patch{Path: path}
	var (
		lines    []Line
		header   string
		section  string
		oldStart *int
		newStart *int
		oldCount *int
		newCount *int
		open     bool
		complete = true
		oldNum   int
		newNum   int
		oldSeen  int
		newSeen  int
	)

	flush := func() {
		if !open {
			return
		}
		patch.Hunks = append(patch.Hunks, Hunk{
			Index: len(patch.Hunks), Header: header,
			OldStart: oldStart, NewStart: newStart, Section: section, Lines: lines,
		})
		// A header with no counts to check against — a combined diff — is taken as
		// it comes.
		complete = oldCount == nil || newCount == nil ||
			(oldSeen >= *oldCount && newSeen >= *newCount)
		lines, header, section = nil, "", ""
		oldStart, newStart, oldCount, newCount = nil, nil, nil, nil
		open = false
	}

	rows := strings.Split(text, "\n")
	// A trailing newline is the file's, not a line's.
	if len(rows) > 0 && rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}

	for _, line := range rows {
		switch {
		case strings.HasPrefix(line, "diff --git "), strings.HasPrefix(line, "diff --cc "):
			flush()
			continue
		case strings.HasPrefix(line, "Binary files "), strings.HasPrefix(line, "GIT binary patch"):
			patch.Binary = true
			continue
		case strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "copy from "):
			_, patch.OriginalPath, _ = strings.Cut(line, " ")
			patch.OriginalPath = strings.TrimPrefix(patch.OriginalPath, "from ")
			continue
		case strings.HasPrefix(line, "rename to "), strings.HasPrefix(line, "copy to "):
			continue
		case strings.HasPrefix(line, "@@"):
			flush()
			parsed := parseHunkHeader(line)
			header, section = line, parsed.Section
			oldStart, newStart = parsed.OldStart, parsed.NewStart
			oldCount, newCount = parsed.OldCount, parsed.NewCount
			oldNum, newNum = valueOr(oldStart), valueOr(newStart)
			oldSeen, newSeen = 0, 0
			open = true
			continue
		}
		if !open || line == "" {
			continue
		}

		switch line[0] {
		case ' ':
			lines = append(lines, Line{
				Kind: Context, Text: line,
				OldNumber: number(oldNum, oldStart), NewNumber: number(newNum, newStart),
			})
			oldNum++
			newNum++
			oldSeen++
			newSeen++
		case '+':
			lines = append(lines, Line{
				Kind: Added, Text: line, NewNumber: number(newNum, newStart),
			})
			newNum++
			newSeen++
		case '-':
			lines = append(lines, Line{
				Kind: Removed, Text: line, OldNumber: number(oldNum, oldStart),
			})
			oldNum++
			oldSeen++
		case '\\':
			// The marker belongs to the line above it and describes its ending.
			var old, new *int
			if len(lines) > 0 {
				old, new = lines[len(lines)-1].OldNumber, lines[len(lines)-1].NewNumber
			}
			lines = append(lines, Line{Kind: NoNewline, Text: line, OldNumber: old, NewNumber: new})
		}
	}
	flush()

	// The last hunk of a cut-off patch is the only one that can be short, and the
	// only one droppable.
	if !complete && len(patch.Hunks) > 0 {
		patch.Hunks = patch.Hunks[:len(patch.Hunks)-1]
		patch.Truncated = true
	}
	return patch
}

type hunkHeader struct {
	OldStart *int
	OldCount *int
	NewStart *int
	NewCount *int
	Section  string
}

// parseHeader reads "@@ -1,6 +1,8 @@ section". A combined diff prints one range
// per parent, so those hunks keep their header and lose their numbers.
func parseHunkHeader(line string) hunkHeader {
	section := sectionAfter(line)
	closing := closingMarker(line)
	if !strings.HasPrefix(line, "@@ ") || closing < 0 {
		return hunkHeader{Section: section}
	}
	ranges := strings.Split(line[3:closing], " ")
	if len(ranges) != 2 {
		return hunkHeader{Section: section}
	}
	old, added := parseRange(ranges[0], '-'), parseRange(ranges[1], '+')
	if old.start == nil || added.start == nil {
		return hunkHeader{Section: section}
	}
	return hunkHeader{
		OldStart: old.start, OldCount: old.count,
		NewStart: added.start, NewCount: added.count, Section: section,
	}
}

type rangeBounds struct {
	start *int
	count *int
}

// parseRange reads one "-1,6" half of a hunk header. A missing count means one
// line.
func parseRange(text string, sign byte) rangeBounds {
	if len(text) == 0 || text[0] != sign {
		return rangeBounds{}
	}
	parts := strings.Split(text[1:], ",")
	start, err := strconv.Atoi(parts[0])
	if err != nil {
		return rangeBounds{}
	}
	count := 1
	if len(parts) > 1 {
		if count, err = strconv.Atoi(parts[1]); err != nil {
			return rangeBounds{}
		}
	}
	return rangeBounds{start: &start, count: &count}
}

// closingMarker is where the run of @ that ends the ranges begins. The run is as
// wide as the opening one, so a combined diff's "@@@" is not read as a "@@"
// followed by a section starting with "@".
func closingMarker(line string) int {
	width := 0
	for width < len(line) && line[width] == '@' {
		width++
	}
	if width < 2 {
		return -1
	}
	return strings.LastIndex(line, " "+strings.Repeat("@", width))
}

func sectionAfter(line string) string {
	closing := closingMarker(line)
	if closing < 0 {
		return ""
	}
	end := closing + 1
	for end < len(line) && line[end] == '@' {
		end++
	}
	return strings.TrimSpace(line[end:])
}

// number is nil when the hunk has no plain pair of line numbers to count from.
func number(value int, start *int) *int {
	if start == nil {
		return nil
	}
	numbered := value
	return &numbered
}

func valueOr(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}
