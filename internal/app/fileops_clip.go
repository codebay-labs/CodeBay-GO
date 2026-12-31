package app

import (
	"context"
	"errors"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// fileClipEntry is one copied tree entry: the in-app clipboard, separate from
// the OS clipboard so a paste knows which project it belongs to.
type fileClipEntry struct {
	projectID string
	rel       string
	isDir     bool
}

// clipboardFiles reads the OS clipboard's file list, empty when it carries none.
func clipboardFiles() []string {
	paths, _ := ui.Current().Clipboard().Data(transfer.FileList, transfer.URIList).Files()
	return paths
}

// copyEntryContent puts a file's text on the clipboard: a remote file's bytes
// ride the daemon read, so the local clipboard holds the server's content.
func (a *App) copyEntryContent(project projects.Project, rel string) {
	c := ui.Current()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if project.Remote != "" {
			if _, err := a.ensureRemoteBackend(project.Remote); err != nil {
				a.post(func() { a.dockFinish(t("复制失败：", "Could not copy it: ")+err.Error(), true) })
				return
			}
		}
		text, err := a.filesForProject(project).Read(ctx, project.Path, rel)
		a.post(func() {
			if err != nil {
				a.dockFinish(t("复制失败：", "Could not copy it: ")+err.Error(), true)
				return
			}
			if text.Binary {
				a.dockFinish(t("二进制文件没有可复制的文本。", "A binary file has no text to copy."), true)
				return
			}
			c.WriteClipboard(text.Text)
			msg := t("内容已复制。", "The content is on the clipboard.")
			if text.Truncated {
				msg += t("（超过 4MB，已截断）", " (truncated past 4MB)")
			}
			a.dockFinish(msg, false)
		})
	}()
}

// copyEntryFile puts the file itself on the OS clipboard, so Finder and other
// apps can paste it. A remote file is downloaded to staging first: the OS
// clipboard needs a real local path.
func (a *App) copyEntryFile(project projects.Project, rel string) {
	a.status = t("正在准备文件副本…", "Preparing the file copy…")
	isRemote := project.Remote != ""
	var taskID string
	var ctx context.Context
	var cancel context.CancelFunc
	if isRemote {
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Minute)
		taskID = a.startBgTask(t("传输远程文件", "Transfer remote file"), filepath.Base(rel), 0, cancel, withBgTaskQuietDone())
		a.notifyProgressToast("remote-transfer", t("正在传输远程文件…", "Transferring remote file…"), filepath.Base(rel))
	}
	go func() {
		local := filepath.Join(project.Path, filepath.FromSlash(rel))
		if isRemote {
			defer cancel()
			var err error
			local, err = a.fetchRemoteToStaging(ctx, project, rel)
			if err != nil {
				status := bgTaskFailed
				summary, errText := "", err.Error()
				if ctx.Err() == context.Canceled {
					status = bgTaskCanceled
					summary, errText = t("已取消。", "Canceled."), ""
				}
				a.finishBgTask(taskID, status, summary, errText)
				a.post(func() {
					a.dockFinish(t("复制失败：", "Could not copy it: ")+err.Error(), true)
					a.notifyToast(ui.Toast{ID: "remote-transfer", Title: t("复制远程文件失败", "Could not copy remote file"), Description: err.Error(), Type: "error", Timeout: 6 * time.Second})
				})
				return
			}
		}
		if isRemote {
			done := make(chan error, 1)
			a.post(func() {
				data, err := transfer.FileData(local)
				if err == nil {
					ui.Current().Clipboard().SetData(data)
				}
				done <- err
			})
			fileErr := <-done
			status := bgTaskDone
			summary, errText := "", ""
			if ctx.Err() == context.Canceled {
				status = bgTaskCanceled
				summary = t("已取消。", "Canceled.")
			} else if fileErr != nil {
				status = bgTaskFailed
				errText = fileErr.Error()
			}
			a.finishBgTask(taskID, status, summary, errText)
			a.post(func() {
				if fileErr != nil {
					a.dockFinish(t("复制失败：", "Could not copy it: ")+fileErr.Error(), true)
					a.notifyToast(ui.Toast{ID: "remote-transfer", Title: t("复制远程文件失败", "Could not copy remote file"), Description: fileErr.Error(), Type: "error", Timeout: 6 * time.Second})
					return
				}
				msg := t("文件已复制，可粘贴到访达等应用。", "The file is on the clipboard; paste it in Finder or another app.")
				a.dockFinish(msg, false)
				a.notifyToast(ui.Toast{ID: "remote-transfer", Title: msg, Type: "success", Timeout: 3 * time.Second})
			})
			return
		}
		a.post(func() {
			data, err := transfer.FileData(local)
			if err == nil {
				ui.Current().Clipboard().SetData(data)
			}
			if err != nil {
				a.dockFinish(t("复制失败：", "Could not copy it: ")+err.Error(), true)
				return
			}
			msg := t("文件已复制，可粘贴到访达等应用。", "The file is on the clipboard; paste it in Finder or another app.")
			a.dockFinish(msg, false)
		})
	}()
}

// downloadEntry saves one file to a place the user picks. Always pass an
// absolute DefaultPath and nil Parent so macOS presents a modal save panel
// instead of hanging SavePanelService on a relative "." directory URL.
func (a *App) downloadEntry(project projects.Project, rel string) {
	a.status = t("正在下载…", "Downloading…")
	go func() {
		saved, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:             t("另存为", "Save As"),
			DefaultPath:       defaultSavePath(filepath.Base(rel)),
			ButtonLabel:       t("保存", "Save"),
			CreateDirectories: true,
		})
		if err != nil || saved == "" {
			if err != nil {
				a.post(func() { a.dockFinish(t("下载失败：", "Could not download it: ")+err.Error(), true) })
			}
			return
		}
		if project.Remote == "" {
			local := filepath.Join(project.Path, filepath.FromSlash(rel))
			err = a.copyLocalFile(context.Background(), local, saved)
			a.post(func() {
				if err != nil {
					a.dockFinish(t("下载失败：", "Could not download it: ")+err.Error(), true)
					return
				}
				a.dockFinish(t("已保存到 ", "Saved to ")+saved, false)
			})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		var taskID string
		started := make(chan struct{})
		a.post(func() {
			a.notifyProgressToast("remote-transfer", t("正在下载远程文件…", "Downloading remote file…"), filepath.Base(rel))
			taskID = a.startBgTask(t("下载远程文件", "Download remote file"), filepath.Base(rel), 0, cancel, withBgTaskQuietDone())
			close(started)
		})
		<-started
		err = a.scpFetchFile(ctx, project.Remote, path.Join(strings.TrimRight(project.Path, "/"), rel), saved)
		status := bgTaskDone
		summary, errText := "", ""
		switch {
		case ctx.Err() == context.Canceled:
			status = bgTaskCanceled
			summary = t("已取消下载。", "Download canceled.")
		case err != nil:
			status = bgTaskFailed
			errText = err.Error()
		}
		a.finishBgTask(taskID, status, summary, errText)
		a.post(func() {
			if err != nil {
				a.dockFinish(t("下载失败：", "Could not download it: ")+err.Error(), true)
				a.notifyToast(ui.Toast{ID: "remote-transfer", Title: t("下载失败", "Download failed"), Description: err.Error(), Type: "error", Timeout: 6 * time.Second})
				return
			}
			a.dockFinish(t("已保存到 ", "Saved to ")+saved, false)
			a.notifyToast(ui.Toast{ID: "remote-transfer", Title: t("已保存到 ", "Saved to ") + filepath.Base(saved), Type: "success", Timeout: 3 * time.Second})
		})
	}()
}

func (a *App) copyLocalFile(ctx context.Context, src, dst string) error {
	return a.daemonCall(ctx, protocol.MethodFilesCopyLocal, map[string]string{"from": src, "to": dst}, nil)
}

// openEntryExternal hands one file to the OS default app; a remote file is
// downloaded to staging first so the app opens real bytes.
func (a *App) openEntryExternal(project projects.Project, rel string) {
	isRemote := project.Remote != ""
	var taskID string
	var ctx context.Context
	var cancel context.CancelFunc
	if isRemote {
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Minute)
		taskID = a.startBgTask(t("拉取远程文件", "Fetch remote file"), filepath.Base(rel), 0, cancel, withBgTaskQuietDone())
		a.notifyProgressToast("remote-transfer", t("正在拉取远程文件…", "Fetching remote file…"), filepath.Base(rel))
	}
	go func() {
		local := filepath.Join(project.Path, filepath.FromSlash(rel))
		if isRemote {
			defer cancel()
			var err error
			local, err = a.fetchRemoteToStaging(ctx, project, rel)
			if err != nil {
				status := bgTaskFailed
				summary, errText := "", err.Error()
				if ctx.Err() == context.Canceled {
					status = bgTaskCanceled
					summary, errText = t("已取消。", "Canceled."), ""
				}
				a.finishBgTask(taskID, status, summary, errText)
				a.post(func() {
					a.dockFinish(t("打开失败：", "Could not open it: ")+err.Error(), true)
					a.notifyToast(ui.Toast{ID: "remote-transfer", Title: t("打开失败", "Could not open"), Description: err.Error(), Type: "error", Timeout: 6 * time.Second})
				})
				return
			}
		}
		if err := exec.Command("open", local).Start(); err != nil {
			if isRemote {
				status := bgTaskFailed
				summary, errText := "", err.Error()
				if ctx.Err() == context.Canceled {
					status = bgTaskCanceled
					summary, errText = t("已取消。", "Canceled."), ""
				}
				a.finishBgTask(taskID, status, summary, errText)
			}
			a.post(func() {
				a.dockFinish(t("打开失败：", "Could not open it: ")+err.Error(), true)
				if isRemote {
					a.notifyToast(ui.Toast{ID: "remote-transfer", Title: t("打开失败", "Could not open"), Description: err.Error(), Type: "error", Timeout: 6 * time.Second})
				}
			})
			return
		}
		if isRemote {
			status := bgTaskDone
			summary, errText := "", ""
			if ctx.Err() == context.Canceled {
				status = bgTaskCanceled
				summary = t("已取消。", "Canceled.")
			}
			a.finishBgTask(taskID, status, summary, errText)
			a.post(func() { a.dismissToast("remote-transfer") })
		}
	}()
}

// pasteEntry copies the in-app clipboard's entry into dir, keeping its name
// when free and numbering copies after the first.
func (a *App) pasteEntry(project projects.Project, dir string) {
	clip := a.fileClip
	if clip == nil || clip.projectID != project.ID {
		return
	}
	if clip.isDir && (dir == clip.rel || strings.HasPrefix(dir, clip.rel+"/")) {
		a.dockFinish(t("粘贴失败：不能粘进它自己。", "Could not paste it: a folder cannot hold itself."), true)
		return
	}
	pasted := ""
	a.fileOp(project, t("粘贴失败：", "Could not paste it: "), "", func(ctx context.Context, svc fileService) error {
		base := path.Base(clip.rel)
		names := []string{base}
		for n := 1; n <= 100; n++ {
			names = append(names, copyName(base, clip.isDir, n))
		}
		for _, name := range names {
			to := name
			if dir != "" {
				to = dir + "/" + name
			}
			if _, err := svc.Stat(ctx, project.Path, to); errors.Is(err, files.ErrNotFound) {
				if err := svc.Copy(ctx, project.Path, clip.rel, to); err != nil {
					return err
				}
				pasted = to
				return nil
			}
		}
		return errors.New(t("名字已经被占用。", "no free name."))
	}, func() {
		if dir != "" {
			if a.openDirs == nil {
				a.openDirs = map[string]bool{}
			}
			a.openDirs[dir] = true
		}
		a.dockFinish(t("已粘贴 ", "Pasted ")+pasted, false)
	})
}

// pasteOSFiles copies files the OS clipboard carries into dir: locally on disk,
// or uploaded to the server so a remote project holds them too.
func (a *App) pasteOSFiles(project projects.Project, dir string, paths []string) {
	a.fileOp(project, t("粘贴失败：", "Could not paste it: "), t("已粘贴到 ", "Pasted into ")+dirOrRoot(dir), func(ctx context.Context, svc fileService) error {
		for _, src := range paths {
			info, err := a.localInfo(src)
			if err != nil {
				return err
			}
			if project.Remote != "" && info.Dir {
				return errors.New(t("远程项目暂不支持粘贴文件夹。", "Pasting folders into a remote project is not supported yet."))
			}
			base := filepath.Base(src)
			names := []string{base}
			for n := 1; n <= 100; n++ {
				names = append(names, copyName(base, info.Dir, n))
			}
			to := ""
			for _, name := range names {
				candidate := name
				if dir != "" {
					candidate = dir + "/" + name
				}
				if _, err := svc.Stat(ctx, project.Path, candidate); errors.Is(err, files.ErrNotFound) {
					to = candidate
					break
				}
			}
			if to == "" {
				return errors.New(t("名字已经被占用。", "no free name."))
			}
			if project.Remote != "" {
				if err := svc.Mkdir(ctx, project.Path, dir); err != nil {
					return err
				}
				if err := a.scpRemoteFile(ctx, project.Remote, src, path.Join(strings.TrimRight(project.Path, "/"), to)); err != nil {
					return err
				}
				continue
			}
			target := filepath.Join(project.Path, filepath.FromSlash(to))
			if err := a.copyLocalFile(ctx, src, target); err != nil {
				return err
			}
		}
		return nil
	}, func() {
		if dir != "" {
			if a.openDirs == nil {
				a.openDirs = map[string]bool{}
			}
			a.openDirs[dir] = true
		}
	})
}

// dirOrRoot names a paste target for the footer: the root reads as "/".
func dirOrRoot(dir string) string {
	if dir == "" {
		return "/"
	}
	return dir
}

// openExternalAvailable reports whether this OS can hand a file to its default
// app: the menu offers it only where "open" exists.
func openExternalAvailable() bool { return runtime.GOOS == "darwin" }

// remoteStagingPath is where a downloaded remote file lands locally: a
// per-project mirror of the remote relative path.
func (a *App) remoteStagingPath(p projects.Project, rel string) string {
	return filepath.Join(paths.DataDir(), "remote-files", p.ID, filepath.FromSlash(rel))
}

// fetchRemoteToStaging copies one remote file down beside the app's data, so
// the clipboard, an external app or a save dialog can hold a real local file.
func (a *App) fetchRemoteToStaging(ctx context.Context, p projects.Project, rel string) (string, error) {
	local := a.remoteStagingPath(p, rel)
	remote := path.Join(strings.TrimRight(p.Path, "/"), rel)
	if err := a.scpFetchFile(ctx, p.Remote, remote, local); err != nil {
		return "", err
	}
	return local, nil
}
