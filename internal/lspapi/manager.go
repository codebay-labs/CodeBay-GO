// Package lspapi owns the daemon's language server processes: it starts and
// reuses servers per (host, server spec, workspace root), keeps the shadow
// document table and diagnostics cache that editor clients synchronize
// against, and answers completion, navigation, formatting and code action
// queries on their behalf. Clients are thin RPC consumers; no language server
// runs inside a window anymore.
package lspapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	// DefaultRequestTimeout caps one editor query against a language server.
	DefaultRequestTimeout = 8 * time.Second
	// DefaultInitTimeout caps the initialize handshake.
	DefaultInitTimeout = 20 * time.Second
	// DefaultIdleTimeout stops a workspace that has had no open documents and
	// no requests for this long.
	DefaultIdleTimeout = 20 * time.Minute

	startupGrace     = 5 * time.Second
	shutdownTimeout  = 2 * time.Second
	installTimeout   = 10 * time.Minute
	crashResetWindow = 60 * time.Second
	maxCrashRestarts = 3

	// Wire limits. They keep one misbehaving server from filling the 4 MiB
	// frame budget or the daemon's memory.
	maxCompletions           = 2000
	maxReferences            = 5000
	maxDefinitions           = 500
	maxDocumentSymbols       = 5000
	maxWorkspaceSymbols      = 120
	maxCodeActions           = 500
	maxInlayHints            = 2000
	maxDiagnostics           = 500
	maxDiagnosticMessageRune = 2000
	maxDiagnosticsEventBytes = 1 << 20 // 1 MiB inside the 4 MiB frame budget
	maxWorkspaceEditFiles    = 500
	maxWorkspaceEditEdits    = 20000
	maxCustomServers         = 64
	maxLanguageSettings      = 256
	maxSettingText           = 4096
	maxSettingList           = 64
)

// Options configures a Manager. Every external effect (process start, install,
// settings, projects, events) is a seam so tests never touch a real language
// server or the network.
type Options struct {
	// ProjectRoots returns the local project directories language servers may
	// be started in. A workspace outside every returned root is rejected, so a
	// paired client cannot make the daemon run a server in an arbitrary
	// directory. The list is read on each validation, so a project added later
	// becomes usable without a reload.
	ProjectRoots func() []string
	// AllowedRoots are additional local directories accepted as workspaces.
	// Embedders and tests use this; production relies on ProjectRoots.
	AllowedRoots []string
	// SettingsValues returns the raw settings tree (settings.Document.Values).
	// The manager reads the "lsp" subtree from it on New and Reload.
	SettingsValues func() map[string]any
	// SaveConfig persists the custom servers and language overrides written by
	// lsp.config.set. Nil keeps the change in memory only (tests).
	SaveConfig func(servers []protocol.LSPServerSetting, languages map[string]protocol.LSPLanguageSettings) error
	// Broadcast publishes a daemon event. Nil drops events.
	Broadcast func(kind string, payload any)
	// Find resolves the executable for a spec. Nil uses lsp.Find. Tests inject
	// a probe so they never depend on a real binary on PATH.
	Find func(spec *lsp.ServerSpec) (lsp.Executable, bool)
	// Installed reports whether an executable is installed without settings
	// overrides. Nil uses lsp.Installed.
	Installed func(spec *lsp.ServerSpec) (lsp.Executable, bool)
	// InstallPlan resolves the unattended installer argv for a spec. Nil uses
	// lsp.InstallPlan.
	InstallPlan func(spec *lsp.ServerSpec) ([]string, bool)
	// Runner starts one language server for a resolved executable in dir. Nil
	// starts a local process with lsp.Start.
	Runner func(exec lsp.Executable, dir string) (*lsp.Client, error)
	// InstallRunner runs one unattended install argv. Nil uses lsp.Install.
	InstallRunner func(ctx context.Context, argv []string) error
	// IdleTimeout stops workspaces without open documents after this long. A
	// zero value selects DefaultIdleTimeout; a negative value disables idle
	// reclamation.
	IdleTimeout time.Duration
	// ReapInterval is how often idle workspaces are checked. Zero derives a
	// value from IdleTimeout.
	ReapInterval time.Duration
	// RequestTimeout caps editor queries and document sync calls. Zero selects
	// DefaultRequestTimeout.
	RequestTimeout time.Duration
	// InitTimeout caps the initialize handshake. Zero selects DefaultInitTimeout.
	InitTimeout time.Duration
	// CrashRestartDelay is the wait before the first automatic restart after a
	// crash; later attempts back off from it. Zero selects 25ms.
	CrashRestartDelay time.Duration
	// Now returns the current time. Nil uses time.Now.
	Now func() time.Time
	// Logf receives lifecycle messages. Nil discards them.
	Logf func(format string, args ...any)
}

// Errors used inside the manager; Service maps them to protocol errors.
var (
	errWorkspaceClosed = errors.New("language server workspace is closed")
	errDocumentNotOpen = errors.New("document is not open")
	errServerGone      = errors.New("language server connection is gone")
	errManagerClosed   = errors.New("language server manager is closed")
)

// serverMissingError reports that the executable for a spec is not installed.
type serverMissingError struct {
	spec      *lsp.ServerSpec
	hint      string
	available bool
}

func (e *serverMissingError) Error() string {
	if e.hint != "" {
		return fmt.Sprintf("language server %s is not installed: %s", e.spec.Name, e.hint)
	}
	return fmt.Sprintf("language server %s is not installed", e.spec.Name)
}

// documentConflictError reports that a client sent text or a version the
// shadow document cannot accept monotonically.
type documentConflictError struct {
	reason    string
	current   int
	requested int
}

func (e *documentConflictError) Error() string {
	return fmt.Sprintf("document version conflict (%s): daemon has version %d, request has version %d", e.reason, e.current, e.requested)
}

// Manager is the daemon-lifetime owner of language server workspaces, shadow
// documents, diagnostics and install attempts.
type Manager struct {
	opts Options

	mu         sync.Mutex
	closed     bool
	closeOnce  sync.Once
	workspaces map[string]*workspace
	installs   map[string]*installRecord

	configMu sync.Mutex
	override *lspConfig

	baseCtx    context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	reaperStop chan struct{}

	requestTimeout time.Duration
	initTimeout    time.Duration
	idleTimeout    time.Duration
	reapInterval   time.Duration
	crashDelay     time.Duration
}

// installRecord is one install attempt for a server spec.
type installRecord struct {
	state protocol.LSPInstallState
}

// document is one entry of a workspace's shadow document table.
type document struct {
	uri        string
	path       string
	languageID string
	version    int
	text       string
	// opened is true when the current server connection has received didOpen
	// for this document. A crash clears it; the next start resends didOpen.
	opened bool
}

// workspace is one language server process plus the documents rooted in it.
// Its key is (host, spec id, server root): every window, tab and device that
// needs the same server for the same folder shares this entry.
type workspace struct {
	m          *Manager
	key        string
	host       string
	specID     string
	workspace  string // the project root the caller asked for
	root       string // the folder the server was rooted at
	samplePath string // the file that selected spec/root, "" when pinned
	pinnedSpec string // explicit spec_id from the caller, "" when resolved by path
	createdAt  time.Time

	mu                 sync.Mutex
	spec               *lsp.ServerSpec
	exec               lsp.Executable
	state              string
	client             *lsp.Client
	syncKind           int
	supportsInlayHints bool
	supportsResolve    bool
	serverName         string
	serverVersion      string
	startedAt          time.Time
	lastUsed           time.Time
	lastErr            string
	docs               map[string]*document
	diags              map[string]*protocol.LSPDiagnosticsSnapshot
	closed             bool

	starting      bool
	ready         chan struct{}
	startErr      error
	crashRestarts int
	lastCrashAt   time.Time
}

// New builds a manager and applies the current settings. The reaper only runs
// when idle reclamation is enabled.
func New(opts Options) *Manager {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = DefaultRequestTimeout
	}
	if opts.InitTimeout <= 0 {
		opts.InitTimeout = DefaultInitTimeout
	}
	if opts.IdleTimeout == 0 {
		opts.IdleTimeout = DefaultIdleTimeout
	}
	if opts.CrashRestartDelay <= 0 {
		opts.CrashRestartDelay = 25 * time.Millisecond
	}
	if opts.Runner == nil {
		opts.Runner = func(exec lsp.Executable, dir string) (*lsp.Client, error) {
			return lsp.Start(exec.Command, exec.Args, dir, exec.Env...)
		}
	}
	if opts.InstallRunner == nil {
		opts.InstallRunner = func(ctx context.Context, argv []string) error {
			return lsp.Install(ctx, argv)
		}
	}
	baseCtx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		opts:           opts,
		workspaces:     map[string]*workspace{},
		installs:       map[string]*installRecord{},
		baseCtx:        baseCtx,
		cancel:         cancel,
		requestTimeout: opts.RequestTimeout,
		initTimeout:    opts.InitTimeout,
		idleTimeout:    opts.IdleTimeout,
		crashDelay:     opts.CrashRestartDelay,
	}
	if m.idleTimeout > 0 {
		interval := opts.ReapInterval
		if interval <= 0 {
			interval = m.idleTimeout / 4
			if interval < 10*time.Millisecond {
				interval = 10 * time.Millisecond
			}
			if interval > 30*time.Second {
				interval = 30 * time.Second
			}
		}
		m.reapInterval = interval
		m.reaperStop = make(chan struct{})
		m.wg.Add(1)
		go m.reapLoop()
	}
	m.applyConfig(m.currentConfig())
	m.logf("language server manager started (root validation %v)", opts.ProjectRoots != nil || len(opts.AllowedRoots) > 0)
	return m
}

func (m *Manager) now() time.Time { return m.opts.Now() }

func (m *Manager) logf(format string, args ...any) {
	if m.opts.Logf != nil {
		m.opts.Logf(format, args...)
	}
}

// currentConfig reads the LSP configuration from the in-memory override (set by
// config.set when nothing persists) or from the settings tree.
func (m *Manager) currentConfig() lspConfig {
	m.configMu.Lock()
	override := m.override
	m.configMu.Unlock()
	if override != nil {
		return *override
	}
	if m.opts.SettingsValues == nil {
		return lspConfig{languages: map[string]lsp.LanguageSettings{}}
	}
	return parseSettingsConfig(m.opts.SettingsValues())
}

// applyConfig hands the configuration to the resolver, which owns SpecForPath,
// Find and SettingsForLanguage.
func (m *Manager) applyConfig(cfg lspConfig) {
	lsp.SetLanguages(cfg.languages)
	lsp.SetCustom(cfg.servers)
}

// Reload re-reads the LSP settings and reconciles running workspaces: a
// workspace whose server, executable, arguments or environment changed is
// restarted in place, and one whose server no longer resolves is stopped.
func (m *Manager) Reload() []protocol.LSPWorkspaceInfo {
	cfg := m.currentConfig()
	m.applyConfig(cfg)

	m.mu.Lock()
	spaces := make([]*workspace, 0, len(m.workspaces))
	for _, w := range m.workspaces {
		spaces = append(spaces, w)
	}
	m.mu.Unlock()

	for _, w := range spaces {
		spec, exec, ok := m.resolveForWorkspace(w)
		if !ok {
			m.closeWorkspace(w, protocol.LSPReasonConfigChanged)
			continue
		}
		w.mu.Lock()
		sameTarget := w.spec != nil && w.spec.ID == spec.ID
		sameExec := sameTarget && equalExecutables(w.exec, exec)
		wasRunning := w.client != nil || w.starting
		if sameTarget {
			w.spec = spec
		}
		w.mu.Unlock()
		if sameTarget && sameExec {
			continue
		}
		if !sameTarget {
			m.closeWorkspace(w, protocol.LSPReasonConfigChanged)
			continue
		}
		if wasRunning {
			ctx, cancel := context.WithTimeout(m.baseCtx, m.initTimeout+startupGrace)
			_ = w.restart(ctx, protocol.LSPReasonConfigChanged)
			cancel()
		}
	}
	return m.WorkspaceInfos()
}

// resolveForWorkspace re-resolves the spec, executable and root a workspace had
// been created with under the current configuration.
func (m *Manager) resolveForWorkspace(w *workspace) (*lsp.ServerSpec, lsp.Executable, bool) {
	w.mu.Lock()
	sample := w.samplePath
	pinned := w.pinnedSpec
	oldRoot := w.root
	oldWorkspace := w.workspace
	w.mu.Unlock()
	var spec *lsp.ServerSpec
	if pinned != "" {
		spec = lsp.SpecByID(pinned)
	} else if sample != "" {
		spec = lsp.SpecForPath(sample)
	}
	if spec == nil {
		return nil, lsp.Executable{}, false
	}
	root := oldWorkspace
	if sample != "" {
		root = lsp.RootFor(spec, sample, oldWorkspace)
	}
	if filepath.Clean(root) != filepath.Clean(oldRoot) {
		return nil, lsp.Executable{}, false
	}
	exec, ok := m.findExecutable(spec)
	if !ok {
		// A missing executable is handled when the workspace starts so the
		// caller gets the install hint; keep the workspace in place.
		exec = lsp.Executable{Spec: spec, Command: spec.Command, Args: spec.Args}
	}
	return spec, exec, true
}

// findExecutable resolves the executable for a spec through the injected
// probe, falling back to the process-wide lsp resolution.
func (m *Manager) findExecutable(spec *lsp.ServerSpec) (lsp.Executable, bool) {
	if m.opts.Find != nil {
		return m.opts.Find(spec)
	}
	return lsp.Find(spec)
}

// installedExecutable reports whether a spec's executable is present without
// starting anything.
func (m *Manager) installedExecutable(spec *lsp.ServerSpec) (lsp.Executable, bool) {
	if m.opts.Installed != nil {
		return m.opts.Installed(spec)
	}
	return lsp.Installed(spec)
}

// installPlan returns the unattended installer argv for a spec.
func (m *Manager) installPlan(spec *lsp.ServerSpec) ([]string, bool) {
	if m.opts.InstallPlan != nil {
		return m.opts.InstallPlan(spec)
	}
	return lsp.InstallPlan(spec)
}

// Close stops every language server, cancels installs and waits for the
// manager's goroutines to finish. It is safe to call more than once.
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		spaces := make([]*workspace, 0, len(m.workspaces))
		for _, w := range m.workspaces {
			spaces = append(spaces, w)
		}
		m.workspaces = map[string]*workspace{}
		m.mu.Unlock()

		if m.reaperStop != nil {
			close(m.reaperStop)
		}
		m.cancel()
		for _, w := range spaces {
			w.stop(protocol.LSPReasonShutdown)
		}
		m.wg.Wait()
	})
}

// ---------------------------------------------------------------------------
// Workspace lookup and validation
// ---------------------------------------------------------------------------

func workspaceKey(host, specID, root string) string {
	return host + "\x00" + specID + "\x00" + root
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// allowedRoots returns every local directory a workspace may live under.
func (m *Manager) allowedRoots() []string {
	var roots []string
	add := func(root string) {
		root = strings.TrimSpace(root)
		if root == "" {
			return
		}
		absolute, err := filepath.Abs(root)
		if err != nil {
			return
		}
		roots = append(roots, filepath.Clean(absolute))
	}
	if m.opts.ProjectRoots != nil {
		for _, root := range m.opts.ProjectRoots() {
			add(root)
		}
	}
	for _, root := range m.opts.AllowedRoots {
		add(root)
	}
	return roots
}

// validateWorkspace accepts an existing directory under a registered project
// root. It never trusts the caller's path value as a command working directory
// on its own.
func (m *Manager) validateWorkspace(workspace string) (string, error) {
	raw := strings.TrimSpace(workspace)
	if raw == "" {
		return "", codedError(protocol.CodeInvalidParams, "workspace root is required", nil)
	}
	if !filepath.IsAbs(raw) {
		return "", codedError(protocol.CodeInvalidParams, "workspace root must be an absolute path", map[string]any{"workspace": raw})
	}
	clean := filepath.Clean(raw)
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return "", codedError(protocol.CodeInvalidParams, "workspace root is not an existing directory", map[string]any{"workspace": clean})
	}
	for _, root := range m.allowedRoots() {
		if clean == root || withinRoot(root, clean) {
			return clean, nil
		}
	}
	return "", codedError(protocol.CodeInvalidParams, "workspace root is not a registered project directory", map[string]any{"workspace": clean})
}

// checkHost rejects remote hosts: Wave 1 runs language servers on the local
// machine only. HostRouteMiddleware forwards remote calls before they reach
// this handler; a direct call with host set gets host_unavailable.
func checkHost(host string) error {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return nil
	}
	return codedError(protocol.CodeHostUnavailable, "remote language servers are not available on this daemon", map[string]any{"host": trimmed})
}

// cleanDocumentPath validates a document path inside a workspace root.
func cleanDocumentPath(workspace, path string) (string, error) {
	raw := strings.TrimSpace(path)
	if raw == "" {
		return "", codedError(protocol.CodeInvalidParams, "document path is required", nil)
	}
	if !filepath.IsAbs(raw) {
		return "", codedError(protocol.CodeInvalidParams, "document path must be an absolute path", map[string]any{"path": raw})
	}
	clean := filepath.Clean(raw)
	if !withinRoot(workspace, clean) {
		return "", codedError(protocol.CodeInvalidParams, "document path is outside the workspace root", map[string]any{"path": clean, "workspace": workspace})
	}
	return clean, nil
}

// resolveSpec picks the server spec for a path or an explicit spec id.
func resolveSpec(path, specID string) (*lsp.ServerSpec, error) {
	if id := strings.TrimSpace(specID); id != "" {
		spec := lsp.SpecByID(id)
		if spec == nil {
			return nil, codedError(protocol.CodeNotFound, fmt.Sprintf("unknown language server %q", id), map[string]any{"reason": "unknown_server", "spec_id": id})
		}
		return spec, nil
	}
	if path != "" {
		spec := lsp.SpecForPath(path)
		if spec == nil {
			return nil, codedError(protocol.CodeNotFound, "no language server is configured for this file", map[string]any{"reason": "no_server", "path": path})
		}
		return spec, nil
	}
	return nil, codedError(protocol.CodeInvalidParams, "a document path or a server spec id is required", nil)
}

// workspaceTarget is a resolved (host, spec, root) identity for one request.
type workspaceTarget struct {
	host       string
	workspace  string
	root       string
	spec       *lsp.ServerSpec
	samplePath string
	pinnedSpec string
}

// resolveTarget validates the request and resolves the spec and server root.
// When path is empty the workspace root itself becomes the server root.
func (m *Manager) resolveTarget(host, workspace, path, specID string, requirePath bool) (workspaceTarget, error) {
	if err := checkHost(host); err != nil {
		return workspaceTarget{}, err
	}
	wsRoot, err := m.validateWorkspace(workspace)
	if err != nil {
		return workspaceTarget{}, err
	}
	var absPath string
	if strings.TrimSpace(path) != "" {
		absPath, err = cleanDocumentPath(wsRoot, path)
		if err != nil {
			return workspaceTarget{}, err
		}
	}
	if requirePath && absPath == "" {
		return workspaceTarget{}, codedError(protocol.CodeInvalidParams, "a document path is required", nil)
	}
	spec, err := resolveSpec(absPath, specID)
	if err != nil {
		return workspaceTarget{}, err
	}
	root := wsRoot
	if absPath != "" {
		root = filepath.Clean(lsp.RootFor(spec, absPath, wsRoot))
		if !withinRoot(wsRoot, root) {
			root = wsRoot
		}
	}
	target := workspaceTarget{
		host:       "",
		workspace:  wsRoot,
		root:       root,
		spec:       spec,
		samplePath: absPath,
	}
	if strings.TrimSpace(specID) != "" {
		target.pinnedSpec = strings.TrimSpace(specID)
	}
	return target, nil
}

// findWorkspace looks up a workspace by exact key, falling back to any
// workspace serving the same project and spec whose root contains the path.
func (m *Manager) findWorkspace(target workspaceTarget, path string) *workspace {
	key := workspaceKey(target.host, target.spec.ID, target.root)
	m.mu.Lock()
	defer m.mu.Unlock()
	if w, ok := m.workspaces[key]; ok {
		return w
	}
	var best *workspace
	for _, w := range m.workspaces {
		if w.host != target.host || w.workspace != target.workspace || w.specID != target.spec.ID {
			continue
		}
		if path != "" && !withinRoot(w.root, path) {
			continue
		}
		if best == nil || len(w.root) > len(best.root) {
			best = w
		}
	}
	return best
}

// getOrCreateWorkspace returns the shared workspace for target, creating an
// entry in the starting state when none exists.
func (m *Manager) getOrCreateWorkspace(target workspaceTarget) *workspace {
	key := workspaceKey(target.host, target.spec.ID, target.root)
	m.mu.Lock()
	if w, ok := m.workspaces[key]; ok {
		m.mu.Unlock()
		w.touch()
		return w
	}
	w := &workspace{
		m:          m,
		key:        key,
		host:       target.host,
		specID:     target.spec.ID,
		workspace:  target.workspace,
		root:       target.root,
		samplePath: target.samplePath,
		pinnedSpec: target.pinnedSpec,
		createdAt:  m.now(),
		spec:       target.spec,
		exec:       lsp.Executable{Spec: target.spec, Command: target.spec.Command, Args: append([]string(nil), target.spec.Args...)},
		state:      protocol.LSPStateStarting,
		lastUsed:   m.now(),
		docs:       map[string]*document{},
		diags:      map[string]*protocol.LSPDiagnosticsSnapshot{},
	}
	m.workspaces[key] = w
	m.mu.Unlock()
	return w
}

// removeWorkspace drops a workspace entry if it is still the registered one.
func (m *Manager) removeWorkspace(w *workspace) {
	m.mu.Lock()
	if current, ok := m.workspaces[w.key]; ok && current == w {
		delete(m.workspaces, w.key)
	}
	m.mu.Unlock()
}

// closeWorkspace stops a workspace and removes it from the table.
func (m *Manager) closeWorkspace(w *workspace, reason string) {
	m.removeWorkspace(w)
	w.stop(reason)
}

// shutdownClient asks a server to exit and closes its pipes. The request is
// bounded so a hung server cannot hold up a restart or daemon shutdown.
func shutdownClient(client *lsp.Client) {
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	_ = client.Shutdown(ctx)
}

// ---------------------------------------------------------------------------
// Workspace lifecycle
// ---------------------------------------------------------------------------

// OpenWorkspace ensures a language server workspace for target and waits for
// its first start to settle. A missing executable answers not_found with the
// install hint in the error data.
func (m *Manager) OpenWorkspace(ctx context.Context, host, workspace, path, specID string) (protocol.LSPWorkspaceInfo, error) {
	if m.isClosed() {
		return protocol.LSPWorkspaceInfo{}, errManagerClosed
	}
	target, err := m.resolveTarget(host, workspace, path, specID, false)
	if err != nil {
		return protocol.LSPWorkspaceInfo{}, err
	}
	w := m.getOrCreateWorkspace(target)
	w.touch()
	ctx, cancel := context.WithTimeout(ctx, m.initTimeout+startupGrace)
	defer cancel()
	if err := w.ensureStartedReason(ctx, protocol.LSPReasonOpen); err != nil {
		return protocol.LSPWorkspaceInfo{}, m.mapError(err, w)
	}
	return w.info(), nil
}

// WorkspaceInfos lists every workspace the daemon currently knows.
func (m *Manager) WorkspaceInfos() []protocol.LSPWorkspaceInfo {
	m.mu.Lock()
	spaces := make([]*workspace, 0, len(m.workspaces))
	for _, w := range m.workspaces {
		spaces = append(spaces, w)
	}
	m.mu.Unlock()
	infos := make([]protocol.LSPWorkspaceInfo, 0, len(spaces))
	for _, w := range spaces {
		infos = append(infos, w.info())
	}
	sort.Slice(infos, func(i, j int) bool {
		if infos[i].Host != infos[j].Host {
			return infos[i].Host < infos[j].Host
		}
		if infos[i].Workspace != infos[j].Workspace {
			return infos[i].Workspace < infos[j].Workspace
		}
		if infos[i].SpecID != infos[j].SpecID {
			return infos[i].SpecID < infos[j].SpecID
		}
		return infos[i].Root < infos[j].Root
	})
	return infos
}

// matchesFilter reports whether w matches a workspace filter.
func (w *workspace) matchesFilter(filter protocol.LSPWorkspaceFilter) bool {
	if filter.Host != "" && filter.Host != w.host {
		return false
	}
	if filter.Workspace != "" && filepath.Clean(filter.Workspace) != w.workspace {
		return false
	}
	if filter.Root != "" && filepath.Clean(filter.Root) != w.root {
		return false
	}
	if filter.SpecID != "" && filter.SpecID != w.specID {
		return false
	}
	return true
}

// RestartWorkspaces restarts every workspace matching filter in place,
// preserving shadow documents so they are resent to the new process.
func (m *Manager) RestartWorkspaces(ctx context.Context, filter protocol.LSPWorkspaceFilter) (int, []protocol.LSPWorkspaceInfo, error) {
	if err := checkHost(filter.Host); err != nil {
		return 0, nil, err
	}
	m.mu.Lock()
	var spaces []*workspace
	for _, w := range m.workspaces {
		if w.matchesFilter(filter) {
			spaces = append(spaces, w)
		}
	}
	m.mu.Unlock()
	if len(spaces) == 0 {
		return 0, nil, codedError(protocol.CodeNotFound, "no matching language server workspace is running", map[string]any{"reason": "workspace_not_found"})
	}
	restarted := 0
	var firstErr error
	for _, w := range spaces {
		runCtx, cancel := context.WithTimeout(ctx, m.initTimeout+startupGrace)
		err := w.restart(runCtx, protocol.LSPReasonRestart)
		cancel()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		restarted++
	}
	infos := make([]protocol.LSPWorkspaceInfo, 0, len(spaces))
	for _, w := range spaces {
		infos = append(infos, w.info())
	}
	sort.Slice(infos, func(i, j int) bool {
		if infos[i].Host != infos[j].Host {
			return infos[i].Host < infos[j].Host
		}
		if infos[i].Workspace != infos[j].Workspace {
			return infos[i].Workspace < infos[j].Workspace
		}
		if infos[i].SpecID != infos[j].SpecID {
			return infos[i].SpecID < infos[j].SpecID
		}
		return infos[i].Root < infos[j].Root
	})
	return restarted, infos, firstErr
}

// CloseWorkspaces stops every workspace matching filter and removes it.
func (m *Manager) CloseWorkspaces(ctx context.Context, filter protocol.LSPWorkspaceFilter) (int, error) {
	if err := checkHost(filter.Host); err != nil {
		return 0, err
	}
	m.mu.Lock()
	var spaces []*workspace
	for _, w := range m.workspaces {
		if w.matchesFilter(filter) {
			spaces = append(spaces, w)
		}
	}
	for _, w := range spaces {
		delete(m.workspaces, w.key)
	}
	m.mu.Unlock()
	for _, w := range spaces {
		w.stop(protocol.LSPReasonClosed)
	}
	return len(spaces), nil
}

// Shutdown stops every workspace without closing the manager, so the daemon
// can restart language servers lazily on the next request.
func (m *Manager) Shutdown(ctx context.Context) (int, error) {
	return m.CloseWorkspaces(ctx, protocol.LSPWorkspaceFilter{})
}

// Restart restarts one workspace in place: the old process is shut down first,
// then a new one is started and every shadow document is resent as didOpen.
func (w *workspace) restart(ctx context.Context, reason string) error {
	for {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return errWorkspaceClosed
		}
		if w.starting {
			ch := w.ready
			w.mu.Unlock()
			if ch == nil {
				continue
			}
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		w.starting = true
		ch := make(chan struct{})
		w.ready = ch
		w.startErr = nil
		old := w.client
		w.client = nil
		w.crashRestarts = 0
		for _, doc := range w.docs {
			doc.opened = false
		}
		w.mu.Unlock()

		if old != nil {
			shutdownClient(old)
		}
		err := w.doStart(ctx, reason)
		w.finishStart(ch, err)
		return err
	}
}

// finishStart releases the starting gate ch. When a crash handler has already
// queued the next attempt and installed a newer gate, waiters on ch are woken
// without an error so they wait on the newer gate instead of failing on the
// attempt that just crashed.
func (w *workspace) finishStart(ch chan struct{}, err error) {
	if ch == nil {
		return
	}
	w.mu.Lock()
	if w.ready == ch {
		w.starting = false
		w.startErr = err
		w.ready = nil
	} else if w.ready == nil && w.starting {
		// No newer gate is pending; make sure the workspace is not left
		// marked as starting.
		w.starting = false
		w.startErr = err
	}
	w.mu.Unlock()
	close(ch)
}

// ensureStartedReason starts the workspace if needed and waits for any start
// already in flight. Concurrent callers share one start.
func (w *workspace) ensureStarted(ctx context.Context) error {
	return w.ensureStartedReason(ctx, protocol.LSPReasonOpen)
}

func (w *workspace) ensureStartedReason(ctx context.Context, reason string) error {
	for {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return errWorkspaceClosed
		}
		if w.state == protocol.LSPStateRunning && w.client != nil && w.client.Err() == nil {
			w.lastUsed = w.m.now()
			w.mu.Unlock()
			return nil
		}
		if w.starting {
			ch := w.ready
			w.mu.Unlock()
			if ch == nil {
				continue
			}
			select {
			case <-ch:
			case <-ctx.Done():
				return ctx.Err()
			}
			w.mu.Lock()
			err := w.startErr
			running := w.state == protocol.LSPStateRunning && w.client != nil && w.client.Err() == nil
			closed := w.closed
			w.mu.Unlock()
			if closed {
				return errWorkspaceClosed
			}
			if running {
				return nil
			}
			if err != nil {
				return err
			}
			continue
		}
		w.starting = true
		ch := make(chan struct{})
		w.ready = ch
		w.startErr = nil
		w.mu.Unlock()

		err := w.doStart(ctx, reason)
		w.finishStart(ch, err)
		return err
	}
}

// doStart resolves the executable, starts the process, runs the initialize
// handshake and resends didOpen for every shadow document. It runs with the
// workspace's starting gate held by the caller.
func (w *workspace) doStart(ctx context.Context, reason string) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return errWorkspaceClosed
	}
	spec := w.spec
	announce := protocol.LSPStateStarting
	if reason == protocol.LSPReasonCrash || reason == protocol.LSPReasonRestart || reason == protocol.LSPReasonConfigChanged {
		announce = protocol.LSPStateRestarting
	}
	w.state = announce
	info := w.infoLocked()
	w.mu.Unlock()
	w.m.emitStatus(info, reason, "", "")

	exec, ok := w.m.findExecutable(spec)
	if !ok {
		_, available := w.m.installPlan(spec)
		err := &serverMissingError{spec: spec, hint: lsp.InstallHint(spec), available: available}
		w.failStart(protocol.LSPReasonServerMissing, err)
		return err
	}
	w.mu.Lock()
	w.exec = exec
	w.mu.Unlock()

	client, err := w.m.startClient(exec, w.root)
	if err != nil {
		w.failStart(reason, err)
		return err
	}
	client.OnDiagnostics(func(params lsp.PublishDiagnosticsParams) {
		w.handleDiagnostics(client, params)
	})
	client.SetRootURI(lsp.DocumentURI(w.root))

	initCtx, cancel := context.WithTimeout(ctx, w.m.initTimeout)
	result, err := client.Initialize(initCtx, w.m.initializeParams(w.root))
	cancel()
	if err != nil {
		if client.Err() != nil {
			w.handOffCrash(client)
			return nil
		}
		detail := err.Error()
		if stderr := strings.TrimSpace(client.Stderr()); stderr != "" {
			detail += ": " + stderr
		}
		_ = client.Close()
		failure := fmt.Errorf("initialize language server %s: %s", spec.Name, detail)
		w.failStart(reason, failure)
		return failure
	}
	if err := client.Initialized(); err != nil {
		if client.Err() != nil {
			w.handOffCrash(client)
			return nil
		}
		_ = client.Close()
		failure := fmt.Errorf("initialize language server %s: %w", spec.Name, err)
		w.failStart(reason, failure)
		return failure
	}

	startedAt := w.m.now()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		_ = client.Close()
		return errWorkspaceClosed
	}
	w.client = client
	w.state = protocol.LSPStateRunning
	w.syncKind = result.Capabilities.SyncKind()
	w.supportsInlayHints = result.Capabilities.HasInlayHints()
	w.supportsResolve = result.Capabilities.CompletionProvider != nil && result.Capabilities.CompletionProvider.ResolveProvider
	w.serverName = result.ServerInfo.Name
	w.serverVersion = result.ServerInfo.Version
	w.startedAt = startedAt
	w.lastUsed = startedAt
	w.lastErr = ""
	docs := make([]*document, 0, len(w.docs))
	for _, doc := range w.docs {
		doc.opened = false
		docs = append(docs, doc)
	}
	w.mu.Unlock()

	// Resend every open document to the fresh process.
	for _, doc := range docs {
		if err := client.DidOpen(doc.uri, doc.languageID, doc.version, doc.text); err != nil {
			break
		}
		w.mu.Lock()
		if current, ok := w.docs[doc.uri]; ok && current == doc {
			doc.opened = true
		}
		w.mu.Unlock()
	}
	if client.Err() != nil {
		// The connection died while documents were being resent. Hand it
		// to the regular watch/handleExit path so startup crashes follow the
		// same backoff, attempt counting and failure rules as runtime ones.
		go w.watch(client)
		return nil
	}

	w.mu.Lock()
	finalInfo := w.infoLocked()
	w.mu.Unlock()
	w.m.emitStatus(finalInfo, reason, "", "")
	go w.watch(client)
	return nil
}

// handOffCrash hands a client that died during the initialize handshake to the
// regular crash path so backoff, attempt counting and failure events behave the
// same as for a crash while running.
func (w *workspace) handOffCrash(client *lsp.Client) {
	w.mu.Lock()
	closed := w.closed
	if !closed {
		w.client = client
	}
	w.mu.Unlock()
	if closed {
		_ = client.Close()
		return
	}
	go w.watch(client)
}

// failStart records a failed start and emits the failure status.
func (w *workspace) failStart(reason string, err error) {
	w.mu.Lock()
	if !w.closed {
		w.state = protocol.LSPStateFailed
		w.lastErr = err.Error()
	}
	info := w.infoLocked()
	w.mu.Unlock()
	w.m.emitStatus(info, reason, "", err.Error())
}

// watch waits for the server connection to end and handles an unexpected exit.
func (w *workspace) watch(client *lsp.Client) {
	select {
	case <-client.Done():
		w.handleExit(client)
	case <-w.m.baseCtx.Done():
	}
}

// handleExit notices a server that vanished while running: it emits crashed,
// then either restarts with backoff (when documents are open) or gives up
// after repeated crashes.
func (w *workspace) handleExit(client *lsp.Client) {
	w.mu.Lock()
	if w.closed || w.client != client {
		w.mu.Unlock()
		return
	}
	err := client.Err()
	if err == nil {
		err = errors.New("language server exited")
	}
	w.client = nil
	w.state = protocol.LSPStateCrashed
	w.lastErr = err.Error()
	for _, doc := range w.docs {
		doc.opened = false
	}
	now := w.m.now()
	if now.Sub(w.lastCrashAt) > crashResetWindow {
		w.crashRestarts = 0
	}
	w.crashRestarts++
	attempt := w.crashRestarts
	w.lastCrashAt = now
	openDocs := len(w.docs)
	canRestart := openDocs > 0 && attempt <= maxCrashRestarts && w.m.baseCtx.Err() == nil
	if canRestart {
		w.starting = true
		w.ready = make(chan struct{})
		w.startErr = nil
	}
	gate := w.ready
	info := w.infoLocked()
	w.mu.Unlock()

	w.m.emitStatus(info, protocol.LSPReasonCrash, "", err.Error())

	if !canRestart {
		if openDocs > 0 {
			failure := fmt.Errorf("language server exited repeatedly; not restarting")
			w.mu.Lock()
			if !w.closed && w.client == nil {
				w.state = protocol.LSPStateFailed
				w.lastErr = failure.Error()
			}
			failedInfo := w.infoLocked()
			w.mu.Unlock()
			w.m.emitStatus(failedInfo, protocol.LSPReasonCrash, failure.Error(), failure.Error())
		}
		return
	}

	if !w.m.startGoroutine(func() {
		w.mu.Lock()
		closed := w.closed
		w.mu.Unlock()
		if !closed {
			delay := w.m.crashRestartDelay(attempt)
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-timer.C:
				case <-w.m.baseCtx.Done():
					timer.Stop()
				}
			}
		}
		var startErr error
		if w.m.baseCtx.Err() != nil {
			startErr = errWorkspaceClosed
		} else {
			startErr = w.doStart(w.m.baseCtx, protocol.LSPReasonCrash)
		}
		w.finishStart(gate, startErr)
	}) {
		w.finishStart(gate, errWorkspaceClosed)
	}
}

// stop closes a workspace permanently: it refuses new work, shuts the server
// down and emits the stopped status. Documents are dropped with the workspace.
func (w *workspace) stop(reason string) {
	w.mu.Lock()
	if w.closed && w.client == nil {
		w.mu.Unlock()
		return
	}
	w.closed = true
	client := w.client
	w.client = nil
	w.state = protocol.LSPStateStopped
	for _, doc := range w.docs {
		doc.opened = false
	}
	w.docs = map[string]*document{}
	w.diags = map[string]*protocol.LSPDiagnosticsSnapshot{}
	info := w.infoLocked()
	w.mu.Unlock()
	shutdownClient(client)
	w.m.emitStatus(info, reason, "", "")
}

// touch refreshes the workspace's last-used time.
func (w *workspace) touch() {
	w.mu.Lock()
	w.lastUsed = w.m.now()
	w.mu.Unlock()
}

// infoLocked builds the wire view of a workspace. Caller holds w.mu.
func (w *workspace) infoLocked() protocol.LSPWorkspaceInfo {
	info := protocol.LSPWorkspaceInfo{
		Host:               w.host,
		Workspace:          w.workspace,
		Root:               w.root,
		SpecID:             w.specID,
		State:              w.state,
		SyncKind:           w.syncKind,
		SupportsInlayHints: w.supportsInlayHints,
		SupportsResolve:    w.supportsResolve,
		ServerName:         w.serverName,
		ServerVersion:      w.serverVersion,
		OpenDocuments:      len(w.docs),
		LastUsedAt:         unixMillis(w.lastUsed),
	}
	if w.spec != nil {
		info.SpecName = w.spec.Name
	}
	if !w.startedAt.IsZero() && w.state == protocol.LSPStateRunning {
		info.StartedAt = unixMillis(w.startedAt)
	}
	return info
}

// info returns the wire view of a workspace.
func (w *workspace) info() protocol.LSPWorkspaceInfo {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.infoLocked()
}

// startGoroutine runs fn on the manager's goroutine group unless the manager
// is closing, in which case it reports false and runs nothing.
func (m *Manager) startGoroutine(fn func()) bool {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		fn()
	}()
	return true
}

// crashRestartDelay backs off across consecutive crashes within the reset
// window: base, 2x, 4x.
func (m *Manager) crashRestartDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := m.crashDelay
	for index := 1; index < attempt; index++ {
		delay *= 2
	}
	if delay > 5*time.Second {
		delay = 5 * time.Second
	}
	return delay
}

// startClient launches (or asks the runner seam to launch) one server process.
func (m *Manager) startClient(exec lsp.Executable, dir string) (*lsp.Client, error) {
	return m.opts.Runner(exec, dir)
}

// initializeParams is the handshake this daemon sends for every server. It
// advertises exactly the capabilities the RPC surface answers.
func (m *Manager) initializeParams(root string) lsp.InitializeParams {
	rootURI := lsp.DocumentURI(root)
	return lsp.InitializeParams{
		ProcessID: os.Getpid(),
		ClientInfo: lsp.ClientInfo{
			Name:    "CodeBay",
			Version: "1",
		},
		RootPath: root,
		RootURI:  rootURI,
		Capabilities: map[string]any{
			"workspace": map[string]any{
				"workspaceFolders": true,
				"configuration":    true,
				"symbol":           map[string]any{},
			},
			"textDocument": map[string]any{
				"synchronization": map[string]any{"didSave": true},
				"completion": map[string]any{
					"snippetSupport":      true,
					"documentationFormat": []string{"markdown", "plaintext"},
					"resolveSupport": map[string]any{
						"properties": []string{"documentation", "detail", "additionalTextEdits"},
					},
				},
				"hover": map[string]any{
					"contentFormat": []string{"markdown", "plaintext"},
				},
				"definition": map[string]any{"linkSupport": true},
				"formatting": map[string]any{},
				"signatureHelp": map[string]any{
					"documentationFormat": []string{"markdown", "plaintext"},
					"signatureInformation": map[string]any{
						"documentationFormat":    []string{"markdown", "plaintext"},
						"parameterInformation":   map[string]any{"labelOffsetSupport": true},
						"activeParameterSupport": true,
					},
				},
				"codeAction": map[string]any{
					"codeActionLiteralSupport": map[string]any{
						"codeActionKind": map[string]any{
							"valueSet": []string{"quickfix", "refactor", "source.organizeImports"},
						},
					},
				},
				"references":         map[string]any{},
				"rename":             map[string]any{"prepareSupport": false},
				"publishDiagnostics": map[string]any{"relatedInformation": false},
				"inlayHint":          map[string]any{},
				"documentSymbol":     map[string]any{"hierarchicalDocumentSymbolSupport": true},
			},
		},
		WorkspaceFolders: []lsp.WorkspaceFolder{{URI: rootURI, Name: filepath.Base(root)}},
	}
}

// ---------------------------------------------------------------------------
// Document table
// ---------------------------------------------------------------------------

// OpenDocument opens or reattaches a document, starts the workspace if needed
// and returns the version the daemon settled on plus any replayable
// diagnostics. A text or version conflict answers conflict; the caller can
// then call SyncDocument to force its text.
func (m *Manager) OpenDocument(ctx context.Context, params protocol.LSPDocumentOpenParams) (protocol.LSPDocumentOpenResult, error) {
	if m.isClosed() {
		return protocol.LSPDocumentOpenResult{}, errManagerClosed
	}
	target, err := m.resolveTarget(params.Host, params.Workspace, params.Path, params.SpecID, true)
	if err != nil {
		return protocol.LSPDocumentOpenResult{}, err
	}
	absPath := target.samplePath
	w := m.getOrCreateWorkspace(target)
	languageID := strings.TrimSpace(params.LanguageID)
	if languageID == "" {
		languageID = lsp.LanguageIDForPath(absPath)
	}
	if languageID == "" && target.spec != nil {
		languageID = target.spec.LanguageID
	}
	openCtx, cancel := context.WithTimeout(ctx, m.initTimeout+startupGrace)
	defer cancel()

	var result protocol.LSPDocumentOpenResult
	err = m.runOnWorkspace(openCtx, w, func() error {
		res, err := w.openDocument(absPath, languageID, params.Version, params.Text)
		if err != nil {
			return err
		}
		result = res
		return nil
	})
	if err != nil {
		return protocol.LSPDocumentOpenResult{}, err
	}
	return result, nil
}

// closeWorkspaces closed helper: runOnWorkspace waits for a crash restart or
// starts the server, then runs op, retrying once when the connection vanished
// between the two steps.
func (m *Manager) runOnWorkspace(ctx context.Context, w *workspace, op func() error) error {
	for attempt := 0; ; attempt++ {
		if err := w.ensureStarted(ctx); err != nil {
			return m.mapError(err, w)
		}
		err := op()
		if err == nil {
			return nil
		}
		if errors.Is(err, errServerGone) && attempt == 0 && ctx.Err() == nil {
			continue
		}
		return m.mapError(err, w)
	}
}

// openDocument implements document.open on a started workspace.
func (w *workspace) openDocument(path, languageID string, version int, text string) (protocol.LSPDocumentOpenResult, error) {
	uri := lsp.DocumentURI(path)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return protocol.LSPDocumentOpenResult{}, errWorkspaceClosed
	}
	doc := w.docs[uri]
	if doc != nil && doc.text == text {
		// Same content: reattach. A reconnecting client adopts the daemon's
		// version; a higher client version is a no-op text bump.
		if version > doc.version {
			if err := w.applyDocumentTextLocked(doc, version, text, true); err != nil {
				w.mu.Unlock()
				return protocol.LSPDocumentOpenResult{}, err
			}
		}
	} else if doc != nil {
		if version <= 0 || version <= doc.version {
			current := doc.version
			if version <= 0 {
				version = current
			}
			w.mu.Unlock()
			return protocol.LSPDocumentOpenResult{}, &documentConflictError{reason: "text_mismatch", current: current, requested: version}
		}
		if err := w.applyDocumentTextLocked(doc, version, text, false); err != nil {
			w.mu.Unlock()
			return protocol.LSPDocumentOpenResult{}, err
		}
	} else {
		if version <= 0 {
			version = 1
		}
		doc = &document{uri: uri, path: path, languageID: languageID, version: version, text: text}
		w.docs[uri] = doc
		if err := w.applyDocumentTextLocked(doc, version, text, false); err != nil {
			delete(w.docs, uri)
			w.mu.Unlock()
			return protocol.LSPDocumentOpenResult{}, err
		}
	}
	w.lastUsed = w.m.now()
	res := protocol.LSPDocumentOpenResult{
		Workspace: w.infoLocked(),
		URI:       uri,
		Path:      path,
		Version:   doc.version,
	}
	if cached := w.diags[uri]; cached != nil && (cached.Version == doc.version || cached.Version == 0) {
		snapshot := cloneDiagnostics(*cached)
		res.Diagnostics = &snapshot
	}
	w.mu.Unlock()
	return res, nil
}

// applyDocumentTextLocked pushes text/version to the running server and
// updates the shadow document. Caller holds w.mu. A dead connection answers
// errServerGone without mutating the shadow state.
func (w *workspace) applyDocumentTextLocked(doc *document, version int, text string, full bool) error {
	client := w.client
	if client == nil || client.Err() != nil {
		return errServerGone
	}
	if !doc.opened {
		if err := client.DidOpen(doc.uri, doc.languageID, version, text); err != nil {
			return errServerGone
		}
		doc.version = version
		doc.text = text
		doc.opened = true
		return nil
	}
	sameText := doc.text == text
	if sameText {
		if version <= doc.version {
			return nil
		}
		if err := client.DidChange(doc.uri, version, text); err != nil {
			return errServerGone
		}
		doc.version = version
		return nil
	}
	if !full && w.syncKind == 2 && doc.text != "" {
		change := incrementalChange(doc.text, text)
		if err := client.DidChangeIncremental(doc.uri, version, []lsp.ContentChange{change}); err != nil {
			return errServerGone
		}
	} else {
		if err := client.DidChange(doc.uri, version, text); err != nil {
			return errServerGone
		}
	}
	doc.version = version
	doc.text = text
	return nil
}

// ChangeDocument advances a document's shadow version. Non-forced calls
// require version > current when the text differs, same version when the text
// is identical (idempotent retry), and answer conflict otherwise.
func (m *Manager) ChangeDocument(ctx context.Context, params protocol.LSPDocumentChangeParams) (protocol.LSPDocumentChangeResult, error) {
	if m.isClosed() {
		return protocol.LSPDocumentChangeResult{}, errManagerClosed
	}
	_, w, absPath, err := m.targetForDocument(params.Host, params.Workspace, params.Path, params.SpecID)
	if err != nil {
		return protocol.LSPDocumentChangeResult{}, err
	}
	var result protocol.LSPDocumentChangeResult
	runCtx, cancel := context.WithTimeout(ctx, m.initTimeout+startupGrace)
	defer cancel()
	err = m.runOnWorkspace(runCtx, w, func() error {
		res, err := w.changeDocument(absPath, params.Version, params.Text, false)
		if err != nil {
			return err
		}
		result = res
		return nil
	})
	if err != nil {
		return protocol.LSPDocumentChangeResult{}, err
	}
	return result, nil
}

// SyncDocument force-replaces a document's text, opening it when the daemon
// has never seen it. It is the reconnect and conflict-resolution path: the
// version always advances monotonically.
func (m *Manager) SyncDocument(ctx context.Context, params protocol.LSPDocumentSyncParams) (protocol.LSPDocumentChangeResult, error) {
	if m.isClosed() {
		return protocol.LSPDocumentChangeResult{}, errManagerClosed
	}
	_, w, absPath, err := m.targetForDocument(params.Host, params.Workspace, params.Path, params.SpecID)
	if err != nil {
		return protocol.LSPDocumentChangeResult{}, err
	}
	languageID := lsp.LanguageIDForPath(absPath)
	if languageID == "" && w != nil {
		w.mu.Lock()
		if w.spec != nil {
			languageID = w.spec.LanguageID
		}
		w.mu.Unlock()
	}
	var result protocol.LSPDocumentChangeResult
	runCtx, cancel := context.WithTimeout(ctx, m.initTimeout+startupGrace)
	defer cancel()
	err = m.runOnWorkspace(runCtx, w, func() error {
		res, err := w.syncDocument(absPath, languageID, params.Version, params.Text)
		if err != nil {
			return err
		}
		result = res
		return nil
	})
	if err != nil {
		return protocol.LSPDocumentChangeResult{}, err
	}
	return result, nil
}

// targetForDocument resolves the workspace for a document operation. Unlike a
// query, it creates the workspace entry when the project is known.
func (m *Manager) targetForDocument(host, workspace, path, specID string) (workspaceTarget, *workspace, string, error) {
	target, err := m.resolveTarget(host, workspace, path, specID, true)
	if err != nil {
		return workspaceTarget{}, nil, "", err
	}
	w := m.getOrCreateWorkspace(target)
	w.touch()
	return target, w, target.samplePath, nil
}

// changeDocument implements document.change on a started workspace.
func (w *workspace) changeDocument(path string, version int, text string, force bool) (protocol.LSPDocumentChangeResult, error) {
	uri := lsp.DocumentURI(path)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return protocol.LSPDocumentChangeResult{}, errWorkspaceClosed
	}
	doc := w.docs[uri]
	if doc == nil {
		if !force {
			return protocol.LSPDocumentChangeResult{}, errDocumentNotOpen
		}
		if version <= 0 {
			version = 1
		}
		languageID := lsp.LanguageIDForPath(path)
		if languageID == "" && w.spec != nil {
			languageID = w.spec.LanguageID
		}
		doc = &document{uri: uri, path: path, languageID: languageID, version: version, text: text}
		w.docs[uri] = doc
		if err := w.applyDocumentTextLocked(doc, version, text, true); err != nil {
			delete(w.docs, uri)
			return protocol.LSPDocumentChangeResult{}, err
		}
		w.lastUsed = w.m.now()
		return protocol.LSPDocumentChangeResult{URI: uri, Version: version, Applied: true, Path: path}, nil
	}
	old := doc.version
	target := version
	if force {
		if target <= 0 {
			target = old + 1
		}
		if target <= old && text != doc.text {
			target = old + 1
		}
		if target < old {
			target = old
		}
	} else {
		if target <= 0 {
			target = old + 1
		}
		if target < old {
			return protocol.LSPDocumentChangeResult{}, &documentConflictError{reason: "stale_version", current: old, requested: target}
		}
		if target == old {
			if text == doc.text {
				w.lastUsed = w.m.now()
				return protocol.LSPDocumentChangeResult{URI: uri, Version: old, Applied: false, Path: path}, nil
			}
			return protocol.LSPDocumentChangeResult{}, &documentConflictError{reason: "version_reused", current: old, requested: target}
		}
	}
	if target == old {
		w.lastUsed = w.m.now()
		return protocol.LSPDocumentChangeResult{URI: uri, Version: old, Applied: false, Path: path}, nil
	}
	if err := w.applyDocumentTextLocked(doc, target, text, force); err != nil {
		return protocol.LSPDocumentChangeResult{}, err
	}
	w.lastUsed = w.m.now()
	return protocol.LSPDocumentChangeResult{URI: uri, Version: target, Applied: true, Path: path}, nil
}

// syncDocument force-syncs an existing or new document with full text.
func (w *workspace) syncDocument(path, languageID string, version int, text string) (protocol.LSPDocumentChangeResult, error) {
	uri := lsp.DocumentURI(path)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return protocol.LSPDocumentChangeResult{}, errWorkspaceClosed
	}
	doc := w.docs[uri]
	if doc == nil {
		if version <= 0 {
			version = 1
		}
		doc = &document{uri: uri, path: path, languageID: languageID, version: version, text: text}
		w.docs[uri] = doc
		if err := w.applyDocumentTextLocked(doc, version, text, true); err != nil {
			delete(w.docs, uri)
			return protocol.LSPDocumentChangeResult{}, err
		}
		w.lastUsed = w.m.now()
		return protocol.LSPDocumentChangeResult{URI: uri, Version: version, Applied: true, Path: path}, nil
	}
	target := version
	if target <= 0 {
		target = doc.version + 1
	}
	if target <= doc.version {
		if target < doc.version || text != doc.text {
			target = doc.version + 1
		}
	}
	if target == doc.version && text == doc.text {
		w.lastUsed = w.m.now()
		return protocol.LSPDocumentChangeResult{URI: uri, Version: doc.version, Applied: false, Path: path}, nil
	}
	if err := w.applyDocumentTextLocked(doc, target, text, true); err != nil {
		return protocol.LSPDocumentChangeResult{}, err
	}
	w.lastUsed = w.m.now()
	return protocol.LSPDocumentChangeResult{URI: uri, Version: target, Applied: true, Path: path}, nil
}

// CloseDocument removes a document from the shadow table and tells its server.
// A workspace with no documents stays running for other clients and is
// reclaimed by the idle reaper.
func (m *Manager) CloseDocument(ctx context.Context, params protocol.LSPDocumentRef) (protocol.LSPDocumentCloseResult, error) {
	if m.isClosed() {
		return protocol.LSPDocumentCloseResult{}, errManagerClosed
	}
	target, err := m.resolveTarget(params.Host, params.Workspace, params.Path, params.SpecID, true)
	if err != nil {
		return protocol.LSPDocumentCloseResult{}, err
	}
	w := m.findWorkspace(target, target.samplePath)
	if w == nil {
		return protocol.LSPDocumentCloseResult{}, codedError(protocol.CodeNotFound, "language server workspace is not open", map[string]any{"reason": "workspace_not_open", "workspace": target.workspace, "spec_id": target.spec.ID})
	}
	return w.closeDocument(target.samplePath), nil
}

func (w *workspace) closeDocument(path string) protocol.LSPDocumentCloseResult {
	uri := lsp.DocumentURI(path)
	w.mu.Lock()
	defer w.mu.Unlock()
	doc := w.docs[uri]
	if doc == nil {
		return protocol.LSPDocumentCloseResult{URI: uri, Closed: false}
	}
	if doc.opened && w.client != nil && w.client.Err() == nil {
		_ = w.client.DidClose(uri)
	}
	delete(w.docs, uri)
	delete(w.diags, uri)
	w.lastUsed = w.m.now()
	return protocol.LSPDocumentCloseResult{URI: uri, Closed: true}
}

// SaveDocument tells the server that a document was written to disk.
func (m *Manager) SaveDocument(ctx context.Context, params protocol.LSPDocumentRef) (protocol.LSPDocumentSaveResult, error) {
	if m.isClosed() {
		return protocol.LSPDocumentSaveResult{}, errManagerClosed
	}
	target, err := m.resolveTarget(params.Host, params.Workspace, params.Path, params.SpecID, true)
	if err != nil {
		return protocol.LSPDocumentSaveResult{}, err
	}
	w := m.findWorkspace(target, target.samplePath)
	if w == nil {
		return protocol.LSPDocumentSaveResult{}, codedError(protocol.CodeNotFound, "language server workspace is not open", map[string]any{"reason": "workspace_not_open", "workspace": target.workspace, "spec_id": target.spec.ID})
	}
	uri := lsp.DocumentURI(target.samplePath)
	runCtx, cancel := context.WithTimeout(ctx, m.requestTimeout)
	defer cancel()
	var result protocol.LSPDocumentSaveResult
	err = m.runOnWorkspace(runCtx, w, func() error {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.closed {
			return errWorkspaceClosed
		}
		doc := w.docs[uri]
		if doc == nil {
			return errDocumentNotOpen
		}
		if w.client == nil || w.client.Err() != nil {
			return errServerGone
		}
		if err := w.client.DidSave(uri); err != nil {
			return errServerGone
		}
		w.lastUsed = w.m.now()
		result = protocol.LSPDocumentSaveResult{URI: uri, Saved: true}
		return nil
	})
	if err != nil {
		return protocol.LSPDocumentSaveResult{}, err
	}
	return result, nil
}

// incrementalChange computes the smallest single content change that turns old
// text into new text, keeping both ends on UTF-8 rune boundaries.
func incrementalChange(oldText, newText string) lsp.ContentChange {
	prefix := 0
	for prefix < len(oldText) && prefix < len(newText) && oldText[prefix] == newText[prefix] {
		prefix++
	}
	for prefix > 0 && prefix < len(oldText) && !utf8.RuneStart(oldText[prefix]) {
		prefix--
	}
	suffix := 0
	for suffix < len(oldText)-prefix && suffix < len(newText)-prefix &&
		oldText[len(oldText)-1-suffix] == newText[len(newText)-1-suffix] {
		suffix++
	}
	for suffix > 0 && !utf8.RuneStart(oldText[len(oldText)-suffix]) {
		suffix--
	}
	at := lsp.Range{
		Start: lsp.PositionAt(oldText, prefix),
		End:   lsp.PositionAt(oldText, len(oldText)-suffix),
	}
	return lsp.ContentChange{Range: &at, Text: newText[prefix : len(newText)-suffix]}
}

// ---------------------------------------------------------------------------
// Diagnostics cache and events
// ---------------------------------------------------------------------------

// handleDiagnostics normalizes a server publish, stores it in the workspace's
// cache and broadcasts lsp.diagnostics. Publishes for closed documents or
// stale versions are dropped.
func (w *workspace) handleDiagnostics(client *lsp.Client, params lsp.PublishDiagnosticsParams) {
	uri := params.URI
	if uri == "" {
		return
	}
	path := lsp.PathForURI(uri)

	w.mu.Lock()
	if w.closed || w.client != client {
		w.mu.Unlock()
		return
	}
	doc := w.docs[uri]
	if doc == nil {
		w.mu.Unlock()
		return
	}
	reported := 0
	if params.Version != nil {
		reported = *params.Version
	}
	version := reported
	switch {
	case reported <= 0:
		version = doc.version
	case reported > doc.version:
		version = doc.version
	case reported < doc.version:
		// A publish for an older revision: the shadow text has moved on, so
		// applying it would mark the wrong bytes.
		w.mu.Unlock()
		return
	}
	text := doc.text
	diagnostics, truncated := convertDiagnostics(params.Diagnostics, text, maxDiagnostics, maxDiagnosticMessageRune)
	snapshot := protocol.LSPDiagnosticsSnapshot{
		URI:         uri,
		Path:        path,
		Version:     version,
		Diagnostics: diagnostics,
		Truncated:   truncated,
	}
	w.diags[uri] = &snapshot
	event := protocol.LSPDiagnosticsEvent{
		Host:        w.host,
		Workspace:   w.workspace,
		Root:        w.root,
		SpecID:      w.specID,
		URI:         uri,
		Path:        path,
		Version:     version,
		Diagnostics: diagnostics,
		Truncated:   truncated,
	}
	w.mu.Unlock()

	w.m.emitDiagnostics(event)
}

// emitDiagnostics broadcasts a diagnostics event, shrinking the list when the
// JSON payload would exceed the event byte budget.
func (m *Manager) emitDiagnostics(event protocol.LSPDiagnosticsEvent) {
	if m.opts.Broadcast == nil {
		return
	}
	payload := event
	for {
		if size := jsonSize(payload); size <= maxDiagnosticsEventBytes || len(payload.Diagnostics) == 0 {
			break
		}
		half := len(payload.Diagnostics) / 2
		if half == 0 {
			payload.Diagnostics = nil
		} else {
			payload.Diagnostics = payload.Diagnostics[:half]
		}
		payload.Truncated = true
	}
	m.opts.Broadcast(protocol.EventLSPDiagnostics, payload)
}

// Diagnostics returns the cached diagnostics for one path. A path that is not
// open answers an empty snapshot (not an error): the cache is a replay aid.
func (m *Manager) Diagnostics(params protocol.LSPDiagnosticsGetParams) protocol.LSPDiagnosticsSnapshot {
	path := filepath.Clean(strings.TrimSpace(params.Path))
	empty := protocol.LSPDiagnosticsSnapshot{URI: lsp.DocumentURI(path), Path: path, Diagnostics: []protocol.LSPDiagnostic{}}
	target, err := m.resolveTarget(params.Host, params.Workspace, params.Path, params.SpecID, true)
	if err != nil {
		return empty
	}
	w := m.findWorkspace(target, target.samplePath)
	if w == nil {
		return empty
	}
	uri := lsp.DocumentURI(target.samplePath)
	w.mu.Lock()
	defer w.mu.Unlock()
	if cached := w.diags[uri]; cached != nil {
		return cloneDiagnostics(*cached)
	}
	return empty
}

// convertDiagnostics normalizes server diagnostics against the shadow text:
// messages are capped, offsets are computed in bytes so the editor can mark
// ranges without its own UTF-16 math, and the list is capped.
func convertDiagnostics(list []lsp.Diagnostic, text string, maxCount, maxMessageRunes int) ([]protocol.LSPDiagnostic, bool) {
	if len(list) > maxCount {
		list = list[:maxCount]
		truncated := true
		out := make([]protocol.LSPDiagnostic, 0, len(list))
		for _, item := range list {
			out = append(out, convertDiagnostic(item, text, maxMessageRunes))
		}
		return out, truncated
	}
	out := make([]protocol.LSPDiagnostic, 0, len(list))
	for _, item := range list {
		out = append(out, convertDiagnostic(item, text, maxMessageRunes))
	}
	return out, false
}

func convertDiagnostic(item lsp.Diagnostic, text string, maxMessageRunes int) protocol.LSPDiagnostic {
	message := item.Message
	if maxMessageRunes > 0 && utf8.RuneCountInString(message) > maxMessageRunes {
		runes := []rune(message)
		message = string(runes[:maxMessageRunes]) + "…"
	}
	start := clampOffset(lsp.OffsetAt(text, lsp.Position{Line: item.Range.Start.Line, Character: item.Range.Start.Character}), len(text))
	end := clampOffset(lsp.OffsetAt(text, lsp.Position{Line: item.Range.End.Line, Character: item.Range.End.Character}), len(text))
	if end < start {
		end = start
	}
	return protocol.LSPDiagnostic{
		Range:       protocol.LSPRange{Start: toProtocolPosition(item.Range.Start), End: toProtocolPosition(item.Range.End)},
		Severity:    item.Severity,
		Code:        append(json.RawMessage(nil), item.Code...),
		Source:      item.Source,
		Message:     message,
		Tags:        append([]int(nil), item.Tags...),
		StartOffset: start,
		EndOffset:   end,
	}
}

func cloneDiagnostics(snapshot protocol.LSPDiagnosticsSnapshot) protocol.LSPDiagnosticsSnapshot {
	out := snapshot
	out.Diagnostics = append([]protocol.LSPDiagnostic(nil), snapshot.Diagnostics...)
	if out.Diagnostics == nil {
		out.Diagnostics = []protocol.LSPDiagnostic{}
	}
	return out
}

func clampOffset(offset, length int) int {
	if offset < 0 {
		return 0
	}
	if offset > length {
		return length
	}
	return offset
}

func jsonSize(value any) int {
	raw, err := json.Marshal(value)
	if err != nil {
		return 0
	}
	return len(raw)
}

// ---------------------------------------------------------------------------
// Inventory, status, installs and configuration
// ---------------------------------------------------------------------------

// Servers builds the lsp.servers inventory: every built-in and custom server
// with install state, every language group with its current settings, and the
// running workspaces and install attempts.
func (m *Manager) Servers() protocol.LSPServersResult {
	result := protocol.LSPServersResult{
		Servers:    m.serverInfos(),
		Languages:  m.languageInfos(),
		Workspaces: m.WorkspaceInfos(),
		Installs:   m.InstallStates("", ""),
	}
	return result
}

// Status builds the lsp.status view.
func (m *Manager) Status(host string) protocol.LSPStatusResult {
	return protocol.LSPStatusResult{
		Workspaces: m.WorkspaceInfos(),
		Installs:   m.InstallStates(host, ""),
	}
}

// serverInfos lists custom servers first (matching lookup precedence) and then
// the built-ins, following fallback chains so candidates resolve by id.
func (m *Manager) serverInfos() []protocol.LSPServerInfo {
	custom := lsp.CustomSpecs()
	customIDs := map[string]bool{}
	for _, spec := range custom {
		for current := spec; current != nil; current = current.Fallback {
			customIDs[current.ID] = true
		}
	}
	ordered := make([]*lsp.ServerSpec, 0, len(custom)+len(lsp.Specs()))
	ordered = append(ordered, custom...)
	ordered = append(ordered, lsp.Specs()...)
	seen := map[string]bool{}
	out := make([]protocol.LSPServerInfo, 0, len(ordered))
	visit := func(spec *lsp.ServerSpec) {
		for current := spec; current != nil; current = current.Fallback {
			if current.ID == "" || seen[current.ID] {
				continue
			}
			seen[current.ID] = true
			info := protocol.LSPServerInfo{
				ID:          current.ID,
				Name:        current.Name,
				Command:     current.Command,
				Args:        append([]string(nil), current.Args...),
				Extensions:  append([]string(nil), current.Extensions...),
				LanguageID:  current.LanguageID,
				RootMarkers: append([]string(nil), current.RootMarkers...),
				Custom:      customIDs[current.ID],
				InstallHint: lsp.InstallHint(current),
			}
			if current.Fallback != nil {
				info.FallbackID = current.Fallback.ID
			}
			if exec, ok := m.installedExecutable(current); ok {
				info.Installed = true
				info.Executable = exec.Command
			}
			if plan, ok := m.installPlan(current); ok {
				info.InstallCommand = plan
			}
			out = append(out, info)
		}
	}
	for _, spec := range ordered {
		visit(spec)
	}
	return out
}

// languageInfos builds the language groups shown on the settings page from
// built-in groups, custom specs and configured overrides.
func (m *Manager) languageInfos() []protocol.LSPLanguageInfo {
	cfg := m.currentConfig()
	groups := lsp.Groups()
	out := make([]protocol.LSPLanguageInfo, 0, len(groups)+len(cfg.servers))
	seen := map[string]int{}
	builtinKeys := map[string]bool{}
	add := func(key string, extensions []string, candidates []string) {
		if key == "" {
			return
		}
		info := protocol.LSPLanguageInfo{
			Key:        key,
			Name:       lsp.LanguageName(key),
			Extensions: append([]string(nil), extensions...),
			Candidates: append([]string(nil), candidates...),
			Settings:   settingsFromLanguageSettings(lsp.SettingsForLanguage(key)),
			Custom:     !builtinKeys[key],
		}
		if idx, ok := seen[key]; ok {
			existing := &out[idx]
			for _, ext := range info.Extensions {
				if !containsString(existing.Extensions, ext) {
					existing.Extensions = append(existing.Extensions, ext)
				}
			}
			for _, id := range info.Candidates {
				if !containsString(existing.Candidates, id) {
					existing.Candidates = append(existing.Candidates, id)
				}
			}
			if !builtinKeys[key] {
				existing.Custom = true
			}
			existing.Settings = info.Settings
			return
		}
		seen[key] = len(out)
		out = append(out, info)
	}
	for _, group := range groups {
		builtinKeys[group.Key] = true
		candidates := make([]string, 0, len(group.Candidates))
		for _, spec := range group.Candidates {
			candidates = append(candidates, spec.ID)
		}
		add(group.Key, group.Extensions, candidates)
	}
	specs := append(append([]*lsp.ServerSpec(nil), cfg.servers...), lsp.Specs()...)
	for _, spec := range specs {
		for current := spec; current != nil; current = current.Fallback {
			if current.LanguageID == "" || builtinKeys[current.LanguageID] {
				continue
			}
			add(current.LanguageID, append([]string(nil), current.Extensions...), []string{current.ID})
		}
	}
	extraKeys := make([]string, 0, len(cfg.languages))
	for key := range cfg.languages {
		extraKeys = append(extraKeys, key)
	}
	sort.Strings(extraKeys)
	for _, key := range extraKeys {
		if _, ok := seen[key]; ok {
			continue
		}
		add(key, nil, nil)
	}
	// Settings are authoritative for overrides; recompute after all groups exist.
	for idx := range out {
		out[idx].Settings = settingsFromLanguageSettings(lsp.SettingsForLanguage(out[idx].Key))
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// InstallStates lists install attempts, optionally filtered by host/spec.
func (m *Manager) InstallStates(host, specID string) []protocol.LSPInstallState {
	if strings.TrimSpace(host) != "" {
		return []protocol.LSPInstallState{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]protocol.LSPInstallState, 0, len(m.installs))
	for id, rec := range m.installs {
		if specID != "" && id != specID {
			continue
		}
		out = append(out, rec.state)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SpecID < out[j].SpecID })
	return out
}

// StartInstall begins an unattended install for specID and returns the
// installing state; progress and completion arrive as lsp.install events.
func (m *Manager) StartInstall(host, specID string) (protocol.LSPInstallState, error) {
	if err := checkHost(host); err != nil {
		return protocol.LSPInstallState{}, err
	}
	id := strings.TrimSpace(specID)
	if id == "" {
		return protocol.LSPInstallState{}, codedError(protocol.CodeInvalidParams, "spec_id is required", nil)
	}
	spec := lsp.SpecByID(id)
	if spec == nil {
		return protocol.LSPInstallState{}, codedError(protocol.CodeNotFound, fmt.Sprintf("unknown language server %q", id), map[string]any{"reason": "unknown_server", "spec_id": id})
	}
	plan, ok := m.installPlan(spec)
	if !ok {
		return protocol.LSPInstallState{}, codedError(protocol.CodeInvalidParams, fmt.Sprintf("language server %s has no unattended installer", spec.Name), map[string]any{
			"reason":       "no_installer",
			"spec_id":      spec.ID,
			"spec_name":    spec.Name,
			"install_hint": lsp.InstallHint(spec),
		})
	}
	startedAt := m.now()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return protocol.LSPInstallState{}, errManagerClosed
	}
	if rec := m.installs[spec.ID]; rec != nil && rec.state.State == protocol.LSPInstallInstalling {
		m.mu.Unlock()
		return protocol.LSPInstallState{}, codedError(protocol.CodeConflict, fmt.Sprintf("install for %s is already running", spec.Name), map[string]any{"reason": "install_in_progress", "spec_id": spec.ID})
	}
	initial := protocol.LSPInstallState{
		Host:      "",
		SpecID:    spec.ID,
		SpecName:  spec.Name,
		State:     protocol.LSPInstallInstalling,
		Progress:  0,
		Command:   append([]string(nil), plan...),
		StartedAt: startedAt.UnixMilli(),
	}
	m.installs[spec.ID] = &installRecord{state: initial}
	m.mu.Unlock()

	if !m.startGoroutine(func() {
		m.runInstall(spec, plan)
	}) {
		m.mu.Lock()
		if rec := m.installs[spec.ID]; rec != nil && rec.state.State == protocol.LSPInstallInstalling {
			delete(m.installs, spec.ID)
		}
		m.mu.Unlock()
		return protocol.LSPInstallState{}, errManagerClosed
	}

	m.emitInstall(protocol.LSPInstallEvent{
		Host:     "",
		SpecID:   spec.ID,
		SpecName: spec.Name,
		State:    protocol.LSPInstallInstalling,
		Progress: 0,
		Message:  "installing " + spec.Name,
		Command:  append([]string(nil), plan...),
		At:       startedAt.UnixMilli(),
	})
	return initial, nil
}

// runInstall executes one install argv and records the outcome.
func (m *Manager) runInstall(spec *lsp.ServerSpec, plan []string) {
	ctx, cancel := context.WithTimeout(m.baseCtx, installTimeout)
	defer cancel()
	err := m.opts.InstallRunner(ctx, plan)
	finishedAt := m.now()
	m.mu.Lock()
	rec := m.installs[spec.ID]
	if rec == nil {
		rec = &installRecord{}
		m.installs[spec.ID] = rec
	}
	state := rec.state
	state.State = protocol.LSPInstallInstalled
	state.Progress = 100
	state.FinishedAt = finishedAt.UnixMilli()
	if err != nil {
		state.State = protocol.LSPInstallFailed
		state.Progress = 0
		state.Error = err.Error()
	}
	rec.state = state
	m.mu.Unlock()
	event := protocol.LSPInstallEvent{
		Host:     "",
		SpecID:   spec.ID,
		SpecName: spec.Name,
		State:    state.State,
		Progress: state.Progress,
		Error:    state.Error,
		Command:  append([]string(nil), plan...),
		At:       finishedAt.UnixMilli(),
	}
	if state.State == protocol.LSPInstallInstalled {
		event.Message = spec.Name + " installed"
	}
	m.emitInstall(event)
}

func (m *Manager) emitInstall(event protocol.LSPInstallEvent) {
	if m.opts.Broadcast == nil {
		return
	}
	m.opts.Broadcast(protocol.EventLSPInstall, event)
}

// ConfigSet validates and applies custom servers and language overrides. When
// a persistence hook is installed the change is saved to settings first and
// then reconciled; otherwise it lives in memory only.
func (m *Manager) ConfigSet(params protocol.LSPConfigSetParams) (protocol.LSPServersResult, error) {
	if err := checkHost(params.Host); err != nil {
		return protocol.LSPServersResult{}, err
	}
	if m.isClosed() {
		return protocol.LSPServersResult{}, errManagerClosed
	}
	specs, normalizedServers, err := normalizeServerSettings(params.Servers)
	if err != nil {
		return protocol.LSPServersResult{}, err
	}
	languageSettings, normalizedLanguages, err := normalizeLanguageSettings(params.Languages)
	if err != nil {
		return protocol.LSPServersResult{}, err
	}
	if m.opts.SaveConfig != nil {
		if err := m.opts.SaveConfig(normalizedServers, normalizedLanguages); err != nil {
			return protocol.LSPServersResult{}, codedError(protocol.CodeInternal, fmt.Sprintf("save language server settings: %v", err), nil)
		}
		m.configMu.Lock()
		m.override = nil
		m.configMu.Unlock()
	} else {
		m.configMu.Lock()
		m.override = &lspConfig{servers: specs, languages: languageSettings}
		m.configMu.Unlock()
	}
	m.Reload()
	return m.Servers(), nil
}

// Config returns the current settings shape persisted for the lsp subtree.
func (m *Manager) configSnapshot() ([]protocol.LSPServerSetting, map[string]protocol.LSPLanguageSettings) {
	cfg := m.currentConfig()
	servers := make([]protocol.LSPServerSetting, 0, len(cfg.servers))
	for _, spec := range cfg.servers {
		servers = append(servers, protocol.LSPServerSetting{
			ID:         spec.ID,
			Name:       spec.Name,
			Command:    spec.Command,
			Args:       append([]string(nil), spec.Args...),
			Extensions: append([]string(nil), spec.Extensions...),
			LanguageID: spec.LanguageID,
		})
	}
	languages := make(map[string]protocol.LSPLanguageSettings, len(cfg.languages))
	for key, value := range cfg.languages {
		languages[key] = settingsFromLanguageSettings(value)
	}
	return servers, languages
}

// ---------------------------------------------------------------------------
// Idle reclamation
// ---------------------------------------------------------------------------

// reapLoop periodically stops workspaces that have had no open documents and
// no requests for the idle timeout.
func (m *Manager) reapLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(m.reapInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.reapIdle()
		case <-m.reaperStop:
			return
		case <-m.baseCtx.Done():
			return
		}
	}
}

// reapIdle checks every workspace once and stops the idle ones.
func (m *Manager) reapIdle() {
	m.mu.Lock()
	spaces := make([]*workspace, 0, len(m.workspaces))
	for _, w := range m.workspaces {
		spaces = append(spaces, w)
	}
	m.mu.Unlock()
	for _, w := range spaces {
		w.mu.Lock()
		if w.closed || w.starting || len(w.docs) > 0 {
			w.mu.Unlock()
			continue
		}
		if m.now().Sub(w.lastUsed) < m.idleTimeout {
			w.mu.Unlock()
			continue
		}
		w.mu.Unlock()
		m.closeWorkspace(w, protocol.LSPReasonIdle)
		m.logf("reclaimed idle language server workspace %s", w.key)
	}
}

// ---------------------------------------------------------------------------
// Errors and helpers
// ---------------------------------------------------------------------------

// isClosed reports whether the manager has begun closing.
func (m *Manager) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// codedError builds a protocol error with optional structured data.
func codedError(code, message string, data any) *protocol.Error {
	return &protocol.Error{Code: code, Message: message, Data: data}
}

// mapError translates manager and transport errors into protocol errors.
func (m *Manager) mapError(err error, w *workspace) error {
	if err == nil {
		return nil
	}
	var coded *protocol.Error
	if errors.As(err, &coded) {
		return coded
	}
	var missing *serverMissingError
	if errors.As(err, &missing) {
		data := map[string]any{
			"reason":            "server_missing",
			"spec_id":           missing.spec.ID,
			"spec_name":         missing.spec.Name,
			"install_hint":      missing.hint,
			"install_available": missing.available,
		}
		return codedError(protocol.CodeNotFound, missing.Error(), data)
	}
	var conflict *documentConflictError
	if errors.As(err, &conflict) {
		return codedError(protocol.CodeConflict, conflict.Error(), map[string]any{
			"reason":            conflict.reason,
			"current_version":   conflict.current,
			"requested_version": conflict.requested,
		})
	}
	switch {
	case errors.Is(err, errWorkspaceClosed), errors.Is(err, errManagerClosed):
		return codedError(protocol.CodeNotFound, err.Error(), map[string]any{"reason": "workspace_closed"})
	case errors.Is(err, errDocumentNotOpen):
		return codedError(protocol.CodeNotFound, err.Error(), map[string]any{"reason": "document_not_open"})
	case errors.Is(err, context.DeadlineExceeded):
		return codedError(protocol.CodeInternal, "language server request timed out", map[string]any{"reason": "timeout"})
	case errors.Is(err, context.Canceled):
		return codedError(protocol.CodeInternal, "language server request was canceled", map[string]any{"reason": "canceled"})
	case errors.Is(err, errServerGone):
		return codedError(protocol.CodeInternal, "language server is not running", map[string]any{"reason": "server_gone"})
	default:
		return codedError(protocol.CodeInternal, err.Error(), nil)
	}
}

// emitStatus broadcasts one status event without holding a lock.
func (m *Manager) emitStatus(info protocol.LSPWorkspaceInfo, reason, message, errText string) {
	if m.opts.Broadcast == nil {
		return
	}
	m.opts.Broadcast(protocol.EventLSPStatus, protocol.LSPStatusEvent{
		Host:          info.Host,
		Workspace:     info.Workspace,
		Root:          info.Root,
		SpecID:        info.SpecID,
		SpecName:      info.SpecName,
		State:         info.State,
		Reason:        reason,
		Message:       message,
		Error:         errText,
		ServerName:    info.ServerName,
		ServerVersion: info.ServerVersion,
		At:            m.now().UnixMilli(),
	})
}

// unixMillis is the wire timestamp shape for workspace info.
func unixMillis(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}

// toProtocolPosition converts an internal position to the wire shape.
func toProtocolPosition(pos lsp.Position) protocol.LSPPosition {
	return protocol.LSPPosition{Line: pos.Line, Character: pos.Character}
}

// toProtocolRange converts an internal range to the wire shape.
func toProtocolRange(r lsp.Range) protocol.LSPRange {
	return protocol.LSPRange{Start: toProtocolPosition(r.Start), End: toProtocolPosition(r.End)}
}
