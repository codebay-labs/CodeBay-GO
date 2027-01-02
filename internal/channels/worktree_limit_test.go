package channels

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitwrite"
)

func managedLimitError() error {
	return fmt.Errorf("%w: repo has 3 managed worktrees", gitwrite.ErrManagedWorktreeLimit)
}

func TestAutoModeManagedLimitFallsBackToSharedWithoutQueue(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ch = workerChannel(t, h, ch)
	shared := t.TempDir()
	a.WorkDir = shared
	b.WorkDir = shared
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.store.UpdateMember(b); err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{err: managedLimitError()}
	h.SetWorkspaceIsolator(iso)

	if _, err := h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "并行修改", []string{a.ID, b.ID}, nil); err != nil {
		t.Fatal(err)
	}
	first, ok1 := d.pop()
	second, ok2 := d.pop()
	if !ok1 || !ok2 || first.EffectiveWorkDir != shared || second.EffectiveWorkDir != shared || second.WorktreeBranch != "" {
		t.Fatalf("fallback turns = %+v / %+v (ok=%v/%v), want both shared %q", first, second, ok1, ok2, shared)
	}
	if rtB := h.MemberStatus(ch.ID, top.ID, b.ID); rtB.State != MemberRunning {
		t.Fatalf("member b runtime = %+v, want running without waiting lock", rtB)
	}
	if iso.calls != 1 {
		t.Fatalf("EnsureWorktree calls = %d, want 1", iso.calls)
	}
	if wts, err := h.store.ListTopicWorktrees(top.ID); err != nil || len(wts) != 0 {
		t.Fatalf("unexpected persisted worktrees: %+v (err=%v)", wts, err)
	}
	h.CancelMember(ch.ID, top.ID, a.ID)
	h.CancelMember(ch.ID, top.ID, b.ID)
	if _, ok := d.pop(); ok {
		t.Fatal("cancel dispatched an unexpected queued turn")
	}
	if len(h.activeDirs) != 0 {
		t.Fatalf("active directories not released: %+v", h.activeDirs)
	}
}

func TestForcedIsolationManagedLimitReturnsExplicitError(t *testing.T) {
	h, _, ch, top, a, _ := team(t)
	ch = workerChannel(t, h, ch)
	shared := t.TempDir()
	a.WorkDir = shared
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	ch.IsolationMode = IsolationWorktree
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{err: managedLimitError()}
	h.SetWorkspaceIsolator(iso)

	claim := h.acquireWorkspace(context.Background(), ch, top, a, "forced", false)
	if !errors.Is(claim.err, gitwrite.ErrManagedWorktreeLimit) {
		t.Fatalf("claim err = %v, want ErrManagedWorktreeLimit", claim.err)
	}
	if claim.dir != "" {
		t.Fatalf("forced failure must not fall back to a directory: %+v", claim)
	}
	if len(h.activeDirs) != 0 {
		t.Fatalf("forced failure registered a directory lock: %+v", h.activeDirs)
	}
	if wts, err := h.store.ListTopicWorktrees(top.ID); err != nil || len(wts) != 0 {
		t.Fatalf("forced failure persisted worktree: %+v (err=%v)", wts, err)
	}
	if iso.calls != 1 {
		t.Fatalf("EnsureWorktree calls = %d, want 1", iso.calls)
	}

	h.SetWorkspaceIsolator(nil)
	claim = h.acquireWorkspace(context.Background(), ch, top, a, "forced-no-iso", false)
	if !errors.Is(claim.err, ErrWorktreeIsolationUnavailable) || claim.dir != "" {
		t.Fatalf("forced mode without isolator claim = %+v", claim)
	}
}

func TestPersistedWorktreeReusedAfterManagedLimit(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
	ch = workerChannel(t, h, ch)
	shared := t.TempDir()
	a.WorkDir = shared
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	ch.IsolationMode = IsolationWorktree
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{}
	h.SetWorkspaceIsolator(iso)
	if _, err := h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "修改任务", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok || first.WorktreeBranch == "" || first.EffectiveWorkDir == shared {
		t.Fatalf("first turn = %+v (ok=%v)", first, ok)
	}
	iso.err = managedLimitError()
	claim := h.acquireWorkspace(context.Background(), ch, top, a, "reuse-after-limit", false)
	if claim.err != nil || claim.dir != first.EffectiveWorkDir || claim.branch != first.WorktreeBranch {
		t.Fatalf("reuse claim = %+v, want persisted worktree %q", claim, first.EffectiveWorkDir)
	}
	if iso.calls != 1 {
		t.Fatalf("EnsureWorktree calls = %d, want reuse without provisioning", iso.calls)
	}
}
