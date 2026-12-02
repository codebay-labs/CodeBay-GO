package app

import (
	"github.com/egoist/mygo/ui"
)

// Palette is every color the chrome is allowed to use, one struct per appearance.
type Palette struct {
	Dark bool

	// SettingsGround and SettingsSide are the settings window's own ground and
	// sidebar: the window is a different surface from the main one.
	SettingsGround, SettingsSide ui.Color

	Canvas, Surface, Raised, Rail, SideFill ui.Color
	// Activity is the permanent activity rail's ground, a step under the
	// drawer's Rail so the three columns read rail < drawer < main.
	Activity        ui.Color
	Chip, ChipHover ui.Color
	// SidebarHoverFill and SidebarPressedFill are the rail's pointer states,
	// a step under the selected row's plate.
	SidebarHoverFill, SidebarPressedFill ui.Color
	// SelectedRow is the plate a selected rail row wears; Tile the plate a
	// session row's mark sits on; OnInk the ink drawn on Ink.
	SelectedRow, Tile, OnInk        ui.Color
	CardShadow                      ui.Color
	Ink, Muted, Label, Faint        ui.Color
	Hairline, Separator, Edge, Ring ui.Color
	// CardEdge is the rule around a column card, at rest; ProjectBorder the
	// plate a selected rail project wears, FooterRule the column's status rule.
	CardEdge, ProjectBorder, FooterRule   ui.Color
	Hover, Selection                      ui.Color
	Accent, Brand                         ui.Color
	Red, Amber, Green, Purple, Cyan, Gold ui.Color
}

func hex(v uint32) ui.Color {
	return ui.RGB(uint8(v>>16), uint8(v>>8), uint8(v))
}

func hexa(v uint32, alpha float32) ui.Color {
	return ui.RGBA(uint8(v>>16), uint8(v>>8), uint8(v), alpha)
}

// Light is the light palette.
func Light() Palette {
	return Palette{
		Canvas:         hex(0xEFEFEF),
		SettingsGround: hex(0xEFEFF0),
		SettingsSide:   hex(0xF5F5F7),
		Surface:        hex(0xFFFFFF),
		Raised:         hex(0xF5F5F7),
		Rail:           hex(0xF7F7F8),
		Activity:       hex(0xEFEFF1),
		SideFill:       hex(0xF4F4F5),
		Chip:           hex(0xF2F2F2),
		ChipHover:      hex(0xEDEDEF),

		SidebarHoverFill:   hexa(0x000000, 0.06),
		SidebarPressedFill: hexa(0x000000, 0.09),
		SelectedRow:        hex(0xE8EFF6),
		Tile:               hex(0xFFFFFF),
		OnInk:              hex(0xFFFFFF),
		CardShadow:         hexa(0x000000, 0.04),
		Ink:                hex(0x242424),
		Muted:              hex(0x777777),
		Label:              hex(0x8E8E93),
		Faint:              hex(0xA0A0A0),
		Hairline:           hexa(0x000000, 0.08),
		Separator:          hex(0xEAEAEA),
		Edge:               hexa(0x000000, 0.14),
		CardEdge:           hexa(0x000000, 0.04),
		ProjectBorder:      hex(0xE2E2E2),
		FooterRule:         hex(0xF0F0F0),
		Ring:               hexa(0x3A3A40, 0.55),
		Hover:              hexa(0x000000, 0.05),
		Selection:          hexa(0x000000, 0.07),
		Accent:             hex(0x3A3A40),
		Brand:              hex(0x2878C8),
		Red:                hex(0xFF3B30),
		Amber:              hex(0xD97757),
		Green:              hex(0x2F9E44),
		Purple:             hex(0xAF52DE),
		Cyan:               hex(0x0E8A8A),
		Gold:               hex(0xD9A227),
	}
}

// Dark is the dark palette.
func Dark() Palette {
	return Palette{
		Dark:           true,
		Canvas:         hex(0x0F0F0F),
		SettingsGround: hex(0x0D0D0F),
		SettingsSide:   hex(0x1C1C1E),
		Surface:        hex(0x161616),
		Raised:         hex(0x1E1E1E),
		Rail:           hex(0x1C1C1F),
		Activity:       hex(0x141416),
		SideFill:       hex(0x161616),
		Chip:           hex(0x232323),
		ChipHover:      hex(0x2C2C2E),

		SidebarHoverFill:   hexa(0xFFFFFF, 0.07),
		SidebarPressedFill: hexa(0xFFFFFF, 0.10),
		SelectedRow:        hexa(0x0071E3, 0.25),
		Tile:               hex(0x48484B),
		OnInk:              hex(0x0D0D0F),
		CardShadow:         hexa(0x000000, 0),
		Ink:                hex(0xECECEC),
		Muted:              hex(0x9A9A9A),
		Label:              hex(0x8E8E93),
		Faint:              hex(0x8A8A90),
		Hairline:           hexa(0xFFFFFF, 0.10),
		Separator:          hex(0x2A2A2A),
		Edge:               hexa(0xFFFFFF, 0.16),
		CardEdge:           hexa(0xFFFFFF, 0.06),
		ProjectBorder:      hexa(0xFFFFFF, 0.08),
		FooterRule:         hex(0x232323),
		Ring:               hexa(0xD8D8DE, 0.55),
		Hover:              hexa(0xFFFFFF, 0.06),
		Selection:          hexa(0xFFFFFF, 0.09),
		Accent:             hex(0xD8D8DE),
		Brand:              hex(0x0071E3),
		Red:                hex(0xFF453A),
		Amber:              hex(0xF0A25C),
		Green:              hex(0x30D158),
		Purple:             hex(0xBF5AF2),
		Cyan:               hex(0x4CD4D4),
		Gold:               hex(0xE5B544),
	}
}

// PaletteFor resolves an appearance preference against the system scheme.
// onGround re-derives the fills that sit on content — chips, hover, the selected
// row — from the ground they sit on: a fixed grey reads as a bright box once a
// theme paints the card nearly black, and as a smudge on a light one.
func (p Palette) onGround(ground ui.Color) Palette {
	p.Chip = mixColor(ground, p.Ink, 0.10)
	p.ChipHover = mixColor(ground, p.Ink, 0.16)
	// The pointer states sit on the desk, the fill the window paints around
	// its cards — not on the card's own ground: derived from the card they
	// landed one level off the rail, which read as no hover at all. Each is a
	// fixed lightness step off that desk, away from it: a light surface
	// darkens, a dark one lightens.
	desk := deskFor(ground)
	lighter := luminance(desk) < 128
	p.Hover = stepBit(desk, hoverStep, lighter)
	p.Selection = stepBit(desk, selectionStep, lighter)
	p.SidebarHoverFill = bitAlpha(desk, hoverStep)
	p.SidebarPressedFill = bitAlpha(desk, selectionStep)
	return p
}

// The pointer states, as a lightness step off the surface they sit on.
const (
	hoverStep     = 14
	selectionStep = 23
)

// deskFor is the window's ground under a card: a light card sits on a
// slightly darker desk and a dark one on a slightly lighter desk.
func deskFor(ground ui.Color) ui.Color {
	if luminance(ground) > 128 {
		return mixColor(ground, ui.RGB(0x00, 0x00, 0x00), 0.05)
	}
	return mixColor(ground, ui.RGB(0xFF, 0xFF, 0xFF), 0.10)
}

// luminance is a colour's perceived brightness: 0 for black, 255 for white.
func luminance(c ui.Color) float32 {
	return 0.2126*float32(c.R) + 0.7152*float32(c.G) + 0.0722*float32(c.B)
}

// stepBit is base moved step lighter or darker, by mixing towards white or
// black rather than scaling: scaling a near-black desk to a lighter one
// overflows every channel and the hue is lost.
func stepBit(base ui.Color, step float32, lighter bool) ui.Color {
	// A plain mix towards white or black by the step's share of the full
	// range: enough to read, never the whole way to the extreme.
	towards := ui.RGB(0xFF, 0xFF, 0xFF)
	if !lighter {
		towards = ui.RGB(0x00, 0x00, 0x00)
	}
	return mixColor(base, towards, step/255)
}

// bitAlpha is the translucent overlay that moves a desk by step: white over a
// dark desk, black over a light one.
func bitAlpha(base ui.Color, step float32) ui.Color {
	alpha := step / 255
	if luminance(base) < 128 {
		return hexaAlpha(ui.RGB(0xFF, 0xFF, 0xFF), alpha*4)
	}
	return hexaAlpha(ui.RGB(0x00, 0x00, 0x00), alpha*4)
}

// absF is |f|.
func absF(f float32) float32 {
	if f < 0 {
		return -f
	}
	return f
}

// popoverPalette is the palette for content drawn on a popover: mygo fills the
// panel with the theme's Background — the canvas — not the page's ground, so the
// hover has to be derived from the canvas too. Derived from a light page ground
// it lands one level off the light canvas (#F0F0F1 on #F1F1F2), which reads as no
// hover at all.
func (a *App) popoverPalette() Palette {
	return a.palette.onGround(a.palette.Canvas)
}

func PaletteFor(preference string, systemDark bool) Palette {
	switch preference {
	case "light":
		return Light()
	case "dark":
		return Dark()
	}
	if systemDark {
		return Dark()
	}
	return Light()
}

// Theme maps the palette onto mygo's widget theme.
func (p Palette) Theme() *ui.Theme {
	t := *ui.LightTheme()
	if p.Dark {
		t = *ui.DarkTheme()
	}
	t.Dark = p.Dark
	t.Background = p.Canvas
	t.Surface = p.Surface
	t.SurfaceHover = p.ChipHover
	t.SurfacePressed = p.Chip
	t.Border = p.Separator
	t.Text = p.Ink
	t.TextMuted = p.Muted
	// MyGo rings a focused field, colours its caret and fills the checked
	// controls with the Accent, so it is the chrome's neutral emphasis: the
	// brand blue belongs to links and the marks that stand for one.
	t.Accent = p.Accent
	t.AccentHover = mixColor(p.Accent, p.Muted, 0.25)
	t.AccentPressed = mixColor(p.Accent, p.Muted, 0.45)
	t.AccentText = p.OnInk
	t.Danger = p.Red
	t.Warning = p.Amber
	t.Success = p.Green
	t.Selection = p.Selection
	t.Focus = p.Ring
	t.Inverse = p.Ink
	t.InverseText = p.Surface
	t.Scrollbar = p.Hairline
	t.Radius = 8
	t.Spacing = 4
	t.FontSize = 13
	return &t
}

// Layout tokens, in DIPs. Sizes live here and nowhere else.
const (
	railWidth float32 = 264
	// activityRailWidth holds the native traffic lights: they span x=4..~56,
	// so the rail leaves ~12pt of air past the green light — clear of the
	// drawer edge without a wide empty gap.
	activityRailWidth float32 = 68
	lightsRowHeight   float32 = 40
	railRowLeading    float32 = 22
	railGutter        float32 = 12
	dockGutter        float32 = 8
	navRowHeight      float32 = 36
	sessionRowHeight  float32 = 34
	// emptySessionRowHeight matches the Swift rail's empty line, shorter than a session row.
	emptySessionRowHeight float32 = 22
	sessionIndent         float32 = 12
	treeHInset            float32 = 12
	iconSlot              float32 = 18
	iconSize              float32 = 16
	iconTextGap           float32 = 10
	bottomBarHeight       float32 = 32
	bottomButtonSize      float32 = 28
	tabStripHeight        float32 = 38
	tabHeight             float32 = 28
	tabMinWidth           float32 = 110
	tabMaxWidth           float32 = 190
	dockWidth             float32 = 304
	readerListWidth       float32 = 300
	dockRowHeight         float32 = 32
	panelRadius           float32 = 10
	rowRadius             float32 = 8
	cardInset             float32 = 8
	cardGap               float32 = 8
	projectRowHeight      float32 = 36
	railSectionHeight     float32 = 28
	railSectionTop        float32 = 14
	railTopInset          float32 = 2
	navTopInset           float32 = 1
	railSectionBottom     float32 = 0
	cardRadius            float32 = 14
	toolButtonSize        float32 = 28
	topBarHeight          float32 = 40
	itemRadius            float32 = 10
	statusBarHeight       float32 = 32
	controlSize           float32 = 24
	// A project's "show more" row, and the rail's search field, which is one
	// of the rail's rows.
	showMoreRowHeight float32 = 30
	searchRowHeight   float32 = 32
	// The plate a session row's mark sits on.
	sessionTileSize float32 = 22
)
