package channels

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
)

func TestDispatchFailureReturnsToCaller(t *testing.T) {
	for _, mode := range []string{"assign_review", "assign", "ask", "followup", "busy", "paused", "quota", "cancelled", "limit"} {
		t.Run(mode, func(t *testing.T) {
			h, d, ch, top, a, b := team(t)
			ctx := context.Background()
			h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "检查", []string{a.ID}, nil)
			first, _ := d.pop()
			kind := mode
			if mode == "busy" || mode == "paused" || mode == "quota" || mode == "cancelled" || mode == "limit" {
				kind = "assign_review"
			}
			res := h.ChannelTool("", channelmcp.Ticket{ID: first.SessionKey, Turn: first.MessageID}, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Mode: kind, Target: b.Handle, Text: "检查构建", Immediate: true}})
			if res.Error != "" {
				t.Fatal(res.Error)
			}
			req, ok := d.pop()
			if !ok || req.Member.ID != b.ID {
				t.Fatal("missing downstream turn")
			}
			finish := func() { h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "已安排") }
			if mode != "busy" {
				finish()
			}
			if mode == "paused" {
				h.mu.Lock()
				h.paused[top.ID] = true
				h.mu.Unlock()
			}
			if mode == "limit" {
				if err := h.store.SetStopMode(top.ID, "once"); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "cancelled" {
				h.mu.Lock()
				h.live[req.SessionKey].interrupting = true
				h.mu.Unlock()
			}
			reason := "acp: Invalid params: cwd does not exist on the machine running the agent: private-detail"
			if mode == "quota" {
				reason = "429 insufficient_quota private-detail"
			}
			h.FailAttempt(ch.ID, top.ID, b.ID, req.Attempt, reason)
			h.FailAttempt(ch.ID, top.ID, b.ID, req.Attempt, reason)
			if mode == "busy" {
				if _, ok := d.pop(); ok {
					t.Fatal("interrupted caller")
				}
				finish()
			}
			reply, ok := d.pop()
			if mode == "paused" || mode == "cancelled" || mode == "limit" {
				if ok {
					t.Fatal("paused relay")
				}
				return
			}
			if !ok || reply.Member.ID != a.ID || !strings.Contains(reply.Prompt, "Assignment failed") || strings.Contains(reply.Prompt, "private-detail") {
				t.Fatalf("missing or unsafe failure callback: %v %s", ok, reply.Prompt)
			}
			if mode != "quota" && !strings.Contains(reply.Prompt, "working directory missing") {
				t.Fatal("missing cause")
			}
			h.FailAttempt(ch.ID, top.ID, a.ID, reply.Attempt, "driver unavailable")
			if _, ok := d.pop(); ok {
				t.Fatal("duplicate callback or loop")
			}
		})
	}
}

type dispatchStartupFailure struct {
	*fakeDriver
	target string
}

func (d dispatchStartupFailure) SendTurn(ctx context.Context, req TurnRequest) error {
	if req.Member.ID == d.target {
		return errors.New("acp: Invalid params: `cwd` does not exist on the machine running the agent")
	}
	return d.fakeDriver.SendTurn(ctx, req)
}

func TestDispatchFailureBeforeAgentSession(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	h.driver = dispatchStartupFailure{d, b.ID}
	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "检查", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	first, _ := d.pop()
	res := h.ChannelTool("", channelmcp.Ticket{ID: first.SessionKey, Turn: first.MessageID}, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Mode: "assign_review", Target: b.Handle, Text: "检查工作目录"}})
	if res.Error != "" {
		t.Fatal(res.Error)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "已安排")
	reply, ok := d.pop()
	if !ok || reply.Member.ID != a.ID || !strings.Contains(reply.Prompt, "working directory missing") {
		t.Fatalf("missing startup feedback: %s", reply.Prompt)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "已收到故障")
	if _, ok := d.pop(); ok {
		t.Fatal("unexpected new turn")
	}
}
