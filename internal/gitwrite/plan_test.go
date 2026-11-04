package gitwrite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlanTokenIsSingleUse(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("keep.txt", "one\nTWO\nthree\n")

	plan := mustPlan(t, func() (Plan, error) {
		return writer.PlanDiscard(context.Background(), repo.root, []string{"keep.txt"})
	})
	if plan.Token == "" || plan.ExpiresAt.IsZero() {
		t.Fatalf("plan = %+v", plan)
	}
	apply(t, writer, plan)
	// The second call must not re-run what the user confirmed once.
	if _, err := writer.Apply(context.Background(), plan.Token); !errors.Is(err, ErrTokenUnknown) {
		t.Fatalf("err = %v, want ErrTokenUnknown", err)
	}
	// A token that was never handed out is refused the same way, and so is an
	// empty one.
	for _, token := range []string{"", strings.Repeat("0", 32)} {
		if _, err := writer.Apply(context.Background(), token); !errors.Is(err, ErrTokenUnknown) {
			t.Errorf("apply %q: err = %v", token, err)
		}
	}
}

func TestPlanTokenExpires(t *testing.T) {
	writer := newWriter(t)
	writer.PlanTTL = time.Millisecond
	repo := newRepo(t)
	repo.write("keep.txt", "one\nTWO\nthree\n")
	plan := mustPlan(t, func() (Plan, error) {
		return writer.PlanDiscard(context.Background(), repo.root, []string{"keep.txt"})
	})

	time.Sleep(10 * time.Millisecond)
	if _, err := writer.Apply(context.Background(), plan.Token); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("err = %v, want ErrTokenExpired", err)
	}
	// An expired token is spent, not retryable.
	if _, err := writer.Apply(context.Background(), plan.Token); !errors.Is(err, ErrTokenUnknown) {
		t.Fatalf("err = %v, want ErrTokenUnknown", err)
	}
	// A stale plan applies nothing.
	if contents := repo.read("keep.txt"); contents != "one\nTWO\nthree\n" {
		t.Errorf("contents = %q", contents)
	}
}

func TestPlanTokenIsSpentOnAFailedApply(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	path := filepath.Join(repo.root, "removed-between")
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root, Path: path, Branch: "between", StartPoint: "main",
	}); err != nil {
		t.Fatalf("add: %v", err)
	}
	plan := mustPlan(t, func() (Plan, error) {
		return writer.PlanRemoveWorktree(context.Background(), repo.root, path, true)
	})
	// The directory vanishes between plan and apply: the apply still spends the
	// token, because what was confirmed was one attempt.
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	apply(t, writer, plan)
	if _, err := writer.Apply(context.Background(), plan.Token); !errors.Is(err, ErrTokenUnknown) {
		t.Fatalf("err = %v, want ErrTokenUnknown", err)
	}
}

func TestPlanCommandsAreDataNotAShellString(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("spaced name.txt", "note\n")
	repo.git("add", "spaced name.txt")
	repo.git("commit", "-m", "add a spaced name")
	repo.write("spaced name.txt", "edited\n")

	plan := mustPlan(t, func() (Plan, error) {
		return writer.PlanDiscard(context.Background(), repo.root, []string{"spaced name.txt"})
	})
	if len(plan.Commands) != 1 {
		t.Fatalf("commands = %+v", plan.Commands)
	}
	command := plan.Commands[0]
	// The path is one argument, not three words, and the display form quotes it.
	if last := command.Args[len(command.Args)-1]; last != "spaced name.txt" {
		t.Errorf("last argument = %q", last)
	}
	if !contains(command.Args, "--") {
		t.Errorf("args = %v, want the -- separator", command.Args)
	}
	if display := command.String(); !strings.Contains(display, "'spaced name.txt'") {
		t.Errorf("display = %q", display)
	}
	apply(t, writer, plan)
	if contents := repo.read("spaced name.txt"); contents != "note\n" {
		t.Errorf("contents = %q, want the committed text back", contents)
	}
}

func TestPlanTokenIsUnique(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	tokens := make(map[string]bool)
	for range 8 {
		repo.write("keep.txt", "one\nTWO\nthree\n")
		plan := mustPlan(t, func() (Plan, error) {
			return writer.PlanDiscard(context.Background(), repo.root, []string{"keep.txt"})
		})
		if len(plan.Token) != 32 || tokens[plan.Token] {
			t.Fatalf("token %q is not unique hex", plan.Token)
		}
		tokens[plan.Token] = true
	}
}
