package gitwrite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func groupOptions(folder string, roots []string) GroupOptions {
	members := make([]GroupMember, 0, len(roots))
	for _, root := range roots {
		members = append(members, GroupMember{RepositoryRoot: root, Directory: filepath.Base(root)})
	}
	return GroupOptions{
		Root: filepath.Join(folder, "group"), Branch: "t1", StartPoint: "main", Members: members,
	}
}

func TestPlanWorktreeGroupCreatesEveryMember(t *testing.T) {
	writer := newWriter(t)
	folder, roots := withFolder(t, "api", "web")
	options := groupOptions(folder, roots)

	plan, err := writer.PlanWorktreeGroup(context.Background(), options)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !plan.Destructive || len(plan.Impact.Creates) != 2 || len(plan.Commands) != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	if result := apply(t, writer, plan); len(result.Paths) != 2 {
		t.Errorf("paths = %v", result.Paths)
	}
	for _, root := range roots {
		member := filepath.Join(options.Root, filepath.Base(root))
		if head := gitIn(t, member, "symbolic-ref", "--short", "HEAD"); head != "t1" {
			t.Errorf("%s HEAD = %q", member, head)
		}
		// The originals never moved.
		if head := gitIn(t, root, "symbolic-ref", "--short", "HEAD"); head != "main" {
			t.Errorf("%s moved to %q", root, head)
		}
	}
}

func TestWorktreeGroupIsAllOrNothing(t *testing.T) {
	writer := newWriter(t)
	folder, roots := withFolder(t, "api", "web", "docs")
	options := groupOptions(folder, roots)
	// The second member cannot be added: its destination is a file.
	if err := os.MkdirAll(options.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(options.Root, "web"), []byte("file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Every repository is checked before anything is created.
	if _, err := writer.PlanWorktreeGroup(context.Background(), options); !errors.Is(err, ErrPathExists) {
		t.Fatalf("err = %v, want ErrPathExists", err)
	}
	for _, name := range []string{"api", "docs"} {
		if _, err := os.Stat(filepath.Join(options.Root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was created despite the refusal", name)
		}
	}
	for _, root := range roots {
		if branchExistsIn(t, root, "t1") {
			t.Errorf("branch t1 was created in %s", root)
		}
	}
}

func TestWorktreeGroupRollsBackOnApplyFailure(t *testing.T) {
	writer := newWriter(t)
	folder, roots := withFolder(t, "api", "web")
	// The first repository already has the branch, so a rollback must keep it.
	gitIn(t, roots[0], "branch", "t1", "main")

	options := groupOptions(folder, roots)
	plan, err := writer.PlanWorktreeGroup(context.Background(), options)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	// A directory that appears between planning and applying is what makes the
	// second add fail, halfway through the group.
	if err := os.MkdirAll(filepath.Join(options.Root, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Apply(context.Background(), plan.Token); err == nil {
		t.Fatal("the apply should have failed")
	}

	if _, err := os.Stat(filepath.Join(options.Root, "api")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the first member survived the rollback")
	}
	if !branchExistsIn(t, roots[0], "t1") {
		t.Error("the pre-existing branch was deleted by the rollback")
	}
	if branchExistsIn(t, roots[1], "t1") {
		t.Error("the branch the group created was left behind")
	}
}

func TestWorktreeGroupNeedsAStartPointEveryMemberHas(t *testing.T) {
	writer := newWriter(t)
	folder, roots := withFolder(t, "api", "web")
	gitIn(t, roots[0], "branch", "only-here", "main")
	options := groupOptions(folder, roots)
	// A start point only some members have would branch the group from different
	// commits.
	options.StartPoint = "only-here"

	if _, err := writer.PlanWorktreeGroup(context.Background(), options); !errors.Is(err, ErrUnknownRevision) {
		t.Fatalf("err = %v, want ErrUnknownRevision", err)
	}
}

func TestWorktreeGroupRefusesADuplicateMember(t *testing.T) {
	writer := newWriter(t)
	folder, roots := withFolder(t, "api")
	options := groupOptions(folder, roots)
	options.Members = append(options.Members,
		GroupMember{RepositoryRoot: roots[0], Directory: "api-2"})

	if _, err := writer.PlanWorktreeGroup(context.Background(), options); !errors.Is(err, ErrInvalidOption) {
		t.Fatalf("err = %v, want ErrInvalidOption", err)
	}
}
