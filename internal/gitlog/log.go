// Package gitlog reads a repository's commit history: a page of the log, one
// commit's details, and the history of one file. Every command is a read, run
// through gitx; the output parsers are pure functions so they can be checked
// against git's real bytes.
package gitlog

import (
	"context"
	"fmt"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	// DefaultLimit is how many commits one page holds when Options.Limit is
	// unset: a screenful several times over, and one quick read on a large
	// repository.
	DefaultLimit = 200
	// LogLimit bounds the stdout of one log read. A read that reaches it is cut
	// and reports Truncated rather than growing until something else kills it.
	LogLimit = 4 << 20
	// LogFormat is one record per commit: eleven unit-separated fields, then a
	// record separator. Unit separators are spelled with %x1f because this is the
	// pretty format language, which has no %00; both bytes are forbidden in a
	// commit message, so a subject or body cannot be mistaken for a boundary.
	LogFormat = "%H%x1f%P%x1f%an%x1f%ae%x1f%aI%x1f%cn%x1f%ce%x1f%cI%x1f%D%x1f%s%x1f%b%x1e"
)

// Commit is one commit as git reports it.
type Commit = protocol.GitCommit

// Options is one log query. Every field is optional; the zero value is the most
// recent page of HEAD.
type Options = protocol.GitLogOptions

// Page is one read of the log.
type Page = protocol.GitLogPage

// Reader runs the log reads through one executable.
type Reader struct{ Runner gitx.Runner }

// New returns a Reader, reporting gitx.ErrNotFound when no git exists.
func New() (*Reader, error) {
	runner, err := gitx.NewRunner()
	if err != nil {
		return nil, err
	}
	return &Reader{Runner: *runner}, nil
}

// Log reads one page of history, newest first. A repository with no commits is
// an empty page, not an error: that is the empty state the log panel draws.
func (r Reader) Log(ctx context.Context, repoRoot string, opt Options) (Page, error) {
	limit := logLimit(opt)
	output, err := r.Runner.QueryLimited(
		ctx, repoRoot, gitx.TierRead, LogLimit, logArgs(opt)...)
	if err != nil {
		return Page{}, err
	}
	if output.Status != 0 {
		if r.emptyRepository(ctx, repoRoot) {
			return Page{}, nil
		}
		return Page{}, gitError("log", output)
	}

	commits := ParseLog(output.Stdout)
	page := Page{Truncated: output.Truncated}
	// The extra commit is only there to answer HasMore; the page stops at limit.
	if len(commits) > limit {
		page.HasMore = true
		commits = commits[:limit]
	}
	page.Commits = commits
	return page, nil
}

// Show reads one commit, with the same fields the log reports.
func (r Reader) Show(ctx context.Context, repoRoot, hash string) (Commit, error) {
	// A hash is the one rev the UI passes, and a leading dash would be read as an
	// option: refusing anything that is not hexadecimal keeps the child's
	// arguments outside the caller's control.
	if !validHash(hash) {
		return Commit{}, fmt.Errorf("gitlog: show %q: not a commit hash", hash)
	}
	output, err := r.Runner.QueryLimited(
		ctx, repoRoot, gitx.TierRead, LogLimit,
		"show", "-s", "--no-color", "--format="+LogFormat, hash, "--")
	if err != nil {
		return Commit{}, err
	}
	if output.Status != 0 {
		return Commit{}, gitError("show", output)
	}
	commits := ParseLog(output.Stdout)
	if len(commits) == 0 {
		return Commit{}, fmt.Errorf("gitlog: show %s: git answered no commit", hash)
	}
	return commits[0], nil
}

// FileHistory is the commits that touched path, newest first, following renames.
// The path is relative to repoRoot; --follow takes one path and no more.
func (r Reader) FileHistory(
	ctx context.Context, repoRoot, path string, limit int,
) ([]Commit, error) {
	if path == "" {
		return nil, fmt.Errorf("gitlog: file history: empty path")
	}
	if limit <= 0 {
		limit = DefaultLimit
	}
	// --literal-pathspecs is a git option, not a log option, so it comes before
	// the subcommand.
	output, err := r.Runner.QueryLimited(
		ctx, repoRoot, gitx.TierRead, LogLimit,
		"--literal-pathspecs", "log", "--no-color", "--date-order", "--follow",
		"--format="+LogFormat, fmt.Sprintf("--max-count=%d", limit), "--", path)
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		if r.emptyRepository(ctx, repoRoot) {
			return nil, nil
		}
		return nil, gitError("log --follow", output)
	}
	return ParseLog(output.Stdout), nil
}

// Unpushed lists commits reachable from HEAD that are not yet on upstream.
// When upstream is empty (an unpublished local branch), it lists commits not
// yet present on any remote tracking branch, capped at limit.
func (r Reader) Unpushed(
	ctx context.Context, repoRoot, upstream string, limit int,
) ([]Commit, error) {
	if limit <= 0 {
		limit = 100
	}
	args := []string{
		"log", "--no-color", "--date-order",
		"--format=" + LogFormat,
		fmt.Sprintf("--max-count=%d", limit),
	}
	if upstream != "" {
		args = append(args, upstream+"..HEAD")
	} else {
		args = append(args, "HEAD", "--not", "--remotes")
	}
	output, err := r.Runner.QueryLimited(ctx, repoRoot, gitx.TierRead, LogLimit, args...)
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		if r.emptyRepository(ctx, repoRoot) {
			return nil, nil
		}
		// If upstream ref no longer exists locally, fall back to listing commits not on any remote.
		if upstream != "" {
			fallback, ferr := r.Runner.QueryLimited(
				ctx, repoRoot, gitx.TierRead, LogLimit,
				"log", "--no-color", "--date-order",
				"--format="+LogFormat,
				fmt.Sprintf("--max-count=%d", limit),
				"HEAD", "--not", "--remotes",
			)
			if ferr == nil && fallback.Status == 0 {
				return ParseLog(fallback.Stdout), nil
			}
		}
		return nil, gitError("log unpushed", output)
	}
	return ParseLog(output.Stdout), nil
}

// logArgs is the whole command line for one log read.
func logArgs(o Options) []string {
	args := make([]string, 0, 24)
	if len(o.Paths) > 0 {
		// A pathspec is a glob unless it says otherwise; a path with brackets in
		// it would select the wrong files.
		args = append(args, "--literal-pathspecs")
	}
	args = append(args, "log", "--no-color", "--format="+LogFormat)
	if o.Topo {
		args = append(args, "--topo-order")
	} else {
		args = append(args, "--date-order")
	}
	// One more than the page, so HasMore is an answer rather than a guess.
	args = append(args, fmt.Sprintf("--max-count=%d", logLimit(o)+1))
	if o.Skip > 0 {
		args = append(args, fmt.Sprintf("--skip=%d", o.Skip))
	}
	if o.NoMerges {
		args = append(args, "--no-merges")
	}
	if o.Author != "" {
		args = append(args, "--author="+o.Author)
	}
	if o.Grep != "" {
		if !o.Regex {
			args = append(args, "--fixed-strings")
		}
		if o.IgnoreCase {
			args = append(args, "--regexp-ignore-case")
		}
		args = append(args, "--grep="+o.Grep)
	}
	if !o.Since.IsZero() {
		args = append(args, "--since="+o.Since.Format(time.RFC3339))
	}
	if !o.Until.IsZero() {
		args = append(args, "--until="+o.Until.Format(time.RFC3339))
	}
	if o.Revision != "" {
		args = append(args, o.Revision)
	}
	if len(o.Paths) > 0 {
		args = append(args, "--")
		args = append(args, o.Paths...)
	}
	return args
}

// logLimit is the page size the caller gets, with the default filled in.
func logLimit(o Options) int {
	if o.Limit > 0 {
		return o.Limit
	}
	return DefaultLimit
}

// emptyRepository reports whether a failed read is just a repository with no
// commits yet. git answers that case with status 128 and "does not have any
// commits yet", which is the empty state to draw, not an error to show; a
// directory that is not a repository still fails the check and keeps its error.
func (r Reader) emptyRepository(ctx context.Context, repoRoot string) bool {
	head, err := r.Runner.Query(
		ctx, repoRoot, gitx.TierQuick, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil || head.Status == 0 {
		return false
	}
	gitDir, err := r.Runner.Query(ctx, repoRoot, gitx.TierQuick, "rev-parse", "--git-dir")
	return err == nil && gitDir.Status == 0
}

// gitError keeps git's own words, which beat any paraphrase: "fatal: your
// current branch ... does not have any commits yet" is the line that says what
// to do.
func gitError(command string, output gitx.Output) error {
	return fmt.Errorf("gitlog: %s: %s", command, output.FailureText())
}

// validHash reports whether text can be a commit hash: hexadecimal, and short
// enough to be an abbreviation of one.
func validHash(text string) bool {
	if len(text) < 4 || len(text) > 64 {
		return false
	}
	for _, char := range text {
		hex := char >= '0' && char <= '9' ||
			char >= 'a' && char <= 'f' ||
			char >= 'A' && char <= 'F'
		if !hex {
			return false
		}
	}
	return true
}
