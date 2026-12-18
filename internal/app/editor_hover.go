package app

import (
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// ideaHover draws what the language server answered as IDEA's Quick
// Documentation: a raised card whose declaration stays in the editor's font
// and whose prose is set as Markdown, links the reader can follow.
//
// The editor hands over the raw Markdown, as some servers answer with a
// declaration, some with prose and some with both; rendering it is what the
// popup was missing, not the card around it.
func (a *App) ideaHover(panel ui.Element, h *editor.HoverCard) {
	c := ui.Current()
	t := c.Theme()
	et := h.Theme()
	panel.Style(s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8), s.Shadow(s.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: 0, Color: s.RGBA(0, 0, 0, 0.16)}), s.Padding(10, 14), s.MaxWidth(620)).Selectable()
	// Attached cards are not clamped to the window by the engine: a card
	// taller than the window would hang off its bottom edge. IDEA keeps the
	// card on screen and scrolls the rest, which ScrollY already allows.
	if view := c.Size().Get().Height; view > 0 {
		panel.Style(s.MaxHeight(view - 16))
	}
	panel.Children(func() {
		for _, d := range h.Diagnostics() {
			ui.Row().Style(s.Gap(t.Space(1.5))).Children(func() {
				ui.Box().Style(s.Width(3), s.Radius(1.5), s.Background(et.SeverityColor(d.Severity)), s.AlignSelf(s.Stretch))
				msg := d.Message
				if d.Source != "" {
					msg += " (" + d.Source + ")"
				}
				ui.Text(msg).Style(s.FontSize(t.FontSize-1), s.Shrink(1))
			})
		}
		if text := h.Text(); text != "" {
			theme := a.hoverMarkdownTheme(h.Font())
			markdown.View(text, &markdown.Options{
				Theme:          theme,
				OnLink:         a.openPreviewLink,
				WrapCode:       true,
				ShareSelection: true,
				// A hover is a quick answer, not a page: the code of a block
				// without the page's language label and copy button.
				CodeBlock: func(block *markdown.CodeBlockView) {
					ui.Column().Direction(ui.LeftToRight).
						Style(s.Background(theme.CodeBlockBackground), s.Radius(6), s.AlignSelf(s.Stretch), s.Overflow(s.Clip)).
						Children(func() { block.Body() })
				},
			})
		}
		h.Content()
	})
}

// ShowHoverForRender puts Markdown on the reader's card, at its first word,
// so the headless frames show it without a pointer.
func (a *App) ShowHoverForRender(text string) {
	tab := a.currentReaderTab()
	if tab == nil || tab.state == nil {
		return
	}
	body := tab.state.Buffer.String()
	start := strings.IndexFunc(body, func(r rune) bool {
		return r == '_' || r == '$' || unicode.IsLetter(r)
	})
	if start < 0 {
		return
	}
	begin, end := wordRangeAt(body, start)
	tab.state.ShowHover(begin, end, text, nil)
}

// CloseHoverForRender hides the card again.
func (a *App) CloseHoverForRender() {
	if tab := a.currentReaderTab(); tab != nil && tab.state != nil {
		tab.state.Run(editor.Cancel)
	}
}

// hoverMarkdownTheme is the page's Markdown, set for a card rather than a
// page: tighter blocks, code in the editor's own face so a declaration lines
// up with the code it came from.
func (a *App) hoverMarkdownTheme(font editor.Font) *markdown.Theme {
	base := a.palette.Theme()
	theme := markdown.DefaultTheme(base)
	theme.FontSize = base.FontSize
	theme.CodeFont = font.Family
	theme.Link = a.palette.Brand
	theme.LineHeight = 1.4
	theme.BlockSpacing = 0.6
	theme.CodeSize = 0.92
	theme.CodeBlockPadding = 0.5
	theme.CodeBlockRadius = 6
	return theme
}
