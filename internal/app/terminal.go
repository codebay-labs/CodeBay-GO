package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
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
		if len(a.runs.List()) > 0 {
			a.tabStrip(c)
			ui.Box(c).Height(1).Background(p.Separator)
		}
		tab := a.runs.Get(a.activeTab)
		if tab == nil || tab.Term() == nil {
			a.emptyState(c)
			return
		}
		exited, code := tab.Exited()
		if a.findOpen {
			a.findBar(c, tab)
		}
		ui.Column(c).Grow(1).MinHeight(0).Padding(6, 14, 8, 14).Children(func() {
			terminal.View(c, tab.Term()).Fill()
		})
		a.terminalFooter(c, tab)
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

// terminalFooter names the session: agent, project and the size it runs at.
func (a *App) terminalFooter(c *ui.Context, tab *Tab) {
	p := a.palette
	cols, rows := tab.Term().Size()
	ui.Row(c).Height(24).Padding(0, 14).Gap(10).AlignItems(ui.Center).
		Border(0, p.Separator).Children(func() {
		ui.Text(c, tab.AgentName).FontSize(10).TextColor(p.Faint)
		ui.Text(c, shorten(tab.WorkspacePath)).FontSize(10).TextColor(p.Faint).Ellipsis("…")
		ui.Spacer(c)
		ui.Text(c, fmt.Sprintf("%d×%d", cols, rows)).FontSize(10).TextColor(p.Faint)
	})
}

func (a *App) tabStrip(c *ui.Context) {
	tabs := a.runs.List()
	ui.Row(c).Height(tabStripHeight).Padding(4, 6).Gap(2).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).Children(func() {
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				for _, tab := range tabs {
					a.tabItem(c, tab)
				}
			})
		})
		if ui.Button(c, "+").Width(controlSize).Height(controlSize).Label("新建标签").Clicked() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		}
	})
}

func (a *App) tabItem(c *ui.Context, tab *Tab) {
	p := a.palette
	active := tab.ID == a.activeTab
	row := ui.Row(c.Key(tab.ID)).Height(tabHeight).MinWidth(tabMinWidth).MaxWidth(tabMaxWidth).
		Padding(0, 8).Gap(6).AlignItems(ui.Center).Radius(6)
	switch {
	case active:
		row.Background(p.Raised).Border(1, p.Edge)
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
		ui.Text(c, title).FontSize(12).TextColor(p.Ink).Grow(1).Ellipsis("…")
		if close := ui.Text(c, "×"); close.FontSize(12).TextColor(p.Faint).Width(14).Hovered() {
			close.TextColor(p.Ink)
		}
		// The close mark is a text element; hit testing via a small button is
		// cheaper than a custom widget for now.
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
		ui.Column(c).FillWidth().Padding(40, 32).Gap(14).Center().Children(func() {
			if a.legacy != "" {
				ui.Row(c).MaxWidth(560).FillWidth().Padding(10, 12).Gap(8).Radius(8).
					Background(p.Raised).Border(1, p.Edge).AlignItems(ui.Center).Children(func() {
					ui.Text(c, a.legacy).FontSize(11).TextColor(p.Amber).Grow(1).MaxLines(2)
					if ui.Button(c, "停用旧服务").FontSize(11).Clicked() {
						a.stopLegacyDaemon()
					}
				})
			}
			ui.Text(c, "从一个会话开始").FontSize(20).Bold().TextColor(p.Ink)
			ui.Text(c, "选一个 Agent，或直接在左栏恢复历史会话。").
				FontSize(12).TextColor(p.Muted)

			card := ui.Column(c).MaxWidth(560).FillWidth().Padding(16).Gap(10).
				Radius(cardRadius).Background(p.Surface).Border(1, p.Edge)
			card.Children(func() {
				a.agentPicker(c)
				a.workspacePicker(c)
				input := ui.TextInput(c, &a.draft).Placeholder("写给 Agent 的第一句话（可留空）").
					FillWidth()
				if input.Submitted() {
					a.startDraft()
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					note := a.status
					if a.rewriteNote != "" {
						note = a.rewriteNote
					}
					if note != "" {
						ui.Text(c, note).FontSize(11).TextColor(p.Faint).Grow(1).MaxLines(2)
					} else {
						ui.Spacer(c)
					}
					label := "✨ 改写"
					if a.rewriteBusy {
						label = "改写中…"
					}
					if ui.Button(c, label).FontSize(11).Label("让 AI 把这段话改写成给 Agent 的提示").
						Disabled(a.rewriteBusy).Clicked() {
						a.rewriteDraft()
					}
					if ui.PrimaryButton(c, "开始会话").Clicked() {
						a.startDraft()
					}
				})
			})

			project, ok := a.project(a.activeProject)
			if !ok {
				return
			}
			recent := a.sessionsOf(project.ID)
			if len(recent) == 0 {
				return
			}
			shown := firstN(recent, 6)
			ui.Text(c, "最近会话").FontSize(11).LetterSpacing(0.4).TextColor(p.Faint).PaddingY(6)
			ui.List(c, nil, len(shown), func(i int) {
				a.sessionRow(c, project, shown[i])
			}).Height(float32(len(shown)) * sessionRowHeight)
		})
	})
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

// workspacePicker chooses between the project and its worktrees.
func (a *App) workspacePicker(c *ui.Context) {
	p := a.palette
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	data := a.panelsFor(project.ID)
	if len(data.worktrees) < 2 {
		return
	}
	labels := []string{"项目根目录"}
	paths := []string{""}
	for _, wt := range data.worktrees {
		if wt.Path == "" || wt.Path == project.Path {
			continue
		}
		name := wt.Branch
		if name == "" {
			name = filepath.Base(wt.Path)
		}
		labels = append(labels, "⎇ "+name)
		paths = append(paths, wt.Path)
	}
	current := labels[0]
	for i, path := range paths {
		if path != "" && path == a.draftWorkspace {
			current = labels[i]
		}
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "工作目录").FontSize(11).TextColor(p.Faint)
		if ui.Select(c, &current, labels).FillWidth().Changed() {
			for i, label := range labels {
				if label == current {
					a.draftWorkspace = paths[i]
				}
			}
		}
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
