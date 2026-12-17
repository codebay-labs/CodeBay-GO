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
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	first := a.runs.Get(a.activeTab)
	a.runs.AddBlank("other", root, "Other project")
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	click(t("梳理项目结构", "Map the project"))
	before := a.draft
	if !strings.Contains(before, "目录结构") || first.IsAgent() {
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
