package app

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// Keep the channel inspector's semantic colors local to this surface.
func (a *App) channelDockPalette() Palette {
	p := a.palette
	if p.Dark {
		p.Ink, p.Muted, p.Hairline = hex(0xf2f2f4), hex(0xa6a9b2), hex(0x393a40)
		p.SideFill, p.Surface, p.Raised = hex(0x202125), hex(0x2a2b30), hex(0x34363e)
		p.Brand, p.SelectedRow, p.Green = hex(0x75b6ff), hex(0x263b52), hex(0x6cda97)
	} else {
		p.Ink, p.Muted, p.Hairline = hex(0x212329), hex(0x71757f), hex(0xe6e7eb)
		p.SideFill, p.Surface, p.Raised = hex(0xfcfcfd), hex(0xffffff), hex(0xf0f2f6)
		p.Brand, p.SelectedRow, p.Green = hex(0x176ecd), hex(0xeaf3ff), hex(0x23864d)
	}
	return p
}

// The dock follows the active topic. Keep IDs only so a refresh or removal
// never leaves the detail page pointing at an old copy of a member.
type channelDockState struct {
	sorting                                     bool
	settingsOpen, collabOpen, feishuOpen        bool
	routeAddOpen                                bool
	routeAddName                                string
	routeDescription, routeKeywords, routeError string
	routeEditing                                int
	topicID, memberID                           string
	rulesOpen                                   bool
	workOpen                                    bool
	workTab                                     int
	workNoteFilter                              string
	workNotesAll                                bool
	workRelationsAll                            bool
	workGoalOpen                                bool
	work                                        channels.Workspace
	artifacts                                   []channels.Artifact
	worktrees                                   []channels.TopicWorktree
	knowledge                                   []channels.KnowledgeItem
	knowledgeOpen                               bool
	query, result                               string
}

func (a *App) channelsDock() {
	a.ensureChannelsLoaded()
	st := a.channels
	type dockShellKey struct {
		side      bool
		channelID string
		topicID   string
		memberID  string
		ok        bool
		workOpen  bool
	}
	type dockKey struct {
		rev uint64

		member, filter, result, routeError                                                                string
		sorting, compact, settings, collab, feishu, route, rules, work, all, relsAll, goal, knowledgeOpen bool
		tab, edit, knowledgeLen                                                                           int
	}
	readDockKey := func() dockKey {
		d := &st.dock
		return dockKey{st.revision, d.memberID, d.workNoteFilter, d.result, d.routeError, d.sorting, a.resolvedDockWidth() < 300, d.settingsOpen, d.collabOpen, d.feishuOpen, d.routeAddOpen, d.rulesOpen, d.workOpen, d.workNotesAll, d.workRelationsAll, d.workGoalOpen, d.knowledgeOpen, d.workTab, d.routeEditing, len(d.knowledge)}
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
		channelRegion(a, func() dockShellKey {
			ch, top, ok := a.activeTopic()
			d := &st.dock
			if d.topicID != top.ID {
				*d = channelDockState{topicID: top.ID}
			}
			memberID := d.memberID
			if _, detail := ch.MemberByID(memberID); !detail {
				memberID = ""
				d.memberID = ""
			}
			return dockShellKey{
				side: st.sideDialog != nil && st.sideDialog.topic == top.ID && !st.sideDialog.collapsed, channelID: ch.ID,
				topicID:  top.ID,
				memberID: memberID,
				ok:       ok,
				workOpen: d.workOpen,
			}
		}, func() {
			ch, top, ok := a.activeTopic()
			d := &st.dock
			if !ok || d.workOpen || d.memberID != "" {
				channelRegion(a, readDockKey, a.channelsDockContent)
				return
			}
			p := a.channelDockPalette()
			channelRegion(a, func() string {
				return fmt.Sprintf("%d:%t", st.revision, a.resolvedDockWidth() < 300)
			}, func() {
				cur, _, curOK := a.activeTopic()
				if curOK {
					a.channelDockMainHeader(cur)
				}
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
			if !isDraftTopicID(top.ID) && top.ID != "" {
				side := st.sideDialog != nil && st.sideDialog.topic == top.ID && !st.sideDialog.collapsed
				selected := 0
				if side {
					selected = 1
				}
				a.channelDockTabs("topic", selected, []channelDockTab{
					{icon: "sidebar", label: t("话题详情", "Topic details")},
					{icon: "channels", label: t("旁路提问", "Side question")},
				}, func(idx int) {
					if idx == 1 {
						a.openChannelSideQuery(ch.ID, top.ID, "", "")
					} else if dialog := st.sideDialog; dialog != nil {
						dialog.collapsed = true
						a.notifyChannelsUI()
					}
				})
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))
				if side {
					a.channelSideQueryPanel(ch.ID, top.ID)
					return
				}
			}
			ui.ScrollView().Key("ch-dock:"+ch.ID+":"+top.ID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(10, 14, 12, 14), s.Gap(10)).Children(func() {
				channelRegion(a, readDockKey, a.channelsDockMainSections)
			})
		})
	})
}

func (a *App) channelDockMainHeader(ch channels.Channel) {
	p := a.channelDockPalette()
	ui.Row().Style(s.Width(s.Fill), s.Height(topBarHeight), s.Padding(0, 10), s.Align(s.Center), s.Gap(6)).Children(func() {
		titleSize := float32(14)
		if a.resolvedDockWidth() < 300 {
			titleSize = workspaceTitleFont
		}
		ui.Text("# "+ch.Name).Style(s.FontSize(titleSize), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(ch.Name)
		a.channelDockPlus(t("新建话题", "New topic"), t("新话题", "New"), func() { a.startNewTopicDraft(ch.ID) })
		a.headerButton("ellipsis", t("频道操作", "Channel actions"), false, nil).PopoverMenuButton(func(m *ui.Menu) {
			m.Item(t("所属项目：", "Project: ") + ch.ProjectKey).Disabled(true)
			m.Separator()
			m.Item(t("编辑频道", "Edit channel")).OnClick(func() {
				a.openEditChannelModal(ch)
			})
			m.Item(t("删除频道…", "Delete channel…")).OnClick(func() {
				a.channels.confirmDeleteID = ch.ID
				a.channels.confirmDeleteName = ch.Name
			})
		})
		a.dockCloseButton()
	})
}

func (a *App) channelsDockMainSections() {
	a.ensureChannelsLoaded()
	p := a.channelDockPalette()
	ch, top, ok := a.activeTopic()
	if !ok {
		return
	}
	st := &a.channels.dock
	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		a.channelDockTopic(ch, top)
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
				ui.Text(t("频道成员", "Members")).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				enabledCount := 0
				for _, m := range ch.Members {
					if m.Enabled {
						enabledCount++
					}
				}
				countLabel := fmt.Sprintf(t("%d / %d 启用", "%d / %d enabled"), enabledCount, len(ch.Members))
				ui.Text(countLabel).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				a.channelRosterMenu(ch)
				a.channelDockAdd(t("添加成员", "Add member"), func() { a.openAddMemberModal(ch.ID) })
			})
			a.channelLeadSwitcher(ch)
			if len(ch.Members) == 0 {
				ui.Text(t("添加成员后，频道内的所有话题都能使用。", "Members are shared across all topics in this channel.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			}
			a.channelRoster(ch, top)
		})
		a.channelDockDivider()
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			hops := ch.EffectiveMaxAutoHops()
			summary := fmt.Sprintf(t("%s · %d 轮", "%s · %d hops"), channelModeLabel(ch.Collaboration.Mode), hops)
			if a.resolvedDockWidth() < 300 || ch.Collaboration.Mode == "direct" || ch.Collaboration.Mode == "once" {
				summary = channelModeLabel(ch.Collaboration.Mode)
			}
			a.channelDisclosure("settings-2", t("频道设置", "Channel settings"), summary, &st.settingsOpen)
			if st.settingsOpen {
				a.channelDisclosure("bell", t("飞书同步", "Feishu sync"), a.feishuChannelSummary(ch.ID), &st.feishuOpen)
				if st.feishuOpen {
					a.channelFeishuSettings(ch)
				}
				a.channelDisclosure("workflow", t("频道协作设置", "Channel collaboration"), channelModeLabel(ch.Collaboration.Mode), &st.collabOpen)
				if st.collabOpen {
					a.channelCollaborationSettings(ch)
				}
				a.channelDisclosure("shield-check", t("执行规则", "Execution rules"), fmt.Sprintf(t("%d 条", "%d rules"), len(ch.Policies)), &st.rulesOpen)
				if st.rulesOpen {
					a.channelPoliciesSection(ch)
				}
			}
			a.channelDisclosure("sparkles", t("频道知识库", "Channel knowledge"), fmt.Sprintf(t("%d 条", "%d items"), len(st.knowledge)), &st.knowledgeOpen)
			if st.knowledgeOpen {
				a.channelKnowledgeSection(ch)
			}
		})
	})
}
func (a *App) channelsDockContent() {
	a.ensureChannelsLoaded()
	p := a.channelDockPalette()
	ch, top, ok := a.activeTopic()
	st := &a.channels.dock
	if st.topicID != top.ID {
		*st = channelDockState{topicID: top.ID}
	}
	member, detail := ch.MemberByID(st.memberID)
	if !detail {
		st.memberID = ""
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(topBarHeight), s.Padding(0, 10), s.Align(s.Center), s.Gap(6)).Children(func() {
		switch {
		case !ok:
			ui.Text(t("频道详情", "Channel details")).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1))
		case st.workOpen:
			a.headerButton("chevron-left", t("返回频道", "Back to channel"), false, func() { st.workOpen = false })
			ui.Text(t("话题工作区", "Topic workspace")).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1))
		case detail:

			ui.Text(t("成员详情", "Member details")).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1))

		default:
			titleSize := float32(14)
			if a.resolvedDockWidth() < 300 {
				titleSize = workspaceTitleFont
			}
			ui.Text("# "+ch.Name).Style(s.FontSize(titleSize), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(ch.Name)
			a.channelDockPlus(t("新建话题", "New topic"), t("新话题", "New"), func() { a.startNewTopicDraft(ch.ID) })
			a.headerButton("ellipsis", t("频道操作", "Channel actions"), false, nil).PopoverMenuButton(func(m *ui.Menu) {
				m.Item(t("所属项目：", "Project: ") + ch.ProjectKey).Disabled(true)
				m.Separator()
				m.Item(t("编辑频道", "Edit channel")).OnClick(func() {
					a.openEditChannelModal(ch)
				})
				m.Item(t("删除频道…", "Delete channel…")).OnClick(func() {
					a.channels.confirmDeleteID = ch.ID
					a.channels.confirmDeleteName = ch.Name
				})
			})
		}
		a.dockCloseButton()
	})
	if !ok {
		ui.Text(t("选择或创建一个频道后，在这里管理话题与共享成员。", "Select or create a channel to manage topics and shared members.")).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.Padding(8, 14))
		return
	}
	if st.workOpen {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(0)).Children(func() {
			a.channelWorkspaceTabs()
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))
		})
		ui.ScrollView().Key(fmt.Sprintf("ch-dock-work:%s:%d", top.ID, st.workTab)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(12, 14, 14, 14), s.Gap(12)).Children(func() {
			a.channelWorkspace(top)
		})
		return
	}
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
	ui.ScrollView().Key(fmt.Sprintf("ch-dock:%s:%s:%t", top.ID, st.memberID, st.workOpen)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(10, 14, 12, 14), s.Gap(10)).Children(func() {
		if detail {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				a.headerButton("chevron-left", t("返回频道", "Back to channel"), false, func() { st.memberID = "" })
				if member.Enabled {
					label := t("发消息", "Message")
					ui.Button(label).Style(s.Height(toolButtonSize), s.FontSize(actionFont)).OnClick(func() {
						a.addChannelDraftMention(top.ID, member.ID)
						st.memberID = ""
					}).Tooltip(label)
				}
			})
			a.channelMemberDetails(ch, top, member)
			return
		}
		a.channelDockTopic(ch, top)
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
				ui.Text(t("频道成员", "Members")).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				enabledCount := 0
				for _, m := range ch.Members {
					if m.Enabled {
						enabledCount++
					}
				}
				countLabel := fmt.Sprintf(t("%d / %d 启用", "%d / %d enabled"), enabledCount, len(ch.Members))
				ui.Text(countLabel).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				a.channelRosterMenu(ch)
				a.channelDockAdd(t("添加成员", "Add member"), func() { a.openAddMemberModal(ch.ID) })
			})
			a.channelLeadSwitcher(ch)
			if len(ch.Members) == 0 {
				ui.Text(t("添加成员后，频道内的所有话题都能使用。", "Members are shared across all topics in this channel.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			}
			a.channelRoster(ch, top)
		})
		a.channelDockDivider()
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			hops := ch.EffectiveMaxAutoHops()
			summary := fmt.Sprintf(t("%s · %d 轮", "%s · %d hops"), channelModeLabel(ch.Collaboration.Mode), hops)
			if a.resolvedDockWidth() < 300 || ch.Collaboration.Mode == "direct" || ch.Collaboration.Mode == "once" {
				summary = channelModeLabel(ch.Collaboration.Mode)
			}
			a.channelDisclosure("settings-2", t("频道设置", "Channel settings"), summary, &st.settingsOpen)
			if st.settingsOpen {
				a.channelDisclosure("bell", t("飞书同步", "Feishu sync"), a.feishuChannelSummary(ch.ID), &st.feishuOpen)
				if st.feishuOpen {
					a.channelFeishuSettings(ch)
				}
				a.channelDisclosure("workflow", t("频道协作设置", "Channel collaboration"), channelModeLabel(ch.Collaboration.Mode), &st.collabOpen)
				if st.collabOpen {
					a.channelCollaborationSettings(ch)
				}
				a.channelDisclosure("shield-check", t("执行规则", "Execution rules"), fmt.Sprintf(t("%d 条", "%d rules"), len(ch.Policies)), &st.rulesOpen)
				if st.rulesOpen {
					a.channelPoliciesSection(ch)
				}
			}
			a.channelDisclosure("sparkles", t("频道知识库", "Channel knowledge"), fmt.Sprintf(t("%d 条", "%d items"), len(st.knowledge)), &st.knowledgeOpen)
			if st.knowledgeOpen {
				a.channelKnowledgeSection(ch)
			}
		})
	})
}

func (a *App) channelDockActionButton(key, icon, label string, color s.Color, emphasized bool, run func()) {
	p := a.channelDockPalette()
	btn := ui.ButtonBase().Key(key).Style(s.Height(toolButtonSize), s.Width(0), s.Grow(1), s.MinWidth(0), s.Padding(0, 3), s.Radius(agentChipRadius), s.Justify(s.Center), s.Align(s.Center)).Label(label).Tooltip(label)
	textColor := p.Ink
	if emphasized {
		textColor = color
		btn.Style(s.Background(hexaAlpha(color, 0.08)), s.BorderWidth(1), s.BorderColor(hexaAlpha(color, 0.20)))
		btn.Style(s.Hover(s.Background(hexaAlpha(color, 0.21)), s.BorderWidth(1), s.BorderColor(hexaAlpha(color, 0.52))))
	} else {
		btn.Style(s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline))
		btn.Style(s.Hover(s.Background(p.Hover), s.BorderWidth(1), s.BorderColor(p.Separator)))
	}
	btn.Children(func() {
		ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
			if svg := Chrome(icon); svg != nil {
				ui.Icon(svg).Style(s.Width(15), s.Height(15), s.TextColor(textColor), s.NoShrink(true))
			}
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(textColor), s.SingleLine(true))
		})
	})
	btn.OnClick(func() {
		if run != nil {
			run()
		}
	})
}

func (a *App) channelDockDivider() {
	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.NoShrink(true), s.Background(a.channelDockPalette().Hairline))
}

func (a *App) channelDockAdd(label string, run func()) {
	a.channelDockPlus(label, t("添加", "Add"), run)
}

func (a *App) channelDockPlus(label, caption string, run func()) {
	p := a.channelDockPalette()
	btn := ui.ButtonBase().Style(s.Height(toolButtonSize), s.Padding(0, 5), s.Radius(6)).Label(label).Tooltip(label)
	btn.Style(s.Hover(s.Background(p.Hover)))
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Icon(Chrome("plus")).Style(s.Width(15), s.Height(15), s.TextColor(p.Brand))
			ui.Text(caption).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.Brand))
		})
	})
	btn.OnClick(func() {
		run()
	})
}

func (a *App) channelDockTopic(ch channels.Channel, top channels.Topic) {
	p := a.channelDockPalette()
	ui.Column().Key("ch-dock-topic:"+top.ID).Style(s.Width(s.Fill), s.Gap(8), s.Padding(12, 10, 6, 10), s.Radius(11), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
		if isDraftTopicID(top.ID) {
			ui.Text(t("新话题", "New topic")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
			ui.Text(t("首条回复后自动生成标题和分类。", "The first reply sets the title and category.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			return
		}
		relayLabel, relayIcon, relayColor, relay := a.channelTopicRelayAction(ch, top)
		_, finishIcon, finishColor, finish := a.channelTopicFinishAction(top)
		resolved := top.Status == channels.TopicResolved
		finishLabel := t("完成话题", "Resolve")
		if resolved {
			finishLabel = t("重新打开", "Reopen")
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			label, _ := topicKindMeta(top.Kind, p)
			kind := ui.Row().Style(s.Height(23), s.Align(s.Center), s.Gap(4), s.Padding(0, 7), s.Radius(6), s.Background(p.SelectedRow)).Label(t("话题分类", "Topic category"))
			kind.Children(func() {
				ui.Text(label).Style(s.FontSize(metaFont), s.FontWeight(500), s.TextColor(p.Brand))
				ui.Icon(Chrome("chevron-down")).Style(s.Width(11), s.Height(11), s.TextColor(p.Brand))
			})
			kind.PopoverMenuButton(func(menu *ui.Menu) {
				for _, k := range []channels.TopicKind{channels.TopicFeature, channels.TopicBug, channels.TopicInvestigate, channels.TopicGeneral} {
					name, _ := topicKindMeta(k, p)
					menu.Item(name).Checked(k == top.Kind).OnClick(func() {
						if k != top.Kind {
							top.Kind = k
							a.saveTopicQuickUpdate(top)
						}
					})
				}
			})
			status, dot := t("进行中", "Open"), p.Green
			switch {
			case resolved:
				status = t("已完成", "Resolved")
			case a.channelTopicPaused(top.ID):
				status, dot = t("接力已暂停", "Paused"), p.Amber
			}
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dot), s.NoShrink(true))
			ui.Text(status).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			a.headerButton("edit-topic", t("编辑当前话题", "Edit topic"), false, func() { a.openEditTopicModal(top) })
		})
		ui.Text(top.Title).Style(s.Width(s.Fill), s.FontSize(15), s.FontWeight(600), s.TextColor(p.Ink), s.MaxLines(2)).Tooltip(top.Title)
		if top.Description != "" {
			ui.Text(top.Description).Style(s.Width(s.Fill), s.FontSize(actionFont), s.TextColor(p.Muted), s.MaxLines(3)).Tooltip(top.Description)
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			if !resolved || a.channelTopicRunningCount(ch.ID, top.ID) > 0 {
				a.channelDockActionButton("ch-dock-relay", relayIcon, relayLabel, relayColor, relayColor != p.Muted, relay)
			}
			a.channelDockActionButton("ch-dock-finish", finishIcon, finishLabel, finishColor, true, finish)
		})
		a.channelDockDivider()
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			a.topicVerifyRow(ch, top)
			workspace := t("话题工作区", "Topic workspace")
			summary := t("摘要 · 关系 · 上下文", "Summary · Tasks · Context")
			if a.resolvedDockWidth() < 300 {
				summary = ""
			}
			a.channelTopicLink("panels-top-left", workspace, summary, workspace, t("查看当前话题的自动摘要、任务关系、上下文管理与共享文件", "Open summary, task relations, context and shared files"), func() {
				a.channels.dock.workOpen = true
				a.loadTopicWork(top.ID)
			})
		})
	})
}

func (a *App) channelTopicLink(icon, title, summary, label, tip string, run func()) {
	p := a.channelDockPalette()
	row := ui.Row().Style(s.Width(s.Fill), s.Height(35), s.Padding(0, 2), s.Gap(9), s.Align(s.Center), s.Radius(6), s.Hover(s.Background(p.Hover))).Label(label).Tooltip(tip)
	row.Children(func() {
		ui.Icon(Chrome(icon)).Style(s.Width(15), s.Height(15), s.TextColor(p.Muted), s.NoShrink(true))
		ui.Text(title).Style(s.FontSize(12.5), s.TextColor(p.Ink), s.NoShrink(true))
		ui.Text(summary).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.TextAlign(s.End))
		ui.Icon(Chrome("chevron-right")).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted), s.NoShrink(true))
	})
	row.OnClick(run)
}

func (a *App) channelLeadSwitcher(ch channels.Channel) {
	p := a.channelDockPalette()
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(t("默认主理人", "Default lead")).Style(s.FontSize(12), s.TextColor(p.Muted), s.NoShrink(true))
		label := t("无（仅 @ 触发）", "None (@ only)")
		leadInk := p.Ink
		if m, ok := ch.MemberByID(ch.LeadMemberID); ok {
			label = "@" + m.Label()
			if !m.Enabled {
				label += t("（已停用）", " (disabled)")
				leadInk = p.Muted
			}
		}
		btn := ui.Row().Style(s.Height(toolButtonSize), s.Grow(1), s.MinWidth(0), s.Padding(0, 6), s.Gap(4), s.Align(s.Center), s.Radius(6), s.Justify(s.End), s.Hover(s.Background(p.Raised))).Label(t("切换主理人", "Change lead")).Tooltip(label)
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.TextColor(leadInk), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			ui.Icon(Chrome("chevron-down")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted), s.NoShrink(true))
		})
		a.channelLeadMenu(btn, ch)
	})
}

func (a *App) channelDisclosure(icon, label, summary string, open *bool) {
	p := a.channelDockPalette()
	row := ui.Row().Key("ch-dock:"+icon).Style(s.Height(36), s.Width(s.Fill), s.Gap(8), s.Padding(0, 4), s.Radius(7), s.Align(s.Center)).Label(label)
	row.Style(s.Hover(s.Background(p.Hover)))
	row.Children(func() {
		ui.Icon(Chrome(icon)).Style(s.Width(15), s.Height(15), s.TextColor(p.Muted), s.NoShrink(true))
		weight := s.Weight(400)
		if icon == "settings-2" {
			weight = s.Bold
		}
		ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(weight), s.TextColor(p.Ink), s.NoShrink(true), s.SingleLine(true))
		ui.Text(summary).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.TextAlign(s.End)).Tooltip(summary)
		chevron := "chevron-right"
		if *open {
			chevron = "chevron-down"
		}
		ui.Icon(Chrome(chevron)).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted), s.NoShrink(true))
	})
	row.OnClick(func() {
		*open = !*open
	})
}

func channelMemberHost(m channels.Member) string {
	if host := strings.TrimSpace(m.Remote); host != "" {
		return host
	}
	return t("本地", "Local")
}

func channelMemberEngine(m channels.Member) string {
	if ag, err := launch.Builtin(launch.Kind(m.AgentKind)); err == nil {
		return ag.Name
	}
	return m.AgentKind
}

// Member details and the editor retain the engine artwork used in chat.
func (a *App) memberAgentAvatar(avatar, kind string, size float32, enabled bool) {
	if a.drawMemberPortrait(avatar, size) {
		return
	}
	p := a.palette
	tile := ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size*0.28), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline))
	if !enabled {
		tile.Style(ui.LiveOpacity(0.52))
	}
	tile.Children(func() { AgentMark(kind, size*0.62, p.Ink) })
}

// Read one snapshot without opening a connection during rendering.
func (a *App) channelRemoteStatus(host string) (label, detail string, color s.Color, action string) {
	p := a.channelDockPalette()
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	if b := a.remotes[host]; b != nil && b.agent != nil {
		return t("已连接", "Connected"), "", p.Green, ""
	}
	if st := a.remoteStates[host]; st != nil {
		switch {
		case st.askPassword:
			return t("待输入密码", "Password required"), "", p.Amber, t("输入密码", "Enter password")
		case st.connecting:
			label = t("连接中", "Connecting")
			if st.frac > 0 {
				label += fmt.Sprintf(" %.0f%%", st.frac*100)
			}
			return label, st.step, p.Brand, ""
		case st.queued:
			return t("等待连接", "Waiting to connect"), "", p.Faint, t("立即连接", "Connect now")
		case st.err != "":
			return t("连接失败", "Connection failed"), strings.SplitN(st.err, "\n", 2)[0], p.Red, t("重新连接", "Reconnect")
		}
	}
	return t("离线", "Offline"), "", p.Faint, t("连接远程", "Connect")
}

type channelStatusLayer struct {
	Label  string
	Detail string
	Color  s.Color
	Action string
}

type channelMemberStatusView struct {
	Machine         channelStatusLayer
	Session         channelStatusLayer
	Task            channelStatusLayer
	PrimaryLabel    string
	PrimaryColor    s.Color
	Subline         string
	SublineColor    s.Color
	ActionLabel     string
	ActiveActivity  string
	ElapsedText     string
	StartedAt       time.Time
	Queued          int
	ToolCount       int
	SessionID       string
	LastReplyID     int64
	LastReplyAt     time.Time
	LastReplyDurMs  int64
	LastReplyStatus channels.MessageStatus
	LastError       string
	IsRunning       bool
	NeedsAction     bool
}

func channelElapsedCompact(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	min := sec / 60
	rem := sec % 60
	if min < 60 {
		return fmt.Sprintf("%dm%02ds", min, rem)
	}
	return fmt.Sprintf("%dh%02dm", min/60, min%60)
}

func channelRelativeAgo(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return t("刚刚", "just now")
	case d < time.Hour:
		return fmt.Sprintf(t("%d 分钟前", "%dm ago"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(t("%d 小时前", "%dh ago"), int(d.Hours()))
	default:
		return fmt.Sprintf(t("%d 天前", "%dd ago"), int(d.Hours()/24))
	}
}

func (a *App) channelMemberStatusView(ch channels.Channel, top channels.Topic, m channels.Member, now time.Time) channelMemberStatusView {
	p := a.channelDockPalette()
	rt := a.channelMemberRuntime(ch.ID, top.ID, m.ID)
	snap := a.channelSessionSnapshot(ch.ID, top.ID, m.ID)
	sv := channelMemberStatusView{
		Queued:    rt.Queued,
		ToolCount: rt.ToolCount,
		SessionID: snap.SessionID,
	}

	// Layer 1: Machine connection.
	host := strings.TrimSpace(m.Remote)
	if host == "" {
		sv.Machine = channelStatusLayer{Label: t("本地", "Local"), Color: p.Green}
	} else {
		lbl, det, col, act := a.channelRemoteStatus(host)
		sv.Machine = channelStatusLayer{Label: lbl, Detail: det, Color: col, Action: act}
	}

	// Locate the member's latest non-streaming reply in this topic.
	var lastMsg channels.Message
	var hasLast bool
	if a.channels != nil && top.ID != "" {
		msgs := a.channels.messages[top.ID]
		for i := len(msgs) - 1; i >= 0; i-- {
			msg := msgs[i]
			if msg.SenderType != channels.SenderMember || msg.SenderID != m.ID || msg.Status == channels.MessageStreaming {
				continue
			}
			if !hasLast || (lastMsg.Source == "channel_mcp" && msg.Source != "channel_mcp") {
				lastMsg = msg
				hasLast = true
				if msg.Source != "channel_mcp" {
					break
				}
			}
		}
	}
	if hasLast {
		sv.LastReplyID = lastMsg.ID
		sv.LastReplyDurMs = lastMsg.DurationMs
		sv.LastReplyStatus = lastMsg.Status
		finishedAt := lastMsg.CreatedAt
		if lastMsg.DurationMs > 0 {
			finishedAt = finishedAt.Add(time.Duration(lastMsg.DurationMs) * time.Millisecond)
		}
		sv.LastReplyAt = finishedAt
	}

	// Layer 2: Agent session.
	if !m.Enabled {
		sv.Session = channelStatusLayer{Label: t("已停用", "Disabled"), Color: p.Faint}
	} else {
		switch snap.LastStatus {
		case acpservice.StatusStarting:
			sv.Session = channelStatusLayer{Label: t("启动中", "Starting"), Color: p.Brand}
		case acpservice.StatusReady, acpservice.StatusRunning, acpservice.StatusNeedsInput:
			sv.Session = channelStatusLayer{Label: t("就绪", "Ready"), Color: p.Green}
		case acpservice.StatusFailed:
			sv.Session = channelStatusLayer{Label: t("异常", "Error"), Detail: firstLineCompact(snap.LastError), Color: p.Red}
		case acpservice.StatusClosed, acpservice.StatusDormant:
			if snap.LastError != "" {
				sv.Session = channelStatusLayer{Label: t("异常", "Error"), Detail: firstLineCompact(snap.LastError), Color: p.Red}
			} else {
				sv.Session = channelStatusLayer{Label: t("未启动", "Not started"), Color: p.Faint}
			}
		default:
			if snap.Started {
				sv.Session = channelStatusLayer{Label: t("就绪", "Ready"), Color: p.Green}
			} else {
				sv.Session = channelStatusLayer{Label: t("未启动", "Not started"), Color: p.Faint}
			}
		}
	}

	// Layer 3: Current task.
	if !m.Enabled {
		sv.Task = channelStatusLayer{Label: t("已停用", "Disabled"), Color: p.Faint}
	} else {
		switch {
		case rt.State == channels.MemberNeedsInput || snap.HasApproval:
			sv.Task = channelStatusLayer{Label: t("待审批", "Approval"), Color: p.Amber}
			sv.IsRunning = true
		case rt.State == channels.MemberRunning:
			sv.Task = channelStatusLayer{Label: t("执行中", "Running"), Color: p.Brand}
			sv.IsRunning = true
		case rt.State == channels.MemberWaitingLock:
			det := ""
			if rt.LockHolder != "" {
				det = fmt.Sprintf(t("由 @%s 占用", "held by @%s"), rt.LockHolder)
			}
			sv.Task = channelStatusLayer{Label: t("等待目录锁", "Waiting lock"), Detail: det, Color: p.Amber}
		case rt.Queued > 0:
			sv.Task = channelStatusLayer{
				Label:  t("排队", "Queued"),
				Detail: fmt.Sprintf(t("%d 条待发", "%d queued"), rt.Queued),
				Color:  p.Amber,
			}
		case rt.State == channels.MemberQuota:
			detail := fmt.Sprintf(t("预计 %s 后可重试", "Retry after %s"), rt.UnavailableUntil.Local().Format("01-02 15:04"))
			sv.Task = channelStatusLayer{Label: t("额度不足", "Quota exhausted"), Detail: detail, Color: p.Amber}
		case rt.State == channels.MemberError:
			sv.Task = channelStatusLayer{Label: t("失败", "Failed"), Color: p.Red}
		case hasLast && lastMsg.Status == channels.MessageCancelled:
			sv.Task = channelStatusLayer{Label: t("中断", "Interrupted"), Color: p.Amber}
		case hasLast && lastMsg.Status == channels.MessageError:
			sv.Task = channelStatusLayer{Label: t("失败", "Failed"), Detail: firstLineCompact(lastMsg.Error), Color: p.Red}
		default:
			sv.Task = channelStatusLayer{Label: t("空闲", "Idle"), Color: p.Green}
		}
	}

	if sv.IsRunning {
		act := strings.TrimSpace(rt.ActiveTool)
		if act == "" {
			act = strings.TrimSpace(rt.ActiveTask)
		}
		if act == "" {
			if sv.Task.Label == t("待审批", "Approval") {
				act = t("等待权限确认", "Waiting for approval")
			} else {
				act = t("正在处理任务", "Working on task")
			}
		}
		sv.ActiveActivity = act
		if !rt.StartedAt.IsZero() {
			sv.StartedAt = rt.StartedAt
			sv.ElapsedText = channelElapsedCompact(now.Sub(rt.StartedAt))
		}
	}

	switch {
	case host != "" && sv.Machine.Color == p.Red && sv.Machine.Detail != "":
		sv.LastError = sv.Machine.Detail
	case rt.State == channels.MemberQuota:
		sv.LastError = firstLineCompact(rt.LastError)
	case snap.LastError != "":
		sv.LastError = firstLineCompact(snap.LastError)
	case hasLast && lastMsg.Status == channels.MessageError && lastMsg.Error != "":
		sv.LastError = firstLineCompact(lastMsg.Error)
	}

	// Single highest-priority primary status for the sidebar row.
	remoteFailed := host != "" && sv.Machine.Label == t("连接失败", "Connection failed")
	remotePassword := host != "" && sv.Machine.Label == t("待输入密码", "Password required")
	remoteConnecting := host != "" && strings.HasPrefix(sv.Machine.Label, t("连接中", "Connecting"))
	remoteOffline := host != "" && (sv.Machine.Label == t("离线", "Offline") || sv.Machine.Label == t("等待连接", "Waiting to connect"))
	switch {
	case !m.Enabled:
		sv.PrimaryLabel, sv.PrimaryColor = t("已停用", "Disabled"), p.Faint
	case rt.State == channels.MemberQuota:
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Amber
	case sv.Task.Label == t("待审批", "Approval"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Amber
	case sv.Task.Label == t("执行中", "Running"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Brand
	case sv.Task.Label == t("等待目录锁", "Waiting lock"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Amber
	case sv.Task.Label == t("排队", "Queued"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Amber
	case remoteFailed || remotePassword || remoteConnecting:
		sv.PrimaryLabel, sv.PrimaryColor = sv.Machine.Label, sv.Machine.Color
	case sv.Session.Label == t("异常", "Error"):
		sv.PrimaryLabel, sv.PrimaryColor = t("会话异常", "Session error"), p.Red
	case sv.Session.Label == t("启动中", "Starting"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Session.Label, p.Brand
	case remoteOffline:
		sv.PrimaryLabel, sv.PrimaryColor = sv.Machine.Label, sv.Machine.Color
	case sv.Task.Label == t("失败", "Failed"):
		sv.PrimaryLabel, sv.PrimaryColor = t("执行失败", "Failed"), p.Red
	case sv.Task.Label == t("中断", "Interrupted"):
		sv.PrimaryLabel, sv.PrimaryColor = t("已中断", "Interrupted"), p.Amber
	default:
		sv.PrimaryLabel, sv.PrimaryColor = t("空闲", "Idle"), p.Green
	}

	// Contextual 3rd line for the sidebar row.
	if m.Enabled {
		switch {
		case sv.IsRunning:
			sv.Subline = sv.ActiveActivity
			if sv.ElapsedText != "" {
				sv.Subline += " · " + sv.ElapsedText
			}
			sv.SublineColor = sv.PrimaryColor
		case remoteFailed || remotePassword:
			sv.Subline = sv.Machine.Detail
			if sv.Subline == "" {
				if remotePassword {
					sv.Subline = t("需要输入 SSH 密码", "SSH password required")
				} else {
					sv.Subline = t("远程连接不可用", "Remote host unreachable")
				}
			}
			sv.SublineColor = sv.Machine.Color
			sv.ActionLabel = sv.Machine.Action
			sv.NeedsAction = sv.ActionLabel != ""
		case rt.State == channels.MemberQuota:
			sv.Subline = sv.Task.Detail
			sv.SublineColor = p.Amber
		case remoteConnecting && sv.Machine.Detail != "":
			sv.Subline = sv.Machine.Detail
			sv.SublineColor = p.Muted
		case sv.Session.Label == t("异常", "Error"):
			sv.Subline = sv.Session.Detail
			if sv.Subline == "" {
				sv.Subline = t("Agent 会话异常退出", "Agent session exited")
			}
			sv.SublineColor = p.Red
		case rt.Queued > 0:
			sv.Subline = fmt.Sprintf(t("队列中 %d 条待执行", "%d queued"), rt.Queued)
			sv.SublineColor = p.Amber
		case hasLast && !sv.LastReplyAt.IsZero():
			switch sv.LastReplyStatus {
			case channels.MessageError:
				sv.Subline = sv.LastError
				if sv.Subline == "" {
					sv.Subline = t("上次执行失败", "Last turn failed")
				}
				sv.SublineColor = p.Red
			case channels.MessageCancelled:
				sv.Subline = fmt.Sprintf(t("上次已中断 · %s", "Interrupted · %s"), channelRelativeAgo(sv.LastReplyAt, now))
				sv.SublineColor = p.Amber
			default:
				sv.Subline = fmt.Sprintf(t("上次响应 %s", "Last reply %s"), channelRelativeAgo(sv.LastReplyAt, now))
				sv.SublineColor = p.Muted
			}
		}
	}
	return sv
}

func channelMemberStatusTooltip(m channels.Member, sv channelMemberStatusView) string {
	lines := []string{m.Label()}
	if m.Handle != "" {
		lines = append(lines, "@"+m.Handle+" · "+channelMemberEngine(m))
	}
	lines = append(lines,
		fmt.Sprintf(t("机器连接：%s", "Machine: %s"), sv.Machine.Label),
		fmt.Sprintf(t("Agent 会话：%s", "Session: %s"), sv.Session.Label),
		fmt.Sprintf(t("当前任务：%s", "Task: %s"), sv.Task.Label),
	)
	if sv.Subline != "" {
		lines = append(lines, sv.Subline)
	}
	if m.WorkDir != "" {
		lines = append(lines, m.WorkDir)
	}
	return strings.Join(lines, "\n")
}

func (a *App) triggerChannelRemoteAction(host string) {
	if host == "" {
		return
	}
	if a.remotePasswordPrompt(host) {
		delete(a.pwModalAsked, host)
	} else {
		a.retryRemoteConnect(host)
	}
}

func (a *App) channelRosterAvatar(kind string) {
	p := a.channelDockPalette()
	bg, ink, icon := p.SelectedRow, p.Brand, ""
	switch strings.ToLower(kind) {
	case "deepseek":
		icon = "waves"
	case "claudecode", "claude":
		icon = "asterisk"
		bg, ink = hex(0xfff0e9), hex(0xce7151)
		if p.Dark {
			bg = hex(0x442f29)
		}
	default:
		bg = a.agentSoft(kind)
	}
	ui.Box().Style(s.Width(31), s.Height(31), s.Radius(9), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(bg)).Children(func() {
		if icon != "" {
			ui.Icon(Chrome(icon)).Style(s.Width(19), s.Height(19), s.TextColor(ink))
		} else {
			AgentMark(kind, 19, p.Ink)
		}
	})
}

// Refresh just the elapsed label, keeping the surrounding scroll view and menus mounted.
func channelActivityText(sv channelMemberStatusView, fallback string, attrs ...s.Attr) {
	if !sv.IsRunning || sv.StartedAt.IsZero() {
		ui.Text(fallback).Style(attrs...).Tooltip(fallback)
		return
	}
	c := ui.Current()
	timer := ui.NewSignal(sv.ElapsedText)
	var cancel func()
	var tick func()
	tick = func() {
		timer.Set(channelElapsedCompact(time.Since(sv.StartedAt)))
		cancel = c.After(time.Second, tick)
	}
	tick()
	ui.OnCleanup(func() { cancel() })
	ui.DynamicOn(timer.Get, func(elapsed string) {
		label := sv.ActiveActivity + " · " + elapsed
		ui.Text(label).Style(attrs...).Tooltip(label)
	})
}

func (a *App) channelMemberRow(ch channels.Channel, top channels.Topic, m channels.Member, detail bool) {
	p := a.channelDockPalette()
	sv := a.channelMemberStatusView(ch, top, m, time.Now())
	status, dot := sv.PrimaryLabel, sv.PrimaryColor
	sub := channelMemberHost(m) + " · " + channelMemberEngine(m)
	host := strings.TrimSpace(m.Remote)
	row := ui.Row().Key("ch-member:"+m.ID).Style(s.Width(s.Fill), s.Padding(6, 3), s.Gap(9), s.Align(s.Center), s.Radius(8))
	if detail {
		sub = "@" + m.Handle
		if sv.Queued > 0 && m.Enabled {
			status = fmt.Sprintf(t("%s · 队列 %d", "%s · queued %d"), status, sv.Queued)
		}
	} else {
		row.Label(t("查看成员 ", "View member ") + m.Label()).Tooltip(channelMemberStatusTooltip(m, sv))
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	stackStatus := a.resolvedDockWidth() < 300 || (detail && sv.Queued > 0)
	showStatus := func() {
		statusInk := p.Muted
		if dot == p.Red || dot == p.Amber || dot == p.Brand {
			statusInk = dot
		}
		ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dot))
			ui.Text(status).Style(s.FontSize(11), s.TextColor(statusInk))
		})
	}
	enabled := m.Enabled
	actionClicked := false
	nameInk := p.Ink
	if !m.Enabled {
		nameInk = p.Muted
	}
	row.Children(func() {
		if detail {
			a.memberAgentAvatar(m.Avatar, m.AgentKind, 46, m.Enabled)
		} else if !a.drawMemberPortrait(m.Avatar, 31) {
			a.channelRosterAvatar(m.AgentKind)
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text(m.Label()).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(nameInk), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0)).Tooltip(m.Label())
				if detail && ch.LeadMemberID == m.ID {
					ui.Row().Style(s.Height(badgeHeight), s.Padding(0, 6), s.Radius(5), s.NoShrink(true), s.Align(s.Center), s.Background(hexaAlpha(p.Brand, 0.12))).Children(func() {
						ui.Text(t("主理", "Lead")).Style(s.FontSize(badgeFont), s.TextColor(p.Brand))
					})
				}
			})
			ui.Text(sub).Style(s.Width(s.Fill), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(11), s.TextColor(p.Muted)).Tooltip(sub)
			if !detail && sv.Subline != "" {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					channelActivityText(sv, sv.Subline, s.FontSize(metaFont), s.TextColor(sv.SublineColor), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
					if sv.NeedsAction && host != "" {
						actBtn := ui.ButtonBase().Key("ch-member-act:"+m.ID).Style(s.Height(20), s.Padding(0, 6), s.Radius(5), s.NoShrink(true), s.Background(hexaAlpha(sv.PrimaryColor, 0.12)), s.BorderWidth(1), s.BorderColor(hexaAlpha(sv.PrimaryColor, 0.30))).Label(sv.ActionLabel).Tooltip(sv.ActionLabel)
						actBtn.Style(s.Hover(s.Background(hexaAlpha(sv.PrimaryColor, 0.22))))
						actBtn.Children(func() {
							ui.Text(sv.ActionLabel).Style(s.FontSize(metaFont), s.FontWeight(500), s.TextColor(sv.PrimaryColor), s.SingleLine(true))
						})
						actBtn.OnClick(func() {
							actionClicked = true
							a.triggerChannelRemoteAction(host)
						})
					}
				})
			}
			if stackStatus {
				showStatus()
			}
		})
		if !stackStatus {
			showStatus()
		}
		if !detail {
			sw := a.switchControl(&enabled).
				Label(t("切换成员启用状态 ", "Toggle member ") + m.Label()).
				Tooltip(t("开启或关闭该成员；关闭后不会被 @ 或分派任务", "Enable or disable member; disabled members won't be @mentioned or assigned tasks"))
			sw.OnChange(func() {
				actionClicked = true
				a.channelSetMemberEnabled(ch.ID, m, !m.Enabled)
			})
		}
	})
	row.OnClick(func() {
		if !detail && !actionClicked {
			a.channels.dock.memberID = m.ID
		}
	})
}

func (a *App) channelMemberStatusCard(ch channels.Channel, top channels.Topic, m channels.Member) {
	p := a.channelDockPalette()
	now := time.Now()
	sv := a.channelMemberStatusView(ch, top, m, now)
	host := strings.TrimSpace(m.Remote)

	layerRow := func(label string, layer channelStatusLayer, extra string) {
		val := layer.Label
		if extra != "" {
			val += " · " + extra
		}
		ink := p.Ink
		if layer.Color == p.Red || layer.Color == p.Amber || layer.Color == p.Brand {
			ink = layer.Color
		} else if layer.Color == p.Faint {
			ink = p.Muted
		}
		tip := val
		if layer.Detail != "" {
			tip += "\n" + layer.Detail
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(label).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.NoShrink(true))
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center), s.Gap(5)).Tooltip(tip).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(layer.Color), s.NoShrink(true))
				ui.Text(val).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	}

	ui.Column().Key("ch-mem-status:"+m.ID).Style(s.Width(s.Fill), s.Gap(7), s.Padding(10, 10), s.Radius(10), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
		ui.Text(t("运行状态", "Runtime status")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
		layerRow(t("机器连接", "Machine"), sv.Machine, host)
		sessionExtra := ""
		if sv.SessionID != "" && len(sv.SessionID) > 8 {
			sessionExtra = sv.SessionID[:8]
		} else if sv.SessionID != "" {
			sessionExtra = sv.SessionID
		}
		layerRow(t("Agent 会话", "Agent session"), sv.Session, sessionExtra)
		taskExtra := sv.Task.Detail
		if sv.IsRunning && sv.Queued > 0 {
			taskExtra = fmt.Sprintf(t("队列 %d", "queued %d"), sv.Queued)
		}
		layerRow(t("当前任务", "Current task"), sv.Task, taskExtra)

		if sv.IsRunning && sv.ActiveActivity != "" {
			stepVal := sv.ActiveActivity
			if sv.ElapsedText != "" {
				stepVal += " · " + sv.ElapsedText
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("当前步骤", "Active step")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
				channelActivityText(sv, stepVal, s.FontSize(metaFont), s.TextColor(p.Brand), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…"))
			})
		}
		if sv.LastReplyID > 0 && !sv.LastReplyAt.IsZero() {
			replyVal := fmt.Sprintf("#%d · %s", sv.LastReplyID, channelRelativeAgo(sv.LastReplyAt, now))
			if sv.LastReplyDurMs > 0 {
				replyVal += fmt.Sprintf(t(" · 耗时 %s", " · %s"), agentDuration(sv.LastReplyDurMs))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("上次响应", "Last response")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Text(replyVal).Style(s.FontSize(metaFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…")).Tooltip(replyVal)
			})
		}
		snap := a.channelSessionSnapshot(ch.ID, top.ID, m.ID)
		if snap.UsageUsed > 0 {
			usageVal := formatTokenCount(snap.UsageUsed)
			usageInk := p.Ink
			if snap.UsageSize > 0 {
				pct := int(float64(snap.UsageUsed) * 100 / float64(snap.UsageSize))
				usageVal = fmt.Sprintf("%s / %s (%d%%)", formatTokenCount(snap.UsageUsed), formatTokenCount(snap.UsageSize), pct)
				if pct >= 90 {
					usageInk = p.Red
				} else if pct >= 75 {
					usageInk = p.Amber
				}
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("上下文用量", "Context usage")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Text(usageVal).Style(s.FontSize(metaFont), s.TextColor(usageInk), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…")).Tooltip(usageVal)
			})
		}
		if snap.Compactions > 0 || snap.Resets > 0 {
			compVal := fmt.Sprintf(t("估算压缩 %d 次 · 重置 %d 次", "~%d compactions · %d resets"), snap.Compactions, snap.Resets)
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("压缩与重置", "Compaction")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Text(compVal).Style(s.FontSize(metaFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…"))
			})
		}
		if a.channels != nil && top.ID != "" && !isDraftTopicID(top.ID) {
			if syncMap := a.channels.memberSync[top.ID]; syncMap != nil {
				if sy, ok := syncMap[m.ID]; ok && sy.LastSeenMsgID > 0 {
					syncVal := fmt.Sprintf(t("#%d · 已同步", "#%d · synced"), sy.LastSeenMsgID)
					syncInk := p.Green
					if sy.UnreadCount > 0 {
						syncVal = fmt.Sprintf(t("#%d · 未读 %d 条", "#%d · %d unread"), sy.LastSeenMsgID, sy.UnreadCount)
						syncInk = p.Amber
					}
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(t("同步位置", "Last synced")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
						ui.Text(syncVal).Style(s.FontSize(metaFont), s.TextColor(syncInk), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…"))
					})
				}
			}
		}
		if sv.LastError != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(7), s.Gap(6), s.Align(s.Center), s.Background(mixColor(p.Surface, p.Red, 0.10))).Children(func() {
				if svg := Chrome("alert"); svg != nil {
					ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Red), s.NoShrink(true))
				}
				ui.Text(sv.LastError).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.Grow(1), s.MinWidth(0), s.MaxLines(2), s.Ellipsis("…")).Tooltip(sv.LastError)
			})
		}

		hasStop := sv.IsRunning && a.channels != nil
		hasRemoteAct := host != "" && sv.Machine.Action != ""
		hasReset := m.Enabled && top.ID != "" && !isDraftTopicID(top.ID) && a.channels != nil
		if hasStop || hasRemoteAct || hasReset {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				if hasStop {
					a.channelDockActionButton("ch-mem-stop:"+m.ID, "x", t("停止当前任务", "Stop task"), p.Red, true, func() {
						a.channelCancelMember(ch.ID, top.ID, m.ID)
					})
				}
				if hasRemoteAct {
					col := sv.Machine.Color
					if col == p.Faint {
						col = p.Brand
					}
					a.channelDockActionButton("ch-mem-remote:"+m.ID, "rotate-back", sv.Machine.Action, col, true, func() {
						a.triggerChannelRemoteAction(host)
					})
				}
				if hasReset {
					a.channelDockActionButton("ch-mem-reset:"+m.ID, "rotate-back", t("重置会话", "Reset session"), p.Muted, false, func() {
						a.channelResetTopicMember(ch.ID, top.ID, m.ID)
					})
				}
			})
		}
	})
}

func (a *App) channelMemberDetails(ch channels.Channel, top channels.Topic, m channels.Member) {
	p := a.palette
	a.channelMemberRow(ch, top, m, true)
	a.channelMemberStatusCard(ch, top, m)
	if m.Enabled && !isDraftTopicID(top.ID) {
		ui.Button(t("问一下", "Ask a side question")).Key("ch-side-member:" + m.ID).OnClick(func() { a.openChannelSideQuery(ch.ID, top.ID, m.ID, "") })
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
		ui.PrimaryButton(t("编辑成员", "Edit member")).Style(s.Height(toolButtonSize), s.Grow(1), s.FontSize(actionFont)).OnClick(func() {
			a.openEditMemberModal(m)
		})
		lead := ch.LeadMemberID == m.ID
		label := t("设为主理", "Make lead")
		if lead {
			label = t("取消主理", "Clear lead")
		}
		ui.Button(label).Style(s.Height(toolButtonSize), s.Grow(1), s.FontSize(actionFont)).Disabled(!m.Enabled && !lead).OnClick(func() {
			if lead {
				ch.LeadMemberID = ""
			} else {
				ch.LeadMemberID = m.ID
			}
			a.saveChannelQuickUpdate(ch)
		})
	})
	a.channelDockDivider()
	enabled := m.Enabled
	ui.Row().Key("ch-mem-detail-sw-row:"+m.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(t("启用成员", "Enabled")).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.Ink))
			ui.Text(t("关闭后不会再被 @ 或分派任务，相关任务会分给其他可用成员", "When off, won't be @mentioned or assigned tasks; work routes to other active members")).
				Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Width(s.Fill))
		})
		a.switchControl(&enabled).Label(t("启用成员", "Toggle member enabled")).OnChange(func() {
			a.channelSetMemberEnabled(ch.ID, m, !m.Enabled)
		})
	})
	a.channelDockDivider()
	ui.Text(t("工作环境", "Environment")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
	field := func(label, value string) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Text(label).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.NoShrink(true))
			ui.Text(value).Style(s.FontSize(actionFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.MaxLines(3)).Tooltip(value)
		})
	}
	role := strings.TrimSpace(m.Role)
	if role == "" {
		role = m.RoleLabel()
	}
	if role != "" {
		field(t("职责", "Role"), role)
	}
	field(t("技能来源", "Skill source"), skillModeLabel(m.EffectiveSkillMode()))
	field(t("主机", "Host"), channelMemberHost(m))
	field(t("执行引擎", "Engine"), channelMemberEngine(m))
	if m.WorkDir != "" {
		field(t("项目目录", "Directory"), m.WorkDir)
	}
	a.channelDockDivider()
	ui.Text(t("适用规则", "Applicable rules")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
	rules := memberPolicies(ch, m)
	if len(rules) == 0 {
		ui.Text(t("没有适用的执行规则。", "No rules apply.")).Style(s.FontSize(actionFont), s.TextColor(p.Muted))
	}
	for _, rule := range rules {
		a.channelPolicyRow(ch, rule, false)
	}
}

func channelModeLabel(mode string) string {
	switch mode {
	case "once":
		return t("只接力一轮", "One hop")
	case "direct":
		return t("仅直接响应", "Direct only")
	default:
		return t("自动分工", "Auto")
	}
}

func (a *App) channelCollaborationSettings(ch channels.Channel) {
	p := a.palette
	resolved := a.fillSkillNotes(ch)
	pref := &ch.Collaboration
	hops := ch.EffectiveMaxAutoHops()
	ui.Column().Style(s.Width(s.Fill), s.Gap(2), s.Padding(6, 10), s.Radius(8), s.Background(p.DrawerWell)).Children(func() {
		pick := func(label, value string, menu func(*ui.Menu)) {
			row := ui.Row().Key("collab:"+label).Label(label).Tooltip(value).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6))
			row.Children(func() {
				ui.Text(label).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.NoShrink(true))
				btn := ui.Row().Style(s.Height(24), s.Padding(0, 6), s.Grow(1), s.MinWidth(0), s.Radius(6), s.Background(p.Surface), s.Align(s.Center))
				btn.Children(func() {
					ui.Text(value).Style(s.FontSize(actionFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
					ui.Icon(Chrome("chevron-down")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
				})
			})
			row.PopoverMenuButton(menu)
		}
		heading := func(label string) {
			ui.Text(label).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Ink))
		}
		heading(t("基础设置", "General"))
		pick(t("协作模式", "Collaboration mode"), channelModeLabel(pref.Mode), func(menu *ui.Menu) {
			for _, mode := range []string{"normal", "once", "direct"} {
				menu.Item(channelModeLabel(mode)).Checked(mode == ch.RelayMode("")).OnClick(func() {
					pref.Mode = mode
					a.saveChannelQuickUpdate(ch)
				})
			}
		})
		isolationLabel := func(mode channels.IsolationMode) string {
			switch channels.NormalizeIsolationMode(mode) {
			case channels.IsolationWorktree:
				return t("强制 Worktree 隔离", "Always worktree")
			case channels.IsolationLease:
				return t("目录写锁排队", "Directory lock")
			case channels.IsolationShared:
				return t("共享目录（不隔离）", "Shared (no lock)")
			default:
				return t("自动（冲突建 Worktree）", "Auto (worktree on conflict)")
			}
		}
		pick(t("并发写入隔离", "Write isolation"), isolationLabel(ch.IsolationMode), func(menu *ui.Menu) {
			for _, mode := range []channels.IsolationMode{channels.IsolationAuto, channels.IsolationWorktree, channels.IsolationLease, channels.IsolationShared} {
				m := mode
				menu.Item(isolationLabel(m)).Checked(channels.NormalizeIsolationMode(ch.IsolationMode) == m).OnClick(func() {
					ch.IsolationMode = m
					a.saveChannelQuickUpdate(ch)
				})
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(t("自动接力上限", "Auto-relay limit")).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.Grow(1))
			stepBtn := func(key, glyph, label string, disabled bool, run func()) {
				btn := ui.ButtonBase().Key(key).Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Label(label).Tooltip(label)
				if disabled {
					btn.Style(ui.LiveOpacity(0.4))
				} else {
					btn.Style(s.Hover(s.Background(p.Hover)))
				}
				btn.Children(func() {
					ui.Text(glyph).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink))
				})
				if !disabled {
					btn.OnClick(run)
				}
			}
			stepBtn("hops-dec", "−", t("减少一轮", "Decrease limit"), hops <= 1, func() {
				ch.MaxAutoHops = hops - 1
				a.saveChannelQuickUpdate(ch)
			})
			ui.Textf(t("%d 轮", "%d"), hops).Style(s.Width(34), s.TextAlign(s.Center), s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.Ink))
			stepBtn("hops-inc", "+", t("增加一轮", "Increase limit"), hops >= channels.MaxAutoHopsLimit, func() {
				ch.MaxAutoHops = hops + 1
				a.saveChannelQuickUpdate(ch)
			})
		})
		if pref.Mode != "direct" {
			quotaLabel := t("自动接管", "Automatic takeover")
			if pref.DisableQuotaFailover {
				quotaLabel = t("不接管", "Disabled")
			}
			pick(t("额度耗尽", "Quota exhausted"), quotaLabel, func(menu *ui.Menu) {
				menu.Item(t("自动接管", "Automatic takeover")).Checked(!pref.DisableQuotaFailover).OnClick(func() {
					pref.DisableQuotaFailover = false
					a.saveChannelQuickUpdate(ch)
				})
				menu.Item(t("不接管", "Disabled")).Checked(pref.DisableQuotaFailover).OnClick(func() {
					pref.DisableQuotaFailover = true
					a.saveChannelQuickUpdate(ch)
				})
			})
			if !pref.DisableQuotaFailover {
				label := t("自动选择", "Automatic")
				if m, ok := ch.MemberByID(pref.QuotaFallbackMemberID); ok && m.Enabled {
					label = m.Label()
				}
				pick(t("优先备用成员", "Preferred backup"), label, func(menu *ui.Menu) {
					menu.Item(t("自动选择", "Automatic")).Checked(pref.QuotaFallbackMemberID == "").OnClick(func() {
						pref.QuotaFallbackMemberID = ""
						a.saveChannelQuickUpdate(ch)
					})
					for _, candidate := range ch.Members {
						if !candidate.Enabled {
							continue
						}
						menu.Item(candidate.Label()).Checked(candidate.ID == pref.QuotaFallbackMemberID).OnClick(func() {
							pref.QuotaFallbackMemberID = candidate.ID
							a.saveChannelQuickUpdate(ch)
						})
					}
				})
			}
			dockSt := &a.channels.dock
			routes := pref.EffectiveRoutes()
			saveRoutes := func(next []channels.TaskRoute) {
				pref.Routes = next
				pref.RoutesCustomized = true
				pref.Developer, pref.Builder, pref.Investigator = "", "", ""
				for _, r := range next {
					switch channels.RoleKind(r.Key) {
					case channels.RoleDev:
						pref.Developer = r.MemberID
					case channels.RoleBuild:
						pref.Builder = r.MemberID
					case channels.RoleDebug:
						pref.Investigator = r.MemberID
					}
				}
				a.saveChannelQuickUpdate(ch)
			}
			a.channelDockDivider()
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(t("任务分派", "Task routing")).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1))
				addBtn := ui.ButtonBase().Key("collab-route-add").Style(s.Height(20), s.Padding(0, 6), s.Radius(5)).Label(t("添加任务类型", "Add task type"))
				addBtn.Style(s.Hover(s.Background(p.Hover)))
				addBtn.Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(3)).Children(func() {
						ui.Icon(Chrome("plus")).Style(s.Width(11), s.Height(11), s.TextColor(p.Brand))
						ui.Text(t("添加类型", "Add")).Style(s.FontSize(metaFont), s.TextColor(p.Brand))
					})
				})
				addBtn.OnClick(func() {
					dockSt.routeAddOpen = !dockSt.routeAddOpen
					dockSt.routeAddName, dockSt.routeKeywords, dockSt.routeDescription, dockSt.routeError = "", "", "", ""
					dockSt.routeEditing = 0
				})
			})
			ui.Text(t("路由顺序：① @成员 → ② 关键词 → ③ 默认主理人 → ④ 自动仲裁", "Order: ① @mention → ② keywords → ③ lead → ④ arbitrate")).
				Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Width(s.Fill), s.MaxLines(2))
			if dockSt.routeAddOpen {
				commitRoute := func() {
					name := strings.Join(strings.Fields(dockSt.routeAddName), " ")
					if name == "" || strings.ContainsAny(name, "[]") {
						dockSt.routeError = t("请输入不含方括号的任务名称", "Enter a name without brackets")
						return
					}
					next := append([]channels.TaskRoute(nil), routes...)
					index := dockSt.routeEditing - 1
					if index < 0 {
						index = len(next)
						next = append(next, channels.TaskRoute{})
					}
					if index >= len(next) {
						dockSt.routeAddOpen = false
						return
					}
					next[index].Name = name
					next[index].Description = strings.TrimSpace(dockSt.routeDescription)
					next[index].Keywords = channels.CleanSkills(strings.FieldsFunc(dockSt.routeKeywords, func(r rune) bool { return strings.ContainsRune(",，、;；", r) }))
					if err := (channels.Collaboration{Routes: next}).ValidateRoutes(); err != nil {
						dockSt.routeError = t("名称或标识已存在，请更换名称", "Name or key already used")
						return
					}
					saveRoutes(next)
					dockSt.routeAddOpen = false
				}
				ui.Column().Key("collab-route-form").Style(s.Width(s.Fill), s.Gap(5), s.Padding(7), s.Background(p.Raised), s.Radius(7)).Children(func() {
					ui.TextInput(bindUI(&dockSt.routeAddName)).Placeholder(t("任务名称，如数据分析", "Task name, e.g. Data analysis")).Style(s.Width(s.Fill)).Label(t("任务名称", "Task name"))
					ui.TextInput(bindUI(&dockSt.routeDescription)).Placeholder(t("描述工作范围（可选）", "Optional description")).Style(s.Width(s.Fill)).Label(t("任务描述", "Task description"))
					ui.TextInput(bindUI(&dockSt.routeKeywords)).Placeholder(t("关键词，用逗号分隔", "Comma-separated keywords")).Style(s.Width(s.Fill)).Label(t("匹配关键词", "Keywords"))
					ui.Text(t("未点名时按命中关键词数分派，并列或无匹配时交给主理人。", "Without mentions, most keyword matches wins. Ties and misses go to the lead.")).Style(s.FontSize(metaFont), s.Width(s.Fill), s.TextColor(p.Muted))
					if dockSt.routeError != "" {
						ui.Text(dockSt.routeError).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.Width(s.Fill))
					}
					ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
						ui.Button(t("取消", "Cancel")).Style(s.Height(24), s.Grow(1)).OnClick(func() {
							dockSt.routeAddOpen = false
						})
						ui.PrimaryButton(t("保存类型", "Save type")).Style(s.Height(24), s.Grow(1)).OnClick(func() {
							commitRoute()
						})
					})
				})
			}
			if len(routes) == 0 {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(t("未设置固定分工，按职责自动分派", "No fixed routes; auto-routed by role")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Grow(1))
					ui.Button(t("恢复默认", "Reset")).Style(s.Height(20), s.FontSize(metaFont)).OnClick(func() {
						pref.Routes = nil
						pref.RoutesCustomized = false
						a.saveChannelQuickUpdate(ch)
					})
				})
			}
			for idx, route := range routes {
				i, r := idx, route
				role := channels.RoleKind(r.Key)
				builtin := role == channels.RoleDev || role == channels.RoleBuild || role == channels.RoleDebug
				auto := t("自动匹配", "Automatic")
				value := auto
				if m, ok := resolved.RouteTask(r); ok {
					value = "@" + m.Label()
					if m.ID != r.MemberID {
						value = t("自动 · ", "Auto · ") + value
					}
				}
				if r.MemberID != "" {
					m, ok := ch.MemberByID(r.MemberID)
					if !ok || !m.Enabled || (builtin && !ch.SupportsDuty(m, role)) {
						value = t("不可用，自动匹配", "Unavailable · auto")
					}
				}
				ui.Row().Key(fmt.Sprintf("collab-route:%d:%s", i, r.Name)).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
					pickerRow := ui.Row().Label(r.Name).Tooltip(value).Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6))
					pickerRow.Children(func() {
						ui.Text(r.Name).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.NoShrink(true), s.MaxWidth(76), s.SingleLine(true), s.Ellipsis("…")).Tooltip(r.Name)
						btn := ui.Row().Style(s.Height(24), s.Padding(0, 6), s.Grow(1), s.MinWidth(0), s.Radius(6), s.Background(p.Surface), s.Align(s.Center))
						btn.Children(func() {
							ui.Text(value).Style(s.FontSize(actionFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
							ui.Icon(Chrome("chevron-down")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
						})
					})
					pickerRow.PopoverMenuButton(func(menu *ui.Menu) {
						menu.Item(auto).Checked(r.MemberID == "").OnClick(func() {
							next := append([]channels.TaskRoute(nil), routes...)
							next[i].MemberID = ""
							saveRoutes(next)
						})
						for _, m := range ch.Members {
							if !m.Enabled || (builtin && !ch.SupportsDuty(m, role)) {
								continue
							}
							menu.Item("@" + m.Label()).Checked(r.MemberID == m.ID).OnClick(func() {
								next := append([]channels.TaskRoute(nil), routes...)
								next[i].MemberID = m.ID
								saveRoutes(next)
							})
						}
					})
					edit := ui.ButtonBase().Key(fmt.Sprintf("route-edit:%d", i)).Style(s.Width(20), s.Height(20), s.Align(s.Center), s.Justify(s.Center), s.Radius(5)).Label(t("编辑任务类型 ", "Edit task type ") + r.Name).Tooltip(t("编辑名称、描述和关键词", "Edit name, description and keywords"))
					edit.Style(s.Hover(s.Background(p.Hover)))
					edit.Children(func() {
						ui.Icon(Chrome("pencil")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
					})
					edit.OnClick(func() {
						dockSt.routeEditing = i + 1
						dockSt.routeAddOpen = true
						dockSt.routeAddName = r.Name
						dockSt.routeKeywords = strings.Join(r.Keywords, ", ")
						dockSt.routeDescription = r.Description
						dockSt.routeError = ""
					})
					rmBtn := ui.ButtonBase().Key(fmt.Sprintf("collab-route-rm:%d", i)).Style(s.Width(20), s.Height(20), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
						Label(t("移除任务类型 ", "Remove task type ") + r.Name).Tooltip(t("移除", "Remove"))
					rmBtn.Style(s.Hover(s.Background(p.Hover)))
					rmBtn.Children(func() {
						ui.Icon(Chrome("x")).Style(s.Width(10), s.Height(10), s.TextColor(p.Faint))
					})
					rmBtn.OnClick(func() {
						dockSt.routeAddOpen = false
						next := append([]channels.TaskRoute(nil), routes[:i]...)
						next = append(next, routes[i+1:]...)
						saveRoutes(next)
					})
				})
			}
		}
		a.channelDockDivider()
		toggleRow := func(key, label string, disabled *bool) {
			enabled := !*disabled
			row := ui.Row().Key("collab-sw:"+key).Style(s.Height(20), s.Width(s.Fill), s.Align(s.Center), s.Gap(6))
			row.Children(func() {
				ui.Text(label).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				a.switchControl(&enabled).Label(t("切换", "Toggle ") + label).OnChange(func() {
					*disabled = !enabled
					a.saveChannelQuickUpdate(ch)
				})
			})
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
			heading(t("数据共享", "Data sharing"))
			ui.Text(t("关闭后下轮重建会话", "New session on restriction")).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.TextAlign(s.End), s.FontSize(metaFont), s.TextColor(p.Muted)).Tooltip(t("本地记录保留，已发送内容无法撤回。关闭后会在下一轮重新建立成员会话。", "Stored records remain. Delivered content cannot be recalled. Restrictions start a fresh session next turn."))
		})
		toggleRow("chat", t("共享聊天记录", "Shared chat history"), &pref.DisableSharedChat)
		toggleRow("workspace", t("共享工作区", "Shared workspace"), &pref.DisableSharedWorkspace)
		toggleRow("files", t("共享文件", "Shared files"), &pref.DisableSharedFiles)
		a.channelDockDivider()
		heading(t("协作行为", "Behavior"))
		toggleRow("dup", t("重复工作检测", "Duplicate detection"), &pref.DisableDuplicateDetect)
		toggleRow("inc", t("增量汇报", "Incremental reporting"), &pref.DisableIncrementalReport)
		toggleRow("pause", t("等待决策暂停", "Pause on decisions"), &pref.DisableDecisionPause)
		a.channelDockDivider()
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(t("高级设置", "Advanced")).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1))
			ui.Button(t("编辑频道约定", "Edit channel instructions")).Style(s.Height(24)).OnClick(func() {
				a.openEditChannelModal(ch)
			})
		})
		if pref.Instructions != "" {
			ui.Text(pref.Instructions).Style(s.Width(s.Fill), s.MaxLines(3), s.FontSize(metaFont), s.TextColor(p.Ink)).Tooltip(pref.Instructions)
		}

	})
}

func (a *App) channelKnowledgeSection(ch channels.Channel) {
	p := a.channelDockPalette()
	st := &a.channels.dock
	items := st.knowledge
	if a.channels != nil && a.channels.store != nil && len(items) == 0 {
		if loaded, err := a.channels.store.ListChannelKnowledge(ch.ID, false); err == nil {
			items = loaded
			st.knowledge = loaded
		}
	}
	reload := func() {
		if a.channels != nil && a.channels.store != nil {
			if loaded, err := a.channels.store.ListChannelKnowledge(ch.ID, false); err == nil {
				st.knowledge = loaded
			}
		}
		a.notifyChannelsUI()
	}
	ui.Column().Key("ch-knowledge-sec").Style(s.Width(s.Fill), s.Gap(6), s.Padding(6, 8), s.Radius(8), s.Background(p.DrawerWell)).Children(func() {
		if len(items) == 0 {
			ui.Text(t("暂无沉淀知识。可在话题工作区的结论/事实卡片上点击「沉淀」。", "No channel knowledge yet. Promote a conclusion or fact from the topic workspace.")).
				Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Width(s.Fill), s.MaxLines(2))
			return
		}
		for _, it := range items {
			item := it
			ui.Column().Key("ch-kn:"+item.ID).Style(s.Width(s.Fill), s.Gap(4), s.Padding(7, 8), s.Radius(7), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
					label := item.Kind.Label()
					if item.Pinned {
						label = t("置顶·", "Pinned·") + label
					}
					if item.Status == channels.KnowledgeSuperseded {
						label = t("已替代·", "Old·") + label
					}
					ui.Text(label).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Brand), s.Grow(1))
					pinText := t("置顶", "Pin")
					if item.Pinned {
						pinText = t("取消置顶", "Unpin")
					}
					ui.Button(pinText).Style(s.Height(20), s.FontSize(9.5)).OnClick(func() {
						item.Pinned = !item.Pinned
						if _, err := a.channels.store.UpdateKnowledge(item); err == nil {
							reload()
						}
					})
					statusText := t("标为替代", "Supersede")
					if item.Status == channels.KnowledgeSuperseded {
						statusText = t("恢复生效", "Activate")
					}
					ui.Button(statusText).Style(s.Height(20), s.FontSize(9.5)).OnClick(func() {
						if item.Status == channels.KnowledgeSuperseded {
							item.Status = channels.KnowledgeActive
						} else {
							item.Status = channels.KnowledgeSuperseded
						}
						if _, err := a.channels.store.UpdateKnowledge(item); err == nil {
							reload()
						}
					})
					ui.Button(t("删除", "Delete")).Style(s.Height(20), s.FontSize(9.5)).OnClick(func() {
						if err := a.channels.store.DeleteKnowledge(item.ID); err == nil {
							reload()
						}
					})
				})
				ink := p.Ink
				if item.Status == channels.KnowledgeSuperseded {
					ink = p.Muted
				}
				ui.Text(item.Content).Style(s.FontSize(actionFont), s.TextColor(ink), s.Width(s.Fill), s.MaxLines(4))
			})
		}
	})
}
