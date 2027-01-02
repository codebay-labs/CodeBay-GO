package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// signatureHelpPopover renders the active call signature above or beside the
// caret when the language server answers textDocument/signatureHelp.
func (a *App) signatureHelpPopover() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%s|%s|%v", a.sigHelpOpen, a.sigHelp.Label, a.sigHelp.Parameter, a.usagesAnchor)
	}, func(string) { a.signatureHelpPopoverView() })
}

func (a *App) signatureHelpPopoverView() {
	if !a.sigHelpOpen || strings.TrimSpace(a.sigHelp.Label) == "" {
		return
	}
	if a.readerActive == nil || a.readerActive != a.sigHelpTab || a.readerActive.state == nil {
		a.sigHelpOpen = false
		return
	}
	p := a.palette
	font := a.editorFont()
	sig := a.sigHelp
	ui.PopoverBase(a.usagesAnchor, bindUI(&a.sigHelpOpen), func(panel ui.Element) {
		panel.Style(
			style.MaxWidth(520),
			style.Padding(6, 10),
			floatingPanel(p),
			style.Margin(4, 0, 0, 0),
			style.Gap(4),
		)
		if sig.Parameter != "" {
			if idx := strings.Index(sig.Label, sig.Parameter); idx >= 0 {
				before := sig.Label[:idx]
				match := sig.Label[idx : idx+len(sig.Parameter)]
				after := sig.Label[idx+len(sig.Parameter):]
				ui.RichText(func() {
					ui.Text(before).Style(style.Font(font.Family), style.FontSize(11.5), style.TextColor(p.Muted))
					ui.Text(match).Style(style.Font(font.Family), style.FontSize(11.5), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.Background(usageSelection(p)), style.Radius(3))
					ui.Text(after).Style(style.Font(font.Family), style.FontSize(11.5), style.TextColor(p.Muted))
				})
			} else {
				ui.Text(sig.Label).Style(style.Font(font.Family), style.FontSize(11.5), style.TextColor(p.Ink))
			}
		} else {
			ui.Text(sig.Label).Style(style.Font(font.Family), style.FontSize(11.5), style.TextColor(p.Ink))
		}
		if doc := strings.TrimSpace(sig.Documentation); doc != "" {
			ui.Text(doc).Style(style.FontSize(11), style.TextColor(p.Muted), style.MaxLines(3), style.Ellipsis("…"))
		}
	})
}

// openDocumentSymbols fetches the active file's outline (⌘⇧O) and opens the
// symbol picker dialog.
func (a *App) openDocumentSymbols() {
	tab := a.readerActive
	if tab == nil || tab.state == nil || !a.editorLSP() {
		return
	}
	if !a.ensureLiveLSP(tab) {
		a.showLSPNavigationHint(tab)
		return
	}
	a.symbolsWorkspace = false
	a.symbolsQuery = ""
	a.symbolsItems = nil
	a.symbolsIndex = 0
	a.symbolsError = ""
	a.symbolsBusy = true
	a.symbolsOpen = true
	a.symbolsReq++
	reqID := a.symbolsReq

	text := tab.state.Buffer.String()
	version := tab.state.Buffer.Version()
	tab.syncDocument(text, version)
	client, uri := tab.languageClient(), tab.lspURI
	timeout := lspRequestTimeout(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		items, err := client.DocumentSymbols(ctx, uri)
		a.post(func() {
			if a.symbolsReq != reqID {
				return
			}
			a.symbolsBusy = false
			if err != nil {
				a.symbolsError = err.Error()
				return
			}
			a.symbolsItems = items
		})
	}()
}

// openWorkspaceSymbols opens the project-wide symbol search (⌘T).
func (a *App) openWorkspaceSymbols() {
	tab := a.readerActive
	if tab == nil || tab.state == nil || !a.editorLSP() {
		return
	}
	if !a.ensureLiveLSP(tab) {
		a.showLSPNavigationHint(tab)
		return
	}
	a.symbolsWorkspace = true
	a.symbolsQuery = ""
	a.symbolsItems = nil
	a.symbolsIndex = 0
	a.symbolsError = ""
	a.symbolsBusy = false
	a.symbolsOpen = true
	a.queryWorkspaceSymbols("")
}

// queryWorkspaceSymbols sends workspace/symbol for the current search text.
func (a *App) queryWorkspaceSymbols(query string) {
	tab := a.readerActive
	if tab == nil || !tab.lspWorkspace.alive() {
		return
	}
	a.symbolsBusy = true
	a.symbolsError = ""
	a.symbolsReq++
	reqID := a.symbolsReq
	client := tab.languageClient()
	timeout := lspRequestTimeout(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		items, err := client.WorkspaceSymbols(ctx, query)
		a.post(func() {
			if a.symbolsReq != reqID {
				return
			}
			a.symbolsBusy = false
			if err != nil {
				a.symbolsError = err.Error()
				return
			}
			if len(items) > 120 {
				items = items[:120]
			}
			a.symbolsItems = items
			a.symbolsIndex = 0
		})
	}()
}

// filteredSymbols narrows document symbols by a case-insensitive substring match.
func (a *App) filteredSymbols() []lsp.Symbol {
	q := strings.ToLower(strings.TrimSpace(a.symbolsQuery))
	if q == "" || a.symbolsWorkspace {
		return a.symbolsItems
	}
	out := make([]lsp.Symbol, 0, len(a.symbolsItems))
	for _, sym := range a.symbolsItems {
		if strings.Contains(strings.ToLower(sym.Name), q) ||
			strings.Contains(strings.ToLower(sym.ContainerName), q) {
			out = append(out, sym)
		}
	}
	return out
}

// jumpToSymbol navigates to the chosen symbol in the current or another file.
func (a *App) jumpToSymbol(sym lsp.Symbol) {
	a.symbolsOpen = false
	target := lsp.PathForURI(sym.URI)
	if target == "" {
		return
	}
	a.pushNavigation()
	line := sym.Range.Start.Line + 1
	if tab := a.readerActive; tab != nil && tab.state != nil && filepath.Clean(a.readerTabAbsPath(tab)) == filepath.Clean(target) {
		text := tab.state.Buffer.String()
		start := clampOffset(lsp.OffsetAt(text, sym.Range.Start), len(text))
		end := clampOffset(lsp.OffsetAt(text, sym.Range.End), len(text))
		tab.state.Select(start, end)
		tab.state.ScrollTo(max(sym.Range.Start.Line-5, 0))
		return
	}
	a.openLocation(target, line)
}

// symbolKindTag returns a compact label for an LSP SymbolKind.
func symbolKindTag(kind int) string {
	switch kind {
	case 2:
		return "pkg"
	case 5:
		return "cls"
	case 6:
		return "mth"
	case 7:
		return "prop"
	case 8:
		return "fld"
	case 9:
		return "ctor"
	case 10:
		return "enum"
	case 11:
		return "iface"
	case 12:
		return "fn"
	case 13:
		return "var"
	case 14:
		return "const"
	case 23:
		return "struct"
	default:
		return "sym"
	}
}

// symbolsDialog renders the Document Symbols (⌘⇧O) / Workspace Symbols (⌘T) modal.
func (a *App) symbolsDialog() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%t|%t|%s|%s|%d|%d", a.symbolsOpen, a.symbolsWorkspace, a.symbolsBusy, a.symbolsQuery, a.symbolsError, len(a.symbolsItems), a.symbolsIndex)
	}, func(string) { a.symbolsDialogView() })
}

func (a *App) symbolsDialogView() {
	if !a.symbolsOpen {
		return
	}
	p := a.palette
	font := a.editorFont()
	title := t("文件符号大纲", "Document Symbols")
	placeholder := t("筛选符号名称…", "Filter symbols…")
	if a.symbolsWorkspace {
		title = t("工作区符号搜索", "Workspace Symbols")
		placeholder = t("输入符号名称搜索项目…", "Search workspace symbols…")
	}
	items := a.filteredSymbols()
	if a.symbolsIndex >= len(items) {
		a.symbolsIndex = max(len(items)-1, 0)
	}
	modalUI(&a.symbolsOpen, func() {
		panelForm(560).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
				ui.Text(title).Style(desktopDialogTitle(p), style.Grow(1))
				status := fmt.Sprintf(t("%d 项", "%d items"), len(items))
				if a.symbolsBusy {
					status = t("正在查询…", "Searching…")
				} else if a.symbolsError != "" {
					status = a.symbolsError
				}
				ui.Text(status).Style(style.FontSize(11), style.TextColor(p.Faint))
				a.desktopTopButton("x", t("关闭", "Close"), false, func() { a.symbolsOpen = false })
			})
			prevQuery := a.symbolsQuery
			query := bindUI(&a.symbolsQuery)
			input := panelTextInput(p, query).Placeholder(placeholder).OnSubmit(func() {
				if a.symbolsIndex >= 0 && a.symbolsIndex < len(items) {
					a.jumpToSymbol(items[a.symbolsIndex])
				}
			})
			input.AutoFocus().Style(style.Width(style.Fill))
			input.OnChange(func() {
				q := query.Get()
				a.symbolsQuery = q
				if a.symbolsWorkspace && q != prevQuery {
					a.queryWorkspaceSymbols(q)
				}
			})
			input.OnTextKey(func(k ui.TextKey) bool {
				if k.Mods != 0 || len(items) == 0 {
					return false
				}
				switch k.Key {
				case ui.KeyUp:
					a.symbolsIndex = (a.symbolsIndex - 1 + len(items)) % len(items)
					return true
				case ui.KeyDown:
					a.symbolsIndex = (a.symbolsIndex + 1) % len(items)
					return true
				}
				return false
			})
			if len(items) == 0 {
				msg := t("没有匹配的符号。", "No matching symbols.")
				if a.symbolsBusy {
					msg = t("正在加载符号…", "Loading symbols…")
				}
				ui.Text(msg).Style(style.FontSize(11.5), style.TextColor(p.Muted), style.Padding(8, 2))
				return
			}
			rows := min(len(items), 12)
			listTheme := *a.palette.Theme()
			listTheme.Background = style.Transparent
			listTheme.Accent, listTheme.AccentText = usageSelection(p), p.Ink
			listTheme.SurfaceHover = p.Hover
			listTheme.Radius = 5
			ui.Themed(&listTheme).Children(func() {
				list := listUI(&listStateUI{
					Selected: &a.symbolsIndex,
					Key: func(i int) any {
						s := items[i]
						return fmt.Sprintf("%s:%s:%d:%d", s.URI, s.Name, s.Range.Start.Line, i)
					},
				}, len(items), func(i int) {
					sym := items[i]
					row := ui.Row().Style(style.Width(style.Fill), style.Height(26), style.Padding(0, 6), style.Gap(8), style.Align(style.Center))
					row.Children(func() {
						ui.Text(symbolKindTag(sym.Kind)).Style(style.Width(42), style.Font(font.Family), style.FontSize(10.5), style.TextColor(p.Brand))
						ui.Text(sym.Name).Style(style.Font(font.Family), style.FontSize(12), style.TextColor(p.Ink), style.MaxLines(1), style.Ellipsis("…"))
						detail := sym.ContainerName
						if a.symbolsWorkspace {
							file := filepath.Base(lsp.PathForURI(sym.URI))
							if detail != "" {
								detail = detail + " · " + file
							} else {
								detail = file
							}
						}
						if detail != "" {
							ui.Text(detail).Style(style.Grow(1), style.FontSize(11), style.TextColor(p.Faint), style.MaxLines(1), style.Ellipsis("…"))
						}
						ui.Textf(":%d", sym.Range.Start.Line+1).Style(style.Font(font.Family), style.FontSize(11), style.TextColor(p.Faint))
					})
					row.OnClick(func() {
						a.jumpToSymbol(sym)
					})
				}).Style(style.Height(dialogHeight(float32(rows)*26+4, dialogInsets+72)))
				list.OnShortcut(0, ui.KeyEnter, func() {
					if a.symbolsIndex >= 0 && a.symbolsIndex < len(items) {
						a.jumpToSymbol(items[a.symbolsIndex])
					}
				})
			})
		})
	})
}
