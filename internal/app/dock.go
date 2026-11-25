package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// dockFaceNames are the face labels, read per render so a language switch reaches the picker.
func dockFaceNames() []string {
	return []string{t("工作树", "Worktrees & Subprojects"), t("项目文件", "Project Files"), t("Git 变更", "Git Changes"), t("终端", "Terminal")}
}

// dockFaceIcons are the chrome icons each face wears.
var dockFaceIcons = []string{
	"stack",
	"folder",
	"git-branch",
	"terminal",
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
	branchesOpen     bool
	branchName       string
	renameOpen       bool
	renameFrom       string
	renameDraft      string

	createOpen bool
	createDir  bool
	createIn   string
	createName string

	// fileForm is the tree entry form fileOpDialog draws: fileFormRename,
	// fileFormMove or fileFormDelete on the entry at filePath.
	fileOpen  bool
	fileForm  int
	filePath  string
	fileDir   bool
	fileDraft string

	confirm dockConfirm
	status  string
	failed  bool
	busy    bool

	branches map[string]*branchPanel

	// widthRestored marks the saved dock width as read. widthKnown marks the
	// width the split laid out as saved, widthShown the one the last frame
	// showed: a width that stops changing is written once.
	widthRestored bool
	widthKnown    bool
	widthSaved    float32
	widthShown    float32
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
	faces := dockFaceNames()
	button := ui.Button(c, "").Padding(2, 8).Height(toolButtonSize).Radius(8)
	button.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if icon := Chrome(dockFaceIcons[a.dockFace]); icon != nil {
				ui.Icon(c, icon).Size(14, 14).TextColor(p.Muted)
			}
			ui.Text(c, faces[a.dockFace]).FontSize(12).TextColor(p.Muted)
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
		})
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		for i, face := range faces {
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

// dockSplit lays the workspace and the dock out with the ui package's own
// split: the line between them belongs to the layout, so it stays on the dock's
// edge however far the pointer drags, the arrows move it once it has the focus,
// and it can be dragged or stepped like any other split in the app. The dock is
// the split's first pane laid right to left, so the width it keeps is the dock's
// own, the one the settings hold.
func (a *App) dockSplit(c *ui.Context, workspace func()) {
	a.restoreDockWidth()
	a.dockWidth = dockWidthClamp(a.resolvedDockWidth())
	// The direction goes on the row the split is built in, before the split builds
	// itself: the split reads it as it goes, and the dock, its first pane, lands
	// on the right. The split fills the row: with no width of its own it would
	// size to its content and leave the card's right hand empty.
	ui.Row(c).Direction(ui.RightToLeft).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
		ui.Split(c, &a.dockWidth, func() {
			a.dockBody(c)
		}, workspace).Grow(1).MinWidth(0)
	})
	a.saveSettledDockWidth(c)
}

// saveSettledDockWidth stores the dock's width once a drag has stopped moving
// it: the split writes every step of the drag into the width, and one write of
// the settings per drag is enough.
func (a *App) saveSettledDockWidth(c *ui.Context) {
	st := a.dockSt()
	if !st.widthKnown {
		st.widthKnown = true
		st.widthSaved = a.dockWidth
		st.widthShown = a.dockWidth
		return
	}
	if a.dockWidth == st.widthSaved {
		st.widthShown = a.dockWidth
		return
	}
	if a.dockWidth != st.widthShown {
		// Still moving: ask for another frame to look at it again.
		st.widthShown = a.dockWidth
		c.After(dockSaveDelay)
		return
	}
	st.widthSaved = a.dockWidth
	st.widthShown = a.dockWidth
	a.saveDockWidth()
}

// saveDockWidth stores the width the user dragged or stepped to.
func (a *App) saveDockWidth() {
	// ui.* stays outside the settings schema, so Patch keeps it as is.
	if err := a.saveSetting([]string{"ui", "dockWidth"}, float64(a.dockWidth)); err != nil {
		a.status = t("保存侧栏宽度失败：", "Could not save the sidebar width: ") + err.Error()
	}
}

// dockBody is the dock's content inside the shared card: its face picker and
// the face it shows, with no card of its own.
func (a *App) dockBody(c *ui.Context) {
	p := a.palette
	a.restoreDockWidth()
	ui.Column(c).Direction(ui.LeftToRight).Fill().
		Padding(0, 10, 10, 10).Gap(8).Children(func() {
		ui.Row(c).Height(topBarHeight).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			a.dockFaceButton(c)
		})
		project, ok := a.project(a.activeProject)
		if !ok {
			ui.Text(c, t("先添加一个项目。", "Add a project first.")).FontSize(12).TextColor(p.Muted).Padding(8)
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
			default:
				a.shellFace(c, project)
			}
		})
		a.dockDialogs(c)
	})
}

// The range the dock stays usable in, and the pause after which a drag counts
// as done and its width is saved.
const (
	dockMinWidth  float32 = 220
	dockMaxWidth  float32 = 560
	dockSaveDelay         = 150 * time.Millisecond
)

// restoreDockWidth applies the saved width once, when settings are first read.
func (a *App) restoreDockWidth() {
	st := a.dockSt()
	if st.widthRestored || a.settingsValues == nil {
		return
	}
	st.widthRestored = true
	a.dockWidth = dockWidthClamp(float32(settingsFloat(a.settingsValues, float64(dockWidth), "ui", "dockWidth")))
}

// resolvedDockWidth is the card's width; an App built without New still gets the default.
func (a *App) resolvedDockWidth() float32 {
	if a.dockWidth <= 0 {
		return dockWidth
	}
	return a.dockWidth
}

// dockWidthClamp holds a dragged width between the bounds the card needs.
func dockWidthClamp(width float32) float32 {
	return float32(settingsClamp(float64(width), float64(dockMinWidth), float64(dockMaxWidth)))
}

// OpenBranchesForRender opens the branch sheet, for the headless renderer.
func (a *App) OpenBranchesForRender() { a.dockSt().branchesOpen = true }

// CloseReadingForRender leaves a file or patch for the headless renderer.
func (a *App) CloseReadingForRender() { a.closeReading() }

// OpenWorkbenchForRender opens the Git workbench in the headless renderer.
func (a *App) OpenWorkbenchForRender() { a.openWorkbench() }

// CloseWorkbenchForRender closes the Git workbench in the headless renderer.
func (a *App) CloseWorkbenchForRender() { a.closeWorkbench() }

// CloseBranchesForRender closes the branch sheet again.
func (a *App) CloseBranchesForRender() { a.dockSt().branchesOpen = false }

// ShowDockFaceForRender selects a dock face, for the headless render harness.
func (a *App) ShowDockFaceForRender(face int) { a.dockFace = face }

// ExpandTreeFolderForRender opens a folder in the project tree, for the
// headless renderer. dir is the project relative folder, slash separated.
func (a *App) ExpandTreeFolderForRender(dir string) {
	if a.openDirs == nil {
		a.openDirs = map[string]bool{}
	}
	a.openDirs[dir] = true
}

// dockDialogs draws the forms the dock can ask for; Modal puts them above the
// window whichever column built them.
func (a *App) dockDialogs(c *ui.Context) {
	a.confirmDialog(c)
	a.newWorktreeDialog(c)
	a.newBranchDialog(c)
	a.renameBranchDialog(c)
	a.branchesDialog(c)
	a.fileCreateDialog(c)
	a.fileOpDialog(c)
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
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					confirm.open = false
				}
				action := confirm.action
				if action == "" {
					action = t("确认", "Confirm")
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
		st.status, st.failed = t("先处理当前的确认对话框。", "Finish the confirmation dialog first."), true
		return false
	case st.busy:
		st.status, st.failed = t("上一个操作还没完成。", "The previous operation is still running."), true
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
	if !a.dockBegin(t("正在执行…", "Working…")) {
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
				a.dockFinish(failure+t("：", ": ")+err.Error(), true)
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
	if confirm.writer == nil || confirm.token == "" || !a.dockBegin(t("正在执行…", "Working…")) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		result, err := confirm.writer.Apply(ctx, confirm.token)
		if err != nil {
			a.post(func() {
				a.dockFinish(confirm.failure+t("：", ": ")+dockPlanError(err), true)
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
		return t("确认已过期，请重新发起。", "The confirmation expired; start the action again.")
	case errors.Is(err, gitwrite.ErrTokenUnknown):
		return t("确认已失效，请重新发起。", "The confirmation is no longer valid; start the action again.")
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
	a.dockHeader(c, t("项目文件", "Project Files"), fmt.Sprintf("%d", len(data.files)))
	a.fileSearchRow(c)
	ui.Box(c).Height(1).Background(a.palette.Separator)
	ui.Scroll(c).Grow(1).Gap(0).Padding(4, dockGutter).Children(func() {
		a.fileRows(c, project, data)
	})
}

func (a *App) gitFace(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	a.gitSummaryRow(c, project, data)
	// The commit box sits above the list, as the Swift panel puts it: what you are
	// about to commit, then what changed.
	a.commitBox(c, project)
	ui.Scroll(c).Grow(1).Gap(0).Padding(4, dockGutter).Children(func() {
		if data.loading {
			ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		if len(data.changes) == 0 {
			ui.Text(c, t("工作区干净。", "Working tree clean.")).FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		for _, area := range gitAreaOrder {
			changes := changesInArea(data.changes, area)
			if len(changes) == 0 {
				continue
			}
			a.gitSectionHeader(c, project, area, changes)
			for _, change := range changes {
				a.gitChangeRow(c, project, change)
			}
		}
	})
}

// gitSummaryRow is the git face's header: the repository and how far it moved,
// then the controls, as the Swift panel heads its change list.
func (a *App) gitSummaryRow(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	added, removed := 0, 0
	for _, change := range data.changes {
		if change.Added != nil {
			added += *change.Added
		}
		if change.Removed != nil {
			removed += *change.Removed
		}
	}
	name := project.Name
	if data.root != "" {
		if base := filepath.Base(data.root); base != "" && base != "." {
			name = base
		}
	}
	ui.Row(c).Height(dockRowHeight).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, name).FontSize(11).TextColor(p.Muted).MaxLines(1).Ellipsis("…")
		if len(data.changes) > 0 {
			ui.Text(c, fmt.Sprintf("· +%d −%d", added, removed)).FontSize(10).TextColor(p.Faint)
		}
		ui.Spacer(c)
		a.iconButton(c, "panels", t("打开 Git 工作台", "Open Git Workbench"), a.openWorkbench)
		a.iconButton(c, "refresh", t("刷新", "Refresh"), func() { a.refreshPanels(project) })
	})
}

// gitAreaOrder is the order a list draws: conflicts first, untracked last.
var gitAreaOrder = []gitread.Area{gitread.Conflicted, gitread.Staged, gitread.Unstaged, gitread.UntrackedArea}

// changesInArea keeps git's own order inside one section.
func changesInArea(changes []gitread.FileChange, area gitread.Area) []gitread.FileChange {
	var rows []gitread.FileChange
	for _, change := range changes {
		if change.Area == area {
			rows = append(rows, change)
		}
	}
	return rows
}

// gitSectionHeader names one section and offers the one bulk write it allows: a
// conflict has no bulk answer, so its header carries no button.
func (a *App) gitSectionHeader(c *ui.Context, project projects.Project, area gitread.Area, changes []gitread.FileChange) {
	p := a.palette
	header := ui.Row(c).Height(26).Padding(0, 6).Gap(6).AlignItems(ui.Center)
	if header.Hovered() {
		header.Background(p.Hover)
	}
	header.Children(func() {
		ui.Text(c, gitAreaTitle(area)).FontSize(10).LetterSpacing(0.4).TextColor(p.Muted)
		ui.Text(c, fmt.Sprintf("%d", len(changes))).FontSize(10).TextColor(p.Faint)
		ui.Spacer(c)
		switch area {
		case gitread.Conflicted:
			return
		case gitread.Staged:
			if ui.Button(c, t("取消暂存全部", "Unstage All")).FontSize(10).Height(20).Clicked() {
				a.unstageAll(project)
			}
		default:
			if ui.Button(c, t("暂存全部", "Stage All")).FontSize(10).Height(20).Clicked() {
				paths := make([]string, 0, len(changes))
				for _, change := range changes {
					paths = append(paths, change.Path)
				}
				a.stagePaths(project, paths)
			}
		}
	})
}

func gitAreaTitle(area gitread.Area) string {
	switch area {
	case gitread.Conflicted:
		return t("冲突", "Conflicts")
	case gitread.Staged:
		return t("已暂存", "Staged")
	case gitread.Unstaged:
		return t("变更", "Changes")
	case gitread.UntrackedArea:
		return t("未跟踪", "Untracked")
	}
	return ""
}

func (a *App) gitChangeRow(c *ui.Context, project projects.Project, change gitread.FileChange) {
	p := a.palette
	row := ui.Row(c).Key(fmt.Sprintf("g:%d:%s", change.Area, change.Path)).Height(dockRowHeight-4).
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

// commitBox is the dock's commit form: staged changes, a message, commit.
func (a *App) commitBox(c *ui.Context, project projects.Project) {
	p := a.palette
	staged := 0
	for _, change := range a.panelsFor(project.ID).changes {
		if change.Area == gitread.Staged {
			staged++
		}
	}
	ui.Column(c).Gap(6).Padding(6, 0).MinHeight(commitBoxMinHeight).Children(func() {
		ui.Box(c).Height(1).Background(p.Separator)
		ui.TextArea(c, &a.commitDraft).Placeholder(t("提交信息", "Commit Message")).Height(76).FontSize(12)
		if a.commitStatus != "" {
			color := p.Muted
			if a.commitBusy {
				color = p.Faint
			}
			ui.Text(c, a.commitStatus).FontSize(10).TextColor(color).MaxLines(2).Ellipsis("…")
		}
		if staged == 0 {
			ui.Text(c, t("还没有暂存任何内容", "Nothing staged yet")).FontSize(10).TextColor(p.Faint)
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, "✨").FontSize(11).Label(t("用 AI 生成提交信息", "Generate Commit Message with AI")).Disabled(staged == 0).Clicked() {
				a.generateCommitMessage(project)
			}
			if ui.Button(c, t("提交", "Commit")).FontSize(11).Disabled(staged == 0).Clicked() {
				a.commitIndex(project, strings.TrimSpace(a.commitDraft))
			}
		})
	})
	if staged > 0 && c.Shortcut(ui.Cmd, ui.KeyEnter) {
		a.commitIndex(project, strings.TrimSpace(a.commitDraft))
	}
}

func (a *App) shellFace(c *ui.Context, project projects.Project) {
	p := a.palette
	a.dockHeader(c, "shell", "")
	ui.Text(c, shorten(project.Path)).FontSize(10).TextColor(p.Faint).Padding(2)
	if ui.Button(c, t("在这个目录打开 shell", "Open a Shell in This Directory")).Clicked() {
		a.openShell(project.Path)
	}
	ui.Text(c, t("shell 会在中间列开一个新标签。", "The shell opens as a new tab in the middle column.")).FontSize(10).TextColor(p.Faint).Padding(2)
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

// readingActive reports whether the window is showing the reading column: a
// file, a patch, or the blank page left after its last tab closed.
func (a *App) readingActive() bool {
	return a.readerEmpty || a.previewPath != "" || a.diff != nil || a.diffErr != "" || a.diffPending
}

// closeReading leaves the reading layout for the session column, saving and
// closing every file tab first.
func (a *App) closeReading() {
	a.closeAllReaderTabs()
	a.readerEmpty = false
	a.diffPending = false
	a.diff = nil
	a.diffErr = ""
	a.diffStage = nil
	a.diffNotice = ""
}

// readerList is the reading layout's left pane: the files while a file is open
// (or the blank page stands), what changed while a patch is.
func (a *App) readerList(c *ui.Context) {
	p := a.palette
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	data := a.panelsFor(project.ID)
	files := a.readerEmpty || a.previewPath != ""
	title, detail := t("项目文件", "Project Files"), ""
	if files {
		detail = fmt.Sprintf(t("%s · %d 个文件", "%s · %d files"), project.Name, len(data.files))
	} else {
		title = t("Git 变更", "Git Changes")
		detail = fmt.Sprintf(t("%s · %d 个变更", "%s · %d changes"), project.Name, len(data.changes))
	}
	// With the rail away the traffic lights sit over this card, so its header
	// starts past them rather than under them.
	leading := float32(12)
	if a.railCollapsed {
		leading = railToggleLeading - cardInset
	}
	ui.Row(c).Height(tabStripHeight).PaddingStart(leading).PaddingEnd(8).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(12).Bold().TextColor(p.Ink).MaxLines(1)
		ui.Text(c, detail).FontSize(10).TextColor(p.Faint).Grow(1).MaxLines(1).Ellipsis("…")
		a.iconButton(c, "refresh", t("刷新", "Refresh"), func() { a.refreshPanels(project) })
		a.iconButton(c, "chevron-left", t("退出阅读", "Close reading"), func() { a.closeReading() })
	})
	ui.Box(c).Height(1).Background(p.Separator)
	if files {
		a.fileSearchRow(c)
		ui.Box(c).Height(1).Background(p.Separator)
	}
	ui.Scroll(c).Grow(1).Gap(0).Padding(4, dockGutter).Children(func() {
		if files {
			a.fileRows(c, project, data)
			return
		}
		for _, area := range gitAreaOrder {
			changes := changesInArea(data.changes, area)
			if len(changes) == 0 {
				continue
			}
			a.gitSectionHeader(c, project, area, changes)
			for _, change := range changes {
				a.gitChangeRow(c, project, change)
			}
		}
	})
}

// fileSearchRow is the file list's filter, on top of the list itself.
func (a *App) fileSearchRow(c *ui.Context) {
	p := a.palette
	// One surface, as the Swift panel's field is: the fill is what says it is a
	// field, so it carries no border of its own. The air above and below it is the
	// same 7pt, or the box reads as sitting low.
	ui.Box(c).Height(7)
	ui.Row(c).PaddingStart(12).PaddingEnd(12).Children(func() {
		well := ui.Row(c).Height(32).PaddingStart(9).PaddingEnd(9).Gap(6).
			Radius(rowRadius).Background(p.Chip).FillWidth().AlignItems(ui.Center)
		well.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
			}
			if ui.TextInput(c, &a.fileQuery).Placeholder(t("搜索文件", "Search files")).FontSize(12).
				FillWidth().Background(p.Chip).Border(1, p.Chip).Changed() {
				if project, ok := a.project(a.activeProject); ok {
					a.runFileSearch(project, a.panelsFor(project.ID), a.fileQuery)
				}
			}
			if strings.TrimSpace(a.fileQuery) != "" {
				a.iconButton(c, "x", t("清空搜索", "Clear search"), func() {
					a.fileQuery = ""
					if project, ok := a.project(a.activeProject); ok {
						a.runFileSearch(project, a.panelsFor(project.ID), "")
					}
				})
			}
		})
	})
	ui.Box(c).Height(7)
}

// fileRows is the project's file tree, shared by the dock's face and the
// reader: folders fold to their own level, and the query keeps only the names
// that match.
func (a *App) fileRows(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	if data.loading {
		ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(6)
		return
	}
	listed := data.files
	if strings.TrimSpace(a.fileQuery) != "" {
		listed = a.fileHits
	}
	tree := ui.Column(c).Grow(1).FillWidth().Gap(0)
	tree.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(c, m, project, "", false) })
	tree.Children(func() {
		a.fileTreeRows(c, project, listed, "", 0)
	})
}

// fileTreeRowIndent is how far one level of the file tree sits from the last.
const fileTreeRowIndent = 12

// fileTreeChevronRoom is the room a folder row spends on its chevron and gap,
// so a file's icon starts under the folder icon above it instead of left of it.
const fileTreeChevronRoom float32 = 16

// fileTreeRows draws one level of the tree: its folders, then its files. Each
// folder opens into the level below it, so a tree keeps the project's shape
// instead of flattening a folder's whole subtree. prefix is the folder this
// level belongs to, slash separated, empty at the project root.
func (a *App) fileTreeRows(c *ui.Context, project projects.Project, paths []string, prefix string, depth int) {
	p := a.palette
	query := strings.TrimSpace(a.fileQuery)
	type folder struct {
		name  string
		dir   string
		paths []string
	}
	var folders []folder
	index := map[string]int{}
	var files []string
	for _, path := range paths {
		rel := path
		if prefix != "" {
			rel = strings.TrimPrefix(strings.TrimPrefix(path, prefix), "/")
		}
		name, _, nested := strings.Cut(rel, "/")
		if !nested {
			files = append(files, path)
			continue
		}
		dir := name
		if prefix != "" {
			dir = prefix + "/" + name
		}
		if at, ok := index[dir]; ok {
			folders[at].paths = append(folders[at].paths, path)
			continue
		}
		index[dir] = len(folders)
		folders = append(folders, folder{name: name, dir: dir, paths: []string{path}})
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].name < folders[j].name })
	sort.Strings(files)
	left := float32(6 + fileTreeRowIndent*depth)
	for _, entry := range folders {
		// Folders start folded, as the Swift file panel shows them; a search
		// opens the folder that holds a hit.
		opened := a.openDirs[entry.dir]
		if query != "" {
			opened = true
		}
		row := ui.Row(c).Key("d:" + entry.dir).Height(dockRowHeight - 4).
			PaddingStart(left).PaddingEnd(6).Gap(6).Radius(rowRadius).AlignItems(ui.Center)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			arrow := "chevron-right"
			if opened {
				arrow = "chevron-down"
			}
			if svg := Chrome(arrow); svg != nil {
				ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
			}
			if svg := Chrome("folder"); svg != nil {
				ui.Icon(c, svg).Size(14, 14).TextColor(p.Muted)
			}
			ui.Text(c, entry.name).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			ui.Text(c, fmt.Sprintf("%d", len(entry.paths))).FontSize(10).TextColor(p.Faint)
		})
		row.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(c, m, project, entry.dir, true) })
		if row.Clicked() {
			if a.openDirs == nil {
				a.openDirs = map[string]bool{}
			}
			a.openDirs[entry.dir] = !opened
		}
		if opened {
			a.fileTreeRows(c, project, entry.paths, entry.dir, depth+1)
		}
	}
	for _, path := range files {
		a.fileRow(c, project, path, left)
	}
}

// fileRow is one file: its icon and its name, indented to its folder.
func (a *App) fileRow(c *ui.Context, project projects.Project, path string, left float32) {
	p := a.palette
	row := ui.Row(c).Key("f:"+path).Height(dockRowHeight-4).Padding(0, 6).Gap(6).
		Radius(rowRadius).AlignItems(ui.Center).PaddingStart(left + fileTreeChevronRoom)
	switch {
	case path == a.previewPath:
		row.Background(p.Selection)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(c, m, project, path, false) })
	row.Children(func() {
		if icon := FileIcon(path, false, false, p.Dark); icon != nil {
			ui.Icon(c, icon).Size(14, 14).TextColor(p.Muted)
		}
		ui.Text(c, filepath.Base(path)).FontSize(12).TextColor(p.Ink).Grow(1).Ellipsis("…")
		if a.fileHitBody[path] {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(c, svg).Size(9, 9).TextColor(p.Faint)
			}
		}
	})
	if row.Clicked() {
		// Opening a content match lands on the line the query is on.
		a.previewFind = ""
		a.previewMatchLine = -1
		if a.fileHitBody[path] {
			a.previewFind = strings.TrimSpace(a.fileQuery)
		}
		a.openPreview(project.ID, path)
	}
}

// openFileCreate asks for the name of a file or a folder to make in dir.
func (a *App) openFileCreate(dir string, folder bool) {
	st := a.dockSt()
	st.createOpen, st.createDir, st.createIn, st.createName = true, folder, dir, ""
}

// fileCreateDialog asks for that name: the tree makes the entry when it closes.
func (a *App) fileCreateDialog(c *ui.Context) {
	st := a.dockSt()
	if !st.createOpen {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		st.createOpen = false
		return
	}
	p := a.palette
	title := t("新建文件", "New File")
	where := t("项目根目录下", "in the project root")
	if st.createDir {
		title = t("新建文件夹", "New Folder")
	}
	if st.createIn != "" {
		where = st.createIn + "/"
	}
	ui.Modal(c, &st.createOpen, func() {
		ui.Column(c).Width(360).Gap(10).Children(func() {
			ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, where).FontSize(10).TextColor(p.Faint).Ellipsis("…")
			ui.TextInput(c, &st.createName).AutoFocus().Placeholder(t("名称", "Name")).FillWidth()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.createOpen = false
				}
				name := strings.TrimSpace(st.createName)
				create := ui.PrimaryButton(c, t("创建", "Create")).Disabled(name == "")
				if create.Clicked() && name != "" {
					st.createOpen = false
					a.createEntry(project, st.createIn, name, st.createDir)
				}
			})
		})
	})
}

// createEntry makes an empty file or a folder in the project, then shows it:
// its folder opens in the tree and a new file opens in the reader.
func (a *App) createEntry(project projects.Project, dir, name string, folder bool) {
	if project.Path == "" {
		a.dockFinish(t("新建失败：项目没有目录。", "Could not create it: the project has no folder."), true)
		return
	}
	// A name belongs in the folder it was asked in: it may not walk out of it,
	// and it may not land on an entry already there.
	if strings.Contains(name, "/") || name == "." || name == ".." {
		a.dockFinish(t("新建失败：名字里不能有路径。", "Could not create it: a name cannot hold a path."), true)
		return
	}
	rel := name
	if dir != "" {
		rel = dir + "/" + name
	}
	target := filepath.Join(project.Path, filepath.FromSlash(rel))
	if _, err := os.Stat(target); err == nil {
		a.dockFinish(t("已存在：", "Already there: ")+rel, true)
		return
	}
	var err error
	if folder {
		err = os.MkdirAll(target, 0o755)
	} else if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
		err = os.WriteFile(target, nil, 0o644)
	}
	if err != nil {
		a.dockFinish(t("新建失败：", "Could not create it: ")+err.Error(), true)
		return
	}
	if a.openDirs == nil {
		a.openDirs = map[string]bool{}
	}
	if dir != "" {
		a.openDirs[dir] = true
	}
	a.refreshPanels(project)
	a.dockFinish(t("已新建 ", "Created ")+rel, false)
	if !folder {
		a.openPreview(project.ID, rel)
	}
}

// runFileSearch asks the files service for the query's matches: names first,
// then the content of what is left, as the Swift panel searches both.
func (a *App) runFileSearch(project projects.Project, data *panelData, query string) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		a.fileHits, a.fileHitBody = nil, nil
		return
	}
	a.fileHitsID++
	generation := a.fileHitsID
	paths := make([]string, len(data.files))
	copy(paths, data.files)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		matches, err := files.New().Search(ctx, project.Path, trimmed, paths)
		a.post(func() {
			if generation != a.fileHitsID {
				return
			}
			if err != nil {
				return
			}
			body := make(map[string]bool, len(matches.Content))
			for _, path := range matches.Content {
				body[path] = true
			}
			hits := make([]string, 0, len(matches.Name)+len(matches.Content))
			hits = append(hits, matches.Name...)
			hits = append(hits, matches.Content...)
			a.fileHitBody = body
			a.fileHits = hits
		})
	}()
}
