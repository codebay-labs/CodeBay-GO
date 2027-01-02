package app

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestChannelWorkspaceDock(tst *testing.T) {
	a, ch, vm, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	store := h.store
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = dockMinWidth
	a.dockSt().widthRestored = true
	id := ch.Topics[0].ID
	h.hub.SendUserMessage(context.Background(), ch.ID, id, "@dev 排查")
	h.settle()
	h.hub.OnTurnDone(context.Background(), ch.ID, id, vm.ID, "有新发现")
	h.settle()
	tt := ui.NewTester(a.View, 1400, 1120)
	tt.Frame()
	if err := tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { d := a.channels.dock.deliverables; return d != nil && d.loaded && len(d.items) > 0 }, "unified task list")
	if tt.HasText("话题工作区") || !tt.HasText("成果中心") {
		tst.Fatal(tt.Texts())
	}
	if err := tt.Click(t("查看阶段", "Open stage")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { d := a.channels.dock.deliverables; return d.stage != nil && d.stage.loaded }, "task stage evidence")
	if !tt.HasText("有新发现") || !tt.HasText("原始需求") {
		tst.Fatal(tt.Texts())
	}
	if err := tt.Click(t("话题详情", "Topic details")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("群聊设置"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("只接力一轮"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("任务分派"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("编译验收"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("@Mac"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("共享与行为"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("切换共享文件"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("基础与协作"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	a.channels.chModalCollab.Instructions = "统一回报验收结果"
	if !a.commitChannelModal() {
		tst.Fatal(a.channels.chModalErr)
	}
	w, err := store.GetChannel(ch.ID)
	if err != nil || w.Collaboration.Mode != "once" || w.Collaboration.Instructions != "统一回报验收结果" || w.Collaboration.Builder == "" || !w.Collaboration.DisableSharedFiles {
		tst.Fatal(w, err)
	}
}

func TestChannelAdvancedPreferences(tst *testing.T) {
	a, ch, _, m := policyTestApp(tst, nil)
	store := daemonFor(tst, a).store
	m.Persona = "  核实原始证据，完成后 @Mac  "
	m.Skills = []string{"my-skill"}
	m.SkillMode = channels.SkillManual
	m, _, err := store.UpdateMember(m)
	if err != nil {
		tst.Fatal(err)
	}
	a.openEditMemberModal(m)
	tt := ui.NewTester(a.channelsModals, 1000, 850)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("职责与技能")
	if a.channels.memAdvancedOpen || tt.HasText("快捷引用") || tt.HasText("人设与协作指令") {
		tst.Fatal(tt.Texts())
	}
	tt.Scroll(ui.Point{X: 500, Y: 500}, 0, 120)
	tt.Frame()
	click("高级设置")
	if !a.channels.memAdvancedOpen || a.channels.memModalPersona != m.Persona {
		tst.Fatal("missing custom instructions")
	}
	click("自动发现")
	if !a.commitMemberModal() {
		tst.Fatal(a.channels.memModalErr)
	}
	saved, err := store.GetMember(m.ID)
	if err != nil || saved.EffectiveSkillMode() != channels.SkillAuto || saved.Persona != m.Persona || len(saved.Skills) != 1 {
		tst.Fatal(saved, err)
	}
	a.openAddMemberModal(ch.ID)
	if a.channels.memAdvancedOpen || a.channels.memModalPersona != "" || a.channels.memSkillMode != channels.SkillAuto {
		tst.Fatal("leaked previous editor state")
	}
	a.channels.memModalDisplay = "数据核对员"
	a.channels.memModalWorkDir = m.WorkDir
	a.channels.memModalRole = "负责测试数据核对"
	if !a.commitMemberModal() {
		tst.Fatal(a.channels.memModalErr)
	}
	fresh, err := store.GetChannel(ch.ID)
	if err != nil || len(fresh.Members) != 3 {
		tst.Fatal(fresh, err)
	}
	created := fresh.Members[2]
	if created.Handle == "" || created.EffectiveSkillMode() != channels.SkillAuto || created.Persona != "" || created.Role != "负责测试数据核对" {
		tst.Fatal(created)
	}
}

func TestChannelCustomRouteEditor(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	store := daemonFor(tst, a).store
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = dockMinWidth
	a.dockSt().widthRestored = true
	tt := ui.NewTester(a.View, 1400, 1250)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("群聊设置")
	click("任务分派")
	if !a.channels.chModalOpen || a.channels.chModalTab != 1 {
		tst.Fatal("expected channel settings modal on routing tab")
	}
	for _, label := range []string{"基础与协作", "任务分派", "共享与行为", "飞书与规则"} {
		if !tt.HasText(label) {
			tst.Fatal("missing tab", label)
		}
	}
	click("添加任务类型")
	a.channels.chRouteAddName = " Data   QA "
	a.channels.chRouteKeywords = "Trace， JD、复查"
	a.channels.chRouteDescription = "负责订单日志"
	tt.Frame()
	click("保存类型")
	got, err := store.GetChannel(ch.ID)
	if err != nil || len(got.Collaboration.Routes) != 4 {
		tst.Fatal(got.Collaboration, err)
	}
	route := got.Collaboration.Routes[3]
	if route.Name != "Data QA" || route.Description != "负责订单日志" || len(route.Keywords) != 3 {
		tst.Fatal(route)
	}
	click("编辑任务类型 Data QA")
	if a.channels.chRouteDescription != route.Description {
		tst.Fatal("editing lost existing values")
	}
	a.channels.chRouteAddName = "开发任务"
	tt.Frame()
	click("保存类型")
	if !a.channels.chRouteAddOpen || a.channels.chRouteError == "" {
		tst.Fatal("duplicate task was accepted")
	}
}

func TestChannelDockTopicCard(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	// The daemon does not allow resolving the channel's main topic, so exercise
	// the status controls on an ordinary topic.
	top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "排查导出一致性"})
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, top.ID)
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(label, err, tt.Texts())
		}
		tt.Frame()
	}
	if tt.HasText("自动接力上限") || !tt.HasText("阶段成果") || tt.HasText("共享文件") {
		tst.Fatal("inline settings controls should not clutter the dock")
	}
	click("群聊设置")
	if !a.channels.chModalOpen || a.channels.chModalTab != 0 {
		tst.Fatal("settings modal did not open on general tab")
	}
	a.channels.chModalOpen = false
	tt.Frame()
	click("暂停接力")
	waitUntil(tst, tt, func() bool {
		return tt.HasText("接力已暂停") && h.hub.IsTopicPaused(top.ID)
	}, "pause not reflected")
	click("恢复接力")
	click("完成话题")
	if !tt.HasText("已完成") || tt.HasText("暂停接力") {
		tst.Fatal("resolved state", tt.Texts())
	}
	click("重新打开")
	if !tt.HasText("进行中") || !tt.HasText("暂停接力") {
		tst.Fatal("reopened state", tt.Texts())
	}
	click("编辑当前话题")
	if !a.channels.topicModalOpen || a.channels.topicModalEditID != top.ID {
		tst.Fatal("wrong topic editor")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	click("会话操作")
	click("返回所属群聊")
	click("新建话题")
	if a.channels.draftTopicChannelID != ch.ID || tt.HasText("完成话题") {
		tst.Fatal("draft state", tt.Texts())
	}
}

func TestChannelDockIcons(t *testing.T) {
	for _, name := range []string{"pause", "play", "rotate-back", "list-checks", "panels-top-left", "edit-topic", "settings-2", "workflow", "shield-check", "asterisk", "waves"} {
		if Chrome(name) == nil {
			t.Errorf("missing or invalid channel icon %q", name)
		}
	}
}

func TestChannelWorkspacePhase4Features(tst *testing.T) {
	a, ch, vm, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 360
	a.dockSt().widthRestored = true
	topID := ch.Topics[0].ID

	h.hub.SendUserMessage(context.Background(), ch.ID, topID, "@dev 排查内存占用")
	h.settle()
	h.hub.CompleteTurn(context.Background(), ch.ID, topID, vm.ID, "定位到缓存未清理\n[[待决:是否将上限调整为 256MB？]]", 2400, nil)
	h.settle()

	// Simulate two ACP MetaEvent usage updates where context shrinks (compaction).
	sessKey := channels.SessionKey(ch.ID, topID, vm.ID)
	for _, used := range []uint64{80000, 42500} {
		payload, err := json.Marshal(acpservice.MetaEvent{
			ID:    sessKey,
			Usage: &acp.Usage{Used: used, Size: 128000},
		})
		if err != nil {
			tst.Fatal(err)
		}
		a.applyChannelAgentEvent(protocol.Event{Type: protocol.EventAgentMeta, Payload: payload})
	}
	h.refreshChannelsCache(ch.ID, topID)

	snap := a.channelSessionSnapshot(ch.ID, topID, vm.ID)
	if snap.UsageUsed != 42500 || snap.UsageSize != 128000 || snap.Compactions != 1 {
		tst.Fatalf("unexpected session usage snapshot: %+v", snap)
	}

	tt := ui.NewTester(a.View, 1400, 1200)
	tt.Frame()
	if tt.HasText(t("当前任务", "Current tasks")) {
		tst.Fatal("duplicate task overview", tt.Texts())
	}
	if err := tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool { v := a.channels.dock.deliverables; return v != nil && v.loaded && len(v.items) > 0 }, "unified stage list")
	stage := a.channels.dock.deliverables.items[0]
	a.openDeliverableTask(ch, ch.Topics[0], stage.RequestMessageID, stage.Title)
	waitUntil(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.focus != nil && d.focus.item != nil && tt.HasText("已处理")
	}, "pending decision in exact stage")
	if tt.HasText("话题工作区") || !tt.HasText("待你处理") {
		tst.Fatal(tt.Texts())
	}
	if err := tt.Click("已处理"); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d.focus.item != nil && len(d.focus.item.PendingNotes) == 0
	}, "decision cleared")
	if err := tt.Click(t("话题详情", "Topic details")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()

	// Open member detail and verify context + sync rows in Runtime status card.
	a.channels.dock.workOpen = false
	a.channels.dock.memberID = vm.ID
	tt.Frame()
	for _, want := range []string{"客户端上下文", "42k / 128k (33%)", "压缩与重置", "同步位置"} {
		if !tt.HasText(want) {
			tst.Fatalf("member detail missing %q: %v", want, tt.Texts())
		}
	}
}

func TestChannelWorkspaceKeepsScroll(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	top := ch.Topics[0]
	d := &channelDeliverableState{channelID: ch.ID, topicID: deliverableScope(ch, top), selected: true, loaded: true, expanded: map[string]bool{}}
	a.channels.dock.deliverables = d
	for i := 1; i <= 12; i++ {
		d.items = append(d.items, protocol.Deliverable{ID: fmt.Sprintf("stage-%d", i), StageID: fmt.Sprintf("stage-%d", i), Kind: "stage", TopicID: top.ID, ChannelID: ch.ID, RequestMessageID: int64(i), Title: fmt.Sprintf("任务 %02d", i), Status: "done", TaskStatus: "answered", TurnCount: 1})
	}
	tt := ui.NewTester(bindTestView(a, a.channelsDock), 420, 380)
	tt.Frame()
	pos := func(label string) float32 {
		tst.Helper()
		box, ok := tt.Find(label)
		if !ok {
			tst.Fatal(label, tt.Texts())
		}
		return box.Y
	}
	before := pos("任务 04")
	tt.Scroll(ui.Point{X: 210, Y: 260}, 0, 550)
	tt.Frame()
	after := pos("任务 04")
	if before-after < 100 {
		tst.Fatalf("expected a scrolled stage %v → %v", before, after)
	}
	a.notifyChannelsUI()
	tt.Frame()
	if got := pos("任务 04"); math.Abs(float64(got-after)) > 1 {
		tst.Fatalf("stage refresh moved %v → %v", after, got)
	}
	if tt.HasText("话题工作区") || tt.HasText(t("历史", "History")) {
		tst.Fatal(tt.Texts())
	}
}

func TestChannelDurationFormat(tst *testing.T) {
	cases := []struct {
		ms   int64
		want string
	}{
		{420, "420ms"},
		{8700, "8.7s"},
		{832000, "13m52s"},
		{3900000, "1h05m"},
	}
	for _, tc := range cases {
		if got := channelDuration(tc.ms); got != tc.want {
			tst.Fatalf("channelDuration(%d) = %q, want %q", tc.ms, got, tc.want)
		}
	}
}

func TestChannelContextUsageAndThreshold(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	store := h.store
	top := ch.Topics[0]
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	tt := ui.NewTester(a.View, 1440, 1160)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	// Channel-level collaboration settings must no longer expose auto-compaction.
	click(t("群聊设置", "Group settings"))
	if tt.HasText(t("自动压缩上下文", "Auto-compact context")) {
		tst.Fatalf("channel settings modal should not show auto-compact; texts = %v", tt.Texts())
	}
	a.channels.chModalOpen = false
	tt.Frame()
	// Open member details and set per-member auto-compaction threshold.
	click(t("查看成员 ", "View member ") + mac.Label())
	click(t("自动压缩上下文", "Auto-compact context"))
	click(t("超过 80%", "Above 80%"))
	saved, err := store.GetMember(mac.ID)
	if err != nil || saved.CompactPercent != 80 {
		tst.Fatalf("missing member threshold: %+v err=%v", saved, err)
	}
	if _, err := h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "测试", []string{mac.ID}, nil); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	turns := h.driver.Turns()
	if len(turns) == 0 {
		tst.Fatal("missing recorded turn")
	}
	r := turns[len(turns)-1]
	h.hub.RecordTurnContext(r.SessionKey, r.Attempt, &acp.TurnContext{Used: 8200, Size: 10000, AfterUsed: 2100, AfterSize: 10000, Compact: "compacted"})
	h.hub.OnTurnDone(context.Background(), ch.ID, top.ID, mac.ID, "完成")
	h.settle()
	h.refreshChannelsCache(ch.ID, top.ID)
	tt.Frame()
	if !tt.HasText("21%") {
		tst.Fatalf("expected compacted percentage '21%%'; texts = %v", tt.Texts())
	}
	if tt.HasText(t("上下文 82%", "Context 82%")) {
		tst.Fatalf("old verbose context text should be gone; texts = %v", tt.Texts())
	}
	// Re-enter member details after the completed turn to verify the persisted
	// threshold on the refreshed member snapshot, then disable it in the same UI.
	click(t("返回群聊", "Back to group"))
	click(t("查看成员 ", "View member ") + mac.Label())
	if !tt.HasText(t("超过 80%", "Above 80%")) {
		tst.Fatal("persisted threshold missing")
	}
	// If the refreshed member snapshot remounts the anchor, reopen the
	// dismissed menu; require its actual option and test the persisted action.
	for attempt := 0; attempt < 5 && !slices.Contains(tt.Texts(), t("关闭", "Off")); attempt++ {
		click(t("自动压缩上下文", "Auto-compact context"))
		if !slices.Contains(tt.Texts(), t("关闭", "Off")) {
			time.Sleep(10 * time.Millisecond)
			tt.Frame()
		}
	}
	click(t("关闭", "Off"))
	if saved, err = store.GetMember(mac.ID); err != nil || saved.CompactPercent != 0 {
		tst.Fatalf("did not disable member threshold: %+v err=%v", saved, err)
	}
	// Member edit modal must reflect and persist CompactPercent as well.
	a.openEditMemberModal(saved)
	a.channels.memModalCompactPercent = 75
	tt.Frame()
	click(t("保存更新", "Save changes"))
	if a.channels.memModalOpen {
		tst.Fatalf("member editor stayed open after saving: %s", a.channels.memModalErr)
	}
	if saved, err = store.GetMember(mac.ID); err != nil || saved.CompactPercent != 75 {
		tst.Fatalf("edit modal did not save CompactPercent=75: %+v err=%v", saved, err)
	}
	tt.Frame()
	click(t("切换超长上下文", "Toggle Long Context"))
	if saved, err = store.GetMember(mac.ID); err != nil || !saved.BillionContext {
		tst.Fatalf("dock toggle did not enable BillionContext: %+v err=%v", saved, err)
	}
	if !tt.HasText(t("由内置上下文引擎接管", "Managed by built-in context engine")) {
		tst.Fatalf("expected auto-compact row to show managed label when BillionContext is enabled; texts = %v", tt.Texts())
	}
	// Clicking the disabled auto-compact pill must not open the dropdown menu.
	click(t("自动压缩上下文", "Auto-compact context"))
	if tt.HasText(t("超过 80%", "Above 80%")) {
		tst.Fatalf("auto-compact menu should not open when BillionContext is enabled; texts = %v", tt.Texts())
	}
	// Backend setter must also refuse changing CompactPercent while BillionContext is enabled.
	a.channelSetMemberCompactPercent(ch.ID, saved, 80)
	if saved, err = store.GetMember(mac.ID); err != nil || saved.CompactPercent != 75 {
		tst.Fatalf("CompactPercent should stay 75 when BillionContext is enabled: %+v err=%v", saved, err)
	}
	a.openEditMemberModal(saved)
	tt.Frame()
	if !a.channels.memModalBillionContext {
		tst.Fatal("edit modal did not load BillionContext=true")
	}
	if !tt.HasText(t("由内置上下文引擎接管", "Managed by built-in context engine")) {
		tst.Fatalf("edit modal should show managed label when BillionContext is enabled; texts = %v", tt.Texts())
	}
	click(t("自动压缩上下文", "Auto-compact context"))
	if tt.HasText(t("超过 80%", "Above 80%")) {
		tst.Fatalf("edit modal auto-compact menu should not open when BillionContext is enabled; texts = %v", tt.Texts())
	}
	a.channels.memModalBillionContext = false
	tt.Frame()
	click(t("保存更新", "Save changes"))
	if a.channels.memModalOpen {
		tst.Fatalf("member editor stayed open after saving: %s", a.channels.memModalErr)
	}
	if saved, err = store.GetMember(mac.ID); err != nil || saved.BillionContext {
		tst.Fatalf("edit modal did not save BillionContext=false: %+v err=%v", saved, err)
	}
}

func TestChannelTimelineCollabStatusRows(tst *testing.T) {
	a, ch, vm, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	store := h.store
	top := ch.Topics[0]
	uMsg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		Text: "修复订单导出并让 Mac 验收", Status: channels.MessageDone,
	})
	if err != nil {
		tst.Fatal(err)
	}
	msgs := []channels.Message{
		{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: vm.ID,
			SenderName: vm.Label(), SenderHandle: vm.Handle, Source: "channel_mcp",
			WorkAction: "verify_request", TriggerID: uMsg.ID, Mentions: []string{mac.Handle},
			HasRequests: true, Status: channels.MessageDone, Text: "请编译并验证订单导出补丁",
		},
		{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID,
			SenderName: mac.Label(), SenderHandle: mac.Handle, Source: "channel_mcp",
			WorkAction: "verify_report", TriggerID: uMsg.ID,
			Status: channels.MessageDone, Text: "E1 v1 · pass · 12 个测试全部通过",
		},
		{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: vm.ID,
			SenderName: vm.Label(), SenderHandle: vm.Handle, Source: "channel_mcp",
			WorkAction: "task_request_decision", TriggerID: uMsg.ID,
			Status: channels.MessageDone, Text: "是否允许修改数据库索引？",
		},
	}
	var seeded []channels.Message
	for _, m := range msgs {
		saved, err := store.AppendMessage(m)
		if err != nil {
			tst.Fatal(err)
		}
		saved.WorkAction = m.WorkAction
		seeded = append(seeded, saved)
	}
	all := append([]channels.Message{uMsg}, seeded...)
	if rows := buildChannelDisplayRows(all); len(rows) != 4 {
		tst.Fatalf("expected all 4 messages preserved in display rows, got %d", len(rows))
	}

	h.selectTopic(ch.ID, top.ID)
	h.refreshChannelsCache(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	// Inject WorkAction onto cached messages (production postShared writes work_json).
	actionByID := map[int64]string{}
	for _, sm := range seeded {
		actionByID[sm.ID] = sm.WorkAction
	}
	for i := range a.channels.messages[top.ID] {
		if act := actionByID[a.channels.messages[top.ID][i].ID]; act != "" {
			a.channels.messages[top.ID][i].WorkAction = act
		}
	}
	a.syncChannelTimeline()
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	for _, want := range []string{
		fmt.Sprintf(t("派发给 @%s · 等待验收", "Verify by @%s"), mac.Label()),
		t("验收通过", "Verified pass"),
		t("需要你处理", "Needs decision"),
		"是否允许修改数据库索引？",
	} {
		found := false
		for _, got := range tt.Texts() {
			if got == want || (len(want) > 0 && len(got) >= len(want) && (got == want || containsSubstr(got, want))) {
				found = true
				break
			}
		}
		if !found {
			tst.Fatalf("timeline missing compact status label %q; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("请编译并验证订单导出补丁") || tt.HasText("12 个测试全部通过") {
		tst.Fatalf("normal status details should not be in the main timeline: %v", tt.Texts())
	}
	for _, msg := range seeded[:2] {
		_, badge, _, _ := channelStatusRowMeta(ch, msg, a.palette)
		label := msg.SenderName + " · " + badge
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
		if !tt.HasText(msg.Text) {
			tst.Fatalf("record missing after expansion: %v", tt.Texts())
		}
		if err := tt.Click(t("关闭", "Close")); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
}

func containsSubstr(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestChannelDockFlatOverviewAndTaskTree(tst *testing.T) {
	a, ch, vm, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	store := h.store
	top := ch.Topics[0]
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 360
	a.dockSt().widthRestored = true

	ctx := context.Background()
	h.hub.SendUserMessage(ctx, ch.ID, top.ID, "@dev 修复订单导出问题")
	h.settle()
	h.hub.CompleteTurn(ctx, ch.ID, top.ID, vm.ID, "已修复分页参数错误\n[[待决:是否允许修改数据库结构？]]", 1200, nil)
	// Publish a patch artifact on this topic.
	if err := h.hub.PublishFile(top.ID, "order-fix.patch", []byte("diff --git a/a b/a\n")); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	// Seed a verify_report turn so the task tree renders a verdict badge.
	w, err := store.Workspace(top.ID)
	if err != nil {
		tst.Fatal(err)
	}
	rootID := w.Turns[0].Root
	if _, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID,
		SenderName: mac.Label(), SenderHandle: mac.Handle, Source: "channel_mcp",
		WorkAction: "verify_report", TriggerID: rootID, Status: channels.MessageDone,
		Text: "E1 v1 · pass · 12 个测试通过",
	}); err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, top.ID)
	a.loadTopicWork(top.ID)

	tt := ui.NewTester(a.View, 1400, 1200)
	tt.Frame()

	// Main right dock surfaces tasks and pending decisions, with one concise result entry.
	if a.channels.dock.workOpen {
		tst.Fatal("expected main right dock (workOpen=false)")
	}
	for _, want := range []string{
		t("需要你处理", "Needs your input"),
		"是否允许修改数据库结构？",
		t("阶段成果", "Deliverables"),
	} {
		if !tt.HasText(want) {
			tst.Fatalf("main dock missing inline overview item %q; texts=%v", want, tt.Texts())
		}
	}

	// The current task row is the same persisted stage, not a legacy TaskRelation fallback.
	if tt.HasText(t("当前任务", "Current tasks")) {
		tst.Fatal("duplicate task overview", tt.Texts())
	}
	if err := tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool { v := a.channels.dock.deliverables; return v != nil && v.loaded && len(v.items) > 0 }, "unified stage list")
	var root deliverableItem
	for _, item := range a.channels.dock.deliverables.items {
		if item.Kind == "stage" && item.RequestMessageID == rootID {
			root = item
			break
		}
	}
	if root.ID == "" {
		tst.Fatal("missing exact canonical stage", a.channels.dock.deliverables.items)
	}
	a.openDeliverableTask(ch, top, root.RequestMessageID, root.Title)
	waitUntil(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.focus != nil && d.focus.item != nil && d.stage != nil && d.stage.loaded
	}, "focused stage")
	if a.channels.dock.deliverables.focus.item.RequestMessageID != root.RequestMessageID || tt.HasText("话题工作区") {
		tst.Fatal(tt.Texts())
	}

}

func TestChannelDefaultSavePath(tst *testing.T) {
	for _, name := range []string{"", ".", "..", "共享文件测试", "nested/dir/patch.diff", `bad\name.txt`} {
		got := defaultSavePath(name)
		if !filepath.IsAbs(got) {
			tst.Fatalf("defaultSavePath(%q) = %q, expected absolute path", name, got)
		}
		dir := filepath.Dir(got)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			tst.Fatalf("defaultSavePath(%q) dir %q missing or not a directory: %v", name, dir, err)
		}
		base := filepath.Base(got)
		if base == "" || base == "." || base == ".." {
			tst.Fatalf("defaultSavePath(%q) invalid base %q", name, base)
		}
	}
	// If Downloads contains a directory with the same name, defaultSavePath appends .file.
	home := tst.TempDir()
	tst.Setenv("HOME", home)
	dl := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(filepath.Join(dl, "collision"), 0o755); err != nil {
		tst.Fatal(err)
	}
	got := defaultSavePath("collision")
	if got != filepath.Join(dl, "collision.file") {
		tst.Fatalf("expected collision fallback, got %q", got)
	}
}

func TestChannelDockAlignmentAndArtifactPreview(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = dockMinWidth
	a.dockSt().widthRestored = true
	top := ch.Topics[0]
	if err := h.hub.PublishFile(top.ID, "order-fix.patch", []byte("@@ -1 +1 @@\n-old\n+new\n")); err != nil {
		tst.Fatal(err)
	}
	if err := h.hub.PublishFile(top.ID, "blob.bin", []byte{0x00, 0x01, 0x02, 0xff}); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	a.loadTopicWork(top.ID)

	tt := ui.NewTester(a.View, 1400, 1200)
	tt.Frame()

	// Verify section headers share the same left edge on the main right dock.
	filesRect, okF := tt.Find(t("群聊成员", "Members"))
	_, okK := tt.Find(t("群聊知识", "Group knowledge"))
	setRect, okS := tt.Find(t("群聊设置", "Group settings"))
	if !okF || !okK || !okS {
		tst.Fatalf("missing dock headers: files=%v knowledge=%v settings=%v; texts=%v", okF, okK, okS, tt.Texts())
	}
	if math.Abs(float64(filesRect.X-setRect.X)) > 1.5 {
		tst.Fatalf("misaligned section headers: files.X=%.1f settings.X=%.1f", filesRect.X, setRect.X)
	}

	// The overview has one short entry. Actual versions and preview actions live in results.
	if err := tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool { d := a.channels.dock.deliverables; return d != nil && d.loaded && len(d.items) == 2 }, "artifact result records")
	d := a.channels.dock.deliverables
	for _, item := range d.items {
		if item.Artifacts[0].Name == "order-fix.patch" {
			d.expanded[item.ID] = true
		}
	}
	a.notifyChannelsUI()
	tt.Frame()
	if err := tt.Click(t("预览", "Preview")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool { return a.channels.dock.previewOpen && !a.channels.dock.previewLoading }, "patch preview")
	if !tt.HasText("@@ -1 +1 @@") || !tt.HasText("+new") || !tt.HasText(t("另存为", "Save as")) {
		tst.Fatalf("expected patch preview contents; texts=%v", tt.Texts())
	}
	tt.Resize(620, 460)
	tt.Frame()
	assertDialogControlVisible(tst, tt, t("共享文件预览弹窗", "Shared file preview dialog"), 620, 460)
	tt.Resize(1280, 820)
	tt.Frame()
	if err := tt.Click(t("关闭", "Close")); err != nil {
		tst.Fatalf("close preview: %v", err)
	}
	tt.Frame()
	if a.channels.dock.previewOpen {
		tst.Fatal("expected artifact preview to close")
	}

	// Binary artifact can be opened from the same versioned results list.
	for _, item := range d.items {
		d.expanded[item.ID] = item.Artifacts[0].Name == "blob.bin"
	}
	a.notifyChannelsUI()
	tt.Frame()
	if err := tt.Click(t("预览", "Preview")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool { return a.channels.dock.previewOpen && !a.channels.dock.previewLoading }, "binary preview")
	if !tt.HasText(t("二进制文件，暂不支持直接预览。", "Binary file; inline preview is not available.")) {
		tst.Fatalf("expected binary preview message; texts=%v", tt.Texts())
	}
	a.closeArtifactPreview()
	tt.Frame()
	if a.channels.dock.previewOpen {
		tst.Fatal("expected binary preview to close")
	}
}

func TestChannelFoldedFilesPopoverAndPreview(tst *testing.T) {
	a, ch, vm, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	store := h.store
	top := ch.Topics[0]
	uMsg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID,
		SenderType: channels.SenderUser, Source: "codebay_ui",
		Status: channels.MessageDone, Text: "@dev 测试多个共享文件",
	})
	if err != nil {
		tst.Fatal(err)
	}
	replyMsg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID,
		SenderType: channels.SenderMember, SenderID: vm.ID, SenderName: vm.Label(), SenderHandle: vm.Handle,
		Source: "codebay_ui", TriggerID: uMsg.ID, Status: channels.MessageDone,
		Text: "已上传 2 个测试文件。",
	})
	if err != nil {
		tst.Fatal(err)
	}
	// Publish two real artifacts linked to this topic so the popover resolves metadata and preview works.
	if err := h.hub.PublishFile(top.ID, "sample_preview.go", []byte("package sample\n\nfunc Hello() {}\n")); err != nil {
		tst.Fatal(err)
	}
	if err := h.hub.PublishFile(top.ID, "sample_fix.patch", []byte("@@ -1 +1 @@\n-old\n+new\n")); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	arts, err := store.Artifacts(top.ID, false)
	if err != nil || len(arts) != 2 {
		tst.Fatalf("expected 2 artifacts, got %d (err=%v)", len(arts), err)
	}
	h.selectTopic(ch.ID, top.ID)
	h.refreshChannelsCache(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	// Attach TriggerID and WorkAction to the cached artifact messages as postShared does in production.
	actionByID := map[int64]string{}
	for _, art := range arts {
		if art.Name == "sample_fix.patch" {
			actionByID[art.Message] = "change_publish"
		} else {
			actionByID[art.Message] = "artifact_publish"
		}
	}
	for i := range a.channels.messages[top.ID] {
		m := &a.channels.messages[top.ID][i]
		if act, ok := actionByID[m.ID]; ok {
			m.SenderType = channels.SenderMember
			m.SenderID = vm.ID
			m.SenderName = vm.Label()
			m.SenderHandle = vm.Handle
			m.Source = "channel_mcp"
			m.TriggerID = uMsg.ID
			m.WorkAction = act
		}
	}
	rows := buildChannelDisplayRows(a.channels.messages[top.ID])
	if len(rows) != 2 || len(rows[1].extraFiles) != 2 {
		tst.Fatalf("expected 2 rows with 2 folded files on reply bubble, got %d rows (extraFiles=%d)", len(rows), len(rows[1].extraFiles))
	}
	for _, art := range arts {
		if !channelRowContainsMessage(rows[1], art.Message) {
			tst.Fatalf("expected folded row to contain artifact message #%d", art.Message)
		}
	}
	if matched, _ := channelRowMatches(ch, rows[1], "sample_preview.go"); !matched {
		tst.Fatal("expected topic find to match folded file message")
	}

	a.syncChannelTimeline()
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// The pill button appears in the reply bubble footer.
	if err := tt.Click(t("共享文件 2", "Shared files 2")); err != nil {
		tst.Fatalf("click folded files pill: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if a.channels.filePopMsgID != replyMsg.ID {
		tst.Fatalf("expected filePopMsgID=%d, got %d", replyMsg.ID, a.channels.filePopMsgID)
	}
	if !tt.HasText(t("本轮共享文件", "Shared files in this turn")) || !tt.HasText(t("共享补丁", "Shared patch")) {
		tst.Fatalf("expected folded files popover details; texts=%v", tt.Texts())
	}
	// Clicking Preview inside the popover closes it and opens the inline preview modal.
	if err := tt.Click(t("预览", "Preview")); err != nil {
		tst.Fatalf("click preview in popover: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if a.channels.filePopMsgID != 0 {
		tst.Fatalf("expected files popover to close when opening preview, got %d", a.channels.filePopMsgID)
	}
	if !a.channels.dock.previewOpen || !tt.HasText(t("共享文件预览弹窗", "Shared file preview dialog")) {
		tst.Fatalf("expected preview dialog to open; previewOpen=%v texts=%v", a.channels.dock.previewOpen, tt.Texts())
	}
}

func TestChannelFooterFixedDeliverablesIgnoresStalePreference(tst *testing.T) {
	a, ch, vm, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	store := h.store
	top := ch.Topics[0]
	uMsg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID,
		SenderType: channels.SenderUser, Source: "codebay_ui",
		Status: channels.MessageDone, Text: "@dev 测试底栏两种样式",
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID,
		SenderType: channels.SenderMember, SenderID: vm.ID, SenderName: vm.Label(), SenderHandle: vm.Handle,
		Source: "codebay_ui", TriggerID: uMsg.ID, Status: channels.MessageDone,
		Text: "已发布 3 个交付物。",
	}); err != nil {
		tst.Fatal(err)
	}
	for _, item := range []struct {
		name string
		body string
	}{
		{"sample_preview.go", "package sample\nfunc Hello() {}\n"},
		{"sample_fix.patch", "@@ -1 +1 @@\n-old\n+new\n"},
		{"sample_notes.md", "# notes\n"},
	} {
		if err := h.hub.PublishFile(top.ID, item.name, []byte(item.body)); err != nil {
			tst.Fatal(err)
		}
	}
	h.settle()
	arts, err := store.Artifacts(top.ID, false)
	if err != nil || len(arts) != 3 {
		tst.Fatalf("expected 3 artifacts, got %d (err=%v)", len(arts), err)
	}
	h.selectTopic(ch.ID, top.ID)
	h.refreshChannelsCache(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	actionByID := map[int64]string{}
	for _, art := range arts {
		if art.Name == "sample_fix.patch" {
			actionByID[art.Message] = "change_publish"
		} else {
			actionByID[art.Message] = "artifact_publish"
		}
	}
	for i := range a.channels.messages[top.ID] {
		m := &a.channels.messages[top.ID][i]
		if act, ok := actionByID[m.ID]; ok {
			m.SenderType = channels.SenderMember
			m.SenderID = vm.ID
			m.SenderName = vm.Label()
			m.SenderHandle = vm.Handle
			m.Source = "channel_mcp"
			m.TriggerID = uMsg.ID
			m.WorkAction = act
		}
	}
	// A stale old preference must never bring back the alternate footer.
	a.settingsValues = map[string]any{"ui": map[string]any{"channelFooterStyle": "minimal"}}
	a.syncChannelTimeline()
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	if !tt.HasText("sample_preview.go") || !tt.HasText("+1") {
		tst.Fatalf("expected inline deliverable chips and +1 pill; texts=%v", tt.Texts())
	}
	// Clicking a chip previews the file in a single click.
	if err := tt.Click("sample_preview.go"); err != nil {
		tst.Fatalf("click inline deliverable chip: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !a.channels.dock.previewOpen || !tt.HasText(t("共享文件预览弹窗", "Shared file preview dialog")) {
		tst.Fatalf("expected one-click preview modal from deliverable chip; texts=%v", tt.Texts())
	}
	a.closeArtifactPreview()
	tt.Frame()
	// Clicking +1 (labeled "共享文件 3") opens the full list popover.
	if err := tt.Click(t("共享文件 3", "Shared files 3")); err != nil {
		tst.Fatalf("click +1 pill: %v", err)
	}
	tt.Frame()
	if !tt.HasText(t("本轮共享文件", "Shared files in this turn")) {
		tst.Fatalf("expected files popover from +1 pill; texts=%v", tt.Texts())
	}

	// Verify all updated footer icons parse cleanly.
	for _, name := range []string{"refresh", "trash", "quote", "copy", "reply", "edit-topic", "link"} {
		if Chrome(name) == nil {
			tst.Fatalf("footer icon %q failed to parse", name)
		}
	}

	// Close the shared-files popover before exercising the message rail.
	if err := tt.Click(t("关闭", "Close")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	// User card uses the same hover-only action style as member cards.
	editLabel := fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), uMsg.ID)
	if _, ok := tt.Find(editLabel); ok {
		tst.Fatalf("expected user message edit button hidden before hover in deliverables mode; texts=%v", tt.Texts())
	}
	if err := tt.Hover(t("测试底栏两种样式", "测试底栏两种样式")); err != nil {
		if err2 := tt.Hover(uMsg.Text); err2 != nil {
			tst.Fatalf("hover user message: %v / %v; texts=%v", err, err2, tt.Texts())
		}
	}
	tt.Frame()
	if err := tt.Click(fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), uMsg.ID)); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(editLabel) {
		tst.Fatal("missing edit in message actions", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	a.settingsValues = map[string]any{}
	a.syncChannelTimeline()
	tt.Frame()
	if !tt.HasText("sample_preview.go") || !tt.HasText("+1") {
		tst.Fatal("default style lost artifact chips", tt.Texts())
	}
	if _, ok := tt.Find(editLabel); ok {
		tst.Fatal("default style exposed inline edit action", tt.Texts())
	}
}

func TestChannelFileRecordPreview(tst *testing.T) {
	for _, kind := range []string{"user", "member", "markdown"} {
		tst.Run(kind, func(tst *testing.T) {
			a, ch, member, _ := policyTestApp(tst, nil)
			h := daemonFor(tst, a)
			top := ch.Topics[0]
			for _, body := range []string{"# First revision", "# Second revision"} {
				if err := h.hub.PublishFile(top.ID, "guide.MD", []byte(body)); err != nil {
					tst.Fatal(err)
				}
			}
			h.settle()
			h.selectTopic(ch.ID, top.ID)
			h.refreshChannelsCache(ch.ID, top.ID)
			a.switchMode(workspace.Channels)
			a.dockCollapsed = true
			arts, err := h.store.Artifacts(top.ID, false)
			if err != nil || len(arts) != 2 {
				tst.Fatalf("artifacts %v %v", arts, err)
			}
			first := arts[1]
			var label string
			for i := range a.channels.messages[top.ID] {
				m := &a.channels.messages[top.ID][i]
				if m.ID == first.Message {
					label = strings.TrimSpace(m.Text)
					if kind == "member" {
						m.SenderType = channels.SenderMember
						m.SenderID = member.ID
						m.Source = "channel_mcp"
					}
				}
			}
			a.channels.artifactsByTopic[top.ID] = nil
			a.syncChannelTimeline()
			tt := ui.NewTester(a.View, 1400, 900)
			tt.Frame()
			if kind == "markdown" {
				a.openArtifactPreview(top.ID, first)
			} else if err := tt.Click(label); err != nil {
				tst.Fatalf("click %q: %v", label, err)
			}
			tt.Frame()
			d := &a.channels.dock
			if !d.previewOpen || d.previewArtifact.Version != 1 || d.previewText != "# First revision" {
				tst.Fatalf("wrong preview open=%v file=%+v err=%s", d.previewOpen, d.previewArtifact, d.previewErr)
			}
			if !tt.HasText("First revision") || tt.HasText("# First revision") {
				tst.Fatalf("unrendered heading: %v", tt.Texts())
			}
			if err := tt.Click(t("源码", "Source")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("# First revision") {
				tst.Fatal("missing source")
			}
			a.notifyChannelsUI()
			tt.Frame()
			if !tt.HasText("# First revision") {
				tst.Fatal("source reset after update")
			}
		})
	}
}

func TestChannelMessageFileLink(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	if err := os.WriteFile(filepath.Join(member.WorkDir, "guide notes.md"), []byte("# File heading\nDetails"), 0600); err != nil {
		tst.Fatal(err)
	}
	msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: member.ID, Status: channels.MessageDone, Text: "[guide](guide%20notes.md#L2)"})
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	opts := a.channelMarkdownOptions(ch, top, msg.ID)
	opts.OnLink("guide%20notes.md#L2")
	waitForCondition(tst, tt, func() bool { return tt.HasText("File heading") }, "linked Markdown")
	if tt.HasText(t("用系统打开", "Open externally")) {
		tst.Fatal("artifact actions on workspace file")
	}
	if opts.CodeLink == nil {
		tst.Fatal("missing inline code handler")
	}
	if _, ok := opts.CodeLink("docs/guide.md:2"); !ok {
		tst.Fatal("missing file code link")
	}
	if _, ok := opts.CodeLink("value.field"); ok {
		tst.Fatal("unexpected code link")
	}
}

func TestChannelMessageCacheLink(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	home := tst.TempDir()
	tst.Setenv("HOME", home)
	tst.Setenv("USERPROFILE", home)
	parent := ".example/plugins/cache/my-app/1.0-abc…/"
	child := "skills/example/SKILL.md"
	dir := filepath.Join(home, strings.Replace(parent, "…", "123", 1), filepath.Dir(child))
	if err := os.MkdirAll(dir, 0700); err != nil {
		tst.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.Base(child)), []byte("# Plugin notes"), 0600); err != nil {
		tst.Fatal(err)
	}
	body := "- **缓存**（`~/" + parent + "`）\n  - `" + child + "` → 文档"
	msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: member.ID, Status: channels.MessageDone, Text: body})
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	opts := a.channelMarkdownOptions(ch, top, msg.ID)
	link, ok := opts.CodeLink(child)
	if !ok {
		tst.Fatal("missing file link")
	}
	opts.OnLink(link)
	waitForCondition(tst, tt, func() bool { return a.channels.dock.previewErr != "" || tt.HasText(t("源码", "Source")) }, "cache preview")
	if a.channels.dock.previewErr != "" || !tt.HasText("Plugin notes") {
		tst.Fatalf("cache preview failed: %s", a.channels.dock.previewErr)
	}
}

func TestChannelCodePreviewComplete(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	body := "package example\n" + strings.Repeat("// context\n", 1174) + "const Last = 1\n"
	if err := os.WriteFile(filepath.Join(member.WorkDir, "example.go"), []byte(body), 0600); err != nil {
		tst.Fatal(err)
	}
	msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: member.ID, Status: channels.MessageDone, Text: "[code](example.go#L980-L982)"})
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	opts := a.channelMarkdownOptions(ch, top, msg.ID)
	for _, target := range []string{"example.go", "example.go#L980-L982"} {
		opts.OnLink(target)
		waitForCondition(tst, tt, func() bool { return tt.HasText(t("复制内容", "Copy")) }, "code preview")
		d := &a.channels.dock
		if d.previewTruncated || d.previewText != strings.TrimSuffix(body, "\n") {
			tst.Fatalf("incomplete code preview: %d bytes", len(d.previewText))
		}
		if !strings.Contains(strings.Join(tt.Texts(), " "), t("共 1176 行", "1176 lines")) {
			tst.Fatal("missing total lines")
		}
		if (target != "example.go") != strings.Contains(strings.Join(tt.Texts(), " "), t("引用第 980–982 行", "Referenced lines 980–982")) {
			tst.Fatal("incorrect reference range")
		}
		st := a.channelCodeEditor("example.go", d.previewText, d.previewLink)
		if !st.ReadOnly || st.LineNumbers != editor.LineNumbersOn || st.Buffer.Language() == nil || st.Buffer.LineCount() != 1176 {
			tst.Fatal("missing read-only syntax or line numbers")
		}
		if target == "example.go" {
			if len(st.LineBackgrounds) != 0 {
				tst.Fatal("unanchored preview highlighted as a reference")
			}
		} else if len(st.LineBackgrounds) != 1 || st.LineBackgrounds[0].First != 979 || st.LineBackgrounds[0].Last != 981 {
			tst.Fatal("incorrect highlighted lines")
		}
		a.closeArtifactPreview()
		tt.Frame()
	}

	// Force a page boundary inside a line and check the assembled text exactly.
	large := strings.Repeat("// "+strings.Repeat("x", 199)+"\n", 1400) + "const Last = 1"
	if err := os.WriteFile(filepath.Join(member.WorkDir, "example.go"), []byte(large), 0600); err != nil {
		tst.Fatal(err)
	}
	file, err := a.agentRPC.channelFilePreview(context.Background(), ch.ID, top.ID, msg.ID, "example.go", 0, 0)
	if err != nil || file.Truncated || file.Text != large || file.TotalLines != 1401 {
		tst.Fatalf("page merge: %v, got %d bytes and %d lines", err, len(file.Text), file.TotalLines)
	}
}

func TestChannelSettingsDialogTabs(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			a, ch, _, _ := policyTestApp(tst, nil)
			h := daemonFor(tst, a)
			topic, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "排查导出一致性"})
			if err != nil {
				tst.Fatal(err)
			}
			h.selectTopic(ch.ID, topic.ID)
			a.switchMode(workspace.Channels)
			a.dockCollapsed = false
			a.dockWidth = 390
			a.dockSt().widthRestored = true
			a.palette = PaletteFor("", dark).onGround(a.terminalGround())
			tt := ui.NewTester(a.View, 1440, 1000)
			tt.Frame()
			if tt.HasText(t("当前任务", "Current tasks")) || h.count("channels.deliverables.list") != 0 {
				tst.Fatal("duplicate task overview or eager fetch", tt.Texts())
			}
			for _, icon := range []string{"topic-detail", "deliverable", "knowledge-book"} {
				if Chrome(icon) == nil {
					tst.Fatal("missing icon", icon)
				}
			}
			for _, label := range []string{t("话题详情", "Topic details"), t("阶段成果", "Deliverables"), t("群聊知识", "Group knowledge"), t("群聊设置", "Group settings")} {
				if !tt.HasText(label) {
					tst.Fatal("missing", label, tt.Texts())
				}
			}
			if prefix := os.Getenv("CODEBAY_SETTINGS_GRID_CAPTURE"); prefix != "" {
				f, e := os.Create(prefix + "-" + themeLabel(dark) + ".png")
				if e != nil {
					tst.Fatal(e)
				}
				if e = png.Encode(f, tt.Image()); e != nil {
					tst.Fatal(e)
				}
				f.Close()
			}
			if err = tt.Click(t("群聊设置", "Group settings")); err != nil {
				tst.Fatal(err, tt.Texts())
			}
			tt.Frame()
			labels := []string{t("基础与协作", "General"), t("任务分派", "Task routing"), t("共享与行为", "Sharing & behavior"), t("飞书与规则", "Feishu & rules")}
			for i, label := range labels {
				if err = tt.Click(label); err != nil {
					tst.Fatal(err, tt.Texts())
				}
				tt.Frame()
				if !a.channels.chModalOpen || a.channels.chModalTab != i {
					tst.Fatal("wrong settings page", i, a.channels.chModalTab)
				}
			}
			if err = tt.Click(t("关闭", "Close")); err != nil {
				tst.Fatal(err, tt.Texts())
			}
			tt.Frame()
			if a.channels.chModalOpen {
				tst.Fatal("settings dialog did not close")
			}
		})
	}
}
