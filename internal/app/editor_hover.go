package app

import (
	"strings"
	"unicode"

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
func (a *App) ideaHover(c *ui.Context, panel ui.Element, h *editor.HoverCard) {
	t := c.Theme()
	et := h.Theme()
	panel.Background(t.Surface).Border(1, t.Border).Radius(8).
		Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.16)).
		Padding(10, 14).MaxWidth(620).Selectable()
	// Attached cards are not clamped to the window by the engine: a card
	// taller than the window would hang off its bottom edge. IDEA keeps the
	// card on screen and scrolls the rest, which ScrollY already allows.
	if _, view := c.Size(); view > 0 {
		panel.MaxHeight(view - 16)
	}
	panel.Children(func() {
		for _, d := range h.Diagnostics() {
			ui.Row(c).Gap(t.Space(1.5)).Children(func() {
				ui.Box(c).Width(3).Radius(1.5).Background(et.SeverityColor(d.Severity)).AlignSelf(ui.Stretch)
				msg := d.Message
				if d.Source != "" {
					msg += " (" + d.Source + ")"
				}
				ui.Text(c, msg).FontSize(t.FontSize - 1).Shrink(1)
			})
		}
		if text := h.Text(); text != "" {
			theme := a.hoverMarkdownTheme(h.Font())
			markdown.View(c, text, &markdown.Options{
				Theme:          theme,
				OnLink:         a.openPreviewLink,
				WrapCode:       true,
				ShareSelection: true,
				// A hover is a quick answer, not a page: the code of a block
				// without the page's language label and copy button.
				CodeBlock: func(c *ui.Context, block *markdown.CodeBlockView) {
					ui.Column(c).Direction(ui.LeftToRight).
						Background(theme.CodeBlockBackground).Radius(6).
						AlignSelf(ui.Stretch).Clip().
						Children(func() { block.Body(c) })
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
func (a *App) hoverMarkdownTheme(font ui.Font) *markdown.Theme {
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
