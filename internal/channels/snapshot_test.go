package channels

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

type fakeSnapshotter struct {
	mu      sync.Mutex
	seq     int
	reverts []string
	diffs   int
}

func (f *fakeSnapshotter) Capture(_ context.Context, _, _ string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	return fmt.Sprintf("tree-%d", f.seq)
}

func (f *fakeSnapshotter) Revert(_ context.Context, remote, dir, treeHash string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reverts = append(f.reverts, fmt.Sprintf("%s|%s|%s", remote, dir, treeHash))
	return "undo-" + treeHash, nil
}

func (f *fakeSnapshotter) Diff(_ context.Context, _, _, fromTree, toTree string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.diffs++
	return fmt.Sprintf("diff %s..%s", fromTree, toTree), nil
}

func TestTurnSnapshotAndEditRerunRevert(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	c = workerChannel(t, h, c)
	ctx := context.Background()
	snapper := &fakeSnapshotter{}
	h.SetSnapshotter(snapper)

	// Ensure member has a WorkDir so snapshots are captured.
	a.WorkDir = "/tmp/repo-a"
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}

	userMsg, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "修改文件", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok {
		t.Fatal("expected turn request")
	}

	snaps, err := h.ListTopicSnapshots(top.ID)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot before turn end, got %v err=%v", snaps, err)
	}
	if snaps[0].MessageID != req.MessageID || snaps[0].BeforeTree != "tree-1" || snaps[0].AfterTree != "" {
		t.Fatalf("unexpected before snapshot: %+v", snaps[0])
	}

	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "已修改")

	snaps, err = h.ListTopicSnapshots(top.ID)
	if err != nil || len(snaps) != 1 || snaps[0].AfterTree != "tree-2" {
		t.Fatalf("expected after_tree=tree-2, got %+v err=%v", snaps, err)
	}

	diff, err := h.SnapshotDiff(ctx, req.MessageID, false)
	if err != nil || diff != "diff tree-1..tree-2" {
		t.Fatalf("unexpected snapshot diff: %q err=%v", diff, err)
	}

	undo, err := h.RevertSnapshot(ctx, req.MessageID, false)
	if err != nil || undo != "undo-tree-1" {
		t.Fatalf("unexpected revert result: %q err=%v", undo, err)
	}

	// EditAndRerun with RevertWorkspace=true should revert to tree-1 and clear old snapshots.
	_, last, err := h.store.EditPreview(top.ID, userMsg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.EditAndRerun(ctx, EditRequest{
		ChannelID:        c.ID,
		TopicID:          top.ID,
		MessageID:        userMsg.ID,
		Original:         userMsg.Text,
		Text:             "@" + a.Handle + " 改用另一种方案",
		ConfirmedThrough: last,
		RevertWorkspace:  true,
	}); err != nil {
		t.Fatal(err)
	}
	req2, ok := d.pop()
	if !ok {
		t.Fatal("expected rerun turn")
	}

	snapper.mu.Lock()
	reverts := append([]string(nil), snapper.reverts...)
	snapper.mu.Unlock()
	if len(reverts) != 2 || reverts[1] != "|/tmp/repo-a|tree-1" {
		t.Fatalf("expected EditAndRerun revert to tree-1, got %v", reverts)
	}

	// Only the new turn's snapshot should remain.
	snaps, err = h.ListTopicSnapshots(top.ID)
	if err != nil || len(snaps) != 1 || snaps[0].MessageID != req2.MessageID {
		t.Fatalf("expected only new turn snapshot, got %+v err=%v", snaps, err)
	}
}
