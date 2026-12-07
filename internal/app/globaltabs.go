package app

import (
	"github.com/egoist/mygo/ui"
)

// frontKind is what the middle column shows: one strip carries session, file
// and diff tabs together, so the mode switches the sidebar, never the tabs.
func (a *App) frontKind() string {
	switch a.front {
	case "reader":
		if a.readerActive != nil {
			return "reader"
		}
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
	case "run":
		if a.activeTab != "" {
			return "run"
		}
	case "workbench":
		if a.workbenchOpen {
			return "workbench"
		}
	}
	if a.readerActive != nil {
		return "reader"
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
	if a.activeTab != "" {
		return "run"
	}
	// The workbench tab, while open, is what the middle falls back to.
	if a.workbenchOpen {
		return "workbench"
	}
	return ""
}

// globalTabStrip is the one tab row every mode wears: sessions, open files and
// open patches side by side, each closing and activating like the others.
func (a *App) globalTabStrip(c *ui.Context) {
	ui.Row(c).Height(topBarHeight).PaddingStart(12).PaddingEnd(12).Gap(6).
		AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c).Shrink(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				for _, tab := range a.mainTabs() {
					if a.stripCurrentProject && tab.ProjectID != a.activeProject {
						continue
					}
					a.tabItem(c, tab)
				}
				// The workbench joins the strip like any other tab: after the
				// sessions already open, never forced in front of them.
				if a.workbenchOpen {
					a.workbenchTabChip(c)
				}
				for _, tab := range a.readerTabs {
					a.readerTabChip(c, tab)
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
			})
		})
		a.dragBand(c)
		a.toggleButton(c, "list", t("只显示当前项目", "Current project only"), a.stripCurrentProject, func() {
			a.stripCurrentProject = !a.stripCurrentProject
		})
		a.iconButton(c, "plus", t("新建会话", "New session"), func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		})
		a.toggleButton(c, "panels", t("切换右栏", "Toggle sidebar"), !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
	})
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
