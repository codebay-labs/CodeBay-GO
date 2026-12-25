package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

const (
	agentInspectorOverview = ""
	agentInspectorDiff     = "diff"
	agentInspectorFile     = "file"
)

// agentInspectorKind reports which side-inspector face an Agent tab currently
// shows: "diff", "file", or "" (overview). Setting agentSplitDiffPath directly
// (e.g. in snapshot fixtures) implies "diff".
func agentInspectorKind(tab *Tab) string {
	if tab == nil || !tab.IsAgent() {
		return agentInspectorOverview
	}
	switch tab.agentInspectorMode {
	case agentInspectorDiff:
		if tab.agentSplitDiffPath != "" || tab.agentSplitDiffBusy || tab.agentSplitDiffErr != "" || len(tab.agentChanges) > 0 {
			return agentInspectorDiff
		}
	case agentInspectorFile:
		if tab.agentPreviewPath != "" {
			return agentInspectorFile
		}
	}
	if tab.agentInspectorMode == "" && tab.agentSplitDiffPath != "" {
		return agentInspectorDiff
	}
	return agentInspectorOverview
}

// activeInspectorTab returns the active Agent tab when its right-side Inspector
// (Diff or File preview) is open in side-by-side mode.
func (a *App) activeInspectorTab() *Tab {
	if a.mode() != workspace.Agent || a.frontKind() != "run" {
		return nil
	}
	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.IsAgent() || tab.agentInspectorExpanded {
		return nil
	}
	if agentInspectorKind(tab) != agentInspectorOverview {
		return tab
	}
	return nil
}

// activeExpandedInspectorTab returns the active Agent tab when its Inspector is
// temporarily expanded over the full Agent canvas.
func (a *App) activeExpandedInspectorTab() *Tab {
	if a.mode() != workspace.Agent || a.frontKind() != "run" {
		return nil
	}
	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.IsAgent() || !tab.agentInspectorExpanded {
		return nil
	}
	if agentInspectorKind(tab) != agentInspectorOverview {
		return tab
	}
	return nil
}

// agentOpenInspectorFile opens a read-only file preview inside the Agent tab's
// right-side Inspector, keeping the conversation visible and jumping to line
// (1-based; 0 means top) when supplied.
func (a *App) agentOpenInspectorFile(tab *Tab, path string, line int) {
	if tab == nil || strings.TrimSpace(path) == "" {
		return
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	path = strings.TrimPrefix(strings.TrimSpace(path), "file://")
	if strings.Contains(path, "...") || strings.Contains(path, "…") {
		if expanded, ok := agentExpandElidedPath(tab, path); ok {
			path = expanded
		}
	}
	dir := tab.WorkspacePath
	if dir == "" {
		dir = project.Path
	}
	if a.mode() == workspace.Code {
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		a.agentPromoteToCode(tab, path, line)
		return
	}
	rel, external := agentRepoRelPath(dir, path)

	if a.dockCollapsed {
		tab.agentSplitHadDock = true
		a.dockCollapsed = false
	}
	tab.agentInspectorMode = agentInspectorFile
	if tab.agentSplitDiffWidth <= 0 {
		tab.agentSplitDiffWidth = 460
	}

	// Track recent previewed paths for quick hopping inside this Agent session.
	displayKey := rel
	if external {
		displayKey = path
	}
	recent := make([]string, 0, min(len(tab.agentPreviewRecent)+1, 12))
	recent = append(recent, displayKey)
	for _, prev := range tab.agentPreviewRecent {
		if prev != displayKey && len(recent) < 12 {
			recent = append(recent, prev)
		}
	}
	tab.agentPreviewRecent = recent

	sameFile := tab.agentPreviewPath == path && tab.agentPreviewRel == rel && tab.agentPreviewExternal == external && !tab.agentPreviewBusy && tab.agentPreviewErr == "" && (tab.agentPreviewText.Text != "" || tab.agentPreviewImage != nil)
	tab.agentPreviewPath = path
	tab.agentPreviewRel = rel
	tab.agentPreviewExternal = external
	tab.agentPreviewLine = line
	if sameFile {
		if tab.agentPreviewEditor != nil && line > 0 {
			a.agentApplyPreviewLine(tab, tab.agentPreviewEditor)
		}
		return
	}

	tab.agentPreviewMD = isMarkdownPath(path)
	tab.agentPreviewText = files.Text{}
	tab.agentPreviewImage = nil
	tab.agentPreviewErr = ""
	tab.agentPreviewBusy = true
	tab.agentPreviewEditor = nil
	tab.agentPreviewEditorKey = ""

	if isImagePath(path) {
		go a.loadAgentInspectorImage(tab, project.ID, dir, path, rel, external)
		return
	}
	if external {
		go func() {
			data, err := os.ReadFile(path)
			a.post(func() {
				if tab.agentPreviewPath != path {
					return
				}
				tab.agentPreviewBusy = false
				if err != nil {
					tab.agentPreviewErr = err.Error()
					return
				}
				tab.agentPreviewText = externalText(path, data)
				tab.agentPreviewEditor = nil
			})
		}()
		return
	}

	// Stale-while-revalidate for remote projects.
	if project.Remote != "" && a.remoteCache != nil {
		if raw, ok := a.remoteCache.Get("file", project.ID+":"+rel); ok {
			tab.agentPreviewText = files.Text{Path: rel, Text: raw, Bytes: len(raw), Lines: strings.Count(raw, "\n") + 1}
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if project.Remote != "" {
			if _, err := a.ensureRemoteBackend(project.Remote); err != nil {
				a.post(func() {
					if tab.agentPreviewPath != path {
						return
					}
					tab.agentPreviewBusy = false
					tab.agentPreviewErr = err.Error()
				})
				return
			}
		}
		text, err := a.filesFor(project.ID).Read(ctx, dir, rel)
		a.post(func() {
			if tab.agentPreviewPath != path {
				return
			}
			tab.agentPreviewBusy = false
			if err != nil {
				tab.agentPreviewErr = err.Error()
				return
			}
			if project.Remote != "" && !text.Binary && a.remoteCache != nil {
				a.remoteCache.Put("file", project.ID+":"+rel, text.Text)
			}
			tab.agentPreviewText = text
			tab.agentPreviewErr = ""
			tab.agentPreviewEditor = nil
		})
	}()
}

func (a *App) loadAgentInspectorImage(tab *Tab, projectID, dir, path, rel string, external bool) {
	full := path
	if !external {
		full = filepath.Join(dir, rel)
	}
	var data []byte
	var err error
	if !external {
		if p, ok := a.project(projectID); ok && p.Remote != "" {
			data, err = a.readRemoteImage(p, rel)
		} else {
			data, err = os.ReadFile(full)
		}
	} else {
		data, err = os.ReadFile(full)
	}
	if err != nil {
		a.post(func() {
			if tab.agentPreviewPath != path {
				return
			}
			tab.agentPreviewBusy = false
			tab.agentPreviewErr = err.Error()
		})
		return
	}
	src, err := ui.DecodeImage(data)
	a.post(func() {
		if tab.agentPreviewPath != path {
			return
		}
		tab.agentPreviewBusy = false
		if err != nil {
			tab.agentPreviewErr = t("无法解码图片：", "Could not decode image: ") + err.Error()
			return
		}
		tab.agentPreviewImage = src
	})
}

// agentCloseInspector returns the right dock to the default overview face and
// collapses any full-width overlay.
func (a *App) agentCloseInspector(tab *Tab) {
	if tab == nil {
		return
	}
	tab.agentInspectorMode = agentInspectorOverview
	tab.agentInspectorExpanded = false
	a.agentCloseSplitDiff(tab)
}

// agentPromoteToCode promotes the Agent Inspector's current file (or diff file)
// into an editable Code group tab and leaves a return anchor back to this Agent
// session.
func (a *App) agentPromoteToCode(tab *Tab, path string, line int) {
	if tab == nil || strings.TrimSpace(path) == "" {
		return
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	tab.agentInspectorExpanded = false
	path = strings.TrimPrefix(strings.TrimSpace(path), "file://")
	rel, external := agentRepoRelPath(project.Path, path)
	a.jumpToMode(workspace.Code, t("返回 Agent", "Back to Agent"))
	lineIdx := max(line-1, 0)
	if external {
		rt := a.openReaderTab(tab.ProjectID, path, true)
		if rt != nil {
			rt.line = lineIdx
		}
		a.previewLine = line
		a.readerFocus = true
		return
	}
	a.openPreviewAt(tab.ProjectID, rel, line)
}

// agentPromoteToGit promotes the Agent Inspector's current diff into a full Git
// group diff tab and leaves a return anchor back to this Agent session.
func (a *App) agentPromoteToGit(tab *Tab, path, area string) {
	if tab == nil || strings.TrimSpace(path) == "" {
		return
	}
	tab.agentInspectorExpanded = false
	a.jumpToMode(workspace.Git, t("返回 Agent", "Back to Agent"))
	if tab.agentSplitDiff != nil {
		if project, ok := a.project(tab.ProjectID); ok {
			dir := tab.WorkspacePath
			if dir == "" {
				dir = project.Path
			}
			if _, external := agentRepoRelPath(dir, path); external {
				a.openInlineDiff(project, path, tab.agentSplitDiff)
				return
			}
		}
	}
	a.agentOpenGitDiffTab(tab, path, area)
}

// agentInspectorSwitcher draws the compact Overview / Diff / File mode bar at
// the top of an Agent tab's right dock so switching between session overview,
// diffs, and file previews never leaves the conversation.
func (a *App) agentInspectorSwitcher(tab *Tab) {
	if tab == nil || !tab.IsAgent() {
		return
	}
	p := a.palette
	st := a.dockSt()
	kind := agentInspectorKind(tab)
	hasDiff := len(tab.agentChanges) > 0 || tab.agentSplitDiffPath != ""
	hasFile := tab.agentPreviewPath != ""
	if !hasDiff && !hasFile {
		return
	}
	isTop := st.headClose
	row := ui.Row().Style(s.Height(dockRowHeight), s.Align(s.Center), s.Gap(4))
	if isTop {
		row.DragWindow()
	}
	row.Children(func() {
		ui.Row().Style(s.Padding(2), s.Gap(2), s.Radius(7), s.Background(p.Chip), s.Align(s.Center)).Children(func() {
			type seg struct {
				id    string
				label string
			}
			segs := []seg{{agentInspectorOverview, t("概览", "Overview")}}
			if hasDiff {
				lbl := "Diff"
				if len(tab.agentChanges) > 0 {
					lbl = fmt.Sprintf("Diff (%d)", len(tab.agentChanges))
				}
				segs = append(segs, seg{agentInspectorDiff, lbl})
			}
			if hasFile {
				segs = append(segs, seg{agentInspectorFile, t("文件", "File")})
			}
			for _, sg := range segs {
				sg := sg
				active := kind == sg.id
				btn := ui.ButtonBase().Style(s.Height(22), s.Padding(0, 8), s.Radius(5)).Label(sg.label)
				switch {
				case active:
					btn.Style(s.Background(p.Tile))
				default:
					btn.Style(s.Hover(s.Background(p.Hover)))
				}
				ink := p.Muted
				if active {
					ink = p.Ink
				}
				btn.Children(func() {
					txt := ui.Text(sg.label).Style(s.FontSize(10.5), s.TextColor(ink), s.SingleLine(true))
					if active {
						txt.Style(s.FontWeight(500))
					}
				})
				btn.OnClick(func() {
					switch sg.id {
					case agentInspectorOverview:
						tab.agentInspectorMode = agentInspectorOverview
						tab.agentInspectorExpanded = false
					case agentInspectorDiff:
						tab.agentInspectorMode = agentInspectorDiff
						if tab.agentSplitDiffPath == "" && len(tab.agentChanges) > 0 {
							f := tab.agentChanges[0]
							a.agentOpenSplitDiff(tab, f.Path, f.Area)
						}
					case agentInspectorFile:
						tab.agentInspectorMode = agentInspectorFile
					}
				})
			}
		})
		ui.Spacer()
		if kind != agentInspectorOverview {
			a.iconButton("columns", t("展开全宽视图", "Expand full width"), func() {
				tab.agentInspectorExpanded = true
			}).Style(s.MinWidth(0))
		}
		if st.headClose {
			st.headClose = false
			a.dockCloseButton()
		}
	})
}

// agentExpandedInspectorView renders the temporary full-width Agent Inspector
// overlay inside the Agent workspace with a clear return bar back to the chat.
func (a *App) agentExpandedInspectorView(tab *Tab) {
	p := a.palette
	kind := agentInspectorKind(tab)
	title := tab.Title
	if title == "" {
		title = tab.AgentName
	}
	if title == "" {
		title = t("当前会话", "Session")
	}

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(0, 14, 10, 14), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Height(38), s.Align(s.Center), s.Gap(8)).Children(func() {
			back := ui.ButtonBase().Style(s.Height(26), s.Padding(0, 9), s.Radius(6), s.Background(p.Chip)).
				Label(t("返回会话", "Back to chat")).Tooltip(t("返回对话 (Esc)", "Back to conversation (Esc)"))
			back.Style(s.Hover(s.Background(p.ChipHover)))
			back.Children(func() {
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
					if svg := Chrome("chevron-left"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Brand))
					}
					ui.Text(t("返回「", "Back to \"")+title+t("」", "\"")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Brand), s.MaxWidth(220), s.SingleLine(true), s.Ellipsis("…"))
					ui.Text("Esc").Style(s.Font(homeMonoFont), s.FontSize(9.5), s.TextColor(p.Faint))
				})
			})
			back.OnClick(func() {
				tab.agentInspectorExpanded = false
			})

			// Allow switching between Diff and File while expanded.
			hasDiff := len(tab.agentChanges) > 0 || tab.agentSplitDiffPath != ""
			hasFile := tab.agentPreviewPath != ""
			if hasDiff && hasFile {
				ui.Row().Style(s.Padding(2), s.Gap(2), s.Radius(7), s.Background(p.Chip), s.Align(s.Center)).Children(func() {
					for _, sg := range []struct{ id, label string }{
						{agentInspectorDiff, "Diff"},
						{agentInspectorFile, t("文件预览", "File Preview")},
					} {
						sg := sg
						active := kind == sg.id
						b := ui.ButtonBase().Style(s.Height(22), s.Padding(0, 8), s.Radius(5)).Label(sg.label)
						if active {
							b.Style(s.Background(p.Tile))
						} else {
							b.Style(s.Hover(s.Background(p.Hover)))
						}
						ink := p.Muted
						if active {
							ink = p.Ink
						}
						b.Children(func() {
							ui.Text(sg.label).Style(s.FontSize(10.5), s.TextColor(ink))
						})
						b.OnClick(func() {
							tab.agentInspectorMode = sg.id
							if sg.id == agentInspectorDiff && tab.agentSplitDiffPath == "" && len(tab.agentChanges) > 0 {
								f := tab.agentChanges[0]
								a.agentOpenSplitDiff(tab, f.Path, f.Area)
							}
						})
					}
				})
			}

			ui.Spacer()

			collapse := ui.Button(t("收起回侧栏", "Dock to Side")).Style(s.FontSize(11), s.Height(26))
			collapse.OnClick(func() {
				tab.agentInspectorExpanded = false
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Separator))

		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(6)).Children(func() {
			switch kind {
			case agentInspectorFile:
				a.agentInspectorFileFace(tab, true)
			default:
				a.agentSplitDiffFaceBody(tab, true)
			}
		})
	})
}

// agentInspectorFileFace renders the read-only file preview face for an Agent
// tab, either in the right dock (expanded=false) or full-width overlay.
func (a *App) agentInspectorFileFace(tab *Tab, expanded bool) {
	p := a.palette
	displayPath := tab.agentPreviewRel
	if tab.agentPreviewExternal || displayPath == "" {
		displayPath = tab.agentPreviewPath
	}
	title := filepath.Base(displayPath)
	if title == "" || title == "." {
		title = displayPath
	}

	ui.Row().Style(s.Height(30), s.Align(s.Center), s.Gap(6)).Children(func() {
		if svg := FileIcon(displayPath, false, false, p.Dark); svg != nil {
			ui.Image(svg).Style(s.Width(14), s.Height(14))
		}
		ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(displayPath)
		if tab.agentPreviewLine > 0 {
			ui.Row().Style(s.Height(18), s.Padding(0, 5), s.Radius(4), s.Background(p.Chip), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Textf(":%d", tab.agentPreviewLine).Style(s.Font(homeMonoFont), s.FontSize(9.5), s.TextColor(p.Brand))
			})
		}
		ui.Row().Style(s.Height(18), s.Padding(0, 5), s.Radius(4), s.Background(p.Chip), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text(t("只读", "Read-only")).Style(s.FontSize(9.5), s.TextColor(p.Faint))
		})
		if len(tab.agentPreviewRecent) > 1 {
			recBtn := ui.ButtonBase().Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.NoShrink(true)).
				Label(t("最近预览", "Recent previews")).Tooltip(t("切换最近预览的文件", "Switch recently previewed files"))
			recBtn.Style(s.Hover(s.Background(p.Hover)))
			recBtn.Children(func() {
				ui.Textf("%d ▾", len(tab.agentPreviewRecent)).Style(s.FontSize(10), s.TextColor(p.Muted))
			})
			recBtn.PopoverMenuButton(func(m *ui.Menu) {
				for _, rp := range tab.agentPreviewRecent {
					rp := rp
					m.Item(rp).Checked(rp == displayPath).OnClick(func() {
						a.agentOpenInspectorFile(tab, rp, 0)
					})
				}
			}, ui.PopoverMenuButtonOptions{
				Placement: ui.Placement{Side: ui.SideBottom, Align: s.End},
			})
		}
		ui.Spacer()
		if isMarkdownPath(displayPath) && tab.agentPreviewText.Text != "" {
			mdLbl := t("源码", "Source")
			if !tab.agentPreviewMD {
				mdLbl = t("渲染", "Preview")
			}
			ui.Button(mdLbl).Style(s.FontSize(10), s.Height(22)).OnClick(func() {
				tab.agentPreviewMD = !tab.agentPreviewMD
			})
		}
		editBtn := ui.Button(t("在 Code 中编辑 ↗", "Edit in Code ↗")).Style(s.FontSize(10.5), s.Height(24))
		editBtn.OnClick(func() {
			a.agentPromoteToCode(tab, tab.agentPreviewPath, tab.agentPreviewLine)
		})
	})
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		switch {
		case tab.agentPreviewErr != "":
			ui.Column().Style(s.Padding(12), s.Gap(8)).Children(func() {
				ui.Text(tab.agentPreviewErr).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(4))
			})
		case tab.agentPreviewImage != nil:
			ui.Image(func() ui.ImageSource { return tab.agentPreviewImage }).Fit(ui.Contain).Style(s.Grow(1), s.Padding(12))
		case tab.agentPreviewBusy && tab.agentPreviewText.Text == "":
			ui.Text(t("读取文件…", "Loading file…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(12))
		case tab.agentPreviewText.Binary:
			ui.Text(t("二进制文件，无法文本预览。", "Binary file; no text preview available.")).Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(12))
		case isCSVPath(displayPath) && tab.agentPreviewText.Text != "":
			csvTable(displayPath, tab.agentPreviewText.Text)
		case isMarkdownPath(displayPath) && tab.agentPreviewMD && tab.agentPreviewText.Text != "":
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(14, 18)).Children(func() {
					markdown.View(tab.agentPreviewText.Text, &markdown.Options{
						Theme: a.markdownTheme(),
						OnLink: func(url string) {
							a.agentOpenInspectorLink(tab, url)
						},
					})
				})
			})
		default:
			st := a.agentInspectorFileEditor(tab, displayPath)
			editor.View(st).Style(s.Grow(1), s.Height(s.Fill))
		}
	})

	// Compact footer path & stats.
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
	ui.Row().Style(s.Height(22), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(displayPath).Style(s.Font(homeMonoFont), s.FontSize(9.5), s.TextColor(p.Faint), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
		if tab.agentPreviewText.Lines > 0 {
			ui.Textf(t("%d 行", "%d lines"), tab.agentPreviewText.Lines).Style(s.FontSize(9.5), s.TextColor(p.Faint), s.NoShrink(true))
		}
	})
	_ = expanded
}

func (a *App) agentOpenInspectorLink(tab *Tab, url string) {
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
		a.openPreviewLink(url)
		return
	}
	if tab.agentPreviewRel != "" && !filepath.IsAbs(url) {
		dir := filepath.Dir(tab.agentPreviewRel)
		if dir != "." && dir != "" {
			url = filepath.ToSlash(filepath.Join(dir, url))
		}
	}
	a.agentOpenInspectorFile(tab, url, 0)
}

func (a *App) agentInspectorFileEditor(tab *Tab, displayPath string) *editor.State {
	key := displayPath + "\x00" + fmt.Sprint(tab.agentPreviewText.Bytes)
	if tab.agentPreviewEditor == nil || tab.agentPreviewEditorKey != key {
		st := &editor.State{
			Buffer:   editor.NewBuffer(tab.agentPreviewText.Text),
			SoftWrap: true,
			ReadOnly: true,
		}
		if lang := editor.LanguageFor(filepath.Base(displayPath)); lang != nil {
			st.Buffer.SetLanguage(lang)
		}
		tab.agentPreviewEditor = st
		tab.agentPreviewEditorKey = key
		a.agentApplyPreviewLine(tab, st)
	}
	st := tab.agentPreviewEditor
	a.applyEditorOptions(st)
	st.Theme = a.readOnlyEditorTheme()
	st.ReadOnly = true
	return st
}

func (a *App) agentApplyPreviewLine(tab *Tab, st *editor.State) {
	if tab.agentPreviewLine <= 0 {
		st.LineBackgrounds = nil
		return
	}
	lineIdx := tab.agentPreviewLine - 1
	if last := max(tab.agentPreviewText.Lines-1, 0); lineIdx > last {
		lineIdx = last
	}
	if lineIdx < 0 {
		lineIdx = 0
	}
	st.GoTo(editor.Pos{Line: lineIdx})
	st.LineBackgrounds = []editor.LineBackground{{
		First: lineIdx,
		Last:  lineIdx,
		Color: a.palette.Amber.Alpha(0.18),
	}}
}
