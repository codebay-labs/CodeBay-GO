package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestNavigationHomeAndRail(tst *testing.T) {
	root, project := dockTestRepo(tst)
	a := dockTestApp(tst, project, root)
	mountChannelsDaemon(tst, a, &stubChannelDriver{})
	tst.Cleanup(a.closeChannels)
	a.openHome()
	if a.mode() != workspace.Channels || !a.channels.loaded {
		tst.Fatal("expected channels home")
	}
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	chooseDesktopManagement(tst, tt, t("管理机器与项目", "Manage machines & projects"))
	tt.Frame()
	if a.mode() != workspace.Projects {
		tst.Fatal("project page missing")
	}
	if tt.HasText("进入频道") || tt.HasText("新建频道") {
		tst.Fatal("unexpected channel action")
	}
	a.projectList = nil
	a.activeProject = ""
	a.openHome()
	tt.Frame()
	if a.mode() != workspace.Channels {
		tst.Fatal("expected conversation-first launch")
	}
	if err := tt.Click(t("切换工作模式", "Switch workspace")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("Studio · 编写与审查代码", "Studio · Build & review code")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("打开你的第一个项目", "Open your first project")) {
		tst.Fatal("missing first-run Studio setup")
	}
	if err := tt.Click(t("管理机器与项目", "Manage machines & projects")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("添加机器", "Add machine")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("添加并连接") || !a.uiSt().machineOpen {
		tst.Fatal("missing SSH form")
	}
}

func TestNavigationEditorAgent(tst *testing.T) {
	root, project := dockTestRepo(tst)
	a := dockTestApp(tst, project, root)
	// A machine without gopls (as CI) would otherwise pop the install dialog
	// over the editor; this test pins navigation, not the prompt.
	a.lspInstallPrompted = map[string]bool{"gopls": true}
	a.navigate(workspace.Code)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	id := a.activeTab
	if id == "" {
		tst.Fatal("missing editor session")
	}
	if err := tt.Click(t("历史会话", "Session history")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !a.editorHistory {
		tst.Fatal("history not opened")
	}
	st := &editor.State{Buffer: editor.NewBuffer("one two")}
	st.Select(4, 7)
	file := &readerTab{projectID: project.ID, path: "main.go", state: st, loaded: true}
	a.readerTabs = []*readerTab{file}
	a.activateReaderTab(file)
	a.draft = "existing"
	tt.Key(ui.Cmd, ui.KeyL)
	tt.Frame()
	if a.editorHistory || !strings.Contains(a.draft, "existing\nmain.go\n~~~\ntwo\n~~~") {
		tst.Fatalf("unexpected quote: %q", a.draft)
	}
	if err := tt.Click(t("展开 Agent 到全宽", "Expand Agent to full width")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(paneSlideDuration)
	if a.mode() != workspace.Code || !a.editorExpanded || a.railCollapsed || a.activeTab != id || !tt.HasText(t("资源管理器", "Explorer")) {
		tst.Fatal("expand lost session")
	}
	if err := tt.Click(t("恢复分栏", "Restore split view")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.mode() != workspace.Code || a.editorExpanded || a.railCollapsed || a.activeTab != id || a.readerActive != file {
		tst.Fatal("restore lost editor state")
	}
}

func TestNavigationResumeTopicAndFiles(tst *testing.T) {
	root, project := dockTestRepo(tst)
	a := dockTestApp(tst, project, root)
	h := mountChannelsDaemon(tst, a, &stubChannelDriver{})
	tst.Cleanup(a.closeChannels)
	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "Team"})
	if err != nil {
		tst.Fatal(err)
	}
	topic, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "Review", Kind: channels.TopicFeature})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err = h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "Other", Kind: channels.TopicFeature}); err != nil {
		tst.Fatal(err)
	}
	a.workspaces = map[string]workspace.State{project.ID: {Mode: workspace.Git, ChannelID: ch.ID, TopicID: topic.ID, File: "README.md", Open: []string{"README.md"}}}
	a.openHome()
	h.settle()
	if a.mode() != workspace.Channels || a.channels.activeID != ch.ID || a.channels.activeTopicID != topic.ID {
		tst.Fatal("did not restore channel and topic")
	}
	a.jumpFromChannel(project.ID, workspace.Code)
	dockWait(tst, "saved editor file load", func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		tab := a.findReaderTab(project.ID, "README.md", false)
		return tab != nil && tab.loaded && !tab.loading
	})
	if a.readerActive == nil || a.readerActive.path != "README.md" {
		tst.Fatal("saved editor file not restored")
	}
	a.returnFromAnchor()
	if a.mode() != workspace.Channels || a.channels.activeTopicID != topic.ID {
		tst.Fatal("lost channel context")
	}
	a.editorCollapsed = true
	a.newSession(project, "")
	if a.mode() != workspace.Code || !a.showsAgent() {
		tst.Fatal("session created outside visible editor")
	}
	tab := a.runs.Get(a.activeTab)
	a.agentOpenInspectorFile(tab, "README.md", 2)
	if a.readerActive == nil || a.readerActive.path != "README.md" || a.previewLine != 2 {
		tst.Fatal("file link did not target editor")
	}
	a.quoteEditor(a.readerActive)
	if len(a.draftAttachments) != 1 || a.draftAttachments[0] != filepath.Join(root, "README.md") {
		tst.Fatalf("wrong file reference: %v", a.draftAttachments)
	}
}
