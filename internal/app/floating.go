package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// floating is the panel's whole state, outside the main window like platform.
// Main thread only.
type floating struct {
	win *mygo.Window
	// phase is the state machine.
	phase floatingPhase
	// model is what it shows: the agents, the one in front, its sessions.
	model floatingModel
	// draft is the composer's text.
	draft string
	// alwaysOnTop is the pin button's state.
	alwaysOnTop bool
	// visible is whether the user left the panel up.
	visible bool
	// hotkey is the registered chord and why it did not register.
	hotkey floatingHotkey
	// ignoreMove suppresses the OnMove the panel's own SetBounds causes, so a
	// programmatic move is never read as the user dragging.
	ignoreMove bool
	// err is what the panel's own start of a session failed with, shown in its
	// empty state.
	err string
	// palette is the palette the panel draws with, which is the app's: the panel
	// follows the app's appearance, not the system's alone.
	palette Palette
	// clickExpand marks an expand the view asked for, which a headless test
	// reads where a window's own phase would change.
	clickExpand bool
	// starting marks a session being started for the panel, and startFailed an
	// attempt that failed, which keeps it from trying again on every summon.
	starting, startFailed bool
	// pressing, dragging, pressX and pressY tell a click on the bar from a drag
	// of it: the press is held until the pointer moves past floatingDragSlop.
	pressing, dragging bool
	pressX, pressY     float32
	// cornerRadius is the radius the window carries, so it is set once per
	// change rather than every frame.
	cornerRadius int
	// focusedTerm is the session's terminal the card gave the keyboard to, as
	// the main window's App.focusedTerm is: the focus follows the card's
	// session, and a terminal without it draws a steady cursor.
	focusedTerm *terminal.Terminal
}

// floatingHotkey is the registered chord and why it did not register.
type floatingHotkey struct {
	accelerator string
	problem     string
}

// floatingSettings are the values the panel reads from settings.json.
type floatingSettings struct {
	enabled   bool
	hotkey    string
	x, y      int
	collapsed bool
	agent     string
	tab       string
	pinned    bool
}

// floatingDefaults is what a file with no floating group means: the panel is
// off until the user turns it on, and ⌥Space summons it.
const floatingDefaultHotkey = "Alt+Space"

// floatingSettingsFrom reads the floating group of the settings tree.
func floatingSettingsFrom(values map[string]any) floatingSettings {
	s := floatingSettings{
		enabled:   settingsBool(values, true, "floating", "isEnabled"),
		hotkey:    settingsString(values, "floating", "summonShortcut"),
		collapsed: settingsBool(values, true, "floating", "isCollapsed"),
		agent:     settingsString(values, "floating", "currentAgent"),
		tab:       settingsString(values, "floating", "currentTab"),
		pinned:    settingsBool(values, true, "floating", "isPinned"),
	}
	if s.hotkey == "" {
		s.hotkey = floatingDefaultHotkey
	}
	// Numbers come back as json.Number from the store, which keeps them as
	// written: settingsFloat reads both spellings.
	s.x = int(settingsFloat(values, 0, "floating", "x"))
	s.y = int(settingsFloat(values, 0, "floating", "y"))
	return s
}

// displayedDisplays turns mygo's screen list into the panel's own model of the
// screens, with each work area as the space a window may use.
func displayedDisplays() []floatingDisplay {
	list := mygo.Screen.Displays()
	out := make([]floatingDisplay, 0, len(list))
	for _, d := range list {
		out = append(out, floatingDisplay{Frame: d.Bounds, Work: d.WorkArea, Scale: d.ScaleFactor})
	}
	return out
}

// floatingWorkArea is the display the panel belongs to, and its work area.
func floatingWorkArea(rect mygo.Rectangle) (floatingDisplay, bool) {
	displays := displayedDisplays()
	if len(displays) == 0 {
		return floatingDisplay{}, false
	}
	display, _ := displayForRect(rect, displays)
	if display.Work.Width <= 0 || display.Work.Height <= 0 {
		display.Work = display.Frame
	}
	return display, true
}

// setupFloating asks the settings whether the panel starts up, and registers
// the summon chord. The window is created lazily, on the first summon: a panel
// nobody opened should cost nothing.
func (a *App) setupFloating() {
	settings := floatingSettingsFrom(a.settingsValues)
	a.floating.model = buildFloatingModel(nil, settings.agent, settings.tab)
	a.floating.alwaysOnTop = settings.pinned
	if !settings.enabled {
		a.unregisterFloatingHotkey()
		return
	}
	a.registerFloatingHotkey(settings.hotkey)
	// The panel comes back the way it was left. The phase decides the window's
	// shape, so a card reopening as a bar -- or a bar as a card -- drew a small
	// shape inside a large transparent window, which read as a blank bar.
	if settings.collapsed {
		a.floating.phase = phaseSettled
	} else {
		a.floating.phase = phaseExpanded
		a.showFloating()
	}
}

// registerFloatingHotkey claims the summon chord, replacing any earlier one.
func (a *App) registerFloatingHotkey(accelerator string) {
	a.unregisterFloatingHotkey()
	if accelerator == "" {
		return
	}
	problem := ""
	err := mygo.GlobalShortcut.Register(accelerator, func() { a.toggleFloating() })
	if err != nil {
		problem = err.Error()
	}
	a.floating.hotkey = floatingHotkey{accelerator: accelerator, problem: problem}
}

// unregisterFloatingHotkey gives the chord back.
func (a *App) unregisterFloatingHotkey() {
	if a.floating.hotkey.accelerator == "" {
		return
	}
	if mygo.GlobalShortcut.IsRegistered(a.floating.hotkey.accelerator) {
		mygo.GlobalShortcut.Unregister(a.floating.hotkey.accelerator)
	}
	a.floating.hotkey = floatingHotkey{}
}

// toggleFloating is the summon chord: it hides a visible panel and shows a
// hidden one, as every launcher does.
func (a *App) toggleFloating() {
	if a.floating.visible {
		a.hideFloating()
		return
	}
	a.showFloating()
}

// showFloating brings the panel up, at its remembered place.
func (a *App) showFloating() {
	f := &a.floating
	f.visible = true
	win := a.ensureFloatingWindow()
	if win == nil {
		return
	}
	a.placeFloating()
	// A panel with nothing to show starts a session of its own, which is what
	// makes it a second place to work rather than a viewer of the main window.
	a.ensureFloatingSession()
	// Show, not ShowInactive: a panel takes the keyboard without activating the
	// app, and the panel needs it — ⌘←→, ⌘↑↓ and typing in the composer all
	// arrive only while this window is the key one. ShowInactive leaves the key
	// window with whatever the user was typing in, which is why the chords did
	// nothing.
	win.Show()
	if f.phase == phaseExpanded {
		win.Focus()
	}
}

// hideFloating takes the panel away. A session keeps running: the panel is a
// view of it, not its owner.
func (a *App) hideFloating() {
	f := &a.floating
	f.visible = false
	if f.win != nil {
		f.win.Hide()
	}
	a.persistFloating()
}

// ensureFloatingWindow creates the panel's window on first use.
func (a *App) ensureFloatingWindow() *mygo.Window {
	f := &a.floating
	if f.win != nil {
		return f.win
	}
	w, h := expandedSize()
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           Name + " Agent",
		Panel:           true,
		Hidden:          true,
		Frameless:       true,
		Transparent:     true,
		CornerRadius:    int(floatingCorner),
		Width:           w,
		Height:          h,
		DisableResize:   true,
		DisableMinimize: true,
		DisableMaximize: true,
		SkipTaskbar:     true,
		BackgroundColor: "light-dark(transparent, transparent)",
		// The panel changes shape between a bar and a card, far apart in size.
		// Drawn on the GPU, the window shows its last frame stretched into the
		// new shape until a frame for that shape reaches it, and after a
		// collapse that was the card squashed into the bar, stuck there until
		// the window was hidden and shown again. Drawn in memory it shows the
		// bar at once (docs/mygo-fork.md, patch 三).
		SoftwareRendering: true,
		Content:           ui.View(a.floatingView),
	})
	f.win = win
	// The pin is what the options left on; a stored "off" turns it down before
	// the window is ever seen.
	win.SetAlwaysOnTop(f.alwaysOnTop)
	// Closing the card only puts it away, as it does for a launcher: the
	// sessions behind it keep running. A quit still closes it, or its veto
	// would cancel the quit and leave the app running.
	closeToHide(win, a.hideFloating)
	win.OnBlur(func() {
		// A drag that loses the keyboard mid-way settles where it is.
		if f.phase == phaseDragging {
			a.finishFloatingDrag()
		}
	})
	// A summoned panel takes the keyboard for its composer without bringing the
	// app forward; a click in it should do the same.
	win.OnShow(func() { a.placeFloating() })
	return win
}

// placeFloating sets the window to the rectangle the state machine asks for.
func (a *App) placeFloating() {
	f := &a.floating
	if f.win == nil {
		return
	}
	settings := floatingSettingsFrom(a.settingsValues)
	rect, ok := a.floatingTargetRect(settings)
	if !ok {
		return
	}
	a.setFloatingBounds(rect)
}

// setFloatingBounds moves the window without echoing the move back as a user
// drag, and keeps the window's corners in step with the state. The window clips
// its content to its own corners, so a radius left over from the card (30) on a
// 36-high bar rounds its ends past their middle: the arcs of the two corners
// cross, and the bar's ends come out pointed. Every path that changes the
// window's bounds goes through here for that reason.
func (a *App) setFloatingBounds(rect mygo.Rectangle) {
	f := &a.floating
	if f.win == nil {
		return
	}
	f.ignoreMove = true
	f.win.SetBounds(rect)
	f.ignoreMove = false
	a.applyFloatingCorner()
	// The window server keeps the last frame drawn, stretched to the new size,
	// until another frame reaches the surface: after a card-to-bar resize that
	// is the card's face squashed into the bar. Asking for the frame again, on
	// the next pass of the run loop, replaces it with one drawn for the size.
	f.win.Invalidate()
}

// fitFloatingCapsule keeps the bar the pill's own size: the window is placed
// once, from the model of that moment, and a window left at the card's size
// would draw the pill in a corner of a large transparent frame whose empty
// space takes the clicks meant for it. A drag sets the size itself, which is
// why the phase check above skips that case.
func (a *App) fitFloatingCapsule() {
	f := &a.floating
	if f.win == nil || f.phase == phaseExpanded || f.phase == phaseDragging {
		return
	}
	bounds := f.win.Bounds()
	if bounds.Width == floatingCapsuleWidth && bounds.Height == floatingCapsuleHeight {
		return
	}
	display, ok := floatingWorkArea(bounds)
	if !ok {
		return
	}
	a.setFloatingBounds(capsuleRect(display.Work, floatingCapsuleWidth, bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2))
}

// floatingTargetRect is where the panel's window goes for its current state:
// the capsule while collapsed, the card while open. A card that has never been
// placed starts from the memory of where it was last time.
func (a *App) floatingTargetRect(settings floatingSettings) (mygo.Rectangle, bool) {
	f := &a.floating
	w, h := expandedSize()
	seed := mygo.Rectangle{X: settings.x, Y: settings.y, Width: w, Height: h}
	if seed.X == 0 && seed.Y == 0 {
		displays := displayedDisplays()
		if len(displays) == 0 {
			return mygo.Rectangle{}, false
		}
		primary := displays[0]
		seed.X = primary.Work.X + primary.Work.Width - w - 32
		seed.Y = primary.Work.Y + 48
	}
	display, ok := floatingWorkArea(seed)
	if !ok {
		return mygo.Rectangle{}, false
	}
	work := display.Work
	if f.phase == phaseExpanded {
		return clampToDisplay(seed, work), true
	}
	// A bar is a bar: the window is the capsule's own size, wherever it sits.
	// Sized as the card instead, the bar drew at the top of a large transparent
	// window -- a blank strip, whose empty half took the clicks meant for it.
	// The capsule floats free: it goes where it was left, never to an edge.
	return capsuleRect(work, floatingCapsuleWidth, seed.X+w/2, seed.Y+h/2), true
}

// floatingCornerFor is the window's corner radius for a state: the card's 30
// while it is open, the bar's 18 while it is a capsule.
func floatingCornerFor(phase floatingPhase) int {
	if phase == phaseExpanded {
		return int(floatingCorner)
	}
	return int(floatingCapsuleCorner)
}

// applyFloatingCorner rounds the window for its state: the card's 30 while it
// is open, the capsule's 18 while it is a bar.
func (a *App) applyFloatingCorner() {
	f := &a.floating
	if f.win == nil {
		return
	}
	// The window clips its content to its own corners, so the bar's corners must
	// not exceed what the window allows: the capsule takes the bar's own radius,
	// which keeps both of its ends round. A radius left over from the card (30)
	// on a 36-high bar rounds the ends past their middle, and the two arcs
	// crossing make them pointed.
	radius := floatingCornerFor(f.phase)
	if radius == f.cornerRadius {
		return
	}
	f.cornerRadius = radius
	f.win.SetCornerRadius(radius)
}

// collapseFloating turns the card into the capsule where the card was: the
// pill shrinks in place, and expanding it again puts the card back over it.
func (a *App) collapseFloating() {
	f := &a.floating
	win := f.win
	if win == nil {
		return
	}
	current := win.Bounds()
	display, ok := floatingWorkArea(current)
	if !ok {
		return
	}
	f.phase = phaseCollapsed
	a.setFloatingBounds(collapseTo(current, display.Work, floatingCapsuleWidth))
	a.persistFloating()
}

// expandFloating turns the capsule into the card, over the display it is on.
func (a *App) expandFloating() {
	f := &a.floating
	win := f.win
	if win == nil {
		// A headless view has no window to open: the click only asks for the
		// expand, which a real window carries out. Creating one here would wait
		// for an event loop that no test has.
		f.clickExpand = true
		f.phase = phaseExpanded
		return
	}
	capsule := win.Bounds()
	display, ok := floatingWorkArea(capsule)
	if !ok {
		return
	}
	f.phase = phaseExpanded
	card := expandFrom(capsule, display.Work)
	a.setFloatingBounds(card)
	win.Focus()
	a.persistFloating()
}

// beginFloatingDrag is the drag bar's press: the capsule follows the pointer
// from here.
func (a *App) beginFloatingDrag() {
	f := &a.floating
	if f.win == nil {
		return
	}
	if f.phase != phaseCollapsed {
		// A drag from the card collapses to the capsule at once, as the design
		// shows: the pointer carries the bar, not the whole card.
		rect := f.win.Bounds()
		display, ok := floatingWorkArea(rect)
		if !ok {
			return
		}
		body := capsuleRect(display.Work, floatingCapsuleWidth, rect.X+rect.Width/2, rect.Y+rect.Height/2)
		f.phase = phaseDragging
		a.setFloatingBounds(body)
	}
	f.phase = phaseDragging
}

// dragFloatingBy moves the bar by a pointer offset from where the press took
// it: the bar's local X and Y, which is where the drag started.
func (a *App) dragFloatingBy(localX, localY float32) {
	f := &a.floating
	if f.win == nil {
		return
	}
	// The event's X and Y are relative to the bar, and the bar fills the window,
	// so the pointer's place on the screen is the window's own origin plus them.
	// Reading the origin each time is what makes this hold after the window has
	// grown to the work area: the offsets from the press no longer describe
	// where the pointer is.
	bounds := f.win.Bounds()
	a.dragFloatingTo(bounds.X+int(localX), bounds.Y+int(localY))
}

// dragFloatingTo moves the bar with the pointer. The window keeps the bar's own
// size as it goes: growing it to the work area once drew a full-screen panel over
// everything, and took the clicks of the screen.
func (a *App) dragFloatingTo(pointerX, pointerY int) {
	f := &a.floating
	if f.phase != phaseDragging || f.win == nil {
		return
	}
	display, ok := floatingWorkArea(mygo.Rectangle{X: pointerX, Y: pointerY, Width: 1, Height: 1})
	if !ok {
		return
	}
	a.setFloatingBounds(dragBody(pointerX, pointerY, floatingCapsuleWidth, display.Work))
}

// finishFloatingDrag settles the capsule where the pointer left it: it stays
// there, clamped inside the work area, and nothing snaps it to an edge.
func (a *App) finishFloatingDrag() {
	f := &a.floating
	if f.phase != phaseDragging || f.win == nil {
		return
	}
	body := f.win.Bounds()
	f.phase = phaseSettled
	if display, ok := floatingWorkArea(body); ok {
		a.setFloatingBounds(clampToDisplay(body, display.Work))
	}
	a.persistFloating()
}

// floatingAvailability reports why the panel cannot be summoned, "" when it can.
// A chord another app owns is the usual reason, and the settings page shows it.
func (a *App) floatingAvailability() string {
	if !floatingSettingsFrom(a.settingsValues).enabled {
		return t("悬浮窗已关闭", "The Agent window is off")
	}
	if problem := a.floating.hotkey.problem; problem != "" {
		return problem
	}
	return ""
}

// requestFloatingFromUser is the menu item's action: it shows the panel, or
// says why it cannot.
func (a *App) requestFloatingFromUser() {
	if problem := a.floatingAvailability(); problem != "" {
		a.err = problem
		return
	}
	a.showFloating()
}

// toggleFloatingOnTop flips the pin.
func (a *App) toggleFloatingOnTop() {
	f := &a.floating
	f.alwaysOnTop = !f.alwaysOnTop
	if f.win != nil {
		f.win.SetAlwaysOnTop(f.alwaysOnTop)
	}
	a.persistFloating()
}

// floatingRemember writes what the panel shows into settings.json, so the next
// launch opens the same agent and session.
func (a *App) floatingRemember() {
	f := &a.floating
	_, _ = a.settingsStore.Patch(map[string]any{"floating": map[string]any{
		"currentAgent": f.model.currentAgentKind(),
		"currentTab":   f.model.tabID,
	}})
}

// persistFloating writes the panel's state: where it was, whether it is
// collapsed and whether it is pinned.
func (a *App) persistFloating() {
	f := &a.floating
	patch := map[string]any{
		"isCollapsed":  f.phase != phaseExpanded,
		"isPinned":     f.alwaysOnTop,
		"currentAgent": f.model.currentAgentKind(),
		"currentTab":   f.model.tabID,
	}
	if f.win != nil {
		bounds := f.win.Bounds()
		// A capsule is not the card: remember the card it came from, so the
		// next expand lands where this one did.
		if f.phase != phaseExpanded {
			display, ok := floatingWorkArea(bounds)
			if ok {
				card := expandFrom(bounds, display.Work)
				bounds = card
			}
		}
		patch["x"] = float64(bounds.X)
		patch["y"] = float64(bounds.Y)
	}
	_, _ = a.settingsStore.Patch(map[string]any{"floating": patch})
	doc, err := a.settingsStore.Load()
	if err == nil {
		a.settingsValues = doc.Values
	}
}
