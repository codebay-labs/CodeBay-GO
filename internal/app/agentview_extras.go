package app

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func exportThreadMarkdown(tab *Tab) string {
	var b strings.Builder
	for _, e := range tab.agentEntries {
		switch e.Kind {
		case acp.EntryUser:
			b.WriteString("## User\n\n")
			b.WriteString(strings.TrimSpace(acp.StripNextHintInstruction(e.Text)))
			b.WriteString("\n\n")
		case acp.EntryAgent:
			b.WriteString("## Assistant\n\n")
			b.WriteString(strings.TrimSpace(acp.StripNextHintTags(e.Text)))
			b.WriteString("\n\n")
		case acp.EntryError:
			b.WriteString("> **Error**: " + strings.TrimSpace(e.Text) + "\n\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// agentStatusBanners renders lifecycle/connectivity banners at the top of the
// conversation: dormant resume prompt, daemon disconnected, failed/exited
// agent, and cross-tab pending approvals inbox.
func (a *App) agentStatusBanners(tab *Tab) {
	watchUI(func() string {
		client := a.agentClientFor(tab)
		connected := true
		if client != nil {
			connected = client.Connected()
		}
		return fmt.Sprintf("%p|%v|%d|%s|%s|%t|%t", tab, tab.agentStatus, tab.agentExitCode, tab.agentError, tab.remote, a.agentDisconnected, connected)
	}, func(string) { a.agentStatusBannersView(tab) })
}

func (a *App) agentStatusBannersView(tab *Tab) {
	p := a.palette
	if tab.agentStatus == acpservice.StatusDormant {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 14), s.Gap(8), s.Align(s.Center), s.Background(p.Raised)).Children(func() {
			ui.Text(t("上次会话已休眠，发消息或点击即可继续。", "Previous session is dormant; send a message or click to resume.")).
				Style(s.FontSize(11.5), s.TextColor(p.Muted), s.Grow(1))
			wake := ui.ButtonBase().Style(s.Height(22), s.Padding(0, 9), panelPrimaryStyle(p)).
				Label(t("唤醒会话", "Resume session"))
			wake.Children(func() {
				ui.Text(t("继续会话", "Resume")).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.primaryInk()))
			})
			wake.OnClick(func() {
				a.agentWakeDormant(tab, "", nil)
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
	}
	client := a.agentClientFor(tab)
	disconnected := (tab.remote == "" && a.agentDisconnected) || (client != nil && !client.Connected())
	if disconnected {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 14), s.Gap(8), s.Align(s.Center), s.Background(mixColor(p.Surface, p.Amber, 0.12))).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(p.Amber))
			}
			ui.Text(t("与后台服务断开连接，正在自动重连…", "Disconnected from daemon; reconnecting…")).
				Style(s.FontSize(11.5), s.TextColor(p.Ink), s.Grow(1))
			if client != nil {
				ui.Button(t("立即重连", "Reconnect now")).Style(s.FontSize(11)).OnClick(func() {
					client.ReconnectNow()
				})
			}
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Amber))
	}
	if tab.agentStatus == acpservice.StatusFailed || tab.agentStatus == acpservice.StatusClosed {
		msg := t("Agent 会话已结束", "Agent session ended")
		if tab.agentExitCode == 130 {
			msg = t("Agent 已中断 (exit 130)", "Agent interrupted (exit 130)")
		} else if tab.agentExitCode != 0 {
			msg = fmt.Sprintf(t("Agent 异常退出 (exit %d)", "Agent exited (code %d)"), tab.agentExitCode)
		}
		if tab.agentError != "" {
			msg += " · " + a.agentErrorText(tab)
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 14), s.Gap(8), s.Align(s.Center), s.Background(mixColor(p.Surface, p.Red, 0.10))).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(p.Red))
			}
			ui.Text(msg).Style(s.FontSize(11.5), s.TextColor(p.Red), s.Grow(1), s.MaxLines(2), s.Ellipsis("…")).Tooltip(msg)
			if last := agentLastUserPrompt(tab); last != "" {
				panelPrimaryButton(t("重试", "Retry")).Style(s.FontSize(11)).OnClick(func() {
					a.agentRetryPrompt(tab, last)
				})
			}
			ui.Button(t("重启会话", "Restart")).Style(s.FontSize(11)).OnClick(func() {
				a.agentRestartSession(tab)
			})
			ui.Button(t("日志", "Logs")).Style(s.FontSize(11)).OnClick(func() {
				tab.agentStderrOpen = !tab.agentStderrOpen
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Red))
	}
}

// approvalSnackbar is one bottom-right pending-approval card. It surfaces
// background ACP tabs and channel members waiting for input across every
// workspace mode, with direct allow/reject actions instead of a top banner.
type approvalSnackbar struct {
	key, heading, title, meta, summary string
	allowLabel, rejectLabel, viewLabel string
	onAllow, onReject, onView          func()
}

type approvalChoice struct {
	label, optionID string
}

func approvalAllowChoice(req acp.PermissionRequest) (approvalChoice, bool) {
	if len(req.Options) == 0 {
		return approvalChoice{label: t("允许", "Allow"), optionID: "allow_once"}, true
	}
	var fallback *acp.PermissionOption
	for i := range req.Options {
		opt := &req.Options[i]
		label := permissionOptionLabel(*opt)
		if label == "" {
			label = t("允许", "Allow")
		}
		if strings.EqualFold(opt.Kind, "allow_once") {
			return approvalChoice{label: label, optionID: opt.OptionID}, true
		}
		if fallback == nil && strings.HasPrefix(strings.ToLower(opt.Kind), "allow") {
			fallback = opt
		}
	}
	if fallback != nil {
		label := permissionOptionLabel(*fallback)
		if label == "" {
			label = t("允许", "Allow")
		}
		return approvalChoice{label: label, optionID: fallback.OptionID}, true
	}
	return approvalChoice{}, false
}

func approvalRejectChoice(req acp.PermissionRequest) approvalChoice {
	for _, opt := range req.Options {
		if strings.Contains(strings.ToLower(opt.Kind), "reject") {
			label := permissionOptionLabel(opt)
			if label == "" {
				label = t("拒绝", "Reject")
			}
			return approvalChoice{label: label, optionID: opt.OptionID}
		}
	}
	return approvalChoice{label: t("拒绝", "Reject")}
}

// approvalSnackbars renders pending approvals bottom-right, excluding the
// conversation/topic already showing its inline approval UI.
func (a *App) approvalSnackbars() {
	c := ui.Current()
	const maxShown = 3
	exclude := ""
	if a.showsAgent() {
		exclude = a.activeTab
	}
	var items []approvalSnackbar
	tabs, _ := a.pendingApprovalSummary()
	for _, ot := range tabs {
		if ot.ID == exclude {
			continue
		}
		item := approvalSnackbar{
			key:   "agent:" + ot.ID,
			title: agentSessionDisplayTitle(ot),
			meta:  a.agentNotifySubtitle(ot),
		}
		viewTarget := ot
		item.onView = func() {
			fromMode, fromProject := a.mode(), a.activeProject
			a.jumpToAgentTab(viewTarget.ID)
			if fromMode != workspace.Agent {
				a.recordReturnAnchor(fromMode, fromProject)
			}
		}
		if req := ot.agentRequest; req != nil {
			pending := max(1, ot.agentRequestPending)
			if pending > 1 {
				item.heading = fmt.Sprintf(t("需要你的审批 (1/%d)", "Approval needed (1/%d)"), pending)
			} else {
				item.heading = t("需要你的审批", "Approval needed")
			}
			item.summary = agentApprovalSummary(req.Request)
			if allow, ok := approvalAllowChoice(req.Request); ok {
				item.allowLabel = allow.label
				optionID := allow.optionID
				target := ot
				item.onAllow = func() { a.agentApprove(target, optionID) }
			}
			reject := approvalRejectChoice(req.Request)
			item.rejectLabel = reject.label
			optionID := reject.optionID
			target := ot
			item.onReject = func() { a.agentApprove(target, optionID) }
			item.viewLabel = t("查看", "View")
		} else if elicit := ot.agentElicit; elicit != nil {
			pending := max(1, ot.agentElicitPending)
			if pending > 1 {
				item.heading = fmt.Sprintf(t("等待你的回答 (%d)", "Response needed (%d)"), pending)
			} else {
				item.heading = t("等待你的回答", "Response needed")
			}
			item.summary = agentElicitSummary(elicit.Request)
			item.viewLabel = t("查看并回答", "View & answer")
		} else {
			continue
		}
		items = append(items, item)
	}
	for _, it := range a.channelPendingApprovals() {
		if a.mode() == workspace.Channels && a.activeChannelID() == it.ChannelID && a.channels != nil && a.channels.activeTopicID == it.TopicID {
			continue
		}
		memberName := it.MemberLabel
		if memberName == "" {
			memberName = it.Handle
		}
		item := approvalSnackbar{
			key:   "channel:" + it.ChannelID + ":" + it.TopicID + ":" + it.MemberID,
			title: memberName,
			meta:  fmt.Sprintf("#%s / %s", it.ChannelName, it.TopicTitle),
		}
		channelID, topicID, memberID := it.ChannelID, it.TopicID, it.MemberID
		item.onView = func() {
			a.jumpToMode(workspace.Channels, "")
			a.selectTopic(channelID, topicID)
		}
		if req := it.Request; req != nil {
			pending := max(1, it.PendingCount)
			if pending > 1 {
				item.heading = fmt.Sprintf(t("群聊成员需要审批 (%d)", "Group member needs approval (%d)"), pending)
			} else {
				item.heading = t("群聊成员需要审批", "Group member needs approval")
			}
			item.summary = agentApprovalSummary(req.Request)
			if id, ok := pickChannelPermissionOption(req.Request.Options, "allow_once"); ok && id != "" {
				for _, opt := range req.Request.Options {
					if opt.OptionID == id {
						item.allowLabel = permissionOptionLabel(opt)
						item.onAllow = func() { a.channelApproveRequest(channelID, topicID, memberID, req.ID, id) }
						break
					}
				}
			}
			reject := approvalRejectChoice(req.Request)
			item.rejectLabel = reject.label
			optionID := reject.optionID
			item.onReject = func() { a.channelApproveRequest(channelID, topicID, memberID, req.ID, optionID) }
			item.viewLabel = t("查看", "View")
		} else if elicit := it.Elicit; elicit != nil {
			item.heading = t("群聊成员等待回答", "Group member needs response")
			item.summary = agentElicitSummary(elicit.Request)
			item.viewLabel = t("查看并回答", "View & answer")
		} else {
			continue
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return
	}
	more := 0
	if len(items) > maxShown {
		more = len(items) - maxShown
		items = items[:maxShown]
	}
	right := float32(16)
	if a.mode() == workspace.Code && !a.centerChat() && !a.editorCollapsed {
		w := c.Size().Peek().Width
		right = min(right+a.resolvedDockWidth(), max(right, w-380))
	}
	ui.Column().Key("approval-snackbars").Style(s.Position(s.Absolute), s.Bottom(16), s.Right(right), s.Width(dialogWidth(360, 32)), s.Gap(8)).PassThrough(true).Children(func() {
		for _, item := range items {
			a.approvalSnackbarCard(item)
		}
		if more > 0 {
			ui.Textf(t("还有 %d 项待审批", "%d more pending"), more).
				Style(s.FontSize(metaFont), s.TextColor(a.palette.Muted), s.TextAlign(s.End))
		}
	})
}

func (a *App) approvalSnackbarCard(item approvalSnackbar) {
	p := a.palette
	ui.Column().Key("approval-snackbar:"+item.key).Style(s.Width(dialogWidth(360, 32)), s.Padding(10, 12), s.Gap(7), floatingPanel(p), s.BorderColor(mixColor(p.Hairline, p.Amber, 0.50))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Width(22), s.Height(22), s.Radius(7), s.Justify(s.Center), s.Align(s.Center), s.Background(mixColor(p.Surface, p.Amber, 0.16))).Children(func() {
				if svg := Chrome("lock"); svg != nil {
					ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Amber))
				}
			})
			ui.Text(item.heading).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(p.Amber), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
		})
		ui.Text(item.title).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(item.title)
		if item.meta != "" {
			ui.Text(item.meta).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.SingleLine(true), s.Ellipsis("…")).Tooltip(item.meta)
		}
		if item.summary != "" {
			if strings.HasPrefix(item.summary, "$ ") {
				ui.Text(item.summary).Style(s.Font(homeMonoFont), s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(3), s.Ellipsis("…")).Tooltip(item.summary)
			} else {
				ui.Text(item.summary).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(3), s.Ellipsis("…")).Tooltip(item.summary)
			}
		}
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
			if item.onAllow != nil && item.allowLabel != "" {
				a.agentApprovalActionButton(item.allowLabel, "", true, item.onAllow)
			}
			if item.onReject != nil && item.rejectLabel != "" {
				a.agentApprovalActionButton(item.rejectLabel, "", false, item.onReject)
			}
			ui.Spacer()
			if item.onView != nil && item.viewLabel != "" {
				a.agentApprovalActionButton(item.viewLabel, "", false, item.onView)
			}
		})
	})
}

// agentFindBar lets the user search across timeline entries (⌘F) and jump
// directly to matching rows in the virtual list.
func (a *App) agentFindBar(tab *Tab) {
	watchUI(func() string {
		if tab.agentFindOpen {
			return "open"
		}
		return ""
	}, func(string) { a.agentFindBarView(tab) })
}

func (a *App) agentFindBarView(tab *Tab) {
	if !tab.agentFindOpen {
		return
	}
	p := a.palette
	findMatches := func() []int {
		items := agentTimelineItems(tab.agentEntries)
		query := strings.ToLower(strings.TrimSpace(tab.agentFindQuery))
		var out []int
		if query != "" {
			for rowIdx, it := range items {
				if agentItemMatches(tab.agentEntries[it.start:it.end], query) {
					out = append(out, rowIdx)
				}
			}
		}
		tab.agentFindMatches = out
		return out
	}
	jumpTo := func(delta int) {
		matches := findMatches()
		if len(matches) == 0 || tab.agentList == nil {
			return
		}
		tab.agentFindIdx = (tab.agentFindIdx + delta + len(matches)) % len(matches)
		tab.agentList.ScrollTo(matches[tab.agentFindIdx], s.Center)
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(6, 14), s.Gap(8), s.Align(s.Center), s.Background(p.Raised)).Children(func() {
		if svg := Chrome("search"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Faint))
		}
		in := ui.TextInputBase(bindUI(&tab.agentFindQuery))
		in.
			Placeholder(t("在当前会话中搜索消息或工具输出…", "Search messages and tool output in this thread…")).Key("agent-find").AutoFocus().Style(s.Grow(1), s.FontSize(12), s.PlaceholderColor(p.Faint))
		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEscape:
				tab.agentFindOpen = false
				tab.agentFindQuery = ""
				return true
			case ui.KeyEnter:
				if k.Mods == ui.Shift {
					jumpTo(-1)
				} else {
					jumpTo(1)
				}
				return true
			}
			return false
		})
		watchUI(func() string {
			return fmt.Sprintf("%s|%d|%d", tab.agentFindQuery, len(tab.agentEntries), tab.agentFindIdx)
		}, func(string) {
			matches := findMatches()
			if len(matches) == 0 {
				tab.agentFindIdx = 0
			} else if tab.agentFindIdx >= len(matches) {
				tab.agentFindIdx = 0
			}
			countLabel := "0/0"
			if len(matches) > 0 {
				countLabel = fmt.Sprintf("%d/%d", tab.agentFindIdx+1, len(matches))
			}
			ui.Text(countLabel).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Faint))
			a.chromeButton("chevron-up", 22, t("上一处", "Previous match"), false, func() { jumpTo(-1) })
			a.chromeButton("chevron-down", 22, t("下一处", "Next match"), false, func() { jumpTo(1) })
		})
		a.chromeButton("x", 22, t("关闭搜索", "Close find"), false, func() {
			tab.agentFindOpen = false
			tab.agentFindQuery = ""
		})
	})
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
}

func agentItemMatches(entries []acp.Entry, q string) bool {
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Text), q) {
			return true
		}
		if e.Tool != nil {
			if strings.Contains(strings.ToLower(e.Tool.Title), q) ||
				strings.Contains(strings.ToLower(e.Tool.Command), q) ||
				strings.Contains(strings.ToLower(e.Tool.Output), q) {
				return true
			}
		}
		for _, item := range e.Plan {
			if strings.Contains(strings.ToLower(item.Content), q) {
				return true
			}
		}
	}
	return false
}

// agentStderrDrawer displays buffered process stderr lines on demand so slow
// npx startups or adapter crashes are immediately diagnosable.
func (a *App) agentStderrDrawer(tab *Tab) {
	watchUI(func() string {
		if !tab.agentStderrOpen {
			return ""
		}
		return strings.Join(tab.agentStderr, "\n")
	}, func(string) { a.agentStderrDrawerView(tab) })
}

func (a *App) agentStderrDrawerView(tab *Tab) {
	if !tab.agentStderrOpen {
		return
	}
	p := a.palette
	body := strings.Join(tab.agentStderr, "\n")
	if body == "" {
		body = t("暂无 stderr 日志输出。", "No stderr output captured yet.")
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 14), s.Gap(6), s.Background(p.Raised)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Textf(t("进程诊断日志 stderr (%d 行)", "Process stderr log (%d lines)"), len(tab.agentStderr)).
				Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(p.Muted), s.Grow(1))
			a.agentCopyButton(tab, t("复制日志", "Copy log"), body)
			a.chromeButton("x", 20, t("收起", "Close"), false, func() { tab.agentStderrOpen = false })
		})
		ui.ScrollView().TrackScroll(a.scrollState("agent-stderr:"+tab.ID)).Style(s.MaxHeight(140), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(6), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				ui.Text(body).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(p.Muted)).Selectable()
			})
		})
	})
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
}

// agentLatestPlan extracts the most recent plan entry in the timeline so it can
// stay pinned in view above the composer even after dozens of steps scroll by.
func agentLatestPlan(entries []acp.Entry) []acp.PlanItem {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Kind == acp.EntryPlan && len(entries[i].Plan) > 0 {
			return entries[i].Plan
		}
	}
	return nil
}

// agentContextTray collapses Plan, background Jobs/Agents, turn Changes, and
// the scroll-to-latest pill into a single 28px pill row above the composer,
// opening at most one mutually-exclusive drawer on click. This keeps 65%+ of
// the viewport dedicated to the conversation transcript instead of stacking
// four separate boxes.
func (a *App) agentContextTray(tab *Tab) {
	watchUI(func() string {
		plan := agentLatestPlan(tab.agentEntries)
		pending := 0
		if agentInspectorKind(tab) != agentInspectorDiff || a.dockCollapsed {
			pending = diffNotesCount()
		}
		atEnd := true
		if tab.agentList != nil {
			atEnd = tab.agentList.AtEnd()
		}
		return fmt.Sprintf("%v|%v|%v|%v|%v|%d|%s|%s|%t", plan, tab.agentJobs, tab.agentAgents, tab.agentChanges, tab.agentUsage, pending, tab.agentTrayOpen, agentInspectorKind(tab), atEnd)
	}, func(string) { a.agentContextTrayView(tab) })
}

func (a *App) agentContextTrayView(tab *Tab) {
	plan := agentLatestPlan(tab.agentEntries)
	hasPlan := len(plan) > 0
	hasAct := len(tab.agentJobs) > 0 || len(tab.agentAgents) > 0
	hasChanges := len(tab.agentChanges) > 0
	hasUsage := tab.agentUsage != nil && tab.agentUsage.Size > 0
	pendingNotes := 0
	if agentInspectorKind(tab) != agentInspectorDiff || a.dockCollapsed {
		pendingNotes = diffNotesCount()
	}
	showLatest := tab.agentList != nil && !tab.agentList.AtEnd() && tab.agentUnread > 0

	if !hasPlan && !hasAct && !hasChanges && !hasUsage && pendingNotes == 0 && !showLatest {
		return
	}
	// Auto-clear stale open drawer if its data vanished.
	if (tab.agentTrayOpen == "plan" && !hasPlan) ||
		(tab.agentTrayOpen == "activity" && !hasAct) ||
		(tab.agentTrayOpen == "changes" && !hasChanges) {
		tab.agentTrayOpen = ""
	}

	p := a.palette
	toggle := func(name string) {
		if tab.agentTrayOpen == name {
			tab.agentTrayOpen = ""
		} else {
			tab.agentTrayOpen = name
		}
	}

	ui.Column().Style(s.Width(s.Fill), s.Padding(2, 16, 2, 16), s.Gap(4), s.Align(s.Center)).Children(func() {
		// Expanded drawer renders above the single pill row.
		switch tab.agentTrayOpen {
		case "plan":
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(agentColumnWidth), s.Padding(8, 12), s.Gap(5), s.Radius(agentCardRadius), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				for _, item := range plan {
					ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
						ui.Text(planMark(item.Status)).Style(s.FontSize(11.5), s.TextColor(planColor(p, item.Status)))
						ink := p.Muted
						if item.Status == "in_progress" {
							ink = p.Ink
						}
						ui.Text(item.Content).Style(s.FontSize(11.5), s.TextColor(ink), s.Grow(1))
					})
				}
			})
		case "activity":
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(agentColumnWidth), s.Padding(7, 12), s.Gap(5), s.Radius(agentCardRadius), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				for _, job := range tab.agentJobs {
					agentActivityRow(p, "terminal", job)
				}
				for _, agent := range tab.agentAgents {
					agentActivityRow(p, "sparkles", agent)
				}
			})
		case "changes":
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(agentColumnWidth), s.Padding(6, 10), s.Gap(2), s.Radius(agentCardRadius), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
				for _, f := range tab.agentChanges {
					row := ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 6), s.Gap(6), s.Radius(6), s.Align(s.Center))
					row.Style(s.Hover(s.Background(p.Hover)))
					row.Children(func() {
						ui.Text(f.Path).Style(s.Font(homeMonoFont), s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
						ui.Textf("+%d", f.Added).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Green))
						ui.Textf("−%d", f.Removed).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Red))
						a.agentFooterAction(t("分屏", "Split"), t("在右侧并排审阅", "Open side-by-side"), func() {
							a.agentOpenSplitDiff(tab, f.Path, f.Area)
							tab.agentTrayOpen = ""
						})
					})
					row.OnClick(func() {
						a.agentOpenChange(tab, f.Path, f.Area)
					})
				}
			})
		}

		// Single compact pill row (adapts cleanly to narrow inspector width).
		narrow := agentInspectorKind(tab) != agentInspectorOverview && !a.dockCollapsed
		ui.Row().Style(s.Width(s.Fill), s.MaxWidth(agentColumnWidth), s.Gap(6), s.Align(s.Center)).Children(func() {
			if hasPlan {
				done := 0
				activeText := ""
				for _, item := range plan {
					if item.Status == "completed" {
						done++
					} else if item.Status == "in_progress" && activeText == "" {
						activeText = item.Content
					}
				}
				active := tab.agentTrayOpen == "plan"
				pill := a.agentTrayPill(active, t("任务计划", "Plan"), func() { toggle("plan") })
				if activeText != "" {
					pill.Tooltip(activeText)
				}
				pill.Children(func() {
					if svg := Chrome("list"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Brand))
					}
					ui.Textf(t("任务计划 %d/%d", "Plan %d/%d"), done, len(plan)).
						Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.Ink), s.NoShrink(true))
					if activeText != "" && !narrow && !active && !showLatest {
						ui.Text("· "+activeText).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.MaxWidth(120), s.SingleLine(true), s.Ellipsis("…"))
					}
				})
			}
			if hasAct {
				liveCount := 0
				for _, j := range tab.agentJobs {
					if j.Status == "running" || j.Status == "stopping" {
						liveCount++
					}
				}
				for _, ag := range tab.agentAgents {
					if ag.Status == "running" {
						liveCount++
					}
				}
				total := len(tab.agentJobs) + len(tab.agentAgents)
				active := tab.agentTrayOpen == "activity"
				pill := a.agentTrayPill(active, t("后台任务", "Activities"), func() { toggle("activity") })
				pill.Children(func() {
					if liveCount > 0 {
						ui.Text(agentSpinnerFrame()).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(p.Amber))
						ui.Textf(t("%d 运行中", "%d running"), liveCount).Style(s.FontSize(11), s.TextColor(p.Ink))
					} else {
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(p.Green))
						ui.Textf(t("%d 任务完成", "%d done"), total).Style(s.FontSize(11), s.TextColor(p.Muted))
					}
				})
			}
			if hasChanges {
				active := tab.agentTrayOpen == "changes"
				pill := a.agentTrayPill(active, t("本轮改动", "Turn changes"), func() { toggle("changes") })
				pill.Children(func() {
					if svg := Chrome("git-branch"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Muted))
					}
					ui.Textf(t("%d 文件", "%d files"), len(tab.agentChanges)).Style(s.FontSize(11), s.TextColor(p.Ink))
					ui.Textf("+%d", tab.agentChangesAdded).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(p.Green))
					ui.Textf("−%d", tab.agentChangesRemoved).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(p.Red))
				})
			}
			ui.Spacer()
			if pendingNotes > 0 {
				notesBtn := ui.ButtonBase().Style(s.Height(24), s.Padding(0, 9), s.Gap(5), s.NoShrink(true), panelPrimaryStyle(p)).Label(t("发送批注", "Send notes")).
					Tooltip(t("将所有 Diff 审阅批注发给当前 Agent", "Send all diff review notes to this agent"))
				notesBtn.Children(func() {
					if svg := Chrome("note"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.primaryInk()))
					}
					ui.Textf(t("发批注 (%d)", "Notes (%d)"), pendingNotes).
						Style(s.FontSize(10.5), s.FontWeight(500), s.TextColor(p.primaryInk()))
				})
				notesBtn.OnClick(func() {
					a.agentSendReviewNotes(tab.ProjectID, nil)
				})
			}
			if hasUsage {
				a.agentTrayUsagePill(tab)
			}
			if showLatest {
				latest := ui.ButtonBase().Style(s.Height(24), s.Padding(0, 9), s.Radius(12), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Label(t("回最新", "Jump to latest"))
				latest.Style(s.Hover(s.Background(p.Hover)))
				latest.Children(func() {
					ui.Text(t("↓ 回最新", "↓ Latest")).Style(s.FontSize(10.5), s.FontWeight(500), s.TextColor(p.Brand))
				})
				latest.OnClick(func() {
					tab.agentList.ScrollToEnd()
					tab.agentUnread = 0
				})
			}
		})
	})
}

// agentTrayUsagePill shows context usage as a compact tool pill above the
// composer; once usage crosses 75% (or whenever clicked with a /compact
// command available), it offers one-click context compaction in the same pill.
func (a *App) agentTrayUsagePill(tab *Tab) {
	p := a.palette
	u := tab.agentUsage
	ratio := float64(u.Used) / float64(u.Size)
	pct := int(ratio * 100)
	color := p.Faint
	dotColor := p.Faint
	if ratio >= 0.90 {
		color = p.Red
		dotColor = p.Red
	} else if ratio >= 0.75 {
		color = p.Amber
		dotColor = p.Amber
	}
	compactCmd := ""
	for _, cmd := range tab.agentCommands {
		if strings.EqualFold(cmd.Name, "compact") {
			compactCmd = cmd.Name
			break
		}
	}
	tip := fmt.Sprintf(t("上下文用量 %s (%d%%)", "Context %s (%d%%)"), agentTokens(u), pct)
	if u.Cost != nil {
		tip += " · " + formatCost(u.Cost)
	}
	if compactCmd != "" {
		tip += t(" · 点击压缩上下文", " · click to compact context")
	}
	border := p.Hairline
	if ratio >= 0.75 && compactCmd != "" {
		border = mixColor(p.Hairline, dotColor, 0.35)
	}
	pill := ui.ButtonBase().Style(s.Height(24), s.Padding(0, 8), s.Gap(5), s.Radius(7), s.NoShrink(true), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(border)).Label(t("上下文用量", "Context usage")).Tooltip(tip)
	if compactCmd != "" {
		pill.Style(s.Hover(s.Background(p.ChipHover)))
	}
	pill.Children(func() {
		ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(dotColor))
		ui.Textf("%d%%", pct).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(color))
		if ratio >= 0.75 && compactCmd != "" {
			ui.Text("· "+t("压缩", "Compact")).Style(s.FontSize(10.5), s.FontWeight(500), s.TextColor(color))
		}
	})
	pill.OnClick(func() {
		if compactCmd != "" {
			tab.agentSlashCmd = compactCmd
			tab.agentDraft = ""
			a.agentSend(tab)
		}
	})
}

func (a *App) agentTrayPill(active bool, label string, onClick func()) ui.Element {
	p := a.palette
	pill := ui.ButtonBase().Style(s.Height(24), s.Padding(0, 8), s.Gap(5), s.Radius(7), s.NoShrink(true), s.BorderWidth(1), s.BorderColor(p.Hairline)).Label(label)

	switch {
	case active:
		pill.Style(s.Background(p.SelectedRow))
	default:
		pill.Style(s.Background(p.Surface))
		pill.Style(s.Hover(s.Background(p.ChipHover)))
	}
	pill.OnClick(func() {
		onClick()
	})
	return pill
}

// agentInlineDiffPreview renders a compact colour-coded unified diff block
// inside tool drawers and approval prompts; clicking its header opens the file
// side-by-side in the split diff viewer.
func (a *App) agentInlineDiffPreview(tab *Tab, d acp.ToolDiff, maxLines int) {
	if d.Patch == "" {
		return
	}
	p := a.palette
	lines := strings.Split(d.Patch, "\n")
	clipped := false
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
		clipped = true
	}
	ui.Column().Style(s.Width(s.Fill), s.Radius(6), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Overflow(s.Clip)).Children(func() {
		head := ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(6), s.Align(s.Center)).Tooltip(d.Path)
		if tab != nil {
			head.Style(s.Hover(s.Background(p.Hover)))
		}
		head.Children(func() {
			if svg := Chrome("note"); svg != nil {
				ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
			}
			ui.Text(shortPath(d.Path)).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
			ui.Textf("+%d", d.Added).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Green))
			ui.Textf("−%d", d.Removed).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Red))
			if tab != nil {
				if svg := Chrome("columns"); svg != nil {
					ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
				}
			}
		})
		head.OnClick(func() {
			if tab != nil {
				a.agentOpenSplitDiffWithPatch(tab, d.Path, "unstaged", d.Patch)
			}
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
		ui.ScrollView().TrackScroll(a.scrollState("agent-inline-diff:"+d.Path)).Style(s.MaxHeight(180), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(4, 0)).Children(func() {
				for _, line := range lines {
					row := ui.Row().Style(s.Width(s.Fill), s.Padding(1, 8))
					ink := p.Muted
					switch {
					case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
						ink = p.Green
						row.Style(s.Background(mixColor(p.Raised, p.Green, 0.10)))
					case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
						ink = p.Red
						row.Style(s.Background(mixColor(p.Raised, p.Red, 0.10)))
					case strings.HasPrefix(line, "@@"):
						ink = p.Brand
						row.Style(s.Background(mixColor(p.Raised, p.Brand, 0.06)))
					}
					row.Children(func() {
						ui.Text(line).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(ink)).Selectable()
					})
				}
				if clipped {
					ui.Text(t("… 点击上方文件在分屏 Diff 中查看完整改动", "… click file chip above for full split diff")).
						Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Padding(3, 8))
				}
			})
		})
	})
}

// agentSplitDiffFace renders the side-by-side diff review panel inside the
// right dock (expanded=false).
func (a *App) agentSplitDiffFace(tab *Tab) {
	a.agentSplitDiffFaceBody(tab, false)
}

// agentSplitDiffFaceBody draws the Agent Diff review inspector body, either in
// the side dock or in the temporary full-width expanded overlay.
func (a *App) agentSplitDiffFaceBody(tab *Tab, expanded bool) {
	p := a.palette
	title := filepath.Base(tab.agentSplitDiffPath)
	if title == "" || title == "." {
		title = tab.agentSplitDiffPath
	}
	ui.Row().Style(s.Height(30), s.Align(s.Center), s.Gap(6)).Children(func() {
		if svg := FileIcon(tab.agentSplitDiffPath, false, false, p.Dark); svg != nil {
			ui.Image(svg).Style(s.Width(14), s.Height(14))
		}
		ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…")).Tooltip(tab.agentSplitDiffPath)
		if tab.agentSplitDiff != nil {
			ui.Textf("+%d −%d", tab.agentSplitDiff.AddedLines(), tab.agentSplitDiff.RemovedLines()).
				Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.NoShrink(true))
		}
		if expanded {
			sideBy := tab.agentSplitDiffSideBy
			layoutLbl := t("双栏", "Split")
			if sideBy {
				layoutLbl = t("统一", "Unified")
			}
			ui.Button(layoutLbl).Style(s.FontSize(metaFont), s.Height(panelCompactHeight)).OnClick(func() {
				tab.agentSplitDiffSideBy = !tab.agentSplitDiffSideBy
			})
		}
		if tab.agentSplitDiffPath != "" {
			ui.Button(t("在 Code 编辑 ↗", "Edit ↗")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight)).OnClick(func() {
				a.agentPromoteToCode(tab, tab.agentSplitDiffPath, 0)
			})
			ui.Button(t("在 Git 打开 ↗", "Open in Git ↗")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight)).OnClick(func() {
				a.agentPromoteToGit(tab, tab.agentSplitDiffPath, tab.agentSplitDiffArea)
			})
		}
	})
	// When the turn touched multiple files, show a quiet single-click file
	// selector matching agentGitFace's row language (p.SelectedRow / p.Hover).
	// Show up to 3 files inline (always including the active file) and fold any
	// remainder into a compact overflow menu so the strip never clips.
	if len(tab.agentChanges) > 1 {
		shown := tab.agentChanges
		hasMore := len(shown) > 3
		if hasMore {
			picked := make([]acpservice.FileStat, 0, 3)
			activeInFirst := false
			for i := 0; i < 3; i++ {
				if shown[i].Path == tab.agentSplitDiffPath {
					activeInFirst = true
				}
				picked = append(picked, shown[i])
			}
			if !activeInFirst {
				for _, f := range shown[3:] {
					if f.Path == tab.agentSplitDiffPath {
						picked[2] = f
						break
					}
				}
			}
			shown = picked
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
			for _, f := range shown {
				active := f.Path == tab.agentSplitDiffPath
				item := ui.Row().Style(s.Height(26), s.Padding(0, 8), s.Gap(5), s.Radius(6), s.Align(s.Center)).Tooltip(f.Path)
				switch {
				case active:
					item.Style(s.Background(p.SelectedRow))
				default:
					item.Style(s.Hover(s.Background(p.Hover)))
				}
				item.Children(func() {
					ink := p.Muted
					if active {
						ink = p.Ink
					}
					ui.Text(filepath.Base(f.Path)).Style(s.FontSize(11), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(120))
					ui.Textf("+%d", f.Added).Style(s.FontSize(metaFont), s.TextColor(p.Green))
					ui.Textf("−%d", f.Removed).Style(s.FontSize(metaFont), s.TextColor(p.Red))
				})
				item.OnClick(func() {
					if !active {
						a.agentOpenSplitDiff(tab, f.Path, f.Area)
					}
				})
			}
			if hasMore {
				more := ui.ButtonBase().Style(s.Height(26), s.Padding(0, 7), s.Radius(6), s.NoShrink(true)).
					Label(t("更多文件", "More files"))
				more.Style(s.Hover(s.Background(p.Hover)))
				more.Children(func() {
					ui.Textf("+%d", len(tab.agentChanges)-len(shown)).Style(s.FontSize(10.5), s.TextColor(p.Muted))
				})
				more.PopoverMenuButton(func(m *ui.Menu) {
					for _, f := range tab.agentChanges {
						lbl := fmt.Sprintf("%s  +%d −%d", f.Path, f.Added, f.Removed)
						m.Item(lbl).Checked(f.Path == tab.agentSplitDiffPath).OnClick(func() {
							a.agentOpenSplitDiff(tab, f.Path, f.Area)
						})
					}
				})
			}
		})
	}
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		switch {
		case tab.agentSplitDiffErr != "":
			ui.Column().Style(s.Width(s.Fill), s.Padding(8), s.Gap(8)).Children(func() {
				ui.Text(tab.agentSplitDiffErr).Style(s.FontSize(11), s.TextColor(p.Red))
				if tab.agentSplitDiffPath != "" {
					ui.Button(t("直接打开文件", "Open file")).Style(s.FontSize(11)).OnClick(func() {
						a.agentOpenFile(tab, tab.agentSplitDiffPath)
					})
				}
			})
		case tab.agentSplitDiffBusy || tab.agentSplitDiff == nil:
			ui.Text(t("读取补丁…", "Loading patch…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
		case tab.agentSplitDiff.Binary:
			ui.Text(t("二进制文件，无文本差异。", "Binary file, no textual diff.")).Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(8))
		case tab.agentSplitDiff.HasNoTextualChanges():
			ui.Text(t("该文件当前无文本改动。", "No textual changes in this file.")).Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(8))
		default:
			state := a.agentSplitDiffViewer(tab)
			editor.DiffView(state).Style(s.Grow(1))
		}
	})
	if notes := diffNotesFor(tab.agentSplitDiffPath); len(notes) > 0 {
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
		ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Gap(6), s.Align(s.Center)).Children(func() {
			if svg := Chrome("note"); svg != nil {
				ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
			}
			ui.Textf(t("%d 条审阅批注", "%d review note(s)"), len(notes)).
				Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1))
			a.iconButton("trash", t("清空批注", "Clear notes"), func() {
				if err := a.clearDiffNotes(tab.agentSplitDiffPath); err != nil {
					a.err = err.Error()
				}
			}).Style(s.MinWidth(0))
			sendBtn := ui.ButtonBase().Style(s.Height(24), s.Padding(0, 10), panelPrimaryStyle(p)).
				Label(t("发给 Agent", "Send to Agent")).
				Tooltip(t("将此文件的批注发给当前 Agent 修改", "Send this file's review notes to the active agent"))
			sendBtn.Children(func() {
				ui.Text(t("发给 Agent", "Send to Agent")).
					Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.primaryInk()))
			})
			sendBtn.OnClick(func() {
				a.agentSendReviewNotes(tab.ProjectID, []string{tab.agentSplitDiffPath})
			})
		})
	}
	a.diffNoteDialog()
}

func (a *App) agentSplitDiffViewer(tab *Tab) *editor.DiffState {
	if tab.agentSplitDiffState == nil {
		path := tab.agentSplitDiffPath
		state := &editor.DiffState{
			LineHeight:      diffLineHeight,
			Theme:           a.readOnlyEditorTheme(),
			Indicators:      editor.DiffBars,
			Inline:          editor.DiffInlineWordAlt,
			ContextLines:    3,
			Layout:          editor.DiffUnified,
			Wrap:            true,
			LineSelection:   true,
			OnLineSelection: func(editor.DiffLineRange) {},
			OnGutterButton: func(line editor.DiffLineRange) {
				diffNoteEditor.open = true
				diffNoteEditor.path = path
				diffNoteEditor.side = int(line.Side)
				diffNoteEditor.line = line.Start
				diffNoteEditor.draft = ""
				diffNoteEditor.err = ""
			},
			RenderAnnotation: func(ann editor.DiffAnnotation) {
				a.splitDiffNoteCard(path, ann)
			},
		}
		state.SetPatch(editorPatch(tab.agentSplitDiff))
		tab.agentSplitDiffState = state
	}
	tab.agentSplitDiffState.Theme = a.readOnlyEditorTheme()
	tab.agentSplitDiffState.Font = a.editorFont()
	tab.agentSplitDiffState.TabSize = a.editorTabSize()
	if tab.agentInspectorExpanded && tab.agentSplitDiffSideBy {
		tab.agentSplitDiffState.Layout = editor.DiffSplit
	} else {
		tab.agentSplitDiffState.Layout = editor.DiffUnified
	}
	notes := diffNotesFor(tab.agentSplitDiffPath)
	anns := make([]editor.DiffAnnotation, 0, len(notes))
	for i, n := range notes {
		anns = append(anns, editor.DiffAnnotation{
			Side:   editor.DiffSide(n.Side),
			Line:   n.Line,
			Height: diffNoteHeight(n.Text),
			Key:    diffNoteKey{index: i, text: n.Text},
		})
	}
	tab.agentSplitDiffState.Annotations = anns
	return tab.agentSplitDiffState
}

func (a *App) splitDiffNoteCard(path string, annotation editor.DiffAnnotation) {
	p := a.palette
	key, ok := annotation.Key.(diffNoteKey)
	if !ok {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 6)).Children(func() {
		ui.Row().Style(s.Grow(1), s.Padding(6, 8), s.Gap(8), s.Radius(6), s.Align(s.Center), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
			ui.Box().Style(s.Width(2.5), s.Height(16), s.Radius(1.5), s.Background(p.Brand), s.NoShrink(true))
			ui.Text(key.text).Style(s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(3), s.Ellipsis("…"))
			a.chromeButton("x", 24, t("删除批注", "Delete note"), false, func() {
				if err := a.deleteDiffNote(path, key.index); err != nil {
					a.err = err.Error()
				}
			})
		})
	})
}

// agentTurnDiffModal shows the exact git diff captured from a past turn's
// checkpoint tree.
func (a *App) agentTurnDiffModal(tab *Tab) {
	watchUI(func() string {
		return fmt.Sprintf("%t|%s|%s", tab.agentTurnDiffOpen, tab.agentTurnDiffTitle, tab.agentTurnDiffPatch)
	}, func(string) { a.agentTurnDiffModalView(tab) })
}

func (a *App) agentTurnDiffModalView(tab *Tab) {
	if !tab.agentTurnDiffOpen {
		return
	}
	p := a.palette
	modalUI(&tab.agentTurnDiffOpen, func() {
		ui.Column().Style(s.Width(dialogWidth(780, dialogInsets)), s.MaxHeight(dialogHeight(580, dialogInsets)), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(t("本轮快照 Diff", "Turn checkpoint diff")).Style(desktopDialogTitle(p), s.SingleLine(true))
				if tab.agentTurnDiffTitle != "" {
					ui.Text("· "+tab.agentTurnDiffTitle).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
				} else {
					ui.Spacer()
				}
				a.agentCopyButton(tab, t("复制 Patch", "Copy patch"), tab.agentTurnDiffPatch)
				a.desktopTopButton("x", t("关闭", "Close"), false, func() { tab.agentTurnDiffOpen = false })
			})
			ui.ScrollView().TrackScroll(a.scrollState("agent-turn-diff:"+tab.ID)).Style(s.Grow(1), s.MinHeight(0), s.MaxHeight(480), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(6, 0), s.Radius(6), s.Background(p.Raised)).Children(func() {
					for _, line := range strings.Split(tab.agentTurnDiffPatch, "\n") {
						row := ui.Row().Style(s.Width(s.Fill), s.Padding(1, 8))
						ink := p.Muted
						switch {
						case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
							ink = p.Green
							row.Style(s.Background(mixColor(p.Raised, p.Green, 0.10)))
						case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
							ink = p.Red
							row.Style(s.Background(mixColor(p.Raised, p.Red, 0.10)))
						case strings.HasPrefix(line, "@@"), strings.HasPrefix(line, "diff --git"):
							ink = p.Brand
						}
						row.Children(func() {
							ui.Text(line).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(ink)).Selectable()
						})
					}
				})
			})
		})
	})
}
