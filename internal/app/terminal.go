package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/egoist/mygo/ui"
)

// terminalView is the middle column: the tab strip and the terminal it shows.
func (a *App) terminalView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Children(func() {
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
		if exited {
			message := "进程已退出"
			if code != 0 {
				message = fmt.Sprintf("进程异常退出（代码 %d）", code)
			}
			ui.Row(c).Height(32).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				Background(p.Raised).Children(func() {
				ui.Text(c, message).FontSize(12).TextColor(warn(p, code)).Grow(1)
				if ui.Button(c, "关闭标签").Clicked() {
					a.closeTab(tab.ID)
				}
			})
		}
		a.terminalFooter(c, tab)
	})
}

// findBar searches the shown terminal's screen and scrollback.
func (a *App) findBar(c *ui.Context, tab *Tab) {
	p := a.palette
	changed := ui.TextInput(c, &a.findQuery).Placeholder("在终端里搜索").AutoFocus().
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
		if ui.Button(c, "下一个").FontSize(11).Clicked() {
			tab.Term().SearchNext()
		}
		if ui.Button(c, "上一个").FontSize(11).Clicked() {
			tab.Term().SearchPrevious()
		}
		ui.Spacer(c)
		if ui.Button(c, "关闭").FontSize(11).Clicked() {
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
	tabs := a.runs.List()
	leading := float32(12)
	if a.railCollapsed {
		leading = railToggleLeading
	}
	ui.Row(c).Height(topBarHeight).PaddingStart(leading).PaddingEnd(12).Gap(6).
		AlignItems(ui.Center).Children(func() {
		if a.railCollapsed {
			a.chromeButton(c, "sidebar", toolButtonSize, "展开左栏", false, func() {
				a.railCollapsed = false
			})
		}
		ui.ScrollHorizontal(c).Shrink(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				for i, tab := range tabs {
					a.tabItem(c, tab, i+1)
				}
			})
		})
		a.iconButton(c, "plus", "新建标签", func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		})
		a.iconButton(c, "refresh", "重新扫描会话", func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.scanProject(pr)
				a.loadSessions(pr.ID)
				a.status = "正在重新扫描 " + pr.Name
			}
		})
		a.dragBand(c).Grow(1)
		a.toggleButton(c, "panels", "切换右栏", !a.dockCollapsed, func() { a.dockCollapsed = !a.dockCollapsed })
	})
}

func (a *App) tabItem(c *ui.Context, tab *Tab, number int) {
	p := a.palette
	active := tab.ID == a.activeTab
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
		title := strings.TrimSpace(tab.Title)
		if title == "" {
			title = tab.AgentName
		}
		ui.Text(c, fmt.Sprintf("%s %d", title, number)).FontSize(12).TextColor(p.Ink).Grow(1).Ellipsis("…")
		close := ui.Row(c).Width(16).Height(16).Radius(4).Shrink(0).Label("关闭标签")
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
			a.closeTab(tab.ID)
		}
	})
	if row.Clicked() {
		a.activeTab = tab.ID
	}
	if row.RightClicked() {
		a.closeTab(tab.ID)
	}
}

func (a *App) closeTab(id string) {
	a.runs.Close(id)
	tabs := a.runs.List()
	if a.activeTab == id {
		a.activeTab = ""
		if len(tabs) > 0 {
			a.activeTab = tabs[len(tabs)-1].ID
		}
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
			ui.Text(c, greeting()+"，接着往下推。").FontSize(26).Bold().TextColor(p.Ink).PaddingY(6)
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

			card := ui.Column(c).MaxWidth(composerMaxWidth).FillWidth().Height(196).
				Padding(16).Gap(8).Radius(composerRadius).Background(p.Surface).
				Border(1, p.Hairline).Shadow(0, 2, 10, 0, hexaAlpha(ui.RGB(0, 0, 0), 0.08))
			card.Children(func() {
				a.workspacePicker(c)
				ui.TextArea(c, &a.draft).Placeholder(a.draftAgentName() + " 做点什么…").
					FontSize(14).Height(76).FillWidth()
				ui.Spacer(c)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					a.composerAgentButton(c)
					a.iconButton(c, "plus", "添加附件", func() {
						a.status = "附件将在后续接入"
					})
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
						"让 AI 把这段话改写成给 Agent 的提示", false, func() {
							if !a.rewriteBusy {
								a.rewriteDraft()
							}
						})
					empty := strings.TrimSpace(a.draft) == ""
					send := ui.Row(c).Width(sendButtonSize).Height(sendButtonSize).
						Radius(sendButtonSize / 2).Shrink(0).Label("开始会话")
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

			project, ok := a.project(a.activeProject)
			if !ok {
				return
			}
			ui.Row(c).MaxWidth(composerMaxWidth).FillWidth().Gap(6).AlignItems(ui.Center).
				Padding(4, 2).Children(func() {
				if svg := Chrome("folder"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
				}
				ui.Text(c, "本地").FontSize(11).TextColor(p.Muted)
			})
			recent := a.sessionsOf(project.ID)
			if len(recent) == 0 {
				return
			}
			shown := firstN(recent, 6)
			ui.Column(c).MaxWidth(composerMaxWidth).FillWidth().Gap(2).PaddingY(18).Children(func() {
				ui.Text(c, "继续上次").FontSize(11).TextColor(p.Faint).Padding(4, 2)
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
		title = "（无标题会话）"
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

// composerAgentButton is the agent the composer will start, with a menu of the
// built-in ones and the user's own definitions.
func (a *App) composerAgentButton(c *ui.Context) {
	p := a.palette
	button := ui.Row(c).Padding(2, 6).Height(toolButtonSize).Radius(8).Shrink(0)
	if button.Hovered() {
		button.Background(p.Hover)
	}
	button.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			AgentMark(c, a.draftAgentKind(), 14, agentColor(p, agentsession.AgentKind(a.draftAgentKind())))
			ui.Text(c, a.draftAgentName()).FontSize(12).TextColor(p.Muted)
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
		})
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		for _, kind := range launch.BuiltinKinds() {
			agent, err := launch.Builtin(kind)
			if err != nil {
				continue
			}
			if m.Item(agent.Name).Checked(a.draftAgent == string(kind)).Chosen() {
				a.draftAgent = string(kind)
			}
		}
		if custom := a.customAgents(); len(custom) > 0 {
			m.Separator()
			for _, definition := range custom {
				kind := customAgentKind(definition.ID)
				if m.Item(definition.Name).Checked(a.draftAgent == kind).Chosen() {
					a.draftAgent = kind
				}
			}
		}
	})
}

// draftAgentKind is the composer's agent, defaulting to Claude Code.
func (a *App) draftAgentKind() string {
	if a.draftAgent == "" {
		return string(launch.Claude)
	}
	return a.draftAgent
}

// draftAgentName is the display name of the composer's agent.
func (a *App) draftAgentName() string {
	kind := a.draftAgentKind()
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

// agentPicker is the composer's row of the six built-in agents.
func (a *App) agentPicker(c *ui.Context) {
	p := a.palette
	ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
		for _, kind := range launch.BuiltinKinds() {
			agent, err := launch.Builtin(kind)
			if err != nil {
				continue
			}
			selected := string(kind) == a.draftAgent || (a.draftAgent == "" && kind == launch.Claude)
			chip := ui.Button(c, "").Padding(4, 8).Height(28).Radius(6)
			if selected {
				chip.Background(p.Chip)
			}
			if chip.Clicked() {
				a.draftAgent = string(kind)
			}
			chip.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					AgentMark(c, string(kind), 13, agentColor(p, agentsession.AgentKind(kind)))
					ui.Text(c, agent.Name).FontSize(12).TextColor(p.Ink)
				})
			})
		}
		for _, definition := range a.customAgents() {
			kind := customAgentKind(definition.ID)
			selected := a.draftAgent == kind
			chip := ui.Button(c, "").Padding(4, 8).Height(28).Radius(6)
			if selected {
				chip.Background(p.Chip)
			}
			if chip.Clicked() {
				a.draftAgent = kind
			}
			chip.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Width(13).Height(13).Radius(3).Background(p.Purple)
					ui.Text(c, definition.Name).FontSize(12).TextColor(p.Ink)
				})
			})
		}
		ui.Spacer(c)
		ui.Text(c, a.activeProjectName()).FontSize(11).TextColor(p.Faint)
	})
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
	label := "主工作区"
	if a.draftWorkspace != "" {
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
			if m.Item("主工作区").Checked(a.draftWorkspace == "").Chosen() {
				a.draftWorkspace = ""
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
				ui.Text(c, fmt.Sprintf("%d 个仓库", len(data.worktrees))).FontSize(12).TextColor(p.Muted)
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
					}
				}
			})
		}
		ui.Spacer(c)
	})
}

// rewriteDraft asks the configured model to turn the draft into a prompt.
func (a *App) rewriteDraft() {
	if strings.TrimSpace(a.draft) == "" {
		a.rewriteNote = "先写点要改写的话"
		return
	}
	project, _ := a.project(a.activeProject)
	directory := project.Path
	if a.draftWorkspace != "" {
		directory = a.draftWorkspace
	}
	a.rewriteBusy = true
	a.rewriteNote = "正在改写…"
	draft := a.draft
	go func() {
		result, err := a.aiComplete(map[string]any{
			"mode":      "rewrite",
			"directory": directory,
			"draft":     draft,
			"settings":  a.aiSettings(),
		}, 120*time.Second)
		if err != nil {
			a.post(func() { a.rewriteBusy = false; a.rewriteNote = "改写失败：" + err.Error() })
			return
		}
		a.post(func() {
			a.rewriteBusy = false
			a.draft = strings.TrimSpace(result.Text)
			if result.Truncated {
				a.rewriteNote = "已改写（原稿过长，已截断）"
			} else {
				a.rewriteNote = "已改写，检查后开始"
			}
		})
	}()
}

func (a *App) startDraft() {
	project, ok := a.project(a.activeProject)
	if !ok {
		a.status = "先添加一个项目"
		return
	}
	prompt := strings.TrimSpace(a.draft)
	a.draft = ""
	a.newSession(project, prompt)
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
	return "未选择项目"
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

// greeting is the page's opening word, chosen by the hour.
func greeting() string {
	switch hour := time.Now().Hour(); {
	case hour < 6:
		return "夜深了"
	case hour < 12:
		return "早上好"
	case hour < 18:
		return "下午好"
	default:
		return "晚上好"
	}
}
