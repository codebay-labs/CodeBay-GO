package app

import (
	"fmt"
	"path/filepath"
	"sort"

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
func (a *App) filePickDialog(c *ui.Context) {
	st := a.pickSt()
	if !st.open {
		return
	}
	p := a.palette
	ui.Modal(c, &st.open, func() {
		ui.Column(c).Width(420).Height(520).Gap(10).Children(func() {
			ui.Text(c, t("选择远程文件", "Pick remote files")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, st.project.Path).FontSize(10).TextColor(p.Faint).Ellipsis("…")
			data := a.panelsFor(st.project.ID)
			if data.err != "" {
				ui.Text(c, data.err).FontSize(11).TextColor(p.Faint).Padding(6)
			}
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				a.ensurePanels(st.project)
				a.fileRows(c, st.project, data)
			})
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.open = false
				}
				n := 0
				for _, on := range st.chosen {
					if on {
						n++
					}
				}
				add := ui.PrimaryButton(c, fmt.Sprintf(t("附加 %d 个文件", "Add %d files"), n)).Disabled(n == 0)
				if add.Clicked() && n > 0 {
					a.filePickAdd()
				}
			})
		})
	})
}
