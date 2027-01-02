package channels

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func team(t *testing.T) (*Hub, *fakeDriver, Channel, Topic, Member, Member) {
	t.Helper()
	h, d, c, top, a := imagesTestHub(t)
	b, err := h.store.AddMember(Member{ChannelID: c.ID, Handle: "qa", DisplayName: "测试", AgentKind: "codex", WorkDir: "/tmp/b", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	c, err = h.store.GetChannel(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return h, d, c, top, a, b
}

func TestWorkspaceParallelLatePublication(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	msg, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "并行核实", []string{a.ID, b.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := d.pop()
	second, ok := d.pop()
	if !ok || first.MessageID >= second.MessageID {
		t.Fatal("expected both members")
	}
	h.CompleteTurn(ctx, c.ID, top.ID, b.ID, "初步分析出队重复", 47, &acp.Cost{Amount: 0.01, Currency: "USD"})
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, fmt.Sprintf("晚到日志，已排除 #%d\n[[通知:@qa 已更新]]", second.MessageID))
	if _, ok := d.pop(); ok {
		t.Fatal("notification triggered work")
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil || len(w.Digest()) != 2 || w.Turn(first.MessageID).Root != msg.ID || len(w.Notes) != 0 || w.Tokens != 47 || w.Costs["USD"] != 0.01 {
		t.Fatalf("digest %+v %v", w, err)
	}
	h.SendUserMessage(ctx, c.ID, top.ID, "@qa 继续")
	next, _ := d.pop()
	if !strings.Contains(next.Prompt, fmt.Sprintf("#%d 开发主力", first.MessageID)) && !strings.Contains(next.Prompt, fmt.Sprintf("#%d @", first.MessageID)) {
		t.Fatalf("missed late reply: %s", next.Prompt)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "@dev 已收到")
	if _, ok := d.pop(); ok {
		t.Fatal("mention triggered work")
	}
}

func TestWorkspaceDecisionAndDedup(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	top.ExecMode = "read_only"
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	root, _ := h.SendUserMessage(ctx, c.ID, top.ID, "调查日志")
	first, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[请求:@qa 查日志]]")
	second, ok := d.pop()
	if !ok || !strings.Contains(second.Prompt, "调查日志") || !strings.Contains(second.Prompt, "Read-only investigation") {
		t.Fatal(second.Prompt)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "[[请求:@dev 核对]]")
	third, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[请求:@qa 查 日志。]]")
	if _, ok := d.pop(); ok {
		t.Fatal("duplicate work launched")
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil || w.Turn(third.MessageID).Skipped != "重复" || w.Turn(second.MessageID).Trigger != first.MessageID || w.Turn(third.MessageID).Root != root.ID {
		t.Fatalf("trace %+v %v", w, err)
	}
	h.SendUserMessage(ctx, c.ID, top.ID, "继续")
	d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[请求:@qa 修改代码]]")
	if _, ok := d.pop(); ok {
		t.Fatal("scope leaked")
	}
	h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "继续", []string{a.ID, b.ID}, nil)
	d.pop()
	d.pop()
	for _, m := range []Member{a, b} {
		h.OnTurnDone(ctx, c.ID, top.ID, m.ID, "[[待决:选择哪一个方案？]]\n[[请求:@qa 核对]]")
	}
	if _, ok := d.pop(); ok {
		t.Fatal("decision launched work")
	}
	w, err = h.store.Workspace(top.ID)
	if err != nil || len(w.Notes) != 1 {
		t.Fatalf("duplicate decision %+v %v", w.Notes, err)
	}
	if err = h.store.CloseNote(top.ID, w.Notes[0]); err != nil {
		t.Fatal(err)
	}
	w, _ = h.store.Workspace(top.ID)
	if w.Notes[0].Kind != "已处理" {
		t.Fatal(w.Notes)
	}
}

func TestWorkspaceRecallAndRetry(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	h.SendUserMessage(ctx, c.ID, top.ID, "核对订单")
	first, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "唯一证据abc")
	h.SendUserMessage(ctx, c.ID, top.ID, "@qa 查看")
	d.pop()
	h.OnTurnError(c.ID, top.ID, b.ID, "failed")
	h.SendUserMessage(ctx, c.ID, top.ID, "@qa 再试")
	next, _ := d.pop()
	if !strings.Contains(next.Prompt, "唯一证据abc") {
		t.Fatal("failure swallowed unread data")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, fmt.Sprintf("[[lookup:#%d]]", first.MessageID))
	recall, ok := d.pop()
	if !ok || recall.Member.ID != b.ID || !strings.Contains(recall.Prompt, "唯一证据abc") || !strings.Contains(recall.Prompt, "Lookup results") {
		t.Fatal(recall.Prompt)
	}
	isolated, err := h.store.CreateTopic(Topic{ChannelID: c.ID, Title: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if other, err := h.store.Search(isolated.ID, "abc"); err != nil || strings.Contains(other, "唯一证据") {
		t.Fatal("topic leak")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "[[完成:已查到]]")
	if err := h.ClearTopic(c.ID, top.ID); err != nil {
		t.Fatal(err)
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil || len(w.Turns) != 0 || len(w.Notes) != 0 {
		t.Fatal("clear left workspace records")
	}
}

func TestWorkspaceRelayPolicies(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	for _, mode := range []string{"once", "direct"} {
		if err := h.store.SetStopMode(top.ID, mode); err != nil {
			t.Fatal(err)
		}
		h.SendUserMessage(ctx, c.ID, top.ID, "查一下")
		d.pop()
		h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[请求:@qa 调查]]")
		if mode == "once" {
			if _, ok := d.pop(); !ok {
				t.Fatal("first hop lost")
			}
			h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "[[请求:@dev 继续]]")
		}
		if _, ok := d.pop(); ok {
			t.Fatal("policy ignored")
		}
	}
}

func TestWorkspaceLegacyReadAndStats(t *testing.T) {
	h, _, ch, top, a, _ := team(t)
	s := h.store
	old, err := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, SenderID: "old", Text: "old", Tools: []ToolSummary{{Name: "lookup"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateTopicMemberLastSeen(top.ID, a.ID, old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DELETE FROM channel_workspace_version; DELETE FROM channel_publications;"); err != nil {
		t.Fatal(err)
	}
	if err = initWorkspace(s.db); err != nil {
		t.Fatal(err)
	}
	if err = initWorkspace(s.db); err != nil {
		t.Fatal(err)
	}
	delta, _, err := s.unread(top.ID, a.ID, 0, 0)
	if err != nil || len(delta) != 0 {
		t.Fatalf("legacy replay %v %v", delta, err)
	}
	w, err := s.Workspace(top.ID)
	if err != nil || w.Tools != 1 {
		t.Fatal(w, err)
	}
}

func TestWorkspaceQueuedReceivesNewEvidence(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	h.SendUserMessage(ctx, c.ID, top.ID, "先看日志")
	d.pop()
	h.SendUserMessage(ctx, c.ID, top.ID, "@qa 核实")
	d.pop()
	h.SendUserMessage(ctx, c.ID, top.ID, "跟进")
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "第三方证据")
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "第一轮完成")
	next, ok := d.pop()
	if !ok || !strings.Contains(next.Prompt, "第三方证据") || !strings.Contains(next.Prompt, "跟进") {
		t.Fatal(next.Prompt)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "确认后我再处理。请 @qa 查日志")
	if _, ok = d.pop(); ok {
		t.Fatal("waiting message started a relay")
	}
}

func TestWorkspaceConcurrentRequests(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	m, err := h.store.AddMember(Member{ChannelID: c.ID, Handle: "third", AgentKind: "codex", WorkDir: "/tmp/c", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "核对", []string{a.ID, b.ID}, nil)
	d.pop()
	d.pop()
	done := make(chan bool, 2)
	for _, member := range []Member{a, b} {
		go func() {
			h.OnTurnDone(ctx, c.ID, top.ID, member.ID, "[[请求:@third 核对同一问题]]")
			done <- true
		}()
	}
	<-done
	<-done
	if _, ok := d.pop(); !ok || h.MemberStatus(c.ID, top.ID, m.ID).Queued != 0 {
		t.Fatal("expected one request")
	}
}

func TestWorkspaceRepeatedReportPreservesNewEvidence(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	report := strings.Repeat("同一买家的两份会话，已逐条核实。", 10)
	h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "并行检查", []string{a.ID, b.ID}, nil)
	first, _ := d.pop()
	second, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, report)
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, report+"\n\n全新发现")
	found, err := h.store.Search(top.ID, fmt.Sprintf("#%d", second.MessageID))
	if err != nil || strings.Contains(found, report) || !strings.Contains(found, "全新发现") || !strings.Contains(found, fmt.Sprintf("同 #%d", first.MessageID)) {
		t.Fatal(found, err)
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := WorkTurn{Root: w.LatestID}
	if result := w.compactReport(&r, report); result == report || r.RepeatOf != first.MessageID {
		t.Fatal("repeat not linked")
	}
	other := WorkTurn{Root: w.LatestID + 1}
	if w.compactReport(&other, report) != report {
		t.Fatal("collapsed independent request")
	}
}

func TestWorkspaceTaskRelationsAutoSummaryAndMemberSync(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()

	rootMsg, err := h.SendUserMessage(ctx, c.ID, top.ID, "修复登录超时并验收")
	if err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok {
		t.Fatal("expected first dispatch")
	}
	h.CompleteTurn(ctx, c.ID, top.ID, a.ID, "已修复超时逻辑\n[[请求:@qa 验收编译]]", 1200, nil)
	second, ok := d.pop()
	if !ok || second.Member.ID != b.ID {
		t.Fatalf("expected qa relay, got %+v %v", second, ok)
	}
	// Post a verification report turn and complete qa's turn with a pending decision.
	if _, err := h.store.AppendMessage(Message{
		ChannelID:  c.ID,
		TopicID:    top.ID,
		SenderType: SenderMember,
		SenderID:   b.ID,
		SenderName: b.Label(),
		Source:     "channel_mcp",
		Text:       "验证通过",
		Status:     MessageDone,
	}); err != nil {
		t.Fatal(err)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "[[待决:是否立即发布热修？]]\n验收通过")

	// Send one more message that only a hasn't read yet to verify unread sync delta.
	followMsg, err := h.SendUserMessage(ctx, c.ID, top.ID, "@qa 准备发布")
	if err != nil {
		t.Fatal(err)
	}
	d.pop()

	w, err := h.store.Workspace(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	rels := w.TaskRelations()
	if len(rels) < 2 {
		t.Fatalf("expected at least 2 task relations, got %+v", rels)
	}
	// Find the first root chain.
	var found *TaskRelation
	for i := range rels {
		if rels[i].RootID == rootMsg.ID {
			found = &rels[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("missing root chain #%d in %+v", rootMsg.ID, rels)
	}
	if len(found.Assignees) != 2 {
		t.Fatalf("expected 2 assignees, got %+v", found.Assignees)
	}
	if found.Status != "待决" {
		t.Fatalf("expected 待决 status due to unresolved decision, got %q", found.Status)
	}
	if !strings.Contains(found.Result, "验收通过") && !strings.Contains(found.Result, "已修复超时逻辑") {
		t.Fatalf("unexpected result: %q", found.Result)
	}

	top.Verify = Verify{State: VerifyPass}
	sum := w.AutoSummary(top)
	if sum.GoalID != rootMsg.ID || !strings.Contains(sum.Goal, "修复登录超时") {
		t.Fatalf("unexpected goal: %+v", sum)
	}
	if len(sum.Progress) == 0 || len(sum.Blockers) == 0 || len(sum.Conclusions) == 0 || len(sum.NextSteps) == 0 {
		t.Fatalf("incomplete auto summary: %+v", sum)
	}
	formatted := sum.FormatText()
	for _, want := range []string{"目标", "进展", "阻塞", "结论", "下一步", "验收命令已通过"} {
		if !strings.Contains(formatted, want) {
			t.Fatalf("formatted summary missing %q:\n%s", want, formatted)
		}
	}

	syncMap, latestSeq, latestMsgID, err := h.store.ListTopicMemberSync(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if latestSeq == 0 || latestMsgID < followMsg.ID {
		t.Fatalf("unexpected latest publication seq=%d msg=%d", latestSeq, latestMsgID)
	}
	syncA, okA := syncMap[a.ID]
	if !okA || syncA.LastSeenMsgID == 0 || syncA.UnreadCount == 0 {
		t.Fatalf("expected member a to have synced cursor and unread messages after #%d, got %+v (first=%d)", followMsg.ID, syncA, first.MessageID)
	}
}

func TestReadOnlyOnlyByTopicSwitch(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()

	// Message text must reach the agent without changing execution permissions.
	h.SendUserMessage(ctx, c.ID, top.ID, "只读调查，不要改代码")
	first, _ := d.pop()
	if first.ReadOnly || !strings.Contains(first.Prompt, "不要改代码") || strings.Contains(first.Prompt, "Read-only investigation") {
		t.Fatal("message changed execution mode or lost user instructions")
	}
	// Prose mentioning confirmation phrase must NOT falsely log 待决 or stop relay.
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "分析完成：后续需要用户确认是否采用方案A，但目前无阻塞。\n[[请求:@qa 补充日志]]")
	second, ok := d.pop()
	if !ok || second.Member.ID != b.ID {
		t.Fatalf("prose confirmation phrase falsely stopped relay; got ok=%v req=%+v", ok, second)
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range w.Notes {
		if n.Kind == "待决" {
			t.Fatalf("prose falsely recorded 待决 note: %+v", n)
		}
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "日志已补充")

	if second.ReadOnly {
		t.Fatal("relay inferred read-only from text")
	}
	top.ExecMode = "read_only"
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	h.SendUserMessage(ctx, c.ID, top.ID, "修改这个文件")
	fourth, ok := d.pop()
	if !ok || !fourth.ReadOnly || !strings.Contains(fourth.Prompt, "Read-only investigation") {
		t.Fatalf("expected Topic.ExecMode=read_only to force ReadOnly, got ok=%v ro=%v", ok, fourth.ReadOnly)
	}
	top.ExecMode = ""
	if _, err = h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[请求:@qa 复查结果]]")
	next, ok := d.pop()
	if !ok || next.ReadOnly || strings.Contains(next.Prompt, "Read-only investigation") {
		t.Fatal("relay inherited disabled read-only mode")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "已复查")
	h.SendUserMessage(ctx, c.ID, top.ID, "继续")
	next, ok = d.pop()
	if !ok || next.ReadOnly {
		t.Fatal("continued in read-only mode")
	}

}

func TestChannelAgentSwitch(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()
	send := func(body string) TurnRequest {
		t.Helper()
		if _, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, body, []string{a.ID}, nil); err != nil {
			t.Fatal(err)
		}
		req, ok := d.pop()
		if !ok {
			t.Fatal("missing request")
		}
		h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
		return req
	}
	if send("只分析，不写代码").ReadOnly {
		t.Fatal("inferred read-only from text")
	}
	if send("只改 msg.Images；不要改 Image.ID。\n从master新建分支来完成这个需求").ReadOnly {
		t.Error("field exclusion blocked implementation")
	}
	a.AgentKind = "omp"
	if _, changed, err := h.store.UpdateMember(a); err != nil || !changed {
		t.Fatal(changed, err)
	}
	next := send("继续")
	if !next.ResetSession || next.ResumeSessionID != "" || next.Member.AgentKind != "omp" {
		t.Error("reused previous agent")
	}
	if next.ReadOnly {
		t.Error("continued in read-only mode")
	}

}

func TestSearchTopicMessageIDs(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "find-ch"})
	if err != nil {
		t.Fatal(err)
	}
	topID := ch.Topics[0].ID
	mText, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: topID, SenderType: SenderUser,
		SenderName: "Alice", Text: "排查 NeedleKey 问题", Status: MessageDone,
	})
	if err != nil {
		t.Fatal(err)
	}
	mTool, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: topID, SenderType: SenderMember,
		SenderName: "DevBot", SenderHandle: "devbot", Text: "已查完",
		Tools:  []ToolSummary{{Name: "bash", Command: "rg foo", Output: "hit NEEDLEKEY line 12"}},
		Status: MessageDone,
	})
	if err != nil {
		t.Fatal(err)
	}
	mErr, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: topID, SenderType: SenderMember,
		SenderName: "ErrBot", Error: "timeout reading token", Status: MessageError,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherTop, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "other", Kind: TopicGeneral, Status: TopicOpen})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: otherTop.ID, SenderType: SenderUser,
		Text: "needlekey in another topic", Status: MessageDone,
	}); err != nil {
		t.Fatal(err)
	}

	got, err := st.SearchTopicMessageIDs(topID, "needlekey", 0)
	if err != nil || len(got) != 2 || got[0] != mText.ID || got[1] != mTool.ID {
		t.Fatalf("needlekey = %v err=%v, want [%d %d]", got, err, mText.ID, mTool.ID)
	}
	got, err = st.SearchTopicMessageIDs(topID, "needlekey", mTool.ID)
	if err != nil || len(got) != 1 || got[0] != mText.ID {
		t.Fatalf("beforeID = %v err=%v, want [%d]", got, err, mText.ID)
	}
	got, err = st.SearchTopicMessageIDs(topID, "timeout reading", 0)
	if err != nil || len(got) != 1 || got[0] != mErr.ID {
		t.Fatalf("error search = %v err=%v, want [%d]", got, err, mErr.ID)
	}
	got, err = st.SearchTopicMessageIDs(topID, "alice", 0)
	if err != nil || len(got) != 1 || got[0] != mText.ID {
		t.Fatalf("sender search = %v err=%v, want [%d]", got, err, mText.ID)
	}
	got, err = st.SearchTopicMessageIDs(topID, fmt.Sprintf("#%d", mErr.ID), 0)
	if err != nil || len(got) != 1 || got[0] != mErr.ID {
		t.Fatalf("#id search = %v err=%v, want [%d]", got, err, mErr.ID)
	}
}

// workerChannel converts a legacy lead fixture into a specialist-only group
// for scenarios exercising execution, not coordination.
func workerChannel(t *testing.T, h *Hub, ch Channel) Channel {
	t.Helper()
	ch.LeadMemberID = ""
	out, err := h.store.UpdateChannel(ch)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
