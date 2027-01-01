package app

import (
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
	"strings"
	"testing"
)

func TestChannelRetiredSideQueryNoDispatch(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	if tt.HasText(t("旁路提问", "Side question")) {
		tst.Fatal("retired tab remains")
	}
	draft := a.channels.draftPtr(top.ID)
	*draft = "/"
	a.notifyChannelsUI()
	tt.Frame()
	if tt.HasText(t("旁路提问", "Side question")) || tt.HasText(t("查看进度", "Progress")) {
		tst.Fatal("retired slash actions remain")
	}
	before := h.count(protocol.MethodChannelsSend)
	for _, command := range []string{"/btw test", "/BTW @dev test", "/progress", "@dev /btw test"} {
		*draft = command
		a.sendChannelDraft(ch.ID, top.ID)
		if !strings.Contains(a.err, t("已下线", "retired")) || h.count(protocol.MethodChannelsSend) != before || h.count(protocol.MethodChannelsSideStart) != 0 {
			tst.Fatalf("command dispatched: %q err=%s", command, a.err)
		}
		if *draft != command {
			tst.Fatal("retired command should preserve draft")
		}
	}
}

func TestChannelRetiredSideQuerySettingsHidden(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.OpenSettingsPageForRender(settingsPageIndex("ai"))
	tt := ui.NewTester(bindTestView(a, a.SettingsViewForRender()), 1060, 920)
	tt.Frame()
	if tt.HasText(t("旁路提问", "Side questions")) || tt.HasText(t("允许旁路问答使用 AI", "Allow AI side questions")) {
		tst.Fatal(tt.Texts())
	}
	opts := feishuOptions{SideQuestions: true}
	ft := ui.NewTester(bindTestView(a, func() { a.feishuPermissionOptionToggles(&opts, false) }), 420, 420)
	ft.Frame()
	if !ft.HasText(t("工具审批", "Approvals")) || ft.HasText(t("允许群旁路问答", "Group side questions")) {
		tst.Fatal(ft.Texts())
	}
}
