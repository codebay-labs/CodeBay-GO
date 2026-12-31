package app

import (
	"testing"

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
	// Bili discovery can finish while the permission menu is open. Only
	// its own status row should refresh, never the menu or whole editor.
	a.biliGen++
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

	// Save the reply to group knowledge and verify it remains accessible in another topic.
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = dockMinWidth
	a.dockSt().widthRestored = true
	top := updatedCh.Topics[0]
	if _, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: vm.ID, SenderName: vm.Label(), Text: "接口采用幂等键", Status: channels.MessageDone}); err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	view := ui.NewTester(a.View, 1400, 1120)
	view.Frame()
	if err := view.Click("保存到群聊知识库"); err != nil {
		tst.Fatal(err, view.Texts())
	}
	view.Frame()
	items, err := h.store.ListChannelKnowledge(ch.ID, true)
	if err != nil || len(items) != 1 || items[0].Content != "接口采用幂等键" {
		tst.Fatalf("knowledge not persisted: %+v %v", items, err)
	}
	other, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "后续话题"})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, other.ID)
	view.Frame()
	view.Frame()
	if !view.HasText("1 条") {
		tst.Fatalf("collapsed knowledge count lost after topic change: %v", view.Texts())
	}
	if err := view.Click("群聊知识库"); err != nil {
		tst.Fatal(err)
	}
	view.Frame()
	if !a.channels.dock.knowledgeOpen || !view.HasText("接口采用幂等键") {
		tst.Fatalf("dock knowledge list missing item: open=%v topic=%q active=%q texts=%v", a.channels.dock.knowledgeOpen, a.channels.dock.topicID, a.channels.activeTopicID, view.Texts())
	}

	empty, err := h.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "空知识库"})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(empty.ID, empty.Topics[0].ID)
	view.Frame()
	view.Frame()
	if a.channels.dock.knowledgeOpen {
		tst.Fatal("knowledge drawer should reset when switching channels")
	}
	// The previous group's sidebar preview still includes its last message.
	if err := view.Click("群聊知识库"); err != nil {
		tst.Fatal(err)
	}
	view.Frame()
	if !a.channels.dock.knowledgeOpen || !view.HasText("0 条") || !view.HasText("点击消息下方的「保存到群聊知识库」，让其他话题复用这条消息。") || len(a.channels.savedMessages) != 0 {
		tst.Fatalf("knowledge leaked across channels: open=%v topic=%q active=%q saved=%v texts=%v", a.channels.dock.knowledgeOpen, a.channels.dock.topicID, a.channels.activeTopicID, a.channels.savedMessages, view.Texts())
	}
}
