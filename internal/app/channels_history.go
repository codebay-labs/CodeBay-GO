package app

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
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
	a.resolveBiliHistory(topic, page)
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
	if channelRowIndexForMessage(buildChannelDisplayRows(st.timelineMessages(topic)), id) < 0 {
		if channelRowIndexForMessage(buildChannelDisplayRows(st.messages[topic]), id) >= 0 {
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
			a.resolveBiliHistory(topic, page)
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

func (a *App) channelMessageLinkButton(msg channels.Message) {
	c := ui.Current()
	label := fmt.Sprintf(t("复制消息链接 #%d", "Copy message link #%d"), msg.ID)
	a.channelFooterIconButton("link", label, label, func() {
		c.WriteClipboard(channelMessageLink(msg))
		c.AddToast(ui.Toast{ID: "channel-copy-link", Title: t("链接已复制，粘贴到群聊输入框即可跳转。", "Link copied. Paste into a group composer to open."), Type: "success"})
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
