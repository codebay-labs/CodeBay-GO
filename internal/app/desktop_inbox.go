package app

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type noticeKind string

const (
	noticeInput   noticeKind = "approval"
	noticeFailure noticeKind = "failure"
	noticeDone    noticeKind = "completion"
	noticeMesh    noticeKind = "mesh"
	noticeQuota   noticeKind = "quota"
)

type noticeTarget struct {
	channel, topic, tab, host, task, member, attempt string
	request                                          int64
	question                                         bool
	message                                          int64
	kind                                             noticeKind
}
type desktopNotice struct {
	id                 uint64
	target             noticeTarget
	title, detail      string
	at                 time.Time
	read, failed       bool
	outcome, selection string
}
type desktopInbox struct {
	next                                              uint64
	items                                             []desktopNotice
	filter                                            int
	approvalFilter                                    int
	approvalQuery                                     string
	receipts                                          []channels.InputReceipt
	receiptBefore                                     int64
	receiptBeforeTool                                 int
	receiptGeneration                                 uint64
	receiptLoading, receiptLoaded, receiptUnavailable bool
	receiptDisplay                                    int
	quotaAbove                                        map[string]bool
	hostFailed                                        map[string]bool
}

func (a *App) reminderEnabled(kind noticeKind) bool {
	return settingsBool(a.settingsValues, true, "notifications", "isEnabled") &&
		!settingsBool(a.settingsValues, false, "notifications", "doNotDisturb") &&
		settingsBool(a.settingsValues, true, "notifications", string(kind))
}
func (m *bgTaskManager) pushNotice(target noticeTarget, title, detail string, failed bool) {
	m.inbox.next++
	n := desktopNotice{id: m.inbox.next, target: target, title: title, detail: truncateRunes(strings.TrimSpace(detail), 200), at: time.Now(), failed: failed}
	m.inbox.items = slices.Insert(m.inbox.items, 0, n)
	if len(m.inbox.items) > bgEventHistoryLimit {
		m.inbox.items = m.inbox.items[:bgEventHistoryLimit]
	}
	m.rev++
}
func (m *bgTaskManager) unreadNotices() int {
	n := 0
	for _, it := range m.inbox.items {
		if !it.read {
			n++
		}
	}
	return n
}
func (a *App) sendReminder(target noticeTarget, title, subtitle, body string, urgent bool) {
	if !a.reminderEnabled(target.kind) {
		return
	}
	a.deliverDesktopNotification(title, subtitle, body, target, urgent)
}
func (a *App) recordReminder(target noticeTarget, title, subtitle, body string, urgent bool) {
	a.bgTaskState().pushNotice(target, title, body, target.kind == noticeFailure)
	a.sendReminder(target, title, subtitle, body, urgent)
}
func (a *App) channelTurnNotice(ev channels.ChangeEvent) {
	if ev.Kind != channels.ChangeMessage || ev.TopicID == "" || ev.MessageID <= 0 || (ev.Reason != protocol.ReasonTurnComplete && ev.Reason != protocol.ReasonTurnFailed) {
		return
	}
	if !a.markNotifiedOnce(fmt.Sprintf("turn:%s:%s:%d:%s", ev.ChannelID, ev.TopicID, ev.MessageID, ev.Reason)) {
		return
	}
	kind, label := noticeDone, t("本轮已完成", "Turn completed")
	if ev.Reason == protocol.ReasonTurnFailed {
		kind, label = noticeFailure, t("本轮执行失败", "Turn failed")
	}
	target := noticeTarget{kind: kind, channel: ev.ChannelID, topic: ev.TopicID, message: ev.MessageID}
	source := t("群聊", "Group")
	for _, ch := range a.channels.list {
		if ch.ID == ev.ChannelID {
			source = ch.Name
			if top, ok := ch.TopicByID(ev.TopicID); ok && top.Title != "" {
				source += " · " + top.Title
			}
			break
		}
	}
	a.bgTaskState().pushNotice(target, label, source, kind == noticeFailure)
	if !(a.isWindowForeground() && a.mode() == protocol.WorkspaceChannels && a.channels.activeTopicID == ev.TopicID) {
		a.sendReminder(target, label, "", source, kind == noticeFailure)
	}
}
func (a *App) connectionNotice(host string, failed bool) {
	if host == "" || a.machineUnavailable(host) {
		return
	}
	box := &a.bgTaskState().inbox
	if box.hostFailed == nil {
		box.hostFailed = map[string]bool{}
	}
	if box.hostFailed[host] == failed {
		return
	}
	box.hostFailed[host] = failed
	label := t("远端连接已恢复", "Remote connection restored")
	if failed {
		label = t("远端连接异常", "Remote connection issue")
	}
	target := noticeTarget{kind: noticeMesh, host: host}
	a.bgTaskState().pushNotice(target, label, host, failed)
	a.sendReminder(target, label, "", host, false)
}
func (a *App) visitNotice(dst noticeTarget) {
	m := a.bgTaskState()
	m.open = false
	m.sidebarNotifications = false
	m.rev++
	defer a.refreshModel()
	switch {
	case dst.tab != "":
		if a.runs != nil {
			if tab := a.runs.Get(dst.tab); tab != nil && !a.tabUnavailable(tab) {
				a.jumpToAgentTab(dst.tab)
				return
			}
		}
		a.err = t("原会话已关闭或机器不可用", "Session closed or machine unavailable")
	case dst.topic != "":
		if a.channels != nil {
			for _, ch := range a.channels.list {
				if ch.ID != dst.channel {
					continue
				}
				if _, ok := ch.TopicByID(dst.topic); !ok {
					continue
				}
				a.jumpToMode(protocol.WorkspaceChannels, t("返回", "Back"))
				a.selectTopic(ch.ID, dst.topic)
				if dst.message == 0 && dst.kind == noticeInput {
					dst.message = a.noticeInputMessage(dst)
				}
				if dst.message > 0 {
					a.jumpToChannelMessage(dst.topic, dst.message)
				}
				return
			}
		}
		a.err = t("原会话或话题已不可用", "Conversation or topic is unavailable")
	case dst.kind == noticeQuota:
		if a.machineUnavailable(dst.host) {
			a.err = t("额度来源不可用", "Usage source unavailable")
			return
		}
		a.showQuotaSettingsForHost(dst.host)
	case dst.kind == noticeMesh:
		a.uiSt().machineHost = dst.host
		if a.meshRequested(dst.host) {
			a.openSettingsPage("mesh")
		} else {
			a.uiSt().machineMeshPage = false
			if !a.projectModeActive() {
				a.openStudioManager()
			}
		}
	case dst.task != "":
		for _, task := range m.tasks {
			if task.ID == dst.task {
				task.expanded = true
				a.openBackgroundSettings(bgTabTasks)
				return
			}
		}
		a.openBackgroundSettings(bgTabLogs)
	default:
		a.openBackgroundSettings(bgTabLogs)
	}
}

// Full notification history and approval decisions share the Settings page;
// the sidebar bell keeps its lightweight notification preview.
func (a *App) openNotificationSettings(approvals bool) {
	a.openSettingsPage("inbox")
	tab := settingsLocal(a, "workspace-inbox-approvals", func() bool { return false })
	*tab = approvals
	m := a.bgTaskState()
	m.inbox.filter = 0
	if approvals {
		a.prepareSettingsApprovals()
	}
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
}

func (a *App) prepareSettingsApprovals() {
	m := a.bgTaskState()
	m.inbox.approvalFilter = 0
	m.inbox.approvalQuery = ""
	a.ensureChannelsLoaded()
	a.loadDesktopReceipts(true)
}

func (a *App) closeDesktopCenter() {
	m := a.bgTaskState()
	m.open = false
	m.sidebarNotifications = false
	m.rev++
	a.refreshModel()
}
func (a *App) noticeRow(it desktopNotice, compact bool) {
	a.noticeRowWithVisit(it, compact, a.visitNotice)
}

// Both the sidebar preview and Settings history use the same unread,
// dismissal and receipt actions. Only their navigation destination differs.
func (a *App) noticeRowWithVisit(it desktopNotice, compact bool, visit func(noticeTarget)) {
	m, p := a.bgTaskState(), a.palette
	mark := func(remove bool) {
		for i := range m.inbox.items {
			if m.inbox.items[i].id == it.id {
				if remove {
					m.inbox.items = slices.Delete(m.inbox.items, i, i+1)
				} else {
					m.inbox.items[i].read = true
				}
				m.rev++
				a.refreshModel()
				break
			}
		}
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Padding(5, 2)).Children(func() {
		color := p.Brand
		if it.failed {
			color = p.Red
		} else if it.target.kind == noticeInput || it.target.kind == noticeQuota {
			color = p.Amber
		}
		if it.read {
			color = p.Hairline
		}
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(color))
		b := ui.ButtonBase().Label(it.title).Tooltip(it.detail).Style(s.Grow(1), s.MinWidth(0), s.Padding(4), s.Radius(6), s.Hover(s.Background(p.Hover)))
		b.Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Text(it.title).Style(s.FontWeight(550), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(13), s.TextColor(p.Ink))
					stamp := "15:04"
					if !compact {
						stamp = "01-02 15:04"
					}
					ui.Text(it.at.Format(stamp)).Style(s.FontSize(11), s.TextColor(p.Faint))
				})
				if it.detail != "" {
					ui.Text(it.detail).Style(s.FontSize(12), s.TextColor(p.Muted), s.MaxLines(2))
				}
				if it.target.kind == noticeInput {
					status := it.outcome
					if status == "" {
						status = "closed"
						if a.pendingNotice(it.target) {
							status = "pending"
						}
					}
					label, _ := channelInputReceiptStatus(channels.ToolSummary{Status: status}, status == "pending")
					ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Muted))
				}
			})
		})
		b.OnClick(func() { mark(false); visit(it.target) })
		if !it.read {
			panelIconButton(p, "check", t("标为已读", "Mark read"), 22).OnClick(func() { mark(false) })
		}
		panelIconButton(p, "x", t("移除通知", "Dismiss notification"), 22).OnClick(func() { mark(true) })
	})
}
func (a *App) inboxList() {
	m, p := a.bgTaskState(), a.palette
	ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Wrap(true), s.Align(s.Center)).Children(func() {
		ui.Textf(t("%d 条未读", "%d unread"), m.unreadNotices()).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1))
		bgPanelTextButton(p, t("全部已读", "Mark all read")).OnClick(func() {
			for i := range m.inbox.items {
				m.inbox.items[i].read = true
			}
			m.rev++
			a.refreshModel()
		})
	})
	ui.ScrollView().TrackScroll(a.scrollState("desktop-inbox-list-compact")).Style(s.Width(s.Fill), s.MaxHeight(dialogHeight(244, 170))).Children(func() {
		for _, it := range m.inbox.items[:min(5, len(m.inbox.items))] {
			a.noticeRow(it, true)
		}
		if len(m.inbox.items) == 0 {
			ui.Text(t("暂无通知", "No notifications")).Style(s.Padding(12), s.TextColor(p.Muted))
		}
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
		bgPanelTextButton(p, t("全部通知", "All notifications")).OnClick(func() { a.openNotificationSettings(false) })
		ui.Spacer().Style(s.Grow(1))
		bgPanelTextButton(p, t("查看全部日志", "View all logs")).OnClick(func() { a.openBackgroundSettings(bgTabLogs) })
	})
}

func (a *App) pendingNotice(dst noticeTarget) bool {
	if dst.kind != noticeInput {
		return false
	}
	if dst.tab != "" && a.runs != nil {
		tab := a.runs.Get(dst.tab)
		return tab != nil && (dst.question && tab.agentElicit != nil && tab.agentElicit.ID == dst.request || !dst.question && tab.agentRequest != nil && tab.agentRequest.ID == dst.request)
	}
	if a.channels == nil {
		return false
	}
	st := a.channels
	st.sessMu.Lock()
	defer st.sessMu.Unlock()
	for _, sess := range st.sessions {
		if sess.channelID == dst.channel && sess.topicID == dst.topic && sess.memberID == dst.member && sess.attempt == dst.attempt {
			return dst.question && sess.elicit != nil && sess.elicit.ID == dst.request || !dst.question && sess.request != nil && sess.request.ID == dst.request
		}
	}
	return false
}

// A stable signature lets each Settings tab render live pending state and
// receipt changes without remounting the focused search input.
func (a *App) approvalQueueSignature() string {
	m := a.bgTaskState()
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%d|%s", m.rev, m.inbox.approvalFilter, m.inbox.approvalQuery)
	if a.channels != nil {
		fmt.Fprintf(&b, "|%d", a.channels.revision)
	}
	for _, p := range a.sortedDesktopPending() {
		fmt.Fprintf(&b, "|%s:%s:%s:%d:%p:%p", p.ChannelID, p.TopicID, p.MemberID, p.PendingCount, p.Request, p.Elicit)
	}
	tabs, _ := a.pendingApprovalSummary()
	for _, tab := range tabs {
		fmt.Fprintf(&b, "|%s:%p:%p:%d:%d", tab.ID, tab.agentRequest, tab.agentElicit, tab.agentRequestPending, tab.agentElicitPending)
	}
	return b.String()
}

func (a *App) centerLink(title, detail, icon string, run func()) {
	p := a.palette
	b := ui.ButtonBase().Label(title).Style(s.Width(s.Fill), s.MinHeight(46), s.Padding(8, 6), s.Gap(10), s.Align(s.Center), s.Radius(8), s.Hover(s.Background(p.Hover)))
	b.Children(func() {
		ui.Icon(Chrome(icon)).Style(s.Width(16), s.Height(16), s.TextColor(p.Brand))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(550), s.TextColor(p.Ink), s.SingleLine(true))
			if detail != "" {
				ui.Text(detail).Style(s.FontSize(12), s.TextColor(p.Muted), s.MaxLines(2))
			}
		})
		ui.Icon(Chrome("chevron-right")).Style(s.Width(14), s.Height(14), s.TextColor(p.Faint))
	})
	b.OnClick(func() {
		if a.settingsOpen {
			a.settingsWorkspaceMain(run)
		} else {
			a.closeDesktopCenter()
			run()
		}
	})
}
func (a *App) inputSource(target noticeTarget) string {
	if target.tab != "" && a.runs != nil {
		if tab := a.runs.Get(target.tab); tab != nil {
			project := ""
			if pr, ok := a.project(tab.ProjectID); ok {
				project = pr.Name
			}
			return strings.Trim(strings.Join([]string{project, tab.AgentName, agentSessionDisplayTitle(tab)}, " · "), " ·")
		}
	}
	if a.channels != nil {
		for _, ch := range a.channels.list {
			if ch.ID != target.channel {
				continue
			}
			topic, member := "", ""
			if top, ok := ch.TopicByID(target.topic); ok {
				topic = top.Title
			}
			if m, ok := ch.MemberByID(target.member); ok {
				member = m.Label()
				if m.Handle != "" && !strings.EqualFold(m.Handle, member) {
					member += " · @" + m.Handle
				}
			}
			return strings.Trim(strings.Join([]string{ch.ProjectKey, ch.Name, topic, member}, " · "), " ·")
		}
	}
	return ""
}
func approvalMatches(query string, parts ...string) bool {
	for _, term := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(strings.ToLower(strings.Join(parts, " ")), term) {
			return false
		}
	}
	return true
}
func (a *App) desktopQueue() {
	p := a.settingsPalette()
	box := &a.bgTaskState().inbox
	watchUI(func() int { return box.approvalFilter }, func(selected int) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Wrap(true)).Children(func() {
			for i, label := range []string{t("全部", "All"), t("待审批", "Approvals"), t("待回答", "Questions"), t("已处理", "Handled")} {
				panelChoice(p, label, selected == i, compactChoice).OnClick(func() { box.approvalFilter = i })
			}
		})
	})
	panelSearchRow(p, func() {
		ui.TextInput(bindUI(&box.approvalQuery)).Placeholder(t("搜索群聊、成员、项目", "Search groups, members, projects")).Style(s.Grow(1), s.MinWidth(0), s.Background(s.Transparent), s.BorderWidth(0))
	})
	// The Settings page is itself scrollable. Avoid a second nested list scroll.
	watchUI(a.approvalQueueSignature, func(string) { a.desktopQueueRows(box.approvalFilter, box.approvalQuery) })
}

func (a *App) desktopQueueRows(filter int, query string) {
	p := a.palette
	tabs, agentCount := a.pendingApprovalSummary()
	requests := a.sortedDesktopPending()
	if filter != 3 {
		ui.Textf(t("待处理 · %d", "Pending · %d"), agentCount+a.channelPendingApprovalCount()).Style(s.FontSize(12), s.TextColor(p.Muted))
		shown := 0
		for _, it := range requests {
			target := noticeTarget{kind: noticeInput, channel: it.ChannelID, topic: it.TopicID, member: it.MemberID, attempt: it.Attempt}
			src := a.inputSource(target)
			if src == "" {
				src = strings.Trim(strings.Join([]string{it.ChannelName, it.TopicTitle, it.MemberLabel}, " · "), " ·")
			}
			if it.Request != nil && filter != 2 && approvalMatches(query, src, agentApprovalSummary(it.Request.Request)) {
				dest := target
				dest.request = it.Request.ID
				dest.message = a.noticeInputMessage(dest)
				a.centerLink(t("工具审批", "Tool approval")+" · "+src, agentApprovalSummary(it.Request.Request), "shield-check", func() { a.visitNotice(dest) })
				shown++
			}
			if it.Elicit != nil && filter != 1 && approvalMatches(query, src, agentElicitSummary(it.Elicit.Request)) {
				dest := target
				dest.question = true
				dest.request = it.Elicit.ID
				dest.message = a.noticeInputMessage(dest)
				a.centerLink(t("等待回答", "Question")+" · "+src, agentElicitSummary(it.Elicit.Request), "message-circle", func() { a.visitNotice(dest) })
				shown++
			}
		}
		for _, tab := range tabs {
			target := noticeTarget{kind: noticeInput, tab: tab.ID}
			name := a.inputSource(target)
			if tab.agentRequest != nil && filter != 2 && approvalMatches(query, name, agentApprovalSummary(tab.agentRequest.Request)) {
				dest := target
				dest.request = tab.agentRequest.ID
				a.centerLink(t("编码审批", "Agent approval")+" · "+name, agentApprovalSummary(tab.agentRequest.Request), "shield-check", func() { a.visitNotice(dest) })
				shown++
			}
			if tab.agentElicit != nil && filter != 1 && approvalMatches(query, name, agentElicitSummary(tab.agentElicit.Request)) {
				dest := target
				dest.question = true
				dest.request = tab.agentElicit.ID
				a.centerLink(t("编码追问", "Agent question")+" · "+name, agentElicitSummary(tab.agentElicit.Request), "message-circle", func() { a.visitNotice(dest) })
				shown++
			}
			if tab.agentRequest == nil && tab.agentElicit == nil && filter == 0 && approvalMatches(query, name) {
				a.centerLink(t("等待输入", "Input needed")+" · "+name, a.agentNotifySubtitle(tab), "bot", func() { a.visitNotice(target) })
				shown++
			}
		}
		if shown == 0 {
			ui.Text(t("暂无符合条件的待处理请求", "No matching pending requests")).Style(s.Padding(12), s.TextColor(p.Muted))
		}
	}
	if filter == 0 || filter == 3 {
		a.desktopApprovalHistoryQuery(query)
	}
}

// The old overview duplicated background tasks and daemon/quota pages. Keep
// just its useful session jumps next to background tasks, and only while a
// running session or issue actually exists.
func (a *App) settingsActiveSessionLinks() {
	watchUI(func() string {
		var b strings.Builder
		b.WriteString(a.trayFlyoutSignature())
		if a.channels != nil {
			fmt.Fprintf(&b, "|%d", a.channels.revision)
		}
		if a.runs != nil {
			for _, tab := range a.runs.List() {
				if tab.IsAgent() && !tab.cover {
					fmt.Fprintf(&b, "|%s:%s:%t:%t", tab.ID, tab.agentStatus, tab.agentInProgress(), tab.agentHasFailure())
				}
			}
		}
		return b.String()
	}, func(string) {
		snap := a.buildTrayFlyoutSnapshot()
		crewRunning, crewFailed, studioRunning, studioFailed := 0, 0, 0, 0
		if a.channels != nil {
			for _, topic := range a.channels.daemonRuntime.Topics {
				for _, member := range topic.Members {
					if member.State == channels.MemberRunning {
						crewRunning++
					}
					if member.State == channels.MemberError {
						crewFailed++
					}
				}
			}
		}
		if a.runs != nil {
			for _, tab := range a.runs.List() {
				if tab.IsAgent() && !tab.cover {
					if tab.agentInProgress() {
						studioRunning++
					}
					if tab.agentHasFailure() {
						studioFailed++
					}
				}
			}
		}
		if crewRunning+crewFailed+studioRunning+studioFailed+snap.RunningTopics == 0 {
			return
		}
		p := a.settingsPalette()
		a.settingsSectionHead(t("活跃会话", "Active sessions"), nil)
		ui.Textf(t("运行 Agent · Crew %d / Studio %d", "Running agents · Crew %d / Studio %d"), crewRunning, studioRunning).Style(s.FontSize(12), s.TextColor(p.Muted))
		if crewFailed+studioFailed > 0 {
			ui.Textf(t("异常 Agent · Crew %d / Studio %d", "Agent issues · Crew %d / Studio %d"), crewFailed, studioFailed).Style(s.FontSize(12), s.TextColor(p.Muted))
		}
		if a.runs != nil {
			for _, tab := range a.runs.List() {
				if !tab.IsAgent() || tab.cover || (!tab.agentInProgress() && !tab.agentHasFailure()) {
					continue
				}
				detail := t("运行中", "Running")
				if tab.agentHasFailure() {
					detail = t("异常", "Issue")
				}
				dst := noticeTarget{tab: tab.ID}
				a.centerLink(a.inputSource(dst), detail, "bot", func() { a.visitNotice(dst) })
			}
		}
		for _, it := range snap.Topics {
			if it.RunningCount == 0 {
				err := false
				if a.channels != nil {
					for _, member := range a.channels.daemonRuntime.Topics[it.TopicID].Members {
						if member.State == channels.MemberError {
							err = true
							break
						}
					}
				}
				if !err {
					continue
				}
			}
			dst := noticeTarget{channel: it.ChannelID, topic: it.TopicID}
			a.centerLink(it.Title, strings.Trim(it.ChannelName+" · "+it.Activity, " ·"), "message-circle", func() { a.visitNotice(dst) })
		}
	})
}

// Notification history is bounded UI history; a channel message receipt remains
// authoritative and can be opened directly even if a notice was dismissed.
func (a *App) rememberInputNotice(target noticeTarget, title, subtitle, body string, visible bool) {
	key := fmt.Sprintf("inbox-input:%s:%s:%s:%s:%s:%d:%t", target.tab, target.channel, target.topic, target.member, target.attempt, target.request, target.question)
	if target.request > 0 && !a.markNotifiedOnce(key) {
		return
	}
	a.bgTaskState().pushNotice(target, title, body, false)
	a.refreshModel()
	if !visible {
		a.sendReminder(target, title, subtitle, body, true)
	}
}
func (a *App) noticeInputMessage(dst noticeTarget) int64 {
	if dst.request <= 0 || a.channels == nil || dst.topic == "" {
		return 0
	}
	callID := "channel-input:" + strconv.FormatInt(dst.request, 10)
	for _, msg := range a.channels.timelineMessages(dst.topic) {
		if msg.ChannelID != dst.channel || msg.SenderID != dst.member || msg.Status != channels.MessageStreaming {
			continue
		}
		for _, tool := range msg.Tools {
			if channels.IsChannelInputTool(tool) && tool.CallID == callID {
				return msg.ID
			}
		}
	}
	return 0
}
func (a *App) desktopApprovalHistory() { a.desktopApprovalHistoryQuery("") }
func (a *App) desktopApprovalHistoryQuery(query string) {
	p := a.palette
	box := &a.bgTaskState().inbox
	ui.Text(t("近期处理记录", "Recent outcomes")).Style(s.FontSize(12), s.TextColor(p.Muted))
	if box.receiptLoaded {
		ui.Text(t("Crew：后台历史记录；Studio：本次运行的记录。", "Crew: daemon history; Studio: this desktop run.")).Style(s.FontSize(11), s.TextColor(p.Faint))
	} else {
		ui.Text(t("后台历史未加载；当前仅显示桌面通知及已加载消息。", "Daemon history unavailable; showing desktop notifications and loaded messages.")).Style(s.FontSize(11), s.TextColor(p.Faint))
	}
	if box.receiptLoading {
		ui.Text(t("正在读取历史…", "Loading history…")).Style(s.FontSize(11), s.TextColor(p.Muted))
	}
	if box.receiptUnavailable {
		bgPanelTextButton(p, t("重新加载历史", "Retry history")).OnClick(func() { a.loadDesktopReceipts(true) })
	}
	type row struct {
		dst                             noticeTarget
		title, body, outcome, selection string
		sort                            int64
	}
	var rows []row
	seen := map[string]bool{}
	for _, it := range a.bgTaskState().inbox.items {
		if it.target.kind != noticeInput || a.pendingNotice(it.target) {
			continue
		}
		d := it.target
		if d.message != 0 {
			seen[fmt.Sprintf("%s:%d:%d", d.topic, d.message, d.request)] = true
		}
		rows = append(rows, row{d, it.title, it.detail, it.outcome, it.selection, it.at.UnixNano()})
	}
	if a.channels != nil {
		for topic := range a.channels.messages {
			for _, msg := range a.channels.timelineMessages(topic) {
				for _, tool := range msg.Tools {
					if !channels.IsChannelInputTool(tool) || tool.Status == "pending" && msg.Status == channels.MessageStreaming {
						continue
					}
					id, _ := strconv.ParseInt(strings.TrimPrefix(tool.CallID, "channel-input:"), 10, 64)
					key := fmt.Sprintf("%s:%d:%d", topic, msg.ID, id)
					if seen[key] {
						continue
					}
					seen[key] = true
					dst := noticeTarget{kind: noticeInput, channel: msg.ChannelID, topic: topic, member: msg.SenderID, message: msg.ID, request: id, question: tool.Kind == "channel_question"}
					title := t("权限请求", "Permission request")
					if dst.question {
						title = t("提问", "Question")
					}
					rows = append(rows, row{dst, title, tool.Name, tool.Status, tool.Output, msg.CreatedAt.UnixNano()})
				}
			}
		}
	}
	for _, item := range box.receipts {
		if item.Outcome == "pending" {
			continue
		}
		key := fmt.Sprintf("%s:%d:%d", item.TopicID, item.MessageID, item.RequestID)
		if seen[key] {
			continue
		}
		seen[key] = true
		dst := noticeTarget{kind: noticeInput, channel: item.ChannelID, topic: item.TopicID, member: item.MemberID, message: item.MessageID, request: item.RequestID, question: item.Kind == "channel_question"}
		title := t("权限请求", "Permission request")
		if dst.question {
			title = t("提问", "Question")
		}
		rows = append(rows, row{dst, title, item.MemberName, item.Outcome, "", max(item.StartedMs, item.EndedMs) * int64(time.Millisecond)})
	}
	rows = slices.DeleteFunc(rows, func(r row) bool { return !approvalMatches(query, a.inputSource(r.dst), r.title, r.body) })
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].sort > rows[j].sort })
	if len(rows) == 0 {
		ui.Text(t("暂无处理记录", "No completed requests recorded")).Style(s.Padding(8), s.TextColor(p.Muted))
	}
	limit := max(60, box.receiptDisplay)
	for _, r := range rows[:min(limit, len(rows))] {
		status := r.outcome
		if status == "" {
			status = "closed"
		}
		label, _ := channelInputReceiptStatus(channels.ToolSummary{Status: status}, false)
		detail := r.body
		if r.selection != "" {
			detail += " · " + r.selection
		}
		if src := a.inputSource(r.dst); src != "" {
			detail = src + " · " + detail
		}
		a.centerLink(r.title+" · "+label, detail, "check", func() { a.visitNotice(r.dst) })
	}
	if len(rows) > limit {
		bgPanelTextButton(p, t("显示更多记录", "Show more records")).OnClick(func() { box.receiptDisplay = limit + 60; a.bgTaskState().rev++; a.refreshModel() })
	}
	if box.receiptBefore > 0 && !box.receiptLoading && len(box.receipts) < 1000 {
		bgPanelTextButton(p, t("加载更早的处理记录", "Load older outcomes")).OnClick(func() { a.loadDesktopReceipts(false) })
	}
}

// Request compact daemon-owned receipts off the UI thread. Pagination is explicit
// because a workspace can have sparse historical requests amongst many messages.
func (a *App) loadDesktopReceipts(reset bool) {
	m := a.bgTaskState()
	box := &m.inbox
	if reset {
		box.receiptGeneration++
		box.receiptBefore = 0
		box.receiptBeforeTool = 0
		box.receipts = nil
		box.receiptLoading = false
		box.receiptLoaded = false
		box.receiptDisplay = 60
	}
	if box.receiptLoading {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		box.receiptUnavailable = true
		m.rev++
		a.refreshModel()
		return
	}
	box.receiptLoading = true
	box.receiptUnavailable = false
	m.rev++
	a.refreshModel()
	generation, before, beforeTool := box.receiptGeneration, box.receiptBefore, box.receiptBeforeTool
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
		defer cancel()
		var page channels.InputReceiptPage
		err := client.CallRPCContext(ctx, protocol.MethodChannelsInputReceipts, map[string]any{"before_id": before, "before_tool": beforeTool}, &page)
		a.post(func() {
			if a.bgTaskState() != m || box.receiptGeneration != generation {
				return
			}
			box.receiptLoading = false
			if err != nil {
				box.receiptUnavailable = true
			} else {
				box.receiptLoaded = true
				box.receiptBefore = page.NextBeforeID
				box.receiptBeforeTool = page.NextBeforeTool
				box.receipts = append(box.receipts, page.Items...)
				if len(box.receipts) > 1000 {
					box.receipts = box.receipts[:1000]
				}
			}
			m.rev++
			a.refreshModel()
		})
	}()
}

func (a *App) sortedDesktopPending() []channelPendingApproval {
	items := a.channelPendingApprovals()
	sort.Slice(items, func(i, j int) bool {
		left, right := items[i], items[j]
		if left.ChannelID != right.ChannelID {
			return left.ChannelID < right.ChannelID
		}
		if left.TopicID != right.TopicID {
			return left.TopicID < right.TopicID
		}
		return left.MemberID < right.MemberID
	})
	return items
}
