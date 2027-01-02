package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/channels"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// channelThreadDrawer is the independent message-thread surface. Its parent
// conversation remains mounted; only the drawer carries the thread page and draft.
func (a *App) channelThreadDrawer(ch channels.Channel, threadTop channels.Topic) {
	st := a.channels
	p := a.channelDockPalette()
	latest := func() (channels.Channel, channels.Topic) {
		for _, c := range st.list {
			if c.ID == ch.ID {
				if top, ok := c.TopicByID(threadTop.ID); ok {
					return c, top
				}
				return c, threadTop
			}
		}
		return ch, threadTop
	}
	scroll := a.scrollState("ch-thread-scroll:" + threadTop.ID)
	pageMessages := func() []channels.Message {
		if st.threadHistory.topic == threadTop.ID {
			return st.threadHistory.page
		}
		return st.messages[threadTop.ID]
	}
	ui.Column().Key("ch-thread-drawer:"+threadTop.ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(desktopTwoLineTitleHeight), s.Padding(0, 14), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).DragWindow().Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1), s.Padding(9, 0, 0, 0), s.AlignSelf(s.Start)).Children(func() {
				ui.Text(t("话题串", "Thread")).Style(s.FontSize(15), s.FontWeight(550), s.TextColor(p.Ink))
				channelRegion(a, func() int { return a.threadReplyCount(ch, threadTop) }, func() {
					ui.Text(fmt.Sprintf(t("独立上下文 · %d 条回复", "Isolated context · %d replies"), a.threadReplyCount(ch, threadTop))).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				})
			})
			a.desktopTitleBandButton("expand", t("在主区展开话题", "Open thread in main pane"), false, a.expandThreadDrawerToMain)
			a.desktopTitleBandButton("x", t("关闭话题抽屉", "Close thread drawer"), false, a.closeThreadDrawer)
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))

		selected := 0
		if a.deliverablesSelected() {
			selected = 1
		}
		a.channelDockTabs("thread", selected, []channelDockTab{{icon: "channels", label: t("话题消息", "Thread messages")}, {icon: "deliverable", label: t("阶段成果", "Deliverables")}}, func(idx int) {
			curCh, curTop := latest()
			a.toggleDeliverables(curCh, curTop, idx == 1)
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline), s.NoShrink(true))
		if selected == 1 {
			a.channelDeliverablesPanel(ch, threadTop)
			return
		}

		ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14, 4, 14), s.Gap(5), s.NoShrink(true)).Children(func() {
			channelRegion(a, func() uint64 { return st.revision }, func() { curCh, curTop := latest(); a.channelThreadOriginCard(curCh, curTop) })
		})
		// The scroll container remains mounted while replies stream or change.
		ui.ScrollView().TrackScroll(scroll).Key("ch-thread-scroll:"+threadTop.ID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(10, 14), s.Gap(15)).Children(func() {
			// Frame observation also covers off-main stream deltas, which update
			// message text without publishing the main-timeline revision.
			type timelineKey struct {
				expandTools bool
				appearance  chatAppearance
				rev         uint64
				page        string
				stream      string
			}
			watchUI(func() timelineKey {
				var b strings.Builder
				for _, m := range pageMessages() {
					if m.Status == channels.MessageStreaming {
						fmt.Fprintf(&b, "%d:%s:%s;", m.ID, channels.TurnReadingText(m), channelToolsSig(m.Tools))
					}
				}
				h := st.threadHistory
				historyKey := ""
				if h.topic == threadTop.ID && len(h.page) > 0 {
					historyKey = fmt.Sprintf("%d:%d:%t:%t", h.page[0].ID, h.page[len(h.page)-1].ID, h.older, h.newer)
				}
				return timelineKey{settingsBool(a.settingsValues, false, "ui", "expandChatTools"), a.chatAppearance(), st.revision, historyKey, b.String()}
			}, func(_ timelineKey) {
				curCh, curTop := latest()
				msgs := pageMessages()
				h := st.threadHistory
				historical := h.topic == threadTop.ID
				older := st.older[threadTop.ID]
				if historical {
					older = h.older
				}
				if len(msgs) > 0 && (older || historical) {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
						if older {
							ui.Button(t("更早回复", "Earlier replies")).Style(panelPlainStyle(p), s.FontSize(11)).OnClick(func() { a.pageThreadHistory(threadTop.ID, msgs[0].ID-1, false, scroll) })
						}
						if historical && h.newer {
							ui.Button(t("较新回复", "Newer replies")).Style(panelPlainStyle(p), s.FontSize(11)).OnClick(func() { a.pageThreadHistory(threadTop.ID, msgs[len(msgs)-1].ID+1, true, scroll) })
						}
						if historical {
							ui.Button(t("回到最新回复", "Latest replies")).Style(panelPlainStyle(p), s.FontSize(11)).OnClick(func() {
								st.threadHistory = channelHistory{}
								st.revision++
								a.notifyChannelsUI()
								scroll.ScrollTo(0, 0)
							})
						}
					})
				}
				if len(msgs) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(25, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(t("还没有话题回复", "No thread replies yet")).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(p.Muted))
						ui.Text(t("在下方回复或 @成员，开始独立上下文讨论。", "Reply or @mention a member to start an isolated discussion.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.TextAlign(s.Center))
					})
					return
				}
				for _, row := range a.channelRowsForTopic(threadTop.ID, msgs) {
					a.channelThreadMessageItem(curCh, curTop, row)
				}
			})
		})
		channelRegion(a, func() string {
			var b strings.Builder
			for _, it := range a.channelApprovalsForTopic(ch.ID, threadTop.ID) {
				var id int64
				if it.Request != nil {
					id = it.Request.ID
				} else if it.Elicit != nil {
					id = it.Elicit.ID
				}
				fmt.Fprintf(&b, "%s:%d:%d|", it.MemberID, id, it.PendingCount)
			}
			return b.String()
		}, func() { a.channelApprovalCards(ch.ID, threadTop.ID) })
		a.channelThreadComposer(ch, threadTop, latest)
	})
}

func (a *App) pageThreadHistory(topic string, anchor int64, forward bool, scroll *ui.ScrollState) {
	if topic != a.channels.threadTopicID {
		return
	}
	page, older, newer, err := a.channelGW().TopicPage(topic, anchor, forward, channelPageSize)
	if err != nil {
		a.err = err.Error()
		return
	}
	if len(page) == 0 {
		return
	}
	a.channels.threadHistory = channelHistory{topic: topic, page: page, older: older, newer: newer}
	a.channels.revision++
	a.notifyChannelsUI()
	scroll.ScrollTo(0, 0)
}

func (a *App) threadReplyCount(ch channels.Channel, top channels.Topic) int {
	if sum, ok := a.channels.threadSummaries[ch.ID][top.ParentMsgID]; ok && sum.TopicID == top.ID {
		return sum.ReplyCount
	}
	n := 0
	for _, m := range a.channels.messages[top.ID] {
		if m.SenderType != channels.SenderSystem {
			n++
		}
	}
	return n
}

func (a *App) channelThreadOriginCard(ch channels.Channel, threadTop channels.Topic) {
	p := a.channelDockPalette()
	st := a.channels
	root, ok := st.parentMsgs[threadTop.ParentMsgID]
	if msg, found := st.latestMessage(st.activeTopicID, threadTop.ParentMsgID); found && msg.ChannelID == ch.ID {
		root, ok = msg, true
	}
	sender, text := "", threadTop.Title
	if ok && root.ChannelID == ch.ID {
		sender = root.SenderName
		if root.SenderType == channels.SenderUser && sender == "" {
			sender = t("我", "Me")
		}
		if m, found := ch.MemberByID(root.SenderID); found {
			sender = m.Label()
		}
		if v := strings.TrimSpace(root.Text); v != "" {
			text = v
		}
	}
	if r := []rune(text); len(r) > 200 {
		text = string(r[:200]) + "…"
	}
	if sender != "" {
		text = sender + " · " + text
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Background(p.Raised), s.Align(s.Stretch)).Children(func() {
		ui.Box().Style(s.Width(3), s.MinHeight(32), s.Background(p.Brand), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(12.5), s.FontWeight(400), s.TextColor(p.Ink), s.LineHeight(1.55), s.Grow(1), s.MinWidth(0), s.Padding(7, 9, 7, 1), s.MaxLines(4)).Tooltip(text)
	})
}

func (a *App) channelThreadMessageItem(ch channels.Channel, top channels.Topic, row channelDisplayRow) {
	msg := row.msg
	p := a.channelDockPalette()
	if isChannelCollabStatus(msg) {
		ui.Row().Key(fmt.Sprintf("ch-th-msg:%d", msg.ID)).Style(s.Width(s.Fill), s.PaddingStart(38)).Children(func() {
			a.channelMessageFoldedPosts(msg.ID, append([]channels.Message{msg}, row.extraPosts...), false, channelPostContext{ch: ch, topic: top.ID, standalone: true})
		})
		return
	}
	if msg.SenderType == channels.SenderSystem {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
			ui.Text(msg.Text).Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(4, 8), s.Radius(8), s.Background(hexaAlpha(p.Faint, .12)), s.MaxWidth(s.Percent(100)))
		})
		return
	}
	isUser := msg.SenderType == channels.SenderUser || msg.SenderType == channels.SenderExternal
	appearance := a.chatAppearance()
	bg := appearance.fill(p, isUser)
	who := msg.SenderName
	if isUser && who == "" {
		who = t("我", "Me")
	} else if m, ok := ch.MemberByID(msg.SenderID); ok {
		who = m.Label()
	}
	ui.Row().Key(fmt.Sprintf("ch-th-msg:%d", msg.ID)).Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).Children(func() {
		if !isUser && appearance.avatars {
			member, ok := ch.MemberByID(msg.SenderID)
			if !ok {
				member = channels.Member{ID: msg.SenderID, DisplayName: who, AgentKind: msg.SenderKind}
			}
			a.memberAgentAvatar(desktopMemberPortraitKey(member), member.AgentKind, 30, true)
		}
		col := ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5))
		if isUser {
			col.Style(s.Align(s.End))
		}
		col.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				if isUser {
					ui.Spacer()
				}
				ui.Text(who).Style(s.FontSize(12), s.FontWeight(550), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
				if appearance.time {
					ui.Text(msg.CreatedAt.Format("15:04")).Style(s.FontSize(11), s.TextColor(p.Muted), s.NoShrink(true))
				}
				if msg.Status == channels.MessageStreaming {
					ui.Text(t("输入中…", "Typing…")).Style(s.FontSize(10.5), s.TextColor(p.Brand))
				}
				if msg.Status == channels.MessageError {
					ui.Text(t("失败", "Error")).Style(s.FontSize(10.5), s.TextColor(p.Red))
				}
			})
			readingMsg := msg
			readingMsg.Text = channels.TurnReadingText(msg)
			bodyText, src := a.channels.cachedMessageMarkdown(ch, channelMembersSig(ch), readingMsg)
			ui.Column().Style(s.Width(min(appearance.bubbleWidth(msg, row, bodyText), 400)), s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Padding(10, 12), s.Radius(17), s.Gap(6), s.Background(bg)).Children(func() {
				if len(msg.Tools) > 0 {
					a.channelToolGroup(msg, newChannelFindHighlightSlots(msg.ID))
				}
				if isChannelFileRecord(msg) {
					a.channelFileRecord(top.ID, msg, false)
				} else if strings.TrimSpace(bodyText) != "" {
					opts := a.channelMarkdownOptions(ch, top, msg.ID)
					opts.Theme.LineHeight = 1.6
					markdown.View(src, opts).Style(s.FontWeight(channelReadingWeight))
				} else if msg.Status == channels.MessageStreaming {
					ui.Text(t("正在处理…", "Working…")).Style(s.FontSize(12), s.TextColor(p.Muted))
				}
				if len(msg.Images) > 0 {
					a.channelMessageImages(msg, isUser)
				}
				a.channelInputReceiptCards(msg)
				for _, f := range row.extraFiles {
					a.channelFileRecord(top.ID, f, false)
				}
				if len(row.extraPosts) > 0 {
					a.channelMessageFoldedPosts(msg.ID, row.extraPosts, false, channelPostContext{ch: ch, topic: top.ID})
				}
				if msg.Error != "" {
					ui.Text(msg.Error).Style(s.FontSize(11), s.TextColor(p.Red))
				}
			})
		})
		if isUser && appearance.avatars {
			a.drawDirectionalPortrait(a.myChannelAvatar(), 30, true)
		}
	})
}

func (a *App) channelThreadComposer(ch channels.Channel, threadTop channels.Topic, latest func() (channels.Channel, channels.Topic)) {
	st, p := a.channels, a.channelDockPalette()
	draft := st.draftPtr(threadTop.ID)
	ui.Column().Key("ch-th-composer:"+threadTop.ID).Style(s.Width(s.Fill), s.Padding(8, 12, 12, 12), s.Gap(5), s.NoShrink(true)).Children(func() {
		bg := hex(0xF0F0ED)
		if p.Dark {
			bg = hex(0x30312F)
		}
		ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Radius(20), s.Gap(8), s.Background(bg)).Children(func() {
			watchUI(func() string {
				return fmt.Sprintf("%d:%d", st.quotes[threadTop.ID].id, len(st.draftImages[threadTop.ID]))
			}, func(string) {
				if q := st.quotes[threadTop.ID]; q.id > 0 {
					a.channelQuoteBar(threadTop.ID, q)
				}
				if imgs := st.draftImages[threadTop.ID]; len(imgs) > 0 {
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
						for i, att := range imgs {
							idx := i
							a.channelImageChip(fmt.Sprintf("thread-image:%s:%d", threadTop.ID, i), att.Name, att.Data, att.MimeType, func() {
								if cur := st.draftImages[threadTop.ID]; idx < len(cur) {
									st.draftImages[threadTop.ID] = append(cur[:idx], cur[idx+1:]...)
									a.notifyChannelsUI()
								}
							})
						}
					})
				}
			})
			sig := bindUI(draft)
			input := ui.TextAreaBase(sig)
			var mentionIdx int
			mentionKey := a.channelMentionCompletion("thread:"+threadTop.ID, input, draft, latest, &mentionIdx, st.mentionEsc)
			input.TextRanges(func() []ui.TextRange { curCh, _ := latest(); return draftMentionRanges(curCh, sig.Get(), p) })
			ui.Watch(sig.Get, func(text, _ string) { curCh, _ := latest(); st.syncDraftMentions(curCh, threadTop.ID, text) })
			input.Lines(2, 5).Placeholder(t("回复此话题串…", "Reply in thread…")).Key("ch-th-draft:"+threadTop.ID).Style(s.FontSize(13), s.LineHeight(1.55), s.Width(s.Fill), s.TextColor(p.Ink), s.PlaceholderColor(p.Muted), s.Background(s.Transparent), s.BorderWidth(0))
			input.OnPaste(func(_ string) bool { return a.draftImageTarget(threadTop.ID).paste() })
			input.OnTextKey(func(k ui.TextKey) bool {
				if mentionKey(k) {
					return true
				}
				if send, _ := a.chatSendKey(k); send {
					a.sendChannelDraftWithMode(ch.ID, threadTop.ID, false)
					return true
				}
				return false
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
				a.channelInputButtons("thread:"+threadTop.ID, input, latest, a.draftImageTarget(threadTop.ID).pick, func(m channels.Member) bool { return a.hasChannelDraftMention(threadTop.ID, m.ID) }, func(m channels.Member) {
					a.toggleChannelDraftMention(threadTop.ID, m.ID)
					st.refocus = false
					input.Focus()
				})
				ui.Spacer()
				ui.Text(t("仅发送到此串", "Send only to this thread")).Tooltip(a.chatSendHint(false)).Style(s.FontSize(11), s.TextColor(p.Muted), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				watchUI(func() bool {
					curCh, _ := latest()
					return st.sendPending[threadTop.ID] == nil && (channelDraftBody(curCh, *draft) != "" || len(st.draftImages[threadTop.ID]) > 0)
				}, func(canSend bool) {
					if st.sendPending[threadTop.ID] != nil {
						ui.Spinner().Style(s.FontSize(14), s.TextColor(p.Brand))
						return
					}
					fill := p.Edge
					ink := p.Muted
					if canSend {
						fill = p.Brand
						ink = p.primaryInk()
					}
					btn := ui.ButtonBase().Key("ch-th-send:"+threadTop.ID).Label(t("发送话题回复", "Send thread reply")).Tooltip(t("发送话题回复", "Send thread reply")).Disabled(!canSend).Style(s.Width(30), s.Height(30), s.Radius(15), s.NoShrink(true), s.Background(fill), s.Align(s.Center), s.Justify(s.Center))
					btn.Children(func() { ui.Icon(Chrome("arrow-up")).Style(s.Width(16), s.Height(16), s.TextColor(ink)) })
					btn.OnClick(func() { a.sendChannelDraftWithMode(ch.ID, threadTop.ID, false) })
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
		ui.Row().Style(s.Width(s.Fill), s.Height(lightsRowHeight), s.Padding(0, 14), s.Align(s.Center), s.Gap(6)).DragWindow().Children(func() {
			ui.Text(t("机器人信息", "Bot info")).Style(s.FontSize(15), s.FontWeight(550), s.TextColor(p.Ink), s.Grow(1))
			a.desktopTopButton("x", t("收起右栏", "Collapse the dock"), false, func() { a.dockCollapsed = true })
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
							a.openConfirmArchiveClear(curCh, curTop)
						})
					})
				})
			})
		})
	})
}

func channelRelatedReplyVisible(status channels.MessageStatus) bool {
	return status == channels.MessageDone || status == channels.MessageError || status == channels.MessageCancelled
}

// Existing WorkspaceBundle covers historical member turns for the exact topic;
// loaded messages are authoritative when present (including explicit user
// quotes). No unscoped query, invented history or duplicate data transfer.
func buildChannelRelatedReplies(ch channels.Channel, top channels.Topic, turns []channels.WorkTurn, pages [][]channels.Message, folded map[int64]bool) map[int64][]channelRelatedReply {
	byID := map[int64]channelRelatedReply{}
	put := func(id, parent int64, member, author, body string) {
		if id <= 0 || parent <= 0 || id == parent || folded[id] {
			return
		}
		if m, ok := ch.MemberByID(member); ok {
			author = m.Label()
		}
		if author == "" {
			author = t("成员", "Member")
		}
		byID[id] = channelRelatedReply{id: id, parent: parent, author: author, preview: channelRelatedPreview(body)}
	}
	for _, it := range turns {
		if it.Member != "" && channelRelatedReplyAction(it.Action) && channelRelatedReplyVisible(it.Status) {
			put(it.ID, it.Trigger, it.Member, it.Author, it.Summary)
		}
	}
	for _, page := range pages {
		for _, msg := range page {
			if msg.ChannelID != ch.ID || msg.TopicID != top.ID {
				continue
			}
			// Loaded records override projection metadata, including tombstones
			// and statuses that cannot be independent replies.
			delete(byID, msg.ID)
			if msg.SenderType == channels.SenderSystem || isChannelFileRecord(msg) || isChannelStatusRow(msg) ||
				!channelRelatedReplyAction(msg.WorkAction) || !channelRelatedReplyVisible(msg.Status) {
				continue
			}
			author := msg.SenderName
			if msg.SenderType == channels.SenderUser && author == "" {
				author = t("我", "Me")
			}
			put(msg.ID, msg.TriggerID, msg.SenderID, author, msg.Text)
		}
	}
	out := make(map[int64][]channelRelatedReply)
	for _, v := range byID {
		out[v.parent] = append(out[v.parent], v)
	}
	for _, group := range out {
		sort.Slice(group, func(i, j int) bool { return group[i].id < group[j].id })
	}
	return out
}

func (a *App) channelRelatedReplyProjection(ch channels.Channel, top channels.Topic, rows []channelDisplayRow) map[int64][]channelRelatedReply {
	if ch.IsDM() || top.ParentMsgID > 0 || a.channels == nil {
		return nil
	}
	st := a.channels
	var turns []channels.WorkTurn
	if st.dock.topicID == top.ID {
		turns = st.dock.work.Turns
	}
	folded := map[int64]bool{}
	recordFolded := func(page []channelDisplayRow) {
		for _, r := range page {
			for _, m := range r.extraFiles {
				folded[m.ID] = true
			}
			for _, m := range r.extraPosts {
				folded[m.ID] = true
			}
		}
	}
	recordFolded(rows)
	pages := [][]channels.Message{st.messages[top.ID]}
	if st.history.topic == top.ID {
		// A page opened from history can differ from the live page; avoid
		// double counting folded publications from either.
		recordFolded(a.channelRowsForTopic(top.ID, st.messages[top.ID]))
		pages = append(pages, st.history.page)
	}
	return buildChannelRelatedReplies(ch, top, turns, pages, folded)
}

func (a *App) channelRelatedRepliesFor(ch channels.Channel, top channels.Topic, msg channels.Message) []channelRelatedReply {
	if a.channels.relatedRepliesTopicID != top.ID {
		return a.channelRelatedReplyProjection(ch, top, a.channelRowsForTopic(top.ID, a.channels.timelineMessages(top.ID)))[msg.ID]
	}
	return a.channels.relatedReplies[msg.ID]
}

func (a *App) channelThreadSummary(ch channels.Channel, id int64) channels.ThreadSummary {
	sum := a.channels.threadSummaries[ch.ID][id]
	if sum.TopicID == "" {
		if th, ok := ch.ThreadForMessage(id); ok {
			sum = channels.ThreadSummary{TopicID: th.ID, Title: th.Title, ParentMsgID: id}
		}
	}
	return sum
}

func (a *App) channelThreadChipSignature(ch channels.Channel, top channels.Topic, msg channels.Message) string {
	if !canOpenMessageThread(ch, msg) {
		return ""
	}
	sum := a.channelThreadSummary(ch, msg.ID)
	if sum.TopicID != "" {
		return fmt.Sprintf("%s:%d:%t", sum.TopicID, sum.ReplyCount, a.channels.threadTopicID == sum.TopicID)
	}
	if msg.SenderType != channels.SenderMember {
		return ""
	}
	var sig strings.Builder
	for _, r := range a.channelRelatedRepliesFor(ch, top, msg) {
		fmt.Fprintf(&sig, "%d:%s:%s|", r.id, r.author, r.preview)
	}
	return sig.String()
}

// Linked replies are read-only links into the existing chronology. Only the
// explicitly labeled start button creates (or opens) a real child topic.
func (a *App) channelRelatedRepliesPopover(anchor ui.Element, ch channels.Channel, top channels.Topic, msg channels.Message, related []channelRelatedReply) {
	p := a.palette
	open := ui.NewSignal(false)
	anchor.OnClick(func() { open.Set(!open.Peek()) })
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Style(s.Width(channelPopoverWidth(380)), s.Padding(14), s.Gap(10), floatingPanel(p), s.Overflow(s.Clip))
		ui.Row().Style(s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.Text(t("关联回复", "Linked replies")).Style(s.FontSize(14), s.FontWeight(550), s.TextColor(p.Ink))
			ui.Spacer()
			a.desktopTopButton("x", t("关闭关联回复", "Close linked replies"), false, func() { open.Set(false) })
		})
		ui.Text(t("这些回复仍在原话题中，可跳转查看。独立话题串不会移动历史消息。", "These replies remain in the original topic. Open each to locate it; an isolated thread never moves historical messages.")).Style(s.Width(s.Fill), s.FontSize(11.5), s.TextColor(p.Muted), s.LineHeight(1.4))
		ui.ScrollView().TrackScroll(a.scrollState(fmt.Sprintf("ch-linked-replies:%d", msg.ID))).Style(s.Width(s.Fill), s.MaxHeight(300), s.Gap(5)).Children(func() {
			for _, item := range related {
				reply := item
				btn := ui.ButtonBase().Label(fmt.Sprintf(t("定位回复 #%d", "Go to reply #%d"), reply.id)).Style(s.Width(s.Fill), s.MinWidth(0), s.Direction(s.Vertical), s.Gap(4), s.Padding(8, 10), s.Radius(8), s.Background(p.Raised), s.Hover(s.Background(hexaAlpha(p.Brand, .12))))
				btn.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
						ui.Text(reply.author).Style(s.FontSize(12), s.FontWeight(550), s.TextColor(p.Ink), s.MaxLines(1), s.Ellipsis("…"))
						ui.Spacer()
						ui.Text(fmt.Sprintf("#%d", reply.id)).Style(s.FontSize(11), s.TextColor(p.Muted))
					})
					ui.Text(reply.preview).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.Muted), s.MaxLines(3), s.Ellipsis("…"))
				})
				btn.OnClick(func() {
					open.Set(false)
					a.jumpToChannelMessage(top.ID, reply.id)
				})
			}
		})
		ui.Button(t("开启独立话题串", "Start isolated thread")).Style(s.Width(s.Fill), panelPlainStyle(p), s.FontSize(12), s.TextColor(p.Brand)).OnClick(func() {
			open.Set(false)
			a.openOrCreateMessageThread(ch, msg)
		})
	}, ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 6})
}
