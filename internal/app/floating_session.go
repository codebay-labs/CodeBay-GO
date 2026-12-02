package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

// tabOnSurface reports whether a tab belongs to the window named surface. A
// tab with no surface came from an older file and belongs to the main window,
// which is the only window that existed then.
func tabOnSurface(tab *Tab, surface string) bool {
	if tab == nil {
		return false
	}
	if tab.Surface == "" {
		return surface == "main"
	}
	return tab.Surface == surface
}

// mainTabs are the sessions the main window owns. Its strip, its number chords
// and its saved list all read this, so a panel session never leaks into them.
func (a *App) mainTabs() []*Tab {
	var out []*Tab
	for _, tab := range a.runs.List() {
		if tabOnSurface(tab, "main") {
			out = append(out, tab)
		}
	}
	return out
}

// ensureFloatingSession gives the panel a session of its own the first time it
// comes up: the panel is its own place to work, not a mirror of the main
// window, so it starts one rather than showing an empty card every time it is
// summoned. A start that failed is remembered, so a missing agent does not
// spawn an attempt on every summon.
func (a *App) ensureFloatingSession() {
	f := &a.floating
	if f.startFailed || f.starting {
		return
	}
	if len(a.floatingTabs()) > 0 || a.activeProject == "" {
		return
	}
	f.starting = true
	defer func() { f.starting = false }()
	a.startFloatingSession(a.draftAgentKind())
	if a.floating.err != "" {
		f.startFailed = true
	}
}

// startFloatingSession starts an agent session for the panel, on the panel's
// own surface: it shows in the panel's strip, and the main window neither lists
// it nor closes it with its own.
func (a *App) startFloatingSession(kind string) {
	project, ok := a.project(a.activeProject)
	if !ok {
		a.floating.err = t("先在主窗口里打开一个项目", "Open a project in the main window first")
		return
	}
	agent, err := a.launchAgent(kind)
	if err != nil {
		a.floating.err = err.Error()
		return
	}
	if !a.agentEnabled(string(agent.Kind)) {
		a.floating.err = agent.Name + t(" 没有启用，去设置里打开它。", " is not enabled; turn it on in Settings.")
		return
	}
	directory := project.Path
	spec, err := launch.New(a.launchRequest(agent, project, directory), "")
	if err != nil {
		a.floating.err = err.Error()
		return
	}
	previous := a.activeTab
	tab := a.startTabOnSurface("floating", project, spec, string(agent.Kind), agent.Name, "", "")
	if tab == nil {
		if a.err != "" {
			a.floating.err = a.err
			a.err = ""
		}
		return
	}
	// Starting a session in the panel must not move the main window's own tab:
	// the panel is a second place to work, not a remote control for the first.
	if previous != "" {
		a.setActiveRun(previous)
	}
	a.floating.err = ""
	a.floating.model = a.floating.model.selectTab(tab.ID)
	a.floatingRemember()
}

// floatingEmptyState is what the panel shows with no session at all: a way to
// start one, which is what makes the panel usable on its own.
func (a *App) floatingEmptyState(c *ui.Context, look floatingLook) {
	ui.Column(c).Fill().Center().Gap(10).Padding(0, 24, 0, 24).Children(func() {
		ui.Text(c, t("还没有 Agent 会话", "No agent session yet")).FontSize(13).Bold().TextColor(look.ink)
		ui.Text(c, t("在这里开一个，它会跟着悬浮窗活着，关掉主窗口也不受影响。",
			"Start one here: it lives with the panel, and closing the main window does not end it.")).
			FontSize(11.5).TextColor(look.dim).MaxLines(3).TextAlign(ui.Center)
		if a.floating.err != "" {
			ui.Text(c, a.floating.err).FontSize(11).TextColor(look.danger).MaxLines(2).TextAlign(ui.Center)
		}
		ui.Row(c).Gap(8).Children(func() {
			for _, kind := range a.floatingStartableAgents() {
				button := ui.Row(c).Height(30).Padding(0, 14, 0, 14).Radius(15).
					Background(look.chip).Gap(6).AlignItems(ui.Center).Label(kind.name)
				button.Cursor(ui.CursorPointer)
				button.Children(func() {
					ui.Box(c).Width(7).Height(7).Radius(3.5).Background(hex(uint32(kind.accent)))
					ui.Text(c, kind.name).FontSize(12).TextColor(look.ink)
				})
				if button.Clicked() {
					a.startFloatingSession(kind.kind)
				}
			}
		})
	})
}

// floatingStartable is one agent the empty panel offers.
type floatingStartable struct {
	kind   string
	name   string
	accent int
}

// floatingStartableAgents lists the agents the user has turned on, in the
// order the settings keep them.
func (a *App) floatingStartableAgents() []floatingStartable {
	var out []floatingStartable
	for _, kind := range launch.BuiltinKinds() {
		agent, err := launch.Builtin(kind)
		if err != nil || !a.agentEnabled(string(kind)) {
			continue
		}
		out = append(out, floatingStartable{kind: string(kind), name: agent.Name, accent: floatingAgentColor(string(kind))})
	}
	if len(out) == 0 {
		// Nothing configured: offer the default agent rather than an empty card,
		// and let the launch say what is missing.
		if agent, err := a.launchAgent(a.draftAgentKind()); err == nil {
			out = append(out, floatingStartable{kind: string(agent.Kind), name: agent.Name, accent: floatingAgentColor(string(agent.Kind))})
		}
	}
	return out
}

// selectTabByID moves the panel to a session it just started.
func (m floatingModel) selectTab(id string) floatingModel {
	if pos, ok := m.sessionIndex(id); ok {
		m.agent, m.session, m.tabID = pos.agent, pos.session, id
	}
	return m
}

// floatingTabs are the sessions the panel owns, newest first per agent.
func (a *App) floatingTabs() []*Tab {
	var out []*Tab
	for _, tab := range a.runs.List() {
		if tabOnSurface(tab, "floating") && tab.Term() != nil {
			out = append(out, tab)
		}
	}
	return out
}
