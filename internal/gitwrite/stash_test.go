package gitwrite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

func TestStashPushListPop(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.write("keep.txt", "one\nTWO\nthree\n")
	repo.write("notes.txt", "untracked\n")
	result, err := writer.StashPush(ctx, repo.root, "work in progress")
	if err != nil {
		t.Fatalf("stash push: %v", err)
	}
	if result.Detail == "" {
		t.Error("stash push has no detail")
	}
	if repo.find("keep.txt", gitread.Unstaged) != nil {
		t.Errorf("keep.txt still has changes: %v", repo.status().Changes)
	}
	if got := repo.read("keep.txt"); got != "one\ntwo\nthree\n" {
		t.Errorf("contents = %q", got)
	}
	if !repo.exists("notes.txt") {
		t.Error("the untracked file was stashed too")
	}
	stashes, err := writer.StashList(ctx, repo.root)
	if err != nil {
		t.Fatalf("stash list: %v", err)
	}
	if len(stashes) != 1 {
		t.Fatalf("stashes = %v", stashes)
	}
	if stashes[0].Ref != "stash@{0}" {
		t.Errorf("ref = %q", stashes[0].Ref)
	}
	if !strings.Contains(stashes[0].Message, "work in progress") {
		t.Errorf("message = %q", stashes[0].Message)
	}
	if _, err := writer.StashPop(ctx, repo.root); err != nil {
		t.Fatalf("stash pop: %v", err)
	}
	if got := repo.read("keep.txt"); got != "one\nTWO\nthree\n" {
		t.Errorf("contents after pop = %q", got)
	}
	stashes, err = writer.StashList(ctx, repo.root)
	if err != nil || len(stashes) != 0 {
		t.Errorf("stashes after pop = %v, %v", stashes, err)
	}
}

func TestStashPopWithoutEntries(t *testing.T) {
	repo := newRepo(t)
	if _, err := newWriter(t).StashPop(context.Background(), repo.root); err == nil {
		t.Error("popping an empty stash succeeded")
	}
}

func TestCreateAndDeleteTag(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if _, err := writer.CreateTag(ctx, repo.root, "v1", "", ""); err != nil {
		t.Fatalf("lightweight tag: %v", err)
	}
	if got := repo.gitOut("tag", "--list", "v1"); got != "v1" {
		t.Errorf("v1 = %q", got)
	}
	if _, err := writer.CreateTag(ctx, repo.root, "v2", "HEAD", "release two"); err != nil {
		t.Fatalf("annotated tag: %v", err)
	}
	if got := repo.gitOut("cat-file", "-t", "v2"); got != "tag" {
		t.Errorf("v2 type = %q", got)
	}
	if got := repo.gitOut("tag", "-l", "-n", "v2"); !strings.Contains(got, "release two") {
		t.Errorf("v2 message = %q", got)
	}
	if _, err := writer.CreateTag(ctx, repo.root, "bad tag", "", ""); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("bad tag name err = %v", err)
	}
	if _, err := writer.DeleteTag(ctx, repo.root, "v1"); err != nil {
		t.Fatalf("delete tag: %v", err)
	}
	if got := repo.gitOut("tag", "--list"); got != "v2" {
		t.Errorf("tags = %q", got)
	}
}

func TestStashPushWithApplyDropAndFiles(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.write("keep.txt", "one\nMOD\nthree\n")
	repo.write("extra.txt", "brand new\n")

	if _, err := writer.StashPushWith(ctx, repo.root, StashPushOptions{
		Message:          "with untracked",
		IncludeUntracked: true,
	}); err != nil {
		t.Fatalf("stash push with untracked: %v", err)
	}
	if repo.exists("extra.txt") {
		t.Fatal("untracked file was not stashed")
	}
	files, err := writer.StashFiles(ctx, repo.root, "stash@{0}")
	if err != nil {
		t.Fatalf("stash files: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("stash files returned empty")
	}
	if _, err := writer.StashApply(ctx, repo.root, "stash@{0}"); err != nil {
		t.Fatalf("stash apply: %v", err)
	}
	if got := repo.read("keep.txt"); got != "one\nMOD\nthree\n" {
		t.Errorf("after apply keep.txt = %q", got)
	}
	// Apply keeps the stash entry; Drop removes it.
	if stashes, err := writer.StashList(ctx, repo.root); err != nil || len(stashes) != 1 {
		t.Fatalf("after apply stashes = %v, %v", stashes, err)
	}
	if _, err := writer.StashDrop(ctx, repo.root, "stash@{0}"); err != nil {
		t.Fatalf("stash drop: %v", err)
	}
	if stashes, err := writer.StashList(ctx, repo.root); err != nil || len(stashes) != 0 {
		t.Fatalf("after drop stashes = %v, %v", stashes, err)
	}
}
