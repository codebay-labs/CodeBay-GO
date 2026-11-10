package app

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

// reminderStyle is how the capsule asks for the user when a session finishes or
// stops for them. A style is a whole way of asking, not a colour: the point of
// the enum is that a second way — a bubble, a badge — is another case here.
type reminderStyle int

const (
	// reminderNone draws the capsule as it usually is.
	reminderNone reminderStyle = iota
	// reminderTint recolours the capsule in the agent's accent, the shipped way.
	reminderTint
	// reminderPulse tints the capsule and pulses it gently, for a session that
	// stopped and is waiting on the user.
	reminderPulse
	// reminderBubble is reserved for a future callout above the capsule.
	reminderBubble
)

// String names the style for when it is stored or logged.
func (s reminderStyle) String() string {
	switch s {
	case reminderTint:
		return "tint"
	case reminderPulse:
		return "pulse"
	case reminderBubble:
		return "bubble"
	}
	return "none"
}

// reminderStyleFromString parses a stored name, reminderNone for anything else.
func reminderStyleFromString(s string) reminderStyle {
	switch s {
	case "tint":
		return reminderTint
	case "pulse":
		return reminderPulse
	case "bubble":
		return reminderBubble
	}
	return reminderNone
}

// reminderFor decides how a capsule asks for attention: a session waiting on an
// answer pulses, a finished turn only tints.
func reminderFor(waiting, running bool) reminderStyle {
	switch {
	case waiting:
		return reminderPulse
	case running:
		return reminderNone
	}
	// Neither waiting nor running, with work behind it: a finished turn.
	return reminderTint
}

// sessionStatus is what the capsule says about the session it shows.
type sessionStatus int

const (
	// statusIdle is a session that has not worked yet or is between turns.
	statusIdle sessionStatus = iota
	// statusRunning is a turn in flight.
	statusRunning
	// statusFinished is a turn that ended and printed nothing since.
	statusFinished
	// statusWaiting is an agent that stopped for an answer.
	statusWaiting
	// statusExited is a session whose program ended.
	statusExited
)

// agentView is one agent and the sessions the panel can show for it.
type agentView struct {
	Kind  string
	Name  string
	Color int
	// Tabs are the sessions of this agent, newest first.
	Tabs []*Tab
}

// floatingModel is what the panel shows: the agents in the window, which one is
// in front, and which of its sessions. It holds ids only — the tabs themselves
// belong to Sessions, which may close one at any moment.
type floatingModel struct {
	agents []agentView
	// agent is the index into agents, session the index into that agent's tabs.
	agent   int
	session int
	// tabID is the session the panel last showed, so a reopen comes back to it.
	tabID string
}

// buildFloatingModel groups the live sessions by agent, newest first, and picks
// what the panel shows from the remembered agent kind and session id.
func buildFloatingModel(tabs []*Tab, wantAgent, wantTab string) floatingModel {
	byKind := map[string][]*Tab{}
	names := map[string]string{}
	for _, tab := range tabs {
		if tab == nil || tab.Term() == nil {
			continue
		}
		kind := tab.AgentKind
		if kind == "" {
			// A shell with no agent still belongs somewhere: the unnamed group.
			names[kind] = t("终端", "Terminal")
		} else if _, ok := names[kind]; !ok {
			names[kind] = tab.AgentName
			if names[kind] == "" {
				names[kind] = kind
			}
		}
		byKind[kind] = append(byKind[kind], tab)
	}
	var kinds []string
	for kind := range byKind {
		kinds = append(kinds, kind)
	}
	// The order is the agents' own, so the strip does not reshuffle when a
	// session closes: named agents alphabetically, the unnamed group last.
	sort.SliceStable(kinds, func(i, j int) bool {
		if (kinds[i] == "") != (kinds[j] == "") {
			return kinds[j] == ""
		}
		return strings.ToLower(names[kinds[i]]) < strings.ToLower(names[kinds[j]])
	})
	model := floatingModel{tabID: wantTab}
	for _, kind := range kinds {
		list := byKind[kind]
		sort.SliceStable(list, func(i, j int) bool {
			return list[i].StartedAt.After(list[j].StartedAt)
		})
		model.agents = append(model.agents, agentView{
			Kind:  kind,
			Name:  names[kind],
			Color: floatingAgentColor(kind),
			Tabs:  list,
		})
	}
	if len(model.agents) == 0 {
		return model
	}
	model.agent = model.agentIndex(wantAgent)
	if wantTab != "" {
		if index, ok := model.sessionIndex(wantTab); ok {
			model.agent = index.agent
			model.session = index.session
			model.tabID = wantTab
			return model
		}
	}
	return model
}

// agentIndex is the position of an agent kind, the first one when it is gone.
func (m floatingModel) agentIndex(kind string) int {
	for i, agent := range m.agents {
		if agent.Kind == kind {
			return i
		}
	}
	return 0
}

// sessionPosition is a session's place in the model.
type sessionPosition struct {
	agent, session int
}

// sessionIndex finds a session by id.
func (m floatingModel) sessionIndex(id string) (sessionPosition, bool) {
	for ai, agent := range m.agents {
		for si, tab := range agent.Tabs {
			if tab.ID == id {
				return sessionPosition{ai, si}, true
			}
		}
	}
	return sessionPosition{}, false
}

// empty reports whether the panel has nothing to show at all.
func (m floatingModel) empty() bool { return len(m.agents) == 0 }

// current returns the agent in front, and the session it shows.
func (m floatingModel) current() (agentView, *Tab, bool) {
	if m.agent < 0 || m.agent >= len(m.agents) {
		return agentView{}, nil, false
	}
	agent := m.agents[m.agent]
	if len(agent.Tabs) == 0 || m.session < 0 || m.session >= len(agent.Tabs) {
		return agent, nil, true
	}
	return agent, agent.Tabs[m.session], true
}

// currentTab is the session the panel shows, nil when there is none.
func (m floatingModel) currentTab() *Tab {
	_, tab, _ := m.current()
	return tab
}

// currentAgentKind names the agent in front, "" when the panel is empty.
func (m floatingModel) currentAgentKind() string {
	if m.agent < 0 || m.agent >= len(m.agents) {
		return ""
	}
	return m.agents[m.agent].Kind
}

// agentPosition labels the agent strip: "2/3".
func (m floatingModel) agentPosition() (int, int) {
	if len(m.agents) == 0 {
		return 0, 0
	}
	return m.agent + 1, len(m.agents)
}

// sessionPosition returns the session's place in its agent, 1-based.
func (m floatingModel) sessionPosition() (int, int) {
	agent, _, ok := m.current()
	if !ok || len(agent.Tabs) == 0 {
		return 0, 0
	}
	return m.session + 1, len(agent.Tabs)
}

// stepAgent moves to another agent, wrapping around, and shows its first
// session: switching agents should show the newest thing that agent did.
func (m floatingModel) stepAgent(delta int) floatingModel {
	if len(m.agents) == 0 {
		return m
	}
	m.agent = (m.agent + delta%len(m.agents) + len(m.agents)) % len(m.agents)
	m.session = 0
	if tab := m.currentTab(); tab != nil {
		m.tabID = tab.ID
	}
	return m
}

// selectAgent shows agent i, if it exists.
func (m floatingModel) selectAgent(i int) floatingModel {
	if i < 0 || i >= len(m.agents) {
		return m
	}
	m.agent, m.session = i, 0
	if tab := m.currentTab(); tab != nil {
		m.tabID = tab.ID
	}
	return m
}

// stepSession moves to another session of the same agent, wrapping around.
func (m floatingModel) stepSession(delta int) floatingModel {
	agent, _, ok := m.current()
	if !ok || len(agent.Tabs) == 0 {
		return m
	}
	n := len(agent.Tabs)
	m.session = (m.session + delta%n + n) % n
	if tab := m.currentTab(); tab != nil {
		m.tabID = tab.ID
	}
	return m
}

// selectSession shows session i of the agent in front.
func (m floatingModel) selectSession(i int) floatingModel {
	agent, _, ok := m.current()
	if !ok || i < 0 || i >= len(agent.Tabs) {
		return m
	}
	m.session = i
	if tab := m.currentTab(); tab != nil {
		m.tabID = tab.ID
	}
	return m
}

// dropSession forgets a session that closed: the panel keeps showing its
// neighbor, and the agent goes away with its last session.
func (m floatingModel) dropSession(id string) floatingModel {
	pos, ok := m.sessionIndex(id)
	if !ok {
		return m
	}
	agent := m.agents[pos.agent]
	agent.Tabs = append(append([]*Tab{}, agent.Tabs[:pos.session]...), agent.Tabs[pos.session+1:]...)
	if len(agent.Tabs) == 0 {
		m.agents = append(append([]agentView{}, m.agents[:pos.agent]...), m.agents[pos.agent+1:]...)
	} else {
		m.agents[pos.agent] = agent
	}
	if pos.agent < m.agent {
		m.agent--
	}
	if m.agent < 0 {
		m.agent = 0
	}
	if m.agent >= len(m.agents) {
		m.agent = maxInt(len(m.agents)-1, 0)
	}
	if m.agent < len(m.agents) {
		if n := len(m.agents[m.agent].Tabs); m.session >= n {
			m.session = maxInt(n-1, 0)
		}
	} else {
		m.session = 0
	}
	if tab := m.currentTab(); tab != nil {
		m.tabID = tab.ID
	} else {
		m.tabID = ""
	}
	return m
}

// statusOf classifies one session for the capsule.
func statusOf(tab *Tab, now time.Time) sessionStatus {
	if tab == nil {
		return statusIdle
	}
	if exited, _ := tab.Exited(); exited {
		return statusExited
	}
	if tab.NeedsAttention() {
		return statusWaiting
	}
	switch tab.Activity() {
	case attention.ActivityWorking:
		return statusRunning
	case attention.ActivityWaiting:
		return statusWaiting
	}
	// An agent that has worked at all and has printed nothing for a while is
	// between turns, which is what "finished" means to the capsule.
	if tab.StartedAt.IsZero() || now.Sub(tab.StartedAt) < time.Minute {
		return statusIdle
	}
	return statusFinished
}

// statusLabel is the capsule's short word for a status, with the elapsed time
// where a running session has one.
func statusLabel(status sessionStatus, elapsed time.Duration) string {
	switch status {
	case statusRunning:
		return fmt.Sprintf("%s %s", t("运行中", "Running"), shortDuration(elapsed))
	case statusFinished:
		return t("已完成", "Done")
	case statusWaiting:
		return t("待确认", "Waiting")
	case statusExited:
		return t("已退出", "Exited")
	}
	return t("空闲", "Idle")
}

// shortDuration renders an elapsed time the way a progress line does: 12s,
// 3m20s, 1h5m.
func shortDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	seconds := int(d.Round(time.Second) / time.Second)
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%dh%02dm", seconds/3600, seconds/60%60)
}

// capsuleText is what the collapsed capsule stands for: the agent's name and
// the status of its session, which the pill wears as its label and its tooltip
// because it has no room to draw them.
func capsuleText(m floatingModel, now time.Time) (name, status string, style reminderStyle) {
	agent, tab, ok := m.current()
	if !ok {
		return t("没有会话", "No session"), "", reminderNone
	}
	name = agent.Name
	state := statusOf(tab, now)
	elapsed := time.Duration(0)
	if tab != nil {
		elapsed = now.Sub(tab.StartedAt)
	}
	status = statusLabel(state, elapsed)
	switch state {
	case statusWaiting:
		// The agent stopped for an answer: this is what the capsule pulses for.
		return name, status, reminderFor(true, false)
	case statusRunning:
		return name, status, reminderFor(false, true)
	case statusFinished:
		// A turn ended and printed nothing since: the tint that says so.
		return name, status, reminderFor(false, false)
	}
	// An idle session or one that exited has nothing to announce.
	return name, status, reminderNone
}

// floatingAgentColor is an agent's brand hue as an ARGB word, from the same
// AgentAccent table the rail draws its marks with. The panel resolves it
// through the palette when it paints, so dark feels right for each agent.
func floatingAgentColor(kind string) int {
	switch strings.ToLower(kind) {
	case "claudecode", "claude":
		return 0xD97757
	case "codex":
		return 0x10A37F
	case "opencode":
		return 0x18181B
	case "deepseek":
		return 0x4D6BFE
	case "omp":
		return 0xF59E0B
	case "pi":
		return 0xF09082
	}
	return 0x8E8E93
}

// projectAndBranch names what the expanded panel's header shows.
func (a *App) floatingProjectAndBranch(tab *Tab) (name, branch string) {
	if tab == nil {
		return "", ""
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		if tab.WorkspacePath != "" {
			name = tab.WorkspacePath
		}
		return name, ""
	}
	name = project.Name
	if info, ok := a.panels[project.ID]; ok && info.branch != "" {
		return name, info.branch
	}
	return name, a.branchOfProject(project)
}
