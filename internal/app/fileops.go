package app

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// The tree's entry forms: what fileOpDialog asks, and what its button does to
// the entry at filePath.
const (
	fileFormRename = iota
	fileFormMove
	fileFormDelete
)

// fileTreeMenu is the tree's right-click menu, modeled on IDEA's project view.
// An entry offers what can be done to it; empty space below the rows offers
// only New, at the project root.
func (a *App) fileTreeMenu(c *ui.Context, m *ui.Menu, project projects.Project, rel string, isDir bool) {
	dir := parentDir(rel)
	if isDir {
		dir = rel
	}
	if rel == "" {
		dir = ""
	}
	if m.Item(t("新建文件…", "New File…")).Chosen() {
		a.openFileCreate(dir, false)
	}
	if m.Item(t("新建文件夹…", "New Folder…")).Chosen() {
		a.openFileCreate(dir, true)
	}
	if rel == "" {
		return
	}
	m.Separator()
	if m.Item(t("重命名…", "Rename…")).Chosen() {
		a.openFileForm(fileFormRename, rel, isDir)
	}
	if m.Item(t("移动…", "Move…")).Chosen() {
		a.openFileForm(fileFormMove, rel, isDir)
	}
	if m.Item(t("复制一份", "Duplicate")).Chosen() {
		a.duplicateEntry(project, rel, isDir)
	}
	m.Separator()
	if m.Item(t("复制路径", "Copy Path")).Chosen() {
		a.copyEntryPath(c, project, rel, false)
	}
	if m.Item(t("复制相对路径", "Copy Relative Path")).Chosen() {
		a.copyEntryPath(c, project, rel, true)
	}
	if runtime.GOOS == "darwin" {
		if m.Item(t("在访达中显示", "Reveal in Finder")).Chosen() {
			a.revealEntry(project, rel)
		}
	}
	m.Separator()
	if m.Item(t("删除…", "Delete…")).Chosen() {
		a.openFileForm(fileFormDelete, rel, isDir)
	}
}

// copyEntryPath puts an entry's absolute path, or its project relative one, on
// the clipboard.
func (a *App) copyEntryPath(c *ui.Context, project projects.Project, rel string, relative bool) {
	text := rel
	if !relative {
		text = filepath.Join(project.Path, filepath.FromSlash(rel))
	}
	c.WriteClipboard(text)
	a.status = t("路径已复制。", "The path is on the clipboard.")
}

// revealEntry shows an entry in the Finder, selected.
func (a *App) revealEntry(project projects.Project, rel string) {
	abs := filepath.Join(project.Path, filepath.FromSlash(rel))
	if err := exec.Command("open", "-R", abs).Start(); err != nil {
		a.dockFinish(t("无法在访达中显示：", "Could not reveal it: ")+err.Error(), true)
	}
}

// openFileForm opens the tree's form for one entry: rename, move or delete.
func (a *App) openFileForm(form int, rel string, isDir bool) {
	st := a.dockSt()
	st.fileForm, st.filePath, st.fileDir = form, rel, isDir
	st.fileDraft = ""
	if form == fileFormRename {
		st.fileDraft = path.Base(rel)
	}
	st.fileOpen = true
}

// fileOpDialog draws that form: the one name or folder it needs, or the warning
// of a delete.
func (a *App) fileOpDialog(c *ui.Context) {
	st := a.dockSt()
	if !st.fileOpen {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok || st.filePath == "" || project.Path == "" {
		st.fileOpen = false
		return
	}
	p := a.palette
	var title, hint, action, placeholder string
	switch st.fileForm {
	case fileFormMove:
		if st.fileDir {
			title = t("移动文件夹", "Move Folder")
		} else {
			title = t("移动文件", "Move File")
		}
		action = t("移动", "Move")
		hint = st.filePath + t(" · 目标文件夹相对项目根目录，根目录写 /", " · the target folder is relative to the project root, / is the root")
		placeholder = t("例如 internal/app", "for example internal/app")
	case fileFormDelete:
		if st.fileDir {
			title = t("删除文件夹", "Delete Folder")
		} else {
			title = t("删除文件", "Delete File")
		}
		action = t("删除", "Delete")
		hint = st.filePath
	default:
		if st.fileDir {
			title = t("重命名文件夹", "Rename Folder")
		} else {
			title = t("重命名文件", "Rename File")
		}
		action = t("重命名", "Rename")
		hint = st.filePath
	}
	ready := true
	if st.fileForm != fileFormDelete {
		ready = strings.TrimSpace(st.fileDraft) != ""
	}
	ui.Modal(c, &st.fileOpen, func() {
		ui.Column(c).Width(380).Gap(10).Children(func() {
			ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, hint).FontSize(10).TextColor(p.Faint).MaxLines(2).Ellipsis("…")
			submitted := false
			if st.fileForm != fileFormDelete {
				input := ui.TextInput(c, &st.fileDraft).AutoFocus().Placeholder(placeholder).FillWidth()
				submitted = input.Submitted()
			} else {
				ui.Text(c, t("删除后不会进入废纸篓，也无法撤销。", "Deleted files do not go to the trash and cannot be restored.")).
					FontSize(11).TextColor(p.Red)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.fileOpen = false
				}
				// One button, styled for the form: deleting reads as danger.
				// Building both and keeping the second would leave the first
				// drawn and the click landing on nothing.
				pressed := false
				if st.fileForm == fileFormDelete {
					pressed = ui.Button(c, action).Background(p.Red).TextColor(hex(0xFFFFFF)).Disabled(!ready).Clicked()
				} else {
					pressed = ui.PrimaryButton(c, action).Disabled(!ready).Clicked()
				}
				if ready && (pressed || submitted) {
					a.commitFileForm()
				}
			})
		})
	})
}

// commitFileForm runs the form on the entry it was opened for.
func (a *App) commitFileForm() {
	st := a.dockSt()
	form, rel, isDir := st.fileForm, st.filePath, st.fileDir
	draft := strings.TrimSpace(st.fileDraft)
	st.fileOpen = false
	if rel == "" {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	switch form {
	case fileFormRename:
		a.renameEntry(project, rel, draft)
	case fileFormMove:
		a.moveEntry(project, rel, isDir, draft)
	case fileFormDelete:
		a.deleteEntry(project, rel)
	}
}

// renameEntry renames one entry inside its own folder.
func (a *App) renameEntry(project projects.Project, rel, name string) {
	if name == "" || name == path.Base(rel) {
		return
	}
	if !plainName(name) {
		a.dockFinish(t("重命名失败：名字里不能有路径。", "Could not rename it: a name cannot hold a path."), true)
		return
	}
	to := name
	if dir := parentDir(rel); dir != "" {
		to = dir + "/" + name
	}
	a.relocateEntry(project, rel, to, t("已重命名 ", "Renamed "))
}

// moveEntry moves one entry into another folder of the project. dest is
// project relative, / or empty for the root, and is made if it does not exist
// yet, as IDEA offers a folder to move to.
func (a *App) moveEntry(project projects.Project, rel string, isDir bool, dest string) {
	dest = strings.Trim(strings.TrimSpace(filepath.ToSlash(dest)), "/")
	if dest == "." {
		dest = ""
	}
	if dest == ".." || strings.HasPrefix(dest, "../") || strings.Contains(dest, "/../") {
		a.dockFinish(t("移动失败：目标文件夹在项目之外。", "Could not move it: that folder is outside the project."), true)
		return
	}
	if dest == parentDir(rel) {
		return
	}
	if isDir && (dest == rel || strings.HasPrefix(dest, rel+"/")) {
		a.dockFinish(t("移动失败：不能移进它自己。", "Could not move it: a folder cannot hold itself."), true)
		return
	}
	if project.Path != "" {
		if err := os.MkdirAll(filepath.Join(project.Path, filepath.FromSlash(dest)), 0o755); err != nil {
			a.dockFinish(t("移动失败：", "Could not move it: ")+err.Error(), true)
			return
		}
	}
	a.relocateEntry(project, rel, path.Join(dest, path.Base(rel)), t("已移动 ", "Moved "))
}

// relocateEntry moves an entry on disk and carries what the app shows of it:
// expanded folders and open tabs take the new path, and the panels are read
// again. done is the verb the footer reports.
func (a *App) relocateEntry(project projects.Project, from, to, done string) {
	if project.Path == "" {
		a.dockFinish(t("操作失败：项目没有目录。", "Failed: the project has no folder."), true)
		return
	}
	if from == to {
		return
	}
	toAbs := filepath.Join(project.Path, filepath.FromSlash(to))
	if _, err := os.Stat(toAbs); err == nil {
		a.dockFinish(t("已存在：", "Already there: ")+to, true)
		return
	}
	fromAbs := filepath.Join(project.Path, filepath.FromSlash(from))
	if err := os.Rename(fromAbs, toAbs); err != nil {
		a.dockFinish(t("失败：", "Failed: ")+err.Error(), true)
		return
	}
	a.rekeyOpenDirs(from, to)
	a.forgetTabsUnder(project, from, to, false)
	a.refreshPanels(project)
	a.dockFinish(done+to, false)
	if dir := parentDir(to); dir != "" {
		if a.openDirs == nil {
			a.openDirs = map[string]bool{}
		}
		a.openDirs[dir] = true
	}
}

// deleteEntry removes an entry and forgets it, open tabs included.
func (a *App) deleteEntry(project projects.Project, rel string) {
	if project.Path == "" || rel == "" {
		return
	}
	if err := os.RemoveAll(filepath.Join(project.Path, filepath.FromSlash(rel))); err != nil {
		a.dockFinish(t("删除失败：", "Could not delete it: ")+err.Error(), true)
		return
	}
	a.rekeyOpenDirs(rel, "")
	a.forgetTabsUnder(project, rel, "", true)
	a.refreshPanels(project)
	a.dockFinish(t("已删除 ", "Deleted ")+rel, false)
}

// duplicateEntry copies an entry beside itself, adding copy to its name, and
// numbers the copies after the first.
func (a *App) duplicateEntry(project projects.Project, rel string, isDir bool) {
	if project.Path == "" {
		a.dockFinish(t("复制失败：项目没有目录。", "Could not duplicate it: the project has no folder."), true)
		return
	}
	src := filepath.Join(project.Path, filepath.FromSlash(rel))
	dir := parentDir(rel)
	to := ""
	for n := 1; n <= 100; n++ {
		candidate := copyName(path.Base(rel), isDir, n)
		if dir != "" {
			candidate = dir + "/" + candidate
		}
		if _, err := os.Stat(filepath.Join(project.Path, filepath.FromSlash(candidate))); errors.Is(err, fs.ErrNotExist) {
			to = candidate
			break
		}
	}
	if to == "" {
		a.dockFinish(t("复制失败：名字已经被占用。", "Could not duplicate it: no free name."), true)
		return
	}
	target := filepath.Join(project.Path, filepath.FromSlash(to))
	var err error
	if isDir {
		err = os.CopyFS(target, os.DirFS(src))
	} else {
		var info fs.FileInfo
		if info, err = os.Stat(src); err == nil {
			var data []byte
			if data, err = os.ReadFile(src); err == nil {
				err = os.WriteFile(target, data, info.Mode().Perm())
			}
		}
	}
	if err != nil {
		a.dockFinish(t("复制失败：", "Could not duplicate it: ")+err.Error(), true)
		return
	}
	if dir != "" {
		if a.openDirs == nil {
			a.openDirs = map[string]bool{}
		}
		a.openDirs[dir] = true
	}
	a.refreshPanels(project)
	a.dockFinish(t("已复制为 ", "Duplicated as ")+to, false)
}

// copyName is the name of the nth copy of an entry: name copy, name copy 2,
// with the number before the extension of a file.
func copyName(name string, isDir bool, n int) string {
	stem, ext := name, ""
	if !isDir {
		ext = path.Ext(name)
		stem = strings.TrimSuffix(name, ext)
	}
	name = stem + " copy"
	if n > 1 {
		name += " " + strconv.Itoa(n)
	}
	return name + ext
}

// rekeyOpenDirs carries the tree's expanded folders to an entry's new name, or
// drops them with it when to is empty.
func (a *App) rekeyOpenDirs(from, to string) {
	if a.openDirs == nil || from == "" {
		return
	}
	next := make(map[string]bool, len(a.openDirs))
	for dir, open := range a.openDirs {
		if dir == from || strings.HasPrefix(dir, from+"/") {
			if to == "" {
				continue
			}
			dir = to + strings.TrimPrefix(dir, from)
		}
		next[dir] = open
	}
	a.openDirs = next
}

// forgetTabsUnder closes the tabs of an entry that moved: each takes the new
// path first, so a save lands there, and the one in front opens again at the
// new place. dropEdits forgets the file instead of writing it back, for a
// delete.
func (a *App) forgetTabsUnder(project projects.Project, from, to string, dropEdits bool) {
	front := ""
	if tab := a.readerActive; tab != nil && !tab.external && tab.projectID == project.ID && tabUnder(tab.path, from) {
		front = tab.path
	}
	var affected []*readerTab
	for _, tab := range a.readerTabs {
		if tab.external || tab.projectID != project.ID || !tabUnder(tab.path, from) {
			continue
		}
		affected = append(affected, tab)
	}
	for _, tab := range affected {
		if to != "" {
			tab.path = to + strings.TrimPrefix(tab.path, from)
		}
		if dropEdits && tab.state != nil {
			// Deleting is not a save: mark the buffer clean so closing it does
			// not write the file back.
			tab.saved = tab.state.Buffer.Version()
		}
		a.closeReaderTab(tab)
	}
	if to != "" && front != "" {
		a.openPreview(project.ID, to+strings.TrimPrefix(front, from))
	}
}

// tabUnder reports whether a tab path is the entry or inside it.
func tabUnder(tabPath, rel string) bool {
	return tabPath == rel || strings.HasPrefix(tabPath, rel+"/")
}

// parentDir is the folder holding a project relative path, empty at the root.
func parentDir(rel string) string {
	dir := path.Dir(rel)
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

// plainName reports whether a typed name is one path element.
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/")
}
