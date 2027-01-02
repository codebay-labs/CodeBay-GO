package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ignoredFailures remembers the exited tabs the user dismissed, so the banner
// stays gone until the tab is restarted.
var ignoredFailures = map[string]bool{}

// stripScrolled is the tab the strip last brought into view, so a rebuild does
// not drag the strip back from where the user scrolled it.
var stripScrolled string

// pendingCloseOthers makes the close prompt close every tab but pendingCloseTab.
var pendingCloseOthers bool

// terminalView is the middle column: the tab strip and the terminal it shows.
func (a *App) terminalView() {
	p := a.palette
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		// The strip and the surface are one card: the Swift column draws no rule between them.
		tab := a.runs.Get(a.activeTab)
		if tab != nil && tab.IsAgent() && a.coverTab() == nil {
			// An ACP conversation draws its own timeline and composer; the
			// strip above stays the app's, as it is for embedded sessions.
			a.agentTabView(tab)
			return
		}
		if tab == nil || tab.Term() == nil {
			a.focusedTerm = nil
			// The cover composes into a pre-started ACP session, so slash
			// commands and the agent's menus work before the first message.
			a.ensureCoverSession()
			a.homeEmpty()
			return
		}
		exited, code := tab.Exited()
		a.findBar(tab)
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(6, 14, 8, 14)).Children(func() {
			view := terminal.View(tab.Term()).Style(s.Width(s.Fill), s.Height(s.Fill))
			// Focus follows the session, as the Swift client's terminal does: a
			// terminal that needs a click before it takes a keystroke is the one
			// thing a terminal must not do, and the cursor of one without the
			// focus holds still. A new or restored session and a tab switch
			// bring a different terminal, which takes the keyboard; the user's
			// clicks elsewhere are left alone, as a later frame finds the same
			// terminal here.
			a.terminalFocus = view
			if a.focusedTerm != tab.Term() {
				view.Focus()
				a.focusedTerm = tab.Term()
			}
		})
		if exited && !ignoredFailures[tab.ID] {
			message := t("进程已退出", "Process exited")
			if code != 0 {
				message = fmt.Sprintf(t("进程异常退出（代码 %d）", "Process exited with code %d"), code)
			}
			ui.Row().Style(s.Height(32), s.Padding(0, 14), s.Gap(8), s.Align(s.Center), s.Background(p.Raised)).Children(func() {
				ui.Text(message).Style(s.FontSize(12), s.TextColor(warn(p, code)), s.Grow(1))
				ui.Button(t("重启会话", "Restart session")).Style(s.FontSize(11)).OnClick(func() {
					a.restartActive()
				})
				ui.Button(t("忽略", "Ignore")).Style(s.FontSize(11)).OnClick(func() {
					ignoredFailures[tab.ID] = true
				})
				ui.Button(t("关闭标签", "Close tab")).Style(s.FontSize(11)).OnClick(func() {
					a.requestClose(tab)
				})
			})
		}
	})
}

// findBar searches the shown terminal's screen and scrollback.
func (a *App) findBar(tab *Tab) {
	watchUI(func() string {
		if a.findOpen {
			return "open"
		}
		return ""
	}, func(string) { a.findBarView(tab) })
}

func (a *App) findBarView(tab *Tab) {
	if !a.findOpen {
		return
	}
	p := a.palette
	ui.Row().Style(s.Height(32), s.Padding(0, 14), s.Gap(8), s.Align(s.Center)).Children(func() {
		changed := ui.TextInput(bindUI(&a.findQuery))
		changed.Placeholder(t("在终端里搜索", "Search the terminal")).AutoFocus().
			Style(s.Width(s.Fill), s.MaxWidth(320))
		changed.OnSubmit(func() {
			tab.Term().SearchNext()
		})
		changed.OnChange(func() {
			if a.findQuery == "" {
				tab.Term().EndSearch()
				a.findStatus = ""
			} else {
				tab.Term().Search(a.findQuery)
			}
		})
		changed.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape && k.Mods == 0 {
				a.closeFind(tab)
				return true
			}
			return false
		})
		watchUI(func() string { return a.findStatus }, func(status string) {
			ui.Text(status).Style(s.FontSize(11), s.TextColor(p.Muted))
		})
		ui.Button(t("下一个", "Next")).Style(s.FontSize(11)).OnClick(func() {
			tab.Term().SearchNext()
		})
		ui.Button(t("上一个", "Previous")).Style(s.FontSize(11)).OnClick(func() {
			tab.Term().SearchPrevious()
		})
		ui.Spacer()
		ui.Button(t("关闭", "Close")).Style(s.FontSize(11)).OnClick(func() {
			a.closeFind(tab)
		})
	})
}

// closeFind ends a search and clears the bar.
func (a *App) closeFind(tab *Tab) {
	if tab != nil && tab.Term() != nil {
		tab.Term().EndSearch()
	}
	a.findOpen = false
	a.findQuery = ""
	a.findStatus = ""
	// The bar's field held the keyboard; the terminal takes it back, as it does
	// when a new session arrives.
	a.focusedTerm = nil
}

// terminalFooterLeftItems draws where the session runs inline in the workspace
// footer: the project and the shortened workspace path.
func (a *App) terminalFooterLeftItems(tab *Tab) {
	p := a.palette
	project, _ := a.project(a.activeProject)
	path := project.Path
	if tab != nil && (tab.Term() != nil || tab.IsAgent()) && tab.WorkspacePath != "" {
		path = tab.WorkspacePath
	}
	ui.Row().Style(s.Gap(homeFooterGap), s.Align(s.Center), s.Shrink(1), s.MinWidth(0)).Children(func() {
		if project.Name != "" {
			ui.Text(project.Name).Style(s.FontSize(homeFooterFont), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
			ui.Text("·").Style(s.FontSize(homeFooterFont), s.TextColor(p.Faint), s.NoShrink(true))
		}
		if path != "" {
			ui.Text(shorten(path)).Style(s.FontSize(homeFooterFont), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
		}
	})
}

// terminalFooterRightItems draws the branch, the on-demand ACP diagnostic log
// chip, and remote reconnect progress inline in the workspace footer.
func (a *App) terminalFooterRightItems(tab *Tab) {
	p := a.palette
	project, _ := a.project(a.activeProject)
	path := project.Path
	if tab != nil && (tab.Term() != nil || tab.IsAgent()) && tab.WorkspacePath != "" {
		path = tab.WorkspacePath
	}
	branch := ""
	if tab != nil && tab.IsAgent() && tab.agentBranch != "" {
		branch = tab.agentBranch
	}
	if tab != nil && tab.IsAgent() && !tab.cover {
		watchUI(func() string {
			return fmt.Sprintf("%t|%d", tab.agentStderrOpen, len(tab.agentStderr))
		}, func(string) {
			if len(tab.agentStderr) == 0 && !tab.agentStderrOpen {
				return
			}
			stderrBtn := ui.ButtonBase().Style(s.Height(20), s.Padding(0, 7), s.Gap(4), s.Radius(6), s.NoShrink(true)).
				Label(t("诊断日志 stderr", "Stderr diagnostic log")).
				Tooltip(t("切换查看 Agent 诊断日志 stderr", "Toggle Agent stderr diagnostic log"))
			switch {
			case tab.agentStderrOpen:
				stderrBtn.Style(s.Background(p.SelectedRow))
			default:
				stderrBtn.Style(s.Hover(s.Background(p.Hover)))
			}
			stderrBtn.Children(func() {
				dot := p.Amber
				if len(tab.agentStderr) == 0 {
					dot = p.Faint
				}
				ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(dot))
				lbl := "stderr"
				if len(tab.agentStderr) > 0 {
					lbl = fmt.Sprintf("stderr · %d", len(tab.agentStderr))
				}
				ui.Text(lbl).Style(s.Font(homeMonoFont), s.FontSize(badgeFont), s.TextColor(p.Muted))
			})
			stderrBtn.OnClick(func() {
				tab.agentStderrOpen = !tab.agentStderrOpen
			})
		})
	}
	if branch != "" {
		ui.Text(branch).Style(s.FontSize(homeFooterFont), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
	} else if path != "" {
		// The branch comes from git.currentBranch behind a cache: the footer
		// draws every frame and must never block on the daemon.
		watchUI(func() string { return a.cachedBranchOf(path, "") }, func(branch string) {
			if branch == "" {
				return
			}
			ui.Text(branch).Style(s.FontSize(homeFooterFont), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
		})
	}
}

// remoteProgressFooterItem draws the reconnect progress of the active
// project's remote, keeping it visible behind every workspace mode.
func (a *App) remoteProgressFooterItem() {
	project, _ := a.project(a.activeProject)
	a.remoteProgressFooterItemFor(project.Remote)
}

func (a *App) remoteProgressFooterItemFor(remote string) {
	p := a.palette
	watchUI(func() string {
		frac, step, on := a.remoteProgressFor(remote)
		return fmt.Sprintf("%t|%.3f|%s", on, frac, step)
	}, func(string) {
		if frac, step, on := a.remoteProgressFor(remote); on {
			ui.Text(step).Style(s.FontSize(homeFooterFont), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true)).Tooltip(a.remoteProgressDetail(remote))
			ui.ProgressBar(frac).Style(s.Width(96), s.Height(4), s.NoShrink(true))
		}
	})
}

func (a *App) tabStrip() {
	tabs := make([]*Tab, 0, len(a.runs.List()))
	for _, tab := range a.mainTabs() {
		if a.stripCurrentProject && tab.ProjectID != a.activeProject {
			continue
		}
		tabs = append(tabs, tab)
	}
	ui.Row().Style(s.Height(topBarHeight), s.PaddingStart(12), s.PaddingEnd(12), s.Gap(6), s.Align(s.Center)).DragWindow().Children(func() {
		ui.ScrollView().TrackScroll(a.scrollState("terminal-tab-strip:"+a.activeProject)).Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				for _, tab := range tabs {
					a.tabItem(tab)
				}
			})
		})
		a.dragBand()
		a.toggleButton("list", t("只显示当前项目", "Current project only"), a.stripCurrentProject, func() {
			a.stripCurrentProject = !a.stripCurrentProject
		})
		a.iconButton("plus", t("新建标签", "New tab"), func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		})
		// A blank page has no session to restart: the button would start an
		// empty terminal instead.
		if active := a.runs.Get(a.activeTab); active != nil && (active.Term() != nil || active.IsAgent()) {
			a.iconButton("refresh", t("重启当前会话", "Restart the current session"), a.restartActive)
		}
		a.toggleButton("panels", t("切换右栏", "Toggle sidebar"), !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
	})
}

// tabMarkKind is the agent whose mark a tab wears: a session, embedded or not,
// wears the agent it runs, while a blank page wears the agent its composer
// would start.
func (a *App) tabMarkKind(tab *Tab) string {
	if tab.IsAgent() || tab.Term() != nil {
		return tab.AgentKind
	}
	return a.draftAgentKind()
}

func (a *App) tabItem(tab *Tab) {
	c := ui.Current()
	p := a.palette
	embedded := a.mode() == workspace.Code
	active := tab.ID == a.activeTab && (a.frontKind() == "run" || embedded)
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = tab.AgentName
	}
	row := panelTab(p, active).Key(tab.ID)
	if embedded {
		row.Style(s.MinWidth(94), s.MaxWidth(142), s.Padding(0, 7), s.Gap(4))
	}
	row.Children(func() {
		switch {
		case tab.NeedsAttention():
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.Amber))
		case tab.IsAgent() && !tab.cover && (tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting):
			ui.Text(agentSpinnerFrame()).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(p.Brand))
		case tab.IsAgent() && !tab.cover && tab.agentStatus == acpservice.StatusFailed:
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.Red))
		case tab.IsAgent() && tab.agentUnreadDone:
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.Green))
		default:
			kind := a.tabMarkKind(tab)
			AgentMark(kind, 12, agentColor(p, agentsession.AgentKind(kind)))
		}
		// A tab is one row tall, so a long title is cut, not wrapped; hovering
		// shows the whole of it.
		ui.Text(title).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…")).Tooltip(title)
		hover := hoverSignal(row)
		ui.Show(func() bool { return active || hover.Get() }, func() {
			close := ui.Row().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true)).Label(t("关闭标签", "Close tab"))
			close.Style(s.Hover(s.Background(p.Hover)))
			close.Children(func() {
				ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
					}
				})
			})
			close.OnClick(func() {
				a.requestClose(tab)
			})
		}, func() {
			// The cross keeps its room while it is hidden: a tab that widened
			// under the pointer would move the target being aimed at.
			ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true))
		})
	})
	row.OnClick(func() {
		if a.runs.Get(tab.ID) != nil {
			if embedded {
				a.editorHistory = false
			}
			a.setActiveRun(tab.ID)
		}
	})
	row.ContextMenu(func(m *ui.Menu) {
		if tab.IsAgent() && !tab.cover {
			m.Item(t("线程内搜索 (⌘F)", "Find in conversation (⌘F)")).OnClick(func() {
				a.setActiveRun(tab.ID)
				tab.agentFindOpen = !tab.agentFindOpen
				if !tab.agentFindOpen {
					tab.agentFindQuery = ""
					tab.agentFindMatches = nil
					tab.agentFindIdx = 0
				}
			})
			stderrTitle := t("诊断日志 stderr", "Diagnostic log (stderr)")
			if len(tab.agentStderr) > 0 {
				stderrTitle = fmt.Sprintf(t("诊断日志 stderr (%d)", "Diagnostic log stderr (%d)"), len(tab.agentStderr))
			}
			m.Item(stderrTitle).Checked(tab.agentStderrOpen).OnClick(func() {
				a.setActiveRun(tab.ID)
				tab.agentStderrOpen = !tab.agentStderrOpen
			})
			if len(tab.agentEntries) > 0 {
				m.Item(t("复制对话为 Markdown", "Copy thread as Markdown")).OnClick(func() {
					c.WriteClipboard(exportThreadMarkdown(tab))
					a.agentSetNote(tab, t("已复制对话 Markdown", "Conversation copied as Markdown"))
				})
			}
			if tab.agentSession != "" {
				m.Item(t("复制会话 ID", "Copy session ID")).OnClick(func() {
					c.WriteClipboard(tab.agentSession)
					a.agentSetNote(tab, t("已复制会话 ID", "Session ID copied"))
				})
			}
			if tab.WorkspacePath != "" {
				m.Item(t("在此目录打开 Shell", "Open Shell here")).OnClick(func() {
					a.openShell(tab.WorkspacePath)
				})
			}
			m.Item(t("打开 Git 工作台", "Open Git workbench")).OnClick(func() {
				a.switchMode(workspace.Git)
			})
			m.Separator()
		}
		m.Item(t("关闭", "Close")).OnClick(func() {
			a.requestClose(tab)
		})
		if !embedded {
			m.Item(t("关闭其他", "Close others")).Disabled(len(a.runs.List()) <= 1).OnClick(func() {
				a.requestCloseOthers(tab.ID)
			})
		}
	})
	scrollID := a.activeTab
	if embedded {
		scrollID = "editor:" + scrollID
	}
	if active && stripScrolled != scrollID {
		row.ScrollIntoView(ui.ScrollIntoViewOptions{})
		stripScrolled = scrollID
	}
}

// setActiveRun activates a session tab inside the Agent group.
func (a *App) setActiveRun(id string) {
	defer a.refreshModel()
	if a.runs != nil {
		if tab := a.runs.Get(id); tab != nil && a.tabUnavailable(tab) {
			return
		}
	}
	if id != a.activeTab && a.runs != nil {
		// Pre-started agents own their drafts. Park the fallback composer only
		// when leaving an uninitialized tab.
		if old := a.runs.Get(a.activeTab); old != nil && !old.IsAgent() && old.Term() == nil {
			old.blankDraft = blankComposer{a.draft, a.draftAttachments, a.draftImages, a.draftPasted}
			a.draft, a.draftAttachments, a.draftImages, a.draftPasted = "", nil, nil, nil
		}
		if next := a.runs.Get(id); next != nil && !next.blankDraft.empty() {
			d := next.blankDraft
			a.draft, a.draftAttachments, a.draftImages, a.draftPasted = d.text, d.files, d.images, d.pasted
			next.blankDraft = blankComposer{}
		}
	}
	a.activeTab = id
	if id != "" {
		if tab := a.runs.Get(id); tab != nil {
			tab.agentUnreadDone = false
		}
	}
}

func (a *App) closeTab(id string) {
	if a.mode() == workspace.Code && a.activeTab == id {
		tabs := a.editorTabs()
		for i, tab := range tabs {
			if tab.ID != id {
				continue
			}
			switch {
			case i+1 < len(tabs):
				a.setActiveRun(tabs[i+1].ID)
			case i > 0:
				a.setActiveRun(tabs[i-1].ID)
			default:
				a.setActiveRun("")
			}
			break
		}
	}
	delete(ignoredFailures, id)
	if tab := a.runs.Get(id); tab != nil && tab.IsAgent() {
		a.rememberClosedResume(tab.agentSession)
		a.agentClose(tab)
	}
	a.runs.Close(id)
	// A close must survive any quit, even one the tick never sees.
	a.persistTabsIfChanged()
	tabs := a.runs.List()
	if a.activeTab == id {
		a.setActiveRun("")
		if len(tabs) > 0 {
			a.setActiveRun(tabs[len(tabs)-1].ID)
		}
	}
}

// requestClose closes a tab at once when its program ended, and asks first
// otherwise: ending a live session throws away what it was doing.
func (a *App) requestClose(tab *Tab) {
	if tab == nil {
		return
	}
	blank := !tab.IsAgent() && tab.Term() == nil
	draft := tab.blankDraft
	if a.activeTab == tab.ID {
		draft = blankComposer{a.draft, a.draftAttachments, a.draftImages, a.draftPasted}
	}
	if exited, _ := tab.Exited(); exited || (blank && draft.empty()) {
		a.closeTab(tab.ID)
		return
	}
	a.pendingCloseTab = tab.ID
	pendingCloseOthers = false
}

// requestCloseOthers closes the other tabs, asking first when one still runs.
func (a *App) requestCloseOthers(id string) {
	for _, tab := range a.runs.List() {
		if tab.ID == id {
			continue
		}
		if exited, _ := tab.Exited(); !exited {
			a.pendingCloseTab = id
			pendingCloseOthers = true
			return
		}
	}
	a.closeOthers(id)
}

// closeOthers closes every tab but id and leaves id showing.
func (a *App) closeOthers(id string) {
	for _, tab := range a.runs.List() {
		if tab.ID != id {
			a.closeTab(tab.ID)
		}
	}
	if a.runs.Get(id) != nil {
		a.setActiveRun(id)
	}
}

// confirmClose does what the prompt was asked for.
func (a *App) confirmClose() {
	id := a.pendingCloseTab
	others := pendingCloseOthers
	a.pendingCloseTab = ""
	pendingCloseOthers = false
	if id == "" {
		return
	}
	if others {
		a.closeOthers(id)
		return
	}
	a.closeTab(id)
}

// Keep one dialog mounted across changes to the active tab and workspace.
func (a *App) closeConfirm() {
	open := ui.NewSignal(a.pendingCloseTab != "")
	ui.OnFrame(func(ui.Frame) bool {
		open.Set(a.pendingCloseTab != "")
		return true
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if !shown {
			a.pendingCloseTab = ""
			pendingCloseOthers = false
		}
	})
	panelDialog(open, func(ui.Element) {
		p := a.palette
		title := t("关闭标签？", "Close the tab?")
		body := t("这会结束正在运行的会话。", "This ends the session that is running.")
		if pendingCloseOthers {
			title = t("关闭其他标签？", "Close other tabs?")
			body = t("这会结束其他标签里正在运行的会话。", "This ends the sessions running in other tabs.")
		}
		panelForm(360).Children(func() {
			a.desktopDialogHeader(title, t("关闭", "Close"), func() { open.Set(false) })
			ui.Text(body).Style(s.FontSize(12), s.TextColor(p.Muted))
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					open.Set(false)
				})
				dangerButton(t("关闭并结束", "Close and End")).OnClick(func() {
					a.confirmClose()
				})
			})
		})
	})
}

// composerAgentButton is the agents the composer will start, with a menu of the
// built-in ones and the user's own definitions.
func (a *App) composerAgentButton() ui.Element {
	tk := homeTokensFor(a.palette.Dark)
	label := a.draftAgentName()
	button := ui.ButtonBase().Style(s.Height(homeChipHeight), s.Padding(0, homeChipPadCompact), s.Gap(homeChipGap), s.Radius(homeChipRadius), s.NoShrink(true)).Label(label)
	button.Style(s.Hover(s.Background(tk.Hover)))
	button.Children(func() {
		AgentMark(a.draftAgentKind(), homeAgentMarkSize, agentColor(a.palette, agentsession.AgentKind(a.draftAgentKind())))
		ui.Text(label).Style(s.FontSize(homeChipFont), s.TextColor(tk.Muted))
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(svg).Style(s.Width(homeChipChevron), s.Height(homeChipChevron), s.TextColor(tk.Muted))
		}
	})
	button.OnClick(func() {
		a.agentPickerOpen = !a.agentPickerOpen
	})
	// The picker is drawn in the window rather than by the system: a native menu
	// cannot carry the agents' marks.
	ui.Popover(button, bindUI(&a.agentPickerOpen), func(_ ui.Element) {
		a.agentPickerList(func(kind string) {
			a.toggleAgent(kind)
			a.agentPickerOpen = false
			a.syncCoverSession()
		})
	})
	return button
}

// agentPickerList draws one row per agent, mark first, the chosen one ticked.
func (a *App) agentPickerList(pick func(kind string)) {
	p := a.popoverPalette()
	chosen := a.composerAgents()
	enabled := a.enabledBuiltinKinds()
	ui.Column().Style(s.MinWidth(180), s.Padding(4), s.Gap(1)).Children(func() {
		if len(enabled) == 0 {
			row := ui.Row().Style(s.Height(28), s.Padding(0, 8), s.Radius(rowRadius), s.Align(s.Center))
			row.Style(s.Hover(s.Background(p.Hover)))
			row.Children(func() {
				ui.Text(t("没有启用的 Agent，去设置…", "No agents enabled — open Settings…")).Style(s.FontSize(12), s.TextColor(p.Muted))
			})
			row.OnClick(func() {
				a.agentPickerOpen = false
				a.openAgentSettings()
			})
			return
		}
		for _, name := range enabled {
			agent, err := launch.Builtin(launch.Kind(name))
			if err != nil {
				continue
			}
			a.agentPickerRow(name, agent.Name, slices.Contains(chosen, name), pick)
		}
	})
}

// agentPickerRow is one agent in the picker: its mark, its name, and a tick when
// it is one of the agents the next session starts.
func (a *App) agentPickerRow(kind, name string, on bool, pick func(kind string)) {
	p := a.popoverPalette()
	row := ui.Row().Style(s.Height(28), s.Padding(0, 8), s.Gap(8), s.Radius(rowRadius), s.Align(s.Center))
	row.Style(s.Hover(s.Background(p.Hover)))
	row.Children(func() {
		AgentMark(kind, 14, agentColor(p, agentsession.AgentKind(kind)))
		ui.Text(name).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1))
		if on {
			if svg := Chrome("check"); svg != nil {
				ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Ink))
			}
		}
	})
	row.OnClick(func() {
		pick(kind)
	})
}

// composerAgents is the composer's selection, defaulting to its single agent.
func (a *App) composerAgents() []string {
	if kind := a.draftAgentKind(); kind != "" {
		return []string{kind}
	}
	return nil
}

// toggleAgent selects the one agent the composer starts: a launch is a single
// session, so picking replaces the choice rather than accumulating it.
func (a *App) toggleAgent(kind string) {
	a.draftAgents = []string{kind}
}

// draftAgentKind is the composer's first agent: the stored default when it is
// enabled, otherwise the first enabled one, and empty when none is. A pick made
// in another project's scope is dropped here: the Agent page enables agents per
// server, so carrying the choice across would launch one that server disabled.
func (a *App) draftAgentKind() string {
	if len(a.draftAgents) > 0 {
		// A scope that has not loaded yet cannot say the pick is disabled.
		if !a.agentScopeKnown() {
			return a.draftAgents[0]
		}
		for _, kind := range a.draftAgents {
			if a.agentEnabled(kind) {
				return kind
			}
		}
	}
	kind := a.draftAgent
	if kind == "" {
		kind = settingsString(a.agentSettingsValues(), "defaultSessionAgent")
	}
	if kind != "" && (!a.agentScopeKnown() || a.agentEnabled(kind)) {
		return kind
	}
	if enabled := a.enabledBuiltinKinds(); len(enabled) > 0 {
		return enabled[0]
	}
	return ""
}

// draftAgentName is the display name of the composer's agent.
func (a *App) draftAgentName() string {
	kind := a.draftAgentKind()
	if kind == "" {
		return t("没有可用 Agent", "No agent available")
	}
	if agent, err := launch.Builtin(launch.Kind(kind)); err == nil {
		return agent.Name
	}
	return kind
}

// workspacePicker is the composer's top row: the directory the session will
// start in, and how many repositories the workspace holds.
func (a *App) workspacePicker(maxLabel float32) {
	tk := homeTokensFor(a.palette.Dark)
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	data := a.panelsFor(project.ID)
	label := t("主工作区", "Main workspace")
	switch {
	case a.draftNewWorktree:
		label = t("新工作树", "New worktree")
	case a.draftWorkspace != "":
		for _, wt := range data.worktrees {
			if wt.Path == a.draftWorkspace && wt.Branch != "" {
				label = wt.Branch
			}
		}
	}
	ui.Row().Style(s.NoShrink(true), s.Align(s.Center)).Children(func() {
		button := ui.ButtonBase().Style(s.Height(homeChipHeight), s.Padding(0, homeChipPadX), s.Gap(homeChipGap), s.Radius(homeChipRadius), s.Background(tk.Chip)).Label(label)
		button.Style(s.Hover(s.Background(tk.Hover)))
		button.Children(func() {
			ui.Text(label).Style(s.FontSize(homeChipFont), s.TextColor(tk.Muted), s.MaxWidth(maxLabel), s.SingleLine(true), s.Ellipsis("…")).Tooltip(label)
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(svg).Style(s.Width(homeChipChevron), s.Height(homeChipChevron), s.TextColor(tk.Muted))
			}
		})
		button.PopoverMenuButton(func(m *ui.Menu) {
			m.Item(t("主工作区", "Main workspace")).Checked(a.draftWorkspace == "").OnClick(func() {
				a.draftWorkspace = ""
				a.draftNewWorktree = false
				a.syncCoverSession()
			})
			for _, wt := range data.worktrees {
				if wt.Path == "" || wt.Path == project.Path {
					continue
				}
				name := wt.Branch
				if name == "" {
					name = filepath.Base(wt.Path)
				}
				m.Item(name).Checked(a.draftWorkspace == wt.Path).OnClick(func() {
					a.draftWorkspace = wt.Path
					a.draftNewWorktree = false
					a.syncCoverSession()
				})
			}
		})
		ui.Spacer()
	})
}

// rewriteDraft asks the configured model to turn the draft into a prompt.
func (a *App) rewriteDraft() {
	draft := a.homeDraft()
	if strings.TrimSpace(*draft) == "" {
		a.rewriteNote = t("先写点要改写的话", "Write something to rewrite first.")
		return
	}
	project, _ := a.project(a.activeProject)
	directory := project.Path
	if a.draftWorkspace != "" {
		directory = a.draftWorkspace
	}
	a.rewriteBusy = true
	a.rewriteNote = t("正在改写…", "Rewriting…")
	text := *draft
	go func() {
		result, err := a.aiComplete(map[string]any{
			"mode":      "rewrite",
			"directory": directory,
			"draft":     text,
			"settings":  a.aiSettings(),
		}, 120*time.Second)
		if err != nil {
			a.post(func() { a.rewriteBusy = false; a.rewriteNote = t("改写失败：", "Rewrite failed: ") + err.Error() })
			return
		}
		a.post(func() {
			a.rewriteBusy = false
			*draft = strings.TrimSpace(result.Text)
			if result.Truncated {
				a.rewriteNote = t("已改写（原稿过长，已截断）", "Rewritten (the draft was truncated)")
			} else {
				a.rewriteNote = t("已改写，检查后开始", "Rewritten — review it, then start")
			}
		})
	}()
}

func (a *App) startDraft() {
	project, ok := a.project(a.activeProject)
	if !ok {
		a.status = t("先添加一个项目", "Add a project first")
		return
	}
	if a.draftAgentKind() == "" {
		a.err = t("没有可用的 Agent，请先在设置里启用一个。", "No agent is available; enable one in Settings.")
		a.openAgentSettings()
		return
	}
	prompt := strings.TrimSpace(a.draft)
	a.setDraft("")
	if len(a.draftAttachments) > 0 {
		prompt = strings.TrimSpace(prompt + " " + strings.Join(a.draftAttachments, " "))
	}
	prompt = pastedPrompt(prompt, a.draftPasted)
	images := a.draftImages
	kinds := a.composerAgents()
	launched := func(start func()) {
		before := len(a.runs.List())
		start()
		if len(a.runs.List()) > before {
			a.draftAttachments = nil
			a.draftImages = nil
			a.draftPasted = nil
		}
	}
	if a.draftNewWorktree {
		a.worktreeForLaunch(project, prompt, func(dir string) {
			launched(func() { a.startSessions(project, kinds, dir, prompt, images...) })
		})
		return
	}
	launched(func() { a.startSessions(project, kinds, a.draftWorkspace, prompt, images...) })
}

// pickAttachments appends the chosen files to the composer; the system
// dialog blocks until answered, so it runs off the view. A remote project
// picks over the palette: local paths mean nothing to the remote agent.
func (a *App) pickAttachments() {
	if project, ok := a.project(a.activeProject); ok && project.Remote != "" {
		a.openFilePick(project, func(paths []string) { a.addDraftAttachments(paths) })
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.win,
			Title:       t("添加附件", "Add attachments"),
			ButtonLabel: t("添加", "Add"),
			Multiple:    true,
		})
		if err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		if len(paths) == 0 {
			return
		}
		a.post(func() { a.addDraftAttachments(paths) })
	}()
}

// addDraftAttachments keeps the composer's files unique and absolute.
func (a *App) addDraftAttachments(paths []string) {
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			absolute = path
		}
		if slices.Contains(a.draftAttachments, absolute) {
			continue
		}
		a.draftAttachments = append(a.draftAttachments, absolute)
	}
}

// draftAttachmentsRow shows what the prompt will carry, above the input.
func (a *App) draftAttachmentsRow() {
	watchUI(func() string {
		var b strings.Builder
		fmt.Fprintf(&b, "%d|", len(a.draftImages))
		for _, img := range a.draftImages {
			fmt.Fprintf(&b, "%s:%s:%d;", img.Name, img.MimeType, len(img.Data))
		}
		fmt.Fprintf(&b, "%d|", len(a.draftPasted))
		for _, txt := range a.draftPasted {
			fmt.Fprintf(&b, "%d;", len(txt))
		}
		fmt.Fprintf(&b, "%d|", len(a.draftAttachments))
		for _, path := range a.draftAttachments {
			fmt.Fprintf(&b, "%s;", path)
		}
		return b.String()
	}, func(string) { a.draftAttachmentsRowView() })
}

func (a *App) draftAttachmentsRowView() {
	if len(a.draftAttachments) == 0 && len(a.draftImages) == 0 && len(a.draftPasted) == 0 {
		return
	}
	p := a.palette
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		for i, img := range a.draftImages {
			i := i
			a.attachmentImageTile(fmt.Sprintf("draft-image:%d", i), img.Name, img.Data, func() {
				a.draftImages = slices.Delete(a.draftImages, i, i+1)
			}, func() { a.previewAttachmentData(img.Name, img.Data, img.MimeType) })
		}
		for i, txt := range a.draftPasted {
			i := i
			a.pastedTextChip(fmt.Sprintf("draft-pasted:%d", i), txt, func() {
				a.draftPasted = slices.Delete(a.draftPasted, i, i+1)
			})
		}
		for _, path := range a.draftAttachments {
			chip := ui.Row().Key("draft-attachment:"+path).Style(s.Gap(4), s.Height(panelCompactHeight), s.Padding(0, 8), s.Radius(panelControlRadius), s.Align(s.Center), s.Background(p.Chip)).Tooltip(path)
			chip.Style(s.Hover(s.Background(p.ChipHover)))
			chip.Children(func() {
				ui.Text(filepath.Base(path)).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.MaxWidth(160), s.Ellipsis("…"))
				close := ui.Row().Style(s.Width(18), s.Height(18), s.Radius(9), s.NoShrink(true)).
					Label(t("移除附件", "Remove attachment"))
				close.Style(s.Hover(s.Background(p.Hover)))
				close.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
					}
				})
				close.OnClick(func() {
					for j, candidate := range a.draftAttachments {
						if candidate == path {
							a.draftAttachments = slices.Delete(a.draftAttachments, j, j+1)
							break
						}
					}
				})
			})
		}
	})
}

// pasteClipboardAttachments adds the files a clipboard carries, and reports
// whether it found any: a clipboard of plain prose stays a normal paste.
func (a *App) pasteClipboardAttachments(text string) bool {
	c := ui.Current()
	paths, _ := c.Clipboard().Data(transfer.FileList, transfer.URIList).Files()
	if len(paths) == 0 {
		if text == "" {
			text = c.Clipboard().Text()
		}
		projectPath := ""
		if project, ok := a.project(a.activeProject); ok && project.Remote == "" {
			projectPath = project.Path
		}
		paths = a.existingFilePaths(text, projectPath)
	}
	if len(paths) == 0 {
		return false
	}
	if project, ok := a.project(a.activeProject); ok && project.Remote != "" {
		// The clipboard carries Mac paths; a remote agent reads server paths.
		// Upload each, then attach what the server holds.
		for _, p := range paths {
			p := p
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				remotePath, err := a.uploadAttachment(ctx, project, p)
				a.post(func() {
					if err != nil {
						a.status = t("附件上传失败：", "Could not upload the attachment: ") + err.Error()
						return
					}
					a.addDraftAttachments([]string{remotePath})
				})
			}()
		}
		return true
	}
	a.addDraftAttachments(paths)
	return true
}

// existingFilePaths keeps the words of text that name a file: the fallback for
// clipboards that carry paths as plain text.
func (a *App) existingFilePaths(text, base string) []string {
	paths := make([]string, 0)
	for _, field := range strings.FieldsFunc(text, func(r rune) bool {
		return r == ' ' || r == '\n' || r == '\r' || r == '\t'
	}) {
		field = strings.Trim(field, "\"'“”")
		if field == "" {
			continue
		}
		if strings.HasPrefix(field, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				field = filepath.Join(home, field[2:])
			}
		}
		if !filepath.IsAbs(field) && base != "" {
			field = filepath.Join(base, field)
		}
		if info, err := a.localInfo(field); err == nil && !info.Dir {
			paths = append(paths, field)
		}
	}
	return paths
}

// activeProjectPath is the active project's directory, shortened for display.
func (a *App) activeProjectPath() string {
	if pr, ok := a.project(a.activeProject); ok {
		return shorten(pr.Path)
	}
	return ""
}

func (a *App) activeProjectName() string {
	if pr, ok := a.project(a.activeProject); ok {
		return pr.Name
	}
	return t("未选择项目", "No project selected")
}

func firstN[T any](list []T, n int) []T {
	if len(list) > n {
		return list[:n]
	}
	return list
}

func warn(p Palette, code int) s.Color {
	if code == 0 {
		return p.Muted
	}
	return p.Red
}

// tabStatusColor is the footer's dot: green while the session runs, amber while
// it waits on the user, red when it ended badly.
func tabStatusColor(p Palette, tab *Tab) s.Color {
	exited, code := tab.Exited()
	switch {
	case exited && code != 0:
		return p.Red
	case tab.NeedsAttention():
		return p.Amber
	case exited:
		return p.Muted
	}
	return p.Green
}

// newWorktreeChip is the composer's switch into a fresh worktree: an icon and a
// word, as the Swift composer carries it beside the send button.
func (a *App) newWorktreeChip(iconOnly bool) {
	tk := homeTokensFor(a.palette.Dark)
	chip := ui.ButtonBase().Style(s.Height(homeChipHeight), s.Padding(0, homeChipPadCompact), s.Gap(homeChipGap), s.Radius(homeChipRadius), s.NoShrink(true)).Label(t("新建工作树", "New worktree"))
	switch {
	case a.draftNewWorktree:
		chip.Style(s.Background(tk.Chip))
	default:
		chip.Style(s.Hover(s.Background(tk.Hover)))
	}
	chip.Children(func() {
		if iconOnly {
			chip.Tooltip(t("新建工作树", "New worktree"))
			ui.Icon(Chrome("git-branch")).Style(s.Width(14), s.Height(14), s.TextColor(tk.Muted))
		} else {
			if svg := Chrome("plus"); svg != nil {
				ui.Icon(svg).Style(s.Width(homeChipIcon), s.Height(homeChipIcon), s.TextColor(tk.Muted))
			}
			ui.Text(t("新建工作树", "New worktree")).Style(s.FontSize(homeChipFont), s.TextColor(tk.Muted))
		}

	})
	chip.OnClick(func() {
		a.draftNewWorktree = !a.draftNewWorktree
	})
}

// OpenAgentPickerForRender opens the composer's agent list, for the renderer.
func (a *App) OpenAgentPickerForRender() { a.agentPickerOpen = true }
