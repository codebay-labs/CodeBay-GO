package app

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// readerSet is one project's open files while another project is in front.
// The tabs themselves move here: a buffer with unsaved edits must survive a
// project switch, so it is parked, never rebuilt from disk.
type readerSet struct {
	tabs   []*readerTab
	active *readerTab
	empty  bool
}

// mode reads the work mode, treating an App built without New as agent mode.
func (a *App) mode() workspace.Mode {
	if !a.activeMode.Valid() {
		return workspace.Agent
	}
	return a.activeMode
}

// switchMode changes the window's work mode. It only changes which Activity
// Rail group is drawn: terminals keep running, editor buffers keep their edits,
// a language server stays attached, and the Git workbench keeps its repositories
// and log.
func (a *App) switchMode(mode workspace.Mode) {
	if !mode.Valid() || mode == a.mode() {
		return
	}
	if a.mode() == workspace.Channels && mode != workspace.Channels {
		a.closeDeliverablePreview()
	}
	a.returnTo = returnAnchor{}
	a.captureWorkspace(a.activeProject)
	a.modeFace[int(a.mode())] = a.dockFace
	a.editorExpanded = false
	a.activeMode = mode
	if mode == workspace.Code || mode == workspace.Git {
		a.studioLastMode = mode
	}
	defer a.refreshModel()
	a.dockFace = a.modeFace[int(mode)]
	a.ensureModeState()
	a.saveWorkspaces()
}

// jumpToMode switches to target while remembering the origin mode (and active
// Agent session) so the destination tab strip offers a one-click return pill.
func (a *App) jumpToMode(target workspace.Mode, label string) {
	if !target.Valid() {
		return
	}
	origin := a.mode()
	if origin == target {
		return
	}
	anchor := returnAnchor{
		active: true,
		mode:   origin,
		label:  label,
	}
	if origin == workspace.Code {
		anchor.reader = a.readerActive
	}
	if origin == workspace.Agent {
		anchor.tabID = a.activeTab
	}
	a.switchMode(target)
	a.returnTo = anchor
}

// returnFromAnchor restores the mode (and project / Agent tab) recorded by jumpToMode.
func (a *App) returnFromAnchor() {
	if !a.returnTo.active {
		return
	}
	anchor := a.returnTo
	a.returnTo = returnAnchor{}
	if anchor.projectID != "" && anchor.projectID != a.activeProject {
		a.switchProject(anchor.projectID)
	}
	if anchor.mode != a.mode() {
		a.switchMode(anchor.mode)
	}
	if anchor.mode == workspace.Code && anchor.reader != nil && a.readerTabOpen(anchor.reader) {
		a.activateReaderTab(anchor.reader)
	}
	if anchor.mode == workspace.Agent && anchor.tabID != "" && a.runs != nil && a.runs.Get(anchor.tabID) != nil {
		a.setActiveRun(anchor.tabID)
	}
}

// ensureModeState prepares what the active Activity Rail group needs when
// activated. Each mode owns its own tab group, so background tabs stay intact.
func (a *App) ensureModeState() {
	switch a.mode() {
	case workspace.Git:
		if !a.workbenchOpen && a.frontKind() == "" {
			a.openWorkbenchTab()
		} else if !a.workbenchOpen {
			a.workbenchOpen = true
		}
	case workspace.Code:
		a.ensureCodeFiles()
	case workspace.Channels:
		a.ensureChannelsLoaded()
	}
}

// ensureCodeFiles reopens the project's saved files when the code mode has
// nothing on screen yet.
func (a *App) ensureCodeFiles() {
	if a.previewPath != "" || a.diffTitle != "" || len(a.readerTabs) > 0 {
		return
	}
	if a.activeProject == "" {
		return
	}
	state := a.workspaces[a.activeProject]
	paths := make([]string, 0, len(state.Open)+1)
	if state.File != "" {
		paths = append(paths, state.File)
	}
	for _, path := range state.Open {
		if path != state.File {
			paths = append(paths, path)
		}
	}
	if len(paths) > 8 {
		paths = paths[:8]
	}
	for _, path := range paths {
		a.openReaderTab(a.activeProject, path, false)
	}
}

// switchProject brings another project's workspace forward: its work mode,
// its open files, the patch it had open and the session tab it was on. Every
// project keeps its own state, so switching back is where it left off.
func (a *App) switchProject(id string) {
	defer a.refreshModel()
	if id == "" || id == a.activeProject {
		return
	}
	if p, ok := a.project(id); ok && a.machineUnavailable(p.Remote) {
		return
	}
	old := a.activeProject
	a.captureWorkspace(old)
	a.stashReaders(old)
	a.activeProject = id
	a.recordProjectOpened(id)
	a.editorExpanded = false
	// The cover's workspace pick (a worktree) belongs to the project it was
	// made in; carrying it over would start the new project in a foreign dir.
	a.draftWorkspace = ""
	a.draftNewWorktree = false
	previous := a.mode()
	a.restoreWorkspace(id)
	if previous == workspace.Projects || previous == workspace.Code || previous == workspace.Git || previous == workspace.Channels {
		a.switchMode(previous)
	}
	// The workbench follows the project in front: its repositories, its log and
	// the patch it had open are the new project's, not the last one's.
	if st := a.workbench; st != nil {
		if project, ok := a.project(id); ok {
			next := filepath.Clean(project.Path)
			if st.active != next {
				st.active = next
				st.log = nil
				st.logGeneration++
				a.resetDiff()
			}
		}
		a.refreshWorkbench()
	}
	// The Agent sidebar lists the new project's conversations, so they are read
	// the first time it comes forward (the boot rescan usually has them).
	if a.sessions[id] == nil && !a.loading[id] {
		a.loadSessions(id)
	}
	a.scanOnce(id)
	// A remote project's shared mount comes up when the project opens, but
	// only once its server is connected; the connect path mounts every shared
	// project on the host, so skipping here avoids racing duplicate tunnels.
	if p, ok := a.project(id); ok && p.Remote != "" && p.Shared && a.remoteBackendFor(p.Remote) != nil {
		go a.mountProjectVFS(p)
	}
	a.saveWorkspaces()
}

// scanOnce scans a project the first time it comes forward. The boot rescan can
// miss a remote project (one failed bridge round trip and nothing retries), so
// every selection path is also the recovery path.
func (a *App) scanOnce(id string) {
	if a.scanned == nil {
		a.scanned = map[string]bool{}
	}
	if a.scanned[id] {
		return
	}
	a.scanned[id] = true
	if project, ok := a.project(id); ok {
		a.scanProject(project)
	}
}

// restoreWorkspace applies a project's saved workspace, creating the state on
// first use.
func (a *App) restoreWorkspace(id string) {
	if id == "" {
		return
	}
	if a.workspaces == nil {
		a.workspaces = map[string]workspace.State{}
	}
	state, ok := a.workspaces[id]
	if ok && state.Mode.Valid() {
		mode := state.Mode
		if mode == workspace.Agent {
			mode = workspace.Code
		}
		a.activeMode = mode
		if mode == workspace.Git {
			a.workbenchOpen = true
		}
	}
	if state.Tab != "" && a.runs != nil && a.runs.Get(state.Tab) != nil {
		a.setActiveRun(state.Tab)
	}
	// The layout travels with the project, so switching back restores the
	// window's own proportions with it.
	a.dockCollapsed = state.DockCollapsed
	if state.GitPane >= 0 && state.GitPane <= 2 {
		a.gitPane = state.GitPane
	}
	if state.DockWidth > 0 {
		a.dockWidth = dockWidthClamp(state.DockWidth)
	}
	a.restoreReaders(id)
	if state.Diff != "" {
		if project, ok := a.project(id); ok {
			a.openDiff(project, protocol.GitFileChange{Path: state.Diff, Area: protocol.GitArea(state.DiffArea)})
		}
	} else {
		// This project had no patch open: the one from the project being
		// left must not stay in the middle column.
		a.resetDiff()
	}
	a.ensureModeState()
}

// captureWorkspace records what the window is showing for one project.
func (a *App) captureWorkspace(id string) {
	if id == "" {
		return
	}
	if a.workspaces == nil {
		a.workspaces = map[string]workspace.State{}
	}
	state := a.workspaces[id]
	state.Mode = a.mode()
	if a.channels != nil && a.channels.loaded {
		state.ChannelID = a.channels.activeID
		state.TopicID = a.channels.activeTopicID
	}
	state.Tab = a.activeTab
	state.DockCollapsed = a.dockCollapsed
	state.DockWidth = a.dockWidth
	state.GitPane = a.gitPane
	// A launch into Channels leaves the editor lazy until its first visit.
	if len(a.readerTabs) == 0 && !a.readerEmpty && a.previewPath == "" && a.diffTitle == "" && a.mode() != workspace.Code {
		a.workspaces[id] = state
		return
	}
	state.File = ""
	state.Diff = ""
	state.DiffArea = 0
	state.Open = state.Open[:0]
	for _, tab := range a.readerTabs {
		state.Open = append(state.Open, tab.path)
	}
	if tab := a.currentReaderTab(); tab != nil {
		state.File = tab.path
	}
	if a.diffTitle != "" && a.diffStage != nil {
		// A worktree patch is reopened by path and area; a commit patch is
		// not, because it belongs to a commit the log can show again. A patch
		// opened from another repository under the all-repositories scope is
		// transient here: only its own project saves it.
		owner, ok := a.project(id)
		if ok && filepath.Clean(a.diffStage.project.Path) == filepath.Clean(owner.Path) {
			state.File = ""
			state.Diff = a.diffTitle
			state.DiffArea = int(a.diffStage.change.Area)
		}
	}
	if len(state.Open) == 0 && state.File == "" && state.Diff == "" {
		state.Open = nil
	}
	a.workspaces[id] = state
}

// stashReaders parks the open files of the project being left, so their
// buffers travel with it instead of being closed.
func (a *App) stashReaders(id string) {
	if id == "" {
		return
	}
	if a.readerSets == nil {
		a.readerSets = map[string]*readerSet{}
	}
	if len(a.readerTabs) == 0 {
		delete(a.readerSets, id)
		a.readerActive = nil
		a.readerEmpty = false
		a.clearReaderMirror()
		return
	}
	if tab := a.currentReaderTab(); tab != nil {
		a.readerActive = tab
	}
	a.readerSets[id] = &readerSet{tabs: a.readerTabs, active: a.readerActive, empty: a.readerEmpty}
	a.readerTabs = nil
	a.readerActive = nil
	a.readerEmpty = false
	a.clearReaderMirror()
}

// restoreReaders brings back the parked files, or opens the ones the project
// left saved when this run never had them.
func (a *App) restoreReaders(id string) {
	a.readerTabs = nil
	a.readerActive = nil
	a.readerEmpty = false
	a.clearReaderMirror()
	if set, ok := a.readerSets[id]; ok {
		a.readerTabs = set.tabs
		a.readerEmpty = set.empty
		if set.active != nil {
			a.activateReaderTab(set.active)
		}
		delete(a.readerSets, id)
	}
}

// saveWorkspaces writes the whole set: identifiers only, so the next launch
// reopens files by path and never from a serialised buffer.
func (a *App) saveWorkspaces() {
	if a.workspaces == nil || a.win == nil {
		return
	}
	call := a.rpcFunc()
	if call == nil {
		a.err = t("保存工作区失败：", "Could not save the workspace: ") + errLocalDaemonUnavailable.Error()
		return
	}
	snapshot := make(workspace.States, len(a.workspaces))
	for id, state := range a.workspaces {
		state.Open = append([]string(nil), state.Open...)
		snapshot[id] = state
	}
	a.workspaceWriter.enqueue(a, call, snapshot)
}

// restoreStartupWorkspace applies the active project's saved layout, once the
// window exists. The layout itself was loaded from the daemon by reload.
func (a *App) restoreStartupWorkspace() {
	if a.win == nil {
		return
	}
	if a.workspaces == nil {
		a.workspaces = map[string]workspace.State{}
	}
	// Always enter the home view. Keep saved files lazy and avoid starting
	// Git or a remote editor merely because it was open at quit.
	if state, ok := a.workspaces[a.activeProject]; ok {
		a.dockCollapsed = state.DockCollapsed
		if state.DockWidth > 0 {
			a.dockWidth = dockWidthClamp(state.DockWidth)
		}
		if state.GitPane >= 0 && state.GitPane <= 2 {
			a.gitPane = state.GitPane
		}
		if state.Tab != "" && a.runs.Get(state.Tab) != nil {
			a.setActiveRun(state.Tab)
		}
	}
}

// Sidebar chrome: the section captions divide what the column holds.
const sideSectionHeight float32 = 28

// codeSidebar is the code mode's rail body under the project block: the
// project's file tree. The search field opens on a click, so the tree keeps
// the room when it is idle.
func (a *App) codeSidebar() {
	if !a.explorerRestored {
		a.explorerRestored = true
		a.explorerExpanded = settingsBool(a.settingsValues, false, "ui", "explorerExpanded")
	}
	watchUI(func() string {
		return fmt.Sprintf("%t|%t", a.fileSearchOpen, a.explorerExpanded)
	}, func(string) { a.codeSidebarView() })
}

func (a *App) codeSidebarView() {
	p := a.palette
	project, ok := a.project(a.activeProject)
	ui.Row().Style(s.Height(44), s.Padding(3, 12), s.Gap(5), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			if a.fileSearchOpen {
				a.fileSearchRow()
			} else if ok {
				row := panelSearchRow(p, func() {
					ui.Text(t("搜索文件", "Search files")).Style(s.FontSize(13), s.TextColor(p.Muted), s.Grow(1))
				}).Style(s.Width(s.Fill), s.Height(32))
				row.OnClick(func() { a.fileSearchOpen = true; a.explorerExpanded = true }).Label(t("搜索文件", "Search files"))
			}
		})
		a.studioFileOptions()
	})
	a.studioTabs()
	a.modeActions()
	ui.ScrollView().TrackScroll(a.scrollState("code-sidebar:"+a.activeProject)).Style(s.Grow(1), s.MinHeight(0), s.Padding(4, 8, 8, 8)).Children(func() {
		if !ok {
			ui.Text(t("先添加一个项目。", "Add a project first.")).Style(s.FontSize(11), s.TextColor(p.DrawerFaint), s.Padding(6))
			return
		}
		if a.explorerExpanded || a.fileSearchOpen {
			a.ensurePanels(project)
			a.fileRows(project, a.panelsFor(project.ID))
			return
		}
		watchUI(func() string {
			key := a.previewPath
			for _, tab := range a.readerTabs {
				key += "\x00" + tab.path
			}
			return key
		}, func(string) {
			ui.Text(t("已打开", "Open files")).Style(s.FontSize(11), s.TextColor(p.DrawerFaint), s.Padding(5, 8))
			if len(a.readerTabs) == 0 {
				ui.Text(t("展开资源管理器或搜索文件", "Expand Explorer or search for files")).Style(s.FontSize(11), s.TextColor(p.DrawerMuted), s.Padding(5, 8))
				return
			}
			for _, tab := range a.readerTabs {
				tab := tab
				row := ui.ButtonBase().Style(s.Height(33), s.Width(s.Fill), s.Gap(6), s.Padding(0, 7), s.Radius(5), s.Align(s.Center), panelRowState(p, tab == a.readerActive)).Label(a.readerTabDisplayName(tab)).Tooltip(a.readerTabTooltip(tab))
				row.Children(func() {
					a.studioFileGlyph(tab.path, false, false, 14)
					ui.Text(a.readerTabDisplayName(tab)).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
				})
				row.OnClick(func() { a.activateReaderTab(tab) })
				row.ContextMenu(func(m *ui.Menu) {
					m.Item(t("关闭文件", "Close file")).OnClick(func() { a.closeReaderTab(tab) })
					m.Item(t("复制路径", "Copy Path")).OnClick(func() { ui.Current().WriteClipboard(a.readerTabAbsPath(tab)) })
				})
			}
		})
	})
}

// gitSidebar is the IDEA-style Commit tool window: scope switcher, multi-repo
// Staging Area tree (Conflicts / Staged / Unstaged / Untracked), and pinned
// commit form (with AI generation, history, amend, Commit & Commit-and-Push).
func (a *App) gitSidebar() {
	p := a.palette
	project, ok := a.project(a.activeProject)
	if !ok {
		ui.Text(t("先添加一个项目。", "Add a project first.")).Style(s.FontSize(11), s.TextColor(p.DrawerFaint), s.Padding(6, 12))
		return
	}
	a.ensureWorkbench()
	a.ensurePanels(project)
	st := a.workbench
	watchModel(a, st.sidebarKey, func(wbSidebarKey) {
		a.wbScopeHeader()
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(6, 8)).TrackScroll(&st.treeScroll).Children(func() {
			type treeKey struct {
				query    string
				revision int
				preview  bool
				stage    *diffStageContext
			}
			watchModel(a, func() treeKey {
				return treeKey{a.gitSearch, st.treeRevision, st.mainView == wbViewPreviewDiff, a.diffStage}
			}, func(treeKey) { a.wbCommitTree() })
		})
		a.drawerDivider()
		a.studioCommitBar()
	})
}

// gitFaceTabs is the Git list's own three-way switch under the workspace
// header. It only swaps the content below it.
func (a *App) gitFaceTabs() {
	p := a.palette
	labels := []string{t("变更", "Changes"), t("提交", "Commits"), t("分支", "Branches")}
	tips := []string{t("工作区更改", "Working tree changes"), t("提交历史", "Commit history"), t("分支管理", "Branch management")}
	count := a.wbChangeCount()
	ui.Row().Style(s.Height(32), s.Padding(2, railGutter), s.Width(s.Fill)).Children(func() {
		panelSegmentGroup(p).Style(s.Grow(1)).Children(func() {
			for i, label := range labels {
				on := a.gitPane == i
				button, text := panelSegment(p, on, tips[i])
				button.Style(s.Height(24), s.Grow(1)).Tooltip(tips[i])
				button.Children(func() {
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Text(label).Style(s.FontSize(11), s.TextColor(text), s.MaxLines(1))
						if i == 0 && count > 0 {
							ui.Text(fmt.Sprint(count)).Style(s.FontSize(10), s.TextColor(p.Faint))
						}
					})
				})
				button.OnClick(func() {
					a.gitPane = i
					a.saveWorkspaces()
				})
			}
		})
	})
}

// workspaceMain draws the middle column for the current mode. In agent mode
// the wash is painted here, under the tab strip included: the strip moved out
// of the session column when it became global, and the wash must follow it.
func (a *App) workspaceMain() {
	if a.homeShowsInk() {
		page := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0))
		inkTarget := ui.NewSignal(a.homeInkTarget())
		fade := ui.AnimateTo(inkTarget.Get, ui.Animation{Duration: homeInkFadeDuration})
		ui.OnFrame(func(ui.Frame) bool {
			inkTarget.Set(a.homeInkTarget())
			page.Repaint()
			return true
		})
		page.Draw(func(p *ui.Painter, r ui.Rect) { a.drawHomeInk(p, r, fade.Peek()) })
		page.Children(func() { a.workspacePage() })
		return
	}
	a.workspacePage()
}

// workspacePage draws the one strip and the current mode's face under it.
func (a *App) workspacePage() {
	watchUI(func() string { return a.workspacePageKey() }, func(string) { a.workspacePageView() })
}

func (a *App) workspacePageKey() string {
	if demo := a.activeDeliverablePreview(); demo != nil {
		return fmt.Sprintf("artifact-preview:%p", demo)
	}
	var b []byte
	b = fmt.Appendf(b, "%d|%s|%s|%s|", a.mode(), a.activeProject, a.activeTab, a.frontKind())
	if r := a.readerActive; r != nil {
		b = fmt.Appendf(b, "r:%p:%s:%t:%t:%t|", r, r.path, r.loaded, r.loading, r.markdownPreview)
	}
	if d := a.diffActive; d != nil {
		b = fmt.Appendf(b, "d:%p|", d)
	}
	if c := a.commitActive; c != nil {
		b = fmt.Appendf(b, "c:%p:%s:%t:%s:%t:%d:%d|", c, c.hash, c.loading, c.err, c.meta != nil, len(c.files), len(c.branches))
	}
	if br := a.branchActive; br != nil {
		b = fmt.Appendf(b, "b:%p:%s:%t:%s:%d|", br, br.name, br.loading, br.err, len(br.commits))
	}
	if p := a.panels[a.activeProject]; p != nil {
		// Load flags and scan errors belong to the dock, not this page; keying
		// on them remounts the page and drops scroll or double-click state.
		b = fmt.Appendf(b, "p:%p:%s:%d|", p, p.branch, len(p.changes))
	}
	if tab := a.runs.Get(a.activeTab); tab != nil {
		if a.coverTab() == tab || (!tab.IsAgent() && tab.Term() == nil) {
			b = fmt.Appendf(b, "a:%p:cover|", tab)
		} else {
			b = fmt.Appendf(b, "a:%p:%t:%s:%s:%d:%d:%t:%s|", tab, tab.agentInspectorExpanded, tab.agentInspectorMode, tab.agentPreviewPath, tab.agentPreviewLine, len(tab.agentPreviewText.Text), tab.agentPreviewBusy, tab.agentStatus)
		}
	}
	return string(b)
}

func (a *App) workspacePageView() {
	if demo := a.activeDeliverablePreview(); demo != nil {
		a.desktopArtifactPreviewWorkspace(demo)
		return
	}
	front := a.frontKind()
	if front == "workbench" || front == "commit" || front == "branch" {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
			if front != "workbench" || len(a.diffTabs)+len(a.commitTabs)+len(a.branchTabs) > 0 {
				a.globalTabStrip()
			}
			switch front {
			case "commit":
				a.commitTabView()
			case "branch":
				a.branchTabView()
			case "workbench":
				a.gitMain()
			}
		})
		return
	}
	// One strip for every kind of tab, in every mode: switching modes changes
	// the sidebar, never what the middle column shows.
	a.globalTabStrip()
	switch front {
	case "reader":
		a.previewView()
	case "diff":
		a.diffView()
	case "commit":
		a.commitTabView()
	case "branch":
		a.branchTabView()
	case "workbench":
		a.gitMain()
	case "run":
		a.agentMain()
	case "channels":
		a.channelsMain()
	default:
		switch a.mode() {
		case workspace.Code:
			return
		case workspace.Git:
			a.gitEmpty()
		case workspace.Channels:
			a.channelsEmpty()
		default:
			a.agentMain()
		}
	}
}

// agentMain is the session column; the wash above it (strip included) is
// painted by workspaceMain. When the active Agent tab expands its Inspector to
// full width, the inspector temporarily occupies this column with a clear
// return bar back to the conversation.
func (a *App) agentMain() {
	main := ui.Column().Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0))
	main.Children(func() {
		if tab := a.activeExpandedInspectorTab(); tab != nil {
			a.agentExpandedInspectorView(tab)
			return
		}
		a.terminalView()
	})
}

// Keep the conversation mounted while the reader and chat trade space.
// The stored dock width is independent of the animated extra width.
func (a *App) codePanes(card ui.Element) {
	ptr, minW, maxW, reset, _ := a.dockWidthSpec()
	target := func() float32 {
		if a.centerChat() {
			return 1
		}
		if a.editorCollapsed {
			return -1
		}
		return 0
	}
	position := ui.NewSignal(target())
	width := ui.NewSignal(*ptr)
	ui.OnFrame(func(ui.Frame) bool {
		position.Set(target())
		if width.Peek() != *ptr {
			width.Set(*ptr)
			a.saveSettledDockWidth()
		}
		return true
	})
	amount := ui.AnimateTo(position.Get, ui.Animation{Duration: paneSlideDuration})
	full := func() float32 { return max(0, amount.Get()) }
	reader := ui.Column().Key("workspace-main-pane").Style(s.Width(0), s.MinWidth(0), s.Grow(func() float32 { return 1 - full() }), s.Height(s.Fill), s.Overflow(s.Clip))
	reader.Children(func() {
		watchUI(func() bool { return a.readerActive != nil && !a.editorExpanded }, func(show bool) {
			if show {
				a.workspacePage()
			}
		})
	})
	watchUI(func() bool { return target() == 0 }, func(split bool) {
		if split {
			a.dockResizeDivider(ptr, minW, maxW, reset, func() float32 { return 1 }, true, func() float32 { return card.Bounds().W })
		}
	})
	pane := ui.Column().Key("dock-pane-slot").Style(s.Width(func() float32 { return width.Get() * (1 + min(0, amount.Get())) }), s.Grow(full), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip))
	pane.Children(func() {
		ui.Show(func() bool { return position.Get() >= 0 || amount.Get() > -0.999 }, a.dockBody)
	})
	a.saveSettledDockWidth()
}

// gitEmpty is the Git mode's blank page once its tab is closed: one button
// brings the workbench back.
func (a *App) gitEmpty() {
	p := a.palette
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
		if icon := Chrome("git-branch"); icon != nil {
			ui.Icon(icon).Style(s.Width(26), s.Height(26), s.TextColor(p.Faint))
		}
		ui.Text(t("Git 工作台已关闭", "Git workbench closed")).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Muted))
		ui.Button(t("打开 Git 工作台", "Open Git workbench")).Style(s.FontSize(12)).OnClick(func() {
			a.openWorkbenchTab()
		})
	})
}

// gitMain draws the wide IDEA Git Workbench: top VCS bar (Branches popup, view
// switcher, Fetch All, Update Project, Push Commits), followed by the active
// main view (3-column Git Log, live Preview Diff, Stash Manager, or Branch Graph).
func (a *App) gitMain() {
	a.ensureWorkbench()
	watchModel(a, a.wbMainKey, func(wbMainKey) { a.gitMainContent() })
}
func (a *App) gitMainContent() {
	a.ensureWorkbench()
	st := a.workbench
	if st == nil {
		return
	}
	p := a.palette
	if st.commitWidth <= 0 {
		st.commitWidth = wbCommitWidthDefault
	}
	if st.detailsWidth <= 0 {
		st.detailsWidth = wbDetailsWidthDefault
	}
	st.commitWidth = wbClamp(st.commitWidth, wbCommitMinWidth, wbCommitMaxWidth)
	st.detailsWidth = wbClamp(st.detailsWidth, wbDetailsMinWidth, wbDetailsMaxWidth)
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		a.gitTopBar()
		ui.Box().Style(s.Height(1), s.Background(p.Separator))
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			switch st.mainView {
			case wbViewPreviewDiff:
				a.wbPreviewDiffView()
			case wbViewStash:
				a.wbStashView()
			case wbViewBranches:
				if project, ok := a.project(a.activeProject); ok {
					a.ensurePanels(project)
					a.gitBranchesMain(project)
				}
			default:
				a.wbLogWorkbench()
			}
		})
		a.wbSaveWidths()
	})
}

// wbAllModals renders all active Git workbench modals on top of the window.
func (a *App) wbAllModals() {
	if a.workbench == nil {
		return
	}
	watchModel(a, a.wbDialogKey, func(wbDialogKey) {
		a.wbPushModal()
		a.wbUpdateModal()
		a.wbRollbackModal()
		a.wbStashModal()
		a.wbConflictModalView()
		a.wbNewBranchModal()
		a.wbNewTagModal()
		a.wbRebaseModal()
		a.wbConfirmModal()
	})
}

// gitTopBar is the IDEA Git workbench bar: Branches aggregate popup, sub-view
// switcher (Git Log / Preview Diff / Stash / Branch Graph), and multi-repo
// Fetch All, Update Project (⌘T), and Push Commits (⌘⇧K) buttons.
func (a *App) gitTopBar() {
	st := a.workbench
	p := a.palette
	ahead, behind := a.wbTotalDrift()
	ui.Row().Style(s.Height(lightsRowHeight), s.Padding(0, 12), s.Gap(14), s.Align(s.Center)).DragWindow().Children(func() {
		if len(a.diffTabs)+len(a.commitTabs)+len(a.branchTabs) == 0 {
			a.desktopRevealControls()
			watchUI(func() bool { return a.returnTo.active }, func(active bool) {
				if active {
					a.returnAnchorPill()
				}
			})
		}
		views := []struct {
			id    int
			label string
		}{{wbViewPreviewDiff, t("变更", "Changes")}, {wbViewLog, t("提交历史", "Commit history")}, {wbViewBranches, t("分支", "Branches")}}
		if st.mainView == wbViewStash {
			views = append(views, struct {
				id    int
				label string
			}{wbViewStash, t("贮藏", "Stash")})
		}
		for _, v := range views {
			v := v
			on := st.mainView == v.id
			btn := ui.ButtonBase().Style(s.Height(lightsRowHeight), s.Padding(0, 5), s.Align(s.Center), s.Justify(s.Center)).Label(v.label)
			btn.Children(func() {
				ink := p.Muted
				if on {
					ink = p.Ink
				}
				ui.Text(v.label).Style(s.FontSize(12), s.TextColor(ink))
				if on {
					ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0), s.Height(2), s.Background(p.Brand))
				}
			})
			btn.OnClick(func() {
				st.mainView = v.id
				a.refreshModel()
				if v.id == wbViewPreviewDiff && a.diff == nil && !a.diffPending {
					if chain := a.wbWorkingDiffChain(); len(chain) > 0 {
						a.openWBPreviewDiff(chain[0].project, chain[0].change)
					}
				}
			})
		}
		ui.Spacer()
		if st.mainView != wbViewPreviewDiff {
			a.wbBranchesCapsule()
		}
		if st.loading || st.busy {
			ui.Text(t("处理中…", "Working…")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
		}
		if ahead > 0 || behind > 0 {
			ui.Text(fmt.Sprintf("↑%d ↓%d", ahead, behind)).Style(s.FontSize(11), s.TextColor(p.Muted))
		}
		menu := a.headerButton("ellipsis", t("仓库操作", "Repository actions"), false, nil)
		a.desktopActionSheet(menu, t("Git 操作", "Git actions"), func() []desktopAction {
			return []desktopAction{
				{icon: "arrow-down", label: t("抓取", "Fetch"), disabled: st.busy, run: a.wbFetchAllRepos},
				{icon: "refresh", label: t("更新", "Update"), disabled: st.busy, run: a.openWBUpdateModal},
				{icon: "arrow-up", label: t("推送", "Push"), disabled: st.busy, run: func() { a.openWBPushModal(nil) }},
				{icon: "tray-outline", label: t("贮藏", "Stash"), run: func() { st.mainView = wbViewStash; a.refreshModel() }},
				{icon: "refresh", label: t("刷新全部仓库 (⌘R)", "Refresh all repositories (⌘R)"), run: a.refreshWorkbench},
			}
		})

		a.headerButton("channels", t("Agent 会话", "Agent sessions"), false, func() { a.navigate(workspace.Code); a.editorCollapsed = false; a.refreshModel() })
	})
}

// remoteConnectionView is the whole body while a remote project has no
// daemon: no rail, drawer, tabs or stale panels behind it.
func (a *App) remoteConnectionView(host, root string) {
	p := a.palette
	connecting, failure := a.remoteConnection(host)
	if failure == "" {
		a.kickRemoteConnect(host)
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(lightsRowHeight)).DragWindow().Children(func() {
			watchUI(func() bool { return !a.railCollapsed }, func(open bool) {
				if open {
					ui.Column().Style(s.Width(railWidth)).Children(a.desktopModeHeader)
				}
			})
			a.desktopRevealControls()
			ui.Spacer()
		})
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(0, 24, 0, 24)).Children(func() {
			ui.Text(t("远程项目", "Remote project")).Style(s.FontSize(11), s.TextColor(p.Faint))
			ui.Text(host).Style(panelTitle(p.Ink))
			ui.Text(root).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxWidth(620), s.MaxLines(1), s.Ellipsis("…"))
			if failure == "" || connecting {
				ui.Textf(t("正在连接 %s…", "Connecting to %s…"), host).
					Style(s.FontSize(13), s.TextColor(p.Muted), s.Padding(0, 8, 0, 0))
				ui.Text(t("首次连接会自动安装远程服务，耗时取决于网络速度。", "The first connection installs the remote service; duration depends on network speed.")).
					Style(s.FontSize(11), s.TextColor(p.Faint), s.TextAlign(s.Center), s.MaxWidth(520))
			} else {
				ui.Text(t("连接失败", "Connection failed")).Style(panelSection(p.Ink), s.Padding(0, 8, 0, 0))
				ui.Text(t("远程内容已隐藏，请检查网络或 SSH 配置后重试。", "Remote content is hidden; check the network or SSH config, then retry.")).
					Style(s.FontSize(11), s.TextColor(p.Muted), s.TextAlign(s.Center), s.MaxWidth(520))
				ui.Text(failure).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.TextAlign(s.Center), s.MaxWidth(680), s.MaxLines(10)).Tooltip(a.remoteFailureDetail(host))
				ui.Row().Style(s.Gap(8), s.Padding(0, 8, 0, 0)).Children(func() {
					panelPrimaryButton(t("重试", "Retry")).Style(s.FontSize(11)).OnClick(func() {
						a.retryRemoteConnect(host)
					})
					if a.remotePasswordPrompt(host) {
						ui.Button(t("输入密码…", "Password…")).Style(s.FontSize(11)).OnClick(func() {
							a.pwModalHost = host
						})
					}
				})
			}
			ui.Button(t("返回项目管理", "Back to projects")).OnClick(func() {
				a.navigate(workspace.Projects)
			})
			a.remoteLogPanel(host)
		})
	})
}

// remoteLogPanel shows the live bootstrap log the way VS Code's Remote SSH
// output does: one line per step, the failure at the end, scrollable.
func (a *App) remoteLogPanel(host string) {
	p := a.palette
	logText := remoteLogTail(host)
	ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760), s.Height(280), s.Padding(10, 12), s.Gap(6), s.Radius(10), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Separator), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(t("连接日志", "Connection log")).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(p.Ink))
			ui.Spacer()
			ui.Button(t("打开日志", "Open log")).Style(s.FontSize(10)).OnClick(func() {
				_ = openRemoteLog()
			})
		})
		if logText == "" {
			ui.Text(t("等待连接日志…", "Waiting for the connection log…")).
				Style(s.FontSize(10.5), s.TextColor(p.Faint), s.Padding(2, 0))
			return
		}
		if a.remoteLogHost != host {
			a.remoteLogHost = host
			a.remoteLogSeen = 0
		}
		if a.remoteLogSeen != len(logText) {
			a.remoteLogSeen = len(logText)
			a.remoteLogScroll.ScrollTo(0, math.MaxFloat32)
		}
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).TrackScroll(&a.remoteLogScroll).Children(func() {
			ui.Text(logText).Style(s.Font("SF Mono, Menlo, monospace"), s.FontSize(10.5), s.TextColor(p.Muted), s.Width(s.Fill)).Selectable()
		})
	})
}

const (
	paneSlideDuration         = 180 * time.Millisecond
	paneResizeStep    float32 = 10
)

type paneResizeOvershootKey struct{}

// workspaceBody lays the activity rail, the drawer, the mode's middle column
// and the dock out. Both side panes animate smoothly without changing the
// parent chain of workspaceMain, so collapsing or expanding never remounts
// message lists, markdown caches, scroll offsets, or input focus.
func (a *App) workspaceBody() {
	if a.showBrandSplash() {
		a.startupSplashView()
		return
	}
	if a.daemonUnavailable || a.daemonStarting {
		a.daemonUnavailableView()
		return
	}
	if a.mode() != workspace.Projects && a.mode() != workspace.Channels {
		if project, ok := a.project(a.activeProject); ok && project.Remote != "" && a.remoteBackendFor(project.Remote) == nil {
			a.kickRemoteConnect(project.Remote)
			_, failure := a.remoteConnection(project.Remote)
			// A host the daemon was already shipped to reconnects behind the
			// normal workspace (footer progress bar); only a first connect or a
			// failure takes the whole page.
			if !a.remoteInstalled(project.Remote) || failure != "" {
				a.remoteConnectionView(project.Remote, project.Path)
				return
			}
		}
	}
	a.restoreRailWidth()
	a.railWidth = railWidthClamp(a.resolvedRailWidth())

	body := ui.Row().Key("workspace-body").Style(s.Grow(1), s.MinWidth(0), s.Align(s.Stretch))
	railInitial := float32(1)
	if a.railCollapsed {
		railInitial = 0
	}
	railTarget := ui.NewSignal[float32](railInitial)
	railWidth := ui.NewSignal(railWidthClamp(a.resolvedRailWidth()))
	railOpen := ui.AnimateTo(railTarget.Get, ui.Animation{Duration: paneSlideDuration})
	ui.OnFrame(func(ui.Frame) bool {
		target := float32(1)
		if a.railCollapsed {
			target = 0
		}
		railTarget.Set(target)
		railWidth.Set(a.railWidth)
		return true
	})

	body.Children(func() {
		// The drawer is the only navigation pane. It slides to zero width; the
		// main titlebar takes over the reveal affordance.

		railSlot := ui.Box().Key("rail-drawer-slot").Style(s.Width(func() float32 { return railWidth.Get() * railOpen.Get() }), s.Height(s.Fill), s.NoShrink(true), s.Overflow(s.Clip))
		railSlot.Children(func() {
			inner := ui.Row().Key("rail-drawer-inner").Style(s.Width(func() float32 { return railWidth.Get() }), s.Height(s.Fill), s.Align(s.Stretch), s.X(func() float32 { return railWidth.Get()*railOpen.Get() - railWidth.Get() })).Style(ui.LiveOpacity(func() float32 {
				v := railOpen.Get()
				if v >= 0.999 {
					return 1
				}
				return 0.15 + 0.85*v
			}))
			inner.Children(func() {
				ui.Show(func() bool { return railOpen.Get() > 0.001 }, func() { a.drawer() })
			})
		})

		flat := a.mode() != workspace.Agent
		gapW := func() float32 {
			if flat {
				return 2 * railOpen.Get()
			}
			return homeColumnGap * railOpen.Get()
		}
		watchUI(func() bool { return !a.railCollapsed && railOpen.Get() >= 0.999 }, func(open bool) {
			if !open {
				ui.Box().Key("rail-gap").Style(s.Width(gapW), s.Height(s.Fill), s.NoShrink(true))
				return
			}
			a.railResizeGap(gapW, func() bool { return true }, body.Bounds().W)
		})

		main := ui.Row().Key("workspace-main-card").Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.Align(s.Stretch))
		if !flat {
			main.Style(s.Padding(cardInset, 0, cardInset, 0), s.PaddingEnd(cardInset))
		}
		main.Children(func() {
			cardGround := ui.NewSignal(a.workspaceCardGround())
			ui.OnFrame(func(ui.Frame) bool {
				if next := a.workspaceCardGround(); next != cardGround.Peek() {
					cardGround.Set(next)
				}
				return true
			})
			card := ui.Column().Key("workspace-card-surface").Style(s.Background(cardGround.Get), s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Align(s.Stretch), s.Overflow(s.Clip))
			if !flat {
				a.card(card, cardGround.Peek())
			}
			card.Children(func() {
				bodyRow := ui.Row().Key("workspace-card-body").Style(s.Grow(1), s.Width(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Align(s.Stretch))
				switch a.mode() {
				case workspace.Projects:
					bodyRow.Children(func() {
						a.projectHub(func() float32 {
							return body.Bounds().W - railWidth.Get()*railOpen.Get() - gapW()
						})
					})
				case workspace.Code:
					bodyRow.Children(func() {
						if a.activeProject == "" {
							a.studioWelcome()
							return
						}
						a.codePanes(card)
					})
				default:
					dockHiddenNow := func() bool {
						hidden := a.dockCollapsed || a.frontKind() == "workbench" || a.activeExpandedInspectorTab() != nil || a.activeDeliverablePreview() != nil
						if a.mode() == workspace.Agent && a.editorExpanded && a.activeInspectorTab() == nil {
							hidden = true
						}
						if a.mode() == workspace.Channels && a.channels != nil && (a.channels.cronOpen || a.channels.profilesModalOpen) {
							hidden = true
						}
						return hidden
					}
					dockPtr, dockMin, dockMax, dockReset, persistDock := a.dockWidthSpec()
					dockInitial := float32(1)
					if dockHiddenNow() {
						dockInitial = 0
					}
					dockTarget := ui.NewSignal[float32](dockInitial)
					dockWidth := ui.NewSignal(*dockPtr)
					ui.OnFrame(func(ui.Frame) bool {
						target := float32(1)
						if dockHiddenNow() {
							target = 0
						}
						dockTarget.Set(target)
						dockWidth.Set(*dockPtr)
						return true
					})
					dockOpen := ui.AnimateTo(dockTarget.Get, ui.Animation{Duration: paneSlideDuration})
					bodyRow.Children(func() {
						ui.Column().Key("workspace-main-pane").Direction(ui.LeftToRight).Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0)).Children(func() {
							a.workspaceMain()
						})
						// Rebind only the splitter when the dock settles, keeping both panes mounted.
						ui.DynamicOn(func() bool { return dockTarget.Get() > 0 && dockOpen.Get() >= 0.999 }, func(active bool) {
							a.dockResizeDivider(dockPtr, dockMin, dockMax, dockReset, dockOpen.Get, active, func() float32 { return card.Bounds().W })
						})

						dockSlot := ui.Box().Key("dock-pane-slot").Style(s.Width(func() float32 { return dockWidth.Get() * dockOpen.Get() }), s.Height(s.Fill), s.NoShrink(true), s.Overflow(s.Clip))
						dockSlot.Children(func() {
							inner := ui.Row().Key("dock-pane-inner").Style(s.Width(func() float32 { return dockWidth.Get() }), s.Height(s.Fill), s.Align(s.Stretch), s.X(func() float32 { return dockWidth.Get()*dockOpen.Get() - dockWidth.Get() })).Style(ui.LiveOpacity(func() float32 {
								v := dockOpen.Get()
								if v >= 0.999 {
									return 1
								}
								return 0.15 + 0.85*v
							}))
							inner.Children(func() {
								a.dockBody()
							})
						})
					})
					if persistDock && !dockHiddenNow() {
						a.saveSettledDockWidth()
					}
				}
				if a.mode() == workspace.Channels {
					watchModel(a, func() bool {
						r, f, _ := a.bgTaskSummary()
						return a.activeDeliverablePreview() == nil && (r > 0 || f > 0)
					}, func(show bool) {
						if show {
							a.workspaceFooterBar()
						}
					})
				} else {
					a.workspaceFooterBar()
				}
			})
		})
		if !a.railCollapsed {
			a.saveSettledRailWidth()
		}
	})
}

// workspaceContentGround is the group chat message-area ground: dark themes
// sit on the canvas, light themes lift the canvas toward the surface. Non-code
// pages inherit it for their whole main card so headers, panes, docks and
// footers match the group chat body.
func workspaceContentGround(p Palette) s.Color {
	if p.Dark {
		return p.Canvas
	}
	return hex(0xF8F8F6)
}

// workspaceCardGround is the single source of truth for the main rounded
// content card's background (header, middle pane, right dock, and footer).
// Coding workspaces keep their own grounds (terminal ground plus the ink wash
// painted inside the editor panes); every other mode shares the group chat
// message ground. Sub-views inside workspace-card-surface inherit this ground
// transparently instead of painting competing full-pane fills (see Postmortem
// 013).
func (a *App) workspaceCardGround() s.Color {
	if a.mode() == workspace.Code || a.mode() == workspace.Agent {
		if a.mode() == workspace.Code && a.centerChat() {
			return workspaceContentGround(a.palette)
		}
		switch a.frontKind() {
		case "workbench", "commit", "branch":
			return a.palette.SideFill
		}
		return a.terminalGround()
	}
	return workspaceContentGround(a.palette)
}

// railResizeGap is the neutral desk gap between the floating sidebar drawer and
// the main workspace card. When the drawer is open and settled, dragging it
// resizes the drawer within [railMinWidth, railMaxWidth] and double-clicking
// resets it to the default railWidth.
func (a *App) railResizeGap(gapW func() float32, active func() bool, bodyW float32) {
	gap := ui.Box().Key("rail-gap").Style(s.Width(gapW), s.Height(s.Fill), s.NoShrink(true))
	if !active() {
		return
	}
	gap.Focusable().Role(ui.RoleSplitter).Label(t("调整侧边栏宽度", "Resize sidebar")).Style(s.Cursor(s.CursorResizeEW))
	maxW := railMaxWidth
	if bodyW > 0 {
		if avail := bodyW - homeColumnGap - 420; avail < maxW {
			maxW = max(railMinWidth, avail)
		}
	}
	clamp := func(v float32) float32 {
		if v < railMinWidth {
			return railMinWidth
		}
		if v > maxW {
			return maxW
		}
		return v
	}
	held := paneDrag(gap, gap, &a.railWidth, railWidth, 1, clamp)
	gap.OnShortcut(0, ui.KeyLeft, func() {
		a.railWidth = clamp(a.railWidth - paneResizeStep)
	})
	gap.OnShortcut(0, ui.KeyRight, func() {
		a.railWidth = clamp(a.railWidth + paneResizeStep)
	})
	hover := hoverSignal(gap)
	accent := a.palette.Brand
	ui.Effect(func() {
		_ = held.Get()
		_ = hover.Get()
		gap.Repaint()
	})
	gap.Draw(func(p *ui.Painter, r ui.Rect) {
		if !held.Peek() && !hover.Peek() {
			return
		}
		p.Fill(ui.Rect{X: r.X + r.W/2 - 0.5, Y: r.Y, W: 1, H: r.H}, accent, 0)
	})
}

// dockResizeDivider renders the 1px hairline between the main workspace and the
// right dock, plus an invisible 7px drag handle when the dock is settled open.
func (a *App) dockResizeDivider(dockPtr *float32, minW, maxW, resetW float32, dockOpen func() float32, active bool, cardW func() float32) {
	div := ui.Box().Key("dock-divider").Style(s.Width(func() float32 {
		if dockOpen() > 0.001 {
			return 1
		}
		return 0
	}), s.Height(s.Fill), s.NoShrink(true))
	if !active {
		div.Style(s.Background(func() s.Color {
			line := a.palette.Separator
			line.A = uint8(float32(line.A) * dockOpen())
			return line
		}))
		return
	}
	clamp := func(v float32) float32 {
		effectiveMax := maxW
		if w := cardW(); w > 0 {
			effectiveMax = min(maxW, max(minW, w-1-360))
		}
		if v < minW {
			return minW
		}
		if v > effectiveMax {
			return effectiveMax
		}
		return v
	}
	var held, hovered *ui.Signal[bool]
	div.Focusable().Role(ui.RoleSplitter).Label(t("调整右侧栏宽度", "Resize dock"))
	div.Children(func() {
		handle := ui.Box().Key("dock-divider-handle").Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(-3), s.Width(7), s.Cursor(s.CursorResizeEW))
		hovered = hoverSignal(handle)
		held = paneDrag(handle, div, dockPtr, resetW, -1, clamp)
	})
	div.OnShortcut(0, ui.KeyLeft, func() {
		*dockPtr = clamp(*dockPtr + paneResizeStep)
	})
	div.OnShortcut(0, ui.KeyRight, func() {
		*dockPtr = clamp(*dockPtr - paneResizeStep)
	})
	div.Style(s.Background(func() s.Color {
		if held.Get() || hovered.Get() {
			return a.palette.Brand
		}
		return a.palette.Separator
	}))
}

func hoverSignal(el ui.Element) *ui.Signal[bool] {
	v := ui.NewSignal(false)
	el.OnHover(func(b bool) { v.Set(b) })
	return v
}

func paneDrag(el, focus ui.Element, width *float32, reset, sign float32, clamp func(float32) float32) *ui.Signal[bool] {
	held := ui.NewSignal(false)
	var start, base float32
	el.OnPointer(func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			if e.Button != 0 {
				return
			}
			focus.Focus()
			if e.Clicks == 2 {
				*width = clamp(reset)
			}
			start, base = e.Window.X, *width
			held.Set(true)
		case ui.PointerMove:
			if held.Get() {
				*width = clamp(base + sign*(e.Window.X-start))
			}
		default:
			held.Set(false)
		}
	})
	return held
}

type localWorkspaceResult struct {
	Workspace workspace.States `json:"workspace"`
}

// fetchWorkspaceStates reads the per-project workspace layout.
func (a *App) fetchWorkspaceStates(ctx context.Context) (workspace.States, error) {
	var out localWorkspaceResult
	if err := a.daemonCall(ctx, protocol.MethodWorkspaceGet, map[string]any{}, &out); err != nil {
		return nil, err
	}
	if out.Workspace == nil {
		out.Workspace = workspace.States{}
	}
	return out.Workspace, nil
}

// refreshWorkspaceFromDaemon updates the saved layout after workspace.changed.
func (a *App) refreshWorkspaceFromDaemon() error {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	states, err := a.fetchWorkspaceStates(ctx)
	if err != nil {
		return err
	}
	a.workspaces = states
	return nil
}

type workspaceSaveJob struct {
	call     localRPCFunc
	states   workspace.States
	revision uint64
}
type workspaceSaveQueue struct {
	mu       sync.Mutex
	revision uint64
	pending  *workspaceSaveJob
	done     chan struct{}
}

func (q *workspaceSaveQueue) version() (uint64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.revision, q.done != nil
}
func (q *workspaceSaveQueue) current(rev uint64) bool {
	current, busy := q.version()
	return current == rev && !busy
}
func (q *workspaceSaveQueue) enqueue(a *App, call localRPCFunc, states workspace.States) {
	q.mu.Lock()
	q.revision++
	q.pending = &workspaceSaveJob{call: call, states: states, revision: q.revision}
	if q.done != nil {
		q.mu.Unlock()
		return
	}
	q.done = make(chan struct{})
	q.mu.Unlock()
	go q.drain(a)
}
func (q *workspaceSaveQueue) drain(a *App) {
	for {
		q.mu.Lock()
		job := q.pending
		q.pending = nil
		q.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
		err := job.call(ctx, protocol.MethodWorkspaceSave, map[string]any{"workspace": job.states}, nil)
		cancel()
		q.mu.Lock()
		more := q.pending != nil
		if !more {
			close(q.done)
			q.done = nil
		}
		q.mu.Unlock()
		if !more && err != nil {
			a.post(func() {
				if q.current(job.revision) {
					a.err = t("保存工作区失败：", "Could not save the workspace: ") + err.Error()
				}
			})
		}
		if !more {
			return
		}
	}
}
func (q *workspaceSaveQueue) wait(timeout time.Duration) bool {
	q.mu.Lock()
	done := q.done
	q.mu.Unlock()
	if done == nil {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}
