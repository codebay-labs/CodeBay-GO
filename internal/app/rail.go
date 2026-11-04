package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

const sessionsShown = 12

// card is the shell every column wears: a raised rounded panel on the canvas.
func (a *App) card(e ui.Element, fill ui.Color) ui.Element {
	return e.FillHeight().Radius(cardRadius).Background(fill).
		Border(1, a.palette.Hairline).
		Shadow(0, 1, 4, 0, hexaAlpha(ui.RGB(0, 0, 0), 0.06))
}

// railCard is the left card: the project rail with its actions and footer.
func (a *App) railCard(c *ui.Context) {
	p := a.palette
	a.card(ui.Column(c), p.Rail).Width(a.railWidth).Shrink(0).Children(func() {
		a.railLightsRow(c)
		a.railNavigation(c)
		a.railSectionHeader(c)
		ui.Scroll(c).Grow(1).Padding(6, 8).Gap(1).Children(func() {
			for _, project := range a.projectList {
				a.projectRow(c, project)
			}
			if len(a.projectList) == 0 {
				ui.Text(c, "还没有项目。").FontSize(12).TextColor(p.Muted).Padding(10)
			}
		})
		a.railFooter(c)
	})
}

// railLightsRow leaves the traffic lights their band and puts the rail's own
// control at the trailing edge.
func (a *App) railLightsRow(c *ui.Context) {
	ui.Row(c).Height(lightsRowHeight).Padding(0, 12).AlignItems(ui.Center).Children(func() {
		ui.Spacer(c)
		if ui.Button(c, "＋").Width(toolButtonSize).Height(toolButtonSize).Label("新建会话").Clicked() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		}
	})
}

// railNavigation is the two actions under the lights: new session and search.
func (a *App) railNavigation(c *ui.Context) {
	p := a.palette
	navRow := func(icon, label, hint string, run func()) {
		row := ui.Row(c).Height(navRowHeight).Padding(0, 12).Gap(iconTextGap + 2).
			Radius(itemRadius).AlignItems(ui.Center)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			ui.Box(c).Width(18).Height(18).Center().Children(func() {
				if svg := Chrome(icon); svg != nil {
					ui.Icon(c, svg).Size(16, 16).TextColor(p.Muted)
				}
			})
			ui.Text(c, label).FontSize(13).TextColor(p.Ink).Grow(1)
			if hint != "" {
				ui.Text(c, hint).FontSize(11).TextColor(p.Faint)
			}
		})
		if row.Clicked() {
			run()
		}
	}
	navRow("pencil", "新建会话", "", func() {
		if pr, ok := a.project(a.activeProject); ok {
			a.newSession(pr, "")
		}
	})
	navRow("search", "搜索", "⌘K", func() {
		a.paletteOpen = true
		a.paletteIndex = 0
	})
}

// railSectionHeader names the list; the count is the only badge the rail has.
func (a *App) railSectionHeader(c *ui.Context) {
	p := a.palette
	ui.Row(c).Height(railSectionHeight).Padding(14, 12, 4, 12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "项目").FontSize(10).LetterSpacing(0.6).TextColor(p.Faint).Grow(1)
		if svg := Chrome("folder-plus"); svg != nil {
			plus := ui.Button(c, "").Width(20).Height(20).Radius(5).Label("添加项目")
			if plus.Hovered() {
				plus.Background(p.Hover)
			}
			plus.Children(func() { ui.Icon(c, svg).Size(14, 14).TextColor(p.Faint) })
			if plus.Clicked() {
				a.pickProject()
			}
		}
		if svg := Chrome("ellipsis"); svg != nil {
			more := ui.Button(c, "").Width(20).Height(20).Radius(5).Label("更多")
			if more.Hovered() {
				more.Background(p.Hover)
			}
			more.Children(func() { ui.Icon(c, svg).Size(14, 14).TextColor(p.Faint) })
			more.PopoverMenuButton(func(m *ui.Menu) {
				if m.Item("重新扫描全部项目").Chosen() {
					a.rescan()
				}
				if m.Item("添加项目…").Chosen() {
					a.pickProject()
				}
			})
		}
	})
}

func (a *App) projectRow(c *ui.Context, project projects.Project) {
	p := a.palette
	open := a.expanded[project.ID]
	row := ui.Row(c.Key("p:"+project.ID)).Height(projectRowHeight).Padding(0, 8).Gap(8).
		AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case project.ID == a.activeProject:
		row.Background(p.Selection)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		if folder := FileIcon(project.Path, true, open, p.Dark); folder != nil {
			ui.Icon(c, folder).Size(iconSize, iconSize).TextColor(p.Muted)
		} else {
			ui.Box(c).Width(iconSlot).Height(iconSlot)
		}
		ui.Text(c, project.Name).FontSize(13).TextColor(p.Ink).MaxLines(1).Ellipsis("…")
		if branch := a.branchOfProject(project); branch != "" {
			ui.Text(c, "⑂ "+branch).Font("SF Mono").FontSize(10.5).TextColor(p.Faint).MaxLines(1)
		}
		ui.Spacer(c)
	})
	a.projectRowMenu(row, project)
	if row.Clicked() {
		a.toggleProject(project.ID)
	}
	if open {
		a.sessionRows(c, project)
	}
}

func (a *App) sessionRows(c *ui.Context, project projects.Project) {
	p := a.palette
	list := a.sessionsOf(project.ID)
	if a.loading[project.ID] && list == nil {
		ui.Row(c).Height(sessionRowHeight).PaddingStart(sessionIndent + 22).Children(func() {
			ui.Text(c, "读取会话…").FontSize(11).TextColor(p.Faint)
		})
		return
	}
	if len(list) == 0 {
		ui.Row(c).Height(sessionRowHeight).PaddingStart(sessionIndent + 22).Children(func() {
			ui.Text(c, "没有记录。点 ＋ 新开一个。").FontSize(11).TextColor(p.Faint)
		})
		return
	}
	shown := list
	if len(shown) > sessionsShown {
		shown = shown[:sessionsShown]
	}
	for _, session := range shown {
		a.sessionRow(c, project, session)
	}
	if len(list) > sessionsShown {
		more := ui.Row(c).Height(sessionRowHeight - 6).PaddingStart(sessionIndent + 22)
		more.Children(func() {
			ui.Text(c, fmt.Sprintf("更多 %d 条", len(list)-sessionsShown)).FontSize(11).TextColor(p.Brand)
		})
	}
}

func (a *App) sessionRow(c *ui.Context, project projects.Project, session agentsession.AgentSession) {
	p := a.palette
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = "（无标题会话）"
	}
	row := ui.Row(c.Key("s:" + session.StableIdentity())).Height(sessionRowHeight).
		PaddingStart(sessionIndent + 22).PaddingEnd(10).Gap(8).AlignItems(ui.Center).Radius(itemRadius)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		AgentMark(c, string(session.Agent), 13, agentColor(p, session.Agent))
		ui.Text(c, title).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		ui.Text(c, relative(session.LastActiveAt)).FontSize(10).TextColor(p.Faint)
	})
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item("归档会话").Chosen() {
			a.archiveSession(project, session)
		}
		if m.Item("打开所在目录").Chosen() {
			a.status = shorten(project.Path)
		}
	})
	if row.Clicked() {
		a.openSession(project, session)
	}
}

// railFooter is the rail's own bottom bar: settings on the left, appearance on
// the right.
func (a *App) railFooter(c *ui.Context) {
	p := a.palette
	ui.Box(c).Height(1).Background(p.Hairline)
	ui.Row(c).Height(bottomBarHeight+8).Padding(0, 10).Gap(4).AlignItems(ui.Center).Children(func() {
		gear := ui.Button(c, "").Width(bottomButtonSize).Height(bottomButtonSize).Label("设置")
		gear.Children(func() {
			if svg := Chrome("gear"); svg != nil {
				ui.Icon(c, svg).Size(15, 15).TextColor(p.Muted)
			}
		})
		if gear.Clicked() {
			a.settingsOpen = true
		}
		settings := ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(0, 4)
		if settings.Hovered() {
			settings.Background(p.Hover)
		}
		settings.Children(func() {
			ui.Text(c, "设置").FontSize(12).TextColor(p.Muted)
		})
		if settings.Clicked() {
			a.settingsOpen = true
		}
		a.railFooterActions(c)
		ui.Spacer(c)
		appearanceIcon := "moon"
		if a.palette.Dark {
			appearanceIcon = "sun"
		}
		appearance := ui.Button(c, "").Width(bottomButtonSize).Height(bottomButtonSize).Label("切换外观")
		appearance.Children(func() {
			if svg := Chrome(appearanceIcon); svg != nil {
				ui.Icon(c, svg).Size(15, 15).TextColor(p.Muted)
			}
		})
		if appearance.Clicked() {
			a.toggleAppearance()
		}
	})
}

func agentColor(p Palette, kind agentsession.AgentKind) ui.Color {
	switch strings.ToLower(string(kind)) {
	case "claudecode", "claude":
		return p.Amber
	case "codex":
		return p.Ink
	case "opencode":
		return p.Cyan
	case "deepseek":
		return p.Brand
	case "omp":
		return p.Purple
	case "pi":
		return p.Green
	}
	return p.Muted
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return "?"
}

func relative(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
	return t.Format("1月2日")
}
