package gitwrite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/giteditor"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// ResetMode is how much of a reset the user asked for: soft keeps the changes
// staged, mixed unstages them, hard throws them away.
type ResetMode = protocol.GitResetMode

const (
	ResetSoft  = protocol.GitResetSoft
	ResetMixed = protocol.GitResetMixed
	ResetHard  = protocol.GitResetHard
)

// RebaseEntry is one line of an interactive rebase plan. Message is the new
// commit message used by reword and squash.
type RebaseEntry = protocol.GitRebaseEntry

// rebaseActions are the todo verbs this editor knows. The rest (exec, break,
// label, reset, merge) are deliberately absent: they are commands in a file the
// user does not write by hand here.
var rebaseActions = map[string]bool{
	"pick": true, "reword": true, "edit": true,
	"squash": true, "fixup": true, "drop": true,
}

// InteractiveRebase runs the plan from base. The todo and the replacement
// messages go into a temporary directory, and the editor variables point back at
// this executable, whose hidden arguments write the files git asks for.
func (w *Writer) InteractiveRebase(
	ctx context.Context, directory, base string, entries []RebaseEntry,
) error {
	todo, messages, err := rebaseScript(entries)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("gitwrite: interactive rebase: %w", err)
	}
	temp, err := os.MkdirTemp("", "codebay-rebase-")
	if err != nil {
		return fmt.Errorf("gitwrite: interactive rebase: %w", err)
	}
	// The plan is git's input, not a record: once the rebase returns, nothing
	// needs it again.
	defer os.RemoveAll(temp)
	if err := writeRebaseScript(temp, todo, messages); err != nil {
		return err
	}
	return w.inRepository(ctx, directory, func(repo repository) error {
		if !w.revisionExists(ctx, repo.root, base) {
			return fmt.Errorf("%w: %q", ErrUnknownRevision, base)
		}
		status, err := w.Reader().ReadStatus(ctx, repo.root)
		if err != nil {
			return err
		}
		if worktreeHasEdits(status) {
			return ErrDirtyWorktree
		}
		if err := w.checkIdentity(ctx, repo.root); err != nil {
			return err
		}
		env := []string{
			giteditor.TODOEnv + "=" + filepath.Join(temp, "todo"),
			giteditor.MessagesEnv + "=" + filepath.Join(temp, "messages"),
			"GIT_SEQUENCE_EDITOR=" + editorCommand(exe, giteditor.SequenceEditor),
			"GIT_EDITOR=" + editorCommand(exe, giteditor.MessageEditor),
		}
		_, err = w.runWithEnv(ctx, repo.root, rebaseTimeout, env, "rebase", "-i", base)
		if err != nil {
			return classifyHistory(err, "rebase")
		}
		return nil
	})
}

// rebaseScript is the todo and the replacement messages, in the order the entries
// were given. reword rewrites one message; squash folds a commit into its
// predecessor and needs one too.
func rebaseScript(entries []RebaseEntry) ([]string, []string, error) {
	if len(entries) == 0 {
		return nil, nil, fmt.Errorf("%w: a rebase needs at least one entry", ErrInvalidOption)
	}
	todo := []string{"# Interactive rebase plan written by CodeBay."}
	var messages []string
	for _, entry := range entries {
		action := strings.ToLower(strings.TrimSpace(entry.Action))
		if !rebaseActions[action] {
			return nil, nil, fmt.Errorf("%w: rebase action %q", ErrInvalidOption, entry.Action)
		}
		hash := strings.TrimSpace(entry.Hash)
		if hash == "" || strings.HasPrefix(hash, "-") || strings.ContainsAny(hash, " \t\r\n") {
			return nil, nil, fmt.Errorf("%w: revision %q", ErrUnknownRevision, entry.Hash)
		}
		// A subject from git can carry a newline; the todo has one entry per
		// line, so it is folded to a single line first.
		subject := strings.Join(strings.Fields(entry.Subject), " ")
		todo = append(todo, strings.TrimSpace(action+" "+hash+" "+subject))
		if action == "reword" || action == "squash" {
			message := strings.TrimSpace(entry.Message)
			if message == "" {
				return nil, nil, fmt.Errorf("%w: %s needs a message", ErrInvalidOption, action)
			}
			messages = append(messages, message)
		}
	}
	return todo, messages, nil
}

// writeRebaseScript writes the todo and one message file per reword or squash,
// numbered in the order git will open them. The index starts at zero and the
// editor increments it.
func writeRebaseScript(dir string, todo, messages []string) error {
	if err := os.WriteFile(filepath.Join(dir, "todo"), []byte(strings.Join(todo, "\n")+"\n"), 0o600); err != nil {
		return fmt.Errorf("gitwrite: rebase script: %w", err)
	}
	messagesDir := filepath.Join(dir, "messages")
	if err := os.Mkdir(messagesDir, 0o700); err != nil {
		return fmt.Errorf("gitwrite: rebase script: %w", err)
	}
	for i, message := range messages {
		name := filepath.Join(messagesDir, strconv.Itoa(i))
		if err := os.WriteFile(name, []byte(message+"\n"), 0o600); err != nil {
			return fmt.Errorf("gitwrite: rebase script: %w", err)
		}
	}
	if err := os.WriteFile(filepath.Join(messagesDir, "index"), []byte("0"), 0o600); err != nil {
		return fmt.Errorf("gitwrite: rebase script: %w", err)
	}
	return nil
}

// editorCommand is the editor variable git will run: this executable with the
// hidden mode as its first argument. The path is quoted because git runs the
// variable through a shell.
func editorCommand(exe, mode string) string {
	return quoteEditorPath(runtime.GOOS, exe) + " " + mode
}

// quoteEditorPath quotes one shell word for git's editor variables, which are
// handed to the shell unparsed.
func quoteEditorPath(goos, path string) string {
	if goos == "windows" {
		return strconv.Quote(path)
	}
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}

// PlanReset describes resetting the branch to rev. A hard reset is destructive:
// the commits after rev are unreachable and the worktree changes are gone.
func (w *Writer) PlanReset(
	ctx context.Context, directory, rev string, mode ResetMode,
) (Plan, error) {
	args, err := resetArgs(mode, rev)
	if err != nil {
		return Plan{}, err
	}
	return w.planReset(ctx, directory, args, rev, ActionReset)
}

// PlanUncommit takes the last commit apart and keeps its changes staged, which
// is reset --soft HEAD^ under a name a person can find.
func (w *Writer) PlanUncommit(ctx context.Context, directory string) (Plan, error) {
	repo, err := w.repository(ctx, directory)
	if err != nil {
		return Plan{}, err
	}
	// No HEAD and a root commit are different states, but both have nothing a
	// reset --soft HEAD^ could put back.
	if _, ok := w.head(ctx, repo.root); !ok {
		return Plan{}, fmt.Errorf("%w: %s", ErrNoHead, repo.root)
	}
	if !w.revisionExists(ctx, repo.root, "HEAD^") {
		return Plan{}, fmt.Errorf("%w: %s has a single commit", ErrNoHead, repo.root)
	}
	args, err := resetArgs(ResetSoft, "HEAD^")
	if err != nil {
		return Plan{}, err
	}
	return w.resetPlan(ctx, repo, args, "HEAD^", ActionUncommit)
}

func (w *Writer) planReset(
	ctx context.Context, directory string, args []string, rev string, action Action,
) (Plan, error) {
	repo, err := w.repository(ctx, directory)
	if err != nil {
		return Plan{}, err
	}
	if !w.revisionExists(ctx, repo.root, rev) {
		return Plan{}, fmt.Errorf("%w: %q", ErrUnknownRevision, rev)
	}
	return w.resetPlan(ctx, repo, args, rev, action)
}

func (w *Writer) resetPlan(
	ctx context.Context, repo repository, args []string, rev string, action Action,
) (Plan, error) {
	status, err := w.Reader().ReadStatus(ctx, repo.root)
	if err != nil {
		return Plan{}, err
	}
	impact := impactOf(status)
	impact.Moves = []string{refMove(status.Branch, w.shortHash(ctx, repo.root, rev))}
	impact.LostCommits = w.countCommits(ctx, repo.root, rev+"..HEAD")
	plan := Plan{
		Action:         action,
		RepositoryRoot: repo.root,
		Impact:         impact,
		Commands:       []Command{{Dir: repo.root, Args: args}},
	}
	return w.newPlan([]string{repo.key}, plan, func(ctx context.Context) (Result, error) {
		output, err := w.write(ctx, repo.root, args...)
		if err != nil {
			return Result{}, classifyHistory(err, "reset")
		}
		return Result{Action: action, Detail: summaryLine(output)}, nil
	})
}

// resetArgs validates the revision before it reaches git: a leading dash would
// otherwise be read as a flag.
func resetArgs(mode ResetMode, rev string) ([]string, error) {
	rev = strings.TrimSpace(rev)
	if rev == "" {
		return nil, fmt.Errorf("%w: an empty revision", ErrUnknownRevision)
	}
	if strings.HasPrefix(rev, "-") {
		return nil, fmt.Errorf("%w: %q", ErrUnknownRevision, rev)
	}
	var flag string
	switch mode {
	case ResetSoft:
		flag = "--soft"
	case ResetMixed:
		flag = "--mixed"
	case ResetHard:
		flag = "--hard"
	default:
		return nil, fmt.Errorf("%w: reset mode %d", ErrInvalidOption, mode)
	}
	return []string{"reset", flag, rev}, nil
}

// CherryPick applies one commit to the current branch. A conflict comes back as
// ErrConflicted with the unmerged paths, so the panel can offer a resolution.
func (w *Writer) CherryPick(ctx context.Context, directory, hash string) (Result, error) {
	result := Result{Action: ActionCherryPick}
	hash = strings.TrimSpace(hash)
	if hash == "" || strings.HasPrefix(hash, "-") {
		return result, fmt.Errorf("%w: %q", ErrUnknownRevision, hash)
	}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		if !w.revisionExists(ctx, repo.root, hash) {
			return fmt.Errorf("%w: %q", ErrUnknownRevision, hash)
		}
		output, err := w.write(ctx, repo.root, "cherry-pick", hash)
		if err != nil {
			result.Paths = w.conflictedPaths(ctx, repo.root)
			if len(result.Paths) > 0 {
				return fmt.Errorf("%w: %s", ErrConflicted, refusalText(err))
			}
			return classifyHistory(err, "cherry-pick")
		}
		result.Detail = summaryLine(output)
		return nil
	})
	return result, err
}

// PlanRevert describes the commit that undoes hash.
func (w *Writer) PlanRevert(ctx context.Context, directory, hash string) (Plan, error) {
	hash = strings.TrimSpace(hash)
	if hash == "" || strings.HasPrefix(hash, "-") {
		return Plan{}, fmt.Errorf("%w: %q", ErrUnknownRevision, hash)
	}
	repo, err := w.repository(ctx, directory)
	if err != nil {
		return Plan{}, err
	}
	if !w.revisionExists(ctx, repo.root, hash) {
		return Plan{}, fmt.Errorf("%w: %q", ErrUnknownRevision, hash)
	}
	status, err := w.Reader().ReadStatus(ctx, repo.root)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{
		Action:         ActionRevert,
		RepositoryRoot: repo.root,
		Impact:         impactOf(status),
		Commands:       []Command{{Dir: repo.root, Args: []string{"revert", "--no-edit", hash}}},
	}
	return w.newPlan([]string{repo.key}, plan, func(ctx context.Context) (Result, error) {
		output, err := w.write(ctx, repo.root, "revert", "--no-edit", hash)
		if err != nil {
			paths := w.conflictedPaths(ctx, repo.root)
			if len(paths) > 0 {
				return Result{Action: ActionRevert, Paths: paths},
					fmt.Errorf("%w: %s", ErrConflicted, refusalText(err))
			}
			return Result{Action: ActionRevert}, classifyHistory(err, "revert")
		}
		return Result{Action: ActionRevert, Detail: summaryLine(output)}, nil
	})
}

// refMove describes a branch about to point somewhere else, for the impact text.
func refMove(branch, target string) string {
	if strings.TrimSpace(branch) == "" {
		branch = "HEAD"
	}
	return branch + " -> " + target
}

// shortHash is the abbreviated form people read; an unreadable revision falls
// back to what the caller passed.
func (w *Writer) shortHash(ctx context.Context, dir, rev string) string {
	output, err := w.query(ctx, dir, "rev-parse", "--short", rev)
	if err != nil || output.Status != 0 {
		return rev
	}
	if short := firstLine(output.Stdout); short != "" {
		return short
	}
	return rev
}

// countCommits is the number of commits in range, for the impact of a reset that
// throws them away. A range git cannot count is not an error worth stopping for;
// the plan still applies.
func (w *Writer) countCommits(ctx context.Context, dir, revRange string) int {
	output, err := w.Runner.Query(ctx, dir, gitx.TierQuick, "rev-list", "--count", revRange)
	if err != nil || output.Status != 0 {
		return 0
	}
	count, err := strconv.Atoi(strings.TrimSpace(output.Stdout))
	if err != nil {
		return 0
	}
	return count
}
