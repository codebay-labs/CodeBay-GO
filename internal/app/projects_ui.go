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

// beginSharedDir opens the shared-directory dialog for a remote project,
// prefilling the Mac mirror (default under the configured root) and server path.
func (a *App) beginSharedDir(p projects.Project) {
	st := a.uiSt()
	st.sharedDirID = p.ID
	st.sharedDirMirror = p.LocalMirror
	if st.sharedDirMirror == "" {
		st.sharedDirMirror = defaultLocalMirror(a.mirrorRoot(), p.Name)
	}
	st.sharedDirRemotePath = p.Path
}

// commitSharedDir saves the Mac mirror location and the server path, then
// (re)establishes the Mutagen session. A changed path or mirror retires the old
// session first so two sessions never sync the same project.
func (a *App) commitSharedDir() {
	st := a.uiSt()
	id := st.sharedDirID
	mirror := strings.TrimSpace(st.sharedDirMirror)
	remotePath := strings.TrimSpace(st.sharedDirRemotePath)
	st.sharedDirID = ""
	if id == "" || !filepath.IsAbs(mirror) || !filepath.IsAbs(remotePath) {
		a.err = t("共享目录需要 Mac 本地绝对目录和服务器上的绝对路径", "A shared directory needs an absolute Mac directory and an absolute server path")
		return
	}
	a.post(func() {
		p, ok := a.project(id)
		if !ok {
			return
		}
		pathChanged := filepath.Clean(p.Path) != filepath.Clean(remotePath)
		mirrorChanged := p.LocalMirror != mirror
		if p.SyncSession != "" && (pathChanged || mirrorChanged) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = terminateProjectSync(ctx, p.SyncSession)
			cancel()
		}
		if pathChanged {
			if err := a.projectsStore.Relocate(id, remotePath); err != nil {
				a.err = err.Error()
				return
			}
		}
		if err := a.projectsStore.SetSync(id, mirror, ""); err != nil {
			a.err = err.Error()
			return
		}
		a.reload()
		if np, ok := a.project(id); ok && np.Remote != "" {
			go a.createProjectSync(np)
		}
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
			ui.Text(c, t("SSH 目标（user@host，可带 :端口，或用 ~/.ssh/config 的 Host 别名）", "SSH destination (user@host, optional :port, or a ~/.ssh/config alias)")).FontSize(12)
			ui.TextInput(c, &st.remoteHost).AutoFocus().FillWidth()
			ui.Text(c, t("服务器上的项目绝对路径", "Absolute project path on the server")).FontSize(12)
			pathInput := ui.TextInput(c, &st.remotePath).FillWidth()
			submitted := pathInput.Submitted()
			ui.Text(c, t("仅远程打开、不同步。要 Mac↔服务器双向同步，添加后右键项目→共享目录…。", "Remote-only, no sync. For Mac↔server two-way sync, right-click the project → Shared Directory… after adding.")).FontSize(11).TextColor(p.Faint)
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
					st.remoteOpen = true
				}
			})
		})
		if !choiceOpen {
			st.addChoiceOpen = false
		}
	}
	if st.sharedDirID != "" {
		sharedOpen := true
		ui.Modal(c, &sharedOpen, func() {
			ui.Text(c, t("共享目录", "Shared Directory")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, t("把下面两个文件夹双向实时同步：任一端改动，另一端立刻看到；两边名字可以不同。", "Two-way real-time sync between the two folders below: a change on either end shows up on the other at once; the names may differ.")).FontSize(12).TextColor(p.Muted)
			ui.Text(c, t("Mac 本地文件夹（你平时编辑的地方）", "Mac folder (where you edit)")).FontSize(12)
			ui.TextInput(c, &st.sharedDirMirror).AutoFocus().FillWidth()
			// An empty (or missing) Mac folder syncs to an empty server folder;
			// say so here, because "saved but nothing on the server" reads as a
			// broken sync when it is actually a correct mirror of nothing.
			if m := strings.TrimSpace(st.sharedDirMirror); m != "" {
				empty := true
				if f, err := os.Open(m); err == nil {
					names, _ := f.Readdirnames(1)
					_ = f.Close()
					empty = len(names) == 0
				}
				if empty {
					ui.Text(c, t("该 Mac 目录不存在或为空：同步后服务器目录也会是空的。先放入项目文件，或改指已有内容的目录。", "This Mac folder is missing or empty: the server folder will sync empty too. Put project files in it, or point at a folder that has content.")).FontSize(11).TextColor(p.Amber)
				}
			}
			ui.Text(c, t("服务器文件夹（远程项目路径，保存后项目迁到这里）", "Server folder (remote project path; the project moves here on save)")).FontSize(12)
			pathInput := ui.TextInput(c, &st.sharedDirRemotePath).FillWidth()
			submitted := pathInput.Submitted()
			if !settingsBool(a.settingsValues, false, "remote", "sharedDirEnabled") {
				ui.Text(c, t("注意：设置→项目→远程 的「共享目录」开关还没打开，保存后不会同步。", "Note: the Shared Directory switch in Settings → Projects → Remote is off; saving will not sync.")).FontSize(11).TextColor(p.Amber)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.sharedDirID = ""
					sharedOpen = false
				}
				if ui.PrimaryButton(c, t("保存", "Save")).Clicked() || submitted {
					a.commitSharedDir()
					sharedOpen = false
				}
			})
		})
		if !sharedOpen {
			st.sharedDirID = ""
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

// commitRemoteProject adds a project whose files, git, terminals and agents
// live on the SSH destination's daemon.
func (a *App) commitRemoteProject() {
	st := a.uiSt()
	host := strings.TrimSpace(st.remoteHost)
	path := strings.TrimSpace(st.remotePath)
	st.remoteOpen = false
	if host == "" || path == "" || !filepath.IsAbs(path) {
		a.err = t("远程项目需要 SSH 目标和服务器上的绝对路径", "A remote project needs an SSH destination and an absolute server path")
		return
	}
	for _, existing := range a.projectList {
		if existing.Remote == host && filepath.Clean(existing.Path) == filepath.Clean(path) {
			a.focusProjectLine(existing.ID)
			return
		}
	}
	project := projects.Project{
		ID:        newProjectID(),
		Name:      filepath.Base(path),
		Path:      path,
		Remote:    host,
		CreatedAt: time.Now().UTC(),
	}
	if err := a.projectsStore.Add(project); err != nil {
		a.err = err.Error()
		return
	}
	a.reload()
	a.focusProjectLine(project.ID)
}

// removeProject takes a project off the list and drops the rows its history
// left in the index, as projects.remove does.
func (a *App) removeProject(id string) {
	a.post(func() {
		if p, ok := a.project(id); ok && p.SyncSession != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = terminateProjectSync(ctx, p.SyncSession)
			cancel()
		}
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
