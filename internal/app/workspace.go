package app

import (
	"fmt"
	"math"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitread"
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
	a.returnTo = returnAnchor{}
	a.captureWorkspace(a.activeProject)
	a.modeFace[int(a.mode())] = a.dockFace
	a.editorExpanded = false
	a.activeMode = mode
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
	if id == "" || id == a.activeProject {
		return
	}
	old := a.activeProject
	a.captureWorkspace(old)
	a.stashReaders(old)
	a.activeProject = id
	// The cover's workspace pick (a worktree) belongs to the project it was
	// made in; carrying it over would start the new project in a foreign dir.
	a.draftWorkspace = ""
	a.draftNewWorktree = false
	previous := a.mode()
	a.restoreWorkspace(id)
	if previous == workspace.Projects || previous == workspace.Code {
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
		a.activeMode = state.Mode
		if state.Mode == workspace.Git {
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
			a.openDiff(project, gitread.FileChange{Path: state.Diff, Area: gitread.Area(state.DiffArea)})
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
	if a.wsStore == nil || a.workspaces == nil {
		return
	}
	// The headless harness and the tests have no window: they write nothing.
	if a.win == nil {
		return
	}
	if err := a.wsStore.Save(a.workspaces); err != nil {
		a.err = t("保存工作区失败：", "Could not save the workspace: ") + err.Error()
	}
}

// restoreStartupWorkspace loads the saved workspaces and applies the active
// project's one, once the window exists.
func (a *App) restoreStartupWorkspace() {
	if a.win == nil || a.wsStore == nil {
		return
	}
	states, err := a.wsStore.Load()
	if err != nil {
		a.err = t("读取工作区失败：", "Could not read the workspace: ") + err.Error()
		return
	}
	if a.workspaces == nil {
		a.workspaces = map[string]workspace.State{}
	}
	for id, state := range states {
		a.workspaces[id] = state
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
func (a *App) codeSidebar(c *ui.Context) {
	p := a.palette
	project, ok := a.project(a.activeProject)
	if a.fileSearchOpen {
		a.fileSearchRow(c)
	} else if ok {
		a.railSearchWell(c, t("搜索文件", "Search files"), nil, func() { a.fileSearchOpen = true }, func() {
			ui.Text(c, "⌘P").Font(homeMonoFont).FontSize(10).TextColor(p.DrawerFaint)
		})
	}
	ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 10, 10, 10).Children(func() {
		if !ok {
			ui.Text(c, t("先添加一个项目。", "Add a project first.")).FontSize(11).TextColor(p.DrawerFaint).Padding(6)
			return
		}
		a.ensurePanels(project)
		a.fileRows(c, project, a.panelsFor(project.ID))
	})
}

// gitSidebar is the IDEA-style Commit tool window: scope switcher, multi-repo
// Staging Area tree (Conflicts / Staged / Unstaged / Untracked), and pinned
// commit form (with AI generation, history, amend, Commit & Commit-and-Push).
func (a *App) gitSidebar(c *ui.Context) {
	p := a.palette
	project, ok := a.project(a.activeProject)
	if !ok {
		ui.Text(c, t("先添加一个项目。", "Add a project first.")).FontSize(11).TextColor(p.DrawerFaint).Padding(6, 12)
		return
	}
	a.ensureWorkbench()
	a.ensurePanels(project)
	a.wbScopeHeader(c)
	ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 8).Children(func() {
		a.wbCommitTree(c)
	})
	a.drawerDivider(c)
	a.wbCommitForm(c)
}

// gitFaceTabs is the Git list's own three-way switch under the workspace
// header: a segmented well, one segment raised in front, not three lists
// stacked. It only swaps the content below it.
func (a *App) gitFaceTabs(c *ui.Context) {
	p := a.palette
	labels := []string{t("变更", "Changes"), t("提交", "Commits"), t("分支", "Branches")}
	tips := []string{t("工作区更改", "Working tree changes"), t("提交历史", "Commit history"), t("分支管理", "Branch management")}
	count := a.wbChangeCount()
	ui.Row(c).Height(32).Padding(2, railGutter).FillWidth().Children(func() {
		ui.Row(c).Grow(1).Padding(2).Gap(2).Radius(8).Background(p.Chip).Children(func() {
			for i, label := range labels {
				on := a.gitPane == i
				button := ui.ButtonBase(c).Height(24).Grow(1).Justify(ui.Center).Radius(6).Label(tips[i]).Tooltip(tips[i])
				switch {
				case on:
					button.Background(p.Tile)
				case button.Hovered():
					button.Background(p.Hover)
				}
				text := p.Muted
				if on {
					text = p.Ink
				}
				button.Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).FontSize(11).TextColor(text).MaxLines(1)
						if i == 0 && count > 0 {
							ui.Text(c, fmt.Sprint(count)).FontSize(10).TextColor(p.Faint)
						}
					})
				})
				if button.Clicked() {
					a.gitPane = i
					a.saveWorkspaces()
				}
			}
		})
	})
}

// workspaceMain draws the middle column for the current mode. In agent mode
// the wash is painted here, under the tab strip included: the strip moved out
// of the session column when it became global, and the wash must follow it.
func (a *App) workspaceMain(c *ui.Context) {
	if a.homeShowsInk() {
		page := ui.Column(c).Fill().MinWidth(0)
		fade := page.Animate("home:ink", a.homeInkTarget(), homeInkFadeDuration)
		page.Draw(func(p *ui.Painter, r ui.Rect) { a.drawHomeInk(p, r, fade) })
		page.Children(func() { a.workspacePage(c) })
		return
	}
	a.workspacePage(c)
}

// workspacePage draws the one strip and the current mode's face under it.
func (a *App) workspacePage(c *ui.Context) {
	// One strip for every kind of tab, in every mode: switching modes changes
	// the sidebar, never what the middle column shows.
	a.globalTabStrip(c)
	switch a.frontKind() {
	case "reader":
		a.previewView(c)
	case "diff":
		a.diffView(c)
	case "commit":
		a.commitTabView(c)
	case "branch":
		a.branchTabView(c)
	case "workbench":
		a.gitMain(c)
	case "run":
		a.agentMain(c)
	case "channels":
		a.channelsMain(c)
	default:
		switch a.mode() {
		case workspace.Code:
			a.codeEmpty(c)
		case workspace.Git:
			a.gitEmpty(c)
		case workspace.Channels:
			a.channelsEmpty(c)
		default:
			a.agentMain(c)
		}
	}
}

// agentMain is the session column; the wash above it (strip included) is
// painted by workspaceMain. When the active Agent tab expands its Inspector to
// full width, the inspector temporarily occupies this column with a clear
// return bar back to the conversation.
func (a *App) agentMain(c *ui.Context) {
	main := ui.Column(c).Direction(ui.LeftToRight).FillWidth().Grow(1).MinWidth(0).MinHeight(0)
	main.Children(func() {
		if tab := a.activeExpandedInspectorTab(); tab != nil {
			a.agentExpandedInspectorView(c, tab)
			return
		}
		a.terminalView(c)
	})
}

// codeEmpty is the code mode's blank page: it explains the one way in rather
// than offering a button that does nothing.
func (a *App) codeEmpty(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Center().Gap(8).Children(func() {
		if icon := Chrome("folder"); icon != nil {
			ui.Icon(c, icon).Size(26, 26).TextColor(p.Faint)
		}
		ui.Text(c, t("还没有打开的文件", "No file open")).FontSize(13).Bold().TextColor(p.Muted)
		ui.Text(c, t("在左侧项目文件里选一个文件。", "Pick a file in the project files on the left.")).
			FontSize(11).TextColor(p.Faint).TextAlign(ui.Center).MaxWidth(320)
	})
}

// gitEmpty is the Git mode's blank page once its tab is closed: one button
// brings the workbench back.
func (a *App) gitEmpty(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Center().Gap(8).Children(func() {
		if icon := Chrome("git-branch"); icon != nil {
			ui.Icon(c, icon).Size(26, 26).TextColor(p.Faint)
		}
		ui.Text(c, t("Git 工作台已关闭", "Git workbench closed")).FontSize(13).Bold().TextColor(p.Muted)
		if ui.Button(c, t("打开 Git 工作台", "Open Git workbench")).FontSize(12).Clicked() {
			a.openWorkbenchTab()
		}
	})
}

// gitMain draws the wide IDEA Git Workbench: top VCS bar (Branches popup, view
// switcher, Fetch All, Update Project, Push Commits), followed by the active
// main view (3-column Git Log, live Preview Diff, Stash Manager, or Branch Graph).
func (a *App) gitMain(c *ui.Context) {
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
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		a.gitTopBar(c)
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			switch st.mainView {
			case wbViewPreviewDiff:
				a.wbPreviewDiffView(c)
			case wbViewStash:
				a.wbStashView(c)
			case wbViewBranches:
				if project, ok := a.project(a.activeProject); ok {
					a.ensurePanels(project)
					a.gitBranchesMain(c, project)
				}
			default:
				a.wbLogWorkbench(c)
			}
		})
		a.wbSaveWidths(c)
	})
}

// wbAllModals renders all active Git workbench modals on top of the window.
func (a *App) wbAllModals(c *ui.Context) {
	if a.workbench == nil {
		return
	}
	a.wbPushModal(c)
	a.wbUpdateModal(c)
	a.wbRollbackModal(c)
	a.wbStashModal(c)
	a.wbConflictModalView(c)
	a.wbNewBranchModal(c)
	a.wbNewTagModal(c)
	a.wbRebaseModal(c)
	a.wbConfirmModal(c)
}

// gitTopBar is the IDEA Git workbench bar: Branches aggregate popup, sub-view
// switcher (Git Log / Preview Diff / Stash / Branch Graph), and multi-repo
// Fetch All, Update Project (⌘T), and Push Commits (⌘⇧K) buttons.
func (a *App) gitTopBar(c *ui.Context) {
	st := a.workbench
	p := a.palette
	ahead, behind := a.wbTotalDrift()
	stashes := a.wbTotalStashes()

	ui.Row(c).Height(wbTopBarHeight).Padding(0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		a.wbBranchesCapsule(c)

		ui.Box(c).Width(1).Height(18).Background(p.Separator)

		// Segmented view switcher
		views := []struct {
			id    int
			label string
		}{
			{wbViewLog, t("日志", "Log")},
			{wbViewPreviewDiff, t("差异", "Diff")},
			{wbViewStash, fmt.Sprintf("Stash (%d)", stashes)},
			{wbViewBranches, t("分支", "Branches")},
		}
		ui.Row(c).Padding(2).Gap(2).Radius(7).Background(p.Chip).AlignItems(ui.Center).Shrink(0).Children(func() {
			for _, v := range views {
				v := v
				on := st.mainView == v.id
				btn := ui.ButtonBase(c).Height(toolButtonSize-4).Padding(0, 9).Radius(5).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(v.label)
				switch {
				case on:
					btn.Background(p.Tile)
				case btn.Hovered():
					btn.Background(p.Hover)
				}
				ink := p.Muted
				if on {
					ink = p.Ink
				}
				btn.Children(func() {
					txt := ui.Text(c, v.label).FontSize(actionFont).TextColor(ink).SingleLine()
					if on {
						txt.Bold()
					}
				})
				if btn.Clicked() {
					st.mainView = v.id
					if v.id == wbViewPreviewDiff && a.diff == nil && !a.diffPending {
						if chain := a.wbWorkingDiffChain(); len(chain) > 0 {
							a.openWBPreviewDiff(chain[0].project, chain[0].change)
						}
					}
				}
			}
		})

		ui.Spacer(c)

		if st.loading || st.busy {
			ui.Text(c, t("处理中…", "Working…")).FontSize(metaFont).TextColor(p.Faint).Shrink(0)
		}

		if len(st.repos) > 0 {
			a.tintButton(c, "refresh", t("抓取", "Fetch"), p.Cyan, st.busy, a.wbFetchAllRepos).Shrink(0)

			pullLabel := t("更新", "Update")
			if behind > 0 {
				pullLabel = fmt.Sprintf("%s ↓%d", pullLabel, behind)
			}
			a.tintButton(c, "arrow-down", pullLabel, p.Green, st.busy, a.openWBUpdateModal).Shrink(0)

			pushLabel := t("推送", "Push")
			if ahead > 0 {
				pushLabel = fmt.Sprintf("%s ↑%d", pushLabel, ahead)
			}
			a.tintButton(c, "arrow-up", pushLabel, p.Brand, st.busy, func() {
				a.openWBPushModal(nil)
			}).Shrink(0)
		}

		a.iconButton(c, "refresh", t("刷新全部仓库 (⌘R)", "Refresh all repositories (⌘R)"), a.refreshWorkbench)
	})
}

// remoteConnectionView is the whole body while a remote project has no
// daemon: no rail, drawer, tabs or stale panels behind it.
func (a *App) remoteConnectionView(c *ui.Context, host, root string) {
	p := a.palette
	connecting, failure := a.remoteConnection(host)
	if failure == "" {
		a.kickRemoteConnect(host)
	}
	ui.Column(c).Fill().Center().Gap(10).Padding(0, 24, 0, 24).Children(func() {
		ui.Text(c, t("远程项目", "Remote project")).FontSize(11).TextColor(p.Faint)
		ui.Text(c, host).FontSize(20).Bold().TextColor(p.Ink)
		ui.Text(c, root).FontSize(11).TextColor(p.Muted).MaxWidth(620).MaxLines(1).Ellipsis("…")
		if failure == "" || connecting {
			ui.Text(c, fmt.Sprintf(t("正在连接 %s…", "Connecting to %s…"), host)).
				FontSize(13).TextColor(p.Muted).Padding(0, 8, 0, 0)
			ui.Text(c, t("首次连接会自动安装远程服务，可能需要一分钟。", "The first connect installs the remote service and can take a minute.")).
				FontSize(11).TextColor(p.Faint).TextAlign(ui.Center).MaxWidth(520)
		} else {
			ui.Text(c, t("连接失败", "Connection failed")).FontSize(16).Bold().TextColor(p.Ink).Padding(0, 8, 0, 0)
			ui.Text(c, t("远程内容已隐藏，请检查网络或 SSH 配置后重试。", "Remote content is hidden; check the network or SSH config, then retry.")).
				FontSize(11).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(520)
			ui.Text(c, failure).FontSize(10.5).TextColor(p.Faint).TextAlign(ui.Center).
				MaxWidth(680).MaxLines(10)
			ui.Row(c).Gap(8).Padding(0, 8, 0, 0).Children(func() {
				if ui.Button(c, t("重试", "Retry")).FontSize(11).Clicked() {
					a.retryRemoteConnect(host)
				}
				if a.remotePasswordPrompt(host) && ui.Button(c, t("输入密码…", "Password…")).FontSize(11).Clicked() {
					a.pwModalHost = host
				}
			})
		}
		if ui.Button(c, t("返回项目管理", "Back to projects")).Clicked() {
			a.navigate(workspace.Projects)
		}
		a.remoteLogPanel(c, host)
	})
}

// remoteLogPanel shows the live bootstrap log the way VS Code's Remote SSH
// output does: one line per step, the failure at the end, scrollable.
func (a *App) remoteLogPanel(c *ui.Context, host string) {
	p := a.palette
	logText := remoteLogTail(host)
	ui.Column(c).FillWidth().MaxWidth(760).Height(280).Padding(10, 12).Gap(6).
		Radius(10).Background(p.Surface).Border(1, p.Separator).Clip().Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("连接日志", "Connection log")).FontSize(11).Bold().TextColor(p.Ink)
			ui.Spacer(c)
			if ui.Button(c, t("打开日志", "Open log")).FontSize(10).Clicked() {
				_ = openRemoteLog()
			}
		})
		if logText == "" {
			ui.Text(c, t("等待连接日志…", "Waiting for the connection log…")).
				FontSize(10.5).TextColor(p.Faint).Padding(2, 0)
			return
		}
		if a.remoteLogHost != host {
			a.remoteLogHost = host
			a.remoteLogSeen = 0
		}
		if a.remoteLogSeen != len(logText) {
			a.remoteLogSeen = len(logText)
			a.remoteLogScroll.Y = math.MaxFloat32
		}
		ui.Scroll(c).Grow(1).MinHeight(0).TrackScroll(&a.remoteLogScroll).Children(func() {
			ui.Text(c, logText).Font("SF Mono, Menlo, monospace").FontSize(10.5).
				TextColor(p.Muted).Selectable().FillWidth()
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
func (a *App) workspaceBody(c *ui.Context) {
	if a.mode() != workspace.Projects && a.mode() != workspace.Channels {
		if project, ok := a.project(a.activeProject); ok && project.Remote != "" && a.remoteBackendFor(project.Remote) == nil {
			a.kickRemoteConnect(project.Remote)
			_, failure := a.remoteConnection(project.Remote)
			// A host the daemon was already shipped to reconnects behind the
			// normal workspace (footer progress bar); only a first connect or a
			// failure takes the whole page.
			if !a.remoteInstalled(project.Remote) || failure != "" {
				a.remoteConnectionView(c, project.Remote, project.Path)
				return
			}
		}
	}
	a.restoreRailWidth()
	a.railWidth = railWidthClamp(a.resolvedRailWidth())

	body := ui.Row(c.Key("workspace-body")).Grow(1).MinWidth(0).AlignItems(ui.Stretch)
	railTarget := float32(1)
	if a.railCollapsed {
		railTarget = 0
	}
	railOpen := body.Animate("workspace:rail-open", railTarget, paneSlideDuration)

	body.Children(func() {
		a.activityRail(c)

		drawerW := a.railWidth * railOpen
		railSlot := ui.Box(c.Key("rail-drawer-slot")).Width(drawerW).FillHeight().Shrink(0)
		if railOpen < 0.999 {
			railSlot.Clip()
		}
		railSlot.Children(func() {
			if railOpen <= 0.001 {
				return
			}
			inner := ui.Row(c.Key("rail-drawer-inner")).Width(a.railWidth).FillHeight().AlignItems(ui.Stretch)
			if railOpen < 0.999 {
				inner.Translate(drawerW-a.railWidth, 0).Opacity(0.15 + 0.85*railOpen)
			}
			inner.Children(func() {
				a.drawer(c)
			})
		})

		gapW := cardInset + (homeColumnGap-cardInset)*railOpen
		a.railResizeGap(c, gapW, !a.railCollapsed && railOpen >= 0.999, body.Bounds().W)

		ui.Row(c.Key("workspace-main-card")).Grow(1).FillHeight().MinWidth(0).AlignItems(ui.Stretch).
			PaddingY(cardInset).PaddingEnd(cardInset).Children(func() {
			card := a.card(ui.Row(c.Key("workspace-card-surface")), a.terminalGround()).Grow(1).MinWidth(0).AlignItems(ui.Stretch)
			if a.mode() == workspace.Projects {
				card.Children(func() { a.projectHub(c, body.Bounds().W-activityRailWidth-drawerW-gapW-cardInset) })
				return
			}
			dockHidden := a.dockCollapsed || a.frontKind() == "workbench" || a.activeExpandedInspectorTab() != nil
			if a.mode() == workspace.Code {
				dockHidden = a.editorCollapsed
			}
			if a.mode() == workspace.Agent && a.editorExpanded && a.activeInspectorTab() == nil {
				dockHidden = true
			}
			dockTarget := float32(1)
			if dockHidden {
				dockTarget = 0
			}
			dockOpen := card.Animate("workspace:dock-open", dockTarget, paneSlideDuration)
			dockPtr, dockMin, dockMax, dockReset, persistDock := a.dockWidthSpec()

			card.Children(func() {
				ui.Column(c.Key("workspace-main-pane")).Direction(ui.LeftToRight).Grow(1).FillHeight().MinWidth(0).Children(func() {
					a.workspaceMain(c)
				})
				a.dockResizeDivider(c, dockPtr, dockMin, dockMax, dockReset, dockOpen, !dockHidden && dockOpen >= 0.999, card.Bounds().W)

				dockFullW := *dockPtr
				dockW := dockFullW * dockOpen
				dockSlot := ui.Box(c.Key("dock-pane-slot")).Width(dockW).FillHeight().Shrink(0)
				if dockOpen < 0.999 {
					dockSlot.Clip()
				}
				dockSlot.Children(func() {
					if dockOpen <= 0.001 {
						return
					}
					inner := ui.Row(c.Key("dock-pane-inner")).Width(dockFullW).FillHeight().AlignItems(ui.Stretch)
					if dockOpen < 0.999 {
						inner.Opacity(0.15 + 0.85*dockOpen)
					}
					inner.Children(func() {
						a.dockBody(c)
					})
				})
			})
			if persistDock && !dockHidden {
				a.saveSettledDockWidth(c)
			}
		})
		if !a.railCollapsed {
			a.saveSettledRailWidth(c)
		}
	})
}

// railResizeGap is the neutral desk gap between the floating sidebar drawer and
// the main workspace card. When the drawer is open and settled, dragging it
// resizes the drawer within [railMinWidth, railMaxWidth] and double-clicking
// resets it to the default railWidth.
func (a *App) railResizeGap(c *ui.Context, gapW float32, active bool, bodyW float32) {
	gap := ui.Box(c.Key("rail-gap")).Width(gapW).FillHeight().Shrink(0)
	if !active {
		return
	}
	gap.Focusable().Role(ui.RoleSplitter).Label(t("调整侧边栏宽度", "Resize sidebar")).Cursor(ui.CursorResizeEW)
	maxW := railMaxWidth
	if bodyW > 0 {
		if avail := bodyW - activityRailWidth - homeColumnGap - 420; avail < maxW {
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
	overshoot := ui.Local(gap, paneResizeOvershootKey{}, func() float32 { return 0 })
	if gap.DoubleClicked() {
		gap.Focus()
		*overshoot = 0
		a.railWidth = clamp(railWidth)
	}
	dx, _, held := gap.Dragged()
	if !held {
		*overshoot = 0
	} else {
		gap.Focus()
		if dx != 0 {
			want := a.railWidth + dx + *overshoot
			clamped := clamp(want)
			*overshoot = want - clamped
			a.railWidth = clamped
		}
	}
	if gap.Shortcut(0, ui.KeyLeft) {
		a.railWidth = clamp(a.railWidth - paneResizeStep)
	}
	if gap.Shortcut(0, ui.KeyRight) {
		a.railWidth = clamp(a.railWidth + paneResizeStep)
	}
	if held || gap.Hovered() {
		accent := a.palette.Brand
		gap.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X + r.W/2 - 0.5, Y: r.Y, W: 1, H: r.H}, accent, 0)
		})
	}
}

// dockResizeDivider renders the 1px hairline between the main workspace and the
// right dock, plus an invisible 7px drag handle when the dock is settled open.
func (a *App) dockResizeDivider(c *ui.Context, dockPtr *float32, minW, maxW, resetW, dockOpen float32, active bool, cardW float32) {
	divW := float32(0)
	if dockOpen > 0.001 {
		divW = 1
	}
	div := ui.Box(c.Key("dock-divider")).Width(divW).FillHeight().Shrink(0)
	if dockOpen <= 0.001 {
		return
	}
	effectiveMax := maxW
	if cardW > 0 {
		if avail := cardW - 1 - 360; avail < effectiveMax {
			effectiveMax = max(minW, avail)
		}
	}
	clamp := func(v float32) float32 {
		if v < minW {
			return minW
		}
		if v > effectiveMax {
			return effectiveMax
		}
		return v
	}
	held := false
	hovered := div.Hovered()
	if active {
		div.Focusable().Role(ui.RoleSplitter).Label(t("调整右侧栏宽度", "Resize dock"))
		overshoot := ui.Local(div, paneResizeOvershootKey{}, func() float32 { return 0 })
		div.Children(func() {
			handle := ui.Box(c.Key("dock-divider-handle")).Absolute().Top(0).Bottom(0).Left(-3).Width(7).Cursor(ui.CursorResizeEW)
			if handle.Hovered() {
				hovered = true
			}
			if handle.DoubleClicked() {
				div.Focus()
				*overshoot = 0
				*dockPtr = clamp(resetW)
			}
			var dx float32
			dx, _, held = handle.Dragged()
			if !held {
				*overshoot = 0
			} else {
				div.Focus()
				if dx != 0 {
					want := *dockPtr - dx + *overshoot
					clamped := clamp(want)
					*overshoot = want - clamped
					*dockPtr = clamped
				}
			}
		})
		if div.Shortcut(0, ui.KeyLeft) {
			*dockPtr = clamp(*dockPtr + paneResizeStep)
		}
		if div.Shortcut(0, ui.KeyRight) {
			*dockPtr = clamp(*dockPtr - paneResizeStep)
		}
	}
	lineColor := a.palette.Separator
	if active && (held || hovered) {
		lineColor = a.palette.Brand
	} else if dockOpen < 0.999 {
		lineColor.A = uint8(float32(lineColor.A) * dockOpen)
	}
	div.Background(lineColor)
}
