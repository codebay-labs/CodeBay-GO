package app

import (
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/launch"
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

	term     *terminal.Terminal
	exited   bool
	exitCode int
	failure  string
}

// Exited reports whether the program ended, with its code.
func (t *Tab) Exited() (bool, int) { return t.exited, t.exitCode }

// Term is the terminal a view shows.
func (t *Tab) Term() *terminal.Terminal { return t.term }

// Sessions owns the running terminals. Every mutation reaches the app through
// update, which runs on the main thread.
type Sessions struct {
	mu      sync.Mutex
	tabs    []*Tab
	next    int
	update  func(func())
	options func() terminal.Options
}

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
	opts.Command = spec.Argv
	opts.Dir = spec.WorkspacePath
	if len(spec.Env) > 0 {
		opts.Env = append(opts.Env, spec.Environ()...)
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
	}
	s.tabs = append(s.tabs, tab)
	s.mu.Unlock()

	opts.OnTitle = func(title string) {
		s.update(func() { tab.Title = title })
	}
	opts.OnExit = func(code int) {
		s.update(func() {
			tab.exited = true
			tab.exitCode = code
			if code != 0 {
				tab.failure = fmt.Sprintf("进程退出，代码 %d", code)
			}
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
	}
	s.tabs = append(s.tabs, tab)
	s.mu.Unlock()

	opts.OnTitle = func(title string) { s.update(func() { tab.Title = title }) }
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

// Close ends a tab's program and forgets it.
func (s *Sessions) Close(id string) {
	tab := s.Get(id)
	if tab == nil {
		return
	}
	if tab.term != nil {
		tab.term.Close()
	}
	s.remove(id)
}

// CloseAll ends every session.
func (s *Sessions) CloseAll() {
	for _, tab := range s.List() {
		s.Close(tab.ID)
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
