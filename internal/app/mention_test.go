package app

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestAgentMenuKeyArrowsEnterEscape proves the field drives the menus: arrows
// move, Enter takes the highlight, Escape dismisses until the draft changes.
func TestAgentMenuKeyArrowsEnterEscape(t *testing.T) {
	a := &App{
		projectList: []projects.Project{{ID: "p1", Path: "/srv"}},
		panels:      map[string]*panelData{"p1": {loaded: true, files: []string{"main.go", "util.go"}}},
	}
	tab := &Tab{ID: "t1", ProjectID: "p1", agentCommands: []acp.Command{{Name: "compact"}, {Name: "review"}}}
	tab.agentDraft = "/"
	if !a.agentMenuKey(tab, ui.TextKey{Key: ui.KeyDown}) || tab.agentSlashSel != 1 {
		t.Fatalf("down did not move the slash highlight: %d", tab.agentSlashSel)
	}
	if !a.agentMenuKey(tab, ui.TextKey{Key: ui.KeyEnter}) || tab.agentSlashCmd != "review" || tab.agentDraft != "" {
		t.Fatalf("enter did not take the highlight into a chip: %q %q", tab.agentSlashCmd, tab.agentDraft)
	}
	if matches, _ := a.slashMatches(tab); len(matches) != 0 {
		t.Fatal("the menu must close once the command is picked")
	}
	tab.agentDraft = "/"
	if !a.agentMenuKey(tab, ui.TextKey{Key: ui.KeyEscape}) {
		t.Fatal("escape did not dismiss the menu")
	}
	if a.agentMenuKey(tab, ui.TextKey{Key: ui.KeyDown}) {
		t.Fatal("a dismissed menu must not eat arrows")
	}
	tab.agentDraft = "看 @"
	if !a.agentMenuKey(tab, ui.TextKey{Key: ui.KeyDown}) || tab.agentMentionSel != 1 {
		t.Fatalf("down did not move the mention highlight: %d", tab.agentMentionSel)
	}
	if !a.agentMenuKey(tab, ui.TextKey{Key: ui.KeyEnter}) || tab.agentDraft != "看 " {
		t.Fatalf("enter did not take the file out of the draft: %q", tab.agentDraft)
	}
	if len(tab.agentAttachments) != 1 || tab.agentAttachments[0].Path != "/srv/util.go" {
		t.Fatalf("the mention must ride the attachment chain: %+v", tab.agentAttachments)
	}
	if a.agentMenuKey(tab, ui.TextKey{Mods: ui.Cmd, Key: ui.KeyEnter}) {
		t.Fatal("modified keys belong to the send shortcut, not the menu")
	}
}

func TestMentionQueryOnlyWhileTyping(t *testing.T) {
	cases := []struct {
		draft string
		query string
		ok    bool
	}{
		{"看看 @mai", "mai", true},
		{"@", "", true},
		{"(@ma", "ma", true},
		{"mail@example.com", "", false},
		{"看看 @main.go 的 bug", "", false},
		{"no mention", "", false},
	}
	for _, c := range cases {
		q, _, ok := mentionQuery(c.draft)
		if ok != c.ok || q != c.query {
			t.Fatalf("mentionQuery(%q) = %q,%v want %q,%v", c.draft, q, ok, c.query, c.ok)
		}
	}
}

func TestMentionFilesBasenameFirstAndCapped(t *testing.T) {
	files := []string{"docs/main.md", "main.go", "util.go", "a/main_test.go"}
	got := mentionFiles(files, "main", "")
	want := []string{"docs/main.md", "main.go", "a/main_test.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	var many []string
	for i := 0; i < 20; i++ {
		many = append(many, "f.go")
	}
	if len(mentionFiles(many, "", "")) != 8 {
		t.Fatal("the menu must stay capped at eight rows")
	}
}

// TestComposerMenusSearchAndGroup proves both popovers mirror the model picker:
// a search box on top and group headers over the rows they filter.
func TestComposerMenusSearchAndGroup(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "OpenCode")
	state.setActiveRun(tab.ID)
	tab.agentSession = "s1"
	tab.agentCommands = []acp.Command{
		{Name: "compact", Description: "压缩上下文"},
		{Name: "review", Description: "审查改动"},
		{Name: "git:commit", Description: "提交改动"},
	}
	state.panels = map[string]*panelData{"p1": {loaded: true, files: []string{"docs/a.md", "main.go", "docs/b.md"}}}
	tab.agentDraft = "/"
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	for _, text := range []string{"命令", "git", "搜索命令"} {
		if !tt.HasText(text) {
			t.Fatalf("slash menu missing %q; texts = %v", text, tt.Texts())
		}
	}
	field, ok := tt.Find("搜索命令")
	if !ok {
		t.Fatal("no slash search field")
	}
	tt.ClickAt(field.X+field.W/2, field.Y+field.H/2)
	tt.Type("rev")
	tt.Frame()
	if tt.HasText("/compact") || tt.HasText("/git:commit") || !tt.HasText("/review") {
		t.Fatalf("slash search did not filter; texts = %v", tt.Texts())
	}
	tab.agentDraft = "看 @"
	tt.Frame()
	for _, text := range []string{"docs", "根目录", "搜索文件"} {
		if !tt.HasText(text) {
			t.Fatalf("mention menu missing %q; texts = %v", text, tt.Texts())
		}
	}
	field, ok = tt.Find("搜索文件")
	if !ok {
		t.Fatal("no mention search field")
	}
	tt.ClickAt(field.X+field.W/2, field.Y+field.H/2)
	tt.Type("main")
	tt.Frame()
	if tt.HasText("@docs/a.md") || !tt.HasText("@main.go") {
		t.Fatalf("mention search did not filter; texts = %v", tt.Texts())
	}
}

// TestAgentTabRecordsKeepResumableLocalTabs proves the restart file carries only
// local conversations with a provider session, and the dedup lookup agrees.
func TestAgentTabRecordsKeepResumableLocalTabs(t *testing.T) {
	state := homeTestApp(t)
	live := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "你好")
	live.agentSession = "ses_1"
	state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "新会话")
	remote := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "远程")
	remote.agentSession = "ses_2"
	remote.remote = "cc"
	recs := agentTabRecords(state.mainTabs())
	if len(recs) != 1 || recs[0].Resume != "ses_1" || recs[0].Title != "你好" {
		t.Fatalf("records = %+v", recs)
	}
	if state.agentTabForResume("ses_1") != live || state.agentTabForResume("ses_2") != nil {
		t.Fatal("resume lookup must see local tabs only")
	}
}

// TestComposerMenuKeepsKeyboardFocus proves the popovers never steal the
// keyboard: the field stays focused while they mount, arrows and Enter drive
// them from either the field or their search box, and a pick closes the menu
// and leaves a chip one Backspace removes whole.
func TestComposerMenuKeepsKeyboardFocus(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "OpenCode")
	state.setActiveRun(tab.ID)
	tab.agentSession = "s1"
	tab.agentCommands = []acp.Command{{Name: "compact", Description: "压缩上下文"}, {Name: "review", Description: "审查改动"}}
	state.panels = map[string]*panelData{"p1": {loaded: true, files: []string{"main.go", "util.go"}}}
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	perm, ok := tt.Find("逐次确认")
	if !ok {
		t.Fatal("no composer footer")
	}
	tt.ClickAt(perm.X+5, perm.Y-20)
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatal("the draft field did not take the click")
	}
	tt.Type("/")
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatal("opening the slash menu dropped the field's focus")
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if tab.agentSlashSel != 1 {
		t.Fatalf("down did not move the highlight: %d", tab.agentSlashSel)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tab.agentSlashCmd != "review" || tt.HasText("审查改动") {
		t.Fatalf("enter did not pick into a chip and close the menu: %q", tab.agentSlashCmd)
	}
	if !tt.HasText("/review") {
		t.Fatal("the picked command must show as a chip")
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if tab.agentSlashCmd != "" || tt.HasText("/review") {
		t.Fatal("one backspace must remove the command chip whole")
	}
	// The search box drives the same keys while it holds the focus.
	tab.agentDraft = "/"
	tt.Frame()
	field, ok := tt.Find("搜索命令")
	if !ok {
		t.Fatal("no slash search field")
	}
	tt.ClickAt(field.X+field.W/2, field.Y+field.H/2)
	tt.Frame()
	t.Logf("search focused=%v draftFocused=%v", tt.Focused("搜索命令"), func() bool { a, _ := tt.TextInputActive(); return a }())
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	t.Logf("sel after down from search=%d", tab.agentSlashSel)
	if tab.agentSlashSel != 1 {
		t.Fatalf("down from the search box did not move the highlight: %d", tab.agentSlashSel)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	m, _ := state.slashMatches(tab)
	t.Logf("after search enter: cmd=%q draft=%q esc=%q matches=%d sel=%d searchFocused=%v", tab.agentSlashCmd, tab.agentDraft, tab.agentMenuEsc, len(m), tab.agentSlashSel, tt.Focused("搜索命令"))
	if tab.agentSlashCmd != "review" {
		t.Fatalf("enter from the search box did not pick: %q", tab.agentSlashCmd)
	}
	if active, _ := tt.TextInputActive(); !active {
		t.Fatal("a pick from the search box must hand the keyboard back to the field")
	}
	// A picked file rides as a chip too, and one Backspace removes it whole.
	tab.agentSlashCmd = ""
	tab.agentDraft = "看 @"
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tab.agentDraft != "看 " || len(tab.agentAttachments) != 1 || !tt.HasText("main.go") {
		t.Fatalf("the mention must ride as a chip: %q %+v", tab.agentDraft, tab.agentAttachments)
	}
	tab.agentDraft = ""
	tt.Frame()
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if len(tab.agentAttachments) != 0 || tt.HasText("main.go") {
		t.Fatal("one backspace must remove the file chip whole")
	}
}
