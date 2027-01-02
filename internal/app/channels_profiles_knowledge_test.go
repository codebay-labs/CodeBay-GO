package app

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestPhase5MergedInstructionsUnifiedPermissionAndKnowledge(tst *testing.T) {
	a, ch, vm, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	ch.Description = "旧频道说明"
	ch.Collaboration.Instructions = "先核实日志"
	ch.IsolationMode = channels.IsolationMode("lease")
	ch, err := h.store.UpdateChannel(ch)
	if err != nil {
		tst.Fatal(err)
	}

	// Merged channel instructions preserve IsolationMode and clear legacy Description.
	a.openEditChannelModal(ch)
	if a.channels.chModalCollab.Instructions != "旧频道说明\n先核实日志" {
		tst.Fatalf("unexpected merged instructions: %q", a.channels.chModalCollab.Instructions)
	}
	if !a.commitChannelModal() {
		tst.Fatal(a.channels.chModalErr)
	}
	a.channels.chModalOpen = false
	updatedCh, err := h.store.GetChannel(ch.ID)
	if err != nil || updatedCh.Description != "" || updatedCh.Collaboration.Instructions != "旧频道说明\n先核实日志" || updatedCh.IsolationMode != channels.IsolationShared {
		tst.Fatalf("merged channel save wrong: %+v %v", updatedCh, err)
	}

	// Unified permission dropdown: selecting Auto-approve clears Mode; selecting Mode clears Auto-approve.
	a.openEditMemberModal(vm)
	a.channels.memModalAgentsHost = memberAgentEnvKey(vm.Remote)
	a.channels.memModalAgentInstalls = map[string]string{vm.AgentKind: "/usr/bin/" + vm.AgentKind}
	a.channels.memModalSkillsHost = memberSkillEnvKey(vm.Remote, vm.AgentKind, vm.WorkDir)
	tst.Cleanup(func() {
		a.resetMemberAgentDiscovery(a.channels)
		a.resetMemberSkillDiscovery(a.channels)
	})
	tt := ui.NewTester(a.channelsModals, 900, 760)
	tt.Frame()
	if tt.HasText("自动审批工具调用") {
		tst.Fatal("duplicate bottom auto-approve switch must be removed")
	}
	if err := tt.Click("跟随默认设置"); err != nil {
		tst.Fatalf("open permission menu: %v; %v", err, tt.Texts())
	}
	a.notifyChannelsUI()
	tt.Frame()
	if err := tt.Click("自动放行单次工具调用"); err != nil {
		tst.Fatalf("select auto approve: %v; %v", err, tt.Texts())
	}
	tt.Frame()
	if !a.channels.memModalAutoApprove || a.channels.memModalMode != "" {
		tst.Fatalf("expected auto_approve=true mode='', got %v %q", a.channels.memModalAutoApprove, a.channels.memModalMode)
	}
	if !a.commitMemberModal() {
		tst.Fatal(a.channels.memModalErr)
	}
	a.channels.memModalOpen = false
	savedVM, _ := h.store.GetMember(vm.ID)
	if !savedVM.AutoApprove || savedVM.PermissionMode != "" {
		tst.Fatalf("saved member permission wrong: %+v", savedVM)
	}

	// Drain the saved member's metadata event on the modal tester before
	// replacing it. Unlike the real unified window, two Tester instances
	// have separate UI queues; closing a queue with a pending single-flight
	// callback would leave the app waiting forever.
	h.settle()
	waitForCondition(tst, tt, func() bool {
		return !a.channels.refreshIO.running && a.channels.refreshIO.pending.empty()
	}, "member settings metadata refresh")
	tt.Close()
	// Save the reply to group knowledge and verify it remains accessible in another topic.
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = dockMinWidth
	a.dockSt().widthRestored = true
	top := updatedCh.Topics[0]
	msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: vm.ID, SenderName: vm.Label(), Text: "接口采用幂等键", Status: channels.MessageDone})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	view := ui.NewTester(a.View, 1400, 1120)
	view.Frame()
	waitForCondition(tst, view, func() bool { return view.HasText(msg.Text) }, "saved reply visible in topic")
	// Sage moved the action from the permanent footer to the message
	// action sheet. Exercise the actual new entry, not the old footer.
	if err := view.Hover(msg.Text); err != nil {
		tst.Fatal(err)
	}
	view.Frame()
	if err := view.Click(fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), msg.ID)); err != nil {
		tst.Fatal(err, view.Texts())
	}
	view.Frame()
	if err := view.Click("保存到群聊知识库"); err != nil {
		tst.Fatal(err, view.Texts())
	}
	waitForCondition(tst, view, func() bool {
		items, err := h.store.ListChannelKnowledge(ch.ID, true)
		return err == nil && len(items) == 1
	}, "knowledge persisted via Sage action sheet")
	items, err := h.store.ListChannelKnowledge(ch.ID, true)
	if err != nil || len(items) != 1 || items[0].Content != "接口采用幂等键" {
		tst.Fatalf("knowledge not persisted: %+v %v", items, err)
	}
	other, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "后续话题"})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, other.ID)

	waitForCondition(tst, view, func() bool {
		return a.channels.dock.topicID == other.ID && view.HasText("群聊知识")
	}, "other topic knowledge tab")
	if err := view.Click("群聊知识"); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, view, func() bool { return view.HasText("接口采用幂等键") }, "manual knowledge entry")
	if !a.channels.dock.knowledgeOpen || !view.HasText("接口采用幂等键") {
		tst.Fatalf("dock knowledge list missing item: open=%v topic=%q active=%q texts=%v", a.channels.dock.knowledgeOpen, a.channels.dock.topicID, a.channels.activeTopicID, view.Texts())
	}

	empty, err := h.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "空知识库"})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(empty.ID, empty.Topics[0].ID)
	waitForCondition(tst, view, func() bool {
		return a.channels.dock.topicID == empty.Topics[0].ID && view.HasText("群聊知识")
	}, "empty group topic knowledge tab")
	if a.channels.dock.knowledgeOpen {
		tst.Fatal("knowledge drawer should reset when switching channels")
	}
	// The previous group's sidebar preview still includes its last message.
	if err := view.Click("群聊知识"); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, view, func() bool {
		return view.HasText("暂无可复用成果，阶段完成或共享 Demo 后将自动沉淀。")
	}, "empty automatic knowledge")
	if !a.channels.dock.knowledgeOpen || !view.HasText("0 条") || !view.HasText("暂无可复用成果，阶段完成或共享 Demo 后将自动沉淀。") || len(a.channels.savedMessages) != 0 {
		tst.Fatalf("knowledge leaked across channels: open=%v topic=%q active=%q saved=%v texts=%v", a.channels.dock.knowledgeOpen, a.channels.dock.topicID, a.channels.activeTopicID, a.channels.savedMessages, view.Texts())
	}
}

func TestChannelAutomaticKnowledgeCrossTopicDemo(tst *testing.T) {
	a, ch, _, dev := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	source := ch.Topics[0]
	h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, source.ID, "验证原型", []string{dev.ID}, nil)
	h.settle()
	ticket := channelmcp.Ticket{ID: channels.SessionKey(ch.ID, source.ID, dev.ID), Turn: h.hub.MemberStatus(ch.ID, source.ID, dev.ID).ActiveMsgID}
	for _, body := range []string{"<h1>Demo v1</h1>", "<h1>Demo v2</h1>"} {
		r := h.hub.ChannelTool("", ticket, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Path: "prototype.html"}, Data: []byte(body)})
		if r.Error != "" {
			tst.Fatal(r.Error)
		}
	}
	h.hub.OnTurnDone(context.Background(), ch.ID, source.ID, dev.ID, "原型已完成验证")
	h.settle()
	other, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "复用原型"})
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, other.ID)
	h.selectTopic(ch.ID, other.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 450
	a.dockSt().widthRestored = true
	tt := ui.NewTester(a.View, 1440, 1120)
	tt.Frame()
	if err = tt.Click(t("群聊知识", "Group knowledge")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool {
		v := a.channels.dock.knowledgeView
		if v == nil || !v.loaded {
			return false
		}
		for _, item := range v.items {
			if item.Automatic && item.Artifact != nil && item.Artifact.Name == "prototype.html" && item.Artifact.Version == 2 {
				return true
			}
		}
		return false
	}, "latest automatic Demo from another topic")
	v := a.channels.dock.knowledgeView
	var demo channels.KnowledgeItem
	for _, item := range v.items {
		if item.Automatic && item.Artifact != nil && item.Artifact.Version == 2 {
			demo = item
			break
		}
	}
	if demo.Artifact == nil || demo.Artifact.TopicID != source.ID || !demo.Artifact.LocalAvailable || demo.Artifact.Version != 2 {
		tst.Fatalf("wrong artifact reference: %+v", demo)
	}
	for _, want := range []string{t("可复用成果 · 自动沉淀", "Reusable results · automatic"), "prototype.html", "v2", t("预览 Demo", "Preview demo")} {
		if !tt.HasText(want) {
			tst.Fatal(want, tt.Texts())
		}
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "(kn-auto-artifact-") {
			tst.Fatal("machine reference exposed in stage card", text)
		}
	}
	if capture := os.Getenv("CODEBAY_KNOWLEDGE_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
	if err = tt.Click(t("预览 Demo", "Preview demo")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool { d := a.channels.dock.demo; return d != nil && !d.loading && d.preview != nil }, "exact immutable Demo preview")
	if err = tt.Click(t("关闭", "Close")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	// Reuse creates a draft only, and uses the exact authorized knowledge reference.
	before := h.count("channels.send")
	a.reuseKnowledgeDraft(ch.ID, demo)
	draft := *a.channels.draftPtr(other.ID)
	if !strings.Contains(draft, `artifact_read(knowledge_id="`+demo.ID+`", action="download", path="prototype.html")`) || !strings.Contains(draft, demo.ID) || h.count("channels.send") != before {
		tst.Fatal(draft)
	}
	for _, item := range v.items {
		if item.Automatic && item.Artifact == nil {
			a.reuseKnowledgeDraft(ch.ID, item)
			if !strings.Contains(*a.channels.draftPtr(other.ID), `channel_search(scope="channel", knowledge_id="`+item.ID+`")`) {
				tst.Fatal("incorrect stage reuse draft")
			}
			break
		}
	}
	// Closing the independent preview remounts the conversation dock. Let its
	// restored scroll viewport settle before interacting with the header.
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	tt.Scroll(ui.Point{X: 1200, Y: 600}, 0, -2000)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if err = tt.Click(t("历史版本", "Older versions")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool {
		for _, item := range v.items {
			if item.Artifact != nil && item.Artifact.Version == 1 && item.Status == channels.KnowledgeSuperseded {
				return true
			}
		}
		return false
	}, "older immutable Demo version")
	if !tt.HasText(t("已替代版本", "Superseded versions")) {
		tst.Fatal(tt.Texts())
	}
	// Group tab and history/search state survive topic changes, not channel changes.
	h.selectTopic(ch.ID, source.ID)
	tt.Frame()
	if !a.channels.dock.knowledgeOpen || a.channels.dock.knowledgeView != v || !v.history {
		tst.Fatal("group tab lost after topic change", tt.Texts())
	}
	h.selectTopic(ch.ID, other.ID)
	tt.Frame()
	if !a.channels.dock.knowledgeOpen || a.channels.dock.knowledgeView != v || !v.history {
		tst.Fatal("group tab lost after switching back", tt.Texts())
	}
	tt.Scroll(ui.Point{X: 1200, Y: 600}, 0, -2000)
	tt.Frame()
	if err = tt.Click(t("来源阶段", "Source stage")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.selected && d.focus != nil && d.focus.item != nil && d.focus.item.RequestMessageID == demo.RequestMessageID && d.focus.item.TopicID == source.ID
	}, "knowledge links exact stage")
	if a.channels.dock.knowledgeOpen || a.channels.activeTopicID != source.ID {
		tst.Fatal("knowledge navigation did not leave tab for source topic", tt.Texts())
	}
}

// The metadata cache can lag an explicit selection. A frame rendered before
// the authoritative refresh must not overwrite that selection or expose the
// wrong conversation. Once the refresh completes, real deletions still fall
// back to a valid topic.
func TestKnowledgeTopicSelectionSurvivesStaleMetadata(tst *testing.T) {
	old := channels.Topic{ID: "old", ChannelID: "group", Title: "Original topic"}
	next := channels.Topic{ID: "next", ChannelID: "group", Title: "New topic"}
	group := channels.Channel{ID: "group", Topics: []channels.Topic{old}}
	st := &channelsState{list: []channels.Channel{group}, activeID: group.ID, activeTopicID: next.ID, activeTopicByChannel: map[string]string{group.ID: next.ID}}
	a := &App{channels: st}
	st.refreshIO.running = true
	if _, _, ok := a.activeTopic(); ok || st.activeTopicID != next.ID {
		tst.Fatalf("stale list replaced explicit topic selection: %q, selected=%t", st.activeTopicID, ok)
	}
	st.refreshIO.running = false
	st.refreshIO.pending.meta = true
	if _, _, ok := a.activeTopic(); ok || st.activeTopicID != next.ID {
		tst.Fatal("queued refresh must preserve explicit selection")
	}
	st.refreshIO.pending = channelRefreshPlan{}
	st.list[0].Topics = append(st.list[0].Topics, next)
	if _, top, ok := a.activeTopic(); !ok || top.ID != next.ID {
		tst.Fatalf("newly loaded selection not visible: %+v", top)
	}
	st.list[0].Topics = []channels.Topic{old}
	resolved := resolveRefreshView(channelRefreshView{active: group.ID, topic: next.ID, remembered: next.ID}, st.list)
	if resolved.topic != old.ID {
		tst.Fatalf("deleted selection not repaired by authoritative metadata: %q", resolved.topic)
	}
	st.activeTopicID = resolved.topic
	if _, top, ok := a.activeTopic(); !ok || top.ID != old.ID {
		tst.Fatalf("deleted topic did not settle on valid fallback: %+v", top)
	}
}
