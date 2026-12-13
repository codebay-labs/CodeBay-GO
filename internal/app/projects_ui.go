package app

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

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
	p := a.palette
	if st.renameID != "" {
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
	if st.remoteOpen {
		remoteOpen := true
		ui.Modal(c, &remoteOpen, func() {
			ui.Text(c, t("添加远程项目", "Add remote project")).FontSize(15).Bold().TextColor(p.Ink)
			submitted := a.projectForm(c)
			ui.Text(c, t("名称留空则用服务器目录名。", "Leave the name empty to use the server folder name.")).FontSize(11).TextColor(p.Faint)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.remoteOpen = false
					remoteOpen = false
				}
				if ui.PrimaryButton(c, t("添加", "Add")).Clicked() || submitted {
					a.commitRemoteProject()
					remoteOpen = false
				}
			})
		})
		if !remoteOpen {
			st.remoteOpen = false
		}
	}
	if st.addChoiceOpen {
		choiceOpen := true
		ui.Modal(c, &choiceOpen, func() {
			ui.Text(c, t("添加项目", "Add project")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, t("项目在哪里？", "Where does the project live?")).FontSize(12)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.addChoiceOpen = false
					choiceOpen = false
				}
				if ui.Button(c, t("本地项目…", "Local project…")).Clicked() {
					st.addChoiceOpen = false
					choiceOpen = false
					a.pickProject()
				}
				if ui.PrimaryButton(c, t("远程项目（SSH）…", "Remote project (SSH)…")).Clicked() {
					st.addChoiceOpen = false
					choiceOpen = false
					st.setName, st.setHost, st.setPath, st.setMirror = "", "", "", ""
					st.setShared = false
					st.remoteOpen = true
				}
			})
		})
		if !choiceOpen {
			st.addChoiceOpen = false
		}
	}
	if st.settingsID != "" {
		settingsOpen := true
		ui.Modal(c, &settingsOpen, func() {
			ui.Text(c, t("项目设置", "Project Settings")).FontSize(15).Bold().TextColor(p.Ink)
			submitted := a.projectForm(c)
			ui.Text(c, t("改 SSH 目标会断开旧服务器、关掉本项目标签页并重连。", "Changing the SSH destination disconnects the old server, closes this project's tabs and reconnects.")).FontSize(11).TextColor(p.Faint)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.settingsID = ""
					settingsOpen = false
				}
				if ui.PrimaryButton(c, t("保存", "Save")).Clicked() || submitted {
					a.commitProjectSettings()
					settingsOpen = false
				}
			})
		})
		if !settingsOpen {
			st.settingsID = ""
		}
	}
	if st.removeID != "" {
		removeOpen := true
		ui.Modal(c, &removeOpen, func() {
			ui.Text(c, t("移除项目", "Remove project")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, fmt.Sprintf(t("移除「%s」？会关闭它的标签页并清掉本地会话索引；磁盘文件不动，远程项目也只是断开，服务器 daemon 不受影响。", "Remove \"%s\"? Its tabs close and the local session index is cleared; files on disk stay, and a remote project only disconnects — the server daemon is untouched."), st.removeName)).FontSize(12)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.removeID = ""
					removeOpen = false
				}
				if ui.Button(c, t("移除", "Remove")).Clicked() {
					id := st.removeID
					st.removeID = ""
					removeOpen = false
					a.removeProject(id)
				}
			})
		})
		if !removeOpen {
			st.removeID = ""
		}
	}
}

// projectForm draws the one field set both project dialogs share: name, SSH
// destination, server path and the sharing switch with its Mac folder. Adding
// and editing describe a project the same way, so neither form can drift.
func (a *App) projectForm(c *ui.Context) bool {
	st := a.uiSt()
	p := a.palette
	ui.Text(c, t("名称", "Name")).FontSize(12)
	ui.TextInput(c, &st.setName).AutoFocus().FillWidth()
	ui.Text(c, t("SSH 目标（user@host，可带 :端口，或用 ~/.ssh/config 的 Host 别名）", "SSH destination (user@host, optional :port, or a ~/.ssh/config alias)")).FontSize(12)
	ui.TextInput(c, &st.setHost).FillWidth()
	ui.Text(c, t("服务器上的项目绝对路径（开启共享时也是挂载点）", "Absolute project path on the server (also the mount point when sharing is on)")).FontSize(12)
	pathInput := ui.TextInput(c, &st.setPath).FillWidth()
	ui.Row(c).Gap(8).Children(func() {
		a.switchControl(c, &st.setShared)
		ui.Text(c, t("共享目录：把 Mac 文件夹挂载到上面的服务器路径，按需读写、不复制、无首传", "Shared directory: mount a Mac folder at the server path above; on-demand reads/writes, no copy, no first transfer")).FontSize(12)
	})
	if st.setShared {
		ui.Text(c, t("Mac 本地文件夹（你平时编辑的地方）", "Mac folder (where you edit)")).FontSize(12)
		ui.TextInput(c, &st.setMirror).FillWidth()
		// An empty (or missing) Mac folder mounts as an empty server
		// folder; say so, because "saved but nothing on the server"
		// reads as a broken mount when it mirrors nothing correctly.
		if m := strings.TrimSpace(st.setMirror); m != "" {
			empty := true
			if f, err := os.Open(m); err == nil {
				names, _ := f.Readdirnames(1)
				_ = f.Close()
				empty = len(names) == 0
			}
			if empty {
				ui.Text(c, t("该 Mac 目录不存在或为空：挂载后服务器看到的就是空目录。", "This Mac folder is missing or empty: the mount shows an empty folder on the server.")).FontSize(11).TextColor(p.Amber)
			}
		}
	}
	return pathInput.Submitted()
}

// commitRemoteProject adds a project whose files, git, terminals and agents
// live on the SSH destination's daemon.
func (a *App) commitRemoteProject() {
	st := a.uiSt()
	name, host, path := strings.TrimSpace(st.setName), strings.TrimSpace(st.setHost), strings.TrimSpace(st.setPath)
	mirror, shared := strings.TrimSpace(st.setMirror), st.setShared
	st.remoteOpen = false
	if name == "" && path != "" {
		name = filepath.Base(path)
	}
	if shared && mirror == "" {
		mirror = defaultLocalMirror(a.mirrorRoot(), name)
	}
	if name == "" || host == "" || !filepath.IsAbs(path) || (shared && !filepath.IsAbs(mirror)) {
		a.err = t("远程项目需要 SSH 目标和服务器上的绝对路径；开启共享还要 Mac 绝对目录", "A remote project needs an SSH destination and an absolute server path; sharing also needs an absolute Mac folder")
		return
	}
	for _, existing := range a.projectList {
		if existing.Remote == host && filepath.Clean(existing.Path) == filepath.Clean(path) {
			a.focusProjectLine(existing.ID)
			return
		}
	}
	project := projects.Project{
		ID:          newProjectID(),
		Name:        name,
		Path:        path,
		Remote:      host,
		Shared:      shared,
		LocalMirror: mirror,
		CreatedAt:   time.Now().UTC(),
	}
	if err := a.projectsStore.Add(project); err != nil {
		a.err = err.Error()
		return
	}
	a.reload()
	a.focusProjectLine(project.ID)
	if shared {
		go a.mountProjectVFS(project)
	}
}

// beginProjectSettings opens the one settings dialog for a remote project:
// name, SSH destination, server path and the per-project sharing switch.
func (a *App) beginProjectSettings(p projects.Project) {
	st := a.uiSt()
	st.settingsID = p.ID
	st.setName = p.Name
	st.setHost = p.Remote
	st.setPath = p.Path
	st.setShared = p.Shared
	st.setMirror = p.LocalMirror
	if st.setMirror == "" {
		st.setMirror = defaultLocalMirror(a.mirrorRoot(), p.Name)
	}
}

// commitProjectSettings saves every field of the settings dialog. A new host
// retires the old tunnels and the project's tabs — their sessions live on the
// old server; switching sharing off unmounts but keeps the Mac folder choice.
func (a *App) commitProjectSettings() {
	st := a.uiSt()
	id := st.settingsID
	name, host, path := strings.TrimSpace(st.setName), strings.TrimSpace(st.setHost), strings.TrimSpace(st.setPath)
	mirror, shared := strings.TrimSpace(st.setMirror), st.setShared
	st.settingsID = ""
	if id == "" || name == "" || host == "" || !filepath.IsAbs(path) || (shared && !filepath.IsAbs(mirror)) {
		a.err = t("设置需要名称、SSH 目标和服务器绝对路径；开启共享还要 Mac 绝对目录", "Settings need a name, an SSH destination and an absolute server path; sharing also needs an absolute Mac folder")
		return
	}
	a.post(func() {
		p, ok := a.project(id)
		if !ok {
			return
		}
		hostChanged := p.Remote != host
		pathChanged := filepath.Clean(p.Path) != filepath.Clean(path)
		shareChanged := p.Shared != shared || p.LocalMirror != mirror
		if name != p.Name {
			if err := a.projectsStore.Rename(id, name); err != nil {
				a.err = err.Error()
				return
			}
		}
		if hostChanged || pathChanged || shareChanged {
			a.unmountProjectVFS(id)
		}
		if hostChanged || pathChanged {
			// Tabs, open files, cached panels and indexed conversations belong
			// to the server directory, not the project slot itself.
			if a.runs != nil {
				for _, tab := range a.runs.List() {
					if tab.ProjectID == id {
						a.closeTab(tab.ID)
					}
				}
			}
			a.closeProjectReaders(id)
			delete(a.sessions, id)
			delete(a.scanned, id)
			delete(a.panels, id)
			if a.workspaces != nil {
				if ws, ok := a.workspaces[id]; ok {
					ws.Tab, ws.File, ws.Diff = "", "", ""
					a.workspaces[id] = ws
				}
			}
			if a.replaceScan == nil {
				a.replaceScan = map[string]bool{}
			}
			a.replaceScan[id] = true
			a.coverStartKey = ""
			a.remoteCache.Delete("sessions", id)
			a.remoteCache.Delete("panels", id)
			a.remoteCache.DeletePrefix("file", id+":")
		}
		if hostChanged {
			sharedHost := false
			for _, other := range a.projectList {
				if other.ID != id && other.Remote == p.Remote {
					sharedHost = true
				}
			}
			if !sharedHost {
				a.closeRemote(p.Remote)
			}
			if err := a.projectsStore.SetRemote(id, host); err != nil {
				a.err = err.Error()
				return
			}
		}
		if pathChanged {
			if err := a.projectsStore.Relocate(id, path); err != nil {
				a.err = err.Error()
				return
			}
		}
		if shareChanged {
			if err := a.projectsStore.SetSharing(id, shared, mirror); err != nil {
				a.err = err.Error()
				return
			}
		}
		a.reload()
		np, ok := a.project(id)
		if !ok || np.Remote == "" {
			return
		}
		if a.activeProject == id {
			if hostChanged || pathChanged {
				if st := a.workbench; st != nil {
					st.active = filepath.Clean(np.Path)
					st.log = nil
					st.logGeneration++
					a.resetDiff()
				}
				a.ensurePanels(np)
			}
			a.scanOnce(id)
			if a.workbench != nil {
				a.refreshWorkbench()
			}
		}
		go a.mountProjectVFS(np)
	})
}

// closeProjectReaders closes every open file tab scoped to project id.
func (a *App) closeProjectReaders(id string) {
	if len(a.readerTabs) == 0 {
		return
	}
	tabs := append([]*readerTab(nil), a.readerTabs...)
	for _, tab := range tabs {
		if !tab.external && tab.projectID == id {
			a.closeReaderTab(tab)
		}
	}
}

// removeProject takes a project off the list and drops the rows its history
// left in the index, as projects.remove does.
func (a *App) removeProject(id string) {
	a.post(func() {
		a.unmountProjectVFS(id)
		for _, tab := range a.runs.List() {
			if tab.ProjectID == id {
				a.closeTab(tab.ID)
			}
		}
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
	a.switchProject(id)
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
