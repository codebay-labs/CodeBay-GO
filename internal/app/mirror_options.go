package app

import "github.com/egoist/mygo/plugins/terminal"

// baseTerminalOptions is the theme and font a secondary view starts with; the
// session's own options come from Settings.
func baseTerminalOptions() terminal.Options {
	return terminal.Options{Font: terminal.Font{Size: 13}}
}
