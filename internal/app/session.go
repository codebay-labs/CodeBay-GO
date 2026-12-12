package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/attention"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitdiff"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// TabKind tells what a tab shows: a program running in a terminal, or an
// embedded DSH session in a web view.
type TabKind int

const (
	// tabKindTerminal is a program in the terminal, the app's default tab.
	tabKindTerminal TabKind = iota
	// tabKindWeb is a DSH session shown by an embedded web view.
	tabKindWeb
	// tabKindAgent is an ACP conversation drawn by CodeBay itself: the agent
	// runs in the daemon, the timeline and the approvals are the app's.
	tabKindAgent
)

// Tab is one running terminal session shown in the strip.
type Tab struct {
	ID            string
	ProjectID     string
	WorkspacePath string
	AgentKind     string
	AgentName     string
	SessionID     string
	Title         string
	Prompt        string
	StartedAt     time.Time

	// kind is what the tab shows; URL and the web fields belong to an
	// embedded session, which has no terminal and no daemon.
	kind       TabKind
	URL        string
	webView    *mygo.WebView
	webLoading bool
	webErr     string

	// agent is the ACP conversation of a tabKindAgent tab. The process lives
	// in the daemon; these fields are the view of it this window draws.
	agentEntries []acp.Entry
	// agentImages caches decoded chat pictures per (entry, image): decoding a
	// screenshot on every frame saturates the main thread (2026-12-08 hang).
	agentImages map[[2]int]ui.ImageSource
	agentStatus string
	// agentTurnMs is when the current turn began, for the live row's seconds.
	agentTurnMs  int64
	agentError   string
	agentSession string
	restore      bool
	// cover marks the blank page's tab while it carries a pre-started ACP
	// session the user has not sent into yet: the strip keeps one chip.
	cover               bool
	agentRequest        *agentPendingRequest
	agentRequestPending int
	agentElicit         *agentPendingElicitation
	agentElicitPending  int
	agentElicitDraft    map[string]string
	agentQueue          []acpservice.QueuedPrompt
	agentStderr         []string
	agentStderrOpen     bool
	agentPlanOpen       bool
	agentTrayOpen       string
	agentUnreadDone     bool
	agentPromptHistory  []string
	agentHistoryIdx     int
	agentComposerThumbs map[string]ui.ImageSource
	agentToolOutputFull map[int]bool
	agentFindOpen       bool
	agentFindQuery      string
	agentFindIdx        int
	agentFindMatches    []int
	agentBranch         string
	agentBranchLoaded   bool
	agentStatusNote     string
	agentStatusNoteAt   time.Time
	// Unified Agent Inspector: per-session side panel (overview / diff / file)
	// with optional full-width overlay expansion.
	agentInspectorMode     string
	agentInspectorExpanded bool
	agentSplitDiffPath     string
	agentSplitDiffArea     string
	agentSplitDiff         *gitdiff.Patch
	agentSplitDiffState    *editor.DiffState
	agentSplitDiffErr      string
	agentSplitDiffBusy     bool
	agentSplitDiffWidth    float32
	agentSplitHadDock      bool
	agentSplitDiffSideBy   bool
	agentPreviewPath       string
	agentPreviewRel        string
	agentPreviewExternal   bool
	agentPreviewLine       int
	agentPreviewText       files.Text
	agentPreviewImage      ui.ImageSource
	agentPreviewErr        string
	agentPreviewBusy       bool
	agentPreviewMD         bool
	agentPreviewEditor     *editor.State
	agentPreviewEditorKey  string
	agentPreviewRecent     []string
	agentTurnDiffOpen      bool
	agentTurnDiffTitle     string
	agentTurnDiffPatch     string
	agentDraft             string
	agentExitCode          int

	// agentMeta is the session state the toolbar draws: settings, modes,
	// context usage and the slash commands the agent advertises.
	agentConfig      []acp.ConfigOption
	agentModes       []acp.ModeOption
	agentCurrentMode string
	agentUsage       *acp.Usage
	agentCommands    []acp.Command
	// pendingConfig holds menu picks made on a catalog-only cover (no session
	// yet); the start flushes them once the session reports ready.
	pendingConfig map[string]string
	// The composer menus keep their highlight, the query it belongs to, the
	// draft Escape dismissed, and a one-frame scroll-into-view request.
	agentSlashSel     int
	agentSlashQuery   string
	agentMentionSel   int
	agentMentionQuery string
	// The composer popovers carry their own search box, like the model picker.
	slashSearch   string
	mentionSearch string
	// mentionDirs expands folder rows of the file tree.
	mentionDirs map[string]bool
	// A picked command rides as a chip, not draft text: protected from edits,
	// removed whole by one Backspace on an empty draft. agentRefocus asks the
	// composer to hand the keyboard back after a pick closed a popover.
	agentSlashCmd    string
	agentRefocus     bool
	agentMenuEsc     string
	agentMenuReveal  bool
	agentImagePrompt bool
	agentAutoApprove bool
	agentJobs        []acpservice.Activity
	agentAgents      []acpservice.Activity

	// agentChanges is what the last turn left changed in the worktree.
	agentChanges        []acpservice.FileStat
	agentChangesAdded   int
	agentChangesRemoved int

	// agentAttachments are the files and images the composer will send.
	agentAttachments []agentAttachment
	// agentPasted carries over-size pastes as send-time blocks, not editor text.
	agentPasted []string
	// agentThoughtOpen and agentToolOpen remember which collapsible cards the
	// user expanded, keyed by entry index. The pointers stay stable across
	// frames so a disclosure's binding keeps its state.
	agentThoughtOpen map[int]*bool
	agentToolOpen    map[int]*bool
	// agentProcessOpen holds each collapsible thinking+tools block's state;
	// agentProcessCollapsed marks blocks already auto-closed at their conclusion.
	agentProcessOpen      map[int]*bool
	agentProcessCollapsed map[int]bool

	term     *terminal.Terminal
	exited   bool
	exitCode int
	failure  string
	activity attention.Activity
	// attention is what the last quiet tick decided: the session stopped and
	// is waiting on the user.
	attention bool
	// Surface is the window that opened the tab; every strip draws the tabs
	// of its own surface.
	Surface string
	// daemon and daemonID are the session's life in the daemon that owns it:
	// closing the tab kills through them, quitting just detaches.
	daemon   *daemonConn
	daemonID string
	// remote is the SSH destination whose daemon owns this tab; empty = local.
	remote string
	// agentList anchors the conversation: a virtual list following the tail
	// while the reader sits at the bottom, counting unread once they scroll up.
	agentList   *ui.ListState
	agentUnread int
	// spec, shell and lastTitleAt are what Restart relaunches with, and how
	// long the title has been still, which is how a finished turn is told
	// from a working one.
	spec        launch.Spec
	shell       bool
	lastTitleAt time.Time
	detector    attention.Detector
}

// NeedsAttention reports whether the session stopped and wants the user.
func (t *Tab) NeedsAttention() bool { return t.attention }

// Activity is what the agent's title last reported.
func (t *Tab) Activity() attention.Activity { return t.activity }

// Exited reports whether the program ended, with its code.
func (t *Tab) Exited() (bool, int) { return t.exited, t.exitCode }

// Term is the terminal a view shows.
func (t *Tab) Term() *terminal.Terminal { return t.term }

// IsWeb reports whether the tab shows an embedded web view instead of a
// program in the terminal.
func (t *Tab) IsWeb() bool { return t.kind == tabKindWeb }

// IsAgent reports whether the tab shows an ACP conversation CodeBay draws.
func (t *Tab) IsAgent() bool { return t.kind == tabKindAgent }

// matchesSession reports whether the tab is running the given conversation
// session ID, checking both terminal/web SessionID and ACP agentSession
// (excluding uncommitted blank cover tabs).
func (t *Tab) matchesSession(sessionID string) bool {
	if t == nil || sessionID == "" {
		return false
	}
	if t.SessionID == sessionID {
		return true
	}
	return t.IsAgent() && !t.cover && t.agentSession == sessionID
}

// sessionKeys returns the non-empty conversation session IDs associated with
// this tab so rail matching and deduplication cover both terminal/web tabs and
// ACP agent tabs.
func (t *Tab) sessionKeys() []string {
	if t == nil {
		return nil
	}
	var keys []string
	if t.SessionID != "" {
		keys = append(keys, t.SessionID)
	}
	if t.IsAgent() && !t.cover && t.agentSession != "" && t.agentSession != t.SessionID {
		keys = append(keys, t.agentSession)
	}
	return keys
}

// Sessions owns the running terminals. Every mutation reaches the app through
// update, which runs on the main thread.
type Sessions struct {
	mu      sync.Mutex
	tabs    []*Tab
	next    int
	update  func(func())
	options func() terminal.Options
	daemon  *daemonTransport
	// remotes are the server daemons, keyed by SSH destination; remoteOf maps
	// a project to its destination (empty = local).
	remotes  map[string]*daemonTransport
	remoteOf func(projectID string) string
}

// UseRemoteDaemon routes one destination's sessions to its server daemon.
func (s *Sessions) UseRemoteDaemon(host string, daemon *daemonTransport) {
	s.mu.Lock()
	if s.remotes == nil {
		s.remotes = map[string]*daemonTransport{}
	}
	s.remotes[host] = daemon
	s.mu.Unlock()
}

func (s *Sessions) remoteFor(projectID string) string {
	if s.remoteOf == nil {
		return ""
	}
	return s.remoteOf(projectID)
}

func (s *Sessions) daemonForProject(projectID string) *daemonTransport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host := s.remoteFor(projectID); host != "" {
		return s.remotes[host]
	}
	return s.daemon
}

func (s *Sessions) daemonForTab(t *Tab) *daemonTransport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.remote != "" {
		return s.remotes[t.remote]
	}
	return s.daemon
}

// UseDaemon makes the daemon own every session opened from now on.
func (s *Sessions) UseDaemon(daemon *daemonTransport) {
	s.mu.Lock()
	s.daemon = daemon
	s.mu.Unlock()
}

func (s *Sessions) daemonFor() *daemonTransport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.daemon
}

// DaemonID is the tab's session in the daemon, empty when the program is local.
func (t *Tab) DaemonID() string { return t.daemonID }

// NewSessions builds the registry. update schedules work on the main thread;
// options returns the base terminal options for the current settings.
func NewSessions(update func(func()), options func() terminal.Options) *Sessions {
	return &Sessions{update: update, options: options}
}

// List returns a snapshot of the tabs, oldest first.
func (s *Sessions) List() []*Tab {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Tab, len(s.tabs))
	copy(out, s.tabs)
	return out
}

// Get returns the tab with id, nil if it closed.
func (s *Sessions) Get(id string) *Tab {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tabs {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// Open starts spec in a new tab.
func (s *Sessions) Open(spec launch.Spec, projectID, agentName, sessionID, prompt string) (*Tab, error) {
	opts := s.options()
	opts.Dir = spec.WorkspacePath
	var conn *daemonConn
	var daemonID string
	if daemon := s.daemonForProject(projectID); daemon != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		spawned, id, err := daemon.spawn(ctx, spec)
		cancel()
		if err == nil {
			conn, daemonID = spawned, id
			opts.Conn = conn
			opts.ResizeByConn = true
		}
	}
	if conn == nil {
		// No daemon, or it refused: the program runs here, as it always could.
		opts.Command = spec.Argv
		if len(spec.Env) > 0 {
			opts.Env = append(opts.Env, spec.Environ()...)
		}
	}

	s.mu.Lock()
	s.next++
	tab := &Tab{
		ID:            fmt.Sprintf("tab-%d", s.next),
		ProjectID:     projectID,
		WorkspacePath: spec.WorkspacePath,
		AgentKind:     string(spec.Agent.Kind),
		AgentName:     spec.Agent.Name,
		SessionID:     sessionID,
		Prompt:        prompt,
		StartedAt:     time.Now(),
		spec:          spec,
		lastTitleAt:   time.Now(),
		daemon:        conn,
		daemonID:      daemonID,
		remote:        s.remoteFor(projectID),
	}
	s.tabs = append(s.tabs, tab)
	s.mu.Unlock()

	opts.OnTitle = func(title string) {
		s.update(func() { tab.adopt(title) })
	}
	opts.OnExit = func(code int) {
		s.update(func() {
			tab.exited = true
			tab.exitCode = code
			if code != 0 {
				tab.failure = fmt.Sprintf(t("进程退出，代码 %d", "Process exited with code %d"), code)
			}
		})
	}

	term, err := terminal.New(opts)
	if err != nil {
		s.remove(tab.ID)
		return nil, err
	}
	if conn != nil {
		conn.prepare(term)
	}
	tab.term = term
	return tab, nil
}

// AddBlank opens a tab with no program yet: the window's blank page. The first
// session started from it replaces it, as the Swift app does.
func (s *Sessions) AddBlank(projectID, workspacePath, title string) *Tab {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	tab := &Tab{
		ID:            fmt.Sprintf("tab-%d", s.next),
		ProjectID:     projectID,
		WorkspacePath: workspacePath,
		Title:         title,
		StartedAt:     time.Now(),
		Surface:       "main",
	}
	s.tabs = append(s.tabs, tab)
	return tab
}

// OpenWeb opens a tab that shows an embedded DSH session in a web view. The
// view itself is made by the app once the embed host is ready, so the tab
// mounts with a loading state first.
func (s *Sessions) OpenWeb(projectID, workspacePath, sessionID, title string) *Tab {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	tab := &Tab{
		ID:            fmt.Sprintf("tab-%d", s.next),
		ProjectID:     projectID,
		WorkspacePath: workspacePath,
		AgentKind:     string(launch.DeepSeek),
		AgentName:     "DeepSeek",
		SessionID:     sessionID,
		Title:         title,
		StartedAt:     time.Now(),
		kind:          tabKindWeb,
		Surface:       "main",
	}
	s.tabs = append(s.tabs, tab)
	return tab
}

// AttachCover turns the blank page's tab into the cover's pre-started ACP
// session in place: no second chip appears until the first send.
func (s *Sessions) AttachCover(tab *Tab, agentKind, agentName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tab.kind = tabKindAgent
	tab.AgentKind = agentKind
	tab.AgentName = agentName
	tab.agentStatus = "starting"
	tab.cover = true
}

// RevertBlank returns a cover tab to the empty page: a refused pre-start or
// an agent switch must not leave an error card or a stale session behind.
func (s *Sessions) RevertBlank(tab *Tab) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tab.kind = tabKindTerminal
	tab.AgentKind = ""
	tab.AgentName = ""
	tab.agentStatus = ""
	tab.agentError = ""
	tab.agentSession = ""
	tab.agentEntries = nil
	tab.agentImages = nil
	tab.agentCommands = nil
	tab.cover = false
}

// OpenAgent opens a tab for an ACP conversation. The process itself is started
// by the daemon once the tab exists, so the view has somewhere to show the
// starting state.
func (s *Sessions) OpenAgent(projectID, workspacePath, agentKind, agentName, title string) *Tab {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	tab := &Tab{
		// ACP ids are not tab-N: the daemon may still hold sessions whose tabs
		// a previous window had, and adopting one must not collide with a new
		// session started before the adopt.
		ID:            fmt.Sprintf("agent-%d-%d", time.Now().UnixNano(), s.next),
		ProjectID:     projectID,
		WorkspacePath: workspacePath,
		AgentKind:     agentKind,
		AgentName:     agentName,
		Title:         title,
		StartedAt:     time.Now(),
		kind:          tabKindAgent,
		agentStatus:   "starting",
		Surface:       "main",
	}
	s.tabs = append(s.tabs, tab)
	return tab
}

// AdoptAgent reopens a tab on a session the daemon still holds, with the id
// the daemon knows it by, so a window that quit keeping sessions comes back to
// the same conversation.
func (s *Sessions) AdoptAgent(id, projectID, workspacePath, agentKind, agentName, title string) *Tab {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Keep new tabs from reusing an id the daemon still holds: counters
	// restart with the window, adopted ids do not.
	if n, err := strconv.Atoi(strings.TrimPrefix(id, "tab-")); err == nil && n > s.next {
		s.next = n
	}
	tab := &Tab{
		ID:            id,
		ProjectID:     projectID,
		WorkspacePath: workspacePath,
		AgentKind:     agentKind,
		AgentName:     agentName,
		Title:         title,
		StartedAt:     time.Now(),
		kind:          tabKindAgent,
		agentStatus:   "starting",
		Surface:       "main",
	}
	s.tabs = append(s.tabs, tab)
	return tab
}

// OpenShell starts a login shell in dir.
func (s *Sessions) OpenShell(dir string) (*Tab, error) {
	opts := s.options()
	opts.Dir = dir

	s.mu.Lock()
	s.next++
	tab := &Tab{
		ID:            fmt.Sprintf("tab-%d", s.next),
		WorkspacePath: dir,
		AgentKind:     "shell",
		AgentName:     "shell",
		Title:         "shell",
		StartedAt:     time.Now(),
		shell:         true,
	}
	s.tabs = append(s.tabs, tab)
	s.mu.Unlock()

	opts.OnTitle = func(title string) { s.update(func() { tab.adopt(title) }) }
	opts.OnExit = func(code int) {
		s.update(func() {
			tab.exited = true
			tab.exitCode = code
		})
	}
	term, err := terminal.New(opts)
	if err != nil {
		s.remove(tab.ID)
		return nil, err
	}
	tab.term = term
	return tab, nil
}

// adopt reads an agent's state out of its title, as attention.Adopt defines it.
// The title clock is the only output signal the terminal plugin gives us: a
// spinner redraw resets it, and the tick tells a finished turn by its silence.
func (t *Tab) adopt(title string) {
	t.Title = strings.TrimSpace(title)
	t.lastTitleAt = time.Now()
	agent := &attention.Agent{ShortName: agentShortName(t.AgentKind)}
	adoption, ok := attention.Adopt(title, agent)
	if !ok {
		t.activity = attention.ActivityUnknown
		return
	}
	t.Title = adoption.Title
	t.activity = adoption.Activity
}

// agentShortName is the token an agent writes into its own title.
func agentShortName(kind string) string {
	switch kind {
	case "claudeCode":
		return "claude"
	case "codex":
		return "codex"
	case "openCode":
		return "opencode"
	case "deepSeek":
		return "deepseek"
	case "antigravity":
		return "antigravity"
	case "omp":
		return "omp"
	case "pi":
		return "pi"
	}
	return ""
}

// AttentionCount is how many live sessions are blocked on the user.
func (s *Sessions) AttentionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, tab := range s.tabs {
		if tab.attention && !tab.exited {
			count++
		}
	}
	return count
}

// LiveCount is how many tabs still hold a running program.
func (s *Sessions) LiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, tab := range s.tabs {
		if tab.Term() == nil {
			continue
		}
		if !tab.exited {
			count++
		}
	}
	return count
}

// Close ends a tab's program and forgets it.
func (s *Sessions) Close(id string) {
	tab := s.Get(id)
	if tab == nil {
		return
	}
	if conn := tab.daemon; conn != nil {
		// Ending a session is the daemon's work, and it answers when it gets to
		// it: the tab goes now and the kill finishes in the background, so a
		// busy daemon cannot freeze the window on a close.
		daemon := s.daemonForTab(tab)
		go func() {
			conn.kill()
			// The daemon is told before the connection goes: a close is not a
			// detach, and the session must not outlive its tab.
			if daemon != nil {
				daemon.forget(conn.client)
			}
		}()
	}
	if tab.term != nil {
		tab.term.Close()
	}
	if tab.webView != nil {
		tab.webView.Destroy()
	}
	s.remove(id)
}

// DetachAll drops the app's view of every session without ending it: what
// quitting leaves running in the daemon.
func (s *Sessions) DetachAll() {
	for _, tab := range s.List() {
		if tab.term != nil {
			tab.term.Close()
		}
	}
}

// Attach opens a tab on a session the daemon already holds, so a run that quit
// with its agents working comes back to the same screens.
func (s *Sessions) Attach(daemonID, title string, spec launch.Spec,
	projectID, agentName, sessionID, prompt, surface string) (*Tab, error) {
	daemon := s.daemonFor()
	if daemon == nil {
		return nil, errors.New(t("没有后台服务，无法恢复会话", "no daemon to restore the session from"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := daemon.attach(ctx, daemonID)
	if err != nil {
		return nil, err
	}
	opts := s.options()
	opts.Dir = spec.WorkspacePath
	opts.Conn = conn
	opts.ResizeByConn = true

	s.mu.Lock()
	s.next++
	tab := &Tab{
		ID:            fmt.Sprintf("tab-%d", s.next),
		ProjectID:     projectID,
		WorkspacePath: spec.WorkspacePath,
		AgentKind:     string(spec.Agent.Kind),
		AgentName:     agentName,
		SessionID:     sessionID,
		Prompt:        prompt,
		Title:         title,
		Surface:       surface,
		StartedAt:     time.Now(),
		spec:          spec,
		lastTitleAt:   time.Now(),
		daemon:        conn,
		daemonID:      daemonID,
	}
	s.tabs = append(s.tabs, tab)
	s.mu.Unlock()

	opts.OnTitle = func(next string) { s.update(func() { tab.adopt(next) }) }
	opts.OnExit = func(code int) {
		s.update(func() {
			tab.exited = true
			tab.exitCode = code
		})
	}
	term, err := terminal.New(opts)
	if err != nil {
		conn.Close()
		s.remove(tab.ID)
		return nil, err
	}
	conn.prepare(term)
	tab.term = term
	return tab, nil
}

// CloseAll ends every session.
func (s *Sessions) CloseAll() {
	for _, tab := range s.List() {
		s.Close(tab.ID)
	}
}

// Restart ends a tab's program and starts the same launch again.
func (s *Sessions) Restart(id string) (*Tab, error) {
	old := s.Get(id)
	if old == nil {
		return nil, fmt.Errorf(t("标签 %s 不存在", "Tab %s does not exist"), id)
	}
	spec := old.spec
	shell := old.shell
	dir := old.WorkspacePath
	projectID := old.ProjectID
	agentName := old.AgentName
	sessionID := old.SessionID
	prompt := old.Prompt
	s.Close(id)
	if shell {
		return s.OpenShell(dir)
	}
	return s.Open(spec, projectID, agentName, sessionID, prompt)
}

// observe takes one look at the tab and keeps NeedsAttention on while a notice
// is outstanding, which is what the strip and the window title draw.
func (t *Tab) observe(quiet, threshold time.Duration) attention.Signal {
	signal := t.detector.Observe(true, true, t.activity, quiet, threshold)
	t.attention = t.detector.IsPending
	return signal
}

// tickAttention looks at every session once a second and decides which ones
// stopped wanting nothing. A plain shell has no turns and is never announced.
// ponytail: the clock is the title's, not the output's — the terminal plugin
// exposes no output callback; add one there if a silent agent must be caught
// mid-work.
func (a *App) tickAttention() {
	enabled, threshold, _ := a.notifications()
	for _, tab := range a.runs.List() {
		if tab.IsAgent() {
			tab.attention = tab.agentStatus == "needs_input"
			continue
		}
		if tab.exited || tab.AgentKind == "shell" {
			tab.detector.Reset()
			tab.attention = false
			continue
		}
		quiet := time.Since(tab.lastTitleAt)
		if tab.lastTitleAt.IsZero() {
			quiet = 0
		}
		signal := tab.observe(quiet, threshold)
		if signal.Kind == attention.SignalNeedsAttention && enabled && tab.ID != a.activeTab {
			a.notifyAttention(tab, signal.Reason)
		}
	}
}

func (s *Sessions) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.tabs {
		if t.ID == id {
			s.tabs = append(s.tabs[:i], s.tabs[i+1:]...)
			return
		}
	}
}

// tabOnSurface reports whether a session belongs to a window surface: an
// unset surface is the main window's, as sessions saved before surfaces were.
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
// and its saved list all read this.
func (a *App) mainTabs() []*Tab {
	var out []*Tab
	for _, tab := range a.runs.List() {
		if tabOnSurface(tab, "main") {
			out = append(out, tab)
		}
	}
	return out
}
