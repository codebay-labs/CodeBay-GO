package channels

import (
	"context"
	"sync"
	"testing"
)

type fakeIsolator struct {
	mu      sync.Mutex
	calls   int
	removed []string
	err     error
}

func (f *fakeIsolator) EnsureWorktree(_ context.Context, remote, repoDir, topicID, handle string) (string, string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", "", "", f.err
	}
	token := SanitizeWorktreeToken(handle)
	wt := repoDir + "/.codebay-worktrees/" + topicID + "-" + token
	branch := "cb/" + topicID + "/" + token
	return repoDir, wt, branch, nil
}

func (f *fakeIsolator) RemoveWorktree(_ context.Context, _, _, worktreePath string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, worktreePath)
	return nil
}

func TestWorktreeIsolationOnConcurrentExec(t *testing.T) {
	h, d, ch, top, a, b := team(t)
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

	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "并行修改", []string{a.ID, b.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req1, ok1 := d.pop()
	req2, ok2 := d.pop()
	if !ok1 || !ok2 {
		t.Fatalf("expected 2 dispatched turns, got %v %v", ok1, ok2)
	}
	if req1.EffectiveWorkDir != shared {
		t.Fatalf("first writer should use base dir %q, got %q", shared, req1.EffectiveWorkDir)
	}
	if req2.EffectiveWorkDir == shared || req2.WorktreeBranch == "" {
		t.Fatalf("second writer should use isolated worktree, got dir=%q branch=%q", req2.EffectiveWorkDir, req2.WorktreeBranch)
	}
	if iso.calls != 1 {
		t.Fatalf("expected 1 EnsureWorktree call, got %d", iso.calls)
	}
	wts, err := h.store.ListTopicWorktrees(top.ID)
	if err != nil || len(wts) != 1 || wts[0].MemberID != b.ID {
		t.Fatalf("persisted worktrees = %+v, err=%v", wts, err)
	}
	if err := h.RemoveTopicWorktree(ctx, top.ID, b.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(iso.removed) != 1 || iso.removed[0] != req2.EffectiveWorkDir {
		t.Fatalf("removed = %+v, want %q", iso.removed, req2.EffectiveWorkDir)
	}
}

func TestWorktreeIsolationAcrossTopicsSameMember(t *testing.T) {
	h, d, ch, top1, a, _ := team(t)
	top2, err := h.store.CreateTopic(Topic{ChannelID: ch.ID, Title: "topic-2"})
	if err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{}
	h.SetWorkspaceIsolator(iso)

	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top1.ID, "任务1", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	r1, _ := d.pop()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top2.ID, "任务2", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	r2, _ := d.pop()
	if r1.EffectiveWorkDir == r2.EffectiveWorkDir {
		t.Fatalf("same member across topics must isolate workdirs: both got %q", r1.EffectiveWorkDir)
	}
	if r2.WorktreeBranch == "" {
		t.Fatalf("expected worktree branch for topic2, got empty")
	}
}

func TestLeaseFallbackQueuesAndWakesOnRelease(t *testing.T) {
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
	h.SetWorkspaceIsolator(&fakeIsolator{err: ErrNotGitRepo})

	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "并行写入非git目录", []string{a.ID, b.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); !ok {
		t.Fatal("expected first member to start")
	}
	if _, ok := d.pop(); ok {
		t.Fatal("expected second member to wait on directory lease")
	}
	rtB := h.MemberStatus(ch.ID, top.ID, b.ID)
	if rtB.State != MemberWaitingLock || rtB.LockHolder != a.Label() {
		t.Fatalf("member b runtime = %+v, want waiting_lock held by %s", rtB, a.Label())
	}

	// Cancel member a; member b should wake immediately.
	h.CancelMember(ch.ID, top.ID, a.ID)
	woken, ok := d.pop()
	if !ok || woken.Member.ID != b.ID {
		t.Fatalf("expected member b to wake after release, got ok=%v member=%s", ok, woken.Member.ID)
	}
}

func TestLeaseSkippedForJudgeAndReadOnlyAndHonorsOverride(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	shared := t.TempDir()
	overrideDir := t.TempDir()
	a.WorkDir = shared
	b.WorkDir = shared
	b.Kind = MemberJudge
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.store.UpdateMember(b); err != nil {
		t.Fatal(err)
	}
	top.WorkDirOverrides = map[string]string{a.ID: overrideDir}
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{}
	h.SetWorkspaceIsolator(iso)

	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "并行检查", []string{a.ID, b.ID}, nil); err != nil {
		t.Fatal(err)
	}
	r1, ok1 := d.pop()
	r2, ok2 := d.pop()
	if !ok1 || !ok2 {
		t.Fatalf("expected both exec and judge to start without blocking, got %v %v", ok1, ok2)
	}
	if r1.EffectiveWorkDir != overrideDir {
		t.Fatalf("expected topic override %q, got %q", overrideDir, r1.EffectiveWorkDir)
	}
	if r2.EffectiveWorkDir != shared || iso.calls != 0 {
		t.Fatalf("judge must not trigger worktree: dir=%q calls=%d", r2.EffectiveWorkDir, iso.calls)
	}
}
