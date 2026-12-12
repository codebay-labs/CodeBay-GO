package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

func TestAgentComposerApprovalQueuePlanAndFindRender(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "deepSeek", "DeepSeek", "重构 ACP")
	tab.agentSession = "s-demo"
	tab.agentStatus = acpservice.StatusNeedsInput
	tab.agentBranch = "feat/acp-ux"
	tab.agentRequestPending = 2
	diffContent, _ := json.Marshal([]map[string]any{{
		"type":    "diff",
		"path":    "/Users/wu/Harbor/main.go",
		"oldText": "fmt.Println(\"old\")\n",
		"newText": "fmt.Println(\"new\")\n",
	}})
	tab.agentRequest = &agentPendingRequest{
		ID: 42,
		Request: acp.PermissionRequest{
			ToolCall: acp.ToolCall{
				ToolCallID: "tc1",
				Title:      "Edit main.go",
				Kind:       "edit",
				Content:    diffContent,
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow", Name: "允许一次", Kind: "allow_once"},
			},
		},
	}
	tab.agentQueue = []acpservice.QueuedPrompt{
		{ID: 1, Text: "顺便补一下单测"},
		{ID: 2, Text: "再核对一下暗色模式", Attachments: []acpservice.Attachment{{Path: "/tmp/a.go", Name: "a.go"}}},
	}
	tab.agentEntries = []acp.Entry{
		{Kind: acp.EntryUser, Text: "帮我重构 ACP", Checkpoint: "deadbeef"},
		{Kind: acp.EntryPlan, Plan: []acp.PlanItem{
			{Content: "设计协议层", Status: "completed"},
			{Content: "实现审批双表面", Status: "in_progress"},
		}},
		{Kind: acp.EntryError, Text: "rate limit exceeded"},
	}
	tab.agentFindOpen = true
	tab.agentFindQuery = "重构"
	state.setActiveRun(tab.ID)

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	for _, want := range []string{
		"feat/acp-ux",
		"需要确认 (1/2)",
		"跟进队列 · 2 条待发送",
		"顺便补一下单测",
		"再核对一下暗色模式",
		"1 附件",
		"立即发送",
		"编辑",
		"取消",
		"全部取消",
		"任务计划 1/2",
		"重试上一轮",
		"查看日志 stderr",
		"1/1",
	} {
		if !tt.HasText(want) {
			t.Errorf("agent view missing %q; texts = %v", want, tt.Texts())
		}
	}

	// Re-editing a queued prompt pulls both its text and attachments back into
	// the composer and drops it from the queue immediately.
	state.agentQueueEdit(tab, tab.agentQueue[1])
	if tab.agentDraft != "再核对一下暗色模式" {
		t.Fatalf("agentDraft = %q, want queued text", tab.agentDraft)
	}
	if len(tab.agentAttachments) != 1 || tab.agentAttachments[0].Path != "/tmp/a.go" {
		t.Fatalf("agentAttachments = %+v, want restored attachment", tab.agentAttachments)
	}
	if len(tab.agentQueue) != 1 || tab.agentQueue[0].ID != 1 {
		t.Fatalf("agentQueue = %+v, want only remaining item #1", tab.agentQueue)
	}
}

func TestResolveAgentCodeLink(t *testing.T) {
	a := &App{}
	tab := &Tab{ProjectID: "p1"}
	dest, ok := a.resolveAgentCodeLink(tab, "internal/login/client.go:42")
	if !ok || dest != "codebay-file://internal/login/client.go#42" {
		t.Fatalf("got (%q, %v)", dest, ok)
	}
	if _, ok := a.resolveAgentCodeLink(tab, "fmt.Println()"); ok {
		t.Fatal("function call must not resolve as file link")
	}
	if _, ok := a.resolveAgentCodeLink(tab, "../etc/passwd"); ok {
		t.Fatal("escaping path must not resolve")
	}
}

func TestAgentSendReviewNotesFormatsAndClears(t *testing.T) {
	dir := t.TempDir()
	oldHome := os.Getenv("HOME")
	t.Setenv("HOME", dir)
	defer os.Setenv("HOME", oldHome)

	diffNotesMu.Lock()
	diffNotesLoaded = true
	diffNotesByPath = map[string][]diffNote{
		"internal/app/agentview.go": {
			{Path: "internal/app/agentview.go", Side: 1, Line: 41, Text: "这里改成虚拟滚动"},
		},
	}
	diffNotesMu.Unlock()

	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "deepSeek", "DeepSeek", "Demo")
	tab.agentSession = "s1"
	tab.agentStatus = acpservice.StatusReady
	state.setActiveRun(tab.ID)

	if ok := state.agentSendReviewNotes("p1", []string{"internal/app/agentview.go"}); !ok {
		t.Fatal("agentSendReviewNotes returned false")
	}
	if !strings.Contains(tab.agentDraft, "internal/app/agentview.go") || !strings.Contains(tab.agentDraft, "L42") || !strings.Contains(tab.agentDraft, "这里改成虚拟滚动") {
		t.Fatalf("draft did not contain formatted note: %q", tab.agentDraft)
	}
	if got := diffNotesFor("internal/app/agentview.go"); len(got) != 0 {
		t.Fatalf("notes not cleared after send: %+v", got)
	}
}

func TestDormantSnapshotRestoreLazySpawn(t *testing.T) {
	dir := t.TempDir()
	oldFile := agentTabsFile
	agentTabsFile = func() string { return filepath.Join(dir, "agent-tabs.json") }
	defer func() { agentTabsFile = oldFile }()

	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	tab := state.runs.OpenAgent(project.ID, root, "deepSeek", "DeepSeek", "旧对话")
	tab.agentSession = "ses_lazy_1"
	tab.agentEntries = []acp.Entry{
		{Kind: acp.EntryUser, Text: "问题一"},
		{Kind: acp.EntryAgent, Text: "回答一"},
	}
	state.persistAgentTabs()

	next := dockTestApp(t, project, root)
	next.restorePersistedAgentTabs()
	restored := next.agentTabForResume("ses_lazy_1")
	if restored == nil {
		t.Fatal("expected dormant restored tab")
	}
	if restored.agentStatus != acpservice.StatusDormant {
		t.Fatalf("status = %q, want %q", restored.agentStatus, acpservice.StatusDormant)
	}
	if len(restored.agentEntries) != 2 || restored.agentEntries[1].Text != "回答一" {
		t.Fatalf("restored snapshot entries = %+v", restored.agentEntries)
	}
}

func TestAgentComposerKeyHistoryRecall(t *testing.T) {
	a := &App{}
	tab := &Tab{
		agentPromptHistory: []string{"first cmd", "second cmd"},
		agentHistoryIdx:    2,
	}
	if !a.agentComposerKey(tab, ui.TextKey{Key: ui.KeyUp}) || tab.agentDraft != "second cmd" {
		t.Fatalf("first up = %q", tab.agentDraft)
	}
	if !a.agentComposerKey(tab, ui.TextKey{Key: ui.KeyUp}) || tab.agentDraft != "first cmd" {
		t.Fatalf("second up = %q", tab.agentDraft)
	}
	if !a.agentComposerKey(tab, ui.TextKey{Key: ui.KeyDown}) || tab.agentDraft != "second cmd" {
		t.Fatalf("first down = %q", tab.agentDraft)
	}
	if !a.agentComposerKey(tab, ui.TextKey{Key: ui.KeyDown}) || tab.agentDraft != "" {
		t.Fatalf("second down = %q", tab.agentDraft)
	}
}

func TestParseToolDiffPatchAndExternalFallback(t *testing.T) {
	extPath := "/private/var/folders/qf/demo/T/opencode/acp-diff-demo.go"

	// Pure deletion diff (+0 -1).
	delPatch := "@@ -8,4 +8,3 @@\n func demo() {\n-\tfmt.Println(\"old\")\n \treturn\n }"
	p := parseToolDiffPatch(extPath, delPatch)
	if p == nil || p.HasNoTextualChanges() || p.AddedLines() != 0 || p.RemovedLines() != 1 {
		t.Fatalf("pure deletion parse failed: %+v", p)
	}

	// Brand-new file diff (+2 -0).
	addPatch := "@@ -1,0 +1,2 @@\n+package main\n+func main() {}"
	p = parseToolDiffPatch(extPath, addPatch)
	if p == nil || p.HasNoTextualChanges() || p.AddedLines() != 2 || p.RemovedLines() != 0 {
		t.Fatalf("new file parse failed: %+v", p)
	}

	// Truncated diff where header declares more lines than emitted.
	truncPatch := "@@ -1,0 +1,250 @@\n+line 1\n+line 2\n… (diff truncated)"
	p = parseToolDiffPatch(extPath, truncPatch)
	if p == nil || p.HasNoTextualChanges() || !p.Truncated || p.AddedLines() != 2 {
		t.Fatalf("truncated diff parse failed: %+v", p)
	}

	// agentToolPatchFor locates the latest inline diff for an external path.
	tab := &Tab{
		agentEntries: []acp.Entry{
			{Kind: acp.EntryTool, Tool: &acp.Tool{
				Diffs: []acp.ToolDiff{{Path: extPath, Added: 2, Removed: 0, Patch: addPatch}},
			}},
			{Kind: acp.EntryTool, Tool: &acp.Tool{
				Diffs: []acp.ToolDiff{{Path: extPath, Added: 0, Removed: 1, Patch: delPatch}},
			}},
		},
	}
	found := agentToolPatchFor(tab, extPath)
	if found == nil || found.RemovedLines() != 1 || found.AddedLines() != 0 {
		t.Fatalf("agentToolPatchFor = %+v, want latest deletion patch", found)
	}

	// External path detection flags paths outside the repository root.
	if _, external := agentRepoRelPath("/Users/wu/VibeCodeProjects/CodeBay-GO", extPath); !external {
		t.Fatalf("expected %s to be flagged external", extPath)
	}
	if rel, external := agentRepoRelPath("/Users/wu/VibeCodeProjects/CodeBay-GO", "/Users/wu/VibeCodeProjects/CodeBay-GO/internal/app/diff.go"); external || rel != "internal/app/diff.go" {
		t.Fatalf("internal path got rel=%q external=%v", rel, external)
	}
}

func TestResolveAgentCodeLinkElidedAndExistence(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "qf", "abc123", "T", "opencode")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(realDir, "acp-diff-demo.go")
	if err := os.WriteFile(realFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	projRoot := t.TempDir()
	project := projects.Project{ID: "p1", Name: "demo", Path: projRoot}
	a := &App{projectList: []projects.Project{project}}
	tab := &Tab{
		ProjectID:     "p1",
		WorkspacePath: projRoot,
		agentEntries: []acp.Entry{
			{Kind: acp.EntryTool, Tool: &acp.Tool{
				Diffs: []acp.ToolDiff{{Path: realFile, Added: 1}},
			}},
		},
	}

	// Elided path matching a touched file expands to the real file path.
	elided := filepath.ToSlash(filepath.Join(dir, "...", "T", "opencode", "acp-diff-demo.go"))
	dest, ok := a.resolveAgentCodeLink(tab, elided)
	want := "codebay-file://" + filepath.ToSlash(realFile)
	if !ok || dest != want {
		t.Fatalf("elided resolve = (%q, %v), want (%q, true)", dest, ok, want)
	}

	// Bare filename matching a touched file expands to the real path + line.
	dest, ok = a.resolveAgentCodeLink(tab, "acp-diff-demo.go:12")
	if !ok || dest != want+"#12" {
		t.Fatalf("bare filename resolve = (%q, %v), want (%q, true)", dest, ok, want+"#12")
	}

	// Unresolvable elided path must NOT become a broken link.
	if dest, ok := a.resolveAgentCodeLink(tab, "/private/var/folders/.../T/opencode/missing.go"); ok {
		t.Fatalf("unresolvable elided path should not link, got %q", dest)
	}

	// Non-existent local file in prose must NOT become a broken link.
	if dest, ok := a.resolveAgentCodeLink(tab, "internal/does/not/exist.go"); ok {
		t.Fatalf("non-existent local path should not link, got %q", dest)
	}
}
