package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

// channelThreadDrawer renders the Feishu-style right slide-over thread panel
// with quoted parent message, isolated ACP timeline, and independent composer.
func (a *App) channelThreadDrawer(ch channels.Channel, threadTop channels.Topic) {
	st := a.channels
	p := a.channelDockPalette()
	initialRev := st.revision
	latest := func() (channels.Channel, channels.Topic) {
		if st.revision != initialRev {
			for _, c := range st.list {
				if c.ID == ch.ID {
					if tItem, ok := c.TopicByID(threadTop.ID); ok {
						return c, tItem
					}
					return c, threadTop
				}
			}
		}
		return ch, threadTop
	}

	ui.Column().Key("ch-thread-drawer:"+threadTop.ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
		// Header.
		ui.Row().Style(s.Width(s.Fill), s.Height(topBarHeight), s.Padding(0, 10), s.Align(s.Center), s.Gap(6)).DragWindow().Children(func() {
			if svg := Chrome("channels"); svg != nil {
				ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Brand), s.NoShrink(true))
			}
			ui.Text(t("话题串", "Thread")).Style(s.FontSize(13.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.NoShrink(true))
			a.imBadge(t("独立上下文", "Isolated"), p.Green)
			ui.Spacer()
			a.headerButton("external-link", t("在主区展开话题", "Open thread in main pane"), false, func() {
				a.expandThreadDrawerToMain()
			})
			a.headerButton("x", t("关闭话题抽屉", "Close thread drawer"), false, func() {
				a.closeThreadDrawer()
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))

		selected := 0
		if a.deliverablesSelected() {
			selected = 1
		}
		a.channelDockTabs("thread", selected, []channelDockTab{{icon: "channels", label: t("话题消息", "Thread messages")}, {icon: "deliverable", label: t("阶段成果", "Deliverables")}}, func(idx int) { a.toggleDeliverables(ch, threadTop, idx == 1) })
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Separator))
		if selected == 1 {
			a.channelDeliverablesPanel(ch, threadTop)
			return
		}
		// Reactive message timeline inside the drawer.
		ui.ScrollView().TrackScroll(a.scrollState("ch-thread-scroll:"+threadTop.ID)).Key("ch-thread-scroll:"+threadTop.ID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(12, 12, 10, 12), s.Gap(10)).Children(func() {
			channelRegion(a, func() uint64 { return st.revision }, func() {
				curCh, curTop := latest()
				a.channelThreadOriginCard(curCh, curTop)
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(2, 0)).Children(func() {
					ui.Box().Style(s.Grow(1), s.Height(1), s.Background(p.Hairline))
					ui.Text(t("独立 ACP 会话 · 与主群上下文隔离", "Isolated ACP session · separate context")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
					ui.Box().Style(s.Grow(1), s.Height(1), s.Background(p.Hairline))
				})
				msgs := st.messages[curTop.ID]
				if len(msgs) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(20, 8), s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Text(t("还没有话题回复", "No thread replies yet")).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Muted))
						ui.Text(t("在下方输入消息或 @成员，开始独立上下文讨论。", "Reply or @mention a member below to start an isolated discussion.")).
							Style(s.FontSize(11), s.TextColor(p.Muted), s.TextAlign(s.Center))
					})
					return
				}
				for _, msg := range msgs {
					a.channelThreadMessageItem(curCh, curTop, msg)
				}
			})
		})

		// Approval cards scoped to the thread topic.
		channelRegion(a, func() string {
			items := a.channelApprovalsForTopic(ch.ID, threadTop.ID)
			var b strings.Builder
			for _, it := range items {
				var reqID int64
				if it.Request != nil {
					reqID = it.Request.ID
				} else if it.Elicit != nil {
					reqID = it.Elicit.ID
				}
				fmt.Fprintf(&b, "%s:%d:%d|", it.MemberID, reqID, it.PendingCount)
			}
			return b.String()
		}, func() { a.channelApprovalCards(ch.ID, threadTop.ID) })

		// Independent composer kept outside channelRegion so background updates never drop focus.
		a.channelThreadComposer(ch, threadTop, latest)
	})
}

func (a *App) channelThreadOriginCard(ch channels.Channel, threadTop channels.Topic) {
	p := a.channelDockPalette()
	st := a.channels
	var sender, text string
	if threadTop.ParentMsgID > 0 {
		if main, ok := ch.MainTopic(); ok {
			for _, m := range st.messages[main.ID] {
				if m.ID == threadTop.ParentMsgID {
					sender = m.SenderName
					if sender == "" && m.SenderType == channels.SenderUser {
						sender = t("你", "Me")
					}
					text = strings.TrimSpace(m.Text)
					break
				}
			}
		}
		if text == "" {
			if m, ok := a.channelGW().LookupMessage(threadTop.ParentMsgID); ok {
				sender = m.SenderName
				if sender == "" && m.SenderType == channels.SenderUser {
					sender = t("你", "Me")
				}
				text = strings.TrimSpace(m.Text)
			}
		}
	}
	if text == "" {
		text = threadTop.Title
	}
	if r := []rune(text); len(r) > 200 {
		text = string(r[:200]) + "…"
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Gap(8), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
		ui.Box().Style(s.Width(3), s.Height(s.Fill), s.MinHeight(24), s.Radius(2), s.Background(p.Brand), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			if threadTop.ParentMsgID > 0 {
				label := fmt.Sprintf(t("源消息 · %s #%d", "Source · %s #%d"), sender, threadTop.ParentMsgID)
				if sender == "" {
					label = fmt.Sprintf(t("源消息 #%d", "Source #%d"), threadTop.ParentMsgID)
				}
				ui.Text(label).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Brand))
			} else {
				kindLabel, _ := topicKindMeta(threadTop.Kind, p)
				ui.Text(kindLabel).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Brand))
			}
			ui.Text(text).Style(s.FontSize(12), s.TextColor(p.Ink), s.MaxLines(4))
		})
	})
}

func (a *App) channelThreadMessageItem(ch channels.Channel, top channels.Topic, msg channels.Message) {
	p := a.channelDockPalette()
	if msg.SenderType == channels.SenderSystem {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
			ui.Text(msg.Text).Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(2, 8), s.Radius(8), s.Background(hexaAlpha(p.Faint, 0.14)))
		})
		return
	}
	isUser := msg.SenderType == channels.SenderUser || msg.SenderType == channels.SenderExternal
	bg := p.Surface
	border := p.Hairline
	if isUser {
		bg, border = p.outgoingBubble()
	}
	who := msg.SenderName
	if isUser && who == "" {
		who = t("你", "Me")
	} else if !isUser {
		if m, ok := ch.MemberByID(msg.SenderID); ok {
			who = m.Label()
		}
	}
	ui.Column().Key(fmt.Sprintf("ch-th-msg:%d", msg.ID)).Style(s.Width(s.Fill), s.Padding(9, 11), s.Radius(messageRadius), s.Gap(4), s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(who).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
			ui.Textf("#%d · %s", msg.ID, msg.CreatedAt.Format("15:04")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			if msg.Status == channels.MessageDone && strings.TrimSpace(msg.Text) != "" {
				a.channelKnowledgeButton(msg)
			}
			if msg.Status == channels.MessageStreaming {
				ui.Text(t("输入中…", "Typing…")).Style(s.FontSize(metaFont), s.TextColor(p.Brand))
			} else if msg.Status == channels.MessageError {
				ui.Text(t("失败", "Error")).Style(s.FontSize(metaFont), s.TextColor(p.Red))
			}
			if msg.Context != nil && msg.Context.Size > 0 {
				ui.Spacer()
				a.channelContextLabel(*msg.Context)
			}
		})
		if len(msg.Tools) > 0 {
			ui.Textf(t("工具调用 %d 次", "%d tool calls"), len(msg.Tools)).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
		}
		text := strings.TrimSpace(msg.Text)
		if text != "" {
			ui.Text(text).Style(s.FontSize(12), s.TextColor(p.Ink)).Selectable()
		} else if msg.Status == channels.MessageStreaming {
			ui.Text(t("正在处理…", "Working…")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
		}
		if msg.Error != "" {
			ui.Text(msg.Error).Style(s.FontSize(11), s.TextColor(p.Red))
		}
	})
}

func (a *App) channelThreadComposer(ch channels.Channel, threadTop channels.Topic, latest func() (channels.Channel, channels.Topic)) {
	st := a.channels
	p := a.channelDockPalette()
	draftPtr := st.draftPtr(threadTop.ID)

	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
	ui.Column().Key("ch-th-composer:"+threadTop.ID).Style(s.Width(s.Fill), s.Padding(8, 10, 10, 10), s.Gap(6)).Children(func() {
		// Compact quick @mention chips.
		channelRegion(a, func() string {
			return fmt.Sprintf("%d:%s", st.revision, strings.Join(st.draftMentions[threadTop.ID], ","))
		}, func() {
			curCh, curTop := latest()
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4), s.Align(s.Center)).Children(func() {
				for _, m := range curCh.Members {
					if !m.Enabled {
						continue
					}
					mem := m
					picked := a.hasChannelDraftMention(curTop.ID, mem.ID)
					bg := p.Raised
					ink := p.Muted
					if picked {
						bg = hexaAlpha(p.Brand, 0.14)
						ink = p.Brand
					}
					chip := ui.ButtonBase().Key("ch-th-qm:"+mem.ID).Style(s.Height(24), s.Padding(0, 7), s.Radius(12), s.Background(bg), s.Align(s.Center)).Label("@" + mem.Label())
					chip.Children(func() {
						ui.Text("@"+mem.Label()).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true))
					})
					chip.OnClick(func() {
						a.toggleChannelDraftMention(curTop.ID, mem.ID)
					})
				}
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(9), s.Gap(6), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
			draftSig := bindUI(draftPtr)
			input := ui.TextAreaBase(draftSig)
			input.Lines(2, 5).
				Placeholder(t("在话题中回复…", "Reply in thread…")).
				Key("ch-th-draft:"+threadTop.ID).
				Style(s.FontSize(12), s.Width(s.Fill), s.TextColor(p.Ink), s.PlaceholderColor(p.Faint))
			input.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && (k.Mods == ui.Cmd || k.Mods == ui.Ctrl) {
					a.sendChannelDraftWithMode(ch.ID, threadTop.ID, false)
					return true
				}
				return false
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(t("Cmd/Ctrl+Enter 或点发送", "Cmd/Ctrl+Enter or click send")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Grow(1))
				sendBtn := ui.ButtonBase().Key("ch-th-send:"+threadTop.ID).Style(s.Height(26), s.Padding(0, 11), panelPrimaryStyle(p), s.Align(s.Center)).Label(t("发送话题回复", "Send thread reply"))
				sendBtn.Children(func() {
					ui.Text(t("发送", "Send")).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.primaryInk()))
				})
				sendBtn.OnClick(func() {
					a.sendChannelDraftWithMode(ch.ID, threadTop.ID, false)
				})
			})
		})
	})
}

// channelDMDock renders the clean single-bot right inspector panel for 1v1 DMs.
func (a *App) channelDMDock(ch channels.Channel, top channels.Topic) {
	p := a.channelDockPalette()
	st := a.channels
	ui.Column().Key("ch-dm-dock:"+ch.ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(topBarHeight), s.Padding(0, 10), s.Align(s.Center), s.Gap(6)).DragWindow().Children(func() {
			ui.Text(t("机器人信息", "Bot info")).Style(s.FontSize(13.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1))
			a.dockCloseButton()
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
		selected := 0
		if a.deliverablesSelected() {
			selected = 1
		}
		a.channelDockTabs("dm", selected, []channelDockTab{{icon: "sidebar", label: t("机器人信息", "Bot info")}, {icon: "deliverable", label: t("阶段成果", "Deliverables")}}, func(idx int) { a.toggleDeliverables(ch, top, idx == 1) })
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Separator))
		if selected == 1 {
			a.channelDeliverablesPanel(ch, top)
			return
		}
		ui.ScrollView().TrackScroll(a.scrollState("ch-dm-dock-scroll:"+ch.ID)).Key("ch-dm-dock-scroll:"+ch.ID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(12, 14), s.Gap(12)).Children(func() {
			channelRegion(a, func() uint64 { return st.revision }, func() {
				curCh, curTop, ok := a.activeTopic()
				if !ok || !curCh.IsDM() {
					return
				}
				m, hasM := curCh.DMMember()
				if !hasM {
					ui.Text(t("当前私聊没有关联机器人。", "No bot linked to this DM.")).Style(s.FontSize(12), s.TextColor(p.Muted))
					return
				}
				rt := a.channelMemberRuntime(curCh.ID, curTop.ID, m.ID)
				loc := t("本地", "Local")
				if strings.TrimSpace(m.Remote) != "" {
					loc = m.Remote
				}
				engine := channelMemberEngine(m)
				if engine == "" {
					engine = m.AgentKind
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Radius(10), s.Gap(8), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
						a.memberMark(m, 36, p.Ink)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text(m.Label()).Style(s.FontSize(13.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
								a.imBadge(t("私聊", "DM"), p.Green)
							})
							ui.Text(loc+" · "+engine).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
						})
					})
					if strings.TrimSpace(m.WorkDir) != "" {
						ui.Text(m.WorkDir).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2))
					}
					statusText := t("空闲", "Idle")
					statusColor := p.Green
					switch rt.State {
					case channels.MemberRunning:
						statusText = t("执行中", "Running")
						statusColor = p.Brand
					case channels.MemberNeedsInput:
						statusText = t("待审批", "Approval")
						statusColor = p.Amber
					}
					if !m.Enabled {
						statusText = t("已停用", "Disabled")
						statusColor = p.Muted
					}
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(statusColor))
						ui.Text(statusText).Style(s.FontSize(11.5), s.TextColor(statusColor))
					})
				})

				// Clean config summary.
				ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Radius(10), s.Gap(8), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
					ui.Text(t("运行配置", "Runtime")).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink))
					dmInfoRow := func(label, value string) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Text(label).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.NoShrink(true))
							ui.Text(value).Style(s.FontSize(11.5), s.TextColor(p.Ink), s.Grow(1), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…"))
						})
					}
					model := formatModelDisplay(m.Model)
					if model == "" {
						model = t("默认", "Default")
					}
					thought := formatThoughtDisplay(m.ThoughtLevel)
					if thought == "" {
						thought = t("默认", "Default")
					}
					compact := t("关闭", "Off")
					if m.BillionContext {
						compact = t("内置上下文引擎", "Built-in context engine")
					} else if m.CompactPercent > 0 {
						compact = fmt.Sprintf("%d%%", m.CompactPercent)
					}
					approve := t("需要审批", "Ask")
					if m.AutoApprove {
						approve = t("自动批准", "Auto")
					}
					dmInfoRow(t("模型", "Model"), model)
					dmInfoRow(t("思考等级", "Thought"), thought)
					dmInfoRow(t("自动压缩", "Auto-compact"), compact)
					dmInfoRow(t("工具审批", "Approvals"), approve)
				})

				// Actions.
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					panelPrimaryButton(t("编辑机器人设置", "Edit bot settings")).Style(s.Width(s.Fill), s.FontSize(12)).OnClick(func() {
						a.openEditBotFromMember(m)
					})
					ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						a.channelDockActionButton("ch-dm-reset", "refresh", t("重置会话", "Reset session"), p.Muted, false, func() {
							a.channelResetTopicMember(curCh.ID, curTop.ID, m.ID)
						})
						a.channelDockActionButton("ch-dm-clear", "trash", t("清空记录", "Clear history"), p.Red, false, func() {
							a.channelClearTopic(curCh.ID, curTop.ID)
						})
					})
				})
			})
		})
	})
}
