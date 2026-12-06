package app

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
)

// folderEntry is one row of the footer's folder card.
type folderEntry struct {
	name string
	dir  bool
}

// folderRowLimit caps a folder's rows: a card that scrolls is still a card, but
// a build output folder should not cost a frame's worth of rows.
const folderRowLimit = 300

// folderPanelHeight caps the card's list, so a long folder scrolls inside it.
const folderPanelHeight float32 = 360

// openFolderPanel shows a folder of the project in place, under the footer
// breadcrumb piece that was pressed: its folders first, then its files, as
// IntelliJ's breadcrumb popup lists them. root is the project, the top the
// card cannot go above. The anchor is the crumb itself: readerBreadcrumb hands
// over the button it rebuilds every frame, since an element of an earlier
// frame cannot be attached to.
func (a *App) openFolderPanel(dir, root string) {
	if dir == "" {
		return
	}
	a.folderOpen = true
	a.folderDir = dir
	a.folderRoot = root
	a.folderAnchor = ui.Element{}
	a.readFolderPanel()
}

// readFolderPanel lists folderDir for the card.
func (a *App) readFolderPanel() {
	entries, err := os.ReadDir(a.folderDir)
	if err != nil {
		a.folderEntries = nil
		a.folderErr = err.Error()
		return
	}
	a.folderErr = ""
	dirs := make([]folderEntry, 0, len(entries))
	files := make([]folderEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if len(dirs)+len(files) >= folderRowLimit {
			break
		}
		if entry.IsDir() {
			dirs = append(dirs, folderEntry{name: name, dir: true})
			continue
		}
		files = append(files, folderEntry{name: name})
	}
	// ReadDir sorts by name; the two halves are sorted on their own so folders
	// still come first.
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].name < dirs[j].name })
	a.folderEntries = append(dirs, files...)
}

// CloseFolderPanelForRender hides the card, for the render harness.
func (a *App) CloseFolderPanelForRender() { a.closeFolderPanel() }

// closeFolderPanel hides the card.
func (a *App) closeFolderPanel() {
	a.folderOpen = false
	a.folderAnchor = ui.Element{}
	a.folderEntries = nil
	a.folderErr = ""
}

// folderWithin reports whether path is dir or under it.
func folderWithin(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// folderPanel draws the folder card: a header naming the folder, its parent,
// then every row with the file's own icon.
func (a *App) folderPanel(c *ui.Context) {
	if !a.folderOpen || !a.folderAnchor.Valid() {
		return
	}

	p := a.palette
	root := a.folderRoot
	ui.PopoverBase(c, a.folderAnchor, &a.folderOpen, func(panel ui.Element) {
		panel.Width(300).Padding(4).Background(p.Surface).Border(1, p.Separator).
			Radius(10).Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.18)).
			Margin(4, 0, 0, 0).Clip()
		ui.Row(c).Padding(4, 8).Children(func() {
			ui.Text(c, filepath.Base(a.folderDir)).FontSize(10.5).TextColor(p.Faint).
				MaxLines(1).Ellipsis("…")
		})
		if a.folderErr != "" {
			ui.Text(c, a.folderErr).FontSize(11).TextColor(p.Red).Padding(2, 8, 6, 8).
				MaxLines(2).Ellipsis("…")
			return
		}
		ui.Scroll(c).MaxHeight(folderPanelHeight).Children(func() {
			ui.Column(c).Gap(1).Children(func() {
				parent := filepath.Dir(a.folderDir)
				if a.folderDir != root && folderWithin(root, parent) {
					if a.folderRow(c, "↑ "+t("上级", "Parent"), false, true) {
						a.folderDir = parent
						a.readFolderPanel()
					}
				}
				for _, entry := range a.folderEntries {
					if a.folderRow(c, entry.name, entry.dir, false) {
						path := filepath.Join(a.folderDir, entry.name)
						if entry.dir {
							a.folderDir = path
							a.readFolderPanel()
							continue
						}
						a.closeFolderPanel()
						a.openLocation(path, 0)
					}
				}
			})
		})
	})
}

// folderRow draws one row of the folder card and reports a press on it.
func (a *App) folderRow(c *ui.Context, name string, dir, parent bool) bool {
	p := a.palette
	row := ui.ButtonBase(c).FillWidth().Height(24).Radius(4).Padding(0, 6).
		Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		if parent {
			ui.Text(c, "↰").FontSize(11).TextColor(p.Faint).Width(14)
		} else if icon := FileIcon(name, dir, false, p.Dark); icon != nil {
			// The vendored set is multicolour: Icon would flatten it to one blob.
			ui.Image(c, icon).Size(14, 14)
		} else {
			ui.Box(c).Width(14)
		}
		ui.Text(c, name).FontSize(12).TextColor(p.Ink).Grow(1).
			MaxLines(1).Ellipsis("…")
		if dir {
			ui.Text(c, "›").FontSize(11).TextColor(p.Faint)
		}
	})
	return row.Clicked()
}
