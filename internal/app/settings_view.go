package app

import (
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Settings window in DIPs, as the Swift app opens it. Fixed size: the settings
// are a form, not a workspace.
const (
	settingsWindowWidth          = 720
	settingsWindowHeight         = 640
	settingsNavWidth     float32 = 160
	settingsPagePadding  float32 = 20
	settingsTopInset     float32 = 52
)

// settingsOverlay answers ⌘, in the main window and keeps the settings window
// in step with settingsOpen.
func (a *App) settingsOverlay(c *ui.Context) {
	// The menu's Settings… item owns ⌘, once it is installed; before that (and in
	// the headless harness) the view answers it.
	if !a.platformReady && c.Shortcut(ui.Cmd, ui.KeyComma) {
		a.settingsOpen = !a.settingsOpen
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
		MinWidth:      settingsWindowWidth,
		MinHeight:     settingsWindowHeight,
		MaxWidth:      settingsWindowWidth,
		MaxHeight:     settingsWindowHeight,
		Content:       ui.View(a.settingsWindowView),
		// The window shows this until its content paints, and while a frame of
		// another appearance is still up: without it the system's own colour
		// flashes through a theme switch for a frame.
		BackgroundColor: a.settingsBackground(),
	})
	closeToHide(win, func() {
		a.settingsOpen = false
		a.syncSettingsWindow()
	})
	a.settingsWin = win
}

// settingsBackground is the colour the settings window paints before its first
// frame and between frames of a theme change.
func (a *App) settingsBackground() string {
	return colorCSS(a.palette.SettingsGround)
}

// WindowBackground is the main window's colour before its first frame and
// between frames of a theme change: the desk behind its cards.
func (a *App) windowBackground() string {
	return colorCSS(a.palette.Canvas)
}

// colorCSS writes a colour in the syntax a window background takes.
func colorCSS(c ui.Color) string {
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
func (a *App) SettingsViewForRender() func(c *ui.Context) { return a.settingsWindowView }

// settingsWindowView is the settings window's content: the page list beside the
// page, with a refused save shown under the page.
func (a *App) settingsWindowView(c *ui.Context) {
	if c.Shortcut(ui.Cmd, ui.KeyComma) || c.Shortcut(0, ui.KeyEscape) {
		a.settingsOpen = false
		a.syncSettingsWindow()
		return
	}
	a.settingsLoadOnce()
	if a.settingsPage < 0 || a.settingsPage >= len(settingsPages) {
		a.settingsPage = 0
	}
	// The window keeps the frame it last drew, and a hidden window is not asked
	// to draw again: a theme switched while this one was closed would show the
	// old colours until something else redrew it. Comparing what it painted
	// with the palette now addresses that wherever the theme was changed.
	if skin := a.settingsSkin(); skin != a.settingsPainted {
		a.settingsPainted = skin
		// Drawing is asked for, never done here: a frame may be built off the
		// main thread, where touching the window would wait on a loop that is
		// not running.
		if a.settingsShown && a.settingsWin != nil {
			a.settingsWin.Invalidate()
		}
	}
	p := a.palette
	// The window's controls — fields, buttons, steppers — take their colours from
	// this theme; without it they keep mygo's light defaults in a dark window.
	c.SetTheme(p.Theme())
	root := ui.Column(c).Width(settingsWindowWidth).Height(settingsWindowHeight).Background(p.SettingsGround)
	writeErr := ui.Local(root, "settings-write-error", func() string { return "" })
	root.Children(func() {
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.settingsNav(c)
			ui.Scroll(c).Grow(1).MinWidth(0).PaddingStart(settingsPagePadding).PaddingEnd(settingsPagePadding).PaddingY(settingsTopInset).Gap(16).Children(func() {
				a.settingsPageBody(c, writeErr)
			})
		})
		if *writeErr != "" {
			ui.Text(c, *writeErr).FontSize(11).TextColor(p.Red).PaddingStart(settingsPagePadding).PaddingY(8).SingleLine()
		}
	})
}

// settingsSkin is what a rendered frame depends on besides the page: when it
// changes, the last frame on screen is stale.
func (a *App) settingsSkin() string {
	p := a.palette
	return fmt.Sprintf("%v|%v|%v|%d|%t", p.Dark, p.SettingsGround, p.Ink, a.settingsPage, a.settingsOpen)
}

// settingsLoadOnce reads settings.json the first time the window opens. The
// Swift client may have written it since launch, so a fresh read is right.
func (a *App) settingsLoadOnce() {
	if a.settingsValues != nil {
		return
	}
	doc, err := a.settingsStore.Load()
	if err != nil {
		a.err = err.Error()
		a.settingsValues = map[string]any{}
		return
	}
	a.settingsValues = doc.Values
	a.applyLSP()
}

// settingsWrite patches settings.json and shows a refused write under the page.
// Patch keeps unknown keys and refuses the migration markers, which stay the
// client migration's business, never a form's.
func (a *App) settingsWrite(c *ui.Context, patch map[string]any, writeErr *string) {
	// The Agents page edits the scope that runs the agent: the server's own
	// settings for a remote project, the local file otherwise.
	if host := a.activeRemoteHost(); host != "" && settingsPages[a.settingsPage].key == "agents" {
		if _, err := a.patchRemoteSettings(host, patch); err != nil {
			*writeErr = t("保存到远端失败：", "Remote save failed: ") + err.Error()
			return
		}
		*writeErr = ""
		c.Invalidate()
		a.invalidateMainWindow()
		return
	}
	doc, err := a.settingsStore.Patch(patch)
	if err != nil {
		*writeErr = t("保存失败：", "Save failed: ") + err.Error()
		return
	}
	a.settingsValues = doc.Values
	currentRemoteSettings = doc.Values
	// The language servers are part of these values: a page that edits the
	// list has to reach the resolver and the open files before the next frame.
	// A running server holds the executable, arguments and environment it was
	// started with, so the open files ask again rather than keep a stale one.
	if _, touched := patch["lsp"]; touched {
		a.applyLSP()
		a.stopReaderLSP()
		a.retryReaderLSP()
	}
	if _, touched := patch["editor"]; touched {
		a.retryReaderLSP()
	}
	a.applyLanguage()
	if appearance, ok := doc.Values["appearance"].(string); ok {
		a.appearance = appearance
	}
	a.palette = PaletteFor(a.appearance, a.systemDark).onGround(a.terminalGround())
	a.applyWindowBackground()
	a.applySettingsBackground()
	a.applyTerminalTheme()
	a.applyTerminalCursor()
	// The Agent window's chord and its on switch live in these values: a change
	// has to claim or give back the shortcut now, not at the next launch.
	if _, touched := patch["floating"]; touched {
		a.setupFloating()
	}
	*writeErr = ""
	c.Invalidate()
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

func (a *App) settingsNav(c *ui.Context) {
	p := a.palette
	ui.Column(c).Width(settingsNavWidth).Shrink(0).PaddingY(40).PaddingStart(10).PaddingEnd(10).Gap(2).Background(p.SettingsSide).Children(func() {
		for i, page := range settingsPages {
			row := ui.Row(c).Height(30).PaddingStart(9).PaddingEnd(10).Radius(rowRadius).Gap(7).AlignItems(ui.Center)
			ink := p.Muted
			switch {
			case i == a.settingsPage:
				row.Background(p.Selection)
				ink = p.Ink
			case row.Hovered():
				row.Background(p.Hover)
			}
			row.Children(func() {
				if svg := Chrome(settingsPageIcon(page.key)); svg != nil {
					ui.Icon(c, svg).Size(16, 16).TextColor(ink)
				}
				ui.Text(c, page.title()).FontSize(13).TextColor(ink).Grow(1)
			})
			if row.Clicked() {
				a.settingsPage = i
			}
		}
	})
}

// settingsPageIcon names the sidebar glyph of each page; the Swift settings use
// the SF Symbols of the same meaning.
func settingsPageIcon(key string) string {
	switch key {
	case "general":
		return "gear"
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
	case "ai":
		return "sparkles"
	case "projects":
		return "folder"
	case "advanced":
		return "wrench"
	}
	return "gear"
}

// settingsValueMenu shows a choice as plain text with an up-down chevron; a
// click opens the choices, as the Swift settings' pop-up menus do.
func (a *App) settingsValueMenu(c *ui.Context, current string, choices []settingsChoice, pick func(value string)) {
	p := a.palette
	labels := settingsChoiceLabels(choices)
	row := ui.Row(c).PaddingY(3).PaddingStart(6).PaddingEnd(6).Radius(rowRadius).Gap(6).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(c, settingsChoiceLabel(choices, current)).FontSize(12.5).TextColor(p.Ink)
		if svg := Chrome("chevrons-up-down"); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.Muted)
		}
	})
	row.Menu(func(m *ui.Menu) {
		for _, label := range labels {
			if m.Item(label).Chosen() {
				if value, ok := settingsChoiceValue(choices, label); ok {
					pick(value)
				}
			}
		}
	})
}

// settingsGroup holds one page's rows in a single white container, as the
// Swift settings do.
func (a *App) settingsGroup(c *ui.Context, children func()) {
	a.settingsRows = 0
	ui.Column(c).Background(a.palette.Surface).Radius(panelRadius).Children(children)
}

func (a *App) settingsPageBody(c *ui.Context, writeErr *string) {
	switch settingsPages[a.settingsPage].key {
	case "general":
		a.settingsGeneralPage(c, writeErr)
	case "terminal":
		a.settingsTerminalPage(c, writeErr)
	case "editor":
		a.settingsEditorPage(c, writeErr)
	case "lsp":
		a.settingsLSPPage(c, writeErr)
	case "floating":
		a.settingsFloatingPage(c, writeErr)
	case "notifications":
		a.settingsNotificationsPage(c, writeErr)
	case "ai":
		a.settingsAIPage(c, writeErr)
	case "agents":
		a.settingsAgentsPage(c, writeErr)
	case "projects":
		a.settingsProjectsPage(c, writeErr)
	case "advanced":
		a.settingsAdvancedPage(c, writeErr)
	}
}

// settingsRow lays one setting out as the Swift settings do: the label on the
// left, the control on the right, a hairline under the row.
func (a *App) settingsRow(c *ui.Context, label, detail string, control func()) ui.Element {
	p := a.palette
	// The hairline sits above every row but the first, so the last row of a group has none.
	if a.settingsRows > 0 {
		ui.Box(c).Height(0.5).Background(p.Separator)
	}
	a.settingsRows++
	row := ui.Row(c).PaddingY(9).PaddingStart(14).PaddingEnd(14).MinHeight(36).Gap(12).AlignItems(ui.Center)
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, label).FontSize(13).TextColor(p.Ink).SingleLine().Ellipsis("…").Tooltip(label)
			if detail != "" {
				ui.Text(c, detail).FontSize(11).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
			}
		})
		control()
	})
	return row
}

func (a *App) settingsSelectField(c *ui.Context, label string, path []string, choices []settingsChoice, current string, encode func(string) any, writeErr *string) {
	a.settingsRow(c, label, "", func() {
		a.settingsValueMenu(c, current, choices, func(value string) {
			a.settingsWrite(c, settingsPatch(path, encode(value)), writeErr)
		})
	})
}

func (a *App) settingsToggle(c *ui.Context, label, detail string, path []string, def bool, writeErr *string) {
	value := settingsBool(a.settingsValues, def, path...)
	changed := false
	row := a.settingsRow(c, label, detail, func() {
		if ui.Switch(c, &value).Changed() {
			changed = true
			a.settingsWrite(c, settingsPatch(path, value), writeErr)
		}
	})
	// A click on the row's words flips the switch, as a settings row does.
	if !changed && row.Clicked() {
		value = !value
		a.settingsWrite(c, settingsPatch(path, value), writeErr)
	}
}

func (a *App) settingsTextField(c *ui.Context, label, detail, placeholder string, path []string, removeEmpty bool, writeErr *string) {
	value := settingsString(a.settingsValues, path...)
	a.settingsRow(c, label, detail, func() {
		if !ui.TextInput(c, &value).Placeholder(placeholder).Width(240).Background(a.palette.Surface).Border(1, a.palette.Edge).Radius(rowRadius).Changed() {
			return
		}
		var stored any = value
		if removeEmpty && value == "" {
			stored = nil
		}
		a.settingsWrite(c, settingsPatch(path, stored), writeErr)
	})
}

func (a *App) settingsStepper(c *ui.Context, label, detail string, path []string, def, lo, hi, step, scale float64, format string, writeErr *string) {
	value := settingsClamp(settingsFloat(a.settingsValues, def, path...), lo, hi)
	a.settingsRow(c, label, detail, func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(format, value*scale)).FontSize(12).TextColor(a.palette.Muted).MinWidth(52)
			if ui.Stepper(c, &value, lo, hi, step).Changed() {
				a.settingsWrite(c, settingsPatch(path, value), writeErr)
			}
		})
	})
}

func (a *App) settingsIntStepper(c *ui.Context, label, detail string, path []string, def, lo, hi, step int, suffix string, writeErr *string) {
	value := settingsClamp(float64(settingsInt(a.settingsValues, def, path...)), float64(lo), float64(hi))
	a.settingsRow(c, label, detail, func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%d%s", int(value), suffix)).FontSize(12).TextColor(a.palette.Muted).MinWidth(52)
			if ui.Stepper(c, &value, float64(lo), float64(hi), float64(step)).Changed() {
				a.settingsWrite(c, settingsPatch(path, int(value)), writeErr)
			}
		})
	})
}

// settingsSectionTitle heads a group that sits outside any container.
func (a *App) settingsSectionTitle(c *ui.Context, title string) {
	ui.Text(c, title).FontSize(11).TextColor(a.palette.Label)
}

// settingsFooter is the note under a group, in the Swift settings' footer style.
func (a *App) settingsFooter(c *ui.Context, note string) {
	ui.Text(c, note).FontSize(11).TextColor(a.palette.Faint).MaxLines(2).PaddingStart(2)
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
func (a *App) settingsBackButton(c *ui.Context, label string, run func()) {
	p := a.palette
	button := ui.Row(c).Height(24).PaddingStart(7).PaddingEnd(10).Radius(6).Gap(4).
		AlignItems(ui.Center).Label(t("返回", "Back"))
	if button.Hovered() {
		button.Background(p.Hover)
	}
	button.Children(func() {
		if svg := Chrome("chevron-left"); svg != nil {
			ui.Box(c).Width(12).Height(12).Center().Children(func() {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
			})
		}
		ui.Text(c, label).FontSize(12).TextColor(p.Muted)
	})
	if button.Clicked() {
		run()
	}
}
