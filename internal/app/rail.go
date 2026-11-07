package app

import (
	"context"
	"fmt"
	"os"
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
	// 0.5pt, as the Swift card's hairline: one pixel at 2x, so the edge reads as
	// a rule rather than a border.
	return e.FillHeight().Radius(cardRadius).Background(fill).
		Border(0.5, a.palette.CardEdge).
		Shadow(0, 1, 4, 0, hexaAlpha(ui.RGB(0, 0, 0), 0.06))
}

// railCard is the left card: the project rail with its actions and footer.
func (a *App) railCard(c *ui.Context) {
	p := a.palette
	ui.Column(c).Width(a.railWidth).Shrink(0).Background(a.windowGround()).Children(func() {
		ui.Box(c).Height(railTopInset)
		a.railLightsRow(c)
		a.railNavigation(c)
		if a.railSearchOpen {
			a.railSearchRow(c)
		}
		a.railSectionHeader(c)
		ui.Scroll(c).Grow(1).Padding(5, 8).Gap(1).Children(func() {
			query := a.railQuery()
			shown := 0
			for _, group := range a.railGroups() {
				if query != "" && !a.groupMatchesQuery(group, query) {
					continue
				}
				a.groupRow(c, group)
				shown++
			}
			switch {
			case query != "" && shown == 0:
				ui.Text(c, t("没有匹配的项目。", "No matching projects.")).FontSize(12).TextColor(p.Muted).Padding(10)
			case len(a.projectList) == 0:
				ui.Text(c, t("还没有项目。", "No projects yet.")).FontSize(12).TextColor(p.Muted).Padding(10)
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
		a.chromeButton(c, "sidebar", toolButtonSize, t("折叠左栏", "Collapse sidebar"), false, func() {
			a.railCollapsed = true
		})
	})
}

// railNavigation is the two actions under the lights: new session and search.
func (a *App) railNavigation(c *ui.Context) {
	p := a.palette
	// The rows sit in the list's own gutter, so a hover fill stops short of the
	// rail's edges the way a project row's does.
	ui.Column(c).Padding(0, railGutter).Children(func() {
		navRow := func(icon, label, hint string, run func()) {
			row := ui.Row(c).Height(navRowHeight).PaddingStart(railRowLeading - railGutter).PaddingEnd(12).Gap(iconTextGap).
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
		navRow("pencil", t("新建会话", "New session"), "", func() {
			if pr, ok := a.project(a.activeProject); ok {
				a.newSession(pr, "")
			}
		})
		navRow("search", t("搜索", "Search"), "", func() {
			a.railSearchOpen = !a.railSearchOpen
			a.railSearch = ""
		})
	})
}

// railSearchRow is the rail's own filter, drawn only while it is in use.
func (a *App) railSearchRow(c *ui.Context) {
	// No magnifier and no well behind it: the row itself is the field.
	ui.Row(c).Height(searchRowHeight).Padding(0, 12).AlignItems(ui.Center).Children(func() {
		input := ui.TextInput(c, &a.railSearch).Placeholder(t("搜索会话…", "Search sessions…")).
			AutoFocus().FillWidth()
		input.OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape || k.Mods != 0 {
				return false
			}
			a.railSearch = ""
			a.railSearchOpen = false
			return true
		})
	})
}

// railQuery is the rail's filter, trimmed and lowered once per frame.
func (a *App) railQuery() string {
	return strings.ToLower(strings.TrimSpace(a.railSearch))
}

func sessionTitleMatches(session agentsession.AgentSession, needle string) bool {
	return strings.Contains(strings.ToLower(session.Title), needle)
}

// groupMatchesQuery keeps a row the query names, or one holding a matching session.
func (a *App) groupMatchesQuery(group railGroup, query string) bool {
	for _, project := range group.projects {
		if strings.Contains(strings.ToLower(project.Name), query) ||
			strings.Contains(strings.ToLower(project.Path), query) {
			return true
		}
		for _, session := range a.sessionsOf(project.ID) {
			if sessionTitleMatches(session, query) {
				return true
			}
		}
	}
	return false
}

// railSectionHeader names the list; the count is the only badge the rail has.
func (a *App) railSectionHeader(c *ui.Context) {
	p := a.palette
	ui.Row(c).Height(navTopInset)
	ui.Box(c).Height(railSectionTop)
	ui.Row(c).Height(railSectionHeight).Padding(0, 12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, t("项目", "Projects")).FontSize(10).LetterSpacing(0.6).TextColor(p.Faint).Grow(1)
		ui.Row(c).Gap(2).Children(func() {
			a.headerButton(c, "folder-plus", t("添加项目（⌘O）", "Add Project (⌘O)"), false, func() { a.pickProject() })
			more := a.headerButton(c, "ellipsis", t("更多", "More"), false, nil)
			more.PopoverMenuButton(func(m *ui.Menu) {
				// The list, not the window: the menu says what the order is by ticking it.
				m.Item(t("排序方式", "Sort by")).Disabled(true)
				for _, option := range projectSortOptions {
					if m.Item(option.label).Radio(a.projectSort == option.id).Chosen() {
						a.projectSort = option.id
						a.applyProjectSort()
					}
				}
			})
		})
	})
	ui.Box(c).Height(railSectionBottom)
}

func (a *App) projectRow(c *ui.Context, project projects.Project) {
	p := a.palette
	open := a.expanded[project.ID]
	row := ui.Row(c.Key("p:"+project.ID)).Height(projectRowHeight).Padding(0, 10).Gap(10).
		AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case project.ID == a.activeProject:
		row.Background(p.SelectedRow).Border(1, p.Edge)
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
		if len(a.liveTabs([]projects.Project{project})) > 0 {
			runningDot(c, p.Green)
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
	query := a.railQuery()
	if query == "" {
		for _, tab := range a.liveTabs([]projects.Project{project}) {
			a.runningSessionRow(c, tab)
		}
	}
	list := a.sessionsOf(project.ID)
	if query != "" {
		for _, session := range list {
			if sessionTitleMatches(session, query) {
				a.sessionRow(c, project, session)
			}
		}
		return
	}
	if a.loading[project.ID] && list == nil {
		ui.Row(c).Height(sessionRowHeight).PaddingStart(sessionIndent + 22).Children(func() {
			ui.Text(c, t("读取会话…", "Loading sessions…")).FontSize(11).TextColor(p.Faint)
		})
		return
	}
	if len(list) == 0 {
		ui.Row(c).Height(sessionRowHeight).PaddingStart(sessionIndent + 22).Children(func() {
			ui.Text(c, t("还没有会话记录", "No sessions yet")).FontSize(11).TextColor(p.Faint)
		})
		return
	}
	total := len(list)
	limit := sessionsShown + a.railShown[project.ID]
	if total > limit {
		list = list[:limit]
	}
	for _, session := range list {
		a.sessionRow(c, project, session)
	}
	if total > limit {
		a.showMoreRow(c, project.ID, total-limit)
	}
}

func (a *App) sessionRow(c *ui.Context, project projects.Project, session agentsession.AgentSession) {
	p := a.palette
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = t("（无标题会话）", "(untitled session)")
	}
	gone := sessionRecordGone(session)
	ink, mark := p.Ink, agentColor(p, session.Agent)
	if gone {
		ink, mark = p.Faint, p.Faint
	}
	trailing := relative(session.LastActiveAt)
	if gone {
		if trailing == "" {
			trailing = t("记录已删除", "record deleted")
		} else {
			trailing += t(" · 记录已删除", " · record deleted")
		}
	}
	row := ui.Row(c.Key("s:" + session.StableIdentity())).Height(sessionRowHeight).
		PaddingStart(sessionIndent + 22).PaddingEnd(10).Gap(8).AlignItems(ui.Center).Radius(itemRadius)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		AgentMark(c, string(session.Agent), 13, mark)
		ui.Text(c, title).FontSize(12).TextColor(ink).Grow(1).MaxLines(1).Ellipsis("…")
		if trailing != "" {
			ui.Text(c, trailing).FontSize(10).TextColor(p.Faint).MaxLines(1)
		}
	})
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item(t("归档会话", "Archive session")).Chosen() {
			a.archiveSession(project, session)
		}
		if m.Item(t("打开所在目录", "Open its folder")).Chosen() {
			a.status = shorten(project.Path)
		}
	})
	if row.Clicked() {
		if gone {
			a.status = t("会话记录已被清理，无法恢复。", "The session record was cleaned up and cannot be restored.")
			return
		}
		a.openSession(project, session)
	}
}

// sessionRecordGone reports whether the transcript a history row names is gone.
func sessionRecordGone(session agentsession.AgentSession) bool {
	if session.FileURL == nil {
		return true
	}
	_, err := os.Stat(session.FileURL.Path())
	return err != nil
}

// runningSessionRow draws a session running right now, before the history.
func (a *App) runningSessionRow(c *ui.Context, tab *Tab) {
	p := a.palette
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = tab.AgentName
	}
	row := ui.Row(c.Key("r:" + tab.ID)).Height(sessionRowHeight).
		PaddingStart(sessionIndent + 22).PaddingEnd(10).Gap(8).AlignItems(ui.Center).Radius(itemRadius)
	if row.Hovered() {
		row.Background(p.SidebarHoverFill)
	}
	row.Children(func() {
		ui.Box(c).Width(13).Height(13).Center().Children(func() {
			runningDot(c, p.Green)
		})
		ui.Text(c, title).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		ui.Text(c, t("运行中", "Running")).FontSize(10).TextColor(p.Faint)
	})
	if row.Clicked() {
		a.activeTab = tab.ID
	}
}

// liveTabs are the tabs of these projects that are still running, shells aside.
func (a *App) liveTabs(projects []projects.Project) []*Tab {
	ids := make(map[string]struct{}, len(projects))
	for _, project := range projects {
		ids[project.ID] = struct{}{}
	}
	var out []*Tab
	for _, tab := range a.runs.List() {
		if _, ok := ids[tab.ProjectID]; !ok || tab.AgentKind == "shell" {
			continue
		}
		// A blank tab is the window's empty page, not something the rail counts.
		if tab.Term() == nil {
			continue
		}
		if exited, _ := tab.Exited(); exited {
			continue
		}
		out = append(out, tab)
	}
	return out
}

func runningDot(c *ui.Context, color ui.Color) {
	ui.Box(c).Width(6).Height(6).Radius(3).Background(color)
}

// showMoreRow reveals one step of a project's history on each press.
func (a *App) showMoreRow(c *ui.Context, key string, left int) {
	p := a.palette
	button := ui.ButtonBase(c).Height(showMoreRowHeight).FillWidth().Justify(ui.Start).
		PaddingStart(sessionIndent + 22).PaddingEnd(10).Radius(itemRadius)
	if button.Pressed() {
		button.Background(p.SidebarPressedFill)
	} else if button.Hovered() {
		button.Background(p.SidebarHoverFill)
	}
	button.Children(func() {
		ui.Text(c, fmt.Sprintf(t("显示更多（还剩 %d 条）", "Show %d more"), left)).FontSize(11).TextColor(p.Brand)
	})
	if button.Clicked() {
		if a.railShown == nil {
			a.railShown = map[string]int{}
		}
		a.railShown[key] += 10
	}
}

// railFooter is the rail's own bottom bar: settings on the left, appearance on
// the right.
func (a *App) railFooter(c *ui.Context) {
	p := a.palette
	ui.Row(c).Height(bottomBarHeight + 10).PaddingStart(16).PaddingEnd(12).Gap(4).AlignItems(ui.Center).Children(func() {
		// One button: the glyph and the word are the same target, as the Swift
		// footer's settings control is.
		settings := ui.Row(c).Height(26).PaddingStart(6).PaddingEnd(8).Radius(6).Gap(6).AlignItems(ui.Center)
		if settings.Hovered() {
			settings.Background(p.Hover)
		}
		settings.Children(func() {
			ui.Box(c).Width(18).Height(18).Center().Children(func() {
				if svg := Chrome("gear"); svg != nil {
					ui.Icon(c, svg).Size(15, 15).TextColor(p.Muted)
				}
			})
			ui.Text(c, t("设置", "Settings")).FontSize(12).TextColor(p.Muted)
		})
		if settings.Clicked() {
			a.openSettings()
		}
		ui.Spacer(c)
		appearance := "moon"
		if p.Dark {
			appearance = "sun"
		}
		a.chromeButton(c, appearance, 26, t("切换外观", "Switch appearance"), false, func() { a.toggleAppearance() })
	})
	a.projectDialogs(c)
}

// agentColor is the colour an agent's mark wears, from the Swift app's AgentAccent
// table: the brand hues its vendored marks are drawn in, not the chrome's palette.
func agentColor(p Palette, kind agentsession.AgentKind) ui.Color {
	switch strings.ToLower(string(kind)) {
	case "claudecode", "claude":
		return hex(0xD97757)
	case "codex":
		return hex(0x10A37F)
	case "opencode":
		// Near black in the brand art; the dark window needs the light end of it.
		if p.Dark {
			return hex(0xE4E4E7)
		}
		return hex(0x18181B)
	case "deepseek":
		return hex(0x4D6BFE)
	case "omp":
		return hex(0xF59E0B)
	case "pi":
		return hex(0xF09082)
	}
	return p.Muted
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return "?"
}

func relative(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := time.Since(at)
	switch {
	case d < time.Minute:
		return t("刚刚", "just now")
	case d < time.Hour:
		return fmt.Sprintf(t("%d 分钟前", "%d min ago"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(t("%d 小时前", "%d h ago"), int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf(t("%d 天前", "%d d ago"), int(d.Hours()/24))
	}
	return at.Format(t("1月2日", "Jan 2"))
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
		row.Background(p.SelectedRow).Border(1, p.Edge)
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
		if len(a.liveTabs(group.projects)) > 0 {
			runningDot(c, p.Green)
		}
	})
	if len(group.projects) == 1 {
		a.projectRowMenu(row, group.projects[0])
	} else {
		row.PopoverMenu(func(m *ui.Menu) {
			if m.Item(fmt.Sprintf(t("移出列表（%d 个项目）", "Remove from list (%d projects)"), len(group.projects))).Chosen() {
				a.removeGroup(group)
			}
			if m.Item(t("在文件管理器中显示", "Show in file manager")).Chosen() {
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

// groupSessions lists what is running, then the group's sessions, newest first.
func (a *App) groupSessions(c *ui.Context, group railGroup) {
	p := a.palette
	query := a.railQuery()
	var running []*Tab
	if query == "" {
		running = a.liveTabs(group.projects)
		for _, tab := range running {
			a.runningSessionRow(c, tab)
		}
	}
	type entry struct {
		project projects.Project
		session agentsession.AgentSession
	}
	var all []entry
	for _, project := range group.projects {
		for _, session := range a.sessionsOf(project.ID) {
			if query != "" && !sessionTitleMatches(session, query) {
				continue
			}
			all = append(all, entry{project: project, session: session})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].session.LastActiveAt.After(all[j].session.LastActiveAt)
	})
	if query != "" {
		for _, item := range all {
			a.sessionRow(c, item.project, item.session)
		}
		return
	}
	if len(all) == 0 {
		if len(running) == 0 {
			ui.Row(c).Height(emptySessionRowHeight).PaddingStart(sessionIndent + 22).Children(func() {
				ui.Text(c, t("还没有会话记录", "No sessions yet")).FontSize(11).TextColor(p.Faint)
			})
		}
		return
	}
	total := len(all)
	limit := sessionsShown + a.shownOf(group)
	if total > limit {
		all = all[:limit]
	}
	for _, item := range all {
		a.sessionRow(c, item.project, item.session)
	}
	if total > limit {
		a.showMoreRow(c, a.shownKey(group), total-limit)
	}
}

// shownKey is where a group's show-more steps live: a lone project answers to its id.
func (a *App) shownKey(group railGroup) string {
	if len(group.projects) == 1 {
		return group.projects[0].ID
	}
	return group.key
}

func (a *App) shownOf(group railGroup) int {
	return a.railShown[a.shownKey(group)]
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
// dragBand is the empty part of a top bar: pressing it moves the window, and a
// double press does what the system's title bar double click does. Reading a
// click from it would make it a clickable element, and mygo moves the window
// only for elements that are nothing but a drag handle.
func (a *App) dragBand(c *ui.Context) ui.Element {
	return ui.Row(c).Height(topBarHeight).Grow(1).DragWindow()
}

// OpenRailSearchForRender opens the rail's search row, for the headless renderer.
func (a *App) OpenRailSearchForRender() { a.railSearchOpen = true }

// agentSoft is the tint behind an agent's mark: the accent thinned over the card,
// so it reads as a pastel in the light window and a deep tint in the dark one.
func (a *App) agentSoft(kind string) ui.Color {
	if id, ok := strings.CutPrefix(kind, "custom:"); ok {
		if definition, found := a.customAgentFor(id); found {
			return hexaAlpha(definition.accentOf(), 0.16)
		}
	}
	return hexaAlpha(agentColor(a.palette, agentsession.AgentKind(kind)), 0.14)
}

// headerIconSize matches the rail footer's controls (chromeButton at 26pt draws
// 13.5pt), so a header icon carries the same weight as the settings one.

const headerIconSize float32 = 14

// headerButton is a section header's control: a 24pt hit area with a 14pt glyph.
func (a *App) headerButton(c *ui.Context, name, label string, on bool, run func()) ui.Element {
	p := a.palette
	button := ui.Row(c).Width(24).Height(24).Radius(7).Shrink(0).AlignItems(ui.Center).
		Justify(ui.Center).Label(label)
	switch {
	case on:
		button.Background(p.Chip)
	case button.Hovered():
		button.Background(p.Hover)
	}
	colour := p.Label
	if on {
		colour = p.Ink
	}
	button.Children(func() {
		if svg := Chrome(name); svg != nil {
			ui.Icon(c, svg).Size(headerIconSize, headerIconSize).TextColor(colour)
		}
	})
	if button.Clicked() && run != nil {
		run()
	}
	return button
}

// applyProjectSort orders the rail's projects by the chosen key.
func (a *App) applyProjectSort() {
	lastOpened := func(project projects.Project) time.Time {
		if project.LastOpenedAt != nil {
			return *project.LastOpenedAt
		}
		return project.CreatedAt
	}
	live := map[string]int{}
	for _, tab := range a.runs.List() {
		live[tab.ProjectID]++
	}
	sort.SliceStable(a.projectList, func(i, j int) bool {
		left, right := a.projectList[i], a.projectList[j]
		switch a.projectSort {
		case "recent":
			return lastOpened(left).After(lastOpened(right))
		case "active":
			if live[left.ID] != live[right.ID] {
				return live[left.ID] > live[right.ID]
			}
			return strings.ToLower(left.Name) < strings.ToLower(right.Name)
		default:
			return strings.ToLower(left.Name) < strings.ToLower(right.Name)
		}
	})
}

// projectSortOptions are the rail's orders, as the Swift header's menu lists them.
var projectSortOptions = []struct {
	id    string
	label string
}{
	{"name", t("按名称", "By name")},
	{"recent", t("按最近使用", "By recency")},
	{"active", t("按活跃度", "By activity")},
}
