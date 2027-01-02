package app

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const channelPageSize = 200
const channelLinkPrefix = "codebay://channel/"

type channelHistory struct {
	topic        string
	page         []channels.Message
	older, newer bool
}
type channelQuote struct {
	id          int64
	preview     string
	autoMention string
}

// A separate page keeps the latest messages available for status and unread badges.
func (st *channelsState) timelineMessages(topic string) []channels.Message {
	if st.history.topic == topic && topic != "" {
		return st.history.page
	}
	return st.messages[topic]
}

func (a *App) redrawChannelTimeline(target int64) {
	st := a.channels
	if st == nil {
		return
	}
	st.scrollTarget = target
	st.revision++
	a.syncChannelTimeline()
	if st.updates != nil {
		st.updates.Set(st.revision)
	}
}

func (st *channelsState) redrawTimeline(target int64) {
	st.scrollTarget = target
	st.revision++
	if st.updates != nil {
		st.updates.Set(st.revision)
	}
}

func (a *App) pageChannelHistory(topic string, anchor int64, forward bool) {
	st := a.channels
	page, older, newer, err := a.channelGW().TopicPage(topic, anchor, forward, channelPageSize)
	if err != nil {
		a.err = err.Error()
		return
	}
	if len(page) == 0 {
		return
	}
	st.history = channelHistory{topic: topic, page: page, older: older, newer: newer}
	st.highlightMsgID = 0
	target := page[len(page)-1].ID
	if forward {
		target = page[0].ID
	}
	a.redrawChannelTimeline(target)
}

func (a *App) channelHistoryBar(topic string) {
	st, p := a.channels, a.palette
	h := st.history
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Padding(5, 10), s.Wrap(true), s.Background(p.Surface)).Children(func() {
		if h.older {
			ui.Button(t("更早消息", "Earlier")).OnClick(func() { a.pageChannelHistory(topic, h.page[0].ID-1, false) })
		}
		if h.newer {
			ui.Button(t("较新消息", "Newer")).OnClick(func() { a.pageChannelHistory(topic, h.page[len(h.page)-1].ID+1, true) })
		}
		ui.Spacer()
		ui.Button(t("回到最新", "Latest")).OnClick(func() { st.history = channelHistory{}; st.highlightMsgID = 0; a.redrawChannelTimeline(0) })
	})
}

func (a *App) jumpToChannelMessage(topic string, id int64) bool {
	st := a.channels
	if st == nil || topic == "" || id <= 0 {
		return false
	}
	if channelRowIndexForMessage(a.channelRowsForTopic(topic, st.timelineMessages(topic)), id) < 0 {
		if channelRowIndexForMessage(a.channelRowsForTopic(topic, st.messages[topic]), id) >= 0 {
			st.history = channelHistory{}
		} else {
			if !a.channelStoreReady() {
				return false
			}
			page, older, newer, err := a.channelGW().TopicPage(topic, id, false, channelPageSize)
			if err != nil {
				a.err = err.Error()
				return false
			}
			if len(page) == 0 || page[len(page)-1].ID != id {
				a.err = fmt.Sprintf(t("当前话题中没有消息 #%d，可能已删除。", "Message #%d is unavailable in this topic."), id)
				return false
			}
			st.history = channelHistory{topic: topic, page: page, older: older, newer: newer}
		}
	}
	st.highlightMsgID = id
	a.redrawChannelTimeline(id)
	return true
}

func channelMessageLink(msg channels.Message) string {
	return fmt.Sprintf("%s%s/%s/%d", channelLinkPrefix, msg.ChannelID, msg.TopicID, msg.ID)
}

// Only navigate within the local channel store, never send a pasted link as a prompt.
func (a *App) openChannelLink(text string) bool {
	raw, ok := strings.CutPrefix(text, channelLinkPrefix)
	if !ok {
		return false
	}
	fields := strings.Split(raw, "/")
	if len(fields) != 3 {
		return false
	}
	id, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || id <= 0 {
		return false
	}
	for _, ch := range a.channels.list {
		if ch.ID != fields[0] {
			continue
		}
		if _, ok := ch.TopicByID(fields[1]); !ok {
			break
		}
		if fields[1] != a.channels.activeTopicID {
			a.selectTopic(ch.ID, fields[1])
		}
		a.jumpToChannelMessage(fields[1], id)
		return true
	}
	a.err = t("本机未找到该消息所属的群聊或话题。", "Group or topic not found on this device.")
	return true
}

func channelQuotePreview(msg channels.Message) string {
	preview := strings.Join(strings.Fields(stripChannelTopicTags(msg.Text)), " ")
	if preview == "" {
		preview = t("图片或附件", "Image or attachment")
	}
	if r := []rune(preview); len(r) > 96 {
		preview = string(r[:96]) + "…"
	}
	return preview
}

func (a *App) quoteChannelMessage(msg channels.Message) {
	st := a.channels
	if st.quotes == nil {
		st.quotes = map[string]channelQuote{}
	}
	a.clearChannelQuote(msg.TopicID)
	q := channelQuote{id: msg.ID, preview: channelQuotePreview(msg)}
	st.refocus = true
	if msg.SenderType == channels.SenderMember {
		if ch, ok := a.activeChannel(); ok {
			if m, ok := ch.MemberByID(msg.SenderID); ok && m.Enabled && !a.hasChannelDraftMention(msg.TopicID, m.ID) {
				q.autoMention = m.ID
				a.addChannelDraftMention(msg.TopicID, m.ID)
			}
		}
	}
	st.quotes[msg.TopicID] = q
}

func (a *App) channelSentQuote(ch channels.Channel, msg channels.Message) {
	if msg.SenderType != channels.SenderUser || msg.TriggerID <= 0 {
		return
	}
	st, p := a.channels, a.palette
	source, ok := st.latestMessage(msg.TopicID, msg.TriggerID)
	if !ok {
		source, ok = a.channelGW().LookupTopicMessage(msg.TopicID, msg.TriggerID)
	}
	title := fmt.Sprintf(t("引用 #%d", "Quote #%d"), msg.TriggerID)
	preview := t("原消息不可用", "Original message unavailable")
	if ok {
		author := source.SenderName
		if source.SenderType == channels.SenderUser {
			author = t("你", "You")
		} else if source.SenderType == channels.SenderMember {
			if m, found := ch.MemberByID(source.SenderID); found {
				author = m.Label()
			} else if author == "" {
				author = source.SenderHandle
			}
		}
		if author != "" {
			title = fmt.Sprintf(t("引用 %s · #%d", "Quoting %s · #%d"), author, msg.TriggerID)
		}
		preview = channelQuotePreview(source)
	}
	btn := ui.ButtonBase().Key(fmt.Sprintf("ch-quote:%d", msg.ID)).Label(title).
		Style(s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Padding(7, 9), s.Radius(7), s.Background(hexaAlpha(p.Brand, 0.08)), s.Gap(8), s.Align(s.Center))
	if ok {
		btn.Tooltip(fmt.Sprintf(t("点击跳转到 #%d", "Jump to #%d"), msg.TriggerID)).Style(s.Hover(s.Background(hexaAlpha(p.Brand, 0.15))))
		btn.OnClick(func() { a.jumpToChannelMessage(msg.TopicID, msg.TriggerID) })
	}
	btn.Children(func() {
		ui.Box().Style(s.Width(3), s.Height(30), s.NoShrink(true), s.Radius(2), s.Background(hexaAlpha(p.Brand, 0.65)))
		ui.Column().Style(s.MinWidth(0), s.MaxWidth(410), s.Gap(3), s.Align(s.Start)).Children(func() {
			ui.Text(title).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Brand), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(preview).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
		})
	})
}

func (a *App) channelQuoteBar(topic string, q channelQuote) {
	p := a.palette
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Radius(6), s.Padding(4, 6), s.Background(p.Raised)).Children(func() {
		label := fmt.Sprintf(t("引用 #%d", "Quote #%d"), q.id)
		a.agentFooterAction(label, label, func() { a.jumpToChannelMessage(topic, q.id) })
		ui.Text(q.preview).Style(s.Grow(1), s.MinWidth(0), s.FontSize(metaFont), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
		a.headerButton("x", t("取消引用", "Remove quote"), false, func() { a.clearChannelQuote(topic) })
	})
}

func (a *App) clearChannelQuote(topic string) {
	q := a.channels.quotes[topic]
	delete(a.channels.quotes, topic)
	if q.autoMention != "" {
		a.removeChannelDraftMention(topic, q.autoMention)
	}
}

func (st *channelsState) clearHistory(topic string) {
	if st.history.topic == topic {
		st.history = channelHistory{}
	}
	delete(st.quotes, topic)
	delete(st.quotedMsgs, topic)
	prefix := topic + ":"
	for key := range st.quotedFetching {
		if strings.HasPrefix(key, prefix) {
			delete(st.quotedFetching, key)
		}
	}
	for key := range st.quotedMissing {
		if strings.HasPrefix(key, prefix) {
			delete(st.quotedMissing, key)
		}
	}
	delete(st.older, topic)
	delete(st.memberSync, topic)
	delete(st.topicPubLatest, topic)
}

func channelFailureHint(message string) string {
	msg := strings.ToLower(message)
	switch {
	case strings.Contains(msg, "api key") || strings.Contains(msg, "api_key") || strings.Contains(msg, "unauthorized") || strings.Contains(msg, "401 "):
		return t("请在成员运行的机器上检查模型服务的 API 密钥。", "Check the provider API key on the member’s machine.")
	case strings.Contains(msg, "ssh") || strings.Contains(msg, "publickey"):
		return t("请在成员详情中检查远端连接和 SSH 认证。", "Check the remote connection and SSH authentication in member details.")
	case strings.Contains(msg, "model") || strings.Contains(msg, "模型"):
		return t("请检查成员的模型选择和访问权限。", "Check the member’s model and provider access.")
	case strings.Contains(msg, "进程退出") || strings.Contains(msg, "process exited") || strings.Contains(msg, "agent exited"):
		return t("Agent 进程已退出。可在成员详情中重置会话后重新发送。", "The agent exited. Reset its session in member details and resend.")
	}
	return ""
}

func (a *App) captureChannelTimeline() *channelTimelineAnchor {
	st := a.channels
	if st == nil || st.timelineViewport == nil || st.timelineViewport.list == nil {
		return nil
	}
	v := st.timelineViewport
	if v.topicID != st.activeTopicID || st.rowListTopic != v.topicID {
		return nil
	}
	i, _ := v.list.Visible()
	if i < 0 || i >= len(st.rowListEntries) {
		return nil
	}
	id := st.rowListEntries[i].id
	el, ok := v.rows[id]
	if !ok {
		return nil
	}
	page := st.history
	if page.topic != v.topicID {
		page = channelHistory{topic: v.topicID, page: st.timelineMessages(v.topicID), older: st.older[v.topicID]}
	}
	page.page = append([]channels.Message(nil), page.page...)
	return &channelTimelineAnchor{topicID: v.topicID, rowID: id,
		rowTop: el.Bounds().Y - v.list.Bounds().Y, page: page}
}

func stageRailPrompt(m channels.Message) bool {
	return m.ID > 0 && !isChannelFileRecord(m) &&
		(m.SenderType == channels.SenderUser || m.SenderType == channels.SenderExternal)
}

func stageNavigationEligible(msgs []channels.Message, older bool) bool {
	if older {
		return true
	}
	n := 0
	for _, m := range msgs {
		if stageRailPrompt(m) {
			n++
			if n >= stageRailMinPrompts {
				return true
			}
		}
	}
	return false
}

func stageRailMark(m channels.Message) channelStageMark {
	title := stageRailExcerpt(m.Text, 360)
	if title == "" {
		title = t("消息请求", "Message request")
	}
	return channelStageMark{id: m.ID, title: title, created: m.CreatedAt}
}

func (a *App) stageNavigationState(ch channels.Channel, top channels.Topic) *channelStageNavigationState {
	st := a.channels
	n := st.stageNavigation
	if n == nil || n.topicID != top.ID || n.channelID != ch.ID {
		n = &channelStageNavigationState{channelID: ch.ID, topicID: top.ID, stages: map[int64]channelStageMark{}, prompts: map[int64]channelStageMark{}}
		st.stageNavigation = n
	}
	return n
}

// Current and historical message pages provide exact user prompt text;
// stage projections fill the older markers and real artifact counts. Merge
// by the request message id, never by visual ordering or guessed timestamps.
func (a *App) stageNavigationMarks(n *channelStageNavigationState) []channelStageMark {
	st := a.channels
	byID := make(map[int64]channelStageMark, len(n.stages)+len(n.prompts))
	for id, m := range n.stages {
		byID[id] = m
	}
	for id, m := range n.prompts {
		if old, ok := byID[id]; ok {
			m = stageRailMergePrompt(old, m)
		}
		byID[id] = m
	}
	for _, page := range [][]channels.Message{st.messages[n.topicID], st.timelineMessages(n.topicID)} {
		for _, msg := range page {
			if !stageRailPrompt(msg) {
				continue
			}
			m := stageRailMark(msg)
			if old, ok := byID[m.id]; ok {
				m = stageRailMergePrompt(old, m)
			}
			byID[m.id] = m
		}
	}
	// Reuse the same authoritative stages already loaded by the results dock.
	if d := st.dock.deliverables; d != nil && d.channelID == n.channelID {
		for _, it := range d.items {
			if it.Kind != "stage" || it.TopicID != n.topicID || it.RequestMessageID <= 0 {
				continue
			}
			m := stageRailProjection(it)
			if cached, ok := byID[it.RequestMessageID]; ok {
				m = stageRailMergePrompt(m, cached)
			}
			byID[m.id] = m
		}
	}
	out := make([]channelStageMark, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	slices.SortFunc(out, func(x, y channelStageMark) int {
		if x.id < y.id {
			return -1
		}
		if x.id > y.id {
			return 1
		}
		return 0
	})
	return out
}

// Some legacy prompts never had any stage marker. An explicit earlier
// request uses the existing bounded compact message paging projection and
// retains only their ids, date and excerpt, not the assistant payload.
func (a *App) loadEarlierStagePrompts(n *channelStageNavigationState) {
	if n.loading || n.rawDone || !a.channelStoreReady() || len(n.prompts) >= stageRailMaxCached {
		return
	}
	before := n.rawBefore
	if before <= 0 {
		msgs := a.channels.messages[n.topicID]
		if len(msgs) == 0 {
			return
		}
		before = msgs[0].ID - 1
	}
	if before <= 0 {
		n.rawDone = true
		n.rev++
		return
	}
	n.loading, n.err = true, ""
	n.rev++
	gw := a.channelGW()
	go func() {
		var out struct {
			Messages []channels.Message `json:"messages"`
			Older    bool               `json:"older"`
		}
		err := gw.rpc(protocol.MethodChannelsMessagesPage, protocol.MessagePageParams{TopicID: n.topicID, Anchor: before, Limit: 200, View: "compact", MaxBytes: 128 << 10}, &out)
		a.post(func() {
			if a.channels == nil || a.channels.stageNavigation != n {
				return
			}
			n.loading = false
			if err != nil {
				n.err = err.Error()
			} else {
				for _, m := range out.Messages {
					if stageRailPrompt(m) && len(n.prompts) < stageRailMaxCached {
						n.prompts[m.ID] = stageRailMark(m)
					}
				}
				if len(out.Messages) > 0 {
					n.rawBefore = out.Messages[0].ID - 1
				}
				n.rawDone = !out.Older || n.rawBefore <= 0 || n.rawBefore >= before || len(out.Messages) == 0 || len(n.prompts) >= stageRailMaxCached
			}
			n.rev++
			a.notifyChannelsUI()
		})
	}()
}

func (a *App) channelStageNavigation(ch channels.Channel, top channels.Topic, area ui.Element, visible *ui.Signal[bool]) {
	if isDraftTopicID(top.ID) {
		visible.Set(false)
		return
	}
	st := a.channels
	n := a.stageNavigationState(ch, top)
	type railKey struct {
		marksVersion                           uint64
		cap                                    int
		eligible, older, loading, failed, dark bool
	}
	var cachedMarks []channelStageMark
	var lastRevision, lastMeta, marksVersion uint64
	var initialized bool
	read := func() railKey {
		b := area.Bounds()
		eligible := b.H >= 140 && b.W >= 220 && (stageNavigationEligible(st.messages[top.ID], st.older[top.ID]) || len(n.stages) >= stageRailMinPrompts)
		// Streaming messages may invalidate the conversation model without
		// changing any stage. Do not remount the lens (or its tooltip) on
		// those revisions. Rebuild only if visible stage projections change.
		if eligible && (!initialized || lastRevision != st.revision || lastMeta != n.rev) {
			next := a.stageNavigationMarks(n)
			if !slices.Equal(cachedMarks, next) {
				cachedMarks = next
				marksVersion++
			}
			lastRevision, lastMeta, initialized = st.revision, n.rev, true
		}
		return railKey{marksVersion: marksVersion, cap: max(3, min(stageRailMaxMarks, int((b.H-26)/stageRailPitch))), eligible: eligible,
			older: a.stageRailHasOlder(n), loading: n.loading, failed: n.err != "", dark: a.palette.Dark}
	}
	watchUI(read, func(k railKey) {
		visible.Set(k.eligible)
		if !k.eligible {
			return
		}
		if !n.metaStarted && a.channelStoreReady() {
			ui.AfterFrame(func() {
				if st.stageNavigation == n && !n.metaStarted {
					a.loadStageNavigation(n, false)
				}
			})
		}
		marks := cachedMarks // retain a snapshot for this mounted rail
		if len(marks) == 0 {
			return
		}
		older := k.older
		active := ui.NewSignal(activeStageNavigation(marks, a.stageNavigationVisibleRow(top.ID)))
		ui.OnFrame(func(ui.Frame) bool {
			active.Set(activeStageNavigation(marks, a.stageNavigationVisibleRow(top.ID)))
			return true
		})
		p := a.palette
		// Scoped quick-preview timing: after the first small pause, adjacent
		// stage cards switch immediately while scrubbing. Other tooltips keep
		// their ordinary application-wide timing.
		railTheme := *ui.Current().Theme()
		railTheme.TooltipDelay = 100 * time.Millisecond
		railTheme.TooltipWarm = 450 * time.Millisecond
		ui.Themed(&railTheme).Key("stage-navigation:"+top.ID).Label(t("阶段导航", "Stage navigation")).Style(s.Background(s.Transparent), s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(7), s.Width(stageRailWidth), s.Align(s.End), s.Justify(s.Center), s.Gap(0)).Children(func() {
			if older {
				tip := t("加载更早阶段", "Load earlier stages")
				if n.loading {
					tip = t("正在读取阶段…", "Loading stages…")
				} else if n.err != "" {
					tip = t("重新读取更早阶段", "Retry earlier stages")
				}
				btn := ui.ButtonBase().Label(t("加载更早阶段", "Load earlier stages")).Tooltip(tip).TooltipPlacement(ui.Placement{Side: ui.SideLeft, Align: s.Center, Offset: 8}).Style(s.Width(stageRailWidth), s.Height(stageRailPitch), s.Gap(2), s.Align(s.Center), s.Justify(s.Center), s.Radius(4), s.Hover(s.Background(p.Hover))).Disabled(n.loading)
				btn.Children(func() {
					for i := 0; i < 3; i++ {
						ui.Box().Style(s.Width(2), s.Height(2), s.Radius(1), s.Background(p.Faint))
					}
				})
				btn.OnClick(func() {
					if !n.metaStarted {
						a.loadStageNavigation(n, false)
					} else {
						a.loadStageNavigation(n, true)
					}
				})
			}
			ui.DynamicOn(active.Get, func(id int64) {
				capacity := k.cap
				if older {
					capacity--
				}
				sampled := sampleStageNavigation(marks, capacity, id)
				pointer := ui.NewSignal(float32(-10))
				easing := ui.Animation{Duration: 145 * time.Millisecond, Ease: ui.EaseOut}
				for i, mark := range sampled {
					m := mark
					index := i
					selected := m.id == id
					baseWidth, baseInk := float32(11), mixColor(p.Canvas, p.Faint, .60)
					if selected {
						baseWidth, baseInk = 21, p.Brand
					}
					magnitude := ui.AnimateTo(func() float32 { return stageRailMagnification(index, pointer.Get()) }, easing)
					btn := ui.ButtonBase().Key(fmt.Sprintf("stage-nav:%d", m.id)).Label(fmt.Sprintf(t("跳到阶段 #%d", "Jump to stage #%d"), m.id)).Style(s.Width(stageRailWidth), s.Height(stageRailPitch), s.Align(s.Center), s.Justify(s.End), s.Radius(4))
					btn.Children(func() {
						ui.Box().Style(s.Width(func() float32 { return baseWidth + (32-baseWidth)*magnitude.Get() }),
							s.Height(func() float32 { return 2 + 3*magnitude.Get() }),
							s.Radius(3), s.Background(func() s.Color {
								if selected {
									return p.Brand
								}
								return mixColor(baseInk, p.Ink, magnitude.Get()*.85)
							}))
					})
					rank := slices.IndexFunc(marks, func(mark channelStageMark) bool { return mark.id == m.id }) + 1
					stageNavigationTip(p, btn, m, rank, len(marks), selected)
					// Continuous pointer distance rather than reflowing hit
					// boxes avoids hover/click oscillation when ticks grow.
					btn.OnPointerMove(func(_, y float32) {
						pointer.Set(float32(index) + (y-stageRailPitch/2)/stageRailPitch)
					})
					btn.OnHover(func(inside bool) {
						if inside {
							pointer.Set(float32(index))
							// Refresh counts only on demand. One scrub is not
							// a series of RPCs.
							if !n.loading && n.metaRevision != st.revision && time.Since(n.metaAt) > 8*time.Second {
								a.loadStageNavigation(n, false)
							}
						} else if math.Abs(float64(pointer.Peek()-float32(index))) <= .51 {
							pointer.Set(-10)
						}
					})
					btn.OnClick(func() { pointer.Set(-10); a.jumpToStageNavigation(n, m.id) })
				}
			})
		})
	})
}
