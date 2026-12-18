package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// readerUsage is one place a language server found a name used.
type readerUsage struct {
	Path   string
	Line   int
	Column int
	// File, Before, Match and After are the usage as the popup shows it:
	// the file's name and the line of code there, split at the name.
	File                 string
	Before, Match, After string
}

// readerLocation is a place the reader can return to: an absolute path and a
// one-based line.
type readerLocation struct {
	Path string
	Line int
}

// pushNavigation remembers where the reader is before it jumps. Consecutive
// jumps from the same place do not grow the stack.
func (a *App) pushNavigation() {
	location, ok := a.currentNavigation()
	if !ok {
		return
	}
	if n := len(a.navBack); n > 0 && a.navBack[n-1] == location {
		return
	}
	a.navBack = append(a.navBack, location)
	if len(a.navBack) > 100 {
		a.navBack = a.navBack[len(a.navBack)-100:]
	}
	a.navForward = nil
}

// currentNavigation is the active reader tab's place.
func (a *App) currentNavigation() (readerLocation, bool) {
	tab := a.readerActive
	if tab == nil {
		return readerLocation{}, false
	}
	path := a.readerTabAbsPath(tab)
	if path == "" {
		return readerLocation{}, false
	}
	line := tab.line
	if tab.state != nil {
		line = tab.state.CursorPos().Line + 1
	}
	return readerLocation{Path: filepath.Clean(path), Line: line}, true
}

// navigateBack opens the place the reader came from, as IntelliJ's back arrow.
func (a *App) navigateBack() {
	n := len(a.navBack)
	if n == 0 {
		return
	}
	location := a.navBack[n-1]
	a.navBack = a.navBack[:n-1]
	if current, ok := a.currentNavigation(); ok {
		a.navForward = append(a.navForward, current)
	}
	a.openLocation(location.Path, location.Line)
}

// navigateForward goes back to a place after navigateBack.
func (a *App) navigateForward() {
	n := len(a.navForward)
	if n == 0 {
		return
	}
	location := a.navForward[n-1]
	a.navForward = a.navForward[:n-1]
	if current, ok := a.currentNavigation(); ok {
		a.navBack = append(a.navBack, current)
	}
	a.openLocation(location.Path, location.Line)
}

// findUsages asks the active file's server where the name at the caret is used,
// as Alt+F7 does in IntelliJ.
func (a *App) findUsages() {
	tab := a.readerActive
	if tab == nil || tab.state == nil || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace == nil || !tab.lspOpen {
		a.ensureReaderLSP(tab)
		if tab.lspWorkspace == nil || !tab.lspOpen {
			a.showLSPNavigationHint(tab)
			return
		}
	}
	a.readerReferences(tab, tab.state, tab.state.Cursor(), false, true)
}

// readerReferences asks the tab's server for the places a name is used and
// shows them in a list. Cmd+click on a declaration and Alt+F7 both land here.
func (a *App) readerReferences(tab *readerTab, state *editor.State, offset int, includeDeclaration, explicit bool) {
	if tab == nil || state == nil || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace == nil || !tab.lspOpen {
		a.ensureReaderLSP(tab)
		if tab.lspWorkspace == nil || !tab.lspOpen {
			if explicit {
				a.showLSPNavigationHint(tab)
			}
			return
		}
	}
	text := state.Buffer.String()
	if offset < 0 || offset > len(text) {
		return
	}
	start, end := wordRangeAt(text, offset)
	if start == end {
		if explicit {
			a.usages = nil
			a.usagesError = t("把光标放在一个名字上再查找使用处。", "Put the caret on a name to find its usages.")
			a.usagesOpen = true
		}
		return
	}
	position := lsp.PositionAt(text, start)
	name := text[start:end]
	client, uri := tab.lspWorkspace.client, tab.lspURI
	version := state.Buffer.Version()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		locations, err := client.References(ctx, uri, position, includeDeclaration)
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				return
			}
			if err != nil {
				if explicit {
					a.usages = nil
					a.usagesError = t("查找使用处失败：", "Could not find usages: ") + err.Error()
					a.usagesOpen = true
				}
				return
			}
			usages := make([]readerUsage, 0, len(locations))
			seen := map[readerUsage]bool{}
			for _, location := range locations {
				path := lsp.PathForURI(location.URI)
				if path == "" {
					continue
				}
				usage := readerUsage{
					Path:   filepath.Clean(path),
					Line:   location.Range.Start.Line + 1,
					Column: location.Range.Start.Character + 1,
				}
				if seen[usage] {
					continue
				}
				seen[usage] = true
				usages = append(usages, usage)
			}
			sort.Slice(usages, func(i, j int) bool {
				if usages[i].Path != usages[j].Path {
					return usages[i].Path < usages[j].Path
				}
				if usages[i].Line != usages[j].Line {
					return usages[i].Line < usages[j].Line
				}
				return usages[i].Column < usages[j].Column
			})
			if !explicit && len(usages) == 0 {
				// A Cmd+click that found neither a definition nor a usage says
				// so in the file's head, rather than doing nothing at all.
				if a.readerActive == tab {
					a.lspHint = t("没有找到定义或使用处。", "No definition or usage found.")
				}
				return
			}
			usageLines(usages, name)
			a.usages = usages
			a.usagesName = name
			a.usagesIndex = 0
			a.usagesError = ""
			a.usagesOpen = true
		})
	}()
}

// openUsage opens one of the places readerReferences found.
func (a *App) openUsage(usage readerUsage) {
	a.pushNavigation()
	a.openLocation(usage.Path, usage.Line)
}

// usagesDialog shows the places the active name is used, as IDEA's usage
// popup does: a card over the code, each row the line of code that uses the
// name, lit where the name is, so the reader picks a place by recognizing the
// code rather than by decoding a path.
func (a *App) usagesDialog() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%s|%s|%d|%v", a.usagesOpen, a.usagesName, a.usagesError, len(a.usages), a.usagesAnchor)
	}, func(string) { a.usagesDialogView() })
}

func (a *App) usagesDialogView() {
	if !a.usagesOpen {
		return
	}
	p := a.palette
	font := a.editorFont()
	title := t("使用处", "Usages")
	if a.usagesName != "" {
		title = a.usagesName + t(" 的用法", " usages")
	}
	ui.PopoverBase(a.usagesAnchor, bindUI(&a.usagesOpen), func(panel ui.Element) {
		panel.Style(style.Width(640), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.Separator), style.Radius(8), style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: 0, Color: style.RGBA(0, 0, 0, 0.16)}), style.Margin(6, 0, 0, 0), style.Overflow(style.Clip))
		ui.Row().Style(style.Padding(8, 10), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Text(title).Style(style.FontSize(12.5), style.TextColor(p.Ink))
			detail := fmt.Sprintf(t("找到 %d 项", "%d usages"), len(a.usages))
			color := p.Faint
			switch {
			case a.usagesError != "":
				detail, color = a.usagesError, p.Red
			case len(a.usages) == 0:
				detail, color = t("没有找到使用处。", "No usages found."), p.Faint
			}
			ui.Text(detail).Style(style.FontSize(11), style.TextColor(color), style.Shrink(1), style.MaxLines(1), style.Ellipsis("…"))
		})
		if len(a.usages) == 0 {
			return
		}
		ui.Box().Style(style.Height(1), style.Background(p.Separator))
		rows := min(len(a.usages), 10)
		// A list fills the chosen row with the theme's accent, so the rows
		// build under a copy of the theme that puts the lavender plate there
		// and keeps the text in ink, as IDEA lights the row it would open.
		listTheme := *a.palette.Theme()
		listTheme.Background = style.Transparent
		listTheme.Accent, listTheme.AccentText = usageSelection(p), p.Ink
		listTheme.SurfaceHover = p.Hover
		listTheme.Radius = 5
		ui.Themed(&listTheme).Style(style.Padding(2, 4)).Children(func() {
			list := listUI(&listStateUI{
				Selected: &a.usagesIndex,
				Key: func(i int) any {
					u := a.usages[i]
					return fmt.Sprintf("%s:%d:%d", u.Path, u.Line, u.Column)
				},
			}, len(a.usages), func(i int) {
				u := a.usages[i]
				row := ui.Row().Style(style.Width(style.Fill), style.Height(26), style.Padding(0, 6), style.Gap(8), style.Align(style.Center))
				row.Children(func() {
					if icon := FileIcon(u.Path, false, false, p.Dark); icon != nil {
						ui.Image(icon).Style(style.Width(14), style.Height(14))
					}
					ui.Text(u.File).Style(style.Width(126), style.FontSize(12.5), style.TextColor(p.Ink), style.MaxLines(1), style.Ellipsis("…"))
					ui.Textf("%d", u.Line).Style(style.Width(38), style.TextAlign(style.End), style.Font(font.Family), style.FontSize(11), style.TextColor(p.Faint))
					// One paragraph, so the space around the name stays where the
					// line has it, and the plate of the name hugs its glyphs.
					ui.RichText(func() {
						ui.Text(u.Before).Style(style.Font(font.Family), style.FontSize(11), style.TextColor(p.Ink))
						ui.Text(u.Match).Style(style.Font(font.Family), style.FontSize(11), style.TextColor(p.Ink),
							style.Background(usageMatch(p)), style.Radius(2))

						ui.Text(u.After).Style(style.Font(font.Family), style.FontSize(11), style.TextColor(p.Ink))
					}).Style(style.Grow(1), style.MinWidth(0), style.MaxLines(1), style.Ellipsis("…"))
				})
				row.OnClick(func() {
					a.usagesOpen = false
					a.openUsage(u)
				})
			}).Style(style.Height(float32(rows)*26 + 6)).AutoFocus()
			list.OnShortcut(0, ui.KeyEnter, func() {
				if a.usagesIndex >= 0 && a.usagesIndex < len(a.usages) {
					usage := a.usages[a.usagesIndex]
					a.usagesOpen = false
					a.openUsage(usage)
				}
			})
		})
	})
}

// UsageForRender is one usage the render harness lists: a place the name is
// used. Column may be left at 0; usageLines falls back to the first match on
// the line.
type UsageForRender struct {
	Path   string
	Line   int
	Column int
}

// ShowUsagesForRender opens the usage popup over the reader for the render
// check, with the places given instead of the ones a language server would
// return.
func (a *App) ShowUsagesForRender(name string, places []UsageForRender) {
	usages := make([]readerUsage, 0, len(places))
	for _, p := range places {
		usages = append(usages, readerUsage{Path: p.Path, Line: p.Line, Column: p.Column})
	}
	usageLines(usages, name)
	a.usages = usages
	a.usagesName = name
	a.usagesIndex = 0
	a.usagesError = ""
	a.usagesOpen = true
	// The popup opens by the caret: a frame of it says more where the caret is
	// on one of the places it lists, as it is when a Cmd+click opens it.
	if tab := a.readerActive; tab != nil && tab.state != nil {
		path := a.readerTabAbsPath(tab)
		for _, usage := range usages {
			if usagePath, err := filepath.Abs(usage.Path); err == nil && usagePath == path {
				line := usage.Line - 1
				tab.state.GoTo(editor.Pos{Line: line, Col: usage.Column - 1})
				tab.state.ScrollTo(max(line-5, 0))
				break
			}
		}
	}
}

// CloseUsagesForRender closes the usage popup the render harness opened.
func (a *App) CloseUsagesForRender() {
	a.usagesOpen = false
}

// usageLines fills in how the usage popup shows each usage: the file's name
// and the line of code, split at the name found. The language server gives a
// place, not its text, so the files are read once here.
func usageLines(usages []readerUsage, name string) {
	files := map[string][]string{}
	for i := range usages {
		u := &usages[i]
		u.File = filepath.Base(u.Path)
		lines, read := files[u.Path]
		if !read {
			if data, err := os.ReadFile(u.Path); err == nil {
				lines = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			}
			files[u.Path] = lines
		}
		if u.Line < 1 || u.Line > len(lines) || name == "" {
			continue
		}
		line := strings.TrimRight(lines[u.Line-1], "\r")
		offset := lsp.ByteColumn(line, u.Column-1)
		end := offset + len(name)
		if offset > len(line) || end > len(line) || line[offset:end] != name {
			at := strings.Index(line, name)
			if at < 0 {
				continue
			}
			offset, end = at, at+len(name)
		}
		expand := func(s string) string { return strings.ReplaceAll(s, "\t", "    ") }
		u.Before, u.Match, u.After = expand(line[:offset]), expand(line[offset:end]), expand(line[end:])
	}
}

// usageSelection is the plate of the chosen usage row, as IDEA lights the
// row it would open.
func usageSelection(p Palette) style.Color {
	if p.Dark {
		return style.RGBA(96, 128, 255, 0.26)
	}
	return style.RGBA(46, 91, 255, 0.12)
}

// usageMatch is the mark on the name inside the row's line of code.
func usageMatch(p Palette) style.Color {
	if p.Dark {
		return style.RGBA(255, 176, 32, 0.30)
	}
	return style.RGBA(255, 176, 32, 0.40)
}

// usageLabel shows a usage's path relative to the project when it is inside it.
func (a *App) usageLabel(usage readerUsage) string {
	if project, ok := a.project(a.activeProject); ok {
		if rel, err := filepath.Rel(project.Path, usage.Path); err == nil && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return filepath.ToSlash(rel)
		}
	}
	return shorten(usage.Path)
}

// beginRename opens the rename field with the name under the caret, as
// Shift+F6 does in IntelliJ.
func (a *App) beginSymbolRename() {
	tab := a.readerActive
	if tab == nil || tab.state == nil || tab.external || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace == nil || !tab.lspOpen {
		a.ensureReaderLSP(tab)
		return
	}
	text := tab.state.Buffer.String()
	offset := tab.state.Cursor()
	start, end := wordRangeAt(text, offset)
	if start == end {
		return
	}
	a.renameTab = tab
	a.renameState = tab.state
	a.renameOffset = start
	a.renameDraft = text[start:end]
	a.renameBusy = false
	a.renameStatus = ""
	a.renameFailed = false
	a.renameOpen = true
}

// renameSymbolDialog edits the name and asks the server for the rename.
func (a *App) renameSymbolDialog() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%t|%t|%s", a.renameOpen, a.renameBusy, a.renameFailed, a.renameStatus)
	}, func(string) { a.renameSymbolDialogView() })
}

func (a *App) renameSymbolDialogView() {
	if !a.renameOpen {
		return
	}
	p := a.palette
	modalUI(&a.renameOpen, func() {
		ui.Column().Style(style.Width(420), style.Gap(10)).Children(func() {
			ui.Text(t("重命名符号", "Rename symbol")).Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(p.Ink))
			ui.Text(t("输入新的名称。", "Enter the new name.")).Style(style.FontSize(11), style.TextColor(p.Muted))
			ui.TextInput(bindUI(&a.renameDraft)).OnSubmit(func() {
				if !a.renameBusy {
					a.commitSymbolRename()
				}
			}).AutoFocus().Style(style.Width(style.Fill))

			if a.renameStatus != "" {
				color := p.Muted
				if a.renameFailed {
					color = p.Red
				}
				ui.Text(a.renameStatus).Style(style.FontSize(11), style.TextColor(color))
			}
			ui.Row().Style(style.Gap(8), style.Justify(style.End)).Children(func() {
				if a.renameBusy {
					ui.Text(t("正在重命名…", "Renaming…")).Style(style.FontSize(11), style.TextColor(p.Muted))
					return
				}
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					a.renameOpen = false
				})
				ui.PrimaryButton(t("重命名", "Rename")).OnClick(a.commitSymbolRename)
			})
		})
	})
	if !a.renameOpen && !a.renameBusy {
		a.renameTab = nil
		a.renameState = nil
		a.renameOffset = 0
		a.renameStatus = ""
		a.renameFailed = false
	}
}

// commitRename asks the server for the edits that rename the symbol, then
// applies them to open buffers and files on disk.
func (a *App) commitSymbolRename() {
	if a.renameBusy {
		return
	}
	tab, state := a.renameTab, a.renameState
	name := strings.TrimSpace(a.renameDraft)
	if name == "" {
		a.renameFailed = true
		a.renameStatus = t("名称不能为空。", "The name cannot be empty.")
		return
	}
	if tab == nil || state == nil || !a.readerTabOpen(tab) {
		a.renameFailed = true
		a.renameStatus = t("文件已经关闭，无法重命名。", "The file is closed; it cannot be renamed.")
		return
	}
	if tab.lspWorkspace == nil || !tab.lspOpen || state.Buffer.Version() != tab.lspVersion {
		a.renameFailed = true
		a.renameStatus = t("请先保存文件并等语言服务同步后再重命名。", "Save the file and wait for the language server before renaming.")
		return
	}
	text := state.Buffer.String()
	offset := a.renameOffset
	if offset < 0 || offset > len(text) {
		a.renameFailed = true
		a.renameStatus = t("光标位置无效。", "The caret position is invalid.")
		return
	}
	position := lsp.PositionAt(text, offset)
	client, uri := tab.lspWorkspace.client, tab.lspURI
	version := state.Buffer.Version()
	a.renameBusy = true
	a.renameFailed = false
	a.renameStatus = t("正在重命名…", "Renaming…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		edit, err := client.Rename(ctx, uri, position, name)
		if err != nil {
			a.post(func() {
				a.renameBusy = false
				a.renameFailed = true
				a.renameStatus = t("重命名失败：", "Rename failed: ") + err.Error()
			})
			return
		}
		a.post(func() {
			a.renameBusy = false
			if tab.state != state || !a.readerTabOpen(tab) {
				a.renameOpen = false
				a.renameStatus = ""
				return
			}
			if state.Buffer.Version() != version {
				a.renameFailed = true
				a.renameStatus = t("文件在重命名期间被修改，未应用。", "The file changed during the rename; nothing was applied.")
				return
			}
			count, err := a.applyWorkspaceEdit(edit)
			if err != nil {
				a.renameFailed = true
				a.renameStatus = t("应用重命名失败：", "Could not apply the rename: ") + err.Error()
				return
			}
			if count == 0 {
				a.renameFailed = true
				a.renameStatus = t("没有找到可重命名的位置。", "No places to rename were found.")
				return
			}
			a.renameOpen = false
			a.renameStatus = ""
			a.status = fmt.Sprintf(t("已重命名 %d 处", "Renamed %d places"), count)
		})
	}()
}

// applyWorkspaceEdit applies a rename's edits to open buffers and files on
// disk. Every file's text is computed before anything is written, so a failed
// read leaves all of them untouched.
func (a *App) applyWorkspaceEdit(edit lsp.WorkspaceEdit) (int, error) {
	edits := map[string][]lsp.TextEdit{}
	for uri, list := range edit.Changes {
		path := lsp.PathForURI(uri)
		if path == "" {
			continue
		}
		edits[filepath.Clean(path)] = append(edits[filepath.Clean(path)], list...)
	}
	for _, document := range edit.DocumentChanges {
		path := lsp.PathForURI(document.TextDocument.URI)
		if path == "" {
			continue
		}
		edits[filepath.Clean(path)] = append(edits[filepath.Clean(path)], document.Edits...)
	}
	if len(edits) == 0 {
		return 0, nil
	}

	type change struct {
		tab    *readerTab
		path   string
		text   string
		result string
	}
	changes := make([]change, 0, len(edits))
	paths := make([]string, 0, len(edits))
	for path := range edits {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		tab := a.readerTabForPath(path)
		if tab != nil && tab.external {
			return 0, fmt.Errorf("%s %s", tab.path, t("是只读文件，重命名已取消。", "is read only; the rename was cancelled."))
		}
		if project, ok := a.project(a.activeProject); ok {
			rel, err := filepath.Rel(project.Path, path)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return 0, fmt.Errorf("%s %s", path, t("在项目外，重命名已取消。", "is outside the project; the rename was cancelled."))
			}
		}
		var text string
		if tab != nil && tab.state != nil {
			if tab.state.Buffer.Version() != tab.saved {
				return 0, fmt.Errorf("%s %s", tab.path, t("有未保存的修改，请先保存。", "has unsaved changes; save it first."))
			}
			if tab.lspOpen && tab.state.Buffer.Version() != tab.lspVersion {
				return 0, fmt.Errorf("%s %s", tab.path, t("还没有和语言服务同步。", "is not synced with the language server yet."))
			}
			text = tab.state.Buffer.String()
		} else {
			data, err := os.ReadFile(path)
			if err != nil {
				return 0, err
			}
			text = string(data)
		}
		result, ok := applyTextEdits(text, edits[path])
		if !ok {
			return 0, fmt.Errorf("%s: %s", path, t("语言服务返回了无效的编辑。", "the language server returned an invalid edit."))
		}
		changes = append(changes, change{tab: tab, path: path, text: text, result: result})
	}

	count := 0
	for _, change := range changes {
		count += len(edits[change.path])
		if change.tab != nil && change.tab.state != nil {
			buffer := change.tab.state.Buffer
			buffer.Transact(func() {
				buffer.Edit(editor.Edit{Start: 0, End: len(change.text), Text: change.result})
			})
			if !change.tab.external {
				a.saveReaderTab(change.tab)
				continue
			}
		}
		info, err := os.Stat(change.path)
		mode := os.FileMode(0o644)
		if err == nil {
			mode = info.Mode().Perm()
		}
		if err := os.WriteFile(change.path, []byte(change.result), mode); err != nil {
			return count, err
		}
	}
	return count, nil
}

// readerTabForPath finds the open tab for an absolute path.
func (a *App) readerTabForPath(path string) *readerTab {
	path = filepath.Clean(path)
	for _, tab := range a.readerTabs {
		if tab.state == nil {
			continue
		}
		if filepath.Clean(a.readerTabAbsPath(tab)) == path {
			return tab
		}
	}
	return nil
}

// applyTextEdits applies edits to text, from the end for their offsets to stay
// valid. It reports false when an edit is outside the text.
func applyTextEdits(text string, edits []lsp.TextEdit) (string, bool) {
	sorted := make([]lsp.TextEdit, len(edits))
	copy(sorted, edits)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Range.Start.Line != sorted[j].Range.Start.Line {
			return sorted[i].Range.Start.Line > sorted[j].Range.Start.Line
		}
		return sorted[i].Range.Start.Character > sorted[j].Range.Start.Character
	})
	for _, edit := range sorted {
		start := lsp.OffsetAt(text, edit.Range.Start)
		end := lsp.OffsetAt(text, edit.Range.End)
		if start < 0 || end > len(text) || start > end {
			return "", false
		}
		text = text[:start] + edit.NewText + text[end:]
	}
	return text, true
}
