package app

import (
	"fmt"
	"path/filepath"
	"sort"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// filePickState is the remote file picker: the native dialog only sees this
// Mac, whose files a remote agent cannot read, so a remote project browses its
// own tree over the bridge and confirms a choice of several files.
type filePickState struct {
	open    bool
	project projects.Project
	chosen  map[string]bool
	add     func(paths []string)
}

func (a *App) pickSt() *filePickState {
	if a.pick == nil {
		a.pick = &filePickState{}
	}
	return a.pick
}

// openFilePick browses the project's own tree; add receives absolute paths on
// the host that owns them.
func (a *App) openFilePick(project projects.Project, add func(paths []string)) {
	st := a.pickSt()
	st.open, st.project, st.add = true, project, add
	st.chosen = map[string]bool{}
	a.ensurePanels(project)
}

// attachmentPath makes a tree path absolute on the host that owns it.
func (a *App) attachmentPath(projectID, path string) string {
	if project, ok := a.project(projectID); ok {
		return filepath.Join(project.Path, path)
	}
	return path
}

// filePickAdd hands the checked files to the composer and closes the picker.
func (a *App) filePickAdd() {
	st := a.pickSt()
	paths := make([]string, 0, len(st.chosen))
	for path, on := range st.chosen {
		if on {
			paths = append(paths, a.attachmentPath(st.project.ID, path))
		}
	}
	sort.Strings(paths)
	st.open = false
	st.chosen = map[string]bool{}
	if len(paths) > 0 {
		st.add(paths)
	}
}

// filePickDialog is the picker itself: the same tree the explorer draws, with
// file rows checking instead of opening, and a confirm under it.
func (a *App) filePickDialog() {
	type pickKey struct {
		open   bool
		path   string
		chosen int
		err    string
	}
	watchUI(func() pickKey {
		st := a.pickSt()
		n := 0
		for _, on := range st.chosen {
			if on {
				n++
			}
		}
		return pickKey{st.open, st.project.Path, n, a.panelsFor(st.project.ID).errorDetail()}
	}, func(pickKey) { a.filePickDialogBody() })
}

func (a *App) filePickDialogBody() {
	st := a.pickSt()
	if !st.open {
		return
	}
	p := a.palette
	modalUI(&st.open, func() {
		ui.Column().Style(s.Width(dialogWidth(420, dialogInsets)), s.Height(dialogHeight(520, dialogInsets)), s.Gap(10)).Children(func() {
			a.desktopDialogHeader(t("选择远程文件", "Pick remote files"), t("关闭", "Close"), func() { st.open = false })
			ui.Text(st.project.Path).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Ellipsis("…"))
			data := a.panelsFor(st.project.ID)
			if data.err != "" {
				ui.Text(data.errorSummary()).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.Padding(6)).Tooltip(data.errorDetail())
			}
			ui.ScrollView().TrackScroll(a.scrollState("filepick-list:"+st.project.ID)).Style(s.Grow(1), s.MinHeight(0), panelCardStyle(p), s.Padding(4, 6)).Children(func() {
				a.ensurePanels(st.project)
				a.fileRows(st.project, data)
			})
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					st.open = false
				})
				n := 0
				for _, on := range st.chosen {
					if on {
						n++
					}
				}
				add := dialogPrimaryButton(fmt.Sprintf(t("附加 %d 个文件", "Add %d files"), n)).Disabled(n == 0)
				add.OnClick(func() {
					if n > 0 {
						a.filePickAdd()
					}
				})
			})
		})
	})
}
