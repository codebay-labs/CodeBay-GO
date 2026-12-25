package app

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func topicKindMeta(kind channels.TopicKind, p Palette) (label string, tint style.Color) {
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
	return acp.StripNextHintTags(strings.TrimSpace(channelTopicTagRe.ReplaceAllString(text, "")))
}

func (a *App) channelActiveNextHint(channelID, topicID string) string {
	st := a.channels
	if st == nil || topicID == "" || isDraftTopicID(topicID) {
		return ""
	}
	if a.channelTopicRunningCount(channelID, topicID) > 0 {
		return ""
	}
	hint := ""
	for _, ch := range st.list {
		if ch.ID != channelID {
			continue
		}
		if top, ok := ch.TopicByID(topicID); ok {
			hint = strings.TrimSpace(top.NextHint)
		}
		break
	}
	if hint == "" || st.dismissedNextHint[topicID] == hint {
		return ""
	}
	return hint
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
		if m.SenderType == channels.SenderMember && m.SenderID != "" && m.Status == channels.MessageDone {
			responded[m.SenderID] = true
		}
	}
	return responded
}

// channelsSidebar renders the left drawer in Channels mode: Feishu-style
// unified "Messages" list containing both group chats and 1v1 bot DMs.
func (a *App) channelsSidebar() {
	a.ensureChannelsLoaded()
	channelRegion(a, func() uint64 { return a.channels.revision }, a.channelsSidebarContent)
}

func (a *App) channelsSidebarContent() {
	a.ensureChannelsLoaded()
	st := a.channels
	p := a.palette
	pill := ""
	if len(st.list) > 0 {
		pill = fmt.Sprint(len(st.list))
	}
	// Custom Feishu-style header: "消息" + count pill + "+" PopoverMenu (DM / Group).
	ui.Row().Style(style.Height(topBarHeight), style.Padding(0, 12, 0, 16), style.Gap(8), style.Align(style.Center)).DragWindow().Children(func() {
		ui.Text(t("消息", "Messages")).Style(style.FontSize(14.5), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.SingleLine(true))
		if pill != "" {
			ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Radius(9), style.Background(hexaAlpha(p.Brand, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(pill).Style(style.FontSize(badgeFont), style.FontWeight(style.Bold), style.TextColor(p.Brand))
			})
		}
		ui.Spacer()
		addBtn := ui.ButtonBase().Key("ch-im-new-btn").Style(style.Width(controlSize+4), style.Height(controlSize+4), style.Radius(6), style.Justify(style.Center), style.Align(style.Center)).
			Label(t("新建群聊或私聊", "New chat")).
			Tooltip(t("发起私聊或新建群聊", "Start DM or create group"))
		addBtn.Style(style.Hover(style.Background(p.SidebarHoverFill)))
		addBtn.Children(func() {
			if svg := Chrome("plus"); svg != nil {
				ui.Icon(svg).Style(style.Width(15), style.Height(15), style.TextColor(p.Ink))
			}
		})
		addBtn.PopoverMenuButton(func(menu *ui.Menu) {
			menu.Item(t("发起私聊…", "New direct message…")).ID("ch-menu-new-dm").OnClick(func() {
				a.openProfilesDMModal()
			})
			menu.Item(t("新建群聊", "New group chat")).ID("ch-menu-new-group").OnClick(func() {
				a.openCreateChannelModal(a.defaultChannelProjectKey())
			})
		})
	})
	a.railSearchWell(t("搜索群聊、机器人或话题…", "Search groups, bots or topics…"), &st.search, nil, nil)
	type sidebarListKey struct {
		revision        uint64
		search          string
		filter          string
		activeID        string
		pinnedCollapsed bool
	}
	channelRegion(a, func() sidebarListKey {
		return sidebarListKey{
			revision:        a.channels.revision,
			search:          strings.TrimSpace(a.channels.search),
			filter:          a.channels.sidebarFilter,
			activeID:        a.channels.activeID,
			pinnedCollapsed: a.channels.pinnedGridCollapsed,
		}
	}, a.channelsSidebarList)
}

func (a *App) channelLastActivity(ch channels.Channel) time.Time {
	ts := ch.UpdatedAt
	if pv, ok := a.channels.channelPreviews[ch.ID]; ok && pv.CreatedAt.After(ts) {
		ts = pv.CreatedAt
	}
	for _, top := range ch.Topics {
		if top.UpdatedAt.After(ts) {
			ts = top.UpdatedAt
		}
	}
	return ts
}

// channelsSidebarList draws the Feishu-style filter pills, unified conversation
// list (groups + bot DMs), and bottom Bot Directory link.
func (a *App) channelsSidebarList() {
	a.ensureChannelsLoaded()
	st := a.channels
	p := a.palette

	query := strings.ToLower(strings.TrimSpace(st.search))
	filter := st.sidebarFilter

	// Filter pills: 全部 | 群聊 | 私聊.
	ui.Row().Key("ch-im-filter-row").Style(style.Width(style.Fill), style.Padding(2, 10, 6, 10), style.Gap(5), style.Align(style.Center)).Children(func() {
		pills := []struct {
			id    string
			label string
		}{
			{"", t("全部", "All")},
			{"group", t("群聊", "Groups")},
			{"dm", t("私聊", "DMs")},
		}
		for _, item := range pills {
			it := item
			selected := filter == it.id
			bg := style.Transparent
			ink := p.DrawerMuted
			if selected {
				bg = hexaAlpha(p.Brand, 0.14)
				ink = p.Brand
			}
			btn := ui.ButtonBase().Key("ch-filter:"+it.id).Style(style.Height(22), style.Padding(0, 9), style.Radius(11), style.Background(bg), style.Align(style.Center)).Label(it.label)
			if !selected {
				btn.Style(style.Hover(style.Background(p.SidebarHoverFill)))
			}
			btn.Children(func() {
				weight := style.FontWeight(500)
				if selected {
					weight = style.FontWeight(600)
				}
				ui.Text(it.label).Style(style.FontSize(11), weight, style.TextColor(ink), style.SingleLine(true))
			})
			btn.OnClick(func() {
				st.sidebarFilter = it.id
				a.notifyChannelsUI()
			})
		}
	})

	var visible []channels.Channel
	for _, ch := range st.list {
		if filter == "group" && ch.IsDM() {
			continue
		}
		if filter == "dm" && !ch.IsDM() {
			continue
		}
		if query != "" && !channelMatchesQuery(ch, query) {
			if pv, ok := st.channelPreviews[ch.ID]; !ok || !strings.Contains(strings.ToLower(pv.Text), query) {
				continue
			}
		}
		visible = append(visible, ch)
	}
	sort.SliceStable(visible, func(i, j int) bool {
		ti := a.channelLastActivity(visible[i])
		tj := a.channelLastActivity(visible[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return strings.ToLower(visible[i].Name) < strings.ToLower(visible[j].Name)
	})

	// Top Feishu-style pinned / quick-access circular avatar grid.
	if query == "" && len(st.list) > 0 {
		a.channelFeishuQuickGrid()
	}

	ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 8, 8, 8), style.Gap(2)).Children(func() {
		if len(st.list) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16, 10), style.Gap(8), style.Align(style.Center)).Children(func() {
				if svg := Chrome("channels"); svg != nil {
					ui.Icon(svg).Style(style.Width(24), style.Height(24), style.TextColor(p.DrawerFaint))
				}
				ui.Text(t("还没有群聊或私聊", "No chats yet")).Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.DrawerMuted))
				ui.Text(t("创建群聊拉入多位 Agent 协作，或发起 1v1 机器人私聊。", "Create a group chat for multi-agent work, or start a 1v1 bot DM.")).
					Style(style.FontSize(11), style.TextColor(p.DrawerFaint), style.TextAlign(style.Center))
				ui.PrimaryButton(t("新建群聊", "New group chat")).Style(style.FontSize(11.5)).OnClick(func() {
					a.openCreateChannelModal(a.defaultChannelProjectKey())
				})
			})
			return
		}
		if len(visible) == 0 {
			ui.Text(t("没有匹配的会话。", "No matching conversations.")).Style(style.FontSize(11.5), style.TextColor(p.DrawerMuted), style.Padding(10))
			return
		}
		for _, ch := range visible {
			a.channelIMConversationRow(ch)
		}
	})

	// Bottom pinned Bot Directory entry.
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(p.Hairline))
	botCount := a.channelBotDirectoryCount()
	dirBtn := ui.ButtonBase().Key("ch-bot-dir-entry").Style(style.Width(style.Fill), style.Height(36), style.Padding(0, 12), style.Gap(8), style.Align(style.Center)).Label(t("机器人档案", "Bot directory"))
	dirBtn.Style(style.Hover(style.Background(p.SidebarHoverFill)))
	dirBtn.Children(func() {
		if svg := Chrome("users"); svg != nil {
			ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerMuted), style.NoShrink(true))
		}
		ui.Textf(t("机器人档案 (%d)", "Bot directory (%d)"), botCount).Style(style.FontSize(12), style.FontWeight(500), style.TextColor(p.Ink), style.Grow(1), style.SingleLine(true))
		if svg := Chrome("chevron-right"); svg != nil {
			ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.DrawerFaint), style.NoShrink(true))
		}
	})
	dirBtn.OnClick(func() {
		a.openProfilesDMModal()
	})
}

func (a *App) channelIMConversationRow(ch channels.Channel) {
	st := a.channels
	p := a.palette
	active := st.activeID == ch.ID
	pending := len(a.channelApprovalsForChannel(ch.ID))
	running := a.channelRunningCountFor(ch.ID)
	pv, hasPv := st.channelPreviews[ch.ID]

	rowBg := style.Transparent
	if active {
		if p.Dark {
			rowBg = hex(0x24344D)
		} else {
			rowBg = hex(0xEBF2FF)
		}
	}
	tip := ch.Name
	if !ch.IsDM() && len(ch.Members) > 0 {
		tip = fmt.Sprintf(t("%s · %d 位成员", "%s · %d members"), ch.Name, len(ch.Members))
	}
	row := ui.Row().Key("ch-im-row:"+ch.ID).
		Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(10), style.Radius(10), style.Align(style.Center), style.Background(rowBg)).
		Tooltip(tip)
	if !active {
		row.Style(style.Hover(style.Background(p.SidebarHoverFill)))
	}

	row.Children(func() {
		a.drawFeishuAvatarWithBadge(38, pending, running > 0, func() {
			if ch.IsDM() {
				if m, ok := ch.DMMember(); ok {
					a.memberCircleMark(m, 38, p.Ink)
					return
				}
				ui.Box().Style(style.Width(38), style.Height(38), style.Radius(19), style.Background(hexaAlpha(p.Green, 0.14)), style.BorderWidth(1.5), style.BorderColor(p.Green), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
					ui.Text("B").Style(style.FontSize(13), style.FontWeight(style.Bold), style.TextColor(p.Green))
				})
				return
			}
			a.drawFeishuGroupAvatar(ch, 38)
		})

		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				weight := style.FontWeight(500)
				if active {
					weight = style.FontWeight(600)
				}
				ui.Text(ch.Name).Style(style.FontSize(13), weight, style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
				if ch.IsDM() {
					ui.Row().Style(style.Height(16), style.Padding(0, 5), style.Radius(4), style.Background(hexaAlpha(p.Green, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						ui.Text(t("私聊", "DM")).Style(style.FontSize(9.5), style.FontWeight(600), style.TextColor(p.Green), style.SingleLine(true))
					})
				}
				ui.Spacer()
				if ts := feishuTimeLabel(a.channelLastActivity(ch)); ts != "" {
					ui.Text(ts).Style(style.FontSize(10.5), style.TextColor(p.DrawerFaint), style.SingleLine(true), style.NoShrink(true))
				}
			})

			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				sub := ""
				pvText := ""
				if hasPv {
					pvText = cleanChannelPreviewText(pv.Text)
				}
				if pvText != "" {
					if !ch.IsDM() && pv.SenderName != "" {
						sub = pv.SenderName + ": " + pvText
					} else {
						sub = pvText
					}
				} else if ch.IsDM() {
					if m, ok := ch.DMMember(); ok {
						sub = channelMemberHost(m) + " · " + channelMemberEngine(m)
					} else {
						sub = t("开始 1v1 对话", "Start a 1v1 chat")
					}
				} else {
					topicCount := len(ch.NonMainTopics())
					if topicCount > 0 {
						sub = fmt.Sprintf(t("%d 个话题 · %s", "%d topics · %s"), topicCount, ch.ProjectKey)
					} else {
						sub = ch.ProjectKey
					}
				}
				ui.Text(sub).Style(style.FontSize(11.5), style.TextColor(p.DrawerMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				if ch.Pinned {
					ui.Text(t("置顶", "Pinned")).Style(style.FontSize(9.5), style.TextColor(p.DrawerFaint), style.NoShrink(true))
				} else if running > 0 {
					ui.Text(t("执行中", "Live")).Style(style.FontSize(9.5), style.FontWeight(500), style.TextColor(p.Brand), style.NoShrink(true))
				}
			})
		})
	})

	row.ContextMenu(func(m *ui.Menu) {
		a.channelIMContextMenu(m, ch)
	})
	row.OnClick(func() {
		a.selectChannel(ch.ID)
	})
}

func cleanChannelPreviewText(raw string) string {
	clean := stripChannelTopicTags(raw)
	clean, _ = extractChannelMessageNotes(clean)
	return strings.TrimSpace(strings.ReplaceAll(clean, "\n", " "))
}

func (a *App) channelIMContextMenu(m *ui.Menu, ch channels.Channel) {
	st := a.channels
	pinLabel := t("置顶", "Pin")
	if ch.Pinned {
		pinLabel = t("取消置顶", "Unpin")
	}
	m.Item(pinLabel).OnClick(func() {
		a.toggleChannelPinned(ch)
	})
	if ch.IsDM() {
		if dmMem, ok := ch.DMMember(); ok {
			m.Item(t("编辑机器人", "Edit bot")).OnClick(func() {
				a.openEditMemberModal(dmMem)
			})
			if main, ok := ch.MainTopic(); ok {
				m.Item(t("重置会话", "Reset session")).OnClick(func() {
					a.channelResetTopicMember(ch.ID, main.ID, dmMem.ID)
				})
			}
		}
		if main, ok := ch.MainTopic(); ok {
			m.Item(t("清空聊天记录", "Clear chat")).OnClick(func() {
				a.channelClearTopic(ch.ID, main.ID)
			})
		}
		m.Item(t("删除私聊…", "Delete DM…")).Danger().OnClick(func() {
			st.confirmDeleteID = ch.ID
			st.confirmDeleteName = ch.Name
		})
		return
	}
	m.Item(t("新建话题", "New topic")).OnClick(func() {
		a.selectChannel(ch.ID)
		a.startNewTopicDraft(ch.ID)
	})
	m.Item(t("飞书同步…", "Feishu sync…")).OnClick(func() {
		a.openEditChannelModalTab(ch, 3)
	})
	m.Separator()
	a.channelMenuActions(m, ch)
}

func (a *App) channelRunningCountFor(channelID string) int {
	for _, ch := range a.channels.list {
		if ch.ID != channelID {
			continue
		}
		total := 0
		for _, top := range ch.Topics {
			total += a.channelTopicRunningCount(ch.ID, top.ID)
		}
		return total
	}
	return 0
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

func (a *App) channelMenuActions(m *ui.Menu, ch channels.Channel) {
	for _, pr := range a.projectList {
		if pr.Name != ch.ProjectKey {
			continue
		}
		m.Item(t("在编辑器中打开项目", "Open project in editor")).OnClick(func() {
			a.jumpFromChannel(pr.ID, workspace.Code)
		})
		m.Item(t("查看项目 Git 变更", "Review project in Git")).OnClick(func() {
			a.jumpFromChannel(pr.ID, workspace.Git)
		})
		m.Separator()
		break
	}
	m.Item(t("编辑群聊", "Edit group")).OnClick(func() {
		a.openEditChannelModal(ch)
	})
	m.Item(t("删除群聊…", "Delete group…")).Danger().OnClick(func() {
		a.channels.confirmDeleteID = ch.ID
		a.channels.confirmDeleteName = ch.Name
	})
}

// channelSidebarTree draws one channel header and its nested open/resolved topics.
func (a *App) channelSidebarTree(ch channels.Channel, query string) {
	st := a.channels
	p := a.palette
	activeCh := a.activeChannelID() == ch.ID
	chCollapsed := st.collapsedChannels[ch.ID] && query == ""
	pending := len(a.channelApprovalsForChannel(ch.ID))
	running := a.channelChannelRunningCount(ch.ID)

	row := ui.Row().Key("ch-row:"+ch.ID).Style(style.Width(style.Fill), style.Padding(4, 6, 4, 10), style.Gap(6), style.Radius(7), style.Align(style.Center))
	row.Style(style.Hover(style.Background(p.SidebarHoverFill)))

	row.Children(func() {
		chev := "chevron-down"
		if chCollapsed {
			chev = "chevron-right"
		}
		if svg := Chrome(chev); svg != nil {
			ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.DrawerFaint), style.NoShrink(true))
		}
		ui.Text("#").Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.Brand), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
			ink := p.DrawerMuted
			if activeCh {
				ink = p.Ink
			}
			ui.Text(ch.Name).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(ink), style.SingleLine(true), style.Ellipsis("…"))
			sub := fmt.Sprintf(t("%d 名成员", "%d members"), len(ch.Members))
			if remoteCount, localCount := channelEndpointCounts(ch); remoteCount > 0 && localCount > 0 {
				sub = fmt.Sprintf(t("本地 %d · 远端 %d", "%d local · %d remote"), localCount, remoteCount)
			}
			ui.Text(sub).Style(style.FontSize(metaFont), style.TextColor(p.DrawerMuted), style.SingleLine(true), style.Ellipsis("…"))
		})
		if chCollapsed && pending > 0 {
			ui.Row().Style(style.Height(18), style.MinWidth(18), style.Padding(0, 4), style.Radius(8), style.Background(p.Amber), style.Justify(style.Center), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(fmt.Sprint(pending)).Style(style.FontSize(badgeFont), style.FontWeight(style.Bold), style.TextColor(hex(0xFFFFFF)))
			})
		} else if chCollapsed && running > 0 {
			ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(p.Brand), style.NoShrink(true))
		}
		addBtn := ui.ButtonBase().Key("ch-add-topic:"+ch.ID).Style(style.Width(controlSize), style.Height(controlSize), style.Radius(5), style.Justify(style.Center), style.Align(style.Center)).Label(t("新建话题（需求 / Bug）", "New topic (feature / bug)")).
			Tooltip(t("在此群聊新建话题（需求 / Bug / 排查）", "New topic in this group"))
		addBtn.Style(style.Hover(style.Background(p.SidebarHoverFill)))
		addBtn.Children(func() {
			if svg := Chrome("plus"); svg != nil {
				ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerMuted))
			}
		})
		addBtn.OnClick(func() {
			a.startNewTopicDraft(ch.ID)
		})
	})
	row.ContextMenu(func(m *ui.Menu) {
		a.channelMenuActions(m, ch)
	})
	row.OnClick(func() {
		if activeCh {
			st.collapsedChannels[ch.ID] = !chCollapsed
			a.notifyChannelsUI()
		} else {
			st.collapsedChannels[ch.ID] = false
			a.selectChannel(ch.ID)
		}
	})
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

	ui.Column().Key("ch-topics:"+ch.ID).Style(style.Width(style.Fill), style.Gap(2), style.Padding(2, 0, 4, 0)).Children(func() {
		if st.draftTopicChannelID == ch.ID {
			row := ui.Row().Key("ch-top-draft:"+ch.ID).Style(style.Width(style.Fill), style.Height(32), style.Padding(0, 8, 0, 18), style.Gap(7), style.Radius(7), style.Align(style.Center), style.Background(p.DrawerSelected), style.BorderWidth(1), style.BorderColor(p.DrawerSelectedEdge))
			row.Children(func() {
				if svg := Chrome("sparkles"); svg != nil {
					ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Brand), style.NoShrink(true))
				}
				ui.Text(t("新话题（待发送）", "New topic (draft)")).Style(style.FontSize(listItemFont), style.FontWeight(500), style.TextColor(p.Brand), style.Grow(1), style.SingleLine(true))
			})
		}
		for _, top := range openTopics {
			a.channelTopicRow(ch, top)
		}
		if len(resolvedTopics) > 0 {
			showRes := st.showResolvedTopics[ch.ID] || query != ""
			toggle := ui.Row().Key("ch-res-toggle:"+ch.ID).Style(style.Width(style.Fill), style.Height(treeRowHeight), style.Padding(0, 8, 0, 18), style.Gap(4), style.Radius(6), style.Align(style.Center))
			toggle.Style(style.Hover(style.Background(p.SidebarHoverFill)))
			toggle.Children(func() {
				chev := "chevron-right"
				if showRes {
					chev = "chevron-down"
				}
				if svg := Chrome(chev); svg != nil {
					ui.Icon(svg).Style(style.Width(9), style.Height(9), style.TextColor(p.DrawerFaint))
				}
				ui.Textf(t("已完成 (%d)", "Resolved (%d)"), len(resolvedTopics)).
					Style(style.FontSize(metaFont), style.TextColor(p.DrawerMuted))
			})
			toggle.OnClick(func() {
				st.showResolvedTopics[ch.ID] = !st.showResolvedTopics[ch.ID]
				a.notifyChannelsUI()
			})
			if showRes {
				for _, top := range resolvedTopics {
					a.channelTopicRow(ch, top)
				}
			}
		}
	})
}

func (a *App) channelTopicRow(ch channels.Channel, top channels.Topic) {
	st := a.channels
	p := a.palette
	active := st.activeID == ch.ID && st.activeTopicID == top.ID
	pending := len(a.channelApprovalsForTopic(ch.ID, top.ID))
	running := a.channelTopicRunningCount(ch.ID, top.ID)
	kindLabel, kindTint := topicKindMeta(top.Kind, p)

	row := ui.Row().Key("ch-top-row:"+top.ID).Style(style.Width(style.Fill), style.Height(32), style.Padding(0, 8, 0, 18), style.Gap(7), style.Radius(7), style.Align(style.Center)).Tooltip(top.Title)
	switch {
	case active:
		row.Style(style.Background(p.DrawerSelected), style.BorderWidth(1), style.BorderColor(p.DrawerSelectedEdge))
	default:
		row.Style(style.Hover(style.Background(p.SidebarHoverFill)))
	}
	row.Children(func() {
		ui.Row().Style(style.Height(badgeHeight), style.Padding(0, 6), style.Radius(5), style.Background(hexaAlpha(kindTint, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(kindLabel).Style(style.FontSize(badgeFont), style.FontWeight(500), style.TextColor(kindTint), style.SingleLine(true))
		})
		ink := p.DrawerMuted
		if active {
			ink = p.Ink
		} else if top.Status == channels.TopicResolved {
			ink = p.DrawerFaint
		}
		title := ui.Text(top.Title).Style(style.FontSize(listItemFont), style.TextColor(ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(top.Title)
		if active {
			title.Style(style.FontWeight(600))
		}
		if ts := relativeCompact(top.UpdatedAt); ts != "" {
			ui.Text(ts).Style(style.FontSize(badgeFont), style.TextColor(p.DrawerMuted), style.SingleLine(true), style.NoShrink(true))
		}
		if pending > 0 {
			ui.Row().Style(style.Height(18), style.MinWidth(18), style.Padding(0, 4), style.Radius(8), style.Background(p.Amber), style.Justify(style.Center), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(fmt.Sprint(pending)).Style(style.FontSize(badgeFont), style.FontWeight(style.Bold), style.TextColor(hex(0xFFFFFF)))
			})
		} else if running > 0 {
			ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(p.Brand), style.NoShrink(true))
		} else if top.Status == channels.TopicResolved {
			if svg := Chrome("check"); svg != nil {
				ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Green), style.NoShrink(true))
			}
		}
	})
	row.ContextMenu(func(m *ui.Menu) {
		m.Item(t("编辑话题", "Edit topic")).OnClick(func() {
			a.openEditTopicModal(top)
		})
		m.Item(t("飞书同步…", "Feishu sync…")).OnClick(func() { a.openFeishuTopicModal(ch.ID, top.ID) })
		m.Item(t("清空消息记录", "Clear messages")).OnClick(func() {
			a.channelClearTopic(ch.ID, top.ID)
		})
		m.Item(t("删除话题", "Delete topic")).Danger().OnClick(func() {
			st.confirmDeleteTopicID = top.ID
			st.confirmDeleteTopicTitle = top.Title
		})
	})
	row.OnClick(func() {
		a.selectTopic(ch.ID, top.ID)
	})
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
func (a *App) channelsTabStripContent() {
	a.ensureChannelsLoaded()
	type tabTitleKey struct {
		rev     uint64
		chID    string
		topID   string
		viewTab string
	}
	watchUI(func() tabTitleKey {
		st := a.channels
		return tabTitleKey{
			rev:     st.revision,
			chID:    st.activeID,
			topID:   st.activeTopicID,
			viewTab: a.channelGroupViewTab(st.activeID),
		}
	}, func(tabTitleKey) { a.channelTabTitle() })
}

func (a *App) channelTabTitle() {
	ch, top, ok := a.activeTopic()
	p := a.palette
	ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Center)).Children(func() {
		if !ok {
			ui.Text(t("群聊消息", "Messages")).Style(style.FontSize(workspaceTitleFont), style.FontWeight(style.Bold), style.TextColor(p.Ink))
			return
		}
		if ch.IsDM() {
			if m, hasM := ch.DMMember(); hasM {
				a.memberMark(m, 22, p.Ink)
			}
			ui.Text(ch.Name).Style(style.FontSize(workspaceTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(ch.Name)
			ui.Row().Style(style.Height(badgeHeight), style.Padding(0, 6), style.Radius(5), style.Background(hexaAlpha(p.Green, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(t("私聊", "DM")).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Green), style.SingleLine(true))
			})
			if m, hasM := ch.DMMember(); hasM {
				sub := channelMemberHost(m) + " · " + channelMemberEngine(m)
				ui.Text(sub).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
			}
			ui.Spacer()
			if m, hasM := ch.DMMember(); hasM {
				a.headerButton("refresh", t("重置会话", "Reset session"), false, func() {
					a.channelResetTopicMember(ch.ID, top.ID, m.ID)
				})
			}
			return
		}

		// Group chat header: Avatar + # Name + member count + [群消息 | 话题 (N)] switcher.
		a.drawFeishuGroupAvatar(ch, 22)
		ui.Text("# "+ch.Name).Style(style.FontSize(workspaceTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(ch.Name)
		if len(ch.Members) > 0 {
			ui.Row().Style(style.Height(badgeHeight), style.Padding(0, 6), style.Radius(5), style.Background(hexaAlpha(p.Faint, 0.15)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Textf(t("%d人", "%d"), len(ch.Members)).Style(style.FontSize(badgeFont), style.TextColor(p.Muted), style.SingleLine(true))
			})
		}

		viewTab := a.channelGroupViewTab(ch.ID)
		topicCount := len(ch.NonMainTopics())
		seg := ui.Row().Style(style.Height(26), style.Padding(2), style.Radius(7), style.Background(p.Raised), style.Gap(2), style.Align(style.Center), style.NoShrink(true))
		seg.Children(func() {
			addTab := func(id, label string) {
				active := viewTab == id
				bg := style.Transparent
				ink := p.Muted
				if active {
					bg = p.Surface
					ink = p.Ink
				}
				btn := ui.ButtonBase().Key("ch-view-tab:"+id).Style(style.Height(22), style.Padding(0, 9), style.Radius(5), style.Background(bg), style.Align(style.Center)).Label(label)
				btn.Children(func() {
					weight := style.FontWeight(500)
					if active {
						weight = style.FontWeight(600)
					}
					ui.Text(label).Style(style.FontSize(11), weight, style.TextColor(ink), style.SingleLine(true))
				})
				btn.OnClick(func() {
					a.setChannelGroupViewTab(ch.ID, id)
				})
			}
			addTab("main", t("群消息", "Messages"))
			addTab("topics", fmt.Sprintf(t("话题 (%d)", "Topics (%d)"), topicCount))
		})

		// When viewing a standalone/branch topic in the main pane, show its badge & title with quick return.
		mainTop, hasMain := ch.MainTopic()
		if viewTab == "main" && (!hasMain || top.ID != mainTop.ID) {
			kind, tint := topicKindMeta(top.Kind, p)
			if isDraftTopicID(top.ID) {
				kind, tint = t("自动归类", "Auto"), p.Brand
			} else if top.Status == channels.TopicResolved {
				kind, tint = t("已完成", "Resolved"), p.Green
			}
			ui.Row().Style(style.Height(badgeHeight), style.Padding(0, 6), style.Radius(5), style.Background(hexaAlpha(tint, 0.13)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(kind).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(tint), style.SingleLine(true))
			})
			ui.Text(top.Title).Style(style.FontSize(12.5), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(top.Title)
			if hasMain {
				back := ui.ButtonBase().Key("ch-back-main").Style(style.Height(22), style.Padding(0, 7), style.Radius(5), style.Background(p.Raised), style.Align(style.Center), style.NoShrink(true)).Label(t("返回群消息", "Back to main"))
				back.Children(func() {
					ui.Text(t("返回群消息", "Main")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				})
				back.OnClick(func() {
					a.selectTopic(ch.ID, mainTop.ID)
				})
			}
		} else {
			ui.Spacer()
		}

		newBtn := ui.ButtonBase().Key("ch-top-new-topic").Style(style.Height(24), style.Padding(0, 8), style.Radius(6), style.Background(hexaAlpha(p.Brand, 0.10)), style.Align(style.Center), style.NoShrink(true)).Label(t("+ 新话题", "+ New topic"))
		newBtn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.18))))
		newBtn.Children(func() {
			ui.Text(t("+ 新话题", "+ Topic")).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.Brand), style.SingleLine(true))
		})
		newBtn.OnClick(func() {
			a.setChannelGroupViewTab(ch.ID, "main")
			a.startNewTopicDraft(ch.ID)
		})
	})
}

func (a *App) channelTopicRelayAction(ch channels.Channel, top channels.Topic) (label, icon string, color style.Color, run func()) {
	p := a.channelDockPalette()
	running := a.channelTopicRunningCount(ch.ID, top.ID) > 0
	paused := a.channelTopicPaused(top.ID)
	label, icon, color = t("暂停接力", "Pause relay"), "pause", p.Muted
	if running {
		label, icon, color = t("停止接力", "Stop"), "x", p.Red
	} else if paused {
		label, icon, color = t("恢复接力", "Resume relay"), "play", p.Muted
	}
	run = func() {
		if a.channels == nil {
			return
		}
		if running {
			a.channelCancelTopic(ch.ID, top.ID)
		} else {
			a.channelSetTopicPaused(ch.ID, top.ID, !paused)
		}
	}
	return label, icon, color, run
}

func (a *App) channelTopicFinishAction(top channels.Topic) (label, icon string, color style.Color, run func()) {
	p := a.channelDockPalette()
	label, icon, color = t("完成", "Resolve"), "check", p.Green
	next := channels.TopicResolved
	if top.Status == channels.TopicResolved {
		label, icon, color = t("重开", "Reopen"), "rotate-back", p.Green
		next = channels.TopicOpen
	}
	run = func() {
		top.Status = next
		a.saveTopicQuickUpdate(top)
	}
	return label, icon, color, run
}

func (a *App) channelLeadMenu(btn ui.Element, ch channels.Channel) {
	btn.PopoverMenuButton(func(m *ui.Menu) { a.channelLeadItems(m, ch) })
}

func (a *App) channelLeadItems(m *ui.Menu, ch channels.Channel) {
	none := t("无（仅 @ 触发）", "None (@ only)")
	m.Item(none).Checked(ch.LeadMemberID == "").OnClick(func() {
		if ch.LeadMemberID != "" {
			ch.LeadMemberID = ""
			a.saveChannelQuickUpdate(ch)
		}
	})
	for _, mb := range ch.Members {
		if !mb.Enabled {
			continue
		}
		id := mb.ID
		m.Item("@" + mb.Label()).Checked(ch.LeadMemberID == id).OnClick(func() {
			if ch.LeadMemberID != id {
				ch.LeadMemberID = id
				a.saveChannelQuickUpdate(ch)
			}
		})
	}
}

// channelsEmpty is shown when no channel is created or selected.
func (a *App) channelsEmpty() {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(12)).Children(func() {
		if svg := Chrome("channels"); svg != nil {
			ui.Icon(svg).Style(style.Width(32), style.Height(32), style.TextColor(p.Brand))
		}
		ui.Text(t("项目协作群聊", "Project Group Chats")).Style(style.FontSize(16), style.FontWeight(style.Bold), style.TextColor(p.Ink))
		ui.Text(t(
			"按项目创建频道维护共享的远端 + 本地成员，每个需求、Bug 或排查单独开一个「话题」，聊天记录与 Agent 会话上下文完全隔离。",
			"Create project channels with shared remote + local members, and split each feature, bug, or debug task into its own isolated topic.",
		)).Style(style.FontSize(12), style.TextColor(p.Muted), style.TextAlign(style.Center), style.MaxWidth(480))
		ui.Row().Style(style.Gap(8)).Children(func() {
			ui.PrimaryButton(t("新建群聊", "Create group")).Style(style.FontSize(12)).OnClick(func() {
				a.openCreateChannelModal(a.defaultChannelProjectKey())
			})
			if pr, ok := a.project(a.activeProject); ok {
				ui.Button(fmt.Sprintf(t("为「%s」建群", "Create for %s"), pr.Name)).Style(style.FontSize(12)).OnClick(func() {
					a.openCreateChannelModal(pr.Name)
				})
			}
		})
	})
}

// channelsMain renders the active topic's group timeline, inline approval
// banner, and @mention-aware composer.
// channelRegion reconciles external model updates without remounting unrelated controls.
type channelRegionKey[K comparable] struct {
	wake  uint64
	state K
}

func channelRegion[K comparable](a *App, read func() K, draw func()) {
	a.bindUIContext()
	if a.channelUIRev == nil {
		a.channelUIRev = ui.NewSignal(uint64(0))
	}
	wake := a.channelUIRev
	state := ui.NewSignal(read())
	ui.OnFrame(func(ui.Frame) bool { state.Set(read()); return true })
	ui.DynamicOn(func() channelRegionKey[K] {
		return channelRegionKey[K]{wake: wake.Get(), state: state.Get()}
	}, func(channelRegionKey[K]) { draw() })
}

type channelTimelineShellKey struct {
	hasTopic      bool
	channelID     string
	topicID       string
	viewTab       string
	isDM          bool
	threadTopicID string
	banner        string
	empty         bool
	historyMode   bool
	dark          bool
}

type channelListEntry struct {
	id          int64
	status      channels.MessageStatus
	showDivider bool
	showEarlier bool
	highlighted bool
	memberSig   string
	dark        bool
	// Non-streaming rows include content/disclosure fields so state toggles
	// rebuild that row; streaming rows keep these zeroed so ui.List keeps them mounted.
	text          string
	imagesSig     string
	errText       string
	durationMs    int64
	toolsState    string
	toolsExpanded bool
	notesSig      string
	codeExpand    string
	threadSig     string
}

func (a *App) currentChannelShellKey() channelTimelineShellKey {
	ch, top, ok := a.activeTopic()
	if !ok {
		return channelTimelineShellKey{dark: a.palette.Dark}
	}
	banner := strings.TrimSpace(top.Description)
	if banner == "" {
		banner = strings.TrimSpace(ch.Description)
	}
	st := a.channels
	msgs := st.timelineMessages(top.ID)
	return channelTimelineShellKey{
		hasTopic:      true,
		channelID:     ch.ID,
		topicID:       top.ID,
		viewTab:       a.channelGroupViewTab(ch.ID),
		isDM:          ch.IsDM(),
		threadTopicID: st.threadTopicID,
		banner:        banner,
		empty:         len(msgs) == 0,
		historyMode:   st.history.topic == top.ID,
		dark:          a.palette.Dark,
	}
}

func channelCodeExpandSig(expanded map[string]bool, msgID int64) string {
	if len(expanded) == 0 {
		return ""
	}
	prefix := fmt.Sprintf("%d:", msgID)
	var keys []string
	for k, v := range expanded {
		if v && strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func channelRowNotesSig(ch channels.Channel, st *channelsState, memberSig string, row channelDisplayRow) string {
	_, _, baseNotes := st.cachedMessageMarkdown(ch, memberSig, row.msg)
	notes := mergeChannelMessageNotes(row.msg.ID, row.msg.Source == "channel_mcp", baseNotes, row.extraNotes)
	var b strings.Builder
	fmt.Fprintf(&b, "%d:%d|", len(notes), len(row.extraPosts))
	for _, n := range notes {
		fmt.Fprintf(&b, "%s:%s|", n.Kind, n.Text)
	}
	for _, p := range row.extraPosts {
		fmt.Fprintf(&b, "%d:%d|", p.ID, len(p.Text))
	}
	return b.String()
}

func (a *App) buildChannelListEntries(ch channels.Channel, top channels.Topic, rows []channelDisplayRow) ([]channelListEntry, map[int64]channelDisplayRow) {
	st := a.channels
	memberSig := channelMembersSig(ch)
	entries := make([]channelListEntry, len(rows))
	byID := make(map[int64]channelDisplayRow, len(rows))
	showHistoryBar := st.history.topic == top.ID
	for i, row := range rows {
		msg := row.msg
		byID[msg.ID] = row
		showDivider := i == 0 || msg.CreatedAt.Sub(rows[i-1].msg.CreatedAt) >= 5*time.Minute
		showEarlier := i == 0 && !showHistoryBar && st.older[top.ID]
		highlighted := st.highlightMsgID > 0 && channelRowContainsMessage(row, st.highlightMsgID)
		ent := channelListEntry{
			id:          msg.ID,
			status:      msg.Status,
			showDivider: showDivider,
			showEarlier: showEarlier,
			highlighted: highlighted,
			memberSig:   memberSig,
			dark:        a.palette.Dark,
		}
		if msg.Status == channels.MessageStreaming {
			if sig, ok := st.streamSigs[msg.ID]; ok {
				st.syncStreamSignals(ch, memberSig, msg)
				nsig := channelRowNotesSig(ch, st, memberSig, row)
				if sig.notesSig != nsig {
					sig.notesSig = nsig
					sig.notesRev.Set(sig.notesRev.Peek() + 1)
				}
			}
		} else {
			ent.text = msg.Text
			ent.imagesSig = channelImagesSig(msg.Images)
			ent.errText = msg.Error
			ent.durationMs = msg.DurationMs
			ent.toolsState = channelToolsSig(msg.Tools)
			ent.toolsExpanded = st.expandedTools[msg.ID]
			ent.notesSig = channelRowNotesSig(ch, st, memberSig, row)
			ent.codeExpand = channelCodeExpandSig(st.expandedCodeBlocks, msg.ID)
			if byMsg := st.threadSummaries[ch.ID]; byMsg != nil {
				if sum, ok := byMsg[msg.ID]; ok {
					ent.threadSig = fmt.Sprintf("%s:%d:%t", sum.TopicID, sum.ReplyCount, st.threadTopicID == sum.TopicID)
				}
			}
		}
		entries[i] = ent
	}
	return entries, byID
}

func (a *App) syncChannelTimeline() {
	st := a.channels
	if st == nil {
		return
	}
	shellKey := a.currentChannelShellKey()
	if st.shellSig != nil && st.shellSig.Peek() != shellKey {
		st.shellSig.Set(shellKey)
	}
	ch, top, ok := a.activeTopic()
	if !ok {
		st.currentRows = nil
		if st.rowListRev != nil && len(st.rowListEntries) > 0 {
			st.rowListEntries = nil
			st.rowListRev.Set(st.rowListRev.Peek() + 1)
		}
		return
	}
	msgs := st.timelineMessages(top.ID)
	rows := buildChannelDisplayRows(msgs)
	entries, byID := a.buildChannelListEntries(ch, top, rows)
	st.currentRows = byID
	// Mark completed messages and prune signals that are no longer streaming.
	activeStreaming := map[int64]bool{}
	for _, r := range rows {
		if r.msg.Status == channels.MessageStreaming {
			activeStreaming[r.msg.ID] = true
		}
	}
	for id, sig := range st.streamSigs {
		if !activeStreaming[id] {
			if !sig.done.Peek() {
				sig.done.Set(true)
			}
			delete(st.streamSigs, id)
		}
	}
	if st.rowListRev != nil && st.rowListTopic == top.ID && !slices.Equal(st.rowListEntries, entries) {
		st.rowListEntries = entries
		st.rowListRev.Set(st.rowListRev.Peek() + 1)
	}
	if target := st.scrollTarget; target != 0 && len(rows) > 0 {
		if list := st.lists[top.ID]; list != nil && list.view != nil {
			idx := channelRowIndexForMessage(rows, target)
			if idx >= 0 {
				st.scrollTarget = 0
				list.ScrollTo(idx, style.Center)
			}
		}
	}
}

func (a *App) channelsMain() {
	a.ensureChannelsLoaded()
	st := a.channels
	updates := ui.NewSignal(st.revision)
	st.updates = updates
	shellSig := ui.NewSignal(a.currentChannelShellKey())
	st.shellSig = shellSig
	ui.OnCleanup(func() {
		if st.updates == updates {
			st.updates = nil
		}
		if st.shellSig == shellSig {
			st.shellSig = nil
		}
	})
	ui.DynamicOn(shellSig.Get, func(channelTimelineShellKey) { a.channelTimeline() })
}

func (a *App) channelTimeline() {
	a.ensureChannelsLoaded()
	ch, top, ok := a.activeTopic()
	if !ok {
		a.channelsEmpty()
		return
	}
	st := a.channels
	p := a.palette
	if !ch.IsDM() && a.channelGroupViewTab(ch.ID) == "topics" {
		a.channelTopicsListView(ch)
		return
	}
	msgs := st.timelineMessages(top.ID)

	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
		// Subtle topic / channel description banner when present.
		bannerText := strings.TrimSpace(top.Description)
		if bannerText == "" {
			bannerText = strings.TrimSpace(ch.Description)
		}
		if bannerText != "" {
			ui.Row().Style(style.Width(style.Fill), style.Padding(6, 16), style.Gap(8), style.Align(style.Center), style.Background(mixColor(p.Surface, p.Brand, 0.04))).Children(func() {
				ui.Text(bannerText).Style(style.FontSize(11), style.TextColor(p.Muted), style.Grow(1), style.MaxLines(2))
			})
			ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
		}

		// Chat canvas (soft Feishu / WeChat backdrop so left white bubbles and
		// right tinted bubbles have clear figure-ground separation).
		chatBg := mixColor(p.Canvas, p.Surface, 0.42)
		if p.Dark {
			chatBg = p.Canvas
		}
		// Chat canvas wrapped in a relative container so the Cmd+F find bar
		// floats at the top-right corner of the message area.
		ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Overflow(style.Clip)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
				if len(msgs) == 0 {
					ui.ScrollView().Key("ch-empty:"+top.ID).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Background(chatBg), style.Padding(16, 18), style.Gap(agentGap)).Children(func() {
						draftMode := isDraftTopicID(top.ID)
						kindLabel, kindTint := topicKindMeta(top.Kind, p)
						ui.Column().Style(style.Width(style.Fill), style.Padding(36, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								if draftMode {
									if svg := Chrome("sparkles"); svg != nil {
										ui.Icon(svg).Style(style.Width(18), style.Height(18), style.TextColor(p.Brand))
									}
									ui.Text(t("发起新话题", "Start a new topic")).Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(p.Ink))
								} else {
									ui.Row().Style(style.Height(20), style.Padding(0, 7), style.Radius(5), style.Background(hexaAlpha(kindTint, 0.14)), style.Align(style.Center)).Children(func() {
										ui.Text(kindLabel).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(kindTint))
									})
									ui.Text(top.Title).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Ink))
								}
							})
							if len(ch.Members) == 0 {
								ui.Text(t("先在右侧添加本地和远端成员，配置好各自的项目地址与职责，就可以开始 @协作 了。", "Add local and remote members on the right with their project paths and roles to start collaborating.")).
									Style(style.FontSize(11.5), style.TextColor(p.Muted), style.TextAlign(style.Center), style.MaxWidth(420))
								ui.PrimaryButton(t("添加第一位成员", "Add first member")).Style(style.FontSize(11.5)).OnClick(func() {
									a.dockCollapsed = false
									a.openAddMemberModal(ch.ID)
								})
							} else if draftMode {
								ui.Text(t("直接 @成员 发第一条消息即可，系统会利用响应的成员自动提炼话题标题与分类（需求 / Bug / 排查 / 常规），无需手动填写表单。", "Just @mention a member and send your first message — the responding agent will automatically title and classify this topic (Feature / Bug / Debug / General).")).
									Style(style.FontSize(11.5), style.TextColor(p.Muted), style.TextAlign(style.Center), style.MaxWidth(480))
							} else {
								ui.Text(t("本话题拥有独立的消息记录和 Agent 会话上下文，与其他需求/Bug 互不干扰。输入 @ 选择成员即可开始。", "This topic has its own isolated message timeline and agent sessions. Type @ below to pick members and start.")).
									Style(style.FontSize(11.5), style.TextColor(p.Muted), style.TextAlign(style.Center), style.MaxWidth(460))
							}
						})
					})
				} else {
					if st.history.topic == top.ID {
						a.channelHistoryBar(top.ID)
					}
					rows := buildChannelDisplayRows(msgs)
					entries, byID := a.buildChannelListEntries(ch, top, rows)
					st.currentRows = byID
					st.rowListEntries = entries
					rowsRev := ui.NewSignal(uint64(0))
					st.rowListRev = rowsRev
					st.rowListTopic = top.ID
					list := a.channels.listPtr(top.ID)
					l := ui.List(func() []channelListEntry {
						_ = rowsRev.Get()
						return st.rowListEntries
					}, func(e channelListEntry) int64 { return e.id }, func(e channelListEntry, _ ui.ListRow) {
						curCh, curTop, ok := a.activeTopic()
						if !ok {
							return
						}
						row, ok := st.currentRows[e.id]
						if !ok {
							return
						}
						if e.showDivider {
							ui.Column().Style(style.Width(style.Fill), style.Gap(agentGap)).Children(func() {
								if e.showEarlier {
									ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center)).Children(func() {
										curMsgs := st.timelineMessages(curTop.ID)
										if len(curMsgs) > 0 {
											anchor := curMsgs[0].ID - 1
											ui.Button(t("加载更早消息", "Earlier messages")).OnClick(func() { a.pageChannelHistory(curTop.ID, anchor, false) })
										}
									})
								}
								a.channelTimeDivider(row.msg.CreatedAt)
								a.channelMessageCard(curCh, curTop, row, e.memberSig)
							})
							return
						}
						a.channelMessageCard(curCh, curTop, row, e.memberSig)
					})
					list.view = l
					ui.OnCleanup(func() {
						if list.view == l {
							list.view = nil
						}
						if st.rowListRev == rowsRev {
							st.rowListRev = nil
							st.rowListEntries = nil
							st.rowListTopic = ""
						}
					})
					if list.FollowEnd {
						l.FollowEnd()
					}
					if list.FollowAnimation != nil {
						l.FollowAnimation(*list.FollowAnimation)
					}
					l.Key("ch-list:"+top.ID).
						Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Background(chatBg), style.Padding(16, 18), style.Gap(agentGap))
					if target := st.scrollTarget; target != 0 {
						st.scrollTarget = 0
						idx := channelRowIndexForMessage(rows, target)
						if idx >= 0 {
							list.ScrollTo(idx, style.Center)
						}
					}
				}
			})
			a.channelFindOverlay(ch, top)
		})

		// Inline approval / elicitation cards for members in this topic.
		channelRegion(a, func() string {
			items := a.channelApprovalsForTopic(ch.ID, top.ID)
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
		}, func() { a.channelApprovalCards(ch.ID, top.ID) })

		// Bottom composer with quick @member chips & @ autocomplete.
		// Keep channelComposer mounted outside channelRegion so background
		// notifyChannelsUI() calls never remount the TextArea and drop focus.
		a.channelComposer(ch, top)
	})
}

func (a *App) channelTimeDivider(ts time.Time) {
	p := a.palette
	now := time.Now()
	label := ts.Format("15:04")
	if ts.Year() != now.Year() || ts.YearDay() != now.YearDay() {
		label = ts.Format("01-02 15:04")
	}
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.Padding(2, 0)).Children(func() {
		ui.Row().Style(style.Padding(2, 9), style.Radius(10), style.Background(hexaAlpha(p.Faint, 0.12))).Children(func() {
			ui.Text(label).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
		})
	})
}

func (a *App) channelFooterIconButton(name, label, tip string, run func()) ui.Element {
	p := a.palette
	button := ui.ButtonBase().Style(style.Width(24), style.Height(20), style.Radius(10), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Label(label).Tooltip(tip)
	button.Style(style.Hover(style.Background(p.ChipHover)))
	button.Children(func() {
		if svg := Chrome(name); svg != nil {
			ui.Icon(svg).Style(style.Width(13.5), style.Height(13.5), style.TextColor(p.DrawerMuted))
		}
	})
	button.OnClick(func() {
		if run != nil {
			run()
		}
	})
	return button
}

func (a *App) channelMessageFooterActions(ch channels.Channel, msg channels.Message) {
	p := a.palette
	ui.Row().Key(fmt.Sprintf("ch-actions:%d", msg.ID)).Style(style.Height(26), style.NoShrink(true), style.Align(style.Center), style.Padding(0, 4), style.Gap(2), style.Radius(13), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
		added := 0
		add := func(draw func()) {
			if added > 0 {
				ui.Box().Style(style.Width(1), style.Height(12), style.Background(p.Hairline), style.NoShrink(true))
			}
			draw()
			added++
		}
		if msg.SenderType == channels.SenderMember {
			mem, hasMem := ch.MemberByID(msg.SenderID)
			if (msg.Status == channels.MessageCancelled || msg.Status == channels.MessageError) && hasMem && mem.Enabled {
				label := t("重新发送", "Resend")
				if msg.Error == acpservice.ChannelIdleError {
					label = t("重试", "Retry")
				}
				add(func() {
					a.channelFooterIconButton("refresh", label, t("用原始文本和图片重新发送", "Resend with the original text and images"), func() {
						var err error
						if a.channels.daemonBacked && a.agentRPC != nil {
							err = a.agentRPC.callRPC(protocol.MethodChannelsResend, map[string]any{"channel_id": msg.ChannelID, "topic_id": msg.TopicID, "message_id": msg.ID}, nil)
						} else {
							err = a.channels.hub.ResendMessage(context.Background(), msg.ChannelID, msg.TopicID, msg.ID)
						}
						if err != nil {
							a.err = err.Error()
							return
						}
						a.refreshChannelsCache(msg.ChannelID, msg.TopicID)
					})
				})
			}
			if msg.Status == channels.MessageError {
				add(func() {
					a.channelFooterIconButton("trash", t("删除", "Delete"), t("删除这条错误消息", "Delete this error message"), func() {
						if a.channels == nil {
							return
						}
						if err := a.channelDeleteMessage(msg.ChannelID, msg.TopicID, msg.ID); err != nil {
							a.err = err.Error()
							return
						}
						a.refreshChannelsCache(msg.ChannelID, msg.TopicID)
					})
				})
			}
		}
		if msg.Editable() {
			add(func() { a.channelEditButton(msg) })
		}
		add(func() {
			a.channelFooterIconButton("quote", t("引用", "Quote"), t("引用回复", "Quote reply"), func() { a.quoteChannelMessage(msg) })
		})
		if strings.TrimSpace(msg.Text) != "" {
			c := ui.Current()
			add(func() {
				a.channelFooterIconButton("copy", t("复制", "Copy"), t("复制消息内容", "Copy message"), func() {
					c.WriteClipboard(msg.Text)
				})
			})
		}
		if msg.Status == channels.MessageDone {
			add(func() { a.channelMessageLinkButton(msg) })
		}
		if !ch.IsDM() {
			if mainTop, hasMain := ch.MainTopic(); hasMain && mainTop.ID == msg.TopicID {
				add(func() {
					a.channelFooterIconButton("channels", t("开启话题", "Start thread"), t("针对此消息开启独立话题串", "Start an isolated thread from this message"), func() {
						a.openOrCreateMessageThread(ch, msg)
					})
				})
			}
		}
		if msg.SenderType == channels.SenderMember {
			if mem, ok := ch.MemberByID(msg.SenderID); ok {
				if mem.Enabled {
					add(func() { a.channelReplyButton(mem.Label(), func() { a.addChannelDraftMention(msg.TopicID, mem.ID) }) })
				}
			} else if msg.SenderHandle != "" {
				if m, ok := ch.MemberByHandle(msg.SenderHandle); !ok || m.Enabled {
					add(func() {
						a.channelReplyButton(channelMemberLabel(ch, msg.SenderHandle), func() { a.insertChannelMention(ch.ID, msg.TopicID, msg.SenderHandle) })
					})
				}
			}
		}
	})
}

func (a *App) channelReplyButton(name string, reply func()) {
	label := t("回复 @", "Reply @") + name
	a.channelFooterIconButton("reply", label, label, reply)
}

func channelDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	sec := ms / 1000
	if ms < 3_600_000 {
		return fmt.Sprintf("%dm%02ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%dh%02dm", sec/3600, (sec%3600)/60)
}

func (a *App) channelContextLabel(usage acp.TurnContext) {
	p := a.palette
	pct := 100 * float64(usage.Used) / float64(usage.Size)
	ringPct := pct
	ink := p.Muted
	if pct >= 90 {
		ink = p.Red
	} else if pct >= 75 {
		ink = p.Amber
	}
	tip := fmt.Sprintf(t("上下文 %.0f%%（%s / %s tokens）", "Context %.0f%% (%s / %s tokens)"), pct, formatTokenCount(usage.Used), formatTokenCount(usage.Size))
	badge := ""
	switch usage.Compact {
	case "compacted":
		if usage.AfterSize > 0 {
			afterPct := 100 * float64(usage.AfterUsed) / float64(usage.AfterSize)
			ringPct = afterPct
			ink = p.Green
			badge = "compacted"
			tip = fmt.Sprintf(t("已自动压缩：%.0f%% → %.0f%%（%s → %s / %s tokens）", "Auto-compacted: %.0f%% → %.0f%% (%s → %s / %s tokens)"),
				pct, afterPct, formatTokenCount(usage.Used), formatTokenCount(usage.AfterUsed), formatTokenCount(usage.AfterSize))
		}
	case "sent":
		tip += t("\n已发送 /compact，尚未确认用量下降", "\n/compact sent. No reduction reported yet.")
	case "unsupported":
		tip += t("\n此成员未声明支持 /compact，已跳过自动压缩", "\nAuto-compaction skipped. This agent did not advertise /compact.")
	case "failed":
		ink = p.Amber
		badge = "failed"
		tip += t("\n/compact 执行失败，已保留本轮回复", "\n/compact failed. The reply was preserved.")
	}
	ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Label(fmt.Sprintf(t("上下文 %.0f%%", "Context %.0f%%"), ringPct)).Tooltip(tip).Children(func() {
		ui.Box().Style(style.Width(14), style.Height(14), style.NoShrink(true)).Draw(func(canvas *ui.Painter, r ui.Rect) {
			ring := new(ui.Path).Circle(r.X+r.W/2, r.Y+r.H/2, 5.2)
			canvas.StrokePath(ring, 1.9, hexaAlpha(p.Faint, 0.32))
			fraction := float32(min(max(ringPct, 0), 100) / 100)
			if fraction > 0 {
				if fraction > 0.9 && fraction < 1 {
					ring.Cap(ui.ButtCap)
				}
				canvas.StrokePath(ring.Trim(0.75, min(1, 0.75+fraction)), 1.9, ink)
				if fraction > 0.25 {
					canvas.StrokePath(ring.Trim(0, fraction-0.25), 1.9, ink)
				}
			}
			if badge != "" {
				cx, cy := r.X+r.W-2.5, r.Y+r.H-2.5
				canvas.FillPath(new(ui.Path).Circle(cx, cy, 3.0), p.Canvas)
				canvas.FillPath(new(ui.Path).Circle(cx, cy, 2.0), ink)
			}
		})
		ui.Textf("%.0f%%", ringPct).Style(style.FontSize(metaFont), style.TextColor(ink), style.SingleLine(true))
	})
}

func (a *App) channelMessageCard(ch channels.Channel, top channels.Topic, row channelDisplayRow, memberSig string) {
	msg := row.msg
	p := a.palette
	switch msg.SenderType {
	case channels.SenderSystem:
		// A one-line notice reads as a centred pill. Anything carrying evidence —
		// a refusal's reason, a check's output — needs the width to be read, so it
		// gets the same plate a member's message does.
		if systemNoteIsEvidence(msg.Text) {
			a.channelEvidenceCard(msg)
			return
		}
		ui.Row().Key(fmt.Sprintf("ch-msg:%d", msg.ID)).Style(style.Width(style.Fill), style.Justify(style.Center), style.Align(style.Center), style.Gap(6)).Children(func() {
			bg := hexaAlpha(p.Faint, 0.14)
			ink := p.Muted
			if msg.Status == channels.MessageError {
				bg = mixColor(p.Surface, p.Red, 0.12)
				ink = p.Red
			}
			ui.Row().Style(style.Padding(4, 12), style.Radius(12), style.Background(bg), style.MaxWidth(580)).Children(func() {
				ui.Text(msg.Text).Style(style.FontSize(11), style.TextColor(ink))
			})
			if msg.Status == channels.MessageError {
				a.channelDeleteMessageAction(msg)
			}
		})

	case channels.SenderUser, channels.SenderExternal:
		// Right-aligned Feishu / WeChat outgoing bubble with user avatar on the right.
		who := ""
		if msg.SenderType == channels.SenderExternal {
			who = msg.SenderName
			if who == "" {
				who = t("你", "Me")
			}
			who += " · " + msg.Source
		}
		ui.Row().Key(fmt.Sprintf("ch-msg:%d", msg.ID)).Style(style.Width(style.Fill), style.Justify(style.End), style.Align(style.Start), style.Gap(10)).Children(func() {
			ui.Column().Style(style.MaxWidth(580), style.MinWidth(0), style.Align(style.End), style.Gap(4)).Children(func() {
				// Subtle meta row above bubble.
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Textf("#%d · %s", msg.ID, msg.CreatedAt.Format("15:04")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
					if who != "" {
						ui.Text(who).Style(style.FontSize(11), style.FontWeight(500), style.TextColor(p.Muted))
					}
				})
				// Unified soft brand-tinted outgoing bubble containing right-aligned
				// images above optional @mentions and text. MaxWidthPercent caps the
				// shrink-to-fit floor: an unbreakable word (a long URL) otherwise
				// widens the bubble past the column via its min-content width.
				bubbleBg := mixColor(p.Surface, p.Brand, 0.09)
				bubbleBorder := hexaAlpha(p.Brand, 0.16)
				bubbleBorderW := 1
				if a.channels.highlightMsgID == msg.ID {
					bubbleBg = mixColor(p.Surface, p.Brand, 0.16)
					bubbleBorder = p.Brand
					bubbleBorderW = 2
				}
				userText := a.channels.cachedCleanText(msg)
				ui.Column().Style(style.MaxWidth(style.Percent(100)), style.Padding(11, 14), style.Radius(12), style.Gap(8), style.Background(bubbleBg), style.BorderWidth(bubbleBorderW), style.BorderColor(bubbleBorder)).Children(func() {
					a.channelSentQuote(ch, msg)
					a.channelMessageImages(msg, false)
					if strings.TrimSpace(userText) != "" || len(msg.Mentions) > 0 {
						ui.Spans(channelUserSpans(ch, userText, msg.Mentions,
							ui.Span{Style: style.Of(style.FontSize(agentBodyFont), style.TextColor(p.Ink))},
							ui.Span{Style: style.Of(style.FontSize(agentBodyFont), style.TextColor(p.Brand), style.FontWeight(600))})).
							Style(style.MaxWidth(style.Percent(100)), style.LineHeight(conversationLineHeight)).Selectable()
					}
				})
				ui.Row().Style(style.Padding(0, 4), style.Gap(6), style.Align(style.Center)).Children(func() {
					a.channelMessageFooterActions(ch, msg)
				})
				a.channelMessageThreadChip(ch, top, msg)
			})
			if msg.SenderType == channels.SenderUser {
				a.personalAvatar(false)
				return
			}
			ui.Box().Style(style.Width(34), style.Height(34), style.Radius(10), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Background(hexaAlpha(p.Brand, 0.16)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.32))).Children(func() {
				ui.Text("IM").Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.Brand))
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

		if strings.TrimSpace(msg.SenderRemote) != "" {
			locLabel = t("远端 · ", "Remote · ") + msg.SenderRemote

		}

		highlighted := a.channels.highlightMsgID > 0 && channelRowContainsMessage(row, a.channels.highlightMsgID)
		ui.Row().Key(fmt.Sprintf("ch-msg:%d", msg.ID)).Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(10)).Children(func() {
			a.memberAgentAvatar(mem.Avatar, msg.SenderKind, 34, true)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MaxWidth(agentColumnWidth), style.Gap(5)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
					name := ui.Text(senderLabel).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.MaxWidth(170), style.Ellipsis("…"))
					if hasMem && mem.Role != "" {
						name.Tooltip(senderLabel + " · " + mem.Role)
					}
					hostIcon := "machine-local"
					if strings.TrimSpace(msg.SenderRemote) != "" {
						hostIcon = "machine-remote"
					}
					ui.Row().Style(style.Align(style.Center), style.NoShrink(true)).Label(locLabel).Tooltip(locLabel).Children(func() {
						if svg := Chrome(hostIcon); svg != nil {
							ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Muted), style.NoShrink(true))
						}
					})
					if msg.TriggerID > 0 {
						refLabel := a.channelTriggerRefLabel(ch, top.ID, msg.TriggerID)
						refTip := fmt.Sprintf(t("回复 %s（点击跳转）", "Reply %s (click to jump)"), refLabel)
						refBtn := ui.ButtonBase().Key(fmt.Sprintf("ch-ref:%d:%d", msg.ID, msg.TriggerID)).
							Style(style.Height(badgeHeight), style.Padding(0, 5), style.Radius(5), style.Align(style.Center), style.Gap(4)).
							Label(refLabel).
							Tooltip(refTip)
						refBtn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.10))))
						refBtn.Children(func() {
							if svg := Chrome("reply"); svg != nil {
								ui.Icon(svg).Style(style.Width(11.5), style.Height(11.5), style.TextColor(p.Brand), style.NoShrink(true))
							}
							ui.Text(refLabel).Style(style.FontSize(metaFont), style.TextColor(p.Brand), style.SingleLine(true))
						})
						refBtn.OnClick(func() {
							a.jumpToChannelMessage(top.ID, msg.TriggerID)
						})
					}
					if msg.Hop > 0 {
						ui.Row().Style(style.Height(badgeHeight), style.Padding(0, 5), style.Gap(3), style.Radius(5), style.Background(hexaAlpha(p.Faint, 0.14)), style.Align(style.Center), style.NoShrink(true)).
							Tooltip(fmt.Sprintf(t("自动接力第 %d 轮", "Auto-relay hop %d"), msg.Hop)).Children(func() {
							if svg := Chrome("workflow"); svg != nil {
								ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted), style.NoShrink(true))
							}
							ui.Textf("%d", msg.Hop).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true))
						})
					}
					if msg.Status == channels.MessageStreaming {
						ui.Text(t("正在输入…", "Typing…")).Style(style.FontSize(metaFont), style.TextColor(p.Brand))
						stop := ui.ButtonBase().Key(fmt.Sprintf("ch-stop:%d", msg.ID)).Style(style.Height(controlSize), style.Padding(0, 7), style.Radius(5)).
							Label(fmt.Sprintf(t("停止 %s", "Stop %s"), senderLabel)).
							Tooltip(t("只停止该成员本轮运行，其他成员继续", "Stop only this member's turn; others keep running"))
						stop.Style(style.Hover(style.Background(hexaAlpha(p.Red, 0.12))))
						stop.Children(func() {
							ui.Text(t("停止", "Stop")).Style(style.FontSize(metaFont), style.TextColor(p.Red))
						})
						stop.OnClick(func() {
							a.channelCancelMember(ch.ID, top.ID, msg.SenderID)
						})
					} else if msg.Status == channels.MessageCancelled {
						ui.Text(t("已中断", "Cancelled")).Style(style.FontSize(metaFont), style.TextColor(p.Amber))
					}
					metaText := fmt.Sprintf("#%d · %s", msg.ID, msg.CreatedAt.Format("15:04"))
					metaTip := fmt.Sprintf(t("消息 #%d · 开始 %s", "Message #%d · Started %s"), msg.ID, msg.CreatedAt.Format("15:04:05"))
					durText := ""
					if msg.DurationMs > 0 && msg.Status != channels.MessageStreaming {
						durText = channelDuration(msg.DurationMs)
						finishedAt := msg.CreatedAt.Add(time.Duration(msg.DurationMs) * time.Millisecond)
						metaTip = fmt.Sprintf(t("消息 #%d\n开始：%s\n完成：%s\n耗时：%s", "Message #%d\nStarted: %s\nFinished: %s\nDuration: %s"),
							msg.ID, msg.CreatedAt.Format("15:04:05"), finishedAt.Format("15:04:05"), durText)
					}
					ui.Text(metaText).Style(style.FontSize(metaFont), style.TextColor(p.Muted)).Tooltip(metaTip)
					if durText != "" {
						ui.Row().Style(style.Gap(3), style.Align(style.Center), style.NoShrink(true)).Tooltip(metaTip).Children(func() {
							if svg := Chrome("clock"); svg != nil {
								ui.Icon(svg).Style(style.Width(11.5), style.Height(11.5), style.TextColor(p.Muted), style.NoShrink(true))
							}
							ui.Text(durText).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true))
						})
					}
					if msg.Context != nil && msg.Context.Size > 0 {
						a.channelContextLabel(*msg.Context)
					}
				})

				bodyText, src, baseNotes := a.channels.cachedMessageMarkdown(ch, memberSig, msg)
				notes := mergeChannelMessageNotes(msg.ID, msg.Source == "channel_mcp", baseNotes, row.extraNotes)

				// Clean white incoming chat bubble.
				cardBg := p.Surface
				cardBorder := p.Hairline
				cardBorderW := 1
				if highlighted {
					cardBg = mixColor(p.Surface, p.Brand, 0.05)
					cardBorder = p.Brand
					cardBorderW = 2
				}
				ui.Column().Style(style.Width(style.Fill), style.Padding(11, 14), style.Radius(12), style.Gap(7), style.Background(cardBg), style.BorderWidth(cardBorderW), style.BorderColor(cardBorder)).Children(func() {
					if msg.Status == channels.MessageStreaming {
						sig := a.channels.ensureStreamSignals(ch, memberSig, msg)
						ui.DynamicOn(sig.toolsRev.Get, func(uint64) {
							latest, ok := a.channels.latestMessage(top.ID, msg.ID)
							if !ok {
								latest = msg
							}
							if len(latest.Tools) > 0 {
								a.channelToolGroup(latest)
							}
						})
						ui.DynamicOn(sig.hasBody.Get, func(hasBody bool) {
							if hasBody {
								opts := a.channelMarkdownOptions(ch, top, msg.ID)
								markdown.Stream(sig.text, sig.done, opts)
								return
							}
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Text(t("思考处理中…", "Thinking…")).Style(style.FontSize(listItemFont), style.TextColor(p.Muted))
							})
						})
					} else {
						if len(msg.Tools) > 0 {
							a.channelToolGroup(msg)
						}

						if strings.TrimSpace(bodyText) != "" {
							opts := a.channelMarkdownOptions(ch, top, msg.ID)
							markdown.View(src, opts)
						} else if len(notes) > 0 && len(msg.Tools) == 0 && msg.Status != channels.MessageError && msg.Status != channels.MessageCancelled {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								if svg := Chrome(channelNoteKindIcon(notes[0].Kind)); svg != nil {
									ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(workKindColor(notes[0].Kind, p)), style.NoShrink(true))
								}
								ui.Text(channelNotesQuietSummary(notes)).Style(style.FontSize(listItemFont), style.TextColor(p.Muted))
							})
						}
					}

					if msg.Status == channels.MessageCancelled && strings.TrimSpace(bodyText) == "" && len(msg.Tools) == 0 {
						ui.Text(t("本轮已中断，可用原消息和图片重新发送。", "Interrupted. Resend the original message and images.")).Style(style.FontSize(listItemFont), style.TextColor(p.Muted))
					}
					if msg.Status == channels.MessageError && msg.Error != "" {
						ui.Row().Style(style.Width(style.Fill), style.Padding(6, 10), style.Radius(7), style.Gap(6), style.Align(style.Center), style.Background(mixColor(p.Surface, p.Red, 0.10))).Children(func() {
							if svg := Chrome("alert"); svg != nil {
								ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Red), style.NoShrink(true))
							}
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(5)).Children(func() {
								message := msg.Error
								if message == acpservice.ChannelIdleError {
									message = t("模型响应超时，连续 5 分钟没有新输出或工具进展，本轮已停止。", acpservice.ChannelIdleError)
								}
								ui.Text(message).Style(style.FontSize(11), style.TextColor(p.Red))
								if hint := channelFailureHint(msg.Error); hint != "" && msg.Error != acpservice.ChannelIdleError {
									ui.Text(hint).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
									if hasMem {
										a.agentFooterAction(t("查看成员详情", "Member details"), hint, func() {
											a.dockCollapsed = false
											a.channels.dock.topicID = top.ID
											a.channels.dock.workOpen = false
											a.channels.dock.memberID = mem.ID
										})
									}
								}
							})
						})
					}
				})

				// Quiet action bar below the bubble.
				if msg.Status == channels.MessageStreaming {
					sig := a.channels.ensureStreamSignals(ch, memberSig, msg)
					ui.DynamicOn(sig.notesRev.Get, func(uint64) {
						curRow := row
						if latestRow, ok := a.channels.currentRows[msg.ID]; ok {
							curRow = latestRow
						}
						_, _, curBase := a.channels.cachedMessageMarkdown(ch, memberSig, curRow.msg)
						curNotes := mergeChannelMessageNotes(msg.ID, curRow.msg.Source == "channel_mcp", curBase, curRow.extraNotes)
						if len(curNotes) > 0 || len(curRow.extraPosts) > 0 {
							ui.Row().Style(style.Width(style.Fill), style.Padding(0, 4), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
								if len(curNotes) > 0 {
									a.channelMessageNoteReactions(curRow.msg, curNotes)
								}
								if len(curRow.extraPosts) > 0 {
									a.channelMessageFoldedPosts(msg.ID, curRow.extraPosts)
								}
							})
						}
					})
				} else {
					ui.Row().Style(style.Width(style.Fill), style.Padding(0, 4), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
						if len(notes) > 0 {
							a.channelMessageNoteReactions(msg, notes)
						}
						if len(row.extraPosts) > 0 {
							a.channelMessageFoldedPosts(msg.ID, row.extraPosts)
						}
						if len(msg.Mentions) > 0 {
							ui.Text("→").Style(style.FontSize(metaFont), style.TextColor(p.Muted))
							for _, h := range msg.Mentions {
								ui.Text("@"+channelMemberLabel(ch, h)).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Brand))
							}
						}
						ui.Spacer()
						a.channelMessageFooterActions(ch, msg)

					})
					a.channelMessageThreadChip(ch, top, msg)
				}
			})
		})
	}
}

// channelDeleteMessageAction removes one failed message card from the topic.
func (a *App) channelDeleteMessageAction(msg channels.Message) {
	a.agentFooterAction(t("删除", "Delete"), t("删除这条错误消息", "Delete this error message"), func() {
		if a.channels == nil {
			return
		}
		if err := a.channelDeleteMessage(msg.ChannelID, msg.TopicID, msg.ID); err != nil {
			a.err = err.Error()
			return
		}
		a.refreshChannelsCache(msg.ChannelID, msg.TopicID)
	})
}

type channelToolPhaseItem struct {
	globalIdx int
	tool      channels.ToolSummary
}

type channelToolPhase struct {
	idx       int
	narration string
	items     []channelToolPhaseItem
}

func channelBuildToolPhases(tools []channels.ToolSummary) ([]channelToolPhase, bool) {
	hasNarration := false
	distinct := map[int]bool{}
	for _, tl := range tools {
		if strings.TrimSpace(tl.Phase) != "" {
			hasNarration = true
		}
		if tl.PhaseIdx > 0 {
			distinct[tl.PhaseIdx] = true
		}
	}
	if !hasNarration && len(distinct) <= 1 {
		return nil, false
	}
	var phases []channelToolPhase
	lastRawIdx := 0
	for i, tl := range tools {
		pIdx := tl.PhaseIdx
		if pIdx <= 0 {
			if lastRawIdx > 0 {
				pIdx = lastRawIdx
			} else {
				pIdx = 1
			}
		}
		if len(phases) == 0 || lastRawIdx != pIdx {
			phases = append(phases, channelToolPhase{
				idx:       len(phases) + 1,
				narration: strings.TrimSpace(tl.Phase),
			})
			lastRawIdx = pIdx
		}
		last := &phases[len(phases)-1]
		if last.narration == "" && strings.TrimSpace(tl.Phase) != "" {
			last.narration = strings.TrimSpace(tl.Phase)
		}
		last.items = append(last.items, channelToolPhaseItem{globalIdx: i, tool: tl})
	}
	return phases, len(phases) > 0
}

// channelToolGroup renders a member turn's tool calls using the Option A
// phased vertical timeline when intermediate narrations exist, or the flat
// agentStepRow / agentStepDrawer layout for legacy / single-phase turns.
func (a *App) channelToolGroup(msg channels.Message) {
	p := a.palette
	tools := msg.Tools
	if len(tools) == 0 {
		return
	}
	if a.channels.expandedTools == nil {
		a.channels.expandedTools = map[int64]bool{}
	}
	if a.channels.expandedToolPhases == nil {
		a.channels.expandedToolPhases = map[string]bool{}
	}
	expandedSig := ui.NewSignal(a.channels.expandedTools[msg.ID])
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
	phases, phased := channelBuildToolPhases(tools)
	summary := channelToolGroupSummary(tools, active)
	if phased && len(phases) > 0 {
		summary = fmt.Sprintf(t("%d 个阶段 · ", "%d phases · "), len(phases)) + summary
	}
	dur := ""
	if startMs > 0 && endMs > startMs {
		dur = agentDuration(endMs - startMs)
	}

	ui.Column().Key(fmt.Sprintf("ch-tools:%d", msg.ID)).Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		ui.DynamicOn(expandedSig.Get, func(expanded bool) {
			a.agentStepRow(expanded, func() {
				next := !expanded
				a.channels.expandedTools[msg.ID] = next
				expandedSig.Set(next)
			}, marker, false, func() {
				ui.Text(summary).Style(style.FontSize(actionFont), style.FontWeight(500), style.TextColor(p.Muted), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
			}, func() {
				if active {
					ui.Text(agentSpinnerFrame()).Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(marker))
				} else {
					ui.Box().Style(style.Width(5), style.Height(5), style.Radius(2.5), style.Background(marker))
				}
				if dur != "" {
					ui.Text(dur).Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Faint))
				}
			})
			if !expanded {
				return
			}
			a.agentStepDrawer(func() {
				renderList := func() {
					if !phased {
						ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
							for i, tl := range tools {
								a.channelToolCard(msg.ID, i, tl)
							}
						})
						return
					}
					ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						for pIdx, ph := range phases {
							phaseActive := false
							phaseFailed := false
							phaseTools := make([]channels.ToolSummary, 0, len(ph.items))
							for _, it := range ph.items {
								phaseTools = append(phaseTools, it.tool)
								st := strings.ToLower(it.tool.Status)
								if st == "pending" || st == "in_progress" || st == "running" {
									phaseActive = true
								}
								if st == "failed" || st == "error" {
									phaseFailed = true
								}
							}
							phaseKey := fmt.Sprintf("%d:%d", msg.ID, ph.idx)
							defaultOpen := true
							if active {
								defaultOpen = pIdx == len(phases)-1
							}
							openVal := defaultOpen
							if saved, ok := a.channels.expandedToolPhases[phaseKey]; ok {
								openVal = saved
							}
							phaseOpenSig := ui.NewSignal(openVal)
							railColor := p.Hairline
							if phaseActive {
								railColor = p.Brand
							} else if phaseFailed {
								railColor = p.Red
							}
							badgeBg := p.Raised
							badgeInk := p.Ink
							if phaseActive {
								badgeBg = p.Brand
								badgeInk = hex(0xffffff)
							}
							label := strings.TrimSpace(ph.narration)
							if label == "" {
								label = fmt.Sprintf(t("阶段 %d", "Phase %d"), ph.idx)
							}
							pillText := channelToolGroupSummary(phaseTools, phaseActive)
							phItems := ph.items
							phIdxNum := ph.idx
							phTip := ph.narration
							ui.Row().Key("ch-phase:"+phaseKey).Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Stretch)).Children(func() {
								ui.Box().Style(style.Width(2), style.Radius(1), style.Background(railColor), style.NoShrink(true))
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
									ui.DynamicOn(phaseOpenSig.Get, func(pOpen bool) {
										hdr := ui.Row().Key("ch-phase-hdr:"+phaseKey).Style(style.Width(style.Fill), style.Padding(3, 6), style.Radius(6), style.Gap(6), style.Align(style.Center)).Label(label)
										hdr.Style(style.Hover(style.Background(p.Hover)))
										if phTip != "" {
											hdr.Tooltip(phTip)
										}
										hdr.Children(func() {
											ui.Row().Style(style.Width(18), style.Height(18), style.Radius(9), style.Background(badgeBg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
												ui.Textf("%d", phIdxNum).Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(badgeInk), style.SingleLine(true))
											})
											ui.Text(label).Style(style.FontSize(actionFont), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.MaxLines(2), style.Ellipsis("…"))
											ui.Row().Style(style.Padding(1, 6), style.Radius(5), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline), style.NoShrink(true), style.Align(style.Center)).Children(func() {
												ui.Text(pillText).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true))
											})
											chev := "chevron-right"
											if pOpen {
												chev = "chevron-down"
											}
											if svg := Chrome(chev); svg != nil {
												ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Faint), style.NoShrink(true))
											}
										})
										hdr.OnClick(func() {
											next := !pOpen
											a.channels.expandedToolPhases[phaseKey] = next
											phaseOpenSig.Set(next)
										})
										if pOpen {
											ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
												for _, it := range phItems {
													a.channelToolCard(msg.ID, it.globalIdx, it.tool)
												}
											})
										}
									})
								})
							})
						}
					})
				}
				if len(tools) > 8 {
					maxH := float32(280)
					if phased {
						maxH = 340
					}
					ui.ScrollView().Key(fmt.Sprintf("ch-tools-scroll:%d", msg.ID)).TrackScroll(a.channels.toolScrollPtr(msg.ID)).Style(style.MaxHeight(maxH), style.Width(style.Fill)).Children(renderList)
				} else {
					renderList()
				}
			})
		})
	})
}

func (a *App) channelToolCard(msgID int64, idx int, tl channels.ToolSummary) {
	p := a.palette
	if a.channels.expandedToolItems == nil {
		a.channels.expandedToolItems = map[string]bool{}
	}
	itemKey := fmt.Sprintf("%d:%d", msgID, idx)
	openSig := ui.NewSignal(a.channels.expandedToolItems[itemKey])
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
	kindLabel := toolKindLabel(tl.Kind)
	titleColor := p.Ink
	if !hasDrawer {
		titleColor = p.Muted
	}

	ui.Column().Key("ch-tool-item:"+itemKey).Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		ui.DynamicOn(openSig.Get, func(open bool) {
			c := ui.Current()
			var toggle func()
			if hasDrawer {
				toggle = func() {
					next := !open
					a.channels.expandedToolItems[itemKey] = next
					openSig.Set(next)
				}
			}
			a.agentStepRow(open && hasDrawer, toggle, color, true, func() {
				if core != "" {
					ui.Text(core).Style(style.Font(homeMonoFont), style.FontSize(actionFont), style.TextColor(titleColor), style.Grow(1), style.MaxLines(1), style.Ellipsis("…")).Tooltip(cmd)
				} else {
					ui.Text(headline).Style(style.FontSize(actionFont), style.TextColor(titleColor), style.Grow(1), style.MaxLines(1), style.Ellipsis("…")).Tooltip(tl.Name)
				}
			}, func() {
				if tl.Kind != "" && (core != "" || (!strings.EqualFold(headline, tl.Kind) && headline != kindLabel)) {
					ui.Text("· "+kindLabel).Style(style.Width(78), style.FontSize(metaFont), style.TextColor(p.Faint), style.MaxLines(1), style.Ellipsis("…"), style.NoShrink(true)).Tooltip(kindLabel)
				}
				ui.Row().Style(style.Width(72), style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() {
					st := strings.ToLower(tl.Status)
					if st == "pending" || st == "in_progress" || st == "running" {
						ui.Text(agentSpinnerFrame()).Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(color))
					} else {
						ui.Box().Style(style.Width(5), style.Height(5), style.Radius(2.5), style.Background(color))
					}
					if dur != "" {
						ui.Text(dur).Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Faint))
					}
				})
			})
			if !open || !hasDrawer {
				return
			}
			a.agentStepDrawer(func() {
				if cmd != "" {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Text(t("完整执行命令", "Full command")).Style(style.FontSize(metaFont), style.TextColor(p.Faint), style.Grow(1))
						a.agentFooterAction(t("复制", "Copy"), t("复制命令", "Copy command"), func() {
							c.WriteClipboard(cmd)
						})
					})
					ui.Row().Style(style.Width(style.Fill), style.Padding(4, 8), style.Gap(6), style.Radius(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Align(style.Start)).Children(func() {
						ui.Text("$").Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Faint), style.NoShrink(true))
						ui.ScrollView().Key("ch-cmd:"+itemKey).Style(style.MaxHeight(100), style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Text(cmd).Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Muted)).Selectable()
						})
					})
				}
				if out := strings.TrimRight(tl.Output, "\n"); out != "" {
					lines := strings.Split(out, "\n")
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Textf(t("输出 (%d 行)", "Output (%d lines)"), len(lines)).Style(style.FontSize(metaFont), style.TextColor(p.Faint), style.Grow(1))
						a.agentFooterAction(t("复制", "Copy"), t("复制输出", "Copy output"), func() {
							c.WriteClipboard(out)
						})
					})
					ui.ScrollView().Key("ch-out:"+itemKey).Style(style.MaxHeight(160), style.Width(style.Fill)).Children(func() {
						ui.Column().Style(style.Width(style.Fill), style.Padding(4, 8), style.Radius(6), style.Background(p.Raised)).Children(func() {
							ui.Text(out).Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Muted)).Selectable()
						})
					})
				}
			})
		})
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

func (a *App) channelCodeBlock(b *markdown.CodeBlockView, index int, msgID int64, p Palette) {
	if a.channels.expandedCodeBlocks == nil {
		a.channels.expandedCodeBlocks = map[string]bool{}
	}
	key := fmt.Sprintf("%d:%d", msgID, index)
	expanded := a.channels.expandedCodeBlocks[key]
	code := b.Code()
	tall := channelCodeBlockOverflows(code)
	label := channelCodeBlockHeader(b.Language, b.Info)

	box := ui.Column().Direction(ui.LeftToRight).Style(style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Radius(8), style.AlignSelf(style.Stretch), style.Overflow(style.Clip))
	box.Children(func() {
		head := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Padding(4, 8))
		head.Children(func() {
			if svg := Chrome("folder"); svg != nil && label != b.Language {
				ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted), style.NoShrink(true))
			}
			ui.Text(label).Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(label)
			if tall {
				toggleLabel := t("展开全部代码", "Show all code")
				if expanded {
					toggleLabel = t("收起", "Collapse")
				}
				toggle := ui.ButtonBase().Key("ch-code-toggle:"+key).Style(style.Height(controlSize), style.Padding(0, 6), style.Radius(5)).
					Label(toggleLabel).Tooltip(toggleLabel)
				toggle.Style(style.Hover(style.Background(hexaAlpha(p.Ink, 0.06))))
				toggle.Children(func() {
					ui.Text(toggleLabel).Style(style.FontSize(metaFont), style.TextColor(p.Brand), style.SingleLine(true))
				})
				toggle.OnClick(func() {
					a.channels.expandedCodeBlocks[key] = !expanded
					a.syncChannelTimeline()
				})
			}
			b.CopyButton()
		})
		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
		if tall && !expanded {
			ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(channelCodeBlockMaxHeight)).Children(func() {
				b.Body()
			})
		} else {
			b.Body()
		}
	})
}

func (a *App) channelMarkdownOptions(ch channels.Channel, top channels.Topic, msgID int64) *markdown.Options {
	p := a.palette
	theme := conversationMarkdownTheme(p)
	index := 0
	return &markdown.Options{
		Theme:    theme,
		WrapCode: true,
		CodeBlock: func(b *markdown.CodeBlockView) {
			a.channelCodeBlock(b, index, msgID, p)
			index++
		},
		OnLink: func(url string) {
			if a.openChannelLink(url) {
				return
			}
			if handle, ok := strings.CutPrefix(url, mentionScheme); ok {
				// Clicking an @member answers them, as the footer's reply does.
				if m, ok := ch.MemberByHandle(handle); ok && m.Enabled {
					a.addChannelDraftMention(top.ID, m.ID)
				}
				return
			}
			if idStr, ok := strings.CutPrefix(url, msgRefScheme); ok {
				if id, err := strconv.ParseInt(idStr, 10, 64); err == nil && id > 0 {
					a.jumpToChannelMessage(top.ID, id)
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
func (a *App) channelApprovalCards(channelID, topicID string) {
	items := a.channelApprovalsForTopic(channelID, topicID)
	if len(items) == 0 {
		return
	}
	ch, _ := a.activeChannel()
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(6, 16), style.Gap(6), style.Background(mixColor(p.Surface, p.Amber, 0.08))).Children(func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(mixColor(p.Hairline, p.Amber, 0.35)))
		for idx, item := range items {
			loc := t("本地", "Local")
			if item.Remote != "" {
				loc = t("远端 · ", "Remote · ") + item.Remote
			}
			ui.Column().Key("ch-apr:"+item.MemberID).Style(style.Width(style.Fill), style.Padding(8, 12), style.Radius(10), style.Gap(6), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(mixColor(p.Hairline, p.Amber, 0.45))).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
					if svg := Chrome("lock"); svg != nil {
						ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Amber))
					}
					member, _ := ch.MemberByID(item.MemberID)
					member.AgentKind = item.AgentKind
					a.memberMark(member, 13, p.Ink)
					memberName := item.MemberLabel
					if memberName == "" {
						memberName = item.Handle
					}
					ui.Textf("%s (%s)", memberName, loc).Style(style.FontSize(actionFont), style.FontWeight(style.Bold), style.TextColor(p.Ink))
					ui.Spacer()
					if item.Request != nil {
						badge := t("等待权限审批", "Awaiting approval")
						if item.PendingCount > 1 {
							badge = fmt.Sprintf(t("等待权限审批 (%d)", "Awaiting approval (%d)"), item.PendingCount)
						}
						ui.Text(badge).Style(style.FontSize(actionFont), style.FontWeight(style.Bold), style.TextColor(p.Amber))
					} else {
						badge := t("等待你的回答", "Awaiting response")
						if item.PendingCount > 1 {
							badge = fmt.Sprintf(t("等待你的回答 (%d)", "Awaiting response (%d)"), item.PendingCount)
						}
						ui.Text(badge).Style(style.FontSize(actionFont), style.FontWeight(style.Bold), style.TextColor(p.Amber))
					}
				})
				if item.Request != nil {
					summary := agentApprovalSummary(item.Request.Request)
					if summary != "" {
						ui.Text(summary).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Muted), style.MaxLines(3))
					}
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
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
								ui.PrimaryButton(label).Style(style.Height(toolButtonSize), style.FontSize(actionFont)).OnClick(func() {
									a.channelApprove(item.ChannelID, item.TopicID, item.MemberID, optID)
								})
							} else {
								ui.Button(label).Style(style.Height(toolButtonSize), style.FontSize(actionFont)).OnClick(func() {
									a.channelApprove(item.ChannelID, item.TopicID, item.MemberID, optID)
								})
							}
						}
						if len(item.Request.Request.Options) == 0 {
							allowLbl := t("允许", "Allow")
							denyLbl := t("拒绝", "Deny")
							if idx == 0 {
								allowLbl += " ⌘↵"
								denyLbl += " ⌘⌫"
							}
							ui.PrimaryButton(allowLbl).Style(style.Height(toolButtonSize), style.FontSize(actionFont)).OnClick(func() {
								a.channelApprove(item.ChannelID, item.TopicID, item.MemberID, "allow_once")
							})
							ui.Button(denyLbl).Style(style.Height(toolButtonSize), style.FontSize(actionFont)).OnClick(func() {
								a.channelApprove(item.ChannelID, item.TopicID, item.MemberID, "")
							})
						}
						ui.Spacer()
						if mem, ok := ch.MemberByID(item.MemberID); ok && !mem.AutoApprove {
							a.agentFooterAction(t("开启此成员自动审批", "Auto-approve member"), t("开启后自动放行该成员后续工具调用", "Enable auto-approve for this member"), func() {
								a.channelSetMemberAutoApprove(ch.ID, mem, true)
							})
						}
					})
				} else if item.Elicit != nil {
					ui.Text(item.Elicit.Request.Message).Style(style.FontSize(actionFont), style.TextColor(p.Ink), style.MaxLines(4))
					draft := ""
					if item.ElicitDraft != nil {
						draft = item.ElicitDraft["answer"]
					}
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						answer := ui.NewSignal(draft)
						ui.Watch(answer.Get, func(next, _ string) {
							draft = next
							if item.ElicitDraft != nil {
								item.ElicitDraft["answer"] = draft
							}
						})
						ui.TextInput(answer).Placeholder(t("输入回答…", "Type your answer…")).Style(style.Grow(1))
						if item.ElicitDraft != nil {
							item.ElicitDraft["answer"] = draft
						}
						ui.PrimaryButton(t("提交", "Submit")).Style(style.Height(toolButtonSize), style.FontSize(actionFont)).OnClick(func() {
							a.channelElicitAnswer(item.ChannelID, item.TopicID, item.MemberID, "accept", map[string]any{"answer": draft})
						})
						ui.Button(t("跳过", "Decline")).Style(style.Height(toolButtonSize), style.FontSize(actionFont)).OnClick(func() {
							a.channelElicitAnswer(item.ChannelID, item.TopicID, item.MemberID, "decline", nil)
						})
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

func (st *channelsState) listPtr(topicID string) *listStateUI {
	if st.lists == nil {
		st.lists = map[string]*listStateUI{}
	}
	if l, ok := st.lists[topicID]; ok && l != nil {
		return l
	}
	l := &listStateUI{FollowEnd: true, FollowAnimation: &ui.Smooth}
	st.lists[topicID] = l
	return l
}

func (st *channelsState) toolScrollPtr(msgID int64) *ui.ScrollState {
	if st.toolScrolls == nil {
		st.toolScrolls = map[int64]*ui.ScrollState{}
	}
	if s, ok := st.toolScrolls[msgID]; ok && s != nil {
		return s
	}
	s := ui.NewScrollState()
	st.toolScrolls[msgID] = s
	return s
}

func channelMembersSig(ch channels.Channel) string {
	if len(ch.Members) == 0 {
		return ""
	}
	var b strings.Builder
	for _, m := range ch.Members {
		b.WriteString(m.ID)
		b.WriteByte(':')
		b.WriteString(m.Handle)
		b.WriteByte(':')
		b.WriteString(m.DisplayName)
		b.WriteByte(';')
	}
	return b.String()
}

func (st *channelsState) cachedCleanText(msg channels.Message) string {
	if st == nil {
		return stripChannelTopicTags(msg.Text)
	}
	if st.msgRenderCache == nil {
		st.msgRenderCache = map[int64]channelRenderedMsg{}
	}
	if ent, ok := st.msgRenderCache[msg.ID]; ok && ent.rawText == msg.Text {
		return ent.cleanText
	}
	if len(st.msgRenderCache) > 2000 {
		clear(st.msgRenderCache)
	}
	clean := stripChannelTopicTags(msg.Text)
	st.msgRenderCache[msg.ID] = channelRenderedMsg{
		rawText:   msg.Text,
		cleanText: clean,
	}
	return clean
}

var channelNoteKinds = []string{"结论", "完成", "证据", "事实", "假设", "待决", "阻塞", "排除"}

func isChannelNoteKind(kind string) bool {
	switch kind {
	case "事实", "证据", "假设", "排除", "结论", "完成", "阻塞", "待决":
		return true
	default:
		return false
	}
}

func channelNoteKindIcon(kind string) string {
	switch kind {
	case "结论", "完成":
		return "check"
	case "事实", "证据":
		return "note"
	case "待决", "阻塞":
		return "alert"
	case "排除":
		return "x"
	case "假设":
		return "sparkles"
	default:
		return "note"
	}
}

type channelDisplayRow struct {
	msg        channels.Message
	extraNotes []channelMessageNote
	extraPosts []channels.Message
}

type channelTurnKey struct {
	senderID  string
	triggerID int64
	hop       int
}

type channelRoundTurnKey struct {
	round     int
	senderID  string
	triggerID int64
	hop       int
}

type channelRoundSenderKey struct {
	round    int
	senderID string
}

func isFoldableMCPNotePost(msg channels.Message) ([]channelMessageNote, bool) {
	if msg.SenderType != channels.SenderMember || msg.Source != "channel_mcp" || msg.Status != channels.MessageDone {
		return nil, false
	}
	switch msg.WorkAction {
	case "", "workspace_add_fact", "workspace_add_evidence", "workspace_add_hypothesis":
	default:
		return nil, false
	}
	if msg.HasRequests || len(msg.Tools) > 0 || len(msg.Images) > 0 || len(msg.Mentions) > 0 {
		return nil, false
	}
	body, notes := extractChannelMessageNotes(msg.Text)
	if strings.TrimSpace(body) != "" || len(notes) == 0 {
		return nil, false
	}
	for i := range notes {
		notes[i].SourceID = msg.ID
	}
	return notes, true
}

// isFoldableMCPReplyPost reports whether a channel_mcp post is a same-turn
// progress/duplicate reply that should be folded under the member's primary
// ACP reply card rather than rendered as a separate chat bubble. Dispatch posts
// that wake or assign other members stay visible as their own cards.
func isFoldableMCPReplyPost(msg channels.Message) bool {
	if msg.SenderType != channels.SenderMember || msg.Source != "channel_mcp" || msg.Status != channels.MessageDone {
		return false
	}
	if len(msg.Tools) > 0 || len(msg.Images) > 0 || len(msg.Mentions) > 0 || msg.HasRequests {
		return false
	}
	switch msg.WorkAction {
	case "channel_reply", "task_update", "":
		return msg.TriggerID > 0
	}
	return false
}

// Keep independent public replies visible, even when the same agent posted
// them while working on the same request. Only merge progress or a known echo.
func sameChannelReport(owner, post channels.Message) bool {
	if owner.TriggerID != post.TriggerID || owner.Status != channels.MessageDone || strings.TrimSpace(owner.Text) == "" {
		return false
	}
	if post.WorkAction == "task_update" {
		return true
	}
	body := strings.TrimSpace(post.Text)
	if body == "" {
		return false
	}
	if strings.TrimSpace(owner.Text) == body || (len([]rune(body)) >= 12 && strings.Contains(owner.Text, body)) {
		return true
	}
	ref := fmt.Sprintf("#%d", post.ID)
	for _, id := range channelCitationPattern.FindAllString(owner.Text, -1) {
		if id == ref {
			return true
		}
	}
	for _, prefix := range []string{"中间过程汇报", "进度更新", "已收到请求，正在", "Progress:"} {
		if strings.HasPrefix(body, prefix) {
			return true
		}
	}
	return false
}

var channelCitationPattern = regexp.MustCompile(`#[0-9]+`)

// buildChannelDisplayRows folds pure MCP workspace note posts (evidence, fact,
// hypothesis, etc.) and non-dispatch same-turn MCP replies published during a
// member's turn into that turn's primary reply card, or merges consecutive
// standalone MCP note posts into a single card. Underlying messages and #IDs
// remain untouched for MCP sync, citations, and workspace view.
func buildChannelDisplayRows(msgs []channels.Message) []channelDisplayRow {
	if len(msgs) == 0 {
		return nil
	}
	rounds := make([]int, len(msgs))
	turnOwner := map[channelRoundTurnKey]int64{}
	byGroup := map[string]int64{}
	owners := map[int64]int{}
	roundOwner := map[channelRoundSenderKey]int64{}
	round := 0
	for i, msg := range msgs {
		if msg.SenderType == channels.SenderUser || msg.SenderType == channels.SenderExternal {
			round++
		}
		rounds[i] = round
		if msg.SenderType == channels.SenderMember && msg.Source != "channel_mcp" && msg.SenderID != "" {
			if msg.Status != channels.MessageDone && msg.Status != channels.MessageStreaming {
				continue
			}
			owners[msg.ID] = i
			if msg.TurnGroup != "" {
				byGroup[msg.TurnGroup] = msg.ID
			}
			turnOwner[channelRoundTurnKey{round: round, senderID: msg.SenderID, triggerID: msg.TriggerID, hop: msg.Hop}] = msg.ID
			roundOwner[channelRoundSenderKey{round: round, senderID: msg.SenderID}] = msg.ID
		}
	}
	lookupOwner := func(r int, msg channels.Message) (int64, bool) {
		if msg.TurnGroup != "" {
			id, ok := byGroup[msg.TurnGroup]
			return id, ok && msgs[owners[id]].SenderID == msg.SenderID
		}
		if id, ok := turnOwner[channelRoundTurnKey{round: r, senderID: msg.SenderID, triggerID: msg.TriggerID, hop: msg.Hop}]; ok {
			return id, true
		}
		if msg.TriggerID == 0 {
			if id, ok := roundOwner[channelRoundSenderKey{round: r, senderID: msg.SenderID}]; ok {
				return id, true
			}
		}
		return 0, false
	}

	extraNotesByOwner := map[int64][]channelMessageNote{}
	extraPostsByOwner := map[int64][]channels.Message{}
	rows := make([]channelDisplayRow, 0, len(msgs))
	ownerRowIdx := map[int64]int{}
	standaloneMCP := map[int]channelTurnKey{}
	for i, msg := range msgs {
		r := rounds[i]
		if msg.SenderType == channels.SenderUser || msg.SenderType == channels.SenderExternal {
			rows = append(rows, channelDisplayRow{msg: msg})
			continue
		}
		if notes, ok := isFoldableMCPNotePost(msg); ok {
			if ownerID, hasOwner := lookupOwner(r, msg); hasOwner {
				extraNotesByOwner[ownerID] = append(extraNotesByOwner[ownerID], notes...)
				continue
			}
			key := channelTurnKey{senderID: msg.SenderID, triggerID: msg.TriggerID, hop: msg.Hop}
			if lastIdx := len(rows) - 1; lastIdx >= 0 {
				if prevKey, isStandalone := standaloneMCP[lastIdx]; isStandalone && prevKey == key {
					rows[lastIdx].extraNotes = append(rows[lastIdx].extraNotes, notes...)
					continue
				}
			}
			standaloneMCP[len(rows)] = key
			rows = append(rows, channelDisplayRow{msg: msg})
			continue
		}
		if isFoldableMCPReplyPost(msg) {
			if ownerID, hasOwner := lookupOwner(r, msg); hasOwner && sameChannelReport(msgs[owners[ownerID]], msg) {
				extraPostsByOwner[ownerID] = append(extraPostsByOwner[ownerID], msg)
				continue
			}
		}
		rowIdx := len(rows)
		rows = append(rows, channelDisplayRow{msg: msg})
		if msg.SenderType == channels.SenderMember && msg.Source != "channel_mcp" && msg.SenderID != "" {
			ownerRowIdx[msg.ID] = rowIdx
		}
	}
	for ownerID, notes := range extraNotesByOwner {
		if idx, ok := ownerRowIdx[ownerID]; ok {
			rows[idx].extraNotes = append(rows[idx].extraNotes, notes...)
		}
	}
	for ownerID, posts := range extraPostsByOwner {
		if idx, ok := ownerRowIdx[ownerID]; ok {
			rows[idx].extraPosts = append(rows[idx].extraPosts, posts...)
		}
	}
	return rows
}

func channelRowContainsMessage(row channelDisplayRow, msgID int64) bool {
	if msgID <= 0 {
		return false
	}
	if row.msg.ID == msgID {
		return true
	}
	for _, p := range row.extraPosts {
		if p.ID == msgID {
			return true
		}
	}
	for _, n := range row.extraNotes {
		if n.SourceID == msgID {
			return true
		}
	}
	return false
}

func channelRowIndexForMessage(rows []channelDisplayRow, msgID int64) int {
	for i, row := range rows {
		if channelRowContainsMessage(row, msgID) {
			return i
		}
	}
	return -1
}

func (a *App) channelTriggerRefLabel(ch channels.Channel, topicID string, triggerID int64) string {
	if a.channels != nil {
		for _, m := range a.channels.timelineMessages(topicID) {
			if m.ID != triggerID {
				continue
			}
			switch m.SenderType {
			case channels.SenderUser:
				return fmt.Sprintf(t("你 #%d", "You #%d"), triggerID)
			case channels.SenderExternal:
				who := strings.TrimSpace(m.SenderName)
				if who == "" {
					who = t("你", "You")
				}
				return fmt.Sprintf("%s #%d", who, triggerID)
			case channels.SenderMember:
				who := m.SenderName
				if mem, ok := ch.MemberByID(m.SenderID); ok {
					who = mem.Label()
				} else if who == "" {
					who = m.SenderHandle
				}
				if who != "" {
					return fmt.Sprintf("@%s #%d", who, triggerID)
				}
			}
			break
		}
	}
	return fmt.Sprintf("#%d", triggerID)
}

func mergeChannelMessageNotes(msgID int64, isMCP bool, base, extra []channelMessageNote) []channelMessageNote {
	if len(extra) == 0 {
		if !isMCP || len(base) == 0 {
			return base
		}
		out := make([]channelMessageNote, len(base))
		for i, n := range base {
			n.SourceID = msgID
			out[i] = n
		}
		return out
	}
	type noteDedupKey struct{ kind, text string }
	seen := make(map[noteDedupKey]bool, len(base)+len(extra))
	out := make([]channelMessageNote, 0, len(base)+len(extra))
	for _, n := range base {
		if isMCP && n.SourceID == 0 {
			n.SourceID = msgID
		}
		k := noteDedupKey{n.Kind, n.Text}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, n)
	}
	for _, n := range extra {
		k := noteDedupKey{n.Kind, n.Text}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, n)
	}
	return out
}

// extractChannelMessageNotes separates structured collaboration notes (both raw
// [[kind:value]] directives and interpreted "kind · value" lines) from the
// conversational body while leaving fenced code blocks untouched.
func extractChannelMessageNotes(text string) (string, []channelMessageNote) {
	stripped := stripChannelTopicTags(text)
	if stripped == "" {
		return "", nil
	}
	var bodyLines []string
	var notes []channelMessageNote
	fenced := false
	for _, line := range strings.Split(stripped, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			fenced = !fenced
			bodyLines = append(bodyLines, line)
			continue
		}
		if fenced {
			bodyLines = append(bodyLines, line)
			continue
		}
		if kind, val, ok := parseInterpretedNoteLine(s); ok {
			notes = append(notes, channelMessageNote{Kind: kind, Text: val})
			continue
		}
		if strings.Contains(line, "[[") && strings.Contains(line, "]]") {
			remain, extracted := extractInlineBracketNotes(line)
			if len(extracted) > 0 {
				notes = append(notes, extracted...)
				if strings.TrimSpace(remain) != "" {
					bodyLines = append(bodyLines, strings.TrimRight(remain, " \t"))
				}
				continue
			}
		}
		bodyLines = append(bodyLines, line)
	}
	if len(notes) == 0 {
		return stripped, nil
	}
	// Collapse redundant blank lines left behind by removed note lines.
	var compact []string
	prevBlank := true
	for _, l := range bodyLines {
		blank := strings.TrimSpace(l) == ""
		if blank && prevBlank {
			continue
		}
		compact = append(compact, l)
		prevBlank = blank
	}
	for len(compact) > 0 && strings.TrimSpace(compact[len(compact)-1]) == "" {
		compact = compact[:len(compact)-1]
	}
	return strings.Join(compact, "\n"), notes
}

func parseInterpretedNoteLine(s string) (kind, val string, ok bool) {
	for _, k := range channelNoteKinds {
		if rest, cut := strings.CutPrefix(s, k+" · "); cut {
			val = strings.TrimSpace(rest)
			if val != "" {
				return k, val, true
			}
		}
	}
	return "", "", false
}

func extractInlineBracketNotes(line string) (string, []channelMessageNote) {
	var out strings.Builder
	var notes []channelMessageNote
	i := 0
	for i < len(line) {
		start := strings.Index(line[i:], "[[")
		if start < 0 {
			out.WriteString(line[i:])
			break
		}
		start += i
		end := strings.Index(line[start+2:], "]]")
		if end < 0 {
			out.WriteString(line[i:])
			break
		}
		end += start + 2
		inner := line[start+2 : end]
		kind, val, hasSep := strings.Cut(inner, ":")
		if !hasSep {
			kind, val, hasSep = strings.Cut(inner, "：")
		}
		kind = strings.TrimSpace(kind)
		val = strings.TrimSpace(val)
		if hasSep && isChannelNoteKind(kind) && val != "" {
			out.WriteString(line[i:start])
			notes = append(notes, channelMessageNote{Kind: kind, Text: val})
			i = end + 2
			continue
		}
		out.WriteString(line[i : end+2])
		i = end + 2
	}
	return out.String(), notes
}

type channelNoteGroup struct {
	kind  string
	items []channelMessageNote
}

func groupChannelMessageNotes(notes []channelMessageNote) []channelNoteGroup {
	if len(notes) == 0 {
		return nil
	}
	byKind := map[string][]channelMessageNote{}
	for _, n := range notes {
		byKind[n.Kind] = append(byKind[n.Kind], n)
	}
	var out []channelNoteGroup
	for _, k := range channelNoteKinds {
		if items := byKind[k]; len(items) > 0 {
			out = append(out, channelNoteGroup{kind: k, items: items})
		}
	}
	return out
}

func channelNotesQuietSummary(notes []channelMessageNote) string {
	groups := groupChannelMessageNotes(notes)
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		parts = append(parts, fmt.Sprintf(t("%d 条%s", "%d %s"), len(g.items), workLabel(g.kind)))
	}
	return fmt.Sprintf(t("已记录 %s，点击下方按钮查看详情", "Recorded %s — click below to inspect"), strings.Join(parts, " · "))
}

func channelNoteGroupTooltip(kind string, items []channelMessageNote) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%d)", workLabel(kind), len(items))
	limit := min(len(items), 3)
	for i := 0; i < limit; i++ {
		preview := strings.Join(strings.Fields(items[i].Text), " ")
		r := []rune(preview)
		if len(r) > 72 {
			preview = string(r[:72]) + "…"
		}
		if len(items) > 1 {
			fmt.Fprintf(&b, "\n%d. %s", i+1, preview)
		} else {
			fmt.Fprintf(&b, "\n%s", preview)
		}
	}
	if len(items) > limit {
		fmt.Fprintf(&b, t("\n… 还有 %d 条", "\n… +%d more"), len(items)-limit)
	}
	b.WriteString(t("\n点击查看完整信息", "\nClick to inspect"))
	return b.String()
}

func (a *App) channelMessageNoteReactions(msg channels.Message, notes []channelMessageNote) {
	msgID := msg.ID
	channelRegion(a, func() string {
		if a.channels.notePopMsgID == msgID {
			return ":" + a.channels.notePopKind
		}
		return ""
	}, func() { a.channelNoteButtons(msg, notes) })
}

func (a *App) channelMessageFoldedPosts(msgID int64, posts []channels.Message) {
	channelRegion(a, func() bool {
		return a.channels.postPopMsgID == msgID
	}, func() { a.channelFoldedPostsButton(msgID, posts) })
}

func (a *App) channelFoldedPostsButton(msgID int64, posts []channels.Message) {
	if len(posts) == 0 {
		return
	}
	st := a.channels
	p := a.palette
	active := st.postPopMsgID == msgID
	label := fmt.Sprintf(t("执行过程 %d", "Process %d"), len(posts))
	tip := fmt.Sprintf(t("已折叠本轮 %d 条同轮过程汇报，点击查看完整内容", "%d same-turn progress post(s) folded — click to inspect"), len(posts))
	btn := ui.ButtonBase().Key(fmt.Sprintf("ch-posts-btn:%d", msgID)).
		Style(style.Height(22), style.Padding(0, 7), style.Radius(11)).Label(label).Tooltip(tip)
	if active {
		btn.Style(style.Background(hexaAlpha(p.Brand, 0.16)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.42)))
	} else {
		btn.Style(style.Background(hexaAlpha(p.Muted, 0.08)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Muted, 0.20)))
		btn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.10)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.28))))
	}
	btn.Children(func() {
		ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
			if svg := Chrome("note"); svg != nil {
				ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted), style.NoShrink(true))
			}
			ui.Text(t("执行过程", "Process")).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Muted), style.SingleLine(true))
			ui.Text(fmt.Sprint(len(posts))).Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true))
		})
	})
	btn.OnClick(func() {
		if st.postPopMsgID == msgID {
			st.postPopMsgID = 0
		} else {
			st.postPopMsgID = msgID
		}
	})
	if active {
		a.channelFoldedPostsPopover(btn, msgID, posts)
	}
}

func (a *App) channelFoldedPostsPopover(anchor ui.Element, msgID int64, posts []channels.Message) {
	c := ui.Current()
	st := a.channels
	p := a.palette
	open := ui.NewSignal(true)
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Key(fmt.Sprintf("ch-posts-pop:%d", msgID))
		panel.Style(style.Width(420), style.Padding(12, 14), style.Radius(12), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Edge), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 36, Spread: 0, Color: style.RGBA(0, 0, 0, 0.20)}), style.Overflow(style.Clip))
		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(t("本轮过程消息", "Same-turn process posts")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Radius(9), style.Background(hexaAlpha(p.Brand, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Textf(t("%d 条", "%d"), len(posts)).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Brand))
				})
				ui.Spacer()
				closeBtn := ui.ButtonBase().Key(fmt.Sprintf("ch-posts-close:%d", msgID)).Style(style.Width(20), style.Height(20), style.Radius(6), style.Justify(style.Center), style.Align(style.Center)).Label(t("关闭", "Close"))
				closeBtn.Style(style.Hover(style.Background(p.Hover)))
				closeBtn.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
					}
				})
				closeBtn.OnClick(func() {
					open.Set(false)
				})
			})
			ui.ScrollView().Key(fmt.Sprintf("ch-posts-scroll:%d", msgID)).Style(style.Width(style.Fill), style.MaxHeight(320)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
					for i, item := range posts {
						pm := item
						ui.Column().Key(fmt.Sprintf("ch-post-item:%d:%d", msgID, pm.ID)).Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Gap(5), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Textf("#%d · %s", pm.ID, pm.CreatedAt.Format("15:04:05")).Style(style.Font(homeMonoFont), style.FontSize(badgeFont), style.TextColor(p.Muted))
								if pm.WorkAction != "" {
									ui.Text(pm.WorkAction).Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
								}
								ui.Spacer()
								cp := ui.ButtonBase().Key(fmt.Sprintf("ch-post-cp:%d:%d", msgID, i)).Style(style.Width(20), style.Height(20), style.Radius(5), style.Justify(style.Center), style.Align(style.Center)).Label(t("复制", "Copy")).Tooltip(t("复制此条", "Copy post"))
								cp.Style(style.Hover(style.Background(p.Hover)))
								cp.Children(func() {
									if svg := Chrome("copy"); svg != nil {
										ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
									}
								})
								cp.OnClick(func() {
									c.WriteClipboard(pm.Text)
								})
							})
							ui.Text(strings.TrimSpace(pm.Text)).Style(style.FontSize(12), style.LineHeight(1.5), style.TextColor(p.Ink)).Selectable()
						})
					}
				})
			})
		})
	}, ui.Placement{Side: ui.SideTop, Align: style.Start, Offset: 6})

	ui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			return
		}
		st.postPopMsgID = 0
	})
}
func (a *App) channelNoteButtons(msg channels.Message, notes []channelMessageNote) {
	msgID := msg.ID
	groups := groupChannelMessageNotes(notes)
	if len(groups) == 0 {
		return
	}
	st := a.channels
	p := a.palette
	for _, grp := range groups {
		g := grp
		tint := workKindColor(g.kind, p)
		active := st.notePopMsgID == msgID && (st.notePopKind == g.kind || (st.notePopKind == "" && g.kind == groups[0].kind))
		label := fmt.Sprintf("%s %d", workLabel(g.kind), len(g.items))
		btn := ui.ButtonBase().Key(fmt.Sprintf("ch-note-btn:%d:%s", msgID, g.kind)).
			Style(style.Height(22), style.Padding(0, 7), style.Radius(11)).Label(label).
			Tooltip(channelNoteGroupTooltip(g.kind, g.items))
		switch {
		case active:
			btn.Style(style.Background(hexaAlpha(tint, 0.16)), style.BorderWidth(1), style.BorderColor(hexaAlpha(tint, 0.42)))
		default:
			btn.Style(style.Background(hexaAlpha(tint, 0.06)), style.BorderWidth(1), style.BorderColor(hexaAlpha(tint, 0.16)))
			btn.Style(style.Hover(style.Background(hexaAlpha(tint, 0.12)), style.BorderWidth(1), style.BorderColor(hexaAlpha(tint, 0.28))))
		}
		btn.Children(func() {
			ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
				if svg := Chrome(channelNoteKindIcon(g.kind)); svg != nil {
					ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(tint), style.NoShrink(true))
				}
				ui.Text(workLabel(g.kind)).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(tint), style.SingleLine(true))
				ui.Text(fmt.Sprint(len(g.items))).Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true))
			})
		})
		btn.OnClick(func() {
			if st.notePopMsgID == msgID && st.notePopKind == g.kind {
				st.notePopMsgID = 0
				st.notePopKind = ""
			} else {
				st.notePopMsgID = msgID
				st.notePopKind = g.kind
			}
		})
		if st.notePopMsgID == msgID && (st.notePopKind == g.kind || (st.notePopKind == "" && g.kind == groups[0].kind)) {
			a.channelMessageNotePopover(btn, msg, notes, groups)
		}
	}
}

func (a *App) channelMessageNotePopover(anchor ui.Element, msg channels.Message, allNotes []channelMessageNote, groups []channelNoteGroup) {
	msgID := msg.ID
	c := ui.Current()
	st := a.channels
	p := a.palette
	open := ui.NewSignal(true)
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Key(fmt.Sprintf("ch-note-pop:%d", msgID))
		panel.Style(style.Width(410), style.Padding(12, 14), style.Radius(12), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Edge), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 36, Spread: 0, Color: style.RGBA(0, 0, 0, 0.20)}), style.Overflow(style.Clip))

		promote := a.notePromotionAction(msg.ChannelID, msg.TopicID)
		activeKind := st.notePopKind
		var shown []channelMessageNote
		if activeKind == "" {
			shown = allNotes
		} else {
			for _, n := range allNotes {
				if n.Kind == activeKind {
					shown = append(shown, n)
				}
			}
		}
		if len(shown) == 0 {
			shown = allNotes
			activeKind = ""
		}

		headerTitle := t("协作记录", "Notes")
		headerTint := p.Brand
		headerIcon := "note"
		if activeKind != "" {
			headerTitle = workLabel(activeKind)
			headerTint = workKindColor(activeKind, p)
			headerIcon = channelNoteKindIcon(activeKind)
		}

		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				if svg := Chrome(headerIcon); svg != nil {
					ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(headerTint), style.NoShrink(true))
				}
				ui.Text(headerTitle).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Radius(9), style.Background(hexaAlpha(headerTint, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Textf(t("%d 条", "%d"), len(shown)).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(headerTint))
				})
				ui.Spacer()
				a.agentFooterAction(t("复制全部", "Copy all"), t("复制当前列表全部内容", "Copy all shown notes"), func() {
					lines := make([]string, 0, len(shown))
					for _, n := range shown {
						lines = append(lines, workLabel(n.Kind)+" · "+n.Text)
					}
					c.WriteClipboard(strings.Join(lines, "\n"))
				})
				closeBtn := ui.ButtonBase().Key(fmt.Sprintf("ch-note-close:%d", msgID)).Style(style.Width(20), style.Height(20), style.Radius(6), style.Justify(style.Center), style.Align(style.Center)).Label(t("关闭", "Close"))
				closeBtn.Style(style.Hover(style.Background(p.Hover)))
				closeBtn.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
					}
				})
				closeBtn.OnClick(func() {
					open.Set(false)
				})
			})

			if len(groups) > 1 {
				ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
					allActive := activeKind == ""
					allTab := ui.ButtonBase().Key(fmt.Sprintf("ch-note-tab:%d:all", msgID)).Style(style.Height(22), style.Padding(0, 8), style.Radius(11)).
						Label(fmt.Sprintf(t("全部 %d", "All %d"), len(allNotes)))
					if allActive {
						allTab.Style(style.Background(hexaAlpha(p.Brand, 0.14)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.35)))
					} else {
						allTab.Style(style.Hover(style.Background(p.Hover)))
						allTab.Style(style.Background(p.Raised))
					}
					allTab.Children(func() {
						ink := p.Muted
						if allActive {
							ink = p.Brand
						}
						ui.Textf(t("全部 %d", "All %d"), len(allNotes)).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(ink))
					})
					allTab.OnClick(func() {
						st.notePopKind = ""
					})
					for _, grp := range groups {
						g := grp
						isSel := activeKind == g.kind
						tint := workKindColor(g.kind, p)
						tab := ui.ButtonBase().Key(fmt.Sprintf("ch-note-tab:%d:%s", msgID, g.kind)).Style(style.Height(22), style.Padding(0, 8), style.Radius(11)).
							Label(fmt.Sprintf("%s %d", workLabel(g.kind), len(g.items)))
						if isSel {
							tab.Style(style.Background(hexaAlpha(tint, 0.16)), style.BorderWidth(1), style.BorderColor(hexaAlpha(tint, 0.40)))
						} else {
							tab.Style(style.Hover(style.Background(p.Hover)))
							tab.Style(style.Background(p.Raised))
						}
						tab.Children(func() {
							ink := p.Muted
							if isSel {
								ink = tint
							}
							ui.Textf("%s %d", workLabel(g.kind), len(g.items)).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(ink))
						})
						tab.OnClick(func() {
							st.notePopKind = g.kind
						})
					}
				})
			}

			ui.ScrollView().Key(fmt.Sprintf("ch-note-scroll:%d:%s", msgID, activeKind)).Style(style.Width(style.Fill), style.MaxHeight(300)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
					for i, item := range shown {
						n := item
						tint := workKindColor(n.Kind, p)
						ui.Column().Key(fmt.Sprintf("ch-note-item:%d:%d", msgID, i)).Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Gap(5), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(tint), style.NoShrink(true))
								if activeKind == "" {
									ui.Text(workLabel(n.Kind)).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(tint))
								}
								if n.SourceID > 0 {
									ui.Textf("#%d", n.SourceID).Style(style.Font(homeMonoFont), style.FontSize(badgeFont), style.TextColor(p.Faint))
								} else if len(shown) > 1 {
									ui.Textf("#%d", i+1).Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
								}
								ui.Spacer()
								source := n.SourceID
								if source == 0 {
									source = msgID
								}
								promote(fmt.Sprintf("ch-note-promote:%d:%d", msgID, i), channels.Note{Kind: n.Kind, Text: n.Text, Source: source})
								cp := ui.ButtonBase().Key(fmt.Sprintf("ch-note-cp:%d:%d", msgID, i)).Style(style.Width(20), style.Height(20), style.Radius(5), style.Justify(style.Center), style.Align(style.Center)).Label(t("复制", "Copy")).Tooltip(t("复制此条", "Copy note"))
								cp.Style(style.Hover(style.Background(p.Hover)))
								cp.Children(func() {
									if svg := Chrome("copy"); svg != nil {
										ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
									}
								})
								cp.OnClick(func() {
									c.WriteClipboard(n.Text)
								})
							})
							ui.Text(n.Text).Style(style.FontSize(12), style.LineHeight(1.5), style.TextColor(p.Ink)).Selectable()
						})
					}
				})
			})
		})
	}, ui.Placement{Side: ui.SideTop, Align: style.Start, Offset: 6})

	ui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			return
		}
		st.notePopMsgID = 0
		st.notePopKind = ""
	})
}

func (st *channelsState) cachedMessageMarkdown(ch channels.Channel, memberSig string, msg channels.Message) (string, string, []channelMessageNote) {
	if st == nil {
		clean, notes := extractChannelMessageNotes(msg.Text)
		return clean, channelMentionMarkdown(ch, clean), notes
	}
	if st.msgRenderCache == nil {
		st.msgRenderCache = map[int64]channelRenderedMsg{}
	}
	if ent, ok := st.msgRenderCache[msg.ID]; ok && ent.rawText == msg.Text && ent.hasMarkdown && ent.memberSig == memberSig {
		return ent.cleanText, ent.markdownSrc, ent.notes
	}
	if len(st.msgRenderCache) > 2000 {
		clear(st.msgRenderCache)
	}
	clean, notes := extractChannelMessageNotes(msg.Text)
	src := ""
	if strings.TrimSpace(clean) != "" {
		src = channelMentionMarkdown(ch, clean)
	}
	st.msgRenderCache[msg.ID] = channelRenderedMsg{
		rawText:     msg.Text,
		memberSig:   memberSig,
		cleanText:   clean,
		markdownSrc: src,
		notes:       notes,
		hasMarkdown: true,
	}
	return clean, src, notes
}

func (a *App) channelMentionCompletion(popKey string, input *ui.TextAreaElement, draftPtr *string, latest func() (channels.Channel, channels.Topic), selection *int, escaped map[string]string) func(ui.TextKey) bool {
	p := a.palette
	_, top := latest()
	completeMention := func(prefix string, m channels.Member) {
		curCh, _ := latest()
		_, end := input.TextSelection()
		input.ReplaceText(utf8.RuneCountInString(prefix), end, draftMentionToken(curCh, m))
		*selection = 0
		delete(escaped, top.ID)
		input.Focus()
	}
	channelRegion(a, func() string {
		start, end := input.TextSelection()
		return fmt.Sprintf("%s\x00%d\x00%s/%d/%d", *draftPtr, *selection, escaped[top.ID], start, end)
	}, func() {
		curCh, curTop := latest()
		_, query, hasQuery := mentionAtCaret(input, *draftPtr)
		var matches []channels.Member
		if hasQuery && escaped[curTop.ID] != *draftPtr {
			matches = matchChannelMembers(curCh.Members, query)
		}
		if len(matches) > 6 {
			matches = matches[:6]
		}
		if len(matches) == 0 {
			return
		}
		if *selection < 0 {
			*selection = 0
		}
		if *selection >= len(matches) {
			*selection = len(matches) - 1
		}
		pickMember := func(m channels.Member) {
			if prefix, _, ok := mentionAtCaret(input, *draftPtr); ok {
				completeMention(prefix, m)
			}
		}
		open := ui.NewSignal(true)
		ui.PopoverBase(input.Element, open, func(panel ui.Element) {
			panel.Key("ch-mention-pop:" + popKey)
			panel.Style(style.Width(460), style.Padding(5), style.Radius(10), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Edge), style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: 0, Color: style.RGBA(0, 0, 0, 0.22)}), style.Overflow(style.Clip))
			ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				for i, m := range matches {
					selected := i == *selection
					row := ui.Row().Key("ch-ac:"+m.ID).Style(style.Width(style.Fill), style.Padding(6, 8), style.Gap(8), style.Radius(7), style.Align(style.Center))
					if selected {
						row.Style(style.Background(hexaAlpha(p.Brand, 0.13)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.30)))
					} else {
						row.Style(style.Hover(style.Background(p.Hover)))
					}
					row.Children(func() {
						a.memberMark(m, 14, p.Ink)
						ui.Text(m.Label()).Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.Ink))
						if !strings.EqualFold(m.Label(), m.Handle) {
							ui.Text("@"+m.Handle).Style(style.FontSize(actionFont), style.TextColor(p.Faint))
						}
						loc := t("本地", "Local")
						locColor := p.Green
						if m.Remote != "" {
							loc = m.Remote
							locColor = p.Brand
						}
						ui.Row().Style(style.Height(17), style.Padding(0, 5), style.Radius(5), style.Background(hexaAlpha(locColor, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							ui.Text(loc).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(locColor))
						})
						if m.Role != "" {
							ui.Text(m.Role).Style(style.FontSize(actionFont), style.TextColor(p.Muted), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
						}
					})
					row.OnClick(func() {
						pickMember(m)
					})
				}
				ui.Row().Style(style.Width(style.Fill), style.Padding(2, 6, 0, 6)).Children(func() {
					ui.Text(t("↑↓ 方向键选择 · Enter/Tab 确认 · Esc 关闭", "↑↓ Select · Enter/Tab Confirm · Esc Close")).
						Style(style.FontSize(metaFont), style.TextColor(p.Faint))
				})
			})
		}, ui.Placement{Side: ui.SideTop, Align: style.Start, Offset: 8})

		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			escaped[curTop.ID] = *draftPtr
		})
	})

	return func(k ui.TextKey) bool {
		curCh, curTop := latest()
		curPrefix, curQuery, curHas := mentionAtCaret(input, *draftPtr)
		var curMatches []channels.Member
		if curHas && escaped[curTop.ID] != *draftPtr {
			curMatches = matchChannelMembers(curCh.Members, curQuery)
		}
		if len(curMatches) > 6 {
			curMatches = curMatches[:6]
		}
		if len(curMatches) > 0 && k.Mods == 0 {
			switch k.Key {
			case ui.KeyDown:
				*selection = (*selection + 1) % len(curMatches)
				return true
			case ui.KeyUp:
				*selection = (*selection - 1 + len(curMatches)) % len(curMatches)
				return true
			case ui.KeyEnter, ui.KeyTab:
				idx := *selection
				if idx < 0 || idx >= len(curMatches) {
					idx = 0
				}
				completeMention(curPrefix, curMatches[idx])
				return true
			case ui.KeyEscape:
				escaped[curTop.ID] = *draftPtr
				return true
			}
		}

		return false
	}
}
func (a *App) channelInputButtons(key string, input *ui.TextAreaElement, latest func() (channels.Channel, channels.Topic), pickImages func(), checked func(channels.Member) bool, toggle func(channels.Member)) {
	p := a.palette
	pick := ui.ButtonBase().Key("ch-pick-img:"+key).Label(t("图片", "Image")).Tooltip(t("粘贴、拖入或选择图片", "Paste, drop or pick pictures")).Style(style.Width(toolButtonSize), style.Height(toolButtonSize), style.Radius(6), style.Align(style.Center), style.Justify(style.Center), style.Hover(style.Background(p.ChipHover)))
	pick.Children(func() {
		ui.Icon(Chrome("paperclip")).Style(style.Width(17), style.Height(17), style.TextColor(p.Muted))
	})
	pick.OnClick(func() { pickImages() })
	at := ui.Row().Key("ch-mention-picker:"+key).Label(t("提及成员", "Mention member")).Tooltip(t("提及成员", "Mention member")).Style(style.Width(toolButtonSize), style.Height(toolButtonSize), style.Radius(6), style.Align(style.Center), style.Justify(style.Center), style.Hover(style.Background(p.ChipHover)))
	at.Children(func() { ui.Text("@").Style(style.FontSize(17), style.TextColor(p.Muted)) })
	at.PopoverMenuButton(func(menu *ui.Menu) {
		menuCh, _ := latest()
		for _, member := range menuCh.Members {
			if member.Enabled {
				menu.Item("@" + member.Label()).Checked(checked(member)).OnClick(func() { toggle(member); input.Focus() })
			}
		}
	})

}
func (a *App) channelComposer(ch channels.Channel, top channels.Topic) {
	c := ui.Current()
	st := a.channels
	p := a.palette
	draftPtr := st.draftPtr(top.ID)
	initialRev := st.revision
	latest := func() (channels.Channel, channels.Topic) {
		if st.revision != initialRev {
			if curCh, curTop, ok := a.activeTopic(); ok && curCh.ID == ch.ID && curTop.ID == top.ID {
				return curCh, curTop
			}
		}
		return ch, top
	}

	wrap := ui.Column().Key("ch-composer-wrap:"+top.ID).Style(style.Width(style.Fill), style.Padding(8, 16, 14, 16), style.Gap(6))
	composerWidth := func() float32 {
		w := wrap.Bounds().W
		if w <= 0 {
			w = c.Size().Peek().Width
		}
		return w
	}
	wrap.Children(func() {
		type composerStripKey struct {
			rev      uint64
			mentions string
			narrow   bool
		}
		channelRegion(a, func() composerStripKey {
			return composerStripKey{
				rev:      st.revision,
				mentions: strings.Join(st.draftMentions[top.ID], ","),
				narrow:   composerWidth() < 500,
			}
		}, func() {
			curCh, curTop := latest()
			width := composerWidth()
			responded := channelRoundResponded(st.messages[curTop.ID])
			a.topicActionCard(curCh, curTop)
			enabledCount := 0
			for _, m := range curCh.Members {
				if m.Enabled {
					enabledCount++
				}
			}
			if enabledCount > 0 && !curCh.IsDM() {
				ui.Row().Key("ch-quick-strip:"+curTop.ID).Style(style.Width(style.Fill), style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
					// Keep quick mentions from displacing the conversation in narrow panes.
					if enabledCount > 6 || (width < 500 && enabledCount > 2) {
						picker := ui.Row().Style(style.Height(toolButtonSize), style.Padding(0, 9), style.Radius(agentChipRadius), style.Gap(6), style.Align(style.Center), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline)).Label(t("选择提及成员", "Choose members"))
						picker.Style(style.Hover(style.Background(p.Hover)))
						picker.Children(func() {
							ui.Text(t("@ 提及成员", "@ Mention")).Style(style.FontSize(actionFont), style.TextColor(p.Ink))
							ui.Icon(Chrome("chevron-down")).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted))
						})
						picker.PopoverMenuButton(func(menu *ui.Menu) {
							menuCh, menuTop := latest()
							for _, m := range menuCh.Members {
								if m.Enabled {
									menu.Item("@" + m.Label()).ID("ch-qm:" + m.ID).Checked(a.hasChannelDraftMention(menuTop.ID, m.ID)).OnClick(func() {
										a.toggleChannelDraftMention(menuTop.ID, m.ID)
									})
								}
							}
						})
						if lead, ok := curCh.MemberByID(curCh.LeadMemberID); ok && lead.Enabled {
							ui.Text(t("主理 @", "Lead @")+lead.Label()).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
						}
						return
					}
					ui.Text(t("快捷提及", "Mention")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
					for _, m := range curCh.Members {
						if !m.Enabled {
							continue
						}
						isPicked := a.hasChannelDraftMention(curTop.ID, m.ID)
						rt := a.channelMemberRuntime(curCh.ID, curTop.ID, m.ID)
						var badges []string
						var badgeLabel string
						var badgeColor style.Color
						switch {
						case rt.State == channels.MemberRunning:
							badges = append(badges, t("正在执行", "Running"))
							badgeLabel, badgeColor = t("执行中", "Running"), p.Brand
						case rt.State == channels.MemberNeedsInput:
							badgeLabel, badgeColor = t("待审批", "Approval"), p.Amber
						case responded[m.ID]:
							badges = append(badges, t("已在本轮响应", "Responded this round"))
							badgeLabel, badgeColor = t("已响应", "Replied"), p.Green
						case curCh.LeadMemberID == m.ID:
							badges = append(badges, t("当前主理", "Current lead"))
							badgeLabel, badgeColor = t("主理", "Lead"), p.Brand
						}
						if curCh.LeadMemberID == m.ID && badgeLabel != t("主理", "Lead") {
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
						btn := ui.ButtonBase().Key("ch-qm:"+m.ID).Style(style.Height(toolButtonSize), style.Padding(0, 8), style.Radius(agentChipRadius)).Label(tag).Tooltip(tip)
						ink := p.Ink
						switch {
						case isPicked:
							btn.Style(style.Background(hexaAlpha(p.Brand, 0.11)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.45)))
							ink = p.Brand
						default:
							btn.Style(style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Hairline))
							btn.Style(style.Hover(style.Background(p.Hover), style.BorderWidth(1), style.BorderColor(p.Edge)))
						}
						btn.Children(func() {
							ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
								a.memberMark(m, 14, p.Ink)
								ui.Text(tag).Style(style.FontSize(actionFont), style.TextColor(ink), style.SingleLine(true), style.MaxWidth(112), style.Ellipsis("…"))
								if badgeLabel != "" {
									ui.Text(badgeLabel).Style(style.FontSize(badgeFont), style.FontWeight(500), style.TextColor(badgeColor), style.SingleLine(true))
								}
								if rt.Queued > 0 {
									ui.Textf(t("队列 %d", "Q %d"), rt.Queued).Style(style.FontSize(badgeFont), style.TextColor(p.Amber), style.SingleLine(true))
								}
							})
						})
						btn.OnClick(func() {
							a.toggleChannelDraftMention(curTop.ID, m.ID)
						})
					}
				})
			}
		})

		card := ui.Column().Key("ch-composer-card:"+top.ID).Style(style.Width(style.Fill), style.Padding(12, 14, 10, 14), style.Radius(14), style.Gap(8), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Edge))
		dragging := ui.NewSignal(false)
		card.OnFileDragOver(dragging.Set)
		card.Style(style.BorderColor(func() style.Color {
			if dragging.Get() {
				return p.Brand
			}
			return p.Edge
		}))
		card.OnFileDrop(func(dropped []string) {
			a.draftImageTarget(top.ID).addFiles(dropped)
		})
		card.Children(func() {
			type composerHeadKey struct {
				rev    uint64
				quote  int64
				images int
			}
			channelRegion(a, func() composerHeadKey {
				return composerHeadKey{st.revision, st.quotes[top.ID].id, len(st.draftImages[top.ID])}
			}, func() {
				curCh, curTop := latest()
				if q := st.quotes[curTop.ID]; q.id > 0 {
					a.channelQuoteBar(curTop.ID, q)
				}
				if imgs := st.draftImages[curTop.ID]; len(imgs) > 0 {
					ui.Row().Key("ch-img-row:"+curTop.ID).Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6), style.Align(style.Center)).Children(func() {
						for i, att := range imgs {
							idx := i
							a.channelImageChip(fmt.Sprintf("chimg:%s:%d", curTop.ID, i), att.Name, att.Data, att.MimeType, func() {
								if cur := st.draftImages[curTop.ID]; idx < len(cur) {
									st.draftImages[curTop.ID] = append(cur[:idx], cur[idx+1:]...)
								}
							})
						}
					})
				}
				a.channelComposerQueueTray(curCh, curTop)
			})

			draftSig := bindUI(draftPtr)
			input := ui.TextAreaBase(draftSig)
			st.draftEditor, st.draftEditorTopic = input, top.ID
			ui.OnCleanup(func() {
				if st.draftEditor == input {
					st.draftEditor = nil
					st.draftEditorTopic = ""
				}
			})
			input.TextRanges(func() []ui.TextRange {
				a.channelUIRev.Get()
				curCh, _ := latest()
				return draftMentionRanges(curCh, draftSig.Get(), p)
			})
			ui.Watch(draftSig.Get, func(text, _ string) {
				curCh, _ := latest()
				st.syncDraftMentions(curCh, top.ID, text)
			})
			mentionKey := a.channelMentionCompletion(top.ID, input, draftPtr, latest, &st.mentionIdx, st.mentionEsc)
			input.Lines(2, 8).
				Placeholder(bindStringUI(func() string {
					curCh, curTop := latest()
					if curCh.IsDM() {
						if dmMem, ok := curCh.DMMember(); ok {
							return fmt.Sprintf(t("直接给 %s 发消息（免 @）…", "Message %s directly…"), dmMem.Label())
						}
						return t("发送私聊消息…", "Send a direct message…")
					}
					if hint := a.channelActiveNextHint(curCh.ID, curTop.ID); hint != "" {
						return hint + "  ⇥ Tab"
					}
					if lead, ok := curCh.MemberByID(curCh.LeadMemberID); ok && lead.Enabled {
						return fmt.Sprintf(t("发送消息，默认由 @%s 响应…", "Message the topic, @%s replies by default…"), lead.Label())
					}
					return t("发送消息，输入 @ 选择成员…", "Message the topic, @ to mention…")
				})).Key("ch-draft:"+top.ID).
				Style(style.FontSize(agentBodyFont), style.LineHeight(conversationLineHeight), style.Width(style.Fill), style.PlaceholderColor(p.Faint))
			input.OnPaste(func(text string) bool {
				return a.openChannelLink(strings.TrimSpace(text)) || a.draftImageTarget(top.ID).paste()
			})
			if st.refocus {
				input.AutoFocus()
				st.refocus = false
			}
			ui.OnFrame(func(ui.Frame) bool {
				if st.refocus {
					st.refocus = false
					input.Focus()
				}
				return true
			})

			input.OnTextKey(func(k ui.TextKey) bool {
				curCh, curTop := latest()
				if mentionKey(k) {
					return true
				}
				if strings.TrimSpace(*draftPtr) == "" {
					if k.Mods == 0 && k.Key == ui.KeyTab && *draftPtr == "" {
						if hint := a.channelActiveNextHint(curCh.ID, curTop.ID); hint != "" {
							*draftPtr = hint
							k.SetText(hint)
							n := utf8.RuneCountInString(hint)
							input.SetTextSelection(n, n)
							a.notifyChannelsUI()
							return true
						}
					}
					if k.Mods == 0 && k.Key == ui.KeyEscape && *draftPtr == "" {
						if hint := a.channelActiveNextHint(curCh.ID, curTop.ID); hint != "" {
							if st.dismissedNextHint == nil {
								st.dismissedNextHint = map[string]string{}
							}
							st.dismissedNextHint[curTop.ID] = hint
							a.notifyChannelsUI()
							return true
						}
					}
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
				if k.Mods == 0 && k.Key == ui.KeyBackspace && deleteDraftMention(input, curCh, *draftPtr) {
					return true
				}
				if k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Cmd) {
					a.sendChannelDraftWithMode(curCh.ID, curTop.ID, k.Mods == ui.Cmd)
					return true
				}
				return false
			})

			channelRegion(a, func() string {
				_, curTop := latest()
				return fmt.Sprintf("%s\x00%d\x00%s\x00%s", *draftPtr, len(st.draftImages[top.ID]), curTop.ExecMode, strings.Join(st.draftMentions[top.ID], ","))
			}, func() {
				curCh, curTop := latest()
				curSelected := a.cleanDraftMentions(curCh, curTop.ID)
				width := composerWidth()
				ui.Row().Key("ch-composer-foot:"+curTop.ID).Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					body := channelDraftBody(curCh, *draftPtr)
					if body == "/" {
						ui.Button(t("旁路提问", "Side question")).OnClick(func() { a.openChannelSideQuery(curCh.ID, curTop.ID, "", "") })
						ui.Button(t("查看进度", "Progress")).OnClick(func() {
							if d := a.openChannelSideQuery(curCh.ID, curTop.ID, "", ""); d != nil {
								a.runChannelSideQuery(d, sidequery.Request{Kind: "progress"})
							}
						})
						return
					}
					if _, ok, _ := channels.ParseSideCommand(body); ok {
						ui.Text(t("只读查询 · 不加入任务队列", "Read-only query · No queue")).Style(style.Grow(1), style.FontSize(metaFont), style.TextColor(p.Muted))
						ui.PrimaryButton(t("查询", "Query")).OnClick(func() { a.sendChannelDraftWithMode(curCh.ID, curTop.ID, false) })
						return
					}
					canSend := body != "" || len(st.draftImages[curTop.ID]) > 0
					busy := 0
					if canSend {
						for _, target := range a.channelDraftTargets(curCh, *draftPtr, curSelected) {
							rt := a.channelMemberRuntime(curCh.ID, curTop.ID, target.ID)
							if rt.State == channels.MemberRunning || rt.State == channels.MemberNeedsInput {
								busy++
							}
						}
					}
					hint := t("Enter 发送 · Shift+Enter 换行", "Enter to send · Shift+Enter for a new line")
					if width < 390 {
						hint = t("Enter 发送", "Enter to send")
					}
					if busy > 0 {
						hint = fmt.Sprintf(t("目标成员执行中（%d）：Enter 加入等待队列 · ⌘Enter 立即发送", "%d target(s) busy: Enter queues · ⌘Enter sends now"), busy)
					} else if a.channelTopicPaused(curTop.ID) {
						hint = t("自动接力已暂停 · 发送新消息将自动恢复", "Auto-relay paused · sending resumes")
					}
					a.channelInputButtons(curTop.ID, input, latest, a.draftImageTarget(curTop.ID).pick, func(m channels.Member) bool { return a.hasChannelDraftMention(curTop.ID, m.ID) }, func(m channels.Member) { a.toggleChannelDraftMention(curTop.ID, m.ID) })
					if !isDraftTopicID(curTop.ID) {
						ui.Box().Style(style.Width(1), style.Height(15), style.Background(p.Hairline))
						roActive := curTop.ExecMode == "read_only"
						roBtn := ui.ButtonBase().Key("ch-readonly-toggle:"+curTop.ID).Style(style.Height(toolButtonSize), style.Padding(0, 9), style.Radius(agentChipRadius), style.NoShrink(true)).
							Label(t("只读排查", "Read-only")).Tooltip(t("开启后本话题每轮强制注入只读策略（禁止写文件、编译、安装依赖）", "When enabled, every turn in this topic enforces read-only policy"))
						if roActive {
							roBtn.Style(style.Background(hexaAlpha(p.Amber, 0.16)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Amber, 0.45)))
							roBtn.Style(style.Hover(style.Background(hexaAlpha(p.Amber, 0.24))))
						} else {
							roBtn.Style(style.Hover(style.Background(p.ChipHover)))
						}
						roBtn.Children(func() {
							col := p.Muted
							if roActive {
								col = p.Amber
							}
							ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
								ui.Icon(Chrome("shield-check")).Style(style.Width(15), style.Height(15), style.TextColor(col))
								if width >= 390 || roActive && busy == 0 {
									ui.Text(t("只读排查", "Read-only")).Style(style.FontSize(actionFont), style.TextColor(col))
								}
							})
						})
						roBtn.OnClick(func() {
							updated := curTop
							if updated.ExecMode == "read_only" {
								updated.ExecMode = ""
							} else {
								updated.ExecMode = "read_only"
							}
							a.saveTopicQuickUpdate(updated)
						})
					}
					if busy > 0 && width >= 490 {
						ui.Text(fmt.Sprintf(t("目标成员执行中（%d）", "Busy members (%d)"), busy)).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(hint)
					} else {
						ui.Spacer()
					}
					if busy > 0 {
						nowBtn := ui.ButtonBase().Key("ch-send-now:"+curTop.ID).Style(style.Height(toolButtonSize), style.Padding(0, 10), style.Radius(agentChipRadius), style.NoShrink(true)).
							Label(t("立即发送", "Send now")).Tooltip(t("打断目标成员当前轮并立即发送", "Interrupt the target member and send this now")).
							Disabled(!canSend)
						nowBtn.Style(style.Background(hexaAlpha(p.Amber, 0.16)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Amber, 0.45)))
						nowBtn.Style(style.Hover(style.Background(hexaAlpha(p.Amber, 0.26))))
						nowBtn.Children(func() {
							ui.Text(t("立即发送", "Send now")).Style(style.FontSize(actionFont), style.FontWeight(600), style.TextColor(p.Amber))
						})
						nowBtn.OnClick(func() {
							a.sendChannelDraftWithMode(curCh.ID, curTop.ID, true)
						})
					}
					if busy > 0 && width >= 390 {
						ui.PrimaryButton(t("等待发送", "Wait")).Style(style.Height(toolButtonSize), style.FontSize(actionFont), style.Radius(14)).Tooltip(hint).OnClick(func() { a.sendChannelDraftWithMode(curCh.ID, curTop.ID, false) })
						return
					}
					sendLabel := t("发送", "Send")
					if busy > 0 {
						sendLabel = t("等待发送", "Wait")
					}
					bg := p.Brand
					if !canSend {
						bg = p.Edge
					}
					sendBtn := ui.ButtonBase().Key("ch-send:"+curTop.ID).Label(sendLabel).Tooltip(sendLabel+" · "+hint).Disabled(!canSend).Style(style.Width(29), style.Height(29), style.Radius(15), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Background(bg))
					sendBtn.Children(func() {
						icon := "arrow-up-send"
						if busy > 0 {
							icon = "arrow-up"
						}
						ui.Icon(Chrome(icon)).Style(style.Width(17), style.Height(17), style.TextColor(hex(0xffffff)))
					})
					sendBtn.OnClick(func() {
						a.sendChannelDraftWithMode(curCh.ID, curTop.ID, false)
					})
				})
			})
		})
	})
}

func channelMemberLabel(ch channels.Channel, handleOrName string) string {
	return channelMentionMember(ch, handleOrName).Label()
}

func channelMentionMember(ch channels.Channel, handleOrName string) channels.Member {
	if m, ok := ch.MemberByHandle(handleOrName); ok {
		return m
	}
	want := channels.NormalizeHandle(handleOrName)
	for _, m := range ch.Members {
		if strings.EqualFold(channels.NormalizeHandle(m.DisplayName), want) {
			return m
		}
	}
	return channels.Member{Handle: handleOrName}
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

func insertDraftMention(input *ui.TextAreaElement, ch channels.Channel, text string, m channels.Member) {
	token := draftMentionToken(ch, m)
	start, end := input.TextSelection()
	if prefix, _, ok := mentionAtCaret(input, text); ok {
		start = utf8.RuneCountInString(prefix)
	}
	if r := []rune(text); start > 0 && start <= len(r) && !unicode.IsSpace(r[start-1]) {
		token = " " + token
	}
	input.ReplaceText(start, end, token)
}

func (a *App) addChannelDraftMention(topicID, memberID string) {
	if a.channels == nil || topicID == "" || memberID == "" {
		return
	}
	st := a.channels
	ch, ok := a.activeChannel()
	if !ok {
		return
	}
	m, ok := ch.MemberByID(memberID)
	if !ok || !m.Enabled {
		return
	}
	if !a.hasChannelDraftMention(topicID, memberID) {
		ptr := st.draftPtr(topicID)
		if input := st.draftEditor; input != nil && st.draftEditorTopic == topicID {
			insertDraftMention(input, ch, *ptr, m)
		} else {
			*ptr = appendMention(*ptr, strings.TrimSpace(draftMentionToken(ch, m)))
			st.syncDraftMentions(ch, topicID, *ptr)
		}
	}
	a.channels.refocus = true
}

func (a *App) removeChannelDraftMention(topicID, memberID string) {
	if a.channels == nil {
		return
	}
	if q := a.channels.quotes[topicID]; q.autoMention == memberID && q.id > 0 {
		q.autoMention = ""
		a.channels.quotes[topicID] = q
	}
	if ch, ok := a.activeChannel(); ok {
		ptr := a.channels.draftPtr(topicID)
		hits := channels.MentionRanges(*ptr, ch.Members, "")
		for i := len(hits) - 1; i >= 0; i-- {
			h := hits[i]
			if ch.Members[h.MemberIndex].ID != memberID {
				continue
			}
			if h.End < len(*ptr) && (*ptr)[h.End] == ' ' {
				h.End++
			}
			if input := a.channels.draftEditor; input != nil && a.channels.draftEditorTopic == topicID {
				input.ReplaceText(utf8.RuneCountInString((*ptr)[:h.Start]), utf8.RuneCountInString((*ptr)[:h.End]), "")
			} else {
				*ptr = (*ptr)[:h.Start] + (*ptr)[h.End:]
			}
		}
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
				if m.Enabled {
					a.addChannelDraftMention(topicID, m.ID)
				}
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
	targets, _ := a.fillSkillNotes(ch).ResolveUserTargets(text, explicit)
	return targets
}

func (a *App) channelComposerQueueTray(ch channels.Channel, top channels.Topic) {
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
		rt := a.channelMemberRuntime(ch.ID, top.ID, m.ID)
		for _, item := range rt.Queue {
			entries = append(entries, queueEntry{member: m, item: item})
		}
	}
	if len(entries) == 0 {
		return
	}
	p := a.palette
	ui.Column().Key("ch-queue-tray:"+top.ID).Style(style.Width(style.Fill), style.Padding(6, 8), style.Radius(9), style.Gap(3), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Textf(t("成员跟进队列 · %d 条待发送", "Member queue · %d waiting"), len(entries)).
				Style(style.FontSize(actionFont), style.FontWeight(style.Bold), style.TextColor(p.Ink))
			ui.Text(t("本轮结束后依次发送", "Runs after current turn")).
				Style(style.FontSize(metaFont), style.TextColor(p.Faint), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
		})
		for _, entry := range entries {
			textPreview := strings.Join(strings.Fields(entry.item.Text), " ")
			if textPreview == "" {
				textPreview = t("自动接力触发", "Auto relay")
			}
			ui.Row().Key("ch-qitem:"+entry.member.ID+":"+entry.item.ID).Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
				a.memberMark(entry.member, 11, p.Ink)
				ui.Text(entry.member.Label()).Style(style.FontSize(actionFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true))
				if entry.item.Images > 0 {
					ui.Row().Style(style.Height(badgeHeight), style.Padding(0, 5), style.Radius(5), style.Background(hexaAlpha(p.Brand, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						ui.Textf(t("图 %d", "Img %d"), entry.item.Images).Style(style.FontSize(badgeFont), style.TextColor(p.Brand))
					})
				}
				ui.Text(textPreview).Style(style.FontSize(actionFont), style.TextColor(p.Muted), style.Grow(1), style.SingleLine(true), style.Ellipsis("…")).Tooltip(entry.item.Text)
				promote := ui.ButtonBase().Key("ch-q-promote:"+entry.member.ID+":"+entry.item.ID).
					Style(style.Height(controlSize), style.Padding(0, 6), style.Radius(6)).Label(t("立即发送", "Send now")).
					Tooltip(t("打断当前轮并立即发送这条消息", "Interrupt current turn and send this now"))
				promote.Style(style.Hover(style.Background(hexaAlpha(p.Amber, 0.14))))
				promote.Children(func() {
					ui.Text(t("立即发送", "Send now")).Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(p.Amber), style.SingleLine(true))
				})
				promote.OnClick(func() {
					a.channelQueuePromote(ch.ID, top.ID, entry.member.ID, entry.item.ID)
				})
				remove := ui.ButtonBase().Key("ch-q-remove:"+entry.member.ID+":"+entry.item.ID).
					Style(style.Height(controlSize), style.Padding(0, 6), style.Radius(6)).Label(t("取消", "Cancel")).
					Tooltip(t("从等待队列移除这条消息", "Remove this message from the queue"))
				remove.Style(style.Hover(style.Background(p.Chip)))
				remove.Children(func() {
					ui.Text(t("取消", "Cancel")).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true))
				})
				remove.OnClick(func() {
					a.channelQueueRemove(ch.ID, top.ID, entry.member.ID, entry.item.ID)
				})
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
	ch, err := st.store.GetChannel(channelID)
	if err != nil {
		a.err = err.Error()
		return
	}

	body := channelDraftBody(ch, text)
	st.syncDraftMentions(ch, topicID, text)
	if c, recognized, problem := channels.ParseSideCommand(body); recognized {
		if problem != "" {
			a.err = problem
			return
		}
		if len(imgs) > 0 {
			a.err = t("旁路提问不支持附件，请使用独立提问入口", "Side questions do not accept attachments; use the separate question button")
			return
		}
		if len(st.draftMentions[topicID]) > 1 {
			a.err = t("一次只查询一位指定成员", "Select at most one member")
			return
		}
		member := ""
		if c.Target == "" && len(st.draftMentions[topicID]) == 1 {
			member = st.draftMentions[topicID][0]
		}
		if d := a.openChannelSideQuery(channelID, topicID, member, ""); d != nil && !d.busy {
			a.runChannelSideQuery(d, sidequery.FromCommand("", channelID, topicID, c))
			*ptr = ""
		}
		return
	}
	if body == "" && len(imgs) == 0 {
		return
	}
	explicit := append([]string(nil), st.draftMentions[topicID]...)
	images := make([]acp.Image, 0, len(imgs))
	for _, att := range imgs {
		if att.IsImage {
			images = append(images, acp.Image{MimeType: att.MimeType, Data: att.Data})
		}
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

	if st.daemonBacked && a.agentRPC != nil {
		if err := a.agentRPC.callRPC(protocol.MethodChannelsSend, map[string]any{
			"channel_id": channelID,
			"topic_id":   actualTopicID,
			"text":       text,
			"members":    explicit,
			"images":     images,
			"immediate":  immediate,
			"reply_to":   st.quotes[topicID].id,
		}, nil); err != nil {
			a.err = err.Error()
			return
		}
	} else {
		if _, err := st.hub.SendUserReply(context.Background(), channelID, actualTopicID, text, explicit, images, immediate, st.quotes[topicID].id); err != nil {
			a.err = err.Error()
			return
		}
	}
	*ptr = ""
	st.draftMentions[topicID] = nil
	st.draftImages[topicID] = nil
	delete(st.mentionEsc, topicID)
	delete(st.dismissedNextHint, topicID)
	delete(st.dismissedNextHint, actualTopicID)
	for i := range st.list {
		if st.list[i].ID != channelID {
			continue
		}
		for j := range st.list[i].Topics {
			if st.list[i].Topics[j].ID == actualTopicID {
				st.list[i].Topics[j].NextHint = ""
				break
			}
		}
		break
	}
	delete(st.quotes, topicID)
	st.history = channelHistory{}
	st.highlightMsgID = 0
	a.refreshChannelsCache(channelID, actualTopicID)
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

func memberStateColor(state channels.MemberState, enabled bool, p Palette) style.Color {
	if !enabled {
		return p.Faint
	}
	switch state {
	case channels.MemberRunning:
		return p.Brand
	case channels.MemberNeedsInput, channels.MemberWaitingLock, channels.MemberQuota:
		return p.Amber
	case channels.MemberError:
		return p.Red
	default:
		return p.Green
	}
}

func memberRowTooltip(m channels.Member, rt channels.MemberRuntime, p Palette) string {
	lines := []string{m.Label()}
	if m.Handle != "" {
		lines = append(lines, "@"+m.Handle+" · "+m.AgentKind)
	} else if m.AgentKind != "" {
		lines = append(lines, m.AgentKind)
	}
	env := t("本地", "Local")
	if strings.TrimSpace(m.Remote) != "" {
		env = t("远端 · ", "Remote · ") + m.Remote
	}
	lines = append(lines, env)
	if m.WorkDir != "" {
		lines = append(lines, m.WorkDir)
	}
	if trade := m.RoleLabel(); trade != "" {
		lines = append(lines, t("工种：", "Trade: ")+trade)
	}
	stateLabel, _ := memberStateBadge(rt.State, p)
	if !m.Enabled {
		stateLabel = t("已停用", "Disabled")
	} else if rt.State == channels.MemberWaitingLock && rt.LockHolder != "" {
		stateLabel = fmt.Sprintf(t("等待目录锁 · %s", "Waiting lock · %s"), rt.LockHolder)
	}
	if rt.WorktreeBranch != "" {
		lines = append(lines, t("隔离分支：", "Worktree: ")+rt.WorktreeBranch)
	}
	if rt.Queued > 0 {
		stateLabel = fmt.Sprintf(t("%s · 队列 %d", "%s · %d queued"), stateLabel, rt.Queued)
	}
	lines = append(lines, stateLabel)
	if rt.State == channels.MemberQuota && !rt.UnavailableUntil.IsZero() {
		lines = append(lines, fmt.Sprintf(t("预计可重试：%s", "Retry after: %s"), rt.UnavailableUntil.Local().Format("01-02 15:04")))
	}
	return strings.Join(lines, "\n")
}

func memberStateBadge(state channels.MemberState, p Palette) (string, style.Color) {
	switch state {
	case channels.MemberRunning:
		return t("执行中", "Running"), p.Brand
	case channels.MemberNeedsInput:
		return t("待审批", "Approval"), p.Amber
	case channels.MemberWaitingLock:
		return t("等待目录锁", "Waiting lock"), p.Amber
	case channels.MemberQuota:
		return t("额度不足", "Quota exhausted"), p.Amber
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
