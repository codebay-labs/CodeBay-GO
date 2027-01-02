package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// TestActivityRailTabGroupsAreIsolated proves Agent, Code, and Git each render
// only their own tab strip group and keep background groups intact across mode
// switches.
func TestActivityRailTabGroupsAreIsolated(t *testing.T) {
	root, project := dockTestRepo(t)
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := dockTestApp(t, project, root)

	tab := state.runs.OpenAgent(project.ID, root, "openCode", "OpenCode", "会话 Alpha")
	state.setActiveRun(tab.ID)
	state.openReaderTab(project.ID, "main.go", false)
	state.openWorkbenchTab()

	tt := ui.NewTester(state.View, 1280, 820)

	// 1. Agent mode: only Agent session tab, no Code file or Git workbench chip.
	state.switchMode(workspace.Agent)
	tt.Frame()
	if !tt.HasText("会话 Alpha") {
		t.Fatalf("Agent strip missing session tab; texts = %v", tt.Texts())
	}
	if tt.HasText("main.go") || tt.HasText("工作台标签页") {
		t.Fatalf("Agent strip leaked Code/Git tabs; texts = %v", tt.Texts())
	}

	// 2. Code mode: the editor has a file strip and an Agent sidebar, with Git separate.
	state.switchMode(workspace.Code)
	tt.Frame()
	if !tt.HasText("main.go") || !tt.HasText("关闭文件") {
		t.Fatalf("Code strip missing active file tab or its close control; texts = %v", tt.Texts())
	}
	if !tt.HasText("会话 Alpha") || tt.HasText("工作台标签页") || !tt.HasText("新建会话") || !tt.HasText("展开 Agent 到全宽") {
		t.Fatalf("unexpected editor sidebar or Git controls; texts = %v", tt.Texts())
	}

	// 3. Studio's Git entry shows its own workbench, without a redundant
	// tab strip when no detail tab is open.
	reader, workbench := state.readerActive, state.workbench
	if err := tt.Click("Git"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.mode() != workspace.Git || state.frontKind() != "workbench" ||
		!tt.HasText("变更") || !tt.HasText("提交历史") || !tt.HasText("分支") || tt.HasText("工作台标签页") {
		t.Fatalf("Git workbench missing or redundant tab visible; texts = %v", tt.Texts())
	}
	// main.go is legitimately present in the Git change list/Diff because
	// it is untracked. The active reader tab has a distinct close control;
	// the Git workspace may offer the generic Agent sessions entry but not
	// the actual session tab or its editor controls.
	if tt.HasText("会话 Alpha") || tt.HasText("新建会话") || tt.HasText("关闭文件") {
		t.Fatalf("Git workspace leaked Agent or Code tab controls; texts = %v", tt.Texts())
	}
	// Return through the new Studio navigation. The hidden groups must be
	// the same instances, not recreated or discarded during mode switches.
	if err := tt.Click("工作台"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.mode() != workspace.Code || state.frontKind() != "reader" || state.readerActive != reader || state.workbench != workbench ||
		state.runs.Get(tab.ID) != tab || !tt.HasText("main.go") || !tt.HasText("会话 Alpha") || tt.HasText("工作台标签页") {
		t.Fatalf("Studio return did not preserve the file, Agent, and Git groups; texts = %v", tt.Texts())
	}
}

// TestAgentInspectorFilePreviewExpandAndPromote verifies the full Agent
// Inspector flow: read-only file preview with line jump -> full-width expand &
// Esc collapse -> promote to Code mode with return anchor -> click back to
// restore the original Agent session.
func TestAgentInspectorFilePreviewExpandAndPromote(t *testing.T) {
	root, project := dockTestRepo(t)
	filePath := filepath.Join(root, "demo.go")
	if err := os.WriteFile(filePath, []byte("package demo\n\nfunc Hello() string {\n\treturn \"hi\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := dockTestApp(t, project, root)
	state.activeMode = workspace.Agent
	tab := state.runs.OpenAgent(project.ID, root, "openCode", "OpenCode", "会话 Beta")
	tab.agentSession = "s-beta"
	tab.agentChanges = []acpservice.FileStat{{Path: "README.md", Kind: "modified", Area: "unstaged", Added: 1}}
	state.setActiveRun(tab.ID)

	// Triggering a file link from Agent opens the right-side read-only Inspector
	// without leaving Agent mode.
	state.openAgentCodeLink(tab, "demo.go:3")
	tt := ui.NewTester(state.View, 1280, 820)
	dockWait(t, "inspector file preview loaded", func() bool {
		tt.Frame()
		return !tab.agentPreviewBusy && tab.agentPreviewText.Text != ""
	})
	if state.mode() != workspace.Agent {
		t.Fatalf("opening file link left Agent mode: %v", state.mode())
	}
	if agentInspectorKind(tab) != agentInspectorFile || tab.agentPreviewLine != 3 {
		t.Fatalf("inspector state: kind=%q line=%d", agentInspectorKind(tab), tab.agentPreviewLine)
	}
	if !tt.HasText("只读") || !tt.HasText("在 Code 中编辑 ↗") {
		t.Fatalf("inspector file face missing read-only/promote UI; texts = %v", tt.Texts())
	}

	// Expand to full width overlay and verify Esc collapses back without closing
	// the Agent session.
	tab.agentInspectorExpanded = true
	tt.Frame()
	if !tt.HasText("收起回侧栏") || !tt.HasText("返回「会话 Beta」") {
		t.Fatalf("expanded inspector overlay missing return bar; texts = %v", tt.Texts())
	}
	state.closeFrontTab() // ⌘W collapses expanded overlay first, does not close tab
	tt.Frame()
	if tab.agentInspectorExpanded || state.runs.Get(tab.ID) == nil {
		t.Fatalf("⌘W did not collapse expanded overlay safely: expanded=%v tab=%v", tab.agentInspectorExpanded, state.runs.Get(tab.ID))
	}

	// Promote to Code mode and verify return anchor pill returns straight back
	// to the Agent session.
	state.agentPromoteToCode(tab, tab.agentPreviewPath, tab.agentPreviewLine)
	tt.Frame()
	if state.mode() != workspace.Code || state.frontKind() != "reader" || state.previewPath != "demo.go" {
		t.Fatalf("promote to Code failed: mode=%v front=%q path=%q", state.mode(), state.frontKind(), state.previewPath)
	}
	if !state.returnTo.active || state.returnTo.mode != workspace.Agent || state.returnTo.tabID != tab.ID {
		t.Fatalf("missing Agent return anchor: %+v", state.returnTo)
	}
	if !tt.HasText("返回 Agent") {
		t.Fatalf("Code tab strip missing return pill; texts = %v", tt.Texts())
	}

	state.returnFromAnchor()
	tt.Frame()
	if state.mode() != workspace.Agent || state.activeTab != tab.ID || state.returnTo.active {
		t.Fatalf("returnFromAnchor failed: mode=%v activeTab=%q anchor=%+v", state.mode(), state.activeTab, state.returnTo)
	}
}

// TestCodeDockChangeJumpsToGitWithReturnAnchor verifies clicking a changed file
// in the editor Agent sidebar switches to the Git group with a "返回 Code" pill.
func TestCodeDockChangeJumpsToGitWithReturnAnchor(t *testing.T) {
	root, project := dockTestRepo(t)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := dockTestApp(t, project, root)
	state.switchMode(workspace.Code)
	tab := state.runs.OpenAgent(project.ID, root, "openCode", "OpenCode", "Review")
	state.setActiveRun(tab.ID)
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	state.agentOpenChange(tab, "README.md", "unstaged")
	deadline := time.Now().Add(2 * time.Second)
	for state.diffActive == nil && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
	if state.mode() != workspace.Git || state.frontKind() != "diff" {
		t.Fatalf("Code dock click did not jump to Git diff: mode=%v front=%q", state.mode(), state.frontKind())
	}
	if !state.returnTo.active || state.returnTo.mode != workspace.Code || !tt.HasText("返回 Code") {
		t.Fatalf("Git strip missing return pill to Code: anchor=%+v texts=%v", state.returnTo, tt.Texts())
	}
	state.returnFromAnchor()
	if state.mode() != workspace.Code {
		t.Fatalf("return pill did not restore Code mode: %v", state.mode())
	}
}

// TestAgentInspectorReopensDockAfterManualCollapse proves clicking a changed
// file or file link re-expands the right dock even after the user manually
// collapsed the dock while the inspector was already on a diff or file face.
func TestAgentInspectorReopensDockAfterManualCollapse(t *testing.T) {
	root, project := dockTestRepo(t)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := dockTestApp(t, project, root)
	state.activeMode = workspace.Agent
	state.dockCollapsed = true
	tab := state.runs.OpenAgent(project.ID, root, "openCode", "OpenCode", "会话 Gamma")
	state.setActiveRun(tab.ID)

	// First diff click expands the collapsed dock.
	state.agentOpenSplitDiff(tab, "README.md", "unstaged")
	if state.dockCollapsed {
		t.Fatal("first diff click did not expand the collapsed dock")
	}

	// User manually collapses the right dock while inspector stays in diff mode.
	state.dockCollapsed = true

	// Clicking a diff file again must expand the dock back open.
	state.agentOpenSplitDiff(tab, "README.md", "unstaged")
	if state.dockCollapsed {
		t.Fatal("diff click after manual dock collapse did not reopen the dock")
	}

	// Same contract for opening a file preview in the inspector.
	state.dockCollapsed = true
	state.agentOpenInspectorFile(tab, "README.md", 1)
	if state.dockCollapsed {
		t.Fatal("file click after manual dock collapse did not reopen the dock")
	}
}
