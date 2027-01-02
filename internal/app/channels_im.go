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

// Ordinary group topics and the group's main feed can both be thread roots.
// A thread is itself an isolated topic; nested threads are not exposed.
func canOpenMessageThread(ch channels.Channel, msg channels.Message) bool {
	top, ok := ch.TopicByID(msg.TopicID)
	return !ch.IsDM() && ok && top.ParentMsgID == 0 && msg.ChannelID == ch.ID &&
		msg.ID > 0 && msg.SenderType != channels.SenderSystem && msg.Status != channels.MessageStreaming && msg.Status != "archived"
}

func (a *App) openOrCreateMessageThread(ch channels.Channel, msg channels.Message) {
	if !a.channelStoreReady() || !canOpenMessageThread(ch, msg) {
		return
	}
	top, err := a.channelGW().FindOrCreateMessageThread(ch.ID, msg)
	if err != nil {
		a.err = err.Error()
		return
	}
	if a.channels.parentMsgs == nil {
		a.channels.parentMsgs = map[int64]channels.Message{}
	}
	a.channels.parentMsgs[msg.ID] = msg
	a.openThreadDrawer(ch.ID, top.ID)
}

func (a *App) openThreadDrawer(channelID, topicID string) {
	st := a.channels
	if st == nil || channelID == "" || topicID == "" {
		return
	}
	st.activeID = channelID
	if st.threadTopicID != topicID {
		st.threadHistory = channelHistory{}
		st.dock.deliverables = nil
	}
	st.threadTopicID = topicID
	st.dock.workOpen = false
	st.dock.memberID = ""
	st.dock.knowledgeOpen = false
	a.dockCollapsed = false
	a.refreshChannelsCache(channelID, topicID)
	// Fetch the origin once at the user's click, not during drawer rendering.
	// Opening a historical thread also works when its root is no longer loaded.
	if ch, ok := a.activeChannel(); ok {
		if top, found := ch.TopicByID(topicID); found && top.ParentMsgID > 0 {
			if m, cached := st.latestMessage(st.activeTopicID, top.ParentMsgID); cached && m.ChannelID == channelID {
				if st.parentMsgs == nil {
					st.parentMsgs = map[int64]channels.Message{}
				}
				st.parentMsgs[m.ID] = m
			}
			if root, cached := st.parentMsgs[top.ParentMsgID]; !cached || root.ChannelID != channelID {
				if m, err := a.channelGW().GetMessage(top.ParentMsgID); err == nil && m.ChannelID == channelID {
					if st.parentMsgs == nil {
						st.parentMsgs = map[int64]channels.Message{}
					}
					st.parentMsgs[m.ID] = m
				}
			}
		}
	}
	st.revision++
	a.notifyChannelsUI()
}

func (a *App) closeThreadDrawer() {
	if a.channels == nil {
		return
	}
	a.channels.threadTopicID = ""
	a.channels.threadHistory = channelHistory{}
	a.channels.dock.deliverables = nil
	a.dockCollapsed = true
	a.channels.revision++
	a.notifyChannelsUI()
	a.syncChannelTimeline()
}

func (a *App) expandThreadDrawerToMain() {
	if a.channels == nil || a.channels.threadTopicID == "" {
		return
	}
	chID := a.channels.activeID
	topID := a.channels.threadTopicID
	a.channels.threadTopicID = ""
	a.channels.threadHistory = channelHistory{}
	a.channels.dock.deliverables = nil
	a.dockCollapsed = true
	a.selectTopic(chID, topID)
}

// The expanded view uses the real parent message identity, including history
// pages, instead of guessing the main group topic.
func (a *App) returnExpandedThreadToRoot(ch channels.Channel, top channels.Topic) {
	if top.ParentMsgID <= 0 || a.channels == nil {
		return
	}
	msg, ok := a.channels.parentMsgs[top.ParentMsgID]
	if !ok || msg.ChannelID != ch.ID {
		fresh, err := a.channelGW().GetMessage(top.ParentMsgID)
		if err != nil {
			a.err = err.Error()
			return
		}
		msg = fresh
	}
	if msg.ChannelID != ch.ID || msg.TopicID == top.ID {
		return
	}
	if _, found := ch.TopicByID(msg.TopicID); !found {
		a.err = t("原消息所在的话题已不存在。", "The parent topic no longer exists.")
		return
	}
	a.selectTopic(ch.ID, msg.TopicID)
	a.jumpToChannelMessage(msg.TopicID, msg.ID)
}

func (a *App) openOrCreateDMWithProfile(prof channels.MemberProfile) {
	st := a.channels
	if st == nil || !a.channelStoreReady() {
		return
	}
	ch, err := a.channelOpenDMByProfile(prof)
	if err != nil {
		st.dmCreateErr = err.Error()
		a.notifyChannelsUI()
		return
	}
	st.profilesModalOpen = false
	st.cronOpen = false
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
	a.syncChannelTimeline()
}

func (a *App) openOrCreateDMFromMember(m channels.Member) {
	st := a.channels
	if st == nil || !a.channelStoreReady() {
		return
	}
	ch, err := a.channelOpenDMFromMember(m)
	if err != nil {
		st.dmCreateErr = err.Error()
		a.err = err.Error()
		a.notifyChannelsUI()
		return
	}
	st.profilesModalOpen = false
	st.cronOpen = false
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
	a.syncChannelTimeline()
}

func (a *App) openProfilesDMModal() {
	a.ensureChannelsLoaded()
	st := a.channels
	st.cronOpen = false
	st.profilesModalOpen = true
	st.profilesModalQuery = ""
	st.dmCreateErr = ""
	st.botDir.err = ""
	st.botDir.rev++
	st.revision++
	a.notifyChannelsUI()
	a.syncChannelTimeline()
}

// New conversation is a modal navigation sheet, not a native dropdown.
func (a *App) desktopNewConversationActions() []desktopAction {
	a.ensureChannelsLoaded()
	groupID := ""
	if ch, ok := a.activeChannel(); ok && !ch.IsDM() {
		groupID = ch.ID
	} else {
		for _, ch := range a.channels.list {
			if !ch.IsDM() {
				groupID = ch.ID
				break
			}
		}
	}
	return []desktopAction{
		{icon: "hash", label: t("新建群聊", "New group chat"), navigates: true, run: func() { a.openCreateChannelModal(a.defaultChannelProjectKey()) }},
		{icon: "user", label: t("发起私聊", "New direct message"), navigates: true, run: func() { a.openDesktopDMPicker() }},
		{icon: "plus", label: t("新建话题", "New topic"), navigates: true, disabled: groupID == "", run: func() {
			if groupID != "" {
				a.openCreateTopicModal(groupID)
			}
		}},
	}
}

func (a *App) openDesktopDMPicker() {
	st := a.channels
	st.desktopDMPickerQuery = ""
	st.dmCreateErr = ""
	st.desktopDMPickerOpen = true
	a.notifyChannelsUI()
}

func (a *App) desktopDMPicker() {
	st := a.channels
	open := bindUI(&st.desktopDMPickerOpen)
	p := a.palette
	panelDialog(open, func(panel ui.Element) {
		panel.Style(s.Width(dialogWidth(490, 48)), s.MaxHeight(dialogHeight(540, 48)))
		a.desktopDialogHeader(t("选择私聊对象", "Choose conversation partner"), t("关闭", "Close"), func() { open.Set(false) })
		panelSearchRow(p, func() {
			ui.TextInput(bindUI(&st.desktopDMPickerQuery)).Placeholder(t("搜索名称、模型、主机", "Search name, model, host")).AutoFocus().Style(s.Grow(1), s.MinWidth(0), s.Background(s.Transparent), s.BorderWidth(0))
		})
		watchUI(func() string {
			return st.desktopDMPickerQuery + "\x00" + fmt.Sprint(st.revision) + "\x00" + st.dmCreateErr
		}, func(string) {
			if st.dmCreateErr != "" {
				ui.Text(st.dmCreateErr).Style(s.TextColor(p.Red), s.FontSize(12))
			}
			entries := a.collectBotDirectoryEntries()
			query := strings.ToLower(strings.TrimSpace(st.desktopDMPickerQuery))
			var matches []botDirectoryEntry
			for _, e := range entries {
				if query == "" || strings.Contains(strings.ToLower(strings.Join([]string{e.name, e.handle, e.model, e.remote, e.agentKind}, " ")), query) {
					matches = append(matches, e)
				}
			}
			ui.ScrollView().TrackScroll(a.scrollState("desktop-dm-picker")).Style(s.Width(s.Fill), s.Height(dialogHeight(float32(min(340, max(74, len(matches)*50))), 160)), s.Gap(2)).Children(func() {
				if len(matches) == 0 {
					label := t("没有匹配的机器人", "No matching bots")
					if len(entries) == 0 {
						label = t("暂无机器人档案", "No bot profiles yet")
					}
					ui.Text(label).Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(8))
				}
				for _, e := range matches {
					e := e
					btn := ui.ButtonBase().Label(t("与 ", "Chat with ")+e.name).Style(s.Width(s.Fill), s.Height(48), s.Padding(0, 8), s.Gap(9), s.Radius(6), s.Align(s.Center), s.Hover(s.Background(p.Hover)))
					btn.Children(func() {
						a.botDirectoryAvatar(e, 30)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(e.name).Style(s.FontSize(13), s.FontWeight(550), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
							host := e.remote
							if host == "" {
								host = t("本地", "Local")
							}
							model := e.model
							if model == "" {
								model = e.agentKind
							}
							ui.Text(host+" · "+model).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
						})
						ui.Icon(Chrome("chevron-right")).Style(s.Width(14), s.Height(14), s.TextColor(p.Faint))
					})
					btn.OnClick(func() {
						a.openOrCreateDMWithProfile(e.profile)
						if st.dmCreateErr == "" {
							open.Set(false)
						}
					})
				}
			})
		})
		a.workGhostAction("dm-new-profile", "plus", t("新建机器人档案", "New bot profile"), "", false, func() { open.Set(false); a.openCreateProfileModal() })
	})
}

func (a *App) desktopTopicGroupChoice(st *channelsState) {
	p := a.palette
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(t("所属群聊", "Group")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
		watchUI(func() string { return st.topicModalChannelID }, func(id string) {
			label := t("选择群聊", "Choose group")
			for _, ch := range st.list {
				if ch.ID == id {
					label = ch.Name
					break
				}
			}
			if st.topicModalEditID != "" {
				ui.Text(label).Style(s.FontSize(13), s.TextColor(p.Ink))
				return
			}
			btn := ui.ButtonBase().Label(t("所属群聊", "Group")).Style(s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), panelFieldStyle(p), s.Hover(s.Background(p.Hover)))
			btn.Children(func() {
				ui.Icon(Chrome("hash")).Style(s.Width(15), s.Height(15), s.TextColor(p.Muted))
				ui.Text(label).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(13), s.TextColor(p.Ink))
				ui.Icon(Chrome("chevron-down")).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted))
			})
			btn.PopoverMenuButton(func(menu *ui.Menu) {
				for _, ch := range st.list {
					if ch.IsDM() {
						continue
					}
					ch := ch
					menu.Item(ch.Name).Checked(ch.ID == id).OnClick(func() {
						st.topicModalChannelID = ch.ID
						st.topicModalErr = ""
						st.topicModalOverrides = map[string]string{}
						a.notifyChannelsUI()
					})
				}
			})
		})
	})
}

type botDirectoryEntry struct {
	key            string
	handle         string
	name           string
	avatar         string
	agentKind      string
	kind           channels.MemberKind
	model          string
	thoughtLevel   string
	remote         string
	workDir        string
	role           string
	persona        string
	skillMode      channels.SkillMode
	skills         []string
	autoApprove    bool
	compactPercent int
	billionContext bool
	profile        channels.MemberProfile
	hasDM          bool
}

func (a *App) collectBotDirectoryEntries() []botDirectoryEntry {
	st := a.channels
	if st == nil || !a.channelStoreReady() {
		return nil
	}
	var out []botDirectoryEntry
	seen := map[string]bool{}
	dmByProfile := map[string]bool{}
	for _, ch := range st.list {
		if !ch.IsDM() {
			continue
		}
		if ch.DMProfileID != "" {
			dmByProfile[ch.DMProfileID] = true
		}
		if m, ok := ch.DMMember(); ok && m.ProfileID != "" {
			dmByProfile[m.ProfileID] = true
		}
	}
	if profs := a.channelGW().RenderProfiles(); len(profs) > 0 {
		for _, prof := range profs {
			key := "prof:" + prof.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, botDirectoryEntry{
				key:            key,
				handle:         prof.Handle,
				name:           prof.Name,
				avatar:         prof.Avatar,
				agentKind:      prof.AgentKind,
				kind:           channels.NormalizeMemberKind(prof.Kind),
				model:          prof.Model,
				thoughtLevel:   prof.ThoughtLevel,
				remote:         prof.Remote,
				workDir:        prof.WorkDir,
				role:           prof.Role,
				persona:        prof.Persona,
				skillMode:      prof.SkillMode,
				skills:         append([]string(nil), prof.Skills...),
				autoApprove:    prof.AutoApprove,
				compactPercent: prof.CompactPercent,
				billionContext: prof.BillionContext,
				profile:        prof,
				hasDM:          dmByProfile[prof.ID],
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].name) < strings.ToLower(out[j].name)
	})
	return out
}

func (a *App) channelBotDirectoryCount() int {
	return len(a.collectBotDirectoryEntries())
}

func (a *App) imBadge(label string, tint s.Color) {
	ui.Row().Style(s.Height(badgeHeight), s.Padding(0, 6), s.Radius(5), s.Background(hexaAlpha(tint, 0.14)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(label).Style(s.FontSize(badgeFont), s.FontWeight(600), s.TextColor(tint), s.SingleLine(true))
	})
}

func (a *App) botDirectoryAvatar(e botDirectoryEntry, size float32) {
	if a.drawMemberPortrait(desktopMemberPortraitKey(channels.Member{ID: e.profile.ID, DisplayName: e.name, AgentKind: e.agentKind, Avatar: e.avatar}), size) {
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

// channelMessageThreadChip shows the real isolated-thread count, a distinctly
// labeled direct-reference count, or a quiet discovery affordance.
func (a *App) channelMessageThreadChip(ch channels.Channel, top channels.Topic, msg channels.Message) {
	if top.ID != msg.TopicID || !canOpenMessageThread(ch, msg) || isChannelFileRecord(msg) || isChannelStatusRow(msg) {
		return
	}
	st := a.channels
	sum := a.channelThreadSummary(ch, msg.ID)
	related := a.channelRelatedRepliesFor(ch, top, msg)
	// Keep ordinary user requests uncluttered; their hover actions still
	// create a thread. The member's reply is the usual discussion anchor.
	if sum.TopicID == "" && msg.SenderType != channels.SenderMember {
		return
	}
	p := a.palette
	bg := s.Transparent
	if sum.TopicID != "" && st.threadTopicID == sum.TopicID {
		bg = hexaAlpha(p.Brand, .08)
	}
	label, tip, color := t("串内回复", "Reply in thread"), t("针对这条消息开启独立话题串", "Start an isolated thread for this message"), p.Muted
	if sum.TopicID != "" {
		color = p.Brand
		tip = t("在右侧抽屉打开此消息的独立话题串", "Open isolated thread in right drawer")
		label = t("已开启话题 · 点击回复", "Thread started · Click to reply")
		if sum.ReplyCount > 0 {
			label = fmt.Sprintf(t("%d 条回复", "%d replies"), sum.ReplyCount)
		}
	} else if len(related) > 0 {
		color = p.Brand
		label = fmt.Sprintf(t("%d 条关联回复", "%d linked replies"), len(related))
		tip = t("查看原话题中的已知直接关联回复，不计入独立话题串", "View known direct replies in the original topic, not isolated-thread replies")
	}
	chip := ui.ButtonBase().Key(fmt.Sprintf("ch-thread-chip:%d", msg.ID)).
		Style(s.Height(24), s.Padding(0, 3), s.Radius(6), s.Gap(4), s.Align(s.Center), s.AlignSelf(s.Start), s.Justify(s.Start), s.Background(bg), s.MaxWidth(s.Percent(100)), s.MinWidth(0)).
		Label(label).Tooltip(tip)
	chip.Style(s.Hover(s.Background(hexaAlpha(p.Brand, 0.12))))
	chip.Children(func() {
		if svg := Chrome("message-circle"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(color), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(450), s.TextColor(color), s.SingleLine(true), s.MinWidth(0), s.Ellipsis("…"))
		if color == p.Brand {
			if svg := Chrome("chevron-right"); svg != nil {
				ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(color), s.NoShrink(true))
			}
		}
	})
	if sum.TopicID != "" {
		chip.OnClick(func() {
			if st.parentMsgs == nil {
				st.parentMsgs = map[int64]channels.Message{}
			}
			st.parentMsgs[msg.ID] = msg
			a.openThreadDrawer(ch.ID, sum.TopicID)
		})
	} else if len(related) > 0 {
		a.channelRelatedRepliesPopover(chip, ch, top, msg, related)
	} else {
		chip.OnClick(func() { a.openOrCreateMessageThread(ch, msg) })
	}
}

var feishuGroupPalette = []s.Color{
	hex(0x63839E), // slate blue
	hex(0xB58D61), // warm sand
	hex(0x6E9787), // sage
	hex(0x87956E), // olive
	hex(0x8E819F), // muted lavender
	hex(0xB57A70), // terracotta
	hex(0xA88392), // dusty rose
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
	{"group:1", "hash", hex(0x63839E), false},
	{"group:2", "message-circle", hex(0xB58D61), false},
	{"group:3", "hash", hex(0x6E9787), false},
	{"group:4", "message-circle", hex(0x8E819F), false},
	{"group:5", "alert", hex(0xB57A70), false},
	{"group:6", "code", hex(0x87956E), false},
	{"group:7", "sparkles", hex(0xA88392), false},
	{"group:8", "shield-check", hex(0x63839E), false},
	{"group:9", "hash", hex(0x63839E), true},
	{"group:10", "cpu", hex(0xB58D61), true},
	{"group:11", "workflow", hex(0x6E9787), true},
	{"group:12", "git-branch", hex(0x8E819F), true},
	{"group:13", "wrench", hex(0xB57A70), true},
	{"group:14", "list-checks", hex(0x87956E), true},
	{"group:15", "bell", hex(0xA88392), true},
	{"group:16", "terminal", hex(0x72808B), true},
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
	// Old custom group photos automatically receive a stable semantic mark.
	if strings.HasPrefix(avatarKey, "photo:") {
		avatarKey = fmt.Sprintf("group:%d", 1+feishuStableHash(avatarKey)%16)
	}
	// 2. Built-in 16 presets (group:1 .. group:16).
	if strings.HasPrefix(avatarKey, "group:") {
		for _, preset := range groupAvatarPresets {
			if preset.id == avatarKey {
				bg := mixColor(p.Surface, preset.color, .13)
				fg := mixColor(preset.color, p.Ink, .22)
				borderW := float32(0)
				if preset.solid {
					bg = mixColor(preset.color, p.Surface, .18)
					fg = p.Ink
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
		bg := mixColor(p.Surface, accent, .13)
		fg := mixColor(accent, p.Ink, .22)
		borderW := float32(0)
		if solid {
			bg = mixColor(accent, p.Surface, .25)
			fg = p.Ink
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
	// Default group mark: soft monochrome hash, matching the conversation list.
	accent := feishuGroupColor(channelID + "|" + name)
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(mixColor(p.Surface, accent, .13)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		ui.Icon(Chrome("hash")).Style(s.Width(size*.54), s.Height(size*.54), s.TextColor(mixColor(accent, p.Ink, .25)))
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
			onPicked(fmt.Sprintf("group:%d", 1+feishuStableHash(key)%16))
		}
	})
}

func (a *App) groupAvatarPicker(st *channelsState, instantSave bool) {
	p := a.palette
	apply := func(key string) {
		st.chModalAvatarReq++
		st.chModalAvatar = key
		st.chModalErr = ""
		if instantSave && st.chModalEditID != "" && a.channelStoreReady() {
			if err := a.channelGW().SetChannelAvatar(st.chModalEditID, key); err != nil {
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
		pp := a.popoverPalette()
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
		ui.Column().Style(s.Padding(10), s.Gap(10), s.Width(288)).Children(func() {
			ui.Text(t("群聊头像", "Group avatar")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(pp.Ink))
			// 4x4 built-in presets (always mounted; selection border reacts via channelRegion).
			for r := range 4 {
				ui.Row().Style(s.Gap(10), s.Justify(s.Center)).Children(func() {
					for c := range 4 {
						idx := r*4 + c
						preset := groupAvatarPresets[idx]
						tile := ui.ButtonBase().Key("grp-av-preset:"+preset.id).
							Label(fmt.Sprintf(t("群头像 %d", "Group avatar %d"), idx+1)).
							Style(s.Width(54), s.Height(54), s.Radius(12), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(pp.SelectedRow)))
						tile.Style(s.BorderWidth(func() float32 {
							a.channelUIRev.Get()
							if st.chModalAvatar == preset.id || (strings.HasPrefix(st.chModalAvatar, "photo:") && preset.id == fmt.Sprintf("group:%d", 1+feishuStableHash(st.chModalAvatar)%16)) {
								return 2
							}
							return 0
						}), s.BorderColor(pp.Brand))
						tile.Children(func() {
							a.drawFeishuGroupAvatarKey(preset.id, "", previewName, 40)
						})
						tile.OnClick(func() { choose(preset.id) })
					}
				})
			}

			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pp.Hairline))

			// Name-generated text avatar controls (buttons stay mounted across clicks).
			ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					channelRegion(a, func() string { return st.chModalAvatar + "|" + st.chModalName }, func() {
						solid, colorIdx, _ := curAvatar()
						a.drawFeishuGroupAvatarKey(formatGroupTextAvatar(solid, colorIdx), "", previewName, 34)
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(t("文字头像", "Name avatar")).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(pp.Ink))
						ui.Text(t("根据群名自动生成", "Generated from name")).Style(s.FontSize(11), s.TextColor(pp.Muted))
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
						}), s.BorderColor(pp.Ink))
						dot.OnClick(func() {
							solid, _, _ := curAvatar()
							save(formatGroupTextAvatar(solid, ci))
						})
					}
					ui.Spacer()
					toggleStyle := func(solid bool, label string) {
						b := ui.ButtonBase().Key("grp-av-style:"+label).Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.NoShrink(true), s.Background(func() s.Color {
							a.channelUIRev.Get()
							curSolid, _, isText := curAvatar()
							if isText && curSolid == solid {
								return hexaAlpha(pp.Brand, 0.14)
							}
							return s.Transparent
						})).Label(label)
						b.Children(func() {
							ui.Text(label).Style(s.FontSize(11), s.FontWeight(500), s.SingleLine(true), s.TextColor(func() s.Color {
								a.channelUIRev.Get()
								curSolid, _, isText := curAvatar()
								if isText && curSolid == solid {
									return pp.Brand
								}
								return pp.Muted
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
				ui.Button(t("从图片选用预设…", "Pick preset from image…")).Style(s.FontSize(11)).OnClick(func() {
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
			ui.Row().Style(s.Position(s.Absolute), s.Top(-3), s.Right(-4), s.Height(16), s.MinWidth(16), s.Padding(0, 4), s.Radius(8), s.Background(p.Red), s.BorderWidth(1.5), s.BorderColor(ringColor), s.Justify(s.Center), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(label).Style(s.FontSize(badgeFont), s.FontWeight(s.Bold), s.TextColor(hex(0xFFFFFF)), s.SingleLine(true))
			})
		} else if running {
			ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Right(0), s.Width(10), s.Height(10), s.Radius(5), s.Background(p.Brand), s.BorderWidth(1.5), s.BorderColor(ringColor), s.NoShrink(true))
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
	if !a.channelStoreReady() {
		return
	}
	if err := a.channelGW().SetChannelPinned(ch.ID, !ch.Pinned); err != nil {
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
		ti, tj := a.channelConversationTime(pinned[i]), a.channelConversationTime(pinned[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return strings.ToLower(pinned[i].Name) < strings.ToLower(pinned[j].Name)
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
		ti, tj := a.channelConversationTime(sortedCh[i]), a.channelConversationTime(sortedCh[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return strings.ToLower(sortedCh[i].Name) < strings.ToLower(sortedCh[j].Name)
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
			ui.Text(title).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.DrawerFaint), s.Grow(1))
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
					tileBg = p.SelectedRow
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
						ui.Text(tile.name).Style(s.Width(s.Fill), s.FontSize(11), s.TextColor(ink), s.TextAlign(s.Center), s.SingleLine(true), s.Ellipsis("…"))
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
					a.openOrCreateDMWithProfile(tile.bot.profile)
				})
			}
		})
	})
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
}
