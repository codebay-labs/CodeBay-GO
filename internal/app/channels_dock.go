package app

import (
	"fmt"
	"strings"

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

func (a *App) channelsDock(c *ui.Context) {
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
	ui.Row(c).FillWidth().Height(topBarHeight).Padding(0, 10).AlignItems(ui.Center).Gap(6).Children(func() {
		switch {
		case !ok:
			ui.Text(c, t("频道详情", "Channel details")).FontSize(13).Bold().TextColor(p.Ink).Grow(1)
		case st.workOpen:
			a.headerButton(c, "chevron-left", t("返回频道", "Back to channel"), false, func() { st.workOpen = false })
			ui.Text(c, t("话题工作区", "Topic workspace")).FontSize(13).Bold().TextColor(p.Ink).Grow(1)
		case detail:
			a.headerButton(c, "chevron-left", t("返回频道", "Back to channel"), false, func() { st.memberID = "" })
			ui.Text(c, t("成员详情", "Member details")).FontSize(13).Bold().TextColor(p.Ink).Grow(1)
			if member.Enabled {
				label := t("发消息", "Message")
				a.headerButton(c, "channels", label, false, func() {
					a.addChannelDraftMention(top.ID, member.ID)
					st.memberID = ""
				}).Tooltip(label)
			}
		default:
			ui.Text(c, "# "+ch.Name).FontSize(workspaceTitleFont).Bold().TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(ch.Name)
			a.headerButton(c, "ellipsis", t("频道操作", "Channel actions"), false, nil).PopoverMenuButton(func(m *ui.Menu) {
				m.Item(t("所属项目：", "Project: ") + ch.ProjectKey).Disabled(true)
				m.Separator()
				if m.Item(t("编辑频道", "Edit channel")).Chosen() {
					a.openEditChannelModal(ch)
				}
				if m.Item(t("删除频道…", "Delete channel…")).Chosen() {
					a.channels.confirmDeleteID = ch.ID
					a.channels.confirmDeleteName = ch.Name
				}
			})
		}
		a.dockCloseButton(c)
	})
	if !ok {
		ui.Text(c, t("选择或创建一个频道后，在这里管理话题与共享成员。", "Select or create a channel to manage topics and shared members.")).FontSize(actionFont).TextColor(p.Muted).Padding(8, 14)
		return
	}
	if st.workOpen {
		ui.Column(c).FillWidth().Shrink(0).Gap(0).Children(func() {
			a.channelWorkspaceTabs(c)
			ui.Box(c).FillWidth().Height(1).Shrink(0).Background(p.Separator)
		})
		ui.Scroll(c.Key(fmt.Sprintf("ch-dock-work:%s:%d", top.ID, st.workTab))).Grow(1).MinHeight(0).FillWidth().Padding(12, 14, 14, 14).Gap(12).Children(func() {
			a.channelWorkspace(c, top)
		})
		return
	}
	ui.Box(c).FillWidth().Height(1).Shrink(0).Background(p.Hairline)
	if !detail {
		a.channelDockActions(c, ch, top)
		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(p.Hairline)
	}
	ui.Scroll(c.Key(fmt.Sprintf("ch-dock:%s:%s:%t", top.ID, st.memberID, st.workOpen))).Grow(1).MinHeight(0).FillWidth().Padding(10, 14, 12, 14).Gap(10).Children(func() {
		if detail {
			a.channelMemberDetails(c, ch, top, member)
			return
		}
		a.channelDockTopic(c, ch, top)
		a.channelDockDivider(c)
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("频道成员", "Members")).FontSize(sectionTitleFont).Bold().TextColor(p.Ink)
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
				ui.Text(c, countLabel).FontSize(actionFont).TextColor(p.Muted).Grow(1)
				a.channelDockAdd(c, t("添加成员", "Add member"), func() { a.openAddMemberModal(ch.ID) })
			})
			if len(ch.Members) == 0 {
				ui.Text(c, t("添加成员后，频道内的所有话题都能使用。", "Members are shared across all topics in this channel.")).FontSize(metaFont).TextColor(p.Muted)
			}
			for _, m := range ch.Members {
				a.channelMemberRow(c, ch, top, m, false)
			}
		})
		a.channelDockDivider(c)
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, t("频道设置", "Channel settings")).FontSize(sectionTitleFont).Bold().TextColor(p.Ink)
			hops := ch.EffectiveMaxAutoHops()
			summary := fmt.Sprintf(t("%s · 最多 %d 轮", "%s · up to %d hops"), channelModeLabel(ch.Collaboration.Mode), hops)
			a.channelDisclosure(c, "sparkles", t("频道协作设置", "Channel collaboration"), summary, &st.collabOpen)
			if st.collabOpen {
				a.channelCollaborationSettings(c, ch)
			}
			a.channelDisclosure(c, "lock", t("执行规则", "Execution rules"), fmt.Sprintf(t("%d 条", "%d rules"), len(ch.Policies)), &st.rulesOpen)
			if st.rulesOpen {
				a.channelPoliciesSection(c, ch)
			}
		})
	})
}

// channelDockActions hosts the channel/topic quick actions (lead switcher,
// new topic, relay control, resolve/reopen) directly below the dock header
// with clear visual hierarchy: quiet context selector + ghost create on row 1,
// subdued secondary relay control + prominent semantic primary action on row 2.
func (a *App) channelDockActions(c *ui.Context, ch channels.Channel, top channels.Topic) {
	p := a.palette
	ui.Column(c.Key("ch-dock-actions:"+top.ID)).FillWidth().Shrink(0).Padding(8, 14).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			a.channelLeadSwitcher(c, ch)
			newBtn := ui.ButtonBase(c.Key("ch-dock-new-topic")).Height(toolButtonSize).Padding(0, 8).Radius(agentChipRadius).Shrink(0).
				Label(t("新建话题", "New topic")).Tooltip(t("新建话题", "New topic"))
			if newBtn.Hovered() {
				newBtn.Background(hexaAlpha(p.Brand, 0.10))
			}
			newBtn.Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					if svg := Chrome("plus"); svg != nil {
						ui.Icon(c, svg).Size(13, 13).TextColor(p.Brand).Shrink(0)
					}
					ui.Text(c, t("新话题", "New")).FontSize(actionFont).FontWeight(500).TextColor(p.Brand).SingleLine()
				})
			})
			if newBtn.Clicked() {
				a.startNewTopicDraft(ch.ID)
			}
		})
		if isDraftTopicID(top.ID) {
			return
		}
		relayLabel, relayIcon, relayColor, relay := a.channelTopicRelayAction(ch, top)
		finishLabel, finishIcon, finishColor, finish := a.channelTopicFinishAction(top)
		relayEmphasized := relayColor != p.Muted
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			a.channelDockActionButton(c, "ch-dock-relay", relayIcon, relayLabel, relayColor, relayEmphasized, relay)
			a.channelDockActionButton(c, "ch-dock-finish", finishIcon, finishLabel, finishColor, true, finish)
		})
	})
}

func (a *App) channelDockActionButton(c *ui.Context, key, icon, label string, color ui.Color, emphasized bool, run func()) {
	p := a.palette
	btn := ui.ButtonBase(c.Key(key)).Height(toolButtonSize).Grow(1).MinWidth(0).Padding(0, 8).Radius(agentChipRadius).
		Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
	textColor := p.Muted
	weight := 500
	if emphasized {
		textColor = color
		weight = 600
		btn.Background(hexaAlpha(color, 0.13)).Border(1, hexaAlpha(color, 0.38))
		if btn.Hovered() {
			btn.Background(hexaAlpha(color, 0.21)).Border(1, hexaAlpha(color, 0.52))
		}
	} else {
		btn.Background(p.Surface).Border(1, p.Hairline)
		if btn.Hovered() {
			btn.Background(p.Hover).Border(1, p.Separator)
			textColor = p.Ink
		}
	}
	btn.Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			if svg := Chrome(icon); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(color).Shrink(0)
			}
			ui.Text(c, label).FontSize(actionFont).FontWeight(weight).TextColor(textColor).SingleLine()
		})
	})
	if btn.Clicked() && run != nil {
		run()
	}
}

func (a *App) channelDockDivider(c *ui.Context) {
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(a.palette.Hairline)
}

func (a *App) channelDockAdd(c *ui.Context, label string, run func()) {
	p := a.palette
	btn := ui.ButtonBase(c).Height(toolButtonSize).Padding(0, 5).Radius(6).Label(label).Tooltip(label)
	if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
			ui.Icon(c, Chrome("plus")).Size(13, 13).TextColor(p.Brand)
			ui.Text(c, t("添加", "Add")).FontSize(actionFont).TextColor(p.Brand)
		})
	})
	if btn.Clicked() {
		run()
	}
}

func (a *App) channelDockTopic(c *ui.Context, ch channels.Channel, top channels.Topic) {
	p := a.palette
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		if isDraftTopicID(top.ID) {
			ui.Text(c, t("新话题", "New topic")).FontSize(sectionTitleFont).Bold().TextColor(p.Ink)
			ui.Text(c, t("首条回复后自动生成标题和分类。", "The first reply sets the title and category.")).FontSize(metaFont).TextColor(p.Muted)
			return
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, t("当前话题", "Current topic")).FontSize(listItemFont).FontWeight(600).TextColor(p.Muted).Grow(1)
			label, tint := topicKindMeta(top.Kind, p)
			kind := ui.Row(c).Height(23).AlignItems(ui.Center).Gap(4).Padding(0, 7).Radius(6).Background(hexaAlpha(tint, 0.12)).Label(t("话题分类", "Topic category"))
			kind.Children(func() {
				ui.Text(c, label).FontSize(metaFont).FontWeight(500).TextColor(tint)
				ui.Icon(c, Chrome("chevron-down")).Size(11, 11).TextColor(tint)
			})
			kind.PopoverMenuButton(func(menu *ui.Menu) {
				for _, k := range []channels.TopicKind{channels.TopicFeature, channels.TopicBug, channels.TopicInvestigate, channels.TopicGeneral} {
					name, _ := topicKindMeta(k, p)
					if menu.Item(name).Checked(k == top.Kind).Chosen() && k != top.Kind {
						top.Kind = k
						a.saveTopicQuickUpdate(top)
					}
				}
			})
		})
		ui.Text(c, top.Title).FillWidth().FontSize(workspaceTitleFont).FontWeight(600).TextColor(p.Ink).MaxLines(2).Tooltip(top.Title)
		if top.Description != "" {
			ui.Text(c, top.Description).FillWidth().FontSize(actionFont).TextColor(p.Muted).MaxLines(3).Tooltip(top.Description)
		}
		a.topicVerifyRow(c, ch, top)
		row := ui.Row(c).FillWidth().Height(38).Padding(0, 9).Radius(9).AlignItems(ui.Center).Gap(8).
			Background(hexaAlpha(p.Brand, 0.10)).Border(1, hexaAlpha(p.Brand, 0.30)).
			Label(t("话题工作区", "Topic workspace")).Tooltip(t("查看当前话题的汇总、事实证据、共享文件与用量", "Open digest, evidence, shared files and usage"))
		if row.Hovered() {
			row.Background(hexaAlpha(p.Brand, 0.17)).Border(1, hexaAlpha(p.Brand, 0.48))
		}
		row.Children(func() {
			ui.Box(c).Size(22, 22).Radius(6).Center().Shrink(0).Background(hexaAlpha(p.Brand, 0.18)).Children(func() {
				ui.Icon(c, Chrome("channels")).Size(13, 13).TextColor(p.Brand)
			})
			ui.Text(c, t("话题工作区", "Topic workspace")).FontSize(listItemFont).FontWeight(600).TextColor(p.Brand).Grow(1).MinWidth(0).SingleLine()
			ui.Text(c, t("汇总 · 证据 · 用量", "Digest · Evidence · Usage")).FontSize(metaFont).TextColor(p.Muted).Shrink(0)
			ui.Icon(c, Chrome("chevron-right")).Size(13, 13).TextColor(p.Brand).Shrink(0)
		})
		if row.Clicked() {
			a.channels.dock.workOpen = true
			a.loadTopicWork(top.ID)
		}
	})
}

func (a *App) channelDisclosure(c *ui.Context, icon, label, summary string, open *bool) {
	p := a.palette
	row := ui.Row(c.Key("ch-dock:"+icon)).Height(36).FillWidth().Gap(8).Padding(0, 4).Radius(7).AlignItems(ui.Center).Label(label)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Icon(c, Chrome(icon)).Size(15, 15).TextColor(p.Muted).Shrink(0)
		ui.Text(c, label).FontSize(listItemFont).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		ui.Text(c, summary).FontSize(actionFont).TextColor(p.Muted).Shrink(0)
		chevron := "chevron-right"
		if *open {
			chevron = "chevron-down"
		}
		ui.Icon(c, Chrome(chevron)).Size(13, 13).TextColor(p.Muted).Shrink(0)
	})
	if row.Clicked() {
		*open = !*open
	}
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
func (a *App) memberAgentAvatar(c *ui.Context, kind string, size float32, enabled bool) {
	p := a.palette
	tile := ui.Box(c).Size(size, size).Radius(size*0.28).Shrink(0).Center().Background(p.Raised).Border(1, p.Hairline)
	if !enabled {
		tile.Opacity(0.52)
	}
	tile.Children(func() { AgentMark(c, kind, size*0.62, p.Ink) })
}

// Read one snapshot without opening a connection during rendering.
func (a *App) channelRemoteStatus(host string) (label, detail string, color ui.Color, action string) {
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

func (a *App) channelMemberRow(c *ui.Context, ch channels.Channel, top channels.Topic, m channels.Member, detail bool) {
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
		var color ui.Color
		connection, info, color, action = a.channelRemoteStatus(host)
		if rt.State == channels.MemberIdle {
			status, dot = connection, color
		} else {
			sub += " · " + connection
		}
	}
	size := float32(34)
	row := ui.Row(c.Key("ch-member:"+m.ID)).FillWidth().Padding(6, 3).Gap(9).AlignItems(ui.Center).Radius(8)
	if detail {
		size = 46
		sub = "@" + m.Handle
		if rt.Queued > 0 && m.Enabled {
			status = fmt.Sprintf(t("%s · 队列 %d", "%s · queued %d"), status, rt.Queued)
		}
	} else {
		row.Label(t("查看成员 ", "View member ") + m.Label()).Tooltip(strings.TrimSpace(memberRowTooltip(m, rt, p) + "\n" + connection + " " + info))
		if row.Hovered() {
			row.Background(p.Hover)
		}
	}
	stackStatus := a.resolvedDockWidth() < 300 || (detail && rt.Queued > 0)
	showStatus := func() {
		ui.Row(c).AlignItems(ui.Center).Gap(5).Shrink(0).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(dot)
			ui.Text(c, status).FontSize(metaFont).TextColor(p.Muted)
		})
	}
	enabled := m.Enabled
	toggled := false
	nameInk := p.Ink
	if !m.Enabled {
		nameInk = p.Muted
	}
	row.Children(func() {
		a.memberAgentAvatar(c, m.AgentKind, size, m.Enabled)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).AlignItems(ui.Center).FillWidth().Gap(6).Children(func() {
				ui.Text(c, m.Label()).FontSize(sectionTitleFont).FontWeight(600).TextColor(nameInk).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(m.Label())
				if ch.LeadMemberID == m.ID {
					ui.Row(c).Height(badgeHeight).Padding(0, 6).Radius(5).Shrink(0).AlignItems(ui.Center).Background(hexaAlpha(p.Brand, 0.12)).Children(func() {
						ui.Text(c, t("主理", "Lead")).FontSize(badgeFont).TextColor(p.Brand)
					})
				}
			})
			ui.Text(c, sub).FillWidth().SingleLine().Ellipsis("…").FontSize(metaFont).TextColor(p.Muted).Tooltip(sub)
			if info != "" {
				ui.Text(c, info).FontSize(metaFont).TextColor(p.Muted).FillWidth().SingleLine().Ellipsis("…").Tooltip(info)
			}
			if stackStatus {
				showStatus()
			}
		})
		if !stackStatus {
			showStatus()
		}
		if !detail {
			sw := a.switchControl(c.Key("ch-mem-sw:"+m.ID), &enabled).
				Label(t("切换成员启用状态 ", "Toggle member ") + m.Label()).
				Tooltip(t("开启或关闭该成员；关闭后不会被 @ 或分派任务", "Enable or disable member; disabled members won't be @mentioned or assigned tasks"))
			if sw.Changed() {
				toggled = true
				a.channelSetMemberEnabled(ch.ID, m, enabled)
			}
		}
	})
	if detail && action != "" && ui.Button(c, action).FillWidth().Height(toolButtonSize).Clicked() {
		if a.remotePasswordPrompt(host) {
			delete(a.pwModalAsked, host)
		} else {
			a.retryRemoteConnect(host)
		}
	}
	if !detail && !toggled && row.Clicked() {
		a.channels.dock.memberID = m.ID
	}
}

func (a *App) channelMemberDetails(c *ui.Context, ch channels.Channel, top channels.Topic, m channels.Member) {
	p := a.palette
	a.channelMemberRow(c, ch, top, m, true)
	ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
		if ui.PrimaryButton(c, t("编辑成员", "Edit member")).Height(toolButtonSize).Grow(1).FontSize(actionFont).Clicked() {
			a.openEditMemberModal(m)
		}
		lead := ch.LeadMemberID == m.ID
		label := t("设为主理", "Make lead")
		if lead {
			label = t("取消主理", "Clear lead")
		}
		if ui.Button(c, label).Height(toolButtonSize).Grow(1).FontSize(actionFont).Disabled(!m.Enabled && !lead).Clicked() {
			if lead {
				ch.LeadMemberID = ""
			} else {
				ch.LeadMemberID = m.ID
			}
			a.saveChannelQuickUpdate(ch)
		}
	})
	a.channelDockDivider(c)
	enabled := m.Enabled
	ui.Row(c.Key("ch-mem-detail-sw-row:" + m.ID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, t("启用成员", "Enabled")).FontSize(actionFont).FontWeight(500).TextColor(p.Ink)
			ui.Text(c, t("关闭后不会再被 @ 或分派任务，相关任务会分给其他可用成员", "When off, won't be @mentioned or assigned tasks; work routes to other active members")).
				FontSize(metaFont).TextColor(p.Muted).FillWidth()
		})
		if a.switchControl(c.Key("ch-mem-detail-sw:"+m.ID), &enabled).Label(t("启用成员", "Toggle member enabled")).Changed() {
			a.channelSetMemberEnabled(ch.ID, m, enabled)
		}
	})
	a.channelDockDivider(c)
	ui.Text(c, t("工作环境", "Environment")).FontSize(sectionTitleFont).Bold().TextColor(p.Ink)
	field := func(label, value string) {
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Text(c, label).FontSize(actionFont).TextColor(p.Muted).Shrink(0)
			ui.Text(c, value).FontSize(actionFont).TextColor(p.Ink).Grow(1).MinWidth(0).TextAlign(ui.End).MaxLines(3).Tooltip(value)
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
	a.channelDockDivider(c)
	ui.Text(c, t("适用规则", "Applicable rules")).FontSize(sectionTitleFont).Bold().TextColor(p.Ink)
	rules := memberPolicies(ch, m)
	if len(rules) == 0 {
		ui.Text(c, t("没有适用的执行规则。", "No rules apply.")).FontSize(actionFont).TextColor(p.Muted)
	}
	for _, rule := range rules {
		a.channelPolicyRow(c, ch, rule, false)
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

func (a *App) channelCollaborationSettings(c *ui.Context, ch channels.Channel) {
	p := a.palette
	resolved := a.fillSkillNotes(ch)
	pref := &ch.Collaboration
	hops := ch.EffectiveMaxAutoHops()
	ui.Column(c).FillWidth().Gap(2).Padding(6, 10).Radius(8).Background(p.DrawerWell).Children(func() {
		pick := func(label, value string, menu func(*ui.Menu)) {
			row := ui.Row(c.Key("collab:" + label)).Label(label).Tooltip(value).FillWidth().AlignItems(ui.Center).Gap(6)
			row.Children(func() {
				ui.Text(c, label).FontSize(actionFont).TextColor(p.Muted).Shrink(0)
				btn := ui.Row(c).Height(24).Padding(0, 6).Grow(1).MinWidth(0).Radius(6).Background(p.Surface).AlignItems(ui.Center)
				btn.Children(func() {
					ui.Text(c, value).FontSize(actionFont).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Icon(c, Chrome("chevron-down")).Size(12, 12).TextColor(p.Muted)
				})
			})
			row.PopoverMenuButton(menu)
		}
		heading := func(label string) { ui.Text(c, label).FontSize(metaFont).FontWeight(600).TextColor(p.Ink) }
		heading(t("基础设置", "General"))
		pick(t("协作模式", "Collaboration mode"), channelModeLabel(pref.Mode), func(menu *ui.Menu) {
			for _, mode := range []string{"normal", "once", "direct"} {
				if menu.Item(channelModeLabel(mode)).Checked(mode == ch.RelayMode("")).Chosen() {
					pref.Mode = mode
					a.saveChannelQuickUpdate(ch)
				}
			}
		})
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("默认主理人", "Default lead")).FontSize(actionFont).TextColor(p.Muted).Shrink(0)
			label := t("无（仅 @ 触发）", "None (@ only)")
			leadInk := p.Ink
			if m, ok := ch.MemberByID(ch.LeadMemberID); ok {
				label = "@" + m.Label()
				if !m.Enabled {
					label += t("（已停用）", " (disabled)")
					leadInk = p.Muted
				}
			}
			btn := ui.Row(c).Height(24).Grow(1).MinWidth(0).Padding(0, 6).Gap(4).AlignItems(ui.Center).Radius(6).Background(p.Surface).Label(t("切换主理人", "Change lead")).Tooltip(label)
			btn.Children(func() {
				ui.Text(c, label).FontSize(actionFont).TextColor(leadInk).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Icon(c, Chrome("chevron-down")).Size(12, 12).TextColor(p.Muted).Shrink(0)
			})
			a.channelLeadMenu(btn, ch)
		})
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("自动接力上限", "Auto-relay limit")).FontSize(actionFont).TextColor(p.Muted).Grow(1)
			stepBtn := func(key, glyph, label string, disabled bool) bool {
				btn := ui.ButtonBase(c.Key(key)).Size(24, 24).Radius(6).Center().Shrink(0).
					Background(p.Surface).Border(1, p.Hairline).Label(label).Tooltip(label)
				if disabled {
					btn.Opacity(0.4)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					ui.Text(c, glyph).FontSize(13).FontWeight(600).TextColor(p.Ink)
				})
				return !disabled && btn.Clicked()
			}
			if stepBtn("hops-dec", "−", t("减少一轮", "Decrease limit"), hops <= 1) && hops > 1 {
				ch.MaxAutoHops = hops - 1
				a.saveChannelQuickUpdate(ch)
			}
			ui.Text(c, fmt.Sprintf(t("%d 轮", "%d"), hops)).Width(34).TextAlign(ui.Center).FontSize(actionFont).FontWeight(500).TextColor(p.Ink)
			if stepBtn("hops-inc", "+", t("增加一轮", "Increase limit"), hops >= channels.MaxAutoHopsLimit) && hops < channels.MaxAutoHopsLimit {
				ch.MaxAutoHops = hops + 1
				a.saveChannelQuickUpdate(ch)
			}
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
			a.channelDockDivider(c)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, t("任务分派", "Task routing")).FontSize(metaFont).FontWeight(600).TextColor(p.Ink).Grow(1)
				addBtn := ui.ButtonBase(c.Key("collab-route-add")).Height(20).Padding(0, 6).Radius(5).Label(t("添加任务类型", "Add task type"))
				if addBtn.Hovered() {
					addBtn.Background(p.Hover)
				}
				addBtn.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(3).Children(func() {
						ui.Icon(c, Chrome("plus")).Size(11, 11).TextColor(p.Brand)
						ui.Text(c, t("添加类型", "Add")).FontSize(metaFont).TextColor(p.Brand)
					})
				})
				if addBtn.Clicked() {
					dockSt.routeAddOpen = !dockSt.routeAddOpen
					dockSt.routeAddName, dockSt.routeKeywords, dockSt.routeDescription, dockSt.routeError = "", "", "", ""
					dockSt.routeEditing = 0
				}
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
				ui.Column(c.Key("collab-route-form")).FillWidth().Gap(5).Padding(7).Background(p.Raised).Radius(7).Children(func() {
					ui.TextInput(c, &dockSt.routeAddName).FillWidth().Label(t("任务名称", "Task name")).Placeholder(t("任务名称，如数据分析", "Task name, e.g. Data analysis"))
					ui.TextInput(c, &dockSt.routeDescription).FillWidth().Label(t("任务描述", "Task description")).Placeholder(t("描述工作范围（可选）", "Optional description"))
					ui.TextInput(c, &dockSt.routeKeywords).FillWidth().Label(t("匹配关键词", "Keywords")).Placeholder(t("关键词，用逗号分隔", "Comma-separated keywords"))
					ui.Text(c, t("未点名时按命中关键词数分派，并列或无匹配时交给主理人。", "Without mentions, most keyword matches wins. Ties and misses go to the lead.")).FontSize(metaFont).FillWidth().TextColor(p.Muted)
					if dockSt.routeError != "" {
						ui.Text(c, dockSt.routeError).FontSize(metaFont).TextColor(p.Red).FillWidth()
					}
					ui.Row(c).FillWidth().Gap(5).Children(func() {
						if ui.Button(c, t("取消", "Cancel")).Height(24).Grow(1).Clicked() {
							dockSt.routeAddOpen = false
						}
						if ui.PrimaryButton(c, t("保存类型", "Save type")).Height(24).Grow(1).Clicked() {
							commitRoute()
						}
					})
				})
			}
			if len(routes) == 0 {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, t("未设置固定分工，按职责自动分派", "No fixed routes; auto-routed by role")).FontSize(metaFont).TextColor(p.Muted).Grow(1)
					if ui.Button(c, t("恢复默认", "Reset")).Height(20).FontSize(metaFont).Clicked() {
						pref.Routes = nil
						pref.RoutesCustomized = false
						a.saveChannelQuickUpdate(ch)
					}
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
				ui.Row(c.Key(fmt.Sprintf("collab-route:%d:%s", i, r.Name))).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
					pickerRow := ui.Row(c).Label(r.Name).Tooltip(value).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6)
					pickerRow.Children(func() {
						ui.Text(c, r.Name).FontSize(actionFont).TextColor(p.Muted).Shrink(0).MaxWidth(76).SingleLine().Ellipsis("…").Tooltip(r.Name)
						btn := ui.Row(c).Height(24).Padding(0, 6).Grow(1).MinWidth(0).Radius(6).Background(p.Surface).AlignItems(ui.Center)
						btn.Children(func() {
							ui.Text(c, value).FontSize(actionFont).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Icon(c, Chrome("chevron-down")).Size(12, 12).TextColor(p.Muted)
						})
					})
					pickerRow.PopoverMenuButton(func(menu *ui.Menu) {
						if menu.Item(auto).Checked(r.MemberID == "").Chosen() {
							next := append([]channels.TaskRoute(nil), routes...)
							next[i].MemberID = ""
							saveRoutes(next)
						}
						for _, m := range ch.Members {
							if !m.Enabled || (builtin && !ch.SupportsDuty(m, role)) {
								continue
							}
							if menu.Item("@" + m.Label()).Checked(r.MemberID == m.ID).Chosen() {
								next := append([]channels.TaskRoute(nil), routes...)
								next[i].MemberID = m.ID
								saveRoutes(next)
							}
						}
					})
					edit := ui.ButtonBase(c.Key(fmt.Sprintf("route-edit:%d", i))).Size(20, 20).Center().Radius(5).Label(t("编辑任务类型 ", "Edit task type ") + r.Name).Tooltip(t("编辑名称、描述和关键词", "Edit name, description and keywords"))
					if edit.Hovered() {
						edit.Background(p.Hover)
					}
					edit.Children(func() { ui.Icon(c, Chrome("pencil")).Size(12, 12).TextColor(p.Muted) })
					if edit.Clicked() {
						dockSt.routeEditing = i + 1
						dockSt.routeAddOpen = true
						dockSt.routeAddName = r.Name
						dockSt.routeKeywords = strings.Join(r.Keywords, ", ")
						dockSt.routeDescription = r.Description
						dockSt.routeError = ""
					}
					rmBtn := ui.ButtonBase(c.Key(fmt.Sprintf("collab-route-rm:%d", i))).Size(20, 20).Radius(5).Center().Shrink(0).
						Label(t("移除任务类型 ", "Remove task type ") + r.Name).Tooltip(t("移除", "Remove"))
					if rmBtn.Hovered() {
						rmBtn.Background(p.Hover)
					}
					rmBtn.Children(func() {
						ui.Icon(c, Chrome("x")).Size(10, 10).TextColor(p.Faint)
					})
					if rmBtn.Clicked() {
						dockSt.routeAddOpen = false
						next := append([]channels.TaskRoute(nil), routes[:i]...)
						next = append(next, routes[i+1:]...)
						saveRoutes(next)
					}
				})
			}
		}
		a.channelDockDivider(c)
		toggleRow := func(key, label string, disabled *bool) {
			enabled := !*disabled
			row := ui.Row(c.Key("collab-sw:" + key)).Height(20).FillWidth().AlignItems(ui.Center).Gap(6)
			row.Children(func() {
				ui.Text(c, label).FontSize(metaFont).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if a.switchControl(c, &enabled).Label(t("切换", "Toggle ") + label).Changed() {
					*disabled = !enabled
					a.saveChannelQuickUpdate(ch)
				}
			})
		}
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			heading(t("数据共享", "Data sharing"))
			ui.Text(c, t("关闭后下轮重建会话", "New session on restriction")).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TextAlign(ui.End).FontSize(metaFont).TextColor(p.Muted).Tooltip(t("本地记录保留，已发送内容无法撤回。关闭后会在下一轮重新建立成员会话。", "Stored records remain. Delivered content cannot be recalled. Restrictions start a fresh session next turn."))
		})
		toggleRow("chat", t("共享聊天记录", "Shared chat history"), &pref.DisableSharedChat)
		toggleRow("workspace", t("共享工作区", "Shared workspace"), &pref.DisableSharedWorkspace)
		toggleRow("files", t("共享文件", "Shared files"), &pref.DisableSharedFiles)
		a.channelDockDivider(c)
		heading(t("协作行为", "Behavior"))
		toggleRow("dup", t("重复工作检测", "Duplicate detection"), &pref.DisableDuplicateDetect)
		toggleRow("inc", t("增量汇报", "Incremental reporting"), &pref.DisableIncrementalReport)
		toggleRow("pause", t("等待决策暂停", "Pause on decisions"), &pref.DisableDecisionPause)
		a.channelDockDivider(c)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, t("高级设置", "Advanced")).FontSize(metaFont).FontWeight(600).TextColor(p.Ink).Grow(1)
			if ui.Button(c, t("编辑频道约定", "Edit channel instructions")).Height(24).Clicked() {
				a.openEditChannelModal(ch)
			}
		})
		if pref.Instructions != "" {
			ui.Text(c, pref.Instructions).FillWidth().MaxLines(3).FontSize(metaFont).TextColor(p.Ink).Tooltip(pref.Instructions)
		}

	})
}
