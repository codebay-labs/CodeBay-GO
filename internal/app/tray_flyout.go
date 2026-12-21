package app

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

const (
	trayFlyoutWidth         = 352
	trayFlyoutMaxH          = 540
	trayMaxVisibleTopics    = 5
	trayMaxVisibleApprovals = 3
)

type trayApprovalItem struct {
	ChannelID   string
	ChannelName string
	TopicID     string
	TopicTitle  string
	MemberLabel string
	AgentKind   string
	Summary     string
}

type trayTopicItem struct {
	ChannelID    string
	ChannelName  string
	TopicID      string
	Title        string
	Kind         channels.TopicKind
	RunningCount int
	Paused       bool
	HasApproval  bool
	VerifyState  channels.VerifyState
	Activity     string
	MemberKinds  []string
	UpdatedAt    time.Time
}

type trayQuotaPeak struct {
	Known   bool
	Label   string
	Percent float64
}

type trayFlyoutSnapshot struct {
	Approvals        []trayApprovalItem
	Topics           []trayTopicItem
	TotalOpenTopics  int
	RunningTopics    int
	TerminalCount    int
	Quota            trayQuotaPeak
	DefaultChannelID string
}

type trayContextActions struct {
	openPanel   func()
	newTopic    func()
	showWindow  func()
	selectTab   func(id string)
	stopTab     func(id string)
	stopAll     func()
	openSetting func()
	quit        func()
}

func trayChannelDisplayName(ch channels.Channel) string {
	proj := strings.TrimSpace(ch.ProjectKey)
	name := strings.TrimSpace(ch.Name)
	if proj != "" && !strings.EqualFold(proj, name) {
		return proj + " · " + name
	}
	return name
}

func trayApprovalSummary(ap channelPendingApproval) string {
	if ap.Request != nil {
		title := strings.TrimSpace(ap.Request.Request.ToolCall.Title)
		if title != "" {
			return t("申请执行 · ", "Permission · ") + truncateRunes(title, 40)
		}
		return t("申请执行命令或工具", "Requests permission to continue")
	}
	if ap.Elicit != nil {
		msg := strings.TrimSpace(ap.Elicit.Request.Message)
		if msg != "" {
			return truncateRunes(msg, 44)
		}
		return t("等待你回答问题", "Waiting for your answer")
	}
	return t("等待你的确认", "Waiting for your confirmation")
}

func trayPeakQuota(snap quota.SnapshotResult) trayQuotaPeak {
	var best trayQuotaPeak
	for _, prov := range snap.Providers {
		if prov.Status != quota.StatusOK && !prov.Stale {
			continue
		}
		for _, w := range prov.Windows {
			if !best.Known || w.UsedPercent > best.Percent {
				tag := strings.TrimSpace(w.Label)
				if idx := strings.LastIndex(tag, " · "); idx >= 0 {
					tag = strings.TrimSpace(tag[idx+len(" · "):])
				}
				label := strings.TrimSpace(prov.Name)
				if tag != "" {
					label = strings.TrimSpace(label + " " + tag)
				}
				best = trayQuotaPeak{
					Known:   true,
					Label:   label,
					Percent: w.UsedPercent,
				}
			}
		}
		if b := prov.Balance; b != nil && b.Total > 0 && !b.Unlimited {
			pct := (b.Used / b.Total) * 100
			if !best.Known || pct > best.Percent {
				best = trayQuotaPeak{
					Known:   true,
					Label:   strings.TrimSpace(prov.Name),
					Percent: pct,
				}
			}
		}
	}
	return best
}

func (a *App) buildTrayFlyoutSnapshot() trayFlyoutSnapshot {
	var snap trayFlyoutSnapshot
	if a.runs != nil {
		snap.TerminalCount = len(a.runs.List())
	}
	snap.Quota = trayPeakQuota(a.quotaScopeSnapshot())

	st := a.channels
	if st == nil {
		return snap
	}

	channelNames := make(map[string]string, len(st.list))
	for _, ch := range st.list {
		channelNames[ch.ID] = trayChannelDisplayName(ch)
		if ch.ID == st.activeID {
			snap.DefaultChannelID = ch.ID
		}
	}
	if snap.DefaultChannelID == "" && len(st.list) > 0 {
		snap.DefaultChannelID = st.list[0].ID
	}

	rawApprovals := a.channelPendingApprovals()
	approvalByTopic := make(map[string]bool, len(rawApprovals))
	for _, ap := range rawApprovals {
		approvalByTopic[ap.TopicID] = true
		chName := channelNames[ap.ChannelID]
		if chName == "" {
			chName = ap.ChannelName
		}
		topicTitle := strings.TrimSpace(ap.TopicTitle)
		if topicTitle == "" {
			topicTitle = t("未命名话题", "Untitled topic")
		}
		snap.Approvals = append(snap.Approvals, trayApprovalItem{
			ChannelID:   ap.ChannelID,
			ChannelName: chName,
			TopicID:     ap.TopicID,
			TopicTitle:  topicTitle,
			MemberLabel: ap.MemberLabel,
			AgentKind:   ap.AgentKind,
			Summary:     trayApprovalSummary(ap),
		})
	}
	sort.SliceStable(snap.Approvals, func(i, j int) bool {
		if snap.Approvals[i].ChannelID != snap.Approvals[j].ChannelID {
			return snap.Approvals[i].ChannelID < snap.Approvals[j].ChannelID
		}
		return snap.Approvals[i].TopicID < snap.Approvals[j].TopicID
	})

	for _, ch := range st.list {
		chName := channelNames[ch.ID]
		memberKinds := make([]string, 0, 3)
		seenKind := make(map[string]bool, 3)
		for _, m := range ch.Members {
			k := strings.TrimSpace(m.AgentKind)
			if k == "" || seenKind[k] {
				continue
			}
			seenKind[k] = true
			memberKinds = append(memberKinds, k)
			if len(memberKinds) >= 3 {
				break
			}
		}

		for _, top := range ch.Topics {
			running := a.channelTopicRunningCount(ch.ID, top.ID)
			hasApproval := approvalByTopic[top.ID]
			if top.Status == channels.TopicResolved && running == 0 && !hasApproval {
				continue
			}
			paused := a.channelTopicPaused(top.ID)
			if running > 0 {
				snap.RunningTopics++
			}
			activity := ""
			for _, m := range ch.Members {
				if rt := a.channelMemberRuntime(ch.ID, top.ID, m.ID); rt.State == channels.MemberRunning {
					activity = fmt.Sprintf(t("%s 正在回复…", "%s working…"), m.Label())
					break
				}
			}
			if activity == "" {
				switch {
				case hasApproval:
					activity = t("等待审批", "Needs approval")
				case paused:
					activity = t("已暂停", "Paused")
				case top.Verify.State == channels.VerifyPass:
					activity = t("验收通过", "Verified")
				case top.Verify.State == channels.VerifyFail:
					activity = t("验收未通过", "Verify failed")
				}
			}
			title := strings.TrimSpace(top.Title)
			if title == "" {
				title = t("未命名话题", "Untitled topic")
			}
			snap.Topics = append(snap.Topics, trayTopicItem{
				ChannelID:    ch.ID,
				ChannelName:  chName,
				TopicID:      top.ID,
				Title:        title,
				Kind:         top.Kind,
				RunningCount: running,
				Paused:       paused,
				HasApproval:  hasApproval,
				VerifyState:  top.Verify.State,
				Activity:     activity,
				MemberKinds:  memberKinds,
				UpdatedAt:    top.UpdatedAt,
			})
		}
	}

	sort.SliceStable(snap.Topics, func(i, j int) bool {
		aItem, bItem := snap.Topics[i], snap.Topics[j]
		aRun, bRun := aItem.RunningCount > 0, bItem.RunningCount > 0
		if aRun != bRun {
			return aRun
		}
		if aItem.HasApproval != bItem.HasApproval {
			return aItem.HasApproval
		}
		if !aItem.UpdatedAt.Equal(bItem.UpdatedAt) {
			return aItem.UpdatedAt.After(bItem.UpdatedAt)
		}
		return aItem.TopicID < bItem.TopicID
	})
	snap.TotalOpenTopics = len(snap.Topics)
	return snap
}

func (a *App) trayRunningTopicCount() int {
	st := a.channels
	if st == nil {
		return 0
	}
	n := 0
	for _, ch := range st.list {
		for _, top := range ch.Topics {
			if a.channelTopicRunningCount(ch.ID, top.ID) > 0 {
				n++
			}
		}
	}
	return n
}

func (a *App) trayStatusTitle() string {
	_, pending := a.pendingApprovalSummary()
	pending += a.channelPendingApprovalCount()
	if pending > 0 {
		return fmt.Sprintf(t("● %d 待审批", "● %d pending"), pending)
	}
	if running := a.trayRunningTopicCount(); running > 0 {
		return fmt.Sprint(running)
	}
	return ""
}

func (a *App) trayFlyoutSignature() string {
	snap := a.buildTrayFlyoutSnapshot()
	var b strings.Builder
	fmt.Fprintf(&b, "%t|%t|%d|%d|%d|%t:%s:%.0f",
		a.palette.Dark, isChinese(), snap.RunningTopics, snap.TotalOpenTopics, snap.TerminalCount,
		snap.Quota.Known, snap.Quota.Label, snap.Quota.Percent)
	for _, ap := range snap.Approvals {
		fmt.Fprintf(&b, "|A:%s:%s", ap.TopicID, ap.Summary)
	}
	limit := len(snap.Topics)
	if limit > trayMaxVisibleTopics {
		limit = trayMaxVisibleTopics
	}
	for _, item := range snap.Topics[:limit] {
		fmt.Fprintf(&b, "|T:%s:%s:%d:%t:%t:%s:%s:%d",
			item.TopicID, item.Title, item.RunningCount, item.Paused, item.HasApproval,
			item.VerifyState, item.Activity, item.UpdatedAt.Unix()/60)
	}
	return b.String()
}

func (a *App) syncTrayIndicators() {
	if platform.tray == nil {
		return
	}
	title := a.trayStatusTitle()
	if title != platform.trayTitle {
		platform.trayTitle = title
		platform.tray.SetTitle(title)
	}
	if runtime.GOOS == "linux" {
		sig := a.trayFlyoutSignature()
		if sig != platform.menuSig {
			platform.menuSig = sig
			platform.tray.SetMenu(mygo.NewMenu(a.trayLinuxMenu()))
		}
		return
	}
	if platform.trayFlyout != nil {
		sig := a.trayFlyoutSignature()
		if sig != platform.menuSig {
			platform.menuSig = sig
			a.refreshTrayFlyout()
		}
	}
}

func (a *App) toggleTrayFlyout() {
	if platform.trayFlyout != nil {
		a.closeTrayFlyout()
		return
	}
	if time.Since(platform.trayClosedAt) < 250*time.Millisecond {
		return
	}
	a.openTrayFlyout()
}

func (a *App) trayFlyoutOptions(tray *mygo.Tray) mygo.FlyoutOptions {
	// Keep Popover false: macOS NSPopover calls activateIgnoringOtherApps and
	// foregrounds the main window; a non-activating flyout panel floats over
	// the user's current app while still dismissing on outside click / Escape.
	return mygo.FlyoutOptions{
		Tray:            tray,
		Placement:       mygo.PlacementBottom,
		Gap:             6,
		Focusable:       true,
		Shadow:          true,
		CornerRadius:    18,
		Width:           trayFlyoutWidth,
		Height:          380,
		FitContent:      true,
		MinWidth:        trayFlyoutWidth,
		MaxWidth:        trayFlyoutWidth,
		MinHeight:       160,
		MaxHeight:       trayFlyoutMaxH,
		BackgroundColor: colorCSS(a.palette.PopoverGround),
		Content:         ui.View(a.trayFlyoutView),
	}
}

func (a *App) openTrayFlyout() {
	if platform.tray == nil || platform.trayFlyout != nil {
		return
	}
	a.ensureChannelsLoaded()
	a.hydrateAllQuotaCaches()
	platform.menuSig = a.trayFlyoutSignature()
	flyout := mygo.NewFlyout(a.trayFlyoutOptions(platform.tray))
	flyout.OnClosed(func() {
		if platform.trayFlyout == flyout {
			platform.trayFlyout = nil
			platform.trayClosedAt = time.Now()
		}
	})
	platform.trayFlyout = flyout
}

func (a *App) closeTrayFlyout() {
	f := platform.trayFlyout
	if f == nil {
		return
	}
	platform.trayFlyout = nil
	platform.trayClosedAt = time.Now()
	f.Close()
}

func (a *App) refreshTrayFlyout() {
	if platform.trayFlyout != nil {
		platform.trayFlyout.Invalidate()
	}
}

func (a *App) applyTrayFlyoutBackground() {
	if platform.trayFlyout != nil {
		_ = platform.trayFlyout.SetBackgroundColor(colorCSS(a.palette.PopoverGround))
	}
}

func (a *App) openTopicFromTray(channelID, topicID string) {
	a.closeTrayFlyout()
	a.ensureChannelsLoaded()
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.selectTopic(channelID, topicID)
	a.showWindow()
	a.refreshModel()
}

func (a *App) openNewTopicFromTray() {
	a.closeTrayFlyout()
	a.ensureChannelsLoaded()
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	snap := a.buildTrayFlyoutSnapshot()
	if snap.DefaultChannelID != "" {
		a.startNewTopicDraft(snap.DefaultChannelID)
	}
	a.showWindow()
	a.refreshModel()
}

func (a *App) openAllTopicsFromTray() {
	a.closeTrayFlyout()
	a.ensureChannelsLoaded()
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.showWindow()
	a.refreshModel()
}

func (a *App) openQuotaFromTray() {
	a.closeTrayFlyout()
	a.showWindow()
	if !a.quotaState().open {
		a.toggleQuotaPopover()
	}
	a.refreshModel()
}

func (a *App) openTerminalsFromTray() {
	a.closeTrayFlyout()
	a.switchMode(workspace.Agent)
	a.showWindow()
	a.refreshModel()
}

func (a *App) showTrayContextMenu() {
	a.closeTrayFlyout()
	mygo.NewMenu(a.trayContextMenu()).Popup(nil)
}

func (a *App) trayContextMenu() []*mygo.MenuItem {
	var tabs []*Tab
	if a.runs != nil {
		tabs = a.runs.List()
	}
	return trayContextMenuTemplate(trayTabs(tabs, a.activeTab), trayContextActions{
		openPanel:   a.openTrayFlyout,
		newTopic:    a.openNewTopicFromTray,
		showWindow:  a.showWindow,
		selectTab:   func(id string) { a.jumpToAgentTab(id); a.showWindow() },
		stopTab:     a.stopTab,
		stopAll:     func() { a.confirmStopAll() },
		openSetting: func() { a.showWindow(); a.openSettings() },
		quit:        a.QuitEnding,
	})
}

func (a *App) trayLinuxMenu() []*mygo.MenuItem {
	return a.trayContextMenu()
}

func trayContextMenuTemplate(tabs []trayTab, act trayContextActions) []*mygo.MenuItem {
	items := []*mygo.MenuItem{
		{Label: t("打开话题面板", "Open Topics Panel"), Click: click(act.openPanel)},
		{Label: t("新建话题", "New Topic"), Click: click(act.newTopic)},
		mygo.Separator(),
	}
	if len(tabs) > 0 {
		sub := make([]*mygo.MenuItem, 0, len(tabs)+2)
		visible := tabs
		if len(visible) > trayMenuTooMany {
			visible = visible[:trayMenuTooMany]
		}
		for _, tab := range visible {
			sub = append(sub, traySessionItem(tab, trayActions{
				selectTab: act.selectTab,
				stopTab:   act.stopTab,
			}))
		}
		sub = append(sub, mygo.Separator(), &mygo.MenuItem{
			Label: t("结束全部会话…", "Stop All Sessions…"),
			Click: click(act.stopAll),
		})
		items = append(items, &mygo.MenuItem{
			Label:   fmt.Sprintf(t("独立会话 · %d", "Standalone Sessions · %d"), len(tabs)),
			Submenu: sub,
		})
	}
	items = append(items,
		&mygo.MenuItem{Label: t("打开 CodeBay", "Open CodeBay"), Accelerator: "CmdOrCtrl+O", Click: click(act.showWindow)},
		&mygo.MenuItem{Label: t("设置…", "Settings…"), Accelerator: "CmdOrCtrl+,", Click: click(act.openSetting)},
		mygo.Separator(),
		&mygo.MenuItem{Label: t("退出", "Quit"), Accelerator: "CmdOrCtrl+Q", Click: click(act.quit)},
	)
	return items
}

func (a *App) trayFlyoutView() {
	ui.Shortcut(0, ui.KeyEscape, a.closeTrayFlyout)
	state := ui.NewSignal(a.trayFlyoutSignature())
	ui.OnFrame(func(ui.Frame) bool {
		state.Set(a.trayFlyoutSignature())
		return true
	})
	ui.DynamicOn(state.Get, func(_ string) {
		ui.Current().SetTheme(a.palette.Theme())
		a.trayFlyoutContent(a.buildTrayFlyoutSnapshot())
	})
}

func (a *App) trayFlyoutContent(snap trayFlyoutSnapshot) {
	p := a.palette
	teal := quotaToneColor(p, quotaLevelNormal)
	tealInk := quotaToneInk(p, quotaLevelNormal)
	coral := quotaToneColor(p, quotaLevelCritical)
	coralInk := quotaToneInk(p, quotaLevelCritical)
	amber := quotaToneColor(p, quotaLevelWarning)
	amberInk := quotaToneInk(p, quotaLevelWarning)
	passColor := hex(0x4E9F76)
	if p.Dark {
		passColor = hex(0x6EC196)
	}

	cardEdge := hexa(0x0F172A, 0.055)
	tileBg := hex(0xF6F7F9)
	tileEdge := hexa(0x0F172A, 0.045)
	if p.Dark {
		cardEdge = hexa(0xFFFFFF, 0.065)
		tileBg = mixColor(statusCardColor(p), hex(0xFFFFFF), 0.035)
		tileEdge = hexa(0xFFFFFF, 0.05)
	}

	cardStyle := func(radius float32) style.Attr {
		base := style.Of(
			style.Width(style.Fill),
			style.Radius(radius),
			style.Background(statusCardColor(p)),
			style.BorderWidth(1),
			style.BorderColor(cardEdge),
		)
		if p.Dark {
			return base
		}
		return style.Of(base, style.Shadow(
			style.BoxShadow{X: 0, Y: 1, Blur: 2, Color: hexa(0x0F172A, 0.035)},
			style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -6, Color: hexa(0x0F172A, 0.05)},
		))
	}

	ui.Column().Style(style.Width(trayFlyoutWidth), style.Padding(12), style.Gap(10), style.Background(p.PopoverGround)).Children(func() {
		// Header bar
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Padding(2, 2, 0, 2), style.Align(style.Center)).Children(func() {
			ui.Row().Style(style.Gap(7), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
				// Brand glyph chip
				ui.Box().Style(style.Width(22), style.Height(22), style.Radius(6), style.Background(hexaAlpha(teal, 0.12)), style.BorderWidth(1), style.BorderColor(hexaAlpha(teal, 0.22)), style.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
					cx, cy := r.X+r.W/2, r.Y+r.H/2
					ring := new(ui.Path).Circle(cx, cy, 4.6)
					pt.StrokePath(ring, 1.4, tealInk)
					dot := new(ui.Path).Circle(cx, cy, 1.7)
					pt.FillPath(dot, tealInk)
				})
				ui.Text(t("话题", "Topics")).Style(style.FontSize(13.5), style.FontWeight(650), style.LetterSpacing(-0.14), style.TextColor(p.Ink))
				if snap.RunningTopics > 0 {
					a.quotaPill(fmt.Sprintf(t("%d 运行中", "%d running"), snap.RunningTopics), teal, tealInk)
				} else {
					a.quotaPill(t("全部空闲", "All idle"), p.Muted, p.Muted)
				}
			})

			newBtn := ui.ButtonBase().Style(style.Height(24), style.Padding(0, 8), style.Radius(7), style.Gap(4), style.Align(style.Center), style.Background(hexaAlpha(teal, 0.11)), style.BorderWidth(1), style.BorderColor(hexaAlpha(teal, 0.22)), style.NoShrink(true)).Label(t("新话题", "New Topic"))
			newBtn.Style(style.Hover(style.Background(hexaAlpha(teal, 0.18))))
			newBtn.Children(func() {
				if svg := Chrome("plus"); svg != nil {
					ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(tealInk))
				}
				ui.Text(t("新话题", "New Topic")).Style(style.FontSize(11), style.FontWeight(550), style.TextColor(tealInk))
			})
			newBtn.OnClick(a.openNewTopicFromTray)

			winBtn := ui.ButtonBase().Style(style.Width(24), style.Height(24), style.Radius(7), style.Align(style.Center), style.Justify(style.Center), style.Background(statusCardColor(p)), style.BorderWidth(1), style.BorderColor(cardEdge), style.NoShrink(true)).Label(t("打开主窗口", "Open Window"))
			winBtn.Style(style.Hover(style.Background(tileBg)))
			winBtn.Tooltip(t("打开主窗口", "Open main window"))
			winBtn.Children(func() {
				if svg := Chrome("macwindow"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Ink))
				}
			})
			winBtn.OnClick(func() {
				a.closeTrayFlyout()
				a.showWindow()
			})
		})

		// Needs-you approval section
		if len(snap.Approvals) > 0 {
			attBg := hex(0xFDF2F1)
			if p.Dark {
				attBg = mixColor(p.PopoverGround, coral, 0.12)
			}
			ui.Column().Style(style.Width(style.Fill), style.Padding(10, 11), style.Radius(14), style.Gap(7), style.Background(attBg), style.BorderWidth(1), style.BorderColor(hexaAlpha(coral, 0.22))).Children(func() {
				ui.Text(fmt.Sprintf(t("需要你处理 · %d", "Needs your attention · %d"), len(snap.Approvals))).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(coralInk))
				limit := len(snap.Approvals)
				if limit > trayMaxVisibleApprovals {
					limit = trayMaxVisibleApprovals
				}
				for _, ap := range snap.Approvals[:limit] {
					item := ap
					ui.Row().Style(style.Width(style.Fill), style.Padding(8, 9), style.Radius(10), style.Gap(9), style.Align(style.Center), style.Background(statusCardColor(p)), style.BorderWidth(1), style.BorderColor(hexaAlpha(coral, 0.22))).Children(func() {
						c := agentColor(p, agentsession.AgentKind(item.AgentKind))
						ui.Box().Style(style.Width(24), style.Height(24), style.Radius(7), style.Background(hexaAlpha(c, 0.10)), style.BorderWidth(1), style.BorderColor(hexaAlpha(c, 0.18)), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
							AgentMark(item.AgentKind, 14, c)
						})
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
							ui.Text(item.TopicTitle).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
							sub := item.Summary
							if item.ChannelName != "" {
								sub = item.ChannelName + " · " + sub
							}
							ui.Text(sub).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
						})
						goBtn := ui.ButtonBase().Style(style.Height(24), style.Padding(0, 9), style.Radius(7), style.Align(style.Center), style.Background(attBg), style.BorderWidth(1), style.BorderColor(hexaAlpha(coral, 0.26)), style.NoShrink(true)).Label(t("去处理", "Review"))
						goBtn.Style(style.Hover(style.Background(hexaAlpha(coral, 0.18))))
						goBtn.Children(func() {
							ui.Text(t("去处理 →", "Review →")).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(coralInk))
						})
						goBtn.OnClick(func() {
							a.openTopicFromTray(item.ChannelID, item.TopicID)
						})
					})
				}
			})
		}

		// Active topics card
		ui.Column().Style(cardStyle(14)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Padding(9, 12, 5, 12), style.Align(style.Center)).Children(func() {
				ui.Text(fmt.Sprintf(t("活跃话题 · %d", "Active topics · %d"), snap.TotalOpenTopics)).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(p.Muted), style.Grow(1))
				allBtn := ui.ButtonBase().Style(style.Height(18), style.Padding(0, 4), style.Radius(4), style.Align(style.Center)).Label(t("查看全部", "View all"))
				allBtn.Style(style.Hover(style.Background(tileBg)))
				allBtn.Children(func() {
					ui.Text(t("查看全部", "View all")).Style(style.FontSize(10.5), style.FontWeight(500), style.TextColor(p.Muted))
				})
				allBtn.OnClick(a.openAllTopicsFromTray)
			})

			if len(snap.Topics) == 0 {
				ui.Column().Style(style.Width(style.Fill), style.Padding(18, 12, 20, 12), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Text(t("还没有活跃话题", "No active topics yet")).Style(style.FontSize(12), style.TextColor(p.Muted))
					startBtn := ui.ButtonBase().Style(style.Height(26), style.Padding(0, 10), style.Radius(8), style.Align(style.Center), style.Background(hexaAlpha(teal, 0.11)), style.BorderWidth(1), style.BorderColor(hexaAlpha(teal, 0.22))).Label(t("发起第一个话题", "Start your first topic"))
					startBtn.Style(style.Hover(style.Background(hexaAlpha(teal, 0.18))))
					startBtn.Children(func() {
						ui.Text(t("发起第一个话题", "Start your first topic")).Style(style.FontSize(11), style.FontWeight(550), style.TextColor(tealInk))
					})
					startBtn.OnClick(a.openNewTopicFromTray)
				})
			} else {
				limit := len(snap.Topics)
				if limit > trayMaxVisibleTopics {
					limit = trayMaxVisibleTopics
				}
				ui.Column().Style(style.Width(style.Fill), style.Padding(0, 5, 5, 5), style.Gap(2)).Children(func() {
					for _, item := range snap.Topics[:limit] {
						a.trayTopicRowView(item, teal, tealInk, coral, coralInk, amber, amberInk, passColor, tileBg, cardEdge)
					}
				})
			}
		})

		// Compact status strip: quota + standalone terminals
		ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Radius(11), style.Gap(8), style.Align(style.Center), style.Background(statusCardColor(p)), style.BorderWidth(1), style.BorderColor(cardEdge)).Children(func() {
			quotaBtn := ui.ButtonBase().Style(style.Grow(1), style.MinWidth(0), style.Gap(7), style.Align(style.Center), style.Radius(6), style.Padding(2, 3)).Label(t("额度", "Quota"))
			quotaBtn.Style(style.Hover(style.Background(tileBg)))
			quotaBtn.Tooltip(t("点击打开额度面板", "Click to open quota panel"))
			quotaBtn.Children(func() {
				q := snap.Quota
				lv := quotaLevel(q.Percent)
				fillCol := quotaToneColor(p, lv)
				pctCol := p.Ink
				if lv != quotaLevelNormal {
					pctCol = quotaToneInk(p, lv)
				}
				trackCol := quotaTrackColor(p)
				ratio := float32(0)
				if q.Known {
					ratio = float32(math.Max(0, math.Min(100, q.Percent)) / 100.0)
				}
				ui.Box().Style(style.Width(40), style.Height(4), style.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
					rad := r.H / 2
					pt.Fill(r, trackCol, rad)
					if ratio > 0 {
						fw := r.W * ratio
						if fw < r.H {
							fw = r.H
						}
						if fw > r.W {
							fw = r.W
						}
						pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: fw, H: r.H}, fillCol, rad)
					}
				})
				if q.Known {
					ui.Spans([]ui.Span{
						{Text: fmt.Sprintf(t("额度 · %s ", "Quota · %s "), q.Label), Style: style.Of(style.FontSize(10.5), style.TextColor(p.Muted))},
						{Text: fmt.Sprintf("%.0f%%", q.Percent), Style: style.Of(style.FontSize(10.5), style.FontWeight(600), style.TextColor(pctCol))},
					}).Style(style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
				} else {
					ui.Text(t("额度 · 查看用量", "Quota · View usage")).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
				}
			})
			quotaBtn.OnClick(a.openQuotaFromTray)

			termLabel := t("终端", "Terminals")
			if snap.TerminalCount > 0 {
				termLabel = fmt.Sprintf(t("终端 · %d", "Terminals · %d"), snap.TerminalCount)
			}
			termBtn := ui.ButtonBase().Style(style.Height(20), style.Padding(0, 7), style.Radius(6), style.Gap(4), style.Align(style.Center), style.Background(tileBg), style.BorderWidth(1), style.BorderColor(tileEdge), style.NoShrink(true)).Label(termLabel)
			termBtn.Style(style.Hover(style.Background(p.Hover)))
			termBtn.Children(func() {
				if svg := Chrome("terminal"); svg != nil {
					ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
				}
				ui.Text(termLabel).Style(style.FontSize(10), style.FontWeight(550), style.TextColor(p.Ink))
			})
			termBtn.OnClick(a.openTerminalsFromTray)
		})

		// Bottom footer row
		ui.Row().Style(style.Width(style.Fill), style.Padding(1, 4, 0, 4), style.Align(style.Center)).Children(func() {
			setBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 6), style.Radius(6), style.Gap(4), style.Align(style.Center)).Label(t("设置", "Settings"))
			setBtn.Style(style.Hover(style.Background(tileBg)))
			setBtn.Children(func() {
				if svg := Chrome("gear"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted))
				}
				ui.Text(t("设置", "Settings")).Style(style.FontSize(11), style.FontWeight(500), style.TextColor(p.Muted))
			})
			setBtn.OnClick(func() {
				a.closeTrayFlyout()
				a.showWindow()
				a.openSettings()
			})

			ui.Spacer()

			openBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 6), style.Radius(6), style.Align(style.Center)).Label(t("打开主窗口", "Open Window"))
			openBtn.Style(style.Hover(style.Background(tileBg)))
			openBtn.Children(func() {
				ui.Text(t("打开主窗口", "Open Window")).Style(style.FontSize(11), style.FontWeight(500), style.TextColor(p.Muted))
			})
			openBtn.OnClick(func() {
				a.closeTrayFlyout()
				a.showWindow()
			})

			quitBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 6), style.Radius(6), style.Align(style.Center)).Label(t("退出", "Quit"))
			quitBtn.Style(style.Hover(style.Background(tileBg)))
			quitBtn.Children(func() {
				ui.Text(t("退出", "Quit")).Style(style.FontSize(11), style.FontWeight(500), style.TextColor(p.Muted))
			})
			quitBtn.OnClick(func() {
				a.closeTrayFlyout()
				a.QuitEnding()
			})
		})
	})
}

func (a *App) trayTopicRowView(item trayTopicItem, teal, tealInk, coral, coralInk, amber, amberInk, passColor, tileBg, cardEdge style.Color) {
	p := a.palette
	row := ui.Row().Style(style.Width(style.Fill), style.Padding(8), style.Radius(10), style.Gap(9), style.Align(style.Center))
	row.Style(style.Hover(style.Background(tileBg)))
	hovered := hoverSignal(row)
	row.OnClick(func() {
		a.openTopicFromTray(item.ChannelID, item.TopicID)
	})
	row.Children(func() {
		// Status indicator slot
		ui.Box().Style(style.Width(16), style.Height(16), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			switch {
			case item.RunningCount > 0:
				ui.Box().Style(style.Width(7), style.Height(7), style.Radius(3.5), style.Background(teal))
			case item.HasApproval:
				ui.Box().Style(style.Width(7), style.Height(7), style.Radius(3.5), style.Background(amber))
			case item.VerifyState == channels.VerifyPass:
				if svg := Chrome("check"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(passColor))
				}
			case item.Paused:
				if svg := Chrome("pause"); svg != nil {
					ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Muted))
				}
			default:
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(hexaAlpha(p.Muted, 0.45)))
			}
		})

		// Middle text + avatars
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
				kLabel, kFg, kBg := trayKindStyle(item.Kind, p, teal, tealInk, coral, coralInk, amber, amberInk)
				ui.Row().Style(style.Height(15), style.Padding(0, 4.5), style.Radius(4), style.Background(kBg), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Text(kLabel).Style(style.FontSize(9.5), style.FontWeight(600), style.TextColor(kFg))
				})
				ui.Text(item.Title).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			})
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				switch {
				case item.Activity != "" && item.RunningCount > 0:
					ui.Spans([]ui.Span{
						{Text: item.ChannelName + " · ", Style: style.Of(style.FontSize(10.5), style.TextColor(p.Muted))},
						{Text: item.Activity, Style: style.Of(style.FontSize(10.5), style.FontWeight(500), style.TextColor(tealInk))},
					}).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				case item.Activity != "":
					ui.Text(item.ChannelName+" · "+item.Activity).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				default:
					ui.Text(item.ChannelName).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				}
				if len(item.MemberKinds) > 0 {
					ui.Row().Style(style.Gap(2), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						for _, kind := range item.MemberKinds {
							c := agentColor(p, agentsession.AgentKind(kind))
							ui.Box().Style(style.Width(15), style.Height(15), style.Radius(4.5), style.Background(statusCardColor(p)), style.BorderWidth(1), style.BorderColor(cardEdge), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
								AgentMark(kind, 10, c)
							})
						}
					})
				}
			})
		})

		// Right edge: relative timestamp <-> hover quick actions
		ui.Row().Style(style.MinWidth(34), style.Align(style.Center), style.Justify(style.End), style.NoShrink(true)).Children(func() {
			ui.DynamicOn(hovered.Get, func(isHover bool) {
				if !isHover {
					timeLabel := ""
					if !item.UpdatedAt.IsZero() {
						timeLabel = relativeCompact(item.UpdatedAt)
					}
					ui.Text(timeLabel).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.NoShrink(true))
					return
				}
				if item.RunningCount > 0 {
					ui.Row().Style(style.Gap(3), style.Align(style.Center)).Children(func() {
						pauseIcon := "pause"
						pauseTip := t("暂停话题", "Pause topic")
						if item.Paused {
							pauseIcon = "play"
							pauseTip = t("继续话题", "Resume topic")
						}
						pauseBtn := ui.ButtonBase().Style(style.Width(22), style.Height(22), style.Radius(6), style.Background(statusCardColor(p)), style.BorderWidth(1), style.BorderColor(cardEdge), style.Align(style.Center), style.Justify(style.Center)).Label(pauseTip)
						pauseBtn.Style(style.Hover(style.Background(p.Hover)))
						pauseBtn.Tooltip(pauseTip)
						pauseBtn.Children(func() {
							if svg := Chrome(pauseIcon); svg != nil {
								ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Ink))
							}
						})
						pauseBtn.OnClick(func() {
							a.channelSetTopicPaused(item.ChannelID, item.TopicID, !item.Paused)
							a.refreshTrayFlyout()
						})

						stopBtn := ui.ButtonBase().Style(style.Width(22), style.Height(22), style.Radius(6), style.Background(statusCardColor(p)), style.BorderWidth(1), style.BorderColor(cardEdge), style.Align(style.Center), style.Justify(style.Center)).Label(t("停止运行", "Stop"))
						stopBtn.Style(style.Hover(style.Background(hexaAlpha(coral, 0.14)), style.BorderColor(hexaAlpha(coral, 0.28))))
						stopBtn.Tooltip(t("停止运行", "Stop running"))
						stopBtn.Children(func() {
							ui.Box().Style(style.Width(7), style.Height(7), style.Radius(1.5), style.Background(coralInk))
						})
						stopBtn.OnClick(func() {
							a.channelCancelTopic(item.ChannelID, item.TopicID)
							a.refreshTrayFlyout()
						})
					})
					return
				}
				enterBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 6), style.Radius(6), style.Background(statusCardColor(p)), style.BorderWidth(1), style.BorderColor(cardEdge), style.Align(style.Center)).Label(t("进入", "Open"))
				enterBtn.Style(style.Hover(style.Background(p.Hover)))
				enterBtn.Children(func() {
					ui.Text(t("进入 →", "Open →")).Style(style.FontSize(10), style.FontWeight(550), style.TextColor(p.Ink))
				})
				enterBtn.OnClick(func() {
					a.openTopicFromTray(item.ChannelID, item.TopicID)
				})
			})
		})
	})
}

func trayKindStyle(kind channels.TopicKind, p Palette, teal, tealInk, coral, coralInk, amber, amberInk style.Color) (label string, fg, bg style.Color) {
	switch channels.NormalizeTopicKind(kind) {
	case channels.TopicFeature:
		return t("需求", "Feature"), tealInk, hexaAlpha(teal, 0.12)
	case channels.TopicBug:
		return "Bug", coralInk, hexaAlpha(coral, 0.12)
	case channels.TopicInvestigate:
		return t("排查", "Debug"), amberInk, hexaAlpha(amber, 0.14)
	default:
		return t("常规", "General"), p.Muted, hexaAlpha(p.Muted, 0.10)
	}
}
