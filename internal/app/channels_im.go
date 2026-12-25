package app

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func (a *App) channelGroupViewTab(channelID string) string {
	if a.channels == nil || a.channels.groupViewTab == nil {
		return "main"
	}
	if v := a.channels.groupViewTab[channelID]; v == "topics" {
		return "topics"
	}
	return "main"
}

func (a *App) setChannelGroupViewTab(channelID, tab string) {
	if a.channels == nil || channelID == "" {
		return
	}
	if a.channels.groupViewTab == nil {
		a.channels.groupViewTab = map[string]string{}
	}
	if tab != "topics" {
		tab = "main"
	}
	a.channels.groupViewTab[channelID] = tab
	if tab == "main" {
		a.channels.draftTopicChannelID = ""
	}
	a.channels.revision++
	a.notifyChannelsUI()
	a.syncChannelTimeline()
}

func (a *App) openOrCreateMessageThread(ch channels.Channel, msg channels.Message) {
	if a.channels == nil || a.channels.store == nil || ch.IsDM() || msg.ID <= 0 {
		return
	}
	top, err := a.channels.store.FindOrCreateMessageThread(ch.ID, msg)
	if err != nil {
		a.err = err.Error()
		return
	}
	a.openThreadDrawer(ch.ID, top.ID)
}

func (a *App) openThreadDrawer(channelID, topicID string) {
	st := a.channels
	if st == nil || channelID == "" || topicID == "" {
		return
	}
	st.activeID = channelID
	st.threadTopicID = topicID
	st.dock.workOpen = false
	st.dock.memberID = ""
	a.dockCollapsed = false
	a.refreshChannelsCache(channelID, topicID)
}

func (a *App) closeThreadDrawer() {
	if a.channels == nil {
		return
	}
	a.channels.threadTopicID = ""
	a.channels.revision++
	a.notifyChannelsUI()
}

func (a *App) expandThreadDrawerToMain() {
	if a.channels == nil || a.channels.threadTopicID == "" {
		return
	}
	chID := a.channels.activeID
	topID := a.channels.threadTopicID
	a.channels.threadTopicID = ""
	a.selectTopic(chID, topID)
}

func (a *App) openOrCreateDMWithProfile(prof channels.MemberProfile) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	ch, err := st.store.FindOrCreateDMByProfile(prof)
	if err != nil {
		st.dmCreateErr = err.Error()
		a.notifyChannelsUI()
		return
	}
	st.profilesModalOpen = false
	st.dmCreateErr = ""
	st.activeID = ch.ID
	st.threadTopicID = ""
	if main, ok := ch.MainTopic(); ok {
		st.activeTopicID = main.ID
		if st.activeTopicByChannel == nil {
			st.activeTopicByChannel = map[string]string{}
		}
		st.activeTopicByChannel[ch.ID] = main.ID
	}
	a.refreshChannelsCache(ch.ID, st.activeTopicID)
}

func (a *App) openOrCreateDMFromMember(m channels.Member) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	ch, err := st.store.CreateDMChannel(m, m.ProfileID)
	if err != nil {
		st.dmCreateErr = err.Error()
		a.err = err.Error()
		a.notifyChannelsUI()
		return
	}
	st.profilesModalOpen = false
	st.dmCreateErr = ""
	st.activeID = ch.ID
	st.threadTopicID = ""
	if main, ok := ch.MainTopic(); ok {
		st.activeTopicID = main.ID
		if st.activeTopicByChannel == nil {
			st.activeTopicByChannel = map[string]string{}
		}
		st.activeTopicByChannel[ch.ID] = main.ID
	}
	a.refreshChannelsCache(ch.ID, st.activeTopicID)
}

func (a *App) openProfilesDMModal() {
	a.ensureChannelsLoaded()
	st := a.channels
	st.profilesModalOpen = true
	st.profilesModalQuery = ""
	st.dmCreateErr = ""
	a.notifyChannelsUI()
}

type botDirectoryEntry struct {
	key        string
	name       string
	avatar     string
	agentKind  string
	remote     string
	workDir    string
	role       string
	hasProfile bool
	profile    channels.MemberProfile
	member     channels.Member
	hasDM      bool
}

func (a *App) collectBotDirectoryEntries() []botDirectoryEntry {
	st := a.channels
	if st == nil {
		return nil
	}
	var out []botDirectoryEntry
	seen := map[string]bool{}
	dmByProfile := map[string]bool{}
	dmBySig := map[string]bool{}
	sigOf := func(handle, agent, remote, workDir string) string {
		return strings.ToLower(strings.TrimSpace(channels.NormalizeHandle(handle)) + "|" + strings.TrimSpace(agent) + "|" + strings.TrimSpace(remote) + "|" + strings.TrimSpace(workDir))
	}
	for _, ch := range st.list {
		if !ch.IsDM() {
			continue
		}
		if ch.DMProfileID != "" {
			dmByProfile[ch.DMProfileID] = true
		}
		if m, ok := ch.DMMember(); ok {
			dmBySig[sigOf(m.Handle, m.AgentKind, m.Remote, m.WorkDir)] = true
		}
	}
	if st.store != nil {
		if profs, err := st.store.ListMemberProfiles(); err == nil {
			for _, prof := range profs {
				handle := channels.NormalizeHandle(prof.Name)
				sig := sigOf(handle, prof.AgentKind, prof.Remote, prof.WorkDir)
				key := "prof:" + prof.ID
				if seen[key] {
					continue
				}
				seen[key] = true
				seen[sig] = true
				out = append(out, botDirectoryEntry{
					key:        key,
					name:       prof.Name,
					avatar:     prof.Avatar,
					agentKind:  prof.AgentKind,
					remote:     prof.Remote,
					workDir:    prof.WorkDir,
					role:       prof.Role,
					hasProfile: true,
					profile:    prof,
					hasDM:      dmByProfile[prof.ID] || dmBySig[sig],
				})
			}
		}
	}
	for _, ch := range st.list {
		if ch.IsDM() {
			continue
		}
		for _, m := range ch.Members {
			if m.ProfileID != "" && seen["prof:"+m.ProfileID] {
				continue
			}
			sig := sigOf(m.Handle, m.AgentKind, m.Remote, m.WorkDir)
			if seen[sig] {
				continue
			}
			seen[sig] = true
			out = append(out, botDirectoryEntry{
				key:       "mem:" + m.ID,
				name:      m.Label(),
				avatar:    m.Avatar,
				agentKind: m.AgentKind,
				remote:    m.Remote,
				workDir:   m.WorkDir,
				role:      m.Role,
				member:    m,
				hasDM:     dmBySig[sig],
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].hasProfile != out[j].hasProfile {
			return out[i].hasProfile
		}
		return strings.ToLower(out[i].name) < strings.ToLower(out[j].name)
	})
	return out
}

func (a *App) channelBotDirectoryCount() int {
	return len(a.collectBotDirectoryEntries())
}

// channelTopicsListView renders the group's "话题 (N)" tab inside the center pane.
func (a *App) channelTopicsListView(ch channels.Channel) {
	st := a.channels
	p := a.palette
	chatBg := mixColor(p.Canvas, p.Surface, 0.42)
	if p.Dark {
		chatBg = p.Canvas
	}
	nonMain := ch.NonMainTopics()
	var openTopics, resolvedTopics []channels.Topic
	for _, top := range nonMain {
		if top.Status == channels.TopicResolved {
			resolvedTopics = append(resolvedTopics, top)
		} else {
			openTopics = append(openTopics, top)
		}
	}
	sums := st.threadSummaries[ch.ID]

	ui.ScrollView().Key("ch-topics-page:"+ch.ID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(chatBg), s.Padding(16, 22), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Textf(t("群话题 (%d)", "Topics (%d)"), len(nonMain)).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				ui.Text(t("每个话题拥有独立的 ACP 会话上下文，与群主消息互不干扰。", "Each topic has an isolated ACP session context separate from the main group feed.")).
					Style(s.FontSize(11.5), s.TextColor(p.Muted))
			})
			ui.PrimaryButton(t("+ 新话题", "+ New topic")).Style(s.FontSize(11.5)).OnClick(func() {
				a.setChannelGroupViewTab(ch.ID, "main")
				a.startNewTopicDraft(ch.ID)
			})
		})

		if len(nonMain) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Padding(44, 16), s.Gap(8), s.Align(s.Center), s.Radius(12), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				if svg := Chrome("channels"); svg != nil {
					ui.Icon(svg).Style(s.Width(26), s.Height(26), s.TextColor(p.DrawerFaint))
				}
				ui.Text(t("还没有独立话题", "No topics yet")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink))
				ui.Text(t("你可以在主群消息下点击「开启话题」，或点击右上角「+ 新话题」创建。", "Start a thread from any group message, or click + New topic above.")).
					Style(s.FontSize(11.5), s.TextColor(p.Muted), s.TextAlign(s.Center))
			})
			return
		}

		renderSection := func(title string, list []channels.Topic) {
			if len(list) == 0 {
				return
			}
			ui.Textf("%s (%d)", title, len(list)).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Muted), s.Padding(4, 2, 0, 2))
			for _, top := range list {
				tItem := top
				kindLabel, kindTint := topicKindMeta(tItem.Kind, p)
				isOpenDrawer := st.threadTopicID == tItem.ID
				cardBorder := p.Hairline
				if isOpenDrawer {
					cardBorder = p.Brand
				}
				card := ui.Row().Key("ch-topic-card:"+tItem.ID).Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(10), s.Radius(10), s.Align(s.Center), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(cardBorder))
				card.Style(s.Hover(s.Background(mixColor(p.Surface, p.Brand, 0.03))))
				card.Children(func() {
					a.imBadge(kindLabel, kindTint)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						ui.Text(tItem.Title).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							origin := t("独立话题", "Standalone topic")
							if tItem.ParentMsgID > 0 {
								origin = fmt.Sprintf(t("来自主群消息 #%d", "From group message #%d"), tItem.ParentMsgID)
							}
							ui.Text(origin).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
							if sum, ok := sums[tItem.ParentMsgID]; ok && tItem.ParentMsgID > 0 && sum.ReplyCount > 0 {
								ui.Textf(t("· %d 条回复", "· %d replies"), sum.ReplyCount).Style(s.FontSize(metaFont), s.TextColor(p.Brand))
							}
							if ts := relativeCompact(tItem.UpdatedAt); ts != "" {
								ui.Text("·").Style(s.FontSize(metaFont), s.TextColor(p.Muted))
								ui.Text(ts).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
							}
						})
					})
					openBtn := ui.ButtonBase().Key("ch-topic-drawer-open:"+tItem.ID).Style(s.Height(26), s.Padding(0, 10), s.Radius(6), s.Background(hexaAlpha(p.Brand, 0.10)), s.Align(s.Center)).Label(t("侧边打开", "Open in drawer"))
					openBtn.Style(s.Hover(s.Background(hexaAlpha(p.Brand, 0.18))))
					openBtn.Children(func() {
						ui.Text(t("侧边打开", "Drawer")).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.Brand))
					})
					openBtn.OnClick(func() {
						a.openThreadDrawer(ch.ID, tItem.ID)
					})
					fullBtn := ui.ButtonBase().Key("ch-topic-full-open:"+tItem.ID).Style(s.Height(26), s.Padding(0, 10), s.Radius(6), s.Background(p.Raised), s.Align(s.Center)).Label(t("主区打开", "Open full"))
					fullBtn.Style(s.Hover(s.Background(p.Hover)))
					fullBtn.Children(func() {
						ui.Text(t("主区打开", "Full")).Style(s.FontSize(11), s.TextColor(p.Ink))
					})
					fullBtn.OnClick(func() {
						a.selectTopic(ch.ID, tItem.ID)
					})
				})
				card.ContextMenu(func(m *ui.Menu) {
					m.Item(t("编辑话题", "Edit topic")).OnClick(func() {
						a.openEditTopicModal(tItem)
					})
					m.Item(t("飞书同步…", "Feishu sync…")).OnClick(func() {
						a.openFeishuTopicModal(ch.ID, tItem.ID)
					})
					m.Item(t("清空消息记录", "Clear messages")).OnClick(func() {
						a.channelClearTopic(ch.ID, tItem.ID)
					})
					m.Item(t("删除话题", "Delete topic")).Danger().OnClick(func() {
						st.confirmDeleteTopicID = tItem.ID
						st.confirmDeleteTopicTitle = tItem.Title
					})
				})
				card.OnClick(func() {
					a.openThreadDrawer(ch.ID, tItem.ID)
				})
			}
		}

		renderSection(t("进行中", "Open"), openTopics)
		renderSection(t("已完成", "Resolved"), resolvedTopics)
	})
}

func (a *App) imBadge(label string, tint s.Color) {
	ui.Row().Style(s.Height(badgeHeight), s.Padding(0, 6), s.Radius(5), s.Background(hexaAlpha(tint, 0.14)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(label).Style(s.FontSize(badgeFont), s.FontWeight(600), s.TextColor(tint), s.SingleLine(true))
	})
}

// channelProfilesDMModal lists reusable bot profiles and existing group bots so
// users can start or jump to a 1v1 DM in one click.
func (a *App) channelProfilesDMModal() {
	st := a.channels
	if st == nil {
		return
	}
	type modalKey struct {
		open  bool
		rev   uint64
		query string
		err   string
	}
	channelRegion(a, func() modalKey {
		return modalKey{
			open:  st.profilesModalOpen,
			rev:   st.revision,
			query: strings.TrimSpace(st.profilesModalQuery),
			err:   st.dmCreateErr,
		}
	}, func() {
		if !st.profilesModalOpen {
			return
		}
		p := a.palette
		entries := a.collectBotDirectoryEntries()
		query := strings.ToLower(strings.TrimSpace(st.profilesModalQuery))
		var filtered []botDirectoryEntry
		for _, e := range entries {
			if query == "" ||
				strings.Contains(strings.ToLower(e.name), query) ||
				strings.Contains(strings.ToLower(e.agentKind), query) ||
				strings.Contains(strings.ToLower(e.remote), query) ||
				strings.Contains(strings.ToLower(e.role), query) {
				filtered = append(filtered, e)
			}
		}

		ui.Box().Key("ch-profiles-dm-backdrop").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(hexaAlpha(hex(0x000000), 0.35)), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
			ui.Column().Key("ch-profiles-dm-modal").Style(s.Width(480), s.MaxWidth(s.Percent(92)), s.MaxHeight(540), s.Radius(12), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Edge), s.Padding(16), s.Gap(12)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(t("机器人档案 · 发起私聊", "Bot directory · Start DM")).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1))
					a.headerButton("x", t("关闭", "Close"), false, func() {
						st.profilesModalOpen = false
						st.dmCreateErr = ""
						a.notifyChannelsUI()
					})
				})
				ui.Text(t("选择任意机器人开启 1v1 私聊（免 @ 直聊，独立上下文），或管理全局机器人档案。", "Pick any bot to open a 1v1 DM (no @ needed, isolated context).")).
					Style(s.FontSize(11.5), s.TextColor(p.Muted))
				if st.dmCreateErr != "" {
					ui.Text(st.dmCreateErr).Style(s.FontSize(11.5), s.TextColor(p.Red))
				}
				searchIn := ui.TextInputBase(bindUI(&st.profilesModalQuery))
				searchIn.Placeholder(t("筛选机器人名称、引擎或主机…", "Filter by bot name, engine or host…")).
					Key("ch-profiles-dm-search").
					Style(s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.Radius(7), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Hairline), s.FontSize(12), s.TextColor(p.Ink), s.PlaceholderColor(p.Faint))
				ui.ScrollView().Style(s.Grow(1), s.MinHeight(120), s.MaxHeight(340), s.Width(s.Fill), s.Gap(6)).Children(func() {
					if len(filtered) == 0 {
						ui.Column().Style(s.Width(s.Fill), s.Padding(28, 12), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text(t("没有找到可用机器人。", "No bots found.")).Style(s.FontSize(12), s.TextColor(p.Muted))
							ui.Text(t("先在任意群聊中添加成员，或创建一个新群聊。", "Add a member in any group chat first.")).Style(s.FontSize(11), s.TextColor(p.Faint))
						})
						return
					}
					for _, e := range filtered {
						item := e
						loc := t("本地", "Local")
						if strings.TrimSpace(item.remote) != "" {
							loc = item.remote
						}
						engine := channelMemberEngine(channels.Member{AgentKind: item.agentKind})
						if engine == "" {
							engine = item.agentKind
						}
						ui.Row().Key("ch-bot-dir:"+item.key).Style(s.Width(s.Fill), s.Padding(9, 10), s.Radius(9), s.Gap(10), s.Align(s.Center), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
							a.botDirectoryAvatar(item, 32)
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Text(item.name).Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
									if item.hasProfile {
										a.imBadge(t("档案", "Profile"), p.Brand)
									}
									if item.hasDM {
										a.imBadge(t("已有私聊", "Active DM"), p.Green)
									}
								})
								meta := loc + " · " + engine
								if strings.TrimSpace(item.role) != "" {
									meta += " · " + item.role
								}
								ui.Text(meta).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
							})
							btnLabel := t("发私聊", "Message")
							if item.hasDM {
								btnLabel = t("打开私聊", "Open DM")
							}
							ui.PrimaryButton(btnLabel).Style(s.FontSize(11.5)).OnClick(func() {
								if item.hasProfile {
									a.openOrCreateDMWithProfile(item.profile)
								} else {
									a.openOrCreateDMFromMember(item.member)
								}
							})
						})
					}
				})
			})
		})
	})
}

func (a *App) botDirectoryAvatar(e botDirectoryEntry, size float32) {
	if a.drawMemberPortrait(e.avatar, size) {
		return
	}
	p := a.palette
	initial := "?"
	if r := []rune(strings.TrimSpace(e.name)); len(r) > 0 {
		initial = strings.ToUpper(string(r[0]))
	}
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/3), s.Background(hexaAlpha(p.Brand, 0.16)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(initial).Style(s.FontSize(size*0.42), s.FontWeight(s.Bold), s.TextColor(p.Brand))
	})
}

// channelMessageThreadChip renders the Feishu-style clickable thread reply bar
// directly beneath a group main-feed message bubble when a thread exists for it.
func (a *App) channelMessageThreadChip(ch channels.Channel, top channels.Topic, msg channels.Message) {
	if ch.IsDM() {
		return
	}
	mainTop, hasMain := ch.MainTopic()
	if !hasMain || mainTop.ID != top.ID {
		return
	}
	st := a.channels
	var sum channels.ThreadSummary
	if byMsg := st.threadSummaries[ch.ID]; byMsg != nil {
		if sItem, ok := byMsg[msg.ID]; ok {
			sum = sItem
		}
	}
	if sum.TopicID == "" {
		if th, ok := ch.ThreadForMessage(msg.ID); ok {
			sum = channels.ThreadSummary{TopicID: th.ID, ParentMsgID: msg.ID, Title: th.Title}
		}
	}
	if sum.TopicID == "" {
		return
	}
	p := a.palette
	active := st.threadTopicID == sum.TopicID
	bg := hexaAlpha(p.Brand, 0.08)
	border := hexaAlpha(p.Brand, 0.22)
	if active {
		bg = hexaAlpha(p.Brand, 0.15)
		border = p.Brand
	}
	label := t("已开启话题 · 点击回复", "Thread started · Click to reply")
	if sum.ReplyCount > 0 {
		label = fmt.Sprintf(t("%d 条话题回复", "%d thread replies"), sum.ReplyCount)
		if len(sum.Participants) > 0 {
			label += " · " + strings.Join(sum.Participants, "、")
		}
	}
	chip := ui.ButtonBase().Key(fmt.Sprintf("ch-thread-chip:%d", msg.ID)).
		Style(s.Height(26), s.Padding(0, 10), s.Radius(13), s.Gap(6), s.Align(s.Center), s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).
		Label(label).Tooltip(t("在右侧抽屉打开此消息的独立话题串", "Open isolated thread in right drawer"))
	chip.Style(s.Hover(s.Background(hexaAlpha(p.Brand, 0.16))))
	chip.Children(func() {
		if svg := Chrome("channels"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Brand), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.Brand), s.SingleLine(true))
		if svg := Chrome("chevron-right"); svg != nil {
			ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Brand), s.NoShrink(true))
		}
	})
	chip.OnClick(func() {
		a.openThreadDrawer(ch.ID, sum.TopicID)
	})
}

var feishuGroupPalette = []s.Color{
	hex(0x3370FF), // Feishu blue
	hex(0xE88B23), // Amber orange
	hex(0x00B386), // Teal green
	hex(0x52C41A), // Leaf green
	hex(0x7B61FF), // Violet
	hex(0xE05252), // Coral red
	hex(0xE04F8A), // Rose
}

func feishuStableHash(seed string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.TrimSpace(seed)))
	return h.Sum32()
}

func feishuGroupColor(seed string) s.Color {
	return feishuGroupPalette[int(feishuStableHash(seed)%uint32(len(feishuGroupPalette)))]
}

func feishuGroupShortLabel(name string) string {
	cleaned := strings.TrimSpace(name)
	for _, prefix := range []string{"#", "【", "["} {
		cleaned = strings.TrimPrefix(cleaned, prefix)
	}
	cleaned = strings.ReplaceAll(cleaned, " ", "")
	runes := []rune(cleaned)
	if len(runes) == 0 {
		return "群"
	}
	if len(runes) <= 2 {
		return string(runes)
	}
	if len(runes) == 3 {
		return string(runes[:2]) + "\n" + string(runes[2:])
	}
	return string(runes[:2]) + "\n" + string(runes[2:4])
}

type groupAvatarPreset struct {
	id    string
	icon  string
	color s.Color
	solid bool
}

// Sixteen stable Feishu-style group avatar presets (8 ring + 8 solid).
var groupAvatarPresets = []groupAvatarPreset{
	{"group:1", "feishu-group", hex(0x3370FF), false},
	{"group:2", "feishu-group", hex(0xE88B23), false},
	{"group:3", "feishu-group", hex(0x00B386), false},
	{"group:4", "feishu-group", hex(0x7B61FF), false},
	{"group:5", "alert", hex(0xE05252), false},
	{"group:6", "code", hex(0x52C41A), false},
	{"group:7", "sparkles", hex(0xE04F8A), false},
	{"group:8", "shield-check", hex(0x1D5FD6), false},
	{"group:9", "feishu-group", hex(0x3370FF), true},
	{"group:10", "cpu", hex(0xE88B23), true},
	{"group:11", "workflow", hex(0x00B386), true},
	{"group:12", "git-branch", hex(0x7B61FF), true},
	{"group:13", "wrench", hex(0xE05252), true},
	{"group:14", "list-checks", hex(0x52C41A), true},
	{"group:15", "bell", hex(0xE04F8A), true},
	{"group:16", "terminal", hex(0x4E5969), true},
}

func parseGroupTextAvatar(key string) (solid bool, colorIdx int, ok bool) {
	rest, matched := strings.CutPrefix(key, "text:")
	if !matched {
		return false, 0, false
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 2 {
		return false, 0, false
	}
	switch parts[0] {
	case "solid":
		solid = true
	case "ring":
		solid = false
	default:
		return false, 0, false
	}
	idx, err := strconv.Atoi(parts[1])
	if err != nil || idx < 0 || idx >= len(feishuGroupPalette) {
		return false, 0, false
	}
	return solid, idx, true
}

func formatGroupTextAvatar(solid bool, colorIdx int) string {
	n := len(feishuGroupPalette)
	if n == 0 {
		return ""
	}
	colorIdx = ((colorIdx % n) + n) % n
	mode := "ring"
	if solid {
		mode = "solid"
	}
	return fmt.Sprintf("text:%s:%d", mode, colorIdx)
}

func nextGroupNameAvatar(current, name string) string {
	if solid, idx, ok := parseGroupTextAvatar(current); ok {
		return formatGroupTextAvatar(solid, idx+1)
	}
	idx := int(feishuStableHash(name) % uint32(len(feishuGroupPalette)))
	return formatGroupTextAvatar(false, idx)
}

func (a *App) drawFeishuGroupAvatar(ch channels.Channel, size float32) {
	a.drawFeishuGroupAvatarKey(ch.Avatar, ch.ID, ch.Name, size)
}

func (a *App) drawFeishuGroupAvatarKey(avatarKey, channelID, name string, size float32) {
	p := a.palette
	// 1. Custom uploaded photo.
	if strings.HasPrefix(avatarKey, "photo:") && a.drawMemberPortraitCircle(avatarKey, size) {
		return
	}
	// 2. Built-in 16 presets (group:1 .. group:16).
	if strings.HasPrefix(avatarKey, "group:") {
		for _, preset := range groupAvatarPresets {
			if preset.id == avatarKey {
				bg := p.Surface
				if !p.Dark {
					bg = hex(0xFFFFFF)
				}
				fg := preset.color
				borderW := float32(2)
				if preset.solid {
					bg = preset.color
					fg = hex(0xFFFFFF)
					borderW = 0
				}
				box := ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
				if borderW > 0 {
					box.Style(s.BorderWidth(borderW), s.BorderColor(preset.color))
				}
				box.Children(func() {
					if svg := Chrome(preset.icon); svg != nil {
						ui.Icon(svg).Style(s.Width(size*0.52), s.Height(size*0.52), s.TextColor(fg), s.NoShrink(true))
						return
					}
					ui.Text("#").Style(s.FontSize(size*0.44), s.FontWeight(s.Bold), s.TextColor(fg))
				})
				return
			}
		}
	}
	// 3. Name-generated text avatar (text:ring:<idx> / text:solid:<idx>).
	if solid, idx, ok := parseGroupTextAvatar(avatarKey); ok {
		accent := feishuGroupPalette[idx]
		bg := p.Surface
		if !p.Dark {
			bg = hex(0xFFFFFF)
		}
		fg := accent
		borderW := float32(2)
		if solid {
			bg = accent
			fg = hex(0xFFFFFF)
			borderW = 0
		} else {
			bg = mixColor(bg, accent, 0.12)
		}
		box := ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
		if borderW > 0 {
			box.Style(s.BorderWidth(borderW), s.BorderColor(accent))
		}
		box.Children(func() {
			ui.Text(feishuGroupShortLabel(name)).Style(s.FontSize(size*0.26), s.FontWeight(s.Bold), s.TextColor(fg), s.TextAlign(s.Center), s.LineHeight(1.05))
		})
		return
	}
	// 4. Default deterministic Feishu ring avatar.
	seed := channelID + "|" + name
	h := feishuStableHash(seed)
	accent := feishuGroupColor(seed)
	ringBg := p.Surface
	if !p.Dark {
		ringBg = hex(0xFFFFFF)
	}
	useText := h%3 == 1 && len([]rune(strings.TrimSpace(name))) >= 2
	if useText {
		ringBg = mixColor(ringBg, accent, 0.12)
	}
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(ringBg), s.BorderWidth(2), s.BorderColor(accent), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		if useText {
			ui.Text(feishuGroupShortLabel(name)).Style(s.FontSize(size*0.26), s.FontWeight(s.Bold), s.TextColor(accent), s.TextAlign(s.Center), s.LineHeight(1.05))
			return
		}
		if svg := Chrome("feishu-group"); svg != nil {
			ui.Icon(svg).Style(s.Width(size*0.54), s.Height(size*0.54), s.TextColor(accent), s.NoShrink(true))
			return
		}
		ui.Text("#").Style(s.FontSize(size*0.44), s.FontWeight(s.Bold), s.TextColor(accent))
	})
}

func (a *App) pickGroupPhoto(st *channelsState, onPicked func(string)) {
	st.chModalAvatarReq++
	req := st.chModalAvatarReq
	a.pickAvatarPhoto(a.win, t("选择群聊头像", "Choose group avatar"), func(key string, err error) {
		if a.channels != st || !st.chModalOpen || st.chModalAvatarReq != req {
			return
		}
		if err != nil {
			st.chModalErr = avatarReadError()
			return
		}
		if key != "" {
			st.chModalErr = ""
			onPicked(key)
		}
	})
}

func (a *App) groupAvatarPicker(st *channelsState, instantSave bool) {
	p := a.palette
	apply := func(key string) {
		st.chModalAvatarReq++
		st.chModalAvatar = key
		st.chModalErr = ""
		if instantSave && st.chModalEditID != "" && st.store != nil {
			if err := st.store.SetChannelAvatar(st.chModalEditID, key); err != nil {
				st.chModalErr = err.Error()
				return
			}
			a.refreshChannelsCache(st.activeID, st.activeTopicID)
			return
		}
		a.notifyChannelsUI()
	}
	label := t("更换群聊头像", "Change group avatar")
	btn := ui.ButtonBase().Key("ch-group-avatar-btn").Label(label).Tooltip(label).Style(s.Width(44), s.Height(44), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(22), s.Hover(s.Background(p.SelectedRow)))
	btn.Children(func() {
		channelRegion(a, func() string { return st.chModalAvatar + "|" + st.chModalName + "|" + st.chModalEditID }, func() {
			a.drawFeishuGroupAvatarKey(st.chModalAvatar, st.chModalEditID, st.chModalName, 42)
		})
		ui.Box().Style(s.Position(s.Absolute), s.Right(-2), s.Bottom(-1), s.Width(17), s.Height(17), s.Radius(9), s.Background(p.Brand), s.BorderWidth(1), s.BorderColor(p.Surface), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			if svg := Chrome("edit-topic"); svg != nil {
				ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(hex(0xffffff)))
			}
		})
	})
	a.groupAvatarMenu(btn, st, apply)
}

func (a *App) groupAvatarMenu(btn ui.Element, st *channelsState, save func(string)) {
	p := a.palette
	open := ui.NewSignal(st.chModalAvatarOpen)
	btn.OnClick(func() {
		next := !open.Peek()
		st.chModalAvatarOpen = next
		open.Set(next)
	})
	ui.Watch(open.Get, func(v, _ bool) {
		st.chModalAvatarOpen = v
	})
	ui.Popover(btn, open, func(ui.Element) {
		choose := func(key string) {
			st.chModalAvatarOpen = false
			open.Set(false)
			save(key)
		}
		previewName := strings.TrimSpace(st.chModalName)
		if previewName == "" {
			previewName = t("群聊", "Group")
		}
		curAvatar := func() (solid bool, colorIdx int, isText bool) {
			solid, colorIdx, isText = parseGroupTextAvatar(st.chModalAvatar)
			if !isText {
				colorIdx = int(feishuStableHash(previewName) % uint32(len(feishuGroupPalette)))
			}
			return
		}
		ui.Column().Style(s.Padding(12), s.Gap(10), s.Width(288)).Children(func() {
			ui.Text(t("群聊头像", "Group avatar")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink))
			// 4x4 built-in presets (always mounted; selection border reacts via channelRegion).
			for r := range 4 {
				ui.Row().Style(s.Gap(10), s.Justify(s.Center)).Children(func() {
					for c := range 4 {
						idx := r*4 + c
						preset := groupAvatarPresets[idx]
						tile := ui.ButtonBase().Key("grp-av-preset:"+preset.id).
							Label(fmt.Sprintf(t("群头像 %d", "Group avatar %d"), idx+1)).
							Style(s.Width(54), s.Height(54), s.Radius(12), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(p.SelectedRow)))
						tile.Style(s.BorderWidth(func() float32 {
							a.channelUIRev.Get()
							if st.chModalAvatar == preset.id {
								return 2
							}
							return 0
						}), s.BorderColor(p.Brand))
						tile.Children(func() {
							a.drawFeishuGroupAvatarKey(preset.id, "", previewName, 40)
						})
						tile.OnClick(func() { choose(preset.id) })
					}
				})
			}

			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))

			// Name-generated text avatar controls (buttons stay mounted across clicks).
			ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					channelRegion(a, func() string { return st.chModalAvatar + "|" + st.chModalName }, func() {
						solid, colorIdx, _ := curAvatar()
						a.drawFeishuGroupAvatarKey(formatGroupTextAvatar(solid, colorIdx), "", previewName, 34)
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(t("文字头像", "Name avatar")).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Ink))
						ui.Text(t("根据群名自动生成", "Generated from name")).Style(s.FontSize(10), s.TextColor(p.Muted))
					})
					ui.Button(t("用群名生成", "Generate")).Key("grp-av-gen-btn").Style(s.FontSize(11)).OnClick(func() {
						save(nextGroupNameAvatar(st.chModalAvatar, previewName))
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
					for i, clr := range feishuGroupPalette {
						ci := i
						dot := ui.ButtonBase().Key(fmt.Sprintf("grp-av-clr:%d", ci)).
							Label(fmt.Sprintf(t("配色 %d", "Color %d"), ci+1)).
							Style(s.Width(17), s.Height(17), s.Radius(8.5), s.Background(clr), s.NoShrink(true))
						dot.Style(s.BorderWidth(func() float32 {
							a.channelUIRev.Get()
							_, colorIdx, isText := curAvatar()
							if isText && colorIdx == ci {
								return 2
							}
							return 0
						}), s.BorderColor(p.Ink))
						dot.OnClick(func() {
							solid, _, _ := curAvatar()
							save(formatGroupTextAvatar(solid, ci))
						})
					}
					ui.Spacer()
					toggleStyle := func(solid bool, label string) {
						b := ui.ButtonBase().Key("grp-av-style:"+label).Style(s.Height(20), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.NoShrink(true), s.Background(func() s.Color {
							a.channelUIRev.Get()
							curSolid, _, isText := curAvatar()
							if isText && curSolid == solid {
								return hexaAlpha(p.Brand, 0.14)
							}
							return s.Transparent
						})).Label(label)
						b.Children(func() {
							ui.Text(label).Style(s.FontSize(10), s.FontWeight(500), s.SingleLine(true), s.TextColor(func() s.Color {
								a.channelUIRev.Get()
								curSolid, _, isText := curAvatar()
								if isText && curSolid == solid {
									return p.Brand
								}
								return p.Muted
							}))
						})
						b.OnClick(func() {
							_, colorIdx, _ := curAvatar()
							save(formatGroupTextAvatar(solid, colorIdx))
						})
					}
					toggleStyle(false, t("彩环", "Ring"))
					toggleStyle(true, t("实心", "Solid"))
				})
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Button(t("使用默认", "Default")).Style(s.FontSize(11)).OnClick(func() { choose("") })
				ui.Spacer()
				ui.Button(t("本地图片…", "Choose image…")).Style(s.FontSize(11)).OnClick(func() {
					st.chModalAvatarOpen = false
					open.Set(false)
					a.pickGroupPhoto(st, save)
				})
			})
		})
	})
}

func (a *App) drawFeishuAvatarWithBadge(size float32, badgeCount int, running bool, drawInner func()) {
	p := a.palette
	ringColor := p.Surface
	if !p.Dark {
		ringColor = hex(0xFFFFFF)
	}
	ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true)).Children(func() {
		drawInner()
		if badgeCount > 0 {
			label := fmt.Sprint(badgeCount)
			if badgeCount > 99 {
				label = "99+"
			}
			ui.Row().Style(s.Position(s.Absolute), s.Top(-3), s.Right(-4), s.Height(16), s.MinWidth(16), s.Padding(0, 4), s.Radius(8), s.Background(hex(0xF54A45)), s.BorderWidth(1.5), s.BorderColor(ringColor), s.Justify(s.Center), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(label).Style(s.FontSize(9.5), s.FontWeight(s.Bold), s.TextColor(hex(0xFFFFFF)), s.SingleLine(true))
			})
		} else if running {
			ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Right(0), s.Width(10), s.Height(10), s.Radius(5), s.Background(hex(0x3370FF)), s.BorderWidth(1.5), s.BorderColor(ringColor), s.NoShrink(true))
		}
	})
}

func feishuTimeLabel(ts time.Time) string {
	return feishuTimeLabelAt(ts, time.Now())
}

func feishuTimeLabelAt(ts, now time.Time) string {
	if ts.IsZero() {
		return ""
	}
	localTS := ts.Local()
	localNow := now.Local()
	if localTS.Year() == localNow.Year() && localTS.YearDay() == localNow.YearDay() {
		return localTS.Format("15:04")
	}
	yesterday := localNow.AddDate(0, 0, -1)
	if localTS.Year() == yesterday.Year() && localTS.YearDay() == yesterday.YearDay() {
		return t("昨天", "Yesterday")
	}
	if localTS.Year() == localNow.Year() {
		return localTS.Format("01-02")
	}
	return localTS.Format("06/01/02")
}

func (a *App) toggleChannelPinned(ch channels.Channel) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	if err := st.store.SetChannelPinned(ch.ID, !ch.Pinned); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(st.activeID, st.activeTopicID)
}

type feishuQuickTile struct {
	key        string
	name       string
	hasChannel bool
	ch         channels.Channel
	hasBot     bool
	bot        botDirectoryEntry
	active     bool
	pending    int
	running    bool
}

func (a *App) buildFeishuQuickTiles() (tiles []feishuQuickTile, hasPinned bool) {
	st := a.channels
	if st == nil {
		return nil, false
	}
	var pinned []channels.Channel
	for _, ch := range st.list {
		if ch.Pinned {
			pinned = append(pinned, ch)
		}
	}
	sort.SliceStable(pinned, func(i, j int) bool {
		return a.channelLastActivity(pinned[i]).After(a.channelLastActivity(pinned[j]))
	})
	if len(pinned) > 0 {
		hasPinned = true
		for _, ch := range pinned {
			tiles = append(tiles, feishuQuickTile{
				key:        "pin:" + ch.ID,
				name:       ch.Name,
				hasChannel: true,
				ch:         ch,
				active:     st.activeID == ch.ID,
				pending:    len(a.channelApprovalsForChannel(ch.ID)),
				running:    a.channelRunningCountFor(ch.ID) > 0,
			})
		}
		return tiles, true
	}

	// No manual pins yet: show up to 8 recent groups + bots so the sidebar feels alive like Feishu.
	const maxTiles = 8
	seenSig := map[string]bool{}
	sortedCh := append([]channels.Channel(nil), st.list...)
	sort.SliceStable(sortedCh, func(i, j int) bool {
		return a.channelLastActivity(sortedCh[i]).After(a.channelLastActivity(sortedCh[j]))
	})
	for _, ch := range sortedCh {
		if len(tiles) >= maxTiles {
			break
		}
		if ch.IsDM() {
			if m, ok := ch.DMMember(); ok {
				seenSig[strings.ToLower(m.Label())] = true
			}
		}
		tiles = append(tiles, feishuQuickTile{
			key:        "qch:" + ch.ID,
			name:       ch.Name,
			hasChannel: true,
			ch:         ch,
			active:     st.activeID == ch.ID,
			pending:    len(a.channelApprovalsForChannel(ch.ID)),
			running:    a.channelRunningCountFor(ch.ID) > 0,
		})
	}
	if len(tiles) < maxTiles {
		for _, entry := range a.collectBotDirectoryEntries() {
			if len(tiles) >= maxTiles {
				break
			}
			if seenSig[strings.ToLower(entry.name)] {
				continue
			}
			seenSig[strings.ToLower(entry.name)] = true
			tiles = append(tiles, feishuQuickTile{
				key:    "qbot:" + entry.key,
				name:   entry.name,
				hasBot: true,
				bot:    entry,
			})
		}
	}
	return tiles, false
}

func (a *App) channelFeishuQuickGrid() {
	tiles, hasPinned := a.buildFeishuQuickTiles()
	if len(tiles) == 0 {
		return
	}
	st := a.channels
	p := a.palette
	title := t("快捷访问", "Quick access")
	if hasPinned {
		title = t("置顶会话", "Pinned")
	}

	ui.Column().Key("ch-feishu-quick-grid").Style(s.Width(s.Fill), s.Padding(2, 10, 8, 10), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, 2)).Children(func() {
			ui.Text(title).Style(s.FontSize(10.5), s.FontWeight(500), s.TextColor(p.DrawerFaint), s.Grow(1))
			toggleLabel := t("收起", "Hide")
			if st.pinnedGridCollapsed {
				toggleLabel = t("展开", "Show")
			}
			btn := ui.ButtonBase().Key("ch-feishu-grid-toggle").Style(s.Height(18), s.Padding(0, 4), s.Radius(4)).Label(toggleLabel)
			btn.Style(s.Hover(s.Background(p.SidebarHoverFill)))
			btn.Children(func() {
				chev := "chevron-up"
				if st.pinnedGridCollapsed {
					chev = "chevron-down"
				}
				if svg := Chrome(chev); svg != nil {
					ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.DrawerFaint))
				}
			})
			btn.OnClick(func() {
				st.pinnedGridCollapsed = !st.pinnedGridCollapsed
				a.notifyChannelsUI()
			})
		})
		if st.pinnedGridCollapsed {
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4), s.Padding(2, 0, 2, 0)).Children(func() {
			for _, item := range tiles {
				tile := item
				tileBg := s.Transparent
				if tile.active {
					if p.Dark {
						tileBg = hex(0x24344D)
					} else {
						tileBg = hex(0xEBF2FF)
					}
				}
				cell := ui.ButtonBase().Key("ch-qtile:"+tile.key).
					Style(s.Width(54), s.Padding(5, 2, 4, 2), s.Radius(9), s.Background(tileBg), s.Align(s.Center), s.Justify(s.Start)).
					Label(tile.name).Tooltip(tile.name)
				if !tile.active {
					cell.Style(s.Hover(s.Background(p.SidebarHoverFill)))
				}
				cell.Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
						a.drawFeishuAvatarWithBadge(36, tile.pending, tile.running, func() {
							if tile.hasChannel {
								if tile.ch.IsDM() {
									if m, ok := tile.ch.DMMember(); ok {
										a.memberCircleMark(m, 36, p.Ink)
										return
									}
								}
								a.drawFeishuGroupAvatar(tile.ch, 36)
								return
							}
							if a.drawMemberPortraitCircle(tile.bot.avatar, 36) {
								return
							}
							botTint := feishuGroupColor(tile.bot.name)
							ui.Box().Style(s.Width(36), s.Height(36), s.Radius(18), s.Background(hexaAlpha(botTint, 0.14)), s.BorderWidth(1.5), s.BorderColor(hexaAlpha(botTint, 0.42)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
								if AgentIcon(tile.bot.agentKind) != nil {
									AgentMark(tile.bot.agentKind, 20, p.Ink)
									return
								}
								initial := "B"
								if r := []rune(strings.TrimSpace(tile.bot.name)); len(r) > 0 {
									initial = strings.ToUpper(string(r[0]))
								}
								ui.Text(initial).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(botTint))
							})
						})
						ink := p.DrawerMuted
						if tile.active {
							ink = p.Ink
						}
						ui.Text(tile.name).Style(s.Width(s.Fill), s.FontSize(10.5), s.TextColor(ink), s.TextAlign(s.Center), s.SingleLine(true), s.Ellipsis("…"))
					})
				})
				if tile.hasChannel {
					cell.ContextMenu(func(menu *ui.Menu) {
						a.channelIMContextMenu(menu, tile.ch)
					})
				}
				cell.OnClick(func() {
					if tile.hasChannel {
						a.selectChannel(tile.ch.ID)
						return
					}
					if tile.bot.hasProfile {
						a.openOrCreateDMWithProfile(tile.bot.profile)
					} else {
						a.openOrCreateDMFromMember(tile.bot.member)
					}
				})
			}
		})
	})
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
}
