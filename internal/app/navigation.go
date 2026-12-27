package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep persisted mode IDs independent of rail order. Agent is the expanded editor pane.
var railModes = [...]workspace.Mode{workspace.Channels, workspace.Code, workspace.Git, workspace.Projects}

func (a *App) openHome() {
	if len(a.projectList) == 0 {
		a.navigate(workspace.Projects)
		return
	}
	if a.channels != nil && !a.channels.loaded {
		state := a.workspaces[a.activeProject]
		a.channels.activeID = state.ChannelID
		a.channels.activeTopicID = state.TopicID
	}
	a.navigate(workspace.Channels)
	a.ensureChannelsLoaded()
}

func (a *App) navigate(mode workspace.Mode) {
	a.railCollapsed = false
	a.switchMode(mode)
}

func (a *App) centerChat() bool {
	return a.mode() == workspace.Code && (a.readerActive == nil || a.editorExpanded)
}

func (a *App) expandEditorAgent() {
	a.editorHistory = false
	a.editorCollapsed = false
	a.editorExpanded = a.readerActive != nil
	a.cascaderOpen = false
}

func (a *App) restoreEditor() {
	a.switchMode(workspace.Code)
	a.editorExpanded = false
	a.editorCollapsed = false
	a.cascaderOpen = false
}

func (a *App) showsAgent() bool {
	return a.mode() == workspace.Agent && a.frontKind() == "run" || a.mode() == workspace.Code && (a.centerChat() || !a.editorCollapsed) && !a.editorHistory
}

// Session actions from menus and search must reveal their destination.
func (a *App) revealSession(projectID string) {
	if projectID != a.activeProject {
		if _, ok := a.project(projectID); ok {
			a.switchProject(projectID)
		}
	}
	if a.mode() != workspace.Agent {
		a.switchMode(workspace.Code)
		a.editorHistory = false
		a.editorCollapsed = false
	}
}

func (a *App) editorSession() *Tab {
	pr, ok := a.project(a.activeProject)
	if !ok || a.runs == nil {
		return nil
	}
	if tab := a.runs.Get(a.activeTab); tab != nil && tab.ProjectID == pr.ID && tab.Term() == nil {
		return tab
	}
	for _, tab := range a.mainTabs() {
		if tab.ProjectID == pr.ID && tab.Term() == nil {
			a.setActiveRun(tab.ID)
			return tab
		}
	}
	a.openBlankPage(pr)
	return a.runs.Get(a.activeTab)
}

func (a *App) quoteEditor(reader *readerTab) {
	if reader == nil || reader.projectID != a.activeProject {
		return
	}
	tab := a.editorSession()
	if tab == nil {
		return
	}
	a.editorCollapsed = false
	a.editorHistory = false
	path := reader.path
	if !filepath.IsAbs(path) {
		path = a.attachmentPath(reader.projectID, path)
	}
	if reader.state != nil && reader.state.Buffer != nil {
		if selected := reader.state.SelectedText(); selected != "" {
			draft := a.homeDraft()
			if tab.IsAgent() {
				draft = &tab.agentDraft
			}
			if *draft != "" && !strings.HasSuffix(*draft, "\n") {
				*draft += "\n"
			}
			*draft += reader.path + "\n~~~\n" + selected + "\n~~~\n"
			tab.agentRefocus = true
			return
		}
	}
	if tab.IsAgent() {
		a.agentAddFiles(tab, []string{path})
		tab.agentRefocus = true
	} else {
		a.addDraftAttachments([]string{path})
	}
}

func (a *App) editorAgent() {
	p := a.palette
	a.editorSession()
	pane := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.Overflow(s.Clip))
	fade := ui.NewSignal(a.homeInkTarget())
	ui.OnFrame(func(ui.Frame) bool {
		if a.centerChat() {
			next := a.homeInkTarget()
			if next != fade.Peek() {
				fade.Set(next)
				pane.Repaint()
			}
		}
		return true
	})
	pane.Draw(func(painter *ui.Painter, r ui.Rect) {
		if a.centerChat() && !a.editorHistory {
			a.drawHomeInk(painter, r, fade.Peek())
		}
	})
	pane.Children(func() {
		ui.Row().Style(s.Height(topBarHeight), s.Padding(0, 10), s.Gap(4), s.Align(s.Center)).DragWindow().Children(func() {
			a.toggleButton("list", t("历史会话", "Session history"), a.editorHistory, func() { a.editorHistory = !a.editorHistory }).Tooltip(t("历史会话", "Session history"))
			ui.ScrollView().TrackScroll(a.scrollState("editor-agent-tabs:"+a.activeProject)).Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Grow(1), s.MinWidth(0), s.Height(topBarHeight)).Children(func() {
				ui.Row().Style(s.Height(topBarHeight), s.Gap(3), s.Align(s.Center)).Children(func() {
					watchUI(func() string {
						var key strings.Builder
						for _, tab := range a.editorTabs() {
							fmt.Fprintf(&key, "%p:%q:%q:%s:%t:%t;", tab, tab.Title, tab.AgentName, tab.agentStatus, tab.NeedsAttention(), tab.agentUnreadDone)
						}
						return key.String()
					}, func(string) {
						for _, item := range a.editorTabs() {
							a.tabItem(item)
						}
					})
				})
			})
			a.iconButton("plus", t("新建会话", "New session"), func() {
				if pr, ok := a.project(a.activeProject); ok {
					a.editorHistory = false
					a.addBlankPage(pr)
				}
			})
			watchUI(func() int {
				if a.readerActive == nil {
					return 0
				}
				if a.editorExpanded {
					return 2
				}
				return 1
			}, func(action int) {
				switch action {
				case 2:
					a.iconButton("panels", t("恢复分栏", "Restore split view"), a.restoreEditor).Tooltip(t("恢复分栏", "Restore split view"))
				case 1:
					a.iconButton("expand", t("展开 Agent 到全宽", "Expand Agent to full width"), a.expandEditorAgent).Tooltip(t("专注对话", "Focus conversation"))
				}
			})
		})
		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.DrawerDivider))
		tab := a.editorSession()
		if a.editorHistory {
			a.sessionList()
			return
		}
		if tab == nil {
			ui.Text(t("先添加一个项目。", "Add a project first."))
			return
		}
		if !tab.IsAgent() || a.coverTab() != nil {
			a.ensureCoverSession()
			watchUI(func() *readerTab {
				if a.centerChat() {
					return nil
				}
				return a.readerActive
			}, func(file *readerTab) {
				if file == nil {
					a.homeEmpty()
					return
				}
				a.editorWelcome(tab)
				ui.Column().Style(s.Width(s.Fill), s.Padding(10)).Children(func() {
					a.watchCoverSession()
					a.homeComposer()
				})
			})
			return
		}
		a.agentTabView(tab)
	})
}

func (a *App) jumpFromChannel(projectID string, target workspace.Mode) {
	origin := a.activeProject
	a.switchProject(projectID)
	a.navigate(target)
	a.returnTo = returnAnchor{active: true, mode: workspace.Channels, projectID: origin}
}
