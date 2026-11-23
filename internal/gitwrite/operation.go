package gitwrite

import (
	"context"
	"fmt"
	"strings"
)

// operationKinds are the four commands that can stop halfway and be resumed.
var operationKinds = map[string]bool{
	"merge": true, "rebase": true, "cherry-pick": true, "revert": true,
}

// OperationContinue resumes the operation of the named kind after its conflicts
// are resolved. GIT_EDITOR=true keeps git from opening an editor nobody can see.
func (w *Writer) OperationContinue(ctx context.Context, directory, kind string) (Result, error) {
	return w.operation(ctx, directory, kind, "continue")
}

// OperationAbort undoes the operation and returns the worktree to where it
// started.
func (w *Writer) OperationAbort(ctx context.Context, directory, kind string) (Result, error) {
	return w.operation(ctx, directory, kind, "abort")
}

// OperationSkip drops the commit the operation stopped on and resumes.
func (w *Writer) OperationSkip(ctx context.Context, directory, kind string) (Result, error) {
	return w.operation(ctx, directory, kind, "skip")
}

func (w *Writer) operation(ctx context.Context, directory, kind, step string) (Result, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if !operationKinds[kind] {
		return Result{}, fmt.Errorf("%w: operation %q", ErrInvalidOption, kind)
	}
	if kind == "merge" && step == "skip" {
		return Result{}, fmt.Errorf("%w: a merge cannot be skipped", ErrInvalidOption)
	}
	result := Result{Action: operationAction(step)}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		var env []string
		if step == "continue" {
			env = []string{"GIT_EDITOR=true"}
		}
		output, err := w.runWithEnv(ctx, repo.root, rebaseTimeout, env, kind, "--"+step)
		if err != nil {
			return classifyHistory(err, kind)
		}
		result.Detail = summaryLine(output)
		return nil
	})
	return result, err
}

func operationAction(step string) Action {
	switch step {
	case "continue":
		return ActionOperationContinue
	case "abort":
		return ActionOperationAbort
	default:
		return ActionOperationSkip
	}
}
