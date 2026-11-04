package app

import (
	"context"
	"crypto/rand"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// projectRowMenu gives a rail row its right-click menu: the actions that
// change the project itself rather than open one of its sessions.
func (a *App) projectRowMenu(row ui.Element, project projects.Project) {
	row.PopoverMenu(func(m *ui.Menu) {
		if m.Item(t("重命名…", "Rename…")).Chosen() {
			a.beginRename(project)
		}
		if m.Item(t("在文件管理器中显示", "Show in file manager")).Chosen() {
			a.revealProject(project)
		}
		if m.Item(t("重建索引", "Rebuild index")).Chosen() {
			a.scanProject(project)
			a.loadSessions(project.ID)
		}
		m.Separator()
		if m.Item(t("移出列表", "Remove from list")).Chosen() {
			a.removeProject(project.ID)
		}
	})
}

// railFooterActions draws the add-project button and the sheets the project
// menu opens.
func (a *App) railFooterActions(c *ui.Context) {
	if ui.Button(c, t("＋ 添加项目", "+ Add project")).FontSize(11).Height(bottomButtonSize).
		Label(t("添加项目", "Add project")).Clicked() {
		a.pickProject()
	}
	a.projectDialogs(c)
}

func (a *App) beginRename(project projects.Project) {
	st := a.uiSt()
	st.renameID = project.ID
	st.renameDraft = project.Name
}

// commitRename writes the edited name back; the store is the only writer of
// projects.json, so the list is read again after it.
func (a *App) commitRename() {
	st := a.uiSt()
	id, name := st.renameID, strings.TrimSpace(st.renameDraft)
	st.renameID = ""
	if id == "" || name == "" {
		return
	}
	a.post(func() {
		if err := a.projectsStore.Rename(id, name); err != nil {
			a.err = err.Error()
			return
		}
		a.reload()
	})
}

func (a *App) projectDialogs(c *ui.Context) {
	st := a.uiSt()
	if st.renameID == "" {
		return
	}
	p := a.palette
	open := true
	ui.Modal(c, &open, func() {
		ui.Text(c, t("重命名项目", "Rename project")).FontSize(15).Bold().TextColor(p.Ink)
		input := ui.TextInput(c, &st.renameDraft).AutoFocus().FillWidth()
		submitted := input.Submitted()
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if ui.Button(c, t("取消", "Cancel")).Clicked() {
				st.renameID = ""
				open = false
			}
			if ui.PrimaryButton(c, t("重命名", "Rename")).Clicked() || submitted {
				a.commitRename()
				open = false
			}
		})
	})
	if !open {
		st.renameID = ""
	}
}

// removeProject takes a project off the list and drops the rows its history
// left in the index, as projects.remove does.
func (a *App) removeProject(id string) {
	a.post(func() {
		if err := a.projectsStore.Remove(id); err != nil {
			a.err = err.Error()
			return
		}
		if a.index != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := a.index.DeleteProject(ctx, id); err != nil {
				a.err = err.Error()
			}
		}
		delete(a.expanded, id)
		delete(a.sessions, id)
		a.reload()
		if _, ok := a.project(a.activeProject); !ok {
			a.activeProject = ""
			if len(a.projectList) > 0 {
				a.activeProject = a.projectList[0].ID
			}
		}
	})
}

// revealProject shows the directory in the file manager.
func (a *App) revealProject(project projects.Project) {
	if project.Path == "" {
		return
	}
	mygo.Shell.ShowItemInFolder(project.Path)
}

// pickProject asks for a directory with the system's dialog, which blocks
// until the user answers, so it runs off the view.
func (a *App) pickProject() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.win,
			Title:             t("添加项目", "Add project"),
			Message:           t("选择一个项目目录", "Choose a project directory"),
			ButtonLabel:       t("添加", "Add"),
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		if len(paths) == 0 {
			return
		}
		a.post(func() { a.addProjectPath(paths[0]) })
	}()
}

// addProjectPath lists a directory unless it is already a project.
func (a *App) addProjectPath(path string) {
	path = filepath.Clean(path)
	if path == "" || path == "." {
		return
	}
	for _, existing := range a.projectList {
		if filepath.Clean(existing.Path) == path {
			a.focusProjectLine(existing.ID)
			return
		}
	}
	project := projects.Project{
		ID:        newProjectID(),
		Name:      filepath.Base(path),
		Path:      path,
		CreatedAt: time.Now().UTC(),
	}
	if err := a.projectsStore.Add(project); err != nil {
		a.err = err.Error()
		return
	}
	a.reload()
	a.focusProjectLine(project.ID)
}

// focusProjectLine selects a project and opens it, loading its sessions the
// first time.
func (a *App) focusProjectLine(id string) {
	a.activeProject = id
	if !a.expanded[id] {
		a.toggleProject(id)
	}
}

// newProjectID is a UUIDv4 in the uppercase form projects.json stores.
func newProjectID() string {
	var b [16]byte
	rand.Read(b[:]) // crypto/rand fills b or aborts the process; it has no error
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}
