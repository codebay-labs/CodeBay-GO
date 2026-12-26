package app

import (
	"context"
	"errors"
	"io"
	"os"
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		local := filepath.Join(project.Path, filepath.FromSlash(rel))
		if project.Remote != "" {
			var err error
			local, err = a.fetchRemoteToStaging(ctx, project, rel)
			if err != nil {
				a.post(func() { a.dockFinish(t("复制失败：", "Could not copy it: ")+err.Error(), true) })
				return
			}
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
			a.dockFinish(t("文件已复制，可粘贴到访达等应用。", "The file is on the clipboard; paste it in Finder or another app."), false)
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
			err = copyLocalFile(local, saved)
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
		err = scpFetchFile(ctx, project.Remote, filepath.Join(project.Path, filepath.FromSlash(rel)), saved)
		a.post(func() {
			if err != nil {
				a.dockFinish(t("下载失败：", "Could not download it: ")+err.Error(), true)
				return
			}
			a.dockFinish(t("已保存到 ", "Saved to ")+saved, false)
		})
	}()
}

func copyLocalFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// openEntryExternal hands one file to the OS default app; a remote file is
// downloaded to staging first so the app opens real bytes.
func (a *App) openEntryExternal(project projects.Project, rel string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		local := filepath.Join(project.Path, filepath.FromSlash(rel))
		if project.Remote != "" {
			var err error
			local, err = a.fetchRemoteToStaging(ctx, project, rel)
			if err != nil {
				a.post(func() { a.dockFinish(t("打开失败：", "Could not open it: ")+err.Error(), true) })
				return
			}
		}
		if err := exec.Command("open", local).Start(); err != nil {
			a.post(func() { a.dockFinish(t("打开失败：", "Could not open it: ")+err.Error(), true) })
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
			info, err := os.Stat(src)
			if err != nil {
				return err
			}
			if project.Remote != "" && info.IsDir() {
				return errors.New(t("远程项目暂不支持粘贴文件夹。", "Pasting folders into a remote project is not supported yet."))
			}
			base := filepath.Base(src)
			names := []string{base}
			for n := 1; n <= 100; n++ {
				names = append(names, copyName(base, info.IsDir(), n))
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
				if err := scpRemoteFile(ctx, project.Remote, src, filepath.Join(project.Path, filepath.FromSlash(to))); err != nil {
					return err
				}
				continue
			}
			target := filepath.Join(project.Path, filepath.FromSlash(to))
			if info.IsDir() {
				if err := os.CopyFS(target, os.DirFS(src)); err != nil {
					return err
				}
				continue
			}
			data, err := os.ReadFile(src)
			if err != nil {
				return err
			}
			if err := os.WriteFile(target, data, info.Mode().Perm()); err != nil {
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
