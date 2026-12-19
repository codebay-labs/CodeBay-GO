package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

var (
	harborProject = projects.Project{ID: "11111111-1111-1111-1111-111111111111", Name: "Harbor", Path: "/Users/wu/Harbor"}
	notesProject  = projects.Project{ID: "22222222-2222-2222-2222-222222222222", Name: "notes", Path: "/Users/wu/notes"}
	goneProject   = projects.Project{ID: "33333333-3333-3333-3333-333333333333", Name: "gone", Path: "/Users/wu/gone"}
)

// testSessions are what the index answered for a query: already matched by
// title, possibly repeated, and possibly naming a project that is gone.
func testSessions() []agentsession.AgentSession {
	return []agentsession.AgentSession{
		{ID: "s1", Agent: agentsession.ClaudeCode, ProjectID: harborProject.ID, Title: "Fix the palette"},
		{ID: "s2", Agent: agentsession.Codex, ProjectID: notesProject.ID, Title: "Write notes"},
		{ID: "s3", Agent: agentsession.Codex, ProjectID: goneProject.ID, Title: "Orphaned session"},
		{ID: "s1", Agent: agentsession.ClaudeCode, ProjectID: harborProject.ID, Title: "Fix the palette"},
	}
}

// paletteRows labels each hit by the group it shows under, which is what the
// panel draws.
func paletteRows(plan palettePlan) []string {
	out := make([]string, 0, len(plan.hits))
	for _, group := range plan.groups {
		for _, hit := range group.hits {
			out = append(out, group.title+"/"+hit.title)
		}
	}
	return out
}

func TestAssemblePalette(t *testing.T) {
	list := []projects.Project{harborProject, notesProject}
	withDuplicateProject := []projects.Project{harborProject, notesProject, harborProject}

	manyProjects := make([]projects.Project, 0, paletteProjectLimit+2)
	for i := 0; i < paletteProjectLimit+2; i++ {
		manyProjects = append(manyProjects, projects.Project{
			ID:   fmt.Sprintf("project-%d", i),
			Name: fmt.Sprintf("project-%d", i),
			Path: "/tmp/project",
		})
	}

	manySessions := make([]agentsession.AgentSession, 0, paletteSessionLimit+2)
	for i := 0; i < paletteSessionLimit+2; i++ {
		manySessions = append(manySessions, agentsession.AgentSession{
			ID:        fmt.Sprintf("session-%d", i),
			Agent:     agentsession.Codex,
			ProjectID: harborProject.ID,
			Title:     fmt.Sprintf("session %d", i),
		})
	}

	cases := []struct {
		name     string
		query    string
		projects []projects.Project
		sessions []agentsession.AgentSession
		want     []string
	}{
		{
			name:     "empty query lists projects and commands, never sessions",
			projects: list,
			sessions: testSessions(),
			want: []string{
				"项目/Harbor",
				"项目/notes",
				"命令/新建会话",
				"命令/打开 Git 工作台",
				"命令/切换外观",
				"命令/打开设置",
				"命令/格式化当前文件", "命令/整理导入包",
			},
		},
		{
			name:     "a query groups the answered sessions first",
			query:    "palette",
			projects: list,
			sessions: testSessions(),
			want: []string{
				"会话/Fix the palette",
				"会话/Write notes",
			},
		},
		{
			name:     "a repeated session identity shows once",
			query:    "fix",
			projects: list,
			sessions: testSessions(),
			want:     []string{"会话/Fix the palette", "会话/Write notes"},
		},
		{
			name:     "project names match without case",
			query:    "HARBOR",
			projects: list,
			want:     []string{"项目/Harbor"},
		},
		{
			name:     "a repeated project shows once",
			projects: withDuplicateProject,
			want: []string{
				"项目/Harbor",
				"项目/notes",
				"命令/新建会话",
				"命令/打开 Git 工作台",
				"命令/切换外观",
				"命令/打开设置",
				"命令/格式化当前文件", "命令/整理导入包",
			},
		},
		{
			name:     "a session of a project gone from the list is dropped",
			query:    "orphaned",
			projects: list,
			sessions: testSessions(),
			want:     []string{"会话/Fix the palette", "会话/Write notes"},
		},
		{
			name:     "a command matches by its label",
			query:    "设置",
			projects: nil,
			want:     []string{"命令/打开设置"},
		},
		{
			name:     "the project group stops at its limit",
			projects: manyProjects,
			want: append(projectRows(manyProjects[:paletteProjectLimit]),
				"命令/新建会话", "命令/打开 Git 工作台", "命令/切换外观", "命令/打开设置", "命令/格式化当前文件", "命令/整理导入包"),
		},
		{
			// "session" also matches the New Session command by its English
			// label, which is the bilingual search the panel offers.
			name:     "the session group stops at its limit",
			query:    "session",
			projects: list,
			sessions: manySessions,
			want:     append(sessionRows(manySessions[:paletteSessionLimit]), "命令/新建会话"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := assemblePalette(tc.query, tc.projects, tc.sessions)
			if got := paletteRows(plan); !slices.Equal(got, tc.want) {
				t.Fatalf("rows = %q, want %q", got, tc.want)
			}
			// The arrow keys index plan.hits, which must walk the groups in order.
			var flat, grouped []string
			for _, hit := range plan.hits {
				flat = append(flat, hit.id)
			}
			for _, group := range plan.groups {
				for _, hit := range group.hits {
					grouped = append(grouped, hit.id)
				}
			}
			if !slices.Equal(flat, grouped) {
				t.Fatalf("flat hits = %q, grouped = %q", flat, grouped)
			}
		})
	}
}

func projectRows(list []projects.Project) []string {
	out := make([]string, 0, len(list))
	for _, project := range list {
		out = append(out, "项目/"+project.Name)
	}
	return out
}

func sessionRows(list []agentsession.AgentSession) []string {
	out := make([]string, 0, len(list))
	for _, session := range list {
		out = append(out, "会话/"+session.Title)
	}
	return out
}

func TestAssemblePaletteSessionDetail(t *testing.T) {
	plan := assemblePalette("notes", []projects.Project{harborProject, notesProject}, testSessions())
	want := map[string]string{"Fix the palette": "Harbor", "Write notes": "notes"}
	for _, hit := range plan.groups[0].hits {
		if hit.detail != want[hit.title] {
			t.Fatalf("%q names %q, want %q", hit.title, hit.detail, want[hit.title])
		}
	}
}

// TestPaletteKeyboardAndProjectMenu walks the panel the way the user does:
// cmd-k, the arrows, Enter, Escape, and a project row right-click menu.
func TestPaletteKeyboardAndProjectMenu(t *testing.T) {
	harbor := projects.Project{ID: "11111111-1111-1111-1111-111111111111", Name: "Harbor", Path: "/Users/wu/Harbor"}
	notes := projects.Project{ID: "22222222-2222-2222-2222-222222222222", Name: "notes", Path: "/Users/wu/notes"}
	state := &App{
		palette:       Light(),
		projectList:   []projects.Project{harbor, notes},
		activeProject: harbor.ID,
		sessions:      map[string][]agentsession.AgentSession{},
		expanded:      map[string]bool{},
		loading:       map[string]bool{},
		panels:        map[string]*panelData{},
		railWidth:     railWidth,
		appearance:    "system",
		projectsStore: projects.Open(filepath.Join(t.TempDir(), "projects.json")),
	}
	state.runs = NewSessions(state.post, state.terminalOptions)

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyK)
	if !state.paletteOpen {
		t.Fatal("cmd-k did not open the palette")
	}
	if state.paletteQuery != "" {
		t.Fatalf("query = %q, want the panel to start clean", state.paletteQuery)
	}

	tt.Key(0, ui.KeyDown)
	if state.paletteIndex != 1 {
		t.Fatalf("down left the highlight on %d, want 1", state.paletteIndex)
	}
	tt.Key(0, ui.KeyUp)
	if state.paletteIndex != 0 {
		t.Fatalf("up left the highlight on %d, want 0", state.paletteIndex)
	}

	tt.Type("har")
	if state.paletteQuery != "har" {
		t.Fatalf("typed query = %q, want har", state.paletteQuery)
	}
	tt.Key(0, ui.KeyEnter)
	if state.paletteOpen {
		t.Fatal("enter did not close the palette")
	}
	if state.activeProject != harbor.ID || !state.expanded[harbor.ID] {
		t.Fatalf("enter focused %q, expanded=%v; want Harbor opened",
			state.activeProject, state.expanded[harbor.ID])
	}

	tt.Key(ui.Cmd, ui.KeyK)
	if !state.paletteOpen {
		t.Fatal("cmd-k did not reopen the palette")
	}
	tt.Key(0, ui.KeyEscape)
	if state.paletteOpen {
		t.Fatal("escape did not close the palette")
	}

	tt.Key(ui.Cmd, ui.KeyK)
	tt.ClickAt(ui.Point{X: 4, Y: 4})
	if state.paletteOpen {
		t.Fatal("a press on the backdrop did not close the palette")
	}

	// The rail's second row names the project in front; its dropdown is the
	// switcher.
	if err := tt.Click("Harbor"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("notes") {
		t.Fatalf("project dropdown shows %q", tt.Texts())
	}
	if err := tt.Click("notes"); err != nil {
		t.Fatal(err)
	}
	if state.activeProject != notes.ID {
		t.Fatalf("active project = %q, want notes", state.activeProject)
	}
}

func TestPaletteCategoryFilterAndTabSwitch(t *testing.T) {
	list := []projects.Project{harborProject, notesProject}
	base := assemblePalette("", list, nil)
	counts := paletteCategoryCounts(base)
	if counts[paletteCategoryAll] != len(base.hits) {
		t.Fatalf("all count = %d, want %d", counts[paletteCategoryAll], len(base.hits))
	}
	if counts[paletteCategoryProjects] != 2 || counts[paletteCategoryCommands] != len(paletteCommands) {
		t.Fatalf("counts = %v, want 2 projects and %d commands", counts, len(paletteCommands))
	}
	if counts[paletteCategorySessions] != 0 || counts[paletteCategoryFiles] != 0 {
		t.Fatalf("empty query session/file counts = %v, want 0", counts)
	}
	filtered := filterPalettePlan(base, paletteCategoryCommands)
	if len(filtered.groups) != 1 || filtered.groups[0].title != "命令" {
		t.Fatalf("filtered groups = %+v, want only commands", filtered.groups)
	}
	for _, hit := range filtered.hits {
		if hit.kind != hitCommand {
			t.Fatalf("filtered hit %q kind = %v, want command", hit.title, hit.kind)
		}
	}

	harbor := projects.Project{ID: "11111111-1111-1111-1111-111111111111", Name: "Harbor", Path: "/Users/wu/Harbor"}
	notes := projects.Project{ID: "22222222-2222-2222-2222-222222222222", Name: "notes", Path: "/Users/wu/notes"}
	state := &App{
		palette:       Light(),
		projectList:   []projects.Project{harbor, notes},
		sessions:      map[string][]agentsession.AgentSession{},
		expanded:      map[string]bool{},
		loading:       map[string]bool{},
		panels:        map[string]*panelData{},
		railWidth:     railWidth,
		appearance:    "system",
		projectsStore: projects.Open(filepath.Join(t.TempDir(), "projects.json")),
	}
	state.runs = NewSessions(state.post, state.terminalOptions)

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	if !state.paletteOpen {
		t.Fatal("cmd-k did not open the palette")
	}
	for _, want := range []string{"全部", "会话", "项目", "命令", "文件", "全部项目", "新建会话", "打开", "切换分类"} {
		if !tt.HasText(want) {
			t.Fatalf("palette is missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("切换检索范围"); err != nil {
		t.Fatal(err)
	}
	if !state.uiSt().scopeCurrent {
		t.Fatal("scope toggle did not switch to the current project")
	}
	if !tt.HasText("当前项目") {
		t.Fatalf("current-project scope label missing; texts=%q", tt.Texts())
	}
	for _, hit := range state.paletteBasePlan().hits {
		if hit.kind != hitCommand {
			t.Fatalf("current-project scope kept %q (%v), want commands only", hit.title, hit.kind)
		}
	}
	if err := tt.Click("切换检索范围"); err != nil {
		t.Fatal(err)
	}
	if state.uiSt().scopeCurrent {
		t.Fatal("scope toggle did not switch back to all projects")
	}

	tt.Key(0, ui.KeyTab)
	if got := state.uiSt().category; got != paletteCategorySessions {
		t.Fatalf("Tab category = %q, want sessions", got)
	}
	if plan := state.paletteModel(); len(plan.hits) != 0 {
		t.Fatalf("session category hits = %d, want 0", len(plan.hits))
	}
	tt.Key(0, ui.KeyTab)
	if got := state.uiSt().category; got != paletteCategoryProjects {
		t.Fatalf("second Tab category = %q, want projects", got)
	}
	plan := state.paletteModel()
	if len(plan.hits) != 2 {
		t.Fatalf("project category hits = %d, want 2", len(plan.hits))
	}
	for _, hit := range plan.hits {
		if hit.kind != hitProject {
			t.Fatalf("project category hit %q kind = %v", hit.title, hit.kind)
		}
	}

	tt.Key(ui.Shift, ui.KeyTab)
	if got := state.uiSt().category; got != paletteCategorySessions {
		t.Fatalf("Shift-Tab category = %q, want sessions", got)
	}
	tt.Key(ui.Shift, ui.KeyTab)
	if got := state.uiSt().category; got != paletteCategoryAll {
		t.Fatalf("second Shift-Tab category = %q, want all", got)
	}
	tt.Key(0, ui.KeyTab)
	tt.Type("har")
	if state.uiSt().category != paletteCategoryAll {
		t.Fatalf("typing did not reset category to all, got %q", state.uiSt().category)
	}
}

func TestPaletteScopeFilterAndHighlight(t *testing.T) {
	harborID := "11111111-1111-1111-1111-111111111111"
	notesID := "22222222-2222-2222-2222-222222222222"
	plan := palettePlan{groups: []paletteGroup{{
		title: "最近话题",
		hits: []paletteHit{
			{kind: hitSession, id: "s:harbor", title: "Harbor task", session: agentsession.AgentSession{ID: "s:harbor", ProjectID: harborID}},
			{kind: hitSession, id: "s:notes", title: "Notes task", session: agentsession.AgentSession{ID: "s:notes", ProjectID: notesID}},
			{kind: hitProject, id: "p:harbor", title: "Harbor", project: projects.Project{ID: harborID, Name: "Harbor"}},
			{kind: hitProject, id: "p:notes", title: "notes", project: projects.Project{ID: notesID, Name: "notes"}},
			{kind: hitFile, id: "f:harbor", title: "main.go", projectID: harborID},
			{kind: hitFile, id: "f:notes", title: "todo.md", projectID: notesID},
			{kind: hitCommand, id: "c:new", title: "新建会话"},
		},
	}}}
	filtered := filterPaletteScope(plan, harborID)
	want := map[string]bool{"s:harbor": true, "p:harbor": true, "f:harbor": true, "c:new": true}
	if len(filtered.hits) != len(want) {
		t.Fatalf("scoped hits = %d, want %d (%+v)", len(filtered.hits), len(want), filtered.hits)
	}
	for _, hit := range filtered.hits {
		if !want[hit.id] {
			t.Fatalf("scoped plan kept %q, want only the active project and commands", hit.id)
		}
	}

	color := s.RGBA(0, 0, 0, 1)
	mark := s.RGBA(25, 51, 255, 255)
	bg := s.RGBA(0, 0, 0, 25)
	spans := paletteHighlightSpans("Harbor login", "LOG", color, mark, bg, 500)
	var joined string
	matched := false
	for _, span := range spans {
		joined += span.Text
		if span.Text == "log" && s.Resolve(span.Style).Background() == bg {
			matched = true
		}
	}
	if joined != "Harbor login" || !matched {
		t.Fatalf("highlight spans = %+v, joined=%q, want the original text with a marked log", spans, joined)
	}
}
