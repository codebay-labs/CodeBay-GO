package app

import (
	"context"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Settings window in DIPs, following the settings design: a 220px sidebar
// beside a 1060×720 window.
const (
	settingsWindowWidth             = 980
	settingsWindowHeight            = 720
	settingsWindowMinWidth          = 780
	settingsWindowMinHeight         = 560
	settingsNavWidth        float32 = 210
	settingsLSPListWidth    float32 = 220
	settingsPagePadding     float32 = 22
	settingsTopInset        float32 = 53
	settingsPageMaxWidth    float32 = 930
)

// settingsOverlay answers ⌘, in the main window and keeps the settings window
// in step with settingsOpen.
func (a *App) settingsOverlay() {
	// The menu's Settings… item owns ⌘, once it is installed; before that (and in
	// the headless harness) the view answers it.

	if !a.platformReady {
		ui.Shortcut(ui.Cmd, ui.KeyComma, func() {
			if a.settingsOpen {
				a.closeSettings()
			} else {
				a.openSettings()
			}
		})
	}
	a.syncSettingsWindow()
}

// setupSettings creates the settings window hidden. Call it once the main window exists.
func (a *App) setupSettings() {
	if a.settingsWin != nil || a.win == nil {
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         t("设置", "Settings"),
		TitleBarStyle: mygo.TitleBarHidden,
		Hidden:        true,
		Width:         settingsWindowWidth,
		Height:        settingsWindowHeight,
		MinWidth:      settingsWindowMinWidth,
		MinHeight:     settingsWindowMinHeight,
		Content:       ui.View(a.settingsWindowView),
		// The window shows this until its content paints, and while a frame of
		// another appearance is still up: without it the system's own colour
		// flashes through a theme switch for a frame.
		BackgroundColor: a.settingsBackground(),
	})
	closeToHide(win, a.closeSettings)
	a.settingsWin = win
}

// settingsBackground is the colour the settings window paints before its first
// frame and between frames of a theme change.
func (a *App) settingsBackground() string {
	return colorCSS(a.settingsPalette().SettingsGround)
}

// WindowBackground is the main window's colour before its first frame and
// between frames of a theme change: the desk behind its cards.
func (a *App) windowBackground() string {
	return colorCSS(a.palette.Canvas)
}

// colorCSS writes a colour in the syntax a window background takes.
func colorCSS(c s.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

// applySettingsBackground gives the window the colour it shows before its first
// frame, and between frames of a theme change: without one the system's own
// colour flashes through a switch. Main thread only.
func (a *App) applySettingsBackground() {
	if a.settingsWin == nil {
		return
	}
	if color := a.settingsBackground(); color != a.settingsBackgroundSet {
		a.settingsBackgroundSet = color
		_ = a.settingsWin.SetBackgroundColor(color)
	}
}

// applyWindowBackground gives the main window the colour it shows before a
// frame of the current appearance: a switch that left the previous one there
// would flash at the window's edges. Main thread only.
func (a *App) applyWindowBackground() {
	if a.win == nil {
		return
	}
	if color := a.windowBackground(); color != a.windowPainted {
		a.windowPainted = color
		_ = a.win.SetBackgroundColor(color)
	}
}

// openSettings brings the settings window up, raising it when it is already
// open: a second press must not leave it behind the main window.
func (a *App) openSettings() {
	if !a.settingsOpen {
		a.selectAgentMachine("")
		if a.settingsPage == settingsPageIndex("inbox") {
			*settingsLocal(a, "workspace-inbox-approvals", func() bool { return false }) = false
		}
	}
	a.showSettings()
}

// Public management shortcuts share the Settings window. Operation-specific
// editors/confirmations stay owned by that window and are dismissed on exit.
func (a *App) openSettingsPage(key string) {
	page := settingsPageIndex(key)
	if a.pairingUI != nil && a.pairingUI.open && !a.pairingUI.settingsOwner {
		a.closePairingPopover()
	}
	if a.daemonUI != nil && a.daemonUI.open {
		a.daemonUI.open = false
		a.daemonUI.confirmRestart = false
	}
	if a.quota != nil && a.quota.open {
		a.quota.open = false
		a.quota.editing = false
		a.quota.managing = false
	}
	if m := a.bgTaskState(); m.open {
		a.closeDesktopCenter()
	}
	a.navigateSettingsPage(page)
	a.showSettings()
	a.refreshModel()
}

func (a *App) openQuotaSettings() {
	host := ""
	if p, ok := a.project(a.activeProject); ok {
		host = strings.TrimSpace(p.Remote)
	}
	a.showQuotaSettingsForHost(host)
}

func (a *App) showQuotaSettingsForHost(host string) {
	st := a.quotaState()
	if st.scopeHost != host {
		a.closeSettingsQuotaEditor()
	}
	st.scopeHost = host
	a.openSettingsPage("quota")
	// A navigation shortcut hydrates daemon-owned cache/configuration; use the
	// explicit refresh control for new provider queries.
	if st.snapshots[host].UpdatedAt == 0 && !st.loading[host] {
		a.refreshQuotaCached(host)
	}
}

func (a *App) openBackgroundSettings(tab bgPanelTab) {
	t := settingsLocal(a, "workspace-task-tab", func() string { return "tasks" })
	*t = "tasks"
	if tab == bgTabLogs {
		*t = "logs"
		a.bgTaskState().unreadErrors = 0
	}
	a.openSettingsPage("tasks")
}

func (a *App) navigateSettingsPage(page int) {
	if a.settingsPage != page {
		if page == settingsPageIndex("inbox") {
			*settingsLocal(a, "workspace-inbox-approvals", func() bool { return false }) = false
		}
		a.closeSettingsPairingPopover()
		a.closeSettingsQuotaEditor()
		if a.daemonUI != nil && !a.daemonUI.open {
			a.daemonUI.confirmRestart = false
		}
	}
	a.settingsPage = page
	a.settingsSearch = ""
	a.agentDetail = ""
	if page == settingsPageIndex("agents") {
		a.selectAgentMachine("")
	}
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
}

func (a *App) showSettings() {
	a.settingsOpen = true
	a.applySettingsBackground()
	if a.settingsWin != nil && a.settingsShown {
		a.settingsWin.Invalidate()
		a.settingsWin.Show()
		a.settingsWin.Focus()
		return
	}
	a.syncSettingsWindow()
}

// syncSettingsWindow shows or hides the settings window to match settingsOpen.
func (a *App) syncSettingsWindow() {
	if a.settingsWin == nil || a.settingsShown == a.settingsOpen {
		return
	}
	if a.settingsOpen {
		// AppKit paints hidden windows too, so the frame this window shows on
		// appearing is the one it drew while it was hidden — with the palette of
		// then. A theme switched in the meantime would flash for one frame;
		// drawing it now with the current colours is what removes that.
		a.settingsWin.Invalidate()
		a.settingsWin.Show()
		a.settingsWin.Focus()
	} else {
		a.settingsWin.Hide()
	}
	a.settingsShown = a.settingsOpen
}

// SettingsViewForRender is the settings window's content, for the headless renderer.
func (a *App) SettingsViewForRender() func() { return a.settingsWindowView }

// SettingsWindowSize is the settings window's content size, for the headless renderer.
func (a *App) SettingsWindowSize() (int, int) {
	return int(settingsWindowWidth), int(settingsWindowHeight)
}

func (a *App) closeSettings() {
	a.closeSettingsPairingPopover()
	a.closeSettingsQuotaEditor()
	if a.daemonUI != nil && !a.daemonUI.open {
		a.daemonUI.confirmRestart = false
	}
	a.settingsOpen = false
	a.syncSettingsWindow()
}

func (a *App) settingsWindowFocused() bool {
	return a.settingsOpen && a.settingsShown && a.settingsWin != nil && a.settingsWin.IsFocused()
}

// settingsWindowView is the settings window's content: sidebar, page, search
// dropdown and the settings.json dialog.
func (a *App) settingsWindowView() {
	ui.Shortcut(ui.Cmd, ui.KeyComma, a.closeSettings)
	ui.Shortcut(ui.Cmd, ui.KeyW, a.closeSettings)
	ui.Shortcut(0, ui.KeyEscape, func() {
		switch {
		case a.settingsJSONOpen:
			a.settingsJSONOpen = false
		case settingsPages[a.settingsPage].key == "agents" && a.agentDetail != "":
			a.agentDetail = ""
		case a.settingsSearch != "":
			a.settingsSearch = ""
		default:
			a.closeSettings()
			return
		}
	})
	a.settingsLoadOnce()
	if a.settingsPage < 0 || a.settingsPage >= len(settingsPages) {
		a.settingsPage = 0
	}
	writeErr := settingsLocal(a, "settings-write-error", func() string { return "" })
	// Track structural changes without remounting fields on every keystroke.
	type layout struct {
		skin, detail, language, err string
		install, versions           string
		json                        bool
		draft, installs, rev        int
	}
	revision := 0
	read := func() layout {
		install := fmt.Sprintf("%p|%t|%t|%s", a.lspInstallSpec, a.lspInstallBusy, a.lspInstallFailed, a.lspInstallStatus)
		return layout{a.settingsSkin(), a.agentDetail, a.lspSelected, *writeErr, install, a.agentVersionsKey(), a.settingsJSONOpen, a.lspDraftGen, a.agentInstallGen, revision}
	}
	state := ui.NewSignal(read())
	refresh := settingsLocal(a, "settings-refresh", func() func() { return nil })
	*refresh = func() { revision++; state.Set(read()) }
	ui.OnCleanup(func() { *refresh = nil })
	ui.OnFrame(func(ui.Frame) bool { state.Set(read()); return true })
	ui.DynamicOn(state.Get, func(_ layout) { a.settingsContent(writeErr) })
	a.settingsPairingPopover()
	a.settingsQuotaEditorDialog()
}

func (a *App) settingsContent(writeErr *string) {
	c := ui.Current()
	a.settingsPainted = a.settingsSkin()
	p := a.settingsPalette()
	// The window's controls — fields, buttons, steppers — take their colours from
	// this theme; without it they keep mygo's light defaults in a dark window.
	c.SetTheme(p.Theme())
	search := bindUI(&a.settingsSearch)
	root := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.SettingsGround))
	root.Children(func() {
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			a.settingsNav(writeErr, search)
			ui.Box().Style(s.Width(1), s.NoShrink(true), s.Background(p.Hairline))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				a.settingsContentHeader()
				if settingsPages[a.settingsPage].key == "lsp" {
					// The language servers page is a master-detail view: the list and
					// the detail pane scroll on their own, so the page itself must not
					// sit inside the page-wide scroll.
					ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(20, 0, 22, 0), s.PaddingStart(settingsPagePadding), s.PaddingEnd(settingsPagePadding), s.Gap(panelBlockGap)).Children(func() {
						a.settingsLSPPage(writeErr)
					})
					return
				}
				scroll := settingsLocal(a, "settings-scroll:"+settingsPages[a.settingsPage].key, ui.NewScrollState)
				ui.ScrollView().TrackScroll(*scroll).Style(s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(20, 0, 22, 0), s.PaddingStart(settingsPagePadding), s.PaddingEnd(settingsPagePadding)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.MaxWidth(settingsPageMaxWidth), s.Gap(19)).Children(func() {
						a.settingsPageBody(writeErr)
					})
				})
			})
		})
		if *writeErr != "" {
			ui.Text(*writeErr).Style(s.FontSize(11), s.TextColor(p.Red), s.PaddingStart(settingsNavWidth+settingsPagePadding), s.PaddingY(8), s.SingleLine(true))
		}
	})
	a.settingsJSONDialog()
	a.errorToasts()
}

func (a *App) settingsContentHeader() {
	p := a.settingsPalette()
	page := settingsPages[a.settingsPage]
	ui.Row().Style(s.Width(s.Fill), s.Height(settingsTopInset), s.NoShrink(true), s.Padding(0, 16, 0, 20), s.Gap(9), s.Align(s.Center)).DragWindow().Children(func() {
		if svg := Chrome(settingsPageIcon(page.key)); svg != nil {
			ui.Icon(svg).Style(s.Width(18), s.Height(18), s.TextColor(p.Muted))
		}
		ui.Text(settingsDisplayTitle(page)).Style(s.FontSize(16), s.FontWeight(550), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		a.desktopTopButton("x", t("关闭设置", "Close settings"), false, a.closeSettings)
	})
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
}

// settingsSkin is what a rendered frame depends on besides the page: when it
// changes, the last frame on screen is stale.
func (a *App) settingsSkin() string {
	p := a.settingsPalette()
	return fmt.Sprintf("%v|%v|%v|%d|%t", p.Dark, p.SettingsGround, p.Ink, a.settingsPage, a.settingsOpen)
}

// settingsLoadOnce reads the settings tree from the daemon the first time the
// window opens. The Swift client may have written it since launch, so a fresh
// read is right.
func (a *App) settingsLoadOnce() {
	if a.settingsValues != nil {
		return
	}
	// The tray and the hidden settings window are created while cold startup
	// is still waiting for the daemon. Leave settings uninitialized until a
	// real snapshot is available; this is expected, not a system error.
	if (a.daemonStarting || a.daemonUnavailable) && !a.daemonAvailable() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	values, err := a.loadSettingsValues(ctx)
	if err != nil {
		a.err = err.Error()
		a.setSettingsValues(map[string]any{})
		return
	}
	a.setSettingsValues(values)
	a.applyLSP()
	a.applyUpdateProxy()
}

// settingsWrite patches settings.json and shows a refused write under the page.
// Patch keeps unknown keys and refuses the migration markers, which stay the
// client migration's business, never a form's.
func (a *App) settingsWrite(patch map[string]any, writeErr *string) {
	a.persistSettings(patch, writeErr)
	a.refreshSettings()
}

func (a *App) refreshSettings() {
	if refresh, ok := a.uiSt().settingsValues["settings-refresh"].(*func()); ok && *refresh != nil {
		(*refresh)()
	}
}

// Keep the active text editor mounted while it is composing or typing.
func (a *App) persistSettings(patch map[string]any, writeErr *string) {
	host := ""
	if settingsPages[a.settingsPage].key == "agents" && (patch["agents"] != nil || patch["defaultSessionAgent"] != nil || patch["packageMirror"] != nil) {
		host = a.agentEditor.host
	}
	if host != "" {
		if _, err := a.patchRemoteSettings(host, patch); err != nil {
			*writeErr = t("保存到远端失败：", "Remote save failed: ") + err.Error()
			return
		}
		*writeErr = ""
		a.coverStartKey = ""
		a.coverError = ""
		if a.settingsWin != nil {
			a.settingsWin.Invalidate()
		}
		a.invalidateMainWindow()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	values, err := a.patchSettingsValues(ctx, patch)
	cancel()
	if err != nil {
		*writeErr = t("保存失败：", "Save failed: ") + err.Error()
		return
	}
	a.setSettingsValues(values)
	// An agent enabled here must re-arm the empty page's pre-start, whose key
	// may still hold an earlier refusal.
	a.coverStartKey = ""
	a.coverError = ""
	// The language servers are part of these values: a page that edits the
	// list has to reach the resolver and the open files before the next frame.
	// A running server holds the executable, arguments and environment it was
	// started with, so the open files ask again rather than keep a stale one.
	if _, touched := patch["lsp"]; touched {
		go func() {
			if err := a.daemonCallNow(protocol.MethodLSPReload, struct{}{}, nil); err == nil {
				a.post(func() { a.syncLSPStates(); a.retryReaderLSP() })
			}
		}()
		a.applyLSP()
		a.stopReaderLSP()
		a.retryReaderLSP()
	}
	if _, touched := patch["editor"]; touched {
		a.retryReaderLSP()
	}
	if _, touched := patch["ui"]; touched {
		a.syncChannelTimeline()
		a.notifyChannelsUI()
	}
	a.applyLanguage()
	a.applyUpdateProxy()
	if appearance, ok := values["appearance"].(string); ok {
		a.appearance = appearance
	}
	a.palette = PaletteFor(a.appearance, a.systemDark).onGround(a.terminalGround())
	a.applyWindowBackground()
	a.applySettingsBackground()
	a.applyTerminalTheme()
	*writeErr = ""
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
	// The settings window has its own surface: the main window holds the theme,
	// the palette and the terminal colours just changed, so it is redrawn here
	// rather than at the next tick — the user sees the choice apply at once.
	a.invalidateMainWindow()
}

// invalidateMainWindow asks the main window for one frame after a change made
// outside it, such as a settings write.
func (a *App) invalidateMainWindow() {
	if a.win != nil {
		a.win.Invalidate()
	}
}

// settingsNav groups real workspace tools, preferences and activity exactly
// as the Soft9 settings shell, with filtering in the list itself.
func (a *App) settingsNav(writeErr *string, query *ui.Signal[string]) {
	p := a.settingsPalette()
	ui.Column().Style(s.Width(settingsNavWidth), s.NoShrink(true), s.Background(p.SettingsSide)).Children(func() {
		ui.Row().Style(s.Height(settingsTopInset), s.PaddingStart(80), s.PaddingEnd(10), s.Align(s.Center)).DragWindow().Children(func() {
			ui.Text(t("设置", "Settings")).Label("CodeBay Go").Style(s.FontSize(18), s.FontWeight(600), s.TextColor(p.Ink))
		})
		ui.Column().Style(s.Padding(0, 12, 8, 12)).Children(func() {
			panelSearchRow(p, func() {
				ui.TextInputBase(query).Placeholder(t("搜索设置", "Search settings")).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0))
			})
		})
		ui.ScrollView().TrackScroll(a.scrollState("settings-navigation")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(0, 10, 8, 10)).Children(func() {
			ui.DynamicOn(query.Get, func(q string) {
				needle := strings.TrimSpace(q)
				matched := map[int]bool{}
				for _, hit := range settingsSearchResults(needle) {
					matched[hit.page] = true
				}
				shown := 0
				for _, group := range settingsNavigationGroups() {
					has := false
					for _, key := range group.keys {
						idx := settingsPageIndex(key)
						if needle == "" || matched[idx] || strings.Contains(strings.ToLower(settingsDisplayTitle(settingsPages[idx])), strings.ToLower(needle)) {
							has = true
							break
						}
					}
					if !has {
						continue
					}
					ui.Text(group.title).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.Muted), s.Padding(8, 8, 3, 8))
					for _, key := range group.keys {
						idx := settingsPageIndex(key)
						page := settingsPages[idx]
						if needle != "" && !matched[idx] && !strings.Contains(strings.ToLower(settingsDisplayTitle(page)), strings.ToLower(needle)) {
							continue
						}
						shown++
						ink, weight := p.Ink, s.FontWeight(400)
						row := ui.Row().Key("settings-nav:"+key).Label(page.title()).Style(s.Height(29), s.Padding(0, 8), s.Gap(8), s.Radius(6), s.Align(s.Center), s.NoShrink(true))
						if idx == a.settingsPage {
							row.Style(s.Background(p.Selection))
							weight = s.FontWeight(500)
						} else {
							row.Style(s.Hover(s.Background(p.Hover)))
						}
						row.Children(func() {
							if svg := Chrome(settingsPageIcon(key)); svg != nil {
								ui.Icon(svg).Style(s.Width(15), s.Height(15), s.TextColor(p.Muted), s.NoShrink(true))
							}
							ui.Text(settingsDisplayTitle(page)).Style(s.FontSize(13), weight, s.TextColor(ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
						})
						row.OnClick(func() { a.navigateSettingsPage(idx) })
					}
				}
				if shown == 0 {
					ui.Text(t("没有匹配项", "No matching settings")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(12, 8))
				}
			})
		})
		ui.Column().Style(s.Padding(0, 10, 10, 10), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				themeIcon, themeLabel := "moon", t("深色", "Dark")
				if p.Dark {
					themeIcon, themeLabel = "sun", t("浅色", "Light")
				}
				a.settingsButtonImpl(themeIcon, themeLabel, "ghost", true).OnClick(func() {
					target := "dark"
					if p.Dark {
						target = "light"
					}
					a.settingsWrite(settingsPatch([]string{"appearance"}, target), writeErr)
				})
				a.settingsButtonImpl("code", "JSON", "ghost", true).OnClick(func() { a.settingsJSONOpen = !a.settingsJSONOpen })
			})
		})
	})
}

// settingsPageIcon names the sidebar glyph of each page; the Swift settings use
// the SF Symbols of the same meaning.
func settingsPageIcon(key string) string {
	switch key {
	case "general":
		return "gear"
	case "daemon":
		return "power"
	case "mesh":
		return "workflow"
	case "pairing":
		return "smartphone"
	case "quota":
		return "gauge"
	case "tasks":
		return "file-clock"
	case "inbox":
		return "bell"
	case "agents":
		return "cpu"
	case "terminal":
		return "terminal"
	case "editor":
		return "pencil"
	case "lsp":
		return "stack"
	case "notifications":
		return "bell"
	case "im":
		return "channels"
	case "chat":
		return "message-circle"
	case "ai":
		return "sparkles"
	case "projects":
		return "folder"
	case "advanced":
		return "wrench"
	}
	return "gear"
}

// settingsValueMenu shows a choice in a bordered select field; a click opens
// the choices.
func (a *App) settingsValueMenu(current string, choices []settingsChoice, pick func(value string)) {
	p := a.settingsPalette()
	labels := settingsChoiceLabels(choices)
	row := ui.Row().Style(s.Height(panelControlHeight), s.PaddingStart(9), s.PaddingEnd(9), modalFieldStyle(p), s.Gap(6), s.Align(s.Center))
	row.Children(func() {
		ui.Text(settingsChoiceLabel(choices, current)).Style(s.FontSize(12.5), s.TextColor(p.Ink), s.SingleLine(true))
		if svg := Chrome("chevrons-up-down"); svg != nil {
			ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Muted))
		}
	})
	row.Menu(func(m *ui.Menu) {
		for _, label := range labels {
			m.Item(label).OnClick(func() {
				if value, ok := settingsChoiceValue(choices, label); ok {
					pick(value)
				}
			})
		}
	})
}

// settingsGroup holds one page's rows in a single card.
func (a *App) settingsGroup(children func()) {
	a.settingsCard(children)
}

func (a *App) settingsPageBody(writeErr *string) {
	switch settingsPages[a.settingsPage].key {
	case "general":
		a.settingsGeneralPage(writeErr)
	case "terminal":
		a.settingsTerminalPage(writeErr)
	case "editor":
		a.settingsEditorPage(writeErr)
	case "lsp":
		a.settingsLSPPage(writeErr)
	case "notifications":
		a.settingsNotificationsPage(writeErr)
	case "im":
		a.settingsIMPage()
	case "chat":
		a.settingsChatPage(writeErr)
	case "ai":
		a.settingsAIPage(writeErr)
	case "agents":
		a.settingsAgentsPage(writeErr)
	case "projects":
		a.settingsProjectsPage(writeErr)
	case "advanced":
		a.settingsAdvancedPage(writeErr)
	case "daemon", "mesh", "pairing", "quota", "tasks", "inbox":
		a.settingsWorkspacePage(settingsPages[a.settingsPage].key)
	}
}

// settingsRow lays one setting out: label and description on the left, the
// control on the right, a hairline above every row but the first.
func (a *App) settingsRow(label, detail string, control func()) ui.Element {
	p := a.settingsPalette()
	if a.settingsRows > 0 {
		ui.Box().Style(s.Height(1), s.Background(p.Hairline), s.Margin(0, 13))
	}
	a.settingsRows++
	row := ui.Row().Style(s.Padding(12, 13), s.MinHeight(46), s.Gap(9), s.Align(s.Center), s.Wrap(true))
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(120), s.Gap(4)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(550), s.TextColor(p.Ink), s.MaxLines(2), s.Ellipsis("…")).Tooltip(label)
			if detail != "" {
				ui.Text(detail).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.MaxLines(2), s.Ellipsis("…"))
			}
		})
		if control != nil {
			control()
		}
	})
	return row
}

func (a *App) settingsSelectField(label string, path []string, choices []settingsChoice, current string, encode func(string) any, writeErr *string) {
	a.settingsRow(label, "", func() {
		a.settingsValueMenu(current, choices, func(value string) {
			a.settingsWrite(settingsPatch(path, encode(value)), writeErr)
		})
	})
}

func (a *App) settingsToggle(label, detail string, path []string, def bool, writeErr *string) {
	value := settingsBool(a.settingsValues, def, path...)
	changed := false
	row := a.settingsRow(label, detail, func() {
		a.settingsSwitch(&value).OnChange(func() {
			changed = true
			a.settingsWrite(settingsPatch(path, value), writeErr)
		})
	})
	// A click on the row's words flips the switch, as a settings row does.
	row.OnClick(func() {
		if !changed {
			value = !value
			a.settingsWrite(settingsPatch(path, value), writeErr)
		}
	})
}

func (a *App) settingsTextField(label, detail, placeholder string, path []string, removeEmpty bool, writeErr *string) {
	value := settingsString(a.settingsValues, path...)
	a.settingsRow(label, detail, func() {
		a.settingsInput(&value, placeholder, 240).OnChange(func() {
			var stored any = value
			if removeEmpty && value == "" {
				stored = nil
			}
			a.persistSettings(settingsPatch(path, stored), writeErr)
		})
	})
}

func (a *App) settingsStepper(label, detail string, path []string, def, lo, hi, step, scale float64, format string, writeErr *string) {
	value := settingsClamp(settingsFloat(a.settingsValues, def, path...), lo, hi)
	p := a.settingsPalette()
	a.settingsRow(label, detail, func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Textf(format, value*scale).Style(s.FontSize(12), s.TextColor(p.Muted), s.MinWidth(52))
			v := bindUI(&value)
			ui.Stepper(v, lo, hi, step).OnChange(func() {
				value = v.Peek()
				a.settingsWrite(settingsPatch(path, value), writeErr)
			})
		})
	})
}

func (a *App) settingsIntStepper(label, detail string, path []string, def, lo, hi, step int, suffix string, writeErr *string) {
	value := settingsClamp(float64(settingsInt(a.settingsValues, def, path...)), float64(lo), float64(hi))
	p := a.settingsPalette()
	a.settingsRow(label, detail, func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Textf("%d%s", int(value), suffix).Style(s.FontSize(12), s.TextColor(p.Muted), s.MinWidth(52))
			v := bindUI(&value)
			ui.Stepper(v, float64(lo), float64(hi), float64(step)).OnChange(func() {
				value = v.Peek()
				a.settingsWrite(settingsPatch(path, int(value)), writeErr)
			})
		})
	})
}

// settingsSectionTitle heads a group that sits outside any container.
func (a *App) settingsSectionTitle(title string) {
	ui.Text(title).Style(panelSection(a.settingsPalette().Ink))
}

// settingsFooter is the note under a group, in the design's footnote style.
func (a *App) settingsFooter(note string) {
	ui.Text(note).Style(s.FontSize(11.5), s.TextColor(a.settingsPalette().Faint), s.MaxLines(3), s.PaddingStart(2))
}

// OpenAgentDetailForRender opens one agent's sub-page, for the headless renderer.
func (a *App) OpenAgentDetailForRender(kind string) { a.agentDetail = kind }

// CloseAgentDetailForRender returns to the agent list.
func (a *App) CloseAgentDetailForRender() { a.agentDetail = "" }

// settingsDialogWindow is the window a dialog opened from Settings attaches to:
// the settings window while it is up, so answering a panel does not hand the
// main window the focus.
func (a *App) settingsDialogWindow() *mygo.Window {
	if a.settingsWin != nil && a.settingsShown {
		return a.settingsWin
	}
	return a.win
}

// afterSettingsDialog puts the settings window back in front once a panel closes.
func (a *App) afterSettingsDialog() {
	if a.settingsOpen {
		a.openSettings()
	}
}

// openExternal hands a URL to the browser: Settings links are documents, not
// session deep links.
func (a *App) openExternal(url string) {
	if url == "" {
		return
	}
	if err := mygo.Shell.OpenExternal(url); err != nil {
		a.openSettings()
	}
	a.afterSettingsDialog()
}

// settingsBackButton is the "back to the list" control of a drilled-in page: a
// chevron and a word in one hit area, both centred on the row.
func (a *App) settingsBackButton(label string, run func()) {
	p := a.settingsPalette()
	button := ui.Row().Style(s.Height(26), s.PaddingStart(7), s.PaddingEnd(10), s.Radius(panelControlRadius), s.Gap(4), s.Align(s.Center)).Label(t("返回", "Back"))
	button.Style(s.Hover(s.Background(p.Hover)))
	button.Children(func() {
		if svg := Chrome("chevron-left"); svg != nil {
			ui.Box().Style(s.Width(12), s.Height(12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
			})
		}
		ui.Text(label).Style(s.FontSize(12), s.TextColor(p.Muted))
	})
	button.OnClick(func() {
		run()
	})
}

func settingsLocal[T any](a *App, key string, init func() T) *T {
	st := a.uiSt()
	if st.settingsValues == nil {
		st.settingsValues = map[string]any{}
	}
	if v, ok := st.settingsValues[key].(*T); ok {
		return v
	}
	for _, prefix := range []string{"lsp-server-draft:", "lsp-language-draft:", "settings-agent-installs-"} {
		if strings.HasPrefix(key, prefix) {
			for old := range st.settingsValues {
				if strings.HasPrefix(old, prefix) {
					delete(st.settingsValues, old)
				}
			}
		}
	}
	v := init()
	st.settingsValues[key] = &v
	return &v
}
