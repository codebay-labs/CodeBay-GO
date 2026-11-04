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

// railView is the left column: projects, their sessions, and the bottom bar.
func (a *App) railView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Width(a.railWidth).Shrink(0).FillHeight().
		Background(p.Rail).BorderEndWidth(1).BorderColor(p.Separator).Children(func() {
		a.railHeader(c)
		ui.Text(c, "项目").FontSize(10).LetterSpacing(0.6).TextColor(p.Faint).
			Padding(14, 12, 4, 12)
		ui.Scroll(c).Grow(1).Padding(6, 6).Gap(1).Children(func() {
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

func (a *App) railHeader(c *ui.Context) {
	p := a.palette
	ui.Row(c).Height(lightsRowHeight).Padding(0, 12).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, "CodeBay").FontSize(15).Bold().TextColor(p.Ink).Grow(1)
		plus := ui.Button(c, "+").Label("新建会话").Width(bottomButtonSize).Height(bottomButtonSize)
		if plus.Clicked() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		}
	})
}

func (a *App) projectRow(c *ui.Context, project projects.Project) {
	p := a.palette
	open := a.expanded[project.ID]
	row := ui.Row(c.Key("p:"+project.ID)).Height(navRowHeight).Padding(0, 10).Gap(iconTextGap).
		AlignItems(ui.Center).Radius(rowRadius)
	switch {
	case project.ID == a.activeProject:
		row.Background(p.Selection)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(c, "›").FontSize(11).TextColor(p.Faint).Width(8)
		ui.Box(c).Width(iconSlot).Height(iconSlot).Center().Children(func() {
			if folder := FileIcon(project.Path, true, false, p.Dark); folder != nil {
				ui.Icon(c, folder).Size(15, 15).TextColor(p.Muted)
			} else {
				ui.Text(c, strings.ToUpper(firstRune(project.Name))).FontSize(10).Bold().TextColor(p.Muted)
			}
		})
		ui.Text(c, project.Name).FontSize(13).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		count := len(a.sessions[project.ID])
		if count > 0 {
			ui.Text(c, fmt.Sprint(count)).FontSize(10).TextColor(p.Faint)
		}
	})
	if row.Clicked() {
		a.toggleProject(project.ID)
	}
	a.projectRowMenu(row, project)
	if open {
		a.sessionRows(c, project)
	}
}

func (a *App) sessionRows(c *ui.Context, project projects.Project) {
	p := a.palette
	list := a.sessionsOf(project.ID)
	if a.loading[project.ID] && list == nil {
		ui.Row(c).Height(sessionRowHeight).PaddingStart(sessionIndent + 20).Children(func() {
			ui.Text(c, "读取会话…").FontSize(11).TextColor(p.Faint)
		})
		return
	}
	if len(list) == 0 {
		ui.Row(c).Height(sessionRowHeight).PaddingStart(sessionIndent + 20).Children(func() {
			ui.Text(c, "没有记录。点 + 新开一个。").FontSize(11).TextColor(p.Faint)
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
		more := ui.Row(c).Height(sessionRowHeight - 6).PaddingStart(sessionIndent + 20)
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
		PaddingStart(sessionIndent + 20).PaddingEnd(10).Gap(8).AlignItems(ui.Center).Radius(rowRadius)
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

func (a *App) railFooter(c *ui.Context) {
	p := a.palette
	ui.Box(c).Height(1).Background(p.Separator)
	ui.Row(c).Height(bottomBarHeight).Padding(0, 10).Gap(4).AlignItems(ui.Center).Children(func() {
		if ui.Button(c, "⚙").Width(bottomButtonSize).Height(bottomButtonSize).Label("设置").Clicked() {
			a.settingsOpen = true
		}
		if ui.Button(c, "◐").Width(bottomButtonSize).Height(bottomButtonSize).Label("切换外观").Clicked() {
			if a.palette.Dark {
				a.palette = Light()
			} else {
				a.palette = Dark()
			}
		}
		a.railFooterActions(c)
		ui.Text(c, fmt.Sprintf("%d 个项目", len(a.projectList))).FontSize(10).TextColor(p.Faint).Grow(1)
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
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	}
	return t.Format("1月2日")
}
