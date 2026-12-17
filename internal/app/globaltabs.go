package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// returnAnchor records a cross-mode jump (e.g. Agent Inspector -> Code editor
// or Code dock -> Git Diff) so the destination tab strip offers a one-click
// return pill and ⌘[ shortcut back to where the user came from.
type returnAnchor struct {
	active    bool
	mode      workspace.Mode
	projectID string
	tabID     string
	reader    *readerTab
	label     string
}

// frontKind reports the active tab kind inside the current Activity Rail group:
// Agent owns run tabs exclusively, Code owns reader tabs exclusively, and Git
// owns the workbench alongside expanded diff, commit, and branch tabs.
func (a *App) frontKind() string {
	switch a.mode() {
	case workspace.Agent:
		if a.activeTab != "" {
			return "run"
		}
		return ""
	case workspace.Code:
		if a.readerActive != nil {
			return "reader"
		}
		return ""
	case workspace.Git:
		switch a.front {
		case "diff":
			if a.diffActive != nil {
				return "diff"
			}
		case "commit":
			if a.commitActive != nil {
				return "commit"
			}
		case "branch":
			if a.branchActive != nil {
				return "branch"
			}
		case "workbench":
			if a.workbenchOpen {
				return "workbench"
			}
		}
		if a.diffActive != nil {
			return "diff"
		}
		if a.commitActive != nil {
			return "commit"
		}
		if a.branchActive != nil {
			return "branch"
		}
		if a.workbenchOpen {
			return "workbench"
		}
		return ""
	case workspace.Channels:
		if a.activeChannelID() != "" {
			return "channels"
		}
		return ""
	}
	return ""
}

// globalTabStrip draws the tab strip for the active Activity Rail group so
// Agent sessions, Code files, and Git tabs never collide in one shared row.
func (a *App) globalTabStrip(c *ui.Context) {
	mode := a.mode()
	bar := ui.Row(c).Height(topBarHeight).Padding(0, 12).Gap(6).AlignItems(ui.Center)
	bar.Children(func() {
		if a.returnTo.active && a.returnTo.mode != mode {
			a.returnAnchorPill(c)
		}
		if mode == workspace.Channels {
			a.channelsTabStripContent(c)
			w := bar.Bounds().W
			if w <= 0 {
				w, _ = c.Size()
			}
			a.channelsTopBarActions(c, w)
			a.toggleButton(c, "panels", t("切换成员与频道设置", "Toggle members & settings"), !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
			return
		}
		scroll := ui.ScrollHorizontal(c).Shrink(0)
		scroll.Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				switch mode {
				case workspace.Agent:
					for _, tab := range a.mainTabs() {
						if a.stripCurrentProject && tab.ProjectID != a.activeProject {
							continue
						}
						a.tabItem(c, tab)
					}
				case workspace.Code:
					for _, tab := range a.readerTabs {
						a.readerTabChip(c, tab)
					}
				case workspace.Git:
					if a.workbenchOpen {
						a.workbenchTabChip(c)
					}
					for _, tab := range a.diffTabs {
						if a.stripCurrentProject && tab.projectID != a.activeProject {
							continue
						}
						a.diffTabChip(c, tab)
					}
					for _, tab := range a.commitTabs {
						if a.stripCurrentProject && tab.projectID != a.activeProject {
							continue
						}
						a.commitTabChip(c, tab)
					}
					for _, tab := range a.branchTabs {
						if a.stripCurrentProject && tab.projectID != a.activeProject {
							continue
						}
						a.branchTabChip(c, tab)
					}
				}
			})
		})
		a.dragBand(c)
		switch mode {
		case workspace.Agent:
			a.iconButton(c, "code", t("还原到编辑器", "Restore editor"), a.restoreEditor).Tooltip(t("还原到编辑器", "Restore editor"))
			a.toggleButton(c, "list", t("只显示当前项目", "Current project only"), a.stripCurrentProject, func() {
				a.stripCurrentProject = !a.stripCurrentProject
			})
			a.iconButton(c, "plus", t("新建会话", "New session"), func() {
				if pr, ok := a.project(a.activeProject); ok {
					a.newSession(pr, "")
				}
			})
			a.toggleButton(c, "panels", t("切换右栏", "Toggle sidebar"), !a.dockCollapsed && !a.editorExpanded, func() {
				if a.editorExpanded {
					a.editorExpanded = false
					a.dockCollapsed = false
					return
				}
				a.dockCollapsed = !a.dockCollapsed
			})
		case workspace.Code:
			if a.readerActive != nil {
				a.iconButton(c, "sparkles", t("引用到 Agent（⌘L）", "Quote in Agent (⌘L)"), func() { a.quoteEditor(a.readerActive) })
			}
			a.toggleButton(c, "panels", t("切换 Agent 侧边栏", "Toggle Agent sidebar"), !a.editorCollapsed, func() { a.editorCollapsed = !a.editorCollapsed })
		case workspace.Git:
			a.toggleButton(c, "list", t("只显示当前项目", "Current project only"), a.stripCurrentProject, func() {
				a.stripCurrentProject = !a.stripCurrentProject
			})
			if a.frontKind() != "workbench" {
				a.toggleButton(c, "panels", t("切换右栏", "Toggle sidebar"), !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
			}
		}
	})
}

// returnAnchorPill draws the compact back button shown after a cross-mode jump.
func (a *App) returnAnchorPill(c *ui.Context) {
	p := a.palette
	label := a.returnTo.label
	if label == "" {
		switch a.returnTo.mode {
		case workspace.Agent:
			label = t("返回 Agent", "Back to Agent")
		case workspace.Code:
			label = t("返回 Code", "Back to Code")
		case workspace.Git:
			label = t("返回 Git", "Back to Git")
		case workspace.Channels:
			label = t("返回频道", "Back to Channels")
		}
	}
	btn := ui.ButtonBase(c).Height(26).Padding(0, 8).Radius(6).Shrink(0).
		Background(p.Chip).Label(label).Tooltip(label + " (⌘[)")
	if btn.Hovered() {
		btn.Background(p.ChipHover)
	}
	btn.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("chevron-left"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Brand)
			}
			ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(p.Brand).SingleLine()
		})
	})
	if btn.Clicked() {
		a.returnFromAnchor()
	}
}

// diffTabChip draws one open patch as a tab: its file name, the commit it
// belongs to when it is a historical one, and a cross on hover.
func (a *App) diffTabChip(c *ui.Context, tab *diffTab) {
	p := a.palette
	active := a.diffActive == tab && a.frontKind() == "diff"
	chip := ui.Row(c).Height(tabHeight).MinWidth(tabMinWidth).MaxWidth(tabMaxWidth).
		Padding(0, 10).Gap(6).AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case active:
		chip.Background(p.SelectedRow)
	case chip.Hovered():
		chip.Background(p.Hover)
	}
	closed := false
	chip.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
		}
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(c, tab.title).FontSize(12).TextColor(ink).Grow(1).SingleLine().Ellipsis("…").Tooltip(tab.change.Path)
		if tab.commit != "" {
			ui.Text(c, tab.commit[:min(7, len(tab.commit))]).FontSize(9).TextColor(p.Faint)
		}
		if active || chip.Hovered() {
			close := ui.Row(c).Width(16).Height(16).Radius(4).Shrink(0).Label(t("关闭差异", "Close diff"))
			if close.Hovered() {
				close.Background(p.Hover)
			}
			close.Children(func() {
				ui.Box(c).Width(16).Height(16).Center().Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
					}
				})
			})
			if close.Clicked() {
				closed = true
			}
		} else {
			ui.Box(c).Width(16).Height(16).Shrink(0)
		}
	})
	if closed {
		a.closeDiffTab(tab)
		return
	}
	if chip.Clicked() {
		a.activateDiffTab(tab)
	}
}
