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

func TestAutoModeManagedLimitUsesSafeLease(t *testing.T) {
	h, d, ch, top, a, b := team(t)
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
	first, ok := d.pop()
	if !ok || first.EffectiveWorkDir != shared {
		t.Fatalf("first turn = %+v (ok=%v)", first, ok)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("second member bypassed the directory lease after the managed limit")
	}
	rtB := h.MemberStatus(ch.ID, top.ID, b.ID)
	if rtB.State != MemberWaitingLock || rtB.LockHolder != a.Label() {
		t.Fatalf("member b runtime = %+v, want waiting_lock held by %s", rtB, a.Label())
	}
	if iso.calls != 1 {
		t.Fatalf("EnsureWorktree calls = %d, want 1", iso.calls)
	}
	if wts, err := h.store.ListTopicWorktrees(top.ID); err != nil || len(wts) != 0 {
		t.Fatalf("unexpected persisted worktrees: %+v (err=%v)", wts, err)
	}
	h.CancelMember(ch.ID, top.ID, a.ID)
	woken, ok := d.pop()
	if !ok || woken.Member.ID != b.ID || woken.EffectiveWorkDir != shared || woken.WorktreeBranch != "" {
		t.Fatalf("woken turn = %+v (ok=%v), want safe base-dir lease", woken, ok)
	}
}

func TestForcedIsolationManagedLimitReturnsExplicitError(t *testing.T) {
	h, _, ch, top, a, _ := team(t)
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
	if claim.dir != "" || claim.leaseKey != "" || claim.waiting {
		t.Fatalf("forced failure must not fall back to a directory: %+v", claim)
	}
	if len(h.dirOwners) != 0 {
		t.Fatalf("forced failure acquired directory lease: %+v", h.dirOwners)
	}
	if wts, err := h.store.ListTopicWorktrees(top.ID); err != nil || len(wts) != 0 {
		t.Fatalf("forced failure persisted worktree: %+v (err=%v)", wts, err)
	}
	if iso.calls != 1 {
		t.Fatalf("EnsureWorktree calls = %d, want 1", iso.calls)
	}

	h.SetWorkspaceIsolator(nil)
	claim = h.acquireWorkspace(context.Background(), ch, top, a, "forced-no-iso", false)
	if !errors.Is(claim.err, ErrWorktreeIsolationUnavailable) || claim.dir != "" || claim.leaseKey != "" {
		t.Fatalf("forced mode without isolator claim = %+v", claim)
	}
}

func TestPersistedWorktreeReusedAfterManagedLimit(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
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
