package app

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// The stock Markdown table caps each column independently, which leaves
// substantial unused space in a chat bubble. Fit to the actual viewport:
// preserve compact identifier columns, distribute the rest to prose, and
// scroll only when the aggregate readable minimum cannot fit.
func channelTableWidths(preferred, minimum []float32, available float32) []float32 {
	out := slices.Clone(minimum)
	var minTotal, desiredTotal float32
	for i, p := range preferred {
		minTotal += minimum[i]
		desiredTotal += max(p, minimum[i])
	}
	usable := max(available, minTotal)
	if usable <= minTotal || len(out) == 0 {
		return out
	}
	if usable < desiredTotal {
		extra := usable - minTotal
		for i, p := range preferred {
			out[i] += extra * (max(p, minimum[i]) - minimum[i]) / (desiredTotal - minTotal)
		}
		return out
	}
	var weight float32
	for i, p := range preferred {
		out[i] = max(p, minimum[i])
		// Extra width should favor long prose, not tiny index fields.
		weight += max(36, out[i])
	}
	extra := usable - desiredTotal
	for i := range out {
		out[i] += extra * max(36, out[i]) / weight
	}
	return out
}

type channelTableCell struct {
	source, plain string
}
type channelTableRow struct {
	header bool
	cells  []channelTableCell
}

func (a *App) channelMarkdownTable(d *parser.Document, block int, opts *markdown.Options, msgID int64) bool {
	b := d.Block(block)
	if b.Kind != parser.Table || len(b.Align) == 0 {
		return false
	}
	// Keep the stock incremental renderer for an unfinished tail table and
	// huge/complex tables. It has an optimized retained-prefix streaming path.
	// The completed normal-size table uses this viewport-aware layout.
	if b.Open && d.Streaming() || b.Next-block > 700 {
		return false
	}
	theme := opts.Theme
	cols := len(b.Align)
	align := slices.Clone(b.Align)
	paddingX, paddingY := theme.TableCellPadding[0]*theme.FontSize, theme.TableCellPadding[1]*theme.FontSize
	preferred := make([]float32, cols)
	minimum := make([]float32, cols)
	rows := make([]channelTableRow, 0)
	ctx := ui.Current()
	for rowIndex := range d.Children(block) {
		row := channelTableRow{header: d.Block(rowIndex).Header}
		weight := channelReadingWeight
		if row.header {
			weight = theme.StrongWeight
		}
		for cellIndex := range d.Children(rowIndex) {
			// Reuse the Markdown renderer in each cell, not a plain-text
			// substitute. Definitions/footnotes depend on the containing
			// document, so preserve the stock table for those rare forms.
			ins := d.Inlines(cellIndex)
			raw := strings.TrimSuffix(d.Lines(cellIndex), "\n")
			for _, in := range ins {
				if in.Kind == parser.FootnoteRef || ((in.Kind == parser.Link || in.Kind == parser.Image) && !in.Auto && !strings.Contains(raw, "](")) {
					return false
				}
			}
			if raw != "" {
				parsed := parser.New(d.Extensions())
				parsed.Set(raw)
				if parsed.Len() > 1 && parsed.Block(1).Kind != parser.Paragraph {
					// In a table the same tokens are inline, not a heading/list.
					// Keep source semantics via the original renderer.
					return false
				}
			}
			plain := parser.PlainText(ins)
			i := len(row.cells)
			if i >= cols {
				break
			}
			row.cells = append(row.cells, channelTableCell{source: raw, plain: plain})
			w := ctx.ShapeText(plain, s.Of(s.Font(theme.Font), s.FontSize(theme.FontSize), s.FontWeight(weight)), 0).Width
			// Account for code-span padding and variable weight; cap prose
			// at a comfortable natural width, then distribute spare space.
			preferred[i] = max(preferred[i], min(350, w+2*paddingX+2))
			minimum[i] = max(minimum[i], min(112, w+2*paddingX+2))
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return false
	}
	for i := range preferred {
		preferred[i] = max(40, preferred[i])
		minimum[i] = max(36, minimum[i])
		preferred[i] = max(preferred[i], minimum[i])
	}
	// The surrounding message supplies the true width, including after
	// inspector/left sidebar changes; never measure the whole app window.
	initial := float32(0)
	for _, w := range preferred {
		initial += w
	}
	viewportWidth := ui.NewSignal(initial)
	widths := ui.NewMemoFunc(func() []float32 {
		return channelTableWidths(preferred, minimum, max(0, viewportWidth.Get()-2))
	}, slices.Equal)
	// Table block source remains copyable exactly, while inline Markdown
	// subviews share the enclosing message selection and links.
	end := b.End
	// GFM block End can stop at the final cell before its closing pipe.
	// Preserve the remainder of that source line for exact table copying.
	for end < len(d.Source()) && d.Source()[end] != '\n' {
		end++
	}
	source := d.Source()[b.Start:end]
	scroll := ui.Column().Key(fmt.Sprintf("channel-md-table-scroll:%d:%d", msgID, b.Start)).
		Style(s.Width(s.Fill), s.MinWidth(0), s.Overflow(s.ScrollX), s.Align(s.Start)).
		TrackScroll(a.scrollState(fmt.Sprintf("channel-md-table:%d:%d", msgID, b.Start)))
	ui.OnFrame(func(ui.Frame) bool {
		if w := scroll.Bounds().W; w > 0 && w != viewportWidth.Peek() {
			viewportWidth.Set(w)
		}
		return true
	})
	// All the existing channel link/code routing remains unchanged. The
	// nested view must not recursively install the table hook.
	cellOpts := &markdown.Options{Theme: theme, Extensions: opts.Extensions, PreserveLineBreaks: opts.PreserveLineBreaks, OnLink: opts.OnLink, LinkMenu: opts.LinkMenu, Preview: opts.Preview, CodeLink: opts.CodeLink, Resolve: opts.Resolve, WrapCode: true, ShareSelection: true}
	scroll.Children(func() {
		grid := ui.Column().Role(ui.RoleTable).Style(s.NoShrink(true), s.Width(func() float32 {
			sum := float32(2)
			for _, w := range widths.Get() {
				sum += w
			}
			return sum
		}), s.BorderWidth(1), s.BorderColor(theme.TableBorder), s.Radius(theme.FontSize*.3), s.Overflow(s.Clip)).
			ContextMenu(func(m *ui.Menu) {
				m.Item(t("复制整张表格", "Copy table as Markdown")).OnClick(func() { ctx.WriteClipboard(source) })
			})
		grid.Children(func() {
			for ri, row := range rows {
				if ri > 0 {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.TableBorder))
				}
				rowEl := ui.Row().Role(ui.RoleRow).Style(s.Width(s.Fill), s.Align(s.Stretch), s.Gap(0))
				if row.header {
					rowEl.Style(s.Background(theme.TableHeader))
				} else if ri%2 == 1 && theme.TableStripe.IsSet() {
					rowEl.Style(s.Background(theme.TableStripe))
				}
				rowEl.Children(func() {
					for ci := 0; ci < cols; ci++ {
						var cell channelTableCell
						if ci < len(row.cells) {
							cell = row.cells[ci]
						}
						role, weight := ui.RoleCell, channelReadingWeight
						if row.header {
							role, weight = ui.RoleColumnHeader, theme.StrongWeight
						}
						textAlign := s.Start
						switch align[ci] {
						case parser.AlignCenter:
							textAlign = s.Center
						case parser.AlignRight:
							textAlign = s.End
						}
						box := ui.Column().Role(role).Label(cell.plain).
							Style(s.Width(func() float32 { return widths.Get()[ci] }), s.NoShrink(true), s.MinWidth(0), s.Padding(paddingY, paddingX), s.Gap(0))
						if ci > 0 {
							box.Style(s.BorderWidth(0, 0, 0, 1), s.BorderColor(theme.TableBorder))
						}
						box.Children(func() {
							if cell.source == "" {
								ui.Box().Style(s.Height(theme.FontSize * theme.LineHeight))
								return
							}
							markdown.View(cell.source, cellOpts).Style(s.Width(s.Fill), s.MinWidth(0), s.FontWeight(weight), s.TextAlign(textAlign))
						})
					}
				})
			}
		})
	})
	return true
}
