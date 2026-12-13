package app

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// The palette's own sizes, in DIPs. theme.go owns the shared tokens; these
// describe one panel only.
const (
	paletteWidth       float32 = 680
	paletteFieldHeight float32 = 52
	paletteListHeight  float32 = 344
	paletteEmptyHeight float32 = 52
	paletteRowHeight   float32 = 34
	// paletteTitleLimit caps a row's title, in runes.
	paletteTitleLimit           = 110
	paletteGroupHeight  float32 = 30
	paletteRadius       float32 = 12
	paletteFooterHeight float32 = 26
)

// What a query keeps per group: enough to fill the panel, few enough to read.
const (
	paletteSessionLimit        = 20
	paletteProjectLimit        = 8
	paletteFileLimit           = 20
	paletteProjectSessionLimit = 3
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
	open          bool
	reveal        bool
	renameID      string
	renameDraft   string
	remoteOpen    bool
	removeID      string
	removeName    string
	addChoiceOpen bool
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
	id  string
	zh  string
	en  string
	run func(a *App)
}

func (command paletteCommand) title() string { return t(command.zh, command.en) }

// matches finds the command by either language's words.
func (command paletteCommand) matches(needle string) bool {
	return strings.Contains(strings.ToLower(command.zh), needle) ||
		strings.Contains(strings.ToLower(command.en), needle)
}

var paletteCommands = []paletteCommand{
	{id: "new-session", zh: "新建会话", en: "New session", run: (*App).paletteNewSession},
	{id: "git-workbench", zh: "打开 Git 工作台", en: "Open Git Workbench", run: (*App).openWorkbench},
	{id: "appearance", zh: "切换外观", en: "Switch appearance", run: (*App).paletteToggleAppearance},
	{id: "settings", zh: "打开设置", en: "Open settings", run: func(a *App) { a.openSettings() }},
	{id: "format", zh: "格式化当前文件", en: "Format current file", run: func(a *App) {
		if a.readerActive == nil {
			a.status = t("先打开一个文件", "Open a file first")
			return
		}
		a.formatPreview()
	}},
	{id: "organize-imports", zh: "整理导入包", en: "Organize imports", run: func(a *App) {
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

// paletteModel builds what the panel draws from the query and the index.
func (a *App) paletteModel() palettePlan {
	st := a.uiSt()
	st.mu.Lock()
	sessions := append([]agentsession.AgentSession(nil), st.sessions...)
	paths := append([]string(nil), st.files...)
	filesProject := st.filesProject
	st.mu.Unlock()
	if strings.TrimSpace(a.paletteQuery) == "" {
		return a.paletteRecentPlan()
	}
	sessions = a.filterNonChannelSessions(sessions, 0)
	plan := assemblePalette(a.paletteQuery, a.projectList, sessions)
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
	return plan
}

// paletteRecentPlan is the empty query's answer: each project's newest sessions,
// read from what the rail already loaded.
func (a *App) paletteRecentPlan() palettePlan {
	plan := palettePlan{}
	for _, project := range a.projectList {
		list := a.sessionsOf(project.ID)
		if len(list) == 0 {
			continue
		}
		hits := make([]paletteHit, 0, paletteProjectSessionLimit)
		for _, session := range list {
			if len(hits) == paletteProjectSessionLimit {
				break
			}
			hits = append(hits, paletteHit{
				kind:    hitSession,
				id:      "s:" + session.StableIdentity(),
				title:   sessionLabel(session),
				detail:  relative(session.LastActiveAt),
				session: session,
			})
		}
		plan.groups = append(plan.groups, paletteGroup{title: project.Name, hits: hits})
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
	a.runPaletteSearch()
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

// paletteOverlay draws the command palette while paletteOpen.
func (a *App) paletteOverlay(c *ui.Context) {
	a.syncPalette()
	if !a.paletteOpen {
		return
	}
	p := a.palette
	plan := a.paletteModel()

	ui.Overlay(c, func() {
		backdrop := ui.Row(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			Background(ui.RGBA(0, 0, 0, 0.26)).Center()
		backdrop.Children(func() {
			panel := ui.Column(c).Width(paletteWidth).Radius(paletteRadius).
				Background(p.Surface).Border(1, p.Edge).Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.28))
			panel.Children(func() {
				a.paletteField(c)
				ui.Box(c).Height(1).Background(p.Separator)
				a.paletteResults(c, plan)
			})
			if panel.PressedOutside() {
				a.closePalette()
			}
		})
	})
}

func (a *App) paletteField(c *ui.Context) {
	ui.Row(c).Height(paletteFieldHeight).Padding(0, 16).Gap(10).AlignItems(ui.Center).Children(func() {
		if svg := Chrome("search"); svg != nil {
			ui.Icon(c, svg).Size(15, 15).TextColor(a.palette.Faint)
		}
		// The field is a line inside the panel, not a box of its own.
		input := ui.TextInput(c, &a.paletteQuery).
			Placeholder(t("搜索会话、项目或命令", "Search sessions, projects or commands")).
			AutoFocus().FillWidth().Border(1, a.palette.Surface)
		input.OnTextKey(func(k ui.TextKey) bool {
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
			a.runPaletteSearch()
		}
		if input.Submitted() {
			a.activatePalette()
		}
		if a.paletteQuery != "" {
			a.chromeButton(c, "x", 22, t("清空搜索", "Clear search"), false, func() {
				a.paletteQuery = ""
				a.paletteIndex = 0
				a.runPaletteSearch()
			})
		}
	})
}

func (a *App) paletteResults(c *ui.Context, plan palettePlan) {
	p := a.palette
	reveal := a.uiSt().takeReveal()

	ui.Scroll(c).Height(paletteListSize(plan)).FillWidth().Padding(6).Gap(1).Children(func() {
		if len(plan.hits) == 0 {
			ui.Text(c, a.paletteEmptyText()).FontSize(12).TextColor(p.Faint).Padding(12, 10)
			return
		}
		index := 0
		for _, group := range plan.groups {
			if len(group.hits) == 0 {
				continue
			}
			ui.Column(c).Height(paletteGroupHeight).PaddingStart(14).PaddingEnd(10).
				Justify(ui.End).Children(func() {
				ui.Text(c, group.title).FontSize(12).TextColor(p.Faint)
			})
			ui.Box(c).Height(4)
			for _, hit := range group.hits {
				a.paletteRow(c, hit, index, reveal)
				index++
			}
		}
	})
}

// paletteListSize is the room the results need: their rows, up to a limit,
// so a short answer does not leave a well of empty space.
func paletteListSize(plan palettePlan) float32 {
	if len(plan.hits) == 0 {
		return paletteEmptyHeight
	}
	// One height while results stream in: a panel that resizes per keystroke
	// reads as a flicker.
	return paletteListHeight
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
	row := ui.Row(c).Key("palette:"+hit.id).Height(paletteRowHeight).
		Padding(0, 10).Gap(8).AlignItems(ui.Center).Radius(rowRadius)
	switch {
	case index == a.paletteIndex:
		row.Background(p.Selection)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		if hit.kind == hitSession {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(agentColor(p, hit.session.Agent))
		}
		ui.Text(c, paletteLine(hit.title)).FontSize(13).TextColor(p.Ink).Grow(1).
			MaxLines(1).Ellipsis("…")
		if hit.detail != "" {
			ui.Text(c, paletteLine(hit.detail)).FontSize(10).TextColor(p.Faint).
				MaxWidth(180).MaxLines(1).Ellipsis("…")
		}
	})
	if index == a.paletteIndex && reveal {
		row.ScrollIntoView()
	}
	if row.Clicked() {
		a.paletteIndex = index
		a.activatePalette()
	}
}

func (a *App) paletteEmptyText() string {
	st := a.uiSt()
	st.mu.Lock()
	searching := st.searching || st.fileSearching
	st.mu.Unlock()
	switch {
	case searching:
		return t("搜索中…", "Searching…")
	case strings.TrimSpace(a.paletteQuery) == "":
		return t("输入以搜索会话和文件。", "Type to search sessions and files.")
	}
	return t("没有匹配的结果。", "No matches.")
}

// takeReveal reports once whether the highlight moved since the last frame.
func (st *uiState) takeReveal() bool {
	reveal := st.reveal
	st.reveal = false
	return reveal
}
