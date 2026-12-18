package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// The dock follows the active topic. Keep IDs only so a refresh or removal
// never leaves the detail page pointing at an old copy of a member.
type channelDockState struct {
	collabOpen                                  bool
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
	workGoalOpen                                bool
	work                                        channels.Workspace
	artifacts                                   []channels.Artifact
	query, result                               string
}

func (a *App) channelsDock() {
	a.ensureChannelsLoaded()
	st := a.channels
	type dockKey struct {
		rev                                   uint64
		member, filter, result, routeError    string
		collab, route, rules, work, all, goal bool
		tab, edit                             int
	}
	a.channelRegion(func() dockKey {
		d := &st.dock
		return dockKey{st.revision, d.memberID, d.workNoteFilter, d.result, d.routeError, d.collabOpen, d.routeAddOpen, d.rulesOpen, d.workOpen, d.workNotesAll, d.workGoalOpen, d.workTab, d.routeEditing}
	}, a.channelsDockContent)
}
func (a *App) channelsDockContent() {
	a.ensureChannelsLoaded()
	p := a.palette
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
			ui.Text("# "+ch.Name).Style(s.FontSize(workspaceTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(ch.Name)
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
	if !detail {
		a.channelDockActions(ch, top)
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
	}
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
		a.channelDockDivider()
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
				ui.Text(t("频道成员", "Members")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				enabledCount := 0
				for _, m := range ch.Members {
					if m.Enabled {
						enabledCount++
					}
				}
				countLabel := fmt.Sprint(len(ch.Members))
				if enabledCount < len(ch.Members) {
					countLabel = fmt.Sprintf("%d/%d", enabledCount, len(ch.Members))
				}
				ui.Text(countLabel).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.Grow(1))
				a.channelDockAdd(t("添加成员", "Add member"), func() { a.openAddMemberModal(ch.ID) })
			})
			if len(ch.Members) == 0 {
				ui.Text(t("添加成员后，频道内的所有话题都能使用。", "Members are shared across all topics in this channel.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			}
			for _, m := range ch.Members {
				a.channelMemberRow(ch, top, m, false)
			}
		})
		a.channelDockDivider()
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Text(t("频道设置", "Channel settings")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
			hops := ch.EffectiveMaxAutoHops()
			summary := fmt.Sprintf(t("%s · 最多 %d 轮", "%s · up to %d hops"), channelModeLabel(ch.Collaboration.Mode), hops)
			a.channelDisclosure("sparkles", t("频道协作设置", "Channel collaboration"), summary, &st.collabOpen)
			if st.collabOpen {
				a.channelCollaborationSettings(ch)
			}
			a.channelDisclosure("lock", t("执行规则", "Execution rules"), fmt.Sprintf(t("%d 条", "%d rules"), len(ch.Policies)), &st.rulesOpen)
			if st.rulesOpen {
				a.channelPoliciesSection(ch)
			}
		})
	})
}

// channelDockActions hosts the channel/topic quick actions (lead switcher,
// new topic, relay control, resolve/reopen) directly below the dock header
// with clear visual hierarchy: quiet context selector + ghost create on row 1,
// subdued secondary relay control + prominent semantic primary action on row 2.
func (a *App) channelDockActions(ch channels.Channel, top channels.Topic) {
	p := a.palette
	ui.Column().Key("ch-dock-actions:"+top.ID).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 14), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			a.channelLeadSwitcher(ch)
			newBtn := ui.ButtonBase().Key("ch-dock-new-topic").Style(s.Height(toolButtonSize), s.Padding(0, 8), s.Radius(agentChipRadius), s.NoShrink(true)).
				Label(t("新建话题", "New topic")).Tooltip(t("新建话题", "New topic"))
			newBtn.Style(s.Hover(s.Background(hexaAlpha(p.Brand, 0.10))))
			newBtn.Children(func() {
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
					if svg := Chrome("plus"); svg != nil {
						ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(p.Brand), s.NoShrink(true))
					}
					ui.Text(t("新话题", "New")).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.Brand), s.SingleLine(true))
				})
			})
			newBtn.OnClick(func() {
				a.startNewTopicDraft(ch.ID)
			})
		})
		if isDraftTopicID(top.ID) {
			return
		}
		relayLabel, relayIcon, relayColor, relay := a.channelTopicRelayAction(ch, top)
		finishLabel, finishIcon, finishColor, finish := a.channelTopicFinishAction(top)
		relayEmphasized := relayColor != p.Muted
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			a.channelDockActionButton("ch-dock-relay", relayIcon, relayLabel, relayColor, relayEmphasized, relay)
			a.channelDockActionButton("ch-dock-finish", finishIcon, finishLabel, finishColor, true, finish)
		})
	})
}

func (a *App) channelDockActionButton(key, icon, label string, color s.Color, emphasized bool, run func()) {
	p := a.palette
	btn := ui.ButtonBase().Key(key).Style(s.Height(toolButtonSize), s.Grow(1), s.MinWidth(0), s.Padding(0, 8), s.Radius(agentChipRadius), s.Justify(s.Center), s.Align(s.Center)).Label(label).Tooltip(label)
	textColor := p.Muted
	weight := 500
	if emphasized {
		textColor = color
		weight = 600
		btn.Style(s.Background(hexaAlpha(color, 0.13)), s.BorderWidth(1), s.BorderColor(hexaAlpha(color, 0.38)))
		btn.Style(s.Hover(s.Background(hexaAlpha(color, 0.21)), s.BorderWidth(1), s.BorderColor(hexaAlpha(color, 0.52))))
	} else {
		btn.Style(s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline))
		{
			btn.Style(s.Hover(s.Background(p.Hover), s.BorderWidth(1), s.BorderColor(p.Separator)))
		}
	}
	btn.Children(func() {
		ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
			if svg := Chrome(icon); svg != nil {
				ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(color), s.NoShrink(true))
			}
			ui.Text(label).Style(s.FontSize(actionFont), s.FontWeight(s.Weight(weight)), s.TextColor(textColor), s.SingleLine(true))
		})
	})
	btn.OnClick(func() {
		if run != nil {
			run()
		}
	})
}

func (a *App) channelDockDivider() {
	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.NoShrink(true), s.Background(a.palette.Hairline))
}

func (a *App) channelDockAdd(label string, run func()) {
	p := a.palette
	btn := ui.ButtonBase().Style(s.Height(toolButtonSize), s.Padding(0, 5), s.Radius(6)).Label(label).Tooltip(label)
	btn.Style(s.Hover(s.Background(p.Hover)))
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Icon(Chrome("plus")).Style(s.Width(13), s.Height(13), s.TextColor(p.Brand))
			ui.Text(t("添加", "Add")).Style(s.FontSize(actionFont), s.TextColor(p.Brand))
		})
	})
	btn.OnClick(func() {
		run()
	})
}

func (a *App) channelDockTopic(ch channels.Channel, top channels.Topic) {
	p := a.palette
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		if isDraftTopicID(top.ID) {
			ui.Text(t("新话题", "New topic")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
			ui.Text(t("首条回复后自动生成标题和分类。", "The first reply sets the title and category.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(t("当前话题", "Current topic")).Style(s.FontSize(listItemFont), s.FontWeight(600), s.TextColor(p.Muted), s.Grow(1))
			label, tint := topicKindMeta(top.Kind, p)
			kind := ui.Row().Style(s.Height(23), s.Align(s.Center), s.Gap(4), s.Padding(0, 7), s.Radius(6), s.Background(hexaAlpha(tint, 0.12))).Label(t("话题分类", "Topic category"))
			kind.Children(func() {
				ui.Text(label).Style(s.FontSize(metaFont), s.FontWeight(500), s.TextColor(tint))
				ui.Icon(Chrome("chevron-down")).Style(s.Width(11), s.Height(11), s.TextColor(tint))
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
		})
		ui.Text(top.Title).Style(s.Width(s.Fill), s.FontSize(workspaceTitleFont), s.FontWeight(600), s.TextColor(p.Ink), s.MaxLines(2)).Tooltip(top.Title)
		if top.Description != "" {
			ui.Text(top.Description).Style(s.Width(s.Fill), s.FontSize(actionFont), s.TextColor(p.Muted), s.MaxLines(3)).Tooltip(top.Description)
		}
		a.topicVerifyRow(ch, top)
		row := ui.Row().Style(s.Width(s.Fill), s.Height(38), s.Padding(0, 9), s.Radius(9), s.Align(s.Center), s.Gap(8), s.Background(hexaAlpha(p.Brand, 0.10)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Brand, 0.30))).
			Label(t("话题工作区", "Topic workspace")).Tooltip(t("查看当前话题的汇总、事实证据、共享文件与用量", "Open digest, evidence, shared files and usage"))
		row.Style(s.Hover(s.Background(hexaAlpha(p.Brand, 0.17)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Brand, 0.48))))
		row.Children(func() {
			ui.Box().Style(s.Width(22), s.Height(22), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(hexaAlpha(p.Brand, 0.18))).Children(func() {
				ui.Icon(Chrome("channels")).Style(s.Width(13), s.Height(13), s.TextColor(p.Brand))
			})
			ui.Text(t("话题工作区", "Topic workspace")).Style(s.FontSize(listItemFont), s.FontWeight(600), s.TextColor(p.Brand), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
			ui.Text(t("汇总 · 证据 · 用量", "Digest · Evidence · Usage")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
			ui.Icon(Chrome("chevron-right")).Style(s.Width(13), s.Height(13), s.TextColor(p.Brand), s.NoShrink(true))
		})
		row.OnClick(func() {
			a.channels.dock.workOpen = true
			a.loadTopicWork(top.ID)
		})
	})
}

func (a *App) channelDisclosure(icon, label, summary string, open *bool) {
	p := a.palette
	row := ui.Row().Key("ch-dock:"+icon).Style(s.Height(36), s.Width(s.Fill), s.Gap(8), s.Padding(0, 4), s.Radius(7), s.Align(s.Center)).Label(label)
	row.Style(s.Hover(s.Background(p.Hover)))
	row.Children(func() {
		ui.Icon(Chrome(icon)).Style(s.Width(15), s.Height(15), s.TextColor(p.Muted), s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		ui.Text(summary).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.NoShrink(true))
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

// The roster and editor use the same engine artwork as the conversation.
func (a *App) memberAgentAvatar(kind string, size float32, enabled bool) {
	p := a.palette
	tile := ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size*0.28), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline))
	if !enabled {
		tile.Style(ui.LiveOpacity(0.52))
	}
	tile.Children(func() { AgentMark(kind, size*0.62, p.Ink) })
}

// Read one snapshot without opening a connection during rendering.
func (a *App) channelRemoteStatus(host string) (label, detail string, color s.Color, action string) {
	p := a.palette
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
			return t("连接失败", "Connection failed"), strings.SplitN(st.err, "\n", 2)[0], p.Red, t("重试连接", "Retry connection")
		}
	}
	return t("未连接", "Disconnected"), "", p.Faint, t("连接远程", "Connect")
}

func (a *App) channelMemberRow(ch channels.Channel, top channels.Topic, m channels.Member, detail bool) {
	p := a.palette
	rt := channels.MemberRuntime{State: channels.MemberIdle}
	if a.channels.hub != nil {
		rt = a.channels.hub.MemberStatus(ch.ID, top.ID, m.ID)
	}
	status, _ := memberStateBadge(rt.State, p)
	dot := memberStateColor(rt.State, m.Enabled, p)
	if !m.Enabled {
		status = t("已停用", "Disabled")
	}
	sub := channelMemberHost(m) + " · " + channelMemberEngine(m)
	host := strings.TrimSpace(m.Remote)
	var connection, info, action string
	if host != "" && m.Enabled {
		var color s.Color
		connection, info, color, action = a.channelRemoteStatus(host)
		if rt.State == channels.MemberIdle {
			status, dot = connection, color
		} else {
			sub += " · " + connection
		}
	}
	size := float32(34)
	row := ui.Row().Key("ch-member:"+m.ID).Style(s.Width(s.Fill), s.Padding(6, 3), s.Gap(9), s.Align(s.Center), s.Radius(8))
	if detail {
		size = 46
		sub = "@" + m.Handle
		if rt.Queued > 0 && m.Enabled {
			status = fmt.Sprintf(t("%s · 队列 %d", "%s · queued %d"), status, rt.Queued)
		}
	} else {
		row.Label(t("查看成员 ", "View member ") + m.Label()).Tooltip(strings.TrimSpace(memberRowTooltip(m, rt, p) + "\n" + connection + " " + info))
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	stackStatus := a.resolvedDockWidth() < 300 || (detail && rt.Queued > 0)
	showStatus := func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dot))
			ui.Text(status).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
		})
	}
	enabled := m.Enabled
	toggled := false
	nameInk := p.Ink
	if !m.Enabled {
		nameInk = p.Muted
	}
	row.Children(func() {
		a.memberAgentAvatar(m.AgentKind, size, m.Enabled)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text(m.Label()).Style(s.FontSize(sectionTitleFont), s.FontWeight(600), s.TextColor(nameInk), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0)).Tooltip(m.Label())
				if ch.LeadMemberID == m.ID {
					ui.Row().Style(s.Height(badgeHeight), s.Padding(0, 6), s.Radius(5), s.NoShrink(true), s.Align(s.Center), s.Background(hexaAlpha(p.Brand, 0.12))).Children(func() {
						ui.Text(t("主理", "Lead")).Style(s.FontSize(badgeFont), s.TextColor(p.Brand))
					})
				}
			})
			ui.Text(sub).Style(s.Width(s.Fill), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(metaFont), s.TextColor(p.Muted)).Tooltip(sub)
			if info != "" {
				ui.Text(info).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Width(s.Fill), s.SingleLine(true), s.Ellipsis("…")).Tooltip(info)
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
				toggled = true
				a.channelSetMemberEnabled(ch.ID, m, !m.Enabled)
			})
		}
	})
	if detail && action != "" {
		ui.Button(action).Style(s.Width(s.Fill), s.Height(toolButtonSize)).OnClick(func() {
			if a.remotePasswordPrompt(host) {
				delete(a.pwModalAsked, host)
			} else {
				a.retryRemoteConnect(host)
			}
		})
	}
	row.OnClick(func() {
		if !detail && !toggled {
			a.channels.dock.memberID = m.ID
		}
	})
}

func (a *App) channelMemberDetails(ch channels.Channel, top channels.Topic, m channels.Member) {
	p := a.palette
	a.channelMemberRow(ch, top, m, true)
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
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(t("默认主理人", "Default lead")).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.NoShrink(true))
			label := t("无（仅 @ 触发）", "None (@ only)")
			leadInk := p.Ink
			if m, ok := ch.MemberByID(ch.LeadMemberID); ok {
				label = "@" + m.Label()
				if !m.Enabled {
					label += t("（已停用）", " (disabled)")
					leadInk = p.Muted
				}
			}
			btn := ui.Row().Style(s.Height(24), s.Grow(1), s.MinWidth(0), s.Padding(0, 6), s.Gap(4), s.Align(s.Center), s.Radius(6), s.Background(p.Surface)).Label(t("切换主理人", "Change lead")).Tooltip(label)
			btn.Children(func() {
				ui.Text(label).Style(s.FontSize(actionFont), s.TextColor(leadInk), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				ui.Icon(Chrome("chevron-down")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted), s.NoShrink(true))
			})
			a.channelLeadMenu(btn, ch)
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
