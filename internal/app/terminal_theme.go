package app

import (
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
	p := a.settingsPalette()
	current := settingsString(a.settingsValues, path...)
	var ids []string
	for _, id := range terminalPaletteOrder {
		if terminalPalettes[id].dark == dark {
			ids = append(ids, id)
		}
	}
	ui.Column(c).Gap(8).Children(func() {
		ui.Text(c, title).FontSize(11.5).Bold().TextColor(p.Muted)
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
	p := a.settingsPalette()
	pal := terminalPalettes[id]
	cursor := hex(pal.foreground)
	if pal.cursor != nil {
		cursor = hex(*pal.cursor)
	}
	card := ui.Column(c).Grow(1).MinWidth(0).Padding(8).Gap(6).Radius(10).Background(p.Chip)
	switch {
	case selected:
		card.Border(1.5, p.Brand)
	case card.Hovered():
		card.Background(p.ChipHover).Border(1, p.Hairline)
	default:
		card.Border(1, p.Hairline)
	}
	card.Children(func() {
		preview := ui.Row(c).Height(40).Radius(7).Background(hex(pal.background)).PaddingStart(8).PaddingEnd(8).Gap(6).AlignItems(ui.Center)
		preview.Children(func() {
			ui.Box(c).Width(3).Height(12).Radius(1).Background(cursor)
			ui.Text(c, pal.name).FontSize(11).Bold().TextColor(hex(pal.foreground)).MaxLines(1).Ellipsis("…").Grow(1).MinWidth(0).Tooltip(pal.name)
			ui.Spacer(c)
			if selected {
				ui.Box(c).Width(15).Height(15).Radius(7.5).Background(p.Brand).Center().Children(func() {
					if svg := Chrome("check"); svg != nil {
						ui.Icon(c, svg).Size(9, 9).TextColor(p.OnInk)
					}
				})
			}
		})
		ansi := ui.Row(c).Gap(2).Height(8)
		ansi.Children(func() {
			for i, v := range pal.ansi {
				if i >= 8 {
					break
				}
				ui.Box(c).Grow(1).Height(8).Radius(2).Background(hex(v))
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
	dark := false
	if a.appearance == "dark" || (a.appearance != "light" && a.systemDark) {
		id, dark = "dark", true
	}
	// The fallback follows the theme being read, not the palette: the palette
	// can still be the light one when a dark window asks for its ground, and
	// a light ground under dark chrome made every hover fill wrong.
	theme := terminalThemeFor(settingsString(a.settingsValues, "terminal", "themes", id), dark)
	if theme == nil {
		return a.palette.Surface
	}
	return theme.Background
}

// terminalThemePair is the light and the dark theme the settings name. A view
// picks one by the appearance it draws in, so a terminal that has to follow a
// window of either appearance carries both.
func (a *App) terminalThemePair() (light, dark *terminal.Theme) {
	v := a.settingsValues
	return terminalThemeFor(settingsString(v, "terminal", "themes", "light"), false),
		terminalThemeFor(settingsString(v, "terminal", "themes", "dark"), true)
}

// applyTerminalTheme repaints every open terminal with the themes the settings
// name: a terminal keeps the colours it started with until it is told otherwise.
func (a *App) applyTerminalTheme() {
	options := a.terminalOptions()
	for _, tab := range a.runs.List() {
		term := tab.Term()
		if term == nil {
			continue
		}
		term.SetTheme(options.Theme, options.DarkTheme)
	}
}

// windowGround is the desk the panels float on. It comes from the palette, not
// from the terminal theme, so the chrome keeps its own colour while a terminal
// theme paints the sessions: the cards are always lighter than the desk in the
// light appearance and darker than it in the dark one.
func (a *App) windowGround() ui.Color {
	return a.palette.Canvas
}

// mixColor blends other into base by amount, 0 for base and 1 for other.
func mixColor(base, other ui.Color, amount float32) ui.Color {
	mix := func(from, to uint8) uint8 {
		return uint8(float32(from) + (float32(to)-float32(from))*amount + 0.5)
	}
	return ui.RGB(mix(base.R, other.R), mix(base.G, other.G), mix(base.B, other.B))
}

// groundPalette is the palette whose content fills sit on this build's ground.
func (a *App) groundPalette() Palette {
	return a.palette.onGround(a.terminalGround())
}
