package channelsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

func TestDaemonSideQueryRPC(t *testing.T) {
	svc, err := New(Options{DBPath: filepath.Join(t.TempDir(), "channels")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ch, err := svc.store.CreateChannel(channels.Channel{Name: "研发", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	m, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "claudeCode", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	r := sidequery.Request{RequestID: "rpc", Kind: "progress", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID}
	body, _ := json.Marshal(r)
	if _, err := svc.sideStart(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		raw, err := svc.sidePoll(context.Background(), body)
		if err != nil {
			t.Fatal(err)
		}
		status := raw.(sidequery.JobStatus)
		if status.Done {
			if status.Error != "" || len(status.Result.Members) != 1 || status.Result.Members[0].MemberID != m.ID {
				t.Fatalf("%+v", status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("query failed to complete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := svc.sideCancel(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	// Old applications may still know the RPC but cannot start a side question.
	r.RequestID, r.Kind, r.Question = "retired", "btw", "why?"
	retired, _ := json.Marshal(r)
	if _, err := svc.sideStart(context.Background(), retired); err == nil || !strings.Contains(err.Error(), protocol.CodeMethodNotFound) {
		t.Fatalf("retired RPC admitted: %v", err)
	}
	msgs, _ := svc.store.ListTopicMessages(top.ID, 0)
	if len(msgs) != 0 {
		t.Fatalf("query sent messages: %+v", msgs)
	}
}

type noopRemoteBridge struct{}

func (noopRemoteBridge) SendTurn(context.Context, channels.TurnRequest) error { return nil }
func (noopRemoteBridge) CancelMember(string, string)                          {}
func (noopRemoteBridge) CloseMember(string, string)                           {}
func (noopRemoteBridge) EnsureWorktree(context.Context, string, string, string, string) (string, string, string, error) {
	return "", "", "", nil
}
func (noopRemoteBridge) RemoveWorktree(context.Context, string, string, string, bool) error {
	return nil
}

func TestDaemonSideQueryForwardsPlanAndThought(t *testing.T) {
	svc, err := New(Options{DBPath: filepath.Join(t.TempDir(), "channels")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.driver.setRemote(noopRemoteBridge{})
	ch, err := svc.store.CreateChannel(channels.Channel{Name: "研发", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	m, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "claudeCode", Remote: "mac", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := svc.hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "实现新功能", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	sessionID := channels.SessionKey(ch.ID, top.ID, m.ID)
	rt := svc.hub.SideRuntime(ch.ID, top.ID, m.ID)
	drv := svc.driver

	// Simulate turn 2+ where EntryPlan sits at index 0 (< turnBase 2).
	drv.OnAgentEvent(protocol.EventAgentEntry, acpservice.EntryEvent{
		ChannelAttempt: rt.Attempt, ID: sessionID, Index: 0,
		Entry: acp.Entry{Kind: acp.EntryPlan, Plan: []acp.PlanItem{
			{Content: "梳理接口", Status: "completed"},
			{Content: "编写测试", Status: "in_progress"},
		}},
	})
	drv.OnAgentEvent(protocol.EventAgentEntry, acpservice.EntryEvent{
		ChannelAttempt: rt.Attempt, ID: sessionID, Index: 2,
		Entry: acp.Entry{Kind: acp.EntryUser, Text: "实现新功能"},
	})
	drv.OnAgentEvent(protocol.EventAgentEntry, acpservice.EntryEvent{
		ChannelAttempt: rt.Attempt, ID: sessionID, Index: 3,
		Entry: acp.Entry{Kind: acp.EntryThought, Text: "先检查"},
	})
	drv.OnAgentEvent(protocol.EventAgentAppend, acpservice.AppendEvent{
		ChannelAttempt: rt.Attempt, ID: sessionID, Index: 3,
		Text: "边界条件",
	})
	// Re-update plan at index 0 (< turnBase 3) and confirm it is still forwarded.
	drv.OnAgentEvent(protocol.EventAgentEntry, acpservice.EntryEvent{
		ChannelAttempt: rt.Attempt, ID: sessionID, Index: 0,
		Entry: acp.Entry{Kind: acp.EntryPlan, Plan: []acp.PlanItem{
			{Content: "梳理接口", Status: "completed"},
			{Content: "编写测试", Status: "completed"},
			{Content: "运行校验", Status: "in_progress"},
		}},
	})

	r := sidequery.Request{RequestID: "rpc-plan", Kind: "progress", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID}
	body, _ := json.Marshal(r)
	if _, err := svc.sideStart(ctx, body); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		raw, err := svc.sidePoll(ctx, body)
		if err != nil {
			t.Fatal(err)
		}
		status := raw.(sidequery.JobStatus)
		if status.Done {
			if status.Error != "" || len(status.Result.Members) != 1 {
				t.Fatalf("%+v", status)
			}
			got := status.Result.Members[0]
			if len(got.Plan) != 3 || got.Plan[2].Content != "运行校验" || got.Plan[2].Status != "in_progress" {
				t.Fatalf("plan not forwarded: %+v", got.Plan)
			}
			if got.Thought != "先检查边界条件" {
				t.Fatalf("thought not forwarded: %q", got.Thought)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("query failed to complete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	svc.hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成")
}
