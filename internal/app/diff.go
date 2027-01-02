package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// diffStageContext is what a hunk's stage button writes: the project the
// patch came from and the change whose area decides stage or unstage.
type diffStageContext struct {
	project projects.Project
	change  protocol.GitFileChange
}

// diffChainItem is one entry in an ordered multi-file diff navigation sequence.
type diffChainItem struct {
	project projects.Project
	change  protocol.GitFileChange
	commit  string
}

func (a *App) wbWorkingDiffChain() []diffChainItem {
	if a.workbench == nil {
		return nil
	}
	var chain []diffChainItem
	for _, repo := range a.workbench.repos {
		for _, area := range gitAreaOrder {
			for _, ch := range changesInArea(repo.changes, area) {
				chain = append(chain, diffChainItem{project: repo.project, change: ch})
			}
		}
	}
	return chain
}

func (a *App) diffChainActive() bool {
	if len(a.diffChain) <= 1 {
		return false
	}
	if a.frontKind() == "diff" {
		return true
	}
	return a.frontKind() == "workbench" && a.workbench != nil && a.workbench.mainView == wbViewPreviewDiff
}

// openWBPreviewDiff loads one working change into the workbench's live Preview
// Diff view (IDEA Preview Diff mode) without spawning a new global tab.
func (a *App) openWBPreviewDiff(project projects.Project, change protocol.GitFileChange) {
	if a.workbench == nil {
		a.openDiffWithChain(project, change)
		return
	}
	a.workbench.mainView = wbViewPreviewDiff
	a.front = "workbench"
	a.setWorkingDiffChain(project, change)
	a.loadWorkingPatch(project, change)
}

// openDiffWithChain opens a full-screen Diff tab in the global strip with the
// multi-repo working file chain attached for prev/next file stepping.
func (a *App) openDiffWithChain(project projects.Project, change protocol.GitFileChange) {
	a.setWorkingDiffChain(project, change)
	a.openDiff(project, change)
}

func (a *App) setWorkingDiffChain(project projects.Project, change protocol.GitFileChange) {
	chain := a.wbWorkingDiffChain()
	idx := -1
	clean := filepath.Clean(project.Path)
	for i, item := range chain {
		if filepath.Clean(item.project.Path) == clean && item.change.Path == change.Path && item.change.Area == change.Area {
			idx = i
			break
		}
	}
	if idx >= 0 {
		a.diffChain = chain
		a.diffChainIdx = idx
	} else {
		a.diffChain = []diffChainItem{{project: project, change: change}}
		a.diffChainIdx = 0
	}
}

// openCommitDiffWithChain opens a commit file diff tab with all files of that commit chained.
func (a *App) openCommitDiffWithChain(project projects.Project, hash string, files []protocol.GitCommitFile, idx int) {
	if idx < 0 || idx >= len(files) {
		return
	}
	chain := make([]diffChainItem, 0, len(files))
	for _, f := range files {
		chain = append(chain, diffChainItem{
			project: project,
			change:  protocol.GitFileChange{Path: f.Path},
			commit:  hash,
		})
	}
	a.diffChain = chain
	a.diffChainIdx = idx
	a.openCommitDiff(project, hash, files[idx].Path)
}

func (a *App) stepDiffChain(delta int) {
	if len(a.diffChain) == 0 {
		return
	}
	next := (a.diffChainIdx + delta + len(a.diffChain)) % len(a.diffChain)
	a.diffChainIdx = next
	item := a.diffChain[next]
	if item.commit != "" {
		a.openCommitDiff(item.project, item.commit, item.change.Path)
		return
	}
	if a.frontKind() == "workbench" && a.workbench != nil && a.workbench.mainView == wbViewPreviewDiff {
		a.loadWorkingPatch(item.project, item.change)
		return
	}
	a.openDiff(item.project, item.change)
}

// loadWorkingPatch reads one working-tree change into the shared diff viewer state.
func (a *App) loadWorkingPatch(project projects.Project, change protocol.GitFileChange) {
	a.diff = nil
	a.diffState = nil
	a.diffTitle = change.Path
	a.diffErr = ""
	a.diffProject = filepath.Clean(project.Path)
	a.diffStage = &diffStageContext{project: project, change: change}
	a.diffNotice = ""
	a.diffBusy = false
	a.reloadDiff()
}

// diffTab is one open patch in the global strip: a working change or a file
// of a past commit, kept so the cross and ⌘W close it like any other tab.
type diffTab struct {
	id          string
	projectID   string
	project     projects.Project
	change      protocol.GitFileChange
	commit      string
	inlinePatch *protocol.GitDiffPatch
	title       string
}

func (a *App) diffTabFor(project projects.Project, change protocol.GitFileChange, commit string) *diffTab {
	for _, t := range a.diffTabs {
		if t.projectID == project.ID && t.commit == commit && t.change.Path == change.Path && t.change.Area == change.Area {
			return t
		}
	}
	a.diffSeq++
	t := &diffTab{
		id:        fmt.Sprintf("diff-%d", a.diffSeq),
		projectID: project.ID,
		project:   project,
		change:    change,
		commit:    commit,
		title:     filepath.Base(change.Path),
	}
	a.diffTabs = append(a.diffTabs, t)
	return t
}

func (a *App) activateDiffTab(t *diffTab) {
	a.diffActive = t
	a.front = "diff"
	if t.inlinePatch != nil {
		a.openInlineDiff(t.project, t.change.Path, t.inlinePatch)
		return
	}
	if t.commit == "" {
		a.openDiff(t.project, t.change)
	} else {
		a.openCommitDiff(t.project, t.commit, t.change.Path)
	}
}

func (a *App) closeDiffTab(t *diffTab) {
	if t == nil {
		return
	}
	for i, cand := range a.diffTabs {
		if cand == t {
			a.diffTabs = append(a.diffTabs[:i], a.diffTabs[i+1:]...)
			break
		}
	}
	if a.diffActive != t {
		return
	}
	a.diffActive = nil
	if a.front == "diff" {
		a.front = ""
	}
	a.resetDiff()
	if len(a.diffTabs) > 0 {
		a.activateDiffTab(a.diffTabs[len(a.diffTabs)-1])
	}
}

// OpenDiffForRender opens a working change's patch, for the headless renderer.
func (a *App) OpenDiffForRender(path string) {
	if p, ok := a.project(a.activeProject); ok {
		a.openDiff(p, protocol.GitFileChange{Path: path, Kind: protocol.GitChangeModified, Area: protocol.GitAreaUnstaged})
	}
}

// openDiff loads one change's patch into the reader column.
func (a *App) openDiff(project projects.Project, change protocol.GitFileChange) {
	tab := a.diffTabFor(project, change, "")
	a.diffActive = tab
	a.front = "diff"
	// The reader's tabs stay open while a patch shows; come back to them with
	// their unsaved text intact.
	a.deactivateReader()
	a.diffLayout = 0
	a.diffFocus = true
	a.loadWorkingPatch(project, change)
}

// openInlineDiff opens an in-memory unified patch (e.g. from an ACP tool diff
// touching a file outside the Git repository) in a full diff tab.
func (a *App) openInlineDiff(project projects.Project, path string, patch *protocol.GitDiffPatch) {
	if patch == nil {
		return
	}
	change := protocol.GitFileChange{Path: path, Kind: protocol.GitChangeModified, Area: protocol.GitAreaUnstaged}
	tab := a.diffTabFor(project, change, "inline")
	copied := *patch
	tab.inlinePatch = &copied
	a.diffActive = tab
	a.front = "diff"
	a.deactivateReader()
	a.diff = &copied
	a.diffState = nil
	a.diffTitle = path
	a.diffErr = ""
	a.diffLayout = 0
	a.diffFocus = true
	a.diffPending = false
	a.diffProject = filepath.Clean(project.Path)
	a.diffStage = nil
	a.diffNotice = ""
	a.diffBusy = false
}

// openCommitDiff loads one file of a past commit into the reader column, the
// way a double-click in the log's file list does in JetBrains' Git tool.
func (a *App) openCommitDiff(project projects.Project, hash, path string) {
	tab := a.diffTabFor(project, protocol.GitFileChange{Path: path}, hash)
	a.diffActive = tab
	a.front = "diff"
	a.deactivateReader()
	a.diff = nil
	a.diffState = nil
	a.diffStage = nil
	a.diffNotice = ""
	a.diffTitle = path
	a.diffErr = ""
	a.diffLayout = 0
	a.diffFocus = true
	a.diffProject = filepath.Clean(project.Path)
	a.readDiffPatch(project, tab.change, hash)
}

// resetDiff drops the open patch without touching the reader's tabs: a patch
// belongs to the project it was read from, so another project's workspace
// starts without one.
func (a *App) resetDiff() {
	a.diffActive = nil
	if a.front == "diff" {
		a.front = ""
	}
	a.diffPending = false
	a.diff = nil
	a.diffState = nil
	a.diffStage = nil
	a.diffNotice = ""
	a.diffTitle = ""
	a.diffErr = ""
	a.diffProject = ""
}

// editorPatch converts a parsed patch into the editor's diff input: the
// viewer works from the hunk lines, not from two whole files.
func editorPatch(patch *protocol.GitDiffPatch) editor.FilePatch {
	name := patch.Path
	oldName := patch.OriginalPath
	if oldName == "" {
		oldName = name
	}
	out := editor.FilePatch{OldName: oldName, NewName: name, Binary: patch.Binary}
	for _, hunk := range patch.Hunks {
		oldStart, newStart := 1, 1
		if hunk.OldStart != nil {
			oldStart = *hunk.OldStart
		}
		if hunk.NewStart != nil {
			newStart = *hunk.NewStart
		}
		ph := editor.PatchHunk{OldStart: oldStart, NewStart: newStart, Section: hunk.Section}
		for _, line := range hunk.Lines {
			// gitdiff keeps the marker on the line, which is what the editor's
			// PatchHunk wants too; adding one here would print it twice.
			switch line.Kind {
			case protocol.GitDiffAdded:
				ph.Lines = append(ph.Lines, line.Text)
				ph.NewLines++
			case protocol.GitDiffRemoved:
				ph.Lines = append(ph.Lines, line.Text)
				ph.OldLines++
			case protocol.GitDiffNoNewline:
				// The viewer prints its own end-of-file marker.
			default:
				ph.Lines = append(ph.Lines, line.Text)
				ph.OldLines++
				ph.NewLines++
			}
		}
		out.Hunks = append(out.Hunks, ph)
	}
	return out
}

// diffViewer builds the viewer once per patch, and re-reads the options that
// can change while it is on screen.
// diffLineHeight is the patch's line pitch, as a multiple of the font size.
const diffLineHeight float32 = 1.65

func (a *App) diffViewer() *editor.DiffState {
	if a.diffState == nil {
		state := &editor.DiffState{
			// A patch reads better with a little more air than the editor's default
			// 1.5: the +/- markers and the word highlights need the room.
			LineHeight:       diffLineHeight,
			Theme:            a.readOnlyEditorTheme(),
			Indicators:       editor.DiffBars,
			Inline:           editor.DiffInlineWordAlt,
			ContextLines:     3,
			LineSelection:    true,
			OnLineSelection:  func(editor.DiffLineRange) {},
			OnGutterButton:   a.beginDiffNote,
			RenderAnnotation: a.diffNoteCard,
		}
		if a.diff != nil {
			state.SetPatch(editorPatch(a.diff))
		}
		a.diffState = state
	}
	a.diffState.Layout = editor.DiffSplit
	if a.diffLayout == 1 {
		a.diffState.Layout = editor.DiffUnified
	}
	a.diffState.Wrap = a.diffWrap
	a.diffState.HunkActions = a.diffStageable()
	if a.diffState.HunkActions {
		a.diffState.RenderHunkActions = a.wbHunkActions
	} else {
		a.diffState.RenderHunkActions = nil
	}
	// The patch reads in the reader's font, so a file shows the same way whether
	// it is read or compared. LineHeight stays diffLineHeight: a patch needs the
	// extra air for its +/- markers, whatever the editor's setting says.
	a.diffState.Theme = a.readOnlyEditorTheme()
	a.diffState.Font = a.editorFont()
	a.diffState.TabSize = a.editorTabSize()
	a.syncDiffNotes()
	return a.diffState
}

// diffStageable reports whether the open patch belongs to a working-tree
// change whose hunks git can apply to the index. A rename, a binary, or a
// historical commit's file has no such hunk.
func (a *App) diffStageable() bool {
	info := a.diffStage
	if info == nil || a.diff == nil || a.diff.Binary || len(a.diff.Hunks) == 0 {
		return false
	}
	if info.change.Kind != protocol.GitChangeModified {
		return false
	}
	return info.change.Area == protocol.GitAreaUnstaged || info.change.Area == protocol.GitAreaStaged
}

// wbHunkActions is the button bar on the hunk under the pointer: stage it (or
// unstage when on the staged side), plus Revert Hunk on unstaged working hunks.
func (a *App) wbHunkActions(bar ui.Element, actions *editor.DiffHunkActions) {
	info := a.diffStage
	if info == nil {
		return
	}
	p := a.palette
	label := t("暂存此块", "Stage Hunk")
	if info.change.Area == protocol.GitAreaStaged {
		label = t("取消暂存此块", "Unstage Hunk")
	}
	bar.Style(s.Direction(s.Horizontal), s.Gap(4), s.Align(s.Center))
	bar.Children(func() {
		button := ui.Button(label).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).Disabled(a.diffBusy)
		button.OnClick(func() {
			a.stageDiffHunk(actions.Index)
		})
		if info.change.Area == protocol.GitAreaUnstaged {
			revBtn := ui.Button(t("撤销此块", "Revert Hunk")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), panelDangerStyle(p)).Disabled(a.diffBusy)
			revBtn.OnClick(func() {
				a.revertDiffHunk(actions.Index)
			})
		}
	})
}

// revertDiffHunk reverses one unstaged hunk directly in the working tree.
func (a *App) revertDiffHunk(index int) {
	info := a.diffStage
	if info == nil || a.diff == nil || a.diffBusy || info.change.Area != protocol.GitAreaUnstaged {
		return
	}
	patch, err := wbHunkPatch(a.diff, index)
	if err != nil {
		a.diffNotice = t("无法撤销此块：", "Could not revert this hunk: ") + err.Error()
		return
	}
	a.diffBusy = true
	a.diffNotice = t("正在撤销此块…", "Reverting hunk…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		gateway := a.gitForProject(info.project)
		err = gateway.RevertWorktreePatch(ctx, info.project.Path, patch)
		a.post(func() {
			if a.diffStage != info {
				return
			}
			a.diffBusy = false
			if err != nil {
				a.diffNotice = t("撤销失败：", "Revert failed: ") + err.Error()
				return
			}
			a.diffNotice = t("已撤销这一块改动。", "Hunk reverted.")
			a.refreshWorkbench()
			a.reloadDiff()
		})
	}()
}

// stageDiffHunk applies one hunk to the index, or reverses it out of the index
// when the patch shows the staged side.
func (a *App) stageDiffHunk(index int) {
	info := a.diffStage
	if info == nil || a.diff == nil || a.diffBusy {
		return
	}
	patch, err := wbHunkPatch(a.diff, index)
	if err != nil {
		a.diffNotice = t("无法暂存此块：", "Could not stage this hunk: ") + err.Error()
		return
	}
	reverse := info.change.Area == protocol.GitAreaStaged
	a.diffBusy = true
	a.diffNotice = t("正在暂存…", "Staging…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		gateway := a.gitForProject(info.project)
		err = gateway.StagePatch(ctx, info.project.Path, patch, reverse)
		a.post(func() {
			if a.diffStage != info {
				return
			}
			a.diffBusy = false
			if err != nil {
				a.diffNotice = t("暂存失败：", "Staging failed: ") + err.Error()
				return
			}
			if reverse {
				a.diffNotice = t("已取消暂存这一块", "Hunk unstaged")
			} else {
				a.diffNotice = t("已暂存这一块", "Hunk staged")
			}
			a.refreshWorkbench()
			a.reloadDiff()
		})
	}()
}

// reloadDiff rereads the open patch after a hunk moved, keeping the layout and
// the title so the viewer does not jump back to its defaults.
func (a *App) reloadDiff() {
	info := a.diffStage
	if info == nil {
		return
	}
	a.readDiffPatch(info.project, info.change, "")
}

// A later click may request the same path in a different commit or index.
func (a *App) readDiffPatch(project projects.Project, change protocol.GitFileChange, commit string) {
	a.diffRequest++
	request := a.diffRequest
	a.diffPending = true
	options := protocol.GitFilePatchOptions{IgnoreWhitespace: a.wbIgnoreWhitespace()}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		gateway := a.gitForProject(project)
		var patch protocol.GitDiffPatch
		var err error
		if commit != "" {
			patch, err = gateway.CommitPatch(ctx, project.Path, commit, change.Path)
		} else {
			patch, err = gateway.FilePatchWith(ctx, project.Path, change, options)
		}
		a.post(func() {
			if request != a.diffRequest || !a.diffPending {
				return
			}
			a.diffPending = false
			if err != nil {
				a.diffErr = err.Error()
				return
			}
			a.diffErr = ""
			a.diff = &patch
			a.diffState = nil
		})
	}()
}

// wbHunkPatch rebuilds one hunk as a standalone patch: the file's headers, the
// hunk's own range, and its lines with the markers gitdiff kept on them.
func wbHunkPatch(patch *protocol.GitDiffPatch, index int) ([]byte, error) {
	if patch == nil || index < 0 || index >= len(patch.Hunks) {
		return nil, fmt.Errorf("hunk %d out of range", index)
	}
	hunk := patch.Hunks[index]
	if hunk.OldStart == nil || hunk.NewStart == nil || strings.TrimSpace(patch.Path) == "" {
		return nil, fmt.Errorf("hunk has no file range")
	}
	oldCount, newCount := 0, 0
	var body strings.Builder
	for _, line := range hunk.Lines {
		switch line.Kind {
		case protocol.GitDiffAdded:
			newCount++
		case protocol.GitDiffRemoved:
			oldCount++
		case protocol.GitDiffNoNewline:
		default:
			oldCount++
			newCount++
		}
		body.WriteString(line.Text)
		body.WriteByte('\n')
	}
	var out strings.Builder
	fmt.Fprintf(&out, "diff --git %s %s\n", wbPatchPath("a/"+patch.Path), wbPatchPath("b/"+patch.Path))
	fmt.Fprintf(&out, "--- %s\n", wbPatchPath("a/"+patch.Path))
	fmt.Fprintf(&out, "+++ %s\n", wbPatchPath("b/"+patch.Path))
	fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@", *hunk.OldStart, oldCount, *hunk.NewStart, newCount)
	if hunk.Section != "" {
		out.WriteByte(' ')
		out.WriteString(hunk.Section)
	}
	out.WriteByte('\n')
	out.WriteString(body.String())
	return []byte(out.String()), nil
}

// wbPatchPath quotes a path the way git's patch headers do when it contains a
// character that would otherwise split the header.
func wbPatchPath(path string) string {
	if !strings.ContainsAny(path, " \t\"\\") {
		return path
	}
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range path {
		if r == '"' || r == '\\' {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	out.WriteByte('"')
	return out.String()
}

// wbPreviewDiffView renders the live Preview Diff pane inside the workbench.
func (a *App) wbPreviewDiffView() {
	a.diffViewCore(true)
}

// diffView draws the patch with the editor's diff viewer: side by side or
// unified, changed words highlighted, unchanged lines folded, and the hunk the
// caret is in counted in the header.
func (a *App) diffView() {
	a.diffViewCore(false)
}

func (a *App) diffViewCore(previewMode bool) {
	type viewKey struct {
		patch                                            *protocol.GitDiffPatch
		stage                                            *diffStageContext
		title, err, notice                               string
		index, count, layout, notes                      int
		pending, busy, wrap, showNotes, ignoreWhitespace bool
	}
	watchUI(func() viewKey {
		diffNotesMu.Lock()
		notes := len(diffNotesByPath[a.diffTitle])
		diffNotesMu.Unlock()
		return viewKey{a.diff, a.diffStage, a.diffTitle, a.diffErr, a.diffNotice,
			a.diffChainIdx, len(a.diffChain), a.diffLayout, notes,
			a.diffPending && a.diff == nil, a.diffBusy, a.diffWrap, diffNotesShown, a.wbIgnoreWhitespace()}
	}, func(viewKey) { a.diffViewBody(previewMode) })
	a.diffNoteDialog()
}

func (a *App) diffViewBody(previewMode bool) {
	p := a.palette
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		if previewMode && a.diffStage != nil {
			stage := a.diffStage
			ui.Column().Style(s.Width(s.Fill), s.Padding(8, 16, 2, 16), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(stage.project.Name).Style(s.FontSize(11), s.TextColor(p.Muted))
					if repo := a.wbActiveRepo(); repo != nil && repo.branchLabel() != "" {
						a.wbBranchesCapsule()
					}
					ui.Spacer()
				})
				ui.Text(stage.change.Path).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(stage.change.Path)
			})
		}
		ui.Row().Style(s.Height(tabStripHeight), s.Padding(0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
			title := a.diffTitle
			if title == "" {
				title = t("差异预览", "Diff Preview")
			}
			if previewMode && a.diffStage != nil {
				stage := a.diffStage
				label := t("未暂存", "Unstaged")
				action := t("暂存", "Stage")
				if stage.change.Area == protocol.GitAreaStaged {
					label = t("已暂存", "Staged")
					action = t("取消暂存", "Unstage")
				}
				if stage.change.Area == protocol.GitAreaUntracked {
					label = t("未跟踪", "Untracked")
				}
				ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Ink), s.Background(p.Chip), s.Radius(5), s.Padding(5, 8))
				if repo := a.wbActiveRepo(); repo != nil && filepath.Clean(repo.project.Path) == filepath.Clean(stage.project.Path) && stage.change.Area != protocol.GitAreaConflicted {
					ui.Button(action).Style(s.FontSize(12), s.Height(26)).OnClick(func() {
						if stage.change.Area == protocol.GitAreaStaged {
							a.wbUnstage(repo, stage.change)
						} else {
							a.wbStage(repo, stage.change)
						}
					})
				}
				ui.Spacer()
			} else {
				ui.Text(title).Style(s.FontSize(workspaceTitleFont), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…")).Tooltip(title)
			}
			showBody := a.diff != nil && !a.diff.Binary && !a.diff.HasNoTextualChanges()
			if a.diff != nil {
				ui.Textf("+%d −%d", a.diff.AddedLines(), a.diff.RemovedLines()).
					Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			}
			// File chain navigation (◀ 2/6 ▶)
			if len(a.diffChain) > 1 {
				ui.Row().Style(s.Gap(2), s.Padding(0, 4), s.Height(toolButtonSize), s.Radius(agentChipRadius), s.Background(p.Chip), s.Align(s.Center)).Children(func() {
					a.iconButton("chevron-left", t("上一个文件 (⌘⌥←)", "Previous file (⌘⌥←)"), func() {
						a.stepDiffChain(-1)
					})
					ui.Textf("%d/%d", a.diffChainIdx+1, len(a.diffChain)).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Muted))
					a.iconButton("chevron-right", t("下一个文件 (⌘⌥→)", "Next file (⌘⌥→)"), func() {
						a.stepDiffChain(1)
					})
				})
			}
			if showBody {
				state := a.diffViewer()
				hunks := len(state.Hunks())
				a.chromeButton("chevron-up", toolButtonSize, t("上一个改动", "Previous change"), false, func() {
					if hunks == 0 {
						return
					}
					index, inside := state.CurrentHunk()
					if inside {
						index--
					}
					state.GoToHunk(max(0, index))
				})
				a.chromeButton("chevron-down", toolButtonSize, t("下一个改动", "Next change"), false, func() {
					if hunks == 0 {
						return
					}
					index, _ := state.CurrentHunk()
					state.GoToHunk(index + 1)
				})
				watchUI(func() int {
					if index, inside := state.CurrentHunk(); inside {
						return index + 1
					}
					return 0
				}, func(current int) {
					ui.Textf("%d/%d", current, hunks).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				})
				layoutIcon, layoutHint := "columns", t("并排显示（点击切换为统一）", "Side by side (click for unified)")
				if a.diffLayout == 1 {
					layoutIcon, layoutHint = "rows", t("统一显示（点击切换为并排）", "Unified (click for side by side)")
				}
				a.toggleButton(layoutIcon, layoutHint, a.diffLayout == 0, func() {
					a.diffLayout = (a.diffLayout + 1) % 2
				})
				if !previewMode {
					a.toggleButton("wrap", t("换行", "Wrap lines"), a.diffWrap, func() { a.diffWrap = !a.diffWrap })
					ignoreWS := a.wbIgnoreWhitespace()
					a.diffToggle(t("忽略空白", "Ignore WS"), ignoreWS, func() {
						a.persistGitSettings(map[string]any{"ignoreWhitespace": !ignoreWS})
						a.reloadDiff()
					})
				}
				if a.diffStage != nil {
					a.chromeButton("code", toolButtonSize, t("跳转源文件", "Jump to source"), false, func() {
						a.openPreviewAt(a.diffStage.project.ID, a.projectRelPath(a.diffStage.project, a.diffStage.change.Path), 0)
					})
				}
				notes := diffNotesFor(a.diffTitle)
				a.toggleButton("note", t("批注", "Notes"), diffNotesShown, func() { diffNotesShown = !diffNotesShown })
				if len(notes) > 0 {
					ui.Textf("%d", len(notes)).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
					sendNotes := ui.ButtonBase().Style(s.Height(toolButtonSize), s.Padding(0, 8), panelPrimaryStyle(p)).Label(t("发给 Agent", "Send to Agent")).
						Tooltip(t("将批注打包发送给当前 ACP 会话修改", "Send review notes to the active ACP session"))
					sendNotes.Children(func() {
						ui.Textf(t("发给 Agent (%d)", "Send (%d)"), len(notes)).
							Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.primaryInk()))
					})
					sendNotes.OnClick(func() {
						projectID := a.activeProject
						if a.diffActive != nil && a.diffActive.projectID != "" {
							projectID = a.diffActive.projectID
						}
						a.agentSendReviewNotes(projectID, []string{a.diffTitle})
					})
					a.chromeButton("trash", toolButtonSize, t("清空批注", "Clear notes"), false, func() {
						if err := a.clearDiffNotes(a.diffTitle); err != nil {
							a.err = err.Error()
						}
					})
				}
			}
			if previewMode {
				menu := a.headerButton("ellipsis", t("差异选项", "Diff options"), false, nil)
				a.desktopActionSheet(menu, t("更多变更操作", "More diff actions"), func() []desktopAction {
					ignore := a.wbIgnoreWhitespace()
					actions := []desktopAction{
						{icon: "wrap", label: t("换行", "Wrap lines"), checked: a.diffWrap, run: func() { a.diffWrap = !a.diffWrap }},
						{icon: "settings-2", label: t("忽略空白", "Ignore WS"), checked: ignore, run: func() { a.persistGitSettings(map[string]any{"ignoreWhitespace": !ignore}); a.reloadDiff() }},
					}
					if info := a.diffStage; info != nil {
						actions = append(actions, desktopAction{icon: "expand", label: t("全屏标签 ↗", "Full Tab ↗"), run: func() { a.openDiffWithChain(info.project, info.change) }})
						if a.workbench != nil {
							for _, repo := range a.workbench.allRepos {
								if repo.project.ID != info.project.ID || filepath.Clean(repo.project.Path) != filepath.Clean(info.project.Path) || repo.project.Remote != info.project.Remote {
									continue
								}
								repo := repo
								if info.change.Area == protocol.GitAreaConflicted {
									actions = append(actions, desktopAction{icon: "git-branch", label: t("三方合并", "Three-way merge"), run: func() { a.openWBConflictModal(repo, info.change) }})
								} else {
									actions = append(actions, desktopAction{icon: "rotate-back", label: t("回滚文件…", "Rollback file…"), danger: true, run: func() { a.openWBRollbackModal(repo, info.change.Path) }})
								}
								break
							}
						}
					}
					actions = append(actions, desktopAction{icon: "workflow", label: t("工作树管理", "Worktree management"), run: func() { a.studioWorktreesOpen = true }}, desktopAction{icon: "clock", label: t("返回提交历史", "Back to Log"), run: func() {
						if a.workbench != nil {
							a.workbench.mainView = wbViewLog
							a.refreshModel()
						}
					}})
					return actions
				})

			} else {
				a.chromeButton("x", toolButtonSize, t("关闭", "Close"), false, func() {
					diffNoteEditor.open = false
					a.closeDiffTab(a.diffActive)
				})
			}
		})
		ui.Box().Style(s.Height(1), s.Background(p.Separator))
		if a.diffNotice != "" {
			ui.Row().Style(s.Height(panelToolHeight), s.Padding(0, 10), s.Align(s.Center), s.Background(p.Raised)).Children(func() {
				ui.Text(a.diffNotice).Style(s.FontSize(metaFont), s.TextColor(p.Amber), s.MaxLines(1), s.Ellipsis("…"))
			})
		}
		switch {
		case a.diffErr != "":
			ui.Text(a.diffErr).Style(s.FontSize(12), s.TextColor(p.Red), s.Padding(16))
		case a.diff == nil && a.diffPending:
			ui.Text(t("读取补丁…", "Reading the patch…")).Style(s.FontSize(12), s.TextColor(p.Faint), s.Padding(16))
		case a.diff == nil:
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Text(t("在左侧选择一个变更文件查看实时差异。", "Select a changed file on the left to preview its diff.")).Style(s.FontSize(12), s.TextColor(p.Faint))
			})
		case a.diff.Binary:
			ui.Text(t("二进制文件，无文本差异。", "Binary file, no textual changes.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(16))
		case a.diff.HasNoTextualChanges():
			ui.Text(t("没有文本差异。", "No textual changes.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(16))
		default:
			if previewMode && a.diffLayout == 0 && a.diffStage != nil {
				left, right := t("暂存区", "Index"), t("工作区", "Working tree")
				if a.diffStage.change.Area == protocol.GitAreaStaged {
					left, right = "HEAD", t("暂存区", "Index")
				} else if a.diffStage.change.Area == protocol.GitAreaUntracked {
					left = t("新文件", "New file")
				}
				ui.Row().Style(s.Height(28), s.Background(p.Drawer), s.Align(s.Center)).Children(func() {
					for _, label := range []string{left, right} {
						ui.Text(label).Style(s.Grow(1), s.Padding(0, 12), s.FontSize(11), s.TextColor(p.Muted))
					}
				})
			}
			view := editor.DiffView(a.diffViewer()).Style(s.Grow(1))
			if a.diffFocus {
				a.diffFocus = false
				view = view.AutoFocus()
			}
		}
	})
}

// hexaAlpha is the palette helper every card's shadow and tint uses.
func hexaAlpha(c s.Color, alpha float32) s.Color {
	return s.RGBA(c.R, c.G, c.B, alpha)
}

// diffToggle is one option in the viewer's header: a chip when it is on.
func (a *App) diffToggle(label string, on bool, run func()) {
	p := a.palette
	button := ui.Button(label).Style(s.FontSize(actionFont), s.Height(panelToolHeight), s.Radius(panelControlRadius), s.Padding(0, 8))
	if on {
		button.Style(s.Background(p.Chip))
	}
	button.OnClick(func() {
		run()
	})
}

// diffNote is one review note on a line of a file's patch.
type diffNote struct {
	Path    string    `json:"path"`
	Side    int       `json:"side"`
	Line    int       `json:"line"`
	Text    string    `json:"text"`
	Created time.Time `json:"created"`
}

// diffNoteKey ties an annotation back to its note in the store.
type diffNoteKey struct {
	index int
	text  string
}

// Notes are package state, keyed by patch path: they outlive the viewer that
// showed them, and one app has one diff open.
var (
	diffNotesMu     sync.Mutex
	diffNotesLoaded bool
	diffNotesByPath = map[string][]diffNote{}

	// diffNotesShown is the header's note toggle.
	diffNotesShown = true

	diffNoteEditor struct {
		open       bool
		path       string
		side, line int
		draft      string
		err        string
	}
)

// Notes are loaded from the daemon on startup and after every
// diffnotes.changed event; this window never touches diff-notes.json.
// diffNotesFor is one patch path's notes, copied so a frame can draw them.
func diffNotesFor(path string) []diffNote {
	diffNotesMu.Lock()
	defer diffNotesMu.Unlock()
	return append([]diffNote(nil), diffNotesByPath[path]...)
}

// diffNotesSnapshot returns a copy of all notes matching pathsFilter (or every
// file when pathsFilter is empty).
func diffNotesSnapshot(pathsFilter []string) map[string][]diffNote {
	diffNotesMu.Lock()
	defer diffNotesMu.Unlock()
	allow := map[string]bool{}
	for _, p := range pathsFilter {
		allow[p] = true
	}
	out := map[string][]diffNote{}
	for path, list := range diffNotesByPath {
		if len(list) == 0 {
			continue
		}
		if len(allow) > 0 && !allow[path] {
			continue
		}
		out[path] = append([]diffNote(nil), list...)
	}
	return out
}

// diffNotesCount returns the total number of stored diff review annotations.
func diffNotesCount() int {
	diffNotesMu.Lock()
	defer diffNotesMu.Unlock()
	total := 0
	for _, list := range diffNotesByPath {
		total += len(list)
	}
	return total
}

// diffNoteHeight reserves comfortable vertical space for inline review notes,
// accounting for wrapped lines in narrow side-by-side diff panes.
func diffNoteHeight(text string) float32 {
	lines := strings.Count(strings.TrimSpace(text), "\n") + 1
	if len([]rune(strings.TrimSpace(text))) > 28 && lines == 1 {
		lines = 2
	}
	height := float32(20*lines + 20)
	return max(height, 44)
}

// syncDiffNotes places this patch's notes under their lines while the toggle is
// on.
func (a *App) syncDiffNotes() {
	if !diffNotesShown {
		a.diffState.Annotations = nil
		return
	}
	notes := diffNotesFor(a.diffTitle)
	annotations := make([]editor.DiffAnnotation, 0, len(notes))
	for i, note := range notes {
		annotations = append(annotations, editor.DiffAnnotation{
			Side:   editor.DiffSide(note.Side),
			Line:   note.Line,
			Height: diffNoteHeight(note.Text),
			Key:    diffNoteKey{index: i, text: note.Text},
		})
	}
	a.diffState.Annotations = annotations
}

// diffNoteCard draws one note under its line: the text in a quiet card with a
// subtle brand bar and an inline delete icon, matching the sidebar diff face.
func (a *App) diffNoteCard(annotation editor.DiffAnnotation) {
	p := a.palette
	key, ok := annotation.Key.(diffNoteKey)
	if !ok {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 6)).Children(func() {
		ui.Row().Style(s.Grow(1), s.Padding(8, 12), s.Gap(8), s.Radius(panelRowRadius), s.Align(s.Center), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
			ui.Box().Style(s.Width(2.5), s.Height(16), s.Radius(1.5), s.Background(p.Brand), s.NoShrink(true))
			ui.Text(key.text).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(3), s.Ellipsis("…"))
			a.chromeButton("x", panelCompactHeight, t("删除批注", "Delete note"), false, func() {
				if err := a.deleteDiffNote(a.diffTitle, key.index); err != nil {
					a.err = err.Error()
				}
			})
		})
	})
}

// beginDiffNote opens the note dialog for the line the gutter's + was on.
func (a *App) beginDiffNote(line editor.DiffLineRange) {
	if a.diffTitle == "" {
		return
	}
	diffNoteEditor.open = true
	diffNoteEditor.path = a.diffTitle
	diffNoteEditor.side = int(line.Side)
	diffNoteEditor.line = line.Start
	diffNoteEditor.draft = ""
	diffNoteEditor.err = ""
}

// saveDiffNote stores what the dialog holds and closes it, or keeps it open with
// the write's error.
func (a *App) saveDiffNote() {
	text := strings.TrimSpace(diffNoteEditor.draft)
	if text == "" {
		return
	}
	note := diffNote{Path: diffNoteEditor.path, Side: diffNoteEditor.side, Line: diffNoteEditor.line, Text: text, Created: time.Now()}
	if err := a.addDiffNote(note.Path, note); err != nil {
		diffNoteEditor.err = err.Error()
		return
	}
	diffNoteEditor.open = false
	diffNoteEditor.draft = ""
	diffNoteEditor.err = ""
}

// diffNoteDialog is the note editor over the diff.
func (a *App) diffNoteDialog() {
	p := a.palette
	modalUI(&diffNoteEditor.open, func() {
		panelForm(480).Children(func() {
			a.desktopDialogHeader(t("添加批注", "Add note"), t("关闭", "Close"), func() { diffNoteEditor.open = false })
			ui.Textf(t("%s 第 %d 行", "%s line %d"), diffNoteEditor.path, diffNoteEditor.line+1).
				Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"))
			draft := bindUI(&diffNoteEditor.draft)
			panelTextArea(p, draft).Placeholder(t("写下这条代码的说明…", "Write a note for this line…")).Style(s.FontSize(12), s.Height(90), s.Width(s.Fill)).AutoFocus()
			watchUI(func() string { return diffNoteEditor.err }, func(err string) {
				if err != "" {
					ui.Text(err).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(2))
				}
			})
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					diffNoteEditor.open = false
				})
				dialogPrimaryButton(t("保存", "Save")).Disabled(func() bool { return strings.TrimSpace(draft.Get()) == "" }).OnClick(func() {
					a.saveDiffNote()
				})
			})
		})
	})
}
