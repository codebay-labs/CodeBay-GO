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
	topicID, memberID    string
	relayOpen, rulesOpen bool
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
	ui.Row(c).FillWidth().Height(dockRowHeight).Padding(0, 10).AlignItems(ui.Center).Gap(6).Children(func() {
		switch {
		case !ok:
			ui.Text(c, t("频道详情", "Channel details")).FontSize(13).Bold().TextColor(p.Ink).Grow(1)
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
			ui.Text(c, "# "+ch.Name).FontSize(13.5).Bold().TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(ch.Name)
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
		ui.Text(c, t("选择或创建一个频道后，在这里管理话题与共享成员。", "Select or create a channel to manage topics and shared members.")).FontSize(11.5).TextColor(p.Muted)
		return
	}
	ui.Scroll(c.Key("ch-dock:"+top.ID+":"+st.memberID)).Grow(1).MinHeight(0).FillWidth().Padding(0, 14, 12, 6).Gap(14).Children(func() {
		a.channelDockDivider(c)
		if detail {
			a.channelMemberDetails(c, ch, top, member)
			return
		}
		a.channelDockTopic(c, ch, top)
		a.channelDockDivider(c)
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("频道成员", "Members")).FontSize(12.5).Bold().TextColor(p.Ink)
				ui.Text(c, fmt.Sprint(len(ch.Members))).FontSize(11.5).TextColor(p.Muted).Grow(1)
				a.channelDockAdd(c, t("添加成员", "Add member"), func() { a.openAddMemberModal(ch.ID) })
			})
			if len(ch.Members) == 0 {
				ui.Text(c, t("添加成员后，频道内的所有话题都能使用。", "Members are shared across all topics in this channel.")).FontSize(11).TextColor(p.Muted)
			}
			for _, m := range ch.Members {
				a.channelMemberRow(c, ch, top, m, false)
			}
		})
		a.channelDockDivider(c)
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			ui.Text(c, t("频道设置", "Channel settings")).FontSize(12.5).Bold().TextColor(p.Ink)
			hops := ch.EffectiveMaxAutoHops()
			a.channelDisclosure(c, "refresh", t("自动接力", "Auto-relay"), fmt.Sprintf(t("最多 %d 轮", "Up to %d hops"), hops), &st.relayOpen)
			if st.relayOpen {
				a.channelRelaySettings(c, ch, hops)
			}
			a.channelDisclosure(c, "lock", t("执行规则", "Execution rules"), fmt.Sprintf(t("%d 条", "%d rules"), len(ch.Policies)), &st.rulesOpen)
			if st.rulesOpen {
				a.channelPoliciesSection(c, ch)
			}
		})
	})
}

func (a *App) channelDockDivider(c *ui.Context) {
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(a.palette.Hairline)
}

func (a *App) channelDockAdd(c *ui.Context, label string, run func()) {
	p := a.palette
	btn := ui.ButtonBase(c).Height(26).Padding(0, 5).Radius(6).Label(label).Tooltip(label)
	if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
			ui.Icon(c, Chrome("plus")).Size(13, 13).TextColor(p.Brand)
			ui.Text(c, t("添加", "Add")).FontSize(11.5).TextColor(p.Brand)
		})
	})
	if btn.Clicked() {
		run()
	}
}

func (a *App) channelDockTopic(c *ui.Context, ch channels.Channel, top channels.Topic) {
	p := a.palette
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		if isDraftTopicID(top.ID) {
			ui.Text(c, t("新话题", "New topic")).FontSize(12.5).Bold().TextColor(p.Ink)
			ui.Text(c, t("首条回复后自动生成标题和分类。", "The first reply sets the title and category.")).FontSize(11).TextColor(p.Muted)
			return
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, t("当前话题", "Current topic")).FontSize(12).FontWeight(600).TextColor(p.Muted).Grow(1)
			label, tint := topicKindMeta(top.Kind, p)
			kind := ui.Row(c).Height(23).AlignItems(ui.Center).Gap(4).Padding(0, 7).Radius(6).Background(hexaAlpha(tint, 0.12)).Label(t("话题分类", "Topic category"))
			kind.Children(func() {
				ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(tint)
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
		ui.Text(c, top.Title).FillWidth().FontSize(13.5).FontWeight(600).TextColor(p.Ink).MaxLines(2).Tooltip(top.Title)
		if top.Description != "" {
			ui.Text(c, top.Description).FillWidth().FontSize(11.5).TextColor(p.Muted).MaxLines(3).Tooltip(top.Description)
		}
		a.topicVerifyRow(c, ch, top)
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
		ui.Text(c, label).FontSize(12).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		ui.Text(c, summary).FontSize(11.5).TextColor(p.Muted).Shrink(0)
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

func (a *App) channelRelaySettings(c *ui.Context, ch channels.Channel, hops int) {
	p := a.palette
	ui.Column(c).FillWidth().Padding(9, 10).Gap(10).Radius(8).Background(p.DrawerWell).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("默认主理人", "Default lead")).FontSize(11.5).TextColor(p.Muted).Shrink(0)
			label := t("无（仅 @ 触发）", "None (@ only)")
			if m, ok := ch.MemberByID(ch.LeadMemberID); ok {
				label = "@" + m.Label()
			}
			btn := ui.Row(c).Height(26).Grow(1).MinWidth(0).Padding(0, 6).Gap(4).AlignItems(ui.Center).Radius(6).Background(p.Surface).Label(t("切换主理人", "Change lead")).Tooltip(label)
			btn.Children(func() {
				ui.Text(c, label).FontSize(11.5).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Icon(c, Chrome("chevron-down")).Size(12, 12).TextColor(p.Muted).Shrink(0)
			})
			a.channelLeadMenu(btn, ch)
		})
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("轮次上限", "Hop limit")).FontSize(11.5).TextColor(p.Muted).Grow(1)
			if ui.Button(c, "−").Label(t("减少一轮", "Decrease limit")).Disabled(hops <= 1).Width(28).Height(26).Clicked() && hops > 1 {
				ch.MaxAutoHops = hops - 1
				a.saveChannelQuickUpdate(ch)
			}
			ui.Text(c, fmt.Sprint(hops)).Width(18).TextAlign(ui.Center).FontSize(12).FontWeight(500).TextColor(p.Ink)
			if ui.Button(c, "+").Label(t("增加一轮", "Increase limit")).Disabled(hops >= channels.MaxAutoHopsLimit).Width(28).Height(26).Clicked() && hops < channels.MaxAutoHopsLimit {
				ch.MaxAutoHops = hops + 1
				a.saveChannelQuickUpdate(ch)
			}
		})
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
func (a *App) memberAgentAvatar(c *ui.Context, kind string, size float32, enabled bool) {
	p := a.palette
	tile := ui.Box(c).Size(size, size).Radius(size*0.28).Shrink(0).Center().Background(p.Raised).Border(1, p.Hairline)
	if !enabled {
		tile.Opacity(0.52)
	}
	tile.Children(func() { AgentMark(c, kind, size*0.62, p.Ink) })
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
	size := float32(34)
	row := ui.Row(c.Key("ch-member:"+m.ID)).FillWidth().Padding(6, 3).Gap(9).AlignItems(ui.Center).Radius(8)
	if detail {
		size = 46
		sub = "@" + m.Handle
		if rt.Queued > 0 && m.Enabled {
			status = fmt.Sprintf(t("%s · 队列 %d", "%s · queued %d"), status, rt.Queued)
		}
	} else {
		row.Label(t("查看成员 ", "View member ") + m.Label()).Tooltip(memberRowTooltip(m, rt, p))
		if row.Hovered() {
			row.Background(p.Hover)
		}
	}
	stackStatus := a.resolvedDockWidth() < 276 || (detail && rt.Queued > 0)
	showStatus := func() {
		ui.Row(c).AlignItems(ui.Center).Gap(5).Shrink(0).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(dot)
			ui.Text(c, status).FontSize(11).TextColor(p.Muted)
		})
	}
	row.Children(func() {
		a.memberAgentAvatar(c, m.AgentKind, size, m.Enabled)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).AlignItems(ui.Center).FillWidth().Gap(6).Children(func() {
				ui.Text(c, m.Label()).FontSize(12.5).FontWeight(600).TextColor(p.Ink).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(m.Label())
				if ch.LeadMemberID == m.ID {
					ui.Row(c).Height(17).Padding(0, 5).Radius(4).Shrink(0).AlignItems(ui.Center).Background(hexaAlpha(p.Brand, 0.12)).Children(func() {
						ui.Text(c, t("主理", "Lead")).FontSize(10).TextColor(p.Brand)
					})
				}
			})
			ui.Text(c, sub).FillWidth().SingleLine().Ellipsis("…").FontSize(11).TextColor(p.Muted).Tooltip(sub)
			if stackStatus {
				showStatus()
			}
		})
		if !stackStatus {
			showStatus()
		}
	})
	if !detail && row.Clicked() {
		a.channels.dock.memberID = m.ID
	}
}

func (a *App) channelMemberDetails(c *ui.Context, ch channels.Channel, top channels.Topic, m channels.Member) {
	p := a.palette
	a.channelMemberRow(c, ch, top, m, true)
	ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
		if ui.PrimaryButton(c, t("编辑成员", "Edit member")).Grow(1).FontSize(11.5).Clicked() {
			a.openEditMemberModal(m)
		}
		lead := ch.LeadMemberID == m.ID
		label := t("设为主理", "Make lead")
		if lead {
			label = t("取消主理", "Clear lead")
		}
		if ui.Button(c, label).Grow(1).FontSize(11.5).Disabled(!m.Enabled && !lead).Clicked() {
			if lead {
				ch.LeadMemberID = ""
			} else {
				ch.LeadMemberID = m.ID
			}
			a.saveChannelQuickUpdate(ch)
		}
	})
	a.channelDockDivider(c)
	ui.Text(c, t("工作环境", "Environment")).FontSize(12.5).Bold().TextColor(p.Ink)
	field := func(label, value string) {
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Text(c, label).FontSize(11.5).TextColor(p.Muted).Shrink(0)
			ui.Text(c, value).FontSize(11.5).TextColor(p.Ink).Grow(1).MinWidth(0).TextAlign(ui.End).MaxLines(3).Tooltip(value)
		})
	}
	role := strings.TrimSpace(m.Role)
	if role == "" {
		role = m.RoleLabel()
	}
	if role != "" {
		field(t("职责", "Role"), role)
	}
	field(t("主机", "Host"), channelMemberHost(m))
	field(t("执行引擎", "Engine"), channelMemberEngine(m))
	if m.WorkDir != "" {
		field(t("项目目录", "Directory"), m.WorkDir)
	}
	a.channelDockDivider(c)
	ui.Text(c, t("适用规则", "Applicable rules")).FontSize(12.5).Bold().TextColor(p.Ink)
	rules := memberPolicies(ch, m)
	if len(rules) == 0 {
		ui.Text(c, t("没有适用的执行规则。", "No rules apply.")).FontSize(11.5).TextColor(p.Muted)
	}
	for _, rule := range rules {
		a.channelPolicyRow(c, ch, rule, false)
	}
}
