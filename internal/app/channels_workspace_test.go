package app

import (
	"context"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
	"testing"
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
	tt := ui.NewTester(a.View, 1400, 960)
	tt.Frame()
	if err := tt.Click("话题工作区"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("共享记录") || !tt.HasText("记录A") {
		tst.Fatalf("workspace: %v", tt.Texts())
	}
	if err := tt.Click("返回频道"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("频道协作设置"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("协作模式"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("只接力一轮"); err != nil {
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
	if err := tt.Click("切换共享文件"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("编辑频道约定"); err != nil {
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
	click("频道协作设置")
	for _, label := range []string{"基础设置", "任务分派", "数据共享", "协作行为", "高级设置"} {
		if !tt.HasText(label) {
			tst.Fatal("missing section", label)
		}
	}
	click("添加任务类型")
	dock := &a.channels.dock
	dock.routeAddName = " Data   QA "
	dock.routeKeywords = "Trace， JD、复查"
	dock.routeDescription = "负责订单日志"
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
	if dock.routeDescription != route.Description {
		tst.Fatal("editing lost existing values")
	}
	dock.routeAddName = "开发任务"
	tt.Frame()
	click("保存类型")
	if !dock.routeAddOpen || dock.routeError == "" {
		tst.Fatal("duplicate task was accepted")
	}
}
