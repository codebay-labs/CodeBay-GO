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

// openDiff loads one change's patch into the reader column.
func (a *App) openDiff(project projects.Project, change gitread.FileChange) {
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reader, err := gitread.New()
		if err != nil {
			a.post(func() {
				a.diffPending = false
				a.diffErr = err.Error()
			})
			return
		}
		patch, err := reader.FilePatch(ctx, project.Path, change)
		a.post(func() {
			if a.diffTitle != change.Path {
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
			switch line.Kind {
			case gitdiff.Added:
				ph.Lines = append(ph.Lines, "+"+line.Text)
				ph.NewLines++
			case gitdiff.Removed:
				ph.Lines = append(ph.Lines, "-"+line.Text)
				ph.OldLines++
			case gitdiff.NoNewline:
				// The viewer prints its own end-of-file marker.
			default:
				ph.Lines = append(ph.Lines, " "+line.Text)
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
	// The patch reads in the reader's font, so a file shows the same way whether
	// it is read or compared. LineHeight stays diffLineHeight: a patch needs the
	// extra air for its +/- markers, whatever the editor's setting says.
	a.diffState.Font = a.editorFont()
	a.diffState.TabSize = a.editorTabSize()
	a.syncDiffNotes()
	return a.diffState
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
				a.diffPending = false
				a.diff = nil
				a.diffState = nil
				a.diffTitle = ""
				a.diffErr = ""
				diffNoteEditor.open = false
			})
		})
		ui.Box(c).Height(1).Background(p.Separator)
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
