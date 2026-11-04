package gitdiff

// IntralineSpans are the character offsets of a paired removal and addition that
// differ. Character offsets rather than byte offsets: the surface counts
// characters in the string it holds.
type IntralineSpans struct {
	Removed []Span
	Added   []Span
}

// Span is a half-open run of character offsets.
type Span struct {
	Start int
	End   int
}

// IsEmpty reports that nothing is marked on either side.
func (s IntralineSpans) IsEmpty() bool { return len(s.Removed) == 0 && len(s.Added) == 0 }

// NoSpans marks nothing: identical lines, or a pair with nothing to compare.
var NoSpans = IntralineSpans{}

const (
	// lookahead bounds how far the token walk looks for a resynchronising token,
	// about two lines of code. This cap is the cost ceiling: one token per step and
	// only this many neighbours ahead, so a long pair costs a bounded number of
	// comparisons.
	lookahead = 24
	// maxWalkedCharacters bounds the pair of middles the walk takes on; past it the
	// middle is banded whole. A minified line wants all of it marked anyway.
	maxWalkedCharacters = 20000
)

// Intraline returns the changed runs of a removal and the addition that replaced
// it, as offsets into the two strings as handed over. A leading "-", "+" or
// space — git's marker — is skipped rather than compared: it differs on every
// pair by construction, and banding it would mark the character that already
// says which side the line is on.
func Intraline(removed, added string) IntralineSpans {
	oldText, oldShift := body(removed)
	newText, newShift := body(added)

	prefix := commonPrefix(oldText, newText)
	suffix := commonSuffix(oldText, newText, prefix)

	oldMiddle := oldText[prefix : len(oldText)-suffix]
	newMiddle := newText[prefix : len(newText)-suffix]

	if len(oldMiddle) == 0 && len(newMiddle) == 0 {
		return NoSpans
	}
	// One side empty is a pure insertion or deletion; a middle past the ceiling is
	// not walked. Both are "the whole middle changed".
	if len(oldMiddle) == 0 || len(newMiddle) == 0 ||
		len(oldMiddle)+len(newMiddle) > maxWalkedCharacters {
		return IntralineSpans{
			Removed: spanOf(oldMiddle, prefix+oldShift),
			Added:   spanOf(newMiddle, prefix+newShift),
		}
	}

	runs := changedRuns(oldMiddle, newMiddle)
	return IntralineSpans{
		Removed: shiftAll(runs.old, prefix+oldShift),
		Added:   shiftAll(runs.added, prefix+newShift),
	}
}

// body is the line without git's marker, with the shift the marker cost. Runes
// rather than bytes: a span is a character offset, and one accented letter is two
// bytes, which would put every span after it in the wrong place.
func body(text string) ([]rune, int) {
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
func spanOf(middle []rune, shift int) []Span {
	if len(middle) == 0 {
		return nil
	}
	return []Span{{Start: shift, End: shift + len(middle)}}
}

func shiftAll(spans []Span, shift int) []Span {
	if len(spans) == 0 {
		return nil
	}
	out := make([]Span, len(spans))
	for index, span := range spans {
		out[index] = Span{Start: span.Start + shift, End: span.End + shift}
	}
	return out
}

// token is one run of a middle: a word, or the separators between words.
type token struct {
	start int
	end   int
	text  []rune
}

type spanPair struct {
	old   []Span
	added []Span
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
func matchIn(tokens []token, text []rune, start int) int {
	limit := min(len(tokens), start+lookahead)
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
func tokens(middle []rune) []token {
	out := make([]token, 0, len(middle)/3+1)
	start := 0
	for index := 0; index < len(middle); {
		isWord := isWordRune(middle[index])
		end := index + 1
		for end < len(middle) && isWordRune(middle[end]) == isWord {
			end++
		}
		out = append(out, token{start: start, end: end, text: middle[start:end]})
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
// changed tokens become one run, so a word and the separator after it band as one
// rather than two with a gap between them.
func runsOf(tokens []token, matched []bool) []Span {
	var runs []Span
	start := -1
	for index := range tokens {
		if matched[index] {
			if start >= 0 && index > 0 {
				runs = append(runs, Span{Start: start, End: tokens[index-1].end})
			}
			start = -1
			continue
		}
		if start < 0 {
			start = tokens[index].start
		}
	}
	if start >= 0 && len(tokens) > 0 {
		runs = append(runs, Span{Start: start, End: tokens[len(tokens)-1].end})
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
