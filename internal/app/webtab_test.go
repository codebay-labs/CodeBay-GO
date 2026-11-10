package app

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/dshembed"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/tabs"
)

// webSessions is a Sessions that repaints on the calling goroutine, which is
// what a headless app does.
func webSessions() *Sessions {
	return NewSessions(func(fn func()) { fn() }, nil)
}

// The blank tab the window opens is a placeholder, but an embedded session is
// a place of its own: the blank sweep must not close it, or every click on a
// session in the rail would open and immediately vanish.
func TestBlankSweepKeepsTheEmbeddedTab(t *testing.T) {
	a := &App{runs: webSessions()}
	blank := a.runs.AddBlank("p1", "/tmp/work", "New session 1")
	web := a.runs.OpenWeb("p1", "/tmp/work", "session-abc", "DeepSeek session")

	a.dropBlankTabs()

	if a.runs.Get(blank.ID) != nil {
		t.Error("the blank tab survived the sweep")
	}
	if a.runs.Get(web.ID) == nil {
		t.Fatal("the embedded tab was closed as if it were blank")
	}
	if !web.IsWeb() {
		t.Error("the embedded tab does not report itself as a web tab")
	}
	if web.Term() != nil {
		t.Error("the embedded tab holds a terminal")
	}
}

// An embedded tab is occupied, so the window still needs its blank page: the
// user's next new session must not take over the embedded tab's slot.
func TestEmbeddedTabDoesNotCountAsBlankPage(t *testing.T) {
	a := &App{
		runs:          webSessions(),
		projectList:   []projects.Project{{ID: "p1", Name: "P1", Path: "/tmp/work"}},
		activeProject: "p1",
	}
	web := a.runs.OpenWeb("p1", "/tmp/work", "session-abc", "DeepSeek session")

	a.ensureBlankTab()

	if a.activeTab == web.ID {
		t.Fatal("the window made the embedded tab its blank page")
	}
	blank := a.runs.Get(a.activeTab)
	if blank == nil || blank.Term() != nil || blank.IsWeb() {
		t.Fatalf("ensureBlankTab made %+v, want a blank terminal tab", blank)
	}
}

// terminal-tabs.json is shared with the other client, which knows only
// terminal tabs: an embedded session resumes from the rail, so it is not
// written there and cannot come back as a TUI tab on the next launch.
func TestEmbeddedTabIsNotPersisted(t *testing.T) {
	store := tabs.Open(filepath.Join(t.TempDir(), "terminal-tabs.json"))
	a := &App{runs: webSessions(), tabsStore: store}
	web := a.runs.OpenWeb("p1", "/tmp/work", "session-abc", "DeepSeek session")

	a.persistTabs()

	strips, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for workspace, list := range strips {
		for _, tab := range list {
			if tab.ID == web.ID {
				t.Fatalf("embedded tab %s was persisted under %q", tab.ID, workspace)
			}
		}
	}
}

// A web tab names its agent the same way a terminal tab does, so the rail mark
// and the tab strip keep the DeepSeek identity in both views.
func TestOpenWebNamesItsAgent(t *testing.T) {
	web := webSessions().OpenWeb("p1", "/tmp/work", "session-abc", "Title")
	if web.AgentKind != "deepSeek" {
		t.Errorf("AgentKind = %q, want deepSeek", web.AgentKind)
	}
	if web.AgentName != "DeepSeek" {
		t.Errorf("AgentName = %q, want DeepSeek", web.AgentName)
	}
	if web.ProjectID != "p1" || web.WorkspacePath != "/tmp/work" || web.SessionID != "session-abc" {
		t.Errorf("embedded tab = %+v", web)
	}
	if web.StartedAt.IsZero() {
		t.Error("StartedAt is zero")
	}
}

// The embedded-view switch belongs to the DSH agent's own settings entry, so
// the app reads it there: a stray top-level key never turns it on.
func TestDSHEmbeddedReadsTheAgentSetting(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]any
		want   bool
	}{
		{name: "absent", values: map[string]any{}},
		{name: "off in the agent entry", values: map[string]any{
			"agents": []any{"deepSeek", map[string]any{"kind": "deepSeek", "embeddedView": false}},
		}},
		{name: "on in the agent entry", want: true, values: map[string]any{
			"agents": []any{"deepSeek", map[string]any{"kind": "deepSeek", "embeddedView": true}},
		}},
		{name: "another agent's entry does not count", values: map[string]any{
			"agents": []any{"codex", map[string]any{"kind": "codex", "embeddedView": true}},
		}},
		{name: "legacy top-level key still enables it", want: true, values: map[string]any{
			"dshEmbeddedView": true,
		}},
		{name: "the agent entry wins over the legacy key", values: map[string]any{
			"dshEmbeddedView": true,
			"agents":          []any{"deepSeek", map[string]any{"kind": "deepSeek", "embeddedView": false}},
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			a := &App{settingsValues: test.values}
			if got := a.dshEmbedded(); got != test.want {
				t.Errorf("dshEmbedded() = %v, want %v", got, test.want)
			}
		})
	}
}

// An embedded session's tab wears the mark of the agent that runs it, not the
// composer's draft agent: the two disagreed and the tab showed the wrong icon.
func TestEmbeddedTabWearsItsOwnAgentMark(t *testing.T) {
	a := &App{
		runs: webSessions(),
		settingsValues: map[string]any{
			"defaultSessionAgent": "omp",
			"agents":              []any{"omp", map[string]any{"kind": "omp", "isEnabled": true}},
		},
	}
	web := a.runs.OpenWeb("p1", "/tmp/work", "session-abc", "DeepSeek session")
	if got := a.tabMarkKind(web); got != "deepSeek" {
		t.Errorf("embedded tab mark = %q, want deepSeek", got)
	}
	blank := a.runs.AddBlank("p1", "/tmp/work", "New session 1")
	if got := a.tabMarkKind(blank); got != "omp" {
		t.Errorf("blank tab mark = %q, want the draft agent omp", got)
	}
}

// The tab strip is one row tall, so a long session title is cut with an
// ellipsis instead of wrapping into a second line.
func TestTabTitleStaysOnOneLine(t *testing.T) {
	long := "Swift版与GO版UI一致性修复以及悬浮窗圆角与网格对齐的长标题测试"
	a := &App{runs: webSessions()}
	tab := a.runs.OpenWeb("p1", "/tmp/work", "session-abc", long)
	a.activeTab = tab.ID
	view := func(c *ui.Context) { a.tabStrip(c) }

	tt := ui.NewTester(view, 900, 60)
	tt.Frame()
	rect, ok := tt.Find(long)
	if !ok {
		t.Fatalf("the title %q is not drawn; texts = %v", long, tt.Texts())
	}
	if rect.H > 24 {
		t.Errorf("title height = %.1f, want one line", rect.H)
	}
}

// fakeEmbedHost stands in for the DSH host: it records the conversation it was
// asked to start and answers with a fixed Session id.
type fakeEmbedHost struct {
	mu        sync.Mutex
	cwd       string
	prompt    string
	sessionID string
	called    chan struct{}
	// failFirst makes the first StartSession fail, so the error card's retry
	// path can be exercised without a host.
	failFirst bool
	attempts  int
}

func (f *fakeEmbedHost) Ensure(context.Context) (dshembed.Endpoint, error) {
	return dshembed.Endpoint{Origin: "http://127.0.0.1:1"}, nil
}

func (f *fakeEmbedHost) StartSession(_ context.Context, cwd, prompt string) (string, error) {
	f.mu.Lock()
	f.cwd, f.prompt = cwd, prompt
	f.attempts++
	attempt := f.attempts
	f.mu.Unlock()
	f.notify()
	if f.failFirst && attempt == 1 {
		return "", errors.New("host is not ready")
	}
	return f.sessionID, nil
}

// notify closes called once, however many times the host is asked to start.
func (f *fakeEmbedHost) notify() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.called == nil {
		return
	}
	select {
	case <-f.called:
	default:
		close(f.called)
	}
}

func (f *fakeEmbedHost) SessionURL(sessionID string) string {
	return "http://127.0.0.1:1/?embed=1&session=" + url.QueryEscape(sessionID)
}

func (f *fakeEmbedHost) Stop() error     { return nil }
func (f *fakeEmbedHost) Available() bool { return true }

func (f *fakeEmbedHost) started() (cwd, prompt string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cwd, f.prompt
}

// waitForSessionID waits for the posted callbacks that learn the created
// Session, which run on their own goroutine.
func waitForSessionID(t *testing.T, tab *Tab) {
	t.Helper()
	waitFor(t, func() bool { return tab.SessionID != "" }, "the embedded tab never learned its Session id")
}

// waitFor polls a state the posted callbacks set from their own goroutine.
func waitFor(t *testing.T, ready func() bool, fail string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(fail)
}

// The blank page's composer with DSH picked is a conversation the app's own
// host starts: the tab is an embedded one, and no terminal is opened for it.
func TestComposerStartsDSHInTheEmbeddedView(t *testing.T) {
	host := &fakeEmbedHost{sessionID: "session-new", called: make(chan struct{})}
	a := &App{
		runs:     webSessions(),
		dshEmbed: host,
		settingsValues: map[string]any{
			"agents": []any{"deepSeek", map[string]any{
				"kind":         "deepSeek",
				"isEnabled":    true,
				"embeddedView": true,
			}},
		},
	}
	p := projects.Project{ID: "p1", Name: "P1", Path: "/tmp/work"}

	a.startSessions(p, []string{string(launch.DeepSeek)}, "", "写个测试")

	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.IsWeb() {
		t.Fatalf("active tab = %+v, want an embedded web tab", tab)
	}
	<-host.called
	waitForSessionID(t, tab)

	if cwd, prompt := host.started(); cwd != "/tmp/work" || prompt != "写个测试" {
		t.Errorf("host got cwd=%q prompt=%q, want /tmp/work and the typed prompt", cwd, prompt)
	}
	if tab.Title != "写个测试" {
		t.Errorf("title = %q, want the prompt", tab.Title)
	}
	if tab.Term() != nil {
		t.Error("the embedded conversation opened a terminal")
	}
}

// A worktree launch hands the host the worktree, not the project root.
func TestComposerHandsTheWorktreeToTheHost(t *testing.T) {
	host := &fakeEmbedHost{sessionID: "session-wt", called: make(chan struct{})}
	a := &App{runs: webSessions(), dshEmbed: host}

	a.openNewWebSession(projects.Project{ID: "p1", Name: "P1", Path: "/tmp/work"}, "/tmp/work-tree", "")

	<-host.called
	if cwd, _ := host.started(); cwd != "/tmp/work-tree" {
		t.Errorf("host cwd = %q, want the worktree", cwd)
	}
}

// The tab-strip new-session action goes through newSessionWith; with the
// embedded view on it must use the same path as the composer.
func TestNewSessionWithUsesTheEmbeddedView(t *testing.T) {
	host := &fakeEmbedHost{sessionID: "session-new"}
	a := &App{
		runs:     webSessions(),
		dshEmbed: host,
		settingsValues: map[string]any{
			"agents": []any{"deepSeek", map[string]any{
				"kind":         "deepSeek",
				"isEnabled":    true,
				"embeddedView": true,
			}},
		},
	}

	a.newSessionWith(projects.Project{ID: "p1", Name: "P1", Path: "/tmp/work"}, launch.DeepSeek, "", "hi")

	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.IsWeb() {
		t.Fatalf("active tab = %+v, want an embedded web tab", tab)
	}
}

// Only DSH has an embedded view, and only a composer launch has text to send:
// a bare new session still opens in a terminal.
func TestEmbedsNewSessionNeedsDSHAndAPrompt(t *testing.T) {
	embedded := func() *App {
		return &App{settingsValues: map[string]any{
			"agents": []any{"deepSeek", map[string]any{"kind": "deepSeek", "embeddedView": true}},
		}}
	}
	cases := []struct {
		name   string
		app    *App
		kind   launch.Kind
		prompt string
		want   bool
	}{
		{name: "dsh with prompt", app: embedded(), kind: launch.DeepSeek, prompt: "hi", want: true},
		{name: "dsh without prompt", app: embedded(), kind: launch.DeepSeek, prompt: "", want: false},
		{name: "dsh with blank prompt", app: embedded(), kind: launch.DeepSeek, prompt: "  \n ", want: false},
		{name: "other agent with prompt", app: embedded(), kind: launch.Claude, prompt: "hi", want: false},
		{name: "switch off", app: &App{}, kind: launch.DeepSeek, prompt: "hi", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.app.embedsNewSession(tc.kind, tc.prompt); got != tc.want {
				t.Errorf("embedsNewSession(%q, %q) = %v, want %v", tc.kind, tc.prompt, got, tc.want)
			}
		})
	}
}

// A host that fails before the Session exists leaves the tab on its error card;
// retrying must ask the host again instead of opening an empty page.
func TestFailedNewSessionRetriesFromTheErrorCard(t *testing.T) {
	host := &fakeEmbedHost{sessionID: "session-retry", called: make(chan struct{}), failFirst: true}
	a := &App{
		runs:     webSessions(),
		dshEmbed: host,
		settingsValues: map[string]any{
			"agents": []any{"deepSeek", map[string]any{"kind": "deepSeek", "isEnabled": true, "embeddedView": true}},
		},
	}
	p := projects.Project{ID: "p1", Name: "P1", Path: "/tmp/work"}
	a.openNewWebSession(p, "", "hi")

	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.IsWeb() {
		t.Fatalf("active tab = %+v, want an embedded web tab", tab)
	}
	waitFor(t, func() bool { return tab.webErr != "" }, "the failed host call never reached the tab")
	if got, want := tab.webErr, "host is not ready"; got != want {
		t.Fatalf("webErr = %q, want %q", got, want)
	}
	if tab.Prompt != "hi" {
		t.Errorf("Prompt = %q, want the composer text", tab.Prompt)
	}

	a.retryNewWebSession(tab)
	waitForSessionID(t, tab)

	if tab.SessionID != "session-retry" {
		t.Errorf("SessionID = %q, want session-retry", tab.SessionID)
	}
	if host.attempts != 2 {
		t.Errorf("StartSession calls = %d, want 2", host.attempts)
	}
}

// A tab that already has its Session has nothing to retry: re-asking the host
// would start a second conversation for one tab.
func TestRetryNewSessionLeavesAStartedTabAlone(t *testing.T) {
	host := &fakeEmbedHost{sessionID: "session-2"}
	a := &App{runs: webSessions(), dshEmbed: host}
	tab := a.runs.OpenWeb("p1", "/tmp/work", "session-1", "Existing")
	tab.Prompt = "hi"

	a.retryNewWebSession(tab)

	if host.attempts != 0 {
		t.Errorf("StartSession calls = %d, want 0", host.attempts)
	}
	if tab.SessionID != "session-1" {
		t.Errorf("SessionID = %q, want the existing id", tab.SessionID)
	}
}
