package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// The agent find bar and stderr drawer are mounted while closed so their
// watchers can observe the toggle. Typing a query must update the match count.
func TestAgentFindAndStderrBarsFollowTheirToggles(tst *testing.T) {
	root, project := dockTestRepo(tst)
	a := dockTestApp(tst, project, root)
	tab := &Tab{ID: "tab-1", agentEntries: []acp.Entry{{Kind: acp.EntryAgent, Text: "needle in the thread"}}}
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			a.agentFindBar(tab)
			a.agentStderrDrawer(tab)
		})
	}, 640, 360)
	tt.Frame()
	if tt.HasText("0/0") {
		tst.Fatal("find bar rendered while closed")
	}
	tab.agentFindOpen = true
	tab.agentFindQuery = "needle"
	tt.Frame()
	if !tt.HasText("1/1") {
		tst.Fatal("find bar did not open or count its match")
	}
	tab.agentFindQuery = "missing"
	tt.Frame()
	if !tt.HasText("0/0") {
		tst.Fatal("find count stayed stale after the query changed")
	}
	tt.Click(t("关闭搜索", "Close find"))
	tt.Frame()
	if tab.agentFindOpen {
		tst.Fatal("close find did not dismiss the bar")
	}
	tab.agentStderr = []string{"first trace line"}
	tt.Frame()
	if tt.HasText("first trace line") {
		tst.Fatal("stderr drawer rendered while closed")
	}
	tab.agentStderrOpen = true
	tt.Frame()
	if !tt.HasText("first trace line") {
		tst.Fatal("stderr drawer did not open")
	}
	tab.agentStderr = append(tab.agentStderr, "second trace line")
	tt.Frame()
	if !tt.HasText(strings.Join(tab.agentStderr, "\n")) {
		tst.Fatal("stderr drawer did not follow appended lines")
	}
	tab.agentStderrOpen = false
	tt.Frame()
	if tt.HasText("first trace line") {
		tst.Fatal("stderr drawer stayed visible after closing")
	}
}

// Saving stays disabled on a clean buffer, turns available as soon as the
// editor buffer is dirty, and the header wrap toggle reaches the editor state.
func TestReaderSaveActionAndWrapFollowEdits(tst *testing.T) {
	root, project := dockTestRepo(tst)
	a := dockTestApp(tst, project, root)
	buf := editor.NewBuffer("one")
	st := &editor.State{Buffer: buf}
	a.previewPath = "notice.go"
	a.preview.Text = "one"
	a.reader = st
	a.readerPath = "notice.go"
	a.readerSaved = buf.Version()
	a.readerActive = &readerTab{projectID: project.ID, path: "notice.go", state: st, saved: buf.Version()}
	tt := ui.NewTester(func() { a.previewFileActions() }, 520, 200)
	tt.Frame()
	save := func() (ui.AccessInfo, bool) {
		for _, info := range tt.AccessAll() {
			if info.Name == t("保存", "Save") {
				return info, true
			}
		}
		return ui.AccessInfo{}, false
	}
	info, ok := save()
	if !ok || !info.Disabled {
		tst.Fatalf("clean buffer save = %+v, present=%v; want disabled", info, ok)
	}
	buf.Set("one two")
	tt.Frame()
	info, ok = save()
	if !ok || info.Disabled {
		tst.Fatalf("dirty buffer save = %+v, present=%v; want enabled", info, ok)
	}
	if st.SoftWrap {
		tst.Fatal("editor started with wrapping on")
	}
	a.toggleReaderWrap()
	if !st.SoftWrap {
		tst.Fatal("wrap toggle did not reach the mounted editor state")
	}
}
