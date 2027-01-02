package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// TestSwitchModeKeepsRunningWork proves a mode switch only changes what is
// drawn: the open files are the same tabs afterwards, not reopened buffers.
func TestSwitchModeKeepsRunningWork(t *testing.T) {
	tab := &readerTab{path: "a.go"}
	a := &App{
		activeMode: workspace.Agent,
		modeFace:   [5]int{0, 3, 4, 0},
		readerTabs: []*readerTab{tab},
	}
	a.switchMode(workspace.Code)
	if a.mode() != workspace.Code {
		t.Fatalf("mode = %v, want Code", a.mode())
	}
	if a.dockFace != 3 {
		t.Fatalf("dock face = %d, want the code face 3", a.dockFace)
	}
	if len(a.readerTabs) != 1 || a.readerTabs[0] != tab {
		t.Fatalf("the open file did not survive the switch: %v", a.readerTabs)
	}
	a.switchMode(workspace.Agent)
	if a.dockFace != 0 {
		t.Fatalf("dock face = %d, want the agent face back", a.dockFace)
	}
	if len(a.readerTabs) != 1 || a.readerTabs[0] != tab {
		t.Fatal("the open file did not survive the way back")
	}
}

// TestSwitchProjectRestoresItsOwnWorkspace proves each project keeps its mode
// and its open files, and that neither is rebuilt from disk on the way back.
func TestSwitchProjectRestoresItsOwnWorkspace(t *testing.T) {
	tab := &readerTab{path: "a.go"}
	a := &App{
		activeProject: "p",
		activeMode:    workspace.Agent,
		modeFace:      [5]int{0, 3, 4, 0},
		workspaces:    map[string]workspace.State{},
		readerSets:    map[string]*readerSet{},
		readerTabs:    []*readerTab{tab},
		readerActive:  tab,
	}
	a.switchProject("q")
	if a.activeProject != "q" {
		t.Fatalf("active project = %q, want q", a.activeProject)
	}
	if len(a.readerTabs) != 0 {
		t.Fatalf("the other project still shows these files: %v", a.readerTabs)
	}
	if got := a.workspaces["p"]; got.File != "a.go" || got.Mode != workspace.Agent {
		t.Fatalf("saved workspace = %+v, want a.go in agent mode", got)
	}
	a.switchProject("p")
	if len(a.readerTabs) != 1 || a.readerTabs[0] != tab {
		t.Fatal("switching back did not restore the parked file")
	}
}

// TestSwitchProjectScansOnce proves a selection schedules the project's scan:
// the boot rescan can miss a remote project, and switching to it must recover.
func TestSwitchProjectScansOnce(t *testing.T) {
	a := &App{
		workspaces:  map[string]workspace.State{},
		expanded:    map[string]bool{},
		loading:     map[string]bool{},
		projectList: []projects.Project{{ID: "p1", Name: "P", Path: t.TempDir()}},
	}
	a.switchProject("p1")
	if !a.scanned["p1"] {
		t.Fatal("selecting a project did not schedule its scan")
	}
	a.toggleProject("p1")
	if !a.expanded["p1"] || !a.scanned["p1"] {
		t.Fatal("the rail toggle lost the expand or the scan gate")
	}
}

// TestProjectSwitchDropsAnotherProjectsPatch covers the all-repositories Git
// scope: a patch read from another repository is transient for the project in
// front, and the project it belongs to is the only one that saves it.
func TestProjectSwitchDropsAnotherProjectsPatch(t *testing.T) {
	a := &App{
		workspaces: map[string]workspace.State{},
		projectList: []projects.Project{
			{ID: "p", Name: "P", Path: "/repo/p"},
			{ID: "q", Name: "Q", Path: "/repo/q"},
		},
		diffTitle:   "x.go",
		diffPending: true,
		diffStage: &diffStageContext{project: projects.Project{ID: "q", Path: "/repo/q"},
			change: protocol.GitFileChange{Path: "x.go"}},
	}
	a.captureWorkspace("p")
	if got := a.workspaces["p"].Diff; got != "" {
		t.Fatalf("p saved q's patch: %q", got)
	}
	a.captureWorkspace("q")
	if got := a.workspaces["q"].Diff; got != "x.go" {
		t.Fatalf("q did not save its own patch: %q", got)
	}
	// Restoring a project with no patch drops the one still in front.
	a.restoreWorkspace("p")
	if a.diffTitle != "" || a.diffPending || a.diffStage != nil {
		t.Fatalf("the patch survived the switch: %q pending=%v", a.diffTitle, a.diffPending)
	}
}

func TestRestoreLegacyAgentModeMigratesToCodeAndShowsFiles(tst *testing.T) {
	root, project := dockTestRepo(tst)
	a := dockTestApp(tst, project, root)
	a.panels[project.ID].files = []string{"README.md"}
	a.workspaces = map[string]workspace.State{
		project.ID: {Mode: workspace.Agent},
	}
	a.restoreWorkspace(project.ID)
	if a.mode() != workspace.Code {
		tst.Fatalf("expected legacy workspace.Agent to migrate to Code, got %v", a.mode())
	}
	tt := ui.NewTester(a.drawer, 260, 640)
	tt.Frame()
	if !tt.HasText(t("搜索文件", "Search files")) || !tt.HasText(t("Agent 会话", "Agent sessions")) || !tt.HasText(t("工作台", "Workbench")) {
		tst.Fatalf("legacy Agent must restore into unified Studio with file and session entrances: %v", tt.Texts())
	}
	if a.explorerExpanded || tt.HasText("README.md") || !tt.HasText(t("展开资源管理器或搜索文件", "Expand Explorer or search for files")) {
		tst.Fatalf("explorer must start collapsed in unified Studio: %v", tt.Texts())
	}
	if err := tt.Click(t("资源管理器", "Explorer")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !a.explorerExpanded || !tt.HasText("README.md") || a.mode() != workspace.Code {
		tst.Fatalf("legacy workspace lost functional file explorer: %v", tt.Texts())
	}
}
