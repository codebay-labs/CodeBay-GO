package app

import (
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
	"strings"
	"testing"
)

func TestEditorAgentTabsAndDrafts(tst *testing.T) {
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.navigate(workspace.Code)
	file := &readerTab{projectID: pr.ID, path: "notes.txt", loaded: true}
	a.readerTabs = []*readerTab{file}
	a.activateReaderTab(file)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	// Studio starts focused on the editor. Open the actual Agent sidebar.
	if a.editorCollapsed {
		if err := tt.Click(t("切换 Agent 侧边栏", "Toggle Agent sidebar")); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	first := a.runs.Get(a.activeTab)
	if first == nil {
		tst.Fatal("Agent sidebar has no draft session")
	}
	a.runs.AddBlank("other", root, "Other project")
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	click(t("解释这段代码", "Explain this code"))
	before := a.draft
	if !strings.Contains(before, "主要职责") || first.IsAgent() {
		tst.Fatalf("unexpected draft: %q", before)
	}
	a.draftAttachments = []string{"main.go"}
	click(t("新建会话", "New session"))
	second := a.runs.Get(a.activeTab)
	tt.Frame()
	if len(a.editorTabs()) != 2 || second == first || a.draft != "" || len(a.draftAttachments) != 0 || tt.HasText("Other project") {
		tst.Fatal("session isolation failed")
	}
	click(first.Title)
	if a.activeTab != first.ID || a.draft != before || len(a.draftAttachments) != 1 {
		tst.Fatalf("lost draft or selection: %q %q", a.activeTab, a.draft)
	}
	click(second.Title)
	click(t("关闭标签", "Close tab"))
	if a.activeTab != first.ID || a.runs.Get(second.ID) != nil || a.draft != before {
		tst.Fatal("close did not restore neighbor")
	}
	for range 5 {
		click(t("新建会话", "New session"))
	}
	tt.Frame()
	last := a.runs.Get(a.activeTab)
	b, ok := tt.Find(last.Title)
	if !ok || b.X+b.W > 1280 || b.X < 900 {
		tst.Fatalf("active tab outside sidebar: %v", b)
	}
}

func TestEditorSessionClosePrompt(tst *testing.T) {
	settingsTestHome(tst)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.navigate(workspace.Code)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	first := a.runs.Get(a.activeTab)
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	background := a.runs.AddBlank(pr.ID, root, "Background fixture")
	tt.Frame()
	if !tt.HasText(background.Title) {
		tst.Fatal("missing background tab")
	}
	a.requestClose(background)
	tt.Frame()
	if tt.HasText(background.Title) || a.activeTab != first.ID {
		tst.Fatal("background close left a stale tab or changed selection")
	}
	a.draft = "unsent"
	click(t("关闭标签", "Close tab"))
	click(t("取消", "Cancel"))
	if a.pendingCloseTab != "" || a.draft != "unsent" {
		tst.Fatal("cancel did not retain draft or clear prompt")
	}
	click(t("关闭标签", "Close tab"))
	click(t("关闭并结束", "Close and End"))
	if a.runs.Get(first.ID) != nil || a.pendingCloseTab != "" {
		tst.Fatal("confirmed tab still open")
	}
}
