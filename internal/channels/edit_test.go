package channels

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestEditAndRerunTopic(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	first, _ := h.SendUserMessage(ctx, c.ID, top.ID, "第一步需求")
	d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "第一步已完成")
	other, _ := h.store.CreateTopic(Topic{ChannelID: c.ID, Title: "另一个话题"})
	images := []acp.Image{{MimeType: "image/png", Data: "AQID"}}
	pivot, err := h.SendUserReply(ctx, c.ID, top.ID, "原始要求", nil, images, false, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "错误回答\n[[证据:错误证据]]")
	if err := h.PublishFile(top.ID, "kept.txt", []byte("kept")); err != nil {
		t.Fatal(err)
	}
	_, _ = h.SendUserMessage(ctx, c.ID, top.ID, "后续请求")
	old, _ := d.pop()
	h.OnSessionID(c.ID, top.ID, a.ID, "stale")
	h.OnSessionID(c.ID, other.ID, a.ID, "other")
	_, _ = h.SendUserMessage(ctx, c.ID, top.ID, "已排队")
	_, _ = h.store.AppendMessage(Message{ChannelID: c.ID, TopicID: other.ID, SenderType: SenderUser, Text: "不受影响"})
	edit := EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: pivot.ID, Original: pivot.Text, Text: "@" + a.Handle + " 修正要求"}
	count, last, err := h.store.EditPreview(top.ID, pivot.ID)
	if err != nil || count != 5 {
		t.Fatal("wrong edit preview", count, err)
	}
	edit.ConfirmedThrough = last
	for _, bad := range []EditRequest{
		{ChannelID: c.ID, TopicID: top.ID, MessageID: pivot.ID, Original: pivot.Text, Text: "过时确认", ConfirmedThrough: pivot.ID},
		{ChannelID: c.ID, TopicID: other.ID, MessageID: pivot.ID, Original: pivot.Text, Text: "改"},
		{ChannelID: c.ID, TopicID: top.ID, MessageID: old.MessageID, Text: "改"},
		{ChannelID: c.ID, TopicID: top.ID, MessageID: pivot.ID, Original: "过时", Text: "改"},
		{ChannelID: c.ID, TopicID: top.ID, MessageID: pivot.ID, Original: pivot.Text, Text: " ", Images: []acp.Image{}},
	} {
		if _, err := h.EditAndRerun(ctx, bad); err == nil || !h.IsActiveAttempt(old.SessionKey, old.Attempt) {
			t.Fatal("invalid edit affected active turn", err)
		}
	}
	msg, err := h.EditAndRerun(ctx, edit)
	if err != nil || msg.ID != pivot.ID || msg.Text != edit.Text || msg.TriggerID != first.ID || len(msg.Images) != 1 {
		t.Fatal(msg, err)
	}
	next, ok := d.pop()
	if !ok || !next.ResetSession || next.ResumeSessionID != "" || next.Attempt == old.Attempt || next.Member.ID != a.ID {
		t.Fatal("no fresh run", next)
	}
	h.CompleteAttempt(ctx, c.ID, top.ID, a.ID, old.Attempt, "过期回调", 0, nil)
	if !h.IsActiveAttempt(next.SessionKey, next.Attempt) {
		t.Fatal("late callback replaced new turn")
	}
	for _, want := range []string{"第一步需求", "第一步已完成", "修正要求"} {
		if !strings.Contains(next.Prompt, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, bad := range []string{"原始要求", "错误证据", "错误回答", "已排队", "过期回调", "后续请求"} {
		if strings.Contains(next.Prompt, bad) {
			t.Errorf("stale %s", bad)
		}
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "修正成功")
	if _, ok := d.pop(); ok {
		t.Fatal("discarded queue resumed")
	}
	msgs, err := h.store.ListTopicMessages(top.ID, 0)
	if err != nil || len(msgs) != 4 || msgs[2].Text != edit.Text || msgs[3].Text != "修正成功" {
		t.Fatal(msgs, err)
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil || len(w.Notes) != 0 || len(w.Turns) != 2 || w.Running != 0 {
		t.Fatal(w, err)
	}
	files, err := h.store.Artifacts(top.ID, false)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if _, data, err := h.store.Artifact(top.ID, files[0].ID, 0); err != nil || string(data) != "kept" {
		t.Fatal("file lost", err)
	}
	if sid, _, _ := h.store.GetTopicMemberState(other.ID, a.ID); sid != "other" {
		t.Fatal("other session changed")
	}
	if list, _ := h.store.ListTopicMessages(other.ID, 0); len(list) != 1 {
		t.Fatal("other messages lost")
	}
	edit.Original, edit.Text = edit.Text, "@"+b.Handle+" 重新分工"
	if _, err = h.EditAndRerun(ctx, edit); err != nil {
		t.Fatal(err)
	}
	if r, ok := d.pop(); !ok || r.Member.ID != b.ID || strings.Contains(r.Prompt, "修正成功") {
		t.Fatal("wrong reroute", r)
	}
}

func TestEditAndRerunAtomic(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()
	msg, _ := h.SendUserMessage(ctx, c.ID, top.ID, "初始任务")
	run, _ := d.pop()
	p := EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Text: "更新任务", Original: msg.Text}
	if _, err := h.store.db.Exec("CREATE TRIGGER prevent_edit BEFORE DELETE ON channel_messages BEGIN SELECT RAISE(ABORT,'test rollback'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.EditAndRerun(ctx, p); err == nil {
		t.Fatal("expected transaction failure")
	}
	if got, _ := h.store.TopicMessage(top.ID, msg.ID); got.Text != p.Original || !h.IsActiveAttempt(run.SessionKey, run.Attempt) || len(d.closed) > 0 {
		t.Fatal("failed edit committed")
	}
	if _, err := h.store.db.Exec("DROP TRIGGER prevent_edit"); err != nil {
		t.Fatal(err)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "旧验收")
	if _, err := h.store.SetTopicVerify(top.ID, Verify{State: VerifyPass, Output: "旧验收"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.EditAndRerun(ctx, p); err != nil {
		t.Fatal(err)
	}
	if fresh, err := h.store.GetTopic(top.ID); err != nil || fresh.Verify.State != VerifyNone || fresh.Status != TopicOpen {
		t.Fatal("stale verification after edit", fresh, err)
	}
}

func TestEditMessageImages(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()
	old := []acp.Image{{MimeType: "image/png", Data: "AQID"}}
	msg, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "", nil, old)
	if err != nil || !msg.Editable() {
		t.Fatal("image-only message should be editable", err)
	}
	d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "ok")
	p := EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Images: []acp.Image{}}
	if _, err := h.EditAndRerun(ctx, p); err == nil {
		t.Fatal("empty edit accepted")
	}
	for _, imgs := range [][]acp.Image{{{MimeType: "image/png", Data: "BAUG"}}, {}} {
		p.Images = imgs
		if len(imgs) == 0 {
			p.Text = "只保留文字"
		}
		raw, _ := json.Marshal(p)
		var decoded EditRequest
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if _, err = h.EditAndRerun(ctx, decoded); err != nil {
			t.Fatal(err)
		}
		got, err := h.store.TopicMessage(top.ID, msg.ID)
		run, ok := d.pop()
		if err != nil || !ok || !slices.Equal(got.Images, imgs) || !slices.Equal(run.Images, imgs) {
			t.Fatal("wrong attachments", got.Images, run.Images, err)
		}
		h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	}
}
