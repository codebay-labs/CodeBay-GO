package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Palette is every color the chrome is allowed to use, one struct per appearance.
type Palette struct {
	Dark bool

	// SettingsGround and SettingsSide are the settings window's own ground and
	// sidebar: the window is a different surface from the main one.
	SettingsGround, SettingsSide s.Color
	// PopoverGround is the fill mygo uses for floating popovers and dialogs,
	// kept neutral rather than taking the window's atmospheric backdrop.
	PopoverGround s.Color

	Canvas, Surface, Raised, Rail, SideFill s.Color
	// RailGlyph..RailToolHover style the activity rail's glyphs, navigation
	// cards and quiet tool controls; the rail itself sits on the window backdrop.
	RailGlyph, RailGlyphHover, RailGlyphActive       s.Color
	RailHover, RailActiveFill, RailActiveEdge        s.Color
	RailActiveShadow, RailBorder, RailRule           s.Color
	RailToolGlyph, RailToolGlyphHover, RailToolHover s.Color
	// Drawer..DrawerFaint style the frosted floating sidebar card (Agent
	// sessions, Code explorer, Git commit tree) hovering over the backdrop.
	Drawer, DrawerEdge, DrawerShadow, DrawerDivider s.Color
	DrawerWell, DrawerWellHover, DrawerWellEdge     s.Color

	DrawerHover, DrawerPressed, DrawerMuted, DrawerFaint s.Color
	Chip, ChipHover                                      s.Color
	// SidebarHoverFill and SidebarPressedFill are the rail's pointer states,
	// a step under the selected row's plate.
	SidebarHoverFill, SidebarPressedFill s.Color
	// SelectedRow is the plate a selected rail row wears; Tile the plate a
	// session row's mark sits on; OnInk the ink drawn on Ink.
	SelectedRow, Tile, OnInk        s.Color
	CardShadow                      s.Color
	Ink, Muted, Label, Faint        s.Color
	Hairline, Separator, Edge, Ring s.Color
	// CardEdge is the rule around a column card, at rest; ProjectBorder the
	// plate a selected rail project wears, FooterRule the column's status rule.
	CardEdge, ProjectBorder, FooterRule   s.Color
	Hover, Selection                      s.Color
	Accent, Brand                         s.Color
	Red, Amber, Green, Purple, Cyan, Gold s.Color

	// Semantic danger ink/border and the shadow under floating dialogs.
	DangerInk, DangerBorder, FloatingShadow s.Color
}

func hex(v uint32) s.Color {
	return s.RGB(uint8(v>>16), uint8(v>>8), uint8(v))
}

func hexa(v uint32, alpha float32) s.Color {
	return s.RGBA(uint8(v>>16), uint8(v>>8), uint8(v), alpha)
}

// Light is the light palette.
func Light() Palette {
	return Palette{
		Canvas:         hex(0xF0F0EE),
		SettingsGround: hex(0xF8F8F6),
		SettingsSide:   hex(0xF0F0EE),
		PopoverGround:  hex(0xF8F8F6),
		Surface:        hex(0xFFFFFF),
		Raised:         hex(0xF1F1EF),
		Rail:           hex(0xF4F4F6),
		SideFill:       hex(0xF8F8F6),
		Chip:           hex(0xE9E9E6),
		ChipHover:      hex(0xE8E8E5),

		RailGlyph:          hex(0x6E6E77),
		RailGlyphHover:     hex(0x27272A),
		RailGlyphActive:    hex(0x111113),
		RailHover:          hexa(0x000000, 0.045),
		RailActiveFill:     hex(0xFFFFFF),
		RailActiveEdge:     hexa(0x000000, 0.05),
		RailActiveShadow:   hexa(0x000000, 0.06),
		RailBorder:         hexa(0x000000, 0.06),
		RailRule:           hexa(0x000000, 0.07),
		RailToolGlyph:      hex(0x71717A),
		RailToolGlyphHover: hex(0x18181B),
		RailToolHover:      hexa(0x000000, 0.05),

		Drawer:          hex(0xF0F0EE),
		DrawerEdge:      hexa(0x181B22, 0.06),
		DrawerShadow:    hexa(0x181B22, 0.05),
		DrawerDivider:   hexa(0x181B22, 0.06),
		DrawerWell:      hex(0xE9E9E6),
		DrawerWellHover: hex(0xE8E8E5),
		DrawerWellEdge:  s.Transparent,

		DrawerHover:   hexa(0x181B22, 0.045),
		DrawerPressed: hexa(0x181B22, 0.08),
		DrawerMuted:   hex(0x6C6C68),
		DrawerFaint:   hex(0x777975),

		SidebarHoverFill:   hexa(0x000000, 0.06),
		SidebarPressedFill: hexa(0x000000, 0.09),
		SelectedRow:        hex(0xE1E1DF),
		Tile:               hex(0xFFFFFF),
		OnInk:              hex(0xFFFFFF),
		CardShadow:         hexa(0x181B22, 0.06),
		Ink:                hex(0x30302E),
		Muted:              hex(0x6C6C68),
		Label:              hex(0x8E8E93),
		Faint:              hex(0xA0A0A0),
		Hairline:           hex(0xE2E2DF),
		Separator:          hex(0xE2E2DF),
		Edge:               hexa(0x000000, 0.14),
		CardEdge:           hexa(0x181B22, 0.07),
		ProjectBorder:      hex(0xE2E2E2),
		FooterRule:         hex(0xE8E8E5),
		Ring:               hexa(0x3A3A40, 0.55),
		Hover:              hexa(0x000000, 0.05),
		Selection:          hexa(0x000000, 0.07),
		Accent:             hex(0x3A3A40),
		Brand:              hex(0x356E5C),
		Red:                hex(0xFF3B30),
		Amber:              hex(0xD97757),
		Green:              hex(0x23864D),
		Purple:             hex(0xAF52DE),
		Cyan:               hex(0x0E8A8A),
		Gold:               hex(0xD9A227),
		DangerInk:          hex(0xB42318),
		DangerBorder:       hexaAlpha(hex(0xB42318), 0.55),
		FloatingShadow:     hexa(0x181B22, 0.14),
	}
}

// Dark is the dark palette.
func Dark() Palette {
	return Palette{
		Dark:           true,
		Canvas:         hex(0x191919),
		SettingsGround: hex(0x191919),
		SettingsSide:   hex(0x242424),
		PopoverGround:  hex(0x252525),
		Surface:        hex(0x232323),
		Raised:         hex(0x2D2D2D),
		Rail:           hex(0x161618),
		SideFill:       hex(0x252525),
		Chip:           hex(0x222328),
		ChipHover:      hex(0x2B2D34),

		RailGlyph:          hex(0x8E8E98),
		RailGlyphHover:     hex(0xD4D4D8),
		RailGlyphActive:    hex(0xF4F4F5),
		RailHover:          hexa(0xFFFFFF, 0.06),
		RailActiveFill:     hex(0x27272C),
		RailActiveEdge:     hexa(0xFFFFFF, 0.06),
		RailActiveShadow:   hexa(0x000000, 0.25),
		RailBorder:         hexa(0xFFFFFF, 0.06),
		RailRule:           hexa(0xFFFFFF, 0.08),
		RailToolGlyph:      hex(0x8E8E98),
		RailToolGlyphHover: hex(0xF4F4F5),
		RailToolHover:      hexa(0xFFFFFF, 0.07),

		Drawer:          hex(0x242424),
		DrawerEdge:      hexa(0xFFFFFF, 0.08),
		DrawerShadow:    hexa(0x000000, 0.36),
		DrawerDivider:   hexa(0xFFFFFF, 0.06),
		DrawerWell:      hex(0x2B2B2A),
		DrawerWellHover: hex(0x353534),
		DrawerWellEdge:  s.Transparent,

		DrawerHover:   hexa(0xFFFFFF, 0.05),
		DrawerPressed: hexa(0xFFFFFF, 0.09),
		DrawerMuted:   hex(0xA5A5A1),
		DrawerFaint:   hex(0x9A9A97),

		SidebarHoverFill:   hexa(0xFFFFFF, 0.07),
		SidebarPressedFill: hexa(0xFFFFFF, 0.10),
		SelectedRow:        hex(0x353534),
		Tile:               hex(0x2E313A),
		OnInk:              hex(0x191919),
		CardShadow:         hexa(0x000000, 0.40),
		Ink:                hex(0xE8E8E6),
		Muted:              hex(0xA5A5A1),
		Label:              hex(0x8E8E93),
		Faint:              hex(0x8A8A90),
		Hairline:           hex(0x30302F),
		Separator:          hex(0x30302F),
		Edge:               hexa(0xFFFFFF, 0.16),
		CardEdge:           hexa(0xFFFFFF, 0.08),
		ProjectBorder:      hexa(0xFFFFFF, 0.08),
		FooterRule:         hex(0x21232A),
		Ring:               hexa(0xD8D8DE, 0.55),
		Hover:              hexa(0xFFFFFF, 0.06),
		Selection:          hexa(0xFFFFFF, 0.09),
		Accent:             hex(0xD8D8DE),
		Brand:              hex(0x9DC9B6),
		Red:                hex(0xFF453A),
		Amber:              hex(0xF0A25C),
		Green:              hex(0x6CDA97),
		Purple:             hex(0xBF5AF2),
		Cyan:               hex(0x4CD4D4),
		Gold:               hex(0xE5B544),
		DangerInk:          hex(0xFF928B),
		DangerBorder:       hexaAlpha(hex(0xFF928B), 0.55),
		FloatingShadow:     hexa(0x000000, 0.36),
	}
}

// PaletteFor resolves an appearance preference against the system scheme.
// onGround re-derives the fills that sit on content — chips, hover, the selected
// row — from the ground they sit on: a fixed grey reads as a bright box once a
// theme paints the card nearly black, and as a smudge on a light one.
func (p Palette) onGround(ground s.Color) Palette {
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
func deskFor(ground s.Color) s.Color {
	if luminance(ground) > 128 {
		return mixColor(ground, s.RGB(0x00, 0x00, 0x00), 0.05)
	}
	return mixColor(ground, s.RGB(0xFF, 0xFF, 0xFF), 0.10)
}

// luminance is a colour's perceived brightness: 0 for black, 255 for white.
func luminance(c s.Color) float32 {
	return 0.2126*float32(c.R) + 0.7152*float32(c.G) + 0.0722*float32(c.B)
}

// stepBit is base moved step lighter or darker, by mixing towards white or
// black rather than scaling: scaling a near-black desk to a lighter one
// overflows every channel and the hue is lost.
func stepBit(base s.Color, step float32, lighter bool) s.Color {
	// A plain mix towards white or black by the step's share of the full
	// range: enough to read, never the whole way to the extreme.
	towards := s.RGB(0xFF, 0xFF, 0xFF)
	if !lighter {
		towards = s.RGB(0x00, 0x00, 0x00)
	}
	return mixColor(base, towards, step/255)
}

// bitAlpha is the translucent overlay that moves a desk by step: white over a
// dark desk, black over a light one.
func bitAlpha(base s.Color, step float32) s.Color {
	alpha := step / 255
	if luminance(base) < 128 {
		return hexaAlpha(s.RGB(0xFF, 0xFF, 0xFF), alpha*4)
	}
	return hexaAlpha(s.RGB(0x00, 0x00, 0x00), alpha*4)
}

// absF is |f|.
func absF(f float32) float32 {
	if f < 0 {
		return -f
	}
	return f
}

// popoverPalette is the palette for content drawn on a popover: mygo fills the
// panel with the theme's Background (PopoverGround), not the page's ground, so
// the hover has to be derived from that ground too.
func (a *App) popoverPalette() Palette {
	return a.palette.onGround(a.palette.PopoverGround)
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
	t.Background = p.PopoverGround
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
	t.Focus = p.Brand
	t.FocusRingWidth = 1
	t.FocusRingOffset = 0
	t.Inverse = p.Ink
	t.InverseText = p.Surface
	t.Scrollbar = p.Hairline
	t.Radius = panelControlRadius
	t.Spacing = 4
	t.FontSize = 13
	return &t
}

// switchControl is a Switch whose on track can be told from its knob. MyGo paints
// the knob pure white whatever the theme, and the chrome's neutral Accent is
// near-white in the dark theme, so the on state read as one blank white pill. The
// brand colour is the app's live/active tone and separates the two in both themes.
func (a *App) switchControl(on *bool, changed ...func()) ui.Element {
	th := *a.palette.Theme()
	th.Background = s.Transparent
	th.Accent = a.palette.Brand
	var sw ui.Element
	ui.Themed(&th).Style(s.NoShrink(true)).Children(func() {
		v := bindUI(on)
		sw = ui.Switch(v, "").OnChange(func() {
			*on = v.Peek()
			if len(changed) > 0 && changed[0] != nil {
				changed[0]()
			}
		})
	})
	return sw
}

// Shared workspace typography and control sizes in DIPs.
const (
	workspaceTitleFont     float32 = 13.5
	sectionTitleFont       float32 = 12.5
	listItemFont           float32 = 12
	actionFont             float32 = 11.5
	metaFont               float32 = 11
	badgeFont              float32 = 10.5
	badgeHeight            float32 = 20
	treeRowHeight          float32 = 28
	conversationLineHeight float32 = 1.55
)

// Layout tokens, in DIPs. Sizes live here and nowhere else.
const (
	railWidth    float32 = 264
	railMinWidth float32 = 220
	railMaxWidth float32 = 440
	// TrafficLightInset centers the native 60pt control group in the rail.
	TrafficLightInset                 = 4
	activityRailWidth         float32 = 60 + 2*TrafficLightInset
	railModeSize              float32 = 44
	railModeGlyph             float32 = 22
	lightsRowHeight           float32 = 43
	desktopTwoLineTitleHeight float32 = 58
	railRowLeading            float32 = 22
	railGutter                float32 = 12
	dockGutter                float32 = 8
	navRowHeight              float32 = 36
	sessionRowHeight          float32 = 34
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
	// railCardGap is the gap between the activity rail and the floating card
	// beside it: flush, so the sidebar sits right against the rail; the drawer
	// and main card keep cardInset elsewhere.
	railCardGap       float32 = 0
	cardGap           float32 = 8
	projectRowHeight  float32 = 36
	railSectionHeight float32 = 28
	railSectionTop    float32 = 14
	railTopInset      float32 = 2
	navTopInset       float32 = 1
	railSectionBottom float32 = 0
	cardRadius        float32 = 9
	toolButtonSize    float32 = 28
	topBarHeight      float32 = 40
	itemRadius        float32 = 10
	statusBarHeight   float32 = 32
	controlSize       float32 = 24
	// A project's "show more" row, and the rail's search field, which is one
	// of the rail's rows.
	showMoreRowHeight float32 = 30
	searchRowHeight   float32 = 32
	// The plate a session row's mark sits on.
	sessionTileSize float32 = 22
)

// drawWindowBackdrop paints the window's unified bottommost neutral canvas:
// understated and theme-agnostic so any light or dark workspace theme pairs
// cleanly with the activity rail and floating rounded cards.
func (a *App) drawWindowBackdrop(p *ui.Painter, r ui.Rect) {
	if a.palette.Dark {
		p.FillGradient(r, ui.LinearGradient{
			Angle: 180,
			Oklab: true,
			Stops: []ui.GradientStop{
				{Color: hex(0x0B0C0F), At: 0},
				{Color: hex(0x191919), At: 0.55},
				{Color: hex(0x07080A), At: 1},
			},
		}, 0)
		return
	}
	p.FillGradient(r, ui.LinearGradient{
		Angle: 180,
		Oklab: true,
		Stops: []ui.GradientStop{
			{Color: hex(0xF1F2F5), At: 0},
			{Color: hex(0xECEEF2), At: 0.55},
			{Color: hex(0xE7E9EE), At: 1},
		},
	}, 0)
}
