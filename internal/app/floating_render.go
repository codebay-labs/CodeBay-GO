package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// floatingViewForRender draws the panel without a window, which is how
// cmd/render and the view tests see it: the state machine is set to phase, the
// model to what the given tabs hold.
func (a *App) floatingViewForRender(phase floatingPhase, tabs []*Tab) func(c *ui.Context) {
	// The tabs and the phase are fixed for the whole view, as a window's would
	// be: the model is built once, so a key that changes it is not undone by
	// the next frame.
	a.stateMu.Lock()
	a.floating.phase = phase
	// The given tabs are the whole model, empty included: asking for a card of
	// no sessions must draw the empty card, not the sessions of the last render.
	a.floating.model = buildFloatingModel(tabs, a.floating.model.currentAgentKind(), a.floating.model.tabID)
	a.stateMu.Unlock()
	return func(c *ui.Context) {
		// No stateMu here: the terminal's view draws inside this frame and its
		// callbacks reach a.post, which takes the same lock for the headless
		// harness — holding it across the frame deadlocks the two.
		a.floatingCardHost(c)
	}
}

// floatingCardHost picks the card or the capsule for a context, the way the
// window's own view does, and draws it.
func (a *App) floatingCardHost(c *ui.Context) {
	f := &a.floating
	now := time.Now()

	// The panel's own keys come first, so a ⌘← never reaches the terminal
	// inside it: they run before any child of the card sees the key. A window
	// that has the keyboard runs them; a headless view with no window does too,
	// which is how the tests drive them.
	// The chords are answered whenever the panel draws, which is what the
	// window's own frames are: a key only reaches this window while it has the
	// keyboard, so asking IsFocused again here would drop the very press that
	// gave it the keyboard.
	if f.phase == phaseExpanded {
		a.floatingShortcuts(c)
	} else {
		// The capsule has no terminal to hold the focus; a card summoned again
		// starts with the keyboard in its session, as the Swift panel does.
		f.focusedTerm = nil
	}

	m := f.model
	// The panel follows the appearance chosen in the app, not the window's: a
	// dark app on a light system keeps a dark card. Following the window's own
	// appearance left the panel light beside a dark main window, which read as
	// a different app. "system" still follows the system, read from the frame as
	// the main window reads it.
	if a.appearance == "system" {
		if dark := c.Theme().Dark; dark != a.systemDark {
			a.systemDark = dark
			a.palette = PaletteFor("system", dark).onGround(a.terminalGround())
		}
	}
	palette := a.palette
	dark := palette.Dark
	c.SetTheme(palette.Theme())
	look := floatingLookFor(palette, dark, floatingAgentColor(m.currentAgentKind()))
	f.palette = palette
	switch f.phase {
	case phaseExpanded:
		a.floatingCard(c, look, m, now)
	default:
		a.floatingCapsule(c, look, m, now)
	}
}

// FloatingForRender seeds the panel with sessions for cmd/render, and returns a
// view that draws it in phase.
func (a *App) FloatingForRender(phase string, tabs []*Tab) func(c *ui.Context) {
	switch phase {
	case "collapsed":
		return a.floatingViewForRender(phaseSettled, tabs)
	case "dragging":
		return a.floatingViewForRender(phaseDragging, tabs)
	}
	return a.floatingViewForRender(phaseExpanded, tabs)
}

// winHiddenForTest models what closing the main window does: it hides it and
// ends nothing, which is the promise the panel's sessions rest on.
func (a *App) winHiddenForTest() {
	if a.win != nil {
		a.win.Hide()
	}
}

// SetFloatingDraftForRender puts text in the composer.
func (a *App) SetFloatingDraftForRender(text string) { a.floating.draft = text }

// FloatingTabsForRender are the sessions the renderer shows in the panel: the
// window's own, so the frames look like the real thing.
func (a *App) FloatingTabsForRender() []*Tab {
	var tabs []*Tab
	for _, tab := range a.runs.List() {
		if tab.Term() == nil {
			continue
		}
		tabs = append(tabs, tab)
	}
	return tabs
}

// FloatingSizeForRender is the card's size, and the capsule's height.
func FloatingSizeForRender() (int, int) { return expandedSize() }

// FloatingCapsuleHeightForRender is the bar's height.
func FloatingCapsuleHeightForRender() int { return floatingCapsuleHeight }

// FloatingCapsuleWidthForRender is the bar's width.
func FloatingCapsuleWidthForRender() int { return floatingCapsuleWidth }

// FloatingDarkForRender wraps a panel view so it draws in the dark appearance,
// for the renderer: the panel follows the app's appearance now, so the frame
// asks for the app's dark one and puts back what the app had after it.
func (a *App) FloatingDarkForRender(view func(c *ui.Context)) func(c *ui.Context) {
	return func(c *ui.Context) {
		appearance, palette := a.appearance, a.palette
		a.appearance = "dark"
		a.palette = PaletteFor("dark", true).onGround(a.terminalGround())
		view(c)
		a.appearance, a.palette = appearance, palette
	}
}
