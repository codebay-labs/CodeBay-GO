package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

var dockFaces = []string{"树", "文件", "Git", "shell", "分支"}

// dockFaceIcons are the chrome icons each face wears.
var dockFaceIcons = []string{
	"stack",
	"folder",
	"git-branch",
	"terminal",
	"git-branch",
}

// dockUI is the dock's own state: its forms, its last message and the branch
// table the fifth face lists.
type dockUI struct {
	worktreeOpen     bool
	worktreeTreeOpen bool
	worktreeGroups   map[string]bool
	worktreeName     string
	worktreeBranch   string
	branchOpen       bool
	branchName       string
	renameOpen       bool
	renameFrom       string
	renameDraft      string

	confirm dockConfirm
	status  string
	failed  bool
	busy    bool

	branches map[string]*branchPanel
}

// dockConfirm is a plan waiting for its second yes: what it would do, the
// token that applies it, and the writer holding that token.
type dockConfirm struct {
	open    bool
	title   string
	action  string
	details []string
	warning string
	token   string
	writer  *gitwrite.Writer
	project projects.Project
	done    string
	failure string
	after   func()
}

// dockFaceButton is the card's face picker: the face it shows, with a menu of
// the others, as the original dock's top bar does.
func (a *App) dockFaceButton(c *ui.Context) {
	p := a.palette
	button := ui.Button(c, "").Padding(2, 8).Height(toolButtonSize).Radius(8)
	button.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if icon := Chrome(dockFaceIcons[a.dockFace]); icon != nil {
				ui.Icon(c, icon).Size(14, 14).TextColor(p.Muted)
			}
			ui.Text(c, dockFaces[a.dockFace]).FontSize(12).TextColor(p.Muted)
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
		})
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		for i, face := range dockFaces {
			if m.Item(face).Checked(i == a.dockFace).Chosen() {
				a.dockFace = i
			}
		}
	})
}

// dockSt returns the dock state, creating it on first use.
func (a *App) dockSt() *dockUI {
	if st, ok := a.dockState.(*dockUI); ok {
		return st
	}
	st := &dockUI{branches: map[string]*branchPanel{}, worktreeTreeOpen: true}
	a.dockState = st
	return st
}

// dockView is the right column: a face switcher and the face it shows.
func (a *App) dockView(c *ui.Context) {
	p := a.palette
	a.card(ui.Column(c), p.Surface).Width(dockWidth).Shrink(0).
		Padding(0, 10, 10, 10).Gap(8).Children(func() {
		ui.Row(c).Height(topBarHeight).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			a.dockFaceButton(c)
		})
		project, ok := a.project(a.activeProject)
		if !ok {
			ui.Text(c, "先添加一个项目。").FontSize(12).TextColor(p.Muted).Padding(8)
			a.dockDialogs(c)
			return
		}
		a.ensurePanels(project)
		data := a.panelsFor(project.ID)
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
			switch a.dockFace {
			case 0:
				a.worktreesFace(c, project, data)
			case 1:
				a.filesFace(c, project, data)
			case 2:
				a.gitFace(c, project, data)
			case 4:
				a.branchesFace(c, project, data)
			default:
				a.shellFace(c, project)
			}
		})
		a.dockDialogs(c)
	})
}

// ShowDockFaceForRender selects a dock face, for the headless render harness.
func (a *App) ShowDockFaceForRender(face int) { a.dockFace = face }

// dockDialogs draws the forms the dock can ask for; Modal puts them above the
// window whichever column built them.
func (a *App) dockDialogs(c *ui.Context) {
	a.confirmDialog(c)
	a.newWorktreeDialog(c)
	a.newBranchDialog(c)
	a.renameBranchDialog(c)
}

// confirmDialog is the reusable second stage of every destructive action: what
// the plan found, then one button that spends it.
func (a *App) confirmDialog(c *ui.Context) {
	st := a.dockSt()
	confirm := &st.confirm
	if !confirm.open {
		return
	}
	p := a.palette
	ui.Modal(c, &confirm.open, func() {
		ui.Column(c).Width(400).Gap(10).Children(func() {
			ui.Text(c, confirm.title).FontSize(15).Bold().TextColor(p.Ink)
			ui.Column(c).Gap(2).Children(func() {
				for _, line := range confirm.details {
					ui.Text(c, line).FontSize(11).TextColor(p.Muted).MaxLines(2)
				}
			})
			if confirm.warning != "" {
				ui.Text(c, confirm.warning).FontSize(11).TextColor(p.Amber).MaxLines(3)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "取消").Clicked() {
					confirm.open = false
				}
				action := confirm.action
				if action == "" {
					action = "确认"
				}
				if ui.Button(c, action).Background(p.Red).TextColor(hex(0xFFFFFF)).Clicked() {
					a.applyDockConfirm()
				}
			})
		})
	})
	if !st.confirm.open {
		st.confirm = dockConfirm{}
	}
}

// dockBegin marks one write running and refuses a second; false when it refused.
func (a *App) dockBegin(text string) bool {
	st := a.dockSt()
	switch {
	case st.confirm.open:
		st.status, st.failed = "先处理当前的确认对话框。", true
		return false
	case st.busy:
		st.status, st.failed = "上一个操作还没完成。", true
		return false
	}
	st.busy, st.status, st.failed = true, text, false
	return true
}

// dockFinish ends a write with what it did or refused. a.status carries the
// same words to the composer's footer.
func (a *App) dockFinish(text string, failed bool) {
	st := a.dockSt()
	st.busy, st.status, st.failed = false, text, failed
	a.status = text
}

// dockWrite runs one git write off the main thread, then refreshes the dock.
// ponytail: one 3-minute budget for every write; split it if a non-fetch write
// must fail faster.
func (a *App) dockWrite(failure, success string, project projects.Project,
	run func(context.Context, *gitwrite.Writer) error, after func()) {
	if !a.dockBegin("正在执行…") {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		writer, err := gitwrite.New()
		if err == nil {
			err = run(ctx, writer)
		}
		if err != nil {
			a.post(func() {
				a.dockFinish(failure+"："+err.Error(), true)
				a.refreshDock(project)
			})
			return
		}
		a.post(func() {
			a.dockFinish(success, false)
			if after != nil {
				after()
			}
			a.refreshDock(project)
		})
	}()
}

// applyDockConfirm spends the confirmed plan off the main thread.
func (a *App) applyDockConfirm() {
	st := a.dockSt()
	confirm := st.confirm
	st.confirm = dockConfirm{}
	if confirm.writer == nil || confirm.token == "" || !a.dockBegin("正在执行…") {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		result, err := confirm.writer.Apply(ctx, confirm.token)
		if err != nil {
			a.post(func() {
				a.dockFinish(confirm.failure+"："+dockPlanError(err), true)
				a.refreshDock(confirm.project)
			})
			return
		}
		done := confirm.done
		if detail := strings.TrimSpace(result.Detail); detail != "" {
			done += " " + detail
		}
		a.post(func() {
			a.dockFinish(done, false)
			if confirm.after != nil {
				confirm.after()
			}
			a.refreshDock(confirm.project)
		})
	}()
}

// dockPlanError names the one failure a fresh confirmation fixes.
func dockPlanError(err error) string {
	switch {
	case errors.Is(err, gitwrite.ErrTokenExpired):
		return "确认已过期，请重新发起。"
	case errors.Is(err, gitwrite.ErrTokenUnknown):
		return "确认已失效，请重新发起。"
	}
	return err.Error()
}

// refreshDock re-reads the git facts and drops the branch cache after a write.
func (a *App) refreshDock(project projects.Project) {
	a.refreshPanels(project)
	if st, ok := a.dockState.(*dockUI); ok {
		delete(st.branches, project.ID)
	}
}

// dockStatusLine is the dock's last word: a failure in red, a result faint.
func (a *App) dockStatusLine(c *ui.Context) {
	st := a.dockSt()
	if st.status == "" {
		return
	}
	color := a.palette.Muted
	if st.failed {
		color = a.palette.Red
	}
	ui.Text(c, st.status).FontSize(10).TextColor(color).MaxLines(2).Ellipsis("…")
}

func (a *App) dockHeader(c *ui.Context, title, detail string) {
	p := a.palette
	ui.Row(c).Height(dockRowHeight).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, title).FontSize(11).Bold().TextColor(p.Ink).Grow(1)
		if detail != "" {
			ui.Text(c, detail).FontSize(10).TextColor(p.Faint).Ellipsis("…")
		}
	})
}

func (a *App) filesFace(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	a.dockHeader(c, "项目文件", fmt.Sprintf("%d", len(data.files)))
	ui.Scroll(c).Grow(1).Gap(0).Children(func() {
		if data.loading {
			ui.Text(c, "读取中…").FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		limit := len(data.files)
		if limit > 400 {
			limit = 400
		}
		for _, path := range data.files[:limit] {
			row := ui.Row(c).Key("f:"+path).Height(dockRowHeight-4).Padding(0, 6).Gap(6).
				Radius(rowRadius).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				if icon := FileIcon(path, false, false, p.Dark); icon != nil {
					ui.Icon(c, icon).Size(14, 14).TextColor(p.Muted)
				}
				ui.Text(c, filepath.Base(path)).FontSize(12).TextColor(p.Ink).Grow(1).Ellipsis("…")
				if dir := filepath.Dir(path); dir != "." {
					ui.Text(c, dir).FontSize(10).TextColor(p.Faint).MaxWidth(96).Ellipsis("…")
				}
			})
			if row.Clicked() {
				a.openPreview(project.ID, path)
			}
		}
	})
}

func (a *App) gitFace(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	a.dockHeader(c, "Git 变更", fmt.Sprintf("%d 个", len(data.changes)))
	ui.Scroll(c).Grow(1).Gap(0).Children(func() {
		if data.loading {
			ui.Text(c, "读取中…").FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		if len(data.changes) == 0 {
			ui.Text(c, "工作区干净。").FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		for i, rawChange := range data.changes {
			change := rawChange
			row := ui.Row(c).Key(fmt.Sprintf("g:%d", i)).Height(dockRowHeight-4).
				Padding(0, 6).Gap(6).Radius(rowRadius).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Text(c, markOf(change)).FontSize(10).Bold().TextColor(colorOf(p, change)).
					Width(12).TextAlign(ui.Center)
				ui.Text(c, filepath.Base(change.Path)).FontSize(12).TextColor(p.Ink).
					Grow(1).Ellipsis("…")
				if change.Added != nil || change.Removed != nil {
					ui.Text(c, counts(change)).FontSize(10).TextColor(p.Faint)
				}
			})
			row.ContextMenu(func(m *ui.Menu) { a.gitRowMenu(m, project, change) })
			if row.Clicked() {
				a.openDiff(project, change)
			}
		}
	})
	a.commitBox(c, project)
}

// commitBox is the dock's commit form: staged changes, a message, commit.
func (a *App) commitBox(c *ui.Context, project projects.Project) {
	p := a.palette
	ui.Column(c).Gap(6).Padding(6, 0).Children(func() {
		ui.Box(c).Height(1).Background(p.Separator)
		ui.TextArea(c, &a.commitDraft).Placeholder("提交信息").Height(56).FontSize(12)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if a.commitBusy {
				ui.Text(c, a.commitStatus).FontSize(10).TextColor(p.Faint).Grow(1)
			} else {
				ui.Text(c, a.commitStatus).FontSize(10).TextColor(p.Muted).Grow(1).MaxLines(2).Ellipsis("…")
			}
			if ui.Button(c, "暂存全部").FontSize(11).Clicked() {
				a.stageAll(project)
			}
			if ui.Button(c, "✨").FontSize(11).Label("用 AI 生成提交信息").Clicked() {
				a.generateCommitMessage(project)
			}
			if ui.PrimaryButton(c, "提交").FontSize(11).Clicked() {
				a.commitIndex(project, strings.TrimSpace(a.commitDraft))
			}
		})
	})
}

func (a *App) shellFace(c *ui.Context, project projects.Project) {
	p := a.palette
	a.dockHeader(c, "shell", "")
	ui.Text(c, shorten(project.Path)).FontSize(10).TextColor(p.Faint).Padding(2)
	if ui.Button(c, "在这个目录打开 shell").Clicked() {
		a.openShell(project.Path)
	}
	ui.Text(c, "shell 会在中间列开一个新标签。").FontSize(10).TextColor(p.Faint).Padding(2)
}

func branchOf(data *panelData) string {
	if data == nil || data.branch == "" {
		return ""
	}
	return "⎇ " + data.branch
}

func shorten(path string) string {
	home := homeDir()
	if strings.HasPrefix(path, home) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

func markOf(change gitread.FileChange) string {
	switch change.Kind {
	case gitread.Added:
		return "A"
	case gitread.Deleted:
		return "D"
	case gitread.Renamed:
		return "R"
	case gitread.Untracked:
		return "?"
	case gitread.Unmerged:
		return "!"
	}
	return "M"
}

func colorOf(p Palette, change gitread.FileChange) ui.Color {
	switch change.Kind {
	case gitread.Added, gitread.Untracked:
		return p.Green
	case gitread.Deleted:
		return p.Red
	case gitread.Unmerged:
		return p.Red
	}
	return p.Amber
}

func counts(change gitread.FileChange) string {
	added, removed := 0, 0
	if change.Added != nil {
		added = *change.Added
	}
	if change.Removed != nil {
		removed = *change.Removed
	}
	return fmt.Sprintf("+%d −%d", added, removed)
}
