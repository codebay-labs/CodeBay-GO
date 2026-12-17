package app

import (
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

const sessionsShown = 12

// card is the shell the main workspace+dock column wears: a floating rounded
// panel over the neutral canvas, with a crisp edge and soft lift.
func (a *App) card(e ui.Element, fill ui.Color) ui.Element {
	return e.FillHeight().Radius(cardRadius).Background(fill).
		Border(1, a.palette.CardEdge).
		Shadow(0, 2, 12, 0, a.palette.CardShadow).
		Clip()
}

// drawerDivider is the converged inset hairline used sparingly inside the
// floating frosted sidebar card.
func (a *App) drawerDivider(c *ui.Context) {
	ui.Row(c).Padding(0, 12).FillWidth().Children(func() {
		ui.Box(c).Grow(1).Height(1).Background(a.palette.DrawerDivider)
	})
}

// railCard paints the selected navigation plate: a lifted white card in the
// light theme and a raised titanium plate with a top highlight in the dark.
func (a *App) railCard(e ui.Element) ui.Element {
	p := a.palette
	e = e.Background(p.RailActiveFill)
	if p.Dark {
		return e.InsetShadow(0, 1, 0, 0, p.RailActiveEdge).Shadow(0, 1, 2, 0, p.RailActiveShadow)
	}
	return e.Shadow(0, 1, 2, 0, p.RailActiveShadow).Shadow(0, 0, 0, 0.5, p.RailActiveEdge)
}

// Keep rail tips beside their controls, clear of the native window buttons.
func (a *App) railTooltip(c *ui.Context, button ui.Element, text string) {
	p := a.palette
	button.Description(text)
	ui.TooltipBase(c, button, func(tip ui.Element) {
		tip.AttachTo(button, ui.AnchorRight, ui.AnchorLeft).MarginLeft(8).
			MaxWidth(320).Padding(5, 8).Radius(6).Background(p.Ink).TextColor(p.OnInk).
			Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.2)).
			Children(func() { ui.Text(c, text).FontSize(12) })
	})
}

// railToolButton is a quiet icon-only control on the activity rail: no resting
// plate, a tool glyph, a translucent wash on hover, and the navigation card
// when active (the folded drawer toggle).
func (a *App) railToolButton(c *ui.Context, name string, width, height, radius, glyph float32, label string, active bool, run func()) ui.Element {
	p := a.palette
	btn := ui.ButtonBase(c).Width(width).Height(height).Radius(radius).Shrink(0).
		Justify(ui.Center).AlignItems(ui.Center).Label(label).
		Transition(ui.ElementTransition{Duration: 140 * time.Millisecond, Colors: true, Shadows: true})
	a.railTooltip(c, btn, label)
	colour := p.RailToolGlyph
	switch {
	case active:
		colour = p.RailGlyphActive
		a.railCard(btn)
	case btn.Hovered():
		btn.Background(p.RailToolHover)
		colour = p.RailToolGlyphHover
	}
	btn.Children(func() {
		if svg := Chrome(name); svg != nil {
			ui.Icon(c, svg).Size(glyph, glyph).TextColor(colour)
		}
	})
	if btn.Clicked() && run != nil {
		run()
	}
	return btn
}

// The native controls and icon buttons share the rail's centerline.
func (a *App) activityRail(c *ui.Context) {
	p := a.palette
	ui.Column(c).Width(activityRailWidth).Shrink(0).FillHeight().AlignItems(ui.Center).
		Background(p.Rail).
		Draw(func(painter *ui.Painter, r ui.Rect) {
			painter.Fill(ui.Rect{X: r.X + r.W - 1, Y: r.Y, W: 1, H: r.H}, p.RailBorder, 0)
		}).
		Children(func() {
			// The native traffic lights overlay this band; dragging it moves
			// the window, as the title bar it replaces did.
			ui.Row(c).Height(lightsRowHeight).FillWidth().DragWindow()
			ui.Box(c).Height(2)
			label := t("折叠抽屉（⌘B）", "Collapse drawer (⌘B)")
			if a.railCollapsed {
				label = t("展开抽屉（⌘B）", "Show drawer (⌘B)")
			}
			a.railToolButton(c, "sidebar", 38, 32, 8, 20, label, a.railCollapsed, a.toggleRail)
			ui.Box(c).Height(8)
			ui.Box(c).Width(28).Height(1).Background(p.RailRule)
			ui.Box(c).Height(8)
			a.modeButtons(c)
			a.dragBand(c).FillWidth()
			ui.Column(c).PaddingBottom(10).Gap(4).AlignItems(ui.Center).Children(func() {
				a.quotaRailButton(c)
				appearance := "moon"
				if p.Dark {
					appearance = "sun"
				}
				a.railToolButton(c, appearance, 36, 32, 8, 18, t("切换外观", "Switch appearance"), false, a.toggleAppearance)
				a.railToolButton(c, "gear", 36, 32, 8, 18, t("设置", "Settings"), false, a.openSettings)
			})
		})
	a.projectDialogs(c)
}

// Keep mode names accessible without putting captions under the icons.
func (a *App) modeButtons(c *ui.Context) {
	p := a.palette
	icons := []string{"channel-home", "code", "git-branch", "folder"}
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
	ui.Column(c).Gap(4).AlignItems(ui.Center).Children(func() {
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
			button := ui.ButtonBase(c.Key(fmt.Sprintf("mode:%d", i))).Size(railModeSize, railModeSize).
				Radius(10).Justify(ui.Center).AlignItems(ui.Center).
				Label(label).
				Transition(ui.ElementTransition{Duration: 140 * time.Millisecond, Colors: true, Shadows: true})
			a.railTooltip(c, button, tip)
			colour := p.RailGlyph

			switch {
			case on:
				button.Background(hexaAlpha(p.Brand, 0.12))
				colour = p.Brand
			case button.Hovered():
				button.Background(p.RailHover)
				colour = p.RailGlyphHover
			}
			button.Children(func() {
				if svg := Chrome(icons[i]); svg != nil {
					if mode == workspace.Channels {
						ui.Image(c, svg).Size(26, 26)
					} else {
						ui.Icon(c, svg).Size(railModeGlyph, railModeGlyph).TextColor(colour)
					}
				}
				if n := badges[i]; n > 0 {
					fill, minw := p.Brand, float32(15)
					if i == 2 || (i == 1 && pendingApprovals > 0) || (i == 0 && channelPending > 0) {
						fill, minw = p.Amber, 16
					}
					badge := ui.Row(c).Absolute().Right(-4)
					if mode == workspace.Channels {
						// Leave the star at the top right visible.
						badge.Bottom(-4)
					} else {
						badge.Top(-4)
					}
					badge.Height(16).MinWidth(minw).Padding(0, 4).
						Radius(8).Background(fill).Border(1.5, p.Rail).
						Justify(ui.Center).AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprint(n)).FontSize(8.5).Bold().TextColor(hex(0xFFFFFF))
					})
				}
			})
			if button.Clicked() {
				a.navigate(mode)
			}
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
func (a *App) saveSettledRailWidth(c *ui.Context) {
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
		c.After(dockSaveDelay)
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
func (a *App) drawer(c *ui.Context) {
	p := a.palette
	ui.Row(c).Fill().PaddingY(cardInset).PaddingStart(cardInset).Children(func() {
		ui.Column(c).Fill().Radius(cardRadius).
			Background(p.Drawer).
			Border(1, p.DrawerEdge).
			Shadow(0, 2, 10, 0, p.DrawerShadow).
			Clip().Children(func() {
			if a.mode() == workspace.Projects {
				a.machineSidebar(c)
				return
			}
			if a.mode() != workspace.Channels {
				a.projectSwitchRow(c)
			}
			switch a.mode() {
			case workspace.Code:
				a.modeActions(c)
				a.codeSidebar(c)
			case workspace.Git:
				a.gitSidebar(c)
			case workspace.Channels:
				a.channelsSidebar(c)
			default:
				a.sessionList(c)
			}
		})
	})
}

// railTitleRow is the unified Tier-1 header every mode wears: a caption and a
// tinted count pill on the left, tool buttons on the right, fixed height so
// switching modes never moves the search row below it.
func (a *App) railTitleRow(c *ui.Context, caption, pill string, tint ui.Color, icons func()) {
	p := a.palette
	ui.Row(c).Height(topBarHeight).Padding(0, railGutter).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, caption).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink).MaxLines(1)
		if pill != "" {
			ui.Row(c).Height(badgeHeight).Padding(0, 6).Radius(6).Background(hexaAlpha(tint, 0.14)).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, pill).FontSize(badgeFont).TextColor(tint).MaxLines(1)
			})
		}
		ui.Spacer(c)
		ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0).Children(icons)
	})
}

// railSearchWell is the unified Tier-2 filter: a frosted 30px well inside a
// fixed 36px row. bound drives a live field; onClick makes the well a button
// that opens an overlay instead; trailing rides the right edge.
func (a *App) railSearchWell(c *ui.Context, placeholder string, bound *string, onClick func(), trailing func()) {
	p := a.palette
	clear := hexa(0x000000, 0)
	ui.Row(c).Height(36).Padding(2, 12).AlignItems(ui.Center).Children(func() {
		well := ui.Row(c).Height(30).PaddingStart(9).PaddingEnd(7).Gap(6).
			Radius(rowRadius).Background(p.DrawerWell).Border(1, p.DrawerWellEdge).
			FillWidth().AlignItems(ui.Center)
		if onClick != nil {
			well.Label(placeholder)
			if well.Hovered() {
				well.Background(p.DrawerWellHover)
			}
		}
		well.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(c, svg).Size(14, 14).TextColor(p.DrawerFaint)
			}
			if bound != nil {
				input := ui.TextInput(c, bound).Placeholder(placeholder).
					FontSize(listItemFont).FillWidth().Background(clear).Border(0, clear)
				input.OnTextKey(func(k ui.TextKey) bool {
					if k.Key != ui.KeyEscape || k.Mods != 0 {
						return false
					}
					*bound = ""
					return true
				})
				if strings.TrimSpace(*bound) != "" {
					a.iconButton(c, "x", t("清空搜索", "Clear search"), func() { *bound = "" })
				}
			} else {
				ui.Text(c, placeholder).FontSize(listItemFont).TextColor(p.DrawerMuted).Grow(1).MaxLines(1)
			}
			if trailing != nil {
				trailing()
			}
		})
		if onClick != nil && well.Clicked() {
			onClick()
		}
	})
}

// agentHeader is the Agent mode's unified two-tier header: the running count as
// a blue pill, its tools as 22px glyphs, and the session filter below.
func (a *App) sessionList(c *ui.Context) {
	a.agentHeader(c)
	ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 10, 10, 10).Gap(2).Children(func() {
		project, ok := a.project(a.activeProject)
		if !ok {
			ui.Text(c, t("还没有项目。", "No projects yet.")).FontSize(12).TextColor(a.palette.DrawerMuted).Padding(10)
			return
		}
		a.groupSessions(c, railGroup{key: "p:" + project.ID, name: project.Name + map[bool]string{true: t(" · 远程", " · remote"), false: ""}[project.Remote != ""],
			path: project.Path, projects: []projects.Project{project}})
	})
}

func (a *App) agentHeader(c *ui.Context) {
	p := a.palette
	pill := ""
	if a.loading[a.activeProject] {
		pill = t("刷新中…", "Refreshing…")
	} else if n := a.agentRunningCount(); n > 0 {
		pill = fmt.Sprintf(t("%d 运行中", "%d running"), n)
	}
	a.railTitleRow(c, t("Agent 会话", "Agent sessions"), pill, p.Brand, func() {
		a.headerButton(c, "pencil", t("新建会话", "New session"), false, func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.editorHistory = false
				a.newSession(pr, "")
			}
		})
		// Manual refresh: scanOnce is once-per-project, so a repeat click must
		// go straight to the scan, remote bootstrap included (user intent).
		a.headerButton(c, "refresh", t("刷新会话", "Refresh sessions"), a.loading[a.activeProject], func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.scanProject(pr)
			}
		})
	})
	a.railSearchWell(c, t("搜索会话…", "Search sessions…"), &a.railSearch, nil, nil)
}

// projectSwitchRow is the floating drawer's top row: the project in front,
// chosen from the list, with a frosted add button at its trailing edge.
func (a *App) projectSwitchRow(c *ui.Context) {
	p := a.palette
	project, hasProject := a.project(a.activeProject)
	name := t("没有项目", "No project")
	if hasProject {
		name = project.Name
	}
	ui.Row(c).Height(46).Padding(2, 12, 0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		button := ui.Row(c).Height(32).Padding(0, 6).Gap(8).Radius(8).
			Grow(1).MinWidth(0).AlignItems(ui.Center).Label(name)
		if button.Hovered() {
			button.Background(p.DrawerHover)
		}
		button.Children(func() {
			// IDEA-style mark: the project's initial on a stable colour, so a
			// glance tells projects apart in the switcher and in the list.
			if hasProject {
				a.projectMark(c, project, 20)
			} else if svg := Chrome("folder"); svg != nil {
				ui.Icon(c, svg).Size(14, 14).TextColor(p.DrawerFaint)
			}
			ui.Text(c, name).FontSize(workspaceTitleFont).FontWeight(600).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			if hasProject && project.Remote != "" {
				if project.Shared {
					label, _, tint := a.projectVFSStatusText(project)
					ui.Text(c, "共享").FontSize(9).TextColor(tint).Tooltip(label)
				} else {
					ui.Text(c, "SSH").FontSize(badgeFont).TextColor(p.DrawerFaint)
				}
			}
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.DrawerFaint)
			}
		})
		if button.Clicked() {
			a.projectMenuOpen = !a.projectMenuOpen
		}
		ui.Popover(c, button, &a.projectMenuOpen, func() {
			ui.Column(c).Padding(4).Gap(2).MinWidth(200).Children(func() {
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
							ui.Box(c).Height(4)
						}
						ui.Text(c, hostLabel(host)).FontSize(10).Bold().TextColor(p.Faint).Padding(2, 6, 2, 6).MaxLines(1).Ellipsis("…")
					}
					for _, item := range a.projectList {
						if item.Remote != host {
							continue
						}
						a.projectMenuRow(c, item, len(hosts) > 1)
					}
				}
			})
		})
		addBtn := ui.ButtonBase(c).Width(28).Height(28).Radius(8).Shrink(0).
			Justify(ui.Center).AlignItems(ui.Center).
			Background(p.DrawerWell).Border(1, p.DrawerWellEdge).
			Label(t("添加项目（⌘O）", "Add Project (⌘O)")).Tooltip(t("添加项目（⌘O）", "Add Project (⌘O)"))
		if addBtn.Hovered() {
			addBtn.Background(p.DrawerWellHover)
		}
		addBtn.Children(func() {
			if svg := Chrome("plus"); svg != nil {
				ui.Icon(c, svg).Size(14, 14).TextColor(p.DrawerMuted)
			}
		})
		if addBtn.Clicked() {
			a.uiSt().addChoiceOpen = true
		}
	})
	a.drawerDivider(c)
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
func (a *App) projectMenuRow(c *ui.Context, pr projects.Project, grouped bool) {
	p := a.palette
	row := ui.Row(c).Height(28).Padding(0, 6).Gap(8).Radius(6).AlignItems(ui.Center).Label(pr.Name)
	switch {
	case pr.ID == a.activeProject:
		row.Background(p.SelectedRow)
	case row.Hovered():
		row.Background(p.Hover)
	}
	renamed := false
	row.Children(func() {
		a.projectMark(c, pr, 16)
		ui.Text(c, pr.Name).FontSize(listItemFont).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		if pr.Remote != "" && !grouped {
			if pr.Shared {
				label, detail, tint := a.projectVFSStatusText(pr)
				ui.Text(c, "共享").FontSize(9).TextColor(tint).Tooltip(label + " · " + detail)
			} else {
				ui.Text(c, "SSH").FontSize(badgeFont).TextColor(p.Faint)
			}
		} else if pr.Remote != "" && pr.Shared {
			label, detail, tint := a.projectVFSStatusText(pr)
			ui.Text(c, "共享").FontSize(9).TextColor(tint).Tooltip(label + " · " + detail)
		}
		// A visible rename affordance for every project, local or SSH: the
		// context menu alone is easy to miss.
		if row.Hovered() {
			edit := ui.Row(c.Key("proj-rename:" + pr.ID)).Width(18).Height(18).Radius(4).Shrink(0).
				Label(t("重命名", "Rename")).Tooltip(t("重命名", "Rename"))
			if edit.Hovered() {
				edit.Background(p.ChipHover)
			}
			edit.Children(func() {
				ui.Box(c).Width(18).Height(18).Center().Children(func() {
					if svg := Chrome("pencil"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
					}
				})
			})
			if edit.Clicked() {
				renamed = true
			}
		}
	})
	if renamed {
		a.projectMenuOpen = false
		a.beginRename(pr)
		return
	}
	row.ContextMenu(func(m *ui.Menu) {
		if pr.Remote != "" && pr.Shared {
			statusLabel, statusDetail, _ := a.projectVFSStatusText(pr)
			m.Item(t("共享目录：", "Shared folder: ") + statusLabel + " · " + statusDetail).Disabled(true)
			if m.Item(t("重新挂载共享目录", "Remount shared folder")).Chosen() {
				a.projectMenuOpen = false
				a.remountProjectVFS(pr)
			}
			if m.Item(t("在访达中显示共享目录", "Reveal shared folder in Finder")).Chosen() {
				a.projectMenuOpen = false
				a.revealSharedFolder(pr)
			}
			m.Separator()
		}
		if m.Item(t("重命名…", "Rename…")).Chosen() {
			a.projectMenuOpen = false
			a.beginRename(pr)
		}
		if pr.Remote != "" {
			if m.Item(t("设置…", "Settings…")).Chosen() {
				a.projectMenuOpen = false
				a.beginProjectSettings(pr)
			}
		}
		if m.Item(t("移除项目…", "Remove project…")).Chosen() {
			a.projectMenuOpen = false
			st := a.uiSt()
			st.removeID, st.removeName = pr.ID, pr.Name
		}
	})
	if row.Clicked() {
		a.projectMenuOpen = false
		a.switchProject(pr.ID)
	}
}

// ideaProjectAvatars are IntelliJ's RecentProject avatar gradients, read from
// its theme tokens: the same nine pairs in the light and the dark theme, so a
// project wears exactly the hue IDEA gives it.
var ideaProjectAvatars = [][2]ui.Color{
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

// projectMark is the project's IDEA-style avatar: its initial in white on the
// diagonal gradient IDEA hashes the project onto, stable across launches.
func (a *App) projectMark(c *ui.Context, project projects.Project, size float32) {
	letter := strings.ToUpper(firstRune(project.Name))
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(project.ID))
	pair := ideaProjectAvatars[int(hash.Sum32())%len(ideaProjectAvatars)]
	tile := ui.Box(c).Width(size).Height(size).Radius(size * 0.25).Center()
	tile.LinearGradient(ui.LinearGradient{From: pair[0], To: pair[1], Angle: 135})
	tile.Children(func() {
		ui.Text(c, letter).FontSize(size * 0.55).Bold().TextColor(hex(0xFFFFFF))
	})
}

// modeActions is the row under the mode switch: what the mode in front can
// start, as light ghost buttons rather than full-width bordered targets. Git
// keeps its actions in the workspace header, beside the checkout they act on.
func (a *App) modeActions(c *ui.Context) {
	project, ok := a.project(a.activeProject)
	a.railTitleRow(c, t("资源管理器", "Explorer"), "", a.palette.Muted, func() {
		a.headerButton(c, "file-plus", t("新建文件", "New File"), false, func() { a.openFileCreate("", false) })
		a.headerButton(c, "folder-plus", t("新建文件夹", "New Folder"), false, func() { a.openFileCreate("", true) })
		if ok {
			// The refresh stays quiet: the old tree keeps showing while the
			// reload runs, the button's glow is the only progress signal.
			a.headerButton(c, "refresh", t("刷新", "Refresh"), a.panelsFor(project.ID).loading, func() {
				if project.Remote != "" {
					a.refreshRemoteExplorer(project)
				} else {
					a.refreshPanels(project)
				}
			})
		}
		a.headerButton(c, "fold-all", t("折叠全部", "Collapse all"), false, func() {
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

func (a *App) sessionRow(c *ui.Context, project projects.Project, session agentsession.AgentSession, running *Tab) {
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
	row := ui.Row(c.Key("s:" + session.StableIdentity())).Height(sessionRowHeight).
		PaddingStart(8).PaddingEnd(8).Gap(8).AlignItems(ui.Center).Radius(itemRadius)
	if held {
		row.Tooltip(leaseHint())
	}
	switch {
	case selected:
		row.Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge).
			Shadow(0, 1, 3, 0, p.DrawerSelectedShadow)
	case row.Hovered():
		row.Background(p.DrawerHover).Border(1, hexa(0x000000, 0))
	default:
		row.Border(1, hexa(0x000000, 0))
	}
	row.Children(func() {
		AgentMark(c, string(session.Agent), 13, mark)
		titleTxt := ui.Text(c, title).FontSize(listItemFont).TextColor(ink).Grow(1).MaxLines(1).Ellipsis("…")
		if selected {
			titleTxt.FontWeight(500)
		}
		if running != nil {
			switch {
			case running.NeedsAttention():
				runningDot(c, p.Amber)
				ui.Text(c, t("待确认", "Approval")).FontSize(10.5).TextColor(p.Amber).MaxLines(1)
			case running.IsAgent() && (running.agentStatus == "running" || running.agentStatus == "starting"):
				ui.Text(c, agentSpinnerFrame()).Font(homeMonoFont).FontSize(10.5).TextColor(p.Brand)
				ui.Text(c, t("运行中", "Running")).FontSize(10.5).TextColor(p.Brand).MaxLines(1)
			case running.IsAgent() && running.agentStatus == "ready":
				runningDot(c, p.Green)
				ui.Text(c, t("已打开", "Open")).FontSize(10.5).TextColor(p.DrawerMuted).MaxLines(1)
			default:
				runningDot(c, p.Green)
				ui.Text(c, t("运行中", "Running")).FontSize(10.5).TextColor(p.Brand).MaxLines(1)
			}
			return
		}
		if held {
			if svg := Chrome("lock"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.DrawerFaint)
			}
			ui.Text(c, t("占用中", "In use")).FontSize(10.5).TextColor(p.Brand).MaxLines(1)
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
			ui.Text(c, trailing).FontSize(metaFont).TextColor(p.DrawerFaint).MaxLines(1)
		}
	})
	row.ContextMenu(func(m *ui.Menu) {
		// Archiving a conversation that is running would leave the tab with no
		// record; the running row offers no menu either.
		if running == nil && m.Item(t("归档会话", "Archive session")).Chosen() {
			a.archiveSession(project, session)
		}
		if m.Item(t("打开所在目录", "Open its folder")).Chosen() {
			a.status = shorten(project.Path)
		}
	})
	if running != nil && row.Clicked() {
		if a.mode() != workspace.Agent && a.mode() != workspace.Code {
			a.switchMode(workspace.Agent)
		}
		a.editorHistory = false
		a.setActiveRun(running.ID)
		a.activeProject = running.ProjectID
		return
	}
	if row.DoubleClicked() {
		if gone {
			a.status = t("会话记录已被清理，无法恢复。", "The session record was cleaned up and cannot be restored.")
			return
		}
		a.editorHistory = false
		a.openSession(project, session)
	}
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
func (a *App) runningSessionRow(c *ui.Context, tab *Tab) {
	p := a.palette
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = tab.AgentName
	}
	selected := tab.ID == a.activeTab
	row := ui.Row(c.Key("r:" + tab.ID)).Height(sessionRowHeight).
		PaddingStart(8).PaddingEnd(8).Gap(8).AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case selected:
		row.Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge).
			Shadow(0, 1, 3, 0, p.DrawerSelectedShadow)
	case row.Hovered():
		row.Background(p.DrawerHover).Border(1, hexa(0x000000, 0))
	default:
		row.Border(1, hexa(0x000000, 0))
	}
	row.Children(func() {
		ui.Box(c).Width(13).Height(13).Center().Children(func() {
			runningDot(c, p.Green)
		})
		titleTxt := ui.Text(c, title).FontSize(listItemFont).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		if selected {
			titleTxt.FontWeight(500)
		}
		ui.Text(c, t("运行中", "Running")).FontSize(10.5).TextColor(p.Brand)
	})
	if row.Clicked() {
		a.editorHistory = false
		a.setActiveRun(tab.ID)
	}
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

func runningDot(c *ui.Context, color ui.Color) {
	ui.Box(c).Width(6).Height(6).Radius(3).Background(color)
}

// showMoreRow reveals one step of a project's history on each press.
func (a *App) showMoreRow(c *ui.Context, key string, left int) {
	p := a.palette
	ui.Box(c).Height(4)
	button := ui.ButtonBase(c).Height(showMoreRowHeight+2).FillWidth().Justify(ui.SpaceBetween).
		AlignItems(ui.Center).PaddingStart(10).PaddingEnd(10).Radius(9).
		Background(p.DrawerWell).Border(1, p.DrawerWellEdge)
	if button.Pressed() {
		button.Background(p.DrawerPressed)
	} else if button.Hovered() {
		button.Background(p.DrawerWellHover)
	}
	button.Children(func() {
		ui.Text(c, fmt.Sprintf(t("显示更多（还剩 %d 条）", "Show %d more"), left)).FontSize(11).TextColor(p.DrawerMuted)
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.DrawerFaint)
		}
	})
	if button.Clicked() {
		if a.railShown == nil {
			a.railShown = map[string]int{}
		}
		a.railShown[key] += 10
	}
}

// agentColor is the colour an agent's mark wears, from the Swift app's AgentAccent
// table: the brand hues its vendored marks are drawn in, not the chrome's palette.
func agentColor(p Palette, kind agentsession.AgentKind) ui.Color {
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
func (a *App) groupSessions(c *ui.Context, group railGroup) {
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
			a.runningSessionRow(c, tab)
		}
	}
	if len(history) == 0 {
		if query == "" && len(running) == 0 {
			ui.Row(c).Height(emptySessionRowHeight).PaddingStart(10).Children(func() {
				ui.Text(c, t("还没有会话记录", "No sessions yet")).FontSize(11).TextColor(p.Faint)
			})
		}
		return
	}
	for _, session := range plan.history {
		project, ok := a.project(session.ProjectID)
		if !ok {
			continue
		}
		a.sessionRow(c, project, session, plan.runners[session.ID])
	}
	if query == "" && len(history) > limit {
		a.showMoreRow(c, a.shownKey(group), len(history)-limit)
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
func (a *App) dragBand(c *ui.Context) ui.Element {
	return ui.Row(c).Height(topBarHeight).Grow(1).DragWindow()
}

// agentSoft is the tint behind an agent's mark: the accent thinned over the card,
// so it reads as a pastel in the light window and a deep tint in the dark one.
func (a *App) agentSoft(kind string) ui.Color {
	return hexaAlpha(agentColor(a.palette, agentsession.AgentKind(kind)), 0.14)
}

// headerIconSize matches the rail footer's controls (chromeButton at 26pt draws
// 13.5pt), so a header icon carries the same weight as the settings one.

const headerIconSize float32 = 14

// headerButton is a section header's control: a 24pt hit area with a 14pt glyph.
func (a *App) headerButton(c *ui.Context, name, label string, on bool, run func()) ui.Element {
	p := a.palette
	button := ui.Row(c).Width(24).Height(24).Radius(6).Shrink(0).AlignItems(ui.Center).
		Justify(ui.Center).Label(label)
	switch {
	case on:
		button.Background(p.DrawerWell)
	case button.Hovered():
		button.Background(p.DrawerHover)
	}
	colour := p.DrawerMuted
	if on {
		colour = p.Ink
	}
	button.Children(func() {
		if svg := Chrome(name); svg != nil {
			ui.Icon(c, svg).Size(headerIconSize, headerIconSize).TextColor(colour)
		}
	})
	if button.Clicked() && run != nil {
		run()
	}
	return button
}
