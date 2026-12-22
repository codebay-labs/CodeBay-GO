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
