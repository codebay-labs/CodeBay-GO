package app

import (
	"image"
	"math"
	"os"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/cron"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// The two group chat grounds are the visual baseline every page aligns to:
// left list blank matches the group chat conversation list, right main content
// matches the group chat message body. Keep the literals independent from the
// production palette derivation so a regression cannot drift both together.
func groupListGroundBaseline(dark bool) s.Color {
	if dark {
		return hex(0x242424)
	}
	return hex(0xF0F0EE)
}

func groupMessageGroundBaseline(dark bool) s.Color {
	if dark {
		return hex(0x191919)
	}
	return hex(0xF8F8F6)
}

type cardGroundPoint struct {
	name string
	x, y int
}

func assertWorkspaceZone(t *testing.T, img *image.RGBA, zone string, want s.Color, points []cardGroundPoint) {
	t.Helper()
	for _, pt := range points {
		got := homePixel(img, pt.x, pt.y)
		if !homeNear(got, want) {
			t.Errorf("%s (%s) pixel (%d,%d) = %v, want %v", zone, pt.name, pt.x, pt.y, got, want)
		}
	}
}

func assertSplitGrounds(t *testing.T, dark bool, listPx, mainPx s.Color, where string) {
	t.Helper()
	if !homeNear(listPx, groupListGroundBaseline(dark)) {
		t.Errorf("%s left list = %v, want group chat list %v", where, listPx, groupListGroundBaseline(dark))
	}
	if !homeNear(mainPx, groupMessageGroundBaseline(dark)) {
		t.Errorf("%s main content = %v, want group chat message area %v", where, mainPx, groupMessageGroundBaseline(dark))
	}
	if homeNear(listPx, mainPx) {
		t.Errorf("%s lost the group chat split: left list = main content = %v", where, listPx)
	}
	if dark && luminance(mainPx) >= luminance(listPx) {
		t.Errorf("%s dark main content %v is not darker than left list %v", where, mainPx, listPx)
	}
}

func newWorkspaceCardChannelsApp(t *testing.T, dark bool) (*App, channels.Channel, channels.Channel) {
	t.Helper()
	settingsTestHome(t)
	a := New()
	a.closeChannels()
	h := mountChannelsDaemon(t, a, &stubChannelDriver{})
	t.Cleanup(a.closeChannels)
	setTestAppearance(a, dark)
	p := PaletteFor("", dark)
	a.palette = p.onGround(a.terminalGround())
	a.railCollapsed = false
	a.railWidth = railWidth
	a.dockCollapsed = false
	a.dockWidth = dockWidth
	proj := projects.Project{ID: "p1", Name: "demo", Path: t.TempDir()}
	a.projectList = []projects.Project{proj}
	a.activeProject = proj.ID
	a.activeMode = workspace.Channels

	group, err := h.store.CreateChannel(channels.Channel{ProjectKey: proj.Name, Name: "service-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.AddMember(channels.Member{
		ChannelID:   group.ID,
		Handle:      "service-a",
		DisplayName: "service-a",
		AgentKind:   "claude",
		WorkDir:     "/tmp/demo",
		Enabled:     true,
		SkillMode:   channels.SkillOff,
	}); err != nil {
		t.Fatal(err)
	}
	profile, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "demo-bot",
		AgentKind: "claude",
		WorkDir:   "/tmp/demo",
		SkillMode: channels.SkillOff,
	})
	if err != nil {
		t.Fatal(err)
	}
	dm, err := h.store.FindOrCreateDMByProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	a.ensureChannelsLoaded()
	h.selectTopic(group.ID, group.Topics[0].ID)
	return a, group, dm
}

func newWorkspaceCardGitApp(t *testing.T, dark bool) *App {
	t.Helper()
	settingsTestHome(t)
	a := New()
	t.Cleanup(a.closeChannels)
	setTestAppearance(a, dark)
	a.palette = PaletteFor("", dark).onGround(a.terminalGround())
	a.railCollapsed = false
	a.railWidth = railWidth
	proj := projects.Project{ID: "p1", Name: "demo", Path: t.TempDir()}
	a.projectList = []projects.Project{proj}
	a.activeProject = proj.ID
	a.activeMode = workspace.Git
	a.workbench = &workbench{loaded: true, mainView: wbViewLog, log: &wbLog{loaded: true}}
	a.wbInitMaps()
	a.openWorkbenchTab()
	return a
}

func renderWorkspaceTester(t *testing.T, a *App) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(a.View, 1280, 820)
	if a.palette.Dark {
		tt.SetDark(true)
	}
	tt.Frame()
	tt.Frame()
	return tt
}

func openGroupMain(t *testing.T, a *App, group channels.Channel) {
	t.Helper()
	main, ok := group.MainTopic()
	if !ok {
		t.Fatal("group main topic missing")
	}
	a.selectTopic(group.ID, main.ID)
	a.dockCollapsed = false
	a.dockWidth = dockWidth
}

func TestWorkspaceCardMatchesGroupChatAcrossPages(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		dark := dark
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			listGround := groupListGroundBaseline(dark)
			mainGround := groupMessageGroundBaseline(dark)
			if homeNear(listGround, mainGround) {
				tst.Fatalf("group chat baselines collapsed: list=%v main=%v", listGround, mainGround)
			}
			if dark && luminance(mainGround) >= luminance(listGround) {
				tst.Fatalf("dark group chat main %v is not darker than list %v", mainGround, listGround)
			}

			listPoints := []cardGroundPoint{{"list blank", 200, 600}}
			check := func(label string, tt *ui.Tester, mainPoints []cardGroundPoint) {
				tst.Helper()
				img := tt.Image()
				assertWorkspaceZone(tst, img, label+" left list", listGround, listPoints)
				assertWorkspaceZone(tst, img, label+" main", mainGround, mainPoints)
				listPx := homePixel(img, 200, 600)
				mainPx := homePixel(img, mainPoints[0].x, mainPoints[0].y)
				assertSplitGrounds(tst, dark, listPx, mainPx, label)
				tst.Logf("%s %s: list=%v main=%v", themeLabel(dark), label, listPx, mainPx)
			}

			tst.Run("channels-group", func(tst *testing.T) {
				a, group, _ := newWorkspaceCardChannelsApp(tst, dark)
				openGroupMain(tst, a, group)
				tt := renderWorkspaceTester(tst, a)
				check("channels-group", tt, []cardGroundPoint{
					{"header", 800, 26},
					{"message body", 800, 500},
					{"right dock", 1220, 740},
					{"footer", 800, 816},
				})
			})

			tst.Run("channels-dm", func(tst *testing.T) {
				a, _, dm := newWorkspaceCardChannelsApp(tst, dark)
				main, ok := dm.MainTopic()
				if !ok {
					tst.Fatal("DM main topic missing")
				}
				a.selectTopic(dm.ID, main.ID)
				a.dockCollapsed = false
				a.dockWidth = dockWidth
				tt := renderWorkspaceTester(tst, a)
				check("channels-dm", tt, []cardGroundPoint{
					{"header", 800, 26},
					{"message body", 800, 500},
					{"right dock", 1220, 740},
					{"footer", 800, 816},
				})
			})

			tst.Run("bot-directory", func(tst *testing.T) {
				a, _, _ := newWorkspaceCardChannelsApp(tst, dark)
				a.channels.profilesModalOpen = true
				a.channels.cronOpen = false
				a.channels.revision++
				tt := renderWorkspaceTester(tst, a)
				check("bot-directory", tt, []cardGroundPoint{
					{"header", 800, 26},
					{"left master", 420, 700},
					{"right detail", 1200, 700},
					{"footer", 800, 816},
				})
			})

			tst.Run("cron", func(tst *testing.T) {
				a, group, _ := newWorkspaceCardChannelsApp(tst, dark)
				st := a.channels
				st.profilesModalOpen = false
				st.cronOpen = true
				st.cron.loaded = true
				st.cron.selectedID = "job-1"
				st.cron.jobs = []cron.Job{{
					ID:        "job-1",
					Name:      "demo",
					Enabled:   true,
					Schedule:  "0 9 * * *",
					ChannelID: group.ID,
					Mode:      cron.ModeMain,
					Prompt:    "Summarize service-a",
				}}
				st.cron.rev++
				st.revision++
				tt := renderWorkspaceTester(tst, a)
				check("cron", tt, []cardGroundPoint{
					{"header", 800, 26},
					{"body", 450, 700},
					{"footer", 800, 816},
				})
			})

			tst.Run("project-hub", func(tst *testing.T) {
				a, _, _ := newWorkspaceCardChannelsApp(tst, dark)
				a.switchMode(workspace.Projects)
				tt := renderWorkspaceTester(tst, a)
				check("project-hub", tt, []cardGroundPoint{
					{"header", 800, 26},
					{"body", 800, 500},
					{"footer", 800, 816},
				})
			})

			tst.Run("git-workbench", func(tst *testing.T) {
				a := newWorkspaceCardGitApp(tst, dark)
				tt := renderWorkspaceTester(tst, a)
				check("git-workbench", tt, []cardGroundPoint{
					{"header", 800, 26},
					{"body", 800, 500},
					{"footer", 800, 816},
				})
			})
		})
	}
}

func TestWorkspaceCardGroundSwitchesWithThemeAndPage(tst *testing.T) {
	a, group, _ := newWorkspaceCardChannelsApp(tst, false)
	openGroupMain(tst, a, group)
	tt := renderWorkspaceTester(tst, a)
	listPoints := []cardGroundPoint{{"list blank", 200, 600}}
	mainPoints := []cardGroundPoint{
		{"header", 800, 26},
		{"message body", 800, 500},
		{"right dock", 1220, 740},
		{"footer", 800, 816},
	}
	assertWorkspaceZone(tst, tt.Image(), "light group left list", groupListGroundBaseline(false), listPoints)
	assertWorkspaceZone(tst, tt.Image(), "light group main", groupMessageGroundBaseline(false), mainPoints)

	// Flip the theme on the same window and frame immediately.
	a.appearance = "dark"
	a.systemDark = true
	a.palette = PaletteFor("dark", true).onGround(a.terminalGround())
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()
	if homeNear(groupListGroundBaseline(false), groupListGroundBaseline(true)) ||
		homeNear(groupMessageGroundBaseline(false), groupMessageGroundBaseline(true)) {
		tst.Fatal("light and dark group chat baselines are indistinguishable")
	}
	assertWorkspaceZone(tst, tt.Image(), "dark group left list", groupListGroundBaseline(true), listPoints)
	assertWorkspaceZone(tst, tt.Image(), "dark group main", groupMessageGroundBaseline(true), mainPoints)

	// Switching page in the same window keeps the split and the dark ground.
	a.switchMode(workspace.Projects)
	tt.Frame()
	tt.Frame()
	projectPoints := []cardGroundPoint{
		{"project header", 800, 26},
		{"project body", 800, 500},
		{"project footer", 800, 816},
	}
	assertWorkspaceZone(tst, tt.Image(), "dark project left list", groupListGroundBaseline(true), listPoints)
	assertWorkspaceZone(tst, tt.Image(), "dark project main", groupMessageGroundBaseline(true), projectPoints)

	a.switchMode(workspace.Channels)
	openGroupMain(tst, a, group)
	tt.Frame()
	tt.Frame()
	channelPoints := []cardGroundPoint{
		{"channel header", 800, 26},
		{"message body", 800, 500},
		{"channel footer", 800, 816},
	}
	assertWorkspaceZone(tst, tt.Image(), "dark channel left list", groupListGroundBaseline(true), listPoints)
	assertWorkspaceZone(tst, tt.Image(), "dark channel main", groupMessageGroundBaseline(true), channelPoints)
}

func TestSettingsWindowSplitsListAndContentGrounds(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		dark := dark
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			settingsTestHome(tst)
			a := New()
			tst.Cleanup(a.closeChannels)
			setTestAppearance(a, dark)
			a.palette = PaletteFor("", dark).onGround(a.terminalGround())
			a.settingsValues = map[string]any{}
			a.settingsPage = 0
			tt := ui.NewTester(a.settingsWindowView, 1060, 720)
			if dark {
				tt.SetDark(true)
			}
			tt.Frame()
			tt.Frame()
			listPoints := []cardGroundPoint{{"nav blank", 110, 500}}
			mainPoints := []cardGroundPoint{
				{"top inset", 500, 10},
				{"content right margin", 1048, 400},
			}
			assertSettingsSplit(tst, tt, dark, listPoints, mainPoints)

			if !dark {
				a.appearance = "dark"
				a.systemDark = true
				a.palette = PaletteFor("dark", true).onGround(a.terminalGround())
				tt.SetDark(true)
				tt.Frame()
				tt.Frame()
				assertSettingsSplit(tst, tt, true, listPoints, mainPoints)
			}
		})
	}
}

func assertSettingsSplit(t *testing.T, tt *ui.Tester, dark bool, listPoints, mainPoints []cardGroundPoint) {
	t.Helper()
	img := tt.Image()
	assertWorkspaceZone(t, img, "settings left nav", groupListGroundBaseline(dark), listPoints)
	assertWorkspaceZone(t, img, "settings content", groupMessageGroundBaseline(dark), mainPoints)
	listPx := homePixel(img, listPoints[0].x, listPoints[0].y)
	mainPx := homePixel(img, mainPoints[0].x, mainPoints[0].y)
	assertSplitGrounds(t, dark, listPx, mainPx, themeLabel(dark)+" settings")
	t.Logf("%s settings: nav=%v content=%v", themeLabel(dark), listPx, mainPx)
}

func TestCodingWorkspaceKeepsItsOwnGround(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			a, group, _ := newWorkspaceCardChannelsApp(tst, dark)
			// A deliberately different terminal theme exposes accidental bleed
			// into a conversation or loss of the selected editor/terminal ground.
			a.setSettingsValues(map[string]any{"terminal": map[string]any{"themes": map[string]any{"light": "solarized-light", "dark": "solarized-dark"}}})
			a.palette = PaletteFor("", dark).onGround(a.terminalGround())
			term := hex(0xFDF6E3)
			if dark {
				term = hex(0x002B36)
			}
			if a.terminalGround() != term || homeNear(term, groupMessageGroundBaseline(dark)) {
				tst.Fatalf("custom terminal theme ground = %v, want isolated %v", a.terminalGround(), term)
			}
			openGroupMain(tst, a, group)
			tt := renderWorkspaceTester(tst, a)
			assertWorkspaceZone(tst, tt.Image(), "group main before code", groupMessageGroundBaseline(dark), []cardGroundPoint{
				{"message body", 800, 500},
				{"footer", 800, 816},
			})
			settle := func() { tt.Frame(); tt.Advance(paneSlideDuration); tt.Frame() }
			a.switchMode(workspace.Code)
			settle()
			if !a.centerChat() || a.workspaceCardGround() != groupMessageGroundBaseline(dark) {
				tst.Fatal("conversation-only Studio must use the Sage conversation ground")
			}
			// The composer occupies the app's central lower region; sample
			// its clear left margin, not the composer's surface.
			assertWorkspaceZone(tst, tt.Image(), "Studio conversation ground", groupMessageGroundBaseline(dark), []cardGroundPoint{{"left margin below composer", 400, 800}})
			// Real focused editor path: the first file switches the Studio
			// canvas from conversation ground to the chosen terminal theme.
			editorState := &editor.State{Buffer: editor.NewBuffer("fixture notes")}
			file := &readerTab{projectID: a.activeProject, path: "notes.txt", state: editorState, loaded: true}
			a.readerTabs = []*readerTab{file}
			a.activateReaderTab(file)
			settle()
			if a.centerChat() || a.workspaceCardGround() != term || a.readerActive != file {
				tst.Fatal("opening a file failed to preserve the coding workspace ground")
			}
			if editorState.Theme == nil || editorState.Theme.Background != term {
				tst.Fatalf("reader theme lost terminal ground: %+v", editorState.Theme)
			}
			assertWorkspaceZone(tst, tt.Image(), "Studio editor canvas", term, []cardGroundPoint{{"editor blank", 800, 500}, {"footer", 800, 806}})
			assertWorkspaceZone(tst, tt.Image(), "Studio drawer", a.palette.Drawer, []cardGroundPoint{{"blank", 200, 600}})

			// Expanding the Agent conversation returns to the Sage surface,
			// without replacing the file or mutating its selected theme.
			a.expandEditorAgent()
			settle()
			if !a.centerChat() || a.workspaceCardGround() != groupMessageGroundBaseline(dark) || a.readerActive != file {
				tst.Fatal("expanded Studio conversation lost its ground or reader")
			}
			assertWorkspaceZone(tst, tt.Image(), "expanded Studio conversation footer", groupMessageGroundBaseline(dark), []cardGroundPoint{{"footer", 800, 806}})

			// The retained Agent/terminal workspace still uses its chosen
			// theme. Measure inside its inset card, not on the outer desk.
			a.switchMode(workspace.Agent)
			settle()
			if a.workspaceCardGround() != term {
				tst.Fatalf("terminal workspace ground = %v, want %v", a.workspaceCardGround(), term)
			}
			if options := a.terminalOptions(); options.Theme == nil || options.Theme.Background != term {
				tst.Fatalf("live terminal options no longer use the chosen theme: %+v", options.Theme)
			}
			// Footer controls/text vary with the native font metrics (Intel
			// snapshots hit a tinted control at x=800). Sample the actual
			// blank left padding, before the row's 12pt content inset,
			// exactly as TestMiddleCardKeepsTheTerminalThemesGround does.
			// Both samples still require the literal custom terminal color.
			tt.MoveTo(ui.Point{X: 1, Y: 1})
			settle()
			footerX := int(a.resolvedRailWidth()+homeColumnGap) + 8
			footerY := 820 - int(cardInset) - int(statusBarHeight)/2
			assertWorkspaceZone(tst, tt.Image(), "terminal card", term, []cardGroundPoint{
				{"footer left padding", footerX, footerY - 2},
				{"footer left padding lower", footerX, footerY + 2},
			})
			assertWorkspaceZone(tst, tt.Image(), "terminal drawer", a.palette.Drawer, []cardGroundPoint{{"blank", 200, 600}})
			a.switchMode(workspace.Channels)
			openGroupMain(tst, a, group)
			settle()
			assertWorkspaceZone(tst, tt.Image(), "channels main after code", groupMessageGroundBaseline(dark), []cardGroundPoint{
				{"message body", 800, 500},
				{"right dock", 1220, 740},
				{"footer", 800, 816},
			})
		})
	}
}

func TestNoCompetingWorkspacePaneGrounds(tst *testing.T) {
	files := []string{
		"bot_directory_ui.go",
		"cron_ui.go",
		"dock.go",
		"channels_thread_drawer.go",
		"project_hub.go",
		"bg_tasks.go",
		"channels_ui.go",
	}
	forbidden := []string{
		"Background(p.SideFill)",
		"Background(a.palette.SideFill)",
		"Background(a.channelDockPalette().SideFill)",
		"Background(p.Canvas)",
		"chatBg",
		"listBg := p.Drawer",
		"workspaceContentGround",
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			tst.Fatal(err)
		}
		content := string(data)
		for _, token := range forbidden {
			if strings.Contains(content, token) {
				tst.Errorf("%s must not contain %q; non-code sub-views inherit the workspace card ground transparently", name, token)
			}
		}
	}
	design, err := os.ReadFile("settings_design.go")
	if err != nil {
		tst.Fatal(err)
	}
	designText := string(design)
	if !strings.Contains(designText, "workspaceContentGround(p), p.Drawer") {
		tst.Error("settings_design.go must map SettingsGround to the group chat message ground and SettingsSide to the list drawer")
	}
	for _, token := range []string{"p.SideFill", "terminalGround()"} {
		if strings.Contains(designText, token) {
			tst.Errorf("settings_design.go must not contain %q; settings uses the group chat two-zone grounds", token)
		}
	}
	nav, err := os.ReadFile("settings_view.go")
	if err != nil {
		tst.Fatal(err)
	}
	navText := string(nav)
	if !strings.Contains(navText, "Background(p.SettingsSide)") {
		tst.Error("settings_view.go must paint its navigation sidebar with the group chat list ground")
	}
	if !strings.Contains(navText, "Background(p.SettingsGround)") {
		tst.Error("settings_view.go must paint its content root with the group chat message ground")
	}
}

func TestChannelDockDividerAfterOpening(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			a, group, dm := newWorkspaceCardChannelsApp(tst, dark)
			main, _ := dm.MainTopic()
			a.selectTopic(dm.ID, main.ID)
			a.dockCollapsed = true
			tt := renderWorkspaceTester(tst, a)
			click := func(label string) {
				tst.Helper()
				if err := tt.Click(label); err != nil {
					tst.Fatal(err)
				}
				tt.Frame()
				tt.Advance(2 * paneSlideDuration)
				tt.Frame()
			}
			for i := 0; i < 2; i++ {
				if _, ok := tt.Find(t("调整右侧栏宽度", "Resize dock")); ok {
					tst.Fatal("hidden splitter is still active")
				}
				click(t("切换成员与群聊设置", "Toggle members & settings"))
				before := a.dockWidth
				// Crew is edge-to-edge; the Home workspace is an inset card.
				// The right dock's one-DIP splitter must sit at the actual slot
				// edge, not Home's eight-DIP inner margin.
				edge := float32(1280) - before - 1
				bounds, ok := tt.Find(t("调整右侧栏宽度", "Resize dock"))
				if !ok || math.Abs(float64(bounds.X-edge)) > 2 {
					tst.Fatalf("open splitter bounds=%v, want x=%v", bounds, edge)
				}
				if homeLineAt(tt.Image(), int(edge), 400, a.palette.Separator) < 0 {
					tst.Errorf("missing divider at %v", edge)
				}
				tt.Press(ui.Point{X: edge, Y: 400}, 0)
				tt.MoveTo(ui.Point{X: edge - 32, Y: 400})
				tt.Release(ui.Point{X: edge - 32, Y: 400})
				tt.Frame()
				if a.dockWidth != before+32 {
					tst.Fatalf("drag changed dock width from %v to %v, want %v", before, a.dockWidth, before+32)
				}
				if i == 0 {
					click(t("收起右栏", "Collapse the dock"))
					topic, _ := group.MainTopic()
					a.selectTopic(group.ID, topic.ID)
					tt.Frame()
				}
			}
		})
	}
}
