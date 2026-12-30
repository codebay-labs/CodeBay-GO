package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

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

// openFolderPanelForRender opens the card synchronously for the render harness,
// which takes its shot outside any UI thread. Interactive callers use
// openFolderPanel so listing never blocks a frame.
func (a *App) openFolderPanelForRender(dir, root string) {
	if dir == "" {
		return
	}
	a.folderOpen = true
	a.folderDir = dir
	a.folderRoot = root
	a.folderAnchor = ui.Element{}
	a.setFolderAnchor(dir)
	svc, directory, rel, msg := a.folderTarget(dir, root)
	if msg != "" {
		a.folderEntries = nil
		a.folderErr = msg
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	entries, err := svc.ListDir(ctx, directory, rel)
	if err != nil {
		a.folderEntries = nil
		a.folderErr = err.Error()
		return
	}
	a.folderErr = ""
	a.folderEntries = folderRows(entries)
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

// folderTarget resolves the daemon file service and the project-relative path
// for a folder of the card. A missing project or a folder outside it returns a
// user-facing message instead of falling back to local disk.
func (a *App) folderTarget(dir, root string) (fileService, string, string, string) {
	var svc fileService
	project, ok := a.projectForDirectory(root)
	if !ok || !folderWithin(project.Path, dir) {
		return nil, "", "", t("项目不存在或尚未加载。", "The project is not available.")
	}
	rel, err := filepath.Rel(project.Path, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, "", "", t("文件夹不在项目内。", "The folder is outside the project.")
	}
	if rel == "." {
		rel = ""
	}
	svc = a.filesForProject(project)
	return svc, project.Path, rel, ""
}

// readFolderPanel lists folderDir for the card through the project's daemon
// file service. Results land on the UI thread only when the card still points
// at the folder that asked, so fast navigation cannot show stale rows.
func (a *App) readFolderPanel() {
	dir, root := a.folderDir, a.folderRoot
	// Drop the previous folder's rows before the RPC starts so a click under
	// the old list cannot land in the newly selected folder.
	a.folderEntries = nil
	a.folderErr = ""
	svc, directory, rel, msg := a.folderTarget(dir, root)
	if msg != "" {
		a.folderErr = msg
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		entries, lerr := svc.ListDir(ctx, directory, rel)
		a.post(func() {
			if !a.folderOpen || a.folderDir != dir || a.folderRoot != root {
				return
			}
			if lerr != nil {
				a.folderEntries = nil
				a.folderErr = lerr.Error()
				return
			}
			a.folderErr = ""
			a.folderEntries = folderRows(entries)
		})
	}()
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
		panel.Style(s.Width(300), s.Padding(4), floatingPanel(p), s.Margin(4, 0, 0, 0), s.Overflow(s.Clip))
		ui.Row().Style(s.Padding(4, 8)).Children(func() {
			ui.Text(filepath.Base(a.folderDir)).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"))
		})
		if a.folderErr != "" {
			ui.Text(a.folderErr).Style(s.FontSize(11), s.TextColor(p.Red), s.Padding(2, 8, 6, 8), s.MaxLines(2), s.Ellipsis("…"))
			return
		}
		ui.ScrollView().TrackScroll(a.scrollState("folder-panel:" + a.folderDir)).Style(s.MaxHeight(folderPanelHeight)).Children(func() {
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
