package app

import (
	"context"
	"fmt"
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
	paletteWidth        float32 = 560
	paletteFieldHeight  float32 = 46
	paletteListHeight   float32 = 340
	paletteEmptyHeight  float32 = 52
	paletteRowHeight    float32 = 32
	paletteGroupHeight  float32 = 26
	paletteFooterHeight float32 = 26
)

// What a query keeps per group: enough to fill the panel, few enough to read.
const (
	paletteSessionLimit = 20
	paletteProjectLimit = 8
)

// uiState is what the palette and the project dialogs keep between frames;
// App.paletteState holds one.
type uiState struct {
	// Guarded by mu: filled by the palette's search goroutine.
	mu        sync.Mutex
	gen       int
	sessions  []agentsession.AgentSession
	searching bool

	// Main thread only.
	open        bool
	reveal      bool
	renameID    string
	renameDraft string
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
)

// paletteHit is one row: a session to resume, a project to open, or a
// command to run.
type paletteHit struct {
	kind    paletteHitKind
	id      string
	title   string
	detail  string
	project projects.Project
	session agentsession.AgentSession
	command string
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
	id    string
	title string
	run   func(a *App)
}

var paletteCommands = []paletteCommand{
	{id: "new-session", title: "新建会话", run: (*App).paletteNewSession},
	{id: "appearance", title: "切换外观", run: (*App).paletteToggleAppearance},
	{id: "settings", title: "打开设置", run: func(a *App) { a.settingsOpen = true }},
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
		if needle != "" && !strings.Contains(strings.ToLower(command.title), needle) {
			continue
		}
		commandHits = append(commandHits, paletteHit{
			kind:    hitCommand,
			id:      "c:" + command.id,
			title:   command.title,
			command: command.id,
		})
	}

	plan := palettePlan{groups: []paletteGroup{
		{title: "会话", hits: sessionHits},
		{title: "项目", hits: projectHits},
		{title: "命令", hits: commandHits},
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
	return "（无标题会话）"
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
	st.mu.Unlock()
	return assemblePalette(a.paletteQuery, a.projectList, sessions)
}

// runPaletteSearch asks the index for sessions whose title matches the
// query; an answer that arrives after a newer query is dropped.
func (a *App) runPaletteSearch() {
	st := a.uiSt()
	query := strings.TrimSpace(a.paletteQuery)

	st.mu.Lock()
	st.gen++
	gen := st.gen
	st.sessions = nil
	st.searching = query != ""
	st.mu.Unlock()

	index := a.index
	if query == "" || index == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		found, err := index.Search(ctx, query, nil, paletteSessionLimit*2)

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

// closePalette puts the palette away and forgets the query.
func (a *App) closePalette() {
	a.paletteOpen = false
	a.paletteQuery = ""
	a.paletteIndex = 0

	st := a.uiSt()
	st.mu.Lock()
	st.gen++
	st.sessions = nil
	st.searching = false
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
		a.status = "这个会话的项目已不在列表里"
	case hitProject:
		a.focusProjectLine(hit.project.ID)
	case hitCommand:
		if command, ok := paletteCommandByID(hit.command); ok {
			command.run(a)
		}
	}
}

func (a *App) paletteNewSession() {
	if project, ok := a.project(a.activeProject); ok {
		a.newSession(project, "")
		return
	}
	a.status = "先添加一个项目"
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
			panel := ui.Column(c).Width(paletteWidth).Radius(cardRadius).
				Background(p.Surface).Border(1, p.Edge).Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.28))
			panel.Children(func() {
				a.paletteField(c)
				ui.Box(c).Height(1).Background(p.Separator)
				a.paletteResults(c, plan)
				ui.Box(c).Height(1).Background(p.Separator)
				a.paletteFooter(c, len(plan.hits))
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
		input := ui.TextInput(c, &a.paletteQuery).Placeholder("搜索会话、项目或命令").
			AutoFocus().FillWidth()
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
			a.chromeButton(c, "x", 22, "清空搜索", false, func() {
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
			ui.Text(c, group.title).FontSize(10).LetterSpacing(0.6).TextColor(p.Faint).
				Padding(8, 10, 4, 10)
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
	used := float32(12) // the scroll's padding
	for _, group := range plan.groups {
		if len(group.hits) == 0 {
			continue
		}
		used += paletteGroupHeight + float32(len(group.hits))*paletteRowHeight
	}
	if used > paletteListHeight {
		return paletteListHeight
	}
	return used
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
		ui.Text(c, hit.title).FontSize(13).TextColor(p.Ink).Grow(1).Ellipsis("…")
		if hit.detail != "" {
			ui.Text(c, hit.detail).FontSize(10).TextColor(p.Faint).MaxWidth(180).Ellipsis("…")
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

func (a *App) paletteFooter(c *ui.Context, count int) {
	p := a.palette
	ui.Row(c).Height(paletteFooterHeight).Padding(0, 14).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "↑↓ 选择 · ↵ 打开 · Esc 关闭").FontSize(10).TextColor(p.Faint).Grow(1)
		if count > 0 {
			ui.Text(c, fmt.Sprintf("%d 项", count)).FontSize(10).TextColor(p.Faint)
		}
	})
}

func (a *App) paletteEmptyText() string {
	st := a.uiSt()
	st.mu.Lock()
	searching := st.searching
	st.mu.Unlock()
	switch {
	case searching:
		return "搜索中…"
	case strings.TrimSpace(a.paletteQuery) == "":
		return "没有可打开的项目，先添加一个。"
	}
	return "没有匹配的结果。"
}

// takeReveal reports once whether the highlight moved since the last frame.
func (st *uiState) takeReveal() bool {
	reveal := st.reveal
	st.reveal = false
	return reveal
}
