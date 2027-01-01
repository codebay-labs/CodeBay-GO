package app

import (
	"context"
	"errors"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// errLocalDaemonUnavailable is returned when the window has no control-plane
// link. The app never falls back to editing data files itself.
var errLocalDaemonUnavailable = errors.New("local daemon is unavailable")

// localRPCFunc is one control-plane call. Tests and headless fixtures inject an
// in-process daemon through SetLocalRPC; production talks to the local daemon.
type localRPCFunc func(ctx context.Context, method string, params, out any) error

// localRPCFactory lets the test binary wire every New() call to an in-process
// daemon rooted at the test's temporary data directory. It stays nil in
// production builds.
var localRPCFactory func() (localRPCFunc, func())

const localRPCTimeout = 10 * time.Second

// SetLocalRPC injects an in-process control plane for headless fixtures such as
// the render and probe tools. Passing nil restores the real daemon path.
func (a *App) SetLocalRPC(fn localRPCFunc) {
	a.localRPCFn = fn
}

// rpcFunc resolves the active control-plane link: an injected fixture first,
// then the pooled terminal transport, then the control client stream.
func (a *App) rpcFunc() localRPCFunc {
	if a.localRPCFn != nil {
		return a.localRPCFn
	}
	// Once the window has declared its daemon unavailable, stale transport
	// pointers must not keep accepting calls: fail closed until reconnected.
	if a.daemonUnavailable {
		return nil
	}
	if a.daemon != nil {
		return a.daemon.rpc
	}
	if a.agentRPC != nil {
		return a.agentRPC.CallRPCContext
	}
	if localRPCFactory != nil {
		if fn, _ := localRPCFactory(); fn != nil {
			return fn
		}
	}
	return nil
}

// daemonAvailable reports whether a local control plane link exists.
func (a *App) daemonAvailable() bool {
	return a.rpcFunc() != nil
}

// daemonCall is the single entry point for desktop-internal RPCs. It prefers
// the injected test link, then the pooled terminal transport, then the control
// client stream, and fails closed when none is connected.
func (a *App) daemonCall(ctx context.Context, method string, params, out any) error {
	fn := a.rpcFunc()
	if fn == nil {
		return errLocalDaemonUnavailable
	}
	return fn(ctx, method, params, out)
}

// daemonCallNow runs one RPC with the default local timeout.
func (a *App) daemonCallNow(method string, params, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	return a.daemonCall(ctx, method, params, out)
}

// markDaemonUnavailable records why the window cannot reach its daemon. The
// workspace renders a diagnostic card from this state instead of touching data
// files on its own.
func (a *App) markDaemonUnavailable(err error) {
	a.daemonUnavailable = true
	a.brandSplashPending = false
	if err != nil {
		a.daemonDownReason = err.Error()
	}
}

// clearDaemonUnavailable flips the window back to normal once a daemon link is
// live.
func (a *App) clearDaemonUnavailable() {
	a.daemonUnavailable = false
	a.daemonDownReason = ""
}

// setSettingsValues installs the settings tree and publishes the immutable
// snapshot read by background goroutines (side queries in particular).
func (a *App) setSettingsValues(values map[string]any) {
	if values == nil {
		values = map[string]any{}
	}
	a.settingsValues = values

	snap := values
	a.settingsSnapshot.Store(&snap)
}

// sideQuerySettings feeds the side-query engines the settings tree the daemon
// last returned, so they never open the local settings file behind our back.
// It reads the atomic snapshot without touching UI state.
func (a *App) sideQuerySettings() (map[string]any, error) {
	if snap := a.settingsSnapshot.Load(); snap != nil {
		return *snap, nil
	}
	// Fixtures may prefill the tree on an App literal before any RPC ran.
	a.stateMu.Lock()
	values := a.settingsValues
	a.stateMu.Unlock()
	if values == nil {
		return map[string]any{}, nil
	}
	return values, nil
}

// localSettingsResult is the shared settings.get/patch/replace envelope.
type localSettingsResult struct {
	Settings map[string]any `json:"settings"`
}

func (a *App) loadSettingsValues(ctx context.Context) (map[string]any, error) {
	var out localSettingsResult
	if err := a.daemonCall(ctx, protocol.MethodSettingsGet, map[string]any{}, &out); err != nil {
		return nil, err
	}
	if out.Settings == nil {
		out.Settings = map[string]any{}
	}
	return out.Settings, nil
}

func (a *App) patchSettingsValues(ctx context.Context, patch map[string]any) (map[string]any, error) {
	var out localSettingsResult
	if err := a.daemonCall(ctx, protocol.MethodSettingsPatch, map[string]any{"patch": patch}, &out); err != nil {
		return nil, err
	}
	if out.Settings == nil {
		out.Settings = map[string]any{}
	}
	return out.Settings, nil
}

// patchSettingsNow patches the settings tree with the default local timeout.
func (a *App) patchSettingsNow(patch map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	return a.patchSettingsValues(ctx, patch)
}

func (a *App) replaceSettingsValues(ctx context.Context, values map[string]any) (map[string]any, error) {
	var out localSettingsResult
	if err := a.daemonCall(ctx, protocol.MethodSettingsReplace, map[string]any{"settings": values}, &out); err != nil {
		return nil, err
	}
	if out.Settings == nil {
		out.Settings = map[string]any{}
	}
	return out.Settings, nil
}

// applySettingsValues installs a settings tree returned by the daemon and
// applies every derived runtime preference.
func (a *App) applySettingsValues(values map[string]any) {
	if values == nil {
		values = map[string]any{}
	}
	a.setSettingsValues(values)
	a.reconcileActiveProject()
	if v, ok := values["appearance"].(string); ok {
		a.appearance = v
	}
	a.applyLSP()
	a.palette = PaletteFor(a.appearance, false).onGround(a.terminalGround())
	a.applyLanguage()
	a.applyUpdateProxy()
}

// refreshSettingsFromDaemon refetches the settings tree, typically after a
// settings.changed event from another client.
func (a *App) refreshSettingsFromDaemon() error {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	values, err := a.loadSettingsValues(ctx)
	if err != nil {
		return err
	}
	a.applySettingsValues(values)
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
	return nil
}

// terminalTab mirrors the terminal tab fields the desktop keeps in memory.
// The wire shape comes from the daemon's tabs.* RPCs.
type terminalTab struct {
	ID               string  `json:"id"`
	ProjectID        string  `json:"projectID"`
	WorkspacePath    string  `json:"workspacePath"`
	Number           int     `json:"number"`
	Order            int     `json:"order"`
	SessionID        *string `json:"sessionID,omitempty"`
	AgentKind        string  `json:"agentKind,omitempty"`
	DaemonSessionID  *string `json:"daemonSessionID,omitempty"`
	DaemonGeneration *uint32 `json:"daemonGeneration,omitempty"`
}

type localTabsResult struct {
	Workspaces map[string][]terminalTab `json:"workspaces"`
}

// fetchTabStrips reads the saved terminal tabs.
func (a *App) fetchTabStrips(ctx context.Context) (map[string][]terminalTab, error) {
	var out localTabsResult
	if err := a.daemonCall(ctx, protocol.MethodTabsList, map[string]any{}, &out); err != nil {
		return nil, err
	}
	if out.Workspaces == nil {
		out.Workspaces = map[string][]terminalTab{}
	}
	return out.Workspaces, nil
}

// refreshTabsFromDaemon updates the cached tab strips after tabs.changed.
func (a *App) refreshTabsFromDaemon() error {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	strips, err := a.fetchTabStrips(ctx)
	if err != nil {
		return err
	}
	a.tabsStrips = strips
	return nil
}

// refreshDiffNotes replaces the review-note cache with the daemon's truth.
func (a *App) refreshDiffNotes(ctx context.Context) error {
	var out struct {
		Notes map[string][]diffNote `json:"notes"`
	}
	if err := a.daemonCall(ctx, protocol.MethodDiffnotesList, map[string]any{}, &out); err != nil {
		return err
	}
	diffNotesMu.Lock()
	if out.Notes == nil {
		diffNotesByPath = map[string][]diffNote{}
	} else {
		diffNotesByPath = out.Notes
	}
	diffNotesLoaded = true
	diffNotesMu.Unlock()
	return nil
}

// addDiffNote adds one review note through the daemon and refreshes the cache.
func (a *App) addDiffNote(path string, note diffNote) error {
	params := map[string]any{
		"path":    path,
		"side":    note.Side,
		"line":    note.Line,
		"text":    note.Text,
		"created": note.Created.UTC().Format(time.RFC3339),
	}
	if err := a.daemonCallNow(protocol.MethodDiffnotesAdd, params, nil); err != nil {
		return err
	}
	if err := a.refreshDiffNotesNow(); err != nil {
		return err
	}
	a.refreshDiffNotesView()
	return nil
}

// deleteDiffNote removes the note at index from a patch path.
func (a *App) deleteDiffNote(path string, index int) error {
	params := map[string]any{"path": path, "index": index}
	if err := a.daemonCallNow(protocol.MethodDiffnotesDelete, params, nil); err != nil {
		return err
	}
	if err := a.refreshDiffNotesNow(); err != nil {
		return err
	}
	a.refreshDiffNotesView()
	return nil
}

// clearDiffNotes drops every note attached to a patch path.
func (a *App) clearDiffNotes(path string) error {
	if err := a.daemonCallNow(protocol.MethodDiffnotesClear, map[string]any{"path": path}, nil); err != nil {
		return err
	}
	if err := a.refreshDiffNotesNow(); err != nil {
		return err
	}
	a.refreshDiffNotesView()
	return nil
}

func (a *App) refreshDiffNotesNow() error {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	return a.refreshDiffNotes(ctx)
}

// refreshDiffNotesView asks the window to repaint after the notes changed.
func (a *App) refreshDiffNotesView() {
	a.invalidateMainWindow()
}

// applyLocalEvent reacts to daemon control-plane events that change desktop
// state. It is a no-op for agent/runtime events handled elsewhere.
func (a *App) applyLocalEvent(ev protocol.Event) {
	switch ev.Type {
	case protocol.EventSettingsChanged:
		if err := a.refreshSettingsFromDaemon(); err != nil {
			a.err = err.Error()
		}
		a.refreshSettings()
	case protocol.EventProjectsChanged:
		if err := a.refreshProjectsFromDaemon(); err != nil {
			a.err = err.Error()
		} else {
			a.reconcileActiveProject()
		}
	case protocol.EventWorkspaceChanged:
		_, busy := a.workspaceWriter.version()
		if busy {
			return
		}
		if err := a.refreshWorkspaceFromDaemon(); err != nil {
			a.err = err.Error()
		}
	case protocol.EventTabsChanged:
		if err := a.refreshTabsFromDaemon(); err != nil {
			a.err = err.Error()
		}
	case protocol.EventDiffnotesChanged:
		if err := a.refreshDiffNotesNow(); err != nil {
			a.err = err.Error()
		}
	case protocol.EventQuotaChanged:
		if err := a.refreshQuotaFromEvent(quotaEventHost(ev)); err != nil {
			a.err = err.Error()
		}
	case protocol.EventVFSStatusChanged:
		a.applyVFSStatusEvent(ev)
	}
}

// isLocalDataEvent reports whether a daemon event belongs to the desktop data
// classes this file owns.
func isLocalDataEvent(ev protocol.Event) bool {
	switch ev.Type {
	case protocol.EventSettingsChanged, protocol.EventProjectsChanged,
		protocol.EventWorkspaceChanged, protocol.EventTabsChanged,
		protocol.EventDiffnotesChanged, protocol.EventQuotaChanged,
		protocol.EventVFSStatusChanged:
		return true
	}
	return false
}
