package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Shared geometry in logical pixels, based on the topic inspector.
const (
	panelCardRadius    = 11
	panelTitleSize     = 15
	panelSectionSize   = 13
	panelBlockGap      = 16
	panelControlHeight = 30
	panelControlRadius = 7
	panelRowMinHeight  = 48
	messageRadius      = 12
	panelBadgeRadius   = 5
	panelRowRadius     = 8
	panelCompactHeight = 24
	panelToolHeight    = 28
	panelFormGap       = 12
	panelFieldGap      = 5
	panelCardPadY      = 12
	panelCardPadX      = 14
)

func panelCard(el ui.Element, p Palette) ui.Element {
	return el.Style(panelCardStyle(p))
}

func panelSelectableCard(el ui.Element, p Palette, active bool) ui.Element {
	card := panelCard(el, p)
	if active {
		return card.Style(s.Background(p.SelectedRow), s.BorderColor(hexaAlpha(p.Brand, 0.22)))
	}
	return card.Style(s.Hover(s.Background(p.DrawerWellHover)))
}

func panelCardStyle(p Palette) s.Attr {
	return s.Of(s.Radius(panelCardRadius), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline))
}

func (p Palette) outgoingBubble() (s.Color, s.Color) {
	if p.Dark {
		return hex(0x30312F), s.Transparent
	}
	return hex(0xECEEEA), s.Transparent
}

func panelRowState(p Palette, selected bool) s.Attr {
	if selected {
		return s.Background(p.SelectedRow)
	}
	return s.Hover(s.Background(p.DrawerHover))
}

func panelTab(p Palette, active bool) ui.Element {
	return ui.Row().Style(s.Height(tabHeight), s.MinWidth(tabMinWidth), s.MaxWidth(tabMaxWidth), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.Radius(itemRadius), panelRowState(p, active))
}

// Reserve the same inset in both states to keep labels stationary.
func styleDrawerRow(row ui.Element, p Palette, selected bool) {
	row.Style(s.BorderWidth(1), s.BorderColor(s.Transparent), panelRowState(p, selected))
}

// All desktop dialogs share the same Sage surface as the direct-message picker.
func desktopDialogSurface(p Palette) s.Attr {
	return s.Of(s.Padding(20), s.Gap(12), s.Radius(16), s.Background(p.Drawer), s.BorderWidth(0), s.Shadow(s.BoxShadow{Y: 12, Blur: 40, Color: s.RGBA(0, 0, 0, .20)}))
}

// Standard MyGo layers own focus, escape, backdrop and dismissal.
func panelDialog(open *ui.Signal[bool], body func(ui.Element)) {
	ui.DialogBase(open, func(back, panel ui.Element) {
		desktopModalBackdrop(back)
		panel.Style(s.MinWidth(dialogWidth(280, 48)), s.MaxWidth(560), desktopDialogSurface(PaletteFor("", ui.Current().Theme().Dark)))
		body(panel)
	})
}

// Form content fits inside MyGo's default padding. Actions stay together
// and wrap when translated labels need more space.
func panelForm(width float32) ui.Element {
	return ui.Column().Style(s.Width(dialogWidth(width, dialogInsets)), s.Gap(panelFormGap))
}

func panelActions() ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.End), s.Wrap(true), s.NoShrink(true))
}

func panelTitle(ink s.Color) s.Attr {
	return s.Of(s.FontSize(panelTitleSize), s.FontWeight(600), s.TextColor(ink))
}

func panelSection(ink s.Color) s.Attr {
	return s.Of(s.FontSize(panelSectionSize), s.FontWeight(600), s.TextColor(ink))
}

func panelFieldStyle(p Palette) s.Attr {
	return s.Of(s.Radius(panelControlRadius), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.DrawerWellEdge), s.TextColor(p.Ink))
}

// modalFieldStyle is shared by every editable field in the desktop modal
// forms. The focus border is the same one-pixel outline as the resting
// border, with the Sage brand colour instead of native white emphasis.
func modalFieldStyle(p Palette) s.Attr {
	return s.Of(s.MinHeight(panelControlHeight), s.Padding(5, 10), s.Radius(panelControlRadius+1),
		s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.Hairline),
		s.TextColor(p.Ink), s.FontSize(13), s.FontWeight(s.Regular),
		s.PlaceholderColor(p.DrawerFaint),
		s.Hover(s.BorderColor(p.Edge)), s.Focused(s.BorderColor(p.Brand)),
		s.Invalid(s.BorderColor(p.Red)))
}

func panelTextInput(p Palette, value *ui.Signal[string]) *ui.TextInputElement {
	field := ui.TextInput(value)
	field.Style(modalFieldStyle(p)).FocusRing(false)
	return field
}

func panelTextArea(p Palette, value *ui.Signal[string]) *ui.TextAreaElement {
	field := ui.TextArea(value)
	field.Style(modalFieldStyle(p)).FocusRing(false)
	return field
}

func panelSearchStyle(p Palette) s.Attr {
	return s.Of(s.Height(panelControlHeight), s.Padding(0, 8), s.Gap(6), s.Radius(panelControlRadius), s.Align(s.Center), panelFieldStyle(p))
}

func panelSearchRow(p Palette, content func()) ui.Element {
	return ui.Row().Style(panelSearchStyle(p)).Children(func() {
		if svg := Chrome("search"); svg != nil {
			ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.DrawerFaint), s.NoShrink(true))
		}
		content()
	})
}

func panelSegmentGroup(p Palette) ui.Element {
	return ui.Row().Style(s.Padding(2), s.Gap(2), s.Radius(panelControlRadius+2), s.Background(p.DrawerWell), s.Align(s.Center))
}

// A segment owns visual states. Callers supply geometry, contents and behavior.
func panelSegment(p Palette, selected bool, label string) (ui.Element, s.Color) {
	btn := ui.ButtonBase().Label(label).Style(s.Radius(panelControlRadius), s.Justify(s.Center), s.Align(s.Center), panelRowState(p, selected))
	if selected {
		return btn, p.Brand
	}
	return btn, p.Muted
}

type choiceSize uint8

const (
	regularChoice choiceSize = iota
	compactChoice
)

func panelChoice(p Palette, label string, selected bool, size choiceSize) ui.Element {
	height, padding, font := float32(26), float32(9), float32(12)
	if size == compactChoice {
		height, padding, font = 22, 7, 11
	}
	btn, ink := panelSegment(p, selected, label)
	btn.Style(s.Height(height), s.Padding(0, padding))
	btn.Children(func() {
		text := ui.Text(label).Style(s.FontSize(font), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"))
		if selected {
			text.Style(s.FontWeight(600))
		}
	})
	return btn
}

// Topic kinds and policy warnings use their semantic tint.
func panelTintedChoice(p Palette, label string, selected bool, tint s.Color) ui.Element {
	if selected {
		p.Brand = tint
		p.SelectedRow = mixColor(p.Surface, tint, 0.14)
	}
	return panelChoice(p, label, selected, regularChoice)
}

func (p Palette) primaryFill() s.Color {
	if p.Dark {
		return hex(0xA2CDB9)
	}
	return hex(0x397364)
}

func (p Palette) primaryInk() s.Color {
	if p.Dark {
		return hex(0x14251E)
	}
	return hex(0xFFFFFF)
}

func panelPrimaryStyle(p Palette) s.Attr {
	fill := p.primaryFill()
	hover := mixColor(fill, hex(0x000000), 0.10)
	pressed := mixColor(fill, hex(0x000000), 0.18)
	if p.Dark {
		hover = mixColor(fill, hex(0xFFFFFF), 0.10)
	}
	return s.Of(
		s.Radius(panelControlRadius),
		s.Background(fill),
		s.TextColor(p.primaryInk()),
		s.Hover(s.Background(hover)),
		s.Pressed(s.Background(pressed)),
	)
}

// Keep MyGo's keyboard, focus and disabled behavior on action buttons.
func panelPrimaryButton[V ui.StringValue](label V) ui.Element {
	return ui.PrimaryButton(label).Style(panelPrimaryStyle(PaletteFor("", ui.Current().Theme().Dark)))
}

func (p Palette) dangerInk() s.Color {
	if p.DangerInk.A > 0 {
		return p.DangerInk
	}
	if p.Dark {
		return hex(0xFF928B)
	}
	return hex(0xB42318)
}

func (p Palette) dangerBorder() s.Color {
	if p.DangerBorder.A > 0 {
		return p.DangerBorder
	}
	return hexaAlpha(p.dangerInk(), 0.55)
}

func panelDangerStyle(p Palette) s.Attr {
	ink := p.dangerInk()
	return s.Of(s.Radius(panelControlRadius), s.TextColor(ink), s.BorderWidth(1), s.BorderColor(p.dangerBorder()), s.Background(hexaAlpha(ink, 0.07)), s.Hover(s.Background(hexaAlpha(ink, 0.14))), s.Pressed(s.Background(hexaAlpha(ink, 0.21))))
}

func dangerButton(label string) ui.Element {
	return ui.Button(label).Style(panelDangerStyle(PaletteFor("", ui.Current().Theme().Dark)))
}

func panelPlainStyle(p Palette) s.Attr {
	return s.Of(s.Radius(panelControlRadius), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline), s.TextColor(p.Ink), s.Hover(s.Background(p.ChipHover)), s.Pressed(s.Background(p.Chip)))
}

func floatingPanel(p Palette) s.Attr {
	shadow := p.FloatingShadow
	if shadow.A <= 0 {
		shadow = hexa(0x181B22, 0.14)
		if p.Dark {
			shadow = hexa(0, 0.36)
		}
	}
	return s.Of(panelCardStyle(p), s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: shadow}))
}

// The dialog heading and the close affordance are identical for forms,
// selectors and command sheets, rather than inheriting inspector headings.
func desktopDialogTitle(p Palette) s.Attr {
	return s.Of(s.FontSize(17), s.FontWeight(550), s.TextColor(p.Ink))
}

func (a *App) desktopDialogHeader(title, closeLabel string, close func()) {
	p := a.palette
	ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Text(title).Style(desktopDialogTitle(p), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		a.desktopTopButton("x", closeLabel, false, close)
	})
}

// Low-contrast secondary actions and a single brand-filled primary anchor.
func dialogSecondaryButton(p Palette, label string) ui.Element {
	return ui.Button(label).Style(s.Height(30), s.Padding(0, 14), s.Radius(7), s.FontSize(12), s.FontWeight(400),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(p.Muted),
		s.Hover(s.Background(p.DrawerHover)), s.Pressed(s.Background(p.SelectedRow)))
}

func dialogPrimaryButton(label string) ui.Element {
	return panelPrimaryButton(label).Style(s.Height(30), s.Padding(0, 14), s.Radius(7), s.FontSize(12), s.FontWeight(500))
}

// panelField renders a labeled form field with an optional hint below it.
func panelField(p Palette, label, hint string, control func()) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.Gap(panelFieldGap)).Children(func() {
		if label != "" {
			ui.Text(label).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.Ink))
		}
		control()
		if hint != "" {
			ui.Text(hint).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
		}
	})
}

// panelIconButton is a square icon-only button sized to its glyph.
func panelIconButton(p Palette, icon, label string, size float32) ui.Element {
	btn := ui.ButtonBase().Label(label).Style(
		s.Width(size),
		s.Height(size),
		s.Radius(panelControlRadius),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Hover(s.Background(p.Hover)),
		s.Pressed(s.Background(p.Selection)),
	)
	btn.Children(func() {
		if svg := Chrome(icon); svg != nil {
			glyph := max(12, min(16, size-10))
			ui.Icon(svg).Style(s.Width(glyph), s.Height(glyph), s.TextColor(p.Muted), s.NoShrink(true))
		}
	})
	return btn
}

// panelPill renders a compact semantic badge.
func panelPill(p Palette, text string, tint s.Color) ui.Element {
	return ui.Row().Style(
		s.Height(badgeHeight),
		s.Padding(0, 6),
		s.Radius(panelBadgeRadius),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Background(hexaAlpha(tint, 0.12)),
	).Children(func() {
		ui.Text(text).Style(s.FontSize(badgeFont), s.FontWeight(550), s.TextColor(tint), s.SingleLine(true))
	})
}

// panelFormScroll wraps a dialog form body in a bounded scroll view.
func panelFormScroll(scroll *ui.ScrollState, maxH, reserved float32, body func()) ui.Element {
	sv := ui.ScrollView()
	if scroll != nil {
		sv.TrackScroll(scroll)
	}
	return sv.Style(
		s.Width(s.Fill),
		s.MinHeight(0),
		s.MaxHeight(dialogHeight(maxH, dialogInsets+reserved)),
		s.Gap(panelFormGap),
	).Children(body)
}

// Keep long collections scrollable without moving the dialog actions.
func panelDialogList(p Palette, scroll *ui.ScrollState, limit, otherContent float32, body func()) {
	sv := ui.ScrollView()
	if scroll != nil {
		sv.TrackScroll(scroll)
	}
	sv.Style(panelCardStyle(p), s.Width(s.Fill), s.MinHeight(0), s.MaxHeight(dialogHeight(limit, dialogInsets+otherContent)), s.Padding(8, 10), s.Gap(6)).Children(body)
}

// panelSelectActions renders compact Select All and Invert buttons for multi-select lists.
func panelSelectActions(p Palette, disabled bool, onAll, onInvert func()) {
	ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		allBtn := ui.Button(t("全选", "Select All")).Style(s.Height(22), s.Padding(0, 8), s.FontSize(metaFont), panelPlainStyle(p)).Disabled(disabled)
		allBtn.OnClick(func() {
			if onAll != nil {
				onAll()
			}
		})
		invBtn := ui.Button(t("反选", "Invert")).Style(s.Height(22), s.Padding(0, 8), s.FontSize(metaFont), panelPlainStyle(p)).Disabled(disabled)
		invBtn.OnClick(func() {
			if onInvert != nil {
				onInvert()
			}
		})
	})
}

// MyGo Dialog reserves 24 DIPs on each side, plus the panel's 1 DIP border.
// Use live dimensions so resizing does not rebuild fields or scroll views.
const (
	dialogFrame  = 2 * (24 + 1)
	dialogInsets = dialogFrame + 2*20
)

func dialogWidth(limit, reserved float32) func() float32 {
	size := ui.Current().Size()
	return func() float32 { return min(limit, max(0, size.Get().Width-reserved)) }
}

func dialogHeight(limit, reserved float32) func() float32 {
	size := ui.Current().Size()
	return func() float32 { return min(limit, max(0, size.Get().Height-reserved)) }
}
