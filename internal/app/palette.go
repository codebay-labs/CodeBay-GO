package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// The palette's own sizes, in DIPs. theme.go owns the shared tokens; these
// describe one panel only.
const (
	paletteWidth        float32 = 620
	paletteHeaderHeight float32 = 54
	paletteTabsHeight   float32 = 38
	paletteBodyHeight   float32 = 410
	paletteFooterHeight float32 = 40
	paletteRowHeight    float32 = 44
	// paletteTitleLimit caps a row's title, in runes.
	paletteTitleLimit          = 110
	paletteGroupHeight float32 = 28
	paletteRadius      float32 = 16
)

// What a query keeps per group: enough to fill the panel, few enough to read.
const (
	paletteSessionLimit = 20
	paletteProjectLimit = 8
	paletteFileLimit    = 20
	paletteRecentLimit  = 10
)

// uiState is what the palette and the project dialogs keep between frames;
// App.paletteState holds one.
type uiState struct {
	// Guarded by mu: filled by the palette's search goroutine.
	mu            sync.Mutex
	gen           int
	sessions      []agentsession.AgentSession
	files         []string
	filesProject  string
	searching     bool
	fileSearching bool
	fileCancel    context.CancelFunc

	// Main thread only.
	open                                                   bool
	reveal                                                 bool
	category                                               string
	scopeCurrent                                           bool
	renameID                                               string
	renameDraft                                            string
	remoteOpen                                             bool
	removeID                                               string
	removeName                                             string
	addChoiceOpen                                          bool
	projectGuideOpen                                       bool
	machineHost, machineDraft, machineError, machineSearch string
	machineOpen, machineProject                            bool
	// Project settings dialog: name, SSH destination, path and sharing.
	settingsID string
	setName    string
	setHost    string
	setPath    string
	setShared  bool
	setMirror  string
}

// uiSt returns the shared overlay state, creating it on first use.
func (a *App) uiSt() *uiState {
	if st, ok := a.paletteState.(*uiState); ok {
		return st
	}
	st := &uiState{}
	a.paletteState = st
	return st
}

// paletteHitKind is what choosing a row does.
type paletteHitKind int

const (
	hitSession paletteHitKind = iota
	hitProject
	hitCommand
	hitFile
)

// paletteHit is one row: a session, a project, a command, or a file.
type paletteHit struct {
	kind      paletteHitKind
	id        string
	title     string
	detail    string
	meta      string
	project   projects.Project
	session   agentsession.AgentSession
	command   string
	projectID string
	path      string
}

// paletteGroup is one titled block of the result list.
type paletteGroup struct {
	title string
	hits  []paletteHit
}

// palettePlan is the whole answer: the blocks the view draws, and the flat
// order the arrow keys move through.
type palettePlan struct {
	groups []paletteGroup
	hits   []paletteHit
}

// paletteCommand is one fixed action the palette offers.
type paletteCommand struct {
	id     string
	zh     string
	en     string
	descZh string
	descEn string
	icon   string
	run    func(a *App)
}

func (command paletteCommand) title() string { return t(command.zh, command.en) }

func (command paletteCommand) desc() string { return t(command.descZh, command.descEn) }

// matches finds the command by either language's words.
func (command paletteCommand) matches(needle string) bool {
	return strings.Contains(strings.ToLower(command.zh), needle) ||
		strings.Contains(strings.ToLower(command.en), needle)
}

var paletteCommands = []paletteCommand{
	{id: "new-session", zh: "新建会话", en: "New session", descZh: "在当前项目里开启一个新的 Agent 会话。", descEn: "Start a new Agent session in the active project.", icon: "plus", run: (*App).paletteNewSession},
	{id: "git-workbench", zh: "打开 Git 工作台", en: "Open Git Workbench", descZh: "查看变更、提交历史、分支与工作树。", descEn: "Review changes, commits, branches and worktrees.", icon: "git-branch", run: (*App).openWorkbench},
	{id: "appearance", zh: "切换外观", en: "Switch appearance", descZh: "在浅色与深色主题之间切换。", descEn: "Switch between the light and dark themes.", icon: "sun", run: (*App).paletteToggleAppearance},
	{id: "settings", zh: "打开设置", en: "Open settings", descZh: "调整 Agent、编辑器、外观与快捷键。", descEn: "Adjust agents, editor, appearance and shortcuts.", icon: "gear", run: func(a *App) { a.openSettings() }},
	{id: "format", zh: "格式化当前文件", en: "Format current file", descZh: "用当前语言服务格式化打开的文件。", descEn: "Format the open file with its language server.", icon: "code", run: func(a *App) {
		if a.readerActive == nil {
			a.status = t("先打开一个文件", "Open a file first")
			return
		}
		a.formatPreview()
	}},
	{id: "organize-imports", zh: "整理导入包", en: "Organize imports", descZh: "整理当前文件的 import 分组与顺序。", descEn: "Organize imports in the open file.", icon: "stack", run: func(a *App) {
		if a.readerActive == nil {
			a.status = t("先打开一个文件", "Open a file first")
			return
		}
		a.organizeImportsPreview()
	}},
}

func paletteCommandByID(id string) (paletteCommand, bool) {
	for _, command := range paletteCommands {
		if command.id == id {
			return command, true
		}
	}
	return paletteCommand{}, false
}

// assemblePalette answers a query from the project list and the indexed
// sessions. Sessions of projects that are gone, and repeated identities, are
// dropped; projects keep the rail's order.
func assemblePalette(query string, list []projects.Project, sessions []agentsession.AgentSession) palettePlan {
	needle := strings.ToLower(strings.TrimSpace(query))

	known := make(map[string]struct{}, len(list))
	for _, project := range list {
		known[strings.ToUpper(project.ID)] = struct{}{}
	}

	projectHits := make([]paletteHit, 0, len(list))
	seenProject := make(map[string]struct{}, len(list))
	for _, project := range list {
		key := strings.ToUpper(project.ID)
		if _, dup := seenProject[key]; dup {
			continue
		}
		seenProject[key] = struct{}{}
		if needle != "" && !strings.Contains(strings.ToLower(project.Name), needle) {
			continue
		}
		projectHits = append(projectHits, paletteHit{
			kind:    hitProject,
			id:      "p:" + project.ID,
			title:   project.Name,
			detail:  shorten(project.Path),
			meta:    project.Remote,
			project: project,
		})
		if len(projectHits) == paletteProjectLimit {
			break
		}
	}

	sessionHits := make([]paletteHit, 0, paletteSessionLimit)
	// The index answers a query; an empty one lists projects and commands only.
	if needle != "" {
		seenSession := make(map[string]struct{}, len(sessions))
		for _, session := range sessions {
			if _, ok := known[strings.ToUpper(session.ProjectID)]; !ok {
				continue
			}
			key := session.StableIdentity()
			if _, dup := seenSession[key]; dup {
				continue
			}
			seenSession[key] = struct{}{}
			sessionHits = append(sessionHits, paletteHit{
				kind:    hitSession,
				id:      "s:" + key,
				title:   sessionLabel(session),
				detail:  projectName(list, session.ProjectID),
				meta:    relative(session.LastActiveAt),
				session: session,
			})
			if len(sessionHits) == paletteSessionLimit {
				break
			}
		}
	}

	commandHits := make([]paletteHit, 0, len(paletteCommands))
	for _, command := range paletteCommands {
		if needle != "" && !command.matches(needle) {
			continue
		}
		commandHits = append(commandHits, paletteHit{
			kind:    hitCommand,
			id:      "c:" + command.id,
			title:   command.title(),
			detail:  command.desc(),
			command: command.id,
		})
	}

	plan := palettePlan{groups: []paletteGroup{
		{title: t("会话", "Sessions"), hits: sessionHits},
		{title: t("项目", "Projects"), hits: projectHits},
		{title: t("命令", "Commands"), hits: commandHits},
	}}
	for _, group := range plan.groups {
		plan.hits = append(plan.hits, group.hits...)
	}
	return plan
}

func sessionLabel(session agentsession.AgentSession) string {
	if title := strings.TrimSpace(session.Title); title != "" {
		return title
	}
	return t("（无标题会话）", "(untitled session)")
}

func projectName(list []projects.Project, id string) string {
	for _, project := range list {
		if strings.EqualFold(project.ID, id) {
			return project.Name
		}
	}
	return ""
}

// paletteBasePlan builds the ungrouped result set for the current query before
// the category filter is applied.
func (a *App) paletteBasePlan() palettePlan {
	st := a.uiSt()
	st.mu.Lock()
	sessions := append([]agentsession.AgentSession(nil), st.sessions...)
	paths := append([]string(nil), st.files...)
	filesProject := st.filesProject
	st.mu.Unlock()
	var plan palettePlan
	if strings.TrimSpace(a.paletteQuery) == "" {
		plan = a.paletteRecentPlan()
	} else {
		sessions = a.filterNonChannelSessions(sessions, 0)
		plan = assemblePalette(a.paletteQuery, a.projectList, sessions)
		files := paletteGroup{title: t("文件", "Files"), hits: make([]paletteHit, 0, len(paths))}
		for _, path := range paths {
			detail := filepath.Dir(path)
			if detail == "." {
				detail = ""
			}
			files.hits = append(files.hits, paletteHit{
				kind:      hitFile,
				id:        "f:" + path,
				title:     filepath.Base(path),
				detail:    detail,
				meta:      projectName(a.projectList, filesProject),
				projectID: filesProject,
				path:      path,
			})
		}
		groups := make([]paletteGroup, 0, len(plan.groups)+1)
		groups = append(groups, plan.groups[0], files)
		groups = append(groups, plan.groups[1:]...)
		plan.groups = groups
		plan.hits = nil
		for _, group := range groups {
			plan.hits = append(plan.hits, group.hits...)
		}
	}
	if st.scopeCurrent {
		return filterPaletteScope(plan, a.activeProject)
	}
	return plan
}

// filterPaletteScope keeps commands and the active project's rows when the
// footer scope toggle is set to the current project.
func filterPaletteScope(plan palettePlan, activeProjectID string) palettePlan {
	out := palettePlan{}
	for _, group := range plan.groups {
		hits := make([]paletteHit, 0, len(group.hits))
		for _, hit := range group.hits {
			keep := hit.kind == hitCommand
			if !keep && activeProjectID != "" {
				switch hit.kind {
				case hitSession:
					keep = strings.EqualFold(hit.session.ProjectID, activeProjectID)
				case hitProject:
					keep = strings.EqualFold(hit.project.ID, activeProjectID)
				case hitFile:
					keep = strings.EqualFold(hit.projectID, activeProjectID)
				}
			}
			if keep {
				hits = append(hits, hit)
			}
		}
		if len(hits) > 0 {
			out.groups = append(out.groups, paletteGroup{title: group.title, hits: hits})
			out.hits = append(out.hits, hits...)
		}
	}
	return out
}

// paletteModel is the filtered plan the keyboard acts on. The highlighted row
// is clamped whenever the visible category loses entries.
func (a *App) paletteModel() palettePlan {
	st := a.uiSt()
	plan := filterPalettePlan(a.paletteBasePlan(), st.category)
	if len(plan.hits) == 0 {
		a.paletteIndex = 0
	} else if a.paletteIndex < 0 {
		a.paletteIndex = 0
	} else if a.paletteIndex >= len(plan.hits) {
		a.paletteIndex = len(plan.hits) - 1
	}
	return plan
}

// paletteRecentPlan is the empty query's answer: each project's newest sessions,
// read from what the rail already loaded.
func (a *App) paletteRecentPlan() palettePlan {
	plan := palettePlan{}
	type recentEntry struct {
		project projects.Project
		session agentsession.AgentSession
	}
	entries := make([]recentEntry, 0, paletteRecentLimit)
	seen := make(map[string]struct{})
	for _, project := range a.projectList {
		for _, session := range a.sessionsOf(project.ID) {
			key := session.StableIdentity()
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			entries = append(entries, recentEntry{project: project, session: session})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].session.LastActiveAt.After(entries[j].session.LastActiveAt)
	})
	if len(entries) > paletteRecentLimit {
		entries = entries[:paletteRecentLimit]
	}
	if len(entries) > 0 {
		hits := make([]paletteHit, 0, len(entries))
		for _, entry := range entries {
			hits = append(hits, paletteHit{
				kind:    hitSession,
				id:      "s:" + entry.session.StableIdentity(),
				title:   sessionLabel(entry.session),
				detail:  entry.project.Name,
				meta:    relative(entry.session.LastActiveAt),
				session: entry.session,
			})
		}
		plan.groups = append(plan.groups, paletteGroup{title: t("最近会话", "Recent sessions"), hits: hits})
		plan.hits = append(plan.hits, hits...)
	}
	// Projects and commands last, so an empty query still opens something:
	// a recents-only panel is blank until the rail has loaded a project.
	rest := assemblePalette("", a.projectList, nil)
	plan.groups = append(plan.groups, rest.groups...)
	plan.hits = append(plan.hits, rest.hits...)
	return plan
}

// runPaletteSearch asks the index for matching sessions and the open project
// for matching files; an answer that arrives after a newer query is dropped.
func (a *App) runPaletteSearch() {
	st := a.uiSt()
	query := strings.TrimSpace(a.paletteQuery)
	index := a.index
	project, hasProject := a.project(a.activeProject)
	hasFiles := hasProject && strings.TrimSpace(project.Path) != ""

	st.mu.Lock()
	st.gen++
	gen := st.gen
	// The previous hits stay on screen while the new ones are on their way: a
	// list that empties on every keystroke reads as a flicker.
	st.searching = query != "" && index != nil
	st.fileSearching = query != "" && hasFiles
	if st.fileCancel != nil {
		st.fileCancel()
		st.fileCancel = nil
	}
	st.mu.Unlock()

	if query == "" {
		return
	}

	if index != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			found, err := index.Search(ctx, query, nil, paletteSessionLimit*4)
			if err == nil {
				found = a.filterNonChannelSessions(found, paletteSessionLimit*2)
			}

			st.mu.Lock()
			stale := st.gen != gen
			if !stale {
				st.searching = false
				if err == nil {
					st.sessions = found
				} else {
					st.sessions = nil
				}
			}
			st.mu.Unlock()
			if !stale {
				a.post(func() {})
			}
		}()
	}

	if !hasFiles {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	st.mu.Lock()
	st.fileCancel = cancel
	st.mu.Unlock()
	go func() {
		defer cancel()
		if project.Remote != "" {
			if _, err := a.ensureRemoteBackend(project.Remote); err != nil {
				return
			}
		}
		matches, err := a.filesFor(project.ID).Search(ctx, project.Path, query, nil)
		paths := make([]string, 0, paletteFileLimit)
		if err == nil {
			all := append(append([]string(nil), matches.Name...), matches.Content...)
			seen := make(map[string]struct{}, len(all))
			for _, path := range all {
				if _, dup := seen[path]; dup {
					continue
				}
				seen[path] = struct{}{}
				paths = append(paths, path)
				if len(paths) == paletteFileLimit {
					break
				}
			}
		}

		st.mu.Lock()
		stale := st.gen != gen
		if !stale {
			st.fileSearching = false
			st.fileCancel = nil
			st.files = paths
			st.filesProject = project.ID
		}
		st.mu.Unlock()
		if !stale {
			a.post(func() {})
		}
	}()
}

// closePalette puts the palette away and forgets the query.
func (a *App) closePalette() {
	a.paletteOpen = false
	a.paletteQuery = ""
	a.paletteIndex = 0
	// The palette's field held the keyboard: the terminal takes it back, so
	// typing keeps going to the session once the palette is away.
	a.focusedTerm = nil

	st := a.uiSt()
	st.mu.Lock()
	st.gen++
	st.sessions = nil
	st.files = nil
	st.filesProject = ""
	st.searching = false
	st.fileSearching = false
	if st.fileCancel != nil {
		st.fileCancel()
		st.fileCancel = nil
	}
	st.mu.Unlock()
	st.reveal = false
	st.category = ""
	st.scopeCurrent = false
}

// syncPalette notices the window toggling the palette, which it does by
// flipping paletteOpen alone, and starts the new panel clean.
func (a *App) syncPalette() {
	st := a.uiSt()
	if a.paletteOpen == st.open {
		return
	}
	st.open = a.paletteOpen
	if !a.paletteOpen {
		a.closePalette()
		return
	}
	a.paletteQuery = ""
	a.paletteIndex = 0
	st.reveal = false
	st.category = ""
	st.scopeCurrent = false
	a.runPaletteSearch()
}

const (
	paletteCategoryAll      = ""
	paletteCategorySessions = "sessions"
	paletteCategoryProjects = "projects"
	paletteCategoryCommands = "commands"
	paletteCategoryFiles    = "files"
)

type paletteCategory struct {
	id string
	zh string
	en string
}

func (cat paletteCategory) title() string { return t(cat.zh, cat.en) }

var paletteCategories = []paletteCategory{
	{id: paletteCategoryAll, zh: "全部", en: "All"},
	{id: paletteCategorySessions, zh: "会话", en: "Sessions"},
	{id: paletteCategoryProjects, zh: "项目", en: "Projects"},
	{id: paletteCategoryCommands, zh: "命令", en: "Commands"},
	{id: paletteCategoryFiles, zh: "文件", en: "Files"},
}

func paletteHitCategory(kind paletteHitKind) string {
	switch kind {
	case hitSession:
		return paletteCategorySessions
	case hitProject:
		return paletteCategoryProjects
	case hitCommand:
		return paletteCategoryCommands
	case hitFile:
		return paletteCategoryFiles
	}
	return ""
}

func paletteCategoryCounts(plan palettePlan) map[string]int {
	counts := map[string]int{paletteCategoryAll: len(plan.hits)}
	for _, hit := range plan.hits {
		counts[paletteHitCategory(hit.kind)]++
	}
	return counts
}

func filterPalettePlan(plan palettePlan, category string) palettePlan {
	if category == paletteCategoryAll {
		return plan
	}
	out := palettePlan{}
	for _, group := range plan.groups {
		hits := make([]paletteHit, 0, len(group.hits))
		for _, hit := range group.hits {
			if paletteHitCategory(hit.kind) == category {
				hits = append(hits, hit)
			}
		}
		if len(hits) > 0 {
			out.groups = append(out.groups, paletteGroup{title: group.title, hits: hits})
			out.hits = append(out.hits, hits...)
		}
	}
	return out
}

// cyclePaletteCategory moves the filter tabs with Tab / Shift-Tab.
func (a *App) cyclePaletteCategory(delta int) {
	st := a.uiSt()
	current := 0
	for i, cat := range paletteCategories {
		if cat.id == st.category {
			current = i
			break
		}
	}
	next := paletteCategories[(current+delta+len(paletteCategories))%len(paletteCategories)].id
	if next == st.category {
		return
	}
	st.category = next
	a.paletteIndex = 0
	st.reveal = false
}

// movePalette moves the highlight by delta, stopping at both ends.
func (a *App) movePalette(delta int) {
	plan := a.paletteModel()
	if len(plan.hits) == 0 {
		return
	}
	next := a.paletteIndex + delta
	if next < 0 {
		next = 0
	}
	if next > len(plan.hits)-1 {
		next = len(plan.hits) - 1
	}
	if next != a.paletteIndex {
		a.paletteIndex = next
		a.uiSt().reveal = true
	}
}

// activatePalette runs the highlighted row and closes the panel.
func (a *App) activatePalette() {
	plan := a.paletteModel()
	if len(plan.hits) == 0 {
		return
	}
	index := a.paletteIndex
	if index < 0 || index > len(plan.hits)-1 {
		index = 0
	}
	hit := plan.hits[index]
	a.closePalette()

	switch hit.kind {
	case hitSession:
		if project, ok := a.project(hit.session.ProjectID); ok {
			a.openSession(project, hit.session)
			return
		}
		a.status = t("这个会话的项目已不在列表里", "That session's project is no longer listed")
	case hitProject:
		a.focusProjectLine(hit.project.ID)
	case hitCommand:
		if command, ok := paletteCommandByID(hit.command); ok {
			command.run(a)
		}
	case hitFile:
		if hit.projectID != "" {
			a.openPreview(hit.projectID, hit.path)
		}
	}
}

func (a *App) paletteNewSession() {
	if project, ok := a.project(a.activeProject); ok {
		a.newSession(project, "")
		return
	}
	a.status = t("先添加一个项目", "Add a project first")
}

func (a *App) paletteToggleAppearance() {
	if a.palette.Dark {
		a.palette = Light()
		return
	}
	a.palette = Dark()
}

// paletteOverlay draws the single-column command palette: a search header,
// category tabs, the grouped result list, and a scope footer.
func (a *App) paletteOverlay(c *ui.Context) {
	a.syncPalette()
	if !a.paletteOpen {
		return
	}
	p := a.palette
	st := a.uiSt()
	base := a.paletteBasePlan()
	plan := filterPalettePlan(base, st.category)
	if len(plan.hits) == 0 {
		a.paletteIndex = 0
	} else if a.paletteIndex < 0 {
		a.paletteIndex = 0
	} else if a.paletteIndex >= len(plan.hits) {
		a.paletteIndex = len(plan.hits) - 1
	}
	counts := paletteCategoryCounts(base)

	ui.Overlay(c, func() {
		backdrop := ui.Row(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			Background(ui.RGBA(15, 23, 42, 0.24)).AlignItems(ui.Start).Justify(ui.Center).PaddingTop(92)
		backdrop.Children(func() {
			panel := ui.Column(c).Width(paletteWidth).Radius(paletteRadius).
				Background(p.Surface).Border(1, p.Edge).
				Shadow(0, 24, 64, 0, ui.RGBA(15, 23, 42, 0.22)).Clip()
			panel.Children(func() {
				a.paletteHeader(c)
				ui.Box(c).Height(1).Background(p.Separator)
				a.paletteTabs(c, counts, st)
				ui.Box(c).Height(1).Background(p.Separator)
				a.paletteBody(c, plan, st)
				ui.Box(c).Height(1).Background(p.Separator)
				a.paletteFooter(c)
			})
			if panel.PressedOutside() {
				a.closePalette()
			}
		})
	})
}

func (a *App) paletteHeader(c *ui.Context) {
	p := a.palette
	clear := hexa(0x000000, 0)
	ui.Row(c).Height(paletteHeaderHeight).FillWidth().Padding(0, 16).Gap(10).
		AlignItems(ui.Center).Background(p.Surface).Children(func() {
		if svg := Chrome("search"); svg != nil {
			ui.Icon(c, svg).Size(18, 18).TextColor(p.Faint).Shrink(0)
		}
		input := ui.TextInputBase(c.Key("palette-search"), &a.paletteQuery).
			Placeholder(t("搜索会话、项目、命令或文件...", "Search sessions, projects, commands or files...")).
			FontSize(15).Grow(1).MinWidth(0).Background(clear).Border(0, clear).AutoFocus()
		if a.paletteRefocus {
			input.Focus()
			a.paletteRefocus = false
		}
		input.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift) {
				delta := 1
				if k.Mods == ui.Shift {
					delta = -1
				}
				a.cyclePaletteCategory(delta)
				return true
			}
			if k.Mods != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyDown:
				a.movePalette(1)
				return true
			case ui.KeyUp:
				a.movePalette(-1)
				return true
			case ui.KeyEscape:
				a.closePalette()
				return true
			}
			return false
		})
		if input.Changed() {
			a.paletteIndex = 0
			a.uiSt().category = ""
			a.runPaletteSearch()
		}
		if input.Submitted() {
			a.activatePalette()
		}
		if a.paletteQuery != "" {
			clr := ui.Row(c).Key("palette-clear").Width(20).Height(20).Radius(10).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Center).Label(t("清空搜索", "Clear search"))
			if clr.Hovered() {
				clr.Background(p.Hover)
			} else {
				clr.Background(p.Chip)
			}
			clr.Children(func() {
				if svg := Chrome("x"); svg != nil {
					ui.Icon(c, svg).Size(10, 10).TextColor(p.Muted)
				}
			})
			if clr.Clicked() {
				a.paletteQuery = ""
				a.paletteIndex = 0
				a.uiSt().category = ""
				a.paletteRefocus = true
				a.runPaletteSearch()
			}
		}
		esc := ui.Row(c).Key("palette-esc").Height(20).Padding(0, 6).Radius(5).
			Background(p.Chip).Border(1, p.Hairline).AlignItems(ui.Center).Justify(ui.Center).
			Shrink(0).Label(t("关闭弹窗 (Esc)", "Close palette (Esc)"))
		if esc.Hovered() {
			esc.Background(p.Hover)
		}
		esc.Children(func() {
			ui.Text(c, "esc").Font(homeMonoFont).FontSize(10).TextColor(p.Muted).SingleLine()
		})
		if esc.Clicked() {
			a.closePalette()
		}
	})
}

func (a *App) paletteTabs(c *ui.Context, counts map[string]int, st *uiState) {
	p := a.palette
	clear := hexa(0x000000, 0)
	ui.Row(c).Height(paletteTabsHeight).FillWidth().Padding(0, 14).Gap(4).
		AlignItems(ui.Center).Background(p.Raised).Children(func() {
		for _, cat := range paletteCategories {
			active := st.category == cat.id
			count := counts[cat.id]
			tab := ui.Row(c).Key("palette-tab:"+cat.id).Height(26).Padding(0, 9).Gap(5).
				Radius(7).AlignItems(ui.Center).Border(1, clear).Label(cat.title())
			switch {
			case active:
				tab.Background(hexaAlpha(p.Ink, 0.08))
			case tab.Hovered():
				tab.Background(hexaAlpha(p.Ink, 0.04))
			}
			titleColor := p.Muted
			countColor := p.Faint
			if active {
				titleColor = p.Ink
				countColor = p.Muted
			}
			tab.Children(func() {
				ui.Text(c, cat.title()).FontSize(12).TextColor(titleColor).SingleLine()
				ui.Text(c, fmt.Sprintf("%d", count)).FontSize(11).TextColor(countColor).SingleLine()
			})
			if tab.Clicked() && !active {
				st.category = cat.id
				a.paletteIndex = 0
				st.reveal = false
				a.paletteRefocus = true
			}
		}
		ui.Spacer(c)
		if strings.TrimSpace(a.paletteQuery) != "" {
			ui.Text(c, fmt.Sprintf(t("找到 %d 条结果", "%d results"), counts[st.category])).
				FontSize(11).TextColor(p.Faint).Shrink(0).SingleLine()
		}
	})
}

func (a *App) paletteBody(c *ui.Context, plan palettePlan, st *uiState) {
	p := a.palette
	ui.Column(c).Height(paletteBodyHeight).FillWidth().MinHeight(0).Background(p.Surface).Children(func() {
		ui.Scroll(c.Key("palette-results:"+st.category)).Grow(1).MinWidth(0).MinHeight(0).
			Padding(6, 8, 8, 8).Gap(2).Children(func() {
			if len(plan.hits) == 0 {
				a.paletteEmpty(c)
				return
			}
			reveal := st.takeReveal()
			index := 0
			for _, group := range plan.groups {
				if len(group.hits) == 0 {
					continue
				}
				ui.Row(c).Height(paletteGroupHeight).FillWidth().PaddingStart(10).PaddingEnd(10).
					AlignItems(ui.Center).Children(func() {
					ui.Text(c, group.title).FontSize(11).TextColor(p.Faint).SingleLine()
				})
				for _, hit := range group.hits {
					a.paletteRow(c, hit, index, reveal)
					index++
				}
				ui.Box(c).Height(2)
			}
		})
	})
}

func (a *App) paletteEmpty(c *ui.Context) {
	p := a.palette
	title, subtitle := a.paletteEmptyCopy()
	icon := "search"
	if a.uiSt().category == paletteCategoryFiles && strings.TrimSpace(a.paletteQuery) == "" {
		icon = "note"
	}
	ui.Column(c).FillWidth().Height(300).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Row(c).Width(40).Height(40).Radius(12).Background(p.Chip).AlignItems(ui.Center).
			Justify(ui.Center).Children(func() {
			if svg := Chrome(icon); svg != nil {
				ui.Icon(c, svg).Size(18, 18).TextColor(p.Faint)
			}
		})
		ui.Text(c, title).FontSize(12).Bold().TextColor(p.Muted).SingleLine()
		if subtitle != "" {
			ui.Text(c, subtitle).FontSize(11).TextColor(p.Faint).SingleLine()
		}
	})
}

// paletteLine folds a title onto one line: session titles carry newlines and
// command text, which would otherwise run over the rows below.
func paletteLine(text string) string {
	fields := strings.Fields(text)
	line := strings.Join(fields, " ")
	runes := []rune(line)
	if len(runes) > paletteTitleLimit {
		return string(runes[:paletteTitleLimit]) + "…"
	}
	return line
}

func (a *App) paletteRow(c *ui.Context, hit paletteHit, index int, reveal bool) {
	p := a.palette
	clear := hexa(0x000000, 0)
	selected := index == a.paletteIndex
	row := ui.Row(c).Key("palette:"+hit.id).Height(paletteRowHeight).FillWidth().Padding(0, 10).
		Gap(8).AlignItems(ui.Center).Radius(8).Border(1, clear)
	switch {
	case selected:
		row.Background(hexaAlpha(p.Ink, 0.055))
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		bar := ui.Box(c).Width(2.5).Height(22).Radius(2).Shrink(0)
		if selected {
			bar.Background(p.Brand)
		}
		a.paletteHitTile(c, hit, 26)
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			a.paletteHighlightText(c, paletteLine(hit.title), 13, p.Ink, 500).
				Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
			if meta := paletteLine(a.paletteInlineMeta(hit)); meta != "" {
				a.paletteHighlightText(c, meta, 11, p.Faint, 400).
					Shrink(0).MaxWidth(220).MaxLines(1).Ellipsis("…")
			}
		})
		if selected {
			ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(5).Background(p.Surface).
				Border(1, p.CardEdge).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, "↵").Font(homeMonoFont).FontSize(10).TextColor(p.Muted).SingleLine()
				ui.Text(c, t("打开", "Open")).FontSize(11).TextColor(p.Muted).SingleLine()
			})
		} else if right := paletteLine(a.paletteRightMeta(hit)); right != "" {
			ui.Text(c, right).FontSize(11).TextColor(p.Faint).Shrink(0).MaxLines(1)
		}
	})
	if selected && reveal {
		row.ScrollIntoView()
	}
	if row.Clicked() {
		a.paletteIndex = index
		a.activatePalette()
	}
}

func (a *App) paletteHitTile(c *ui.Context, hit paletteHit, size float32) ui.Element {
	p := a.palette
	tile := ui.Row(c).Width(size).Height(size).Radius(size * 0.27).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).Background(p.Chip)
	icon := ""
	iconColor := p.Muted
	switch hit.kind {
	case hitSession:
		color := agentColor(p, hit.session.Agent)
		tile.Background(hexaAlpha(color, 0.14))
		tile.Children(func() {
			AgentMark(c, string(hit.session.Agent), size*0.5, color)
		})
		return tile
	case hitProject:
		icon, iconColor = "folder", p.Muted
	case hitCommand:
		icon, iconColor = paletteCommandIcon(p, hit.command), p.Brand
		tile.Background(hexaAlpha(p.Brand, 0.12))
	case hitFile:
		icon, iconColor = "note", p.Amber
		tile.Background(hexaAlpha(p.Amber, 0.14))
	}
	if svg := Chrome(icon); svg != nil {
		tile.Children(func() {
			ui.Icon(c, svg).Size(size*0.5, size*0.5).TextColor(iconColor)
		})
	}
	return tile
}

func paletteCommandIcon(p Palette, id string) string {
	if id == "appearance" && p.Dark {
		return "moon"
	}
	if command, ok := paletteCommandByID(id); ok && command.icon != "" {
		return command.icon
	}
	return "terminal"
}

// paletteHighlightSpans splits text into normal and matched spans so query
// hits are marked inside row titles and inline metadata.
func paletteHighlightSpans(text, query string, color, markColor, markBg ui.Color, weight int) []ui.Span {
	if weight == 0 {
		weight = 400
	}
	base := []ui.Span{{Text: text, Color: color, Weight: weight}}
	query = strings.TrimSpace(query)
	if query == "" || text == "" {
		return base
	}
	q := []rune(query)
	runes := []rune(text)
	spans := make([]ui.Span, 0, 4)
	last := 0
	for i := 0; i+len(q) <= len(runes); {
		if strings.EqualFold(string(runes[i:i+len(q)]), query) {
			if i > last {
				spans = append(spans, ui.Span{Text: string(runes[last:i]), Color: color, Weight: weight})
			}
			spans = append(spans, ui.Span{Text: string(runes[i : i+len(q)]), Color: markColor,
				Weight: weight + 100, Background: markBg, Radius: 3})
			i += len(q)
			last = i
			continue
		}
		i++
	}
	if last < len(runes) {
		spans = append(spans, ui.Span{Text: string(runes[last:]), Color: color, Weight: weight})
	}
	if len(spans) == 0 {
		return base
	}
	return spans
}

func (a *App) paletteHighlightText(c *ui.Context, text string, size float32, color ui.Color, weight int) ui.Element {
	p := a.palette
	spans := paletteHighlightSpans(text, a.paletteQuery, color, p.Brand, hexaAlpha(p.Brand, 0.14), weight)
	return ui.RichText(c, spans...).FontSize(size).TextColor(color)
}

// paletteInlineMeta shows the contextual subtitle next to a row title.
func (a *App) paletteInlineMeta(hit paletteHit) string {
	switch hit.kind {
	case hitSession:
		parts := make([]string, 0, 2)
		if name := projectName(a.projectList, hit.session.ProjectID); name != "" {
			parts = append(parts, name)
		}
		if agent := strings.TrimSpace(paletteAgentName(hit.session.Agent)); agent != "" {
			parts = append(parts, agent)
		}
		return strings.Join(parts, " · ")
	case hitProject:
		path := shorten(hit.project.Path)
		if hit.project.Remote != "" {
			if path != "" {
				return "SSH · " + hit.project.Remote + " · " + path
			}
			return "SSH · " + hit.project.Remote
		}
		return path
	default:
		return hit.detail
	}
}

func (a *App) paletteRightMeta(hit paletteHit) string {
	if hit.kind == hitProject {
		if sessions := a.sessionsOf(hit.project.ID); len(sessions) > 0 {
			return fmt.Sprintf(t("%d 个活跃会话", "%d active sessions"), len(sessions))
		}
		if hit.project.Remote != "" {
			return "SSH"
		}
		return t("本地", "Local")
	}
	if hit.kind == hitCommand {
		return ""
	}
	return hit.meta
}

func paletteAgentName(kind agentsession.AgentKind) string {
	if agent, err := launch.Builtin(launch.Kind(string(kind))); err == nil && agent.Name != "" {
		return agent.Name
	}
	return string(kind)
}

func (a *App) paletteFooter(c *ui.Context) {
	p := a.palette
	st := a.uiSt()
	scopeLabel := t("全部项目", "All projects")
	if st.scopeCurrent {
		scopeLabel = t("当前项目", "Current project")
		if pr, ok := a.project(a.activeProject); ok && pr.Name != "" {
			scopeLabel = t("当前项目 · ", "Project · ") + pr.Name
		}
	}
	ui.Row(c).Height(paletteFooterHeight).FillWidth().Padding(0, 14).Gap(12).
		AlignItems(ui.Center).Background(p.Raised).Children(func() {
		scope := ui.Row(c).Key("palette-scope").Height(26).Padding(0, 7).Gap(5).Radius(7).
			AlignItems(ui.Center).Label(t("切换检索范围", "Toggle search scope"))
		if scope.Hovered() {
			scope.Background(hexaAlpha(p.Ink, 0.05))
		}
		scope.Children(func() {
			if svg := Chrome("folder"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted).Shrink(0)
			}
			ui.Text(c, scopeLabel).FontSize(11.5).TextColor(p.Muted).SingleLine()
			if svg := Chrome("chevrons-up-down"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint).Shrink(0)
			}
		})
		if scope.Clicked() {
			st.scopeCurrent = !st.scopeCurrent
			a.paletteIndex = 0
			st.reveal = false
			a.paletteRefocus = true
			title := t("检索范围：全部项目", "Scope: all projects")
			if st.scopeCurrent {
				title = t("检索范围：当前项目", "Scope: current project")
				if pr, ok := a.project(a.activeProject); ok && pr.Name != "" {
					title = fmt.Sprintf(t("检索范围：当前项目（%s）", "Scope: current project (%s)"), pr.Name)
				}
			}
			c.AddToast(ui.Toast{ID: "palette-scope", Title: title, Timeout: 2 * time.Second})
		}
		ui.Spacer(c)
		paletteFooterHint(c, p, "↑↓", t("选择", "Navigate"))
		paletteFooterHint(c, p, "↵", t("打开", "Open"))
		paletteFooterHint(c, p, "Tab", t("切换分类", "Categories"))
	})
}

func paletteFooterHint(c *ui.Context, p Palette, key, label string) {
	ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
		paletteKeycap(c, p, key)
		ui.Text(c, label).FontSize(10.5).TextColor(p.Faint).SingleLine()
	})
}

func paletteKeycap(c *ui.Context, p Palette, label string) {
	ui.Row(c).Height(20).Padding(0, 6).Radius(5).Background(p.Chip).Border(1, p.Hairline).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, label).Font(homeMonoFont).FontSize(10).TextColor(p.Muted).SingleLine()
	})
}

func (a *App) paletteSearching() bool {
	st := a.uiSt()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.searching || st.fileSearching
}

func (a *App) paletteEmptyCopy() (string, string) {
	if a.paletteSearching() {
		return t("搜索中…", "Searching…"), ""
	}
	query := strings.TrimSpace(a.paletteQuery)
	if a.uiSt().category == paletteCategoryFiles && query == "" {
		return t("当前项目暂无最近访问的文件", "No recent files in this project"),
			t("输入文件名或路径关键字开始全局检索", "Type a file name or path to search")
	}
	return t("未找到匹配的结果", "No matching results"),
		t("尝试更换关键词，或按 Tab 切换其他分类", "Try another query, or press Tab to switch categories")
}

// takeReveal reports once whether the highlight moved since the last frame.
func (st *uiState) takeReveal() bool {
	reveal := st.reveal
	st.reveal = false
	return reveal
}
