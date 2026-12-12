package acpservice

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestConcurrentPermissionsQueueFIFO(t *testing.T) {
	events := make(chan emitted, 64)
	service := newFakeService(events)
	sess := &Session{id: "tab-fifo", status: StatusRunning, timeline: acp.NewTimeline()}
	service.sessions[sess.id] = sess

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	answers := make([]string, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		opt, _ := service.onPermission(ctx, sess, acp.PermissionRequest{
			ToolCall: acp.ToolCall{ToolCallID: "t1", Title: "First tool"},
			Options:  []acp.PermissionOption{{OptionID: "allow-1", Name: "Allow", Kind: "allow_once"}},
		})
		answers[0] = opt
	}()

	first := waitFor(t, events, protocol.EventAgentRequest, func(p any) bool {
		return p.(RequestEvent).Request.ToolCall.ToolCallID == "t1"
	}).(RequestEvent)
	if first.Pending != 1 {
		t.Fatalf("first pending = %d, want 1", first.Pending)
	}

	go func() {
		defer wg.Done()
		opt, _ := service.onPermission(ctx, sess, acp.PermissionRequest{
			ToolCall: acp.ToolCall{ToolCallID: "t2", Title: "Second tool"},
			Options:  []acp.PermissionOption{{OptionID: "allow-2", Name: "Allow", Kind: "allow_once"}},
		})
		answers[1] = opt
	}()

	// Second request must queue behind the first without overwriting it.
	queued := waitFor(t, events, protocol.EventAgentRequest, func(p any) bool {
		return p.(RequestEvent).Pending == 2
	}).(RequestEvent)
	if queued.RequestID != first.RequestID {
		t.Fatalf("head request changed from %d to %d", first.RequestID, queued.RequestID)
	}

	if _, err := service.Approve(ctx, mustJSON(t, map[string]any{
		"id": sess.id, "request_id": first.RequestID, "option_id": "allow-1",
	})); err != nil {
		t.Fatal(err)
	}

	second := waitFor(t, events, protocol.EventAgentRequest, func(p any) bool {
		return p.(RequestEvent).Request.ToolCall.ToolCallID == "t2"
	}).(RequestEvent)
	if second.Pending != 1 {
		t.Fatalf("second pending = %d, want 1", second.Pending)
	}
	if _, err := service.Approve(ctx, mustJSON(t, map[string]any{
		"id": sess.id, "request_id": second.RequestID, "option_id": "allow-2",
	})); err != nil {
		t.Fatal(err)
	}

	wg.Wait()
	if answers[0] != "allow-1" || answers[1] != "allow-2" {
		t.Fatalf("answers = %v, want [allow-1 allow-2]", answers)
	}
}

func TestElicitationRoundTrip(t *testing.T) {
	events := make(chan emitted, 64)
	service := newFakeService(events)
	sess := &Session{id: "tab-elicit", status: StatusRunning, timeline: acp.NewTimeline()}
	service.sessions[sess.id] = sess

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan acp.ElicitationAnswer, 1)
	go func() {
		done <- service.onElicitation(ctx, sess, acp.ElicitationRequest{
			Message:         "Which framework?",
			RequestedSchema: json.RawMessage(`{"type":"object","properties":{"choice":{"type":"string","enum":["A","B"]}}}`),
		})
	}()

	ev := waitFor(t, events, protocol.EventAgentElicit, func(any) bool { return true }).(ElicitEvent)
	if ev.Request.Message != "Which framework?" || ev.Pending != 1 {
		t.Fatalf("elicit event = %+v", ev)
	}
	if _, err := service.Elicit(ctx, mustJSON(t, map[string]any{
		"id": sess.id, "request_id": ev.RequestID, "action": "accept", "content": map[string]any{"choice": "B"},
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case ans := <-done:
		if ans.Action != "accept" || ans.Content["choice"] != "B" {
			t.Fatalf("answer = %+v", ans)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for elicitation answer")
	}
}

func TestQueueAutoDrainsAfterTurn(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()

	startFake(t, service, events, "tab-q", false)
	// First turn starts and pauses on permission request.
	if _, err := service.Prompt(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-q", "text": "first prompt",
	})); err != nil {
		t.Fatal(err)
	}
	req1 := waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true }).(RequestEvent)

	// Queue a follow-up while the first turn is still active.
	if _, err := service.Queue(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-q", "action": "add", "text": "follow up prompt",
	})); err != nil {
		t.Fatal(err)
	}
	qEv := waitFor(t, events, protocol.EventAgentQueue, func(p any) bool {
		return len(p.(QueueEvent).Items) == 1
	}).(QueueEvent)
	if qEv.Items[0].Text != "follow up prompt" {
		t.Fatalf("queued text = %q", qEv.Items[0].Text)
	}

	// Approve turn 1; turn 2 must launch automatically from the queue.
	if _, err := service.Approve(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-q", "request_id": req1.RequestID, "option_id": "allow",
	})); err != nil {
		t.Fatal(err)
	}
	user2 := waitFor(t, events, protocol.EventAgentEntry, func(p any) bool {
		e := p.(EntryEvent)
		return e.Entry.Kind == acp.EntryUser && e.Entry.Text == "follow up prompt"
	}).(EntryEvent)
	if user2.Entry.Text != "follow up prompt" {
		t.Fatalf("second user entry = %+v", user2)
	}
	req2 := waitFor(t, events, protocol.EventAgentRequest, func(p any) bool {
		return p.(RequestEvent).RequestID != req1.RequestID
	}).(RequestEvent)
	if _, err := service.Approve(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-q", "request_id": req2.RequestID, "option_id": "allow",
	})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})
}

func TestCheckpointCaptureDiffAndRevert(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	origPath := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(origPath, []byte("hello\nworld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "init")

	cp := captureCheckpoint(context.Background(), dir)
	if cp == "" {
		t.Fatal("captureCheckpoint returned empty hash")
	}

	// Mutate tracked file and add a new untracked file.
	if err := os.WriteFile(origPath, []byte("hello\nchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extraPath := filepath.Join(dir, "extra.txt")
	if err := os.WriteFile(extraPath, []byte("brand new\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	patch, err := turnDiffPatch(context.Background(), dir, cp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(patch, "+changed") || !strings.Contains(patch, "+brand new") {
		t.Fatalf("turnDiffPatch missing edits:\n%s", patch)
	}

	if err := revertToCheckpoint(context.Background(), dir, cp); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(origPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello\nworld\n" {
		t.Fatalf("a.txt after revert = %q", string(got))
	}
	if _, err := os.Stat(extraPath); !os.IsNotExist(err) {
		t.Fatalf("extra.txt should have been removed after revert, err=%v", err)
	}
}
