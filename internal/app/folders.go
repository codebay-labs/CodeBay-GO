package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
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
	a.setFolderDir(dir)
}

// setFolderDir records the browsed folder and keeps the card tied to a visible
// breadcrumb piece, falling back to the nearest enclosing one when the new
// folder is off the open file's path.
func (a *App) setFolderDir(dir string) {
	a.folderDir = dir
	a.setFolderAnchor(dir)
	a.readFolderPanel()
}

func (a *App) setFolderAnchor(dir string) {
	if e, ok := a.folderAnchors[dir]; ok && e.Valid() {
		a.folderAnchor = e
	} else if !a.folderAnchor.Valid() {
		best := ""
		for candidate, e := range a.folderAnchors {
			if e.Valid() && folderWithin(candidate, dir) && len(candidate) > len(best) {
				best = candidate
				a.folderAnchor = e
			}
		}
	}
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
		if name == ".git" || name == ".DS_Store" {
			continue
		}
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
	a.folderAnchors = nil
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
func (a *App) folderPanel() {
	watchUI(func() string {
		var b strings.Builder
		for _, entry := range a.folderEntries {
			fmt.Fprintf(&b, "%s=%t;", entry.name, entry.dir)
		}
		return fmt.Sprintf("%t|%s|%s|%s|%t", a.folderOpen, a.folderDir, a.folderErr, b.String(), a.folderAnchor.Valid())
	}, func(string) {
		a.folderPanelView()
	})
}

func (a *App) folderPanelView() {
	if !a.folderOpen || !a.folderAnchor.Valid() {
		return
	}

	p := a.palette
	root := a.folderRoot
	ui.PopoverBase(a.folderAnchor, bindUI(&a.folderOpen), func(panel ui.Element) {
		panel.Style(s.Width(300), s.Padding(4), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Separator), s.Radius(10), s.Shadow(s.BoxShadow{X: 0, Y: 10, Blur: 28, Spread: 0, Color: s.RGBA(0, 0, 0, 0.18)}), s.Margin(4, 0, 0, 0), s.Overflow(s.Clip))
		ui.Row().Style(s.Padding(4, 8)).Children(func() {
			ui.Text(filepath.Base(a.folderDir)).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"))
		})
		if a.folderErr != "" {
			ui.Text(a.folderErr).Style(s.FontSize(11), s.TextColor(p.Red), s.Padding(2, 8, 6, 8), s.MaxLines(2), s.Ellipsis("…"))
			return
		}
		ui.ScrollView().Style(s.MaxHeight(folderPanelHeight)).Children(func() {
			ui.Column().Style(s.Gap(1)).Children(func() {
				parent := filepath.Dir(a.folderDir)
				if a.folderDir != root && folderWithin(root, parent) {
					a.folderRow("↑ "+t("上级", "Parent"), false, true).OnClick(func() {
						a.setFolderDir(parent)
					})
				}
				for _, entry := range a.folderEntries {
					a.folderRow(entry.name, entry.dir, false).OnClick(func() {
						path := filepath.Join(a.folderDir, entry.name)
						if entry.dir {
							a.setFolderDir(path)
							return
						}
						a.closeFolderPanel()
						a.openLocation(path, 0)
					})
				}
			})
		})
	})
}

// folderRow draws one row of the folder card and returns its button.
func (a *App) folderRow(name string, dir, parent bool) ui.Element {
	p := a.palette
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(24), s.Radius(4), s.Padding(0, 6), s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer))
	row.Style(s.Hover(s.Background(p.Hover)))
	row.Children(func() {
		if parent {
			ui.Text("↰").Style(s.FontSize(11), s.TextColor(p.Faint), s.Width(14))
		} else if icon := FileIcon(name, dir, false, p.Dark); icon != nil {
			// The vendored set is multicolour: Icon would flatten it to one blob.
			ui.Image(icon).Style(s.Width(14), s.Height(14))
		} else {
			ui.Box().Style(s.Width(14))
		}
		ui.Text(name).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
		if dir {
			ui.Text("›").Style(s.FontSize(11), s.TextColor(p.Faint))
		}
	})
	return row
}
