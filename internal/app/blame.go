package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

// blameState is the annotate view of one file: the commit that last touched
// each line, read once and kept while the view is open.
type blameState struct {
	tab     *readerTab
	rel     string
	loading bool
	byLine  map[int]gitread.BlameLine
}

// blameColumnWidth is the annotate gutter's width: a date and an author, left
// of the line numbers as IntelliJ's Annotate puts them.
const blameColumnWidth float32 = 168

// startBlame reads who last changed each line of a tab's file and opens the
// annotate view. It runs again after a save, so the view follows the edits.
func (a *App) startBlame(tab *readerTab) {
	if tab == nil || tab.external {
		return
	}
	project, ok := a.project(tab.projectID)
	if !ok || project.Path == "" {
		return
	}
	abs := a.readerTabAbsPath(tab)
	if abs == "" {
		return
	}
	a.blame = &blameState{tab: tab, loading: true}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		reader, err := a.gitReader()
		var lines []gitread.BlameLine
		var rel string
		if err == nil {
			var root, candidate string
			root, err = reader.RepositoryRoot(ctx, project.Path)
			if err == nil {
				candidate, err = filepath.Rel(root, abs)
			}
			if err == nil && (candidate == ".." || strings.HasPrefix(candidate, ".."+string(filepath.Separator))) {
				err = fmt.Errorf("%s is outside %s", abs, root)
			}
			if err == nil {
				rel = filepath.ToSlash(candidate)
				lines, err = reader.Blame(ctx, root, rel)
			}
		}
		a.post(func() {
			if a.blame == nil || a.blame.tab != tab {
				return
			}
			a.blame.loading = false
			if err != nil {
				a.blame = nil
				a.err = t("读不出每行的作者：", "Could not annotate the file: ") + err.Error()
				return
			}
			byLine := make(map[int]gitread.BlameLine, len(lines))
			for _, line := range lines {
				byLine[line.Line] = line
			}
			a.blame.rel = rel
			a.blame.byLine = byLine
		})
	}()
}

// toggleBlame shows the annotate view of a tab, or hides it again.
func (a *App) toggleBlame(tab *readerTab) {
	if tab == nil {
		return
	}
	if a.blame != nil && a.blame.tab == tab {
		a.blame = nil
		return
	}
	a.startBlame(tab)
}

// blameVisible reports whether a tab's annotate view is showing.
func (a *App) blameVisible(tab *readerTab) bool {
	return tab != nil && a.blame != nil && a.blame.tab == tab && len(a.blame.byLine) > 0
}

// blameColumn draws the annotate gutter: one date and author per visible line,
// lined up with the code, with the commit's summary on the pointer and its
// diff on a press.
func (a *App) blameColumn(tab *readerTab) {
	state := tab.state
	if state == nil || !a.blameVisible(tab) {
		return
	}
	p := a.palette
	font := a.editorFont()
	first, last := state.VisibleLines()
	if last < first {
		return
	}
	lineHeight := float32(18)
	if height := state.LineTop(first+1) - state.LineTop(first); height > 0 {
		lineHeight = float32(height)
	}
	ui.Column().Style(s.Width(blameColumnWidth), s.Background(p.Raised), s.Overflow(s.Clip)).Children(func() {
		ui.Box().Style(s.Position(s.Absolute), s.Right(0), s.Top(0), s.Bottom(0), s.Width(1), s.Background(p.Separator))
		for line := first; line <= last; line++ {
			entry, ok := a.blame.byLine[line]
			if !ok {
				continue
			}
			top := float32(state.LineTop(line) - state.ScrollY())
			row := ui.Row().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(top), s.Height(lineHeight), s.Padding(0, 6), s.Gap(6), s.Align(s.Center))
			row.Style(s.Hover(s.Background(p.Hover)))
			row.Children(func() {
				ui.Text(entry.Time.Format("06/01/02")).Style(s.Font(font.Family), s.FontSize(10), s.TextColor(p.Faint))
				ui.Text(entry.Author).Style(s.FontSize(10), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
			})
			row.Tooltip(blameSummary(entry))
			row.OnClick(func() {
				if !uncommittedBlame(entry.Hash) {
					if project, ok := a.project(tab.projectID); ok {
						a.openCommitDiff(project, entry.Hash, a.blame.rel)
					}
				}
			})
		}
	})
}

// blameHover shows the line's annotate details where the pointer rests on the
// code, as IntelliJ shows them, and reports whether it took the hover.
func (a *App) blameHover(tab *readerTab, state *editor.State, request editor.HoverRequest) bool {
	if state == nil || !a.blameVisible(tab) {
		return false
	}
	text := state.Buffer.String()
	if request.Offset <= 0 || request.Offset > len(text) {
		return false
	}
	line := strings.Count(text[:request.Offset], "\n") + 1
	entry, ok := a.blame.byLine[line]
	if !ok {
		return false
	}
	start, end := wordRangeAt(text, request.Offset)
	state.ShowHover(start, end, blameMarkdown(entry), nil)
	return true
}

// blameSummary is the annotate row's tip: who, when and what that commit did.
func blameSummary(entry gitread.BlameLine) string {
	parts := []string{entry.Time.Format("2006-01-02 15:04"), entry.Author}
	if entry.Summary != "" {
		parts = append(parts, entry.Summary)
	}
	if !uncommittedBlame(entry.Hash) {
		parts = append(parts, shortBlameHash(entry.Hash))
	}
	return strings.Join(parts, "\n")
}

// blameMarkdown is the same details as the code hover's card shows them.
func blameMarkdown(entry gitread.BlameLine) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · %s", entry.Time.Format("2006-01-02 15:04"), entry.Author)
	if entry.Summary != "" {
		b.WriteString("\n\n")
		b.WriteString(entry.Summary)
	}
	b.WriteString("\n\n")
	if uncommittedBlame(entry.Hash) {
		b.WriteString(t("尚未提交", "Not committed"))
	} else {
		fmt.Fprintf(&b, "`%s`", shortBlameHash(entry.Hash))
	}
	return b.String()
}

// uncommittedBlame reports the all-zero hash git blames a line that is not
// committed yet on: there is no diff to open for it.
func uncommittedBlame(hash string) bool {
	return strings.Trim(hash, "0") == ""
}

// shortBlameHash is the commit as it reads in a tip: the first eight characters.
func shortBlameHash(hash string) string {
	if len(hash) > 8 {
		return hash[:8]
	}
	return hash
}

// readerGutterPress opens the gutter's menu at the line number pressed.
func (a *App) readerGutterPress(tab *readerTab, line int) {
	// A file outside the project has no repository to annotate it from.
	if tab == nil || tab.state == nil || tab.external {
		return
	}
	a.gutterMenuTab = tab
	a.gutterMenuLine = line
	a.gutterMenuOpen = true
}

// gutterMenu is the small card a press on a line number opens: the annotate
// view's switch, as IntelliJ's gutter menu has it.
func (a *App) gutterMenu() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%p|%v", a.gutterMenuOpen, a.gutterMenuTab, a.gutterAnchor.Valid())
	}, func(string) { a.gutterMenuView() })
}

func (a *App) gutterMenuView() {
	if !a.gutterMenuOpen || a.gutterMenuTab == nil || !a.gutterAnchor.Valid() {
		return
	}
	p := a.palette
	tab := a.gutterMenuTab
	ui.PopoverBase(a.gutterAnchor, bindUI(&a.gutterMenuOpen), func(panel ui.Element) {
		panel.Style(s.Width(190), s.Padding(4), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Separator), s.Radius(8), s.Shadow(s.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: 0, Color: s.RGBA(0, 0, 0, 0.16)}), s.Margin(2, 0, 0, 6), s.Overflow(s.Clip))
		item := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(26), s.Radius(5), s.Padding(0, 8), s.Gap(8), s.Align(s.Center))
		item.Style(s.Hover(s.Background(p.Hover)))
		item.Children(func() {
			ui.Text(t("注解", "Annotate")).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1))
			if a.blameVisible(tab) {
				ui.Text("✓").Style(s.FontSize(11), s.TextColor(p.Accent))
			}
		})
		item.OnClick(func() {
			a.gutterMenuOpen = false
			a.toggleBlame(tab)
		})
	})
}

// ShowBlameForRender opens the annotate view on the open file and waits for
// the read, for the render harness.
func (a *App) ShowBlameForRender() bool {
	tab := a.currentReaderTab()
	if tab == nil {
		return false
	}
	a.startBlame(tab)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		a.stateMu.Lock()
		ready := a.blameVisible(tab)
		a.stateMu.Unlock()
		if ready {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// OpenGutterMenuForRender opens the gutter menu on one line, for the render
// harness: the frame that follows builds the line's anchor.
func (a *App) OpenGutterMenuForRender(line int) bool {
	tab := a.currentReaderTab()
	if tab == nil || tab.state == nil {
		return false
	}
	a.readerGutterPress(tab, line)
	return true
}

// HideBlameForRender closes the annotate view, for the render harness.
func (a *App) HideBlameForRender() { a.blame = nil }

// CloseGutterMenuForRender closes the gutter's card, for the render harness.
func (a *App) CloseGutterMenuForRender() { a.gutterMenuOpen = false }

// OpenFolderCardForRender shows a folder card of the open project, anchored to
// the open file, for the render harness: a press on a footer folder builds the
// same card under that piece.
func (a *App) OpenFolderCardForRender(rel string) bool {
	tab := a.currentReaderTab()
	if tab == nil {
		return false
	}
	project, ok := a.project(tab.projectID)
	if !ok || project.Path == "" {
		return false
	}
	dir := filepath.Join(project.Path, filepath.FromSlash(rel))
	if !folderWithin(project.Path, dir) {
		return false
	}
	a.openFolderPanel(dir, project.Path)
	return true
}
