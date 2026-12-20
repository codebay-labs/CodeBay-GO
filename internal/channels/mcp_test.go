package channels

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"strings"
	"testing"
)

func TestChannelMCPSharedFilesAndJournal(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "并行核查", []string{a.ID, b.ID}, nil)
	d.pop()
	d.pop()
	ticket := func(m Member) channelmcp.Ticket {
		return channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, m.ID), Turn: h.MemberStatus(ch.ID, top.ID, m.ID).ActiveMsgID}
	}
	call := func(m Member, name string, args channelmcp.Args, data string) channelmcp.Result {
		t.Helper()
		r := h.ChannelTool("", ticket(m), channelmcp.Call{Name: name, Args: args, Data: []byte(data)})
		if r.Error != "" {
			t.Fatal(name, r.Error)
		}
		return r
	}
	cursor := call(b, "channel_sync", channelmcp.Args{}, "").Cursor
	call(a, "workspace_add_evidence", channelmcp.Args{Text: "补充数据"}, "")
	if r := call(b, "channel_sync", channelmcp.Args{After: cursor}, ""); r.Cursor <= cursor || !strings.Contains(r.Text, "补充数据") {
		t.Fatal(r)
	}
	var obj Artifact
	for i, content := range []string{"1\nkeep", "2\nkeep", "2\nkeep"} {
		r := call(a, "artifact_publish", channelmcp.Args{Path: "report.txt"}, content)
		if err := json.Unmarshal([]byte(r.Text), &obj); err != nil || obj.Version != min(i+1, 2) {
			t.Fatal(r.Text, err)
		}
	}
	if got := call(b, "artifact_read", channelmcp.Args{ID: obj.ID, Version: 1}, ""); got.Text != "1\nkeep" {
		t.Fatal(got)
	}
	if got := call(b, "artifact_diff", channelmcp.Args{ID: obj.ID}, ""); !strings.Contains(got.Text, "-1\n+2") {
		t.Fatal(got)
	}
	if err := h.PublishFile(top.ID, "picked.txt", []byte("from desktop")); err != nil {
		t.Fatal(err)
	}
	files, err := h.store.Artifacts(top.ID, false)
	if err != nil || len(files) != 3 {
		t.Fatal(files, err)
	}
	if got := call(b, "artifact_read", channelmcp.Args{ID: files[0].ID}, ""); got.Text != "from desktop" {
		t.Fatal(got)
	}
	other, err := h.store.CreateTopic(Topic{Title: "isolated", ChannelID: ch.ID})
	if err != nil {
		t.Fatal(err)
	}
	bad := channelmcp.Call{Name: "artifact_read", Args: channelmcp.Args{ID: obj.ID}}
	if h.ChannelTool("wrong-host", ticket(b), bad).Error == "" || h.ChannelTool("", channelmcp.Ticket{ID: SessionKey(ch.ID, other.ID, b.ID)}, bad).Error == "" {
		t.Fatal("file escaped its scope")
	}
	old := ticket(a)
	h.OnTurnDone(context.Background(), ch.ID, top.ID, a.ID, "done")
	if h.ChannelTool("", old, channelmcp.Call{Name: "workspace_add_fact", Args: channelmcp.Args{Text: "late"}}).Error == "" {
		t.Fatal("accepted late write")
	}
	if err = h.ClearTopic(ch.ID, top.ID); err != nil {
		t.Fatal(err)
	}
	files, err = h.store.Artifacts(top.ID, false)
	if err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestChannelMCPVerifyPinnedVersion(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	h.SendUserMessage(ctx, ch.ID, top.ID, "交付并验收")
	d.pop()
	call := func(m Member, name string, args channelmcp.Args, patch string) string {
		t.Helper()
		r := h.ChannelTool("", channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, m.ID), Turn: h.MemberStatus(ch.ID, top.ID, m.ID).ActiveMsgID}, channelmcp.Call{Name: name, Args: args, Data: []byte(patch)})
		if r.Error != "" {
			t.Fatal(name, r.Error)
		}
		return r.Text
	}
	var f Artifact
	patch := "--- a/hello\n+++ b/hello\n@@ -1 +1 @@\n-old\n+new\n"
	if err := json.Unmarshal([]byte(call(a, "change_publish", channelmcp.Args{Path: "fix.patch"}, patch)), &f); err != nil {
		t.Fatal(err)
	}
	call(a, "member_notify", channelmcp.Args{Target: "qa", Text: "补丁已上传"}, "")
	if _, ok := d.pop(); ok {
		t.Fatal("notification dispatched")
	}
	var req struct{ ID int64 }
	if err := json.Unmarshal([]byte(call(a, "verify_request", channelmcp.Args{ID: f.ID, Target: "qa", Text: "检查变更"}, "")), &req); err != nil {
		t.Fatal(err)
	}
	next, ok := d.pop()
	if !ok || !strings.Contains(next.Prompt, f.Digest) {
		t.Fatal("missing patch reference")
	}
	call(a, "change_publish", channelmcp.Args{Path: "fix.patch"}, patch+"2")
	call(b, "verify_report", channelmcp.Args{ID: req.ID, Status: "pass", Text: "已核对"}, "")
	w, err := h.store.Workspace(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tasks := w.Tasks(); len(tasks) != 1 || tasks[0].Status != "pass" || tasks[0].PatchVersion != 1 {
		t.Fatal(tasks)
	}
	if !strings.Contains(fmt.Sprint(w.Notes), "v1 · pass") {
		t.Fatal(w.Notes)
	}
}

func TestChannelMCPMessageScopeAndPromptContext(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()

	// Seed an initial message in top, then create messages in another topic so
	// global message IDs have a gap inside top (normal topic isolation).
	firstMsg, err := h.store.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser,
		Text: "第一条话题内消息", Status: MessageDone,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherTopic, err := h.store.CreateTopic(Topic{ChannelID: ch.ID, Title: "其他话题", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := h.store.AppendMessage(Message{
			ChannelID: ch.ID, TopicID: otherTopic.ID, SenderType: SenderUser,
			Text: fmt.Sprintf("其他话题消息 %d", i), Status: MessageDone,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Trigger a turn in top and verify the prompt explains message visibility scope.
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "请确认可见范围", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok {
		t.Fatal("expected dispatched turn")
	}
	for _, want := range []string{
		"[消息可见范围]",
		"全局递增",
		"不代表漏收消息",
		"按话题隔离",
		"当前共享权限",
	} {
		if !strings.Contains(req.Prompt, want) {
			t.Fatalf("turn prompt missing %q:\n%s", want, req.Prompt)
		}
	}

	// Query MCP channel_read and workspace_get and verify structured scope metadata.
	ticket := channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, a.ID), Turn: h.MemberStatus(ch.ID, top.ID, a.ID).ActiveMsgID}
	res := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_read"})
	if res.Error != "" {
		t.Fatalf("channel_read error: %s", res.Error)
	}
	var readPayload struct {
		Cursor int64        `json:"cursor"`
		Scope  MessageScope `json:"scope"`
	}
	if err := json.Unmarshal([]byte(res.Text), &readPayload); err != nil {
		t.Fatalf("unmarshal channel_read: %v\n%s", err, res.Text)
	}
	if readPayload.Scope.Channel != ch.Name || readPayload.Scope.TopicID != top.ID {
		t.Fatalf("scope channel/topic = %+v", readPayload.Scope)
	}
	if !readPayload.Scope.GlobalMessageIDs || !readPayload.Scope.SharedChat {
		t.Fatalf("scope global_message_ids/shared_chat = %+v", readPayload.Scope)
	}
	if readPayload.Scope.OldestID != firstMsg.ID || readPayload.Scope.NewestID <= firstMsg.ID+3 {
		t.Fatalf("expected visible range spanning global ID gap across topics, got %+v", readPayload.Scope)
	}
	if readPayload.Scope.TopicTotal < 2 || !strings.Contains(readPayload.Scope.IDNote, "全局递增") {
		t.Fatalf("unexpected scope counts/note: %+v", readPayload.Scope)
	}

	wsRes := h.ChannelTool("", ticket, channelmcp.Call{Name: "workspace_get"})
	if wsRes.Error != "" {
		t.Fatalf("workspace_get error: %s", wsRes.Error)
	}
	var wsPayload struct {
		Scope MessageScope `json:"scope"`
	}
	if err := json.Unmarshal([]byte(wsRes.Text), &wsPayload); err != nil {
		t.Fatalf("unmarshal workspace_get: %v\n%s", err, wsRes.Text)
	}
	if wsPayload.Scope.TopicID != top.ID || !wsPayload.Scope.GlobalMessageIDs {
		t.Fatalf("workspace_get scope = %+v", wsPayload.Scope)
	}
	_ = b
}

func TestChannelMCPConsolidatedAliasesAndDeferredDispatch(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "执行", []string{a.ID}, nil)
	d.pop()
	ticket := channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, a.ID), Turn: h.MemberStatus(ch.ID, top.ID, a.ID).ActiveMsgID}

	// _capabilities reports active channel permissions.
	capsRes := h.ChannelTool("", ticket, channelmcp.Call{Name: "_capabilities"})
	if capsRes.Error != "" || !strings.Contains(capsRes.Text, `"shared_chat":true`) {
		t.Fatalf("_capabilities = %+v", capsRes)
	}

	// Consolidated aliases work end-to-end.
	if r := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_messages", Args: channelmcp.Args{Mode: "recent"}}); r.Error != "" {
		t.Fatalf("channel_messages failed: %s", r.Error)
	}
	if r := h.ChannelTool("", ticket, channelmcp.Call{Name: "workspace_note", Args: channelmcp.Args{Kind: "fact", Text: "关键事实"}}); r.Error != "" {
		t.Fatalf("workspace_note failed: %s", r.Error)
	}
	if r := h.ChannelTool("", ticket, channelmcp.Call{Name: "artifact_read", Args: channelmcp.Args{Action: "list"}}); r.Error != "" {
		t.Fatalf("artifact_read list failed: %s", r.Error)
	}

	// Default member_dispatch defers downstream wake-up until turn completion.
	disp := h.ChannelTool("", ticket, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Target: b.Handle, Text: "请复核", Mode: "ask"}})
	if disp.Error != "" || !strings.Contains(disp.Text, `"queued_until_turn_end":true`) {
		t.Fatalf("deferred dispatch unexpected: %+v", disp)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("deferred dispatch fired before OnTurnDone")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "本轮完成")
	req, ok := d.pop()
	if !ok || req.Member.ID != b.ID {
		t.Fatalf("expected deferred target %s after OnTurnDone, got ok=%v req=%+v", b.ID, ok, req)
	}

	// immediate=true wakes downstream immediately without waiting for OnTurnDone.
	h.OnTurnDone(ctx, ch.ID, top.ID, b.ID, "复核完")
	h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "加急", []string{a.ID}, nil)
	d.pop()
	ticket2 := channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, a.ID), Turn: h.MemberStatus(ch.ID, top.ID, a.ID).ActiveMsgID}
	imm := h.ChannelTool("", ticket2, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Target: b.Handle, Text: "立刻核对", Mode: "assign", Immediate: true}})
	if imm.Error != "" || strings.Contains(imm.Text, `"queued_until_turn_end":true`) {
		t.Fatalf("immediate dispatch unexpected: %+v", imm)
	}
	if got, ok := d.pop(); !ok || got.Member.ID != b.ID {
		t.Fatalf("expected immediate dispatch to wake %s, got ok=%v", b.ID, ok)
	}
	// task_report(status="decision") logs 待决 and pauses relay.
	rep := h.ChannelTool("", ticket2, channelmcp.Call{Name: "task_report", Args: channelmcp.Args{Status: "decision", Text: "选择方案A还是B"}})
	if rep.Error != "" {
		t.Fatalf("task_report decision failed: %s", rep.Error)
	}
}

func TestFeishuSingleTurnReply(t *testing.T) {
	h, d, ch, top, m := imagesTestHub(t)
	ctx := context.Background()
	msg, err := h.SendExternalMessage(ctx, InboundMessage{ChannelID: ch.ID, TopicID: top.ID, Source: "feishu", SenderID: "user", Text: "查看当前代码", Members: []string{m.ID}})
	if err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok || !strings.Contains(req.Prompt, "飞书会自动同步") {
		t.Fatal("missing single-answer instruction")
	}
	ticket := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID}
	result := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_reply", Args: channelmcp.Args{ID: msg.ID, Text: "重复汇报"}})
	if result.Error != "" || !strings.Contains(result.Text, "自动同步") {
		t.Fatalf("%+v", result)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "唯一答复")
	rows, err := h.store.ListTopicMessages(top.ID, 0)
	if err != nil || len(rows) != 2 || rows[1].Text != "唯一答复" {
		t.Fatalf("%+v %v", rows, err)
	}
}
