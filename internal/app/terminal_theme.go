package app

import (
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// terminalThemeFor paints a terminal in the palette the id names. An empty or
// unknown id is the CodeBay default of that ground.
func terminalThemeFor(id string, dark bool) *terminal.Theme {
	pal, ok := terminalPalettes[id]
	if !ok {
		if dark {
			pal = terminalPalettes["dark"]
		} else {
			pal = terminalPalettes["light"]
		}
	}
	fg, bg := hex(pal.foreground), hex(pal.background)
	cursor := fg
	if pal.cursor != nil {
		cursor = hex(*pal.cursor)
	}
	theme := &terminal.Theme{Foreground: fg, Background: bg, Cursor: cursor}
	for i, v := range pal.ansi {
		theme.Palette[i] = hex(v)
	}
	if pal.cursorText != nil {
		theme.CursorText = hex(*pal.cursorText)
	}
	if pal.selectionBackground != nil {
		theme.Selection = hex(*pal.selectionBackground)
	}
	if pal.selectionForeground != nil {
		theme.SelectionText = hex(*pal.selectionForeground)
	}
	return theme
}

// settingsThemeCards draws one ground's terminal themes as preview cards, three
// to a row, as the Swift settings do.
func (a *App) settingsThemeCards(c *ui.Context, title string, dark bool, path []string, writeErr *string) {
	p := a.palette
	current := settingsString(a.settingsValues, path...)
	var ids []string
	for _, id := range terminalPaletteOrder {
		if terminalPalettes[id].dark == dark {
			ids = append(ids, id)
		}
	}
	ui.Column(c).Gap(8).Children(func() {
		ui.Text(c, strings.ToUpper(title)).FontSize(10).Bold().TextColor(p.Label)
		for start := 0; start < len(ids); start += 3 {
			ui.Row(c).Gap(10).Children(func() {
				for i := start; i < start+3; i++ {
					if i < len(ids) {
						a.settingsThemeCard(c, ids[i], ids[i] == current, path, writeErr)
					} else {
						ui.Spacer(c)
					}
				}
			})
		}
	})
}

// settingsThemeCard is one theme's preview: its name on its own ground, then the
// sixteen ANSI colors.
func (a *App) settingsThemeCard(c *ui.Context, id string, selected bool, path []string, writeErr *string) {
	p := a.palette
	pal := terminalPalettes[id]
	cursor := hex(pal.foreground)
	if pal.cursor != nil {
		cursor = hex(*pal.cursor)
	}
	card := ui.Column(c).Grow(1).MinWidth(0).Padding(6).Gap(5).Radius(panelRadius).Background(p.Chip)
	switch {
	case selected:
		card.Border(1.5, p.Brand)
	case card.Hovered():
		card.Background(p.ChipHover).Border(1, p.Hairline)
	default:
		card.Border(1, p.Hairline)
	}
	card.Children(func() {
		preview := ui.Row(c).Height(32).Radius(rowRadius).Background(hex(pal.background)).PaddingStart(7).PaddingEnd(7).Gap(5).AlignItems(ui.Center)
		preview.Children(func() {
			ui.Box(c).Width(3).Height(12).Radius(1).Background(cursor)
			ui.Text(c, pal.name).FontSize(10).Bold().TextColor(hex(pal.foreground)).MaxLines(1)
			ui.Spacer(c)
			if selected {
				ui.Box(c).Width(14).Height(14).Radius(7).Background(p.Brand).Center().Children(func() {
					if svg := Chrome("check"); svg != nil {
						ui.Icon(c, svg).Size(8, 8).TextColor(p.OnInk)
					}
				})
			}
		})
		ansi := ui.Row(c).Gap(2)
		ansi.Children(func() {
			for _, v := range pal.ansi {
				ui.Box(c).Grow(1).Height(7).Radius(1.5).Background(hex(v))
			}
		})
	})
	if card.Clicked() && !selected {
		a.settingsWrite(c, settingsPatch(path, id), writeErr)
	}
}

// terminalGround is the fill of the terminal column: the chosen theme's own
// background, so a theme brings its ground with it, and the card's otherwise.
func (a *App) terminalGround() ui.Color {
	id := "light"
	if a.palette.Dark {
		id = "dark"
	}
	theme := terminalThemeFor(settingsString(a.settingsValues, "terminal", "themes", id), a.palette.Dark)
	if theme == nil {
		return a.palette.Surface
	}
	return theme.Background
}

// applyTerminalTheme repaints every open terminal with the themes the settings
// name: a terminal keeps the colours it started with until it is told otherwise.
func (a *App) applyTerminalTheme() {
	options := a.terminalOptions()
	for _, tab := range a.runs.List() {
		if term := tab.Term(); term != nil {
			term.SetTheme(options.Theme, options.DarkTheme)
		}
	}
	if floating.view != nil {
		floating.view.Term().SetTheme(options.Theme, options.DarkTheme)
	}
}
