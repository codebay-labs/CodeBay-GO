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
