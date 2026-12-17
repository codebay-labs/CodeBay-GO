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
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/workspace"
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
func (a *App) terminalView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Children(func() {
		a.closeConfirm(c)
		// The strip and the surface are one card: the Swift column draws no rule between them.
		tab := a.runs.Get(a.activeTab)
		if tab != nil && tab.IsAgent() && a.coverTab() == nil {
			// An ACP conversation draws its own timeline and composer; the
			// strip above stays the app's, as it is for embedded sessions.
			a.agentTabView(c, tab)
			a.terminalFooter(c, tab)
			return
		}
		if tab == nil || tab.Term() == nil {
			a.focusedTerm = nil
			// The cover composes into a pre-started ACP session, so slash
			// commands and the agent's menus work before the first message.
			a.ensureCoverSession()
			a.homeEmpty(c)
			a.terminalFooter(c, nil)
			return
		}
		exited, code := tab.Exited()
		if a.findOpen {
			a.findBar(c, tab)
		}
		ui.Column(c).Grow(1).MinHeight(0).Padding(6, 14, 8, 14).Children(func() {
			view := terminal.View(c, tab.Term()).Fill()
			// Focus follows the session, as the Swift client's terminal does: a
			// terminal that needs a click before it takes a keystroke is the one
			// thing a terminal must not do, and the cursor of one without the
			// focus holds still. A new or restored session and a tab switch
			// bring a different terminal, which takes the keyboard; the user's
			// clicks elsewhere are left alone, as a later frame finds the same
			// terminal here.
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
			ui.Row(c).Height(32).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				Background(p.Raised).Children(func() {
				ui.Text(c, message).FontSize(12).TextColor(warn(p, code)).Grow(1)
				if ui.Button(c, t("重启会话", "Restart session")).FontSize(11).Clicked() {
					a.restartActive()
				}
				if ui.Button(c, t("忽略", "Ignore")).FontSize(11).Clicked() {
					ignoredFailures[tab.ID] = true
				}
				if ui.Button(c, t("关闭标签", "Close tab")).FontSize(11).Clicked() {
					a.requestClose(tab)
				}
			})
		}
		a.terminalFooter(c, tab)
	})
}

// findBar searches the shown terminal's screen and scrollback.
func (a *App) findBar(c *ui.Context, tab *Tab) {
	p := a.palette
	changed := ui.TextInput(c, &a.findQuery).Placeholder(t("在终端里搜索", "Search the terminal")).AutoFocus().
		FillWidth().MaxWidth(320)
	if changed.Submitted() {
		tab.Term().SearchNext()
	}
	if changed.Changed() {
		if a.findQuery == "" {
			tab.Term().EndSearch()
			a.findStatus = ""
		} else {
			tab.Term().Search(a.findQuery)
		}
	}
	ui.Row(c).Height(32).Padding(0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, a.findStatus).FontSize(11).TextColor(p.Muted)
		if ui.Button(c, t("下一个", "Next")).FontSize(11).Clicked() {
			tab.Term().SearchNext()
		}
		if ui.Button(c, t("上一个", "Previous")).FontSize(11).Clicked() {
			tab.Term().SearchPrevious()
		}
		ui.Spacer(c)
		if ui.Button(c, t("关闭", "Close")).FontSize(11).Clicked() {
			a.closeFind(tab)
		}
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

// terminalFooter is the card's status line: where the session runs, and on the
// right the workspace branch plus on-demand ACP diagnostic log chip.
func (a *App) terminalFooter(c *ui.Context, tab *Tab) {
	p := a.palette
	project, _ := a.project(a.activeProject)
	path := project.Path
	if tab != nil && (tab.Term() != nil || tab.IsAgent()) && tab.WorkspacePath != "" {
		path = tab.WorkspacePath
	}
	branch := ""
	if tab != nil && tab.IsAgent() && tab.agentBranch != "" {
		branch = tab.agentBranch
	} else if path != "" {
		branch, _ = gitread.CurrentBranch(path)
	}
	ui.Box(c).Height(homeFooterRule).Background(p.FooterRule)
	ui.Row(c).Height(statusBarHeight).Padding(0, homeFooterPadX).Gap(homeFooterGap).AlignItems(ui.Center).Children(func() {
		if project.Name != "" {
			ui.Text(c, project.Name).FontSize(homeFooterFont).TextColor(p.Muted)
			ui.Text(c, "·").FontSize(homeFooterFont).TextColor(p.Faint)
		}
		ui.Text(c, shorten(path)).FontSize(homeFooterFont).TextColor(p.Muted).MaxLines(1).Ellipsis("…")
		ui.Spacer(c)
		if tab != nil && tab.IsAgent() && !tab.cover && (len(tab.agentStderr) > 0 || tab.agentStderrOpen) {
			stderrBtn := ui.ButtonBase(c).Height(20).Padding(0, 7).Gap(4).Radius(6).Shrink(0).
				Label(t("诊断日志 stderr", "Stderr diagnostic log")).
				Tooltip(t("切换查看 Agent 诊断日志 stderr", "Toggle Agent stderr diagnostic log"))
			switch {
			case tab.agentStderrOpen:
				stderrBtn.Background(p.SelectedRow)
			case stderrBtn.Hovered():
				stderrBtn.Background(p.Hover)
			}
			stderrBtn.Children(func() {
				dot := p.Amber
				if len(tab.agentStderr) == 0 {
					dot = p.Faint
				}
				ui.Box(c).Width(5).Height(5).Radius(2.5).Background(dot)
				lbl := "stderr"
				if len(tab.agentStderr) > 0 {
					lbl = fmt.Sprintf("stderr · %d", len(tab.agentStderr))
				}
				ui.Text(c, lbl).Font(homeMonoFont).FontSize(10).TextColor(p.Muted)
			})
			if stderrBtn.Clicked() {
				tab.agentStderrOpen = !tab.agentStderrOpen
			}
		}
		if branch != "" {
			ui.Text(c, branch).FontSize(homeFooterFont).TextColor(p.Muted)
		}
		if frac, step, on := a.remoteProgressFor(project.Remote); on {
			ui.Text(c, step).FontSize(homeFooterFont).TextColor(p.Muted)
			ui.Progress(c, frac).Width(96).Height(4)
		}
	})
}

func (a *App) tabStrip(c *ui.Context) {
	tabs := make([]*Tab, 0, len(a.runs.List()))
	for _, tab := range a.mainTabs() {
		if a.stripCurrentProject && tab.ProjectID != a.activeProject {
			continue
		}
		tabs = append(tabs, tab)
	}
	ui.Row(c).Height(topBarHeight).PaddingStart(12).PaddingEnd(12).Gap(6).
		AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c).Shrink(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				for _, tab := range tabs {
					a.tabItem(c, tab)
				}
			})
		})
		a.dragBand(c)
		a.toggleButton(c, "list", t("只显示当前项目", "Current project only"), a.stripCurrentProject, func() {
			a.stripCurrentProject = !a.stripCurrentProject
		})
		a.iconButton(c, "plus", t("新建标签", "New tab"), func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		})
		// A blank page has no session to restart: the button would start an
		// empty terminal instead.
		if active := a.runs.Get(a.activeTab); active != nil && (active.Term() != nil || active.IsAgent()) {
			a.iconButton(c, "refresh", t("重启当前会话", "Restart the current session"), a.restartActive)
		}
		a.toggleButton(c, "panels", t("切换右栏", "Toggle sidebar"), !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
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

func (a *App) tabItem(c *ui.Context, tab *Tab) {
	p := a.palette
	embedded := a.mode() == workspace.Code
	active := tab.ID == a.activeTab && (a.frontKind() == "run" || embedded)
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = tab.AgentName
	}
	row := ui.Row(c.Key(tab.ID)).Height(tabHeight).MinWidth(tabMinWidth).MaxWidth(tabMaxWidth).
		Padding(0, 10).Gap(6).AlignItems(ui.Center).Radius(itemRadius)
	if embedded {
		row.MinWidth(94).MaxWidth(142).Padding(0, 7).Gap(4)
	}
	switch {
	case active:
		row.Background(p.SelectedRow)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		switch {
		case tab.NeedsAttention():
			ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Amber)
		case tab.IsAgent() && !tab.cover && (tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting):
			ui.Text(c, agentSpinnerFrame()).Font(homeMonoFont).FontSize(10.5).TextColor(p.Brand)
		case tab.IsAgent() && !tab.cover && tab.agentStatus == acpservice.StatusFailed:
			ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Red)
		case tab.IsAgent() && tab.agentUnreadDone:
			ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Green)
		default:
			kind := a.tabMarkKind(tab)
			AgentMark(c, kind, 12, agentColor(p, agentsession.AgentKind(kind)))
		}
		// A tab is one row tall, so a long title is cut, not wrapped; hovering
		// shows the whole of it.
		ui.Text(c, title).FontSize(12).TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…").Tooltip(title)
		if active || row.Hovered() {
			close := ui.Row(c).Width(16).Height(16).Radius(4).Shrink(0).Label(t("关闭标签", "Close tab"))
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
				a.requestClose(tab)
			}
		} else {
			// The cross keeps its room while it is hidden: a tab that widened
			// under the pointer would move the target being aimed at.
			ui.Box(c).Width(16).Height(16).Shrink(0)
		}
	})
	if row.Clicked() && a.runs.Get(tab.ID) != nil {
		if embedded {
			a.editorHistory = false
		}
		a.setActiveRun(tab.ID)
	}
	row.ContextMenu(func(m *ui.Menu) {
		if tab.IsAgent() && !tab.cover {
			if m.Item(t("线程内搜索 (⌘F)", "Find in conversation (⌘F)")).Chosen() {
				a.setActiveRun(tab.ID)
				tab.agentFindOpen = !tab.agentFindOpen
				if !tab.agentFindOpen {
					tab.agentFindQuery = ""
					tab.agentFindMatches = nil
					tab.agentFindIdx = 0
				}
			}
			stderrTitle := t("诊断日志 stderr", "Diagnostic log (stderr)")
			if len(tab.agentStderr) > 0 {
				stderrTitle = fmt.Sprintf(t("诊断日志 stderr (%d)", "Diagnostic log stderr (%d)"), len(tab.agentStderr))
			}
			if m.Item(stderrTitle).Checked(tab.agentStderrOpen).Chosen() {
				a.setActiveRun(tab.ID)
				tab.agentStderrOpen = !tab.agentStderrOpen
			}
			if len(tab.agentEntries) > 0 && m.Item(t("复制对话为 Markdown", "Copy thread as Markdown")).Chosen() {
				c.WriteClipboard(exportThreadMarkdown(tab))
				a.agentSetNote(tab, t("已复制对话 Markdown", "Conversation copied as Markdown"))
			}
			if tab.agentSession != "" && m.Item(t("复制会话 ID", "Copy session ID")).Chosen() {
				c.WriteClipboard(tab.agentSession)
				a.agentSetNote(tab, t("已复制会话 ID", "Session ID copied"))
			}
			if tab.WorkspacePath != "" && m.Item(t("在此目录打开 Shell", "Open Shell here")).Chosen() {
				a.openShell(tab.WorkspacePath)
			}
			if m.Item(t("打开 Git 工作台", "Open Git workbench")).Chosen() {
				a.switchMode(workspace.Git)
			}
			m.Separator()
		}
		if m.Item(t("关闭", "Close")).Chosen() {
			a.requestClose(tab)
		}
		if !embedded && m.Item(t("关闭其他", "Close others")).Disabled(len(a.runs.List()) <= 1).Chosen() {
			a.requestCloseOthers(tab.ID)
		}
	})
	scrollID := a.activeTab
	if embedded {
		scrollID = "editor:" + scrollID
	}
	if active && stripScrolled != scrollID {
		row.ScrollIntoView()
		stripScrolled = scrollID
	}
}

// setActiveRun activates a session tab inside the Agent group.
func (a *App) setActiveRun(id string) {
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

// closeConfirm draws the prompt a close of a running tab raises; Modal puts it
// above the window whichever column built it.
func (a *App) closeConfirm(c *ui.Context) {
	if a.pendingCloseTab == "" {
		return
	}
	p := a.palette
	open := true
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(360).Gap(10).Children(func() {
			ui.Text(c, t("关闭标签？", "Close the tab?")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, t("这会结束正在运行的会话。", "This ends the session that is running.")).FontSize(12).TextColor(p.Muted)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					open = false
				}
				if ui.Button(c, t("关闭并结束", "Close and End")).Background(p.Red).TextColor(hex(0xFFFFFF)).Clicked() {
					a.confirmClose()
				}
			})
		})
	})
	if !open {
		a.pendingCloseTab = ""
		pendingCloseOthers = false
	}
}

// composerAgentButton is the agents the composer will start, with a menu of the
// built-in ones and the user's own definitions.
func (a *App) composerAgentButton(c *ui.Context) ui.Element {
	tk := homeTokensFor(c.Theme().Dark)
	label := a.draftAgentName()
	button := ui.ButtonBase(c).Height(homeChipHeight).Padding(0, homeChipPadCompact).Gap(homeChipGap).
		Radius(homeChipRadius).Shrink(0).Label(label)
	if button.Hovered() {
		button.Background(tk.Hover)
	}
	button.Children(func() {
		AgentMark(c, a.draftAgentKind(), homeAgentMarkSize, agentColor(a.palette, agentsession.AgentKind(a.draftAgentKind())))
		ui.Text(c, label).FontSize(homeChipFont).TextColor(tk.Muted)
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(homeChipChevron, homeChipChevron).TextColor(tk.Muted)
		}
	})
	if button.Clicked() {
		a.agentPickerOpen = !a.agentPickerOpen
	}
	// The picker is drawn in the window rather than by the system: a native menu
	// cannot carry the agents' marks.
	ui.Popover(c, button, &a.agentPickerOpen, func() {
		a.agentPickerList(c, func(kind string) {
			a.toggleAgent(kind)
			a.agentPickerOpen = false
			a.syncCoverSession()
		})
	})
	return button
}

// agentPickerList draws one row per agent, mark first, the chosen one ticked.
func (a *App) agentPickerList(c *ui.Context, pick func(kind string)) {
	p := a.popoverPalette()
	chosen := a.composerAgents()
	enabled := a.enabledBuiltinKinds()
	ui.Column(c).MinWidth(180).Padding(4).Gap(1).Children(func() {
		if len(enabled) == 0 {
			row := ui.Row(c).Height(28).Padding(0, 8).Radius(rowRadius).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Text(c, t("没有启用的 Agent，去设置…", "No agents enabled — open Settings…")).FontSize(12).TextColor(p.Muted)
			})
			if row.Clicked() {
				a.agentPickerOpen = false
				a.openAgentSettings()
			}
			return
		}
		for _, name := range enabled {
			agent, err := launch.Builtin(launch.Kind(name))
			if err != nil {
				continue
			}
			a.agentPickerRow(c, name, agent.Name, slices.Contains(chosen, name), pick)
		}
	})
}

// agentPickerRow is one agent in the picker: its mark, its name, and a tick when
// it is one of the agents the next session starts.
func (a *App) agentPickerRow(c *ui.Context, kind, name string, on bool, pick func(kind string)) {
	p := a.popoverPalette()
	row := ui.Row(c).Height(28).Padding(0, 8).Gap(8).Radius(rowRadius).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		AgentMark(c, kind, 14, agentColor(p, agentsession.AgentKind(kind)))
		ui.Text(c, name).FontSize(12).TextColor(p.Ink).Grow(1)
		if on {
			if svg := Chrome("check"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Ink)
			}
		}
	})
	if row.Clicked() {
		pick(kind)
	}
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
		kind = settingsString(a.settingsValues, "defaultSessionAgent")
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
func (a *App) workspacePicker(c *ui.Context, maxLabel float32) {
	tk := homeTokensFor(c.Theme().Dark)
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
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
		button := ui.ButtonBase(c).Height(homeChipHeight).Padding(0, homeChipPadX).Gap(homeChipGap).
			Radius(homeChipRadius).Background(tk.Chip).Label(label)
		if button.Hovered() {
			button.Background(tk.Hover)
		}
		button.Children(func() {
			ui.Text(c, label).FontSize(homeChipFont).TextColor(tk.Muted).MaxWidth(maxLabel).SingleLine().Ellipsis("…").Tooltip(label)
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(homeChipChevron, homeChipChevron).TextColor(tk.Muted)
			}
		})
		button.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(t("主工作区", "Main workspace")).Checked(a.draftWorkspace == "").Chosen() {
				a.draftWorkspace = ""
				a.draftNewWorktree = false
				a.syncCoverSession()
			}
			for _, wt := range data.worktrees {
				if wt.Path == "" || wt.Path == project.Path {
					continue
				}
				name := wt.Branch
				if name == "" {
					name = filepath.Base(wt.Path)
				}
				if m.Item(name).Checked(a.draftWorkspace == wt.Path).Chosen() {
					a.draftWorkspace = wt.Path
					a.draftNewWorktree = false
					a.syncCoverSession()
				}
			}
		})
		ui.Spacer(c)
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
	a.draft = ""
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
func (a *App) draftAttachmentsRow(c *ui.Context) {
	if len(a.draftAttachments) == 0 && len(a.draftImages) == 0 && len(a.draftPasted) == 0 {
		return
	}
	p := a.palette
	remove, removeImage, removePasted := -1, -1, -1
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		for i, img := range a.draftImages {
			a.attachmentImageTile(c, fmt.Sprintf("draft-image:%d", i), img.Name, img.Data, func() { removeImage = i }, func() { a.previewAttachmentData(img.Name, img.Data, img.MimeType) })
		}
		for i, txt := range a.draftPasted {
			a.pastedTextChip(c, fmt.Sprintf("draft-pasted:%d", i), txt, func() { removePasted = i })
		}
		for i, path := range a.draftAttachments {
			chip := ui.Row(c).Key("draft-attachment:"+path).Gap(4).Height(20).
				Padding(0, 6).Radius(6).AlignItems(ui.Center).Background(p.Chip).Tooltip(path)
			if chip.Hovered() {
				chip.Background(p.ChipHover)
			}
			chip.Children(func() {
				ui.Text(c, filepath.Base(path)).FontSize(10).TextColor(p.Muted).MaxWidth(160).Ellipsis("…")
				close := ui.Row(c).Width(12).Height(12).Radius(6).Shrink(0).
					Label(t("移除附件", "Remove attachment"))
				if close.Hovered() {
					close.Background(p.Hover)
				}
				close.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(c, svg).Size(9, 9).TextColor(p.Faint)
					}
				})
				if close.Clicked() {
					remove = i
				}
			})
		}
	})
	if removeImage >= 0 {
		a.draftImages = slices.Delete(a.draftImages, removeImage, removeImage+1)
	}
	if remove >= 0 {
		a.draftAttachments = slices.Delete(a.draftAttachments, remove, remove+1)
	}
	if removePasted >= 0 {
		a.draftPasted = slices.Delete(a.draftPasted, removePasted, removePasted+1)
	}
}

// pasteClipboardAttachments adds the files a clipboard carries, and reports
// whether it found any: a clipboard of plain prose stays a normal paste.
func (a *App) pasteClipboardAttachments(c *ui.Context, text string) bool {
	paths, _ := c.Services().ReadClipboardData(transfer.FileList, transfer.URIList).Files()
	if len(paths) == 0 {
		if text == "" {
			text = c.ReadClipboard()
		}
		projectPath := ""
		if project, ok := a.project(a.activeProject); ok && project.Remote == "" {
			projectPath = project.Path
		}
		paths = existingFilePaths(text, projectPath)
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
func existingFilePaths(text, base string) []string {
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
		if info, err := os.Stat(field); err == nil && !info.IsDir() {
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

func warn(p Palette, code int) ui.Color {
	if code == 0 {
		return p.Muted
	}
	return p.Red
}

// tabStatusColor is the footer's dot: green while the session runs, amber while
// it waits on the user, red when it ended badly.
func tabStatusColor(p Palette, tab *Tab) ui.Color {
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
func (a *App) newWorktreeChip(c *ui.Context, iconOnly bool) {
	tk := homeTokensFor(c.Theme().Dark)
	chip := ui.ButtonBase(c).Height(homeChipHeight).Padding(0, homeChipPadCompact).Gap(homeChipGap).
		Radius(homeChipRadius).Shrink(0).Label(t("新建工作树", "New worktree"))
	switch {
	case a.draftNewWorktree:
		chip.Background(tk.Chip)
	case chip.Hovered():
		chip.Background(tk.Hover)
	}
	chip.Children(func() {
		if iconOnly {
			chip.Tooltip(t("新建工作树", "New worktree"))
			ui.Icon(c, Chrome("git-branch")).Size(14, 14).TextColor(tk.Muted)
		} else {
			if svg := Chrome("plus"); svg != nil {
				ui.Icon(c, svg).Size(homeChipIcon, homeChipIcon).TextColor(tk.Muted)
			}
			ui.Text(c, t("新建工作树", "New worktree")).FontSize(homeChipFont).TextColor(tk.Muted)
		}

	})
	if chip.Clicked() {
		a.draftNewWorktree = !a.draftNewWorktree
	}
}

// OpenAgentPickerForRender opens the composer's agent list, for the renderer.
func (a *App) OpenAgentPickerForRender() { a.agentPickerOpen = true }
