package channels

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/cron"
	"strings"
	"testing"
	"time"
)

func TestChannelMCPSharedFilesAndJournal(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ch = workerChannel(t, h, ch)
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
	cursor := call(b, "channel_messages", channelmcp.Args{Mode: "sync"}, "").Cursor
	call(a, "member_dispatch", channelmcp.Args{Mode: "notify", Target: b.Handle, Text: "补充数据"}, "")
	if r := call(b, "channel_messages", channelmcp.Args{Mode: "sync", After: cursor}, ""); r.Cursor <= cursor || !strings.Contains(r.Text, "补充数据") {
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
	if got := call(b, "artifact_read", channelmcp.Args{Action: "diff", ID: obj.ID}, ""); !strings.Contains(got.Text, "-1\n+2") {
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
	if h.ChannelTool("", old, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Mode: "notify", Target: b.Handle, Text: "late"}}).Error == "" {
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
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "交付并验收", []string{a.ID}, nil)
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
	if err := json.Unmarshal([]byte(call(a, "artifact_publish", channelmcp.Args{Kind: "patch", Path: "fix.patch"}, patch)), &f); err != nil {
		t.Fatal(err)
	}
	call(a, "member_dispatch", channelmcp.Args{Mode: "notify", Target: "qa", Text: "补丁已上传"}, "")
	if _, ok := d.pop(); ok {
		t.Fatal("notification dispatched")
	}
	var req struct{ ID int64 }
	if err := json.Unmarshal([]byte(call(a, "member_dispatch", channelmcp.Args{Mode: "verify", Immediate: true, ID: f.ID, Target: "qa", Text: "检查变更"}, "")), &req); err != nil {
		t.Fatal(err)
	}
	next, ok := d.pop()
	if !ok || !strings.Contains(next.Prompt, f.Digest) {
		t.Fatal("missing patch reference")
	}
	call(a, "artifact_publish", channelmcp.Args{Kind: "patch", Path: "fix.patch"}, patch+"2")
	for _, invalid := range []struct {
		member Member
		status string
	}{{a, "pass"}, {b, "complete"}} {
		ticket := channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, invalid.member.ID), Turn: h.MemberStatus(ch.ID, top.ID, invalid.member.ID).ActiveMsgID}
		res := h.ChannelTool("", ticket, channelmcp.Call{Name: "task_report", Args: channelmcp.Args{ID: req.ID, Status: invalid.status, Text: "invalid"}})
		if res.Error == "" {
			t.Fatal("invalid verification was accepted", invalid.status)
		}
	}
	call(b, "task_report", channelmcp.Args{ID: req.ID, Status: "pass", Text: "已核对"}, "")
	w, err := h.store.Workspace(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tasks := w.Tasks(); len(tasks) != 1 || tasks[0].Status != "pass" || tasks[0].PatchVersion != 1 {
		t.Fatal(tasks)
	}
	if len(w.Notes) != 0 || !strings.Contains(w.Tasks()[0].Latest, "v1 · pass") {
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
		"[Message Scope]",
		"increase globally",
		"do not indicate missing messages",
		"isolated by topic",
		"Sharing:",
	} {
		if !strings.Contains(req.Prompt, want) {
			t.Fatalf("turn prompt missing %q:\n%s", want, req.Prompt)
		}
	}

	// Keep scope metadata on message reads, not in the task projection.
	ticket := channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, a.ID), Turn: h.MemberStatus(ch.ID, top.ID, a.ID).ActiveMsgID}
	res := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_messages"})
	if res.Error != "" {
		t.Fatalf("channel_messages error: %s", res.Error)
	}
	var readPayload struct {
		Cursor int64        `json:"cursor"`
		Scope  MessageScope `json:"scope"`
	}
	if err := json.Unmarshal([]byte(res.Text), &readPayload); err != nil {
		t.Fatalf("unmarshal channel_messages: %v\n%s", err, res.Text)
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
	if readPayload.Scope.TopicTotal < 2 || !strings.Contains(readPayload.Scope.IDNote, "increase globally") {
		t.Fatalf("unexpected scope counts/note: %+v", readPayload.Scope)
	}

	wsRes := h.ChannelTool("", ticket, channelmcp.Call{Name: "workspace_get"})
	if wsRes.Error != "" {
		t.Fatalf("workspace_get error: %s", wsRes.Error)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal([]byte(wsRes.Text), &payload); err != nil || len(payload) != 3 || payload["tasks"] == nil || payload["assignments"] == nil || payload["pending"] == nil {
		t.Fatal("unexpected workspace projection", wsRes.Text, err)
	}
	_ = b
}

func TestChannelMCPTaskToolsAndDeferredDispatch(t *testing.T) {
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

	// Public tools work end-to-end.
	if r := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_messages", Args: channelmcp.Args{Mode: "recent"}}); r.Error != "" {
		t.Fatalf("channel_messages failed: %s", r.Error)
	}
	if r := h.ChannelTool("", ticket, channelmcp.Call{Name: "workspace_note", Args: channelmcp.Args{Kind: "fact", Text: "关键事实"}}); r.Error == "" {
		t.Fatalf("workspace_note should be rejected: %s", r.Error)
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
	if !ok || !strings.Contains(req.Prompt, "Feishu syncs") {
		t.Fatal("missing single-answer instruction")
	}
	ticket := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID}
	result := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_messages", Args: channelmcp.Args{Mode: "reply", ID: msg.ID, Text: "重复汇报"}})
	if result.Error != "" || !strings.Contains(result.Text, "自动同步") {
		t.Fatalf("%+v", result)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "唯一答复")
	rows, err := h.store.ListTopicMessages(top.ID, 0)
	if err != nil || len(rows) != 2 || rows[1].Text != "唯一答复" {
		t.Fatalf("%+v %v", rows, err)
	}
}

func TestChannelMCPAssignmentLifecycle(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	if _, err := h.SendUserMessage(ctx, ch.ID, top.ID, "检查变更"); err != nil {
		t.Fatal(err)
	}
	first, _ := d.pop()
	call := func(req TurnRequest, name string, args channelmcp.Args) string {
		t.Helper()
		res := h.ChannelTool("", channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID}, channelmcp.Call{Name: name, Args: args})
		if res.Error != "" {
			t.Fatalf("%s: %s", name, res.Error)
		}
		return res.Text
	}
	var dispatch struct{ ID int64 }
	if err := json.Unmarshal([]byte(call(first, "member_dispatch", channelmcp.Args{Mode: "assign", Target: b.Handle, Text: "核对结果"})), &dispatch); err != nil || dispatch.ID == 0 {
		t.Fatal(err)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "已交给测试")
	next, ok := d.pop()
	if !ok || next.Member.ID != b.ID {
		t.Fatal("missing assignment")
	}
	for _, step := range []struct{ status, want string }{{"update", "in_progress"}, {"complete", "completed"}} {
		call(next, "task_report", channelmcp.Args{ID: dispatch.ID, Status: step.status, Text: "检查记录"})
		var payload struct {
			Assignments []SharedTask
			Tasks       []TaskRelation
		}
		raw := call(next, "workspace_get", channelmcp.Args{Limit: 1})
		if err := json.Unmarshal([]byte(raw), &payload); err != nil || len(payload.Assignments) != 1 || payload.Assignments[0].Owner != b.ID || payload.Assignments[0].Status != step.want || len(payload.Tasks) != 1 {
			t.Fatal(raw, err)
		}
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, b.ID, "已核对")
	w, err := h.store.Workspace(top.ID)
	if err != nil || len(w.Notes) != 0 || w.TaskRelations()[0].Status != "完成" {
		t.Fatal(err, w)
	}
}

func TestChannelMCPPendingAndMessageModes(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()
	msg, err := h.SendUserMessage(ctx, c.ID, top.ID, "检查")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := d.pop()
	call := func(name string, args channelmcp.Args) channelmcp.Result {
		return h.ChannelTool("", channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID}, channelmcp.Call{Name: name, Args: args})
	}
	if res := call("channel_messages", channelmcp.Args{Mode: "get", ID: msg.ID}); res.Error != "" || !strings.Contains(res.Text, "检查") {
		t.Fatal(res)
	}
	if res := call("channel_messages", channelmcp.Args{Mode: "reply", ID: msg.ID, Text: "单独回复"}); res.Error != "" {
		t.Fatal(res)
	}
	if res := call("task_report", channelmcp.Args{Status: "block", Text: "缺少权限"}); res.Error != "" {
		t.Fatal(res)
	}
	if res := call("member_dispatch", channelmcp.Args{Mode: "assign", Target: "qa", Text: "继续"}); res.Error == "" {
		t.Fatal("blocked task relayed")
	}
	if res := call("workspace_get", channelmcp.Args{}); res.Error != "" || !strings.Contains(res.Text, "缺少权限") || strings.Contains(res.Text, "HandoffPlan") {
		t.Fatal(res)
	}
	if n, err := h.store.PendingCount(top.ID); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "等待处理")
	if _, ok := d.pop(); ok {
		t.Fatal("unexpected relay")
	}
}

type stubCronDeliverer struct{}

func (stubCronDeliverer) DeliverCronJob(_ context.Context, job cron.Job, _ time.Time) (cron.DeliveryResult, error) {
	return cron.DeliveryResult{TopicID: job.TopicID, MessageID: 42}, nil
}

func TestChannelMCPCronManage(t *testing.T) {
	h, d, c, top, _, _ := team(t)
	otherCh, err := h.store.CreateChannel(Channel{Name: "other", ProjectKey: "proj-other", Collaboration: Collaboration{}})
	if err != nil {
		t.Fatal(err)
	}
	otherTop, err := h.store.CreateTopic(Topic{ChannelID: otherCh.ID, Title: "other-top", Kind: TopicGeneral})
	if err != nil {
		t.Fatal(err)
	}
	otherMem, err := h.store.AddMember(Member{ChannelID: otherCh.ID, DisplayName: "Other", Handle: "other", Kind: MemberJudge, AgentKind: "codex", WorkDir: "/tmp/other", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	cronStore, err := cron.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sched := cron.NewScheduler(cronStore, stubCronDeliverer{}, nil)
	h.SetCronManager(sched)

	ctx := context.Background()
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "帮我建个定时任务"); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok {
		t.Fatal("expected turn request")
	}
	call := func(tk channelmcp.Ticket, args channelmcp.Args) channelmcp.Result {
		return h.ChannelTool("", tk, channelmcp.Call{Name: "cron_manage", Args: args})
	}
	tk := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID, Attempt: req.Attempt}
	if _, err := h.SendUserMessage(ctx, otherCh.ID, otherTop.ID, "@other check"); err != nil {
		t.Fatal(err)
	}
	otherReq, ok := d.pop()
	if !ok || otherReq.Member.ID != otherMem.ID {
		t.Fatal("missing other turn")
	}
	otherTk := channelmcp.Ticket{ID: otherReq.SessionKey, Turn: otherReq.MessageID, Attempt: otherReq.Attempt}

	// Capabilities advertise cron=true.
	if caps := h.ChannelTool("", tk, channelmcp.Call{Name: "_capabilities"}); !strings.Contains(caps.Text, `"cron":true`) {
		t.Fatalf("expected cron=true in capabilities, got %+v", caps)
	}

	// Create -> List -> Update -> Toggle -> RunNow -> Runs.
	created := call(tk, channelmcp.Args{Action: "create", Name: "早报", Schedule: "0 9 * * *", Text: "汇总提交"})
	if created.Error != "" {
		t.Fatalf("create failed: %s", created.Error)
	}
	var cResp struct {
		Job cron.Job `json:"job"`
	}
	if err := json.Unmarshal([]byte(created.Text), &cResp); err != nil || cResp.Job.ID == "" {
		t.Fatalf("decode created job: %v %s", err, created.Text)
	}
	jobID := cResp.Job.ID

	if listed := call(tk, channelmcp.Args{Action: "list"}); listed.Error != "" || !strings.Contains(listed.Text, jobID) {
		t.Fatalf("list failed: %+v", listed)
	}
	if updated := call(tk, channelmcp.Args{Action: "update", JobID: jobID, Text: "新指令"}); updated.Error != "" || !strings.Contains(updated.Text, "新指令") {
		t.Fatalf("update failed: %+v", updated)
	}
	off := false
	if toggled := call(tk, channelmcp.Args{Action: "toggle", JobID: jobID, Enabled: &off}); toggled.Error != "" || !strings.Contains(toggled.Text, `"enabled":false`) {
		t.Fatalf("toggle failed: %+v", toggled)
	}
	if ran := call(tk, channelmcp.Args{Action: "run_now", JobID: jobID}); ran.Error != "" || !strings.Contains(ran.Text, `"status":"ok"`) {
		t.Fatalf("run_now failed: %+v", ran)
	}
	if runs := call(tk, channelmcp.Args{Action: "runs", JobID: jobID}); runs.Error != "" || !strings.Contains(runs.Text, jobID) {
		t.Fatalf("runs failed: %+v", runs)
	}

	// Channel isolation: another channel cannot read, update, or delete this job.
	if res := call(otherTk, channelmcp.Args{Action: "update", JobID: jobID, Text: "hack"}); res.Error == "" {
		t.Fatal("other channel updated job")
	}
	if res := call(otherTk, channelmcp.Args{Action: "delete", JobID: jobID}); res.Error == "" {
		t.Fatal("other channel deleted job")
	}
	if listed := call(otherTk, channelmcp.Args{Action: "list"}); listed.Error != "" || strings.Contains(listed.Text, jobID) {
		t.Fatalf("other channel saw job in list: %+v", listed)
	}

	// Delete from owning channel succeeds.
	if del := call(tk, channelmcp.Args{Action: "delete", JobID: jobID}); del.Error != "" {
		t.Fatalf("delete failed: %s", del.Error)
	}
}

type memberManageMemberSnapshot struct {
	ID               string   `json:"id"`
	ChannelID        string   `json:"channel_id"`
	Handle           string   `json:"handle"`
	DisplayName      string   `json:"display_name"`
	AgentKind        string   `json:"agent_kind"`
	Model            string   `json:"model"`
	ThoughtLevel     string   `json:"thought_level"`
	PermissionMode   string   `json:"permission_mode"`
	AutoApprove      bool     `json:"auto_approve"`
	MemberKind       string   `json:"member_kind"`
	RoleKind         string   `json:"role_kind"`
	Remote           string   `json:"remote"`
	WorkDir          string   `json:"work_dir"`
	Role             string   `json:"role"`
	Persona          string   `json:"persona"`
	SkillMode        string   `json:"skill_mode"`
	Skills           []string `json:"skills"`
	DiscoveredSkills []string `json:"discovered_skills"`
	ProfileID        string   `json:"profile_id"`
	Enabled          bool     `json:"enabled"`
	CompactPercent   int      `json:"compact_percent"`
	ConfigVersion    int      `json:"config_version"`
}

type memberManageProfileSnapshot struct {
	ID             string   `json:"id"`
	Handle         string   `json:"handle"`
	Name           string   `json:"name"`
	AgentKind      string   `json:"agent_kind"`
	Model          string   `json:"model"`
	ThoughtLevel   string   `json:"thought_level"`
	PermissionMode string   `json:"permission_mode"`
	AutoApprove    bool     `json:"auto_approve"`
	MemberKind     string   `json:"member_kind"`
	RoleKind       string   `json:"role_kind"`
	Remote         string   `json:"remote"`
	WorkDir        string   `json:"work_dir"`
	Role           string   `json:"role"`
	Persona        string   `json:"persona"`
	SkillMode      string   `json:"skill_mode"`
	Skills         []string `json:"skills"`
	CompactPercent int      `json:"compact_percent"`
}

func TestChannelMCPMemberManage(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "管理成员", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok || req.Member.ID != a.ID {
		t.Fatalf("missing active turn: ok=%v req=%+v", ok, req)
	}
	tk := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID, Attempt: req.Attempt}
	call := func(args channelmcp.Args) channelmcp.Result {
		return h.ChannelTool("", tk, channelmcp.Call{Name: "member_manage", Args: args})
	}
	must := func(args channelmcp.Args) string {
		t.Helper()
		res := call(args)
		if res.Error != "" {
			t.Fatalf("member_manage %s failed: %s", args.Action, res.Error)
		}
		return res.Text
	}
	strPtr := func(s string) *string { return &s }
	skillsPtr := func(s []string) *[]string { return &s }
	intPtr := func(i int) *int { return &i }
	decodeMember := func(text string) (memberManageMemberSnapshot, bool) {
		t.Helper()
		var resp struct {
			Member          memberManageMemberSnapshot `json:"member"`
			EndpointChanged bool                       `json:"endpoint_changed"`
		}
		if err := json.Unmarshal([]byte(text), &resp); err != nil {
			t.Fatalf("decode member response: %v\n%s", err, text)
		}
		return resp.Member, resp.EndpointChanged
	}
	decodeProfile := func(text string) memberManageProfileSnapshot {
		t.Helper()
		var resp struct {
			Profile memberManageProfileSnapshot `json:"profile"`
		}
		if err := json.Unmarshal([]byte(text), &resp); err != nil {
			t.Fatalf("decode profile response: %v\n%s", err, text)
		}
		return resp.Profile
	}

	// Create a channel member inheriting the caller's runtime endpoint; incoming
	// handle is ignored and a stable bot-* handle is auto-generated.
	created, _ := decodeMember(must(channelmcp.Args{
		Action:      "create",
		Handle:      "dev-helper",
		DisplayName: "Dev Helper",
		Role:        strPtr("协助开发"),
		Persona:     strPtr("保持简洁"),
		Skills:      skillsPtr([]string{"review", "search"}),
		SkillMode:   "manual",
		RoleKind:    strPtr("dev"),
		MemberKind:  "design",
	}))
	if created.ID == "" || created.ChannelID != ch.ID || !strings.HasPrefix(created.Handle, "bot-") || created.DisplayName != "Dev Helper" {
		t.Fatalf("created member identity = %+v", created)
	}
	if created.AgentKind != a.AgentKind || created.Remote != a.Remote || created.WorkDir != a.WorkDir {
		t.Fatalf("created member did not inherit caller endpoint: %+v", created)
	}
	if created.Role != "协助开发" || created.Persona != "保持简洁" || len(created.Skills) != 2 || created.SkillMode != "manual" || created.RoleKind != "dev" || created.MemberKind != "design" {
		t.Fatalf("created member config = %+v", created)
	}
	if !created.Enabled || created.AutoApprove || created.PermissionMode != "" || created.ProfileID != "" || created.ConfigVersion == 0 {
		t.Fatalf("created member defaults = %+v", created)
	}
	// Creating with only display_name (no handle) succeeds with a distinct generated handle.
	second, _ := decodeMember(must(channelmcp.Args{
		Action:      "create",
		DisplayName: "Second Helper",
	}))
	if !strings.HasPrefix(second.Handle, "bot-") || second.Handle == created.Handle {
		t.Fatalf("expected distinct auto-generated handle, got %+v vs %+v", second, created)
	}
	if res := call(channelmcp.Args{Action: "create", DisplayName: "Bad Agent", AgentKind: "bogus"}); res.Error == "" {
		t.Fatal("invalid agent_kind accepted")
	}

	// Privilege fields are visible on reads and preserved on updates.
	stored, err := h.store.GetMember(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.AutoApprove = true
	stored.PermissionMode = "acceptEdits"
	if _, _, err := h.store.UpdateMember(stored); err != nil {
		t.Fatal(err)
	}
	got, _ := decodeMember(must(channelmcp.Args{Action: "get", MemberID: created.ID}))
	if got.Role != "协助开发" || got.Persona != "保持简洁" || len(got.Skills) != 2 || !got.AutoApprove || got.PermissionMode != "acceptEdits" {
		t.Fatalf("get member config = %+v", got)
	}
	byHandle, _ := decodeMember(must(channelmcp.Args{Action: "get", Target: created.Handle}))
	if byHandle.ID != created.ID {
		t.Fatalf("get by handle returned %+v", byHandle)
	}
	byDisplay, _ := decodeMember(must(channelmcp.Args{Action: "get", Target: "Dev Helper"}))
	if byDisplay.ID != created.ID {
		t.Fatalf("get by display_name returned %+v", byDisplay)
	}

	// Updating handle is strictly rejected.
	if res := call(channelmcp.Args{Action: "update", MemberID: created.ID, Handle: "new-handle"}); res.Error == "" || !strings.Contains(res.Error, "handle") {
		t.Fatalf("expected handle change rejection, got %+v", res)
	}

	// Partial update keeps persona/work_dir and privilege fields; explicit []
	// clears skills without touching other fields.
	updated, endpointChanged := decodeMember(must(channelmcp.Args{
		Action: "update",
		Target: created.Handle,
		Role:   strPtr("负责代码审查"),
		Skills: skillsPtr([]string{"review"}),
	}))
	if endpointChanged || updated.Role != "负责代码审查" || updated.Persona != "保持简洁" || updated.WorkDir != a.WorkDir || len(updated.Skills) != 1 || updated.Skills[0] != "review" {
		t.Fatalf("partial update result = %+v endpoint=%v", updated, endpointChanged)
	}
	if !updated.AutoApprove || updated.PermissionMode != "acceptEdits" {
		t.Fatalf("update modified read-only permissions: %+v", updated)
	}
	cleared, _ := decodeMember(must(channelmcp.Args{Action: "update", MemberID: created.ID, Skills: skillsPtr([]string{})}))
	if len(cleared.Skills) != 0 {
		t.Fatalf("explicit empty skills did not clear: %+v", cleared.Skills)
	}
	if !cleared.AutoApprove || cleared.PermissionMode != "acceptEdits" || cleared.Persona != "保持简洁" {
		t.Fatalf("skills clear altered unrelated fields: %+v", cleared)
	}

	// Global profiles: create, list/filter, update while preserving privilege.
	prof := decodeProfile(must(channelmcp.Args{
		Action:         "create_profile",
		Name:           "Reviewer",
		Handle:         "reviewer",
		AgentKind:      "codex",
		Model:          strPtr("model-x"),
		ThoughtLevel:   strPtr("high"),
		MemberKind:     "judge",
		RoleKind:       strPtr("review"),
		WorkDir:        "/tmp/my-app",
		Role:           strPtr("负责评审"),
		Persona:        strPtr("只读审查"),
		SkillMode:      "manual",
		Skills:         skillsPtr([]string{"review"}),
		CompactPercent: intPtr(50),
	}))
	if prof.ID == "" || prof.Name != "Reviewer" || !strings.HasPrefix(prof.Handle, "bot-") || prof.AgentKind != "codex" || prof.AutoApprove || prof.PermissionMode != "" {
		t.Fatalf("created profile = %+v", prof)
	}
	if res := call(channelmcp.Args{Action: "update_profile", ProfileID: prof.ID, Handle: "custom"}); res.Error == "" || !strings.Contains(res.Error, "handle") {
		t.Fatalf("expected handle change rejection on update_profile, got %+v", res)
	}
	helperProf := decodeProfile(must(channelmcp.Args{
		Action:      "create_profile",
		DisplayName: "Helper Bot",
		Handle:      "helper-bot",
		AgentKind:   "claudeCode",
		WorkDir:     "/tmp/my-app",
		Role:        strPtr("deploy helper"),
	}))
	if helperProf.Name != "Helper Bot" || helperProf.ID == "" {
		t.Fatalf("helper profile = %+v", helperProf)
	}
	type profilesResp struct {
		Profiles []memberManageProfileSnapshot `json:"profiles"`
	}
	listProfiles := func(text string) []memberManageProfileSnapshot {
		t.Helper()
		var resp profilesResp
		raw := must(channelmcp.Args{Action: "profiles", Text: text})
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatalf("decode profiles: %v\n%s", err, raw)
		}
		return resp.Profiles
	}
	if all := listProfiles(""); len(all) != 2 {
		t.Fatalf("profiles list = %+v", all)
	}
	if filtered := listProfiles("REVIEWER"); len(filtered) != 1 || filtered[0].ID != prof.ID {
		t.Fatalf("profiles name filter = %+v", filtered)
	}
	if filtered := listProfiles("DEPLOY"); len(filtered) != 1 || filtered[0].ID != helperProf.ID {
		t.Fatalf("profiles role filter = %+v", filtered)
	}
	if filtered := listProfiles("CODEX"); len(filtered) != 1 || filtered[0].ID != prof.ID {
		t.Fatalf("profiles agent filter = %+v", filtered)
	}

	storedProf, err := h.store.GetMemberProfile(prof.ID)
	if err != nil {
		t.Fatal(err)
	}
	storedProf.AutoApprove = true
	storedProf.PermissionMode = "bypassPermissions"
	if _, err := h.store.UpdateMemberProfile(storedProf); err != nil {
		t.Fatal(err)
	}
	updatedProf := decodeProfile(must(channelmcp.Args{
		Action:    "update_profile",
		ProfileID: prof.ID,
		Role:      strPtr("负责代码评审"),
		Skills:    skillsPtr([]string{"review", "audit"}),
	}))
	if updatedProf.Role != "负责代码评审" || len(updatedProf.Skills) != 2 || updatedProf.Model != "model-x" || updatedProf.Persona != "只读审查" || updatedProf.WorkDir != "/tmp/my-app" {
		t.Fatalf("updated profile = %+v", updatedProf)
	}
	if !updatedProf.AutoApprove || updatedProf.PermissionMode != "bypassPermissions" {
		t.Fatalf("update_profile modified read-only permissions: %+v", updatedProf)
	}

	// Creating a member from a profile never inherits privileged permission settings.
	linked, _ := decodeMember(must(channelmcp.Args{
		Action:    "create",
		ProfileID: prof.ID,
		Handle:    "linked-reviewer",
		WorkDir:   "/tmp/custom",
	}))
	if linked.ProfileID != prof.ID || linked.AgentKind != "codex" || linked.Role != "负责代码评审" || linked.Persona != "只读审查" || len(linked.Skills) != 2 || linked.WorkDir != "/tmp/custom" {
		t.Fatalf("member created from profile = %+v", linked)
	}
	if linked.AutoApprove || linked.PermissionMode != "" {
		t.Fatalf("member inherited privileged settings from profile: %+v", linked)
	}
	linkedStored, err := h.store.GetMember(linked.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"auto_approve", "permission_mode", "work_dir"} {
		if !linkedStored.ProfileOverrides[key] {
			t.Fatalf("missing profile override %q: %+v", key, linkedStored.ProfileOverrides)
		}
	}
	must(channelmcp.Args{Action: "update", MemberID: linked.ID, Role: strPtr("本地职责")})
	linkedStored, err = h.store.GetMember(linked.ID)
	if err != nil {
		t.Fatal(err)
	}
	if linkedStored.Role != "本地职责" || !linkedStored.ProfileOverrides["role"] || !linkedStored.ProfileOverrides["work_dir"] || !linkedStored.ProfileOverrides["auto_approve"] || !linkedStored.ProfileOverrides["permission_mode"] {
		t.Fatalf("linked member overrides after update = %+v member=%+v", linkedStored.ProfileOverrides, linkedStored)
	}
	if linkedStored.AutoApprove || linkedStored.PermissionMode != "" {
		t.Fatalf("linked member permissions changed: %+v", linkedStored)
	}

	// Updating another member's work_dir reports an endpoint change.
	moved, movedEndpoint := decodeMember(must(channelmcp.Args{Action: "update", Target: b.Handle, WorkDir: "/tmp/my-app-work"}))
	if !movedEndpoint || moved.WorkDir != "/tmp/my-app-work" || moved.ID != b.ID {
		t.Fatalf("work_dir update = %+v endpoint=%v", moved, movedEndpoint)
	}

	// Self-sabotage guard: own role/skills are allowed, endpoint changes and
	// disabling self are rejected during the active turn.
	ownUpdated, _ := decodeMember(must(channelmcp.Args{
		Action:   "update",
		MemberID: a.ID,
		Role:     strPtr("主理人"),
		Skills:   skillsPtr([]string{"plan"}),
	}))
	if ownUpdated.Role != "主理人" || len(ownUpdated.Skills) != 1 {
		t.Fatalf("self role/skills update = %+v", ownUpdated)
	}
	disabled := false
	if res := call(channelmcp.Args{Action: "update", MemberID: a.ID, Enabled: &disabled}); res.Error == "" || !strings.Contains(res.Error, "cannot disable yourself") {
		t.Fatalf("self disable result = %+v", res)
	}
	if res := call(channelmcp.Args{Action: "update", MemberID: a.ID, WorkDir: "/tmp/other"}); res.Error == "" || !strings.Contains(res.Error, "cannot change your own") {
		t.Fatalf("self work_dir change result = %+v", res)
	}
	if res := call(channelmcp.Args{Action: "update", MemberID: a.ID, AgentKind: "codex"}); res.Error == "" || !strings.Contains(res.Error, "cannot change your own") {
		t.Fatalf("self agent_kind change result = %+v", res)
	}

	// update_profile self-sabotage guard when the caller is linked without
	// local endpoint overrides.
	freshA, err := h.store.GetMember(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	callerProf, err := h.store.CreateMemberProfile(MemberProfile{
		Handle:         freshA.Handle,
		Name:           freshA.Label(),
		Avatar:         freshA.Avatar,
		AgentKind:      freshA.AgentKind,
		Model:          freshA.Model,
		ThoughtLevel:   freshA.ThoughtLevel,
		PermissionMode: freshA.PermissionMode,
		Kind:           freshA.Kind,
		RoleKind:       freshA.RoleKind,
		Remote:         freshA.Remote,
		WorkDir:        freshA.WorkDir,
		Role:           freshA.Role,
		Persona:        freshA.Persona,
		SkillMode:      freshA.EffectiveSkillMode(),
		Skills:         append([]string(nil), freshA.Skills...),
		AutoApprove:    freshA.AutoApprove,
		CompactPercent: freshA.CompactPercent,
		BillionContext: freshA.BillionContext,
	})
	if err != nil {
		t.Fatal(err)
	}
	freshA.ProfileID = callerProf.ID
	freshA.ProfileOverrides = nil
	if _, _, err := h.store.UpdateMember(freshA); err != nil {
		t.Fatal(err)
	}
	if res := call(channelmcp.Args{Action: "update_profile", ProfileID: callerProf.ID, WorkDir: "/tmp/changed"}); res.Error == "" || !strings.Contains(res.Error, "cannot change the runtime endpoint") {
		t.Fatalf("self linked profile endpoint change result = %+v", res)
	}
	if res := call(channelmcp.Args{Action: "update_profile", ProfileID: callerProf.ID, AgentKind: "codex"}); res.Error == "" || !strings.Contains(res.Error, "cannot change the runtime endpoint") {
		t.Fatalf("self linked profile agent_kind change result = %+v", res)
	}
	allowedProf := decodeProfile(must(channelmcp.Args{Action: "update_profile", ProfileID: callerProf.ID, Role: strPtr("Lead Updated")}))
	if allowedProf.Role != "Lead Updated" {
		t.Fatalf("non-endpoint self profile update = %+v", allowedProf)
	}

	// DM guards: creating members is rejected, role/skills updates are allowed.
	dm, err := h.store.CreateChannel(Channel{
		Kind: ChannelDM,
		Name: "dm-helper",
		Members: []Member{{
			Handle:      "bot",
			DisplayName: "Bot",
			AgentKind:   "claudeCode",
			WorkDir:     "/tmp/my-app",
			Enabled:     true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dmTop, ok := dm.MainTopic()
	if !ok || len(dm.Members) != 1 {
		t.Fatalf("dm setup = %+v ok=%v", dm, ok)
	}
	if _, err := h.SendUserMessage(ctx, dm.ID, dmTop.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	dmReq, ok := d.pop()
	if !ok || dmReq.Member.ID != dm.Members[0].ID {
		t.Fatalf("missing dm turn: ok=%v req=%+v", ok, dmReq)
	}
	dmTk := channelmcp.Ticket{ID: dmReq.SessionKey, Turn: dmReq.MessageID, Attempt: dmReq.Attempt}
	if res := h.ChannelTool("", dmTk, channelmcp.Call{Name: "member_manage", Args: channelmcp.Args{Action: "create", Handle: "extra"}}); res.Error == "" || !strings.Contains(res.Error, "direct message") {
		t.Fatalf("dm create result = %+v", res)
	}
	dmRes := h.ChannelTool("", dmTk, channelmcp.Call{Name: "member_manage", Args: channelmcp.Args{
		Action:   "update",
		MemberID: dm.Members[0].ID,
		Role:     strPtr("私聊助手"),
		Skills:   skillsPtr([]string{"search"}),
	}})
	if dmRes.Error != "" {
		t.Fatalf("dm role/skills update failed: %s", dmRes.Error)
	}
	dmStored, err := h.store.GetMember(dm.Members[0].ID)
	if err != nil || dmStored.Role != "私聊助手" || len(dmStored.Skills) != 1 {
		t.Fatalf("dm member after update = %+v err=%v", dmStored, err)
	}
}

func TestMemberManageRejectsStaleTicket(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "start"); err != nil {
		t.Fatal(err)
	}
	req, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "ok")
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "next"); err != nil {
		t.Fatal(err)
	}
	role := "updated"
	calls := []channelmcp.Call{
		{Name: "member_manage", Args: channelmcp.Args{Action: "create", Handle: "helper"}},
		{Name: "member_manage", Args: channelmcp.Args{Action: "update", MemberID: a.ID, Role: &role}},
		{Name: "member_manage", Args: channelmcp.Args{Action: "create_profile", Name: "helper"}},
		{Name: "member_manage", Args: channelmcp.Args{Action: "update_profile", ProfileID: "prof_missing", Role: &role}},
	}
	for _, call := range calls {
		for _, id := range []int64{0, req.MessageID} {
			res := h.ChannelTool("", channelmcp.Ticket{ID: req.SessionKey, Turn: id, Attempt: req.Attempt}, call)
			if res.Error != "expired or inactive turn" {
				t.Fatalf("accepted stale ticket for %s turn=%d: %+v", call.Args.Action, id, res)
			}
		}
	}
	next, _ := d.pop()
	h.CancelMember(c.ID, top.ID, a.ID)
	if err := h.ResendMessage(ctx, c.ID, top.ID, next.MessageID); err != nil {
		t.Fatal(err)
	}
	retried, ok := d.pop()
	if !ok || retried.MessageID != next.MessageID || retried.Attempt == next.Attempt {
		t.Fatal("missing retry")
	}
	oldTk := channelmcp.Ticket{ID: next.SessionKey, Turn: next.MessageID, Attempt: next.Attempt}
	validTk := channelmcp.Ticket{ID: retried.SessionKey, Turn: retried.MessageID, Attempt: retried.Attempt}
	for _, call := range calls {
		if res := h.ChannelTool("", oldTk, call); res.Error != "expired or inactive turn" {
			t.Fatalf("old attempt accepted for %s: %+v", call.Args.Action, res)
		}
		if res := h.ChannelTool("", channelmcp.Ticket{ID: validTk.ID, Turn: validTk.Turn, Attempt: "stale-attempt"}, call); res.Error != "expired or inactive turn" {
			t.Fatalf("wrong attempt accepted for %s: %+v", call.Args.Action, res)
		}
	}
	profRes := h.ChannelTool("", validTk, channelmcp.Call{Name: "member_manage", Args: channelmcp.Args{Action: "create_profile", Name: "helper"}})
	if profRes.Error != "" {
		t.Fatalf("valid create_profile rejected: %s", profRes.Error)
	}
	var profPayload struct {
		Profile struct {
			ID string `json:"id"`
		} `json:"profile"`
	}
	if err := json.Unmarshal([]byte(profRes.Text), &profPayload); err != nil || profPayload.Profile.ID == "" {
		t.Fatalf("decode created profile: %v %s", err, profRes.Text)
	}
	calls[3].Args.ProfileID = profPayload.Profile.ID

	h.mu.Lock()
	live := h.live[validTk.ID]
	if live == nil {
		h.mu.Unlock()
		t.Fatal("missing live turn")
	}
	live.finishing = true
	h.mu.Unlock()
	for _, call := range calls {
		if res := h.ChannelTool("", validTk, call); res.Error != "expired or inactive turn" {
			t.Fatalf("finishing turn accepted for %s: %+v", call.Args.Action, res)
		}
	}
	h.mu.Lock()
	live.finishing = false
	h.mu.Unlock()

	top.Status = TopicResolved
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if res := h.ChannelTool("", validTk, call); res.Error != "topic resolved" {
			t.Fatalf("resolved topic accepted for %s: %+v", call.Args.Action, res)
		}
	}
}

func TestChannelMCPTopicManage(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	strPtr := func(s string) *string { return &s }
	targetsPtr := func(s []string) *[]string { return &s }
	tkFor := func(req TurnRequest) channelmcp.Ticket {
		return channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID, Attempt: req.Attempt}
	}
	call := func(tk channelmcp.Ticket, args channelmcp.Args) channelmcp.Result {
		t.Helper()
		return h.ChannelTool("", tk, channelmcp.Call{Name: "topic_manage", Args: args})
	}
	must := func(tk channelmcp.Ticket, args channelmcp.Args) string {
		t.Helper()
		res := call(tk, args)
		if res.Error != "" {
			t.Fatalf("topic_manage %s failed: %s", args.Action, res.Error)
		}
		return res.Text
	}
	type assignmentSnapshot struct {
		ID                 int64  `json:"id"`
		TargetID           string `json:"target_id"`
		Handle             string `json:"handle"`
		Name               string `json:"name"`
		QueuedUntilTurnEnd bool   `json:"queued_until_turn_end"`
	}
	type topicResponse struct {
		Topic       Topic                `json:"topic"`
		Assignments []assignmentSnapshot `json:"assignments"`
		TopicID     string               `json:"topic_id"`
	}

	// Turn 1: create a bug topic and defer assignments to its members.
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "triage login timeout", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req1, ok := d.pop()
	if !ok || req1.Member.ID != a.ID {
		t.Fatalf("missing first turn: ok=%v req=%+v", ok, req1)
	}
	tk1 := tkFor(req1)
	createdText := must(tk1, channelmcp.Args{
		Action:      "create",
		Title:       "Fix login timeout",
		Kind:        "bug",
		Description: strPtr("investigate login timeouts"),
		DoneMeans:   strPtr("regression tests pass"),
		Targets:     targetsPtr([]string{a.Handle, b.Handle}),
		Text:        "investigate login timeout",
	})
	var createdResp topicResponse
	if err := json.Unmarshal([]byte(createdText), &createdResp); err != nil {
		t.Fatalf("decode create response: %v\n%s", err, createdText)
	}
	created := createdResp.Topic
	if created.ID == "" || created.ID == top.ID || created.Kind != TopicBug || created.Status != TopicOpen ||
		created.Title != "Fix login timeout" || created.DoneMeans != "regression tests pass" || created.Description != "investigate login timeouts" {
		t.Fatalf("unexpected created topic: %+v", created)
	}
	if len(createdResp.Assignments) != 2 {
		t.Fatalf("expected 2 assignments, got %+v", createdResp.Assignments)
	}
	assignmentByTarget := map[string]assignmentSnapshot{}
	for _, assignment := range createdResp.Assignments {
		if assignment.ID == 0 || !assignment.QueuedUntilTurnEnd {
			t.Fatalf("unexpected deferred assignment: %+v", assignment)
		}
		assignmentByTarget[assignment.TargetID] = assignment
	}
	if assignmentByTarget[a.ID].Handle != a.Handle || assignmentByTarget[b.ID].Handle != b.Handle {
		t.Fatalf("unexpected target assignments: %+v", assignmentByTarget)
	}
	storedTopic, err := h.store.GetTopic(created.ID)
	if err != nil || storedTopic.Title != created.Title || storedTopic.Kind != TopicBug {
		t.Fatalf("stored topic = %+v err=%v", storedTopic, err)
	}
	newWorkspace, err := h.store.Workspace(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, assignment := range createdResp.Assignments {
		turn := newWorkspace.Turn(assignment.ID)
		if turn.Action != "member_assign" || turn.Root != assignment.ID || turn.Hop != 0 || len(turn.Requests) != 1 {
			t.Fatalf("new-topic assignment turn = %+v", turn)
		}
	}
	sourceMessages, err := h.store.ListTopicMessages(top.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	var systemNote string
	for _, msg := range sourceMessages {
		if msg.SenderType == SenderSystem && strings.Contains(msg.Text, "已创建") {
			systemNote = msg.Text
		}
	}
	if !strings.Contains(systemNote, "Fix login timeout") || !strings.Contains(systemNote, a.Handle) || !strings.Contains(systemNote, b.Handle) {
		t.Fatalf("missing source topic cross-reference note: %q", systemNote)
	}
	if req, ok := d.pop(); ok {
		t.Fatalf("deferred assignment woke before source turn ended: %+v", req)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "triage complete")
	newReqByMember := map[string]TurnRequest{}
	for range 2 {
		req, ok := d.pop()
		if !ok || req.Topic.ID != created.ID {
			t.Fatalf("missing new-topic wake: ok=%v req=%+v", ok, req)
		}
		newReqByMember[req.Member.ID] = req
	}
	bNewReq, ok := newReqByMember[b.ID]
	if !ok {
		t.Fatalf("missing deferred wake for %s: %+v", b.ID, newReqByMember)
	}
	if _, ok := newReqByMember[a.ID]; !ok {
		t.Fatalf("missing deferred wake for caller in another topic: %+v", newReqByMember)
	}
	reportRes := h.ChannelTool("", tkFor(bNewReq), channelmcp.Call{Name: "task_report", Args: channelmcp.Args{
		ID:     assignmentByTarget[b.ID].ID,
		Status: "complete",
		Text:   "timeout fixed in isolated topic",
	}})
	if reportRes.Error != "" {
		t.Fatalf("task_report complete in new topic failed: %s", reportRes.Error)
	}
	reportedWorkspace, err := h.store.Workspace(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	tasks := reportedWorkspace.Tasks()
	foundCompleted := false
	for _, task := range tasks {
		if task.ID == assignmentByTarget[b.ID].ID {
			foundCompleted = task.Status == "completed" && task.Owner == b.ID
		}
	}
	if !foundCompleted || len(tasks) != 2 {
		t.Fatalf("new-topic tasks after complete = %+v", tasks)
	}
	h.OnTurnDone(ctx, ch.ID, created.ID, b.ID, "fixed")
	h.OnTurnDone(ctx, ch.ID, created.ID, a.ID, "confirmed")
	for {
		if _, ok := d.pop(); !ok {
			break
		}
	}

	// Turn 2: immediate dispatch, follow-up assign, update, and list filters.
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "follow up", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req2, ok := d.pop()
	if !ok || req2.Member.ID != a.ID {
		t.Fatalf("missing second turn: ok=%v req=%+v", ok, req2)
	}
	tk2 := tkFor(req2)
	immediateText := must(tk2, channelmcp.Args{
		Action:    "create",
		Title:     "Add export",
		Kind:      "feature",
		Target:    "@" + b.Handle,
		Text:      "build export",
		Immediate: true,
	})
	var immediateResp topicResponse
	if err := json.Unmarshal([]byte(immediateText), &immediateResp); err != nil {
		t.Fatalf("decode immediate create response: %v\n%s", err, immediateText)
	}
	created2 := immediateResp.Topic
	if created2.ID == "" || created2.ID == created.ID || created2.Kind != TopicFeature {
		t.Fatalf("unexpected immediate topic: %+v", created2)
	}
	if len(immediateResp.Assignments) != 1 || immediateResp.Assignments[0].QueuedUntilTurnEnd {
		t.Fatalf("immediate assignment was not immediate: %+v", immediateResp.Assignments)
	}
	bImmediateReq, ok := d.pop()
	if !ok || bImmediateReq.Member.ID != b.ID || bImmediateReq.Topic.ID != created2.ID {
		t.Fatalf("missing immediate new-topic wake: ok=%v req=%+v", ok, bImmediateReq)
	}
	h.OnTurnDone(ctx, ch.ID, created2.ID, b.ID, "export started")

	updatedText := must(tk2, channelmcp.Args{
		Action:    "update",
		TopicID:   created.ID,
		DoneMeans: strPtr("tests pass"),
		Status:    "resolved",
	})
	var updatedResp topicResponse
	if err := json.Unmarshal([]byte(updatedText), &updatedResp); err != nil {
		t.Fatalf("decode update response: %v\n%s", err, updatedText)
	}
	if updatedResp.Topic.Status != TopicResolved || updatedResp.Topic.DoneMeans != "tests pass" || updatedResp.Topic.Title != created.Title {
		t.Fatalf("unexpected updated topic: %+v", updatedResp.Topic)
	}
	if stored, err := h.store.GetTopic(created.ID); err != nil || stored.Status != TopicResolved || stored.DoneMeans != "tests pass" {
		t.Fatalf("persisted updated topic = %+v err=%v", stored, err)
	}
	mainTop, ok := ch.MainTopic()
	if !ok {
		t.Fatal("missing main topic")
	}
	if res := call(tk2, channelmcp.Args{Action: "update", TopicID: mainTop.ID, Status: "resolved"}); res.Error != "cannot resolve the main channel feed topic" {
		t.Fatalf("main topic resolve result = %+v", res)
	}

	assignedText := must(tk2, channelmcp.Args{
		Action:  "assign",
		TopicID: created2.ID,
		Target:  b.Handle,
		Text:    "review export",
	})
	var assignedResp topicResponse
	if err := json.Unmarshal([]byte(assignedText), &assignedResp); err != nil {
		t.Fatalf("decode assign response: %v\n%s", err, assignedText)
	}
	if assignedResp.TopicID != created2.ID || len(assignedResp.Assignments) != 1 || !assignedResp.Assignments[0].QueuedUntilTurnEnd {
		t.Fatalf("unexpected assign response: %+v", assignedResp)
	}
	if req, ok := d.pop(); ok {
		t.Fatalf("follow-up assignment woke before turn end: %+v", req)
	}

	otherCh, err := h.store.CreateChannel(Channel{ProjectKey: "other-project", Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	otherTop, err := h.store.CreateTopic(Topic{ChannelID: otherCh.ID, Title: "other topic", Kind: TopicGeneral})
	if err != nil {
		t.Fatal(err)
	}
	if res := call(tk2, channelmcp.Args{Action: "assign", TopicID: otherTop.ID, Target: b.Handle, Text: "hack"}); res.Error == "" {
		t.Fatal("cross-channel assign was accepted")
	}
	if res := call(tk2, channelmcp.Args{Action: "assign", TopicID: created.ID, Target: b.Handle, Text: "resolved"}); res.Error != "target topic is resolved" {
		t.Fatalf("resolved target assign result = %+v", res)
	}
	if res := call(tk2, channelmcp.Args{Action: "assign", TopicID: top.ID, Target: a.Handle, Text: "self"}); res.Error == "" {
		t.Fatal("same-topic self assignment was accepted")
	}

	var listResp struct {
		Topics []Topic `json:"topics"`
	}
	if err := json.Unmarshal([]byte(must(tk2, channelmcp.Args{Action: "list", Status: "resolved"})), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Topics) != 1 || listResp.Topics[0].ID != created.ID {
		t.Fatalf("resolved list = %+v", listResp.Topics)
	}
	listResp.Topics = nil
	if err := json.Unmarshal([]byte(must(tk2, channelmcp.Args{Action: "list", Text: "LOGIN"})), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Topics) != 1 || listResp.Topics[0].ID != created.ID {
		t.Fatalf("text list = %+v", listResp.Topics)
	}
	listResp.Topics = nil
	if err := json.Unmarshal([]byte(must(tk2, channelmcp.Args{Action: "list", Status: "open", Text: "export"})), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Topics) != 1 || listResp.Topics[0].ID != created2.ID {
		t.Fatalf("open text list = %+v", listResp.Topics)
	}

	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "follow-up complete")
	wokenReq, ok := d.pop()
	if !ok || wokenReq.Member.ID != b.ID || wokenReq.Topic.ID != created2.ID {
		t.Fatalf("missing follow-up wake in open topic: ok=%v req=%+v", ok, wokenReq)
	}
	h.OnTurnDone(ctx, ch.ID, created2.ID, b.ID, "reviewed")
	for {
		if _, ok := d.pop(); !ok {
			break
		}
	}

	// Per-turn creation cap.
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "bulk topics", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req3, ok := d.pop()
	if !ok || req3.Member.ID != a.ID {
		t.Fatalf("missing third turn: ok=%v req=%+v", ok, req3)
	}
	tk3 := tkFor(req3)
	beforeTopics, err := h.store.ListTopics(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxTopicsPerTurn {
		must(tk3, channelmcp.Args{Action: "create", Title: fmt.Sprintf("cap-%d", i)})
	}
	if res := call(tk3, channelmcp.Args{Action: "create", Title: "cap-overflow"}); res.Error == "" {
		t.Fatal("sixth topic creation in one turn was accepted")
	}
	afterTopics, err := h.store.ListTopics(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterTopics) != len(beforeTopics)+maxTopicsPerTurn {
		t.Fatalf("topic count after cap = %d, before = %d", len(afterTopics), len(beforeTopics))
	}
	for _, tp := range afterTopics {
		if tp.Title == "cap-overflow" {
			t.Fatal("rejected topic left an orphan row")
		}
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "bulk complete")

	// Relay hop cap rejects cross-topic dispatch before creating a topic.
	guarded, err := h.store.CreateChannel(Channel{ProjectKey: "guarded-project", Name: "guarded", MaxAutoHops: 1})
	if err != nil {
		t.Fatal(err)
	}
	guardedTop, ok := guarded.MainTopic()
	if !ok {
		t.Fatal("missing guarded main topic")
	}
	ga, err := h.store.AddMember(Member{ChannelID: guarded.ID, Handle: "dev-a", DisplayName: "Dev A", AgentKind: "claudeCode", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	gb, err := h.store.AddMember(Member{ChannelID: guarded.ID, Handle: "qa-b", DisplayName: "QA B", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SendUserMessageWithMentions(ctx, guarded.ID, guardedTop.ID, "start guarded", []string{ga.ID}, nil); err != nil {
		t.Fatal(err)
	}
	gaReq, ok := d.pop()
	if !ok || gaReq.Member.ID != ga.ID {
		t.Fatalf("missing guarded first turn: ok=%v req=%+v", ok, gaReq)
	}
	h.OnTurnDone(ctx, guarded.ID, guardedTop.ID, ga.ID, "[[请求:@"+gb.Handle+" check]]")
	gbReq, ok := d.pop()
	if !ok || gbReq.Member.ID != gb.ID {
		t.Fatalf("missing guarded relay turn: ok=%v req=%+v", ok, gbReq)
	}
	guardedBefore, err := h.store.ListTopics(guarded.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res := call(tkFor(gbReq), channelmcp.Args{Action: "create", Title: "hop blocked", Targets: targetsPtr([]string{ga.Handle}), Text: "work"}); res.Error != "relay hop limit reached" {
		t.Fatalf("hop cap result = %+v", res)
	}
	guardedAfter, err := h.store.ListTopics(guarded.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(guardedAfter) != len(guardedBefore) {
		t.Fatalf("hop-rejected create leaked a topic: before=%d after=%d", len(guardedBefore), len(guardedAfter))
	}
	h.OnTurnDone(ctx, guarded.ID, guardedTop.ID, gb.ID, "checked")

	// DM channels reject topic write actions but still allow list.
	dm, err := h.store.CreateChannel(Channel{
		Kind: ChannelDM,
		Name: "dm-topic",
		Members: []Member{{
			Handle:      "bot",
			DisplayName: "Bot",
			AgentKind:   "claudeCode",
			WorkDir:     t.TempDir(),
			Enabled:     true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dmTop, ok := dm.MainTopic()
	if !ok || len(dm.Members) != 1 {
		t.Fatalf("dm setup = %+v ok=%v", dm, ok)
	}
	if _, err := h.SendUserMessage(ctx, dm.ID, dmTop.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	dmReq, ok := d.pop()
	if !ok || dmReq.Member.ID != dm.Members[0].ID {
		t.Fatalf("missing dm turn: ok=%v req=%+v", ok, dmReq)
	}
	dmTk := tkFor(dmReq)
	for _, args := range []channelmcp.Args{
		{Action: "create", Title: "dm topic"},
		{Action: "assign", TopicID: dmTop.ID, Target: dm.Members[0].Handle, Text: "work"},
		{Action: "update", TopicID: dmTop.ID},
	} {
		if res := call(dmTk, args); res.Error != "topic management is only available in group channels" {
			t.Fatalf("dm %s result = %+v", args.Action, res)
		}
	}
	if res := call(dmTk, channelmcp.Args{Action: "list"}); res.Error != "" || !strings.Contains(res.Text, dmTop.ID) {
		t.Fatalf("dm list result = %+v", res)
	}
}

func TestTopicManageRejectsStaleTicket(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "start"); err != nil {
		t.Fatal(err)
	}
	req, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "ok")
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "next"); err != nil {
		t.Fatal(err)
	}
	done := "updated"
	calls := []channelmcp.Call{
		{Name: "topic_manage", Args: channelmcp.Args{Action: "create", Title: "stale topic"}},
		{Name: "topic_manage", Args: channelmcp.Args{Action: "assign", TopicID: top.ID, Target: b.Handle, Text: "stale work"}},
		{Name: "topic_manage", Args: channelmcp.Args{Action: "update", TopicID: top.ID, DoneMeans: &done}},
	}
	for _, call := range calls {
		for _, id := range []int64{0, req.MessageID} {
			res := h.ChannelTool("", channelmcp.Ticket{ID: req.SessionKey, Turn: id, Attempt: req.Attempt}, call)
			if res.Error != "expired or inactive turn" {
				t.Fatalf("accepted stale ticket for %s turn=%d: %+v", call.Args.Action, id, res)
			}
		}
	}
	next, _ := d.pop()
	h.CancelMember(c.ID, top.ID, a.ID)
	if err := h.ResendMessage(ctx, c.ID, top.ID, next.MessageID); err != nil {
		t.Fatal(err)
	}
	retried, ok := d.pop()
	if !ok || retried.MessageID != next.MessageID || retried.Attempt == next.Attempt {
		t.Fatal("missing retry")
	}
	oldTk := channelmcp.Ticket{ID: next.SessionKey, Turn: next.MessageID, Attempt: next.Attempt}
	validTk := channelmcp.Ticket{ID: retried.SessionKey, Turn: retried.MessageID, Attempt: retried.Attempt}
	for _, call := range calls {
		if res := h.ChannelTool("", oldTk, call); res.Error != "expired or inactive turn" {
			t.Fatalf("old attempt accepted for %s: %+v", call.Args.Action, res)
		}
		if res := h.ChannelTool("", channelmcp.Ticket{ID: validTk.ID, Turn: validTk.Turn, Attempt: "stale-attempt"}, call); res.Error != "expired or inactive turn" {
			t.Fatalf("wrong attempt accepted for %s: %+v", call.Args.Action, res)
		}
	}

	h.mu.Lock()
	live := h.live[validTk.ID]
	if live == nil {
		h.mu.Unlock()
		t.Fatal("missing live turn")
	}
	live.finishing = true
	h.mu.Unlock()
	for _, call := range calls {
		if res := h.ChannelTool("", validTk, call); res.Error != "expired or inactive turn" {
			t.Fatalf("finishing turn accepted for %s: %+v", call.Args.Action, res)
		}
	}
	h.mu.Lock()
	live.finishing = false
	h.mu.Unlock()

	top.Status = TopicResolved
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if res := h.ChannelTool("", validTk, call); res.Error != "topic resolved" {
			t.Fatalf("resolved topic accepted for %s: %+v", call.Args.Action, res)
		}
	}
}

func TestChannelMCPFollowupReview(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "并行", []string{a.ID, b.ID}, nil)
	d.pop()
	d.pop()
	ticket := channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, a.ID), Turn: h.MemberStatus(ch.ID, top.ID, a.ID).ActiveMsgID}
	send := func(mode, text, status string) {
		t.Helper()
		res := h.ChannelTool("", ticket, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Target: b.Handle, Mode: mode, Text: text, Immediate: mode != "followup"}})
		if res.Error != "" || !strings.Contains(res.Text, `"delivery":"`+status+`"`) {
			t.Fatalf("%s: %+v", mode, res)
		}
	}
	send("notify", "仅供参考", "published_only")
	send("followup", "补充检查", "queued")
	send("assign_review", "汇总结果", "queued")
	if _, ok := d.pop(); ok {
		t.Fatal("busy member interrupted")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "已安排")
	for _, want := range []string{"补充检查", "汇总结果"} {
		h.OnTurnDone(ctx, ch.ID, top.ID, b.ID, "上一项结束")
		req, ok := d.pop()
		if !ok || req.Member.ID != b.ID || !strings.Contains(req.Prompt, "assignment: "+want) {
			t.Fatalf("missing followup %s: %s", want, req.Prompt)
		}
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, b.ID, "已汇总")
	req, ok := d.pop()
	if !ok || req.Member.ID != a.ID || !strings.Contains(req.Prompt, "Summarize confirmed progress") {
		t.Fatalf("missing review: %s", req.Prompt)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "验收通过")
	if _, ok := d.pop(); ok {
		t.Fatal("review loop")
	}
}

func TestReviewRelayGuards(t *testing.T) {
	_, _, ch, _, a, b := team(t)
	assignment := WorkTurn{ID: 2, Root: 1, Member: a.ID, Action: "member_assign", DispatchMode: "assign_review", Requests: []Request{{Member: b.ID, Text: "检查"}}}
	for _, tc := range []string{"paused", "limit", "once", "manual", "ordinary", "wrongRoot", "disabled", "normal"} {
		t.Run(tc, func(t *testing.T) {
			c := ch
			w := Workspace{Turns: []WorkTurn{assignment}}
			reply := WorkTurn{ID: 3, Trigger: 2, Root: 1, Group: "reply", Hop: 1, Member: b.ID}
			switch tc {
			case "paused":
				reply.Stop = "暂停"
			case "limit":
				c.MaxAutoHops = 1
			case "once":
				w.Mode = "once"
			case "manual":
				w.Turns = append(w.Turns, WorkTurn{Group: "reply", Member: b.ID, Requests: []Request{{Member: a.ID}}})
			case "ordinary":
				w.Turns[0].DispatchMode = "assign"
			case "wrongRoot":
				reply.Root = 9
			case "disabled":
				c.Members = []Member{b}
			}
			_, targets := w.interpret(c, b, &reply, "检查完成")
			if tc == "normal" {
				if len(targets) != 1 || targets[0].ID != a.ID {
					t.Fatal("missing reviewer")
				}
			} else if len(targets) != 0 {
				t.Fatal("unexpected callback")
			}
		})
	}
}
