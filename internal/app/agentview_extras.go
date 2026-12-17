package app

import (
	"fmt"
	"path/filepath"
	"strings"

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
			b.WriteString(strings.TrimSpace(e.Text))
			b.WriteString("\n\n")
		case acp.EntryAgent:
			b.WriteString("## Assistant\n\n")
			b.WriteString(strings.TrimSpace(e.Text))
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
func (a *App) agentStatusBanners(c *ui.Context, tab *Tab) {
	p := a.palette
	if tab.agentStatus == acpservice.StatusDormant {
		ui.Row(c).FillWidth().Padding(6, 14).Gap(8).AlignItems(ui.Center).
			Background(p.Raised).Children(func() {
			ui.Text(c, t("上次会话已休眠，发消息或点击即可继续。", "Previous session is dormant; send a message or click to resume.")).
				FontSize(11.5).TextColor(p.Muted).Grow(1)
			wake := ui.ButtonBase(c).Height(22).Padding(0, 9).Radius(6).Background(p.Brand).
				Label(t("唤醒会话", "Resume session"))
			wake.Children(func() {
				ui.Text(c, t("继续会话", "Resume")).FontSize(11).FontWeight(500).TextColor(ui.RGB(255, 255, 255))
			})
			if wake.Clicked() {
				a.agentWakeDormant(tab, "", nil)
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
	}
	client := a.agentClientFor(tab)
	disconnected := (tab.remote == "" && a.agentDisconnected) || (client != nil && !client.Connected())
	if disconnected {
		ui.Row(c).FillWidth().Padding(6, 14).Gap(8).AlignItems(ui.Center).
			Background(mixColor(p.Surface, p.Amber, 0.12)).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Amber)
			}
			ui.Text(c, t("与后台服务断开连接，正在自动重连…", "Disconnected from daemon; reconnecting…")).
				FontSize(11.5).TextColor(p.Ink).Grow(1)
			if client != nil {
				if ui.Button(c, t("立即重连", "Reconnect now")).FontSize(11).Clicked() {
					client.ReconnectNow()
				}
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(p.Amber)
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
		ui.Row(c).FillWidth().Padding(6, 14).Gap(8).AlignItems(ui.Center).
			Background(mixColor(p.Surface, p.Red, 0.10)).Children(func() {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Red)
			}
			ui.Text(c, msg).FontSize(11.5).TextColor(p.Red).Grow(1).MaxLines(2).Ellipsis("…").Tooltip(msg)
			if last := agentLastUserPrompt(tab); last != "" {
				if ui.Button(c, t("重试", "Retry")).FontSize(11).
					Background(p.Brand).TextColor(ui.RGB(255, 255, 255)).Clicked() {
					a.agentRetryPrompt(tab, last)
				}
			}
			if ui.Button(c, t("重启会话", "Restart")).FontSize(11).Clicked() {
				a.agentRestartSession(tab)
			}
			if ui.Button(c, t("日志", "Logs")).FontSize(11).Clicked() {
				tab.agentStderrOpen = !tab.agentStderrOpen
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(p.Red)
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
func (a *App) approvalSnackbars(c *ui.Context) {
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
				item.heading = fmt.Sprintf(t("频道成员需要审批 (%d)", "Channel member needs approval (%d)"), pending)
			} else {
				item.heading = t("频道成员需要审批", "Channel member needs approval")
			}
			item.summary = agentApprovalSummary(req.Request)
			if allow, ok := approvalAllowChoice(req.Request); ok {
				item.allowLabel = allow.label
				optionID := allow.optionID
				item.onAllow = func() { a.channelApprove(channelID, topicID, memberID, optionID) }
			}
			reject := approvalRejectChoice(req.Request)
			item.rejectLabel = reject.label
			optionID := reject.optionID
			item.onReject = func() { a.channelApprove(channelID, topicID, memberID, optionID) }
			item.viewLabel = t("查看", "View")
		} else if elicit := it.Elicit; elicit != nil {
			item.heading = t("频道成员等待回答", "Channel member needs response")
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
	if a.mode() == workspace.Code && !a.editorCollapsed {
		w, _ := c.Size()
		right = min(right+a.resolvedDockWidth(), max(right, w-380))
	}
	ui.Column(c).Key("approval-snackbars").Absolute().Bottom(16).Right(right).Width(360).Gap(8).PassThrough().Children(func() {
		for _, item := range items {
			a.approvalSnackbarCard(c, item)
		}
		if more > 0 {
			ui.Text(c, fmt.Sprintf(t("还有 %d 项待审批", "%d more pending"), more)).
				FontSize(10).TextColor(a.palette.Muted).TextAlign(ui.End)
		}
	})
}

func (a *App) approvalSnackbarCard(c *ui.Context, item approvalSnackbar) {
	p := a.palette
	ui.Column(c.Key("approval-snackbar:"+item.key)).Width(360).Padding(10, 12).Gap(7).Radius(12).
		Background(p.Surface).Border(1, mixColor(p.Hairline, p.Amber, 0.50)).
		Shadow(0, 14, 36, 0, p.CardShadow).Children(func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Size(22, 22).Radius(7).Justify(ui.Center).AlignItems(ui.Center).
				Background(mixColor(p.Surface, p.Amber, 0.16)).Children(func() {
				if svg := Chrome("lock"); svg != nil {
					ui.Icon(c, svg).Size(11, 11).TextColor(p.Amber)
				}
			})
			ui.Text(c, item.heading).FontSize(11).Bold().TextColor(p.Amber).Grow(1).
				SingleLine().Ellipsis("…")
		})
		ui.Text(c, item.title).FontSize(12).FontWeight(600).TextColor(p.Ink).
			SingleLine().Ellipsis("…").Tooltip(item.title)
		if item.meta != "" {
			ui.Text(c, item.meta).FontSize(10.5).TextColor(p.Faint).
				SingleLine().Ellipsis("…").Tooltip(item.meta)
		}
		if item.summary != "" {
			if strings.HasPrefix(item.summary, "$ ") {
				ui.Text(c, item.summary).Font(homeMonoFont).FontSize(11).TextColor(p.Muted).
					MaxLines(3).Ellipsis("…").Tooltip(item.summary)
			} else {
				ui.Text(c, item.summary).FontSize(11).TextColor(p.Muted).
					MaxLines(3).Ellipsis("…").Tooltip(item.summary)
			}
		}
		ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			if item.onAllow != nil && item.allowLabel != "" {
				a.agentApprovalActionButton(c, item.allowLabel, "", true, item.onAllow)
			}
			if item.onReject != nil && item.rejectLabel != "" {
				a.agentApprovalActionButton(c, item.rejectLabel, "", false, item.onReject)
			}
			ui.Spacer(c)
			if item.onView != nil && item.viewLabel != "" {
				a.agentApprovalActionButton(c, item.viewLabel, "", false, item.onView)
			}
		})
	})
}

// agentFindBar lets the user search across timeline entries (⌘F) and jump
// directly to matching rows in the virtual list.
func (a *App) agentFindBar(c *ui.Context, tab *Tab) {
	if !tab.agentFindOpen {
		return
	}
	p := a.palette
	items := agentTimelineItems(tab.agentEntries)
	query := strings.ToLower(strings.TrimSpace(tab.agentFindQuery))
	var matches []int
	if query != "" {
		for rowIdx, it := range items {
			if agentItemMatches(tab.agentEntries[it.start:it.end], query) {
				matches = append(matches, rowIdx)
			}
		}
	}
	tab.agentFindMatches = matches
	if len(matches) == 0 {
		tab.agentFindIdx = 0
	} else if tab.agentFindIdx >= len(matches) {
		tab.agentFindIdx = 0
	}
	jumpTo := func(delta int) {
		if len(matches) == 0 || tab.agentList == nil {
			return
		}
		tab.agentFindIdx = (tab.agentFindIdx + delta + len(matches)) % len(matches)
		tab.agentList.ScrollTo(matches[tab.agentFindIdx], ui.Center)
	}
	ui.Row(c).FillWidth().Padding(6, 14).Gap(8).AlignItems(ui.Center).
		Background(p.Raised).Children(func() {
		if svg := Chrome("search"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
		}
		in := ui.TextInputBase(c.Key("agent-find"), &tab.agentFindQuery).Grow(1).FontSize(12).
			Placeholder(t("在当前会话中搜索消息或工具输出…", "Search messages and tool output in this thread…")).
			PlaceholderColor(p.Faint)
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
		countLabel := "0/0"
		if len(matches) > 0 {
			countLabel = fmt.Sprintf("%d/%d", tab.agentFindIdx+1, len(matches))
		}
		ui.Text(c, countLabel).Font(homeMonoFont).FontSize(10.5).TextColor(p.Faint)
		a.chromeButton(c, "chevron-up", 22, t("上一处", "Previous match"), false, func() { jumpTo(-1) })
		a.chromeButton(c, "chevron-down", 22, t("下一处", "Next match"), false, func() { jumpTo(1) })
		a.chromeButton(c, "x", 22, t("关闭搜索", "Close find"), false, func() {
			tab.agentFindOpen = false
			tab.agentFindQuery = ""
		})
	})
	ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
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
func (a *App) agentStderrDrawer(c *ui.Context, tab *Tab) {
	if !tab.agentStderrOpen {
		return
	}
	p := a.palette
	body := strings.Join(tab.agentStderr, "\n")
	if body == "" {
		body = t("暂无 stderr 日志输出。", "No stderr output captured yet.")
	}
	ui.Column(c).FillWidth().Padding(8, 14).Gap(6).Background(p.Raised).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(t("进程诊断日志 stderr (%d 行)", "Process stderr log (%d lines)"), len(tab.agentStderr))).
				FontSize(11).Bold().TextColor(p.Muted).Grow(1)
			a.agentCopyButton(c, tab, t("复制日志", "Copy log"), body)
			a.chromeButton(c, "x", 20, t("收起", "Close"), false, func() { tab.agentStderrOpen = false })
		})
		ui.Scroll(c).MaxHeight(140).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(6, 8).Radius(6).Background(p.Surface).Border(1, p.Hairline).Children(func() {
				ui.Text(c, body).Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted).Selectable()
			})
		})
	})
	ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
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
func (a *App) agentContextTray(c *ui.Context, tab *Tab) {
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

	ui.Column(c).FillWidth().Padding(2, 16, 2, 16).Gap(4).AlignItems(ui.Center).Children(func() {
		// Expanded drawer renders above the single pill row.
		switch tab.agentTrayOpen {
		case "plan":
			ui.Column(c).FillWidth().MaxWidth(agentColumnWidth).Padding(8, 12).Gap(5).
				Radius(agentCardRadius).Background(p.Raised).Border(1, p.Hairline).Children(func() {
				for _, item := range plan {
					ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
						ui.Text(c, planMark(item.Status)).FontSize(11.5).TextColor(planColor(p, item.Status))
						ink := p.Muted
						if item.Status == "in_progress" {
							ink = p.Ink
						}
						ui.Text(c, item.Content).FontSize(11.5).TextColor(ink).Grow(1)
					})
				}
			})
		case "activity":
			ui.Column(c).FillWidth().MaxWidth(agentColumnWidth).Padding(7, 12).Gap(5).
				Radius(agentCardRadius).Background(p.Raised).Border(1, p.Hairline).Children(func() {
				for _, job := range tab.agentJobs {
					agentActivityRow(c, p, "terminal", job)
				}
				for _, agent := range tab.agentAgents {
					agentActivityRow(c, p, "sparkles", agent)
				}
			})
		case "changes":
			ui.Column(c).FillWidth().MaxWidth(agentColumnWidth).Padding(6, 10).Gap(2).
				Radius(agentCardRadius).Background(p.Raised).Border(1, p.Hairline).Children(func() {
				for _, f := range tab.agentChanges {
					row := ui.Row(c).FillWidth().Height(24).Padding(0, 6).Gap(6).Radius(6).AlignItems(ui.Center)
					if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Text(c, f.Path).Font(homeMonoFont).FontSize(11).TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…")
						ui.Text(c, fmt.Sprintf("+%d", f.Added)).Font(homeMonoFont).FontSize(10).TextColor(p.Green)
						ui.Text(c, fmt.Sprintf("−%d", f.Removed)).Font(homeMonoFont).FontSize(10).TextColor(p.Red)
						a.agentFooterAction(c, t("分屏", "Split"), t("在右侧并排审阅", "Open side-by-side"), func() {
							a.agentOpenSplitDiff(tab, f.Path, f.Area)
							tab.agentTrayOpen = ""
						})
					})
					if row.Clicked() {
						a.agentOpenChange(tab, f.Path, f.Area)
					}
				}
			})
		}

		// Single compact pill row (adapts cleanly to narrow inspector width).
		narrow := agentInspectorKind(tab) != agentInspectorOverview && !a.dockCollapsed
		ui.Row(c).FillWidth().MaxWidth(agentColumnWidth).Gap(6).AlignItems(ui.Center).Children(func() {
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
				pill := a.agentTrayPill(c, active, t("任务计划", "Plan"), func() { toggle("plan") })
				if activeText != "" {
					pill.Tooltip(activeText)
				}
				pill.Children(func() {
					if svg := Chrome("list"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Brand)
					}
					ui.Text(c, fmt.Sprintf(t("任务计划 %d/%d", "Plan %d/%d"), done, len(plan))).
						FontSize(11).FontWeight(500).TextColor(p.Ink).Shrink(0)
					if activeText != "" && !narrow && !active && !showLatest {
						ui.Text(c, "· "+activeText).FontSize(10.5).TextColor(p.Muted).MaxWidth(120).SingleLine().Ellipsis("…")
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
				pill := a.agentTrayPill(c, active, t("后台任务", "Activities"), func() { toggle("activity") })
				pill.Children(func() {
					if liveCount > 0 {
						ui.Text(c, agentSpinnerFrame()).Font(homeMonoFont).FontSize(10.5).TextColor(p.Amber)
						ui.Text(c, fmt.Sprintf(t("%d 运行中", "%d running"), liveCount)).FontSize(11).TextColor(p.Ink)
					} else {
						ui.Box(c).Width(5).Height(5).Radius(2.5).Background(p.Green)
						ui.Text(c, fmt.Sprintf(t("%d 任务完成", "%d done"), total)).FontSize(11).TextColor(p.Muted)
					}
				})
			}
			if hasChanges {
				active := tab.agentTrayOpen == "changes"
				pill := a.agentTrayPill(c, active, t("本轮改动", "Turn changes"), func() { toggle("changes") })
				pill.Children(func() {
					if svg := Chrome("git-branch"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
					}
					ui.Text(c, fmt.Sprintf(t("%d 文件", "%d files"), len(tab.agentChanges))).FontSize(11).TextColor(p.Ink)
					ui.Text(c, fmt.Sprintf("+%d", tab.agentChangesAdded)).Font(homeMonoFont).FontSize(10.5).TextColor(p.Green)
					ui.Text(c, fmt.Sprintf("−%d", tab.agentChangesRemoved)).Font(homeMonoFont).FontSize(10.5).TextColor(p.Red)
				})
			}
			ui.Spacer(c)
			if pendingNotes > 0 {
				notesBtn := ui.ButtonBase(c).Height(24).Padding(0, 9).Gap(5).Radius(7).Shrink(0).
					Background(p.Brand).Label(t("发送批注", "Send notes")).
					Tooltip(t("将所有 Diff 审阅批注发给当前 Agent", "Send all diff review notes to this agent"))
				notesBtn.Children(func() {
					if svg := Chrome("note"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(ui.RGB(255, 255, 255))
					}
					ui.Text(c, fmt.Sprintf(t("发批注 (%d)", "Notes (%d)"), pendingNotes)).
						FontSize(10.5).FontWeight(500).TextColor(ui.RGB(255, 255, 255))
				})
				if notesBtn.Clicked() {
					a.agentSendReviewNotes(tab.ProjectID, nil)
				}
			}
			if hasUsage {
				a.agentTrayUsagePill(c, tab)
			}
			if showLatest {
				latest := ui.ButtonBase(c).Height(24).Padding(0, 9).Radius(12).
					Background(p.Surface).Border(1, p.Hairline).Label(t("回最新", "Jump to latest"))
				if latest.Hovered() {
					latest.Background(p.Hover)
				}
				latest.Children(func() {
					ui.Text(c, t("↓ 回最新", "↓ Latest")).FontSize(10.5).FontWeight(500).TextColor(p.Brand)
				})
				if latest.Clicked() {
					tab.agentList.ScrollToEnd()
					tab.agentUnread = 0
				}
			}
		})
	})
}

// agentTrayUsagePill shows context usage as a compact tool pill above the
// composer; once usage crosses 75% (or whenever clicked with a /compact
// command available), it offers one-click context compaction in the same pill.
func (a *App) agentTrayUsagePill(c *ui.Context, tab *Tab) {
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
	pill := ui.ButtonBase(c).Height(24).Padding(0, 8).Gap(5).Radius(7).Shrink(0).
		Background(p.Surface).Border(1, border).Label(t("上下文用量", "Context usage")).Tooltip(tip)
	if compactCmd != "" && pill.Hovered() {
		pill.Background(p.ChipHover)
	}
	pill.Children(func() {
		ui.Box(c).Width(5).Height(5).Radius(2.5).Background(dotColor)
		ui.Text(c, fmt.Sprintf("%d%%", pct)).Font(homeMonoFont).FontSize(10.5).TextColor(color)
		if ratio >= 0.75 && compactCmd != "" {
			ui.Text(c, "· "+t("压缩", "Compact")).FontSize(10.5).FontWeight(500).TextColor(color)
		}
	})
	if compactCmd != "" && pill.Clicked() {
		tab.agentSlashCmd = compactCmd
		tab.agentDraft = ""
		a.agentSend(tab)
	}
}

func (a *App) agentTrayPill(c *ui.Context, active bool, label string, onClick func()) ui.Element {
	p := a.palette
	pill := ui.ButtonBase(c).Height(24).Padding(0, 8).Gap(5).Radius(7).Shrink(0).Label(label).
		Border(1, p.Hairline)
	switch {
	case active:
		pill.Background(p.SelectedRow)
	case pill.Hovered():
		pill.Background(p.ChipHover)
	default:
		pill.Background(p.Surface)
	}
	if pill.Clicked() {
		onClick()
	}
	return pill
}

// agentInlineDiffPreview renders a compact colour-coded unified diff block
// inside tool drawers and approval prompts; clicking its header opens the file
// side-by-side in the split diff viewer.
func (a *App) agentInlineDiffPreview(c *ui.Context, tab *Tab, d acp.ToolDiff, maxLines int) {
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
	ui.Column(c).FillWidth().Radius(6).Background(p.Raised).Border(1, p.Hairline).Clip().Children(func() {
		head := ui.Row(c).FillWidth().Padding(4, 8).Gap(6).AlignItems(ui.Center).Tooltip(d.Path)
		if tab != nil && head.Hovered() {
			head.Background(p.Hover)
		}
		head.Children(func() {
			if svg := Chrome("note"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
			ui.Text(c, shortPath(d.Path)).Font(homeMonoFont).FontSize(10.5).TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…")
			ui.Text(c, fmt.Sprintf("+%d", d.Added)).Font(homeMonoFont).FontSize(10).TextColor(p.Green)
			ui.Text(c, fmt.Sprintf("−%d", d.Removed)).Font(homeMonoFont).FontSize(10).TextColor(p.Red)
			if tab != nil {
				if svg := Chrome("columns"); svg != nil {
					ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
				}
			}
		})
		if tab != nil && head.Clicked() {
			a.agentOpenSplitDiffWithPatch(tab, d.Path, "unstaged", d.Patch)
		}
		ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
		ui.Scroll(c).MaxHeight(180).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(4, 0).Children(func() {
				for _, line := range lines {
					row := ui.Row(c).FillWidth().Padding(1, 8)
					ink := p.Muted
					switch {
					case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
						ink = p.Green
						row.Background(mixColor(p.Raised, p.Green, 0.10))
					case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
						ink = p.Red
						row.Background(mixColor(p.Raised, p.Red, 0.10))
					case strings.HasPrefix(line, "@@"):
						ink = p.Brand
						row.Background(mixColor(p.Raised, p.Brand, 0.06))
					}
					row.Children(func() {
						ui.Text(c, line).Font(homeMonoFont).FontSize(10.5).TextColor(ink).Selectable()
					})
				}
				if clipped {
					ui.Text(c, t("… 点击上方文件在分屏 Diff 中查看完整改动", "… click file chip above for full split diff")).
						FontSize(10).TextColor(p.Faint).Padding(3, 8)
				}
			})
		})
	})
}

// agentSplitDiffFace renders the side-by-side diff review panel inside the
// right dock (expanded=false).
func (a *App) agentSplitDiffFace(c *ui.Context, tab *Tab) {
	a.agentSplitDiffFaceBody(c, tab, false)
}

// agentSplitDiffFaceBody draws the Agent Diff review inspector body, either in
// the side dock or in the temporary full-width expanded overlay.
func (a *App) agentSplitDiffFaceBody(c *ui.Context, tab *Tab, expanded bool) {
	p := a.palette
	title := filepath.Base(tab.agentSplitDiffPath)
	if title == "" || title == "." {
		title = tab.agentSplitDiffPath
	}
	ui.Row(c).Height(30).AlignItems(ui.Center).Gap(6).Children(func() {
		if svg := FileIcon(tab.agentSplitDiffPath, false, false, p.Dark); svg != nil {
			ui.Image(c, svg).Size(14, 14)
		}
		ui.Text(c, title).FontSize(12.5).Bold().TextColor(p.Ink).
			Grow(1).SingleLine().Ellipsis("…").Tooltip(tab.agentSplitDiffPath)
		if tab.agentSplitDiff != nil {
			ui.Text(c, fmt.Sprintf("+%d −%d", tab.agentSplitDiff.AddedLines(), tab.agentSplitDiff.RemovedLines())).
				FontSize(10).TextColor(p.Faint).Shrink(0)
		}
		if expanded {
			sideBy := tab.agentSplitDiffSideBy
			layoutLbl := t("双栏", "Split")
			if sideBy {
				layoutLbl = t("统一", "Unified")
			}
			if ui.Button(c, layoutLbl).FontSize(10).Height(22).Clicked() {
				tab.agentSplitDiffSideBy = !tab.agentSplitDiffSideBy
			}
		}
		if tab.agentSplitDiffPath != "" {
			if ui.Button(c, t("在 Code 编辑 ↗", "Edit ↗")).FontSize(10).Height(22).Clicked() {
				a.agentPromoteToCode(tab, tab.agentSplitDiffPath, 0)
			}
			if ui.Button(c, t("在 Git 打开 ↗", "Open in Git ↗")).FontSize(10).Height(22).Clicked() {
				a.agentPromoteToGit(tab, tab.agentSplitDiffPath, tab.agentSplitDiffArea)
			}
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
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			for _, f := range shown {
				active := f.Path == tab.agentSplitDiffPath
				item := ui.Row(c).Height(26).Padding(0, 8).Gap(5).Radius(6).AlignItems(ui.Center).Tooltip(f.Path)
				switch {
				case active:
					item.Background(p.SelectedRow)
				case item.Hovered():
					item.Background(p.Hover)
				}
				item.Children(func() {
					ink := p.Muted
					if active {
						ink = p.Ink
					}
					ui.Text(c, filepath.Base(f.Path)).FontSize(11).TextColor(ink).SingleLine().Ellipsis("…").MaxWidth(120)
					ui.Text(c, fmt.Sprintf("+%d", f.Added)).FontSize(9.5).TextColor(p.Green)
					ui.Text(c, fmt.Sprintf("−%d", f.Removed)).FontSize(9.5).TextColor(p.Red)
				})
				if item.Clicked() && !active {
					a.agentOpenSplitDiff(tab, f.Path, f.Area)
				}
			}
			if hasMore {
				more := ui.ButtonBase(c).Height(26).Padding(0, 7).Radius(6).Shrink(0).
					Label(t("更多文件", "More files"))
				if more.Hovered() {
					more.Background(p.Hover)
				}
				more.Children(func() {
					ui.Text(c, fmt.Sprintf("+%d", len(tab.agentChanges)-len(shown))).FontSize(10.5).TextColor(p.Muted)
				})
				more.PopoverMenuButton(func(m *ui.Menu) {
					for _, f := range tab.agentChanges {
						lbl := fmt.Sprintf("%s  +%d −%d", f.Path, f.Added, f.Removed)
						if m.Item(lbl).Checked(f.Path == tab.agentSplitDiffPath).Chosen() {
							a.agentOpenSplitDiff(tab, f.Path, f.Area)
						}
					}
				})
			}
		})
	}
	ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		switch {
		case tab.agentSplitDiffErr != "":
			ui.Column(c).FillWidth().Padding(8).Gap(8).Children(func() {
				ui.Text(c, tab.agentSplitDiffErr).FontSize(11).TextColor(p.Red)
				if tab.agentSplitDiffPath != "" {
					if ui.Button(c, t("直接打开文件", "Open file")).FontSize(11).Clicked() {
						a.agentOpenFile(tab, tab.agentSplitDiffPath)
					}
				}
			})
		case tab.agentSplitDiffBusy || tab.agentSplitDiff == nil:
			ui.Text(c, t("读取补丁…", "Loading patch…")).FontSize(11).TextColor(p.Faint).Padding(8)
		case tab.agentSplitDiff.Binary:
			ui.Text(c, t("二进制文件，无文本差异。", "Binary file, no textual diff.")).FontSize(11).TextColor(p.Muted).Padding(8)
		case tab.agentSplitDiff.HasNoTextualChanges():
			ui.Text(c, t("该文件当前无文本改动。", "No textual changes in this file.")).FontSize(11).TextColor(p.Muted).Padding(8)
		default:
			state := a.agentSplitDiffViewer(tab)
			editor.DiffView(c, state).Grow(1)
		}
	})
	if notes := diffNotesFor(tab.agentSplitDiffPath); len(notes) > 0 {
		ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
		ui.Row(c).FillWidth().Height(30).Gap(6).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("note"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
			}
			ui.Text(c, fmt.Sprintf(t("%d 条审阅批注", "%d review note(s)"), len(notes))).
				FontSize(11).TextColor(p.Muted).Grow(1)
			a.iconButton(c, "trash", t("清空批注", "Clear notes"), func() {
				if err := diffNoteClear(tab.agentSplitDiffPath); err != nil {
					a.err = err.Error()
				}
			}).MinWidth(0)
			sendBtn := ui.ButtonBase(c).Height(24).Padding(0, 10).Radius(6).Background(p.Brand).
				Label(t("发给 Agent", "Send to Agent")).
				Tooltip(t("将此文件的批注发给当前 Agent 修改", "Send this file's review notes to the active agent"))
			sendBtn.Children(func() {
				ui.Text(c, t("发给 Agent", "Send to Agent")).
					FontSize(11).FontWeight(500).TextColor(ui.RGB(255, 255, 255))
			})
			if sendBtn.Clicked() {
				a.agentSendReviewNotes(tab.ProjectID, []string{tab.agentSplitDiffPath})
			}
		})
	}
	a.diffNoteDialog(c)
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
			RenderAnnotation: func(c *ui.Context, ann editor.DiffAnnotation) {
				a.splitDiffNoteCard(c, path, ann)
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

func (a *App) splitDiffNoteCard(c *ui.Context, path string, annotation editor.DiffAnnotation) {
	p := a.palette
	key, ok := annotation.Key.(diffNoteKey)
	if !ok {
		return
	}
	ui.Row(c).FillWidth().Padding(4, 6).Children(func() {
		ui.Row(c).Grow(1).Padding(6, 8).Gap(8).Radius(6).AlignItems(ui.Center).
			Background(p.Raised).Border(1, p.Hairline).Children(func() {
			ui.Box(c).Width(2.5).Height(16).Radius(1.5).Background(p.Brand).Shrink(0)
			ui.Text(c, key.text).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(3).Ellipsis("…")
			a.chromeButton(c, "x", 18, t("删除批注", "Delete note"), false, func() {
				if err := diffNoteDelete(path, key.index); err != nil {
					a.err = err.Error()
				}
			})
		})
	})
}

// agentTurnDiffModal shows the exact git diff captured from a past turn's
// checkpoint tree.
func (a *App) agentTurnDiffModal(c *ui.Context, tab *Tab) {
	if !tab.agentTurnDiffOpen {
		return
	}
	p := a.palette
	ui.Modal(c, &tab.agentTurnDiffOpen, func() {
		ui.Column(c).Width(780).MaxHeight(580).Padding(14).Gap(10).Radius(12).
			Background(p.Surface).Border(1, p.Edge).Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.28)).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("本轮快照 Diff", "Turn checkpoint diff")).FontSize(14).Bold().TextColor(p.Ink)
				if tab.agentTurnDiffTitle != "" {
					ui.Text(c, "· "+tab.agentTurnDiffTitle).FontSize(11.5).TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…")
				} else {
					ui.Spacer(c)
				}
				a.agentCopyButton(c, tab, t("复制 Patch", "Copy patch"), tab.agentTurnDiffPatch)
				a.chromeButton(c, "x", 22, t("关闭", "Close"), false, func() { tab.agentTurnDiffOpen = false })
			})
			ui.Scroll(c).Grow(1).MinHeight(240).MaxHeight(480).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(6, 0).Radius(6).Background(p.Raised).Children(func() {
					for _, line := range strings.Split(tab.agentTurnDiffPatch, "\n") {
						row := ui.Row(c).FillWidth().Padding(1, 8)
						ink := p.Muted
						switch {
						case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
							ink = p.Green
							row.Background(mixColor(p.Raised, p.Green, 0.10))
						case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
							ink = p.Red
							row.Background(mixColor(p.Raised, p.Red, 0.10))
						case strings.HasPrefix(line, "@@"), strings.HasPrefix(line, "diff --git"):
							ink = p.Brand
						}
						row.Children(func() {
							ui.Text(c, line).Font(homeMonoFont).FontSize(10.5).TextColor(ink).Selectable()
						})
					}
				})
			})
		})
	})
}
