package app

import "github.com/egoist/mygo/plugins/terminal"

// terminalCursorStyle maps the cursor named in settings.json onto the
// terminal's shape and whether it blinks. The "blink" names are the ones that
// blink; the plain ones hold still, as their labels in the settings page say.
// An absent or unknown name is the app's own default, a blinking block.
func terminalCursorStyle(name string) (style terminal.CursorStyle, blink bool) {
	switch name {
	case "block":
		return terminal.CursorBlock, false
	case "bar":
		return terminal.CursorBar, false
	case "underline":
		return terminal.CursorUnderline, false
	case "blinkBar":
		return terminal.CursorBar, true
	case "blinkUnderline":
		return terminal.CursorUnderline, true
	}
	return terminal.CursorBlock, true
}

// applyTerminalCursor hands the cursor choice to every open terminal, so the
// settings page changes what the user sees at once: a terminal keeps the
// cursor it started with until it is told otherwise.
func (a *App) applyTerminalCursor() {
	style, blink := terminalCursorStyle(settingsString(a.settingsValues, "terminal", "cursorStyle"))
	for _, tab := range a.runs.List() {
		if term := tab.Term(); term != nil {
			term.SetCursor(style, blink)
		}
	}
}
