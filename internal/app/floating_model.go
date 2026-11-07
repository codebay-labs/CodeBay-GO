package app

import "slices"

// floatingModel is the panel's own sessions: the project it works in, the tabs
// it opened, and what its composer holds. Main thread only.
type floatingModel struct {
	projectID  string
	tabs       []string
	activeTab  string
	drawerOpen bool
	// pickerOpen drives the panel's agent list, which carries the marks.
	pickerOpen bool
	draft      string
	draftAgent string
}

// floatingModel returns the panel's state, creating it on first use.
func (a *App) floatingModel() *floatingModel {
	model, ok := a.floatingState.(*floatingModel)
	if !ok {
		model = &floatingModel{}
		a.floatingState = model
	}
	if model.projectID == "" {
		model.projectID = a.activeProject
	}
	if model.draftAgent == "" {
		model.draftAgent = a.draftAgentKind()
	}
	a.pruneFloatingTabs(model)
	return model
}

// addTab appends id and shows it.
func (m *floatingModel) addTab(id string) {
	if id == "" {
		return
	}
	m.tabs = append(m.tabs, id)
	m.activeTab = id
	m.drawerOpen = false
}

// removeTab drops id and leaves the last tab showing.
func (m *floatingModel) removeTab(id string) {
	kept := m.tabs[:0]
	for _, existing := range m.tabs {
		if existing != id {
			kept = append(kept, existing)
		}
	}
	m.tabs = kept
	if m.activeTab != id {
		return
	}
	m.activeTab = ""
	if n := len(m.tabs); n > 0 {
		m.activeTab = m.tabs[n-1]
	}
}

// reset drops every tab: the panel switched to another project.
func (m *floatingModel) reset() {
	m.tabs = nil
	m.activeTab = ""
	m.drawerOpen = false
}

// pruneFloatingTabs forgets sessions that ended or that belong to another
// surface, so the strip never offers an id the registry dropped.
func (a *App) pruneFloatingTabs(model *floatingModel) {
	if a.runs == nil {
		return
	}
	kept := model.tabs[:0]
	for _, id := range model.tabs {
		if tab := a.runs.Get(id); tab != nil && tab.Surface == "floating" {
			kept = append(kept, id)
		}
	}
	model.tabs = kept
	if slices.Contains(model.tabs, model.activeTab) {
		return
	}
	model.activeTab = ""
	if n := len(model.tabs); n > 0 {
		model.activeTab = model.tabs[n-1]
	}
}
