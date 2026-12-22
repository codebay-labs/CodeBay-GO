package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func findInTopBar(tt *ui.Tester, text string, minX float32) (ui.Rect, bool) {
	for _, info := range tt.AccessAll() {
		if info.Name == text && info.Bounds.W > 0 && info.Bounds.X >= minX && info.Bounds.Y < 60 {
			return info.Bounds, true
		}
	}
	return ui.Rect{}, false
}

func rectCenter(r ui.Rect) ui.Point {
	return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

func assertDragAndDoubleClick(t *testing.T, tt *ui.Tester, p ui.Point, name string) {
	t.Helper()
	if !tt.DragRegionAt(p) {
		t.Fatalf("%s at %+v is not a drag region", name, p)
	}
	dragsBefore := tt.WindowDrags()
	tt.ClickAt(p)
	tt.Frame()
	if got := tt.WindowDrags(); got != dragsBefore+1 {
		t.Fatalf("%s click at %+v: WindowDrags=%d, want %d", name, p, got, dragsBefore+1)
	}
	doublesBefore := tt.TitleBarDoubleClicks()
	tt.ClickCount(p, 2)
	tt.Frame()
	if got := tt.TitleBarDoubleClicks(); got != doublesBefore+1 {
		t.Fatalf("%s double-click at %+v: TitleBarDoubleClicks=%d, want %d", name, p, got, doublesBefore+1)
	}
}

func TestWindowDragChannelsTopBars(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	a.dockWidth = dockMinWidth
	a.dockSt().widthRestored = true
	top := ch.Topics[0]

	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// 1. Left drawer collectionHeader ("频道").
	leftTitle, ok := findInTopBar(tt, t("频道", "Channels"), activityRailWidth)
	if !ok {
		tst.Fatalf("channels drawer header missing: %v", tt.Texts())
	}
	assertDragAndDoubleClick(tst, tt, rectCenter(leftTitle), "channels left drawer header")

	// Clicking the left drawer "+" button must not drag the window.
	dragsBefore := tt.WindowDrags()
	if err := tt.Click(t("新建频道", "New channel")); err != nil {
		tst.Fatalf("click new channel button: %v", err)
	}
	tt.Frame()
	if got := tt.WindowDrags(); got != dragsBefore {
		tst.Fatalf("new channel button triggered window drag: got=%d want=%d", got, dragsBefore)
	}
	a.channels.chModalOpen = false
	tt.Frame()

	// 2. Center top bar topic title (has Tooltip).
	centerTitle, ok := findInTopBar(tt, top.Title, activityRailWidth+railMinWidth)
	if !ok {
		tst.Fatalf("channels center topic title %q missing: %v", top.Title, tt.Texts())
	}
	assertDragAndDoubleClick(tst, tt, rectCenter(centerTitle), "channels center topic title")

	// 3. Right dock default header ("# <channel>").
	dockTitle, ok := findInTopBar(tt, "# "+ch.Name, activityRailWidth+railMinWidth)
	if !ok {
		tst.Fatalf("channels right dock header missing: %v", tt.Texts())
	}
	assertDragAndDoubleClick(tst, tt, rectCenter(dockTitle), "channels dock main header")

	// 4. Right dock member detail header ("成员详情").
	a.channels.dock.memberID = member.ID
	a.channels.revision++
	tt.Frame()
	memberTitle, ok := findInTopBar(tt, t("成员详情", "Member details"), activityRailWidth+railMinWidth)
	if !ok {
		tst.Fatalf("member details header missing: %v", tt.Texts())
	}
	assertDragAndDoubleClick(tst, tt, rectCenter(memberTitle), "channels dock member details header")

	// Clicking the right dock close button must collapse the dock without dragging.
	dragsBefore = tt.WindowDrags()
	if err := tt.Click(t("收起右栏", "Collapse the dock")); err != nil {
		tst.Fatalf("click dock close button: %v", err)
	}
	tt.Frame()
	if !a.dockCollapsed {
		tst.Fatal("dock close button did not collapse dock")
	}
	if got := tt.WindowDrags(); got != dragsBefore {
		tst.Fatalf("dock close button triggered window drag: got=%d want=%d", got, dragsBefore)
	}

	// Clicking center top bar panel toggle must reopen dock without dragging.
	dragsBefore = tt.WindowDrags()
	if err := tt.Click(t("切换成员与频道设置", "Toggle members & settings")); err != nil {
		tst.Fatalf("click center dock toggle button: %v", err)
	}
	tt.Frame()
	if a.dockCollapsed {
		tst.Fatal("center dock toggle button did not reopen dock")
	}
	if got := tt.WindowDrags(); got != dragsBefore {
		tst.Fatalf("center dock toggle button triggered window drag: got=%d want=%d", got, dragsBefore)
	}
}

func TestWindowDragProjectsTopBars(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.projectList = []projects.Project{{ID: "p1", Name: "demo", Path: tst.TempDir()}}
	a.activeProject = "p1"
	a.railCollapsed = false
	a.switchMode(workspace.Projects)

	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// Left drawer collectionHeader ("机器列表").
	leftTitle, ok := findInTopBar(tt, t("机器列表", "Machines"), activityRailWidth)
	if !ok {
		tst.Fatalf("machines header missing: %v", tt.Texts())
	}
	assertDragAndDoubleClick(tst, tt, rectCenter(leftTitle), "projects left drawer header")

	// Center projectHub top bar.
	centerTitle, ok := findInTopBar(tt, t("项目管理", "Projects"), activityRailWidth)
	if !ok {
		tst.Fatalf("projects hub header missing: %v", tt.Texts())
	}
	assertDragAndDoubleClick(tst, tt, rectCenter(centerTitle), "projects hub header")

	// Clicking a header button must not drag the window.
	dragsBefore := tt.WindowDrags()
	if err := tt.Click(t("配置指南", "Setup guide")); err != nil {
		tst.Fatalf("click setup guide button: %v", err)
	}
	tt.Frame()
	if got := tt.WindowDrags(); got != dragsBefore {
		tst.Fatalf("setup guide button triggered window drag: got=%d want=%d", got, dragsBefore)
	}
}

func TestWindowDragCodeEditorAgentTopBar(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.projectList = []projects.Project{{ID: "p1", Name: "demo", Path: tst.TempDir()}}
	a.activeProject = "p1"
	a.railCollapsed = false
	a.editorCollapsed = false
	a.switchMode(workspace.Code)

	tt := ui.NewTester(a.editorAgent, 600, 400)
	tt.Frame()

	// Blank middle area of the editorAgent top bar (between history button and right buttons).
	blank := ui.Point{X: 300, Y: topBarHeight / 2}
	assertDragAndDoubleClick(tst, tt, blank, "code editor agent top bar")

	dragsBefore := tt.WindowDrags()
	if err := tt.Click(t("历史会话", "Session history")); err != nil {
		tst.Fatalf("click session history button: %v", err)
	}
	tt.Frame()
	if got := tt.WindowDrags(); got != dragsBefore {
		tst.Fatalf("session history button triggered window drag: got=%d want=%d", got, dragsBefore)
	}
}

func TestWindowDragDockHeaderOnlyWhenTop(tst *testing.T) {
	settingsTestHome(tst)
	a := New()

	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			a.dockSt().headClose = true
			a.dockHeader(t("顶栏标题", "Top Header"), "")
			a.dockHeader(t("次级标题", "Secondary Header"), "")
		})
	}, 400, 200)
	tt.Frame()

	topRect, ok := tt.Find(t("顶栏标题", "Top Header"))
	if !ok {
		tst.Fatalf("top dock header missing: %v", tt.Texts())
	}
	assertDragAndDoubleClick(tst, tt, rectCenter(topRect), "top dock header")

	subRect, ok := tt.Find(t("次级标题", "Secondary Header"))
	if !ok {
		tst.Fatalf("secondary dock header missing: %v", tt.Texts())
	}
	if tt.DragRegionAt(rectCenter(subRect)) {
		tst.Fatalf("secondary dock header at %+v should not be a drag region", rectCenter(subRect))
	}
}

func TestWindowDragSettingsTopBars(tst *testing.T) {
	settingsTestHome(tst)
	a := New()

	tt := ui.NewTester(a.settingsWindowView, settingsWindowWidth, settingsWindowHeight)
	tt.Frame()

	title, ok := tt.Find("CodeBay Go")
	if !ok {
		tst.Fatalf("settings title missing: %v", tt.Texts())
	}
	assertDragAndDoubleClick(tst, tt, rectCenter(title), "settings sidebar header")

	rightBand := ui.Point{X: settingsNavWidth + 200, Y: settingsTopInset / 2}
	assertDragAndDoubleClick(tst, tt, rightBand, "settings right top band")
}
