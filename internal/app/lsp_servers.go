package app

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"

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
func (a *App) lspServersPanel(c *ui.Context) {
	if !a.lspCardOpen || !a.lspCardAnchor.Valid() {
		return
	}

	p := a.palette
	rows := a.lspServerRows()
	ui.PopoverBase(c, a.lspCardAnchor, &a.lspCardOpen, func(panel ui.Element) {
		panel.Width(340).Padding(4).Background(p.Surface).Border(1, p.Separator).
			Radius(10).Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.18)).
			Margin(4, 0, 0, 0).Clip()
		ui.Row(c).Padding(4, 8).Children(func() {
			ui.Text(c, t("语言服务器", "Language Servers")).FontSize(10.5).TextColor(p.Faint)
		})
		if len(rows) == 0 {
			ui.Text(c, t("还没有语言服务器在运行。", "No language server is running yet.")).
				FontSize(11).TextColor(p.Muted).Padding(2, 8, 6, 8)
			return
		}
		for i, row := range rows {
			if i > 0 {
				ui.Box(c).Height(1).Background(p.Separator)
			}
			a.lspServerCardRow(c, row)
		}
	})
}

// lspServerCardRow draws one server: its state, the project it serves, and the
// two actions, as IntelliJ lists its language servers.
func (a *App) lspServerCardRow(c *ui.Context, row lspServerRow) {
	p := a.palette
	ui.Row(c).Height(48).PaddingStart(8).PaddingEnd(2).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(7).Height(7).Radius(3.5).Background(p.Green)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, row.name).FontSize(12.5).TextColor(p.Ink).MaxLines(1).Ellipsis("…")
				ui.Text(c, t("运行中", "Running")).FontSize(11).TextColor(p.Muted)
			})
			ui.Text(c, row.language+" · "+row.folder).FontSize(11).TextColor(p.Muted).
				MaxLines(1).Ellipsis("…")
		})
		a.iconButton(c, "refresh", t("重启语言服务器", "Restart the language server"), func() {
			a.restartLSPWorkspace(row.workspace)
		})
		a.iconButton(c, "gear", t("语言服务设置", "Language server settings"), a.openLSPSettings)
	})
}

// restartLSPWorkspace stops one server and lets the open files start it again,
// which is what a restart is when the server owns the project's index.
func (a *App) restartLSPWorkspace(workspace *lspWorkspace) {
	if workspace == nil {
		return
	}
	a.shutdownWorkspace(workspace)
	for _, tab := range a.readerTabs {
		if tab == nil || tab.lspWorkspace != workspace {
			continue
		}
		if tab.state != nil {
			tab.state.SetDiagnostics(tab.lspVersion, nil)
			a.bindLSP(tab.state, nil)
		}
		tab.lspWorkspace = nil
		tab.lspURI = ""
		tab.lspLanguage = ""
		tab.lspStarting = false
		tab.lspOpen = false
		tab.lspVersion = 0
		tab.lspText = ""
		tab.lspHint = ""
		tab.lspMissing = false
		tab.pendingDef = 0
		if tab == a.readerActive {
			a.ensureReaderLSP(tab)
		}
	}
	if tab := a.readerActive; tab != nil {
		a.lspHint = tab.lspHint
	}
}

// lspStatusChip is the footer's server chip: the server this file uses, how
// many more projects have one running, and the card a press opens. It takes
// the place of the plain name so a directory of projects stays readable.
func (a *App) lspStatusChip(c *ui.Context, tab *readerTab, name string) {
	p := a.palette
	rows := a.lspServerRows()
	others := 0
	for _, row := range rows {
		if row.workspace != tab.lspWorkspace {
			others++
		}
	}

	chip := ui.ButtonBase(c).Padding(1, 5).Radius(5).Gap(4).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Label(t("语言服务器", "Language Servers"))
	if chip.Hovered() || a.lspCardOpen {
		chip.Background(p.Hover)
	}
	chip.Children(func() {
		dot, ink := "○", p.Amber
		if tab.lspOpen {
			dot, ink = "●", p.Green
		}
		ui.Text(c, dot).FontSize(10).TextColor(ink)
		ui.Text(c, name).FontSize(10).TextColor(p.Muted)
		if others > 0 {
			ui.Text(c, "+"+strconv.Itoa(others)).FontSize(10).TextColor(p.Faint)
		}
	})
	if chip.Clicked() {
		a.lspCardOpen = !a.lspCardOpen
	}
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
