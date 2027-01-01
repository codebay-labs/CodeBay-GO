package app

import (
	"context"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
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
	settingsValues map[string]any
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
	machineEditHost, machineNameDraft                      string
	machineMeshDraft                                       bool
	meshStates                                             map[string]string
	machineMeshPage                                        bool
	meshTopology                                           *protocol.MeshTopology
	meshTopologyBusy, meshRemoveOpen                       bool
	meshTopologyErr, meshActionErr                         string
	meshActionHost, meshRemoveHost                         string
	meshRequestAt                                          time.Time
	meshRequestEpoch                                       uint64
	machineOpen, machineProject, machineEnabledDraft       bool
	// Project settings dialog: name, SSH destination, path, sharing and custom Git repos.
	settingsID  string
	setName     string
	setHost     string
	setPath     string
	setShared   bool
	setMirror   string
	setGitRepos string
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
		plan = assemblePalette(a.paletteQuery, a.activeProjects(), sessions)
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
				meta:      projectName(a.activeProjects(), filesProject),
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
	for _, project := range a.activeProjects() {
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
		plan.groups = append(plan.groups, paletteGroup{title: t("最近话题", "Recent topics"), hits: hits})
		plan.hits = append(plan.hits, hits...)
	}
	// Projects and commands last, so an empty query still opens something:
	// a recents-only panel is blank until the rail has loaded a project.
	rest := assemblePalette("", a.activeProjects(), nil)
	plan.groups = append(plan.groups, rest.groups...)
	plan.hits = append(plan.hits, rest.hits...)
	return plan
}

// runPaletteSearch asks the index for matching sessions and the open project
// for matching files; an answer that arrives after a newer query is dropped.
func (a *App) runPaletteSearch() {
	st := a.uiSt()
	query := strings.TrimSpace(a.paletteQuery)
	canSearch := a.daemonAvailable()
	project, hasProject := a.project(a.activeProject)
	hasFiles := hasProject && strings.TrimSpace(project.Path) != ""

	st.mu.Lock()
	st.gen++
	gen := st.gen
	// The previous hits stay on screen while the new ones are on their way: a
	// list that empties on every keystroke reads as a flicker.
	st.searching = query != "" && canSearch
	st.fileSearching = query != "" && hasFiles
	if st.fileCancel != nil {
		st.fileCancel()
		st.fileCancel = nil
	}
	st.mu.Unlock()

	if query == "" {
		return
	}

	if canSearch {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			found, err := a.searchSessionsRPC(ctx, query, paletteSessionLimit*4)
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
				if a.win != nil {
					a.post(a.refreshPalette)
				}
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
	a.setPaletteOpen(false)
	if a.terminalFocus.Valid() {
		a.terminalFocus.Focus()
	}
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
	defer a.refreshPalette()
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
		a.refreshPalette()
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
func (a *App) paletteOverlay() {
	visible := bindUI(&a.paletteOpen)
	a.paletteVisible = visible
	ui.OnCleanup(func() {
		if a.paletteVisible == visible {
			a.paletteVisible = nil
		}
	})
	ui.DynamicOn(visible.Get, func(open bool) {
		a.syncPalette()
		if !open {
			return
		}
		revision := ui.NewSignal(0)
		a.paletteRevision = revision
		ui.OnCleanup(func() {
			if a.paletteRevision == revision {
				a.paletteRevision = nil
			}
		})
		a.palettePanel(visible, revision)
	})
}

func (a *App) setPaletteOpen(open bool) {
	a.paletteOpen = open
	if a.paletteVisible != nil {
		a.paletteVisible.Set(open)
	}
}

func (a *App) refreshPalette() {
	if v := a.paletteRevision; v != nil {
		v.Set(v.Peek() + 1)
	}
}

func (a *App) palettePanel(visible *ui.Signal[bool], revision *ui.Signal[int]) {
	p := a.palette
	panelDialog(visible, func(panel ui.Element) {
		panel.Style(s.Width(dialogWidth(paletteWidth, dialogFrame)), s.MaxWidth(s.Percent(100)), s.Padding(0), s.Gap(0), s.Overflow(s.Clip))
		a.paletteHeader()
		ui.DynamicOn(func() [2]int { return [2]int{revision.Get(), a.modelRevision.Get()} }, func([2]int) {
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

			ui.Box().Style(s.Height(1), s.Background(p.Separator))
			a.paletteTabs(counts, st)
			ui.Box().Style(s.Height(1), s.Background(p.Separator))
			a.paletteBody(plan, st)
			ui.Box().Style(s.Height(1), s.Background(p.Separator))
			a.paletteFooter()
		})
	})
}

func (a *App) paletteHeader() {
	p := a.palette
	clear := hexa(0x000000, 0)
	ui.Row().Style(s.Height(paletteHeaderHeight), s.Width(s.Fill), s.Padding(0, 16), s.Gap(10), s.Align(s.Center), s.Background(p.Surface)).Children(func() {
		if svg := Chrome("search"); svg != nil {
			ui.Icon(svg).Style(s.Width(18), s.Height(18), s.TextColor(p.Faint), s.NoShrink(true))
		}
		query := bindUI(&a.paletteQuery)
		input := ui.TextInputBase(query)
		input.
			Placeholder(t("搜索会话、项目、命令或文件...", "Search sessions, projects, commands or files...")).Key("palette-search").
			Style(s.FontSize(15), s.Grow(1), s.MinWidth(0), s.Background(clear), s.BorderWidth(0), s.BorderColor(clear)).AutoFocus()
		ui.Watch(a.paletteRevision.Get, func(_, _ int) {
			if a.paletteRefocus {
				input.Focus()
				a.paletteRefocus = false
			}
		})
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
		input.OnChange(func() {
			a.paletteQuery = query.Get()
			defer a.refreshPalette()
			a.paletteIndex = 0
			a.uiSt().category = ""
			a.runPaletteSearch()
		})
		input.OnSubmit(func() {
			a.activatePalette()
		})
		ui.Show(func() bool { return query.Get() != "" }, func() {
			clr := ui.Row().Key("palette-clear").Style(s.Width(20), s.Height(20), s.Radius(10), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Label(t("清空搜索", "Clear search"))
			clr.Style(s.Background(p.Chip), s.Hover(s.Background(p.Hover)))
			clr.Children(func() {
				if svg := Chrome("x"); svg != nil {
					ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(p.Muted))
				}
			})
			clr.OnClick(func() {
				query.Set("")
				defer a.refreshPalette()
				a.paletteQuery = ""
				a.paletteIndex = 0
				a.uiSt().category = ""
				a.paletteRefocus = true
				a.runPaletteSearch()
			})
		})
		esc := ui.Row().Key("palette-esc").Style(s.Height(20), s.Padding(0, 6), s.Radius(5), s.Background(p.Chip), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(t("关闭弹窗 (Esc)", "Close palette (Esc)"))
		esc.Style(s.Hover(s.Background(p.Hover)))
		esc.Children(func() {
			ui.Text("esc").Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Muted), s.SingleLine(true))
		})
		esc.OnClick(func() {
			a.closePalette()
		})
	})
}

func (a *App) paletteTabs(counts map[string]int, st *uiState) {
	p := a.palette
	ui.Row().Style(s.MinHeight(paletteTabsHeight), s.Width(s.Fill), s.Padding(4, 14), s.Gap(4), s.Align(s.Center), s.Wrap(true), s.Background(p.Raised)).Children(func() {
		for _, cat := range paletteCategories {
			active := st.category == cat.id
			count := counts[cat.id]
			tab, titleColor := panelSegment(p, active, cat.title())
			tab.Key("palette-tab:"+cat.id).Style(s.Height(26), s.Padding(0, 9), s.Gap(5))
			countColor := p.Faint
			if active {
				countColor = p.Muted
			}
			tab.Children(func() {
				ui.Text(cat.title()).Style(s.FontSize(12), s.TextColor(titleColor), s.SingleLine(true))
				ui.Textf("%d", count).Style(s.FontSize(11), s.TextColor(countColor), s.SingleLine(true))
			})
			tab.OnClick(func() {
				if !active {
					st.category = cat.id
					defer a.refreshPalette()
					a.paletteIndex = 0
					st.reveal = false
					a.paletteRefocus = true
				}
			})
		}
		ui.Spacer()
		if strings.TrimSpace(a.paletteQuery) != "" {
			ui.Textf(t("找到 %d 条结果", "%d results"), counts[st.category]).
				Style(s.FontSize(11), s.TextColor(p.Faint), s.NoShrink(true), s.SingleLine(true))
		}
	})
}

func (a *App) paletteBody(plan palettePlan, st *uiState) {
	p := a.palette
	ui.Column().Style(s.Height(dialogHeight(paletteBodyHeight, dialogFrame+paletteHeaderHeight+paletteTabsHeight+paletteFooterHeight+3)), s.Width(s.Fill), s.MinHeight(0), s.Background(p.Surface)).Children(func() {
		ui.ScrollView().TrackScroll(a.scrollState("palette-results:"+st.category)).Key("palette-results:"+st.category).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(6, 8, 8, 8), s.Gap(2)).Children(func() {
			if len(plan.hits) == 0 {
				a.paletteEmpty()
				return
			}
			reveal := st.takeReveal()
			index := 0
			for _, group := range plan.groups {
				if len(group.hits) == 0 {
					continue
				}
				ui.Row().Style(s.Height(paletteGroupHeight), s.Width(s.Fill), s.PaddingStart(10), s.PaddingEnd(10), s.Align(s.Center)).Children(func() {
					ui.Text(group.title).Style(s.FontSize(11), s.TextColor(p.Faint), s.SingleLine(true))
				})
				for _, hit := range group.hits {
					a.paletteRow(hit, index, reveal)
					index++
				}
				ui.Box().Style(s.Height(2))
			}
		})
	})
}

func (a *App) paletteEmpty() {
	p := a.palette
	title, subtitle := a.paletteEmptyCopy()
	icon := "search"
	if a.uiSt().category == paletteCategoryFiles && strings.TrimSpace(a.paletteQuery) == "" {
		icon = "note"
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(300), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Row().Style(s.Width(40), s.Height(40), s.Radius(12), s.Background(p.Chip), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			if svg := Chrome(icon); svg != nil {
				ui.Icon(svg).Style(s.Width(18), s.Height(18), s.TextColor(p.Faint))
			}
		})
		ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(p.Muted), s.SingleLine(true))
		if subtitle != "" {
			ui.Text(subtitle).Style(s.FontSize(11), s.TextColor(p.Faint), s.SingleLine(true))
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

func (a *App) paletteRow(hit paletteHit, index int, reveal bool) {
	p := a.palette
	clear := hexa(0x000000, 0)
	selected := index == a.paletteIndex
	row := ui.Row().Key("palette:"+hit.id).Style(s.Height(paletteRowHeight), s.Width(s.Fill), s.Padding(0, 10), s.Gap(8), s.Align(s.Center), s.Radius(8), s.BorderWidth(1), s.BorderColor(clear))
	switch {
	case selected:
		row.Style(s.Background(p.SelectedRow))
	default:
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	row.Children(func() {
		bar := ui.Box().Style(s.Width(2.5), s.Height(22), s.Radius(2), s.NoShrink(true))
		if selected {
			bar.Style(s.Background(p.Brand))
		}
		a.paletteHitTile(hit, 26)
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
			a.paletteHighlightText(paletteLine(hit.title), 13, p.Ink, 500).
				Style(s.Shrink(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
			if meta := paletteLine(a.paletteInlineMeta(hit)); meta != "" {
				a.paletteHighlightText(meta, 11, p.Faint, 400).
					Style(s.NoShrink(true), s.MaxWidth(220), s.MaxLines(1), s.Ellipsis("…"))
			}
		})
		if selected {
			ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Gap(4), s.Radius(5), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.CardEdge), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text("↵").Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Muted), s.SingleLine(true))
				ui.Text(t("打开", "Open")).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true))
			})
		} else if right := paletteLine(a.paletteRightMeta(hit)); right != "" {
			ui.Text(right).Style(s.FontSize(11), s.TextColor(p.Faint), s.NoShrink(true), s.MaxLines(1))
		}
	})
	if selected && reveal {
		row.ScrollIntoView(ui.ScrollIntoViewOptions{})
	}
	row.OnClick(func() {
		a.paletteIndex = index
		a.activatePalette()
	})
}

func (a *App) paletteHitTile(hit paletteHit, size float32) ui.Element {
	p := a.palette
	tile := ui.Row().Style(s.Width(size), s.Height(size), s.Radius(size*0.27), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Chip))
	icon := ""
	iconColor := p.Muted
	switch hit.kind {
	case hitSession:
		color := agentColor(p, hit.session.Agent)
		tile.Style(s.Background(hexaAlpha(color, 0.14)))
		tile.Children(func() {
			AgentMark(string(hit.session.Agent), size*0.5, color)
		})
		return tile
	case hitProject:
		icon, iconColor = "folder", p.Muted
	case hitCommand:
		icon, iconColor = paletteCommandIcon(p, hit.command), p.Brand
		tile.Style(s.Background(hexaAlpha(p.Brand, 0.12)))
	case hitFile:
		icon, iconColor = "note", p.Amber
		tile.Style(s.Background(hexaAlpha(p.Amber, 0.14)))
	}
	if svg := Chrome(icon); svg != nil {
		tile.Children(func() {
			ui.Icon(svg).Style(s.Width(size*0.5), s.Height(size*0.5), s.TextColor(iconColor))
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
func paletteHighlightSpans(text, query string, color, markColor, markBg s.Color, weight int) []ui.Span {
	if weight == 0 {
		weight = 400
	}
	base := []ui.Span{{Text: text, Style: s.Of(s.TextColor(color), s.FontWeight(s.Weight(weight)))}}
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
				spans = append(spans, ui.Span{Text: string(runes[last:i]), Style: s.Of(s.TextColor(color), s.FontWeight(s.Weight(weight)))})
			}
			spans = append(spans, ui.Span{Text: string(runes[i : i+len(q)]), Style: s.Of(s.TextColor(markColor),
				s.FontWeight(s.Weight(
					weight+100)), s.Background(markBg), s.Radius(3))})
			i += len(q)
			last = i
			continue
		}
		i++
	}
	if last < len(runes) {
		spans = append(spans, ui.Span{Text: string(runes[last:]), Style: s.Of(s.TextColor(color), s.FontWeight(s.Weight(weight)))})
	}
	if len(spans) == 0 {
		return base
	}
	return spans
}

func (a *App) paletteHighlightText(text string, size float32, color s.Color, weight int) ui.Element {
	p := a.palette
	spans := paletteHighlightSpans(text, a.paletteQuery, color, p.Brand, hexaAlpha(p.Brand, 0.14), weight)
	return ui.Spans(spans).Style(s.FontSize(size), s.TextColor(color))
}

// paletteInlineMeta shows the contextual subtitle next to a row title.
func (a *App) paletteInlineMeta(hit paletteHit) string {
	switch hit.kind {
	case hitSession:
		parts := make([]string, 0, 2)
		if name := projectName(a.activeProjects(), hit.session.ProjectID); name != "" {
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

func (a *App) paletteFooter() {
	c := ui.Current()
	p := a.palette
	st := a.uiSt()
	scopeLabel := t("全部项目", "All projects")
	if st.scopeCurrent {
		scopeLabel = t("当前项目", "Current project")
		if pr, ok := a.project(a.activeProject); ok && pr.Name != "" {
			scopeLabel = t("当前项目 · ", "Project · ") + pr.Name
		}
	}
	ui.Row().Style(s.MinHeight(paletteFooterHeight), s.Width(s.Fill), s.Padding(4, 14), s.Gap(12), s.Align(s.Center), s.Wrap(true), s.Background(p.Raised)).Children(func() {
		scope := ui.Row().Key("palette-scope").Style(s.Height(26), s.Padding(0, 7), s.Gap(5), s.Radius(7), s.Align(s.Center)).Label(t("切换检索范围", "Toggle search scope"))
		scope.Style(s.Hover(s.Background(hexaAlpha(p.Ink, 0.05))))
		scope.Children(func() {
			if svg := Chrome("folder"); svg != nil {
				ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted), s.NoShrink(true))
			}
			ui.Text(scopeLabel).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.SingleLine(true))
			if svg := Chrome("chevrons-up-down"); svg != nil {
				ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint), s.NoShrink(true))
			}
		})
		scope.OnClick(func() {
			st.scopeCurrent = !st.scopeCurrent
			defer a.refreshPalette()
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
		})
		ui.Spacer()
		paletteFooterHint(p, "↑↓", t("选择", "Navigate"))
		paletteFooterHint(p, "↵", t("打开", "Open"))
		paletteFooterHint(p, "Tab", t("切换分类", "Categories"))
	})
}

func paletteFooterHint(p Palette, key, label string) {
	ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		paletteKeycap(p, key)
		ui.Text(label).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.SingleLine(true))
	})
}

func paletteKeycap(p Palette, label string) {
	ui.Row().Style(s.Height(20), s.Padding(0, 6), s.Radius(5), s.Background(p.Chip), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(label).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Muted), s.SingleLine(true))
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
