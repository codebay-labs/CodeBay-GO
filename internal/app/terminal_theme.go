package app

import (
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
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
func (a *App) settingsThemeCards(title string, dark bool, path []string, writeErr *string) {
	p := a.settingsPalette()
	current := settingsString(a.settingsValues, path...)
	var ids []string
	for _, id := range terminalPaletteOrder {
		if terminalPalettes[id].dark == dark {
			ids = append(ids, id)
		}
	}
	ui.Column().Style(s.Gap(8)).Children(func() {
		ui.Text(title).Style(s.FontSize(11.5), s.FontWeight(s.Bold), s.TextColor(p.Muted))
		for start := 0; start < len(ids); start += 3 {
			ui.Row().Style(s.Gap(10)).Children(func() {
				for i := start; i < start+3; i++ {
					if i < len(ids) {
						a.settingsThemeCard(ids[i], ids[i] == current, path, writeErr)
					} else {
						ui.Spacer()
					}
				}
			})
		}
	})
}

// settingsThemeCard is one theme's preview: its name on its own ground, then the
// sixteen ANSI colors.
func (a *App) settingsThemeCard(id string, selected bool, path []string, writeErr *string) {
	p := a.settingsPalette()
	pal := terminalPalettes[id]
	cursor := hex(pal.foreground)
	if pal.cursor != nil {
		cursor = hex(*pal.cursor)
	}
	card := ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(8), s.Gap(6), s.Radius(10), s.Background(p.Chip))
	switch {
	case selected:
		card.Style(s.BorderWidth(1.5), s.BorderColor(p.Brand))
	default:
		card.Style(s.BorderWidth(1), s.BorderColor(p.Hairline))
		card.Style(s.Hover(s.Background(p.ChipHover), s.BorderWidth(1), s.BorderColor(p.Hairline)))
	}
	card.Children(func() {
		preview := ui.Row().Style(s.Height(40), s.Radius(7), s.Background(hex(pal.background)), s.PaddingStart(8), s.PaddingEnd(8), s.Gap(6), s.Align(s.Center))
		preview.Children(func() {
			ui.Box().Style(s.Width(3), s.Height(12), s.Radius(1), s.Background(cursor))
			ui.Text(pal.name).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(hex(pal.foreground)), s.MaxLines(1), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0)).Tooltip(pal.name)
			ui.Spacer()
			if selected {
				ui.Box().Style(s.Width(15), s.Height(15), s.Radius(7.5), s.Background(p.Brand), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					if svg := Chrome("check"); svg != nil {
						ui.Icon(svg).Style(s.Width(9), s.Height(9), s.TextColor(p.OnInk))
					}
				})
			}
		})
		ansi := ui.Row().Style(s.Gap(2), s.Height(8))
		ansi.Children(func() {
			for i, v := range pal.ansi {
				if i >= 8 {
					break
				}
				ui.Box().Style(s.Grow(1), s.Height(8), s.Radius(2), s.Background(hex(v)))
			}
		})
	})
	card.OnClick(func() {
		if !selected {
			a.settingsWrite(settingsPatch(path, id), writeErr)
		}
	})
}

// terminalGround is the fill of the terminal column: the chosen theme's own
// background, so a theme brings its ground with it, and the card's otherwise.
func (a *App) terminalGround() s.Color {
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
func (a *App) windowGround() s.Color {
	return a.palette.Canvas
}

// mixColor blends other into base by amount, 0 for base and 1 for other.
func mixColor(base, other s.Color, amount float32) s.Color {
	mix := func(from, to uint8) uint8 {
		return uint8(float32(from) + (float32(to)-float32(from))*amount + 0.5)
	}
	return s.RGB(mix(base.R, other.R), mix(base.G, other.G), mix(base.B, other.B))
}

// groundPalette is the palette whose content fills sit on this build's ground.
func (a *App) groundPalette() Palette {
	return a.palette.onGround(a.terminalGround())
}
