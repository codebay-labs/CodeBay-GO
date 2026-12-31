package app

import (
	"context"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// lspServerRow is one running workspace in the language servers card: the
// server's name, the language it serves, and the project it was started on. A
// directory of several projects has one row per project, each with its own
// server, which is why the project is part of the row rather than the chip.
type lspServerRow struct {
	workspace *lspWorkspace
	name      string
	language  string
	folder    string
}

// lspServerRows lists the servers that are up, named first and then by project,
// so a group of the same server keeps a stable order between frames.
func (a *App) lspServerRows() []lspServerRow {
	a.lspMu.Lock()
	spaces := make([]*lspWorkspace, 0, len(a.lspSpaces))
	for _, workspace := range a.lspSpaces {
		if workspace != nil && workspace.spec != nil {
			spaces = append(spaces, workspace)
		}
	}
	a.lspMu.Unlock()

	rows := make([]lspServerRow, 0, len(spaces))
	for _, workspace := range spaces {
		rows = append(rows, lspServerRow{
			workspace: workspace,
			name:      workspace.spec.Name,
			language:  workspace.spec.LanguageID,
			folder:    filepath.Base(workspace.root),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].name != rows[j].name {
			return rows[i].name < rows[j].name
		}
		return rows[i].workspace.root < rows[j].workspace.root
	})
	return rows
}

// lspServersPanel draws the card the footer chip opens: every running server
// with the project that started it, a restart, and the way into settings.
func (a *App) lspServersPanel() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%v|%v", a.lspCardOpen, a.lspCardAnchor.Valid(), a.lspServerRows())
	}, func(string) { a.lspServersPanelView() })
}

func (a *App) lspServersPanelView() {
	if !a.lspCardOpen || !a.lspCardAnchor.Valid() {
		return
	}

	p := a.palette
	rows := a.lspServerRows()
	ui.PopoverBase(a.lspCardAnchor, bindUI(&a.lspCardOpen), func(panel ui.Element) {
		panel.Style(s.Width(340), s.Padding(4), floatingPanel(p), s.Margin(4, 0, 0, 0), s.Overflow(s.Clip))
		ui.Row().Style(s.Padding(4, 8)).Children(func() {
			ui.Text(t("语言服务器", "Language Servers")).Style(s.FontSize(10.5), s.TextColor(p.Faint))
		})
		if len(rows) == 0 {
			ui.Text(t("还没有语言服务器在运行。", "No language server is running yet.")).
				Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(2, 8, 6, 8))
			return
		}
		for i, row := range rows {
			if i > 0 {
				ui.Box().Style(s.Height(1), s.Background(p.Separator))
			}
			a.lspServerCardRow(row)
		}
	})
}

// lspServerCardRow draws one server: its state, the project it serves, and the
// two actions, as IntelliJ lists its language servers.
func (a *App) lspServerCardRow(row lspServerRow) {
	p := a.palette
	ui.Row().Style(s.Height(48), s.PaddingStart(8), s.PaddingEnd(2), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.Background(p.Green))
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(row.name).Style(s.FontSize(12.5), s.TextColor(p.Ink), s.MaxLines(1), s.Ellipsis("…"))
				ui.Text(t("运行中", "Running")).Style(s.FontSize(11), s.TextColor(p.Muted))
			})
			ui.Text(row.language+" · "+row.folder).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(1), s.Ellipsis("…"))
		})
		a.iconButton("refresh", t("重启语言服务器", "Restart the language server"), func() {
			a.restartLSPWorkspace(row.workspace)
		})
		a.iconButton("gear", t("语言服务设置", "Language server settings"), a.openLSPSettings)
	})
}

// restartLSPWorkspace stops one server and lets the open files start it again,
// which is what a restart is when the server owns the project's index.
func (a *App) restartLSPWorkspace(workspace *lspWorkspace) {
	if workspace == nil {
		return
	}
	host, root, id := workspace.host, workspace.root, workspace.specID
	a.shutdownWorkspace(workspace)
	for _, tab := range a.readerTabs {
		if tab == nil || tab.lspWorkspace != workspace {
			continue
		}
		if tab.state != nil {
			tab.state.SetDiagnostics(tab.lspVersion, nil)
			a.bindLSP(tab.state, nil)
		}
		a.resetTabLSP(tab)
		tab.lspURI = ""
		tab.lspLanguage = ""
		tab.lspStarting = false
		tab.lspOpen = false
		tab.lspVersion = 0
		tab.lspText = ""
		tab.lspHint = ""
		tab.lspMissing = false
		tab.pendingDef = 0

	}
	if id != "" && root != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			err := a.lspRPC(ctx, host, protocol.MethodLSPWorkspaceRestart, map[string]any{"root": root, "spec_id": id}, nil)
			a.post(func() {
				if err != nil {
					a.lspHint = err.Error()
					return
				}
				if !a.lspClosed {
					a.ensureReaderLSP(a.readerActive)
				}
			})
		}()
	}
	if tab := a.readerActive; tab != nil {
		a.lspHint = tab.lspHint
	}
}

// lspStatusChip is the footer's server chip: the server this file uses, how
// many more projects have one running, and the card a press opens. It takes
// the place of the plain name so a directory of projects stays readable.
func (a *App) lspStatusChip(tab *readerTab, name string) {
	p := a.palette
	rows := a.lspServerRows()
	others := 0
	for _, row := range rows {
		if row.workspace != tab.lspWorkspace {
			others++
		}
	}

	chip := ui.ButtonBase().Style(s.Padding(1, 5), s.Radius(5), s.Gap(4), s.Align(s.Center), s.Cursor(s.CursorPointer)).Label(t("语言服务器", "Language Servers"))
	chip.Style(s.Hover(s.Background(p.Hover)))
	if a.lspCardOpen {
		chip.Style(s.Background(p.Hover))
	}
	chip.Children(func() {
		dot, ink := "○", p.Amber
		if tab.lspOpen {
			dot, ink = "●", p.Green
		}
		ui.Text(dot).Style(s.FontSize(10), s.TextColor(ink))
		ui.Text(name).Style(s.FontSize(10), s.TextColor(p.Muted))
		if others > 0 {
			ui.Text("+"+strconv.Itoa(others)).Style(s.FontSize(10), s.TextColor(p.Faint))
		}
	})
	chip.OnClick(func() {
		a.lspCardOpen = !a.lspCardOpen
	})
	// The card hangs under the chip a frame builds, so the chip just built is
	// its anchor; the one pressed is a frame older.
	if a.lspCardOpen {
		a.lspCardAnchor = chip
	}
}

// lspRenderPrefix keys the stand-in servers the render harness shows, so the
// real ones running in that process stay untouched.
const lspRenderPrefix = "render\x00"

// ShowLSPServersForRender opens the card over stand-in servers, one per root:
// starting a server for each would cost the frame more than it shows. A stand-in
// has no client, which shutdownWorkspace tolerates.
func (a *App) ShowLSPServersForRender(roots ...string) bool {
	spec := lsp.SpecForPath("x.go")
	if spec == nil || len(roots) == 0 {
		return false
	}
	a.lspMu.Lock()
	if a.lspSpaces == nil {
		a.lspSpaces = map[string]*lspWorkspace{}
	}
	for _, root := range roots {
		key := lspRenderPrefix + root
		a.lspSpaces[key] = &lspWorkspace{key: key, spec: spec, root: root}
	}
	a.lspMu.Unlock()
	a.lspCardOpen = true
	return true
}

// CloseLSPServersForRender hides the card and drops its stand-in servers.
func (a *App) CloseLSPServersForRender() {
	a.lspCardOpen = false
	a.lspCardAnchor = ui.Element{}
	a.lspMu.Lock()
	for key := range a.lspSpaces {
		if strings.HasPrefix(key, lspRenderPrefix) {
			delete(a.lspSpaces, key)
		}
	}
	a.lspMu.Unlock()
}
