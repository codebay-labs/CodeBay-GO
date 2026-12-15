package app

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

func topicKindMeta(kind channels.TopicKind, p Palette) (label string, tint ui.Color) {
	switch channels.NormalizeTopicKind(kind) {
	case channels.TopicFeature:
		return t("需求", "Feature"), p.Brand
	case channels.TopicBug:
		return "Bug", p.Red
	case channels.TopicInvestigate:
		return t("排查", "Debug"), p.Amber
	default:
		return t("常规", "General"), p.Muted
	}
}

// relativeCompact is the topic-list time label: a shorter form that keeps the
// right edge quiet so the topic kind badge and title stay in focus.
func relativeCompact(at time.Time) string {
	d := time.Since(at)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return t("刚刚", "just now")
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// channelTopicTagRe matches the internal [[topic:kind|title]] directive that
// members emit only to refine the topic title. It is protocol metadata, not
// conversation content, so the view strips it instead of rendering it.
var channelTopicTagRe = regexp.MustCompile(`\[\[topic:[^\]\n]*\]\]`)

func stripChannelTopicTags(text string) string {
	return strings.TrimSpace(channelTopicTagRe.ReplaceAllString(text, ""))
}

func channelRoundResponded(msgs []channels.Message) map[string]bool {
	start := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].SenderType == channels.SenderUser || msgs[i].SenderType == channels.SenderExternal {
			start = i + 1
			break
		}
	}
	responded := map[string]bool{}
	for _, m := range msgs[start:] {
		if m.SenderType == channels.SenderMember && m.SenderID != "" {
			responded[m.SenderID] = true
		}
	}
	return responded
}

// channelsSidebar renders the left drawer in Channels mode: project groups ->
// channels (shared teams) -> isolated topics (features, bugs, investigations).
func (a *App) channelsSidebar(c *ui.Context) {
	a.ensureChannelsLoaded()
	st := a.channels
	p := a.palette

	pill := ""
	if len(st.list) > 0 {
		pill = fmt.Sprint(len(st.list))
	}
	a.railTitleRow(c, t("频道", "Channels"), pill, p.Brand, func() {
		a.chromeButton(c, "plus", 22, t("新建频道", "New channel"), false, func() {
			a.openCreateChannelModal(a.defaultChannelProjectKey())
		})
	})

	a.railSearchWell(c, t("搜索项目、频道、话题或成员…", "Search projects, channels, topics, or members…"), &st.search, nil, nil)

	query := strings.ToLower(strings.TrimSpace(st.search))
	groups := groupChannelsByProject(st.list, query)

	ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 10, 12, 10).Gap(6).Children(func() {
		if len(st.list) == 0 {
			ui.Column(c).FillWidth().Padding(14, 8).Gap(8).AlignItems(ui.Center).Children(func() {
				if svg := Chrome("channels"); svg != nil {
					ui.Icon(c, svg).Size(24, 24).TextColor(p.DrawerFaint)
				}
				ui.Text(c, t("还没有项目频道", "No channels yet")).FontSize(12).Bold().TextColor(p.DrawerMuted)
				ui.Text(c, t("按项目建群，把远端 Claude/agy 与本机 Agent 拉进同一个频道，再按需求/Bug 拆话题协作。", "Create a project channel for remote & local agents, then split work into isolated feature/bug topics.")).
					FontSize(11).TextColor(p.DrawerFaint).TextAlign(ui.Center)
				if ui.PrimaryButton(c, t("新建频道", "New channel")).FontSize(11.5).Clicked() {
					a.openCreateChannelModal(a.defaultChannelProjectKey())
				}
			})
			return
		}
		if len(groups) == 0 {
			ui.Text(c, t("没有匹配的频道或话题。", "No matching channels or topics.")).FontSize(11.5).TextColor(p.DrawerMuted).Padding(10)
			return
		}
		for _, grp := range groups {
			projectKey := grp.projectKey
			collapsed := st.collapsedProjects[projectKey]
			header := ui.Row(c.Key("ch-grp:"+projectKey)).FillWidth().Height(26).Padding(0, 6).Gap(5).
				Radius(6).AlignItems(ui.Center)
			if header.Hovered() {
				header.Background(p.SidebarHoverFill)
			}
			addClicked := false
			header.Children(func() {
				chev := "chevron-down"
				if collapsed {
					chev = "chevron-right"
				}
				if svg := Chrome(chev); svg != nil {
					ui.Icon(c, svg).Size(11, 11).TextColor(p.DrawerFaint).Shrink(0)
				}
				if svg := Chrome("folder"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.DrawerMuted).Shrink(0)
				}
				ui.Text(c, projectKey).FontSize(11.5).Bold().TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…")
				ui.Text(c, fmt.Sprint(len(grp.channels))).FontSize(10).TextColor(p.DrawerFaint).Shrink(0)
				addBtn := ui.ButtonBase(c.Key("ch-grp-add:" + projectKey)).Width(20).Height(20).Radius(5).
					Justify(ui.Center).AlignItems(ui.Center).Label(t("在此项目新建频道", "New channel in project")).
					Tooltip(t("在此项目新建频道", "New channel in project"))
				if addBtn.Hovered() {
					addBtn.Background(p.SidebarHoverFill)
				}
				addBtn.Children(func() {
					if svg := Chrome("plus"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.DrawerMuted)
					}
				})
				if addBtn.Clicked() {
					addClicked = true
				}
			})
			if addClicked {
				a.openCreateChannelModal(projectKey)
			} else if header.Clicked() {
				st.collapsedProjects[projectKey] = !collapsed
			}
			if collapsed {
				continue
			}
			for _, ch := range grp.channels {
				a.channelSidebarTree(c, ch, query)
			}
		}
	})
}

type channelProjectGroup struct {
	projectKey string
	channels   []channels.Channel
}

func groupChannelsByProject(list []channels.Channel, query string) []channelProjectGroup {
	byProj := map[string][]channels.Channel{}
	var order []string
	for _, ch := range list {
		if query != "" && !channelMatchesQuery(ch, query) {
			continue
		}
		if _, ok := byProj[ch.ProjectKey]; !ok {
			order = append(order, ch.ProjectKey)
		}
		byProj[ch.ProjectKey] = append(byProj[ch.ProjectKey], ch)
	}
	sort.Slice(order, func(i, j int) bool {
		return strings.ToLower(order[i]) < strings.ToLower(order[j])
	})
	out := make([]channelProjectGroup, 0, len(order))
	for _, key := range order {
		out = append(out, channelProjectGroup{projectKey: key, channels: byProj[key]})
	}
	return out
}

func channelMatchesQuery(ch channels.Channel, query string) bool {
	if strings.Contains(strings.ToLower(ch.Name), query) ||
		strings.Contains(strings.ToLower(ch.ProjectKey), query) ||
		strings.Contains(strings.ToLower(ch.Description), query) {
		return true
	}
	for _, top := range ch.Topics {
		if strings.Contains(strings.ToLower(top.Title), query) ||
			strings.Contains(strings.ToLower(top.Description), query) {
			return true
		}
	}
	for _, m := range ch.Members {
		if strings.Contains(strings.ToLower(m.Handle), query) ||
			strings.Contains(strings.ToLower(m.DisplayName), query) ||
			strings.Contains(strings.ToLower(m.Role), query) {
			return true
		}
	}
	return false
}

// channelSidebarTree draws one channel header and its nested open/resolved topics.
func (a *App) channelSidebarTree(c *ui.Context, ch channels.Channel, query string) {
	st := a.channels
	p := a.palette
	activeCh := a.activeChannelID() == ch.ID
	chCollapsed := st.collapsedChannels[ch.ID] && query == ""
	pending := len(a.channelApprovalsForChannel(ch.ID))
	running := 0
	if st.hub != nil {
		running = st.hub.ChannelRunningCount(ch.ID)
	}

	row := ui.Row(c.Key("ch-row:"+ch.ID)).FillWidth().Padding(5, 6, 5, 14).Gap(5).
		Radius(7).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.SidebarHoverFill)
	}
	addTopicClicked := false
	row.Children(func() {
		chev := "chevron-down"
		if chCollapsed {
			chev = "chevron-right"
		}
		if svg := Chrome(chev); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.DrawerFaint).Shrink(0)
		}
		ui.Text(c, "#").FontSize(12).Bold().TextColor(p.Brand).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ink := p.DrawerMuted
			if activeCh {
				ink = p.Ink
			}
			ui.Text(c, ch.Name).FontSize(12).FontWeight(600).TextColor(ink).SingleLine().Ellipsis("…")
			sub := fmt.Sprintf(t("%d 名成员", "%d members"), len(ch.Members))
			if remoteCount, localCount := channelEndpointCounts(ch); remoteCount > 0 && localCount > 0 {
				sub = fmt.Sprintf(t("本地 %d · 远端 %d", "%d local · %d remote"), localCount, remoteCount)
			}
			ui.Text(c, sub).FontSize(9.5).TextColor(p.DrawerFaint).SingleLine().Ellipsis("…")
		})
		if chCollapsed && pending > 0 {
			ui.Row(c).Height(15).MinWidth(15).Padding(0, 4).Radius(8).Background(p.Amber).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprint(pending)).FontSize(8.5).Bold().TextColor(hex(0xFFFFFF))
			})
		} else if chCollapsed && running > 0 {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Brand).Shrink(0)
		}
		addBtn := ui.ButtonBase(c.Key("ch-add-topic:" + ch.ID)).Width(20).Height(20).Radius(5).
			Justify(ui.Center).AlignItems(ui.Center).Label(t("新建话题（需求 / Bug）", "New topic (feature / bug)")).
			Tooltip(t("在此频道新建话题（需求 / Bug / 排查）", "New topic in this channel"))
		if addBtn.Hovered() {
			addBtn.Background(p.SidebarHoverFill)
		}
		addBtn.Children(func() {
			if svg := Chrome("plus"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.DrawerMuted)
			}
		})
		if addBtn.Clicked() {
			addTopicClicked = true
		}
	})
	if addTopicClicked {
		a.startNewTopicDraft(ch.ID)
	} else if row.Clicked() {
		if activeCh {
			st.collapsedChannels[ch.ID] = !chCollapsed
		} else {
			st.collapsedChannels[ch.ID] = false
			a.selectChannel(ch.ID)
		}
	}
	if chCollapsed {
		return
	}

	var openTopics, resolvedTopics []channels.Topic
	for _, top := range ch.Topics {
		if query != "" && !strings.Contains(strings.ToLower(ch.Name), query) &&
			!strings.Contains(strings.ToLower(ch.ProjectKey), query) &&
			!strings.Contains(strings.ToLower(top.Title), query) &&
			!strings.Contains(strings.ToLower(top.Description), query) {
			continue
		}
		if top.Status == channels.TopicResolved {
			resolvedTopics = append(resolvedTopics, top)
		} else {
			openTopics = append(openTopics, top)
		}
	}

	ui.Column(c.Key("ch-topics:"+ch.ID)).FillWidth().Gap(2).Padding(2, 0, 4, 0).Children(func() {
		if st.draftTopicChannelID == ch.ID {
			row := ui.Row(c.Key("ch-top-draft:"+ch.ID)).FillWidth().Padding(5, 8, 5, 26).Gap(6).
				Radius(7).AlignItems(ui.Center).
				Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge)
			row.Children(func() {
				if svg := Chrome("sparkles"); svg != nil {
					ui.Icon(c, svg).Size(11, 11).TextColor(p.Brand).Shrink(0)
				}
				ui.Text(c, t("新话题（待发送）", "New topic (draft)")).FontSize(11.5).FontWeight(500).TextColor(p.Brand).Grow(1).SingleLine()
			})
		}
		for _, top := range openTopics {
			a.channelTopicRow(c, ch, top)
		}
		if len(resolvedTopics) > 0 {
			showRes := st.showResolvedTopics[ch.ID] || query != ""
			toggle := ui.Row(c.Key("ch-res-toggle:"+ch.ID)).FillWidth().Padding(3, 8, 3, 28).Gap(4).
				Radius(6).AlignItems(ui.Center)
			if toggle.Hovered() {
				toggle.Background(p.SidebarHoverFill)
			}
			toggle.Children(func() {
				chev := "chevron-right"
				if showRes {
					chev = "chevron-down"
				}
				if svg := Chrome(chev); svg != nil {
					ui.Icon(c, svg).Size(9, 9).TextColor(p.DrawerFaint)
				}
				ui.Text(c, fmt.Sprintf(t("已完成 (%d)", "Resolved (%d)"), len(resolvedTopics))).
					FontSize(10).TextColor(p.DrawerFaint)
			})
			if toggle.Clicked() {
				st.showResolvedTopics[ch.ID] = !st.showResolvedTopics[ch.ID]
			}
			if showRes {
				for _, top := range resolvedTopics {
					a.channelTopicRow(c, ch, top)
				}
			}
		}
	})
}

func (a *App) channelTopicRow(c *ui.Context, ch channels.Channel, top channels.Topic) {
	st := a.channels
	p := a.palette
	active := st.activeID == ch.ID && st.activeTopicID == top.ID
	pending := len(a.channelApprovalsForTopic(ch.ID, top.ID))
	running := 0
	if st.hub != nil {
		running = st.hub.TopicRunningCount(ch.ID, top.ID)
	}
	kindLabel, kindTint := topicKindMeta(top.Kind, p)

	row := ui.Row(c.Key("ch-top-row:"+top.ID)).FillWidth().Padding(5, 8, 5, 26).Gap(6).
		Radius(7).AlignItems(ui.Center).Tooltip(top.Title)
	switch {
	case active:
		row.Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge)
	case row.Hovered():
		row.Background(p.SidebarHoverFill)
	}
	row.Children(func() {
		ui.Row(c).Height(16).Padding(0, 5).Radius(4).Background(hexaAlpha(kindTint, 0.14)).
			AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, kindLabel).FontSize(9).FontWeight(600).TextColor(kindTint).SingleLine()
		})
		ink := p.DrawerMuted
		if active {
			ink = p.Ink
		} else if top.Status == channels.TopicResolved {
			ink = p.DrawerFaint
		}
		ui.Text(c, top.Title).FontSize(11.5).TextColor(ink).Grow(1).SingleLine().Ellipsis("…").Tooltip(top.Title)
		if ts := relativeCompact(top.UpdatedAt); ts != "" {
			ui.Text(c, ts).FontSize(9).TextColor(p.DrawerFaint).SingleLine().Shrink(0)
		}
		if pending > 0 {
			ui.Row(c).Height(15).MinWidth(15).Padding(0, 4).Radius(8).Background(p.Amber).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprint(pending)).FontSize(8.5).Bold().TextColor(hex(0xFFFFFF))
			})
		} else if running > 0 {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Brand).Shrink(0)
		} else if top.Status == channels.TopicResolved {
			if svg := Chrome("check"); svg != nil {
				ui.Icon(c, svg).Size(10, 10).TextColor(p.Green).Shrink(0)
			}
		}
	})
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item(t("编辑话题", "Edit topic")).Chosen() {
			a.openEditTopicModal(top)
		}
		if m.Item(t("清空消息记录", "Clear messages")).Chosen() && st.hub != nil {
			_ = st.hub.ClearTopic(ch.ID, top.ID)
		}
		if m.Item(t("删除话题", "Delete topic")).Danger().Chosen() {
			st.confirmDeleteTopicID = top.ID
			st.confirmDeleteTopicTitle = top.Title
		}
	})
	if row.Clicked() {
		a.selectTopic(ch.ID, top.ID)
	}
}

func channelEndpointCounts(ch channels.Channel) (remote, local int) {
	for _, m := range ch.Members {
		if strings.TrimSpace(m.Remote) == "" {
			local++
		} else {
			remote++
		}
	}
	return remote, local
}

func (a *App) defaultChannelProjectKey() string {
	if pr, ok := a.project(a.activeProject); ok && pr.Name != "" {
		return pr.Name
	}
	if len(a.projectList) > 0 {
		return a.projectList[0].Name
	}
	return t("默认项目", "Default")
}

// channelsTabStripContent fills the left portion of the global top bar when in Channels mode.
func (a *App) channelsTabStripContent(c *ui.Context) {
	_, top, ok := a.activeTopic()
	p := a.palette
	if !ok {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("channels"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted)
			}
			ui.Text(c, t("频道协作", "Channels")).FontSize(12).Bold().TextColor(p.Ink)
		})
		return
	}
	draftMode := isDraftTopicID(top.ID)
	kindLabel, kindTint := topicKindMeta(top.Kind, p)
	ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
		if draftMode {
			ui.Row(c).Height(19).Padding(0, 6).Radius(5).Background(hexaAlpha(p.Brand, 0.14)).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, t("自动归类", "Auto")).FontSize(10).FontWeight(600).TextColor(p.Brand).SingleLine()
			})
			ui.Text(c, t("新话题", "New Topic")).FontSize(12.5).Bold().TextColor(p.Ink).SingleLine()
		} else {
			ui.Row(c).Height(19).Padding(0, 6).Radius(5).Background(hexaAlpha(kindTint, 0.14)).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, kindLabel).FontSize(10).FontWeight(600).TextColor(kindTint).SingleLine()
			})
			ui.Text(c, top.Title).FontSize(12.5).Bold().TextColor(p.Ink).MaxWidth(460).SingleLine().Ellipsis("…").Tooltip(top.Title)
		}
		if top.Status == channels.TopicResolved {
			ui.Row(c).Height(18).Padding(0, 6).Radius(5).Background(hexaAlpha(p.Green, 0.14)).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, t("已完成", "Resolved")).FontSize(9.5).FontWeight(600).TextColor(p.Green).SingleLine()
			})
		}
	})
}

// channelsTopBarActions draws topic control buttons on the right of the top bar.
func (a *App) channelsTopBarActions(c *ui.Context) {
	ch, top, ok := a.activeTopic()
	if !ok || a.channels == nil || a.channels.hub == nil {
		a.iconButton(c, "plus", t("新建频道", "New channel"), func() {
			a.openCreateChannelModal(a.defaultChannelProjectKey())
		})
		return
	}
	p := a.palette
	a.channelLeadSwitcher(c, ch)
	if isDraftTopicID(top.ID) {
		return
	}
	running := a.channels.hub.TopicRunningCount(ch.ID, top.ID)
	paused := a.channels.hub.IsTopicPaused(top.ID)

	a.iconButton(c, "plus", t("新建话题", "New topic"), func() {
		a.startNewTopicDraft(ch.ID)
	})
	if running > 0 {
		a.tintButton(c, "x", t("停止接力", "Stop"), p.Red, false, func() {
			a.channels.hub.CancelTopic(ch.ID, top.ID)
		})
	} else {
		label := t("暂停接力", "Pause relay")
		tint := p.Muted
		if paused {
			label = t("恢复接力", "Resume relay")
			tint = p.Amber
		}
		a.tintButton(c, "lock", label, tint, false, func() {
			a.channels.hub.SetTopicPaused(ch.ID, top.ID, !paused)
		})
	}
	if top.Status == channels.TopicResolved {
		a.tintButton(c, "refresh", t("重开", "Reopen"), p.Brand, false, func() {
			top.Status = channels.TopicOpen
			a.saveTopicQuickUpdate(top)
		})
	} else {
		a.tintButton(c, "check", t("完成", "Resolve"), p.Green, false, func() {
			top.Status = channels.TopicResolved
			a.saveTopicQuickUpdate(top)
		})
	}
	a.iconButton(c, "trash", t("删除当前话题", "Delete topic"), func() {
		a.channels.confirmDeleteTopicID = top.ID
		a.channels.confirmDeleteTopicTitle = top.Title
	})
	a.iconButton(c, "pencil", t("编辑当前话题", "Edit topic"), func() {
		a.openEditTopicModal(top)
	})
}

// channelLeadSwitcher is the top bar's default-lead dropdown: the old banner
// hint became a direct switcher, sharing the dock pills' save path.
func (a *App) channelLeadSwitcher(c *ui.Context, ch channels.Channel) {
	p := a.palette
	label := t("主理: 无", "Lead: none")
	if lead, ok := ch.MemberByID(ch.LeadMemberID); ok {
		label = t("主理: ", "Lead: ") + "@" + lead.Label()
	}
	btn := ui.ButtonBase(c.Key("ch-lead-switch")).Height(22).Padding(0, 8).Radius(6).
		Border(1, p.Separator).Label(label).
		Tooltip(t("不 @ 时由谁响应，点击切换", "Who responds without an @mention; click to switch"))
	if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Brand).Shrink(0)
			ui.Text(c, label).FontSize(10).TextColor(p.Ink).SingleLine()
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
			}
		})
	})
	btn.PopoverMenuButton(func(m *ui.Menu) {
		none := t("无（仅 @ 触发）", "None (@ only)")
		if m.Item(none).Checked(ch.LeadMemberID == "").Chosen() && ch.LeadMemberID != "" {
			ch.LeadMemberID = ""
			a.saveChannelQuickUpdate(ch)
		}
		for _, mb := range ch.Members {
			if !mb.Enabled {
				continue
			}
			id := mb.ID
			if m.Item("@"+mb.Label()).Checked(ch.LeadMemberID == id).Chosen() && ch.LeadMemberID != id {
				ch.LeadMemberID = id
				a.saveChannelQuickUpdate(ch)
			}
		}
	})
}

// channelsEmpty is shown when no channel is created or selected.
func (a *App) channelsEmpty(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Center().Padding(24).Gap(12).Children(func() {
		if svg := Chrome("channels"); svg != nil {
			ui.Icon(c, svg).Size(32, 32).TextColor(p.Brand)
		}
		ui.Text(c, t("项目协作频道", "Project Collaboration Channels")).FontSize(16).Bold().TextColor(p.Ink)
		ui.Text(c, t(
			"按项目创建频道维护共享的远端 + 本地成员，每个需求、Bug 或排查单独开一个「话题」，聊天记录与 Agent 会话上下文完全隔离。",
			"Create project channels with shared remote + local members, and split each feature, bug, or debug task into its own isolated topic.",
		)).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(480)
		ui.Row(c).Gap(8).Children(func() {
			if ui.PrimaryButton(c, t("新建频道", "Create channel")).FontSize(12).Clicked() {
				a.openCreateChannelModal(a.defaultChannelProjectKey())
			}
			if pr, ok := a.project(a.activeProject); ok {
				if ui.Button(c, fmt.Sprintf(t("为「%s」建群", "Create for %s"), pr.Name)).FontSize(12).Clicked() {
					a.openCreateChannelModal(pr.Name)
				}
			}
		})
	})
}

// channelsMain renders the active topic's group timeline, inline approval
// banner, and @mention-aware composer.
func (a *App) channelsMain(c *ui.Context) {
	a.ensureChannelsLoaded()
	ch, top, ok := a.activeTopic()
	if !ok {
		a.channelsEmpty(c)
		return
	}
	st := a.channels
	p := a.palette
	msgs := st.messages[top.ID]

	ui.Column(c).Fill().MinHeight(0).Children(func() {
		// Subtle topic / channel description banner when present.
		bannerText := strings.TrimSpace(top.Description)
		if bannerText == "" {
			bannerText = strings.TrimSpace(ch.Description)
		}
		if bannerText != "" {
			ui.Row(c).FillWidth().Padding(6, 16).Gap(8).AlignItems(ui.Center).
				Background(mixColor(p.Surface, p.Brand, 0.04)).Children(func() {
				ui.Text(c, bannerText).FontSize(11).TextColor(p.Muted).Grow(1).MaxLines(2)
			})
			ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
		}

		// Chat canvas (soft Feishu / WeChat backdrop so left white bubbles and
		// right tinted bubbles have clear figure-ground separation).
		chatBg := mixColor(p.Canvas, p.Surface, 0.42)
		if p.Dark {
			chatBg = p.Canvas
		}
		// The chat's place lives in the app, so switching modes and back returns
		// to it instead of the top; at the end it follows the end, as a chat does.
		scroll := a.channels.scrollPtr(top.ID)
		if scroll.Y >= scroll.MaxY {
			scroll.Y = math.MaxFloat32
		}
		ui.Scroll(c.Key("ch-scroll:"+top.ID)).TrackScroll(scroll).Grow(1).MinHeight(0).FillWidth().
			Background(chatBg).Padding(16, 20).Gap(12).Children(func() {
			if len(msgs) == 0 {
				draftMode := isDraftTopicID(top.ID)
				kindLabel, kindTint := topicKindMeta(top.Kind, p)
				ui.Column(c).FillWidth().Padding(36, 16).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						if draftMode {
							if svg := Chrome("sparkles"); svg != nil {
								ui.Icon(c, svg).Size(18, 18).TextColor(p.Brand)
							}
							ui.Text(c, t("发起新话题", "Start a new topic")).FontSize(15).Bold().TextColor(p.Ink)
						} else {
							ui.Row(c).Height(20).Padding(0, 7).Radius(5).Background(hexaAlpha(kindTint, 0.14)).
								AlignItems(ui.Center).Children(func() {
								ui.Text(c, kindLabel).FontSize(10.5).FontWeight(600).TextColor(kindTint)
							})
							ui.Text(c, top.Title).FontSize(14).Bold().TextColor(p.Ink)
						}
					})
					if len(ch.Members) == 0 {
						ui.Text(c, t("先在右侧添加本地和远端成员，配置好各自的项目地址与职责，就可以开始 @协作 了。", "Add local and remote members on the right with their project paths and roles to start collaborating.")).
							FontSize(11.5).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(420)
						if ui.PrimaryButton(c, t("添加第一位成员", "Add first member")).FontSize(11.5).Clicked() {
							a.dockCollapsed = false
							a.openAddMemberModal(ch.ID)
						}
					} else if draftMode {
						ui.Text(c, t("直接 @成员 发第一条消息即可，系统会利用响应的成员自动提炼话题标题与分类（需求 / Bug / 排查 / 常规），无需手动填写表单。", "Just @mention a member and send your first message — the responding agent will automatically title and classify this topic (Feature / Bug / Debug / General).")).
							FontSize(11.5).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(480)
					} else {
						ui.Text(c, t("本话题拥有独立的消息记录和 Agent 会话上下文，与其他需求/Bug 互不干扰。输入 @ 选择成员即可开始。", "This topic has its own isolated message timeline and agent sessions. Type @ below to pick members and start.")).
							FontSize(11.5).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(460)
					}
				})
				return
			}
			var prevAt time.Time
			for _, msg := range msgs {
				if prevAt.IsZero() || msg.CreatedAt.Sub(prevAt) >= 5*time.Minute {
					a.channelTimeDivider(c, msg.CreatedAt)
				}
				prevAt = msg.CreatedAt
				a.channelMessageCard(c, ch, top, msg)
			}
		})

		// Inline approval / elicitation cards for members in this topic.
		a.channelApprovalCards(c, ch.ID, top.ID)

		// Bottom composer with quick @member chips & @ autocomplete.
		a.channelComposer(c, ch, top)
	})
}

func (a *App) channelTimeDivider(c *ui.Context, ts time.Time) {
	p := a.palette
	now := time.Now()
	label := ts.Format("15:04")
	if ts.Year() != now.Year() || ts.YearDay() != now.YearDay() {
		label = ts.Format("01-02 15:04")
	}
	ui.Row(c).FillWidth().Justify(ui.Center).Padding(2, 0).Children(func() {
		ui.Row(c).Padding(2, 9).Radius(10).Background(hexaAlpha(p.Faint, 0.12)).Children(func() {
			ui.Text(c, label).FontSize(10).TextColor(p.Faint)
		})
	})
}

func (a *App) channelMessageCard(c *ui.Context, ch channels.Channel, top channels.Topic, msg channels.Message) {
	p := a.palette
	switch msg.SenderType {
	case channels.SenderSystem:
		// A one-line notice reads as a centred pill. Anything carrying evidence —
		// a refusal's reason, a check's output — needs the width to be read, so it
		// gets the same plate a member's message does.
		if systemNoteIsEvidence(msg.Text) {
			a.channelEvidenceCard(c, msg)
			return
		}
		ui.Row(c.Key(fmt.Sprintf("ch-msg:%d", msg.ID))).FillWidth().Justify(ui.Center).Children(func() {
			bg := hexaAlpha(p.Faint, 0.14)
			ink := p.Muted
			if msg.Status == channels.MessageError {
				bg = mixColor(p.Surface, p.Red, 0.12)
				ink = p.Red
			}
			ui.Row(c).Padding(4, 12).Radius(12).Background(bg).MaxWidth(600).Children(func() {
				ui.Text(c, msg.Text).FontSize(11).TextColor(ink)
			})
		})

	case channels.SenderUser, channels.SenderExternal:
		// Right-aligned Feishu / WeChat outgoing bubble with user avatar on the right.
		who := ""
		avatarText := t("我", "Me")
		if msg.SenderType == channels.SenderExternal {
			who = msg.SenderName
			if who == "" {
				who = t("你", "Me")
			}
			who += " · " + msg.Source
			avatarText = "IM"
		}
		ui.Row(c.Key(fmt.Sprintf("ch-msg:%d", msg.ID))).FillWidth().Justify(ui.End).
			AlignItems(ui.Start).Gap(10).Children(func() {
			ui.Column(c).MaxWidth(580).MinWidth(0).AlignItems(ui.End).Gap(4).Children(func() {
				// Subtle meta row above bubble.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, msg.CreatedAt.Format("15:04")).FontSize(10).TextColor(p.Faint)
					if who != "" {
						ui.Text(c, who).FontSize(11).FontWeight(500).TextColor(p.Muted)
					}
				})
				// Soft brand-tinted outgoing bubble. MaxWidthPercent caps the
				// shrink-to-fit floor: an unbreakable word (a long URL) otherwise
				// widens the bubble past the column via its min-content width.
				bubbleBg := mixColor(p.Surface, p.Brand, 0.15)
				bubbleBorder := hexaAlpha(p.Brand, 0.30)
				ui.Column(c).MaxWidthPercent(100).Padding(10, 14).Radius(14).Gap(6).
					Background(bubbleBg).Border(1, bubbleBorder).
					Shadow(0, 1, 3, 0, hexa(0x000000, 0.04)).Children(func() {
					if len(msg.Mentions) > 0 {
						ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
							for _, h := range msg.Mentions {
								label := channelMemberLabel(ch, h)
								kind := channelMemberKind(ch, h)
								ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(10).
									Background(p.Surface).Border(1, hexaAlpha(p.Brand, 0.35)).
									AlignItems(ui.Center).Children(func() {
									if kind != "" {
										AgentMark(c, kind, 10, p.Brand)
									}
									ui.Text(c, "@"+label).FontSize(10.5).FontWeight(600).TextColor(p.Brand)
								})
							}
						})
					}
					userText := stripChannelTopicTags(msg.Text)
					if strings.TrimSpace(userText) != "" {
						ui.RichText(c, channelMentionSpans(ch, userText,
							ui.Span{Size: 13.5, Color: p.Ink},
							ui.Span{Size: 13.5, Color: p.Brand, Weight: 600})...).
							MaxWidthPercent(100).LineHeight(1.5).Selectable()
					}
					a.channelMessageImages(c, msg)
				})
			})
			// Right user avatar squircle.
			ui.Box(c).Width(34).Height(34).Radius(10).Shrink(0).Center().
				Background(hexaAlpha(p.Brand, 0.16)).Border(1, hexaAlpha(p.Brand, 0.32)).Children(func() {
				ui.Text(c, avatarText).FontSize(12).Bold().TextColor(p.Brand)
			})
		})

	default: // channels.SenderMember — Left-aligned Feishu / WeChat incoming bubble with Agent avatar.
		mem, hasMem := ch.MemberByID(msg.SenderID)
		senderLabel := msg.SenderName
		if hasMem {
			senderLabel = mem.Label()
		} else if senderLabel == "" {
			senderLabel = msg.SenderHandle
		}
		locLabel := t("本地", "Local")
		locTint := p.Green
		if strings.TrimSpace(msg.SenderRemote) != "" {
			locLabel = t("远端·", "Remote·") + msg.SenderRemote
			locTint = p.Brand
		}

		ui.Row(c.Key(fmt.Sprintf("ch-msg:%d", msg.ID))).FillWidth().AlignItems(ui.Start).Gap(10).Children(func() {
			// Left Agent avatar with bottom-right local/remote indicator dot.
			ui.Box(c).Width(34).Height(34).Radius(10).Shrink(0).Center().
				Background(p.Surface).Border(1, p.Hairline).
				Shadow(0, 1, 3, 0, hexa(0x000000, 0.05)).Children(func() {
				AgentMark(c, msg.SenderKind, 18, p.Ink)
				ui.Box(c).Absolute().Bottom(-2).Right(-2).Width(10).Height(10).Radius(5).
					Background(locTint).Border(1.5, p.Surface)
			})

			// Content column: nickname row -> white bubble -> quiet footer.
			ui.Column(c).Grow(1).MinWidth(0).MaxWidth(720).Gap(4).Children(func() {
				// Nickname + location + role + relay hop row (outside bubble, Feishu/WeChat style).
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, senderLabel).FontSize(12).Bold().TextColor(p.Ink)
					ui.Row(c).Height(17).Padding(0, 6).Radius(5).Background(hexaAlpha(locTint, 0.13)).
						AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, locLabel).FontSize(9.5).FontWeight(500).TextColor(locTint).SingleLine()
					})
					if hasMem && mem.Role != "" {
						ui.Text(c, mem.Role).FontSize(10.5).TextColor(p.Faint).MaxWidth(240).SingleLine().Ellipsis("…")
					}
					if msg.Hop > 0 {
						ui.Row(c).Height(17).Padding(0, 5).Radius(5).Background(hexaAlpha(p.Faint, 0.14)).
							AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(c, fmt.Sprintf(t("接力 #%d", "Relay #%d"), msg.Hop)).FontSize(9.5).TextColor(p.Muted)
						})
					}
					if msg.Status == channels.MessageStreaming {
						ui.Text(c, t("正在输入…", "Typing…")).FontSize(10.5).TextColor(p.Brand)
						stop := ui.ButtonBase(c.Key(fmt.Sprintf("ch-stop:%d", msg.ID))).Height(17).Padding(0, 6).Radius(5).
							Label(fmt.Sprintf(t("停止 %s", "Stop %s"), senderLabel)).
							Tooltip(t("只停止该成员本轮运行，其他成员继续", "Stop only this member's turn; others keep running"))
						if stop.Hovered() {
							stop.Background(hexaAlpha(p.Red, 0.12))
						}
						stop.Children(func() {
							ui.Text(c, t("停止", "Stop")).FontSize(9.5).TextColor(p.Red)
						})
						if stop.Clicked() && a.channels.hub != nil {
							a.channels.hub.CancelMember(ch.ID, top.ID, msg.SenderID)
						}
					} else if msg.Status == channels.MessageCancelled {
						ui.Text(c, t("已中断", "Cancelled")).FontSize(10.5).TextColor(p.Amber)
					}
					ui.Text(c, msg.CreatedAt.Format("15:04")).FontSize(10).TextColor(p.Faint)
				})

				// Clean white incoming chat bubble.
				ui.Column(c).FillWidth().Padding(10, 14).Radius(14).Gap(6).
					Background(p.Surface).Border(1, p.Hairline).
					Shadow(0, 1, 4, 0, hexa(0x000000, 0.04)).Children(func() {
					if len(msg.Tools) > 0 {
						a.channelToolGroup(c, msg)
					}

					bodyText := stripChannelTopicTags(msg.Text)
					if strings.TrimSpace(bodyText) != "" {
						opts := a.channelMarkdownOptions(ch, top, msg.ID)
						src := channelMentionMarkdown(ch, bodyText)
						if msg.Status == channels.MessageStreaming {
							markdown.Stream(c, src, opts)
						} else {
							markdown.View(c, src, opts)
						}
					} else if msg.Status == channels.MessageStreaming {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, t("思考处理中…", "Thinking…")).FontSize(12).TextColor(p.Faint)
						})
					}

					if msg.Status == channels.MessageError && msg.Error != "" {
						ui.Row(c).FillWidth().Padding(6, 10).Radius(7).Gap(6).AlignItems(ui.Center).
							Background(mixColor(p.Surface, p.Red, 0.10)).Children(func() {
							if svg := Chrome("alert"); svg != nil {
								ui.Icon(c, svg).Size(12, 12).TextColor(p.Red).Shrink(0)
							}
							ui.Text(c, msg.Error).FontSize(11).TextColor(p.Red).Grow(1)
						})
					}
				})

				// Quiet action bar below the bubble.
				if msg.Status != channels.MessageStreaming {
					ui.Row(c).FillWidth().Padding(0, 4).Gap(6).AlignItems(ui.Center).Children(func() {
						if len(msg.Mentions) > 0 {
							ui.Text(c, "→").FontSize(10).TextColor(p.Faint)
							for _, h := range msg.Mentions {
								ui.Text(c, "@"+channelMemberLabel(ch, h)).FontSize(10).FontWeight(500).TextColor(p.Brand)
							}
						}
						ui.Spacer(c)
						if strings.TrimSpace(msg.Text) != "" {
							a.agentFooterAction(c, t("复制", "Copy"), t("复制消息内容", "Copy message"), func() {
								c.WriteClipboard(msg.Text)
							})
						}
						if hasMem {
							a.agentFooterAction(c, t("回复 @", "Reply @")+mem.Label(), t("在输入框 @ 此成员", "Mention this member"), func() {
								a.addChannelDraftMention(top.ID, mem.ID)
							})
						} else if msg.SenderHandle != "" {
							a.agentFooterAction(c, t("回复 @", "Reply @")+channelMemberLabel(ch, msg.SenderHandle), t("在输入框 @ 此成员", "Mention this member"), func() {
								a.insertChannelMention(ch.ID, top.ID, msg.SenderHandle)
							})
						}
					})
				}
			})
		})
	}
}

// channelToolGroup renders a member turn's tool calls using the exact same
// agentStepRow / agentStepDrawer ACP layout used by Agent sessions.
func (a *App) channelToolGroup(c *ui.Context, msg channels.Message) {
	p := a.palette
	tools := msg.Tools
	if len(tools) == 0 {
		return
	}
	expanded := a.channels.expandedTools[msg.ID]
	active := false
	hasFailed := false
	var startMs, endMs int64
	for _, tl := range tools {
		st := strings.ToLower(tl.Status)
		if st == "pending" || st == "in_progress" || st == "running" {
			active = true
		}
		if st == "failed" || st == "error" {
			hasFailed = true
		}
		if tl.StartedMs > 0 && (startMs == 0 || tl.StartedMs < startMs) {
			startMs = tl.StartedMs
		}
		if tl.EndedMs > endMs {
			endMs = tl.EndedMs
		}
	}
	marker := p.Green
	if active {
		marker = p.Brand
	} else if hasFailed {
		marker = p.Red
	}
	summary := channelToolGroupSummary(tools, active)
	dur := ""
	if startMs > 0 && endMs > startMs {
		dur = agentDuration(endMs - startMs)
	}

	ui.Column(c.Key(fmt.Sprintf("ch-tools:%d", msg.ID))).FillWidth().Gap(2).Children(func() {
		a.agentStepRow(c, expanded, func() {
			a.channels.expandedTools[msg.ID] = !expanded
		}, marker, false, func() {
			ui.Text(c, summary).FontSize(11.5).FontWeight(500).TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…")
		}, func() {
			if active {
				ui.Text(c, agentSpinnerFrame()).Font(homeMonoFont).FontSize(10.5).TextColor(marker)
			} else {
				ui.Box(c).Width(5).Height(5).Radius(2.5).Background(marker)
			}
			if dur != "" {
				ui.Text(c, dur).Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
			}
		})
		if !expanded {
			return
		}
		a.agentStepDrawer(c, func() {
			renderList := func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					for i, tl := range tools {
						a.channelToolCard(c, msg.ID, i, tl)
					}
				})
			}
			if len(tools) > 8 {
				ui.Scroll(c.Key(fmt.Sprintf("ch-tools-scroll:%d", msg.ID))).MaxHeight(280).FillWidth().Children(renderList)
			} else {
				renderList()
			}
		})
	})
}

func (a *App) channelToolCard(c *ui.Context, msgID int64, idx int, tl channels.ToolSummary) {
	p := a.palette
	if a.channels.expandedToolItems == nil {
		a.channels.expandedToolItems = map[string]bool{}
	}
	itemKey := fmt.Sprintf("%d:%d", msgID, idx)
	open := a.channels.expandedToolItems[itemKey]
	color := toolColor(p, tl.Status)

	cmd := strings.TrimSpace(tl.Command)
	if cmd == "" && strings.Contains(tl.Name, "\n") {
		cmd = strings.TrimSpace(tl.Name)
	}
	if cmd == "" && tl.Detail != "" && tl.Detail != tl.Name {
		cmd = strings.TrimSpace(tl.Detail)
	}
	core := agentCoreCommand(cmd)
	headline := firstLineCompact(tl.Name)
	if headline == "" {
		headline = toolKindLabel(tl.Kind)
	}
	dur := ""
	if tl.EndedMs > tl.StartedMs && tl.StartedMs > 0 {
		dur = agentDuration(tl.EndedMs - tl.StartedMs)
	}
	hasDrawer := cmd != "" || strings.TrimSpace(tl.Output) != ""

	a.agentStepRow(c, open, func() {
		if hasDrawer {
			a.channels.expandedToolItems[itemKey] = !open
		}
	}, color, true, func() {
		if core != "" {
			ui.Text(c, core).Font(homeMonoFont).FontSize(11.5).TextColor(p.Ink).
				Grow(1).MaxLines(1).Ellipsis("…").Tooltip(cmd)
			if tl.Kind != "" {
				ui.Text(c, "· "+toolKindLabel(tl.Kind)).FontSize(10.5).TextColor(p.Faint).SingleLine().Shrink(0)
			}
		} else {
			ui.Text(c, headline).FontSize(11.5).TextColor(p.Ink).
				Grow(1).MaxLines(1).Ellipsis("…").Tooltip(tl.Name)
			if tl.Kind != "" && !strings.EqualFold(headline, tl.Kind) {
				ui.Text(c, "· "+toolKindLabel(tl.Kind)).FontSize(10.5).TextColor(p.Faint).SingleLine().Shrink(0)
			}
		}
	}, func() {
		st := strings.ToLower(tl.Status)
		if st == "pending" || st == "in_progress" || st == "running" {
			ui.Text(c, agentSpinnerFrame()).Font(homeMonoFont).FontSize(10.5).TextColor(color)
		} else {
			ui.Box(c).Width(5).Height(5).Radius(2.5).Background(color)
		}
		if dur != "" {
			ui.Text(c, dur).Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
		}
	})
	if !open || !hasDrawer {
		return
	}
	a.agentStepDrawer(c, func() {
		if cmd != "" {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("完整执行命令", "Full command")).FontSize(10).TextColor(p.Faint).Grow(1)
				a.agentFooterAction(c, t("复制", "Copy"), t("复制命令", "Copy command"), func() {
					c.WriteClipboard(cmd)
				})
			})
			ui.Row(c).FillWidth().Padding(4, 8).Gap(6).Radius(6).
				Background(p.Raised).Border(1, p.Hairline).AlignItems(ui.Start).Children(func() {
				ui.Text(c, "$").Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint).Shrink(0)
				ui.Scroll(c.Key("ch-cmd:" + itemKey)).MaxHeight(100).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, cmd).Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted).Selectable()
				})
			})
		}
		if out := strings.TrimRight(tl.Output, "\n"); out != "" {
			lines := strings.Split(out, "\n")
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf(t("输出 (%d 行)", "Output (%d lines)"), len(lines))).FontSize(10).TextColor(p.Faint).Grow(1)
				a.agentFooterAction(c, t("复制", "Copy"), t("复制输出", "Copy output"), func() {
					c.WriteClipboard(out)
				})
			})
			ui.Scroll(c.Key("ch-out:" + itemKey)).MaxHeight(160).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(4, 8).Radius(6).Background(p.Raised).Children(func() {
					ui.Text(c, out).Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted).Selectable()
				})
			})
		}
	})
}

func channelToolGroupSummary(tools []channels.ToolSummary, active bool) string {
	var reads, edits, execs, searches, others, failed int
	for _, tl := range tools {
		st := strings.ToLower(tl.Status)
		if st == "failed" || st == "error" {
			failed++
		}
		switch strings.ToLower(tl.Kind) {
		case "read":
			reads++
		case "edit", "delete", "move":
			edits++
		case "execute":
			execs++
		case "search", "fetch":
			searches++
		default:
			others++
		}
	}
	var parts []string
	if reads > 0 {
		parts = append(parts, fmt.Sprintf(t("读 %d", "read %d"), reads))
	}
	if edits > 0 {
		parts = append(parts, fmt.Sprintf(t("改 %d", "edit %d"), edits))
	}
	if execs > 0 {
		parts = append(parts, fmt.Sprintf(t("执行 %d", "run %d"), execs))
	}
	if searches > 0 {
		parts = append(parts, fmt.Sprintf(t("搜索 %d", "search %d"), searches))
	}
	if others > 0 {
		parts = append(parts, fmt.Sprintf(t("工具 %d", "tools %d"), others))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf(t("%d 失败", "%d failed"), failed))
	}
	if len(parts) == 0 {
		if active {
			return fmt.Sprintf(t("正在执行 · %d 步", "Working · %d steps"), len(tools))
		}
		return fmt.Sprintf(t("调用了 %d 个工具", "%d tool call(s)"), len(tools))
	}
	prefix := ""
	if active {
		prefix = t("正在执行 · ", "Working · ")
	}
	return prefix + strings.Join(parts, " · ")
}

func firstLineCompact(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

const channelCodeBlockMaxHeight = 220

func channelCodeBlockHeader(lang, info string) string {
	rest := strings.TrimSpace(info)
	if lang != "" {
		rest = strings.TrimSpace(strings.TrimPrefix(rest, lang))
	}
	lower := strings.ToLower(rest)
	for _, prefix := range []string{"title=", "file=", "path="} {
		if strings.HasPrefix(lower, prefix) {
			rest = rest[len(prefix):]
			break
		}
	}
	rest = strings.Trim(rest, `"'`)
	if rest != "" {
		return rest
	}
	if lang != "" {
		return lang
	}
	return t("代码", "Code")
}

func channelCodeBlockOverflows(code string) bool {
	lines := strings.Split(strings.TrimRight(code, "\n"), "\n")
	if len(lines) > 10 {
		return true
	}
	for _, line := range lines {
		if len([]rune(line)) > 100 {
			return true
		}
	}
	return false
}

func (a *App) channelCodeBlock(c *ui.Context, b *markdown.CodeBlockView, msgID int64, p Palette) {
	if a.channels.expandedCodeBlocks == nil {
		a.channels.expandedCodeBlocks = map[string]bool{}
	}
	key := fmt.Sprintf("%d:%d", msgID, b.Index)
	expanded := a.channels.expandedCodeBlocks[key]
	code := b.Code()
	tall := channelCodeBlockOverflows(code)
	label := channelCodeBlockHeader(b.Language, b.Info)

	box := ui.Column(c).Direction(ui.LeftToRight).Background(p.Raised).Border(1, p.Hairline).
		Radius(8).AlignSelf(ui.Stretch).Clip()
	box.Children(func() {
		head := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Padding(4, 8)
		head.Children(func() {
			if svg := Chrome("folder"); svg != nil && label != b.Language {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted).Shrink(0)
			}
			ui.Text(c, label).Font(homeMonoFont).FontSize(10).FontWeight(500).TextColor(p.Ink).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(label)
			if tall {
				toggleLabel := t("展开全部代码", "Show all code")
				if expanded {
					toggleLabel = t("收起", "Collapse")
				}
				toggle := ui.ButtonBase(c.Key("ch-code-toggle:"+key)).Height(19).Padding(0, 6).Radius(5).
					Label(toggleLabel).Tooltip(toggleLabel)
				if toggle.Hovered() {
					toggle.Background(hexaAlpha(p.Ink, 0.06))
				}
				toggle.Children(func() {
					ui.Text(c, toggleLabel).FontSize(9.5).TextColor(p.Brand).SingleLine()
				})
				if toggle.Clicked() {
					a.channels.expandedCodeBlocks[key] = !expanded
				}
			}
			b.CopyButton(c)
		})
		ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
		if tall && !expanded {
			ui.Scroll(c).FillWidth().MaxHeight(channelCodeBlockMaxHeight).Children(func() {
				b.Body(c)
			})
		} else {
			b.Body(c)
		}
	})
}

func (a *App) channelMarkdownOptions(ch channels.Channel, top channels.Topic, msgID int64) *markdown.Options {
	p := a.palette
	theme := markdown.DefaultTheme(p.Theme())
	theme.Link = p.Brand
	theme.FontSize = 12.5
	theme.LineHeight = 1.55
	theme.BlockSpacing = 0.65
	theme.CodeBlockBackground = p.Raised
	theme.CodeBlockBorder = p.Hairline
	theme.CodeBlockRadius = 8
	theme.CodeFont = homeMonoFont
	return &markdown.Options{
		Theme:    theme,
		WrapCode: true,
		CodeBlock: func(c *ui.Context, b *markdown.CodeBlockView) {
			a.channelCodeBlock(c, b, msgID, p)
		},
		OnLink: func(url string) {
			if handle, ok := strings.CutPrefix(url, mentionScheme); ok {
				// Clicking an @member answers them, as the footer's reply does.
				if m, ok := ch.MemberByHandle(handle); ok {
					a.addChannelDraftMention(top.ID, m.ID)
				}
				return
			}
			if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "mailto:") {
				a.openPreviewLink(url)
			}
		},
	}
}

// channelApprovalCards renders pending permission/elicitation requests for the active topic.
func (a *App) channelApprovalCards(c *ui.Context, channelID, topicID string) {
	items := a.channelApprovalsForTopic(channelID, topicID)
	if len(items) == 0 {
		return
	}
	ch, _ := a.activeChannel()
	p := a.palette
	ui.Column(c).FillWidth().Padding(6, 16).Gap(6).
		Background(mixColor(p.Surface, p.Amber, 0.08)).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(mixColor(p.Hairline, p.Amber, 0.35))
		for idx, item := range items {
			loc := t("本地", "Local")
			if item.Remote != "" {
				loc = t("远端 · ", "Remote · ") + item.Remote
			}
			ui.Column(c.Key("ch-apr:"+item.MemberID)).FillWidth().Padding(8, 12).Radius(10).Gap(6).
				Background(p.Surface).Border(1, mixColor(p.Hairline, p.Amber, 0.45)).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					if svg := Chrome("lock"); svg != nil {
						ui.Icon(c, svg).Size(12, 12).TextColor(p.Amber)
					}
					AgentMark(c, item.AgentKind, 13, p.Ink)
					memberName := item.MemberLabel
					if memberName == "" {
						memberName = item.Handle
					}
					ui.Text(c, fmt.Sprintf("%s (%s)", memberName, loc)).FontSize(11.5).Bold().TextColor(p.Ink)
					ui.Spacer(c)
					if item.Request != nil {
						badge := t("等待权限审批", "Awaiting approval")
						if item.PendingCount > 1 {
							badge = fmt.Sprintf(t("等待权限审批 (%d)", "Awaiting approval (%d)"), item.PendingCount)
						}
						ui.Text(c, badge).FontSize(10.5).Bold().TextColor(p.Amber)
					} else {
						badge := t("等待你的回答", "Awaiting response")
						if item.PendingCount > 1 {
							badge = fmt.Sprintf(t("等待你的回答 (%d)", "Awaiting response (%d)"), item.PendingCount)
						}
						ui.Text(c, badge).FontSize(10.5).Bold().TextColor(p.Amber)
					}
				})
				if item.Request != nil {
					summary := agentApprovalSummary(item.Request.Request)
					if summary != "" {
						ui.Text(c, summary).Font(homeMonoFont).FontSize(11).TextColor(p.Muted).MaxLines(3)
					}
					ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						for _, opt := range item.Request.Request.Options {
							optID := opt.OptionID
							label := permissionOptionLabel(opt)
							if idx == 0 {
								switch strings.ToLower(opt.Kind) {
								case "allow_once":
									label += " ⌘↵"
								case "allow_always":
									label += " ⇧⌘↵"
								case "reject_once":
									label += " ⌘⌫"
								}
							}
							if strings.Contains(strings.ToLower(opt.Kind), "allow") {
								if ui.PrimaryButton(c, label).FontSize(11).Clicked() {
									a.channelApprove(item.ChannelID, item.TopicID, item.MemberID, optID)
								}
							} else {
								if ui.Button(c, label).FontSize(11).Clicked() {
									a.channelApprove(item.ChannelID, item.TopicID, item.MemberID, optID)
								}
							}
						}
						if len(item.Request.Request.Options) == 0 {
							allowLbl := t("允许", "Allow")
							denyLbl := t("拒绝", "Deny")
							if idx == 0 {
								allowLbl += " ⌘↵"
								denyLbl += " ⌘⌫"
							}
							if ui.PrimaryButton(c, allowLbl).FontSize(11).Clicked() {
								a.channelApprove(item.ChannelID, item.TopicID, item.MemberID, "allow_once")
							}
							if ui.Button(c, denyLbl).FontSize(11).Clicked() {
								a.channelApprove(item.ChannelID, item.TopicID, item.MemberID, "")
							}
						}
						ui.Spacer(c)
						if mem, ok := ch.MemberByID(item.MemberID); ok && !mem.AutoApprove {
							a.agentFooterAction(c, t("开启此成员自动审批", "Auto-approve member"), t("开启后自动放行该成员后续工具调用", "Enable auto-approve for this member"), func() {
								a.channelSetMemberAutoApprove(ch.ID, mem, true)
							})
						}
					})
				} else if item.Elicit != nil {
					ui.Text(c, item.Elicit.Request.Message).FontSize(11.5).TextColor(p.Ink).MaxLines(4)
					draft := ""
					if item.ElicitDraft != nil {
						draft = item.ElicitDraft["answer"]
					}
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &draft).Placeholder(t("输入回答…", "Type your answer…")).Grow(1)
						if item.ElicitDraft != nil {
							item.ElicitDraft["answer"] = draft
						}
						if ui.PrimaryButton(c, t("提交", "Submit")).FontSize(11).Clicked() {
							a.channelElicitAnswer(item.ChannelID, item.TopicID, item.MemberID, "accept", map[string]any{"answer": draft})
						}
						if ui.Button(c, t("跳过", "Decline")).FontSize(11).Clicked() {
							a.channelElicitAnswer(item.ChannelID, item.TopicID, item.MemberID, "decline", nil)
						}
					})
				}
			})
		}
	})
}

func (st *channelsState) draftPtr(topicID string) *string {
	if st.drafts == nil {
		st.drafts = map[string]*string{}
	}
	if p, ok := st.drafts[topicID]; ok && p != nil {
		return p
	}
	s := ""
	st.drafts[topicID] = &s
	return &s
}

func (st *channelsState) scrollPtr(topicID string) *ui.ScrollState {
	if st.scrolls == nil {
		st.scrolls = map[string]*ui.ScrollState{}
	}
	if s, ok := st.scrolls[topicID]; ok && s != nil {
		return s
	}
	s := &ui.ScrollState{}
	st.scrolls[topicID] = s
	return s
}

func (a *App) channelComposer(c *ui.Context, ch channels.Channel, top channels.Topic) {
	st := a.channels
	p := a.palette
	draftPtr := st.draftPtr(top.ID)
	selectedIDs := a.cleanDraftMentions(ch, top.ID)
	responded := channelRoundResponded(st.messages[top.ID])

	prefix, query, hasQuery := trailingMentionQuery(*draftPtr)
	var matches []channels.Member
	if hasQuery && st.mentionEsc[top.ID] != *draftPtr {
		matches = matchChannelMembers(ch.Members, query)
	}
	if len(matches) > 6 {
		matches = matches[:6]
	}
	menuOpen := len(matches) > 0
	if menuOpen {
		if st.mentionIdx < 0 {
			st.mentionIdx = 0
		}
		if st.mentionIdx >= len(matches) {
			st.mentionIdx = len(matches) - 1
		}
	} else {
		st.mentionIdx = 0
	}

	pickMemberFromMenu := func(m channels.Member) {
		trimmed := strings.TrimRight(prefix, " ")
		if trimmed != "" {
			trimmed += " "
		}
		*draftPtr = trimmed
		a.addChannelDraftMention(top.ID, m.ID)
		st.mentionIdx = 0
		delete(st.mentionEsc, top.ID)
		st.refocus = true
	}

	ui.Column(c.Key("ch-composer-wrap:"+top.ID)).FillWidth().Padding(8, 16, 14, 16).Gap(6).Children(func() {
		a.topicActionCard(c, ch, top)
		if len(ch.Members) > 0 {
			ui.Row(c.Key("ch-quick-strip:" + top.ID)).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("快捷 @：", "Mention:")).FontSize(10.5).TextColor(p.Faint)
				for _, m := range ch.Members {
					if !m.Enabled {
						continue
					}
					isPicked := a.hasChannelDraftMention(top.ID, m.ID)
					rt := channels.MemberRuntime{State: channels.MemberIdle}
					if st.hub != nil {
						rt = st.hub.MemberStatus(ch.ID, top.ID, m.ID)
					}
					var badges []string
					var badgeLabel string
					var badgeColor ui.Color
					switch {
					case rt.State == channels.MemberRunning:
						badges = append(badges, t("正在执行", "Running"))
						badgeLabel, badgeColor = t("执行中", "Running"), p.Brand
					case responded[m.ID]:
						badges = append(badges, t("已在本轮响应", "Responded this round"))
						badgeLabel, badgeColor = t("已响应", "Replied"), p.Green
					case ch.LeadMemberID == m.ID:
						badges = append(badges, t("当前主理", "Current lead"))
						badgeLabel, badgeColor = t("主理", "Lead"), p.Brand
					}
					if ch.LeadMemberID == m.ID && badgeLabel != t("主理", "Lead") {
						badges = append(badges, t("当前主理", "Current lead"))
					}
					if isPicked {
						badges = append(badges, t("已选择 @", "Mention selected"))
					}
					if rt.Queued > 0 {
						badges = append(badges, fmt.Sprintf(t("待发送 %d 条", "%d queued"), rt.Queued))
					}
					tag := "@" + m.Label()
					locHint := t("本地", "local")
					if m.Remote != "" {
						locHint = m.Remote
					}
					tip := fmt.Sprintf("@%s · %s · %s", m.Handle, locHint, m.WorkDir)
					if len(badges) > 0 {
						tip += "\n" + strings.Join(badges, " · ")
					}
					btn := ui.ButtonBase(c.Key("ch-qm:"+m.ID)).Height(22).Padding(0, 8).Radius(11).
						Label(tag).Tooltip(tip)
					if isPicked {
						btn.Background(hexaAlpha(p.Brand, 0.16)).Border(1, hexaAlpha(p.Brand, 0.45))
					} else if badgeLabel != "" {
						btn.Background(p.Chip)
						if btn.Hovered() {
							btn.Background(p.ChipHover)
						}
					} else {
						btn.Background(p.Chip)
						if btn.Hovered() {
							btn.Background(p.ChipHover)
						}
					}
					btn.Children(func() {
						ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
							AgentMark(c, m.AgentKind, 11, p.Ink)
							ink := p.Ink
							if isPicked {
								ink = p.Brand
							} else if badgeLabel != "" {
								ink = p.Muted
							}
							ui.Text(c, tag).FontSize(10.5).TextColor(ink).SingleLine()
							ui.Text(c, locHint).FontSize(9.5).TextColor(p.Faint).SingleLine()
							if badgeLabel != "" {
								ui.Row(c).Height(15).Padding(0, 4).Radius(4).Background(hexaAlpha(badgeColor, 0.14)).
									AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(c, badgeLabel).FontSize(8.5).FontWeight(600).TextColor(badgeColor).SingleLine()
								})
							}
							if rt.Queued > 0 {
								ui.Row(c).Height(15).Padding(0, 4).Radius(4).Background(hexaAlpha(p.Amber, 0.16)).
									AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(c, fmt.Sprintf(t("队列 %d", "Q %d"), rt.Queued)).FontSize(8.5).FontWeight(600).TextColor(p.Amber).SingleLine()
								})
							}
						})
					})
					if btn.Clicked() {
						a.toggleChannelDraftMention(top.ID, m.ID)
					}
				}
			})
		}

		card := ui.Column(c.Key("ch-composer-card:"+top.ID)).FillWidth().Padding(10, 12).Radius(12).Gap(8).
			Background(p.Surface).Border(1, p.Edge)
		if card.FileDragOver() {
			card.Border(1, p.Brand)
		}
		if dropped := card.DroppedFiles(); len(dropped) > 0 {
			a.channelAddImageFiles(top.ID, dropped)
		}
		card.Children(func() {
			if len(selectedIDs) > 0 {
				ui.Row(c.Key("ch-sel-row:" + top.ID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					for _, mid := range selectedIDs {
						m, ok := ch.MemberByID(mid)
						if !ok {
							continue
						}
						loc := t("本地", "local")
						if m.Remote != "" {
							loc = m.Remote
						}
						removed := false
						ui.Row(c.Key("ch-sel-mem:"+m.ID)).Height(24).Padding(0, 6, 0, 8).Gap(5).Radius(12).
							Background(hexaAlpha(p.Brand, 0.14)).
							Border(1, hexaAlpha(p.Brand, 0.40)).
							AlignItems(ui.Center).Children(func() {
							AgentMark(c, m.AgentKind, 12, p.Brand)
							ui.Text(c, "@"+m.Label()).FontSize(11).FontWeight(600).TextColor(p.Brand).SingleLine()
							ui.Text(c, loc).FontSize(9.5).TextColor(p.Muted).SingleLine()
							xBtn := ui.ButtonBase(c.Key("ch-sel-rm:" + m.ID)).Width(16).Height(16).Radius(8).
								Justify(ui.Center).AlignItems(ui.Center).Label(t("移除", "Remove"))
							if xBtn.Hovered() {
								xBtn.Background(hexaAlpha(p.Brand, 0.18))
							}
							xBtn.Children(func() {
								if svg := Chrome("x"); svg != nil {
									ui.Icon(c, svg).Size(9, 9).TextColor(p.Brand)
								}
							})
							if xBtn.Clicked() {
								removed = true
							}
						})
						if removed {
							a.removeChannelDraftMention(top.ID, m.ID)
						}
					}
				})
			}
			if imgs := st.draftImages[top.ID]; len(imgs) > 0 {
				removeIdx := -1
				ui.Row(c.Key("ch-img-row:" + top.ID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					for i, att := range imgs {
						idx := i
						a.channelImageChip(c, fmt.Sprintf("chimg:%s:%d", top.ID, i), att.Name, att.Data, att.MimeType, func() { removeIdx = idx })
					}
				})
				if removeIdx >= 0 {
					st.draftImages[top.ID] = append(imgs[:removeIdx], imgs[removeIdx+1:]...)
				}
			}
			a.channelComposerQueueTray(c, ch, top)

			placeholder := fmt.Sprintf(
				t("在「%s」发消息，输入 @ 选择成员（支持方向键，Enter 发送）…", "Message in \"%s\", type @ to pick members (Enter to send)…"),
				top.Title,
			)
			if len(selectedIDs) > 0 {
				placeholder = t("输入要发给上述 @成员 的消息（Enter 发送，空内容按退格移除最后一个 @成员）…", "Type message for the @mentioned member(s) above (Enter to send, Backspace when empty removes last)…")
			} else if ch.LeadMemberID != "" {
				if lead, ok := ch.MemberByID(ch.LeadMemberID); ok {
					placeholder = fmt.Sprintf(
						t("在「%s」发消息（不 @ 时由 @%s 主理，Enter 发送）…", "Message in \"%s\" (defaults to @%s, Enter to send)…"),
						top.Title, lead.Label(),
					)
				}
			}
			input := ui.TextAreaBase(c.Key("ch-draft:"+top.ID), draftPtr).Lines(2, 6).
				FontSize(13.5).LineHeight(1.5).FillWidth().
				Placeholder(placeholder).PlaceholderColor(p.Faint)
			input.OnPaste(func(string) bool { return a.channelPaste(c, top.ID) })
			if st.refocus {
				input.Focus()
				st.refocus = false
			}

			input.OnTextKey(func(k ui.TextKey) bool {
				curPrefix, curQuery, curHas := trailingMentionQuery(*draftPtr)
				var curMatches []channels.Member
				if curHas && st.mentionEsc[top.ID] != *draftPtr {
					curMatches = matchChannelMembers(ch.Members, curQuery)
				}
				if len(curMatches) > 6 {
					curMatches = curMatches[:6]
				}
				if len(curMatches) > 0 && k.Mods == 0 {
					switch k.Key {
					case ui.KeyDown:
						st.mentionIdx = (st.mentionIdx + 1) % len(curMatches)
						return true
					case ui.KeyUp:
						st.mentionIdx = (st.mentionIdx - 1 + len(curMatches)) % len(curMatches)
						return true
					case ui.KeyEnter, ui.KeyTab:
						idx := st.mentionIdx
						if idx < 0 || idx >= len(curMatches) {
							idx = 0
						}
						trimmed := strings.TrimRight(curPrefix, " ")
						if trimmed != "" {
							trimmed += " "
						}
						*draftPtr = trimmed
						a.addChannelDraftMention(top.ID, curMatches[idx].ID)
						st.mentionIdx = 0
						delete(st.mentionEsc, top.ID)
						st.refocus = true
						return true
					case ui.KeyEscape:
						st.mentionEsc[top.ID] = *draftPtr
						return true
					}
				}
				if strings.TrimSpace(*draftPtr) == "" {
					if k.Mods == ui.Cmd && k.Key == ui.KeyEnter && a.channelQuickApproveActive("allow_once") {
						return true
					}
					if k.Mods == ui.Cmd|ui.Shift && k.Key == ui.KeyEnter && a.channelQuickApproveActive("allow_always") {
						return true
					}
					if k.Mods == ui.Cmd && k.Key == ui.KeyBackspace && a.channelQuickApproveActive("reject") {
						return true
					}
				}
				if k.Mods == 0 && k.Key == ui.KeyBackspace && *draftPtr == "" && len(st.draftMentions[top.ID]) > 0 {
					cur := st.draftMentions[top.ID]
					a.removeChannelDraftMention(top.ID, cur[len(cur)-1])
					return true
				}
				if k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Cmd) {
					a.sendChannelDraftWithMode(ch.ID, top.ID, k.Mods == ui.Cmd)
					return true
				}
				return false
			})

			if menuOpen {
				open := true
				ui.PopoverBase(c.Key("ch-mention-pop:"+top.ID), input, &open, func(panel ui.Element) {
					panel.Width(460).Padding(5).Radius(10).Background(p.Surface).
						Border(1, p.Edge).Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).Clip()
					panel.AttachTo(input, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(8, 0, 0, 0)
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						for i, m := range matches {
							selected := i == st.mentionIdx
							row := ui.Row(c.Key("ch-ac:"+m.ID)).FillWidth().Padding(6, 8).Gap(8).Radius(7).AlignItems(ui.Center)
							if selected {
								row.Background(hexaAlpha(p.Brand, 0.13)).Border(1, hexaAlpha(p.Brand, 0.30))
							} else if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								AgentMark(c, m.AgentKind, 14, p.Ink)
								ui.Text(c, m.Label()).FontSize(12).Bold().TextColor(p.Ink)
								if !strings.EqualFold(m.Label(), m.Handle) {
									ui.Text(c, "@"+m.Handle).FontSize(10.5).TextColor(p.Faint)
								}
								loc := t("本地", "Local")
								locColor := p.Green
								if m.Remote != "" {
									loc = m.Remote
									locColor = p.Brand
								}
								ui.Row(c).Height(17).Padding(0, 5).Radius(5).Background(hexaAlpha(locColor, 0.14)).
									AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(c, loc).FontSize(9.5).FontWeight(500).TextColor(locColor)
								})
								if m.Role != "" {
									ui.Text(c, m.Role).FontSize(10.5).TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…")
								}
							})
							if row.Clicked() {
								pickMemberFromMenu(m)
							}
						}
						ui.Row(c).FillWidth().Padding(2, 6, 0, 6).Children(func() {
							ui.Text(c, t("↑↓ 方向键选择 · Enter/Tab 确认 · Esc 关闭", "↑↓ Select · Enter/Tab Confirm · Esc Close")).
								FontSize(9.5).TextColor(p.Faint)
						})
					})
				})
				if !open {
					st.mentionEsc[top.ID] = *draftPtr
				}
			}

			ui.Row(c.Key("ch-composer-foot:" + top.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				canSend := strings.TrimSpace(*draftPtr) != "" || len(st.draftImages[top.ID]) > 0
				busy := 0
				if canSend {
					for _, target := range a.channelDraftTargets(ch, *draftPtr, selectedIDs) {
						if st.hub == nil {
							break
						}
						rt := st.hub.MemberStatus(ch.ID, top.ID, target.ID)
						if rt.State == channels.MemberRunning || rt.State == channels.MemberNeedsInput {
							busy++
						}
					}
				}
				hint := t("话题上下文独立 · 支持 @多成员 并行触发", "Isolated topic context · mention multiple @members")
				if busy > 0 {
					hint = fmt.Sprintf(t("目标成员执行中（%d）：Enter 加入等待队列 · ⌘Enter 立即发送", "%d target(s) busy: Enter queues · ⌘Enter sends now"), busy)
				} else if st.hub != nil && st.hub.IsTopicPaused(top.ID) {
					hint = t("自动接力已暂停 · 发送新消息将自动恢复", "Auto-relay paused · sending resumes")
				}
				ui.Text(c, hint).FontSize(10.5).TextColor(p.Faint).Grow(1).SingleLine().Ellipsis("…")
				pick := ui.ButtonBase(c.Key("ch-pick-img:"+top.ID)).Height(22).Padding(0, 8).Radius(11).
					Label(t("图片", "Image")).Tooltip(t("粘贴、拖入或选择图片", "Paste, drop or pick pictures"))
				pick.Background(p.Chip)
				if pick.Hovered() {
					pick.Background(p.ChipHover)
				}
				pick.Children(func() {
					ui.Text(c, t("图片", "Image")).FontSize(10.5).TextColor(p.Muted)
				})
				if pick.Clicked() {
					a.channelPickImages(top.ID)
				}
				if busy > 0 {
					nowBtn := ui.ButtonBase(c.Key("ch-send-now:"+top.ID)).Height(24).Padding(0, 10).Radius(12).
						Label(t("立即发送", "Send now")).Tooltip(t("打断目标成员当前轮并立即发送", "Interrupt the target member and send this now")).
						Disabled(!canSend)
					nowBtn.Background(hexaAlpha(p.Amber, 0.16)).Border(1, hexaAlpha(p.Amber, 0.45))
					if nowBtn.Hovered() {
						nowBtn.Background(hexaAlpha(p.Amber, 0.26))
					}
					nowBtn.Children(func() {
						ui.Text(c, t("立即发送", "Send now")).FontSize(10.5).FontWeight(600).TextColor(p.Amber)
					})
					if nowBtn.Clicked() && canSend {
						a.sendChannelDraftWithMode(ch.ID, top.ID, true)
					}
				}
				sendLabel := t("发送", "Send")
				if busy > 0 {
					sendLabel = t("等待发送", "Wait")
				}
				sendBtn := ui.PrimaryButton(c, sendLabel).FontSize(11.5).Disabled(!canSend)
				if sendBtn.Clicked() && canSend {
					a.sendChannelDraftWithMode(ch.ID, top.ID, false)
				}
			})
		})
	})
}

func channelMemberLabel(ch channels.Channel, handleOrName string) string {
	if m, ok := ch.MemberByHandle(handleOrName); ok {
		return m.Label()
	}
	want := channels.NormalizeHandle(handleOrName)
	for _, m := range ch.Members {
		if strings.EqualFold(channels.NormalizeHandle(m.DisplayName), want) {
			return m.Label()
		}
	}
	return handleOrName
}

func channelMemberKind(ch channels.Channel, handleOrName string) string {
	if m, ok := ch.MemberByHandle(handleOrName); ok {
		return m.AgentKind
	}
	want := channels.NormalizeHandle(handleOrName)
	for _, m := range ch.Members {
		if strings.EqualFold(channels.NormalizeHandle(m.DisplayName), want) {
			return m.AgentKind
		}
	}
	return ""
}

func (a *App) cleanDraftMentions(ch channels.Channel, topicID string) []string {
	if a.channels == nil {
		return nil
	}
	raw := a.channels.draftMentions[topicID]
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		if m, ok := ch.MemberByID(id); ok && m.Enabled {
			out = append(out, id)
		}
	}
	a.channels.draftMentions[topicID] = out
	return out
}

func (a *App) hasChannelDraftMention(topicID, memberID string) bool {
	if a.channels == nil {
		return false
	}
	for _, id := range a.channels.draftMentions[topicID] {
		if id == memberID {
			return true
		}
	}
	return false
}

func (a *App) addChannelDraftMention(topicID, memberID string) {
	if a.channels == nil || topicID == "" || memberID == "" {
		return
	}
	if a.channels.draftMentions == nil {
		a.channels.draftMentions = map[string][]string{}
	}
	if !a.hasChannelDraftMention(topicID, memberID) {
		a.channels.draftMentions[topicID] = append(a.channels.draftMentions[topicID], memberID)
	}
	a.channels.refocus = true
}

func (a *App) removeChannelDraftMention(topicID, memberID string) {
	if a.channels == nil {
		return
	}
	cur := a.channels.draftMentions[topicID]
	out := cur[:0]
	for _, id := range cur {
		if id != memberID {
			out = append(out, id)
		}
	}
	a.channels.draftMentions[topicID] = out
	a.channels.refocus = true
}

func (a *App) toggleChannelDraftMention(topicID, memberID string) {
	if a.hasChannelDraftMention(topicID, memberID) {
		a.removeChannelDraftMention(topicID, memberID)
	} else {
		a.addChannelDraftMention(topicID, memberID)
	}
}

func (a *App) insertChannelMention(channelID, topicID, handle string) {
	if a.channels == nil {
		return
	}
	for _, ch := range a.channels.list {
		if ch.ID == channelID {
			if m, ok := ch.MemberByHandle(handle); ok {
				a.addChannelDraftMention(topicID, m.ID)
				return
			}
		}
	}
	ptr := a.channels.draftPtr(topicID)
	*ptr = appendMention(*ptr, handle)
	a.channels.refocus = true
}

func appendMention(draft, handle string) string {
	token := "@" + channels.NormalizeHandle(handle) + " "
	if strings.TrimSpace(draft) == "" {
		return token
	}
	if strings.HasSuffix(draft, " ") || strings.HasSuffix(draft, "\n") {
		return draft + token
	}
	return draft + " " + token
}

func trailingMentionQuery(draft string) (prefix, query string, ok bool) {
	idx := strings.LastIndex(draft, "@")
	if idx < 0 {
		return "", "", false
	}
	tail := draft[idx+1:]
	if strings.ContainsAny(tail, " \t\n\r") {
		return "", "", false
	}
	if idx > 0 {
		prev := draft[idx-1]
		if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') {
			return "", "", false
		}
	}
	return draft[:idx], tail, true
}

func matchChannelMembers(members []channels.Member, query string) []channels.Member {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []channels.Member
	for _, m := range members {
		if !m.Enabled {
			continue
		}
		if q == "" ||
			strings.Contains(strings.ToLower(m.Handle), q) ||
			strings.Contains(strings.ToLower(m.DisplayName), q) ||
			strings.Contains(strings.ToLower(m.Role), q) {
			out = append(out, m)
		}
	}
	return out
}

func (a *App) channelDraftTargets(ch channels.Channel, text string, explicit []string) []channels.Member {
	var targets []channels.Member
	seen := map[string]bool{}
	add := func(m channels.Member) {
		if !m.Enabled || seen[m.ID] {
			return
		}
		seen[m.ID] = true
		targets = append(targets, m)
	}
	for _, id := range explicit {
		if m, ok := ch.MemberByID(id); ok {
			add(m)
		}
	}
	for _, m := range channels.ExtractMentions(text, ch.Members, "") {
		add(m)
	}
	if len(targets) == 0 {
		if lead, ok := ch.MemberByID(ch.LeadMemberID); ok {
			add(lead)
		}
	}
	return targets
}

func (a *App) channelComposerQueueTray(c *ui.Context, ch channels.Channel, top channels.Topic) {
	st := a.channels
	if st == nil || st.hub == nil {
		return
	}
	type queueEntry struct {
		member channels.Member
		item   channels.QueuedMemberMessage
	}
	var entries []queueEntry
	for _, m := range ch.Members {
		if !m.Enabled {
			continue
		}
		rt := st.hub.MemberStatus(ch.ID, top.ID, m.ID)
		for _, item := range rt.Queue {
			entries = append(entries, queueEntry{member: m, item: item})
		}
	}
	if len(entries) == 0 {
		return
	}
	p := a.palette
	ui.Column(c.Key("ch-queue-tray:"+top.ID)).FillWidth().Padding(6, 8).Radius(9).Gap(3).
		Background(p.Raised).Border(1, p.Hairline).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(t("成员跟进队列 · %d 条待发送", "Member queue · %d waiting"), len(entries))).
				FontSize(10.5).Bold().TextColor(p.Ink)
			ui.Text(c, t("本轮结束后依次发送", "Runs after current turn")).
				FontSize(9.5).TextColor(p.Faint).Grow(1).SingleLine().Ellipsis("…")
		})
		for _, entry := range entries {
			textPreview := strings.Join(strings.Fields(entry.item.Text), " ")
			if textPreview == "" {
				textPreview = t("自动接力触发", "Auto relay")
			}
			ui.Row(c.Key("ch-qitem:" + entry.member.ID + ":" + entry.item.ID)).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				AgentMark(c, entry.member.AgentKind, 11, p.Ink)
				ui.Text(c, entry.member.Label()).FontSize(10.5).FontWeight(600).TextColor(p.Ink).SingleLine()
				if entry.item.Images > 0 {
					ui.Row(c).Height(15).Padding(0, 4).Radius(4).Background(hexaAlpha(p.Brand, 0.14)).
						AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, fmt.Sprintf(t("图 %d", "Img %d"), entry.item.Images)).FontSize(8.5).TextColor(p.Brand)
					})
				}
				ui.Text(c, textPreview).FontSize(10.5).TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…").Tooltip(entry.item.Text)
				promote := ui.ButtonBase(c.Key("ch-q-promote:"+entry.member.ID+":"+entry.item.ID)).
					Height(20).Padding(0, 6).Radius(6).Label(t("立即发送", "Send now")).
					Tooltip(t("打断当前轮并立即发送这条消息", "Interrupt current turn and send this now"))
				if promote.Hovered() {
					promote.Background(hexaAlpha(p.Amber, 0.14))
				}
				promote.Children(func() {
					ui.Text(c, t("立即发送", "Send now")).FontSize(10).FontWeight(600).TextColor(p.Amber).SingleLine()
				})
				if promote.Clicked() {
					st.hub.PromoteQueued(ch.ID, top.ID, entry.member.ID, entry.item.ID)
					a.refreshChannelsCache(ch.ID, top.ID)
				}
				remove := ui.ButtonBase(c.Key("ch-q-remove:"+entry.member.ID+":"+entry.item.ID)).
					Height(20).Padding(0, 6).Radius(6).Label(t("取消", "Cancel")).
					Tooltip(t("从等待队列移除这条消息", "Remove this message from the queue"))
				if remove.Hovered() {
					remove.Background(p.Chip)
				}
				remove.Children(func() {
					ui.Text(c, t("取消", "Cancel")).FontSize(10).TextColor(p.Muted).SingleLine()
				})
				if remove.Clicked() {
					st.hub.RemoveQueued(ch.ID, top.ID, entry.member.ID, entry.item.ID)
					a.refreshChannelsCache(ch.ID, top.ID)
				}
			})
		}
	})
}

func (a *App) sendChannelDraft(channelID, topicID string) {
	a.sendChannelDraftWithMode(channelID, topicID, false)
}

func (a *App) sendChannelDraftWithMode(channelID, topicID string, immediate bool) {
	st := a.channels
	if st == nil || st.hub == nil || st.store == nil {
		return
	}
	ptr := st.draftPtr(topicID)
	text := strings.TrimSpace(*ptr)
	imgs := st.draftImages[topicID]
	if text == "" && len(imgs) == 0 {
		return
	}
	explicit := append([]string(nil), st.draftMentions[topicID]...)
	*ptr = ""
	st.draftMentions[topicID] = nil
	st.draftImages[topicID] = nil
	delete(st.mentionEsc, topicID)
	images := make([]acp.Image, 0, len(imgs))
	for _, att := range imgs {
		if att.IsImage {
			images = append(images, acp.Image{MimeType: att.MimeType, Data: att.Data})
		}
	}

	ch, err := st.store.GetChannel(channelID)
	if err != nil {
		a.err = err.Error()
		return
	}

	actualTopicID := topicID
	if isDraftTopicID(topicID) {
		title, kind := channels.InferTopicMeta(text, ch.Members)
		created, err := st.store.CreateTopic(channels.Topic{
			ChannelID: channelID,
			Title:     title,
			Kind:      kind,
			Status:    channels.TopicOpen,
		})
		if err != nil {
			a.err = err.Error()
			return
		}
		actualTopicID = created.ID
		st.draftTopicChannelID = ""
		st.activeTopicID = created.ID
		if st.activeTopicByChannel == nil {
			st.activeTopicByChannel = map[string]string{}
		}
		st.activeTopicByChannel[channelID] = created.ID
		// Ask the first responding ACP member (@Mac / @Dev) to refine the topic
		// title and category inline via [[topic:kind|title]].
		st.hub.MarkTopicAutoTitle(created.ID, title)
	} else if top, ok := ch.TopicByID(topicID); ok && top.Title == "默认对话" && len(st.messages[topicID]) == 0 {
		// Also auto-name and classify an untouched default topic on its first message.
		title, kind := channels.InferTopicMeta(text, ch.Members)
		top.Title = title
		top.Kind = kind
		if _, err := st.store.UpdateTopic(top); err == nil {
			st.hub.MarkTopicAutoTitle(top.ID, title)
		}
	}

	if _, err := st.hub.SendUserMessageWithOptions(context.Background(), channelID, actualTopicID, text, explicit, images, immediate); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(channelID, actualTopicID)
}

// channelsDock renders the right sidebar in Channels mode: current topic card,
// channel shared settings, shared ACP member roster, and reserved external slot.
func (a *App) channelsDock(c *ui.Context) {
	a.ensureChannelsLoaded()
	p := a.palette
	ch, top, ok := a.activeTopic()

	ui.Row(c).Height(dockRowHeight).Padding(0, 10).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, t("话题与频道成员", "Topic & Members")).FontSize(12).Bold().TextColor(p.Ink).Grow(1).SingleLine()
		a.dockCloseButton(c)
	})
	if !ok {
		ui.Text(c, t("选择或创建一个频道后，在这里管理话题与共享成员。", "Select or create a channel to manage topics and shared members.")).
			FontSize(11.5).TextColor(p.Muted)
		return
	}

	ui.Scroll(c.Key("ch-dock:"+top.ID)).Grow(1).MinHeight(0).FillWidth().Padding(0, 10, 0, 10).Gap(10).Children(func() {
		// 1. Current topic card (or draft hint while composing a brand-new topic).
		if isDraftTopicID(top.ID) {
			ui.Column(c).FillWidth().Padding(10).Radius(10).Gap(5).
				Background(p.Surface).Border(1, p.Hairline).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					if svg := Chrome("sparkles"); svg != nil {
						ui.Icon(c, svg).Size(12, 12).TextColor(p.Brand)
					}
					ui.Text(c, t("新话题（自动命名与分类）", "New Topic (Auto-titled)")).FontSize(11).Bold().TextColor(p.Brand)
				})
				ui.Text(c, t("发第一条消息后，会由响应的成员自动提炼标题与分类（需求 / Bug / 排查 / 常规），也可以随时手动微调。", "Send the first message and the responding member will automatically title and classify this topic.")).
					FontSize(10.5).TextColor(p.Muted)
			})
		} else {
			ui.Column(c).FillWidth().Padding(10).Radius(10).Gap(7).
				Background(p.Surface).Border(1, p.Hairline).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, t("当前话题", "Current Topic")).FontSize(10.5).Bold().TextColor(p.Muted).Grow(1)
					if ui.Button(c, t("编辑", "Edit")).FontSize(10).Clicked() {
						a.openEditTopicModal(top)
					}
					if ui.Button(c, t("删除", "Delete")).FontSize(10).Clicked() {
						a.channels.confirmDeleteTopicID = top.ID
						a.channels.confirmDeleteTopicTitle = top.Title
					}
				})
				ui.Text(c, top.Title).FontSize(12.5).Bold().TextColor(p.Ink).MaxLines(2).Tooltip(top.Title)
				if top.Description != "" {
					ui.Text(c, top.Description).FontSize(10.5).TextColor(p.Faint).MaxLines(3)
				}
				a.topicVerifyRow(c, ch, top)
				// Quick kind switcher pills.
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					for _, k := range []channels.TopicKind{channels.TopicFeature, channels.TopicBug, channels.TopicInvestigate, channels.TopicGeneral} {
						label, tint := topicKindMeta(k, p)
						active := top.Kind == k
						btn := ui.ButtonBase(c.Key("top-kind:"+string(k))).Height(21).Padding(0, 7).Radius(5).Label(label)
						if active {
							btn.Background(hexaAlpha(tint, 0.16)).Border(1, tint)
						} else {
							btn.Background(p.Chip)
							if btn.Hovered() {
								btn.Background(p.ChipHover)
							}
						}
						btn.Children(func() {
							col := p.Muted
							if active {
								col = tint
							}
							ui.Text(c, label).FontSize(10).FontWeight(500).TextColor(col)
						})
						if btn.Clicked() && !active {
							top.Kind = k
							a.saveTopicQuickUpdate(top)
						}
					}
				})
			})
		}

		// 2. Shared channel settings card.
		ui.Column(c).FillWidth().Padding(10).Radius(10).Gap(8).
			Background(p.Surface).Border(1, p.Hairline).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, "# "+ch.Name).FontSize(12.5).Bold().TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…")
				if ui.Button(c, t("编辑", "Edit")).FontSize(10).Clicked() {
					a.openEditChannelModal(ch)
				}
				if ui.Button(c, t("删除", "Delete")).FontSize(10).Clicked() {
					a.channels.confirmDeleteID = ch.ID
					a.channels.confirmDeleteName = ch.Name
				}
			})
			ui.Text(c, fmt.Sprintf(t("所属项目：%s · 所有话题共享下列成员", "Project: %s · members shared across topics"), ch.ProjectKey)).
				FontSize(10.5).TextColor(p.Muted)

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, t("默认主理人（不 @ 时由谁分派）", "Default Lead (routes un-@'d messages)")).FontSize(10.5).TextColor(p.Muted)
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					a.channelLeadPill(c, ch, "", t("无（仅 @ 触发）", "None (@ only)"))
					for _, m := range ch.Members {
						if !m.Enabled {
							continue
						}
						a.channelLeadPill(c, ch, m.ID, m.Label())
					}
				})
			})

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, t("最大自动接力轮次", "Max auto-relay hops")).FontSize(10.5).TextColor(p.Muted).Grow(1)
				hops := ch.EffectiveMaxAutoHops()
				if ui.Button(c, "-").FontSize(10.5).Disabled(hops <= 1).Clicked() && hops > 1 {
					ch.MaxAutoHops = hops - 1
					a.saveChannelQuickUpdate(ch)
				}
				ui.Text(c, fmt.Sprint(hops)).FontSize(11.5).Bold().TextColor(p.Ink)
				if ui.Button(c, "+").FontSize(10.5).Disabled(hops >= channels.MaxAutoHopsLimit).Clicked() && hops < channels.MaxAutoHopsLimit {
					ch.MaxAutoHops = hops + 1
					a.saveChannelQuickUpdate(ch)
				}
			})
		})

		// 3. Hard prohibitions: what a machine must never do, above the roster
		// it governs.
		a.channelPoliciesSection(c, ch)

		// 4. Shared members roster section.
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, fmt.Sprintf(t("频道共享成员（%d）", "Shared Members (%d)"), len(ch.Members))).
				FontSize(11.5).Bold().TextColor(p.Ink).Grow(1)
			if ui.PrimaryButton(c, t("+ 添加成员", "+ Add member")).FontSize(10.5).Clicked() {
				a.openAddMemberModal(ch.ID)
			}
		})

		if len(ch.Members) == 0 {
			ui.Column(c).FillWidth().Padding(12).Radius(10).Gap(6).
				Background(p.Surface).Border(1, p.Hairline).Children(func() {
				ui.Text(c, t("还没有成员", "No members yet")).FontSize(11.5).Bold().TextColor(p.Muted)
				ui.Text(c, t("添加一次即可在当前频道的所有需求/Bug 话题中复用，改人设/职责全频道同步生效。", "Add members once and reuse them across every feature/bug topic in this channel.")).
					FontSize(10.5).TextColor(p.Faint)
			})
		} else {
			for _, m := range ch.Members {
				a.channelMemberDockCard(c, ch, top, m)
			}
		}

		// 4. Reserved external bot / IM channel adapter section.
		ui.Column(c).FillWidth().Padding(10).Radius(10).Gap(4).
			Background(p.Surface).Border(1, p.Hairline).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, t("外部机器人通道", "External Channels")).FontSize(11).Bold().TextColor(p.Ink).Grow(1)
				ui.Row(c).Height(18).Padding(0, 6).Radius(6).Background(p.Chip).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("已预留", "Reserved")).FontSize(9.5).TextColor(p.Muted)
				})
			})
			ui.Text(c, t("已预留飞书 / Slack / 企微等外部消息通道适配器接口与群绑定存储，后续版本直接接入。", "ChannelAdapter interface and binding storage are reserved for future Feishu / Slack / WeCom bot bridges.")).
				FontSize(10.5).TextColor(p.Faint)
		})
	})
}

func (a *App) channelLeadPill(c *ui.Context, ch channels.Channel, memberID, label string) {
	p := a.palette
	active := ch.LeadMemberID == memberID
	btn := ui.ButtonBase(c.Key("ch-lead:"+memberID)).Height(22).Padding(0, 8).Radius(6).Label(label)
	if active {
		btn.Background(hexaAlpha(p.Brand, 0.16)).Border(1, p.Brand)
	} else {
		btn.Background(p.Chip)
		if btn.Hovered() {
			btn.Background(p.ChipHover)
		}
	}
	btn.Children(func() {
		col := p.Muted
		if active {
			col = p.Brand
		}
		ui.Text(c, label).FontSize(10.5).TextColor(col).SingleLine()
	})
	if btn.Clicked() && !active {
		ch.LeadMemberID = memberID
		a.saveChannelQuickUpdate(ch)
	}
}

func (a *App) saveChannelQuickUpdate(ch channels.Channel) {
	if a.channels == nil || a.channels.store == nil {
		return
	}
	if _, err := a.channels.store.UpdateChannel(ch); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(ch.ID, a.channels.activeTopicID)
}

func (a *App) saveTopicQuickUpdate(top channels.Topic) {
	if a.channels == nil || a.channels.store == nil {
		return
	}
	if _, err := a.channels.store.UpdateTopic(top); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(top.ChannelID, top.ID)
}

func (a *App) channelMemberDockCard(c *ui.Context, ch channels.Channel, top channels.Topic, m channels.Member) {
	p := a.palette
	rt := channels.MemberRuntime{State: channels.MemberIdle}
	if a.channels != nil && a.channels.hub != nil {
		rt = a.channels.hub.MemberStatus(ch.ID, top.ID, m.ID)
	}
	if a.channels.expandedMembers == nil {
		a.channels.expandedMembers = map[string]bool{}
	}
	open := a.channels.expandedMembers[m.ID]

	// Collapsed by default: one compact line (logo + name -- spacer -- state)
	// so a big roster still fits; clicking the header toggles the details.
	card := ui.Column(c.Key("ch-mem-card:"+m.ID)).FillWidth().Radius(10).Gap(4).Padding(6).
		Background(p.Surface).Border(1, p.Hairline)
	// The whole card answers the pointer, not just the header line: a clear
	// plate and a brand-tinted edge make the clickable target obvious.
	if card.Hovered() {
		card.Background(p.Hover).Border(1, hexaAlpha(p.Brand, 0.5))
	}
	card.Children(func() {
		header := ui.Row(c.Key("ch-mem-head:"+m.ID)).FillWidth().Gap(5).Padding(2, 4).Radius(7).AlignItems(ui.Center)
		tip := t("点击展开成员详情", "Click to expand member details")
		if open {
			tip = t("点击收起成员详情", "Click to collapse member details")
		} else if detail := memberFullDetail(m); detail != "" {
			tip = detail + "\n" + tip
		}
		header.Tooltip(tip)
		// No fill of its own: the card is the click target, and an inner band sat
		// inside both paddings, so the hover read as a narrow strip with a dark
		// gap above and below instead of lighting the whole row.
		header.Children(func() {
			AgentMark(c, m.AgentKind, 15, p.Ink)
			ui.Text(c, m.Label()).FontSize(11.5).Bold().TextColor(p.Ink).SingleLine().Ellipsis("…")
			if ch.LeadMemberID == m.ID {
				ui.Text(c, t("主理", "Lead")).FontSize(9.5).Bold().TextColor(p.Brand).Shrink(0)
			}
			// Only the exception is labelled: executing is the default,
			// so a badge on every row would be noise.
			if !m.Executes() {
				badgeTint := p.Purple
				badge := t("判断", "Judge")
				if channels.NormalizeMemberKind(m.Kind) == channels.MemberDesign {
					badgeTint = p.Cyan
					badge = t("设计", "Design")
				}
				ui.Row(c).Height(15).Padding(0, 4).Radius(4).Background(hexaAlpha(badgeTint, 0.16)).
					AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, badge).FontSize(8.5).FontWeight(600).TextColor(badgeTint)
				})
			}
			sub := m.AgentKind
			if m.Handle != "" {
				sub = "@" + m.Handle + " · " + m.AgentKind
			}
			ui.Text(c, sub).FontSize(10).TextColor(p.Faint).Grow(1).SingleLine().Ellipsis("…")
			stateLabel, stateColor := memberStateBadge(rt.State, p)
			if rt.Queued > 0 {
				stateLabel = fmt.Sprintf(t("%s · 队列 %d", "%s · %d queued"), stateLabel, rt.Queued)
				stateColor = p.Amber
			}
			ui.Row(c).Height(18).Padding(0, 6).Radius(8).Background(hexaAlpha(stateColor, 0.14)).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, stateLabel).FontSize(9.5).FontWeight(500).TextColor(stateColor)
			})
		})
		if header.Clicked() {
			a.channels.expandedMembers[m.ID] = !open
		}

		locTag := t("本地", "Local")
		locTint := p.Green
		if strings.TrimSpace(m.Remote) != "" {
			locTag = t("远端 · ", "Remote · ") + m.Remote
			locTint = p.Brand
		}
		toggleLabel := t("展开详情", "Details")
		if open {
			toggleLabel = t("收起", "Collapse")
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Height(17).Padding(0, 5).Radius(5).Background(hexaAlpha(locTint, 0.14)).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, locTag).FontSize(9.5).FontWeight(500).TextColor(locTint)
			})
			ui.Text(c, m.WorkDir).Font(homeMonoFont).FontSize(10).TextColor(p.Muted).
				Grow(1).SingleLine().Ellipsis("…").Tooltip(m.WorkDir)
			if trade := m.RoleLabel(); trade != "" {
				ui.Text(c, t("工种：", "Trade: ")+trade).FontSize(10).TextColor(p.Muted).SingleLine().Shrink(0)
			}
			msgBtn := ui.ButtonBase(c.Key("ch-mem-msg:"+m.ID)).Height(20).Padding(0, 6).Radius(6).
				Label(t("发消息", "Message")).Tooltip(t("选中该成员并把焦点移到输入框", "Mention this member and focus the composer"))
			if msgBtn.Hovered() {
				msgBtn.Background(p.Chip)
			}
			msgBtn.Children(func() {
				ui.Text(c, t("发消息", "Message")).FontSize(10).TextColor(p.Brand).SingleLine()
			})
			if msgBtn.Clicked() {
				a.addChannelDraftMention(top.ID, m.ID)
				a.channels.refocus = true
			}
			toggle := ui.ButtonBase(c.Key("ch-mem-toggle:"+m.ID)).Height(20).Padding(0, 6).Radius(6).Label(toggleLabel)
			if toggle.Hovered() {
				toggle.Background(p.Chip)
			}
			toggle.Children(func() {
				ui.Text(c, toggleLabel).FontSize(10).TextColor(p.Brand).SingleLine()
			})
			if toggle.Clicked() {
				a.channels.expandedMembers[m.ID] = !open
			}
		})
		if open {
			if m.Role != "" {
				ui.Text(c, t("职责：", "Role: ")+m.Role).FontSize(10.5).TextColor(p.Ink)
			}
			if m.Persona != "" {
				ui.Text(c, t("人设：", "Persona: ")+m.Persona).FontSize(10.5).TextColor(p.Muted)
			}
			a.memberSkillsBlock(c, ch, m)
		}

		// Live permission mode pills when the member's session advertises modes.
		if cfgID, curMode, choices, pendingMode := a.channelMemberModeOptions(ch.ID, top.ID, m.ID); open && len(choices) > 0 {
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				label := t("权限模式", "Permission mode")
				if pendingMode != "" {
					pendingLabel := permissionModeLabel(pendingMode, pendingMode)
					for _, opt := range choices {
						if opt.ID == pendingMode {
							pendingLabel = opt.Name
							break
						}
					}
					label += fmt.Sprintf(t("（下轮切换为 %s）", " (next: %s)"), pendingLabel)
				}
				ui.Text(c, label).FontSize(9.5).TextColor(p.Faint)
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					for _, opt := range choices {
						active := opt.ID == curMode
						queued := pendingMode != "" && opt.ID == pendingMode
						btn := ui.ButtonBase(c.Key("ch-mem-mode:"+m.ID+":"+opt.ID)).Height(20).Padding(0, 6).Radius(5).Label(opt.Name)
						switch {
						case queued:
							btn.Background(hexaAlpha(p.Amber, 0.16)).Border(1, p.Amber)
						case active:
							btn.Background(hexaAlpha(p.Brand, 0.16)).Border(1, p.Brand)
						default:
							btn.Background(p.Chip)
							if btn.Hovered() {
								btn.Background(p.ChipHover)
							}
						}
						btn.Children(func() {
							col := p.Muted
							if queued {
								col = p.Amber
							} else if active {
								col = p.Brand
							}
							ui.Text(c, opt.Name).FontSize(9.5).FontWeight(500).TextColor(col).SingleLine()
						})
						if btn.Clicked() && !active {
							a.channelSetMemberConfig(ch.ID, top.ID, m.ID, cfgID, opt.ID)
						}
					}
				})
			})
		}

		// Live toggles: Enable & Auto-Approve (real-time push to daemon).
		if open {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					enabled := m.Enabled
					if a.switchControl(c.Key("ch-mem-en:"+m.ID), &enabled).Changed() {
						m.Enabled = enabled
						if _, _, err := a.channels.store.UpdateMember(m); err != nil {
							a.err = err.Error()
						}
						a.refreshChannelsCache(ch.ID, top.ID)
					}
					ui.Text(c, t("启用", "On")).FontSize(10).TextColor(p.Muted)
				})
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					autoAppr := m.AutoApprove
					if a.switchControl(c.Key("ch-mem-auto:"+m.ID), &autoAppr).Changed() {
						a.channelSetMemberAutoApprove(ch.ID, m, autoAppr)
					}
					ui.Text(c, t("自动审批", "Auto-approve")).FontSize(10).TextColor(p.Muted)
				})
			})
		}

		if open {
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1)
				ui.PopoverMenuButton(c, t("复制", "Copy"), func(menu *ui.Menu) {
					menu.MaxWidth(300)
					if menu.Item(t("当前频道副本", "Duplicate in this channel")).ID("mem-copy:same").Chosen() {
						a.openMemberReuseModal(ch.ID, m)
					}
					menu.Separator()
					for _, target := range a.channels.list {
						if target.ID == ch.ID {
							continue
						}
						label := fmt.Sprintf(t("复制到 #%s", "Copy to #%s"), target.Name)
						if menu.Item(label).ID("mem-copy:" + target.ID).Chosen() {
							created, err := a.copyMemberToChannel(m, target.ID)
							if err != nil {
								a.err = err.Error()
								return
							}
							c.AddToast(ui.Toast{
								ID:          "channel-member-copy",
								Title:       fmt.Sprintf(t("已复制 @%s 到 #%s", "Copied @%s to #%s"), created.Handle, target.Name),
								Description: t("新成员配置独立，会话从空白开始。", "The copy has independent settings and fresh sessions."),
								Type:        "success",
								Timeout:     3 * time.Second,
							})
						}
					}
				})
				if ui.Button(c, t("编辑", "Edit")).FontSize(10).Clicked() {
					a.openEditMemberModal(m)
				}
				if ui.Button(c, t("重置", "Reset")).FontSize(10).Tooltip(t("重置此成员在当前话题的会话", "Reset this member's session in this topic")).Clicked() {
					_ = a.channels.hub.ResetTopicMember(ch.ID, top.ID, m.ID)
				}
				if ui.Button(c, t("移除", "Remove")).FontSize(10).Clicked() {
					a.deleteChannelMember(ch.ID, m.ID)
				}
			})
		}
	})
}

func memberFullDetail(m channels.Member) string {
	parts := []string{}
	if m.Role != "" {
		parts = append(parts, t("职责：", "Role: ")+m.Role)
	}
	if m.Persona != "" {
		parts = append(parts, t("人设：", "Persona: ")+m.Persona)
	}
	return strings.Join(parts, "\n")
}

func memberStateBadge(state channels.MemberState, p Palette) (string, ui.Color) {
	switch state {
	case channels.MemberRunning:
		return t("运行中", "Running"), p.Brand
	case channels.MemberNeedsInput:
		return t("待审批", "Approval"), p.Amber
	case channels.MemberError:
		return t("异常", "Error"), p.Red
	default:
		return t("空闲", "Idle"), p.Faint
	}
}

func (a *App) deleteChannelMember(channelID, memberID string) {
	if a.channels == nil || a.channels.store == nil {
		return
	}
	if a.channels.hub != nil {
		a.channels.hub.NotifyMemberEndpointChanged(channelID, memberID)
	}
	if _, err := a.channels.store.DeleteMember(memberID); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(channelID, a.channels.activeTopicID)
}

var _ = time.Now
