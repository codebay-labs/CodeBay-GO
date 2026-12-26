package acpservice

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestChannelAutoApproveWithNativeModes(t *testing.T) {
	events := make(chan emitted, 128)
	service := newFakeService(events)
	sess := &Session{id: "chan:c:t:m", project: "ch:c", status: StatusRunning, modes: []acp.ModeOption{{ID: "ask"}}, currentMode: "ask", pendingPerm: &PendingPermission{Kind: "mode", Value: "plan"}}
	service.sessions[sess.id] = sess
	req := acp.PermissionRequest{Options: []acp.PermissionOption{{Kind: "allow_always", OptionID: "always"}, {Kind: "allow_once", OptionID: "once"}}}
	set := func(enabled bool) {
		t.Helper()
		if _, err := service.SetAutoApprove(context.Background(), mustJSON(t, AutoApproveParams{ID: sess.id, Enabled: enabled})); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan string, 1)
	go func() { v, _ := service.onPermission(ctx, sess, req); result <- v }()
	waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true })
	set(true)
	if got := <-result; got != "once" {
		t.Fatalf("pending allow = %q", got)
	}
	if v, ok := service.onPermission(ctx, sess, req); !ok || v != "once" {
		t.Fatalf("future allow = %q, %v", v, ok)
	}
	if sess.pendingPerm == nil || sess.pendingPerm.Value != "plan" {
		t.Fatal("mode change lost")
	}
	sess.policies = []policy.Rule{{Deny: policy.CapExec, Why: "read only"}}
	req.ToolCall = toolCallOf("go build")
	if _, ok := service.onPermission(ctx, sess, req); ok {
		t.Fatal("channel rule ignored")
	}
	sess.policies = nil
	req.Options = req.Options[:1]
	go func() { v, _ := service.onPermission(ctx, sess, req); result <- v }()
	waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true })
	set(true)
	set(false)
	sess.mu.Lock()
	auto, pending := sess.autoApprove, len(sess.requests)
	sess.mu.Unlock()
	if auto || pending != 1 {
		t.Fatalf("auto=%v pending=%d", auto, pending)
	}
	cancel()
	if got := <-result; got != "" {
		t.Fatalf("standing permission granted: %q", got)
	}
}

func TestChannelReusedSessionHonorsAutoApprove(t *testing.T) {
	events := make(chan emitted, 256)
	s := newFakeService(events)
	defer s.CloseAll()
	id := "chan:c:t:m"
	start := StartParams{ID: id, ProjectID: "ch:c", Agent: "claudeCode", Cwd: t.TempDir(), Argv: []string{os.Args[0], "-test.run=^TestFakeACPHelper$"}, Env: []string{"CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_ACP_MODES=1"}, InitialPerm: &PendingPermission{Kind: "mode", Value: "auto"}}
	if _, err := s.Start(context.Background(), mustJSON(t, start)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentMeta, func(v any) bool { return v.(MetaEvent).CurrentMode == "auto" })
	prompt := func(enabled bool) {
		t.Helper()
		if _, err := s.Prompt(context.Background(), mustJSON(t, PromptParams{ID: id, Text: "test", MemberAutoApprove: &enabled})); err != nil {
			t.Fatal(err)
		}
	}
	prompt(true)
	waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusReady })
	prompt(false)
	req := waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true }).(RequestEvent)
	if _, err := s.Approve(context.Background(), mustJSON(t, ApproveParams{ID: id, RequestID: req.RequestID, OptionID: "allow"})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusReady })
}

func TestChannelMCPRouterOwnership(t *testing.T) {
	s := newFakeService(make(chan emitted, 128))
	defer s.CloseAll()
	for _, owned := range []bool{false, true} {
		id := "chan:c:t:rpc"
		if owned {
			id = "chan:c:t:owner"
		}
		p := StartParams{ID: id, ProjectID: "ch:c", ChannelTurn: 1, Agent: "claudeCode", Cwd: t.TempDir(), Argv: []string{os.Args[0], "-test.run=^TestFakeACPHelper$"}, Env: []string{"CODEBAY_FAKE_ACP=1"}}
		var err error
		if owned {
			err = s.StartOwnedChannel(p)
		} else {
			_, err = s.Start(context.Background(), mustJSON(t, p))
		}
		if err != nil {
			t.Fatal(err)
		}
		sess := s.session(id)
		if sess == nil || sess.ownsChannel != owned {
			t.Fatalf("unexpected ownership for %s", id)
		}
		prompt := PromptParams{ID: id, ChannelTurn: 2, Text: "must not run"}
		if owned {
			_, err = s.Prompt(context.Background(), mustJSON(t, prompt))
		} else {
			err = s.PromptOwnedChannel(prompt)
		}
		if e, ok := err.(*protocol.Error); !ok || e.Code != protocol.CodeBusy {
			t.Fatalf("cross-router prompt: %v", err)
		}
	}
}

func TestChannelBuiltInMCPAutoApprove(t *testing.T) {
	events := make(chan emitted, 64)
	service := newFakeService(events)
	opts := []acp.PermissionOption{
		{Kind: "allow_always", OptionID: "always"},
		{Kind: "allow_once", OptionID: "once"},
		{Kind: "reject_once", OptionID: "deny"},
	}

	sess := &Session{
		id: "chan:c:t:m", project: "ch:c", status: StatusRunning,
		mcpAttached: true, autoApprove: false,
	}
	service.sessions[sess.id] = sess

	// Allowed built-in tool titles across ACP engines must auto-approve with allow_once.
	for _, title := range []string{
		"MCP Tool channel_search",
		"MCP Tool artifact_publish",
		"mcp:workspace_get",
		"codebay-channel: task_report",
		"codebay-channel/artifact_read",
		"codebay-channel.member_dispatch",
		"codebay-channel member_list",
		"mcp__codebay-channel__channel_messages",
		"mcp__codebay_channel__artifact_read",
		"channel_search",
		"artifact_publish",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		got, ok := service.onPermission(ctx, sess, acp.PermissionRequest{
			ToolCall: acp.ToolCall{Title: title, Kind: "execute"},
			Options:  opts,
		})
		cancel()
		if !ok || got != "once" {
			t.Fatalf("expected built-in MCP tool %q to auto-approve once, got (%q, %v)", title, got, ok)
		}
	}

	// Hard channel policies still outrank built-in MCP auto-approval.
	sess.policies = []policy.Rule{{Deny: policy.CapExec, Why: "read only"}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	got, ok := service.onPermission(ctx, sess, acp.PermissionRequest{
		ToolCall: acp.ToolCall{Title: "MCP Tool artifact_publish", Kind: "execute"},
		Options:  opts,
	})
	cancel()
	if !ok || got != "deny" {
		t.Fatalf("expected policy to deny built-in MCP tool, got (%q, %v)", got, ok)
	}
	sess.policies = nil

	// Non-channel commands, bare "verify", or spoofed suffixes must NOT auto-approve.
	for _, title := range []string{
		"bash",
		"go build ./...",
		"verify",
		"MCP Tool channel_search && rm -rf /",
		"MCP Tool external_unknown_tool",
		"codebay-channel: unknown_tool",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		got, ok := service.onPermission(ctx, sess, acp.PermissionRequest{
			ToolCall: acp.ToolCall{Title: title, Kind: "execute"},
			Options:  opts,
		})
		cancel()
		if ok || got != "" {
			t.Fatalf("expected non-built-in tool %q to require approval, got (%q, %v)", title, got, ok)
		}
	}

	// Without mcpAttached, even matching titles require approval.
	sess.mcpAttached = false
	ctx, cancel = context.WithTimeout(context.Background(), 40*time.Millisecond)
	if got, ok := service.onPermission(ctx, sess, acp.PermissionRequest{
		ToolCall: acp.ToolCall{Title: "MCP Tool channel_search", Kind: "execute"},
		Options:  opts,
	}); ok || got != "" {
		t.Fatalf("expected mcpAttached=false to require approval, got (%q, %v)", got, ok)
	}
	cancel()

	// Non-channel sessions must NOT auto-approve built-in channel tool titles.
	plain := &Session{id: "tab:1", project: "proj:1", status: StatusRunning, mcpAttached: true, autoApprove: false}
	ctx, cancel = context.WithTimeout(context.Background(), 40*time.Millisecond)
	if got, ok := service.onPermission(ctx, plain, acp.PermissionRequest{
		ToolCall: acp.ToolCall{Title: "MCP Tool channel_search", Kind: "execute"},
		Options:  opts,
	}); ok || got != "" {
		t.Fatalf("expected non-channel session to require approval, got (%q, %v)", got, ok)
	}
	cancel()
}
