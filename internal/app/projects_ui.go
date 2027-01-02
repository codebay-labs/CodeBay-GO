package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func (a *App) beginRename(project projects.Project) {
	st := a.uiSt()
	st.renameID = project.ID
	st.renameDraft = project.Name
}

// commitRename writes the edited name back through the daemon; the list is
// read again after it.
func (a *App) commitRename() {
	st := a.uiSt()
	id, name := st.renameID, strings.TrimSpace(st.renameDraft)
	st.renameID = ""
	if id == "" || name == "" {
		return
	}
	a.post(func() {
		if err := a.daemonCallNow(protocol.MethodProjectsRename, map[string]any{"id": id, "name": name}, nil); err != nil {
			a.err = err.Error()
			return
		}
		a.reload()
	})
}

func (a *App) beginRemoteProject() {
	st := a.uiSt()
	st.setName, st.setHost, st.setPath, st.setMirror, st.setGitRepos = "", "", "", "", ""
	st.setShared = false
	st.machineProject = false
	a.err = ""
	st.remoteOpen = true
}

func (a *App) projectDialogs() {
	st := a.uiSt()
	type dialogsKey struct {
		renameID                   string
		remoteOpen, machineProject bool
		settingsID                 string
		removeID, removeName       string
		addChoiceOpen              bool
	}
	read := func() dialogsKey {
		return dialogsKey{st.renameID, st.remoteOpen, st.machineProject,
			st.settingsID, st.removeID, st.removeName, st.addChoiceOpen}
	}
	watchUI(read, func(dialogsKey) { a.projectDialogsView() })
}

func (a *App) projectDialogsView() {
	st := a.uiSt()
	p := a.palette
	if st.renameID != "" {
		open := ui.NewSignal(true)
		panelDialog(open, func(panel ui.Element) {
			panelForm(420).Children(func() {
				a.desktopDialogHeader(t("重命名项目", "Rename project"), t("关闭", "Close"), func() { open.Set(false) })
				draft := bindUI(&st.renameDraft)
				input := panelTextInput(p, draft).Placeholder(t("输入项目名称", "Enter project name"))
				input.AutoFocus()
				input.Style(s.Width(s.Fill))
				submit := func() {
					if strings.TrimSpace(draft.Get()) == "" {
						return
					}
					a.commitRename()
					open.Set(false)
				}
				input.OnSubmit(submit)
				panelActions().Children(func() {
					dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
						open.Set(false)
					})
					dialogPrimaryButton(t("重命名", "Rename")).Disabled(func() bool {
						return strings.TrimSpace(draft.Get()) == ""
					}).OnClick(submit)
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if !shown {
				st.renameID = ""
			}
		})
	}
	if st.remoteOpen {
		modalUI(&st.remoteOpen, func() {
			panelForm(420).Children(func() {
				a.desktopDialogHeader(t("添加远程项目", "Add remote project"), t("关闭", "Close"), func() { st.remoteOpen = false })
				submit := func() {
					if a.commitRemoteProject() {
						st.remoteOpen = false
					}
				}
				a.projectForm(submit)
				ui.Text(t("名称留空则用服务器目录名。", "Leave the name empty to use the server folder name.")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				watchUI(func() string { return a.err }, func(msg string) {
					if msg != "" {
						ui.Text(msg).Style(s.FontSize(listItemFont), s.TextColor(p.Red), s.MaxLines(3))
					}
				})
				panelActions().Children(func() {
					dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
						st.remoteOpen = false
					})
					dialogPrimaryButton(t("添加", "Add")).OnClick(submit)
				})
			})
		})
	}
	if st.addChoiceOpen {
		modalUI(&st.addChoiceOpen, func() {
			panelForm(420).Children(func() {
				a.desktopDialogHeader(t("添加项目", "Add project"), t("关闭", "Close"), func() { st.addChoiceOpen = false })
				ui.Text(t("项目在哪里？", "Where does the project live?")).Style(s.FontSize(listItemFont))
				panelActions().Children(func() {
					dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
						st.addChoiceOpen = false
					})
					ui.Button(t("本地项目…", "Local project…")).OnClick(func() {
						st.addChoiceOpen = false
						a.pickProject()
					})
					dialogPrimaryButton(t("远程项目（SSH）…", "Remote project (SSH)…")).OnClick(func() {
						st.addChoiceOpen = false
						a.beginRemoteProject()
					})
				})
			})
		})
	}
	if st.settingsID != "" {
		open := ui.NewSignal(true)
		panelDialog(open, func(panel ui.Element) {
			panelForm(420).Children(func() {
				a.desktopDialogHeader(t("项目设置", "Project Settings"), t("关闭", "Close"), func() { open.Set(false) })
				submit := func() {
					if a.commitProjectSettings() {
						open.Set(false)
					}
				}
				a.projectForm(submit)
				watchUI(func() bool { return strings.TrimSpace(st.setHost) != "" }, func(hasHost bool) {
					if hasHost {
						ui.Text(t("改 SSH 目标会断开旧服务器、关掉本项目标签页并重连。", "Changing the SSH destination disconnects the old server, closes this project's tabs and reconnects.")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
					}
				})
				watchUI(func() string { return a.err }, func(msg string) {
					if msg != "" {
						ui.Text(msg).Style(s.FontSize(listItemFont), s.TextColor(p.Red), s.MaxLines(3))
					}
				})
				panelActions().Children(func() {
					dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
						open.Set(false)
					})
					dialogPrimaryButton(t("保存", "Save")).OnClick(submit)
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if !shown {
				st.settingsID = ""
			}
		})
	}
	if st.removeID != "" {
		open := ui.NewSignal(true)
		panelDialog(open, func(panel ui.Element) {
			panelForm(420).Children(func() {
				a.desktopDialogHeader(t("移除项目", "Remove project"), t("关闭", "Close"), func() { open.Set(false) })
				ui.Textf(t("移除「%s」？会关闭它的标签页并清掉本地会话索引；磁盘文件不动，远程项目也只是断开，服务器 daemon 不受影响。", "Remove \"%s\"? Its tabs close and the local session index is cleared; files on disk stay, and a remote project only disconnects — the server daemon is untouched."), st.removeName).Style(s.FontSize(listItemFont))
				panelActions().Children(func() {
					dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
						open.Set(false)
					})
					dangerButton(t("移除", "Remove")).OnClick(func() {
						id := st.removeID
						st.removeID = ""
						open.Set(false)
						a.removeProject(id)
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if !shown {
				st.removeID = ""
			}
		})
	}
}

// projectForm draws the one field set both project dialogs share: name, SSH
// destination, server path and the sharing switch with its Mac folder. Adding
// and editing describe a project the same way, so neither form can drift.
func (a *App) projectForm(onSubmit func()) {
	st := a.uiSt()
	p := a.palette
	savedPr, hasSaved := a.project(st.settingsID)
	isLocalEdit := st.settingsID != "" && hasSaved && strings.TrimSpace(savedPr.Remote) == ""
	panelFormScroll(a.scrollState("project-form:"+st.settingsID), 460, 120, func() {
		ui.Text(t("名称", "Name")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
		nameInput := panelTextInput(p, bindUI(&st.setName)).Placeholder(t("例如：api-server（留空使用目录名）", "e.g. api-server (optional)"))
		nameInput.Label(t("名称", "Name"))
		nameInput.AutoFocus()
		nameInput.Style(s.Width(s.Fill))
		nameInput.OnSubmit(onSubmit)
		if isLocalEdit {
			ui.Text(t("项目目录（绝对路径）", "Project directory (absolute path)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
			pathInput := panelTextInput(p, bindUI(&st.setPath)).Placeholder(t("例如：/path/to/project", "e.g. /path/to/project"))
			pathInput.Label(t("项目目录", "Project directory"))
			pathInput.Style(s.Width(s.Fill))
			pathInput.OnSubmit(onSubmit)
		} else {
			if st.remoteOpen && st.machineProject {
				ui.Text("SSH  ·  "+st.setHost).Style(s.FontSize(12), s.TextColor(p.Muted))
			} else {
				hosts := a.readSSHConfigHosts()
				ui.Text(t("SSH 目标（user@host，可带 :端口，或用 ~/.ssh/config 的 Host 别名）", "SSH destination (user@host, optional :port, or a ~/.ssh/config alias)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
				hostSig := bindUI(&st.setHost)
				hostInput := panelTextInput(p, hostSig).Placeholder(t("用户名@主机:端口 或 SSH 别名", "user@host:port or SSH alias"))
				hostInput.Label(t("SSH 目标", "SSH destination"))
				hostInput.Style(s.Width(s.Fill))
				hostInput.OnSubmit(onSubmit)
				a.sshConfigHostChips(hosts, hostSig.Get, func(h string) {
					hostSig.Set(h)
					st.setHost = h
				}, a.scrollState("project-form-ssh-hosts:"+st.settingsID))
			}
			ui.Text(t("服务器上的项目绝对路径（开启共享时也是挂载点）", "Absolute project path on the server (also the mount point when sharing is on)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
			pathInput := panelTextInput(p, bindUI(&st.setPath)).Placeholder(t("例如：/home/dev/my-app", "e.g. /home/dev/my-app"))
			pathInput.Label(t("项目路径", "Project path"))
			pathInput.Style(s.Width(s.Fill))
			pathInput.OnSubmit(onSubmit)
			ui.Row().Style(s.Width(s.Fill), s.Padding(2, 0), s.Gap(8), s.Align(s.Center)).Children(func() {
				a.switchControl(&st.setShared)
				ui.Text(t("共享目录：把 Mac 文件夹挂载到上面的服务器路径，按需读写、不复制、无首传", "Shared directory: mount a Mac folder at the server path above; on-demand reads/writes, no copy, no first transfer")).Style(s.FontSize(12), s.Grow(1), s.MinWidth(0))
			})
			watchUI(func() bool { return st.setShared }, func(shared bool) {
				if !shared {
					return
				}
				ui.Text(t("Mac 本地文件夹（你平时编辑的地方）", "Mac folder (where you edit)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					panelTextInput(p, bindUI(&st.setMirror)).Placeholder(t("选择或输入本地目录路径", "Select or enter local folder path")).Style(s.Grow(1))
					ui.Button(t("选择…", "Choose…")).Style(panelPlainStyle(p), s.Height(panelControlHeight), s.NoShrink(true)).OnClick(func() {
						a.pickMirrorFolder()
					})
				})
				// An empty (or missing) Mac folder mounts as an empty server
				// folder; say so, because "saved but nothing on the server"
				// reads as a broken mount when it mirrors nothing correctly.
				watchUI(func() string { return st.setMirror + "\x00" + st.setName + "\x00" + st.settingsID }, func(string) {
					if hint, warn := a.mirrorPreviewHint(strings.TrimSpace(st.setMirror), strings.TrimSpace(st.setName), st.settingsID); hint != "" {
						color := p.Faint
						if warn {
							color = p.Amber
						}
						ui.Text(hint).Style(s.FontSize(metaFont), s.TextColor(color))
					}
				})
				ui.Text(t("服务器上的目标目录必须为空或尚不存在；已有文件时挂载会被拒绝，避免覆盖服务器文件。", "The server target must be empty or missing; existing files make the mount refuse, so server files are never shadowed.")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			})
			if st.settingsID != "" {
				if pr, ok := a.project(st.settingsID); ok && pr.Remote != "" && pr.Shared {
					watchUI(func() string {
						label, detail, tint := a.projectVFSStatusText(pr)
						return fmt.Sprint(label, "|", detail, "|", tint)
					}, func(string) {
						label, detail, tint := a.projectVFSStatusText(pr)
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(tint), s.NoShrink(true))
							ui.Text(label+" · "+detail).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Grow(1), s.MaxLines(2)).Tooltip(label + " · " + detail)
							ui.Button(t("重新挂载", "Remount")).Style(panelPlainStyle(p), s.Height(panelControlHeight), s.NoShrink(true)).OnClick(func() {
								a.remountProjectVFS(pr)
							})
						})
					})
				}
			}
		}
		ui.Text(t("Git 仓库路径（可选，留空自动扫描）", "Git repository paths (optional; empty to auto-scan)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
		panelTextArea(p, bindUI(&st.setGitRepos)).
			Placeholder(t("每行一个相对路径或绝对路径，例如：\nbackend/api\nfrontend/web", "One relative or absolute path per line, e.g.:\nbackend/api\nfrontend/web")).
			Style(s.Width(s.Fill), s.Height(64), s.FontSize(12))
		ui.Textf(t("留空时自动扫描最多 %d 层子目录；填写后仅使用指定仓库。", "When empty, auto-scans up to %d folder levels; when set, only uses the listed repos."), a.gitScanMaxDepth()).
			Style(s.FontSize(metaFont), s.TextColor(p.Faint))
	})
}

// mirrorPreviewHint describes the Mac folder before saving, without creating
// it or touching the remote server.
func (a *App) mirrorPreviewHint(raw, name, excludeID string) (string, bool) {
	m := strings.TrimSpace(raw)
	if m == "" {
		if name == "" {
			return t("留空时保存会用项目名在 ~/CodeBayMirrors 下自动创建目录。", "Leave empty to create a folder from the project name under ~/CodeBayMirrors when saving."), false
		}
		path := a.uniqueDefaultMirror(name, excludeID)
		if info, err := a.localInfo(path); err == nil && info.Dir {
			return t("留空将使用默认目录：", "Empty uses the default folder: ") + path, false
		}
		return t("留空将在保存时自动创建默认目录：", "Empty creates the default folder on save: ") + path, false
	}
	if m == "~" || strings.HasPrefix(m, "~/") {
		m = filepath.Join(homeDir(), strings.TrimPrefix(m, "~"))
	}
	if !filepath.IsAbs(m) {
		return t("需要 Mac 上的绝对路径，例如 /path/to/project。", "Needs an absolute Mac path, e.g. /path/to/project."), true
	}
	if owner := a.projectUsingMirror(m, excludeID); owner != "" {
		return t("该目录已被项目占用：", "This folder is already used by project: ") + owner, true
	}
	info, err := a.inspectFile(context.Background(), "", m, true)
	if errors.Is(err, os.ErrNotExist) {
		if name != "" && filepath.Clean(m) == filepath.Clean(a.uniqueDefaultMirror(name, excludeID)) {
			return t("默认目录尚不存在，保存时会自动创建。", "Default folder does not exist yet; it will be created on save."), false
		}
		return t("该 Mac 目录不存在：请先创建或点击“选择…”，自定义路径不会自动创建。", "This Mac folder does not exist yet: create it or click Choose…; custom paths are not auto-created."), true
	}
	if err != nil {
		return t("无法读取该目录：", "Cannot read this folder: ") + err.Error(), true
	}
	if !info.Dir {
		return t("该路径不是文件夹，请重新选择。", "This path is not a folder; choose another."), true
	}
	if info.Empty {
		return t("该 Mac 目录为空：挂载后服务器看到的就是空目录。", "This Mac folder is empty: the mount shows an empty folder on the server."), true
	}
	return "", false
}

// pickMirrorFolder asks for the Mac shared folder with the system picker.
func (a *App) pickMirrorFolder() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.win,
			Title:             t("选择共享目录", "Choose shared folder"),
			Message:           t("选择 Mac 本地作为共享目录的文件夹", "Choose the local Mac folder to share"),
			ButtonLabel:       t("选择", "Choose"),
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
		a.post(func() { a.uiSt().setMirror = paths[0] })
	}()
}

// projectVFSStatusText renders the shared-directory state for settings and the
// project menu. Empty state means the project is shared but no mount has been
// attempted yet (for example while the server is still connecting).
func (a *App) projectVFSStatusText(pr projects.Project) (label, detail string, tint s.Color) {
	status, errMsg := a.projectVFSStatus(pr.ID)
	switch status {
	case vfsStatusMounted:
		return t("已挂载", "Mounted"), t("共享目录已挂载到服务器", "Shared folder is mounted on the server"), a.palette.Green
	case vfsStatusMounting:
		return t("挂载中", "Mounting"), t("正在连接服务器并挂载共享目录", "Connecting and mounting the shared folder"), a.palette.Amber
	case vfsStatusError:
		if errMsg == "" {
			errMsg = t("挂载失败", "Mount failed")
		}
		return t("挂载失败", "Mount failed"), errMsg, a.palette.Red
	case vfsStatusDisconnected:
		if errMsg == "" {
			errMsg = t("共享目录连接已断开", "Shared directory connection dropped")
		}
		return t("连接已断开", "Disconnected"), errMsg, a.palette.Amber
	default:
		return t("未挂载", "Not mounted"), t("连接服务器后会自动挂载，也可手动重试", "Mounts automatically after connecting; retry manually if needed"), a.palette.Faint
	}
}

// commitRemoteProject adds a project whose files, git, terminals and agents
// live on the SSH destination's daemon.
func (a *App) commitRemoteProject() bool {
	st := a.uiSt()
	name, host, path := strings.TrimSpace(st.setName), strings.TrimSpace(st.setHost), strings.TrimSpace(st.setPath)
	mirror, shared := strings.TrimSpace(st.setMirror), st.setShared
	explicitName := name != ""
	if name == "" && path != "" {
		name = filepath.Base(path)
	}
	if name == "" || host == "" || !filepath.IsAbs(path) {
		a.err = t("远程项目需要 SSH 目标和服务器上的绝对路径；开启共享还要 Mac 绝对目录", "A remote project needs an SSH destination and an absolute server path; sharing also needs an absolute Mac folder")
		return false
	}
	for _, existing := range a.projectList {
		if existing.Remote == host && filepath.Clean(existing.Path) == filepath.Clean(path) {
			a.err = fmt.Sprintf(t("该远程项目已存在：%s", "That remote project already exists: %s"), existing.Name)
			return false
		}
	}
	if explicitName && a.projectNameTaken(name, "") {
		a.err = fmt.Sprintf(t("已存在同名项目：%s，请换一个名称", "A project named %s already exists; choose another name"), name)
		return false
	}
	if !explicitName {
		name = a.uniqueProjectName(name, "")
	}
	if shared {
		resolved, err := a.prepareSharedMirror(mirror, name, "")
		if err != nil {
			a.err = err.Error()
			return false
		}
		mirror = resolved
	}
	project := projects.Project{
		ID:          newProjectID(),
		Name:        name,
		Path:        path,
		Remote:      host,
		Shared:      shared,
		LocalMirror: mirror,
		GitRepos:    protocol.ParseCustomRepos(st.setGitRepos),
		CreatedAt:   time.Now().UTC(),
	}
	if err := a.addProjectRPC(project); err != nil {
		a.err = err.Error()
		return false
	}
	st.remoteOpen = false
	a.reload()
	a.focusProjectLine(project.ID)
	if shared {
		if a.remoteBackendFor(project.Remote) != nil {
			go a.mountProjectVFS(project)
		}
	}
	return true
}

// beginProjectSettings opens the one settings dialog for a project:
// name, path, optional custom Git repos, and for remote projects the SSH
// destination and per-project sharing switch.
func (a *App) beginProjectSettings(p projects.Project) {
	st := a.uiSt()
	a.err = ""
	st.settingsID = p.ID
	st.setName = p.Name
	st.setHost = p.Remote
	st.setPath = p.Path
	st.setShared = p.Shared
	st.setMirror = p.LocalMirror
	st.setGitRepos = strings.Join(p.GitRepos, "\n")
	if p.Remote != "" && st.setMirror == "" {
		st.setMirror = a.uniqueDefaultMirror(p.Name, p.ID)
	}
}

func (a *App) projectNameTaken(name, excludeID string) bool {
	for _, p := range a.projectList {
		if p.ID != excludeID && strings.EqualFold(strings.TrimSpace(p.Name), strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

// uniqueProjectName suffixes a default project name (-2, -3…) when a project
// with the same display name already exists.
func (a *App) uniqueProjectName(name, excludeID string) string {
	base := strings.TrimSpace(name)
	if !a.projectNameTaken(base, excludeID) {
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !a.projectNameTaken(candidate, excludeID) {
			return candidate
		}
	}
}

// commitProjectSettings saves every field of the settings dialog. A new host
// retires the old tunnels and the project's tabs — their sessions live on the
// old server; switching sharing off unmounts but keeps the Mac folder choice.
func (a *App) commitProjectSettings() bool {
	st := a.uiSt()
	id := st.settingsID
	name, host, path := strings.TrimSpace(st.setName), strings.TrimSpace(st.setHost), strings.TrimSpace(st.setPath)
	mirror, shared := strings.TrimSpace(st.setMirror), st.setShared
	gitRepos := protocol.ParseCustomRepos(st.setGitRepos)
	current, ok := a.project(id)
	if id == "" || !ok {
		a.err = t("项目已不存在", "The project no longer exists")
		return false
	}
	if current.Remote == "" {
		if name == "" || !filepath.IsAbs(path) {
			a.err = t("项目设置需要名称和绝对路径", "Project settings need a name and an absolute path")
			return false
		}
		if name != current.Name && a.projectNameTaken(name, id) {
			a.err = fmt.Sprintf(t("已存在同名项目：%s，请换一个名称", "A project named %s already exists; choose another name"), name)
			return false
		}
		for _, other := range a.projectList {
			if other.ID != id && other.Remote == "" && filepath.Clean(other.Path) == filepath.Clean(path) {
				a.err = fmt.Sprintf(t("该项目已存在：%s", "That project already exists: %s"), other.Name)
				return false
			}
		}
		st.settingsID = ""
		a.post(func() {
			p, ok := a.project(id)
			if !ok {
				return
			}
			pathChanged := filepath.Clean(p.Path) != filepath.Clean(path)
			gitReposChanged := !slices.Equal(p.GitRepos, gitRepos)
			if name != p.Name {
				if err := a.daemonCallNow(protocol.MethodProjectsRename, map[string]any{"id": id, "name": name}, nil); err != nil {
					a.err = err.Error()
					return
				}
			}
			if pathChanged {
				if err := a.daemonCallNow(protocol.MethodProjectsRelocate, map[string]any{"id": id, "path": path}, nil); err != nil {
					a.err = err.Error()
					return
				}
			}
			if gitReposChanged {
				if err := a.daemonCallNow(protocol.MethodProjectsSetGitRepos, map[string]any{"id": id, "git_repos": gitRepos}, nil); err != nil {
					a.err = err.Error()
					return
				}
			}
			if pathChanged || gitReposChanged {
				delete(a.panels, id)
			}
			a.reload()
			if a.activeProject == id && (pathChanged || gitReposChanged) {
				if np, ok := a.project(id); ok {
					a.ensurePanels(np)
				}
				if a.workbench != nil {
					a.refreshWorkbench()
				}
			}
		})
		return true
	}
	if name == "" || host == "" || !filepath.IsAbs(path) {
		a.err = t("设置需要名称、SSH 目标和服务器绝对路径；开启共享还要 Mac 绝对目录", "Settings need a name, an SSH destination and an absolute server path; sharing also needs an absolute Mac folder")
		return false
	}
	if name != current.Name && a.projectNameTaken(name, id) {
		a.err = fmt.Sprintf(t("已存在同名项目：%s，请换一个名称", "A project named %s already exists; choose another name"), name)
		return false
	}
	for _, other := range a.projectList {
		if other.ID != id && other.Remote == host && filepath.Clean(other.Path) == filepath.Clean(path) {
			a.err = fmt.Sprintf(t("该远程项目已存在：%s", "That remote project already exists: %s"), other.Name)
			return false
		}
	}
	if shared {
		resolved, err := a.prepareSharedMirror(mirror, name, id)
		if err != nil {
			a.err = err.Error()
			return false
		}
		mirror = resolved
	}
	st.settingsID = ""
	a.post(func() {
		p, ok := a.project(id)
		if !ok {
			return
		}
		hostChanged := p.Remote != host
		pathChanged := filepath.Clean(p.Path) != filepath.Clean(path)
		shareChanged := p.Shared != shared || p.LocalMirror != mirror
		gitReposChanged := !slices.Equal(p.GitRepos, gitRepos)
		if name != p.Name {
			if err := a.daemonCallNow(protocol.MethodProjectsRename, map[string]any{"id": id, "name": name}, nil); err != nil {
				a.err = err.Error()
				return
			}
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
			a.coverError = ""
			a.remoteCache.Delete("sessions", id)
			a.remoteCache.Delete("panels", id)
			a.remoteCache.DeletePrefix("file", id+":")
			a.remoteCache.DeletePrefix("dir", id+":")
			a.remoteCache.Delete("files_list", id)
		}
		if hostChanged {
			if err := a.registerProjectMachine(host); err != nil {
				a.err = err.Error()
				return
			}
			sharedHost := false
			for _, other := range a.projectList {
				if other.ID != id && other.Remote == p.Remote {
					sharedHost = true
				}
			}
			if !sharedHost {
				a.closeRemote(p.Remote)
			}
			if err := a.daemonCallNow(protocol.MethodProjectsSetRemote, map[string]any{"id": id, "remote": host}, nil); err != nil {
				a.err = err.Error()
				return
			}
		}
		if pathChanged {
			if err := a.daemonCallNow(protocol.MethodProjectsRelocate, map[string]any{"id": id, "path": path}, nil); err != nil {
				a.err = err.Error()
				return
			}
		}
		if shareChanged {
			if err := a.daemonCallNow(protocol.MethodProjectsSetSharing, map[string]any{"id": id, "shared": shared, "mirror": mirror}, nil); err != nil {
				a.err = err.Error()
				return
			}
		}
		if gitReposChanged {
			if err := a.daemonCallNow(protocol.MethodProjectsSetGitRepos, map[string]any{"id": id, "git_repos": gitRepos}, nil); err != nil {
				a.err = err.Error()
				return
			}
			delete(a.panels, id)
		}
		a.reload()
		np, ok := a.project(id)
		if !ok || np.Remote == "" {
			return
		}
		if a.activeProject == id {
			if hostChanged || pathChanged || gitReposChanged {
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
		// Unmounting can spend seconds in ssh cleanup and wait on an in-flight
		// mount, so never do it on the render thread. mountProjectVFS tears down
		// any stale mount under the same per-project lock before mounting.
		if np.Shared && a.remoteBackendFor(np.Remote) != nil {
			go a.mountProjectVFS(np)
		} else if hostChanged || pathChanged || shareChanged {
			go a.unmountProjectVFS(id)
		}
	})
	return true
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
		go a.unmountProjectVFS(id)
		for _, tab := range a.runs.List() {
			if tab.ProjectID == id {
				a.closeTab(tab.ID)
			}
		}
		if err := a.daemonCallNow(protocol.MethodProjectsRemove, map[string]any{"id": id}, nil); err != nil {
			a.err = err.Error()
			return
		}
		delete(a.expanded, id)
		delete(a.sessions, id)
		a.reload()
		if _, ok := a.project(a.activeProject); !ok {
			a.activeProject = ""
			a.reconcileActiveProject()
		}
	})
}

// revealProject shows the directory in the file manager.
func (a *App) revealProject(project projects.Project) {
	if project.Remote != "" || project.Path == "" {
		return
	}
	mygo.Shell.ShowItemInFolder(project.Path)
}

// revealSharedFolder opens the local shared mirror folder in Finder.
func (a *App) revealSharedFolder(project projects.Project) {
	path := project.LocalMirror
	if path == "" {
		path = a.uniqueDefaultMirror(project.Name, project.ID)
	}
	mygo.Shell.ShowItemInFolder(path)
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
		if existing.Remote == "" && filepath.Clean(existing.Path) == path {
			a.focusProjectLine(existing.ID)
			return
		}
	}
	project := projects.Project{
		ID:        newProjectID(),
		Name:      a.uniqueProjectName(filepath.Base(path), ""),
		Path:      path,
		CreatedAt: time.Now().UTC(),
	}
	if err := a.addProjectRPC(project); err != nil {
		a.err = err.Error()
		return
	}
	a.reload()
	a.focusProjectLine(project.ID)
}

// addProjectRPC creates a project through the daemon.
func (a *App) addProjectRPC(project projects.Project) error {
	if err := a.registerProjectMachine(project.Remote); err != nil {
		return err
	}
	params := map[string]any{
		"id":        project.ID,
		"name":      project.Name,
		"path":      project.Path,
		"remote":    project.Remote,
		"shared":    project.Shared,
		"mirror":    project.LocalMirror,
		"git_repos": project.GitRepos,
	}
	if project.GroupPath != nil {
		params["group_path"] = *project.GroupPath
	}
	return a.daemonCallNow(protocol.MethodProjectsAdd, params, nil)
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

type localProjectsResult struct {
	Projects []projects.Project `json:"projects"`
}

// fetchProjects reads the project list from the daemon.
func (a *App) fetchProjects(ctx context.Context) ([]projects.Project, error) {
	var out localProjectsResult
	if err := a.daemonCall(ctx, protocol.MethodProjectsList, map[string]any{}, &out); err != nil {
		return nil, err
	}
	return out.Projects, nil
}

// refreshProjectsFromDaemon replaces the project list and its derived caches.
func (a *App) refreshProjectsFromDaemon() error {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	list, err := a.fetchProjects(ctx)
	if err != nil {
		return err
	}
	a.applyProjectsList(list)
	return nil
}

func (a *App) applyProjectsList(list []projects.Project) {
	sort.SliceStable(list, func(i, j int) bool {
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
	a.projectList = list
	a.remoteRoots.rebuild(list)
	if a.quota != nil {
		a.refreshQuotaCaches()
	}
}

// Only explicit project creation/host edits register a new SSH target.
// Reading historical projects or channel profiles never registers a host.
func (a *App) registerProjectMachine(host string) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil
	}
	if _, explicit := a.settingsValues[machineHostsKey]; !explicit {
		return nil
	}
	hosts := slices.Clone(settingsStringList(a.settingsValues, machineHostsKey))
	if slices.Contains(hosts, host) {
		return nil
	}
	return a.saveSetting([]string{machineHostsKey}, stringListValue(append(hosts, host)))
}
