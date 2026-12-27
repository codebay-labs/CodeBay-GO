package app

import (
	"fmt"

	"github.com/egoist/mygo"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	quitDialogWidth  float32 = 440
	quitIconSize     float32 = 40
	quitButtonHeight float32 = 34
	quitButtonCorner float32 = panelControlRadius
)

// Leave space around the standard backdrop in the headless harness.
func quitDialogSize() (int, int) { return 536, 332 }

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

// quitDialog holds the pending answer across frames.
type quitDialog struct {
	// open is whether the window is up, which also gates its keys.
	open   bool
	native bool
	// live is how many sessions run, and keep whether a daemon can hold them.
	live int
	keep bool
	// remember is the checkbox's state.
	remember bool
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
	// Phone pairing must revoke any unused code and close its listener before
	// the app process exits; the local daemon keeps running.
	a.stopPairingForQuit()
	if a.quitApp != nil {
		a.quitApp()
		return
	}
	mygo.App.Quit()
}

// A tray quit must work even when there is no visible host for a UI layer.
func (a *App) showQuitDialog(live int, keep bool) {
	q := &a.quit
	q.open, q.live, q.keep, q.remember = true, live, keep, false
	if a.win == nil {
		return
	}
	if a.win.IsVisible() && !a.win.IsMinimized() {
		mygo.App.Focus()
		a.win.Focus()
		a.win.Update(func() { a.refreshModel() })
		return
	}
	q.native = true
	defer func() { q.native = false }()
	buttons := []string{t("退出", "Quit"), t("取消", "Cancel")}
	def := 0
	if keep {
		buttons = append(buttons, t("后台运行", "Leave Running"))
		def = 2
	}
	result, err := mygo.Dialog.Message(mygo.MessageOptions{
		Type: mygo.MessageWarning, Title: t("退出 CodeBay", "Quit CodeBay"), Message: quitDialogTitle(live), Detail: quitDialogBody(live, keep),
		Buttons: buttons, DefaultButton: def, CancelButton: 1, DestructiveButtons: []int{0}, CheckboxLabel: quitRememberLabel(),
	})
	choice := quitChoiceCancel
	if err == nil {
		q.remember = result.CheckboxChecked
		if result.Button == 0 {
			choice = quitChoiceEnd
		} else if keep && result.Button == 2 {
			choice = quitChoiceBackground
		}
	}
	a.answerQuit(choice)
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

// The host owns the layer across workspace and tab changes.
func (a *App) quitDialogView(preview bool) {
	q := &a.quit
	shown := bindBoolUI(func() bool { return q.open && (preview || a.quitAsking && !q.native) })
	ui.Watch(shown.Get, func(visible, _ bool) {
		if !visible && q.open {
			a.answerQuit(quitChoiceCancel)
		}
	})
	panelDialog(shown, func(panel ui.Element) {
		panel.Style(mygostyle.Width(dialogWidth(quitDialogWidth, dialogFrame)), mygostyle.MaxWidth(mygostyle.Percent(100)), mygostyle.Gap(16))
		panel.OverlayShortcut(0, ui.KeyEnter, func() { a.answerQuit(quitDefaultChoice(q.keep)) })
		look := a.palette
		a.quitDialogHeader(look, q.live, q.keep)
		ui.Checkbox(bindUI(&q.remember), quitRememberLabel())
		a.quitDialogButtons(look, q)
	})
}

// quitDialogHeader is the warning icon and the two lines beside it.
func (a *App) quitDialogHeader(look Palette, live int, keep bool) {
	ui.Row().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Gap(16), mygostyle.Align(mygostyle.Start)).Children(func() {
		icon := ui.Box().Style(mygostyle.Width(quitIconSize), mygostyle.Height(quitIconSize), mygostyle.Radius(quitIconSize/2), mygostyle.Background(look.SelectedRow), mygostyle.NoShrink(true))
		icon.DrawOver(func(p *ui.Painter, r ui.Rect) {
			// The heartbeat mark: a pulse line across the circle, as the design
			// draws the running session's warning.
			inner := ui.Rect{X: r.X + 10, Y: r.Y + 13, W: r.W - 20, H: r.H - 26}
			at := func(x, y float32) [2]float32 {
				return [2]float32{inner.X + inner.W*x, inner.Y + inner.H*y}
			}
			p.StrokePolyline([][2]float32{
				at(0, 0.5), at(0.27, 0.5), at(0.4, 0.06), at(0.55, 0.94), at(0.68, 0.3), at(0.8, 0.5), at(1, 0.5),
			}, 2.2, look.Brand)
		})
		ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Gap(4)).Children(func() {
			ui.Text(quitDialogTitle(live)).
				Style(panelTitle(look.Ink), mygostyle.MaxLines(1), mygostyle.Ellipsis("…"))
			ui.Text(quitDialogBody(live, keep)).
				Style(mygostyle.FontSize(13), mygostyle.LineHeight(1.45), mygostyle.TextColor(look.DrawerMuted), mygostyle.MaxLines(4))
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

func quitRememberLabel() string {
	return t("记住我的选择，下次不再询问", "Remember my choice, and don't ask again")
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
func (a *App) quitDialogButtons(look Palette, q *quitDialog) {
	ui.Row().Style(mygostyle.Width(mygostyle.Fill), mygostyle.MinHeight(quitButtonHeight), mygostyle.Gap(12), mygostyle.Align(mygostyle.Center), mygostyle.Wrap(true)).Children(func() {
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
func (a *App) quitDialogButton(look Palette, label, hint string, style quitButtonStyle, def bool, run func()) {
	// The destructive answer is alone on its side, so it takes a little more
	// air than the two at the right, as the design has it.
	pad := float32(18)
	if style == quitButtonDanger {
		pad = 22
	}
	button := ui.ButtonBase().Style(mygostyle.Height(quitButtonHeight), mygostyle.Radius(quitButtonCorner), mygostyle.Padding(0, pad, 0, pad), mygostyle.Gap(8), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true), mygostyle.Cursor(mygostyle.CursorPointer)).FocusRing(false).Label(label)
	text := look.Ink
	switch style {
	case quitButtonPrimary:
		button.Style(panelPrimaryStyle(look))
		text = look.primaryInk()
	case quitButtonNormal:
		button.Style(panelPlainStyle(look))
	case quitButtonDanger:
		button.Style(panelDangerStyle(look))
		text = look.dangerInk()
	}
	button.Children(func() {
		weight := 500
		if style == quitButtonDanger {
			weight = 400
		}
		ui.Text(label).Style(mygostyle.FontSize(panelSectionSize), mygostyle.FontWeight(mygostyle.Weight(weight)), mygostyle.TextColor(text))
		if hint != "" {
			badgeBg, badgeText := look.Raised, look.DrawerMuted
			if style == quitButtonPrimary {
				badgeBg, badgeText = hexaAlpha(hex(0x000000), 0.22), look.primaryInk()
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
			p.Border(ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, look.Brand, 2, quitButtonCorner+3)
		}
	})
	// The default answer takes the keyboard focus when the dialog opens, so
	// Space answers it as the hint says; the ring stays away until Tab.
	if def {
		button.Focus()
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
	return func() { ui.Current().SetTheme(a.palette.Theme()); a.quitDialogView(true) }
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
