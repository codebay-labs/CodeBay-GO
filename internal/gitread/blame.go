package gitread

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// BlameLimit bounds a blame read: a huge generated file would otherwise be read
// whole, and the column that uses it only shows what is on screen.
const BlameLimit = 16 * 1024 * 1024

// BlameLine is who last touched one line and in which commit.
type BlameLine struct {
	// Line is 1-based, as git prints it.
	Line int
	Hash string
	// Author is the name the commit was written with, not the current one.
	Author string
	Time   time.Time
	// Summary is the commit subject: one line, already trimmed by git.
	Summary string
}

// Blame is who last touched each line of a file. path is relative to
// repositoryRoot.
//
// --line-porcelain repeats the commit header for every line, which makes
// parsing one pass with no table to join and no guessing where a block ends.
// The result is in file order, one entry per line.
func (r Reader) Blame(
	ctx context.Context, repositoryRoot, path string,
) ([]BlameLine, error) {
	output, err := r.Runner.QueryLimited(ctx, repositoryRoot, gitx.TierRead,
		BlameLimit, "blame", "--line-porcelain", "--", path)
	if err != nil {
		return nil, err
	}
	// A read cut at the ceiling stops mid-line; its entries are a prefix, which
	// would draw as a file that ends early.
	if output.Status != 0 || output.Truncated {
		return nil, gitError("blame", output)
	}
	return ParseBlame(output.Stdout), nil
}

// ParseBlame reads the porcelain format: a header line whose fields are hash,
// original line, final line and group size, then key/value lines, then the
// line's own text after a tab.
func ParseBlame(text string) []BlameLine {
	var (
		lines   []BlameLine
		current BlameLine
	)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "\t") {
			lines = append(lines, current)
			current = BlameLine{}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 && isBlameHash(fields[0]) {
			if number, err := strconv.Atoi(fields[2]); err == nil {
				current.Hash = strings.TrimPrefix(fields[0], "^")
				current.Line = number
			}
			continue
		}
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		switch key {
		case "author":
			current.Author = value
		case "author-time":
			if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
				current.Time = time.Unix(seconds, 0)
			}
		case "summary":
			current.Summary = value
		}
	}
	return lines
}

// isBlameHash tells a commit header from a key/value line: the header starts
// with a hash, forty or sixty-four hex characters, sometimes caret-prefixed for
// a boundary commit.
func isBlameHash(field string) bool {
	field = strings.TrimPrefix(field, "^")
	if len(field) != 40 && len(field) != 64 {
		return false
	}
	for _, r := range field {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}
