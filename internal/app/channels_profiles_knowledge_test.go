package app

import (
	"context"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestPhase5MergedInstructionsUnifiedPermissionAndKnowledge(tst *testing.T) {
	a, ch, vm, _ := policyTestApp(tst, nil)
	ch.Description = "旧频道说明"
	ch.Collaboration.Instructions = "先核实日志"
	ch.IsolationMode = channels.IsolationLease
	ch, err := a.channels.store.UpdateChannel(ch)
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
	updatedCh, err := a.channels.store.GetChannel(ch.ID)
	if err != nil || updatedCh.Description != "" || updatedCh.Collaboration.Instructions != "旧频道说明\n先核实日志" || updatedCh.IsolationMode != channels.IsolationLease {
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
	savedVM, _ := a.channels.store.GetMember(vm.ID)
	if !savedVM.AutoApprove || savedVM.PermissionMode != "" {
		tst.Fatalf("saved member permission wrong: %+v", savedVM)
	}

	// Promote note from topic workspace into channel knowledge base and view in dock.
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = dockMinWidth
	a.dockSt().widthRestored = true
	top := updatedCh.Topics[0]
	a.channels.hub.SendUserMessage(context.Background(), ch.ID, top.ID, "@dev 总结方案")
	a.channels.hub.OnTurnDone(context.Background(), ch.ID, top.ID, vm.ID, "[[结论:接口采用幂等键]]")
	a.loadTopicWork(top.ID)
	view := ui.NewTester(a.View, 1400, 1120)
	view.Frame()
	if err := view.Click("话题工作区"); err != nil {
		tst.Fatal(err)
	}
	view.Frame()
	if err := view.Click("沉淀"); err != nil {
		tst.Fatalf("click promote: %v; %v", err, view.Texts())
	}
	view.Frame()
	items, err := a.channels.store.ListChannelKnowledge(ch.ID, true)
	if err != nil || len(items) != 1 || items[0].Content != "接口采用幂等键" {
		tst.Fatalf("knowledge not persisted: %+v %v", items, err)
	}
	if err := view.Click("返回频道"); err != nil {
		tst.Fatal(err)
	}
	view.Frame()
	other, err := a.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "后续话题"})
	if err != nil {
		tst.Fatal(err)
	}
	a.selectTopic(ch.ID, other.ID)
	view.Frame()
	view.Frame()
	if !view.HasText("1 条") {
		tst.Fatalf("collapsed knowledge count lost after topic change: %v", view.Texts())
	}
	if err := view.Click("频道知识库"); err != nil {
		tst.Fatal(err)
	}
	view.Frame()
	if !view.HasText("接口采用幂等键") {
		tst.Fatalf("dock knowledge list missing item: %v", view.Texts())
	}

	empty, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "空知识库"})
	if err != nil {
		tst.Fatal(err)
	}
	a.selectTopic(empty.ID, empty.Topics[0].ID)
	view.Frame()
	view.Frame()
	if !view.HasText("0 条") || view.HasText("接口采用幂等键") {
		tst.Fatal("knowledge leaked across channels", view.Texts())
	}
}
