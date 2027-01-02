package app

import (
	"encoding/base64"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func chooseDesktopManagement(tst *testing.T, tt *ui.Tester, label string) {
	tst.Helper()
	if err := tt.Click(t("管理与设置", "Management & settings")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(label); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
}

func TestDesktopStartupModes(tst *testing.T) {
	for _, tc := range []struct {
		value       string
		saved, want workspace.Mode
	}{{"", workspace.Git, workspace.Channels}, {"crew", workspace.Git, workspace.Channels}, {"studio", workspace.Channels, workspace.Code}, {"git", workspace.Channels, workspace.Git}, {"last", workspace.Git, workspace.Git}, {"last", workspace.Agent, workspace.Code}} {
		if got := startupMode(map[string]any{"ui": map[string]any{"startupMode": tc.value}}, tc.saved, true); got != tc.want {
			tst.Fatalf("%s: %v want %v", tc.value, got, tc.want)
		}
	}
}

func TestDesktopStudioProjectPickerKeyboard(tst *testing.T) {
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.projectList = append(a.projectList, projects.Project{ID: "notes", Name: "Notes", Path: tst.TempDir()})
	a.activeMode = workspace.Code
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if a.explorerExpanded {
		tst.Fatal("explorer must initially be collapsed")
	}
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if !a.projectMenuOpen || !tt.HasText("Notes") {
		tst.Fatal("picker did not open", tt.Texts())
	}
	tt.Type("Notes")
	tt.Frame()
	if a.projectMenuQuery != "Notes" {
		tst.Fatalf("query=%q", a.projectMenuQuery)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.projectMenuOpen || a.activeProject != "notes" || a.mode() != workspace.Code {
		tst.Fatal("project did not switch", a.activeProject, a.mode())
	}
}

func TestDesktopCrewStudioVisual(tst *testing.T) {
	a, ch, designer, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	ch.Name = "设计讨论"
	if _, err := h.store.UpdateChannel(ch); err != nil {
		tst.Fatal(err)
	}
	if err := h.store.SetChannelPinned(ch.ID, true); err != nil {
		tst.Fatal(err)
	}
	designer.DisplayName = "设计师"
	designer.Avatar = "portrait:2"
	designer.Remote = ""
	designer.WorkDir = tst.TempDir()
	if _, _, err := h.store.UpdateMember(designer); err != nil {
		tst.Fatal(err)
	}
	mac.DisplayName = "开发助手"
	mac.Avatar = "portrait:1"
	if _, _, err := h.store.UpdateMember(mac); err != nil {
		tst.Fatal(err)
	}
	second, err := h.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "研发小组"})
	if err != nil {
		tst.Fatal(err)
	}
	if err := h.store.SetChannelPinned(second.ID, true); err != nil {
		tst.Fatal(err)
	}
	if _, err := h.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "灵感收集"}); err != nil {
		tst.Fatal(err)
	}
	top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "搜索体验优化", Kind: channels.TopicFeature})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := h.store.CreateTopic(channels.Topic{ChannelID: second.ID, Title: "发布准备"}); err != nil {
		tst.Fatal(err)
	}
	now := time.Now().Add(-3 * time.Minute)
	inputImages := []acp.Image{}
	for i, env := range []string{"CODEBAY_SOFT9_DEMO_A", "CODEBAY_SOFT9_DEMO_B"} {
		data := makeTestPNGBase64(tst, 600, 270, color.RGBA{R: byte(170 + i*20), G: 180, B: 135, A: 255})
		if path := os.Getenv(env); path != "" {
			b, err := os.ReadFile(path)
			if err != nil {
				tst.Fatal(err)
			}
			data = base64.StdEncoding.EncodeToString(b)
		}
		inputImages = append(inputImages, acp.Image{MimeType: "image/png", Data: data})
	}

	u, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Status: channels.MessageDone, Text: "搜索结果为空时，能不能给用户一个下一步？", CreatedAt: now})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err = h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: designer.ID, SenderName: designer.Label(), SenderHandle: designer.Handle, TriggerID: u.ID, Status: channels.MessageDone, Text: "我做了两个版本。A 保留简短提示，B 可以直接修改关键词。", Images: inputImages, CreatedAt: now.Add(time.Minute)}); err != nil {
		tst.Fatal(err)
	}
	if _, err = h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID, SenderName: mac.Label(), SenderHandle: mac.Handle, TriggerID: u.ID, Status: channels.MessageDone, Text: "两个方案都能实现。建议保留输入内容，点击修改时把光标放在末尾。\n\n已核对搜索组件与输入框交互，两个方案都可实施。", CreatedAt: now.Add(2 * time.Minute)}); err != nil {
		tst.Fatal(err)
	}

	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	tt := ui.NewTester(a.View, 1440, 840)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Crew") || !tt.HasText("搜索结果为空时，能不能给用户一个下一步？") || !tt.HasText("搜索体验优化") || !tt.HasText("设计师") {
		tst.Fatal("missing conversation", tt.Texts())
	}
	capture := os.Getenv("CODEBAY_SAGE_CAPTURE")
	write := func(name string) {
		if capture == "" {
			return
		}
		f, err := os.Create(filepath.Join(capture, name+".png"))
		if err != nil {
			tst.Fatal(err)
		}
		defer f.Close()
		if err = png.Encode(f, tt.Image()); err != nil {
			tst.Fatal(err)
		}
	}
	write("crew-light")
	a.appearance = "dark"
	a.palette = Dark()
	tt.SetDark(true)
	a.refreshModel()
	tt.Frame()
	write("crew-dark")
	if err := tt.Hover("两个方案都能实现。建议保留输入内容，点击修改时把光标放在末尾。"); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	tt.Frame()
	tt.Advance(180 * time.Millisecond)
	write("soft9-crew-quote-actions-dark")
	if err := tt.Click(t("切换成员与群聊设置", "Toggle members & settings")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(t("概览", "Overview")) || !tt.HasText("群聊设置") {
		tst.Fatal("missing inspector", tt.Texts())
	}
	// The right pane, main controls and native title band use one baseline.
	search, searchOK := tt.Find(t("搜索当前话题 (⌘F)", "Search in topic (⌘F)"))
	closeDock, closeOK := tt.Find(t("收起右栏", "Collapse the dock"))
	closeLeft, leftOK := tt.Find(t("收起侧边栏", "Hide sidebar"))
	if !searchOK || !closeOK || !leftOK || search.Y != closeDock.Y || search.Y != closeLeft.Y {
		tst.Fatalf("titlebar controls drift: search=%+v dock=%+v left=%+v", search, closeDock, closeLeft)
	}
	if tt.HasText(t("任务记录与用量", "Tasks & usage")) {
		tst.Fatal("misleading topic task usage still present")
	}
	write("soft9-dock-overview-dark")
	if capture != "" {
		a.appearance = "light"
		a.palette = Light()
		tt.SetDark(false)
		a.refreshModel()
		tt.Frame()
		write("soft9-dock-overview-light")
		a.appearance = "dark"
		a.palette = Dark()
		tt.SetDark(true)
		a.refreshModel()
		tt.Frame()
	}
	if err := tt.Click(t("收起右栏", "Collapse the dock")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if err := tt.Click(t("搜索当前话题 (⌘F)", "Search in topic (⌘F)")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Type("搜索")
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("搜索消息") {
		tst.Fatal("search must be modal", tt.Texts())
	}
	write("soft9-search-dark")
	selectCurrentChannelSearchResult(tst, tt, a)
	a.closeChannelFind()
	tt.Frame()
	if err := tt.Click(t("会话操作", "Conversation actions")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(t("本话题活动", "Topic activity")) || !tt.HasText(t("管理所属群聊", "Manage parent group")) || !tt.HasText(t("删除话题", "Delete topic")) || tt.HasText(t("删除群聊…", "Delete group…")) {
		tst.Fatal("incorrect topic-scoped conversation actions", tt.Texts())
	}
	write("soft9-crew-actions-dark")
	a.notifyChannelsUI()
	tt.Frame()
	if !a.desktopActionsOpen || !tt.HasText(t("本话题活动", "Topic activity")) {
		tst.Fatal("stream refresh dismissed conversation actions")
	}
	if err := tt.Click(t("管理所属群聊", "Manage parent group")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.channels.chModalEditID != ch.ID {
		tst.Fatal("group action targets wrong group")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if err := tt.Click(t("收起侧边栏", "Hide sidebar")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if tt.HasText("Crew") || tt.HasText("CodeBay") {
		tst.Fatal("collapsed mode should not show brand or mode", tt.Texts())
	}
	write("soft9-crew-collapsed-dark")
	if err := tt.Click(t("展开侧边栏", "Show sidebar")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	if err := tt.Click(t("切换工作模式", "Switch workspace")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	write("soft9-native-mode-menu")
	if err := tt.Click(t("Studio · 编写与审查代码", "Studio · Build & review code")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Studio") || a.mode() != workspace.Code {
		tst.Fatal("mode not switched", tt.Texts())
	}
	write("studio-dark")
	if err := tt.Click("Git"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.mode() != workspace.Git {
		tst.Fatal("Git mode missing")
	}
	write("git-dark")
	if err := tt.Click(t("切换工作模式", "Switch workspace")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("Crew · 消息与协作", "Crew · Messages & collaboration")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.mode() != workspace.Channels || a.channels.activeTopicID != top.ID {
		tst.Fatal("lost conversation on mode switch")
	}
}

func TestDesktopNotificationsCompactAndFull(tst *testing.T) {
	a := homeTestApp(tst)
	a.recordBgEvent(bgEventError, "Mesh", "History sync interrupted", "Try again when the node is available.")
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if err := tt.Click(t("通知中心", "Notifications")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("History sync interrupted") || !a.bgTaskState().sidebarNotifications {
		tst.Fatal("compact notification missing", tt.Texts())
	}
	if err := tt.Click(t("查看全部日志", "View all logs")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	settingsTT := settingsTaskDestination(tst, a, "logs")
	if a.bgTaskState().sidebarNotifications || a.bgTaskState().open || !settingsTT.HasText("History sync interrupted") {
		tst.Fatal("full Settings log missing", settingsTT.Texts())
	}
}

func TestDesktopStudioEditorAndGitVisual(tst *testing.T) {
	root, pr := dockTestRepo(tst)
	pr.Name = "my-app"
	path := filepath.Join(root, "search.ts")
	before := `export type SearchResult = {
  id: string;
  title: string;
  description?: string;
  url: string;
};

const API_BASE = '/api/search';

export async function search(
  query: string,
  limit = 20,
): Promise<SearchResult[]> {
  const term = query;
  const params = new URLSearchParams({
    q: term,
    limit: String(limit),
  });

  const response = await fetch(API_BASE + '?' + params);
  return response.json();
}
`
	after := strings.Replace(before, "const term = query;", "const term = query.trim();\n  if (!term) return [];", 1)
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		tst.Fatal(err)
	}
	dockGit(tst, root, "add", "search.ts")
	dockGit(tst, root, "commit", "-m", "Implement initial search")
	if err := os.WriteFile(path, []byte(after), 0o644); err != nil {
		tst.Fatal(err)
	}
	a := dockTestApp(tst, pr, root)
	a.activeMode = workspace.Code
	a.appearance = "dark"
	a.palette = Dark()
	a.systemDark = true
	a.panels[pr.ID].files = []string{"README.md", "search.ts"}
	a.lspInstallPrompted = map[string]bool{"typescript-language-server": true}
	tt := ui.NewTester(a.View, 1440, 840)
	tt.SetDark(true)
	tt.Frame()
	a.openReaderTab(pr.ID, "search.ts", false)
	dockWait(tst, "reader opened", func() bool { tt.Frame(); return a.readerActive != nil && a.readerActive.loaded })
	if !tt.HasText("search.ts") {
		tst.Fatal("reader file missing", tt.Texts())
	}
	write := func(name string) {
		if capture := os.Getenv("CODEBAY_SAGE_CAPTURE"); capture != "" {
			f, err := os.Create(filepath.Join(capture, name+".png"))
			if err != nil {
				tst.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				tst.Fatal(err)
			}
		}
	}
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !a.editorCollapsed {
		tst.Fatal("first file should open in focused editor")
	}
	write("studio-editor-dark")
	if err := tt.Click(t("资源管理器", "Explorer")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !a.explorerExpanded {
		tst.Fatal("explorer did not open")
	}
	write("studio-explorer-dark")
	if err := tt.Click(t("文件选项", "File options")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	write("soft9-file-options-dark")
	if err := tt.Click(t("工作树管理", "Worktree management")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !a.studioWorktreesOpen {
		tst.Fatal("worktree settings did not open")
	}
	write("soft9-worktree-dark")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if err := tt.Click(t("文件操作", "File actions")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	write("soft9-file-actions-dark")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if !a.projectMenuOpen {
		tst.Fatal("project picker did not open")
	}
	write("studio-picker-dark")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("Diff"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	dockWait(tst, "editor file diff opened", func() bool {
		tt.Frame()
		return a.mode() == workspace.Git && a.diff != nil && !a.diffPending && a.diffTitle == "search.ts"
	})
	dockWait(tst, "Git changes loaded", func() bool {
		tt.Frame()
		return a.workbench != nil && a.workbench.loaded && len(a.wbWorkingDiffChain()) > 0
	})
	chain := a.wbWorkingDiffChain()
	a.openWBPreviewDiff(chain[0].project, chain[0].change)
	dockWait(tst, "working diff loaded", func() bool { tt.Frame(); return a.diff != nil && !a.diffPending })
	if a.diff.AddedLines() == 0 || a.diff.RemovedLines() == 0 {
		tst.Fatal("diff did not contain actual edits")
	}
	write("studio-git-diff-dark")
	if err := tt.Click(t("仓库操作", "Repository actions")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	write("soft9-git-actions-dark")
	if !tt.HasText(t("抓取", "Fetch")) {
		tst.Fatal("Git actions missing")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	if err := tt.Click(t("核对提交", "Review commit")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !a.workbench.commitReviewOpen || !tt.HasText(t("提交并推送…", "Commit & Push…")) {
		tst.Fatal("commit review lost real operations", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	// Reopening the editor keeps the same file and its current contents.
	if err := tt.Click(t("工作台", "Workbench")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.mode() != workspace.Code || a.readerActive == nil || a.readerActive.path != "search.ts" {
		tst.Fatal("editor state lost")
	}
}

func TestDesktopSidebarCollapseUsesTitlebarOnly(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	a.activeMode = workspace.Channels
	a.dockCollapsed = true
	tt := ui.NewTester(a.View, 1440, 840)
	tt.Frame()
	if err := tt.Click(t("收起侧边栏", "Hide sidebar")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !a.railCollapsed {
		tst.Fatal("drawer not collapsed")
	}
	reveal, ok := tt.Find(t("展开侧边栏", "Show sidebar"))
	if !ok || reveal.X < 60 || reveal.X > 110 || reveal.Y > 35 {
		tst.Fatal("missing titlebar reveal next to window buttons", reveal)
	}
	if _, exists := tt.Find(t("Crew · 消息", "Crew · Messages")); exists {
		tst.Fatal("legacy activity rail remains visible")
	}
	if _, exists := tt.Find(t("搜索会话", "Search chats")); exists {
		tst.Fatal("collapsed sidebar still mounted")
	}
	for _, width := range []float32{1024, 760, 1440} {
		tt.Resize(width, 840)
		tt.Frame()
		r, ok := tt.Find(t("展开侧边栏", "Show sidebar"))
		if !ok || r.X != reveal.X || r.Y != reveal.Y || tt.HasText("Crew") || tt.HasText("CodeBay") {
			tst.Fatal("collapsed titlebar shifted or mode visible", width, r)
		}
	}
	if err := tt.Click(t("展开侧边栏", "Show sidebar")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.railCollapsed {
		tst.Fatal("titlebar reveal failed")
	}
}

func TestDesktopFileTypesAndScope(tst *testing.T) {
	root, pr := dockTestRepo(tst)
	for _, f := range []struct{ path, body string }{
		{"docs/guide.md", "# 使用说明\n\n代码与协作。\n\n| 名称 | 状态 |\n| --- | --- |\n| 搜索 | 已验证 |\n"},
		{"docs/report.csv", "name,status\nsearch,ready\n"},
		{"src/search.go", "package search\n"},
	} {
		full := filepath.Join(root, f.path)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			tst.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(f.body), 0644); err != nil {
			tst.Fatal(err)
		}
	}
	pic, err := base64.StdEncoding.DecodeString(makeTestPNGBase64(tst, 300, 150, color.RGBA{R: 100, G: 160, B: 140, A: 255}))
	if err != nil {
		tst.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "docs/demo.png"), pic, 0644); err != nil {
		tst.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "docs/data.bin"), []byte{0, 1, 2, 3, 0}, 0644); err != nil {
		tst.Fatal(err)
	}
	a := dockTestApp(tst, pr, root)
	a.activeMode = workspace.Code
	a.appearance = "light"
	a.palette = Light()
	data := a.panelsFor(pr.ID)
	data.files = []string{"docs/guide.md", "docs/report.csv", "src/search.go"}
	data.repoBranches = map[string]string{filepath.Join(root, "docs"): "main", filepath.Join(root, "src"): "main"}
	tt := ui.NewTester(a.View, 1440, 840)
	tt.Frame()
	a.openReaderTab(pr.ID, "docs/guide.md", false)
	dockWait(tst, "markdown loaded", func() bool { tt.Frame(); return a.readerActive != nil && a.readerActive.loaded })
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !a.editorCollapsed || tt.HasText(t("快捷任务", "Quick tasks")) {
		tst.Fatal("right agent panel remained visible")
	}
	if !a.previewMarkdownPreview || !tt.HasText("使用说明") {
		tst.Fatal("markdown preview missing", tt.Texts())
	}
	capture := func(name string) {
		if dir := os.Getenv("CODEBAY_SAGE_CAPTURE"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				tst.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				tst.Fatal(err)
			}
		}
	}
	capture("soft9-markdown-light")
	if err := tt.Click(t("源码", "Source")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.previewMarkdownPreview || a.readerFindState() == nil {
		tst.Fatal("source view missing")
	}
	if err := tt.Click(t("预览", "Preview")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	a.openReaderTab(pr.ID, "docs/report.csv", false)
	dockWait(tst, "CSV loaded", func() bool { tt.Frame(); return a.readerActive != nil && a.readerActive.loaded })
	if !a.previewMarkdownPreview || !tt.HasText("search") {
		tst.Fatal("CSV table missing", tt.Texts())
	}
	capture("soft9-csv-light")
	if err := tt.Click(t("源码", "Source")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.previewMarkdownPreview || a.readerFindState() == nil {
		tst.Fatal("CSV source missing")
	}
	if err := tt.Click(t("文件选项", "File options")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("仓库", "Repository") + ": " + t("全部仓库", "All repos")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("docs"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.studioFileViews[pr.ID].scope != "docs" {
		tst.Fatal("scope selector did not apply")
	}
	if err := tt.Click(t("文件选项", "File options")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("文件布局", "File layout") + ": " + t("目录树", "Directory tree")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("扁平列表", "Flat list")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("关闭", "Close")); err != nil {
		tt.Key(0, ui.KeyEscape)
	}
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("guide.md") || tt.HasText("search.go") {
		tst.Fatal("scope did not isolate file list", tt.Texts())
	}
	capture("soft9-flat-scope-light")
	// Switching back preserves each file's selected preview mode and buffer.
	a.activateReaderTab(a.findReaderTab(pr.ID, "docs/guide.md", false))
	tt.Frame()
	if !a.previewMarkdownPreview {
		tst.Fatal("markdown preview mode lost")
	}
	a.openReaderTab(pr.ID, "docs/demo.png", false)
	dockWait(tst, "image loaded", func() bool {
		tt.Frame()
		return a.readerActive != nil && a.readerActive.loaded && a.previewImage != nil
	})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	capture("soft9-image-light")
	if err := tt.Click(t("文件操作", "File actions")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("下载 / 另存为…", "Download / Save as…")) {
		tst.Fatal("image file actions missing", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	a.openReaderTab(pr.ID, "docs/data.bin", false)
	dockWait(tst, "binary loaded", func() bool { tt.Frame(); return a.readerActive != nil && a.readerActive.loaded && a.preview.Binary })
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	capture("soft9-binary-light")
	if err := tt.Click(t("文件操作", "File actions")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("下载 / 另存为…", "Download / Save as…")) {
		tst.Fatal("binary file actions missing", tt.Texts())
	}
}

func TestDesktopUtilityDialogVisual(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	tt := ui.NewTester(a.View, 1440, 840)
	tt.Frame()
	capture := os.Getenv("CODEBAY_SAGE_CAPTURE")
	write := func(name string) {
		if capture == "" {
			return
		}
		f, e := os.Create(filepath.Join(capture, name+".png"))
		if e != nil {
			tst.Fatal(e)
		}
		defer f.Close()
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
	}
	st := a.daemonState()
	st.snap = daemonSnapshot{Probed: true, Running: true, StartedAt: time.Now().Add(-time.Hour).Unix(), PID: 1001, AgentSessions: 1, DaemonVersion: "2.6.65", AppVersion: "2.6.65", RemoteHosts: []daemonRemoteHostStatus{{Host: "dev-server", Connected: true}, {Host: "test-server", Connected: true}}, UpdatedAt: time.Now().Unix()}
	st.open = true
	a.refreshModel()
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("后台服务") || !tt.HasText("dev-server") {
		tst.Fatal("daemon dialog missing", tt.Texts())
	}
	write("soft9-round5-daemon")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if st.open {
		tst.Fatal("daemon did not close")
	}
	q := a.quotaState()
	q.snapshots[""] = quota.SnapshotResult{UpdatedAt: time.Now().Unix(), Providers: []quota.ProviderSnapshot{{ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Codex", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 42}, {Label: "Weekly", UsedPercent: 18}}}}}
	q.open = true
	a.refreshModel()
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Codex") {
		tst.Fatal("quota dialog missing", tt.Texts())
	}
	write("soft9-round5-quota")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if q.open {
		tst.Fatal("quota did not close")
	}
	a.recordBgEvent(bgEventWarn, "Mesh", "测试服务器暂未连接", "重新连接后可以重试")
	a.openDesktopNotifications()
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	write("soft9-round5-notification")
	if err := tt.Click(t("查看全部日志", "View all logs")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	settingsTT := settingsTaskDestination(tst, a, "logs")
	if !settingsTT.HasText("测试服务器暂未连接") || a.bgTaskState().sidebarNotifications {
		tst.Fatal("global Settings logs unavailable", settingsTT.Texts())
	}
	captureSoft9ReviewTest(tst, settingsTT, "soft9-round20-logs")
}

func TestDesktopProjectPickerRecentAndPaths(tst *testing.T) {
	a := New()
	now := time.Now().UTC()
	earlier := now.Add(-time.Hour)
	a.projectList = []projects.Project{
		{ID: "active", Name: "Current", Path: "/projects/main"},
		{ID: "old", Name: "App", Path: "/projects/older/app", LastOpenedAt: &earlier},
		{ID: "new", Name: "App", Path: "/projects/newer/app", Remote: "dev-server", LastOpenedAt: &now},
		{ID: "never", Name: "Never opened", Path: "/projects/never"},
	}
	a.activeProject = "active"
	items := a.matchingPickerProjects()
	if len(items) != 4 || items[0].ID != "active" || items[1].ID != "new" || items[2].ID != "old" || items[3].ID != "never" {
		tst.Fatal(items)
	}
	a.projectMenuOpen = true
	tt := ui.NewTester(a.projectPickerDialog, 700, 760)
	tt.Frame()
	captureSoft9ReviewTest(tst, tt, "soft9-review-project-picker")
	for _, label := range []string{t("最近使用", "Recently opened"), "/projects/newer/app", "/projects/older/app", t("未连接", "Disconnected")} {
		found := false
		for _, txt := range tt.Texts() {
			if strings.Contains(txt, label) {
				found = true
				break
			}
		}
		if !found {
			tst.Fatalf("missing %q in %v", label, tt.Texts())
		}
	}
	x := &readerTab{projectID: "active", path: "backend/api/main.go"}
	y := &readerTab{projectID: "active", path: "frontend/web/main.go"}
	a.readerTabs = []*readerTab{x, y}
	if a.readerTabDisplayName(x) == a.readerTabDisplayName(y) || !strings.Contains(a.readerTabDisplayName(x), "backend/api") || !strings.Contains(a.readerTabTooltip(x), "/projects/main/backend/api/main.go") {
		tst.Fatal(a.readerTabDisplayName(x), a.readerTabDisplayName(y), a.readerTabTooltip(x))
	}
}

func TestDesktopDaemonCaptionDistinguishesRemote(tst *testing.T) {
	a := New()
	st := a.daemonState()
	st.snap = daemonSnapshot{Probed: true, Running: true, RemoteHosts: []daemonRemoteHostStatus{{Host: "dev-server", Connected: false}}}
	if got := a.daemonIndicator(); got.caption != t("远端连接异常", "Remote connection issue") {
		tst.Fatal(got)
	}
	st.snap.NeedsRestart = true
	if got := a.daemonIndicator(); got.caption != t("需重启升级", "Restart needed") {
		tst.Fatal(got)
	}
	a.agentDisconnected = true
	if got := a.daemonIndicator(); got.caption != t("后台服务离线", "Daemon offline") {
		tst.Fatal(got)
	}
}

func captureSoft9ReviewTest(tst *testing.T, tt *ui.Tester, name string) {
	tst.Helper()
	if dir := os.Getenv("CODEBAY_SAGE_CAPTURE"); dir != "" {
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			tst.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			tst.Fatal(err)
		}
	}
}

// Management shortcuts now open the single Settings center without changing
// the active workspace or silently starting a mobile invitation.
func TestDesktopManagementRoutesToSettingsCenter(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	a.selectTopic(ch.ID, ch.Topics[0].ID)
	a.quotaState().snapshots[""] = quota.SnapshotResult{UpdatedAt: time.Now().Unix()}
	originalTopic := a.channels.activeTopicID
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	for _, v := range []struct{ label, key string }{
		{t("Mesh 组网", "Mesh network"), "mesh"},
		{t("手机配对", "Mobile pairing"), "pairing"},
		{t("模型额度", "Model usage"), "quota"},
		{t("后台任务", "Background tasks"), "tasks"},
	} {
		chooseDesktopManagement(tst, tt, v.label)
		if !a.settingsOpen || a.settingsPage != settingsPageIndex(v.key) {
			tst.Fatalf("wrong route for %s: open=%v page=%d", v.label, a.settingsOpen, a.settingsPage)
		}
		if a.mode() != workspace.Channels || a.channels.activeTopicID != originalTopic ||
			a.quotaState().open || a.daemonState().open || a.pairingState().open || a.bgTaskState().open {
			tst.Fatalf("management shortcut changed main workspace or opened a duplicate overlay: %s", v.label)
		}
		a.closeSettings()
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}
	// Notifications that point to an exact remote quota keep that host.
	a.quotaState().snapshots["dev-server"] = quota.SnapshotResult{UpdatedAt: time.Now().Unix()}
	a.visitNotice(noticeTarget{kind: noticeQuota, host: "dev-server"})
	tt.Frame()
	if !a.settingsOpen || a.settingsPage != settingsPageIndex("quota") || a.quotaState().scopeHost != "dev-server" {
		tst.Fatalf("quota notification lost exact host: %v / %q", a.settingsPage, a.quotaState().scopeHost)
	}
}
