package app

import (
	"fmt"

	"github.com/egoist/mygo"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The quit confirmation's sizes, in DIPs: a card the width a macOS alert has,
// with the room around it that its shadow needs.
const (
	quitDialogWidth   float32 = 440
	quitDialogHeight  float32 = 236
	quitDialogCorner  float32 = 22
	quitDialogPadding float32 = 24
	quitIconSize      float32 = 48
	quitButtonHeight  float32 = 44
	quitButtonCorner  float32 = 12
	// quitDialogShadow is the room around the card: the window is transparent
	// and the card's shadow is drawn inside it, so the window is larger than the
	// card by this on every side.
	quitDialogShadow float32 = 48
)

// quitDialogSize is the window's size: the card, and the shadow's room.
func quitDialogSize() (int, int) {
	return int(quitDialogWidth + 2*quitDialogShadow), int(quitDialogHeight + 2*quitDialogShadow)
}

// quitChoice is the answer the confirmation was closed with.
type quitChoice int

const (
	// quitChoiceNone is a confirmation that has not been answered.
	quitChoiceNone quitChoice = iota
	// quitChoiceCancel leaves the app running.
	quitChoiceCancel
	// quitChoiceBackground quits, and leaves the sessions to the daemon.
	quitChoiceBackground
	// quitChoiceEnd ends the sessions and quits.
	quitChoiceEnd
)

// String names a choice for settings.json and for the logs.
func (c quitChoice) String() string {
	switch c {
	case quitChoiceBackground:
		return "background"
	case quitChoiceEnd:
		return "end"
	case quitChoiceCancel:
		return "cancel"
	}
	return ""
}

// quitChoiceFromString parses a stored choice, quitChoiceNone for anything else.
func quitChoiceFromString(s string) quitChoice {
	switch s {
	case "background":
		return quitChoiceBackground
	case "end":
		return quitChoiceEnd
	case "cancel":
		return quitChoiceCancel
	}
	return quitChoiceNone
}

// quitDialog is the confirmation's window and the answer being built in it.
type quitDialog struct {
	win *mygo.Window
	// open is whether the window is up, which also gates its keys.
	open bool
	// live is how many sessions run, and keep whether a daemon can hold them.
	live int
	keep bool
	// remember is the checkbox's state.
	remember bool
	// focusPending asks the default button to take the keyboard focus when the
	// dialog next builds, so Space answers it without a Tab first.
	focusPending bool
}

// quitPrefs is what settings.json remembers about quitting: whether to ask, and
// which answer to take when it does not.
type quitPrefs struct {
	asks   bool
	choice quitChoice
}

// quitPrefsFrom reads the quit group of the settings tree.
func quitPrefsFrom(values map[string]any) quitPrefs {
	return quitPrefs{
		asks:   settingsBool(values, true, "quit", "asks"),
		choice: quitChoiceFromString(settingsString(values, "quit", "choice")),
	}
}

// quitDefaultChoice is the answer Return gives: leaving the sessions in the
// background when a daemon can keep them, and else ending them, which is the
// only way to leave without one.
func quitDefaultChoice(keep bool) quitChoice {
	if keep {
		return quitChoiceBackground
	}
	return quitChoiceEnd
}

// quitLook is the confirmation's colours: a macOS card's face and the semantic
// inks drawn on it, one set per appearance.
type quitLook struct {
	card, cardEdge, shadow                       mygostyle.Color
	title, body, label                           mygostyle.Color
	iconBg, iconInk                              mygostyle.Color
	accent, accentHover, accentPressed, onAccent mygostyle.Color
	cancelBg, cancelBorder                       mygostyle.Color
	cancelHover, cancelText                      mygostyle.Color
	dangerText, dangerBorder, dangerHover        mygostyle.Color
	checkBg, checkBorder, checkFill, checkInk    mygostyle.Color
	hintOnAccentBg, hintOnAccentText             mygostyle.Color
	hintBg, hintText                             mygostyle.Color
	focus                                        mygostyle.Color
}

// quitLookFor builds the confirmation's colours for an appearance. The inks are
// the semantic pairs macOS uses, dark enough for the body text and the
// destructive label to reach 4.5:1 on the card, in both appearances.
func quitLookFor(dark bool) quitLook {
	if dark {
		return quitLook{
			card:             hex(0x1C1C1E),
			cardEdge:         hexa(0xFFFFFF, 0.10),
			shadow:           hexa(0x000000, 0.55),
			title:            hex(0xF2F2F3),
			body:             hex(0xA1A1A6),
			label:            hex(0xD1D1D6),
			iconBg:           hex(0x12305C),
			iconInk:          hex(0x6FB0FF),
			accent:           hex(0x0061E0),
			accentHover:      hex(0x1470E8),
			accentPressed:    hex(0x0052BF),
			onAccent:         hex(0xFFFFFF),
			cancelBg:         hex(0x2C2C2E),
			cancelBorder:     hexa(0xFFFFFF, 0.18),
			cancelHover:      hex(0x38383A),
			cancelText:       hex(0xF2F2F3),
			dangerText:       hex(0xFF6961),
			dangerBorder:     hexa(0xFF6961, 0.50),
			dangerHover:      hexa(0xFF6961, 0.10),
			checkBg:          hex(0x1C1C1E),
			checkBorder:      hex(0x5C5C61),
			checkFill:        hex(0x0061E0),
			checkInk:         hex(0xFFFFFF),
			hintOnAccentBg:   hexa(0xFFFFFF, 0.22),
			hintOnAccentText: hex(0xFFFFFF),
			hintBg:           hexa(0xFFFFFF, 0.10),
			hintText:         hex(0xA1A1A6),
			focus:            hexa(0x0A84FF, 0.75),
		}
	}
	return quitLook{
		card:             hex(0xFFFFFF),
		cardEdge:         hexa(0x000000, 0.08),
		shadow:           hexa(0x000000, 0.20),
		title:            hex(0x1D1D1F),
		body:             hex(0x6E6E73),
		label:            hex(0x3C3C43),
		iconBg:           hex(0xE8F1FF),
		iconInk:          hex(0x0061E0),
		accent:           hex(0x0061E0),
		accentHover:      hex(0x1470E8),
		accentPressed:    hex(0x0052BF),
		onAccent:         hex(0xFFFFFF),
		cancelBg:         hex(0xFFFFFF),
		cancelBorder:     hex(0xD2D2D7),
		cancelHover:      hex(0xF5F5F7),
		cancelText:       hex(0x1D1D1F),
		dangerText:       hex(0xC4271E),
		dangerBorder:     hexa(0xC4271E, 0.55),
		dangerHover:      hexa(0xC4271E, 0.06),
		checkBg:          hex(0xFFFFFF),
		checkBorder:      hex(0xC6C6CB),
		checkFill:        hex(0x0061E0),
		checkInk:         hex(0xFFFFFF),
		hintOnAccentBg:   hexa(0xFFFFFF, 0.22),
		hintOnAccentText: hex(0xFFFFFF),
		hintBg:           hexa(0x6E6E73, 0.12),
		hintText:         hex(0x6E6E73),
		focus:            hexa(0x0A84FF, 0.75),
	}
}

// requestQuit is the before-quit listener's question. A session a daemon keeps
// can be left running; without one, leaving ends them, and the dialog says so.
func (a *App) requestQuit() {
	if a.readyToQuit || a.quitAsking {
		return
	}
	live := a.runs.LiveCount()
	if live == 0 {
		a.readyToQuit = true
		a.requestAppQuit()
		return
	}
	keep := a.daemonKeepsSessions()
	prefs := quitPrefsFrom(a.settingsValues)
	if !prefs.asks {
		// A remembered answer: the question was answered once, and the user
		// asked not to be asked again.
		choice := prefs.choice
		if choice != quitChoiceBackground && choice != quitChoiceEnd {
			choice = quitDefaultChoice(keep)
		}
		a.keepSessions = choice == quitChoiceBackground
		a.readyToQuit = true
		a.requestAppQuit()
		return
	}
	a.quitAsking = true
	a.showQuitDialog(live, keep)
}

// requestAppQuit asks the application to quit. A test can watch the request
// without an application loop by taking the hook.
func (a *App) requestAppQuit() {
	// A close prompt left unanswered is still a close the user asked for.
	if a.pendingCloseTab != "" {
		a.confirmClose()
	}
	// The tick writes the tabs once a second; a quit right after a close or
	// an open must not leave the previous set behind for the next launch.
	a.persistTabsIfChanged()
	if a.quitApp != nil {
		a.quitApp()
		return
	}
	mygo.App.Quit()
}

// showQuitDialog brings the confirmation up, centered over the window the user
// was in, or over the screen when that window is away.
func (a *App) showQuitDialog(live int, keep bool) {
	q := &a.quit
	q.open = true
	q.live, q.keep = live, keep
	q.remember = false
	q.focusPending = true
	if q.win == nil {
		w, h := quitDialogSize()
		q.win = mygo.NewWindow(mygo.WindowOptions{
			Title:           t("退出 CodeBay", "Quit CodeBay"),
			Hidden:          true,
			Frameless:       true,
			Transparent:     true,
			DisableResize:   true,
			DisableMinimize: true,
			DisableMaximize: true,
			// The card draws its own shadow inside the transparent window; the
			// system would add a second one around the window's rectangle.
			DisableShadow: true,
			Width:         w,
			Height:        h,
			// The card's face and its shadow are drawn by the view, over a window
			// that is transparent to all four edges.
			BackgroundColor: "light-dark(transparent, transparent)",
			Content:         ui.View(a.quitDialogView),
		})
		// Closing the dialog is the cancel answer: the quit it belonged to is
		// over, and the app stays up.
		closeToHide(q.win, func() { a.answerQuit(quitChoiceCancel) })
	}
	q.win.Show()
	a.placeQuitDialog()
	// The quit may have been asked from the menu bar or the tray while another
	// app had the keyboard: the question still has to come to the front.
	mygo.App.Focus()
	q.win.Focus()
}

// placeQuitDialog centers the confirmation over the main window while it is
// visible, and over the screen's work area otherwise.
func (a *App) placeQuitDialog() {
	q := &a.quit
	if q.win == nil {
		return
	}
	w, h := quitDialogSize()
	displays := mygo.Screen.Displays()
	anchor := mygo.Rectangle{}
	if a.win != nil && a.win.IsVisible() {
		anchor = a.win.Bounds()
	} else if len(displays) > 0 {
		anchor = displays[0].WorkArea
	}
	work := anchor
	if display, ok := quitDisplayForRect(anchor, displays); ok {
		work = display.WorkArea
		if work.Width <= 0 || work.Height <= 0 {
			work = display.Bounds
		}
	}
	x := anchor.X + (anchor.Width-w)/2
	y := anchor.Y + (anchor.Height-h)/2
	x = max(work.X, min(x, work.X+max(work.Width-w, 0)))
	y = max(work.Y, min(y, work.Y+max(work.Height-h, 0)))
	q.win.SetBounds(mygo.Rectangle{X: x, Y: y, Width: w, Height: h})
}

// answerQuit closes the confirmation with the answer, and for an answer that
// leaves, asks the app to quit again -- this time with readyToQuit set, so the
// before-quit listener lets it through.
func (a *App) answerQuit(choice quitChoice) {
	q := &a.quit
	if !q.open {
		return
	}
	q.open = false
	a.quitAsking = false
	if q.win != nil {
		q.win.Hide()
	}
	if choice == quitChoiceCancel || choice == quitChoiceNone {
		return
	}
	if q.remember {
		a.rememberQuitChoice(choice)
	}
	a.keepSessions = choice == quitChoiceBackground
	a.readyToQuit = true
	a.requestAppQuit()
}

// rememberQuitChoice writes the answer the user asked to stop being asked for.
func (a *App) rememberQuitChoice(choice quitChoice) {
	_, _ = a.settingsStore.Patch(map[string]any{"quit": map[string]any{
		"asks":   false,
		"choice": choice.String(),
	}})
	if doc, err := a.settingsStore.Load(); err == nil {
		a.settingsValues = doc.Values
	}
}

// quitDialogView draws the confirmation: a small macOS card with the running
// session's warning, the remember checkbox and the three answers.
func (a *App) quitDialogView() {
	// The dialog follows the app's appearance: a dark app keeps a dark dialog
	// on a light system.
	c := ui.Current()
	if a.appearance == "system" {
		if dark := c.Theme().Dark; dark != a.systemDark {
			a.systemDark = dark
			a.palette = PaletteFor("system", dark).onGround(a.terminalGround())
		}
	}
	p := a.palette
	// The window is transparent and the card paints its own face and shadow: a
	// theme background would fill the whole window with the chrome's ground and
	// show as a rectangle around the card.
	theme := p.Theme()
	theme.Background = mygostyle.Transparent
	c.SetTheme(theme)
	look := quitLookFor(p.Dark)
	q := &a.quit
	if q.open {
		// Return is the default button and Escape the cancel one, as the hints
		// on them say: answered here, before any child of the card sees the key,
		// so Return is the default whichever button has the focus.
		ui.Shortcut(0, ui.KeyEnter, func() { a.answerQuit(quitDefaultChoice(q.keep)) })

		ui.Shortcut(0, ui.KeyEscape, func() { a.answerQuit(quitChoiceCancel) })

	}
	ui.Box().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center)).Children(func() {
		card := ui.Column().Style(mygostyle.Width(quitDialogWidth), mygostyle.Height(quitDialogHeight), mygostyle.Padding(quitDialogPadding), mygostyle.Radius(quitDialogCorner), mygostyle.Background(look.card), mygostyle.BorderWidth(1), mygostyle.BorderColor(look.cardEdge), mygostyle.Shadow(mygostyle.BoxShadow{X: 0, Y: 18, Blur: 40, Spread: 0, Color: look.shadow}))
		card.Children(func() {
			a.quitDialogHeader(look, q.live, q.keep)
			ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Padding(16, 0, 16, 0)).Children(func() {
				a.quitDialogRemember(look, q)
			})
			ui.Spacer()
			a.quitDialogButtons(look, q)
		})
	})
}

// quitDialogHeader is the warning icon and the two lines beside it.
func (a *App) quitDialogHeader(look quitLook, live int, keep bool) {
	ui.Row().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Gap(16), mygostyle.Align(mygostyle.Start)).Children(func() {
		icon := ui.Box().Style(mygostyle.Width(quitIconSize), mygostyle.Height(quitIconSize), mygostyle.Radius(quitIconSize/2), mygostyle.Background(look.iconBg), mygostyle.NoShrink(true))
		icon.DrawOver(func(p *ui.Painter, r ui.Rect) {
			// The heartbeat mark: a pulse line across the circle, as the design
			// draws the running session's warning.
			inner := ui.Rect{X: r.X + 10, Y: r.Y + 13, W: r.W - 20, H: r.H - 26}
			at := func(x, y float32) [2]float32 {
				return [2]float32{inner.X + inner.W*x, inner.Y + inner.H*y}
			}
			p.StrokePolyline([][2]float32{
				at(0, 0.5), at(0.27, 0.5), at(0.4, 0.06), at(0.55, 0.94), at(0.68, 0.3), at(0.8, 0.5), at(1, 0.5),
			}, 2.2, look.iconInk)
		})
		ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Gap(4)).Children(func() {
			ui.Text(quitDialogTitle(live)).
				Style(mygostyle.FontSize(17), mygostyle.FontWeight(600), mygostyle.TextColor(look.title), mygostyle.MaxLines(1), mygostyle.Ellipsis("…"))
			ui.Text(quitDialogBody(live, keep)).
				Style(mygostyle.FontSize(13), mygostyle.LineHeight(1.45), mygostyle.TextColor(look.body), mygostyle.MaxLines(4))
		})
	})
}

// quitDialogTitle says how many sessions are still running.
func quitDialogTitle(live int) string {
	if live == 1 {
		return fmt.Sprintf(t("%d 个会话仍在运行", "%d session still running"), live)
	}
	return fmt.Sprintf(t("%d 个会话仍在运行", "%d sessions still running"), live)
}

// quitDialogBody is the sentence under the title: what ending the sessions
// costs, and that they can outlive the app when a daemon keeps them.
func quitDialogBody(live int, keep bool) string {
	one := live == 1
	switch {
	case one && keep:
		return t("直接退出会终止该会话，未完成的任务和输出将丢失。你也可以让它转入后台，继续运行。",
			"Quitting now ends that session; unfinished work and output will be lost. You can also leave it running in the background.")
	case one:
		return t("直接退出会终止该会话，未完成的任务和输出将丢失。",
			"Quitting now ends that session; unfinished work and output will be lost.")
	case keep:
		return t("直接退出会终止这些会话，未完成的任务和输出将丢失。你也可以让它们转入后台，继续运行。",
			"Quitting now ends these sessions; unfinished work and output will be lost. You can also leave them running in the background.")
	}
	return t("直接退出会终止这些会话，未完成的任务和输出将丢失。",
		"Quitting now ends these sessions; unfinished work and output will be lost.")
}

// quitDialogRemember is the checkbox under the sentence.
func (a *App) quitDialogRemember(look quitLook, q *quitDialog) {
	label := t("记住我的选择，下次不再询问", "Remember my choice, and don't ask again")
	row := ui.CheckboxBase(bindUI(&q.remember)).Style(mygostyle.Gap(10), mygostyle.Height(20), mygostyle.Align(mygostyle.Center)).
		FocusRing(false).Label(label)
	row.Children(func() {
		box := ui.Box().Style(mygostyle.Width(16), mygostyle.Height(16), mygostyle.Radius(4), mygostyle.NoShrink(true))
		if q.remember {
			box.Style(mygostyle.Background(look.checkFill))
		} else {
			box.Style(mygostyle.Background(look.checkBg), mygostyle.BorderWidth(1.5), mygostyle.BorderColor(look.checkBorder))
		}
		box.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if q.remember {
				p.StrokePolyline([][2]float32{
					{r.X + 3.5, r.Y + 8}, {r.X + 6.5, r.Y + 11.5}, {r.X + 12.5, r.Y + 4.5},
				}, 1.8, look.checkInk)
			}
			if row.FocusVisible() {
				p.Border(ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}, look.focus, 2, 6)
			}
		})
		ui.Text(label).Style(mygostyle.FontSize(13), mygostyle.TextColor(look.label))
	})
}

// quitButtonStyle is how loud one of the confirmation's buttons is.
type quitButtonStyle int

const (
	// quitButtonDanger is the quiet destructive answer: red words and edge.
	quitButtonDanger quitButtonStyle = iota
	// quitButtonNormal is the cancel answer: a plain card-coloured button.
	quitButtonNormal
	// quitButtonPrimary is the filled accent answer, the default one.
	quitButtonPrimary
)

// quitDialogButtons is the row of answers: the destructive one alone on the
// left, then cancel and the primary answer at the right, as the design has it.
func (a *App) quitDialogButtons(look quitLook, q *quitDialog) {
	ui.Row().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(quitButtonHeight), mygostyle.Gap(12), mygostyle.Align(mygostyle.Center)).Children(func() {
		a.quitDialogButton(look, t("退出", "Quit"), "", quitButtonDanger, false,
			func() { a.answerQuit(quitChoiceEnd) })
		ui.Spacer()
		a.quitDialogButton(look, t("取消", "Cancel"), "esc", quitButtonNormal, !q.keep,
			func() { a.answerQuit(quitChoiceCancel) })
		if q.keep {
			// The English label is shorter than the Chinese one: the card is a
			// fixed 440 wide, and the row must fit inside it in both languages.
			a.quitDialogButton(look, t("后台运行", "Leave Running"), "⏎", quitButtonPrimary, true,
				func() { a.answerQuit(quitChoiceBackground) })
		}
	})
}

// quitDialogButton is one answer: an icon-less button in one of the three
// weights, with the key that presses it drawn beside its label.
func (a *App) quitDialogButton(look quitLook, label, hint string, style quitButtonStyle, def bool, run func()) {
	// The destructive answer is alone on its side, so it takes a little more
	// air than the two at the right, as the design has it.
	pad := float32(18)
	if style == quitButtonDanger {
		pad = 22
	}
	button := ui.ButtonBase().Style(mygostyle.Height(quitButtonHeight), mygostyle.Radius(quitButtonCorner), mygostyle.Padding(0, pad, 0, pad), mygostyle.Gap(8), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true), mygostyle.Cursor(mygostyle.CursorPointer)).FocusRing(false).Label(label)
	// The face follows the pointer, and the primary answer keeps its fill: the
	// three weights are read by colour, edge and fill, in that order.
	var background, border, text mygostyle.Color
	switch style {
	case quitButtonPrimary:
		background, text = look.accent, look.onAccent
		button.Style(mygostyle.Hover(mygostyle.Background(look.accentHover)), mygostyle.Pressed(mygostyle.Background(look.accentPressed)))

	case quitButtonNormal:
		background, border, text = look.cancelBg, look.cancelBorder, look.cancelText
		button.Style(mygostyle.Hover(mygostyle.Background(look.cancelHover)))

	case quitButtonDanger:
		background, border, text = mygostyle.Transparent, look.dangerBorder, look.dangerText
		button.Style(mygostyle.Hover(mygostyle.Background(look.dangerHover)))

	}
	button.Style(mygostyle.Background(background))
	if border.A > 0 {
		button.Style(mygostyle.BorderWidth(1), mygostyle.BorderColor(border))
	}
	button.Children(func() {
		weight := 500
		if style == quitButtonDanger {
			weight = 400
		}
		ui.Text(label).Style(mygostyle.FontSize(15), mygostyle.FontWeight(mygostyle.Weight(weight)), mygostyle.TextColor(text))
		if hint != "" {
			badgeBg, badgeText := look.hintBg, look.hintText
			if style == quitButtonPrimary {
				badgeBg, badgeText = look.hintOnAccentBg, look.hintOnAccentText
			}
			badge := ui.Row().Style(mygostyle.Height(20), mygostyle.MinWidth(24), mygostyle.Radius(5), mygostyle.Padding(0, 5, 0, 5), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.NoShrink(true), mygostyle.Background(badgeBg))
			badge.Children(func() {
				ui.Text(hint).Style(mygostyle.FontSize(11), mygostyle.TextColor(badgeText))
			})
		}
	})
	button.DrawOver(func(p *ui.Painter, r ui.Rect) {
		// The keyboard's focus is the only ring: a pointer press already says
		// where it went, so the ring would be noise on every click.
		if button.FocusVisible() {
			p.Border(ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, look.focus, 2, quitButtonCorner+3)
		}
	})
	// The default answer takes the keyboard focus when the dialog opens, so
	// Space answers it as the hint says; the ring stays away until Tab.
	if def && a.quit.focusPending {
		button.Focus()
		a.quit.focusPending = false
	}
	button.OnClick(func() {
		if run != nil {
			run()
		}
	})
}

// QuitDialogForRender seeds the confirmation for the headless harness, and
// returns the view that draws it.
func (a *App) QuitDialogForRender(live int, keep, remember bool) func() {
	a.quit.open = true
	a.quit.live, a.quit.keep, a.quit.remember = live, keep, remember
	a.quit.focusPending = false
	return a.quitDialogView
}

// QuitDialogSizeForRender is the confirmation's window size.
func QuitDialogSizeForRender() (int, int) { return quitDialogSize() }

// QuitDialogDarkForRender wraps the confirmation's view in the dark appearance,
// for the renderer: the window follows the app's palette, so a still of the
// dark dialog has to ask for that palette itself.
func (a *App) QuitDialogDarkForRender(view func()) func() {
	return func() {
		appearance, palette := a.appearance, a.palette
		a.appearance = "dark"
		a.palette = PaletteFor("dark", true).onGround(a.terminalGround())
		view()
		a.appearance, a.palette = appearance, palette
	}
}

// quitDisplayForRect picks the display a window belongs to: the one its center
// falls in, else the one it overlaps most, else the first.
func quitDisplayForRect(rect mygo.Rectangle, displays []mygo.Display) (mygo.Display, bool) {
	if len(displays) == 0 {
		return mygo.Display{}, false
	}
	cx := rect.X + rect.Width/2
	cy := rect.Y + rect.Height/2
	for _, d := range displays {
		if cx >= d.Bounds.X && cx < d.Bounds.X+d.Bounds.Width && cy >= d.Bounds.Y && cy < d.Bounds.Y+d.Bounds.Height {
			return d, true
		}
	}
	best, bestArea := displays[0], 0
	for _, d := range displays {
		x := min(rect.X+rect.Width, d.Bounds.X+d.Bounds.Width) - max(rect.X, d.Bounds.X)
		y := min(rect.Y+rect.Height, d.Bounds.Y+d.Bounds.Height) - max(rect.Y, d.Bounds.Y)
		if area := x * y; x > 0 && y > 0 && area > bestArea {
			best, bestArea = d, area
		}
	}
	return best, true
}
