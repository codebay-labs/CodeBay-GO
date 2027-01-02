package app

import (
	"fmt"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

const sessionsShown = 12
const drawerMarkSize float32 = 20

// card is the shell the main workspace+dock column wears: a floating rounded
// panel over the neutral canvas, with a crisp edge and soft lift.
func (a *App) card(e ui.Element, fill style.Color) ui.Element {
	return e.Style(style.Height(style.Fill), style.Radius(cardRadius), style.Background(fill), style.BorderWidth(1), style.BorderColor(a.palette.CardEdge), style.Overflow(style.Clip))
}

// drawerDivider is the converged inset hairline used sparingly inside the
// floating frosted sidebar card.
func (a *App) drawerDivider() {
	ui.Row().Style(style.Padding(0, 12), style.Width(style.Fill)).Children(func() {
		ui.Box().Style(style.Grow(1), style.Height(1), style.Background(a.palette.DrawerDivider))
	})
}

// railCard paints the selected navigation plate: a lifted white card in the
// light theme and a raised titanium plate with a top highlight in the dark.
func (a *App) railCard(e ui.Element) ui.Element {
	p := a.palette
	e = e.Style(style.Background(p.RailActiveFill))
	if p.Dark {
		return e.Style(style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.RailActiveEdge, Inset: true}, style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.RailActiveShadow}))
	}
	return e.Style(style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.RailActiveShadow}, style.BoxShadow{X: 0, Y: 0, Blur: 0, Spread: 0.5, Color: p.RailActiveEdge}))
}

// Keep rail tips beside their controls, clear of the native window buttons.
func (a *App) railTooltip(button ui.Element, text string) {
	p := a.palette
	button.Description(text)
	button = button.TooltipPlacement(ui.Placement{Side: ui.SideRight, Align: style.Center, Offset: 6})
	ui.TooltipBase(button, text, func(tip ui.Element) {
		tip.Style(style.MaxWidth(320), style.Padding(5, 8), style.Radius(6), style.Background(p.Ink), style.TextColor(p.OnInk), style.Shadow(style.BoxShadow{Y: 2, Blur: 8, Color: style.RGBA(0, 0, 0, 0.2)})).Children(func() { ui.Text(text).Style(style.FontSize(12)) })
	})
}

// railToolButton is a quiet icon-only control on the activity rail: no resting
// plate, a tool glyph, a translucent wash on hover, and the navigation card
// when active (the folded drawer toggle).
func (a *App) railToolButton(name string, width, height, radius, glyph float32, label string, active bool, run func()) ui.Element {
	p := a.palette
	btn := ui.ButtonBase().Style(style.Width(width), style.Height(height), style.Radius(radius), style.NoShrink(true), style.Justify(style.Center), style.Align(style.Center), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Shadow: true})).Label(label)

	a.railTooltip(btn, label)
	colour := p.RailToolGlyph
	switch {
	case active:
		colour = p.RailGlyphActive
		a.railCard(btn)
	default:
		btn.Style(style.Hover(style.Background(p.RailToolHover)))
	}
	btn.Children(func() {
		if svg := Chrome(name); svg != nil {
			ui.Icon(svg).Style(style.Width(glyph), style.Height(glyph), style.TextColor(colour))
		}
	})
	btn.OnClick(func() {
		if run != nil {
			run()
		}
	})
	return btn
}

// The native controls and icon buttons share the rail's centerline.
func (a *App) activityRail() {
	watchUI(func() string {
		_, pending := a.pendingApprovalSummary()
		return fmt.Sprintf("%t|%d|%d|%d|%d|%d|%d|%t", a.railCollapsed, a.mode(), pending, a.agentRunningCount(), a.channelPendingApprovalCount(), a.channelRunningCount(), a.wbChangeCount(), a.palette.Dark)
	}, func(string) { a.activityRailView() })
}

func (a *App) activityRailView() {
	p := a.palette
	// The rail has no surface of its own: it sits directly on the window
	// backdrop, so its colour matches the ground behind it and it carries no
	// divider line of its own.
	ui.Column().Style(style.Width(activityRailWidth), style.NoShrink(true), style.Height(style.Fill), style.Align(style.Center)).
		Children(func() {
			// The native traffic lights overlay this band; dragging it moves
			// the window, as the title bar it replaces did.
			ui.Row().Style(style.Height(lightsRowHeight), style.Width(style.Fill)).DragWindow()
			ui.Box().Style(style.Height(2))
			label := t("折叠抽屉（⌘B）", "Collapse drawer (⌘B)")
			if a.railCollapsed {
				label = t("展开抽屉（⌘B）", "Show drawer (⌘B)")
			}
			a.railToolButton("sidebar", 38, 32, 8, 20, label, a.railCollapsed, a.toggleRail)
			ui.Box().Style(style.Height(8))
			ui.Box().Style(style.Width(28), style.Height(1), style.Background(p.RailRule))
			ui.Box().Style(style.Height(8))
			crew := a.mode() == workspace.Channels
			a.railToolButton("channels", 38, 34, 7, 18, t("Crew · 消息", "Crew · Messages"), crew, func() { a.navigate(workspace.Channels) })
			a.railToolButton("code", 38, 34, 7, 18, t("Studio · 工作台", "Studio · Workbench"), !crew, func() { a.navigate(a.studioMode()) })
			a.dragBand().Style(style.Width(style.Fill))
			ui.Column().Style(style.Padding(0, 0, 10, 0), style.Gap(4), style.Align(style.Center)).Children(func() {
				a.daemonRailButton()
				a.railToolButton("bell", 36, 32, 7, 17, t("通知中心", "Notifications"), false, a.openDesktopNotifications)
				more := ui.ButtonBase().Style(style.Width(36), style.Height(32), style.Align(style.Center), style.Justify(style.Center), style.Radius(7), style.Hover(style.Background(p.RailHover))).Label(t("管理与设置", "Management & settings"))
				more.Children(func() {
					ui.Icon(Chrome("ellipsis")).Style(style.Width(17), style.Height(17), style.TextColor(p.RailToolGlyph))
				})
				more.PopoverMenuButton(a.desktopManagementMenu, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideRight, Align: style.End}})

			})
		})
}

// Use the same artwork in the activity rail and its drawer headings.
func (a *App) modeGlyph(mode workspace.Mode, colour style.Color, size float32) {
	var icon string
	switch mode {
	case workspace.Channels:
		icon = "channels"
	case workspace.Projects:
		icon = "project-grid"
	case workspace.Code:
		icon = "code"
	case workspace.Git:
		icon = "git-branch"
	default:
		return
	}
	ui.Icon(Chrome(icon)).Style(style.Width(size), style.Height(size), style.TextColor(colour))
}

// agentRunningCount is the Agent badge: the active project's conversations
// running now, shells and blank pages aside.
func (a *App) agentRunningCount() int {
	project, ok := a.project(a.activeProject)
	if !ok {
		return 0
	}
	return len(a.liveTabs([]projects.Project{project}))
}

// wbChangeCount is the Git badge: every pending change the workbench holds.
func (a *App) wbChangeCount() int {
	n := 0
	if a.workbench != nil {
		for _, repo := range a.workbench.repos {
			n += len(repo.changes)
		}
	}
	return n
}

// restoreRailWidth applies the saved sidebar width once settings are read.
func (a *App) restoreRailWidth() {
	if a.railWidthRestored || a.settingsValues == nil {
		return
	}
	a.railWidthRestored = true
	a.railWidth = railWidthClamp(float32(settingsFloat(a.settingsValues, float64(railWidth), "ui", "railWidth")))
}

// resolvedRailWidth is the sidebar's width; an App built without New still gets the default.
func (a *App) resolvedRailWidth() float32 {
	if a.railWidth <= 0 {
		return railWidth
	}
	return a.railWidth
}

// railWidthClamp keeps the floating sidebar between its comfortable min and max bounds.
func railWidthClamp(width float32) float32 {
	return float32(settingsClamp(float64(width), float64(railMinWidth), float64(railMaxWidth)))
}

// saveSettledRailWidth persists the sidebar width once a drag finishes moving.
func (a *App) saveSettledRailWidth() {
	c := ui.Current()
	if !a.railWidthKnown {
		a.railWidthKnown = true
		a.railWidthSaved = a.railWidth
		a.railWidthShown = a.railWidth
		return
	}
	if a.railWidth == a.railWidthSaved {
		a.railWidthShown = a.railWidth
		return
	}
	if a.railWidth != a.railWidthShown {
		a.railWidthShown = a.railWidth
		c.After(dockSaveDelay, a.saveSettledRailWidth)
		return
	}
	a.railWidthSaved = a.railWidth
	a.railWidthShown = a.railWidth
	a.saveRailWidth()
}

// saveRailWidth stores the sidebar width in settings.
func (a *App) saveRailWidth() {
	if err := a.saveSetting([]string{"ui", "railWidth"}, float64(a.railWidth)); err != nil {
		a.status = t("保存侧栏宽度失败：", "Could not save the sidebar width: ") + err.Error()
	}
}

// drawer is the floating frosted context card beside the activity rail: the
// project in front and the mode's own list (Agent sessions, Code files, or Git
// commit tree) under it. It floats over the window backdrop with the same
// vertical inset and corner radius as the main workspace card, with a left
// inset off the activity rail, filling the width assigned by the resizable split.
func (a *App) drawer() {
	p := a.palette
	ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Drawer), style.Overflow(style.Clip)).Children(func() {
			a.desktopModeHeader()
			if a.mode() == workspace.Projects {
				a.machineSidebarBack()
				a.machineSidebar()
				a.desktopSidebarFooter()
				return
			}

			if a.mode() != workspace.Channels {
				a.projectSwitchRow()
			}
			switch a.mode() {
			case workspace.Code:
				a.codeSidebar()
				a.drawerDivider()
				btn := ui.Row().Style(style.Height(36), style.Padding(0, 13), style.Align(style.Center), style.Gap(6), style.Hover(style.Background(p.DrawerHover))).Label(t("Agent 会话", "Agent sessions"))
				btn.Children(func() {
					ui.Icon(Chrome("terminal")).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerMuted))
					ui.Text(t("Agent 会话", "Agent sessions")).Style(style.FontSize(12), style.TextColor(p.Muted))
				})
				btn.OnClick(func() { a.editorCollapsed = false; a.editorHistory = false; a.refreshModel() })
			case workspace.Git:
				a.gitSidebar()
			case workspace.Channels:
				watchUI(a.activeDeliverablePreview, func(d *deliverableDemo) {
					if d != nil {
						a.desktopArtifactPreviewSidebar(d)
					} else {
						a.channelsSidebar()
					}
				})
			default:
				a.sessionList()
			}
			a.desktopSidebarFooter()
		})
	})
}

// railTitleRow is the unified Tier-1 header every mode wears: a caption and a
// tinted count pill on the left, tool buttons on the right, fixed height so
// switching modes never moves the search row below it.
func (a *App) railTitleRow(caption, pill string, tint style.Color, icons func()) {
	p := a.palette
	ui.Row().Style(style.Height(topBarHeight), style.Padding(0, railGutter), style.Gap(6), style.Align(style.Center)).Children(func() {
		ui.Text(caption).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.MaxLines(1))
		if pill != "" {
			ui.Row().Style(style.Height(badgeHeight), style.Padding(0, 6), style.Radius(6), style.Background(hexaAlpha(tint, 0.14)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(pill).Style(style.FontSize(badgeFont), style.TextColor(tint), style.MaxLines(1))
			})
		}
		ui.Spacer()
		ui.Row().Style(style.Gap(2), style.Align(style.Center), style.NoShrink(true)).Children(icons)
	})
}

// railSearchWell is the unified Tier-2 filter: a frosted 30px well inside a
// fixed 36px row. bound drives a live field; onClick makes the well a button
// that opens an overlay instead; trailing rides the right edge.
func (a *App) railSearchWell(placeholder string, bound *string, onClick func(), trailing func()) {
	p := a.palette
	clear := hexa(0x000000, 0)
	ui.Row().Style(style.Height(36), style.Padding(2, 12), style.Align(style.Center)).Children(func() {
		well := panelSearchRow(p, func() {
			if bound != nil {
				input := ui.TextInput(bindUI(bound))
				input.Placeholder(placeholder).
					Style(style.FontSize(listItemFont), style.Width(style.Fill), style.Background(clear), style.BorderWidth(0), style.BorderColor(clear))
				input.OnTextKey(func(k ui.TextKey) bool {
					if k.Key != ui.KeyEscape || k.Mods != 0 {
						return false
					}
					*bound = ""
					return true
				})
				if strings.TrimSpace(*bound) != "" {
					a.iconButton("x", t("清空搜索", "Clear search"), func() { *bound = "" })
				}
			} else {
				ui.Text(placeholder).Style(style.FontSize(listItemFont), style.TextColor(p.DrawerMuted), style.Grow(1), style.MaxLines(1))
			}
			if trailing != nil {
				trailing()
			}
		}).Style(style.Width(style.Fill))
		if onClick != nil {
			well.OnClick(onClick).Label(placeholder)
			well.Style(style.Hover(style.Background(p.DrawerWellHover)))
		}

	})
}

// agentHeader is the Agent mode's unified two-tier header: the running count as
// a blue pill, its tools as 22px glyphs, and the session filter below.
func (a *App) sessionList() {
	a.agentHeader()
	ui.ScrollView().TrackScroll(a.scrollState("session-list:"+a.activeProject)).Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 10, 10, 10), style.Gap(2)).Children(func() {
		project, ok := a.project(a.activeProject)
		if !ok {
			ui.Text(t("还没有项目。", "No projects yet.")).Style(style.FontSize(12), style.TextColor(a.palette.DrawerMuted), style.Padding(10))
			return
		}
		group := railGroup{key: "p:" + project.ID, name: project.Name + map[bool]string{true: t(" · 远程", " · remote"), false: ""}[project.Remote != ""],
			path: project.Path, projects: []projects.Project{project}}
		watchUI(func() int { return a.shownOf(group) }, func(extra int) { a.groupSessions(group, extra) })
	})
}

func (a *App) agentHeader() {
	p := a.palette
	pill := ""
	if a.loading[a.activeProject] {
		pill = t("刷新中…", "Refreshing…")
	} else if n := a.agentRunningCount(); n > 0 {
		pill = fmt.Sprintf(t("%d 运行中", "%d running"), n)
	}
	a.railTitleRow(t("Agent 会话", "Agent sessions"), pill, p.Brand, func() {
		a.headerButton("pencil", t("新建会话", "New session"), false, func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.editorHistory = false
				a.newSession(pr, "")
			}
		})
		// Manual refresh: scanOnce is once-per-project, so a repeat click must
		// go straight to the scan, remote bootstrap included (user intent).
		a.headerButton("refresh", t("刷新会话", "Refresh sessions"), a.loading[a.activeProject], func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.scanProject(pr)
			}
		})
	})
	a.railSearchWell(t("搜索会话…", "Search sessions…"), &a.railSearch, nil, nil)
}

// projectSwitchRow is the floating drawer's top row: the project in front,
// chosen from the list, with a frosted add button at its trailing edge.
func (a *App) projectSwitchRow() {
	p := a.palette
	project, hasProject := a.project(a.activeProject)
	name := t("没有项目", "No project")
	if hasProject {
		name = project.Name
	}
	ui.Row().Style(style.Height(36), style.Padding(0, 12), style.Gap(6), style.Align(style.Center)).DragWindow().Children(func() {
		button := ui.Row().Style(style.Height(32), style.Padding(0, 6), style.Gap(8), style.Radius(8), style.Grow(1), style.MinWidth(0), style.Align(style.Center)).Label(name)
		button.Style(style.Hover(style.Background(p.DrawerHover)))
		button.Children(func() {
			ui.Icon(Chrome("folder")).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerMuted))
			ui.Text(name).Style(style.FontSize(13), style.FontWeight(550), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
			if hasProject {
				host := a.machineDisplayName(project.Remote)
				if project.Remote == "" {
					host = t("本机", "Local")
				}
				ui.Text(host).Style(style.FontSize(11), style.TextColor(p.DrawerMuted), style.MaxWidth(82), style.SingleLine(true), style.Ellipsis("…")).Tooltip(host)
			}
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.DrawerFaint))
			}
		})
		button.OnClick(a.openProjectPicker)

	})

}

func (a *App) drawerAddButton(label string, run func()) {
	a.drawerAddControl(label, label).OnClick(run)
}

func (a *App) drawerAddControl(label, tooltip string) ui.Element {
	p := a.palette
	addBtn := ui.ButtonBase().Style(style.Width(28), style.Height(28), style.Radius(8), style.NoShrink(true), style.Justify(style.Center), style.Align(style.Center), style.Background(p.DrawerWell), style.BorderWidth(1), style.BorderColor(p.DrawerWellEdge)).
		Label(label).Tooltip(tooltip)
	addBtn.Style(style.Hover(style.Background(p.DrawerWellHover)), style.Pressed(style.Background(p.DrawerWellHover), style.BorderColor(p.DrawerMuted)))
	addBtn.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerMuted))
		}
	})
	return addBtn
}

func (a *App) collectionHeader(mode workspace.Mode, caption, pill, label string, run func()) {
	p := a.palette
	ui.Row().Style(style.Height(46), style.Padding(2, 12, 0, 18), style.Gap(8), style.Align(style.Center)).DragWindow().Children(func() {
		if mode == workspace.Channels {
			ui.Box().Style(style.Width(drawerMarkSize), style.Height(drawerMarkSize), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				a.modeGlyph(mode, p.Muted, 15)
			})
		} else {
			pair := ideaProjectAvatars[3]
			drawerMark(drawerMarkSize, pair[0], pair[1]).Children(func() {
				a.modeGlyph(mode, hex(0xFFFFFF), 15)
			})
		}
		ui.Text(caption).Style(style.FontSize(workspaceTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.MaxLines(1))
		if pill != "" {
			ui.Row().Style(style.Height(badgeHeight), style.Padding(0, 6), style.Radius(6), style.Background(hexaAlpha(p.Brand, 0.14)), style.Align(style.Center)).Children(func() {
				ui.Text(pill).Style(style.FontSize(badgeFont), style.TextColor(p.Brand), style.MaxLines(1))
			})
		}
		ui.Spacer()
		a.drawerAddButton(label, run)
	})
	a.drawerDivider()
}

// hostOrder lists the distinct hosts of a project list: local ("") first, then
// each SSH destination in alphabetical order. Projects keep their own order
// inside a host.
func hostOrder(remotes []string) []string {
	seen := map[string]bool{}
	var hosts []string
	for _, remote := range remotes {
		if !seen[remote] {
			seen[remote] = true
			hosts = append(hosts, remote)
		}
	}
	sort.Slice(hosts, func(i, j int) bool {
		if (hosts[i] == "") != (hosts[j] == "") {
			return hosts[i] == ""
		}
		return strings.ToLower(hosts[i]) < strings.ToLower(hosts[j])
	})
	return hosts
}

// hostLabel names a host group: local, or the SSH destination itself.
func hostLabel(host string) string {
	if host == "" {
		return t("本地", "Local")
	}
	return host
}

// projectMenuRow is one project of the switcher's popover. Inside a host group
// the host is the heading, so the row drops its own SSH tag.
func (a *App) projectMenuRow(pr projects.Project, grouped bool) {
	a.projectMenuRowState(pr, grouped, false, false)
}
func (a *App) projectPickerRow(pr projects.Project, highlighted bool) {
	a.projectMenuRowState(pr, false, highlighted, true)
}
func (a *App) projectMenuRowState(pr projects.Project, grouped, highlighted, picker bool) {
	p := a.popoverPalette()
	height := float32(28)
	if picker {
		height = 51
	}
	row := ui.Row().Style(style.Height(height), style.Padding(0, 8), style.Gap(10), style.Radius(7), style.Align(style.Center)).Label(pr.Name)
	if picker {
		row.Tooltip(pr.Path)
	}
	switch {
	case highlighted || pr.ID == a.activeProject:
		row.Style(style.Background(p.SelectedRow))
	default:
		row.Style(style.Hover(style.Background(p.Hover)))
	}
	row.Children(func() {
		if picker {
			ui.Icon(Chrome("folder")).Style(style.Width(17), style.Height(17), style.TextColor(p.Muted))
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
				ui.Text(pr.Name).Style(style.FontSize(13), style.FontWeight(550), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
				ui.Text(hostLabel(pr.Remote)+" · "+pr.Path).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…")).Tooltip(pr.Path)
			})
			if pr.Remote != "" {
				label, tint := a.machineStatus(pr.Remote)
				ui.Text(label).Style(style.FontSize(11), style.TextColor(tint), style.NoShrink(true))
			}
			if pr.ID == a.activeProject {
				ui.Icon(Chrome("check")).Style(style.Width(13), style.Height(13), style.TextColor(p.Brand))
			}
		} else {
			a.projectMark(pr, 16)
			ui.Text(pr.Name).Style(style.FontSize(listItemFont), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
		}
		if pr.Remote != "" && !grouped {
			if pr.Shared {
				label, detail, tint := a.projectVFSStatusText(pr)
				ui.Text(t("共享", "Shared")).Style(style.FontSize(badgeFont), style.TextColor(tint)).Tooltip(label + " · " + detail)
			} else if !picker {
				ui.Text("SSH").Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
			}
		} else if pr.Remote != "" && pr.Shared {
			label, detail, tint := a.projectVFSStatusText(pr)
			ui.Text(t("共享", "Shared")).Style(style.FontSize(badgeFont), style.TextColor(tint)).Tooltip(label + " · " + detail)
		}
		// A visible rename affordance for every project, local or SSH: the
		// context menu alone is easy to miss.
		ui.Show(hoverSignal(row), func() {
			edit := ui.Row().Key("proj-rename:"+pr.ID).Style(style.Width(24), style.Height(24), style.Radius(panelControlRadius), style.NoShrink(true)).
				Label(t("重命名", "Rename")).Tooltip(t("重命名", "Rename"))
			edit.Style(style.Hover(style.Background(p.ChipHover)))
			edit.Children(func() {
				ui.Box().Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					if svg := Chrome("pencil"); svg != nil {
						ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
					}
				})
			})
			edit.OnClick(func() {
				a.projectMenuOpen = false
				a.beginRename(pr)
			})
		})
	})
	row.ContextMenu(func(m *ui.Menu) {
		if pr.Remote != "" && pr.Shared {
			statusLabel, statusDetail, _ := a.projectVFSStatusText(pr)
			m.Item(t("共享目录：", "Shared folder: ") + statusLabel + " · " + statusDetail).Disabled(true)
			m.Item(t("重新挂载共享目录", "Remount shared folder")).OnClick(func() {
				a.projectMenuOpen = false
				a.remountProjectVFS(pr)
			})
			m.Item(t("在访达中显示共享目录", "Reveal shared folder in Finder")).OnClick(func() {
				a.projectMenuOpen = false
				a.revealSharedFolder(pr)
			})
			m.Separator()
		}
		m.Item(t("重命名…", "Rename…")).OnClick(func() {
			a.projectMenuOpen = false
			a.beginRename(pr)
		})
		m.Item(t("设置…", "Settings…")).OnClick(func() {
			a.projectMenuOpen = false
			a.beginProjectSettings(pr)
		})
		m.Item(t("移除项目…", "Remove project…")).OnClick(func() {
			a.projectMenuOpen = false
			st := a.uiSt()
			st.removeID, st.removeName = pr.ID, pr.Name
		})
	})
	row.OnClick(func() {
		a.projectMenuOpen = false
		a.switchProject(pr.ID)
	})
}

// ideaProjectAvatars are IntelliJ's RecentProject avatar gradients, read from
// its theme tokens: the same nine pairs in the light and the dark theme, so a
// project wears exactly the hue IDEA gives it.
var ideaProjectAvatars = [][2]style.Color{
	{hex(0xE08855), hex(0xE9806F)},
	{hex(0xB08B14), hex(0xBB7F19)},
	{hex(0xA1A359), hex(0x87AA59)},
	{hex(0x3B92B8), hex(0x6183EC)},
	{hex(0x3574F0), hex(0x7A64F0)},
	{hex(0xC84D8F), hex(0xA956CF)},
	{hex(0x955AE0), hex(0xA84DE0)},
	{hex(0x24A394), hex(0x279CCD)},
	{hex(0x5FAD65), hex(0x3D968B)},
}

func drawerMark(size float32, from, to style.Color) ui.Element {
	return ui.Box().Style(style.Width(size), style.Height(size), style.Radius(size*0.25), style.Align(style.Center), style.Justify(style.Center), ui.GradientFill(ui.LinearGradient{From: from, To: to, Angle: 135}))
}

// projectMark is the project's IDEA-style avatar: its initial in white on the
// diagonal gradient IDEA hashes the project onto, stable across launches.
func (a *App) projectMark(project projects.Project, size float32) {
	letter := strings.ToUpper(firstRune(project.Name))
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(project.ID))
	pair := ideaProjectAvatars[int(hash.Sum32())%len(ideaProjectAvatars)]
	tile := drawerMark(size, pair[0], pair[1])
	tile.Children(func() {
		ui.Text(letter).Style(style.FontSize(size*0.55), style.FontWeight(style.Bold), style.TextColor(hex(0xFFFFFF)))
	})
}

// modeActions is the row under the mode switch: what the mode in front can
// start, as light ghost buttons rather than full-width bordered targets. Git
// keeps its actions in the workspace header, beside the checkout they act on.
func (a *App) modeActions() {
	p := a.palette
	_, ok := a.project(a.activeProject)
	ui.Row().Style(style.Height(28), style.Padding(0, 10), style.Align(style.Center), style.Gap(5)).Children(func() {
		icon := "chevron-right"
		if a.explorerExpanded || a.fileSearchOpen {
			icon = "chevron-down"
		}
		btn := ui.ButtonBase().Style(style.Height(26), style.Grow(1), style.Align(style.Center), style.Justify(style.Start), style.Padding(0, 4), style.Gap(6), style.Radius(5), style.Hover(style.Background(p.DrawerHover))).Label(t("资源管理器", "Explorer"))
		btn.Children(func() {
			ui.Icon(Chrome(icon)).Style(style.Width(11), style.Height(11), style.TextColor(p.DrawerMuted))
			ui.Text(t("文件", "Files")).Style(style.FontSize(11), style.TextColor(p.DrawerMuted))
		})
		btn.OnClick(func() {
			a.explorerExpanded = !a.explorerExpanded
			if !a.explorerExpanded {
				a.fileSearchOpen = false
			}
		})
		if a.explorerExpanded {
			a.headerButton("plus", t("新建文件", "New File"), false, func() {
				if ok {
					a.openFileCreate(a.studioFileViews[a.activeProject].scope, false)
				}
			})
		}

	})
}

// gitQuery is the workbench change filter, trimmed and lowered once per frame.
func (a *App) gitQuery() string {
	return strings.ToLower(strings.TrimSpace(a.gitSearch))
}

// railQuery is the rail's filter, trimmed and lowered once per frame.
func (a *App) railQuery() string {
	return strings.ToLower(strings.TrimSpace(a.railSearch))
}

func sessionTitleMatches(session agentsession.AgentSession, needle string) bool {
	return strings.Contains(strings.ToLower(session.Title), needle)
}

// railSessionPlan is how a project's sessions are laid out: the live tabs that
// are rows of their own, the history rows, and the tab each history row is
// running in.
type railSessionPlan struct {
	running []*Tab
	history []agentsession.AgentSession
	runners map[string]*Tab
}

// railRunners maps each conversation running now to its tab.
func railRunners(running []*Tab) map[string]*Tab {
	runners := make(map[string]*Tab, len(running))
	for _, tab := range running {
		for _, id := range tab.sessionKeys() {
			runners[id] = tab
		}
	}
	return runners
}

// planRailSessions merges the tabs running now with the indexed history. A
// conversation that is both is one row -- the history row, wearing the running
// dot -- not a row of its own above it. A live tab with no history row on
// screen (its transcript not indexed yet, or the session below the fold) keeps
// a running row of its own, so nothing running ever disappears from the rail.
func planRailSessions(running []*Tab, history []agentsession.AgentSession, limit int) railSessionPlan {
	plan := railSessionPlan{runners: railRunners(running)}
	plan.history = history
	if limit > 0 && len(plan.history) > limit {
		plan.history = plan.history[:limit]
	}
	shown := make(map[string]struct{}, len(plan.history))
	for _, session := range plan.history {
		shown[session.ID] = struct{}{}
	}
	for _, tab := range running {
		matched := false
		for _, id := range tab.sessionKeys() {
			if _, ok := shown[id]; ok {
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		plan.running = append(plan.running, tab)
	}
	return plan
}

func (a *App) sessionRow(project projects.Project, session agentsession.AgentSession, running *Tab) {
	p := a.palette
	title := strings.TrimSpace(session.Title)
	// A raw "session-<uuid>" placeholder is no title at all.
	if title == "" || strings.HasPrefix(title, "session-") {
		title = t("（无标题会话）", "(untitled session)")
	}
	// A conversation running in a tab is live whatever its record says: the tab
	// is the conversation, and the row is the way back to it.
	gone := running == nil && a.sessionRecordGone(project, session)
	// A lease another process holds shuts the row: openSession refuses it, so
	// the row says why before the click.
	held := running == nil && !gone && a.sessionLeaseHeld(session)
	ink, mark := p.Ink, agentColor(p, session.Agent)
	if gone || held {
		ink, mark = p.DrawerFaint, p.DrawerFaint
	}
	selected := running != nil && running.ID == a.activeTab
	row := ui.Row().Key("s:"+session.StableIdentity()).Style(style.Height(sessionRowHeight), style.PaddingStart(8), style.PaddingEnd(8), style.Gap(8), style.Align(style.Center), style.Radius(itemRadius))
	if held {
		row.Tooltip(leaseHint())
	}
	styleDrawerRow(row, p, selected)
	row.Children(func() {
		AgentMark(string(session.Agent), 13, mark)
		titleTxt := ui.Text(title).Style(style.FontSize(listItemFont), style.TextColor(ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
		if selected {
			titleTxt.Style(style.FontWeight(500))
		}
		if running != nil {
			switch {
			case running.NeedsAttention():
				runningDot(p.Amber)
				ui.Text(t("待确认", "Approval")).Style(style.FontSize(10.5), style.TextColor(p.Amber), style.MaxLines(1))
			case running.IsAgent() && (running.agentStatus == "running" || running.agentStatus == "starting"):
				ui.Text(agentSpinnerFrame()).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Brand))
				ui.Text(t("运行中", "Running")).Style(style.FontSize(10.5), style.TextColor(p.Brand), style.MaxLines(1))
			case running.IsAgent() && running.agentStatus == "ready":
				runningDot(p.Green)
				ui.Text(t("已打开", "Open")).Style(style.FontSize(10.5), style.TextColor(p.DrawerMuted), style.MaxLines(1))
			default:
				runningDot(p.Green)
				ui.Text(t("运行中", "Running")).Style(style.FontSize(10.5), style.TextColor(p.Brand), style.MaxLines(1))
			}
			return
		}
		if held {
			if svg := Chrome("lock"); svg != nil {
				ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.DrawerFaint))
			}
			ui.Text(t("占用中", "In use")).Style(style.FontSize(10.5), style.TextColor(p.Brand), style.MaxLines(1))
			return
		}
		trailing := relative(session.LastActiveAt)
		if gone {
			if trailing == "" {
				trailing = t("记录已删除", "record deleted")
			} else {
				trailing += t(" · 记录已删除", " · record deleted")
			}
		}
		if trailing != "" {
			ui.Text(trailing).Style(style.FontSize(metaFont), style.TextColor(p.DrawerFaint), style.MaxLines(1))
		}
	})
	row.ContextMenu(func(m *ui.Menu) {
		// Archiving a conversation that is running would leave the tab with no
		// record; the running row offers no menu either.
		if running == nil {
			m.Item(t("归档会话", "Archive session")).OnClick(func() {
				a.archiveSession(project, session)
			})
		}
		m.Item(t("打开所在目录", "Open its folder")).OnClick(func() {
			a.status = shorten(project.Path)
		})
	})
	if running != nil {
		row.OnClick(func() {
			if a.mode() != workspace.Agent && a.mode() != workspace.Code {
				a.switchMode(workspace.Agent)
			}
			a.editorHistory = false
			a.setActiveRun(running.ID)
			a.activeProject = running.ProjectID
			return
		})
		return
	}
	row.OnPointer(func(e ui.PointerEvent) {
		if e.Kind != ui.PointerPress || e.Clicks != 2 {
			return
		}
		if gone {
			a.status = t("会话记录已被清理，无法恢复。", "The session record was cleaned up and cannot be restored.")
			return
		}
		a.editorHistory = false
		a.openSession(project, session)
	})
}

// sessionRecordGone reports whether the transcript a history row names is gone.
func (a *App) sessionRecordGone(project projects.Project, session agentsession.AgentSession) bool {
	if session.FileURL == nil {
		return true
	}
	if project.Remote != "" {
		// The transcript lives on the remote host, so a local stat always misses
		// it. The daemon's scan only lists files that exist over there.
		return false
	}
	_, err := a.localInfo(session.FileURL.Path())
	return err != nil
}

// runningSessionRow draws a session running right now, before the history.
func (a *App) runningSessionRow(tab *Tab) {
	p := a.palette
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = tab.AgentName
	}
	selected := tab.ID == a.activeTab
	row := ui.Row().Key("r:"+tab.ID).Style(style.Height(sessionRowHeight), style.PaddingStart(8), style.PaddingEnd(8), style.Gap(8), style.Align(style.Center), style.Radius(itemRadius))
	styleDrawerRow(row, p, selected)
	row.Children(func() {
		ui.Box().Style(style.Width(13), style.Height(13), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			runningDot(p.Green)
		})
		titleTxt := ui.Text(title).Style(style.FontSize(listItemFont), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
		if selected {
			titleTxt.Style(style.FontWeight(500))
		}
		ui.Text(t("运行中", "Running")).Style(style.FontSize(10.5), style.TextColor(p.Brand))
	})
	row.OnClick(func() {
		a.editorHistory = false
		a.setActiveRun(tab.ID)
	})
}

// liveTabs are the tabs of these projects that are still running, shells aside.
func (a *App) liveTabs(projects []projects.Project) []*Tab {
	ids := make(map[string]struct{}, len(projects))
	for _, project := range projects {
		ids[project.ID] = struct{}{}
	}
	var out []*Tab
	for _, tab := range a.runs.List() {
		if _, ok := ids[tab.ProjectID]; !ok || tab.AgentKind == "shell" {
			continue
		}
		// The rail is the main window's: the Agent panel's sessions are shown
		// by the panel, and a row here would switch the window to a tab its
		// strip does not hold.
		if !tabOnSurface(tab, "main") {
			continue
		}
		// A blank tab is the window's empty page, not something the rail counts.
		if tab.Term() == nil {
			continue
		}
		if exited, _ := tab.Exited(); exited {
			continue
		}
		out = append(out, tab)
	}
	return out
}

func runningDot(color style.Color) {
	ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(color))
}

// showMoreRow reveals one step of a project's history on each press.
func (a *App) showMoreRow(key string, left int) {
	p := a.palette
	ui.Box().Style(style.Height(4))
	button := ui.ButtonBase().Style(style.Height(showMoreRowHeight+2), style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center), style.PaddingStart(10), style.PaddingEnd(10), style.Radius(9), style.Background(p.DrawerWell), style.BorderWidth(1), style.BorderColor(p.DrawerWellEdge))
	button.Style(style.Hover(style.Background(p.DrawerWellHover)), style.Pressed(style.Background(p.DrawerPressed)))
	button.Children(func() {
		ui.Textf(t("显示更多（还剩 %d 条）", "Show %d more"), left).Style(style.FontSize(11), style.TextColor(p.DrawerMuted))
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.DrawerFaint))
		}
	})
	button.OnClick(func() {
		if a.railShown == nil {
			a.railShown = map[string]int{}
		}
		a.railShown[key] += 10
	})
}

// agentColor is the colour an agent's mark wears, from the Swift app's AgentAccent
// table: the brand hues its vendored marks are drawn in, not the chrome's palette.
func agentColor(p Palette, kind agentsession.AgentKind) style.Color {
	switch strings.ToLower(string(kind)) {
	case "claudecode", "claude":
		return hex(0xD97757)
	case "codex":
		return hex(0x10A37F)
	case "opencode":
		// Near black in the brand art; the dark window needs the light end of it.
		if p.Dark {
			return hex(0xE4E4E7)
		}
		return hex(0x18181B)
	case "deepseek":
		return hex(0x4D6BFE)
	case "antigravity", "agy":
		return hex(0x4285F4)
	case "omp":
		return hex(0xF59E0B)
	}
	return p.Muted
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return "?"
}

func relative(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := time.Since(at)
	switch {
	case d < time.Minute:
		return t("刚刚", "just now")
	case d < time.Hour:
		return fmt.Sprintf(t("%d 分钟前", "%d min ago"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(t("%d 小时前", "%d h ago"), int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf(t("%d 天前", "%d d ago"), int(d.Hours()/24))
	}
	return at.Format(t("1月2日", "Jan 2"))
}

// railGroup is one row of the rail: a workspace directory and the projects
// inside it, so a multi-repo workspace is one row rather than thirteen.
type railGroup struct {
	key      string
	name     string
	path     string
	projects []projects.Project
}

// railGroups folds the project list into one row per workspace: a project that
// sits on a group's own directory is that group's checkout, not a second row.
func (a *App) railGroups() []railGroup {
	type acc struct {
		group railGroup
		self  *projects.Project
	}
	order := make([]string, 0, len(a.activeProjects()))
	byKey := map[string]*acc{}
	for _, project := range a.activeProjects() {
		if project.GroupPath == nil || strings.TrimSpace(*project.GroupPath) == "" {
			continue
		}
		path := filepath.Clean(*project.GroupPath)
		key := "g:" + path
		if _, ok := byKey[key]; !ok {
			byKey[key] = &acc{group: railGroup{key: key, name: filepath.Base(path), path: path}}
			order = append(order, key)
		}
		byKey[key].group.projects = append(byKey[key].group.projects, project)
	}
	for _, project := range a.activeProjects() {
		if project.GroupPath != nil && strings.TrimSpace(*project.GroupPath) != "" {
			continue
		}
		key := "g:" + filepath.Clean(project.Path)
		if found, ok := byKey[key]; ok {
			found.self = &project
			continue
		}
		own := "p:" + project.ID
		byKey[own] = &acc{group: railGroup{key: own, name: project.Name,
			path: project.Path, projects: []projects.Project{project}}}
		order = append(order, own)
	}
	groups := make([]railGroup, 0, len(order))
	for _, key := range order {
		found := byKey[key]
		group := found.group
		if found.self != nil {
			group.projects = append([]projects.Project{*found.self}, group.projects...)
		}
		groups = append(groups, group)
	}
	return groups
}

// groupSessions lists the group's sessions, newest first, with what is running
// merged into the history row it belongs to: one conversation is one row, never
// a running row over the row of the same conversation.
func (a *App) groupSessions(group railGroup, extra int) {
	p := a.palette
	query := a.railQuery()
	running := a.liveTabs(group.projects)
	var history []agentsession.AgentSession
	for _, project := range group.projects {
		for _, session := range a.sessionsOf(project.ID) {
			if query != "" && !sessionTitleMatches(session, query) {
				continue
			}
			history = append(history, session)
		}
	}
	sort.Slice(history, func(i, j int) bool {
		return history[i].LastActiveAt.After(history[j].LastActiveAt)
	})
	limit := sessionsShown + extra
	// A query draws the matches alone, with the running state of each: no rows
	// of their own for what runs and no fold.
	plan := planRailSessions(running, history, 0)
	if query == "" {
		plan = planRailSessions(running, history, limit)
		for _, tab := range plan.running {
			a.runningSessionRow(tab)
		}
	}
	if len(history) == 0 {
		if query == "" && len(running) == 0 {
			ui.Row().Style(style.Height(emptySessionRowHeight), style.PaddingStart(10)).Children(func() {
				ui.Text(t("还没有会话记录", "No sessions yet")).Style(style.FontSize(11), style.TextColor(p.Faint))
			})
		}
		return
	}
	for _, session := range plan.history {
		project, ok := a.project(session.ProjectID)
		if !ok {
			continue
		}
		a.sessionRow(project, session, plan.runners[session.ID])
	}
	if query == "" && len(history) > limit {
		a.showMoreRow(a.shownKey(group), len(history)-limit)
	}
}

// shownKey is where a group's show-more steps live: a lone project answers to its id.
func (a *App) shownKey(group railGroup) string {
	if len(group.projects) == 1 {
		return group.projects[0].ID
	}
	return group.key
}

func (a *App) shownOf(group railGroup) int {
	return a.railShown[a.shownKey(group)]
}

// dragBand is the window's handle: dragging it moves the window, a double click
// zooms it, as the title bar it replaces does.
// dragBand is the empty part of a top bar: pressing it moves the window, and a
// double press does what the system's title bar double click does. Reading a
// click from it would make it a clickable element, and mygo moves the window
// only for elements that are nothing but a drag handle.
func (a *App) dragBand() ui.Element {
	return ui.Row().Style(style.Height(topBarHeight), style.Grow(1)).DragWindow()
}

// agentSoft is the tint behind an agent's mark: the accent thinned over the card,
// so it reads as a pastel in the light window and a deep tint in the dark one.
func (a *App) agentSoft(kind string) style.Color {
	return hexaAlpha(agentColor(a.palette, agentsession.AgentKind(kind)), 0.14)
}

// headerIconSize matches the rail footer's controls (chromeButton at 26pt draws
// 13.5pt), so a header icon carries the same weight as the settings one.

const headerIconSize float32 = 14

// headerButton is a section header's control: a 24pt hit area with a 14pt glyph.
func (a *App) headerButton(name, label string, on bool, run func()) ui.Element {
	p := a.palette
	button := ui.Row().Style(style.Width(24), style.Height(24), style.Radius(panelControlRadius), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Label(label).Tooltip(label)
	switch {
	case on:
		button.Style(style.Background(p.DrawerWell))
	default:
		button.Style(style.Hover(style.Background(p.DrawerHover)))
	}
	colour := p.DrawerMuted
	if on {
		colour = p.Ink
	}
	button.Children(func() {
		if svg := Chrome(name); svg != nil {
			ui.Icon(svg).Style(style.Width(headerIconSize), style.Height(headerIconSize), style.TextColor(colour))
		}
	})
	button.OnClick(func() {
		if run != nil {
			run()
		}
	})
	return button
}

func (a *App) studioFileOptions() {
	project, ok := a.project(a.activeProject)
	menu := a.headerButton("settings-2", t("文件选项", "File options"), false, nil)
	a.desktopActionPopoverWith(menu, t("查看设置", "View settings"), 236, ui.SideBottom, func() {
		if !ok {
			return
		}
		data := a.panelsFor(project.ID)
		a.ensurePanels(project)
		watchUI(func() string {
			v := a.studioFileViews[project.ID]
			return fmt.Sprintf("%s|%t|%d|%d", v.scope, v.flat, len(data.repoBranches), len(data.repos))
		}, func(string) {
			view := a.studioFileViews[project.ID]
			caption := t("全部仓库", "All repos")
			if view.scope != "" {
				caption = view.scope
			}
			a.desktopSettingChoice(t("仓库", "Repository"), caption, func(m *ui.Menu) {
				m.Item(t("全部仓库", "All repos")).Checked(view.scope == "").OnClick(func() { a.setStudioFileView(project.ID, studioFileView{flat: view.flat}) })
				for _, scope := range studioFileScopes(project, data) {
					scope := scope
					m.Item(scope).Checked(view.scope == scope).OnClick(func() { a.setStudioFileView(project.ID, studioFileView{scope: scope, flat: view.flat}) })
				}
			})
			layout := t("目录树", "Directory tree")
			if view.flat {
				layout = t("扁平列表", "Flat list")
			}
			a.desktopSettingChoice(t("文件布局", "File layout"), layout, func(m *ui.Menu) {
				m.Item(t("目录树", "Directory tree")).Checked(!view.flat).OnClick(func() { a.setStudioFileView(project.ID, studioFileView{scope: view.scope}) })
				m.Item(t("扁平列表", "Flat list")).Checked(view.flat).OnClick(func() { a.setStudioFileView(project.ID, studioFileView{scope: view.scope, flat: true}) })
			})
		})
	}, func() []desktopAction {
		return []desktopAction{
			{icon: "folder", label: t("资源管理器", "Explorer"), checked: a.explorerExpanded, disabled: !ok, run: func() { a.explorerExpanded = !a.explorerExpanded }},
			{icon: "fold-all", label: t("折叠全部", "Collapse all"), disabled: !ok, run: func() { a.openDirs = map[string]bool{}; a.panelsFor(project.ID).cancelLazyDirs("", false) }},
			{icon: "file-plus", label: t("新建文件", "New File"), disabled: !ok, run: func() { a.openFileCreate(a.studioFileViews[project.ID].scope, false) }},
			{icon: "folder-plus", label: t("新建文件夹", "New Folder"), disabled: !ok, run: func() { a.openFileCreate(a.studioFileViews[project.ID].scope, true) }},
			{icon: "bot", label: t("Agent 会话", "Agent sessions"), run: func() { a.editorCollapsed = false; a.editorHistory = false; a.refreshModel() }},
			{icon: "workflow", label: t("工作树管理", "Worktree management"), disabled: !ok, run: func() { a.studioWorktreesOpen = true }},
			{icon: "refresh", label: t("刷新", "Refresh"), disabled: !ok, run: func() {
				if project.Remote != "" {
					a.refreshRemoteExplorer(project)
				} else {
					a.refreshPanels(project)
				}
			}},
			{separator: true},
			{icon: "project-grid", label: t("管理机器与项目", "Manage machines & projects"), run: a.openStudioManager},
		}
	})
}
