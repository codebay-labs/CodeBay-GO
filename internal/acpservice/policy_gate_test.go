package acpservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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

func TestDesignFilePermissionsAndWatchdog(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	rules := []policy.Rule{{Remote: "test-host", Deny: policy.CapWrite, DesignOnly: true}, {Remote: "test-host", Deny: policy.CapExec, DesignOnly: true}}
	sess := &Session{cwd: root, policyHost: "test-host", policies: rules, autoApprove: true, policyHits: map[string]string{}, mcpAttached: true, id: "chan:c:t:design-fixture", project: "ch:c", status: StatusRunning, timeline: acp.NewTimeline()}
	events := make(chan emitted, 128)
	svc := newFakeService(events)
	opts := []acp.PermissionOption{{OptionID: "yes", Kind: "allow_once"}, {OptionID: "no", Kind: "reject_once"}}
	good := acp.ToolCall{ToolCallID: "good", Title: "File", Kind: "edit", Locations: []acp.ToolLocation{{Path: filepath.Join(root, "sample-repo/.docs/shared/task/demo/index.html")}}, RawInput: json.RawMessage(`{"file_path":"sample-repo/.docs/shared/task/demo/index.html"}`)}
	if opt, ok := svc.onPermission(context.Background(), sess, acp.PermissionRequest{ToolCall: good, Options: opts}); !ok || opt != "yes" {
		t.Fatalf("valid design file rejected: %q %v", opt, ok)
	}
	bad := acp.ToolCall{ToolCallID: "bad", Title: "File", Kind: "edit", Locations: []acp.ToolLocation{{Path: filepath.Join(root, "src/main.js")}}}
	if opt, ok := svc.onPermission(context.Background(), sess, acp.PermissionRequest{ToolCall: bad, Options: opts}); !ok || opt != "no" {
		t.Fatalf("business file approved: %q %v", opt, ok)
	}
	cmd := acp.ToolCall{Title: "Terminal", Kind: "execute", RawInput: json.RawMessage(`{"command":"python3 -c write()"}`)}
	if rule := svc.policyRefusal(sess, cmd); rule == nil {
		t.Fatal("terminal script bypassed design rule")
	}
	report := acp.ToolCall{Title: "mcp__codebay-channel__task_report", Kind: "other", RawInput: json.RawMessage(`{"id":42,"status":"complete","text":"prototype ready"}`)}
	report.Kind = "execute"
	if rule := svc.policyRefusal(sess, report); rule != nil {
		t.Fatalf("channel handoff blocked: %+v", rule)
	}
	if rule := checkToolPolicy(rules, "test-host", root, good, false); rule != nil {
		t.Fatalf("watchdog gate rejected same valid path: %+v", rule)
	}
	// The real unasked-tool watchdog must not cancel a valid prototype.
	svc.onUpdate(sess, mustUpdate(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "watch-design", "title": "File", "kind": "edit", "status": "pending", "locations": []map[string]string{{"path": "sample-repo/.docs/shared/task/demo/index.html"}}}))
	if _, hit := sess.policyHits["watch-design"]; hit {
		t.Fatal("watchdog refused valid prototype")
	}
	svc.onUpdate(sess, mustUpdate(t, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "watch-design", "locations": []map[string]string{{"path": "sample-repo/src/main.go"}}}))
	if _, hit := sess.policyHits["watch-design"]; !hit {
		t.Fatal("watchdog missed second forbidden path in tool update")
	}
	// Enabling automatic approval uses the same scoped gate for pending File calls.
	svc.sessions[sess.id] = sess
	validPending := &pendingPermission{request: acp.PermissionRequest{ToolCall: good, Options: opts}, answer: make(chan string, 1)}
	sess.requests = []*pendingPermission{validPending}
	if _, err := svc.SetAutoApprove(context.Background(), mustJSON(t, AutoApproveParams{ID: sess.id, Enabled: true})); err != nil {
		t.Fatal(err)
	}
	if got := <-validPending.answer; got != "yes" {
		t.Fatalf("pending valid File approval = %q", got)
	}
	sess.turnPolicies = []policy.Rule{{Remote: "test-host", Deny: policy.CapWrite, Why: "turn read only"}}
	blockedPending := &pendingPermission{request: acp.PermissionRequest{ToolCall: good, Options: opts}, answer: make(chan string, 1)}
	sess.requests = []*pendingPermission{blockedPending}
	if _, err := svc.SetAutoApprove(context.Background(), mustJSON(t, AutoApproveParams{ID: sess.id, Enabled: true})); err != nil {
		t.Fatal(err)
	}
	if got := <-blockedPending.answer; got != "" {
		t.Fatalf("pending turn denial bypassed: %q", got)
	}
	if rule := svc.policyRefusal(sess, good); rule == nil || rule.Why != "turn read only" {
		t.Fatalf("turn prohibition lost: %+v", rule)
	}
}

func TestCoordinatorPolicyAllowsOnlyTrustedCollaboration(t *testing.T) {
	var rules []policy.Rule
	for _, cap := range policy.Capabilities {
		rules = append(rules, policy.Rule{Remote: "vm", Deny: cap, CoordinatorOnly: true})
	}
	sess := &Session{policyHost: "vm", turnPolicies: rules, mcpAttached: true, autoApprove: true}
	svc := &Service{}
	for _, name := range []string{"member_dispatch", "task_report", "channel_messages", "workspace_get"} {
		call := acp.ToolCall{Title: "mcp__codebay-channel__" + name, Kind: "other", RawInput: json.RawMessage(`{"text":"run go test and edit main.go"}`)}
		if got := svc.policyRefusal(sess, call); got != nil {
			t.Fatalf("collaboration %s blocked: %+v", name, got)
		}
	}
	for _, call := range []acp.ToolCall{
		{Title: "shell", Kind: "execute", RawInput: json.RawMessage(`{"command":"go test ./..."}`)},
		{Title: "Edit", Kind: "edit", RawInput: json.RawMessage(`{"path":"main.go"}`)},
		{Title: "mcp__codebay-channel__member_dispatch", Kind: "execute", RawInput: json.RawMessage(`{"command":"go test ./..."}`)},
	} {
		if got := svc.policyRefusal(sess, call); got == nil {
			t.Fatalf("execution allowed: %+v", call)
		}
	}
	call := acp.ToolCall{Title: "mcp__codebay-channel__member_dispatch", Kind: "other", RawInput: json.RawMessage(`{"text":"assign"}`)}
	sess.mcpAttached = false
	if svc.policyRefusal(sess, call) == nil {
		t.Fatal("unattached MCP spoof allowed")
	}
	sess.mcpAttached = true
	sess.policies = []policy.Rule{{Remote: "vm", Deny: policy.CapExec}}
	if svc.policyRefusal(sess, call) == nil {
		t.Fatal("explicit channel prohibition bypassed")
	}
}
