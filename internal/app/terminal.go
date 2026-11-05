package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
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
		if a.diff != nil || a.diffErr != "" {
			a.diffView(c)
			return
		}
		if a.previewPath != "" {
			a.previewView(c)
			return
		}
		a.tabStrip(c)
		ui.Box(c).Height(1).Background(p.Hairline)
		tab := a.runs.Get(a.activeTab)
		if tab == nil || tab.Term() == nil {
			a.emptyState(c)
			a.terminalFooter(c, nil)
			return
		}
		exited, code := tab.Exited()
		if a.findOpen {
			a.findBar(c, tab)
		}
		ui.Column(c).Grow(1).MinHeight(0).Padding(6, 14, 8, 14).Children(func() {
			terminal.View(c, tab.Term()).Fill()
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
}

// terminalFooter is the card's status line: where the session runs, and on the
// right the branch the workspace is on.
func (a *App) terminalFooter(c *ui.Context, tab *Tab) {
	p := a.palette
	project, _ := a.project(a.activeProject)
	path := project.Path
	cols, rows := 0, 0
	if tab != nil && tab.Term() != nil {
		path = tab.WorkspacePath
		cols, rows = tab.Term().Size()
	}
	branch := ""
	if path != "" {
		branch, _ = gitread.CurrentBranch(path)
	}
	ui.Box(c).Height(1).Background(p.Hairline)
	ui.Row(c).Height(statusBarHeight).Padding(0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		if tab != nil {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(tabStatusColor(p, tab))
		}
		if svg := Chrome("folder"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
		}
		ui.Text(c, project.Name).FontSize(11).TextColor(p.Muted)
		ui.Text(c, "·").FontSize(11).TextColor(p.Faint)
		ui.Text(c, shorten(path)).FontSize(11).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
		ui.Spacer(c)
		if cols > 0 {
			ui.Text(c, fmt.Sprintf("%d×%d", cols, rows)).FontSize(10).TextColor(p.Faint)
		}
		if branch != "" {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
			ui.Text(c, branch).FontSize(10).TextColor(p.Faint)
		}
	})
}

func (a *App) tabStrip(c *ui.Context) {
	tabs := make([]*Tab, 0, len(a.runs.List()))
	for _, tab := range a.runs.List() {
		if tab.Surface == "floating" || a.stripCurrentProject && tab.ProjectID != a.activeProject {
			continue
		}
		tabs = append(tabs, tab)
	}
	leading := float32(12)
	if a.railCollapsed {
		leading = railToggleLeading
	}
	ui.Row(c).Height(topBarHeight).PaddingStart(leading).PaddingEnd(12).Gap(6).
		AlignItems(ui.Center).Children(func() {
		if a.railCollapsed {
			a.chromeButton(c, "sidebar", toolButtonSize, t("展开左栏", "Show sidebar"), false, func() {
				a.railCollapsed = false
			})
		}
		ui.ScrollHorizontal(c).Shrink(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				for _, tab := range tabs {
					a.tabItem(c, tab)
				}
			})
		})
		a.dragBand(c)
		a.iconButton(c, "plus", t("新建标签", "New tab"), func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		})
		a.toggleButton(c, "folder", t("只显示当前项目", "Current project only"), a.stripCurrentProject, func() {
			a.stripCurrentProject = !a.stripCurrentProject
		})
		a.iconButton(c, "refresh", t("重启当前会话", "Restart the current session"), a.restartActive)
		a.toggleButton(c, "panels", t("切换右栏", "Toggle sidebar"), !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
	})
}

func (a *App) tabItem(c *ui.Context, tab *Tab) {
	p := a.palette
	active := tab.ID == a.activeTab
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = tab.AgentName
	}
	row := ui.Row(c.Key(tab.ID)).Height(tabHeight).MinWidth(tabMinWidth).MaxWidth(tabMaxWidth).
		Padding(0, 10).Gap(6).AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case active:
		row.Background(p.Surface).Border(1, p.Edge)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		if tab.NeedsAttention() {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Amber)
		} else {
			AgentMark(c, tab.AgentKind, 12, agentColor(p, agentsession.AgentKind(tab.AgentKind)))
		}
		ui.Text(c, title).FontSize(12).TextColor(p.Ink).Grow(1).Ellipsis("…")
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
		}
	})
	if row.Clicked() {
		a.activeTab = tab.ID
	}
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item(t("关闭", "Close")).Chosen() {
			a.requestClose(tab)
		}
		if m.Item(t("关闭其他", "Close others")).Disabled(len(a.runs.List()) <= 1).Chosen() {
			a.requestCloseOthers(tab.ID)
		}
	})
	if active && stripScrolled != a.activeTab {
		row.ScrollIntoView()
		stripScrolled = a.activeTab
	}
}

func (a *App) closeTab(id string) {
	delete(ignoredFailures, id)
	a.runs.Close(id)
	tabs := a.runs.List()
	if a.activeTab == id {
		a.activeTab = ""
		if len(tabs) > 0 {
			a.activeTab = tabs[len(tabs)-1].ID
		}
	}
}

// requestClose closes a tab at once when its program ended, and asks first
// otherwise: ending a live session throws away what it was doing.
func (a *App) requestClose(tab *Tab) {
	if tab == nil {
		return
	}
	if exited, _ := tab.Exited(); exited {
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
		a.activeTab = id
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

// emptyState is what the middle column shows when no tab is open: the composer.
func (a *App) emptyState(c *ui.Context) {
	p := a.palette
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).FillWidth().Padding(48, 32).Gap(8).Center().Children(func() {
			ui.Box(c).Width(44).Height(44).Radius(11).Background(p.Ink).
				Center().Children(func() {
				ui.Text(c, "</>").Font("SF Mono").FontSize(15).Bold().TextColor(p.Surface)
			})
			ui.Text(c, greeting()+t("，接着往下推。", " — keep going.")).FontSize(26).Bold().TextColor(p.Ink).PaddingY(6)
			switcher := ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(2, 6).Radius(6)
			if switcher.Hovered() {
				switcher.Background(p.Hover)
			}
			switcher.Children(func() {
				ui.Text(c, a.activeProjectName()).FontSize(17).TextColor(p.Muted)
				if svg := Chrome("chevron-down"); svg != nil {
					ui.Icon(c, svg).Size(13, 13).TextColor(p.Faint)
				}
			})
			switcher.PopoverMenuButton(func(m *ui.Menu) {
				for _, group := range a.railGroups() {
					if m.Item(group.name).Checked(a.activeProject == group.projects[0].ID).Chosen() {
						a.activeProject = group.projects[0].ID
						a.loadSessions(group.projects[0].ID)
					}
				}
			})
			ui.Text(c, a.activeProjectPath()).FontSize(11).TextColor(p.Faint).PaddingY(2)

			cardHeight := float32(196)
			if len(a.draftAttachments) > 0 {
				cardHeight = 220
			}
			card := ui.Column(c).MaxWidth(composerMaxWidth).FillWidth().Height(cardHeight).
				Padding(16).Gap(8).Radius(composerRadius).Background(p.Surface).
				Border(1, p.Hairline).Shadow(0, 2, 10, 0, hexaAlpha(ui.RGB(0, 0, 0), 0.08))
			if card.FileDragOver() {
				card.Border(1, p.Brand)
			}
			if dropped := card.DroppedFiles(); len(dropped) > 0 {
				a.addDraftAttachments(dropped)
			}
			card.Children(func() {
				a.workspacePicker(c)
				a.draftAttachmentsRow(c)
				input := ui.TextArea(c, &a.draft).
					Placeholder(fmt.Sprintf(t("%s 做点什么…", "%s — what should we build?"), a.draftAgentName())).
					FontSize(14).Height(76).FillWidth()
				input.OnPaste(func(text string) bool { return a.pasteClipboardAttachments(c, text) })
				ui.Spacer(c)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					a.composerAgentButton(c)
					a.iconButton(c, "plus", t("添加附件", "Add attachments"), a.pickAttachments)
					note := a.status
					if a.rewriteNote != "" {
						note = a.rewriteNote
					}
					if note != "" {
						ui.Text(c, note).FontSize(11).TextColor(p.Faint).Grow(1).MaxLines(1).Ellipsis("…")
					} else {
						ui.Spacer(c)
					}
					a.chromeButton(c, "sparkles", toolButtonSize,
						t("让 AI 把这段话改写成给 Agent 的提示", "Have AI rewrite this into an agent prompt"), false, func() {
							if !a.rewriteBusy {
								a.rewriteDraft()
							}
						})
					empty := strings.TrimSpace(a.draft) == "" && len(a.draftAttachments) == 0
					send := ui.Row(c).Width(sendButtonSize).Height(sendButtonSize).
						Radius(sendButtonSize / 2).Shrink(0).Label(t("开始会话", "Start session"))
					if empty {
						send.Background(p.Chip)
					} else {
						send.Background(p.Ink)
					}
					send.Children(func() {
						ui.Box(c).Width(sendButtonSize).Height(sendButtonSize).Center().Children(func() {
							if svg := Chrome("arrow-up"); svg != nil {
								color := p.Surface
								if empty {
									color = p.Muted
								}
								ui.Icon(c, svg).Size(14, 14).TextColor(color)
							}
						})
					})
					if !empty && send.Clicked() {
						a.startDraft()
					}
				})
			})
			if c.Shortcut(ui.Cmd, ui.KeyV) {
				a.pasteClipboardAttachments(c, "")
			}

			project, ok := a.project(a.activeProject)
			if !ok {
				return
			}
			ui.Row(c).MaxWidth(composerMaxWidth).FillWidth().Gap(6).AlignItems(ui.Center).
				Padding(4, 2).Children(func() {
				if svg := Chrome("folder"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
				}
				ui.Text(c, t("本地", "Local")).FontSize(11).TextColor(p.Muted)
			})
			recent := a.sessionsOf(project.ID)
			if len(recent) == 0 {
				return
			}
			shown := firstN(recent, 6)
			ui.Column(c).MaxWidth(composerMaxWidth).FillWidth().Gap(2).PaddingY(18).Children(func() {
				ui.Text(c, t("继续上次", "Continue")).FontSize(11).TextColor(p.Faint).Padding(4, 2)
				for _, session := range shown {
					a.recentRow(c, project, session)
				}
			})
		})
	})
}

// recentRow is one line of the blank page's "继续上次" list: the agent's mark,
// the title, and how long ago it ran.
func (a *App) recentRow(c *ui.Context, project projects.Project, session agentsession.AgentSession) {
	p := a.palette
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = t("（无标题会话）", "(Untitled session)")
	}
	row := ui.Row(c).Key("recent:"+session.StableIdentity()).Height(navRowHeight).
		Padding(0, 6).Gap(10).Radius(itemRadius).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		AgentMark(c, string(session.Agent), 16, agentColor(p, session.Agent))
		ui.Text(c, title).FontSize(13).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		ui.Text(c, relative(session.LastActiveAt)).FontSize(11).TextColor(p.Faint)
	})
	if row.Clicked() {
		a.openSession(project, session)
	}
}

// composerAgentButton is the agents the composer will start, with a menu of the
// built-in ones and the user's own definitions.
func (a *App) composerAgentButton(c *ui.Context) {
	p := a.palette
	label := a.draftAgentName()
	if len(a.draftAgents) > 1 {
		label = fmt.Sprintf(t("%d 个 Agent", "%d agents"), len(a.draftAgents))
	}
	button := ui.Row(c).Padding(2, 6).Height(toolButtonSize).Radius(8).Shrink(0)
	if button.Hovered() {
		button.Background(p.Hover)
	}
	button.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			AgentMark(c, a.draftAgentKind(), 14, agentColor(p, agentsession.AgentKind(a.draftAgentKind())))
			ui.Text(c, label).FontSize(12).TextColor(p.Muted)
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
		})
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		chosen := a.composerAgents()
		enabled := a.enabledBuiltinKinds()
		for _, name := range enabled {
			kind, _ := launch.Builtin(launch.Kind(name))
			if m.Item(kind.Name).Checked(slices.Contains(chosen, name)).Chosen() {
				a.toggleAgent(name)
			}
		}
		if len(enabled) == 0 {
			if m.Item(t("没有启用的 Agent，去设置…", "No agents enabled — open Settings…")).Chosen() {
				a.openAgentSettings()
			}
		}
		if custom := a.customAgents(); len(custom) > 0 {
			m.Separator()
			for _, definition := range custom {
				kind := customAgentKind(definition.ID)
				if m.Item(definition.Name).Checked(slices.Contains(chosen, kind)).Chosen() {
					a.toggleAgent(kind)
				}
			}
		}
	})
}

// composerAgents is the composer's selection, defaulting to its single agent.
func (a *App) composerAgents() []string {
	if len(a.draftAgents) > 0 {
		return a.draftAgents
	}
	return []string{a.draftAgentKind()}
}

// toggleAgent adds or removes one agent from the selection and keeps the last
// one: a launch needs an agent.
func (a *App) toggleAgent(kind string) {
	selected := a.composerAgents()
	next := make([]string, 0, len(selected)+1)
	for _, k := range selected {
		if k != kind {
			next = append(next, k)
		}
	}
	if !slices.Contains(selected, kind) {
		next = append(next, kind)
	}
	if len(next) == 0 {
		return
	}
	a.draftAgents = next
}

// draftAgentKind is the composer's first agent: the stored default when it is
// enabled, otherwise the first enabled one, and empty when none is.
func (a *App) draftAgentKind() string {
	if len(a.draftAgents) > 0 {
		return a.draftAgents[0]
	}
	kind := a.draftAgent
	if kind == "" {
		kind = settingsString(a.settingsValues, "defaultSessionAgent")
	}
	if kind != "" && a.agentEnabled(kind) {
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
	if id, ok := strings.CutPrefix(kind, "custom:"); ok {
		if definition, found := a.customAgentFor(id); found {
			return definition.Name
		}
	}
	if agent, err := launch.Builtin(launch.Kind(kind)); err == nil {
		return agent.Name
	}
	return kind
}

// workspacePicker is the composer's top row: the directory the session will
// start in, and how many repositories the workspace holds.
func (a *App) workspacePicker(c *ui.Context) {
	p := a.palette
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
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		button := ui.Row(c).Height(toolButtonSize).Padding(0, 8).Gap(6).Radius(8).
			AlignItems(ui.Center).Border(1, p.Hairline)
		if button.Hovered() {
			button.Background(p.Hover)
		}
		button.Children(func() {
			if svg := Chrome("panels"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted)
			}
			ui.Text(c, label).FontSize(12).TextColor(p.Muted)
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
		})
		button.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(t("主工作区", "Main workspace")).Checked(a.draftWorkspace == "").Chosen() {
				a.draftWorkspace = ""
				a.draftNewWorktree = false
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
				}
			}
		})
		if len(data.worktrees) > 1 {
			count := ui.Row(c).Height(toolButtonSize).Padding(0, 8).Gap(6).Radius(8).
				AlignItems(ui.Center).Border(1, p.Hairline)
			if count.Hovered() {
				count.Background(p.Hover)
			}
			count.Children(func() {
				if svg := Chrome("folder"); svg != nil {
					ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted)
				}
				ui.Text(c, fmt.Sprintf(t("%d 个仓库", "%d repositories"), len(data.worktrees))).FontSize(12).TextColor(p.Muted)
				if svg := Chrome("chevron-down"); svg != nil {
					ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
				}
			})
			count.PopoverMenuButton(func(m *ui.Menu) {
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
					}
				}
			})
		}
		chip := ui.Row(c).Height(toolButtonSize).Padding(0, 8).Gap(6).Radius(8).
			AlignItems(ui.Center).Border(1, p.Hairline).Label(t("新工作树", "New worktree"))
		switch {
		case a.draftNewWorktree:
			chip.Background(p.Chip)
		case chip.Hovered():
			chip.Background(p.Hover)
		}
		chip.Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted)
			}
			ui.Text(c, t("新工作树", "New worktree")).FontSize(12).TextColor(p.Muted)
		})
		if chip.Clicked() {
			a.draftNewWorktree = !a.draftNewWorktree
		}
		ui.Spacer(c)
	})
}

// rewriteDraft asks the configured model to turn the draft into a prompt.
func (a *App) rewriteDraft() {
	if strings.TrimSpace(a.draft) == "" {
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
	draft := a.draft
	go func() {
		result, err := a.aiComplete(map[string]any{
			"mode":      "rewrite",
			"directory": directory,
			"draft":     draft,
			"settings":  a.aiSettings(),
		}, 120*time.Second)
		if err != nil {
			a.post(func() { a.rewriteBusy = false; a.rewriteNote = t("改写失败：", "Rewrite failed: ") + err.Error() })
			return
		}
		a.post(func() {
			a.rewriteBusy = false
			a.draft = strings.TrimSpace(result.Text)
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
	kinds := a.draftAgents
	launched := func(start func()) {
		before := len(a.runs.List())
		start()
		if len(a.runs.List()) > before {
			a.draftAttachments = nil
		}
	}
	if a.draftNewWorktree {
		a.worktreeForLaunch(project, prompt, func(dir string) {
			launched(func() { a.startSessions(project, kinds, dir, prompt) })
		})
		return
	}
	launched(func() { a.startSessions(project, kinds, a.draftWorkspace, prompt) })
}

// pickAttachments appends the chosen files to the composer; the system
// dialog blocks until answered, so it runs off the view.
func (a *App) pickAttachments() {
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
	if len(a.draftAttachments) == 0 {
		return
	}
	p := a.palette
	remove := -1
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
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
					ui.Text(c, "×").FontSize(11).TextColor(p.Faint)
				})
				if close.Clicked() {
					remove = i
				}
			})
		}
	})
	if remove >= 0 {
		a.draftAttachments = slices.Delete(a.draftAttachments, remove, remove+1)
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
		if project, ok := a.project(a.activeProject); ok {
			projectPath = project.Path
		}
		paths = existingFilePaths(text, projectPath)
	}
	if len(paths) == 0 {
		return false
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

// greeting is the page's opening word, chosen by the hour.
func greeting() string {
	switch hour := time.Now().Hour(); {
	case hour < 6:
		return t("夜深了", "Working late")
	case hour < 12:
		return t("早上好", "Good morning")
	case hour < 18:
		return t("下午好", "Good afternoon")
	default:
		return t("晚上好", "Good evening")
	}
}
