package app

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) studioMode() protocol.WorkspaceMode {
	if a.studioLastMode == protocol.WorkspaceGit {
		return protocol.WorkspaceGit
	}
	return protocol.WorkspaceCode
}

// desktopModeHeader is the only titlebar inside the expanded sidebar.
func (a *App) desktopModeHeader() {
	ui.Row().Key("desktop-mode-header").Style(style.Height(lightsRowHeight), style.Padding(0, 8), style.Align(style.Center), style.Gap(4)).DragWindow().Children(func() {
		ui.Box().Style(style.Width(61), style.NoShrink(true))
		a.desktopModePicker()
		ui.Spacer()
		a.desktopTopButton("sidebar", t("收起侧边栏", "Hide sidebar"), false, a.toggleRail)
	})
}

// desktopRevealControls occupy only the main titlebar when the sidebar is
// folded. There is no alternate vertical rail or empty sidebar surface.
func (a *App) desktopRevealControls() {
	watchUI(func() bool { return a.railCollapsed }, func(collapsed bool) {
		if !collapsed {
			return
		}
		ui.Row().Style(style.Height(lightsRowHeight), style.AlignSelf(style.Start), style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Box().Style(style.Width(55), style.NoShrink(true))
			a.desktopTopButton("sidebar", t("展开侧边栏", "Show sidebar"), false, a.toggleRail)
		})
	})
}

func (a *App) desktopModePicker() {
	p := a.palette
	crew := a.mode() == protocol.WorkspaceChannels
	accent := hex(0x4E6C94)
	if crew {
		accent = hex(0x397364)
	}
	if p.Dark {
		accent = hex(0xA9BDD9)
		if crew {
			accent = hex(0xA2CDB9)
		}
	}
	btn := ui.ButtonBase().Key("desktop-mode-picker").Style(style.Height(28), style.Gap(5), style.Padding(0, 3), style.Align(style.Center), style.Radius(5), style.Hover(style.Background(p.DrawerHover))).Label(t("切换工作模式", "Switch workspace"))
	btn.Children(func() {
		ui.Text("CodeBay").Style(style.FontSize(12), style.FontWeight(550), style.TextColor(p.Ink))
		ui.Row().Style(style.Height(20), style.Padding(0, 5), style.Gap(3), style.Align(style.Center), style.Radius(4), style.Background(hexaAlpha(accent, .14))).Children(func() {
			name := "Studio"
			if crew {
				name = "Crew"
			}
			icon := "code"
			if crew {
				icon = "message-circle"
			}
			ui.Icon(Chrome(icon)).Style(style.Width(11), style.Height(11), style.TextColor(accent))
			ui.Text(name).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(accent))
		})
		ui.Icon(Chrome("chevron-down")).Style(style.Width(10), style.Height(10), style.TextColor(p.DrawerFaint))
	})
	opened := ui.NewSignal(false)
	btn.OnClick(func() { opened.Set(!opened.Peek()) })
	ui.Popover(btn, opened, func(panel ui.Element) {
		panel.Style(style.Width(248), style.Padding(5), style.Radius(10), style.Background(p.PopoverGround))
		for _, choice := range []struct {
			mode                           protocol.WorkspaceMode
			name, description, label, icon string
			selected                       bool
		}{
			{protocol.WorkspaceChannels, "CodeBay Crew", t("对话、团队协作与成果", "Conversations, teamwork & deliverables"), t("Crew · 消息与协作", "Crew · Messages & collaboration"), "message-circle", crew},
			{a.studioMode(), "CodeBay Studio", t("编码、审查与项目管理", "Code, review & project management"), t("Studio · 编写与审查代码", "Studio · Build & review code"), "code", !crew},
		} {
			choice := choice
			mark := hex(0x4E6C94)
			if choice.mode == protocol.WorkspaceChannels {
				mark = hex(0x397364)
			}
			if p.Dark {
				mark = hex(0xA9BDD9)
				if choice.mode == protocol.WorkspaceChannels {
					mark = hex(0xA2CDB9)
				}
			}
			row := ui.ButtonBase().Style(style.Width(style.Fill), style.Height(52), style.Padding(0, 8), style.Gap(8), style.Radius(7), style.Align(style.Center), panelRowState(p, choice.selected)).Label(choice.label)
			row.Children(func() {
				ui.Box().Style(style.Width(28), style.Height(28), style.Radius(7), style.Background(hexaAlpha(mark, .16)), style.Align(style.Center), style.Justify(style.Center)).Children(func() { ui.Icon(Chrome(choice.icon)).Style(style.Width(15), style.Height(15), style.TextColor(mark)) })
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(choice.name).Style(style.FontSize(13), style.FontWeight(550), style.TextColor(p.Ink))
					ui.Text(choice.description).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
				})
				if choice.selected {
					ui.Icon(Chrome("check")).Style(style.Width(14), style.Height(14), style.TextColor(mark))
				}
			})
			row.OnClick(func() { opened.Set(false); a.switchMode(choice.mode) })
		}
	}, ui.Placement{Side: ui.SideBottom, Align: style.Start, Offset: 4})
}

func (a *App) studioTabs() {
	p := a.palette
	ui.Row().Style(style.Height(33), style.Padding(0, 12), style.Gap(12), style.Align(style.Center)).Children(func() {
		for _, mode := range []protocol.WorkspaceMode{protocol.WorkspaceCode, protocol.WorkspaceGit} {
			mode := mode
			active := a.mode() == mode || (mode == protocol.WorkspaceCode && a.mode() == protocol.WorkspaceAgent)
			label := t("工作台", "Workbench")
			if mode == protocol.WorkspaceGit {
				label = "Git"
			}
			ink := p.DrawerMuted
			if active {
				ink = p.Ink
			}
			btn := ui.ButtonBase().Key(fmt.Sprintf("studio-mode:%d", mode)).Style(style.Height(32), style.Grow(1), style.Align(style.Center), style.Gap(5), style.Justify(style.Center)).Label(label)
			btn.Children(func() {
				ui.Text(label).Style(style.FontSize(12), style.TextColor(ink))
				if mode == protocol.WorkspaceGit && a.wbChangeCount() > 0 {
					ui.Text(fmt.Sprint(a.wbChangeCount())).Style(style.FontSize(10), style.TextColor(p.Brand))
				}
				if active {
					ui.Box().Style(style.Position(style.Absolute), style.Bottom(0), style.Left(0), style.Right(0), style.Height(2), style.Background(p.Brand))
				}
			})
			btn.OnClick(func() { a.navigate(mode) })
		}
	})
	a.drawerDivider()
}

func (a *App) openStudioManager() {
	a.studioReturnMode = a.mode()
	if a.studioReturnMode == protocol.WorkspaceProjects || a.studioReturnMode == protocol.WorkspaceAgent {
		a.studioReturnMode = a.studioMode()
	}
	a.projectMenuOpen = false
	a.navigate(protocol.WorkspaceProjects)
}

func (a *App) closeStudioManager() {
	mode := a.studioReturnMode
	if mode != protocol.WorkspaceGit && mode != protocol.WorkspaceChannels {
		mode = protocol.WorkspaceCode
	}
	a.navigate(mode)
}

func (a *App) openNavigationPalette() {
	if a.mode() == protocol.WorkspaceCode || a.mode() == protocol.WorkspaceGit {
		if a.projectMenuOpen {
			a.projectMenuOpen = false
			return
		}
		a.openProjectPicker()
		return
	}
	a.setPaletteOpen(!a.paletteOpen)
}

func (a *App) openProjectPicker() {
	a.projectMenuQuery = ""
	a.projectPickerIndex = 0
	a.projectMenuOpen = true
}

func (a *App) projectPickerDialog() {
	panelDialog(bindUI(&a.projectMenuOpen), func(panel ui.Element) {
		p := a.palette
		panel.Style(desktopDialogSurface(p))
		panelForm(500).Children(func() {
			a.desktopDialogHeader(t("快速切换项目", "Switch project"), t("关闭", "Close"), func() { a.projectMenuOpen = false })
			panelSearchRow(p, func() {
				input := ui.TextInput(bindUI(&a.projectMenuQuery))
				input.Placeholder(t("搜索项目、机器或路径", "Search projects, machines or paths")).Style(style.Grow(1), style.MinWidth(0), style.Background(style.Transparent), style.BorderWidth(0)).AutoFocus()
				input.OnChange(func() { a.projectPickerIndex = 0 })
				input.OnTextKey(func(k ui.TextKey) bool {
					items := a.matchingPickerProjects()
					switch k.Key {
					case ui.KeyDown:
						if len(items) > 0 {
							a.projectPickerIndex = (a.projectPickerIndex + 1) % len(items)
						}
						return true
					case ui.KeyUp:
						if len(items) > 0 {
							a.projectPickerIndex = (a.projectPickerIndex + len(items) - 1) % len(items)
						}
						return true
					case ui.KeyEnter:
						if len(items) > 0 {
							pr := items[min(a.projectPickerIndex, len(items)-1)]
							a.projectMenuOpen = false
							a.switchProject(pr.ID)
						}
						return true
					}
					return false
				})
			})
			ui.ScrollView().TrackScroll(a.scrollState("desktop-project-picker")).Style(style.MaxHeight(dialogHeight(460, dialogInsets+146)), style.MinHeight(0), style.Gap(3)).Children(func() {
				watchUI(a.projectPickerRevision, func(string) {
					items := a.matchingPickerProjects()
					recent := a.recentPickerProjects(items)
					lastSection := ""
					for i, pr := range items {
						section := "host:" + pr.Remote
						label := hostLabel(pr.Remote)
						if pr.ID == a.activeProject {
							section, label = "current", t("当前项目", "Current project")
						} else if recent[pr.ID] {
							section, label = "recent", t("最近使用", "Recently opened")
						}
						if section != lastSection {
							ui.Text(label).Style(style.FontSize(11), style.TextColor(p.Muted), style.Padding(5, 4))
							lastSection = section
						}
						a.projectPickerRow(pr, i == a.projectPickerIndex)
					}
					if len(items) == 0 {
						text := t("没有匹配的项目", "No matching projects")
						if len(a.activeProjects()) == 0 {
							text = t("尚未添加项目。添加本地目录或连接远程机器即可开始。", "Add a local folder or connect a remote machine to get started.")
						}
						ui.Text(text).Style(style.FontSize(12), style.TextColor(p.Muted))
					}
				})
			})
			a.drawerDivider()
			ui.Row().Style(style.Height(36), style.Align(style.Center), style.Gap(8)).Children(func() {
				btn := ui.Row().Style(style.Height(30), style.Padding(0, 6), style.Gap(6), style.Align(style.Center), style.Radius(6), style.Hover(style.Background(p.Hover))).Label(t("管理机器与项目", "Manage machines & projects"))
				btn.Children(func() {
					ui.Icon(Chrome("project-grid")).Style(style.Width(14), style.Height(14), style.TextColor(p.Muted))
					ui.Text(t("管理机器与项目", "Manage machines & projects")).Style(style.FontSize(12), style.TextColor(p.Muted))
				})
				btn.OnClick(a.openStudioManager)
				ui.Spacer()
				ui.Text(t("↑ ↓ 选择 · Enter 打开", "↑ ↓ select · Enter open")).Style(style.FontSize(11), style.TextColor(p.Muted))
			})
		})
	})
}

func (a *App) desktopSidebarFooter() {
	p := a.palette
	ui.Box().Style(style.Height(1), style.Background(p.Hairline), style.Width(style.Fill))
	ui.Row().Key("desktop-sidebar-footer").Style(style.Height(42), style.Padding(0, 10), style.Gap(3), style.Align(style.Center)).Children(func() {
		watchUI(a.daemonIndicator, func(mark daemonIndicator) {
			btn := ui.ButtonBase().Style(style.Height(25), style.Grow(1), style.MinWidth(0), style.Gap(5), style.Align(style.Center), style.Justify(style.Start), style.Radius(5), style.Hover(style.Background(p.DrawerHover))).Tooltip(mark.tip)
			btn.Children(func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(mark.ink), style.NoShrink(true))
				label := mark.caption
				ui.Text(label).Style(style.FontSize(11), style.TextColor(p.DrawerMuted), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
			})
			btn.OnClick(func() { a.openSettingsPage("daemon") })
		})
		watchUI(func() int { _, n := a.pendingApprovalSummary(); return n + a.channelPendingApprovalCount() }, func(n int) {
			if n > 0 {
				btn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 5), style.Radius(5), style.Gap(3), style.Align(style.Center), style.Background(hexaAlpha(p.Amber, .14))).Label(t("待审批", "Pending approvals"))
				btn.Children(func() {
					ui.Icon(Chrome("shield-check")).Style(style.Width(13), style.Height(13), style.TextColor(p.Amber))
					ui.Text(fmt.Sprint(n)).Style(style.FontSize(11), style.TextColor(p.Amber))
				})
				btn.OnClick(a.openDesktopApproval)
			}
		})
		watchUI(func() int { return a.bgTaskState().unreadNotices() }, func(n int) {
			btn := ui.ButtonBase().Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.Radius(5), style.Hover(style.Background(p.DrawerHover))).Label(t("通知中心", "Notifications"))
			btn.Children(func() {
				ui.Icon(Chrome("bell")).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerMuted))
				if n > 0 {
					ui.Box().Style(style.Position(style.Absolute), style.Top(2), style.Right(2), style.Width(6), style.Height(6), style.Radius(3), style.Background(p.Red))
				}
			})
			btn.OnClick(a.openDesktopNotifications)
		})
		btn := ui.ButtonBase().Key("desktop-sidebar-more").Style(style.Width(27), style.Height(26), style.Align(style.Center), style.Justify(style.Center), style.Radius(5), style.Hover(style.Background(p.DrawerHover))).Label(t("管理与设置", "Management & settings"))
		btn.Children(func() {
			ui.Icon(Chrome("ellipsis")).Style(style.Width(16), style.Height(16), style.TextColor(p.DrawerMuted))
		})
		a.desktopActionPopover(btn, t("管理与设置", "Management & settings"), 238, ui.SideTop, a.desktopManagementActions)
	})
}

// Current, up to five genuinely opened recent projects, then host groups.
func (a *App) recentPickerProjects(items []protocol.Project) map[string]bool {
	var opened []protocol.Project
	for _, pr := range items {
		if pr.ID != a.activeProject && pr.LastOpenedAt != nil && !pr.LastOpenedAt.IsZero() {
			opened = append(opened, pr)
		}
	}
	sort.SliceStable(opened, func(i, j int) bool { return opened[i].LastOpenedAt.After(*opened[j].LastOpenedAt) })
	result := map[string]bool{}
	for _, pr := range opened[:min(5, len(opened))] {
		result[pr.ID] = true
	}
	return result
}

func (a *App) matchingPickerProjects() []protocol.Project {
	query := strings.ToLower(strings.TrimSpace(a.projectMenuQuery))
	var current, matches, others, recent []protocol.Project
	var remotes []string
	for _, pr := range a.activeProjects() {
		if strings.Contains(strings.ToLower(pr.Name+" "+pr.Remote+" "+pr.Path), query) {
			matches = append(matches, pr)
		}
	}
	recentIDs := a.recentPickerProjects(matches)
	for _, pr := range matches {
		switch {
		case pr.ID == a.activeProject:
			current = append(current, pr)
		case recentIDs[pr.ID]:
			recent = append(recent, pr)
		default:
			others = append(others, pr)
			remotes = append(remotes, pr.Remote)
		}
	}
	sort.SliceStable(recent, func(i, j int) bool { return recent[i].LastOpenedAt.After(*recent[j].LastOpenedAt) })
	current = append(current, recent...)
	for _, host := range hostOrder(remotes) {
		for _, pr := range others {
			if pr.Remote == host {
				current = append(current, pr)
			}
		}
	}
	return current
}

// Connection updates refresh just the option list, not the search field.
func (a *App) projectPickerRevision() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%d|%s", a.projectMenuQuery, a.projectPickerIndex, a.activeProject)
	for _, pr := range a.matchingPickerProjects() {
		status, _ := a.machineStatus(pr.Remote)
		fmt.Fprintf(&b, "|%s:%s:%s:%s:%t", pr.ID, pr.Name, pr.Path, status, pr.LastOpenedAt != nil)
	}
	return b.String()
}

func (a *App) studioWelcome() {
	p := a.palette
	ui.Column().Style(style.Grow(1), style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		ui.Row().Style(style.Height(lightsRowHeight), style.Width(style.Fill), style.Padding(0, 10), style.Align(style.Center)).DragWindow().Children(a.desktopRevealControls)
		ui.Column().Style(style.Grow(1), style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Gap(14)).Children(func() {
			ui.Icon(Chrome("folder-open")).Style(style.Width(36), style.Height(36), style.TextColor(p.Muted))
			ui.Text(t("打开你的第一个项目", "Open your first project")).Style(style.FontSize(19), style.FontWeight(600), style.TextColor(p.Ink))
			ui.Text(t("在本机或远程机器上开发，所有项目都可随时切换。", "Work locally or on a remote machine and switch projects at any time.")).Style(style.FontSize(13), style.TextColor(p.Muted), style.MaxWidth(360), style.TextAlign(style.Center))
			panelPrimaryButton(t("打开本地项目…", "Open local project…")).OnClick(a.pickProject)
			ui.Button(t("添加远程机器…", "Add remote machine…")).OnClick(a.openAddMachineDialog)
			ui.Button(t("管理机器与项目", "Manage machines & projects")).OnClick(a.openStudioManager)
		})
	})
}

// The compact notification surface is a read-only projection of the existing
// event log; opening full logs preserves all records and existing controls.
func (a *App) openDesktopNotifications() {
	m := a.bgTaskState()
	if m.open && m.sidebarNotifications {
		m.open = false
	} else {
		m.open = true
		m.activeTab = bgTabLogs
		m.sidebarNotifications = true
		m.inbox.filter = 0
	}
	m.rev++
	a.refreshModel()
}

func (a *App) desktopNotificationPanel(m *bgTaskManager) {
	p := a.popoverPalette()
	close := func() { m.open = false; m.sidebarNotifications = false; m.rev++; a.refreshModel() }
	panel := ui.Column().Key("desktop-notifications").Style(style.Position(style.Absolute), style.Left(max(10, a.resolvedRailWidth()-298)), style.Bottom(46), style.Width(dialogWidth(358, 24)), style.MaxHeight(dialogHeight(370, 68)), floatingPanel(p), style.Background(p.PopoverGround), style.Radius(10), style.Padding(8), style.Gap(4), style.Overflow(style.Clip))
	panel.OnHover(func(bool) {})
	panel.OverlayShortcut(0, ui.KeyEscape, close)
	panel.OnPressOutside(close)
	panel.Children(func() {
		ui.Row().Style(style.Height(26), style.Align(style.Center), style.Gap(5)).Children(func() {
			ui.Text(t("通知中心", "Notifications")).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
			a.headerButton("x", t("关闭", "Close"), false, close)
		})
		a.inboxList()
	})
}

func (a *App) openDesktopApproval() {
	tabs, count := a.pendingApprovalSummary()
	requests := a.channelPendingApprovals()
	if count+a.channelPendingApprovalCount() == 1 {
		if len(requests) == 1 {
			it := requests[0]
			dst := noticeTarget{kind: noticeInput, channel: it.ChannelID, topic: it.TopicID, member: it.MemberID, attempt: it.Attempt}
			if it.Request != nil {
				dst.request = it.Request.ID
			} else if it.Elicit != nil {
				dst.question = true
				dst.request = it.Elicit.ID
			}
			a.visitNotice(dst)
			return
		}
		if len(tabs) == 1 {
			a.jumpToPendingApproval(1)
			return
		}
	}
	a.openNotificationSettings(true)
}

func (a *App) desktopManagementMenu(m *ui.Menu) {
	m.Item(t("管理机器与项目", "Manage machines & projects")).OnClick(a.openStudioManager)
	m.Item(t("机器人档案", "Bot directory")).OnClick(func() { a.navigate(protocol.WorkspaceChannels); a.openProfilesDMModal() })
	m.Item(t("定时任务", "Scheduled tasks")).OnClick(func() { a.navigate(protocol.WorkspaceChannels); a.openCronDashboard("") })
	m.Separator()
	m.Item(t("Mesh 组网", "Mesh network")).OnClick(func() { a.openSettingsPage("mesh") })
	m.Item(t("手机配对", "Mobile pairing")).OnClick(func() { a.openSettingsPage("pairing") })
	m.Item(t("模型额度", "Model usage")).OnClick(a.openQuotaSettings)
	m.Item(t("后台任务", "Background tasks")).OnClick(func() { a.openBackgroundSettings(bgTabTasks) })
	m.Separator()
	m.Item(t("命令面板", "Command palette")).OnClick(func() { a.setPaletteOpen(true) })
	m.Item(t("切换外观", "Switch appearance")).OnClick(a.toggleAppearance)
	m.Item(t("设置…", "Settings…")).OnClick(a.openSettings)
}

func (a *App) desktopManagementActions() []desktopAction {
	return []desktopAction{
		{icon: "project-grid", label: t("管理机器与项目", "Manage machines & projects"), run: a.openStudioManager},
		{icon: "bot", label: t("机器人档案", "Bot directory"), run: func() { a.navigate(protocol.WorkspaceChannels); a.openProfilesDMModal() }},
		{icon: "clock", label: t("定时任务", "Scheduled tasks"), run: func() { a.navigate(protocol.WorkspaceChannels); a.openCronDashboard("") }},
		{separator: true},
		{icon: "workflow", label: t("Mesh 组网", "Mesh network"), run: func() { a.openSettingsPage("mesh") }},
		{icon: "smartphone", label: t("手机配对", "Mobile pairing"), run: func() { a.openSettingsPage("pairing") }},
		{icon: "gauge", label: t("模型额度", "Model usage"), run: a.openQuotaSettings},
		{icon: "list-checks", label: t("后台任务", "Background tasks"), run: func() { a.openBackgroundSettings(bgTabTasks) }},
		{separator: true},
		{icon: "search", label: t("命令面板", "Command palette"), run: func() { a.setPaletteOpen(true) }},
		{icon: "moon", label: t("切换外观", "Switch appearance"), run: a.toggleAppearance},
		{icon: "gear", label: t("设置…", "Settings…"), run: a.openSettings},
	}
}

// recordProjectOpened uses the existing daemon RPC; a slow daemon must not
// block a project switch. The cached timestamp updates immediately.
func (a *App) recordProjectOpened(id string) {
	now := time.Now().UTC()
	for i := range a.projectList {
		if a.projectList[i].ID != id {
			continue
		}
		a.projectList[i].LastOpenedAt = &now
		if call := a.rpcFunc(); call != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
				defer cancel()
				_ = call(ctx, protocol.MethodProjectsTouch, map[string]any{"id": id, "at": now.Format(time.RFC3339)}, nil)
			}()
		}
		return
	}
}
