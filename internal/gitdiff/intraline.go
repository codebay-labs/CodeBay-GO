package gitdiff

import "github.com/codebay-labs/codebay-go/internal/protocol"

// maxWalkedCharacters matches the protocol intraline budget so tests can pin
// the boundary without reaching into the protocol package.
const maxWalkedCharacters = 20000

// IntralineSpans marks the changed spans of one removed/added line pair, in rune
// offsets into each line.
type IntralineSpans = protocol.GitIntralineSpans

// Span is one changed half-open rune range.
type Span = protocol.GitSpan

// NoSpans marks nothing: identical lines, or a pair with nothing to compare.
var NoSpans = protocol.GitNoSpans

// Intraline compares one removed line with the added line that replaced it and
// returns the spans that actually differ, keeping the common prefix and suffix
// out of the highlight.
func Intraline(removed, added string) IntralineSpans {
	return protocol.GitIntraline(removed, added)
}
