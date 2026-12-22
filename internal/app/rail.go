package app

import (
	"fmt"
	"hash/fnv"
	"os"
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
	return e.Style(style.Height(style.Fill), style.Radius(cardRadius), style.Background(fill), style.BorderWidth(1), style.BorderColor(a.palette.CardEdge), style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 12, Spread: 0, Color: a.palette.CardShadow}), style.Overflow(style.Clip))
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
		return fmt.Sprintf("%t|%d|%d|%d|%d|%d|%d|%t|%s", a.railCollapsed, a.mode(), pending, a.agentRunningCount(), a.channelPendingApprovalCount(), a.channelRunningCount(), a.wbChangeCount(), a.palette.Dark, a.channelIcon().id)
	}, func(string) { a.activityRailView() })
}

func (a *App) activityRailView() {
	p := a.palette
	ui.Column().Style(style.Width(activityRailWidth), style.NoShrink(true), style.Height(style.Fill), style.Align(style.Center), style.Background(p.Rail)).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			painter.Fill(ui.Rect{X: r.X + r.W - 1, Y: r.Y, W: 1, H: r.H}, p.RailBorder, 0)
		}).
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
			a.modeButtons()
			a.dragBand().Style(style.Width(style.Fill))
			ui.Column().Style(style.Padding(0, 0, 10, 0), style.Gap(4), style.Align(style.Center)).Children(func() {
				a.daemonRailButton()
				a.quotaRailButton()
				appearance := "moon"
				if p.Dark {
					appearance = "sun"
				}
				a.railToolButton(appearance, 36, 32, 8, 18, t("切换外观", "Switch appearance"), false, a.toggleAppearance)
				a.railToolButton("gear", 36, 32, 8, 18, t("设置", "Settings"), false, a.openSettings)
			})
		})
	a.projectDialogs()
}

// Use the same artwork in the activity rail and its drawer headings.
func (a *App) modeGlyph(mode workspace.Mode, colour style.Color, size float32) {
	var icon string
	switch mode {
	case workspace.Channels:
		watchUI(a.channelIcon, func(icon *channelIconStyle) {
			ui.Image(icon.svg()).Style(style.Width(size), style.Height(size))
		})
		return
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

// Keep mode names accessible without putting captions under the icons.
func (a *App) modeButtons() {
	p := a.palette
	labels := []string{t("频道", "Channels"), t("编辑器", "Editor"), "Git", t("项目管理", "Projects")}
	tips := []string{t("频道协作", "Channels"), t("代码编辑器", "Code editor"), t("Git 工作台", "Git workbench"), t("项目管理", "Projects")}
	_, pendingApprovals := a.pendingApprovalSummary()
	agentBadge := a.agentRunningCount()
	if pendingApprovals > 0 {
		agentBadge = pendingApprovals
	}
	channelPending := a.channelPendingApprovalCount()
	channelBadge := a.channelRunningCount()
	if channelPending > 0 {
		channelBadge = channelPending
	}
	badges := []int{channelBadge, agentBadge, a.wbChangeCount(), 0}
	ui.Column().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
		for i, label := range labels {
			mode := railModes[i]
			on := a.mode() == mode || (mode == workspace.Code && a.mode() == workspace.Agent)
			tip := fmt.Sprintf("%s ⌘%d", tips[i], i+1)
			if i == 1 && pendingApprovals > 0 {
				tip += fmt.Sprintf(t("（%d 个等待审批）", " (%d awaiting approval)"), pendingApprovals)
			}
			if i == 0 && channelPending > 0 {
				tip += fmt.Sprintf(t("（%d 个频道等待审批）", " (%d channel approvals pending)"), channelPending)
			}
			button := ui.ButtonBase().Key(fmt.Sprintf("mode:%d", i)).Style(style.Width(railModeSize), style.Height(railModeSize), style.Radius(10), style.Justify(style.Center), style.Align(style.Center), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Shadow: true})).Label(label)

			a.railTooltip(button, tip)
			colour := p.RailGlyph

			switch {
			case on:
				accent := p.Brand
				if mode == workspace.Channels {
					accent = hex(a.channelIcon().middle)
				}
				button.Style(style.Background(hexaAlpha(accent, 0.12)))
				colour = p.Brand
			default:
				button.Style(style.Hover(style.Background(p.RailHover)))
			}
			button.Children(func() {
				size := railModeGlyph
				if mode == workspace.Channels {
					size = 24
				}
				a.modeGlyph(mode, colour, size)
				if n := badges[i]; n > 0 {
					fill, minw := p.Brand, float32(15)
					if i == 2 || (i == 1 && pendingApprovals > 0) || (i == 0 && channelPending > 0) {
						fill, minw = p.Amber, 16
					}
					badge := ui.Row().Style(style.Position(style.Absolute), style.Right(-4), style.Top(-4))
					badge.Style(style.Height(16), style.MinWidth(minw), style.Padding(0, 4), style.Radius(8), style.Background(fill), style.BorderWidth(1.5), style.BorderColor(p.Rail), style.Justify(style.Center), style.Align(style.Center)).Children(func() {
						ui.Text(fmt.Sprint(n)).Style(style.FontSize(8.5), style.FontWeight(style.Bold), style.TextColor(hex(0xFFFFFF)))
					})
				}
			})
			button.OnClick(func() {
				a.navigate(mode)
			})
		}
	})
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
	ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(cardInset, 0, cardInset, 0), style.PaddingStart(cardInset)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Radius(cardRadius), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.DrawerEdge), style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 10, Spread: 0, Color: p.DrawerShadow}), style.Overflow(style.Clip)).Children(func() {
			if a.mode() == workspace.Projects {
				a.machineSidebar()
				return
			}
			if a.mode() != workspace.Channels {
				a.projectSwitchRow()
			}
			switch a.mode() {
			case workspace.Code:
				watchUI(func() bool { return a.panelsFor(a.activeProject).loading }, func(bool) { a.modeActions() })
				a.codeSidebar()
			case workspace.Git:
				a.gitSidebar()
			case workspace.Channels:
				a.channelsSidebar()
			default:
				a.sessionList()
			}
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
		well := ui.Row().Style(style.Height(30), style.PaddingStart(9), style.PaddingEnd(7), style.Gap(6), style.Radius(rowRadius), style.Background(p.DrawerWell), style.BorderWidth(1), style.BorderColor(p.DrawerWellEdge), style.Width(style.Fill), style.Align(style.Center))
		if onClick != nil {
			well.Label(placeholder)
			well.Style(style.Hover(style.Background(p.DrawerWellHover)))
		}
		well.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerFaint))
			}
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
		})
		well.OnClick(func() {
			if onClick != nil {
				onClick()
			}
		})
	})
}

// agentHeader is the Agent mode's unified two-tier header: the running count as
// a blue pill, its tools as 22px glyphs, and the session filter below.
func (a *App) sessionList() {
	a.agentHeader()
	ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 10, 10, 10), style.Gap(2)).Children(func() {
		project, ok := a.project(a.activeProject)
		if !ok {
			ui.Text(t("还没有项目。", "No projects yet.")).Style(style.FontSize(12), style.TextColor(a.palette.DrawerMuted), style.Padding(10))
			return
		}
		a.groupSessions(railGroup{key: "p:" + project.ID, name: project.Name + map[bool]string{true: t(" · 远程", " · remote"), false: ""}[project.Remote != ""],
			path: project.Path, projects: []projects.Project{project}})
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
	ui.Row().Style(style.Height(46), style.Padding(2, 12, 0, 12), style.Gap(6), style.Align(style.Center)).DragWindow().Children(func() {
		button := ui.Row().Style(style.Height(32), style.Padding(0, 6), style.Gap(8), style.Radius(8), style.Grow(1), style.MinWidth(0), style.Align(style.Center)).Label(name)
		button.Style(style.Hover(style.Background(p.DrawerHover)))
		button.Children(func() {
			// IDEA-style mark: the project's initial on a stable colour, so a
			// glance tells projects apart in the switcher and in the list.
			if hasProject {
				a.projectMark(project, drawerMarkSize)
			} else if svg := Chrome("folder"); svg != nil {
				ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerFaint))
			}
			ui.Text(name).Style(style.FontSize(workspaceTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
			if hasProject && project.Remote != "" {
				if project.Shared {
					label, _, tint := a.projectVFSStatusText(project)
					ui.Text("共享").Style(style.FontSize(9), style.TextColor(tint)).Tooltip(label)
				} else {
					ui.Text("SSH").Style(style.FontSize(badgeFont), style.TextColor(p.DrawerFaint))
				}
			}
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.DrawerFaint))
			}
		})
		opened := bindUI(&a.projectMenuOpen)
		button.OnClick(func() { opened.Set(!opened.Peek()) })
		ui.Popover(button, opened, func(_ ui.Element) {
			ui.Column().Style(style.Padding(4), style.Gap(2), style.MinWidth(200)).Children(func() {
				// Local projects form one group and each SSH host another, so a
				// long list reads by where the files live. A lone group needs
				// no heading.
				remotes := make([]string, len(a.projectList))
				for i, item := range a.projectList {
					remotes[i] = item.Remote
				}
				hosts := hostOrder(remotes)
				for gi, host := range hosts {
					if len(hosts) > 1 {
						if gi > 0 {
							ui.Box().Style(style.Height(4))
						}
						ui.Text(hostLabel(host)).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(p.Faint), style.Padding(2, 6, 2, 6), style.MaxLines(1), style.Ellipsis("…"))
					}
					for _, item := range a.projectList {
						if item.Remote != host {
							continue
						}
						a.projectMenuRow(item, len(hosts) > 1)
					}
				}
			})
		})
		a.drawerAddButton(t("添加项目（⌘O）", "Add Project (⌘O)"), func() { a.uiSt().addChoiceOpen = true })
	})
	a.drawerDivider()
}

func (a *App) drawerAddButton(label string, run func()) {
	p := a.palette
	addBtn := ui.ButtonBase().Style(style.Width(28), style.Height(28), style.Radius(8), style.NoShrink(true), style.Justify(style.Center), style.Align(style.Center), style.Background(p.DrawerWell), style.BorderWidth(1), style.BorderColor(p.DrawerWellEdge)).
		Label(label).Tooltip(label)
	addBtn.Style(style.Hover(style.Background(p.DrawerWellHover)))
	addBtn.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.DrawerMuted))
		}
	})
	addBtn.OnClick(run)
}

func (a *App) collectionHeader(mode workspace.Mode, caption, pill, label string, run func()) {
	p := a.palette
	ui.Row().Style(style.Height(46), style.Padding(2, 12, 0, 18), style.Gap(8), style.Align(style.Center)).DragWindow().Children(func() {
		if mode == workspace.Channels {
			watchUI(a.channelIcon, func(icon *channelIconStyle) {
				drawerMark(drawerMarkSize, hexaAlpha(hex(icon.start), 0.14), hexaAlpha(hex(icon.end), 0.23)).Children(func() {
					ui.Image(icon.svg()).Style(style.Width(15), style.Height(15))
				})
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
	p := a.palette
	row := ui.Row().Style(style.Height(28), style.Padding(0, 6), style.Gap(8), style.Radius(6), style.Align(style.Center)).Label(pr.Name)
	switch {
	case pr.ID == a.activeProject:
		row.Style(style.Background(p.SelectedRow))
	default:
		row.Style(style.Hover(style.Background(p.Hover)))
	}
	row.Children(func() {
		a.projectMark(pr, 16)
		ui.Text(pr.Name).Style(style.FontSize(listItemFont), style.TextColor(p.Ink), style.Grow(1), style.MaxLines(1), style.Ellipsis("…"))
		if pr.Remote != "" && !grouped {
			if pr.Shared {
				label, detail, tint := a.projectVFSStatusText(pr)
				ui.Text("共享").Style(style.FontSize(9), style.TextColor(tint)).Tooltip(label + " · " + detail)
			} else {
				ui.Text("SSH").Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
			}
		} else if pr.Remote != "" && pr.Shared {
			label, detail, tint := a.projectVFSStatusText(pr)
			ui.Text("共享").Style(style.FontSize(9), style.TextColor(tint)).Tooltip(label + " · " + detail)
		}
		// A visible rename affordance for every project, local or SSH: the
		// context menu alone is easy to miss.
		ui.Show(hoverSignal(row), func() {
			edit := ui.Row().Key("proj-rename:"+pr.ID).Style(style.Width(18), style.Height(18), style.Radius(4), style.NoShrink(true)).
				Label(t("重命名", "Rename")).Tooltip(t("重命名", "Rename"))
			edit.Style(style.Hover(style.Background(p.ChipHover)))
			edit.Children(func() {
				ui.Box().Style(style.Width(18), style.Height(18), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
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
		if pr.Remote != "" {
			m.Item(t("设置…", "Settings…")).OnClick(func() {
				a.projectMenuOpen = false
				a.beginProjectSettings(pr)
			})
		}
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
	project, ok := a.project(a.activeProject)
	a.railTitleRow(t("资源管理器", "Explorer"), "", a.palette.Muted, func() {
		a.headerButton("file-plus", t("新建文件", "New File"), false, func() { a.openFileCreate("", false) })
		a.headerButton("folder-plus", t("新建文件夹", "New Folder"), false, func() { a.openFileCreate("", true) })
		if ok {
			// The refresh stays quiet: the old tree keeps showing while the
			// reload runs, the button's glow is the only progress signal.
			a.headerButton("refresh", t("刷新", "Refresh"), a.panelsFor(project.ID).loading, func() {
				if project.Remote != "" {
					a.refreshRemoteExplorer(project)
				} else {
					a.refreshPanels(project)
				}
			})
		}
		a.headerButton("fold-all", t("折叠全部", "Collapse all"), false, func() {
			a.openDirs = map[string]bool{}
		})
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
	gone := running == nil && sessionRecordGone(project, session)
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
	switch {
	case selected:
		row.Style(style.Background(p.DrawerSelected), style.BorderWidth(1), style.BorderColor(p.DrawerSelectedEdge), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.DrawerSelectedShadow}))
	default:
		row.Style(style.BorderWidth(1), style.BorderColor(hexa(0x000000, 0)))
		row.Style(style.Hover(style.Background(p.DrawerHover), style.BorderWidth(1), style.BorderColor(hexa(0x000000, 0))))
	}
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
func sessionRecordGone(project projects.Project, session agentsession.AgentSession) bool {
	if session.FileURL == nil {
		return true
	}
	if project.Remote != "" {
		// The transcript lives on the remote host, so a local stat always misses
		// it. The daemon's scan only lists files that exist over there.
		return false
	}
	_, err := os.Stat(session.FileURL.Path())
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
	switch {
	case selected:
		row.Style(style.Background(p.DrawerSelected), style.BorderWidth(1), style.BorderColor(p.DrawerSelectedEdge), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.DrawerSelectedShadow}))
	default:
		row.Style(style.BorderWidth(1), style.BorderColor(hexa(0x000000, 0)))
		row.Style(style.Hover(style.Background(p.DrawerHover), style.BorderWidth(1), style.BorderColor(hexa(0x000000, 0))))
	}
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
// inside it, so a keban workspace is one row rather than thirteen.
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
	order := make([]string, 0, len(a.projectList))
	byKey := map[string]*acc{}
	for _, project := range a.projectList {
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
	for i := range a.projectList {
		project := a.projectList[i]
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
func (a *App) groupSessions(group railGroup) {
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
	limit := sessionsShown + a.shownOf(group)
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
	button := ui.Row().Style(style.Width(24), style.Height(24), style.Radius(6), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Label(label)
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
