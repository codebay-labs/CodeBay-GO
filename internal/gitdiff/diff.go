// Package gitdiff parses unified patches. It never runs git and never flattens a
// patch into view rows.
//
// The patch types and parser live in internal/protocol so clients and daemons
// share one wire representation; this package keeps the original names as
// aliases for existing callers.
package gitdiff

import "github.com/codebay-labs/codebay-go/internal/protocol"

// LineKind is a patch line's side.
type LineKind = protocol.GitDiffLineKind

const (
	Context   = protocol.GitDiffContext
	Added     = protocol.GitDiffAdded
	Removed   = protocol.GitDiffRemoved
	NoNewline = protocol.GitDiffNoNewline
)

// Line is one line of a hunk, marker included, so a copy reads as a patch.
type Line = protocol.GitDiffLine

// Hunk is one @@ block. OldStart and NewStart are nil when the header was not the
// plain two-range form a combined diff does not have.
type Hunk = protocol.GitDiffHunk

// Patch is a parsed unified diff, attributed to the path it was asked about.
type Patch = protocol.GitDiffPatch

// ParseUnified parses a unified patch for path. Header lines it does not model
// are skipped rather than treated as an error, and an unfinished last hunk is
// dropped: every hunk declares how many lines it covers, so half a hunk is
// detectable and its gutter numbers would lie about a file nobody finished
// reading.
func ParseUnified(path, text string) Patch { return protocol.ParseGitUnified(path, text) }

// hunkHeader is the parsed "@@ -old,count +new,count @@ section" line.
type hunkHeader = protocol.GitHunkHeader

// parseHunkHeader reads "@@ -1,6 +1,8 @@ section". A combined diff prints one
// range per parent, so those hunks keep their header and lose their numbers.
func parseHunkHeader(line string) hunkHeader { return protocol.ParseGitHunkHeader(line) }
