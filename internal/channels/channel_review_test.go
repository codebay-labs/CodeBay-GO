package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
)

func TestChannelWorkspacePrivatePrompts(t *testing.T) {
	h, d, ch, top, m, _ := team(t)
	_, err := h.store.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "private-sample-xyz", Status: MessageDone})
	if err != nil {
		t.Fatal(err)
	}
	ch.Collaboration.DisableSharedChat = true
	if _, err = h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "current", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok {
		t.Fatal("missing turn")
	}
	r := h.ChannelTool(m.Remote, channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID}, channelmcp.Call{Name: "workspace_get"})
	if r.Error != "" || strings.Contains(req.Prompt, "private-sample-xyz") || strings.Contains(r.Text, "private-sample-xyz") || strings.Contains(r.Text, "\"Prompts\"") {
		t.Fatal("shared private history", r.Error)
	}
	sync, _, _, err := h.store.ListTopicMemberSync(top.ID)
	if err != nil || len(sync) != 0 {
		t.Fatal(sync, err)
	}
}

func TestChannelUnreadScopeParity(t *testing.T) {
	h, _, ch, top, m, b := team(t)
	ch.Collaboration.DisableSharedFiles = true
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	for _, msg := range []Message{
		{SenderType: SenderUser, Source: "channel_file", Text: "hidden"},
		{SenderType: SenderMember, SenderID: m.ID, Text: "own"},
		{SenderType: SenderMember, SenderID: b.ID, Text: "visible"},
	} {
		msg.ChannelID, msg.TopicID, msg.Status = ch.ID, top.ID, MessageDone
		if _, err := h.store.AppendMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	sync, _, _, err := h.store.ListTopicMemberSync(top.ID)
	if err != nil || sync[m.ID].UnreadCount != 1 || sync[b.ID].UnreadCount != 1 {
		t.Fatal(sync, err)
	}
	ticket := channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, m.ID)}
	res := h.ChannelTool(m.Remote, ticket, channelmcp.Call{Name: "channel_messages", Args: channelmcp.Args{Mode: "unread"}})
	var data struct {
		Scope  MessageScope
		Events []sharedEvent
	}
	if err := json.Unmarshal([]byte(res.Text), &data); err != nil {
		t.Fatal(err, res.Error)
	}
	if len(data.Events) != 1 || data.Events[0].Text != "visible" || data.Scope.UnreadRemaining != 0 {
		t.Fatal(data)
	}
	scope, err := h.store.messageScope(top.ID, m.ID, ch.Collaboration, 0, 0)
	if err != nil || scope.UnreadRemaining != sync[m.ID].UnreadCount {
		t.Fatal(scope, err)
	}

}

func TestChannelTaskOutcome(t *testing.T) {
	for _, tc := range []struct {
		turn WorkTurn
		want string
	}{
		{WorkTurn{Action: "member_ask", Requests: []Request{{Member: "qa"}}}, "等待响应"},
		{WorkTurn{Action: "verify_report", Verdict: "blocked"}, "阻塞"},
		{WorkTurn{Summary: "checking"}, "已回复"},
		{WorkTurn{Action: "task_complete"}, "完成"},
		{WorkTurn{Action: "verify_report", Verdict: "fail"}, "失败"},
		{WorkTurn{Action: "verify_report", Verdict: "pass"}, "完成"},
	} {
		r := tc.turn
		r.ID = 2
		r.Root = 1
		r.Status = MessageDone
		w := Workspace{Turns: []WorkTurn{r}}
		if got := w.TaskRelations()[0].Status; got != tc.want {
			t.Errorf("%+v got %q want %q", r, got, tc.want)
		}
	}
	w := Workspace{Goal: "Check build", Running: 1, Turns: []WorkTurn{{ID: 2, Root: 1, Status: MessageStreaming, Author: "Mac", Task: "compile"}}}
	text := w.LocalizedSummary(Topic{}, func(_, en string) string { return en }).FormatText()
	if !strings.Contains(text, "Running") || !strings.Contains(text, "Next steps") || strings.Contains(text, "执行中") {
		t.Fatal(text)
	}
}

func TestChannelQuoteScope(t *testing.T) {
	h, d, ch, top, m, _ := team(t)
	origin, err := h.store.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "@qa previous", Status: MessageDone})
	if err != nil {
		t.Fatal(err)
	}
	other, err := h.store.CreateTopic(Topic{ChannelID: ch.ID, Title: "other"})
	if err != nil {
		t.Fatal(err)
	}
	send := func(id string) (Message, error) {
		return h.SendUserReply(context.Background(), ch.ID, id, "response", []string{m.ID}, nil, false, origin.ID)
	}
	if _, err = send(other.ID); err == nil {
		t.Fatal("cross-topic quote accepted")
	}
	reply, err := send(top.ID)
	if err != nil || reply.TriggerID != origin.ID || len(reply.Mentions) != 1 {
		t.Fatal(err, reply)
	}
	r, ok := d.pop()
	if !ok || !strings.Contains(r.Prompt, fmt.Sprintf("[Reply to #%d]", origin.ID)) || r.Member.ID != m.ID {
		t.Fatal("missing citation")
	}
	// Cancelled, failed and still-streaming cards are visible in the timeline
	// and can be quoted; only missing/archived targets are rejected.
	for _, status := range []MessageStatus{MessageCancelled, MessageError, MessageStreaming} {
		target, err := h.store.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, SenderID: m.ID, SenderName: m.Label(), Text: "target", Status: status})
		if err != nil {
			t.Fatal(err)
		}
		reply, err := h.SendUserReply(context.Background(), ch.ID, top.ID, "follow-up", []string{m.ID}, nil, false, target.ID)
		if err != nil {
			t.Fatalf("quote %s: %v", status, err)
		}
		if reply.TriggerID != target.ID {
			t.Fatalf("quote %s: trigger=%d want %d", status, reply.TriggerID, target.ID)
		}
		d.pop()
	}
	_, err = h.SendUserReply(context.Background(), ch.ID, top.ID, "missing", []string{m.ID}, nil, false, 999999)
	if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "引用") {
		t.Fatalf("missing quote error = %v, want quote-specific error", err)
	}
}

func TestChannelTaskParallelOutcomes(t *testing.T) {
	w := Workspace{Turns: []WorkTurn{
		{ID: 2, Root: 1, Action: "member_assign", Status: MessageDone, Requests: []Request{{Member: "a"}}},
		{ID: 3, Root: 1, Action: "member_assign", Status: MessageDone, Requests: []Request{{Member: "b"}}},
		{ID: 4, Root: 1, Trigger: 2, Member: "a", Action: "task_complete", Status: MessageDone},
	}}
	check := func(want string) {
		t.Helper()
		if got := w.TaskRelations()[0].Status; got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	check("等待响应")
	w.Turns = append(w.Turns, WorkTurn{ID: 5, Root: 1, Trigger: 3, Member: "b", Action: "task_update", Status: MessageDone})
	check("进行中")
	w.Turns = append(w.Turns, WorkTurn{ID: 6, Root: 1, Trigger: 3, Member: "b", Action: "task_complete", Status: MessageDone})
	check("完成")
}
