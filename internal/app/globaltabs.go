package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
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
func (a *App) globalTabStrip() {
	a.bindUIContext()
	watchUI(a.globalTabStripKey, func(string) { a.globalTabStripView() })
}

func (a *App) globalTabStripKey() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%s|%s|%s|%t|%t|%t|%s|%t|", a.mode(), a.activeProject, a.activeTab, a.front, a.dockCollapsed, a.workbenchOpen, a.stripCurrentProject, a.returnTo.tabID, a.returnTo.active)
	fmt.Fprintf(&b, "ec:%t|rail:%t|", a.editorCollapsed, a.railCollapsed)
	for _, tab := range a.mainTabs() {
		fmt.Fprintf(&b, "%p:%s:%s:%d;", tab, tab.ID, tab.agentStatus, len(tab.agentEntries))
	}
	for _, tab := range a.readerTabs {
		fmt.Fprintf(&b, "%p:%s:%s:%t:%t:%t;", tab, tab.path, tab.errText, tab.loaded, a.readerTabDirty(tab), tab.transient)
	}
	fmt.Fprintf(&b, "ra:%p|", a.readerActive)
	for _, tab := range a.diffTabs {
		fmt.Fprintf(&b, "%p;", tab)
	}
	for _, tab := range a.commitTabs {
		fmt.Fprintf(&b, "%p;", tab)
	}
	for _, tab := range a.branchTabs {
		fmt.Fprintf(&b, "%p;", tab)
	}
	if ch := a.channels; ch != nil {
		fmt.Fprintf(&b, "ch:%d:%s:%s:%t:%s:%t:%t", ch.revision, ch.activeID, ch.activeTopicID, ch.findOpen, ch.threadTopicID, ch.profilesModalOpen, ch.cronOpen)
	}
	return b.String()
}

func (a *App) globalTabStripView() {
	mode := a.mode()
	management := mode == workspace.Channels && a.channels != nil && (a.channels.profilesModalOpen || a.channels.cronOpen)
	height := topBarHeight
	switch mode {
	case workspace.Channels:
		if management {
			height = lightsRowHeight
		} else {
			height = desktopTwoLineTitleHeight
		}
	case workspace.Code, workspace.Git:
		height = lightsRowHeight
	}
	bar := ui.Row().Style(s.Height(height), s.Padding(0, 12), s.Gap(7), s.Align(s.Center)).DragWindow()
	if mode == workspace.Channels {
		bar.Style(s.Padding(0, 21))
	}
	bar.Children(func() {
		a.desktopRevealControls()
		if a.returnTo.active && a.returnTo.mode != mode {
			a.returnAnchorPill()
		}
		if mode == workspace.Channels {
			a.channelsTabStripContent()
			// The two-line title may extend below the title bar, but all
			// interactive chrome shares the native traffic-light baseline.
			crewButton := a.desktopTitleBandButton
			if a.channels != nil && a.frontKind() == "channels" && !a.channels.profilesModalOpen && !a.channels.cronOpen {
				crewButton("search", t("搜索当前话题 (⌘F)", "Search in topic (⌘F)"), a.channels.findOpen, func() { a.toggleChannelFind() })
			}
			focusIcon := "expand"
			if a.railCollapsed {
				focusIcon = "minimize"
			}
			crewButton(focusIcon, t("专注阅读", "Focus reading"), a.railCollapsed, func() {
				a.railCollapsed = !a.railCollapsed
				if a.railCollapsed {
					a.dockCollapsed = true
				}
				a.refreshModel()
			})
			if !management {
				crewButton("panels", t("切换成员与群聊设置", "Toggle members & settings"), !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
			}
			if a.frontKind() == "channels" && a.channels != nil && !a.channels.profilesModalOpen && !a.channels.cronOpen {
				menu := crewButton("ellipsis", t("会话操作", "Conversation actions"), false, nil)
				a.desktopActionSheet(menu, t("会话操作", "Conversation actions"), a.desktopConversationActions)
			}
			return
		}
		scroll := ui.ScrollView().TrackScroll(a.scrollState(fmt.Sprintf("global-tabs:%d", mode))).Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Grow(1), s.MinWidth(0))
		scroll.Children(func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				switch mode {
				case workspace.Agent:
					for _, tab := range a.mainTabs() {
						if a.stripCurrentProject && tab.ProjectID != a.activeProject {
							continue
						}
						a.tabItem(tab)
					}
				case workspace.Code:
					for _, tab := range a.readerTabs {
						a.readerTabChip(tab)
					}
				case workspace.Git:
					if a.workbenchOpen {
						a.workbenchTabChip()
					}
					for _, tab := range a.diffTabs {
						if a.stripCurrentProject && tab.projectID != a.activeProject {
							continue
						}
						a.diffTabChip(tab)
					}
					for _, tab := range a.commitTabs {
						if a.stripCurrentProject && tab.projectID != a.activeProject {
							continue
						}
						a.commitTabChip(tab)
					}
					for _, tab := range a.branchTabs {
						if a.stripCurrentProject && tab.projectID != a.activeProject {
							continue
						}
						a.branchTabChip(tab)
					}
				}
			})
		})
		a.dragBand().Style(s.Grow(0), s.Width(12))
		switch mode {
		case workspace.Agent:
			a.iconButton("code", t("还原到编辑器", "Restore editor"), a.restoreEditor).Tooltip(t("还原到编辑器", "Restore editor"))
			a.toggleButton("list", t("只显示当前项目", "Current project only"), a.stripCurrentProject, func() {
				a.stripCurrentProject = !a.stripCurrentProject
			})
			a.iconButton("plus", t("新建会话", "New session"), func() {
				if pr, ok := a.project(a.activeProject); ok {
					a.newSession(pr, "")
				}
			})
			a.toggleButton("panels", t("切换右栏", "Toggle sidebar"), !a.dockCollapsed && !a.editorExpanded, func() {
				if a.editorExpanded {
					a.editorExpanded = false
					a.dockCollapsed = false
					return
				}
				a.dockCollapsed = !a.dockCollapsed
			})
		case workspace.Code:
			a.headerButton("bot", t("切换 Agent 侧边栏", "Toggle Agent sidebar"), !a.editorCollapsed, func() { a.editorCollapsed = !a.editorCollapsed })
			if pr, ok := a.project(a.activeProject); ok && pr.Remote == "" {
				a.headerButton("terminal", t("打开终端", "Open terminal"), false, func() { a.openShell(pr.Path) })
			}
		case workspace.Git:
			a.toggleButton("list", t("只显示当前项目", "Current project only"), a.stripCurrentProject, func() {
				a.stripCurrentProject = !a.stripCurrentProject
			})
			if a.frontKind() != "workbench" {
				a.toggleButton("panels", t("切换右栏", "Toggle sidebar"), !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
			}
		}
	})
}

// returnAnchorPill draws the compact back button shown after a cross-mode jump.
func (a *App) returnAnchorPill() {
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
			label = t("返回群聊", "Back to Groups")
		}
	}
	btn := ui.ButtonBase().Style(s.Height(26), s.Padding(0, 8), s.Radius(6), s.NoShrink(true), s.Background(p.Chip)).Label(label).Tooltip(label + " (⌘[)")
	btn.Style(s.Hover(s.Background(p.ChipHover)))
	btn.Children(func() {
		ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
			if svg := Chrome("chevron-left"); svg != nil {
				ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Brand))
			}
			ui.Text(label).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.Brand), s.SingleLine(true))
		})
	})
	btn.OnClick(func() {
		a.returnFromAnchor()
	})
}

// diffTabChip draws one open patch as a tab: its file name, the commit it
// belongs to when it is a historical one, and a cross on hover.
func (a *App) diffTabChip(tab *diffTab) {
	p := a.palette
	active := a.diffActive == tab && a.frontKind() == "diff"
	chip := panelTab(p, active)
	hovered := ui.NewSignal(false)
	chip.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
		}
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(tab.title).Style(s.FontSize(12), s.TextColor(ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…")).Tooltip(tab.change.Path)
		if tab.commit != "" {
			ui.Text(tab.commit[:min(7, len(tab.commit))]).Style(s.FontSize(9), s.TextColor(p.Faint))
		}
		chip.OnHover(hovered.Set)
		ui.Show(func() bool { return active || hovered.Get() }, func() {
			close := ui.Row().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true)).Label(t("关闭差异", "Close diff"))
			close.Style(s.Hover(s.Background(p.Hover)))
			close.Children(func() {
				ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
					}
				})
			})
			close.OnClick(func() {
				a.closeDiffTab(tab)
			})
		}, func() {
			ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true))
		})
	})

	chip.OnClick(func() {
		a.activateDiffTab(tab)
	})
}
