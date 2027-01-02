package app

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func captureCrewAudit(tst *testing.T, tt *ui.Tester, name string) {
	tst.Helper()
	if dir := os.Getenv("CODEBAY_CREW_AUDIT_CAPTURE"); dir != "" {
		f, e := os.Create(filepath.Join(dir, name+".png"))
		if e != nil {
			tst.Fatal(e)
		}
		defer f.Close()
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
	}
}
func checkCrewAuditHeader(tst *testing.T, tt *ui.Tester, title, close string) {
	tst.Helper()
	tr, ok := tt.Find(title)
	cr, ok2 := tt.Find(close)
	if !ok || !ok2 || cr.X <= tr.X || cr.Y > tr.Y+28 || cr.Y+cr.H < tr.Y || cr.H < 20 {
		tst.Fatalf("header close not aligned: %q %v / %q %v", title, tr, close, cr)
	}
}
func TestCrewRemainingMemberAndEditModalVisual(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			a, ch, _, mem := policyTestApp(tst, nil)
			h := daemonFor(tst, a)
			top := ch.Topics[0]
			msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Text: "Refine the search results and error states."})
			if err != nil {
				tst.Fatal(err)
			}
			h.selectTopic(ch.ID, top.ID)
			a.switchMode(workspace.Channels)
			a.dockCollapsed = true
			a.appearance = themeLabel(dark)
			a.palette = PaletteFor("", dark)
			tt := ui.NewTester(a.View, 1280, 820)
			tt.SetDark(dark)
			tt.Frame()
			settle := func() { tt.Frame(); tt.Advance(200 * time.Millisecond); tt.Frame() }
			a.openEditMemberModal(mem)
			a.channels.memModalWorkDir = "/workspace/my-app"
			settle()
			checkCrewAuditHeader(tst, tt, t("编辑成员", "Edit member"), t("关闭", "Close"))
			captureCrewAudit(tst, tt, "member-"+themeLabel(dark))
			tt.Resize(680, 500)
			settle()
			if b, ok := tt.Find(t("保存更新", "Save changes")); !ok || b.Y < 0 || b.Y+b.H > 500 || b.X+b.W > 680 {
				tst.Fatalf("member footer offscreen: %v %v", ok, b)
			}
			if err := tt.Click(t("关闭", "Close")); err != nil {
				tst.Fatal(err)
			}
			settle()
			if a.channels.memModalOpen {
				tst.Fatal("member header close failed")
			}
			tt.Resize(1280, 820)
			settle()
			a.openChannelMessageEdit(msg)
			settle()
			title := fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID)
			checkCrewAuditHeader(tst, tt, title, t("关闭编辑消息", "Close message editor"))
			captureCrewAudit(tst, tt, "edit-"+themeLabel(dark))
			if err := tt.Click(t("关闭编辑消息", "Close message editor")); err != nil {
				tst.Fatal(err)
			}
			settle()
			if a.channels.edit != nil || len(h.driver.Turns()) != 0 {
				tst.Fatal("closing message editor sent a turn")
			}
		})
	}
}
func TestCrewRemainingFeishuModalVisual(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			a, cur, _ := newFakeFeishuApp(tst, feishuViewState{App: "cli_demo", Enabled: true, Connection: "online", Bindings: map[string]feishuBinding{}}, nil)
			h := daemonFor(tst, a)
			ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "Design review"})
			if err != nil {
				tst.Fatal(err)
			}
			top := ch.Topics[0]
			f := a.feishuState()
			cur.Bindings[ch.ID] = feishuBinding{Chat: "fixture-chat", Owner: "fixture-user", feishuOptions: feishuOptions{Enabled: true, Notify: true, Reply: true}}
			cur.Channels = []feishuChannelInfo{{ID: ch.ID, Name: ch.Name, Project: ch.ProjectKey, Topics: []feishuTopicInfo{{ID: top.ID, Title: top.Title, Link: &feishuLink{Root: "fixture-thread"}}}}}
			f.view.Bindings = cur.Bindings
			f.view.Channels = cur.Channels
			f.loaded = true
			h.selectTopic(ch.ID, top.ID)
			a.switchMode(workspace.Channels)
			a.dockCollapsed = true
			a.appearance = themeLabel(dark)
			a.palette = PaletteFor("", dark)
			tt := ui.NewTester(a.View, 1280, 820)
			tt.SetDark(dark)
			tt.Frame()
			a.openFeishuTopicModal(ch.ID, top.ID)
			waitForCondition(tst, tt, func() bool { return tt.HasText(t("暂停同步", "Pause")) && !f.loading }, "Feishu modal ready")
			checkCrewAuditHeader(tst, tt, t("飞书同步", "Feishu sync"), t("关闭飞书同步", "Close Feishu sync"))
			if err := tt.Click(t("话题独立配置", "Topic override")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			tt.Advance(200 * time.Millisecond)
			tt.Frame()
			captureCrewAudit(tst, tt, "feishu-"+themeLabel(dark))
			tt.Resize(680, 500)
			tt.Frame()
			tt.Advance(200 * time.Millisecond)
			tt.Frame()
			if b, ok := tt.Find(t("保存独立配置", "Save topic")); !ok || b.Y < 0 || b.Y+b.H > 500 || b.X+b.W > 680 {
				tst.Fatalf("Feishu footer offscreen: %v %v", ok, b)
			}
			if err := tt.Click(t("关闭飞书同步", "Close Feishu sync")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if f.topicModalOpen {
				tst.Fatal("Feishu header close failed")
			}
		})
	}
}
