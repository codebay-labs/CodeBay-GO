package app

import (
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestEditorChatLayout(tst *testing.T) {
	settingsTestHome(tst)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.panelsFor(pr.ID).files = []string{"one.txt", "two.txt", "three.txt"}
	for _, name := range a.panelsFor(pr.ID).files {
		if err := os.WriteFile(filepath.Join(root, name), []byte("hello"), 0600); err != nil {
			tst.Fatal(err)
		}
	}
	a.navigate(workspace.Code)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	center := func(label string) ui.Point {
		tst.Helper()
		b, ok := tt.Find(label)
		if !ok {
			tst.Fatalf("missing %s: %v", label, tt.Texts())
		}
		return ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2}
	}
	click := func(label string) {
		tst.Helper()
		tt.ClickAt(center(label))
		tt.Frame()
		tt.Advance(paneSlideDuration)
		tt.Frame()
	}
	title := t("一张白纸，从哪儿下笔？", "A clean slate. Where do we start?")
	if !tt.HasText(title) || tt.HasText(t("展开 Agent 到全宽", "Expand Agent to full width")) {
		tst.Fatal(tt.Texts())
	}
	click(t("资源管理器", "Explorer"))
	id := a.activeTab
	a.draft = "hello"
	tt.Frame()
	tt.Drag(center("three.txt"), center(t("添加附件", "Add attachments")))
	tt.Frame()
	if len(a.draftAttachments) != 1 || a.readerActive != nil {
		tst.Fatalf("drag opened a file or failed to attach: %v %v", a.draftAttachments, a.readerActive)
	}
	click("one.txt")
	if a.readerActive == nil || !a.readerActive.transient || tt.HasText(title) {
		tst.Fatal("single click should preview the file")
	}
	if !a.editorCollapsed {
		tst.Fatal("first open should be focused")
	}
	click(t("切换 Agent 侧边栏", "Toggle Agent sidebar"))
	click("two.txt")
	if len(a.readerTabs) != 1 || a.readerActive.path != "two.txt" {
		tst.Fatal("old preview not replaced")
	}
	tt.ClickCount(center("two.txt"), 2)
	tt.Frame()
	if a.readerActive.transient {
		tst.Fatal("double click did not pin")
	}
	click("one.txt")
	if len(a.readerTabs) != 2 {
		tst.Fatal("pinned file replaced")
	}
	click(t("展开 Agent 到全宽", "Expand Agent to full width"))
	if !a.centerChat() || !tt.HasText(title) || a.draft != "hello" || a.activeTab != id {
		tst.Fatal("focus lost chat")
	}
	click("two.txt")
	if a.centerChat() || a.readerActive.path != "two.txt" {
		tst.Fatal("file did not restore split")
	}
	click(t("关闭文件", "Close file"))
	click(t("关闭文件", "Close file"))
	if !tt.HasText(title) || a.activeTab != id || a.draft != "hello" {
		tst.Fatal("last file did not restore chat")
	}
}

func TestEditorChatPopup(tst *testing.T) {
	settingsTestHome(tst)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.navigate(workspace.Code)
	a.enableAgents([]string{"openCode", "codex", "claude"})
	a.toggleAgent("openCode")
	tab := a.runs.OpenAgent(pr.ID, root, "openCode", "OpenCode", "chat")
	tab.cover = true
	a.setActiveRun(tab.ID)
	tab.agentConfig = []acp.ConfigOption{
		{ID: "model", Category: "model", CurrentValue: "helium", Options: []acp.ConfigValue{{Value: "helium", Name: "Gemini Helium"}, {Value: "hydrogen", Name: "Gemini Hydrogen"}}},
		{ID: "thought_level", Category: "thought_level", CurrentValue: "high", Options: []acp.ConfigValue{{Value: "low", Name: "Low"}, {Value: "medium", Name: "Medium"}, {Value: "high", Name: "High"}, {Value: "extra", Name: "Extra"}}},
		{ID: "mode", Category: "mode", CurrentValue: "ask", Options: []acp.ConfigValue{{Value: "ask", Name: "Ask"}}},
	}
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	for _, name := range []string{"wide", "narrow"} {
		if name == "narrow" {
			file := &readerTab{projectID: pr.ID, path: "notes.txt", loaded: true}
			a.readerTabs = []*readerTab{file}
			a.activateReaderTab(file)
			tt.Frame()
			tt.Advance(paneSlideDuration)
			tt.Frame()
			if err := tt.Click(t("切换 Agent 侧边栏", "Toggle Agent sidebar")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			tt.Advance(paneSlideDuration)
			tt.Frame()
		}
		if err := tt.Click("OpenCode"); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
		model, ok := tt.Find("Gemini Hydrogen")
		copyID, found := tt.Find(t("复制 ID", "Copy ID"))
		history, _ := tt.Find(t("历史会话", "Session history"))
		if !ok || !found || model.X < history.X-12 || copyID.X+copyID.W > 1280 || copyID.X+copyID.W-model.X > 560 {
			tst.Fatalf("%s popup out of bounds: %v %v %v", name, history, model, copyID)
		}
		if !tt.HasText("High") {
			tst.Fatal(tt.Texts())
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if tt.HasText("Gemini Hydrogen") {
			tst.Fatal("Escape did not dismiss model picker")
		}
		if name == "narrow" {
			if err := tt.Click(t("添加文件或图片", "Add files or images")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText(t("让 AI 改写提示词", "Rewrite prompt with AI")) {
				tst.Fatal("missing rewrite action in compact menu")
			}
		}
	}
}

func TestEditorChatPreservesTranscriptAndEdits(tst *testing.T) {
	settingsTestHome(tst)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.navigate(workspace.Code)
	tab := a.runs.OpenAgent(pr.ID, root, "openCode", "OpenCode", "chat")
	tab.agentBranchLoaded = true
	tab.agentEntries = []acp.Entry{{Kind: acp.EntryUser, Text: "original question"}}
	tab.agentDraft = "follow up"
	a.setActiveRun(tab.ID)
	file := &readerTab{projectID: pr.ID, path: "notes.txt", loaded: true, transient: true}
	a.readerTabs = []*readerTab{file}
	a.activateReaderTab(file)
	a.editorCollapsed = false
	editor := a.previewEditor()
	editor.Buffer.Set("unsaved")
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if tab.agentList == nil || tab.agentList.view == nil {
		tst.Fatal("missing transcript")
	}
	list := tab.agentList.view
	width := a.dockWidth
	for _, action := range []string{t("展开 Agent 到全宽", "Expand Agent to full width"), t("恢复分栏", "Restore split view")} {
		if err := tt.Click(action); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
		tt.Advance(paneSlideDuration)
		tt.Frame()
		if tab.agentList.view != list || tab.agentDraft != "follow up" || a.dockWidth != width || a.readerActive != file || editor.Buffer.String() != "unsaved" {
			tst.Fatalf("focus or restore lost workspace state after %q: list preserved=%t draft=%q width=%v want=%v active reader preserved=%t text=%q", action, tab.agentList.view == list, tab.agentDraft, a.dockWidth, width, a.readerActive == file, editor.Buffer.String())
		}
	}
	a.previewExplorerFile(pr.ID, "other.txt", false)
	if file.transient || len(a.readerTabs) != 2 || file.state != editor {
		tst.Fatal("edited preview was replaced")
	}
}

func TestAgentTranscriptKeyDoesNotTickWhenIdle(tst *testing.T) {
	started := time.Unix(100, 0)
	tab := &Tab{agentStatus: acpservice.StatusReady, agentTurnMs: started.UnixMilli(), agentEntries: []acp.Entry{{Kind: acp.EntryUser, Text: "original question"}}}
	before, after := agentTranscriptKeyAt(tab, started.Add(time.Second)), agentTranscriptKeyAt(tab, started.Add(4*time.Second))
	if before != after {
		tst.Fatal("idle transcript key changes with the clock")
	}
	tab.agentStatus = acpservice.StatusRunning
	if agentTranscriptKeyAt(tab, started.Add(time.Second)) == agentTranscriptKeyAt(tab, started.Add(4*time.Second)) {
		tst.Fatal("running transcript did not update elapsed time")
	}
}
