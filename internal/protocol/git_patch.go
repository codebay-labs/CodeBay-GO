package protocol

import (
	"strconv"
	"strings"
)

// GitDiffLineKind is a patch line's side.
type GitDiffLineKind int

const (
	// GitDiffContext is a line both sides share.
	GitDiffContext GitDiffLineKind = iota
	// GitDiffAdded is a "+" line.
	GitDiffAdded
	// GitDiffRemoved is a "-" line.
	GitDiffRemoved
	// GitDiffNoNewline is git's "\ No newline at end of file" marker.
	GitDiffNoNewline
)

// GitDiffLine is one line of a hunk, marker included, so a copy reads as a
// patch.
type GitDiffLine struct {
	Kind      GitDiffLineKind
	Text      string
	OldNumber *int
	NewNumber *int
}

// GitDiffHunk is one @@ block. OldStart and NewStart are nil when the header was
// not the plain two-range form a combined diff does not have.
type GitDiffHunk struct {
	Index    int
	Header   string
	OldStart *int
	NewStart *int
	// Section is whatever git printed after the closing @@.
	Section string
	Lines   []GitDiffLine
}

// GitDiffPatch is a parsed unified diff, attributed to the path it was asked
// about.
type GitDiffPatch struct {
	Path         string
	OriginalPath string
	Binary       bool
	// Truncated reports that the last hunk was cut off mid-print and dropped.
	Truncated bool
	Hunks     []GitDiffHunk
}

// AddedLines is every line the patch adds.
func (p GitDiffPatch) AddedLines() int { return p.count(GitDiffAdded) }

// RemovedLines is every line the patch removes.
func (p GitDiffPatch) RemovedLines() int { return p.count(GitDiffRemoved) }

// HasNoTextualChanges is true for a mode-only change or a pure rename: a file
// git reports without a patch has nothing to draw.
func (p GitDiffPatch) HasNoTextualChanges() bool { return !p.Binary && len(p.Hunks) == 0 }

func (p GitDiffPatch) count(kind GitDiffLineKind) int {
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

// ParseGitUnified parses a unified patch for path.
//
// Header lines it does not model are skipped rather than treated as an error,
// and an unfinished last hunk is dropped: every hunk declares how many lines it
// covers, so half a hunk is detectable and its gutter numbers would lie about a
// file nobody finished reading.
func ParseGitUnified(path, text string) GitDiffPatch {
	patch := GitDiffPatch{Path: path}
	var (
		lines    []GitDiffLine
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
		patch.Hunks = append(patch.Hunks, GitDiffHunk{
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
			parsed := ParseGitHunkHeader(line)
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
			lines = append(lines, GitDiffLine{
				Kind: GitDiffContext, Text: line,
				OldNumber: number(oldNum, oldStart), NewNumber: number(newNum, newStart),
			})
			oldNum++
			newNum++
			oldSeen++
			newSeen++
		case '+':
			lines = append(lines, GitDiffLine{
				Kind: GitDiffAdded, Text: line, NewNumber: number(newNum, newStart),
			})
			newNum++
			newSeen++
		case '-':
			lines = append(lines, GitDiffLine{
				Kind: GitDiffRemoved, Text: line, OldNumber: number(oldNum, oldStart),
			})
			oldNum++
			oldSeen++
		case '\\':
			// The marker belongs to the line above it and describes its ending.
			var old, new *int
			if len(lines) > 0 {
				old, new = lines[len(lines)-1].OldNumber, lines[len(lines)-1].NewNumber
			}
			lines = append(lines, GitDiffLine{Kind: GitDiffNoNewline, Text: line, OldNumber: old, NewNumber: new})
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

// GitHunkHeader is the parsed ranges and section of one "@@" header line.
type GitHunkHeader struct {
	OldStart *int
	OldCount *int
	NewStart *int
	NewCount *int
	Section  string
}

// ParseGitHunkHeader reads "@@ -1,6 +1,8 @@ section". A combined diff prints
// one range per parent, so those hunks keep their header and lose their numbers.
func ParseGitHunkHeader(line string) GitHunkHeader {
	section := sectionAfter(line)
	closing := closingMarker(line)
	if !strings.HasPrefix(line, "@@ ") || closing < 0 {
		return GitHunkHeader{Section: section}
	}
	ranges := strings.Split(line[3:closing], " ")
	if len(ranges) != 2 {
		return GitHunkHeader{Section: section}
	}
	old, added := parseRange(ranges[0], '-'), parseRange(ranges[1], '+')
	if old.start == nil || added.start == nil {
		return GitHunkHeader{Section: section}
	}
	return GitHunkHeader{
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

// GitIntralineSpans are the character offsets of a paired removal and addition
// that differ. Character offsets rather than byte offsets: the surface counts
// characters in the string it holds.
type GitIntralineSpans struct {
	Removed []GitSpan
	Added   []GitSpan
}

// GitSpan is a half-open run of character offsets.
type GitSpan struct {
	Start int
	End   int
}

// IsEmpty reports that nothing is marked on either side.
func (s GitIntralineSpans) IsEmpty() bool { return len(s.Removed) == 0 && len(s.Added) == 0 }

// GitNoSpans marks nothing: identical lines, or a pair with nothing to compare.
var GitNoSpans = GitIntralineSpans{}

const (
	// intralineLookahead bounds how far the token walk looks for a
	// resynchronising token, about two lines of code. This cap is the cost
	// ceiling: one token per step and only this many neighbours ahead, so a long
	// pair costs a bounded number of comparisons.
	intralineLookahead = 24
	// intralineMaxWalkedCharacters bounds the pair of middles the walk takes on;
	// past it the middle is banded whole. A minified line wants all of it marked
	// anyway.
	intralineMaxWalkedCharacters = 20000
)

// GitIntraline returns the changed runs of a removal and the addition that
// replaced it, as offsets into the two strings as handed over. A leading "-",
// "+" or space — git's marker — is skipped rather than compared: it differs on
// every pair by construction, and banding it would mark the character that
// already says which side the line is on.
func GitIntraline(removed, added string) GitIntralineSpans {
	oldText, oldShift := intralineBody(removed)
	newText, newShift := intralineBody(added)

	prefix := commonPrefix(oldText, newText)
	suffix := commonSuffix(oldText, newText, prefix)

	oldMiddle := oldText[prefix : len(oldText)-suffix]
	newMiddle := newText[prefix : len(newText)-suffix]

	if len(oldMiddle) == 0 && len(newMiddle) == 0 {
		return GitNoSpans
	}
	// One side empty is a pure insertion or deletion; a middle past the ceiling
	// is not walked. Both are "the whole middle changed".
	if len(oldMiddle) == 0 || len(newMiddle) == 0 ||
		len(oldMiddle)+len(newMiddle) > intralineMaxWalkedCharacters {
		return GitIntralineSpans{
			Removed: spanOf(oldMiddle, prefix+oldShift),
			Added:   spanOf(newMiddle, prefix+newShift),
		}
	}

	runs := changedRuns(oldMiddle, newMiddle)
	return GitIntralineSpans{
		Removed: shiftAll(runs.old, prefix+oldShift),
		Added:   shiftAll(runs.added, prefix+newShift),
	}
}

// intralineBody is the line without git's marker, with the shift the marker
// cost. Runes rather than bytes: a span is a character offset, and one accented
// letter is two bytes, which would put every span after it in the wrong place.
func intralineBody(text string) ([]rune, int) {
	runes := []rune(text)
	if len(runes) > 0 && (runes[0] == '-' || runes[0] == '+' || runes[0] == ' ') {
		return runes[1:], 1
	}
	return runes, 0
}

func commonPrefix(old, new []rune) int {
	limit := min(len(old), len(new))
	count := 0
	for count < limit && old[count] == new[count] {
		count++
	}
	return count
}

// commonSuffix counts from the back but never reaches into the prefix: "aaaa"
// against "aaa" would otherwise overlap and eat a character that is not there
// twice.
func commonSuffix(old, new []rune, prefix int) int {
	limit := min(len(old), len(new)) - prefix
	count := 0
	for count < limit && old[len(old)-count-1] == new[len(new)-count-1] {
		count++
	}
	return count
}

// spanOf is a middle as the one run it is, or nothing when empty.
func spanOf(middle []rune, shift int) []GitSpan {
	if len(middle) == 0 {
		return nil
	}
	return []GitSpan{{Start: shift, End: shift + len(middle)}}
}

func shiftAll(spans []GitSpan, shift int) []GitSpan {
	if len(spans) == 0 {
		return nil
	}
	out := make([]GitSpan, len(spans))
	for index, span := range spans {
		out[index] = GitSpan{Start: span.Start + shift, End: span.End + shift}
	}
	return out
}

// intralineToken is one run of a middle: a word, or the separators between
// words.
type intralineToken struct {
	start int
	end   int
	text  []rune
}

type spanPair struct {
	old   []GitSpan
	added []GitSpan
}

// changedRuns is the changed runs of the two middles, in offsets within each.
func changedRuns(old, new []rune) spanPair {
	oldTokens := tokens(old)
	newTokens := tokens(new)
	oldMatched := make([]bool, len(oldTokens))
	newMatched := make([]bool, len(newTokens))

	index, other := 0, 0
	for index < len(oldTokens) && other < len(newTokens) {
		if runesEqual(oldTokens[index].text, newTokens[other].text) {
			oldMatched[index] = true
			newMatched[other] = true
			index++
			other++
			continue
		}
		aheadInNew := matchIn(newTokens, oldTokens[index].text, other+1)
		aheadInOld := matchIn(oldTokens, newTokens[other].text, index+1)
		switch {
		case aheadInNew < 0 && aheadInOld < 0:
			// Neither token turns up nearby, so this is a replacement rather than an
			// insertion.
			index++
			other++
		case aheadInNew >= 0 && aheadInOld >= 0:
			// Take the nearer: the farther would band text between them that did not
			// change.
			if aheadInNew-other <= aheadInOld-index {
				other = aheadInNew
			} else {
				index = aheadInOld
			}
		case aheadInNew >= 0:
			other = aheadInNew
		default:
			index = aheadInOld
		}
	}

	return spanPair{old: runsOf(oldTokens, oldMatched), added: runsOf(newTokens, newMatched)}
}

// matchIn is the index of the next token equal to text within the lookahead, or
// -1.
func matchIn(tokens []intralineToken, text []rune, start int) int {
	limit := min(len(tokens), start+intralineLookahead)
	for index := start; index < limit; index++ {
		if runesEqual(tokens[index].text, text) {
			return index
		}
	}
	return -1
}

// tokens cuts a middle into alternating runs of word characters and everything
// else. Two classes rather than three: a change to a space and a change to a
// bracket are both a change to the separators, and neither reads as a word.
func tokens(middle []rune) []intralineToken {
	out := make([]intralineToken, 0, len(middle)/3+1)
	start := 0
	for index := 0; index < len(middle); {
		isWord := isWordRune(middle[index])
		end := index + 1
		for end < len(middle) && isWordRune(middle[end]) == isWord {
			end++
		}
		out = append(out, intralineToken{start: start, end: end, text: middle[start:end]})
		start = end
		index = end
	}
	return out
}

// isWordRune is a letter, a digit or the underscore: the unit a reader of code
// sees a change in. Non-ASCII counts as a letter, so a CJK run stays one token.
func isWordRune(r rune) bool {
	if r > 0x7f {
		return true
	}
	return r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// runsOf is the character runs of the tokens that were not matched. Consecutive
// changed tokens become one run, so a word and the separator after it band as
// one rather than two with a gap between them.
func runsOf(tokens []intralineToken, matched []bool) []GitSpan {
	var runs []GitSpan
	start := -1
	for index := range tokens {
		if matched[index] {
			if start >= 0 && index > 0 {
				runs = append(runs, GitSpan{Start: start, End: tokens[index-1].end})
			}
			start = -1
			continue
		}
		if start < 0 {
			start = tokens[index].start
		}
	}
	if start >= 0 && len(tokens) > 0 {
		runs = append(runs, GitSpan{Start: start, End: tokens[len(tokens)-1].end})
	}
	return runs
}

func runesEqual(left, right []rune) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
