package app

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelWorkspaceDock(tst *testing.T) {
	a, ch, vm, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = dockMinWidth
	a.dockSt().widthRestored = true
	id := ch.Topics[0].ID
	a.channels.hub.SendUserMessage(context.Background(), ch.ID, id, "@dev 排查")
	a.channels.hub.OnTurnDone(context.Background(), ch.ID, id, vm.ID, "[[证据:记录A]]\n[[结论:有新发现]]")
	tt := ui.NewTester(a.View, 1400, 1120)
	tt.Frame()
	if err := tt.Click("话题工作区"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("共享记录") || !tt.HasText("记录A") {
		tst.Fatalf("workspace: %v", tt.Texts())
	}
	if err := tt.Click("返回群聊"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("群聊协作"); err != nil {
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
	w, err := a.channels.store.GetChannel(ch.ID)
	if err != nil || w.Collaboration.Mode != "once" || w.Collaboration.Instructions != "统一回报验收结果" || w.Collaboration.Builder == "" || !w.Collaboration.DisableSharedFiles {
		tst.Fatal(w, err)
	}
}

func TestChannelAdvancedPreferences(tst *testing.T) {
	a, ch, _, m := policyTestApp(tst, nil)
	m.Persona = "  核实原始证据，完成后 @Mac  "
	m.Skills = []string{"my-skill"}
	m.SkillMode = channels.SkillManual
	m, _, err := a.channels.store.UpdateMember(m)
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
	saved, err := a.channels.store.GetMember(m.ID)
	if err != nil || saved.EffectiveSkillMode() != channels.SkillAuto || saved.Persona != m.Persona || len(saved.Skills) != 1 {
		tst.Fatal(saved, err)
	}
	a.openAddMemberModal(ch.ID)
	if a.channels.memAdvancedOpen || a.channels.memModalPersona != "" || a.channels.memSkillMode != channels.SkillAuto {
		tst.Fatal("leaked previous editor state")
	}
	a.channels.memModalWorkDir = m.WorkDir
	a.channels.memModalRole = "负责测试数据核对"
	if !a.commitMemberModal() {
		tst.Fatal(a.channels.memModalErr)
	}
	fresh, err := a.channels.store.GetChannel(ch.ID)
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
	got, err := a.channels.store.GetChannel(ch.ID)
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
	if tt.HasText("自动接力上限") || tt.HasText("共享文件") {
		tst.Fatal("inline settings controls should not clutter the dock")
	}
	click("群聊协作")
	if !a.channels.chModalOpen || a.channels.chModalTab != 0 {
		tst.Fatal("settings modal did not open on general tab")
	}
	a.channels.chModalOpen = false
	tt.Frame()
	click("暂停接力")
	if !tt.HasText("接力已暂停") || !a.channels.hub.IsTopicPaused(ch.Topics[0].ID) {
		tst.Fatal("pause not reflected", tt.Texts())
	}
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
	if !a.channels.topicModalOpen || a.channels.topicModalEditID != ch.Topics[0].ID {
		tst.Fatal("wrong topic editor")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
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
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 360
	a.dockSt().widthRestored = true
	topID := ch.Topics[0].ID

	a.channels.hub.SendUserMessage(context.Background(), ch.ID, topID, "@dev 排查内存占用")
	a.channels.hub.CompleteTurn(context.Background(), ch.ID, topID, vm.ID, "[[结论:定位到缓存未清理]]\n[[待决:是否将上限调整为 256MB？]]", 2400, nil)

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
	a.refreshChannelsCache(ch.ID, topID)

	snap := a.channelSessionSnapshot(ch.ID, topID, vm.ID)
	if snap.UsageUsed != 42500 || snap.UsageSize != 128000 || snap.Compactions != 1 {
		tst.Fatalf("unexpected session usage snapshot: %+v", snap)
	}

	tt := ui.NewTester(a.View, 1400, 1200)
	tt.Frame()
	if err := tt.Click("话题工作区"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"话题摘要", "任务关系", "目标", "结论", "下一步"} {
		if !tt.HasText(want) {
			tst.Fatalf("overview missing %q: %v", want, tt.Texts())
		}
	}

	// Switch to History tab and verify Context Management panel.
	a.channels.dock.workTab = 2
	tt.Frame()
	for _, want := range []string{"上下文管理", "42k / 128k (33%)", "压缩 1 次", "已同步"} {
		if !tt.HasText(want) {
			tst.Fatalf("history context panel missing %q: %v", want, tt.Texts())
		}
	}

	// Open member detail and verify context + sync rows in Runtime status card.
	a.channels.dock.workOpen = false
	a.channels.dock.memberID = vm.ID
	tt.Frame()
	for _, want := range []string{"上下文用量", "压缩与重置", "同步位置"} {
		if !tt.HasText(want) {
			tst.Fatalf("member detail missing %q: %v", want, tt.Texts())
		}
	}
}

func TestChannelWorkspaceKeepsScroll(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	d := &a.channels.dock
	d.topicID = ch.Topics[0].ID
	d.workOpen = true
	for i := 1; i <= 12; i++ {
		d.work.Notes = append(d.work.Notes, channels.Note{Source: int64(i), Kind: "证据", Text: fmt.Sprintf("记录 %02d", i)})
	}
	tt := ui.NewTester(bindTestView(a, a.channelsDock), 420, 380)
	tt.Frame()
	pos := func(label string) float32 {
		tst.Helper()
		box, ok := tt.Find(label)
		if !ok {
			tst.Fatalf("missing %s: %v", label, tt.Texts())
		}
		return box.Y
	}
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	more := fmt.Sprintf(t("展开剩余 %d 条记录", "Show %d more notes"), 6)
	before := pos("记录 07")
	tt.Scroll(ui.Point{X: 210, Y: 260}, 0, 2000)
	tt.Frame()
	after := pos("记录 07")
	if after < 80 || after > 320 || before-after < 100 {
		tst.Fatalf("expected a scrolled note: %v -> %v", before, after)
	}
	assertPosition := func(action string) {
		tst.Helper()
		if got := pos("记录 07"); got < after-1 || got > after+1 {
			tst.Errorf("%s moved note from %v to %v", action, after, got)
		}
	}
	click(more)
	if !tt.HasText("记录 01") {
		tst.Fatal("notes did not expand")
	}
	assertPosition("expand")
	a.notifyChannelsUI()
	tt.Frame()
	assertPosition("refresh")
	click(t("文件", "Files"))
	if !tt.HasText(t("共享文件与补丁", "Shared files and patches")) {
		tst.Fatal("files missing")
	}
	click(t("概览", "Overview"))
	assertPosition("tab switch")
	filter := t("事实与证据", "Facts")
	tt.Scroll(ui.Point{X: 210, Y: 260}, 0, pos(filter)-160)
	tt.Frame()
	y := pos(filter)
	click(filter)
	if d.workNoteFilter != "fact" || d.workNotesAll || pos(filter) != y {
		tst.Fatalf("filter moved from %v to %v", y, pos(filter))
	}
	a.channels.revision++
	tt.Frame()
	if pos(filter) != y {
		tst.Fatal("channel revision reset workspace scroll")
	}
	click(t("历史", "History"))
	d.query = "missing-test-query"
	tt.Frame()
	tt.Scroll(ui.Point{X: 210, Y: 260}, 0, 2000)
	tt.Frame()
	search := t("查找", "Search")
	y = pos(search)
	click(search)
	if !tt.HasText(t("没有匹配记录", "No matches")) || pos(search) != y {
		tst.Fatalf("history search did not refresh in place: %v -> %v", y, pos(search))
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
	click(t("群聊协作", "Collaboration"))
	if tt.HasText(t("自动压缩上下文", "Auto-compact context")) {
		tst.Fatalf("channel settings modal should not show auto-compact; texts = %v", tt.Texts())
	}
	a.channels.chModalOpen = false
	tt.Frame()
	// Open member details and set per-member auto-compaction threshold.
	click(t("查看成员 ", "View member ") + mac.Label())
	click(t("自动压缩上下文", "Auto-compact context"))
	click(t("超过 80%", "Above 80%"))
	saved, err := a.channels.store.GetMember(mac.ID)
	if err != nil || saved.CompactPercent != 80 {
		tst.Fatalf("missing member threshold: %+v err=%v", saved, err)
	}
	drv := &stubChannelDriver{}
	h := channels.NewHub(a.channels.store, drv, nil)
	a.channels.hub = h
	if _, err := h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "测试", []string{mac.ID}, nil); err != nil {
		tst.Fatal(err)
	}
	r := drv.turns[0]
	h.RecordTurnContext(r.SessionKey, r.Attempt, &acp.TurnContext{Used: 8200, Size: 10000, AfterUsed: 2100, AfterSize: 10000, Compact: "compacted"})
	h.OnTurnDone(context.Background(), ch.ID, top.ID, mac.ID, "完成")
	a.refreshChannelsCache(ch.ID, top.ID)
	tt.Frame()
	if !tt.HasText("21%") {
		tst.Fatalf("expected compacted percentage '21%%'; texts = %v", tt.Texts())
	}
	if tt.HasText(t("上下文 82%", "Context 82%")) {
		tst.Fatalf("old verbose context text should be gone; texts = %v", tt.Texts())
	}
	click(t("自动压缩上下文", "Auto-compact context"))
	click(t("关闭", "Off"))
	if saved, err = a.channels.store.GetMember(mac.ID); err != nil || saved.CompactPercent != 0 {
		tst.Fatalf("did not disable member threshold: %+v err=%v", saved, err)
	}
	// Member edit modal must reflect and persist CompactPercent as well.
	a.openEditMemberModal(saved)
	a.channels.memModalCompactPercent = 75
	if !a.commitMemberModal() {
		tst.Fatalf("commitMemberModal failed: %s", a.channels.memModalErr)
	}
	if saved, err = a.channels.store.GetMember(mac.ID); err != nil || saved.CompactPercent != 75 {
		tst.Fatalf("edit modal did not save CompactPercent=75: %+v err=%v", saved, err)
	}
	// Gate BillionContext when not yet installed on the member's machine.
	a.biliHosts = map[string]*biliHostState{
		"": {loaded: true, status: bilicontext.Status{Ready: false}},
	}
	a.biliGen++
	tt.Frame()
	if !tt.HasText(t("前往机器安装", "Install on machine")) {
		tst.Fatalf("expected machine install button when bili not installed; texts = %v", tt.Texts())
	}
	a.channelSetMemberBillionContext(ch.ID, saved, true)
	if saved, err = a.channels.store.GetMember(mac.ID); err != nil || saved.BillionContext {
		tst.Fatalf("should refuse enabling BillionContext when machine is not ready: %+v err=%v", saved, err)
	}
	a.openEditMemberModal(saved)
	a.channels.memModalBillionContext = true
	if a.commitMemberModal() {
		tst.Fatal("commitMemberModal should reject enabling BillionContext when machine is not ready")
	}
	a.channels.memModalOpen = false
	// Once installed on the machine, toggle BillionContext in member dock and edit modal.
	a.setBiliHostStatus("", bilicontext.Status{Ready: true, NodeInstalled: true, NodeVersion: "v22.14.0", BiliInstalled: true, BiliVersion: "0.1.219"})
	tt.Frame()
	click(t("切换超长上下文", "Toggle Billion Context"))
	if saved, err = a.channels.store.GetMember(mac.ID); err != nil || !saved.BillionContext {
		tst.Fatalf("dock toggle did not enable BillionContext: %+v err=%v", saved, err)
	}
	if !tt.HasText(t("由 billion-context 接管", "Managed by billion-context")) {
		tst.Fatalf("expected auto-compact row to show managed label when BillionContext is enabled; texts = %v", tt.Texts())
	}
	// Clicking the disabled auto-compact pill must not open the dropdown menu.
	click(t("自动压缩上下文", "Auto-compact context"))
	if tt.HasText(t("超过 80%", "Above 80%")) {
		tst.Fatalf("auto-compact menu should not open when BillionContext is enabled; texts = %v", tt.Texts())
	}
	// Backend setter must also refuse changing CompactPercent while BillionContext is enabled.
	a.channelSetMemberCompactPercent(ch.ID, saved, 80)
	if saved, err = a.channels.store.GetMember(mac.ID); err != nil || saved.CompactPercent != 75 {
		tst.Fatalf("CompactPercent should stay 75 when BillionContext is enabled: %+v err=%v", saved, err)
	}
	a.openEditMemberModal(saved)
	tt.Frame()
	if !a.channels.memModalBillionContext {
		tst.Fatal("edit modal did not load BillionContext=true")
	}
	if !tt.HasText(t("由 billion-context 接管", "Managed by billion-context")) {
		tst.Fatalf("edit modal should show managed label when BillionContext is enabled; texts = %v", tt.Texts())
	}
	click(t("自动压缩上下文", "Auto-compact context"))
	if tt.HasText(t("超过 80%", "Above 80%")) {
		tst.Fatalf("edit modal auto-compact menu should not open when BillionContext is enabled; texts = %v", tt.Texts())
	}
	a.channels.memModalBillionContext = false
	if !a.commitMemberModal() {
		tst.Fatalf("commitMemberModal failed: %s", a.channels.memModalErr)
	}
	if saved, err = a.channels.store.GetMember(mac.ID); err != nil || saved.BillionContext {
		tst.Fatalf("edit modal did not save BillionContext=false: %+v err=%v", saved, err)
	}
}
