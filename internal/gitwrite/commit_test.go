package gitwrite

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCommitWithAmend(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.write("amended.txt", "one\n")
	repo.git("add", "-A")
	second, err := writer.CommitWith(ctx, repo.root, CommitOptions{Message: "second"})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if second.Hash == "" || second.Summary == "" {
		t.Fatalf("commit = %+v", second)
	}
	repo.write("amended.txt", "two\n")
	repo.git("add", "-A")
	amended, err := writer.CommitWith(ctx, repo.root, CommitOptions{Message: "second amended", Amend: true})
	if err != nil {
		t.Fatalf("amend: %v", err)
	}
	if amended.Hash == second.Hash {
		t.Errorf("amend kept the old commit %s", amended.Hash)
	}
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "second amended" {
		t.Errorf("subject = %q", got)
	}
	if got := repo.gitOut("rev-list", "--count", "HEAD"); got != "2" {
		t.Errorf("commit count = %s", got)
	}
}

func TestCommitWithSignOff(t *testing.T) {
	repo := newRepo(t)
	repo.write("signed.txt", "one\n")
	repo.git("add", "-A")
	if _, err := newWriter(t).CommitWith(context.Background(), repo.root,
		CommitOptions{Message: "sign this", SignOff: true}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	body := repo.gitOut("log", "-1", "--format=%B")
	if !strings.Contains(body, "Signed-off-by: CodeBay Tests <tests@example.com>") {
		t.Errorf("sign-off missing from %q", body)
	}
}

func TestCommitWithAllowEmpty(t *testing.T) {
	repo := newRepo(t)
	if _, err := newWriter(t).CommitWith(context.Background(), repo.root,
		CommitOptions{Message: "empty", AllowEmpty: true}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "empty" {
		t.Errorf("subject = %q", got)
	}
}

func TestCommitWithNothingStaged(t *testing.T) {
	repo := newRepo(t)
	_, err := newWriter(t).CommitWith(context.Background(), repo.root,
		CommitOptions{Message: "nothing"})
	if !errors.Is(err, ErrNothingToCommit) {
		t.Fatalf("err = %v, want ErrNothingToCommit", err)
	}
	if !IsNothingStaged(err) {
		t.Errorf("IsNothingStaged(%v) = false", err)
	}
}

func TestCommitWithEmptyMessage(t *testing.T) {
	repo := newRepo(t)
	if _, err := newWriter(t).CommitWith(context.Background(), repo.root,
		CommitOptions{Message: "   "}); !errors.Is(err, ErrEmptyMessage) {
		t.Fatalf("err = %v, want ErrEmptyMessage", err)
	}
}
