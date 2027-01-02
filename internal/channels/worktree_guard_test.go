package channels

import (
	"context"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestPairedCallerWithoutGitWriteCannotForceWorktree(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
	ch = workerChannel(t, h, ch)
	shared := t.TempDir()
	a.WorkDir = shared
	top.IsolationMode = IsolationWorktree
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{}
	h.SetWorkspaceIsolator(iso)

	var audits []AuthzAuditEvent
	h.SetAuditSink(func(ev AuthzAuditEvent) { audits = append(audits, ev) })

	caller := pairedCaller("dev-no-git", 5)
	ctx := protocol.WithCaller(context.Background(), caller)
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "改一下文件", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if req, ok := d.pop(); ok {
		t.Fatalf("restricted caller unexpectedly dispatched a turn: %+v", req)
	}
	if iso.calls != 0 {
		t.Fatalf("restricted caller created %d worktree(s), want 0", iso.calls)
	}
	if len(audits) != 1 {
		t.Fatalf("audit events = %+v, want 1", audits)
	}
	got := audits[0]
	if got.Kind != "worktree_forbidden_scope" || got.DeviceID != "dev-no-git" || got.ScopeRev != 5 ||
		got.Action != "worktree.isolate" || got.MissingScope != protocol.ScopeGitWrite || got.TopicID != top.ID {
		t.Fatalf("unexpected audit event: %+v", got)
	}
}

func TestPairedCallerWithoutGitWriteAutoFallsBackToSharedCheckout(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ch = workerChannel(t, h, ch)
	shared := t.TempDir()
	a.WorkDir = shared
	b.WorkDir = shared
	b.Kind = MemberExec
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.store.UpdateMember(b); err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{}
	h.SetWorkspaceIsolator(iso)

	var audits []AuthzAuditEvent
	h.SetAuditSink(func(ev AuthzAuditEvent) { audits = append(audits, ev) })

	ctx := protocol.WithCaller(context.Background(), pairedCaller("dev-no-git", 7))
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "并行修改", []string{a.ID, b.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req1, ok1 := d.pop()
	req2, ok2 := d.pop()
	if !ok1 || !ok2 {
		t.Fatalf("expected 2 dispatched turns, got %v %v", ok1, ok2)
	}
	if iso.calls != 0 {
		t.Fatalf("restricted caller created %d worktree(s), want 0", iso.calls)
	}
	if req1.EffectiveWorkDir != shared || req2.EffectiveWorkDir != shared {
		t.Fatalf("both turns must stay on the shared checkout, got %q and %q", req1.EffectiveWorkDir, req2.EffectiveWorkDir)
	}
	if req2.WorktreeBranch != "" {
		t.Fatalf("restricted caller must not get a worktree branch, got %q", req2.WorktreeBranch)
	}
	if len(audits) != 1 || audits[0].Action != "worktree.auto" || audits[0].MissingScope != protocol.ScopeGitWrite {
		t.Fatalf("audit events = %+v, want 1 worktree.auto denial", audits)
	}
}

func TestPairedCallerWithGitWriteMayCreateWorktree(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ch = workerChannel(t, h, ch)
	shared := t.TempDir()
	a.WorkDir = shared
	b.WorkDir = shared
	b.Kind = MemberExec
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.store.UpdateMember(b); err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{}
	h.SetWorkspaceIsolator(iso)

	ctx := protocol.WithCaller(context.Background(), pairedCaller("dev-git", 2, protocol.ScopeGitWrite))
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "并行修改", []string{a.ID, b.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req1, ok1 := d.pop()
	req2, ok2 := d.pop()
	if !ok1 || !ok2 {
		t.Fatalf("expected 2 dispatched turns, got %v %v", ok1, ok2)
	}
	if iso.calls != 1 {
		t.Fatalf("expected 1 EnsureWorktree call, got %d", iso.calls)
	}
	if req1.EffectiveWorkDir != shared {
		t.Fatalf("first writer should use base dir %q, got %q", shared, req1.EffectiveWorkDir)
	}
	if req2.EffectiveWorkDir == shared || req2.WorktreeBranch == "" {
		t.Fatalf("second writer should use an isolated worktree, got dir=%q branch=%q", req2.EffectiveWorkDir, req2.WorktreeBranch)
	}
}
