package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/gitdiff"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// diffStageContext is what a hunk's stage button writes: the project the
// patch came from and the change whose area decides stage or unstage.
type diffStageContext struct {
	project projects.Project
	change  gitread.FileChange
}

// diffTab is one open patch in the global strip: a working change or a file
// of a past commit, kept so the cross and ⌘W close it like any other tab.
type diffTab struct {
	id        string
	projectID string
	project   projects.Project
	change    gitread.FileChange
	commit    string
	title     string
}

func (a *App) diffTabFor(project projects.Project, change gitread.FileChange, commit string) *diffTab {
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
		a.openDiff(p, gitread.FileChange{Path: path, Kind: gitread.Modified, Area: gitread.Unstaged})
	}
}

// openDiff loads one change's patch into the reader column.
func (a *App) openDiff(project projects.Project, change gitread.FileChange) {
	tab := a.diffTabFor(project, change, "")
	a.diffActive = tab
	a.front = "diff"
	// The reader's tabs stay open while a patch shows; come back to them with
	// their unsaved text intact.
	a.deactivateReader()
	a.diff = nil
	a.diffState = nil
	a.diffTitle = change.Path
	a.diffErr = ""
	a.diffLayout = 0
	a.diffFocus = true
	a.diffPending = true
	a.diffProject = filepath.Clean(project.Path)
	a.diffStage = &diffStageContext{project: project, change: change}
	a.diffNotice = ""
	a.diffBusy = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reader, err := a.gitReader()
		if err != nil {
			a.post(func() {
				a.diffPending = false
				a.diffErr = err.Error()
			})
			return
		}
		patch, err := reader.FilePatchWith(ctx, project.Path, change, gitread.FilePatchOptions{
			IgnoreWhitespace: a.wbIgnoreWhitespace(),
		})
		a.post(func() {
			if a.diffTitle != change.Path || a.diffProject != filepath.Clean(project.Path) {
				return
			}
			a.diffPending = false
			if err != nil {
				a.diffErr = err.Error()
				return
			}
			a.diff = &patch
			a.diffState = nil
		})
	}()
}

// openCommitDiff loads one file of a past commit into the reader column, the
// way a double-click in the log's file list does in JetBrains' Git tool.
func (a *App) openCommitDiff(project projects.Project, hash, path string) {
	tab := a.diffTabFor(project, gitread.FileChange{Path: path}, hash)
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
	a.diffPending = true
	a.diffProject = filepath.Clean(project.Path)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reader, err := a.gitReader()
		if err != nil {
			a.post(func() {
				a.diffPending = false
				a.diffErr = err.Error()
			})
			return
		}
		patch, err := reader.CommitPatch(ctx, project.Path, hash, path)
		a.post(func() {
			if a.diffTitle != path || a.diffProject != filepath.Clean(project.Path) {
				return
			}
			a.diffPending = false
			if err != nil {
				a.diffErr = err.Error()
				return
			}
			a.diff = &patch
			a.diffState = nil
		})
	}()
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
func editorPatch(patch *gitdiff.Patch) editor.FilePatch {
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
			case gitdiff.Added:
				ph.Lines = append(ph.Lines, line.Text)
				ph.NewLines++
			case gitdiff.Removed:
				ph.Lines = append(ph.Lines, line.Text)
				ph.OldLines++
			case gitdiff.NoNewline:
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
	if info.change.Kind != gitread.Modified {
		return false
	}
	return info.change.Area == gitread.Unstaged || info.change.Area == gitread.Staged
}

// wbHunkActions is the button bar on the hunk under the pointer: stage it, or
// take it back out of the index when the patch is the staged side.
func (a *App) wbHunkActions(c *ui.Context, bar ui.Element, actions *editor.DiffHunkActions) {
	info := a.diffStage
	if info == nil {
		return
	}
	label := t("暂存此块", "Stage Hunk")
	if info.change.Area == gitread.Staged {
		label = t("取消暂存此块", "Unstage Hunk")
	}
	bar.Row().Gap(4).AlignItems(ui.Center)
	bar.Children(func() {
		button := ui.Button(c, label).FontSize(10).Height(20).Disabled(a.diffBusy)
		if button.Clicked() {
			a.stageDiffHunk(actions.Index)
		}
	})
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
	reverse := info.change.Area == gitread.Staged
	a.diffBusy = true
	a.diffNotice = t("正在暂存…", "Staging…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		if err == nil {
			err = writer.StagePatch(ctx, info.project.Path, patch, reverse)
		}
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
	title := a.diffTitle
	a.diffPending = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reader, err := a.gitReader()
		if err != nil {
			a.post(func() {
				if a.diffStage != info || a.diffTitle != title {
					return
				}
				a.diffPending = false
				a.diffErr = err.Error()
			})
			return
		}
		patch, err := reader.FilePatchWith(ctx, info.project.Path, info.change, gitread.FilePatchOptions{
			IgnoreWhitespace: a.wbIgnoreWhitespace(),
		})
		a.post(func() {
			if a.diffStage != info || a.diffTitle != title {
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
func wbHunkPatch(patch *gitdiff.Patch, index int) ([]byte, error) {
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
		case gitdiff.Added:
			newCount++
		case gitdiff.Removed:
			oldCount++
		case gitdiff.NoNewline:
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

// diffView draws the patch with the editor's diff viewer: side by side or
// unified, changed words highlighted, unchanged lines folded, and the hunk the
// caret is in counted in the header.
func (a *App) diffView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Height(tabStripHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, a.diffTitle).FontSize(13).Bold().TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			showBody := a.diff != nil && !a.diff.Binary && !a.diff.HasNoTextualChanges()
			if a.diff != nil {
				ui.Text(c, fmt.Sprintf("+%d −%d", a.diff.AddedLines(), a.diff.RemovedLines())).
					FontSize(10).TextColor(p.Faint)
			}
			if showBody {
				state := a.diffViewer()
				hunks := len(state.Hunks())
				index, inside := state.CurrentHunk()
				label := fmt.Sprintf("0/%d", hunks)
				if inside {
					label = fmt.Sprintf("%d/%d", index+1, hunks)
				}
				a.chromeButton(c, "chevron-up", toolButtonSize, t("上一个改动", "Previous change"), false, func() {
					if hunks == 0 {
						return
					}
					if inside {
						state.GoToHunk(index - 1)
					} else {
						state.GoToHunk(0)
					}
				})
				a.chromeButton(c, "chevron-down", toolButtonSize, t("下一个改动", "Next change"), false, func() {
					if hunks == 0 {
						return
					}
					state.GoToHunk(index + 1)
				})
				ui.Text(c, label).FontSize(10).TextColor(p.Faint)
				layoutIcon, layoutHint := "columns", t("并排显示（点击切换为统一）", "Side by side (click for unified)")
				if a.diffLayout == 1 {
					layoutIcon, layoutHint = "rows", t("统一显示（点击切换为并排）", "Unified (click for side by side)")
				}
				a.toggleButton(c, layoutIcon, layoutHint, a.diffLayout == 0, func() {
					a.diffLayout = (a.diffLayout + 1) % 2
				})
				a.toggleButton(c, "wrap", t("换行", "Wrap lines"), a.diffWrap, func() { a.diffWrap = !a.diffWrap })
				notes := diffNotesFor(a.diffTitle)
				a.toggleButton(c, "note", t("批注", "Notes"), diffNotesShown, func() { diffNotesShown = !diffNotesShown })
				if len(notes) > 0 {
					ui.Text(c, fmt.Sprintf("%d", len(notes))).FontSize(10).TextColor(p.Faint)
					a.chromeButton(c, "trash", toolButtonSize, t("清空批注", "Clear notes"), false, func() {
						if err := diffNoteClear(a.diffTitle); err != nil {
							a.err = err.Error()
						}
					})
				}
			}
			a.chromeButton(c, "x", toolButtonSize, t("关闭", "Close"), false, func() {
				diffNoteEditor.open = false
				a.closeDiffTab(a.diffActive)
			})
		})
		ui.Box(c).Height(1).Background(p.Separator)
		if a.diffNotice != "" {
			ui.Row(c).Height(22).Padding(0, 10).AlignItems(ui.Center).Background(p.Raised).Children(func() {
				ui.Text(c, a.diffNotice).FontSize(10).TextColor(p.Amber).MaxLines(1).Ellipsis("…")
			})
		}
		switch {
		case a.diffErr != "":
			ui.Text(c, a.diffErr).FontSize(12).TextColor(p.Red).Padding(16)
		case a.diff == nil:
			ui.Text(c, t("读取补丁…", "Reading the patch…")).FontSize(12).TextColor(p.Faint).Padding(16)
		case a.diff.Binary:
			ui.Text(c, t("二进制文件，无文本差异。", "Binary file, no textual changes.")).FontSize(12).TextColor(p.Muted).Padding(16)
		case a.diff.HasNoTextualChanges():
			ui.Text(c, t("没有文本差异。", "No textual changes.")).FontSize(12).TextColor(p.Muted).Padding(16)
		default:
			view := editor.DiffView(c, a.diffViewer()).Grow(1)
			if a.diffFocus {
				a.diffFocus = false
				view = view.AutoFocus()
			}
		}
	})
	a.diffNoteDialog(c)
}

// hexaAlpha is the palette helper every card's shadow and tint uses.
func hexaAlpha(c ui.Color, alpha float32) ui.Color {
	return ui.RGBA(c.R, c.G, c.B, alpha)
}

// diffToggle is one option in the viewer's header: a chip when it is on.
func (a *App) diffToggle(c *ui.Context, label string, on bool, run func()) {
	p := a.palette
	button := ui.Button(c, label).FontSize(11).Padding(2, 6)
	if on {
		button.Background(p.Chip)
	}
	if button.Clicked() {
		run()
	}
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

// diffNotesFile is where notes survive a quit.
func diffNotesFile() string {
	return filepath.Join(paths.DataDir(), "diff-notes.json")
}

// loadDiffNotesLocked reads the store once; a missing or broken file reads as
// empty, as a note is never worth refusing to start for.
func loadDiffNotesLocked() {
	diffNotesByPath = map[string][]diffNote{}
	data, err := os.ReadFile(diffNotesFile())
	if err == nil {
		_ = json.Unmarshal(data, &diffNotesByPath)
		if diffNotesByPath == nil {
			diffNotesByPath = map[string][]diffNote{}
		}
	}
	diffNotesLoaded = true
}

// saveDiffNotesLocked writes the whole store; the caller holds the lock.
func saveDiffNotesLocked() error {
	dir := paths.DataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(diffNotesByPath, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(diffNotesFile(), data, 0o600)
}

// diffNotesFor is one patch path's notes, copied so a frame can draw them.
func diffNotesFor(path string) []diffNote {
	diffNotesMu.Lock()
	defer diffNotesMu.Unlock()
	if !diffNotesLoaded {
		loadDiffNotesLocked()
	}
	return append([]diffNote(nil), diffNotesByPath[path]...)
}

func diffNoteAdd(path string, note diffNote) error {
	diffNotesMu.Lock()
	defer diffNotesMu.Unlock()
	if !diffNotesLoaded {
		loadDiffNotesLocked()
	}
	previous := diffNotesByPath[path]
	diffNotesByPath[path] = append(previous, note)
	if err := saveDiffNotesLocked(); err != nil {
		diffNotesByPath[path] = previous
		return err
	}
	return nil
}

func diffNoteDelete(path string, index int) error {
	diffNotesMu.Lock()
	defer diffNotesMu.Unlock()
	if !diffNotesLoaded {
		loadDiffNotesLocked()
	}
	notes := diffNotesByPath[path]
	if index < 0 || index >= len(notes) {
		return nil
	}
	diffNotesByPath[path] = append(notes[:index:index], notes[index+1:]...)
	if len(diffNotesByPath[path]) == 0 {
		delete(diffNotesByPath, path)
	}
	if err := saveDiffNotesLocked(); err != nil {
		diffNotesByPath[path] = notes
		return err
	}
	return nil
}

func diffNoteClear(path string) error {
	diffNotesMu.Lock()
	defer diffNotesMu.Unlock()
	if !diffNotesLoaded {
		loadDiffNotesLocked()
	}
	previous, had := diffNotesByPath[path]
	delete(diffNotesByPath, path)
	if err := saveDiffNotesLocked(); err != nil {
		if had {
			diffNotesByPath[path] = previous
		}
		return err
	}
	return nil
}

// diffNoteHeight is 22 DIPs a line of note plus 8, never under 34.
func diffNoteHeight(text string) float32 {
	height := float32(22*(strings.Count(strings.TrimSpace(text), "\n")+1) + 8)
	return max(height, 34)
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

// diffNoteCard draws one note under its line: the text in a small card and the
// button that deletes it.
func (a *App) diffNoteCard(c *ui.Context, annotation editor.DiffAnnotation) {
	p := a.palette
	key, ok := annotation.Key.(diffNoteKey)
	if !ok {
		return
	}
	ui.Row(c).FillWidth().Padding(0, 10, 4, 10).Gap(8).Children(func() {
		ui.Column(c).Grow(1).Padding(4, 8).Radius(6).Background(p.Chip).Border(1, p.Hairline).Children(func() {
			ui.Text(c, key.text).Font("SF Mono").FontSize(10).TextColor(p.Ink)
		})
		if ui.Button(c, t("删除", "Delete")).FontSize(10).Clicked() {
			if err := diffNoteDelete(a.diffTitle, key.index); err != nil {
				a.err = err.Error()
			}
		}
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
	if err := diffNoteAdd(note.Path, note); err != nil {
		diffNoteEditor.err = err.Error()
		return
	}
	diffNoteEditor.open = false
	diffNoteEditor.draft = ""
	diffNoteEditor.err = ""
}

// diffNoteDialog is the note editor over the diff.
func (a *App) diffNoteDialog(c *ui.Context) {
	p := a.palette
	ui.Modal(c, &diffNoteEditor.open, func() {
		ui.Column(c).Width(480).Gap(10).Children(func() {
			ui.Text(c, t("添加批注", "Add note")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, fmt.Sprintf(t("%s 第 %d 行", "%s line %d"), diffNoteEditor.path, diffNoteEditor.line+1)).
				FontSize(10).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
			ui.TextArea(c, &diffNoteEditor.draft).FontSize(12).Height(90).FillWidth().AutoFocus()
			if diffNoteEditor.err != "" {
				ui.Text(c, diffNoteEditor.err).FontSize(11).TextColor(p.Red).MaxLines(2)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					diffNoteEditor.open = false
				}
				if ui.PrimaryButton(c, t("保存", "Save")).Disabled(strings.TrimSpace(diffNoteEditor.draft) == "").Clicked() {
					a.saveDiffNote()
				}
			})
		})
	})
}
