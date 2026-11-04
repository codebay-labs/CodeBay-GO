package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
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
			for _, group := range a.railGroups() {
				a.groupRow(c, group)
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
		a.dragBand(c).Grow(1)
		a.chromeButton(c, "sidebar", toolButtonSize, "折叠左栏", false, func() {
			a.railCollapsed = true
		})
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
		a.chromeButton(c, "folder-plus", 22, "添加项目", false, func() { a.pickProject() })
		more := a.chromeButton(c, "ellipsis", 22, "更多", false, nil)
		more.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item("重新扫描全部项目").Chosen() {
				a.rescan()
			}
			if m.Item("添加项目…").Chosen() {
				a.pickProject()
			}
		})
	})
}

func (a *App) projectRow(c *ui.Context, project projects.Project) {
	p := a.palette
	open := a.expanded[project.ID]
	row := ui.Row(c.Key("p:"+project.ID)).Height(projectRowHeight).Padding(0, 10).Gap(10).
		AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case project.ID == a.activeProject:
		row.Background(p.Surface).Border(1, p.Hairline)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		folder := "folder"
		if open {
			folder = "folder-open"
		}
		if svg := Chrome(folder); svg != nil {
			ui.Icon(c, svg).Size(18, 18).TextColor(p.Muted)
		}
		ui.Text(c, project.Name).FontSize(14).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		if branch := a.branchOfProject(project); branch != "" {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
			ui.Text(c, branch).FontSize(11).TextColor(p.Faint).MaxLines(1)
		}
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
	ui.Row(c).Height(bottomBarHeight+10).Padding(0, 12).Gap(4).AlignItems(ui.Center).Children(func() {
		a.chromeButton(c, "gear", 26, "设置", false, func() { a.settingsOpen = true })
		settings := ui.Row(c).Height(26).Padding(0, 6).Radius(6).Gap(6).AlignItems(ui.Center)
		if settings.Hovered() {
			settings.Background(p.Hover)
		}
		settings.Children(func() {
			ui.Text(c, "设置").FontSize(12).TextColor(p.Muted)
		})
		if settings.Clicked() {
			a.settingsOpen = true
		}
		ui.Spacer(c)
		appearance := "moon"
		if p.Dark {
			appearance = "sun"
		}
		a.chromeButton(c, appearance, 26, "切换外观", false, func() { a.toggleAppearance() })
	})
	a.projectDialogs(c)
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

// railGroup is one row of the rail: a workspace directory and the projects
// inside it, so a keban workspace is one row rather than thirteen.
type railGroup struct {
	key      string
	name     string
	path     string
	projects []projects.Project
}

// railGroups folds the project list into one row per workspace: a project that
// sits on a group's own directory is that group's checkout, not a second row.
func (a *App) railGroups() []railGroup {
	type acc struct {
		group railGroup
		self  *projects.Project
	}
	order := make([]string, 0, len(a.projectList))
	byKey := map[string]*acc{}
	for _, project := range a.projectList {
		if project.GroupPath == nil || strings.TrimSpace(*project.GroupPath) == "" {
			continue
		}
		path := filepath.Clean(*project.GroupPath)
		key := "g:" + path
		if _, ok := byKey[key]; !ok {
			byKey[key] = &acc{group: railGroup{key: key, name: filepath.Base(path), path: path}}
			order = append(order, key)
		}
		byKey[key].group.projects = append(byKey[key].group.projects, project)
	}
	for i := range a.projectList {
		project := a.projectList[i]
		if project.GroupPath != nil && strings.TrimSpace(*project.GroupPath) != "" {
			continue
		}
		key := "g:" + filepath.Clean(project.Path)
		if found, ok := byKey[key]; ok {
			found.self = &project
			continue
		}
		own := "p:" + project.ID
		byKey[own] = &acc{group: railGroup{key: own, name: project.Name,
			path: project.Path, projects: []projects.Project{project}}}
		order = append(order, own)
	}
	groups := make([]railGroup, 0, len(order))
	for _, key := range order {
		found := byKey[key]
		group := found.group
		if found.self != nil {
			group.projects = append([]projects.Project{*found.self}, group.projects...)
		}
		groups = append(groups, group)
	}
	return groups
}

// groupRow draws one group: its folder, name, branch, and when open the
// sessions its projects ran.
func (a *App) groupRow(c *ui.Context, group railGroup) {
	p := a.palette
	open := a.expanded[group.key]
	active := false
	for _, project := range group.projects {
		if project.ID == a.activeProject {
			active = true
			break
		}
	}
	row := ui.Row(c.Key(group.key)).Height(projectRowHeight).Padding(0, 10).Gap(10).
		AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case active:
		row.Background(p.Surface).Border(1, p.Hairline)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		folder := "folder"
		if open {
			folder = "folder-open"
		}
		if svg := Chrome(folder); svg != nil {
			ui.Icon(c, svg).Size(18, 18).TextColor(p.Muted)
		}
		ui.Text(c, group.name).FontSize(14).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		if branch := a.branchOfProject(group.projects[0]); branch != "" {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
			ui.Text(c, branch).FontSize(11).TextColor(p.Faint).MaxLines(1).
				MaxWidth(96).Ellipsis("…")
		}
	})
	if len(group.projects) == 1 {
		a.projectRowMenu(row, group.projects[0])
	} else {
		row.PopoverMenu(func(m *ui.Menu) {
			if m.Item(fmt.Sprintf("移出列表（%d 个项目）", len(group.projects))).Chosen() {
				a.removeGroup(group)
			}
			if m.Item("在文件管理器中显示").Chosen() {
				for _, project := range group.projects {
					a.revealProject(project)
					break
				}
			}
		})
	}
	if row.Clicked() {
		a.expanded[group.key] = !open
		a.activeProject = group.projects[0].ID
		a.loadSessions(group.projects[0].ID)
	}
	if open {
		a.groupSessions(c, group)
	}
}

// groupSessions lists the group's sessions, newest first across its projects.
func (a *App) groupSessions(c *ui.Context, group railGroup) {
	p := a.palette
	type entry struct {
		project projects.Project
		session agentsession.AgentSession
	}
	var all []entry
	for _, project := range group.projects {
		for _, session := range a.sessionsOf(project.ID) {
			all = append(all, entry{project: project, session: session})
		}
	}
	if len(all) == 0 {
		ui.Row(c).Height(sessionRowHeight).PaddingStart(sessionIndent + 22).Children(func() {
			ui.Text(c, "没有会话记录。").FontSize(11).TextColor(p.Faint)
		})
		return
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].session.LastActiveAt.After(all[j].session.LastActiveAt)
	})
	if len(all) > sessionsShown {
		all = all[:sessionsShown]
	}
	for _, item := range all {
		a.sessionRow(c, item.project, item.session)
	}
}

// removeGroup removes every project the group holds, so a workspace row cannot
// come back just because one of its members was left behind.
func (a *App) removeGroup(group railGroup) {
	a.post(func() {
		for _, project := range group.projects {
			if err := a.projectsStore.Remove(project.ID); err != nil {
				a.err = err.Error()
				return
			}
			if a.index != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				_ = a.index.DeleteProject(ctx, project.ID)
				cancel()
			}
			delete(a.expanded, project.ID)
			delete(a.sessions, project.ID)
		}
		delete(a.expanded, group.key)
		a.reload()
		if _, ok := a.project(a.activeProject); !ok {
			a.activeProject = ""
			if len(a.projectList) > 0 {
				a.activeProject = a.projectList[0].ID
			}
		}
	})
}

// dragBand is the window's handle: dragging it moves the window, a double click
// zooms it, as the title bar it replaces does.
func (a *App) dragBand(c *ui.Context) ui.Element {
	band := ui.Row(c).Height(topBarHeight).Grow(1).DragWindow()
	if band.DoubleClicked() && a.window != nil {
		a.window.ToggleMaximize()
	}
	return band
}
