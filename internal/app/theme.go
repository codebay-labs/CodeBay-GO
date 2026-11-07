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
	Chip, ChipHover                         ui.Color
	// SidebarHoverFill and SidebarPressedFill are the rail's pointer states,
	// a step under the selected row's plate.
	SidebarHoverFill, SidebarPressedFill ui.Color
	// SelectedRow is the plate a selected rail row wears; Tile the plate a
	// session row's mark sits on; OnInk the ink drawn on Ink.
	SelectedRow, Tile, OnInk        ui.Color
	CardShadow                      ui.Color
	Ink, Muted, Label, Faint        ui.Color
	Hairline, Separator, Edge, Ring ui.Color
	// CardEdge is the 0.5pt rule around a column card, at rest.
	CardEdge                              ui.Color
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
		Canvas:         hex(0xF1F1F2),
		SettingsGround: hex(0xEFEFF0),
		SettingsSide:   hex(0xF5F5F7),
		Surface:        hex(0xFFFFFF),
		Raised:         hex(0xF5F5F7),
		Rail:           hex(0xF5F5F7),
		SideFill:       hex(0xF4F4F5),
		Chip:           hex(0xF5F5F7),
		ChipHover:      hex(0xEDEDEF),

		SidebarHoverFill:   hexa(0x000000, 0.06),
		SidebarPressedFill: hexa(0x000000, 0.09),
		SelectedRow:        hex(0xFFFFFF),
		Tile:               hex(0xFFFFFF),
		OnInk:              hex(0xFFFFFF),
		CardShadow:         hexa(0x000000, 0.04),
		Ink:                hex(0x1D1D1F),
		Muted:              hex(0x86868B),
		Label:              hex(0x8E8E93),
		Faint:              hex(0x9A9AA0),
		Hairline:           hexa(0x000000, 0.08),
		Separator:          hex(0xE8E8ED),
		Edge:               hexa(0x000000, 0.14),
		CardEdge:           hexa(0x000000, 0.10),
		Ring:               hexa(0x3A3A40, 0.55),
		Hover:              hexa(0x000000, 0.05),
		Selection:          hexa(0x000000, 0.07),
		Accent:             hex(0x3A3A40),
		Brand:              hex(0x0066CC),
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
		Canvas:         hex(0x262628),
		SettingsGround: hex(0x0D0D0F),
		SettingsSide:   hex(0x1C1C1E),
		Surface:        hex(0x1C1C1E),
		Raised:         hex(0x232326),
		Rail:           hex(0x1C1C1E),
		SideFill:       hex(0x1C1C1E),
		Chip:           hex(0x2C2C2E),
		ChipHover:      hex(0x38383A),

		SidebarHoverFill:   hexa(0xFFFFFF, 0.07),
		SidebarPressedFill: hexa(0xFFFFFF, 0.10),
		SelectedRow:        hex(0x3A3A3D),
		Tile:               hex(0x48484B),
		OnInk:              hex(0x0D0D0F),
		CardShadow:         hexa(0x000000, 0),
		Ink:                hex(0xF2F2F3),
		Muted:              hex(0x8E8E93),
		Label:              hex(0x8E8E93),
		Faint:              hex(0x6C6C74),
		Hairline:           hexa(0xFFFFFF, 0.10),
		Separator:          hex(0x38383A),
		Edge:               hexa(0xFFFFFF, 0.16),
		CardEdge:           hexa(0xFFFFFF, 0.10),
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
	towards := p.Ink
	p.Chip = mixColor(ground, towards, 0.10)
	p.ChipHover = mixColor(ground, towards, 0.16)
	p.Hover = mixColor(ground, towards, 0.06)
	p.Selection = mixColor(ground, towards, 0.09)
	return p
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
	railWidth        float32 = 244
	railMinWidth     float32 = 200
	railMaxWidth     float32 = 360
	lightsRowHeight  float32 = 50
	railRowLeading   float32 = 22
	railGutter       float32 = 8
	dockGutter       float32 = 8
	navRowHeight     float32 = 36
	sessionRowHeight float32 = 34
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
	dockWidth             float32 = 252
	readerListWidth       float32 = 300
	dockRowHeight         float32 = 32
	panelRadius           float32 = 10
	rowRadius             float32 = 8
	cardInset             float32 = 7.5
	railToggleLeading     float32 = 85
	cardGap               float32 = 8
	projectRowHeight      float32 = 36
	railSectionHeight     float32 = 28
	railSectionTop        float32 = 14
	railTopInset          float32 = 2
	navTopInset           float32 = 1
	railSectionBottom     float32 = 0
	cardRadius            float32 = 14
	composerRadius        float32 = 20
	composerMaxWidth      float32 = 720
	homeMarkSize          float32 = 40
	sendButtonSize        float32 = 32
	toolButtonSize        float32 = 28
	topBarHeight          float32 = 40
	itemRadius            float32 = 10
	statusBarHeight       float32 = 28
	controlSize           float32 = 24
	// A project's "show more" row, and the rail's search field, which is one
	// of the rail's rows.
	showMoreRowHeight  float32 = 30
	searchRowHeight    float32 = 32
	commitBoxMinHeight float32 = 84
	// The plate a session row's mark sits on.
	sessionTileSize float32 = 22
)
