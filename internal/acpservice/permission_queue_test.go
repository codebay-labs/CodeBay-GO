package acpservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func toString(v any) string {
	s, _ := v.(string)
	return s
}

func startFakeWithModes(t *testing.T, service *Service, events <-chan emitted, id, logPath string, initialPerm *PendingPermission, prompt string) {
	t.Helper()
	t.Setenv("CODEBAY_FAKE_ACP_MODES", "1")
	t.Setenv("CODEBAY_FAKE_ACP_LOG", logPath)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{
		"id":         id,
		"project_id": "p1",
		"agent":      "claudeCode",
		"cwd":        t.TempDir(),
		"argv":       []string{exe, "-test.run=^TestFakeACPHelper$"},
		"env":        []string{"CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_ACP_MODES=1", "CODEBAY_FAKE_ACP_LOG=" + logPath},
		"prompt":     prompt,
	}
	if initialPerm != nil {
		params["initial_permission"] = initialPerm
	}
	if _, err := service.Start(context.Background(), mustJSON(t, params)); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor(t, events, protocol.EventAgentMeta, func(p any) bool {
		m := p.(MetaEvent)
		return m.ID == id && len(m.Modes) > 0
	})
}

// TestPermissionQueuedWhileRunningAppliesBeforeNextTurn verifies that changing
// permissions mid-turn queues the change without disrupting the current turn,
// then applies it atomically before the next queued follow-up turn starts.
func TestPermissionQueuedWhileRunningAppliesBeforeNextTurn(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()

	logPath := filepath.Join(t.TempDir(), "acp.log")
	startFakeWithModes(t, service, events, "tab-perm-q", logPath, nil, "")

	// Start turn 1; it pauses waiting on permission approval.
	if _, err := service.Prompt(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-q", "text": "turn one",
	})); err != nil {
		t.Fatal(err)
	}
	req1 := waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true }).(RequestEvent)

	// Switch permission mode while running: must queue, not interrupt turn 1.
	res, err := service.SetConfig(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-q", "config_id": "mode", "value": "auto",
	}))
	if err != nil {
		t.Fatalf("SetConfig while running: %v", err)
	}
	if queued, _ := res.(map[string]any)["queued"].(bool); !queued {
		t.Fatalf("expected queued=true while running, got %v", res)
	}
	meta := waitFor(t, events, protocol.EventAgentMeta, func(p any) bool {
		m := p.(MetaEvent)
		return m.PendingPermission != nil && m.PendingPermission.Value == "auto"
	}).(MetaEvent)
	if meta.CurrentMode != "ask" {
		t.Fatalf("current mode changed prematurely to %q", meta.CurrentMode)
	}

	// Queue follow-up turn 2 behind turn 1.
	if _, err := service.Queue(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-q", "action": "add", "text": "turn two",
	})); err != nil {
		t.Fatal(err)
	}

	// Approve turn 1: turn 1 finishes -> mode switches to "auto" -> turn 2 starts.
	if _, err := service.Approve(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-q", "request_id": req1.RequestID, "option_id": "allow",
	})); err != nil {
		t.Fatal(err)
	}

	// Wait for mode switch to settle and turn 2's user entry to appear.
	settled := waitFor(t, events, protocol.EventAgentMeta, func(p any) bool {
		m := p.(MetaEvent)
		return m.CurrentMode == "auto" && m.PendingPermission == nil
	}).(MetaEvent)
	if settled.CurrentMode != "auto" {
		t.Fatalf("settled mode = %q, want auto", settled.CurrentMode)
	}
	waitFor(t, events, protocol.EventAgentEntry, func(p any) bool {
		e := p.(EntryEvent)
		return e.Entry.Kind == acp.EntryUser && e.Entry.Text == "turn two"
	})

	// Finish turn 2 so the log captures both prompts and the mode switch in order.
	req2 := waitFor(t, events, protocol.EventAgentRequest, func(p any) bool {
		return p.(RequestEvent).RequestID != req1.RequestID
	}).(RequestEvent)
	_, _ = service.Approve(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-q", "request_id": req2.RequestID, "option_id": "allow",
	}))
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	wantOrder := []string{"session/prompt", "session/set_mode:auto", "session/prompt"}
	if strings.Join(lines, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("RPC order = %v, want %v", lines, wantOrder)
	}
}

// TestPermissionSteerInterruptsAndAppliesImmediately verifies that "apply_now"
// cancels the active turn and switches permissions immediately.
func TestPermissionSteerInterruptsAndAppliesImmediately(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()

	logPath := filepath.Join(t.TempDir(), "acp.log")
	startFakeWithModes(t, service, events, "tab-perm-steer", logPath, nil, "")

	if _, err := service.Prompt(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-steer", "text": "long turn",
	})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true })

	// Queue permission switch, then click "interrupt & apply" (apply_now).
	if _, err := service.SetConfig(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-steer", "config_id": "mode", "value": "auto",
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := service.PendingPerm(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-steer", "action": "apply_now",
	})); err != nil {
		t.Fatalf("PendingPerm(apply_now): %v", err)
	}

	settled := waitFor(t, events, protocol.EventAgentMeta, func(p any) bool {
		m := p.(MetaEvent)
		return m.CurrentMode == "auto" && m.PendingPermission == nil
	}).(MetaEvent)
	if settled.CurrentMode != "auto" {
		t.Fatalf("mode = %q, want auto", settled.CurrentMode)
	}
}

// TestPermissionCancelClearsPending verifies cancelling a queued permission
// switch drops it so turn completion leaves the active mode untouched.
func TestPermissionCancelClearsPending(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()

	logPath := filepath.Join(t.TempDir(), "acp.log")
	startFakeWithModes(t, service, events, "tab-perm-cancel", logPath, nil, "")

	if _, err := service.Prompt(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-cancel", "text": "turn",
	})); err != nil {
		t.Fatal(err)
	}
	req1 := waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true }).(RequestEvent)

	_, _ = service.SetConfig(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-cancel", "config_id": "mode", "value": "auto",
	}))
	_, _ = service.PendingPerm(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-cancel", "action": "cancel",
	}))
	waitFor(t, events, protocol.EventAgentMeta, func(p any) bool {
		return p.(MetaEvent).PendingPermission == nil
	})
	_, _ = service.Approve(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-perm-cancel", "request_id": req1.RequestID, "option_id": "allow",
	}))
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})

	raw, _ := os.ReadFile(logPath)
	if strings.Contains(string(raw), "session/set_mode") {
		t.Fatalf("cancelled pending permission still sent set_mode: %s", raw)
	}
}

// TestStartAppliesInitialPermissionBeforeFirstPrompt ensures persisted
// permission preferences are sent before the initial prompt runs.
func TestStartAppliesInitialPermissionBeforeFirstPrompt(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()

	logPath := filepath.Join(t.TempDir(), "acp.log")
	startFakeWithModes(t, service, events, "tab-init-perm", logPath,
		&PendingPermission{Kind: "mode", Value: "auto"}, "hello first")

	req := waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true }).(RequestEvent)
	_, _ = service.Approve(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-init-perm", "request_id": req.RequestID, "option_id": "allow",
	}))
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	wantOrder := []string{"session/set_mode:auto", "session/prompt"}
	if strings.Join(lines, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("RPC order = %v, want %v", lines, wantOrder)
	}
}
