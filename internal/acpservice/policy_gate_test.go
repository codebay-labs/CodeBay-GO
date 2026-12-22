package acpservice

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// startWithPolicy opens a session carrying one channel prohibition.
func startWithPolicy(t *testing.T, service *Service, events <-chan emitted, id string, rules []policy.Rule) {
	t.Helper()
	params, err := json.Marshal(map[string]any{
		"id": id, "agent": "deepSeek", "cwd": os.TempDir(),
		"argv":        []string{os.Args[0]},
		"env":         append(os.Environ(), "CODEBAY_FAKE_ACP=1"),
		"policies":    rules,
		"policy_host": "",
		// Auto-approve is on purpose: a prohibition must outrank it, or the
		// switch that makes a member convenient would also make it unstoppable.
		"auto_approve": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Start(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})
}

// A member with auto-approve on must still be refused: the rule is a person's
// decision, not a permission prompt the switch can wave through.
func TestPolicyOutranksAutoApprove(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	startWithPolicy(t, service, events, "tab-policy", []policy.Rule{{
		Remote: "", Deny: policy.CapExec, Why: "只读成员", Reroute: "Mac",
	}})

	if _, err := service.Prompt(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-policy", "text": "run the tests",
	})); err != nil {
		t.Fatal(err)
	}
	hit := waitFor(t, events, protocol.EventAgentPolicy, func(any) bool { return true }).(PolicyEvent)
	if hit.Rule.Deny != policy.CapExec || hit.Rule.Reroute != "Mac" {
		t.Fatalf("refusal lost the rule's reason and reroute: %+v", hit)
	}
	// The fake asks before running, so this refusal came before execution.
	if hit.Stopped {
		t.Fatal("a call that asked for permission should be refused, not cut off")
	}
}

// An agent that never asks cannot be refused in advance; the watchdog must cut
// the turn off instead of letting the command run to completion.
func TestPolicyWatchdogStopsAnUnaskedCall(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	startWithPolicy(t, service, events, "tab-watch", []policy.Rule{{
		Remote: "", Deny: policy.CapExec, Why: "只读成员",
	}})
	// The fake's own modes make it govern permissions itself, so no request is
	// sent for the tool call it reports.
	t.Setenv("CODEBAY_FAKE_ACP_MODES", "1")

	sess := service.session("tab-watch")
	service.onUpdate(sess, mustUpdate(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "t-watch",
		"title": "go build ./...", "kind": "execute", "status": "pending",
	}))
	hit := waitFor(t, events, protocol.EventAgentPolicy, func(any) bool { return true }).(PolicyEvent)
	if !hit.Stopped {
		t.Fatalf("an unasked forbidden call must be reported as stopped: %+v", hit)
	}
	if hit.ToolCallID != "t-watch" {
		t.Fatalf("wrong call reported: %+v", hit)
	}
	service.onUpdate(sess, mustUpdate(t, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "t-watch", "status": "failed",
		"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Error: tool call aborted before dispatch"}}},
	}))
	e := waitFor(t, events, protocol.EventAgentEntry, func(v any) bool { tool := v.(EntryEvent).Entry.Tool; return tool != nil && tool.Status == "failed" }).(EntryEvent)
	if !strings.Contains(e.Entry.Tool.Output, "只读成员") {
		t.Errorf("missing reason: %s", e.Entry.Tool.Output)
	}

}

// A rule written for another machine must not follow the member here.
func TestPolicyIsScopedToItsMachine(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	startWithPolicy(t, service, events, "tab-other", []policy.Rule{{
		Remote: "vm121", Deny: policy.CapExec,
	}})
	sess := service.session("tab-other")
	if rule := service.policyRefusal(sess, toolCallOf("go build")); rule != nil {
		t.Fatalf("another host's rule was applied here: %+v", rule)
	}
}

// Replaying a transcript is history: a forbidden command in the past must not
// abort the session being reopened.
func TestPolicyWatchdogIgnoresReplay(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	startWithPolicy(t, service, events, "tab-replay", []policy.Rule{{
		Remote: "", Deny: policy.CapExec,
	}})
	sess := service.session("tab-replay")
	sess.mu.Lock()
	sess.replaying = true
	sess.mu.Unlock()
	service.onUpdate(sess, mustUpdate(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "t-old",
		"title": "go build ./...", "kind": "execute", "status": "completed",
	}))
	select {
	case ev := <-events:
		if ev.kind == protocol.EventAgentPolicy {
			t.Fatal("a replayed tool call was treated as a live violation")
		}
	default:
	}
}

func toolCallOf(title string) acp.ToolCall {
	return acp.ToolCall{Title: title, Kind: "execute"}
}

func mustUpdate(t *testing.T, m map[string]any) acp.Update {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var u acp.Update
	if err := json.Unmarshal(raw, &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestTurnPoliciesApplySingleTurnAndClear(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	startWithPolicy(t, service, events, "tab-turn-ro", nil)

	turnRules := []policy.Rule{{Remote: "", Deny: policy.CapWrite, Why: "本轮只读"}}
	if _, err := service.Prompt(context.Background(), mustJSON(t, map[string]any{
		"id":            "tab-turn-ro",
		"text":          "inspect only",
		"turn_policies": turnRules,
	})); err != nil {
		t.Fatal(err)
	}
	sess := service.session("tab-turn-ro")
	editCall := acp.ToolCall{Title: "edit main.go", Kind: "edit"}
	if rule := service.policyRefusal(sess, editCall); rule == nil || rule.Deny != policy.CapWrite {
		t.Fatalf("expected turn read-only policy to block edit, got %+v", rule)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})
	if rule := service.policyRefusal(sess, editCall); rule != nil {
		t.Fatalf("turn policy leaked past end of turn: %+v", rule)
	}
}
