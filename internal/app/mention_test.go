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
	if !a.agentMenuKey(tab, ui.TextKey{Key: ui.KeyEnter}) || tab.agentDraft != "/review " {
		t.Fatalf("enter did not take the highlight: %q", tab.agentDraft)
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
	if !a.agentMenuKey(tab, ui.TextKey{Key: ui.KeyEnter}) || tab.agentDraft != "看 @util.go " {
		t.Fatalf("enter did not take the file: %q", tab.agentDraft)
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
	got := mentionFiles(files, "main")
	want := []string{"docs/main.md", "main.go", "a/main_test.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	var many []string
	for i := 0; i < 20; i++ {
		many = append(many, "f.go")
	}
	if len(mentionFiles(many, "")) != 8 {
		t.Fatal("the menu must stay capped at eight rows")
	}
}
