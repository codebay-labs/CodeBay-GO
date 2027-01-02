package app

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// channelPopoverWidth clamps a floating popover to the live window width so narrow
// windows never clip its content.
func channelPopoverWidth(limit float32) func() float32 {
	size := ui.Current().Size()
	return func() float32 { return min(limit, max(240, size.Get().Width-24)) }
}

// SendUserReply posts a user message through the daemon. It is idempotent per
// call so retries never duplicate channel messages.
func (g *channelGateway) SendUserReply(channelID, topicID, text string, members []string, images []acp.Image, immediate bool, replyTo int64) error {
	return g.rpcIdem(protocol.MethodChannelsSend, map[string]any{
		"channel_id": channelID,
		"topic_id":   topicID,
		"text":       text,
		"members":    members,
		"images":     images,
		"immediate":  immediate,
		"reply_to":   replyTo,
	}, nil)
}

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

func topicKindIcon(kind channels.TopicKind) string {
	switch channels.NormalizeTopicKind(kind) {
	case channels.TopicFeature:
		return "sparkles"
	case channels.TopicBug:
		return "bug"
	case channels.TopicInvestigate:
		return "search"
	default:
		return "message-circle"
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
	// Search and new chat share a single compact row.
	ui.Row().Style(style.Height(44), style.Padding(6, 13, 2, 13), style.Gap(8), style.Align(style.Center)).Children(func() {
		panelSearchRow(p, func() {
			ui.TextInput(bindUI(&st.search)).Placeholder(t("搜索会话", "Search chats")).Style(style.Grow(1), style.MinWidth(0), style.FontSize(13), style.Background(style.Transparent), style.BorderWidth(0))
		}).Style(style.Grow(1), style.MinWidth(0))
		addBtn := a.desktopTopButton("square-pen", t("新建群聊或私聊", "New chat"), false, nil).Key("ch-im-new-btn")
		a.desktopActionSheet(addBtn, t("发起会话", "Start conversation"), a.desktopNewConversationActions)
	})
	type sidebarListKey struct {
		revision            uint64
		search              string
		filter              string
		activeID            string
		activeTopicID       string
		draftTopicChannelID string
		pinnedCollapsed     bool
		botDirOpen          bool
		botDirRev           uint64
		cronOpen            bool
		cronRev             uint64
	}
	channelRegion(a, func() sidebarListKey {
		return sidebarListKey{
			revision:            a.channels.revision,
			search:              strings.TrimSpace(a.channels.search),
			filter:              a.channels.sidebarFilter,
			activeID:            a.channels.activeID,
			activeTopicID:       a.channels.activeTopicID,
			draftTopicChannelID: a.channels.draftTopicChannelID,
			pinnedCollapsed:     a.channels.pinnedGridCollapsed,
			botDirOpen:          a.channels.profilesModalOpen,
			botDirRev:           a.channels.botDir.rev,
			cronOpen:            a.channels.cronOpen,
			cronRev:             a.channels.cron.rev,
		}
	}, a.channelsSidebarList)
}

// channelConversationTime is the single activity timestamp for a group or DM
// row, shared by list sorting and the time label on the row.
func (a *App) channelConversationTime(ch channels.Channel) time.Time {
	if st := a.channels; st != nil {
		if pv, ok := st.channelPreviews[ch.ID]; ok && !pv.CreatedAt.IsZero() {
			return pv.CreatedAt
		}
	}
	if main, ok := ch.MainTopic(); ok && !main.CreatedAt.IsZero() {
		return main.CreatedAt
	}
	return ch.CreatedAt
}

// channelTopicTime is the single activity timestamp for a standalone topic
// row, shared by list sorting and the time label on the row.
func (a *App) channelTopicTime(top channels.Topic) time.Time {
	if st := a.channels; st != nil {
		if pv, ok := st.topicPreviews[top.ID]; ok && pv.CreatedAt > 0 {
			return time.UnixMilli(pv.CreatedAt)
		}
	}
	return top.CreatedAt
}

func channelTopicMatchesQuery(ch channels.Channel, top channels.Topic, query string) bool {
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(top.Title), query) ||
		strings.Contains(strings.ToLower(top.Description), query) ||
		strings.Contains(strings.ToLower(ch.Name), query) ||
		strings.Contains(strings.ToLower(ch.ProjectKey), query) {
		return true
	}
	return false
}

// channelsSidebarList draws the Feishu-style filter pills, unified conversation
// list (groups, bot DMs, and open topics), and bottom Bot Directory link.
func (a *App) channelsSidebarList() {
	a.ensureChannelsLoaded()
	st := a.channels
	p := a.palette

	query := strings.ToLower(strings.TrimSpace(st.search))
	filter := st.sidebarFilter

	// Filter pills: 全部 | 群聊 | 私聊 | 话题.
	ui.Row().Key("ch-im-filter-row").Style(style.Width(style.Fill), style.Padding(0, 14, 0, 14), style.Gap(4), style.Align(style.Center)).Children(func() {
		pills := []struct {
			id    string
			label string
		}{
			{"", t("全部", "All")},
			{"group", t("群聊", "Groups")},
			{"dm", t("私聊", "DMs")},
			{"topic", t("话题", "Topics")},
		}
		for _, item := range pills {
			it := item
			selected := filter == it.id
			bg := style.Transparent
			ink := p.DrawerMuted
			if selected {
				bg = style.Transparent
				ink = p.Ink
			}
			btn := ui.ButtonBase().Key("ch-filter:"+it.id).Style(style.Height(36), style.Grow(1), style.Radius(6), style.Background(bg), style.Justify(style.Center), style.Align(style.Center)).Label(it.label)
			if !selected {
				btn.Style(style.Hover(style.Background(p.DrawerHover)))
			}
			btn.Children(func() {
				weight := style.FontWeight(500)
				if selected {
					weight = style.FontWeight(600)
				}
				ui.Text(it.label).Style(style.FontSize(12), weight, style.TextColor(ink), style.SingleLine(true))
				if selected {
					ui.Box().Style(style.Position(style.Absolute), style.Bottom(0), style.Left(4), style.Right(4), style.Height(2), style.Background(p.Brand))
				}
			})
			btn.OnClick(func() {
				st.sidebarFilter = it.id
				a.notifyChannelsUI()
			})
		}
	})

	type topicEntry struct {
		ch  channels.Channel
		top channels.Topic
	}
	type feedItem struct {
		isTopic bool
		ch      channels.Channel
		top     channels.Topic
		ts      time.Time
		name    string
	}

	var openTopics, resolvedTopics []topicEntry
	if filter == "topic" {
		for _, ch := range st.list {
			if ch.IsDM() {
				continue
			}
			for _, top := range ch.NonMainTopics() {
				if top.ParentMsgID > 0 && top.ID != st.activeTopicID {
					continue
				}
				if !channelTopicMatchesQuery(ch, top, query) {
					continue
				}
				if top.Status == channels.TopicResolved {
					resolvedTopics = append(resolvedTopics, topicEntry{ch: ch, top: top})
				} else {
					openTopics = append(openTopics, topicEntry{ch: ch, top: top})
				}
			}
		}
		sortTopicEntries := func(items []topicEntry) {
			sort.SliceStable(items, func(i, j int) bool {
				ti, tj := a.channelTopicTime(items[i].top), a.channelTopicTime(items[j].top)
				if !ti.Equal(tj) {
					return ti.After(tj)
				}
				return strings.ToLower(items[i].top.Title) < strings.ToLower(items[j].top.Title)
			})
		}
		sortTopicEntries(openTopics)
		sortTopicEntries(resolvedTopics)
	}

	var feedItems []feedItem
	if filter != "topic" {
		for _, ch := range st.list {
			if filter == "group" && ch.IsDM() {
				continue
			}
			if filter == "dm" && !ch.IsDM() {
				continue
			}
			showChannel := !(filter == "" && query == "" && ch.HiddenInAll)
			matchedCh := query == "" || channelMatchesQuery(ch, query)
			if !matchedCh {
				if pv, ok := st.channelPreviews[ch.ID]; ok && strings.Contains(strings.ToLower(pv.Text), query) {
					matchedCh = true
				}
			}
			if showChannel && matchedCh {
				feedItems = append(feedItems, feedItem{ch: ch, ts: a.channelConversationTime(ch), name: ch.Name})
			}
			// In 全部 (All), show open (non-resolved) topics directly in the list;
			// resolved topics live exclusively under the 话题 tab.
			if filter == "" && !ch.IsDM() {
				for _, top := range ch.NonMainTopics() {
					if top.ParentMsgID > 0 && top.ID != st.activeTopicID {
						continue
					}
					if top.Status == channels.TopicResolved && query == "" && !(top.ParentMsgID > 0 && top.ID == st.activeTopicID) {
						continue
					}
					if !channelTopicMatchesQuery(ch, top, query) {
						continue
					}
					feedItems = append(feedItems, feedItem{
						isTopic: true,
						ch:      ch,
						top:     top,
						ts:      a.channelTopicTime(top),
						name:    top.Title,
					})
				}
			}
		}
		sort.SliceStable(feedItems, func(i, j int) bool {
			if !feedItems[i].ts.Equal(feedItems[j].ts) {
				return feedItems[i].ts.After(feedItems[j].ts)
			}
			return strings.ToLower(feedItems[i].name) < strings.ToLower(feedItems[j].name)
		})
	}

	a.drawerDivider()

	ui.ScrollView().TrackScroll(a.scrollState("channels-sidebar-list")).Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 8, 8, 8), style.Gap(2)).Children(func() {
		if len(st.list) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16, 10), style.Gap(8), style.Align(style.Center)).Children(func() {
				if svg := Chrome("channels"); svg != nil {
					ui.Icon(svg).Style(style.Width(24), style.Height(24), style.TextColor(p.DrawerFaint))
				}
				ui.Text(t("还没有群聊或私聊", "No chats yet")).Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.DrawerMuted))
				ui.Text(t("创建群聊拉入多位 Agent 协作，或发起 1v1 机器人私聊。", "Create a group chat for multi-agent work, or start a 1v1 bot DM.")).
					Style(style.FontSize(11), style.TextColor(p.DrawerFaint), style.TextAlign(style.Center))
				panelPrimaryButton(t("新建群聊", "New group chat")).Style(style.FontSize(11.5)).OnClick(func() {
					a.openCreateChannelModal(a.defaultChannelProjectKey())
				})
			})
			return
		}
		if filter == "topic" {
			if len(openTopics) == 0 && len(resolvedTopics) == 0 {
				ui.Text(t("还没有独立话题。", "No topics yet.")).Style(style.FontSize(11.5), style.TextColor(p.DrawerMuted), style.Padding(10))
				return
			}
			if len(openTopics) > 0 {
				ui.Textf(t("进行中 (%d)", "Open (%d)"), len(openTopics)).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(p.DrawerFaint), style.Padding(4, 10, 2, 10))
				for _, ent := range openTopics {
					a.channelIMTopicRow(ent.ch, ent.top)
				}
			}
			if len(resolvedTopics) > 0 {
				ui.Textf(t("已完成 (%d)", "Resolved (%d)"), len(resolvedTopics)).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(p.DrawerFaint), style.Padding(8, 10, 2, 10))
				for _, ent := range resolvedTopics {
					a.channelIMTopicRow(ent.ch, ent.top)
				}
			}
			return
		}
		if len(feedItems) == 0 {
			ui.Text(t("没有匹配的会话。", "No matching conversations.")).Style(style.FontSize(11.5), style.TextColor(p.DrawerMuted), style.Padding(10))
			return
		}
		if query == "" {
			pinned := false
			for _, item := range feedItems {
				if !item.isTopic && item.ch.Pinned {
					if !pinned {
						ui.Text(t("置顶", "Pinned")).Style(style.FontSize(11), style.TextColor(p.DrawerFaint), style.Padding(5, 8))
						pinned = true
					}
					a.channelIMConversationRow(item.ch, filter == "")
				}
			}
			if pinned || len(feedItems) > 0 {
				ui.Text(t("最近", "Recent")).Style(style.FontSize(11), style.TextColor(p.DrawerFaint), style.Padding(8, 8, 3, 8))
			}
		}
		for _, item := range feedItems {
			if item.isTopic {
				a.channelIMTopicRow(item.ch, item.top)
			} else if query != "" || !item.ch.Pinned {
				a.channelIMConversationRow(item.ch, filter == "")
			}
		}
	})

}

func (a *App) channelIMTopicRow(ch channels.Channel, top channels.Topic) {
	st := a.channels
	p := a.palette
	active := !st.cronOpen && !st.profilesModalOpen && st.activeID == ch.ID && st.activeTopicID == top.ID && st.draftTopicChannelID != ch.ID
	resolved := top.Status == channels.TopicResolved
	pending := len(a.channelApprovalsForTopic(ch.ID, top.ID))
	running := a.channelTopicRunningCount(ch.ID, top.ID)
	kindLabel, _ := topicKindMeta(top.Kind, p)

	if strings.HasPrefix(top.Title, "[定时]") {
		kindLabel = t("定时", "Cron")
	}

	rowBg := style.Transparent
	if active {
		rowBg = p.SelectedRow
	}
	detail := settingsBool(a.settingsValues, false, "ui", "conversationPreviews")
	rowHeight := a.conversationHeight(detail)
	row := ui.Row().Key("ch-im-topic:"+top.ID).
		Style(style.Width(style.Fill), style.Height(rowHeight), style.Padding(0, 9), style.Gap(8), style.Radius(7), style.Align(style.Center), style.Background(rowBg)).
		Tooltip(fmt.Sprintf("[%s] %s\n# %s", kindLabel, top.Title, ch.Name))
	if !active {
		row.Style(style.Hover(style.Background(p.SidebarHoverFill)))
	}
	hovered := hoverSignal(row)
	actionClicked := false
	row.Children(func() {
		ui.Box().Style(style.Width(20), style.Height(20), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			ui.Icon(Chrome("message-circle")).Style(style.Width(17), style.Height(17), style.TextColor(p.DrawerMuted))
			if pending > 0 {
				ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Right(0), style.Width(6), style.Height(6), style.Radius(3), style.Background(p.Red))
			}
		})

		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			weight := style.FontWeight(400)
			if active {
				weight = style.FontWeight(500)
			}
			titleInk := p.Ink
			if resolved {
				titleInk = p.Muted
			}
			ui.Text(top.Title).Style(style.FontSize(13), weight, style.TextColor(titleInk), style.Width(style.Fill), style.SingleLine(true), style.Ellipsis("…"))
			sub := "# " + ch.Name
			if top.ParentMsgID > 0 {
				sub = fmt.Sprintf(t("# %s · 来自 #%d", "# %s · from #%d"), ch.Name, top.ParentMsgID)
			}
			if detail {
				if preview := cleanChannelPreviewText(st.topicPreviews[top.ID].Text); preview != "" {
					sub = preview
				}
				ui.Text(sub).Style(style.FontSize(11), style.TextColor(p.DrawerMuted), style.Width(style.Fill), style.SingleLine(true), style.Ellipsis("…"))
			}
		})

		ui.DynamicOn(hovered.Get, func(isHovered bool) {
			if isHovered {
				btnLabel := t("完成话题", "Resolve topic")
				btnIcon := "check"
				btnHoverBg := hexaAlpha(p.Green, 0.16)
				var iconSize float32 = 16
				if resolved {
					btnLabel = t("重新打开", "Reopen topic")
					btnIcon = "rotate-back"
					btnHoverBg = hexaAlpha(p.Brand, 0.14)
					iconSize = 14
				}
				actBtn := ui.ButtonBase().Key("ch-im-topic-toggle:"+top.ID).
					Label(btnLabel+" "+top.Title).Tooltip(btnLabel).
					Style(style.Width(28), style.Height(28), style.Radius(7), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Hover(style.Background(btnHoverBg)))
				actBtn.Children(func() {
					if svg := Chrome(btnIcon); svg != nil {
						ui.Icon(svg).Style(style.Width(iconSize), style.Height(iconSize), style.TextColor(p.Muted))
					}
				})
				actBtn.OnClick(func() {
					actionClicked = true
					nextStatus := channels.TopicResolved
					if resolved {
						nextStatus = channels.TopicOpen
					}
					if err := a.channelSetTopicStatus(ch.ID, top.ID, nextStatus); err != nil {
						a.err = err.Error()
					}
				})
				return
			}
			ts := ""
			if detail {
				ts = feishuTimeLabel(a.channelTopicTime(top))
			}
			if ts != "" || resolved || running > 0 {
				ui.Column().Style(style.Align(style.End), style.Justify(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
					if ts != "" {
						ui.Text(ts).Style(style.FontSize(10.5), style.TextColor(p.DrawerFaint), style.SingleLine(true))
					}
					if resolved {
						ui.Text(t("已完成", "Resolved")).Style(style.FontSize(badgeFont), style.FontWeight(500), style.TextColor(p.Green), style.SingleLine(true))
					} else if running > 0 {
						ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(p.Brand)).Tooltip(t("执行中", "Live"))
					}
				})
			}
		})
	})

	row.ContextMenu(func(m *ui.Menu) {
		m.Item(t("编辑话题", "Edit topic")).OnClick(func() {
			a.openEditTopicModal(top)
		})
		statusLabel := t("完成话题", "Resolve topic")
		nextStatus := channels.TopicResolved
		if resolved {
			statusLabel = t("重新打开", "Reopen topic")
			nextStatus = channels.TopicOpen
		}
		m.Item(statusLabel).OnClick(func() {
			if err := a.channelSetTopicStatus(ch.ID, top.ID, nextStatus); err != nil {
				a.err = err.Error()
			}
		})
		m.Item(t("飞书同步…", "Feishu sync…")).OnClick(func() {
			a.openFeishuTopicModal(ch.ID, top.ID)
		})
		m.Item(t("清空消息记录", "Clear messages")).OnClick(func() {
			a.openConfirmArchiveClear(ch, top)
		})
		m.Item(t("删除话题", "Delete topic")).Danger().OnClick(func() {
			st.confirmDeleteTopicID = top.ID
			st.confirmDeleteTopicTitle = top.Title
		})
	})
	row.OnClick(func() {
		if actionClicked {
			actionClicked = false
			return
		}
		a.selectTopic(ch.ID, top.ID)
	})
}

func (a *App) channelIMConversationRow(ch channels.Channel, inAllTab bool) {
	st := a.channels
	p := a.palette
	active := !st.cronOpen && !st.profilesModalOpen && st.activeID == ch.ID
	if active && !ch.IsDM() {
		mainTop, hasMain := ch.MainTopic()
		active = st.draftTopicChannelID != ch.ID && (!hasMain || st.activeTopicID == "" || st.activeTopicID == mainTop.ID)
	}
	pending := len(a.channelApprovalsForChannel(ch.ID))
	running := a.channelRunningCountFor(ch.ID)
	pv, hasPv := st.channelPreviews[ch.ID]
	detail := settingsBool(a.settingsValues, false, "ui", "conversationPreviews")
	rowHeight := a.conversationHeight(detail)

	rowBg := style.Transparent
	if active {
		rowBg = p.SelectedRow
	}
	tip := ch.Name
	if !ch.IsDM() && len(ch.Members) > 0 {
		tip = fmt.Sprintf(t("%s · %d 位成员", "%s · %d members"), ch.Name, len(ch.Members))
	}
	if hasPv {
		tip += "\n" + cleanChannelPreviewText(pv.Text)
	}
	row := ui.Row().Key("ch-im-row:"+ch.ID).
		Style(style.Width(style.Fill), style.Height(rowHeight), style.Padding(0, 9), style.Gap(8), style.Radius(7), style.Align(style.Center), style.Background(rowBg)).
		Tooltip(tip)
	if !active {
		row.Style(style.Hover(style.Background(p.SidebarHoverFill)))
	}
	var hovered *ui.Signal[bool]
	actionClicked := false
	if inAllTab {
		hovered = hoverSignal(row)
	}

	row.Children(func() {
		ui.Box().Style(style.Width(20), style.Height(20), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			if ch.IsDM() {
				ui.Icon(Chrome("user")).Style(style.Width(17), style.Height(17), style.TextColor(p.DrawerMuted))
			} else {
				ui.Icon(Chrome("hash")).Style(style.Width(17), style.Height(17), style.TextColor(p.DrawerMuted))
			}
			if pending > 0 {
				ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Right(0), style.Width(6), style.Height(6), style.Radius(3), style.Background(p.Red))
			}
		})

		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				weight := style.FontWeight(400)
				if active {
					weight = style.FontWeight(500)
				}
				ui.Text(ch.Name).Style(style.FontSize(13), weight, style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
				if ch.IsDM() && detail {
					ui.Row().Style(style.Height(20), style.Padding(0, 6), style.Radius(panelBadgeRadius), style.Background(hexaAlpha(p.Green, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						ui.Text(t("私聊", "DM")).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Green), style.SingleLine(true))
					})
				}
			})

			if detail {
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
					ui.Text(sub).Style(style.FontSize(11), style.TextColor(p.DrawerMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				})
			}
		})
		rightMeta := func() {
			ts := ""
			if detail {
				ts = feishuTimeLabel(a.channelConversationTime(ch))
			}
			if ts == "" && !ch.Pinned && running <= 0 {
				return
			}
			ui.Column().Style(style.Align(style.End), style.Justify(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
				if ts != "" {
					ui.Text(ts).Style(style.FontSize(10.5), style.TextColor(p.DrawerFaint), style.SingleLine(true))
				}
				if ch.Pinned && detail {
					ui.Text(t("置顶", "Pinned")).Style(style.FontSize(badgeFont), style.TextColor(p.DrawerFaint), style.SingleLine(true))
				} else if running > 0 {
					ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(p.Brand)).Tooltip(t("执行中", "Live"))
				}
			})
		}
		if inAllTab {
			ui.DynamicOn(hovered.Get, func(isHovered bool) {
				if isHovered {
					hideLabel := t("从全部隐藏", "Hide from All")
					btnIcon := "check"
					btnHoverBg := hexaAlpha(p.Green, 0.16)
					var iconSize float32 = 16
					if ch.HiddenInAll {
						hideLabel = t("在全部中显示", "Show in All")
						btnIcon = "rotate-back"
						btnHoverBg = hexaAlpha(p.Brand, 0.14)
						iconSize = 14
					}
					actBtn := ui.ButtonBase().Key("ch-im-ch-hide:"+ch.ID).
						Label(hideLabel+" "+ch.Name).Tooltip(hideLabel).
						Style(style.Width(28), style.Height(28), style.Radius(7), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Hover(style.Background(btnHoverBg)))
					actBtn.Children(func() {
						if svg := Chrome(btnIcon); svg != nil {
							ui.Icon(svg).Style(style.Width(iconSize), style.Height(iconSize), style.TextColor(p.Muted))
						}
					})
					actBtn.OnClick(func() {
						actionClicked = true
						if err := a.channelSetHiddenInAll(ch.ID, !ch.HiddenInAll); err != nil {
							a.err = err.Error()
						}
					})
					return
				}
				rightMeta()
			})
		} else {
			rightMeta()
		}
	})

	row.ContextMenu(func(m *ui.Menu) {
		a.channelIMContextMenu(m, ch)
	})
	row.OnClick(func() {
		if actionClicked {
			actionClicked = false
			return
		}
		a.selectChannel(ch.ID)
	})
}

func cleanChannelPreviewText(raw string) string {
	clean := stripChannelTopicTags(raw)
	return strings.TrimSpace(strings.ReplaceAll(clean, "\n", " "))
}

func (a *App) channelIMContextMenu(m *ui.Menu, ch channels.Channel) {

	pinLabel := t("置顶", "Pin")
	if ch.Pinned {
		pinLabel = t("取消置顶", "Unpin")
	}
	m.Item(pinLabel).OnClick(func() {
		a.toggleChannelPinned(ch)
	})
	hideLabel := t("从全部隐藏", "Hide from All")
	if ch.HiddenInAll {
		hideLabel = t("在全部中显示", "Show in All")
	}
	m.Item(hideLabel).OnClick(func() {
		if err := a.channelSetHiddenInAll(ch.ID, !ch.HiddenInAll); err != nil {
			a.err = err.Error()
		}
	})
	if ch.IsDM() {
		if dmMem, ok := ch.DMMember(); ok {
			m.Item(t("编辑机器人", "Edit bot")).OnClick(func() {
				a.openEditBotFromMember(dmMem)
			})
			if main, ok := ch.MainTopic(); ok {
				m.Item(t("重置会话", "Reset session")).OnClick(func() {
					a.channelResetTopicMember(ch.ID, main.ID, dmMem.ID)
				})
			}
		}
		if main, ok := ch.MainTopic(); ok {
			m.Item(t("清空聊天记录", "Clear chat")).OnClick(func() {
				a.openConfirmArchiveClear(ch, main)
			})
		}
		m.Item(t("删除私聊…", "Delete DM…")).Danger().OnClick(func() {
			a.confirmChannelDeletion(ch)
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
	m.Item(t("本群定时任务…", "Scheduled tasks…")).OnClick(func() {
		a.openCronDashboard(ch.ID)
	})
	if main, ok := ch.MainTopic(); ok {
		m.Item(t("清空主群消息（自动备份）…", "Clear main chat (backup)…")).OnClick(func() {
			a.openConfirmArchiveClear(ch, main)
		})
	}
	m.Item(t("查看历史备份…", "View archived backups…")).OnClick(func() {
		a.openChannelArchivesModal(ch)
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
		a.confirmChannelDeletion(ch)
	})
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
		rev        uint64
		chID       string
		topID      string
		botDirOpen bool
		botDirRev  uint64
		cronOpen   bool
		cronRev    uint64
	}
	watchUI(func() tabTitleKey {
		st := a.channels
		return tabTitleKey{
			rev:        st.revision,
			chID:       st.activeID,
			topID:      st.activeTopicID,
			botDirOpen: st.profilesModalOpen,
			botDirRev:  st.botDir.rev,
			cronOpen:   st.cronOpen,
			cronRev:    st.cron.rev,
		}
	}, func(tabTitleKey) { a.channelTabTitle() })
}

func (a *App) channelTabTitle() {
	if a.channels != nil && a.channels.profilesModalOpen {
		a.botDirTabTitle()
		return
	}
	if a.channels != nil && a.channels.cronOpen {
		a.cronTabTitle()
		return
	}
	ch, top, ok := a.activeTopic()
	p := a.palette
	ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1), style.Padding(9, 0, 0, 0), style.AlignSelf(style.Start), style.Justify(style.Start)).Children(func() {
		if !ok {
			ui.Text(t("消息", "Messages")).Style(style.FontSize(17), style.FontWeight(600), style.TextColor(p.Ink))
			return
		}
		title, subtitle := ch.Name, ""
		if ch.IsDM() {
			subtitle = t("私聊", "Direct message")
			if m, has := ch.DMMember(); has {
				subtitle += " · " + channelMemberEngine(m)
			}
		} else {
			main, has := ch.MainTopic()
			if isDraftTopicID(top.ID) || (has && top.ID != main.ID) {
				title = top.Title
				kind, _ := topicKindMeta(top.Kind, p)
				if isDraftTopicID(top.ID) {
					kind = t("自动归类", "Auto")
				}
				subtitle = "# " + ch.Name + "  ·  " + kind
			} else {
				subtitle = fmt.Sprintf(t("群聊 · %d 位成员", "Group · %d members"), len(ch.Members))
			}
			if top.Status == channels.TopicResolved {
				subtitle += " · " + t("已完成", "Resolved")
			} else {
				subtitle += " · " + t("进行中", "In progress")
			}
		}
		ui.Text(title).Style(style.FontSize(16), style.FontWeight(550), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(title)
		if !ch.IsDM() && top.ParentMsgID > 0 {
			back := ui.ButtonBase().Label(t("返回原消息", "Return to parent message")).Tooltip(subtitle).Style(style.Gap(4), style.Align(style.Center), style.Justify(style.Start), style.AlignSelf(style.Start), style.Radius(4), style.Hover(style.Background(p.Hover)), style.MaxWidth(style.Percent(100)))
			back.Children(func() {
				ui.Icon(Chrome("chevron-left")).Style(style.Width(13), style.Height(13), style.TextColor(p.Brand), style.NoShrink(true))
				ui.Text(t("返回原消息", "Return to parent message")+" · "+t("话题串", "Thread")).Style(style.FontSize(12), style.TextColor(p.Brand), style.SingleLine(true), style.Ellipsis("…"))
			})
			back.OnClick(func() { a.returnExpandedThreadToRoot(ch, top) })
		} else {
			ui.Text(subtitle).Style(style.FontSize(12), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…")).Tooltip(subtitle)
		}
	})
}

func (a *App) confirmChannelDeletion(ch channels.Channel) {
	st := a.channels
	st.confirmDeleteID, st.confirmDeleteName, st.confirmDeleteDM = ch.ID, ch.Name, ch.IsDM()
}

func (a *App) desktopConversationActions() []desktopAction {
	ch, top, ok := a.activeTopic()
	if !ok {
		return nil
	}
	activity := desktopAction{icon: "clock", label: t("本话题活动", "Topic activity"), run: func() { a.openTopicActivity(top.ID) }}
	clear := desktopAction{icon: "rotate-back", label: t("备份并清空消息", "Backup & clear messages"), run: func() { a.openConfirmArchiveClear(ch, top) }}
	if ch.IsDM() {
		clear.label = t("清空聊天记录", "Clear chat")
	} else {
		main, hasMain := ch.MainTopic()
		if top.ParentMsgID > 0 {
			return []desktopAction{{icon: "chevron-left", label: t("返回原消息", "Return to parent message"), run: func() { a.returnExpandedThreadToRoot(ch, top) }}, activity}
		}
		if isDraftTopicID(top.ID) || !hasMain || main.ID != top.ID {
			var actions []desktopAction
			if hasMain {
				actions = append(actions, desktopAction{icon: "chevron-left", label: t("返回所属群聊", "Back to group"), run: func() { a.selectTopic(ch.ID, main.ID) }})
			}
			if isDraftTopicID(top.ID) {
				return actions
			}
			label, icon, _, finish := a.channelTopicFinishAction(top)
			actions = append(actions, activity,
				desktopAction{icon: "refresh", label: t("飞书同步…", "Feishu sync…"), run: func() { a.openFeishuTopicModal(ch.ID, top.ID) }},
				desktopAction{icon: "list-checks", label: t("验收标准", "Acceptance"), run: func() { a.openVerifyModal(ch, top) }},
				desktopAction{icon: "edit-topic", label: t("编辑话题", "Edit topic"), run: func() { a.openEditTopicModal(top) }},
				desktopAction{icon: icon, label: label, run: finish}, clear,
				desktopAction{icon: "gear", label: t("管理所属群聊", "Manage parent group"), run: func() { a.openEditChannelModal(ch) }})
			actions = append(actions, a.desktopConversationProjectActions(ch)...)
			return append(actions, desktopAction{separator: true}, desktopAction{icon: "trash", label: t("删除话题", "Delete topic"), danger: true, run: func() { a.channels.confirmDeleteTopicID = top.ID; a.channels.confirmDeleteTopicTitle = top.Title }})
		}
	}
	hide := t("从全部隐藏", "Hide from All")
	if ch.HiddenInAll {
		hide = t("在全部中显示", "Show in All")
	}
	pin := t("置顶会话", "Pin conversation")
	if ch.Pinned {
		pin = t("取消置顶", "Unpin conversation")
	}
	actions := []desktopAction{
		{icon: "eye", label: hide, run: func() {
			if err := a.channelSetHiddenInAll(ch.ID, !ch.HiddenInAll); err != nil {
				a.err = err.Error()
			}
		}},
		{icon: "file-clock", label: t("历史备份", "Archived backups"), run: func() { a.openChannelArchivesModal(ch) }},
		clear, activity,
		{icon: "pin", label: pin, checked: ch.Pinned, run: func() { a.toggleChannelPinned(ch) }},
	}
	if ch.IsDM() {
		if member, has := ch.DMMember(); has {
			actions = append(actions, desktopAction{icon: "bot", label: t("编辑机器人", "Edit bot"), run: func() { a.openEditBotFromMember(member) }}, desktopAction{icon: "refresh", label: t("重置会话", "Reset session"), run: func() { a.channelResetTopicMember(ch.ID, top.ID, member.ID) }})
		}
	} else {
		actions = append(actions,
			desktopAction{icon: "plus", label: t("新建话题", "New topic"), run: func() { a.startNewTopicDraft(ch.ID) }},
			desktopAction{icon: "gear", label: t("编辑群聊设置", "Group settings"), run: func() { a.openEditChannelModal(ch) }},
			desktopAction{icon: "clock", label: t("本群定时任务", "Scheduled tasks"), run: func() { a.openCronDashboard(ch.ID) }},
		)
	}
	actions = append(actions, a.desktopConversationProjectActions(ch)...)
	deleteLabel := t("删除群聊…", "Delete group…")
	if ch.IsDM() {
		deleteLabel = t("删除私聊…", "Delete DM…")
	}
	actions = append(actions, desktopAction{separator: true}, desktopAction{icon: "trash", label: deleteLabel, danger: true, run: func() { a.confirmChannelDeletion(ch) }})
	return actions
}

func (a *App) desktopConversationProjectActions(ch channels.Channel) []desktopAction {
	for _, project := range a.activeProjects() {
		if project.Name != ch.ProjectKey {
			continue
		}
		project := project
		return []desktopAction{
			desktopAction{icon: "code", label: t("在编辑器中打开项目", "Open project in editor"), run: func() { a.jumpFromChannel(project.ID, workspace.Code) }},
			desktopAction{icon: "git-branch", label: t("查看项目 Git 变更", "Review project in Git"), run: func() { a.jumpFromChannel(project.ID, workspace.Git) }},
		}
	}
	return nil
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
		if err := a.channelSetTopicStatus(top.ChannelID, top.ID, next); err != nil {
			a.err = err.Error()
		}
	}
	return label, icon, color, run
}

func (a *App) channelLeadMenu(btn ui.Element, ch channels.Channel) {
	btn.PopoverMenuButton(func(m *ui.Menu) { a.channelLeadItems(m, ch) }, ui.PopoverMenuButtonOptions{
		Placement: ui.Placement{Side: ui.SideBottom, Align: style.End},
	})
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
		ui.Text(t("项目协作群聊", "Project Group Chats")).Style(panelTitle(p.Ink))
		ui.Text(t(
			"按项目创建频道维护共享的远端 + 本地成员，每个需求、Bug 或排查单独开一个「话题」，聊天记录与 Agent 会话上下文完全隔离。",
			"Create project channels with shared remote + local members, and split each feature, bug, or debug task into its own isolated topic.",
		)).Style(style.FontSize(12), style.TextColor(p.Muted), style.TextAlign(style.Center), style.MaxWidth(480))
		ui.Row().Style(style.Gap(8)).Children(func() {
			panelPrimaryButton(t("新建群聊", "Create group")).Style(style.FontSize(12)).OnClick(func() {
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

// stableChannelRegion keeps menu and input state mounted on unrelated channel
// notifications. The wake signal requests reconciliation, but is not identity.
func stableChannelRegion[K comparable](a *App, read func() K, draw func()) {
	a.bindUIContext()
	if a.channelUIRev == nil {
		a.channelUIRev = ui.NewSignal(uint64(0))
	}
	wake := a.channelUIRev
	state := ui.NewSignal(read())
	ui.OnFrame(func(ui.Frame) bool { state.Set(read()); return true })
	ui.DynamicOn(func() K {
		wake.Get()
		return state.Get()
	}, func(K) { draw() })
}

type channelTimelineShellKey struct {
	cronOpen    bool
	botDirOpen  bool
	hasTopic    bool
	channelID   string
	topicID     string
	isDM        bool
	banner      string
	empty       bool
	historyMode bool
	dark        bool
}

type channelListEntry struct {
	appearance  chatAppearance
	summary     string
	saved       bool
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
	contextUsage  acp.TurnContext
	toolsState    string
	toolsExpanded bool
	postsSig      string
	codeExpand    string
	threadSig     string
}

func (a *App) currentChannelShellKey() channelTimelineShellKey {
	cronOpen := a.channels != nil && a.channels.cronOpen
	botDirOpen := a.channels != nil && a.channels.profilesModalOpen
	ch, top, ok := a.activeTopic()
	if !ok {
		return channelTimelineShellKey{cronOpen: cronOpen, botDirOpen: botDirOpen, dark: a.palette.Dark}
	}
	banner := strings.TrimSpace(top.Description)
	if banner == "" {
		banner = strings.TrimSpace(ch.Description)
	}
	st := a.channels
	msgs := st.timelineMessages(top.ID)
	return channelTimelineShellKey{
		cronOpen:    cronOpen,
		botDirOpen:  botDirOpen,
		hasTopic:    true,
		channelID:   ch.ID,
		topicID:     top.ID,
		isDM:        ch.IsDM(),
		banner:      banner,
		empty:       len(msgs) == 0,
		historyMode: st.history.topic == top.ID,
		dark:        a.palette.Dark,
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

func channelRowPostsSig(row channelDisplayRow) string {
	var b strings.Builder
	for _, p := range row.extraPosts {
		fmt.Fprintf(&b, "%d:%d|", p.ID, len(p.Text))
	}
	if len(row.extraFiles) > 0 {
		b.WriteString("F:")
		for _, f := range row.extraFiles {
			fmt.Fprintf(&b, "%d:%d|", f.ID, len(f.Text))
		}
	}
	return b.String()
}

func (a *App) buildChannelListEntries(ch channels.Channel, top channels.Topic, rows []channelDisplayRow) ([]channelListEntry, map[int64]channelDisplayRow) {
	st := a.channels
	st.relatedRepliesTopicID = top.ID
	st.relatedReplies = a.channelRelatedReplyProjection(ch, top, rows)
	memberSig := channelMembersSig(ch)
	entries := make([]channelListEntry, len(rows))
	byID := make(map[int64]channelDisplayRow, len(rows))
	showHistoryBar := st.history.topic == top.ID
	appearance := a.chatAppearance()
	summaries := a.chatTaskSummaries(ch, top)
	for i, row := range rows {
		msg := row.msg
		row.summary = summaries[msg.ID]
		byID[msg.ID] = row
		showDivider := i == 0 || msg.CreatedAt.Sub(rows[i-1].msg.CreatedAt) >= 5*time.Minute
		showEarlier := i == 0 && !showHistoryBar && st.older[top.ID]
		highlighted := st.highlightMsgID > 0 && channelRowContainsMessage(row, st.highlightMsgID)
		ent := channelListEntry{
			appearance:    appearance,
			summary:       row.summary,
			toolsExpanded: a.chatToolsExpanded(msg.ID),
			id:            msg.ID,
			status:        msg.Status,
			showDivider:   showDivider,
			showEarlier:   showEarlier,
			highlighted:   highlighted,
			memberSig:     memberSig,
			dark:          a.palette.Dark,
		}
		if msg.Status == channels.MessageStreaming {
			if sig, ok := st.streamSigs[msg.ID]; ok {
				st.syncStreamSignals(ch, memberSig, msg)
				nsig := channelRowPostsSig(row)
				if sig.postsSig != nsig {
					sig.postsSig = nsig
					sig.postsRev.Set(sig.postsRev.Peek() + 1)
				}
			}
		} else {
			ent.saved = st.savedMessages[msg.ID]
			ent.text = msg.Text
			ent.imagesSig = channelImagesSig(msg.Images)
			ent.errText = msg.Error
			ent.durationMs = msg.DurationMs
			if msg.Context != nil {
				ent.contextUsage = *msg.Context
			}
			ent.toolsState = channelToolsSig(msg.Tools)

			ent.postsSig = channelRowPostsSig(row)
			ent.codeExpand = channelCodeExpandSig(st.expandedCodeBlocks, msg.ID)
			ent.threadSig = a.channelThreadChipSignature(ch, top, msg)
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
	shellChanged := st.shellSig != nil && st.shellSig.Peek() != shellKey
	if shellChanged {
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
	rows := a.channelRowsForTopic(top.ID, msgs)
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
	// If the shell changed, leave the target for the newly mounted list.
	// Consuming it in the old list lets the new FollowEnd jump to the tail.
	if target := st.scrollTarget; !shellChanged && target != 0 && len(rows) > 0 {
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
	if a.channels != nil && a.channels.profilesModalOpen {
		a.botDirectoryView()
		return
	}
	if a.channels != nil && a.channels.cronOpen {
		a.cronDashboardView()
		return
	}
	ch, top, ok := a.activeTopic()
	if !ok {
		a.channelsEmpty()
		return
	}
	st := a.channels
	p := a.palette
	msgs := st.timelineMessages(top.ID)
	railVisible := ui.NewSignal(stageNavigationEligible(msgs, st.older[top.ID]))
	hlState := ui.NewSignal(st.channelFindHighlightState())
	st.findHLSig = hlState
	ui.AfterFrame(func() {
		if st.findHLSlotsDirty {
			st.findHLSlotsDirty = false
			if st.findHLSig != nil {
				st.findHLSig.Notify()
			}
		}
	})
	ui.OnCleanup(func() {
		if st.findHLSig == hlState {
			st.findHLSig = nil
			st.findHLSlotsDirty = false
		}
	})

	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
		// Subtle topic / channel description banner when present.
		bannerText := strings.TrimSpace(top.Description)
		if bannerText == "" {
			bannerText = strings.TrimSpace(ch.Description)
		}
		if bannerText != "" {
			ui.Row().Style(style.Width(style.Fill), style.Padding(6, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(bannerText).Style(style.FontSize(11), style.TextColor(p.Muted), style.Grow(1), style.MaxLines(2))
			})
			ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
		}

		// The message area inherits the card ground so the whole card reads as
		// one surface; message bubbles and local cards carry their own fills.
		// Wrapped in a relative container so the Cmd+F find bar floats at the
		// top-right corner of the message area.
		messageArea := ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Overflow(style.Clip))
		messageArea.Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
				if len(msgs) == 0 {
					ui.ScrollView().TrackScroll(a.scrollState("ch-empty:"+top.ID)).Key("ch-empty:"+top.ID).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(16, 18), style.Gap(agentGap)).Children(func() {
						draftMode := isDraftTopicID(top.ID)
						kindLabel, kindTint := topicKindMeta(top.Kind, p)
						ui.Column().Style(style.Width(style.Fill), style.Padding(36, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								if draftMode {
									if svg := Chrome("sparkles"); svg != nil {
										ui.Icon(svg).Style(style.Width(18), style.Height(18), style.TextColor(p.Brand))
									}
									ui.Text(t("发起新话题", "Start a new topic")).Style(panelTitle(p.Ink))
								} else {
									ui.Row().Style(style.Height(20), style.Padding(0, 7), style.Radius(5), style.Background(hexaAlpha(kindTint, 0.14)), style.Align(style.Center)).Children(func() {
										ui.Text(kindLabel).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(kindTint))
									})
									ui.Text(top.Title).Style(panelTitle(p.Ink))
								}
							})
							if len(ch.Members) == 0 {
								ui.Text(t("先在右侧添加本地和远端成员，配置好各自的项目地址与职责，就可以开始 @协作 了。", "Add local and remote members on the right with their project paths and roles to start collaborating.")).
									Style(style.FontSize(11.5), style.TextColor(p.Muted), style.TextAlign(style.Center), style.MaxWidth(420))
								panelPrimaryButton(t("添加第一位成员", "Add first member")).Style(style.FontSize(11.5)).OnClick(func() {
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
					rows := a.channelRowsForTopic(top.ID, msgs)
					entries, byID := a.buildChannelListEntries(ch, top, rows)
					st.currentRows = byID
					st.rowListEntries = entries
					rowsRev := ui.NewSignal(uint64(0))
					st.rowListRev = rowsRev
					st.rowListTopic = top.ID
					list := a.channels.listPtr(top.ID)
					viewport := &channelTimelineViewport{topicID: top.ID, rows: map[int64]ui.Element{}}
					l := ui.List(func() []channelListEntry {
						_ = rowsRev.Get()
						return st.rowListEntries
					}, func(e channelListEntry) int64 { return e.id }, func(e channelListEntry, lr ui.ListRow) {
						rowEl := lr.Element()
						viewport.rows[e.id] = rowEl
						ui.OnCleanup(func() {
							if viewport.rows[e.id] == rowEl {
								delete(viewport.rows, e.id)
							}
						})
						curCh, curTop, ok := a.activeTopic()
						if !ok {
							return
						}
						row, ok := st.currentRows[e.id]
						if !ok {
							return
						}
						if e.showEarlier || (e.showDivider && e.appearance.time) {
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
								if e.appearance.time {
									a.channelTimeDivider(row.msg.CreatedAt)
								}
								a.channelReadingCard(curCh, curTop, row, e.memberSig)
							})
							return
						}
						a.channelReadingCard(curCh, curTop, row, e.memberSig)
					})
					list.view = l
					viewport.list = l
					st.timelineViewport = viewport
					ui.OnCleanup(func() {
						if st.timelineViewport == viewport {
							st.timelineViewport = nil
						}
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
						Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(16, 18), style.PaddingRight(func() float32 {
							if railVisible.Get() {
								return 38
							}
							return 18
						}), style.Gap(22))
					if anchor := st.previewReturn; anchor != nil && anchor.topicID == top.ID {
						st.previewReturn = nil
						a.restoreChannelTimeline(viewport, rows, anchor)
					} else if target := st.scrollTarget; target != 0 {
						st.scrollTarget = 0
						idx := channelRowIndexForMessage(rows, target)
						if idx >= 0 {
							list.ScrollTo(idx, style.Center)
						}
					}
				}
			})
			a.channelStageNavigation(ch, top, messageArea, railVisible)
			a.channelFindOverlay(ch, top)
		})

		// Only show composer fallback controls when the original request
		// card isn't visible (historical page, older daemon or long reply).
		stableChannelRegion(a, func() string {
			var b strings.Builder
			for _, it := range a.channelApprovalsForTopic(ch.ID, top.ID) {
				if it.Request != nil {
					fmt.Fprintf(&b, "%s:p:%d:%t:%t|", it.MemberID, it.Request.ID, a.channelInputSending(it, it.Request.ID, false), a.channelPendingInlineVisible(it, it.Request.ID))
				}
				if it.Elicit != nil {
					fmt.Fprintf(&b, "%s:q:%d:%t:%t|", it.MemberID, it.Elicit.ID, a.channelInputSending(it, it.Elicit.ID, true), a.channelPendingInlineVisible(it, it.Elicit.ID))
				}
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
	button := ui.ButtonBase().Style(style.Width(24), style.Height(24), style.Radius(6), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Label(label).Tooltip(tip)
	button.Style(style.Hover(style.Background(p.Hover)))
	button.Children(func() {
		if svg := Chrome(name); svg != nil {
			ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.Muted))
		}
	})
	button.OnClick(func() {
		if run != nil {
			run()
		}
	})
	return button
}

func (a *App) channelKnowledgeAction(msg channels.Message) desktopAction {
	if a.channels.savedMessages[msg.ID] {
		return desktopAction{icon: "check", label: t("已保存到群聊知识库", "Saved to group knowledge"), checked: true, run: func() {
			if a.channels.threadTopicID != "" {
				a.closeThreadDrawer()
			}
			a.dockCollapsed = false
			a.channels.dock.workOpen = false
			a.channels.dock.memberID = ""
			if ch, _, ok := a.activeTopic(); ok {
				a.openKnowledgeView(ch)
			}
		}}
	}
	return desktopAction{icon: "sparkles", label: t("保存到群聊知识库", "Save to group knowledge"), run: func() {
		if _, err := a.channelGW().SaveMessageToKnowledge(msg.ChannelID, msg.TopicID, msg.ID); err != nil {
			a.err = err.Error()
			return
		}
		a.refreshChannelsCache(msg.ChannelID, msg.TopicID)
	}}
}

// Recovery stays visible inside an interrupted or failed response rather than
// reintroducing the removed alternative message footer.
func (a *App) channelFailureRecoveryActions(ch channels.Channel, msg channels.Message) {
	if msg.Status != channels.MessageCancelled && msg.Status != channels.MessageError {
		return
	}
	ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
		if mem, ok := ch.MemberByID(msg.SenderID); ok && mem.Enabled {
			label := t("重新发送", "Resend")
			if msg.Error == acpservice.ChannelIdleError {
				label = t("重试", "Retry")
			}
			a.channelFooterIconButton("refresh", label, t("用原始文本和图片重新发送", "Resend with the original text and images"), func() {
				if err := a.channelGW().ResendMessage(msg.ChannelID, msg.TopicID, msg.ID); err != nil {
					a.err = err.Error()
					return
				}
				a.refreshChannelsCache(msg.ChannelID, msg.TopicID)
			})
		}
		if msg.Status == channels.MessageError {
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
		}
	})
}

func (a *App) channelDesktopMessageActions(ch channels.Channel, msg channels.Message) []desktopAction {
	acts := []desktopAction{}
	if msg.Editable() {
		acts = append(acts, desktopAction{icon: "square-pen", label: fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID), run: func() { a.openChannelMessageEdit(msg) }})
	}
	if strings.TrimSpace(msg.Text) != "" {
		acts = append(acts, desktopAction{icon: "copy", label: t("复制", "Copy"), run: func() {
			ui.Current().WriteClipboard(msg.Text)
			a.notifyToast(ui.Toast{ID: "channel-copy-message", Title: t("消息已复制", "Message copied"), Type: "success"})
		}})
	}
	if msg.Status == channels.MessageDone {
		acts = append(acts, desktopAction{icon: "link", label: fmt.Sprintf(t("复制消息链接 #%d", "Copy message link #%d"), msg.ID), run: func() {
			ui.Current().WriteClipboard(channelMessageLink(msg))
			a.notifyToast(ui.Toast{ID: "channel-copy-link", Title: t("链接已复制，粘贴到群聊输入框即可跳转。", "Link copied. Paste into a group composer to open."), Type: "success"})
		}})
		if !ch.IsDM() && strings.TrimSpace(msg.Text) != "" {
			acts = append(acts, a.channelKnowledgeAction(msg))
		}
	}
	if m, ok := ch.MemberByID(msg.SenderID); msg.SenderType == channels.SenderMember && ok && m.Enabled {
		acts = append(acts, desktopAction{icon: "reply", label: t("回复 @", "Reply @") + m.Label(), run: func() { a.addChannelDraftMention(msg.TopicID, m.ID) }})
	} else if msg.SenderType == channels.SenderMember && msg.SenderHandle != "" {
		if m, found := ch.MemberByHandle(msg.SenderHandle); !found || m.Enabled {
			acts = append(acts, desktopAction{icon: "reply", label: t("回复 @", "Reply @") + channelMemberLabel(ch, msg.SenderHandle), run: func() { a.insertChannelMention(ch.ID, msg.TopicID, msg.SenderHandle) }})
		}
	}
	acts = append(acts, desktopAction{icon: "corner-down-right", label: t("引用", "Quote"), run: func() { a.quoteChannelMessage(msg) }})
	if canOpenMessageThread(ch, msg) {
		acts = append(acts, desktopAction{icon: "reply", label: t("开启话题", "Start thread"), run: func() { a.openOrCreateMessageThread(ch, msg) }})
	}
	return acts
}

// Three quiet controls sit outside the message, in the same order as Soft9.
// The reserved narrow column prevents overlapping the text on resize.
func (a *App) channelMessageActionRail(ch channels.Channel, top channels.Topic, msg channels.Message, hovered *ui.Signal[bool]) {
	ui.Column().Style(style.Width(28), style.Height(78), style.Gap(2), style.NoShrink(true), style.Align(style.Center)).Children(func() {
		ui.DynamicOn(hovered.Get, func(show bool) {
			if !show {
				return
			}
			moreLabel := fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), msg.ID)
			more := a.channelFooterIconButton("ellipsis", moreLabel, t("消息操作", "Message actions"), nil)
			a.desktopActionSheet(more, t("消息操作", "Message actions"), func() []desktopAction { return a.channelDesktopMessageActions(ch, msg) })
			if canOpenMessageThread(ch, msg) {
				a.channelFooterIconButton("reply", t("开启话题", "Start thread"), t("在话题串回复", "Reply in thread"), func() { a.openOrCreateMessageThread(ch, msg) })
			} else if m, ok := ch.MemberByID(msg.SenderID); msg.SenderType == channels.SenderMember && ok && m.Enabled {
				a.channelReplyButton(m.Label(), func() { a.addChannelDraftMention(top.ID, m.ID) })
			}
			a.channelFooterIconButton("corner-down-right", t("引用", "Quote"), t("引用到当前会话", "Quote in conversation"), func() { a.quoteChannelMessage(msg) })
		})
	})
}

// Source references use a light, one-line quote block. Never fetch history for
// every displayed card; unresolved sources remain navigable by message ID.
func (a *App) channelMemberQuote(ch channels.Channel, top channels.Topic, msg channels.Message) {
	p := a.palette
	label := a.channelTriggerRefLabel(ch, top.ID, msg.TriggerID)
	preview := label
	if source, ok := a.channels.latestMessage(top.ID, msg.TriggerID); ok {
		preview = channelQuotePreview(source)
	}
	quote := ui.ButtonBase().Key(fmt.Sprintf("ch-ref:%d:%d", msg.ID, msg.TriggerID)).Label(label).Tooltip(label+" · "+preview).Style(style.Width(style.Fill), style.MinWidth(0), style.Height(30), style.Align(style.Center), style.Gap(9), style.Background(hexaAlpha(p.Ink, .035)), style.Hover(style.Background(hexaAlpha(p.Brand, .09))))
	quote.Children(func() {
		ui.Box().Style(style.Width(3), style.Height(style.Fill), style.NoShrink(true), style.Background(p.Brand))
		ui.Text(t("回复 · ", "Reply · ")+preview).Style(style.FontSize(13), style.FontWeight(400), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"), style.PaddingEnd(8))
	})
	quote.OnClick(func() { a.jumpToChannelMessage(top.ID, msg.TriggerID) })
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
	pct := 100 * float64(usage.WindowUsed()) / float64(usage.Size)
	ringPct := pct
	ink := p.Muted
	if pct >= 90 {
		ink = p.Red
	} else if pct >= 75 {
		ink = p.Amber
	}
	tip := fmt.Sprintf(t("上下文 %.0f%%（%s / %s tokens，模型有效窗口）", "Context %.0f%% (%s / %s tokens, effective model window)"), pct, formatTokenCount(usage.WindowUsed()), formatTokenCount(usage.Size))
	prefix := channelContextSource(usage)
	tip += "\n" + channelContextProxyDetail(usage)
	if usage.Managed {
		tip += "\n" + t("内置引擎可管理更长历史，不扩大模型有效窗口。", "The built-in engine can manage longer history; it does not enlarge the effective model window.")
	}
	badge := ""
	switch usage.Compact {
	case "compacted":
		if usage.AfterSize > 0 {
			afterPct := 100 * float64(usage.AfterUsed) / float64(usage.AfterSize)
			ringPct = afterPct
			ink = p.Green
			badge = "compacted"
			prefix = t("客户端 ", "Client ")
			tip += "\n" + fmt.Sprintf(t("已自动压缩（客户端记录）：%.0f%% → %.0f%%（%s → %s / %s tokens）", "Auto-compacted (client record): %.0f%% → %.0f%% (%s → %s / %s tokens)"),
				100*float64(usage.Used)/float64(usage.Size), afterPct, formatTokenCount(usage.Used), formatTokenCount(usage.AfterUsed), formatTokenCount(usage.AfterSize))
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
	if detail, warning := channelContextHealthDetail(usage); detail != "" {
		tip += "\n" + detail
		if warning && ink != p.Red {
			ink = p.Amber
		}
	}
	ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Label(prefix + fmt.Sprintf(t("上下文 %.0f%%", "Context %.0f%%"), ringPct)).Tooltip(tip).Children(func() {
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
		ui.Textf("%s%.0f%%", prefix, ringPct).Style(style.FontSize(metaFont), style.TextColor(ink), style.SingleLine(true))
	})
}

const channelReadingWidth float32 = 804

// The Soft9 CSS regular (400) looks lighter than the native PingFang fallback
// at the same numerical weight. Calibrate the native reading scale optically:
// the text is deliberately just one DIP bigger than the sender name.
const (
	channelReadingFont       float32      = 14
	channelSenderFont        float32      = 13
	channelReadingWeight     style.Weight = 300
	channelSenderWeight      style.Weight = 550
	channelEmphasisWeight    style.Weight = 500
	channelReadingLineHeight float32      = 1.65
)

func channelMessageTextStyle(font float32, weight style.Weight, ink style.Color) style.Attr {
	return style.Of(style.Font(conversationFontFamily()), style.FontSize(font), style.FontWeight(weight), style.TextColor(ink))
}

// Completed short messages fit their contents; rich or streaming messages keep
// the full reading measure to prevent layout jumps and clipped tables.
func (c chatAppearance) bubbleWidth(msg channels.Message, row channelDisplayRow, text string) float32 {
	if c.open {
		return channelReadingWidth
	}
	if msg.Status != channels.MessageDone || len(msg.Tools) > 0 || len(row.extraFiles) > 0 || len(row.extraPosts) > 0 || strings.Contains(text, "```") || strings.Contains(text, "|") {
		return channelReadingWidth
	}
	var longest float32
	for _, line := range strings.Split(text, "\n") {
		var w float32
		for _, r := range line {
			if r > 127 {
				w += c.font
			} else {
				w += c.font * .59
			}
		}
		longest = max(longest, w)
	}
	width := max(132, longest+54)
	if len(msg.Images) > 0 {
		width = max(width, float32(min(len(msg.Images), 2))*300+32+float32(min(len(msg.Images)-1, 1))*10)
	}
	return min(channelReadingWidth, width)
}

func (a *App) channelReadingCard(ch channels.Channel, top channels.Topic, row channelDisplayRow, memberSig string) {
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(channelReadingWidth), style.MinWidth(0)).Children(func() {
			if sum, ok := a.channels.threadSummaries[ch.ID][row.msg.ID]; ok && sum.TopicID == a.channels.threadTopicID {
				ui.Box().Style(style.Position(style.Absolute), style.Left(-8), style.Top(0), style.Bottom(0), style.Width(2.5), style.Background(a.palette.Brand), style.Radius(1))
			}
			a.channelMessageCard(ch, top, row, memberSig)
			if row.summary != "" {
				ui.Text(row.summary).Key(fmt.Sprintf("ch-collaboration:%d", row.msg.ID)).Style(style.Padding(6, 12), style.FontSize(12), style.TextColor(a.palette.Muted), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(style.Percent(100))).Tooltip(row.summary)
			}
		})
	})
}

func (a *App) channelMessageCard(ch channels.Channel, top channels.Topic, row channelDisplayRow, memberSig string) {
	appearance := a.chatAppearance()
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
			a.highlightChannelText(ui.Row().Style(style.Padding(4, 12), style.Radius(12), style.Background(bg), style.MaxWidth(580)), msg.ID).Children(func() {
				ui.Text(msg.Text).Style(style.FontSize(11), style.TextColor(ink))
			})
			if msg.Status == channels.MessageError {
				a.channelDeleteMessageAction(msg)
			}
		})

	case channels.SenderUser, channels.SenderExternal:
		// Right-aligned Feishu / WeChat outgoing bubble with user avatar on the right.
		isCron := msg.SenderType == channels.SenderExternal && msg.Source == "cron"
		who := t("我", "Me")
		if isCron {
			who = strings.TrimSpace(msg.SenderName)
			if who == "" {
				who = t("定时任务", "Scheduled task")
			}
		} else if msg.SenderType == channels.SenderExternal {
			who = msg.SenderName
			if who == "" {
				who = t("你", "Me")
			}
			who += " · " + msg.Source
		}
		cardHovered := ui.NewSignal(false)
		outerRow := ui.Row().Key(fmt.Sprintf("ch-msg:%d", msg.ID)).Style(style.Width(style.Fill), style.Justify(style.End), style.Align(style.Start), style.Gap(10))
		outerRow.OnHover(cardHovered.Set)
		outerRow.Children(func() {
			a.channelMessageActionRail(ch, top, msg, cardHovered)
			ui.Spacer()
			a.highlightChannelText(ui.Column().Style(style.MaxWidth(600), style.MinWidth(0), style.Align(style.End), style.Gap(4)), msg.ID).Children(func() {
				// Subtle meta row above bubble.
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					if who != "" {
						ui.Text(who).Style(channelMessageTextStyle(channelSenderFont, channelSenderWeight, p.Ink))
					}
					watchUI(func() bool { return a.channels.findOpen || a.channels.findHighlight }, func(showID bool) {
						if !appearance.time {
							if showID {
								ui.Textf("#%d", msg.ID).Style(style.FontSize(11), style.TextColor(p.Muted))
							}
							return
						}
						stamp := msg.CreatedAt.Format("15:04")
						label := fmt.Sprintf("#%d · %s", msg.ID, stamp)
						if showID {
							stamp = label
						}
						ui.Text(stamp).Label(label).Style(style.FontSize(11), style.TextColor(p.Muted))
					})
					if isCron {
						badge := ui.ButtonBase().Key(fmt.Sprintf("ch-msg-cron:%d", msg.ID)).Style(style.Height(20), style.Padding(0, 6), style.Radius(panelBadgeRadius), style.Background(hexaAlpha(p.Brand, 0.12)), style.Align(style.Center), style.Gap(3)).Label(t("定时任务", "Scheduled task")).Tooltip(t("点击打开定时任务控制台", "Open scheduled tasks console"))
						badge.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.20))))
						badge.Children(func() {
							if svg := Chrome("clock"); svg != nil {
								ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Brand))
							}
							ui.Text(t("定时任务", "Cron")).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.Brand))
						})
						badge.OnClick(func() {
							a.openCronDashboard(ch.ID)
						})
					}
				})
				// Unified soft brand-tinted outgoing bubble containing right-aligned
				// images above optional @mentions and text. MaxWidthPercent caps the
				// shrink-to-fit floor: an unbreakable word (a long URL) otherwise
				// widens the bubble past the column via its min-content width.
				_, bubbleBorder := p.outgoingBubble()
				bubbleBg := appearance.fill(p, true)
				bubbleBorderW := 0
				if a.channels.highlightMsgID == msg.ID {
					bubbleBg = mixColor(p.Surface, p.Brand, 0.16)
					bubbleBorder = p.Brand
					bubbleBorderW = 2
				}
				userText := a.channels.cachedCleanText(msg)
				// Non-clipping wrapper so the hover action island can float over the top-right corner.
				ui.Box().Style(style.MaxWidth(style.Percent(100)), style.MinWidth(0)).Children(func() {
					ui.Column().Style(style.MaxWidth(style.Percent(100)), style.Radius(20), style.Background(bubbleBg), style.BorderWidth(bubbleBorderW), style.BorderColor(bubbleBorder), style.Overflow(style.Clip)).Children(func() {
						ui.Column().Style(style.Padding(11, 14), style.Gap(8)).Children(func() {
							a.channelSentQuote(ch, msg)
							a.channelMessageImages(msg, false)
							if isChannelFileRecord(msg) {
								a.channelFileRecord(top.ID, msg, false)
							} else if strings.TrimSpace(userText) != "" || len(msg.Mentions) > 0 {
								ui.Spans(channelUserSpans(ch, userText, msg.Mentions,
									ui.Span{Style: channelMessageTextStyle(appearance.font, channelReadingWeight, p.Ink)},
									ui.Span{Style: channelMessageTextStyle(appearance.font, channelEmphasisWeight, p.Brand)})).
									Style(style.MaxWidth(style.Percent(100)), style.LineHeight(channelReadingLineHeight)).Selectable()
							}
							a.channelMessageThreadChip(ch, top, msg)
						})
					})

				})
			})
			if !appearance.avatars {
				return
			}
			if msg.SenderType == channels.SenderUser {
				a.personalAvatar(false)
				return
			}
			ui.Box().Style(style.Width(32), style.Height(32), style.Radius(16), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Background(hexaAlpha(p.Brand, 0.16)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.32))).Children(func() {
				if isCron {
					if svg := Chrome("clock"); svg != nil {
						ui.Icon(svg).Style(style.Width(16), style.Height(16), style.TextColor(p.Brand))
					}
					return
				}
				ui.Text("IM").Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.Brand))
			})
		})

	default: // channels.SenderMember — Left-aligned Feishu / WeChat incoming bubble with Agent avatar.
		if isChannelStatusRow(msg) {
			a.channelStatusRowCard(ch, top, row)
			return
		}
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
		cardHovered := ui.NewSignal(false)
		hlSlots := newChannelFindHighlightSlots(msg.ID)
		outerRow := ui.Row().Key(fmt.Sprintf("ch-msg:%d", msg.ID)).Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(10))
		outerRow.OnHover(cardHovered.Set)
		outerRow.Children(func() {
			if !hasMem {
				mem = channels.Member{ID: msg.SenderID, DisplayName: senderLabel, AgentKind: msg.SenderKind}
			}
			if appearance.avatars {
				a.memberAgentAvatar(desktopMemberPortraitKey(mem), msg.SenderKind, 32, true)
			}
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MaxWidth(agentColumnWidth), style.Gap(5)).Children(func() {
				a.highlightChannelElWithSlots(ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Wrap(true)), hlSlots, 10).Children(func() {
					name := ui.Text(senderLabel).Style(channelMessageTextStyle(channelSenderFont, channelSenderWeight, p.Ink), style.SingleLine(true), style.MaxWidth(170), style.Ellipsis("…"))
					if hasMem && mem.Role != "" {
						name.Tooltip(senderLabel + " · " + mem.Role)
					}
					name.Tooltip(senderLabel + " · " + locLabel)
					if strings.TrimSpace(msg.SenderRemote) != "" {
						ui.Show(cardHovered.Get, func() {
							ui.Icon(Chrome("machine-remote")).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted)).Tooltip(locLabel)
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
					watchUI(func() bool { return a.channels.findOpen || a.channels.findHighlight }, func(showID bool) {
						if !appearance.time {
							if showID {
								ui.Textf("#%d", msg.ID).Style(style.FontSize(11), style.TextColor(p.Muted))
							}
							return
						}
						display := msg.CreatedAt.Format("15:04")
						if showID {
							display = metaText
						}
						ui.Text(display).Label(metaText).Style(style.FontSize(11), style.TextColor(p.Muted)).Tooltip(metaTip)
					})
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

				bodyText, src := a.channels.cachedMessageMarkdown(ch, memberSig, msg)

				// Clean white incoming chat bubble with integrated deliverable chips and hover actions.
				cardBg := appearance.fill(p, false)
				cardBorder := p.Hairline
				cardBorderW := 0
				if highlighted {
					cardBg = mixColor(p.Surface, p.Brand, 0.05)
					cardBorder = p.Brand
					cardBorderW = 2
				}
				bubbleWidth := appearance.bubbleWidth(msg, row, bodyText)
				ui.Box().Style(style.Width(style.Fill), style.MaxWidth(bubbleWidth)).Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.Padding(0), style.Radius(18), style.Background(cardBg), style.BorderWidth(cardBorderW), style.BorderColor(cardBorder)).Children(func() {
						ui.Column().Style(style.Width(style.Fill), style.Padding(11, 16, 12, 16), style.Gap(8)).Children(func() {
							if msg.TriggerID > 0 {
								a.channelMemberQuote(ch, top, msg)
							}
							if msg.Status == channels.MessageStreaming {
								sig := a.channels.ensureStreamSignals(ch, memberSig, msg)
								ui.DynamicOn(sig.toolsRev.Get, func(uint64) {
									latest, ok := a.channels.latestMessage(top.ID, msg.ID)
									if !ok {
										latest = msg
									}
									if len(latest.Tools) > 0 {
										a.channelToolGroup(latest, hlSlots)
									}
								})
								ui.DynamicOn(sig.hasBody.Get, func(hasBody bool) {
									if hasBody {
										opts := a.channelMarkdownOptions(ch, top, msg.ID)
										md := markdown.Stream(sig.text, sig.done, opts)
										md.Style(style.FontWeight(channelReadingWeight))
										if hl := hlSlots.highlighter(a, 30); hl != nil {
											md.HighlightText(hl)
										}
										return
									}
									a.highlightChannelElWithSlots(ui.Row().Style(style.Gap(6), style.Align(style.Center)), hlSlots, 30).Children(func() {
										ui.Text(t("思考处理中…", "Thinking…")).Style(style.FontSize(listItemFont), style.TextColor(p.Muted))
									})
								})
							} else {
								if len(msg.Tools) > 0 {
									a.channelToolGroup(msg, hlSlots)
								}

								if strings.TrimSpace(bodyText) != "" {
									opts := a.channelMarkdownOptions(ch, top, msg.ID)
									md := markdown.View(src, opts)
									md.Style(style.FontWeight(channelReadingWeight))
									if hl := hlSlots.highlighter(a, 30); hl != nil {
										md.HighlightText(hl)
									}
								}
							}
							if msg.Status == channels.MessageStreaming {
								sig := a.channels.ensureStreamSignals(ch, memberSig, msg)
								ui.DynamicOn(sig.toolsRev.Get, func(uint64) {
									latest, ok := a.channels.latestMessage(top.ID, msg.ID)
									if !ok {
										latest = msg
									}
									a.channelInputReceiptCards(latest)
								})
							} else {
								a.channelInputReceiptCards(msg)
							}
							a.channelMessageImages(msg, false)
							if msg.Status != channels.MessageStreaming {
								a.channelMessageThreadChip(ch, top, msg)
							}
							if msg.Status == channels.MessageCancelled && strings.TrimSpace(bodyText) == "" && len(msg.Tools) == 0 {
								a.highlightChannelElWithSlots(ui.Text(t("本轮已中断，可用原消息和图片重新发送。", "Interrupted. Resend the original message and images.")).Style(style.FontSize(listItemFont), style.TextColor(p.Muted)), hlSlots, 40)
							}
							if msg.Status == channels.MessageError && msg.Error != "" {
								a.highlightChannelElWithSlots(ui.Row().Style(style.Width(style.Fill), style.Padding(6, 10), style.Radius(7), style.Gap(6), style.Align(style.Center), style.Background(mixColor(p.Surface, p.Red, 0.10))), hlSlots, 40).Children(func() {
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
							a.channelFailureRecoveryActions(ch, msg)
						})

						if msg.Status == channels.MessageStreaming {
							sig := a.channels.ensureStreamSignals(ch, memberSig, msg)
							ui.DynamicOn(sig.postsRev.Get, func(uint64) {
								curRow := row
								if latestRow, ok := a.channels.currentRows[msg.ID]; ok {
									curRow = latestRow
								}
								if len(curRow.extraPosts) == 0 && len(curRow.extraFiles) == 0 {
									return
								}
								ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
								a.channelDeliverablesStrip(ch, top, msg, curRow.extraFiles, curRow.extraPosts, hlSlots)
							})
						} else {
							if len(row.extraFiles) > 0 || len(row.extraPosts) > 0 || len(msg.Mentions) > 0 {
								ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
								a.channelDeliverablesStrip(ch, top, msg, row.extraFiles, row.extraPosts, hlSlots)
							}
						}
					})

				})

			})
			if msg.Status != channels.MessageStreaming {
				a.channelMessageActionRail(ch, top, msg, cardHovered)
			}
		})
	}
}

// isChannelStatusRow reports whether a channel_mcp post is a structured
// collaboration event that renders as a lightweight inline status row rather
// than a full chat bubble.
func isChannelStatusRow(msg channels.Message) bool {
	if msg.SenderType != channels.SenderMember || msg.Source != "channel_mcp" || msg.Status != channels.MessageDone {
		return false
	}
	if len(msg.Tools) > 0 || len(msg.Images) > 0 {
		return false
	}
	switch msg.WorkAction {
	case "verify_request", "member_assign", "member_ask", "member_notify",
		"verify_report", "task_update", "task_complete", "task_block", "task_request_decision",
		"artifact_publish", "change_publish":
		return true
	}
	return false
}

func channelStatusRowMeta(ch channels.Channel, msg channels.Message, p Palette) (icon, badge, detail string, tint style.Color) {
	detail = strings.TrimSpace(msg.Text)
	targetLabel := ""
	if len(msg.Mentions) > 0 {
		targetLabel = channelMemberLabel(ch, msg.Mentions[0])
	}
	switch msg.WorkAction {
	case "verify_request":
		icon = "workflow"
		tint = p.Amber
		badge = t("派发验收", "Verify")
		if targetLabel != "" {
			badge = fmt.Sprintf(t("派发给 @%s · 等待验收", "Verify by @%s"), targetLabel)
		}
	case "member_assign", "member_ask":
		icon = "workflow"
		tint = p.Brand
		badge = t("派发任务", "Dispatched")
		if targetLabel != "" {
			badge = fmt.Sprintf(t("派发给 @%s", "Assigned to @%s"), targetLabel)
		}
		switch msg.DispatchMode {
		case "followup":
			badge = t("追加指令 · 忙时排队", "Follow-up · Queues if busy")
		case "assign_review":
			badge = t("派单 · 回复后自动验收", "Assignment · Review on reply")
		}
	case "member_notify":
		icon = "bell"
		tint = p.Muted
		badge = t("仅通知 · 不唤醒", "Notification only · No wake-up")
	case "verify_report":
		switch {
		case strings.Contains(detail, " · fail · "):
			icon = "alert"
			tint = p.Red
			badge = t("验收未通过", "Verification failed")
		case strings.Contains(detail, " · blocked · "):
			icon = "alert"
			tint = p.Amber
			badge = t("验收阻塞", "Verification blocked")
		default:
			icon = "check"
			tint = p.Green
			badge = t("验收通过", "Verified pass")
		}
	case "task_update":
		icon = "note"
		tint = p.Muted
		badge = t("进度更新", "Progress update")
	case "task_complete":
		icon = "check"
		tint = p.Green
		badge = t("已完成", "Completed")
	case "task_block":
		icon = "alert"
		tint = p.Amber
		badge = t("已阻塞", "Blocked")
	case "task_request_decision":
		icon = "alert"
		tint = p.Amber
		badge = t("需要你处理", "Needs decision")
	case "change_publish":
		icon = "folder"
		tint = p.Amber
		badge = t("共享补丁", "Shared patch")
	case "artifact_publish":
		icon = "folder"
		tint = p.Brand
		badge = t("共享文件", "Shared file")
	default:
		icon = "note"
		tint = p.Muted
		badge = t("协作", "Update")
	}
	return icon, badge, detail, tint
}

func isChannelFileRecord(msg channels.Message) bool {
	return msg.WorkAction == "artifact_publish" || msg.WorkAction == "change_publish"
}

func (a *App) channelFileRecord(topic string, msg channels.Message, compact bool) {
	p := a.palette
	label := strings.TrimSpace(msg.Text)
	btn := ui.ButtonBase().Label(label).Tooltip(t("点击预览：", "Click to preview: ")+label).Style(style.MinWidth(0), style.MaxWidth(style.Percent(100)), style.Radius(6), style.Hover(style.Background(p.Hover)))
	if compact {
		btn.Style(style.Grow(1))
	}
	btn.Children(func() {
		row := ui.Row().Style(style.Gap(6), style.Align(style.Center), style.MinWidth(0))
		row.Children(func() {
			if !compact {
				if svg := Chrome("folder"); svg != nil {
					ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.Brand), style.NoShrink(true))
				}
			}
			text := ui.Text(label).Style(style.TextColor(p.Brand), style.MinWidth(0), style.FontSize(agentBodyFont))
			if compact {
				text.Style(style.FontSize(11.5), style.MaxLines(2), style.Ellipsis("…"))
			}
		})
	})
	btn.OnClick(func() { a.previewChannelRecord(topic, msg.ID) })
}

// Resolve by publication message so an older version never opens the latest file.
func (a *App) previewChannelRecord(topic string, message int64) {
	gw := a.channelGW()
	files := gw.RenderArtifacts(topic)
	matches := func(file channels.Artifact) bool { return file.Message == message }
	if i := slices.IndexFunc(files, matches); i >= 0 {
		a.openArtifactPreview(topic, files[i])
		return
	}
	files, err := gw.Artifacts(topic, false)
	if err != nil {
		a.notifyToast(ui.Toast{Title: t("无法加载共享文件", "Cannot load shared files"), Description: err.Error(), Type: "error"})
		return
	}
	if a.channels.artifactsByTopic == nil {
		a.channels.artifactsByTopic = map[string][]channels.Artifact{}
	}
	a.channels.artifactsByTopic[topic] = files
	if i := slices.IndexFunc(files, matches); i >= 0 {
		a.openArtifactPreview(topic, files[i])
		return
	}
	a.notifyToast(ui.Toast{Title: t("未找到这条消息的共享文件", "Shared file not found for this message"), Type: "error"})
}

// An unmatched publication batch is an independent message card, not an
// alleged result of the adjacent reply. Keep every publication ID reachable
// through row.extraFiles, the detail panel and the exact artifact preview.
func (a *App) channelSharedFilesCard(ch channels.Channel, top channels.Topic, row channelDisplayRow) {
	msg, p := row.msg, a.palette
	files := append([]channels.Message{msg}, row.extraFiles...)
	sender := msg.SenderName
	if member, ok := ch.MemberByID(msg.SenderID); ok {
		sender = member.Label()
	} else if sender == "" {
		sender = msg.SenderHandle
	}
	title := fmt.Sprintf(t("共享了 %d 个文件", "Shared %d files"), len(files))
	if len(files) == 1 {
		title = t("共享了 1 个文件", "Shared 1 file")
	}
	border := p.Hairline
	if a.channels.highlightMsgID > 0 && channelRowContainsMessage(row, a.channels.highlightMsgID) {
		border = p.Brand
	}
	hlSlots := newChannelFindHighlightSlots(msg.ID)
	ui.Row().Key(fmt.Sprintf("ch-msg:%d", msg.ID)).Style(style.Width(style.Fill), style.PaddingStart(44)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MaxWidth(agentColumnWidth), style.MinWidth(0), style.Radius(12), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(border), style.Padding(0), style.Gap(1)).Children(func() {
			a.highlightChannelElWithSlots(ui.Row().Style(style.Width(style.Fill), style.Padding(10, 14, 1, 14), style.Gap(7), style.Align(style.Center)), hlSlots, 10).Children(func() {
				ui.Icon(Chrome("folder")).Style(style.Width(15), style.Height(15), style.TextColor(p.Muted), style.NoShrink(true))
				ui.Text(title).Style(style.FontSize(13), style.FontWeight(550), style.TextColor(p.Ink), style.SingleLine(true))
				if sender != "" {
					ui.Text(sender).Style(style.FontSize(11), style.TextColor(p.Muted), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				}
				ui.Spacer()
				if a.chatAppearance().time && !msg.CreatedAt.IsZero() {
					ui.Text(msg.CreatedAt.Format("15:04")).Style(style.FontSize(11), style.TextColor(p.Muted))
				}
			})
			a.channelDeliverablesStrip(ch, top, msg, files, nil, hlSlots, true)
		})
	})
}

// A status post is collaboration evidence, not a separate chat response.
func isChannelCollabStatus(msg channels.Message) bool {
	return isChannelStatusRow(msg) && !isChannelFileRecord(msg)
}

func isAssignmentStatusReport(msg channels.Message) bool {
	switch msg.WorkAction {
	case "task_complete", "task_update", "task_block", "task_request_decision", "verify_report":
		return true
	}
	return false
}

func channelStatusNeedsAttention(msg channels.Message) bool {
	return msg.WorkAction == "task_request_decision" || msg.WorkAction == "task_block" ||
		(msg.WorkAction == "verify_report" && (strings.Contains(msg.Text, " · fail · ") || strings.Contains(msg.Text, " · blocked · ")))
}

func (a *App) channelStatusRowCard(ch channels.Channel, top channels.Topic, row channelDisplayRow) {
	msg := row.msg
	if isFoldableFilePost(msg) {
		a.channelSharedFilesCard(ch, top, row)
		return
	}
	// Historical records may be missing their owning reply or exact metadata.
	// Never guess an association. Retain a small expandable audit entry.
	ui.Row().Key(fmt.Sprintf("ch-msg:%d", msg.ID)).
		Style(style.Width(style.Fill), style.PaddingStart(44), style.Align(style.Center)).
		Children(func() {
			a.highlightChannelText(ui.Box().Style(style.MaxWidth(style.Percent(100)), style.MinWidth(0)), msg.ID).Children(func() {
				a.channelMessageFoldedPosts(msg.ID, append([]channels.Message{msg}, row.extraPosts...), false, channelPostContext{ch: ch, topic: top.ID, standalone: true})
			})
		})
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
func (a *App) channelToolGroup(msg channels.Message, hlSlots *channelFindHighlightSlots) {
	p := a.palette
	var tools []channels.ToolSummary
	for _, tool := range msg.Tools {
		if !channels.IsChannelInputTool(tool) {
			tools = append(tools, tool)
		}
	}
	if len(tools) == 0 {
		return
	}
	if a.channels.expandedTools == nil {
		a.channels.expandedTools = map[int64]bool{}
	}
	if a.channels.expandedToolPhases == nil {
		a.channels.expandedToolPhases = map[string]bool{}
	}
	expandedSig := ui.NewSignal(a.chatToolsExpanded(msg.ID))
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
	active = active && msg.Status == channels.MessageStreaming
	marker := p.Green
	if active {
		marker = p.Brand
	} else if hasFailed {
		marker = p.Red
	}
	phases, phased := channelBuildToolPhases(tools)
	summary := t("查看工作过程", "View work details")
	if active {
		summary = t("正在处理…", "Working…")
	} else if hasFailed {
		summary = t("查看执行详情 · 有异常", "Work details · issue")
	}
	dur := ""
	if startMs > 0 && endMs > startMs {
		dur = agentDuration(endMs - startMs)
	}

	a.highlightChannelElWithSlots(ui.Column().Key(fmt.Sprintf("ch-tools:%d", msg.ID)).Style(style.Width(style.Fill), style.Gap(2)), hlSlots, 20).Children(func() {
		ui.DynamicOn(expandedSig.Get, func(expanded bool) {
			displaySummary := summary
			if expanded {
				displaySummary = channelToolGroupSummary(tools, active)
				if phased && len(phases) > 0 {
					displaySummary = fmt.Sprintf(t("%d 个阶段 · ", "%d phases · "), len(phases)) + displaySummary
				}
			}
			a.agentStepRow(expanded, func() {
				next := !expanded
				a.channels.expandedTools[msg.ID] = next
				expandedSig.Set(next)
			}, marker, false, func() {
				ui.Text(displaySummary).Style(style.FontSize(actionFont), style.FontWeight(500), style.TextColor(p.Muted), style.Grow(1), style.SingleLine(true), style.Ellipsis("…"))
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
				// The message body owns the one live narration region.
				// Completed messages show only their conclusion by default.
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
	if tl.SavedTokens > 0 {
		ui.Textf(t("已压缩上下文，节省约 %s tokens", "Context compressed · ~%s tokens saved"), formatCompactTokens(tl.SavedTokens)).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Padding(3, 8))
	}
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
							c.AddToast(ui.Toast{ID: "channel-copy-cmd", Title: t("命令已复制", "Command copied"), Type: "success"})
						})
					})
					ui.Row().Style(style.Width(style.Fill), style.Padding(4, 8), style.Gap(6), style.Radius(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Align(style.Start)).Children(func() {
						ui.Text("$").Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Faint), style.NoShrink(true))
						ui.ScrollView().TrackScroll(a.scrollState("ch-cmd:"+itemKey)).Key("ch-cmd:"+itemKey).Style(style.MaxHeight(100), style.Grow(1), style.MinWidth(0)).Children(func() {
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
							c.AddToast(ui.Toast{ID: "channel-copy-output", Title: t("输出已复制", "Output copied"), Type: "success"})
						})
					})
					ui.ScrollView().TrackScroll(a.scrollState("ch-out:"+itemKey)).Key("ch-out:"+itemKey).Style(style.MaxHeight(160), style.Width(style.Fill)).Children(func() {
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
			ui.ScrollView().TrackScroll(a.scrollState("ch-code-scroll:"+key)).Style(style.Width(style.Fill), style.MaxHeight(channelCodeBlockMaxHeight)).Children(func() {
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
	theme.FontSize = a.chatAppearance().font
	theme.StrongWeight = channelEmphasisWeight
	theme.InlineCodeSize = .88
	for i, size := range [...]float32{16, 15, 14.5, 14, 14, 14} {
		theme.Headings[i].Size = size / channelReadingFont
		theme.Headings[i].Weight = 550
	}
	theme.LineHeight = channelReadingLineHeight
	theme.BlockSpacing = 0.80
	// Readable table columns in the chat width; unusually wide tables scroll horizontally.
	theme.TableMaxColumn = 24
	theme.TableCellPadding = [2]float32{0.5, 0.35}
	index := 0
	opts := &markdown.Options{
		Theme:    theme,
		WrapCode: true,
		CodeLink: func(code string) (string, bool) { return a.resolveAgentCodeLink(nil, code) },
		CodeBlock: func(b *markdown.CodeBlockView) {
			a.channelCodeBlock(b, index, msgID, p)
			index++
		},
		OnLink: func(url string) bool {
			if a.openChannelLink(url) {
				return true
			}
			if handle, ok := strings.CutPrefix(url, mentionScheme); ok {
				// Clicking an @member answers them, as the footer's reply does.
				if m, ok := ch.MemberByHandle(handle); ok && m.Enabled {
					a.addChannelDraftMention(top.ID, m.ID)
				}
				return true
			}
			if idStr, ok := strings.CutPrefix(url, msgRefScheme); ok {
				if id, err := strconv.ParseInt(idStr, 10, 64); err == nil && id > 0 {
					a.jumpToChannelMessage(top.ID, id)
				}
				return true
			}
			if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "mailto:") {
				a.openPreviewLink(url)
			} else if url != "" && !strings.HasPrefix(url, "#") {
				a.openChannelFileLink(ch.ID, top.ID, msgID, url)
			}

			return true
		},
	}
	opts.Block = func(doc *parser.Document, block int) bool { return a.channelMarkdownTable(doc, block, opts, msgID) }
	return opts
}

// Pending controls remain reachable above the composer even while the user
// reads old history. The same actual request's receipt persists in its turn.
func (a *App) channelApprovalCards(channelID, topicID string) {
	items := a.channelApprovalsForTopic(channelID, topicID)
	if len(items) == 0 {
		return
	}
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(6, 16), style.Gap(6), style.Align(style.Center)).Children(func() {
		for _, item := range items {
			name := item.MemberLabel
			if name == "" {
				name = item.Handle
			}
			card := func(question bool, requestID int64) {
				ui.Column().Key(fmt.Sprintf("ch-apr:%s:%d", item.MemberID, requestID)).Style(style.Width(style.Fill), style.MaxWidth(channelReadingWidth), style.Padding(12, 16), style.Radius(16), style.Gap(9), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						title, icon := t("等待权限审批", "Awaiting approval"), "lock"
						if question {
							title, icon = t("等待你的回答", "Awaiting response"), "message-circle"
						}
						if svg := Chrome(icon); svg != nil {
							ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Brand))
						}
						ui.Text(name).Style(style.FontSize(actionFont), style.FontWeight(550), style.TextColor(p.Ink))
						ui.Spacer()
						ui.Text(title).Style(style.FontSize(actionFont), style.TextColor(p.Brand))
					})
					if question {
						a.channelQuestionActions(item)
					} else {
						a.channelPermissionActions(item)
					}
				})
			}
			if item.Request != nil && !a.channelPendingInlineVisible(item, item.Request.ID) {
				card(false, item.Request.ID)
			}
			if item.Elicit != nil && !a.channelPendingInlineVisible(item, item.Elicit.ID) {
				card(true, item.Elicit.ID)
			}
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

type channelDisplayRow struct {
	summary    string
	msg        channels.Message
	extraPosts []channels.Message
	extraFiles []channels.Message
}

type channelPublicationGroupKey struct {
	channelID, topicID, senderID, group string
}
type channelPublicationTriggerKey struct {
	channelID, topicID, senderID string
	triggerID                    int64
	hop                          int
}

// isFoldableFilePost reports whether a channel_mcp artifact/patch publication
// can be folded under its owning member turn bubble into a compact files pill.
func isFoldableFilePost(msg channels.Message) bool {
	if msg.SenderType != channels.SenderMember || msg.Source != "channel_mcp" || msg.Status != channels.MessageDone {
		return false
	}
	if len(msg.Tools) > 0 || len(msg.Images) > 0 {
		return false
	}
	return isChannelFileRecord(msg)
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

// channelRowsForTopic reuses the workspace metadata that the active topic
// already loads, including historical publication turn IDs and group IDs that
// are intentionally not present on the Message RPC wire. No extra read is
// performed during layout, search, or navigation.
func (a *App) channelRowsForTopic(topicID string, msgs []channels.Message) []channelDisplayRow {
	if a.channels != nil && a.channels.dock.topicID == topicID {
		return buildChannelDisplayRows(msgs, a.channels.dock.work.Turns)
	}
	return buildChannelDisplayRows(msgs)
}

// Fold only verified in-turn publications. A late publication may land after
// the next user prompt: the UI's chronological round is never ownership
// evidence. Preserve unknown files as independent compact groups, never as
// facts about the adjacent reply.
func buildChannelDisplayRows(msgs []channels.Message, workspaceTurns ...[]channels.WorkTurn) []channelDisplayRow {
	if len(msgs) == 0 {
		return nil
	}
	evidence := map[int64]channels.WorkTurn{}
	for _, turns := range workspaceTurns {
		for _, turn := range turns {
			if turn.ID > 0 {
				evidence[turn.ID] = turn
			}
		}
	}
	// The originals are kept untouched. Use only matching scope/member data.
	evidenceConflicts := func(msg channels.Message) bool {
		turn, ok := evidence[msg.ID]
		return ok && ((turn.Member != "" && turn.Member != msg.SenderID) ||
			(turn.Trigger > 0 && msg.TriggerID > 0 && turn.Trigger != msg.TriggerID) ||
			(turn.Group != "" && msg.TurnGroup != "" && turn.Group != msg.TurnGroup))
	}
	turnFor := func(msg channels.Message) channels.WorkTurn {
		if evidenceConflicts(msg) {
			return channels.WorkTurn{}
		}
		return evidence[msg.ID]
	}
	groupFor := func(msg channels.Message) string {
		if msg.TurnGroup != "" {
			return msg.TurnGroup
		}
		return turnFor(msg).Group
	}
	groupKey := func(msg channels.Message) channelPublicationGroupKey {
		return channelPublicationGroupKey{msg.ChannelID, msg.TopicID, msg.SenderID, groupFor(msg)}
	}
	triggerKey := func(msg channels.Message) channelPublicationTriggerKey {
		return channelPublicationTriggerKey{msg.ChannelID, msg.TopicID, msg.SenderID, msg.TriggerID, msg.Hop}
	}
	byGroup := map[channelPublicationGroupKey]int64{}
	byTrigger := map[channelPublicationTriggerKey]int64{}
	owners := map[int64]channels.Message{}
	addOwner := func(prev int64, existed bool, id int64) int64 {
		if existed && prev != id {
			return 0
		} // ambiguous retry/cooperation
		return id
	}
	for _, msg := range msgs {
		if msg.SenderType != channels.SenderMember || msg.Source == "channel_mcp" || msg.SenderID == "" ||
			(msg.Status != channels.MessageDone && msg.Status != channels.MessageStreaming) || isChannelFileRecord(msg) || evidenceConflicts(msg) {
			continue
		}
		owners[msg.ID] = msg
		if k := groupKey(msg); k.group != "" {
			prev, ok := byGroup[k]
			byGroup[k] = addOwner(prev, ok, msg.ID)
		}
		if msg.TriggerID > 0 {
			k := triggerKey(msg)
			prev, ok := byTrigger[k]
			byTrigger[k] = addOwner(prev, ok, msg.ID)
		}
	}
	lookupOwner := func(msg channels.Message) (int64, bool) {
		if evidenceConflicts(msg) {
			return 0, false
		}
		// PublicationTurn is the strongest evidence. If its reply is not
		// loaded on this page, keep the file standalone rather than guess.
		if id := turnFor(msg).PublicationTurn; id > 0 {
			owner, ok := owners[id]
			return id, ok && owner.SenderID == msg.SenderID && owner.ChannelID == msg.ChannelID && owner.TopicID == msg.TopicID &&
				(isAssignmentStatusReport(msg) || owner.TriggerID == 0 || msg.TriggerID == 0 || owner.TriggerID == msg.TriggerID) &&
				(groupFor(owner) == "" || groupFor(msg) == "" || groupFor(owner) == groupFor(msg))
		}
		if k := groupKey(msg); k.group != "" {
			id := byGroup[k]
			return id, id > 0
		}
		// The trigger must be nonzero and unique for sender/hop/scope. A
		// same-sender reply in a chronological round is not proof.
		if msg.TriggerID > 0 {
			id := byTrigger[triggerKey(msg)]
			return id, id > 0
		}
		return 0, false
	}
	canGroupOrphan := func(prev, msg channels.Message) bool {
		sameKind := isFoldableFilePost(prev) && isFoldableFilePost(msg) ||
			isChannelCollabStatus(prev) && isChannelCollabStatus(msg) &&
				!channelStatusNeedsAttention(prev) && !channelStatusNeedsAttention(msg) &&
				(groupFor(msg) != "" || msg.TriggerID > 0)
		if !sameKind || prev.SenderID == "" || evidenceConflicts(prev) || evidenceConflicts(msg) ||
			prev.SenderID != msg.SenderID || prev.ChannelID != msg.ChannelID || prev.TopicID != msg.TopicID ||
			prev.TriggerID != msg.TriggerID || prev.Hop != msg.Hop || groupFor(prev) != groupFor(msg) ||
			turnFor(prev).PublicationTurn != turnFor(msg).PublicationTurn {
			return false
		}
		// Unknown adjacent records hours apart are not one batch.
		return prev.CreatedAt.IsZero() || msg.CreatedAt.IsZero() ||
			(msg.CreatedAt.Sub(prev.CreatedAt) >= 0 && msg.CreatedAt.Sub(prev.CreatedAt) <= 5*time.Minute)
	}
	extraPostsByOwner := map[int64][]channels.Message{}
	extraFilesByOwner := map[int64][]channels.Message{}
	rows := make([]channelDisplayRow, 0, len(msgs))
	ownerRowIdx := map[int64]int{}
	lastOrphanIdx := -1
	var lastOrphan channels.Message
	for _, msg := range msgs {
		if msg.Source == "channel_mcp" && strings.HasPrefix(msg.WorkAction, "workspace_") {
			lastOrphanIdx = -1
			continue
		}
		if isFoldableFilePost(msg) {
			if ownerID, hasOwner := lookupOwner(msg); hasOwner {
				extraFilesByOwner[ownerID] = append(extraFilesByOwner[ownerID], msg)
				lastOrphanIdx = -1
				continue
			}
			if lastOrphanIdx >= 0 && canGroupOrphan(lastOrphan, msg) {
				rows[lastOrphanIdx].extraFiles = append(rows[lastOrphanIdx].extraFiles, msg)
			} else {
				lastOrphanIdx = len(rows)
				rows = append(rows, channelDisplayRow{msg: msg})
			}
			lastOrphan = msg
			continue
		}
		if isChannelCollabStatus(msg) {
			if ownerID, hasOwner := lookupOwner(msg); hasOwner && (turnFor(msg).PublicationTurn > 0 || groupFor(msg) != "" || !msg.HasRequests) {
				extraPostsByOwner[ownerID] = append(extraPostsByOwner[ownerID], msg)
				lastOrphanIdx = -1
				continue
			}
			if lastOrphanIdx >= 0 && canGroupOrphan(lastOrphan, msg) {
				rows[lastOrphanIdx].extraPosts = append(rows[lastOrphanIdx].extraPosts, msg)
			} else {
				lastOrphanIdx = len(rows)
				rows = append(rows, channelDisplayRow{msg: msg})
			}
			lastOrphan = msg
			continue
		}
		lastOrphanIdx = -1
		if isFoldableMCPReplyPost(msg) {
			if ownerID, hasOwner := lookupOwner(msg); hasOwner && sameChannelReport(owners[ownerID], msg) {
				extraPostsByOwner[ownerID] = append(extraPostsByOwner[ownerID], msg)
				continue
			}
		}
		rowIdx := len(rows)
		rows = append(rows, channelDisplayRow{msg: msg})
		if _, ok := owners[msg.ID]; ok {
			ownerRowIdx[msg.ID] = rowIdx
		}
	}
	for ownerID, posts := range extraPostsByOwner {
		if idx, ok := ownerRowIdx[ownerID]; ok {
			rows[idx].extraPosts = append(rows[idx].extraPosts, posts...)
		}
	}
	for ownerID, files := range extraFilesByOwner {
		if idx, ok := ownerRowIdx[ownerID]; ok {
			rows[idx].extraFiles = append(rows[idx].extraFiles, files...)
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
	for _, f := range row.extraFiles {
		if f.ID == msgID {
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

type channelPostContext struct {
	ch         channels.Channel
	topic      string
	standalone bool
}

func (a *App) channelMessageFoldedPosts(msgID int64, posts []channels.Message, chip bool, context channelPostContext) {
	channelRegion(a, func() bool {
		return a.channels.postPopMsgID == msgID
	}, func() { a.channelFoldedPostsButton(msgID, posts, chip, context) })
}

func (a *App) channelFoldedPostsButton(msgID int64, posts []channels.Message, chip bool, context channelPostContext) {
	if len(posts) == 0 {
		return
	}
	st := a.channels
	p := a.palette
	active := st.postPopMsgID == msgID
	label := fmt.Sprintf(t("执行过程 %d", "Process %d"), len(posts))
	tip := fmt.Sprintf(t("点击查看 %d 条协作记录", "View %d collaboration records"), len(posts))
	display := fmt.Sprintf(t("%d 条过程", "%d steps"), len(posts))
	if chip {
		display = fmt.Sprintf(t("过程 %d", "Steps %d"), len(posts))
	}
	icon, ink := "note", p.Muted
	for _, pm := range posts {
		if channelStatusNeedsAttention(pm) {
			icon, display, _, ink = channelStatusRowMeta(context.ch, pm, p)
			break
		}
	}
	if context.standalone {
		pm := posts[len(posts)-1]
		var badge string
		icon, badge, _, _ = channelStatusRowMeta(context.ch, pm, p)
		name := pm.SenderName
		if member, ok := context.ch.MemberByID(pm.SenderID); ok {
			name = member.Label()
		} else if name == "" {
			name = pm.SenderHandle
		}
		display = badge
		if name != "" {
			display = name + " · " + display
		}
		if channelStatusNeedsAttention(pm) {
			_, _, _, ink = channelStatusRowMeta(context.ch, pm, p)
		}
		tip = strings.TrimSpace(pm.Text)
		if len(posts) > 1 {
			display += fmt.Sprintf(t(" · %d 条", " · %d records"), len(posts))
			tip = fmt.Sprintf(t("点击查看 %d 条协作记录", "View %d collaboration records"), len(posts))
		}
		label = display
	}
	btn := ui.ButtonBase().Key(fmt.Sprintf("ch-posts-btn:%d", msgID)).Label(label).Tooltip(tip).Style(style.MaxWidth(style.Percent(100)), style.MinWidth(0))
	hasStatus := slices.ContainsFunc(posts, isChannelCollabStatus)
	if chip && !context.standalone && !hasStatus {
		btn.Style(style.Height(24), style.Padding(0, 8), style.Radius(7))
		if active {
			btn.Style(style.Background(hexaAlpha(p.Brand, 0.14)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.36)))
		} else {
			btn.Style(style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline))
			btn.Style(style.Hover(style.Background(p.Hover)))
		}
	} else {
		btn.Style(style.Height(24), style.Padding(0, 6), style.Radius(6))
		if active {
			btn.Style(style.Background(hexaAlpha(p.Brand, 0.10)))
		} else {
			btn.Style(style.Hover(style.Background(p.Hover)))
		}
	}
	btn.Children(func() {
		ui.Row().Style(style.Gap(5), style.Align(style.Center), style.MinWidth(0)).Children(func() {
			if svg := Chrome(icon); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(ink), style.NoShrink(true))
			}
			ui.Text(display).Style(style.FontSize(metaFont), style.FontWeight(400), style.TextColor(ink), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
			if context.standalone {
				if svg := Chrome("chevron-right"); svg != nil {
					ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Faint))
				}
				// A decision or blocking issue still needs to be discoverable
				// without opening the audit panel.
				if channelStatusNeedsAttention(posts[0]) {
					ui.Text(strings.TrimSpace(posts[0].Text)).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.MinWidth(0), style.MaxLines(1), style.Ellipsis("…"))
				}
			}
		})
	})
	btn.OnClick(func() {
		if st.postPopMsgID == msgID {
			st.postPopMsgID = 0
		} else {
			st.filePopMsgID = 0
			st.postPopMsgID = msgID
		}
	})
	if active {
		a.channelFoldedPostsPopover(btn, msgID, posts, context)
	}
}

func (a *App) channelFoldedPostsPopover(anchor ui.Element, msgID int64, posts []channels.Message, context channelPostContext) {
	c := ui.Current()
	st := a.channels
	p := a.palette
	open := ui.NewSignal(true)
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Key(fmt.Sprintf("ch-posts-pop:%d", msgID))
		panel.Style(style.Width(channelPopoverWidth(420)), style.Padding(12, 14), floatingPanel(p), style.Overflow(style.Clip))
		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(t("协作记录", "Collaboration records")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Row().Style(style.Height(20), style.Padding(0, 6), style.Radius(10), style.Background(hexaAlpha(p.Brand, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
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
			ui.ScrollView().TrackScroll(a.scrollState(fmt.Sprintf("ch-posts-scroll:%d", msgID))).Key(fmt.Sprintf("ch-posts-scroll:%d", msgID)).Style(style.Width(style.Fill), style.MaxHeight(320)).Children(func() {
				a.highlightChannelText(ui.Column().Style(style.Width(style.Fill), style.Gap(6)), msgID).Children(func() {
					for i, item := range posts {
						pm := item
						ui.Column().Key(fmt.Sprintf("ch-post-item:%d:%d", msgID, pm.ID)).Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Gap(5), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Textf("#%d · %s", pm.ID, pm.CreatedAt.Format("15:04:05")).Style(style.Font(homeMonoFont), style.FontSize(badgeFont), style.TextColor(p.Muted))
								if isChannelCollabStatus(pm) {
									_, badge, _, tint := channelStatusRowMeta(context.ch, pm, p)
									ui.Text(badge).Style(style.FontSize(badgeFont), style.TextColor(tint))
								}
								ui.Spacer()
								if context.topic != "" && channelStatusNeedsAttention(pm) {
									a.workGhostAction(fmt.Sprintf("st-cite:%d", pm.ID), "", t("引用", "Cite"), "", false, func() {
										draft := a.channels.draftPtr(context.topic)
										*draft += fmt.Sprintf(" #%d ", pm.ID)
										a.channels.refocus = true
										open.Set(false)
									})
								}
								cp := ui.ButtonBase().Key(fmt.Sprintf("ch-post-cp:%d:%d", msgID, i)).Style(style.Width(20), style.Height(20), style.Radius(5), style.Justify(style.Center), style.Align(style.Center)).Label(t("复制", "Copy")).Tooltip(t("复制此条", "Copy post"))
								cp.Style(style.Hover(style.Background(p.Hover)))
								cp.Children(func() {
									if svg := Chrome("copy"); svg != nil {
										ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
									}
								})
								cp.OnClick(func() {
									c.WriteClipboard(pm.Text)
									c.AddToast(ui.Toast{ID: "channel-copy-post", Title: t("内容已复制", "Copied"), Type: "success"})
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

func (a *App) channelDeliverablesStrip(ch channels.Channel, top channels.Topic, msg channels.Message, files []channels.Message, posts []channels.Message, hlSlots *channelFindHighlightSlots, standalone ...bool) {
	st := a.channels
	p := a.palette
	byMsg := map[int64]channels.Artifact{}
	if len(files) > 0 {
		for _, art := range a.channelGW().RenderArtifacts(top.ID) {
			byMsg[art.Message] = art
		}
	}
	visualThumbnails := a.channelArtifactThumbnails(ch.ID, top.ID, files, byMsg)
	config := channelFileFoldConfig{standalone: len(standalone) > 0 && standalone[0]}
	for _, shown := range visualThumbnails {
		if shown {
			config.visible++
		}
	}
	a.highlightChannelElWithSlots(ui.Row().Style(style.Width(style.Fill), style.Padding(8, 12, 9, 14), style.Gap(6), style.Wrap(true), style.Align(style.Center)), hlSlots, 50).Children(func() {
		if len(files) > 0 {
			nonvisual := make([]channels.Message, 0, 3)
			var archive *channels.Message
			for _, fm := range files {
				if visualThumbnails[fm.ID] {
					continue
				}
				if len(nonvisual) < 2 {
					nonvisual = append(nonvisual, fm)
					continue
				}
				// A common design delivery contains the HTML and visual
				// previews plus a ZIP of all sources. Keep that download
				// entry one click away instead of hiding it behind +N.
				if art, ok := byMsg[fm.ID]; ok && strings.HasSuffix(strings.ToLower(art.Name), ".zip") && archive == nil {
					copy := fm
					archive = &copy
				}
			}
			if archive != nil {
				nonvisual = append(nonvisual, *archive)
			}
			for _, fm := range nonvisual {
				config.visible++
				art, hasArt := byMsg[fm.ID]
				dotColor := p.Brand
				name := strings.TrimSpace(fm.Text)
				if hasArt {
					name = art.Name
					if art.Kind == "patch" {
						dotColor = p.Amber
					}
				}
				if fm.WorkAction == "change_publish" {
					dotColor = p.Amber
				}
				if name == "" {
					name = fmt.Sprintf("#%d", fm.ID)
				}
				chip := ui.ButtonBase().Key(fmt.Sprintf("ch-deliv:%d:%d", msg.ID, fm.ID)).
					Style(style.Height(24), style.Padding(0, 8), style.MaxWidth(190), style.Radius(7), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).
					Label(name).Tooltip(t("点击预览：", "Click to preview: ") + name)
				chip.Style(style.Hover(style.Background(p.Hover), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.34))))
				chip.Children(func() {
					ui.Row().Style(style.Gap(5), style.Align(style.Center), style.MinWidth(0)).Children(func() {
						ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.NoShrink(true), style.Background(dotColor))
						ui.Text(name).Style(style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Ink), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
					})
				})
				chip.OnClick(func() {
					st.filePopMsgID = 0
					a.previewChannelRecord(top.ID, fm.ID)
				})
			}
			a.channelMessageFoldedFiles(top, msg.ID, files, true, config)
		}
		if len(posts) > 0 {
			a.channelMessageFoldedPosts(msg.ID, posts, true, channelPostContext{ch: ch, topic: top.ID})
		}
		if len(msg.Mentions) > 0 {
			ui.Spacer()
			ui.Text("→").Style(style.FontSize(metaFont), style.TextColor(p.Muted))
			for _, h := range msg.Mentions {
				ui.Text("@"+channelMemberLabel(ch, h)).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Brand))
			}
		}
	})
}

type channelFileFoldConfig struct {
	standalone bool
	visible    int
}

func (a *App) channelMessageFoldedFiles(top channels.Topic, msgID int64, files []channels.Message, chip bool, options ...channelFileFoldConfig) {
	config := channelFileFoldConfig{visible: 2}
	if len(options) > 0 {
		config = options[0]
	}
	channelRegion(a, func() bool {
		return a.channels.filePopMsgID == msgID
	}, func() { a.channelFoldedFilesButton(top, msgID, files, chip, config) })
}

func (a *App) channelFoldedFilesButton(top channels.Topic, msgID int64, files []channels.Message, chip bool, config channelFileFoldConfig) {
	if len(files) == 0 {
		return
	}
	st := a.channels
	p := a.palette
	active := st.filePopMsgID == msgID
	label := fmt.Sprintf(t("共享文件 %d", "Shared files %d"), len(files))
	tip := fmt.Sprintf(t("本轮共上传 %d 个共享文件，点击查看详情", "%d shared file(s) published in this turn — click to inspect"), len(files))
	if config.standalone {
		tip = fmt.Sprintf(t("%d 个独立共享文件，点击查看详情", "%d independently shared files — click to inspect"), len(files))
	}
	hidden := max(0, len(files)-config.visible)
	btn := ui.ButtonBase().Key(fmt.Sprintf("ch-files-btn:%d", msgID)).Label(label).Tooltip(tip)
	if chip {
		btn.Style(style.Height(24), style.Padding(0, 8), style.Radius(7))
		if hidden > 0 {
			if active {
				btn.Style(style.Background(hexaAlpha(p.Brand, 0.18)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.40)))
			} else {
				btn.Style(style.Background(hexaAlpha(p.Brand, 0.10)), style.BorderWidth(1), style.BorderColor(style.Transparent))
				btn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.16))))
			}
		} else {
			if active {
				btn.Style(style.Background(hexaAlpha(p.Brand, 0.14)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.36)))
			} else {
				btn.Style(style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline))
				btn.Style(style.Hover(style.Background(p.Hover)))
			}
		}
	} else {
		// Scheme C (minimal): borderless quiet text entry inside card footer.
		btn.Style(style.Height(24), style.Padding(0, 6), style.Radius(6))
		if active {
			btn.Style(style.Background(hexaAlpha(p.Brand, 0.10)))
		} else {
			btn.Style(style.Hover(style.Background(p.Hover)))
		}
	}
	btn.Children(func() {
		ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
			if chip {
				if hidden > 0 {
					ui.Textf("+%d", hidden).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.Brand), style.SingleLine(true))
				} else {
					ui.Text(t("详情", "Details")).Style(style.FontSize(11), style.FontWeight(500), style.TextColor(p.Muted), style.SingleLine(true))
				}
				return
			}
			if svg := Chrome("folder"); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Brand), style.NoShrink(true))
			}
			ui.Text(fmt.Sprintf(t("%d 个共享文件", "%d files"), len(files))).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Muted), style.SingleLine(true))
		})
	})
	btn.OnClick(func() {
		if st.filePopMsgID == msgID {
			st.filePopMsgID = 0
		} else {
			st.postPopMsgID = 0
			st.filePopMsgID = msgID
		}
	})
	if active {
		a.channelFoldedFilesPopover(btn, top, msgID, files, config.standalone)
	}
}

func (a *App) channelFoldedFilesPopover(anchor ui.Element, top channels.Topic, msgID int64, files []channels.Message, standalone bool) {
	st := a.channels
	p := a.palette
	byMsg := map[int64]channels.Artifact{}
	for _, art := range a.channelGW().RenderArtifacts(top.ID) {
		byMsg[art.Message] = art
	}
	open := ui.NewSignal(true)
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		panel.Key(fmt.Sprintf("ch-files-pop:%d", msgID))
		caption := t("本轮共享文件", "Shared files in this turn")
		label := t("本轮共享文件弹窗", "Turn shared files popover")
		if standalone {
			caption = t("共享文件详情", "Shared file details")
			label = t("共享文件详情弹窗", "Shared file details popover")
		}
		panel.Label(label)
		panel.Style(style.Width(channelPopoverWidth(460)), style.Padding(12, 14), floatingPanel(p), style.Overflow(style.Clip))
		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(caption).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Row().Style(style.Height(20), style.Padding(0, 6), style.Radius(10), style.Background(hexaAlpha(p.Brand, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Textf(t("%d 个", "%d"), len(files)).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Brand))
				})
				ui.Spacer()
				a.workGhostAction(fmt.Sprintf("ch-files-tab:%d", msgID), "folder", t("成果中心", "Deliverables"), t("在右侧打开阶段成果", "Open stage deliverables"), false, func() {
					st.filePopMsgID = 0
					open.Set(false)
					a.dockCollapsed = false
					st.dock.topicID = top.ID
					st.dock.workOpen = false
					if ch, _, ok := a.activeTopic(); ok {
						a.toggleDeliverables(ch, top, true)
					}
				})
				closeBtn := ui.ButtonBase().Key(fmt.Sprintf("ch-files-close:%d", msgID)).Style(style.Width(20), style.Height(20), style.Radius(6), style.Justify(style.Center), style.Align(style.Center)).Label(t("关闭", "Close"))
				closeBtn.Style(style.Hover(style.Background(p.Hover)))
				closeBtn.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
					}
				})
				closeBtn.OnClick(func() {
					st.filePopMsgID = 0
					open.Set(false)
				})
			})
			ui.ScrollView().TrackScroll(a.scrollState(fmt.Sprintf("ch-files-scroll:%d", msgID))).Key(fmt.Sprintf("ch-files-scroll:%d", msgID)).Style(style.Width(style.Fill), style.MaxHeight(340)).Children(func() {
				a.highlightChannelText(ui.Column().Style(style.Width(style.Fill), style.Gap(6)), msgID).Children(func() {
					for i, item := range files {
						fm := item
						art, hasArt := byMsg[fm.ID]
						badge := t("共享文件", "Shared file")
						tint := p.Brand
						if fm.WorkAction == "change_publish" || (hasArt && art.Kind == "patch") {
							badge = t("共享补丁", "Shared patch")
							tint = p.Amber
						}
						ui.Column().Key(fmt.Sprintf("ch-file-item:%d:%d", msgID, fm.ID)).Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Gap(5), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
								a.workKindBadge(badge, tint)
								ui.Textf("#%d · %s", fm.ID, fm.CreatedAt.Format("15:04:05")).Style(style.Font(homeMonoFont), style.FontSize(badgeFont), style.TextColor(p.Muted), style.NoShrink(true))
								ui.Spacer()

								a.workGhostAction(fmt.Sprintf("ch-file-prev:%d:%d", msgID, i), "expand", t("预览", "Preview"), fm.Text, true, func() {
									st.filePopMsgID = 0
									open.Set(false)
									a.previewChannelRecord(top.ID, fm.ID)
								})
								a.workGhostAction(fmt.Sprintf("ch-file-origin:%d:%d", msgID, i), "link", t("定位", "Locate"), t("定位原始发布消息", "Locate original publication"), false, func() {
									st.filePopMsgID = 0
									open.Set(false)
									a.jumpToChannelMessage(top.ID, fm.ID)
								})
								if hasArt {
									a.workGhostAction(fmt.Sprintf("ch-file-save:%d:%d", msgID, i), "save", t("另存为", "Save as"), art.Name, false, func() {
										a.saveTopicArtifact(top.ID, art)
									})
									ref := fmt.Sprintf("E%d v%d", art.ID, art.Version)
									a.workGhostAction(fmt.Sprintf("ch-file-cite:%d:%d", msgID, i), "", t("引用", "Cite"), "", false, func() {
										st.filePopMsgID = 0
										open.Set(false)
										draft := st.draftPtr(top.ID)
										*draft += fmt.Sprintf(" #%d (%s) ", fm.ID, ref)
										st.refocus = true
									})
								} else {
									a.workGhostAction(fmt.Sprintf("ch-file-cite:%d:%d", msgID, i), "", t("引用", "Cite"), "", false, func() {
										st.filePopMsgID = 0
										open.Set(false)
										draft := st.draftPtr(top.ID)
										*draft += fmt.Sprintf(" #%d ", fm.ID)
										st.refocus = true
									})
								}
							})
							if hasArt {
								meta := fmt.Sprintf("%s · E%d v%d · %s", art.Name, art.ID, art.Version, formatArtifactSize(art.Size))
								ui.Text(meta).Style(style.FontSize(12), style.FontWeight(500), style.TextColor(p.Ink), style.Width(style.Fill), style.SingleLine(true), style.Ellipsis("…")).Tooltip(meta)
								desc := strings.TrimSpace(art.Description)
								if desc == "" {
									desc = strings.TrimSpace(fm.Text)
								}
								if desc != "" {
									ui.Text(desc).Style(style.FontSize(11), style.TextColor(p.Muted), style.Width(style.Fill), style.MaxLines(2), style.Ellipsis("…")).Tooltip(desc)
								}
							} else if txt := strings.TrimSpace(fm.Text); txt != "" {
								ui.Text(txt).Style(style.FontSize(11.5), style.TextColor(p.Ink), style.Width(style.Fill), style.MaxLines(3), style.Ellipsis("…")).Tooltip(txt)
							}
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
		st.filePopMsgID = 0
	})
}
func (st *channelsState) cachedMessageMarkdown(ch channels.Channel, memberSig string, msg channels.Message) (string, string) {
	if st == nil {
		clean := stripChannelTopicTags(msg.Text)
		return clean, channelMentionMarkdown(ch, clean)
	}
	if st.msgRenderCache == nil {
		st.msgRenderCache = map[int64]channelRenderedMsg{}
	}
	if ent, ok := st.msgRenderCache[msg.ID]; ok && ent.rawText == msg.Text && ent.hasMarkdown && ent.memberSig == memberSig {
		return ent.cleanText, ent.markdownSrc
	}
	if len(st.msgRenderCache) > 2000 {
		clear(st.msgRenderCache)
	}
	clean := stripChannelTopicTags(msg.Text)
	src := ""
	if strings.TrimSpace(clean) != "" {
		src = channelMentionMarkdown(ch, clean)
	}
	st.msgRenderCache[msg.ID] = channelRenderedMsg{
		rawText:     msg.Text,
		memberSig:   memberSig,
		cleanText:   clean,
		markdownSrc: src,
		hasMarkdown: true,
	}
	return clean, src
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
			panel.Style(style.Width(channelPopoverWidth(460)), style.Padding(5), floatingPanel(p), style.Overflow(style.Clip))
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

	wrap := ui.Column().Key("ch-composer-wrap:"+top.ID).Style(style.Width(style.Fill), style.MaxWidth(channelReadingWidth+32), style.AlignSelf(style.Center), style.Padding(8, 16, 14, 16), style.Gap(6))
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
			if enabledCount > 0 && !curCh.IsDM() && (len(st.draftMentions[curTop.ID]) > 0 || a.channelTopicRunningCount(curCh.ID, curTop.ID) > 0 || settingsBool(a.settingsValues, false, "ui", "quickMentions")) {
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

		composerFill := hex(0xF1F1EF)
		if p.Dark {
			composerFill = hex(0x30302F)
		}
		card := ui.Column().Key("ch-composer-card:"+top.ID).Style(style.Width(style.Fill), style.Padding(14, 17, 11, 17), style.Radius(25), style.Gap(8), style.Background(composerFill), style.BorderWidth(1), style.BorderColor(style.Transparent))
		dragging := ui.NewSignal(false)
		card.OnFileDragOver(dragging.Set)
		card.Style(style.BorderColor(func() style.Color {
			if dragging.Get() {
				return p.Brand
			}
			return style.Transparent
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
					return t("输入消息，@ 提及成员", "Message, @ to mention members")
				})).Key("ch-draft:"+top.ID).
				Style(style.FontSize(15), style.LineHeight(1.55), style.Width(style.Fill), style.PlaceholderColor(p.Muted), style.Background(style.Transparent), style.BorderWidth(0))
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
					if len(st.draftImages[curTop.ID]) == 0 && k.Mods == ui.Cmd && k.Key == ui.KeyEnter && a.channelQuickApproveActive("allow_once") {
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
				if send, now := a.chatSendKey(k); send {
					a.sendChannelDraftWithMode(curCh.ID, curTop.ID, now)
					return true
				}
				return false
			})

			channelRegion(a, func() string {
				_, curTop := latest()
				return fmt.Sprintf("%s\x00%d\x00%s\x00%s\x00%t", *draftPtr, len(st.draftImages[top.ID]), curTop.ExecMode, strings.Join(st.draftMentions[top.ID], ","), st.sendPending[curTop.ID] != nil)
			}, func() {
				curCh, curTop := latest()
				curSelected := a.cleanDraftMentions(curCh, curTop.ID)
				width := composerWidth()
				ui.Row().Key("ch-composer-foot:"+curTop.ID).Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					body := channelDraftBody(curCh, *draftPtr)
					if _, retired, _ := channels.ParseSideCommand(body); retired {
						ui.Text(t("旧查询命令已下线 · 查看任务或成果中心", "Legacy query command retired · see tasks or deliverables")).Style(style.Grow(1), style.FontSize(metaFont), style.TextColor(p.Muted))
						return
					}
					sending := st.sendPending[curTop.ID] != nil
					canSend := !sending && (body != "" || len(st.draftImages[curTop.ID]) > 0)
					busy := 0
					if canSend {
						for _, target := range a.channelDraftTargets(curCh, *draftPtr, curSelected) {
							rt := a.channelMemberRuntime(curCh.ID, curTop.ID, target.ID)
							if isChannelStateActive(rt.State) {
								busy++
							}
						}
					}
					hint := a.chatSendHint(width < 390)
					if busy > 0 && a.modifierToSend() {
						hint = t("⌘ / Ctrl + Enter 加入等待队列", "⌘ / Ctrl + Enter to queue")
					} else if busy > 0 {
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
						if width >= 490 {
							ui.Text(a.chatSendHint(true)).Style(style.FontSize(11), style.TextColor(p.Muted))
						}
					}
					if sending {
						ui.Spinner().Style(style.FontSize(14), style.TextColor(p.Brand))
						ui.Text(t("发送中…", "Sending…")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
						return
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
						panelPrimaryButton(t("等待发送", "Wait")).Style(style.Height(toolButtonSize), style.FontSize(actionFont), style.Radius(14)).Tooltip(hint).OnClick(func() { a.sendChannelDraftWithMode(curCh.ID, curTop.ID, false) })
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
					sendBtn := ui.ButtonBase().Key("ch-send:"+curTop.ID).Label(sendLabel).Tooltip(sendLabel+" · "+hint).Disabled(!canSend).Style(style.Width(32), style.Height(32), style.Radius(16), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Background(bg))
					sendBtn.Children(func() {
						icon := "arrow-up-send"
						if busy > 0 {
							icon = "arrow-up"
						}
						ui.Icon(Chrome(icon)).Style(style.Width(17), style.Height(17), style.TextColor(p.primaryInk()))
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
	a.channels.refocus = topicID == st.activeTopicID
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
	a.channels.refocus = topicID == a.channels.activeTopicID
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

func appendMention(draft, mention string) string {
	mention = strings.TrimSpace(mention)
	if mention == "" || mention == "@" {
		return draft
	}
	if !strings.HasPrefix(mention, "@") {
		mention = "@" + channels.NormalizeHandle(mention)
	}
	token := mention + " "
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
	if st == nil {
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

func (a *App) saveChannelQuickUpdate(ch channels.Channel) {
	if !a.channelStoreReady() {
		return
	}
	if _, err := a.channelGW().UpdateChannel(ch); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(ch.ID, a.channels.activeTopicID)
}

func (a *App) saveTopicQuickUpdate(top channels.Topic) {
	if !a.channelStoreReady() {
		return
	}
	if _, err := a.channelGW().UpdateTopic(top, false); err != nil {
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
	case channels.MemberNeedsInput, channels.MemberQuota:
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
	case channels.MemberQuota:
		return t("额度不足", "Quota exhausted"), p.Amber
	case channels.MemberError:
		return t("异常", "Error"), p.Red
	default:
		return t("空闲", "Idle"), p.Faint
	}
}

func (a *App) deleteChannelMember(channelID, memberID string) {
	st := a.channels
	if !a.channelStoreReady() || st == nil {
		return
	}
	if _, err := a.channelGW().DeleteMember(channelID, memberID); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(channelID, st.activeTopicID)
}

var _ = time.Now

func (a *App) channelInputSending(item channelPendingApproval, requestID int64, question bool) bool {
	st := a.channels
	st.sessMu.Lock()
	defer st.sessMu.Unlock()
	s := st.sessions[channels.SessionKey(item.ChannelID, item.TopicID, item.MemberID)]
	if s == nil {
		return true
	}
	if question {
		return s.elicit == nil || s.elicit.ID != requestID || s.elicitSending == requestID
	}
	return s.request == nil || s.request.ID != requestID || s.requestSending == requestID
}

func (a *App) channelPermissionActions(item channelPendingApproval) {
	if item.Request == nil {
		return
	}
	req := item.Request
	p := a.palette
	ui.Text(agentApprovalSummary(req.Request)).Style(style.Width(style.Fill), style.FontSize(channelReadingFont), style.TextColor(p.Ink), style.MaxLines(4))
	ui.Row().Style(style.Width(style.Fill), style.Gap(7), style.Wrap(true), style.Align(style.Center)).Children(func() {
		opts := req.Request.Options
		if len(opts) == 0 {
			// Missing provider choices are not authorization to invent one.
			ui.Text(t("未收到可用权限选项", "No permission choices were supplied")).Style(style.TextColor(p.Muted), style.FontSize(actionFont))
			opts = []acp.PermissionOption{{Name: t("取消", "Cancel"), Kind: "reject_once"}}
		}
		for _, opt := range opts {
			label := permissionOptionLabel(opt)
			var btn ui.Element
			// Only an explicit one-time allow gets primary styling. The
			// persistent authorization choice must stay secondary.
			if opt.Kind == "allow_once" {
				btn = panelPrimaryButton(label)
			} else {
				btn = ui.Button(label)
			}
			btn.Style(style.Height(30), style.FontSize(actionFont)).Disabled(a.channelInputSending(item, req.ID, false)).OnClick(func() {
				a.channelApproveRequest(item.ChannelID, item.TopicID, item.MemberID, req.ID, opt.OptionID)
			})
		}
	})
}

func channelInputReceiptStatus(tool channels.ToolSummary, live bool) (string, bool) {
	switch tool.Status {
	case "allow_once":
		return t("已允许一次", "Allowed once"), true
	case "allow_always":
		return t("已允许后续操作", "Always allowed"), true
	case "reject_once":
		return t("已拒绝", "Rejected"), false
	case "reject_always":
		return t("已拒绝后续操作", "Always rejected"), false
	case "answered":
		return t("已提交回答", "Answered"), true
	case "selected":
		return t("已选择选项", "Option selected"), true
	case "decline":
		return t("已跳过", "Declined"), false
	case "cancel", "cancelled":
		return t("已取消或过期", "Cancelled or expired"), false
	case "closed":
		return t("已结束 · 未记录结果", "Closed · outcome unavailable"), false
	case "pending":
		if live {
			return t("等待处理", "Awaiting input"), false
		}
	}
	return t("未记录处理结果", "Outcome unavailable"), false
}

func (a *App) channelPendingForReceipt(msg channels.Message, tool channels.ToolSummary) (channelPendingApproval, bool) {
	if msg.Status != channels.MessageStreaming || tool.Status != "pending" {
		return channelPendingApproval{}, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(tool.CallID, "channel-input:"), 10, 64)
	if err != nil || id <= 0 {
		return channelPendingApproval{}, false
	}
	for _, it := range a.channelApprovalsForTopic(msg.ChannelID, msg.TopicID) {
		if it.MemberID != msg.SenderID {
			continue
		}
		if tool.Kind == "channel_question" && it.Elicit != nil && it.Elicit.ID == id {
			return it, true
		}
		if tool.Kind == "channel_permission" && it.Request != nil && it.Request.ID == id {
			return it, true
		}
	}
	return channelPendingApproval{}, false
}

// The bottom fallback is kept when the request's actual message is not fully
// visible (including older history and side thread panes).
func (a *App) channelPendingInlineVisible(it channelPendingApproval, requestID int64) bool {
	st := a.channels
	v := st.timelineViewport
	if v == nil || v.list == nil || v.topicID != it.TopicID {
		return false
	}
	callID := fmt.Sprintf("channel-input:%d", requestID)
	for _, msg := range st.timelineMessages(it.TopicID) {
		if msg.SenderID != it.MemberID || msg.Status != channels.MessageStreaming {
			continue
		}
		if !slices.ContainsFunc(msg.Tools, func(tool channels.ToolSummary) bool {
			return channels.IsChannelInputTool(tool) && tool.CallID == callID && tool.Status == "pending"
		}) {
			continue
		}
		el, ok := v.rows[msg.ID]
		if !ok {
			return false
		}
		r, view := el.Bounds(), v.list.Bounds()
		return r.H > 0 && r.Y >= view.Y && r.Y+r.H <= view.Y+view.H
	}
	return false
}

func (a *App) channelInputReceiptCards(msg channels.Message) {
	p := a.palette
	for _, tool := range msg.Tools {
		if !channels.IsChannelInputTool(tool) {
			continue
		}
		question := tool.Kind == "channel_question"
		title := t("权限请求", "Permission request")
		icon := "lock"
		if question {
			title = t("提问", "Question")
			icon = "message-circle"
		}
		status, positive := channelInputReceiptStatus(tool, msg.Status == channels.MessageStreaming)
		ink := p.Muted
		if positive {
			ink = p.Brand
		}
		ui.Column().Key(fmt.Sprintf("ch-input-receipt:%d:%s", msg.ID, tool.CallID)).Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(7), style.Radius(10), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.Hairline)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
				if svg := Chrome(icon); svg != nil {
					ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Muted))
				}
				ui.Text(title).Style(style.FontSize(actionFont), style.FontWeight(550), style.TextColor(p.Muted))
				ui.Spacer()
				ui.Text(status).Style(style.FontSize(actionFont), style.TextColor(ink))
			})
			stableChannelRegion(a, func() string {
				it, ok := a.channelPendingForReceipt(msg, tool)
				if !ok {
					return ""
				}
				id, _ := strconv.ParseInt(strings.TrimPrefix(tool.CallID, "channel-input:"), 10, 64)
				return fmt.Sprintf("%d:%t", id, a.channelInputSending(it, id, question))
			}, func() {
				if it, ok := a.channelPendingForReceipt(msg, tool); ok {
					if question {
						a.channelQuestionActions(it)
					} else {
						a.channelPermissionActions(it)
					}
					return
				}
				if tool.Name != "" && tool.Name != tool.Kind {
					ui.Text(tool.Name).Style(style.Width(style.Fill), style.FontSize(channelReadingFont), style.TextColor(p.Ink), style.MaxLines(5))
				}
				if tool.Output != "" && tool.Status == "answered" {
					ui.Text(t("选择：", "Selected: ")+tool.Output).Style(style.FontSize(actionFont), style.TextColor(p.Brand))
				}
			})
		})
	}
}
