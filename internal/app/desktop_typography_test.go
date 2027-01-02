package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDesktopTypographyAndModalFields(tst *testing.T) {
	for _, p := range []Palette{Light(), Dark()} {
		r := s.Resolve(modalFieldStyle(p))
		if r.FontWeight() != s.Regular || r.BorderWidth() != 1 || r.Radius() != panelControlRadius+1 || r.BorderColor() != p.Hairline {
			tst.Fatalf("modal text field style drifted: %+v", r)
		}
		if th := p.Theme(); th.Focus != p.Brand || th.FocusRingWidth != 1 || th.FocusRingOffset != 0 {
			tst.Fatal("desktop keyboard focus must use the subtle Sage outline")
		}
	}
	a, ch, designer, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	src := "保留了你喜欢的简约风格，普通正文采用统一的细字重。\n\n**重点内容**与普通正文应有明显区别。\n\n- 列表正文使用相同字号和字重。\n- 支持代码 `search.ts` 与正常链接。\n\n| 配色 | 主色 | 设计气质 |\n| --- | --- | --- |\n| 酒红 | `#892643` | 精致、沉稳 |\n| 松墨 | `#165947` | 克制、专业、耐看 |\n\n普通段落、**强调文字**、`inline code` 都需要保持清晰。"
	now := time.Now().Add(-3 * time.Minute)
	user, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Status: channels.MessageDone, Text: "搜索体验调整后，再核对字号和界面效果。", CreatedAt: now})
	if err != nil {
		tst.Fatal(err)
	}
	reply, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: designer.ID, SenderName: designer.Label(), SenderHandle: designer.Handle, TriggerID: user.ID, Status: channels.MessageDone, Text: src, CreatedAt: now.Add(time.Minute)})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	a.palette = Dark()
	tt := ui.NewTester(a.View, 1440, 840)
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()
	theme := a.channelMarkdownOptions(ch, top, 1).Theme
	body := s.Resolve(channelMessageTextStyle(channelReadingFont, channelReadingWeight, a.palette.Ink))
	sender := s.Resolve(channelMessageTextStyle(channelSenderFont, channelSenderWeight, a.palette.Ink))
	if body.FontSize()-sender.FontSize() != 1 || body.FontWeight() != s.Light || body.FontWeight() >= sender.FontWeight() || theme.FontSize != body.FontSize() || theme.StrongWeight <= body.FontWeight() {
		tst.Fatal("reading weight and explicit emphasis must be distinct")
	}
	if !tt.HasText("精致、沉稳") || !tt.HasText("列表正文使用相同字号和字重。") || !tt.HasText("搜索体验调整后，再核对字号和界面效果。") {
		tst.Fatal("table body missing", tt.Texts())
	}
	capture := func(name string) {
		tst.Helper()
		dir := os.Getenv("CODEBAY_SAGE_CAPTURE")
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			tst.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			tst.Fatal(err)
		}
	}
	capture("soft9-round9-typography-dark")
	a.openVerifyModal(ch, top)
	a.refreshModel()
	tt.Frame()
	tt.Frame()
	if !tt.HasText(t("话题验收", "Topic acceptance")) || !tt.HasText(t("执行目录", "Directory")) {
		tst.Fatal("topic acceptance modal missing", tt.Texts())
	}
	capture("soft9-acceptance-dark")
	a.palette = Light()
	tt.SetDark(false)
	a.refreshModel()
	tt.Frame()
	tt.Frame()
	capture("soft9-acceptance-light")

	// WorkAction is hydrated from persisted WorkTurn metadata, not written by
	// AppendMessage. Feed the actual reading-card renderer the same records
	// with that metadata present, without fabricating stored work runs.
	reply.Source = "codebay_ui"
	grouped := channels.Message{ID: reply.ID + 1, ChannelID: ch.ID, TopicID: top.ID, SenderID: designer.ID, SenderName: designer.Label(), SenderType: channels.SenderMember, TriggerID: user.ID, Source: "channel_mcp", WorkAction: "task_complete", Status: channels.MessageDone, Text: "视觉验收已完成。", CreatedAt: now.Add(2 * time.Minute)}
	orphan := grouped
	orphan.ID++
	orphan.TriggerID = 0
	orphan.Text = "独立检查已完成。"
	rows := buildChannelDisplayRows([]channels.Message{user, reply, grouped, orphan})
	if len(rows) != 3 || len(rows[1].extraPosts) != 1 {
		tst.Fatalf("fixture failed to fold: %+v", rows)
	}
	a.palette = Dark()
	tt = ui.NewTester(func() {
		ui.Themed(a.palette.Theme()).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(a.palette.Canvas), s.Padding(25), s.Gap(22)).Children(func() {
			for _, row := range rows {
				a.channelReadingCard(ch, top, row, "")
			}
		})
	}, 1120, 720)
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()
	if !tt.HasText(t("执行过程 1", "Process 1")) && !tt.HasText(t("1 条过程", "1 steps")) {
		tst.Fatal("folded process missing", tt.Texts())
	}
	capture("soft9-round9-cards-status-dark")
}

// Every entry below goes through the real Crew window and native dialog
// renderer. A shared sheet is invariant across forms and the DM selector.
func TestDesktopModalFamilyVisual(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			a, ch, _, mem := policyTestApp(tst, nil)
			h := daemonFor(tst, a)
			_, err := h.store.CreateMemberProfile(channels.MemberProfile{Name: "设计助手", AgentKind: "claude", WorkDir: mem.WorkDir, Avatar: "portrait:2"})
			if err != nil {
				tst.Fatal(err)
			}
			top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "搜索体验优化"})
			if err != nil {
				tst.Fatal(err)
			}
			h.refreshChannelsCache(ch.ID, top.ID)
			h.selectTopic(ch.ID, top.ID)
			a.switchMode(workspace.Channels)
			a.dockCollapsed = false
			a.dockWidth = 380
			a.dockSt().widthRestored = true
			a.palette = PaletteFor("", dark)
			a.appearance = themeLabel(dark)
			tt := ui.NewTester(a.View, 1440, 840)
			tt.SetDark(dark)
			tt.Frame()
			click := func(label string) {
				tst.Helper()
				if err := tt.Click(label); err != nil {
					tst.Fatal(err, tt.Texts())
				}
				tt.Frame()
				tt.Advance(200 * time.Millisecond)
				tt.Frame()
			}
			check := func(name, title, action string, narrow bool) {
				tst.Helper()
				r, ok := tt.Find(title)
				if !ok || r.W <= 0 || r.X < 0 || r.Y < 0 {
					tst.Fatal("missing dialog title", title, r, tt.Texts())
				}
				closeR, ok := tt.Find(t("关闭", "Close"))
				if !ok || closeR.X <= r.X || closeR.H < 20 || closeR.Y > r.Y+28 || closeR.Y+closeR.H < r.Y {
					tst.Fatal("close icon is not in title row", title, r, closeR)
				}
				if action != "" {
					if b, ok := tt.Find(action); !ok || b.H <= 0 || b.X < 0 || b.Y < 0 {
						tst.Fatal("missing pinned action", action, b)
					}
				}
				if dir := os.Getenv("CODEBAY_SAGE_CAPTURE"); dir != "" {
					f, e := os.Create(filepath.Join(dir, "soft9-round8-"+name+"-"+themeLabel(dark)+".png"))
					if e != nil {
						tst.Fatal(e)
					}
					if e = png.Encode(f, tt.Image()); e != nil {
						f.Close()
						tst.Fatal(e)
					}
					f.Close()
				}
				if narrow {
					tt.Resize(680, 500)
					tt.Frame()
					tt.Advance(200 * time.Millisecond)
					tt.Frame()
					if b, ok := tt.Find(action); !ok || b.X+b.W > 680 || b.Y+b.H > 500 || b.Y < 0 {
						tst.Fatal("narrow footer clipped", name, b)
					}
					tt.Resize(1440, 840)
					tt.Frame()
					tt.Advance(200 * time.Millisecond)
					tt.Frame()
				}
				click(t("关闭", "Close"))
				if a.channels.chModalOpen || a.channels.topicModalOpen || a.channels.verModalOpen || a.channels.desktopDMPickerOpen {
					tst.Fatal("close did not clear modal", name)
				}
			}
			// Open using the same conversation actions the user sees.
			click(t("新建群聊或私聊", "New chat"))
			click(t("发起私聊", "New direct message"))
			check("dm", t("选择私聊对象", "Choose conversation partner"), "", false)
			click(t("新建群聊或私聊", "New chat"))
			click(t("新建群聊", "New group chat"))
			check("group", t("新建群聊", "New group chat"), t("创建群聊", "Create group"), true)
			click(t("新建群聊或私聊", "New chat"))
			click(t("新建话题", "New topic"))
			check("topic", t("新建话题", "New Topic"), t("创建话题", "Create topic"), true)
			click(t("设定验收", "Set acceptance"))
			check("acceptance", t("话题验收", "Topic acceptance"), t("保存", "Save"), true)
			click(t("群聊设置", "Group settings"))
			check("settings", t("编辑群聊设置", "Group settings"), t("保存", "Save"), true)
			if r := s.Resolve(desktopDialogSurface(a.palette)); r.Background() != a.palette.Drawer || r.Radius() != 16 || r.BorderWidth() != 0 {
				tst.Fatal("dialog surface drift")
			}
		})
	}
}
