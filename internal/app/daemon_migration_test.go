package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/diffnotes"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// waitAppCondition polls cond without driving a headless window. Use it for
// background RPC work started by the app.
func waitAppCondition(t *testing.T, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// When the daemon never comes up the window must not read or write the local
// data files; it shows diagnostics with retry and log actions instead.
func TestDaemonUnavailableNeverFallsBackAndOffersRepair(tst *testing.T) {
	settingsTestHome(tst)
	if _, err := settings.Open(paths.SettingsFile()).Patch(map[string]any{
		"language": "zh-Hans",
		"sentinel": "local-file",
	}); err != nil {
		tst.Fatalf("seed settings: %v", err)
	}
	if err := projects.Open(paths.ProjectsFile()).Add(projects.Project{ID: "P-LOCAL", Name: "Local Only", Path: "/tmp/local-only"}); err != nil {
		tst.Fatalf("seed project: %v", err)
	}

	state := New()
	state.daemonProbeHook = func(string) daemonProbe { return daemonProbe{} }
	state.daemonDialHook = func(context.Context, string) (*daemonClient, error) {
		return nil, errors.New("dial failed")
	}
	state.daemonStartHook = func(string) error { return errors.New("spawn failed") }
	state.initDaemon()
	waitAppCondition(tst, func() bool {
		state.stateMu.Lock()
		defer state.stateMu.Unlock()
		return state.daemonUnavailable && !state.daemonStarting
	}, "daemon launch failure")

	if state.daemonAvailable() {
		tst.Fatal("offline window must not resolve a control-plane link")
	}
	if len(state.projectList) != 0 {
		tst.Fatalf("offline window loaded local projects: %+v", state.projectList)
	}
	if state.settingsValues != nil {
		tst.Fatalf("offline window loaded local settings: %+v", state.settingsValues)
	}
	if state.daemonDownReason != "spawn failed" {
		tst.Fatalf("daemonDownReason = %q, want %q", state.daemonDownReason, "spawn failed")
	}

	// Writes fail closed and leave the existing files untouched.
	if err := state.saveSetting([]string{"language"}, "en"); err == nil {
		tst.Fatal("saveSetting succeeded without a daemon")
	}
	doc, err := settings.Open(paths.SettingsFile()).Load()
	if err != nil {
		tst.Fatalf("load settings: %v", err)
	}
	if doc.Values["language"] != "zh-Hans" || doc.Values["sentinel"] != "local-file" {
		tst.Fatalf("offline write touched local settings: %+v", doc.Values)
	}

	st := state.daemonState()
	gotLog := ""
	st.openLogFn = func(path string) { gotLog = path }
	restarts := 0
	startOnly := false
	st.restartFn = func(_ context.Context, only bool) (daemonSnapshot, error) {
		restarts++
		startOnly = only
		return daemonSnapshot{Probed: true, Running: true}, nil
	}
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		t("无法连接本地 Daemon", "Local daemon unavailable"),
		t("重试启动", "Retry start"),
		t("打开 Daemon 日志", "Open daemon log"),
		state.socket(),
		"spawn failed",
	} {
		if !strings.Contains(joined, want) {
			tst.Errorf("offline diagnostics missing %q; texts = %q", want, joined)
		}
	}
	if err := tt.Click(t("打开 Daemon 日志", "Open daemon log")); err != nil {
		tst.Fatalf("click open daemon log: %v", err)
	}
	tt.Frame()
	if gotLog != daemonLogPath() {
		tst.Fatalf("open log path = %q, want %q", gotLog, daemonLogPath())
	}
	if err := tt.Click(t("重试启动", "Retry start")); err != nil {
		tst.Fatalf("click retry start: %v", err)
	}
	tt.Frame()
	waitUntil(tst, tt, func() bool {
		return restarts == 1 && !state.daemonUnavailable && !st.restarting
	}, "retry start to recover")
	if !startOnly {
		tst.Fatal("retry from the offline card must pass startOnly=true")
	}
}

// Desktop settings and projects read and write through the daemon; events from
// other clients refresh the cached window state.
func TestDesktopSettingsAndProjectsFlowThroughDaemonRPC(t *testing.T) {
	settingsTestHome(t)
	d := testDaemonForDataDir(paths.DataDir())
	state := New()
	state.reload()
	if state.daemonUnavailable {
		t.Fatalf("reload should reach the in-process daemon: %s", state.daemonDownReason)
	}

	// Settings: a desktop write lands in the daemon's store.
	if err := state.saveSetting([]string{"language"}, "en"); err != nil {
		t.Fatalf("saveSetting: %v", err)
	}
	if got := state.settingsValues["language"]; got != "en" {
		t.Fatalf("settingsValues language = %v, want en", got)
	}
	if got := loadTestSettings(t)["language"]; got != "en" {
		t.Fatalf("daemon settings file language = %v, want en", got)
	}

	// Another client patches settings; settings.changed refreshes the window.
	var out localSettingsResult
	if err := d.call(context.Background(), protocol.MethodSettingsPatch, map[string]any{
		"patch": map[string]any{"appearance": "dark"},
	}, &out); err != nil {
		t.Fatalf("daemon settings.patch: %v", err)
	}
	state.applyLocalEvent(protocol.Event{Type: protocol.EventSettingsChanged})
	if state.settingsValues["appearance"] != "dark" || state.appearance != "dark" {
		t.Fatalf("settings.changed did not refresh settings: values=%v appearance=%q", state.settingsValues, state.appearance)
	}

	// Projects: add and rename through daemon RPCs, applying events like the stream does.
	dir := t.TempDir()
	p := projects.Project{ID: "P1", Name: "Harbor", Path: dir}
	if err := state.daemonCallNow(protocol.MethodProjectsAdd, map[string]any{
		"id": p.ID, "name": p.Name, "path": p.Path,
	}, nil); err != nil {
		t.Fatalf("projects.add: %v", err)
	}
	state.applyLocalEvent(protocol.Event{Type: protocol.EventProjectsChanged})
	if got, ok := state.project(p.ID); !ok || got.Name != "Harbor" {
		t.Fatalf("projects.changed did not load added project: %+v", state.projectList)
	}
	if err := d.call(context.Background(), protocol.MethodProjectsRename, map[string]any{
		"id": p.ID, "name": "Harbor Two",
	}, nil); err != nil {
		t.Fatalf("projects.rename: %v", err)
	}
	state.applyLocalEvent(protocol.Event{Type: protocol.EventProjectsChanged})
	if got, ok := state.project(p.ID); !ok || got.Name != "Harbor Two" {
		t.Fatalf("projects.changed did not refresh renamed project: %+v", state.projectList)
	}
	if err := state.daemonCallNow(protocol.MethodProjectsSetSharing, map[string]any{
		"id": p.ID, "shared": true, "mirror": "manual",
	}, nil); err != nil {
		t.Fatalf("projects.setSharing: %v", err)
	}
	state.applyLocalEvent(protocol.Event{Type: protocol.EventProjectsChanged})
	if got, ok := state.project(p.ID); !ok || !got.Shared || got.LocalMirror != "manual" {
		t.Fatalf("projects.setSharing not reflected: %+v", got)
	}
}

// Workspace layout and session tab strips live in the daemon, never in the
// window's own files; daemon events refresh both caches.
func TestDesktopWorkspaceAndTabsFlowThroughDaemonRPC(t *testing.T) {
	settingsTestHome(t)
	d := testDaemonForDataDir(paths.DataDir())
	state := New()
	state.reload()
	if state.daemonUnavailable {
		t.Fatalf("reload should reach the in-process daemon: %s", state.daemonDownReason)
	}
	dir := t.TempDir()
	p := projects.Project{ID: "P1", Name: "Harbor", Path: dir}
	if err := state.daemonCallNow(protocol.MethodProjectsAdd, map[string]any{
		"id": p.ID, "name": p.Name, "path": p.Path,
	}, nil); err != nil {
		t.Fatalf("projects.add: %v", err)
	}
	state.applyLocalEvent(protocol.Event{Type: protocol.EventProjectsChanged})

	// Workspace: the desktop save goes through workspace.save.
	state.win = &mygo.Window{}
	state.workspaces = map[string]workspace.State{
		p.ID: {Mode: workspace.Code, DockWidth: 420, GitPane: 1},
	}
	state.saveWorkspaces()
	if !state.workspaceWriter.wait(2 * time.Second) {
		t.Fatal("workspace save timed out")
	}
	state.win = nil
	if state.err != "" {
		t.Fatalf("saveWorkspaces: %s", state.err)
	}
	saved, err := workspace.Open(paths.WorkspaceFile()).Load()
	if err != nil {
		t.Fatalf("load workspace file: %v", err)
	}
	if got := saved[p.ID]; got.Mode != workspace.Code || got.DockWidth != 420 || got.GitPane != 1 {
		t.Fatalf("workspace.save did not persist layout: %+v", got)
	}

	// Another client changes the layout; workspace.changed refreshes the window.
	if err := d.call(context.Background(), protocol.MethodWorkspaceSave, map[string]any{
		"workspace": workspace.States{p.ID: {Mode: workspace.Git, File: "internal/app/app.go"}},
	}, nil); err != nil {
		t.Fatalf("daemon workspace.save: %v", err)
	}
	state.applyLocalEvent(protocol.Event{Type: protocol.EventWorkspaceChanged})
	if got := state.workspaces[p.ID]; got.Mode != workspace.Git || got.File != "internal/app/app.go" {
		t.Fatalf("workspace.changed did not refresh layout: %+v", got)
	}

	// Tabs: saved strips refresh on tabs.changed and get dropped through tabs.removeWorkspace.
	if err := d.call(context.Background(), protocol.MethodTabsSave, map[string]any{
		"workspace": dir,
		"tabs": []map[string]any{{
			"id": "tab-1", "projectID": p.ID, "workspacePath": dir, "number": 1, "order": 0,
		}},
	}, nil); err != nil {
		t.Fatalf("daemon tabs.save: %v", err)
	}
	state.applyLocalEvent(protocol.Event{Type: protocol.EventTabsChanged})
	if got := state.tabsStrips[dir]; len(got) != 1 || got[0].ID != "tab-1" {
		t.Fatalf("tabs.changed did not refresh strips: %+v", state.tabsStrips)
	}
	// No shell tabs are open, so persisting drops the stale workspace strip.
	state.persistTabs()
	if len(state.tabsStrips) != 0 {
		t.Fatalf("persistTabs kept a stale workspace strip: %+v", state.tabsStrips)
	}
	if strips := loadTestTabs(t); len(strips[dir]) != 0 {
		t.Fatalf("tabs.removeWorkspace did not clear the daemon strip: %+v", strips)
	}
}

// Review notes move from the window's old diff-notes.json IO to daemon RPCs;
// the in-memory cache refreshes on diffnotes.changed.
func TestDesktopDiffNotesFlowThroughDaemonRPC(t *testing.T) {
	settingsTestHome(t)
	diffNotesMu.Lock()
	oldNotes, oldLoaded := diffNotesByPath, diffNotesLoaded
	diffNotesByPath = map[string][]diffNote{}
	diffNotesLoaded = false
	diffNotesMu.Unlock()
	defer func() {
		diffNotesMu.Lock()
		diffNotesByPath, diffNotesLoaded = oldNotes, oldLoaded
		diffNotesMu.Unlock()
	}()

	d := testDaemonForDataDir(paths.DataDir())
	state := New()
	state.reload()
	if state.daemonUnavailable {
		t.Fatalf("reload should reach the in-process daemon: %s", state.daemonDownReason)
	}
	notePath := "internal/app/agentview.go"
	created := time.Now().UTC().Truncate(time.Second)
	if err := state.addDiffNote(notePath, diffNote{Side: 1, Line: 12, Text: "check nil guard", Created: created}); err != nil {
		t.Fatalf("addDiffNote: %v", err)
	}
	if got := diffNotesFor(notePath); len(got) != 1 || got[0].Text != "check nil guard" || got[0].Line != 12 || got[0].Side != 1 {
		t.Fatalf("diffNotesFor after add = %+v", got)
	}
	stored, err := diffnotes.Open(paths.DiffNotesFile()).Load()
	if err != nil {
		t.Fatalf("load diff notes: %v", err)
	}
	if got := stored[notePath]; len(got) != 1 || got[0].Text != "check nil guard" {
		t.Fatalf("daemon diff-notes file = %+v", stored)
	}

	// Another client adds a note; diffnotes.changed refreshes the cache.
	otherPath := "internal/app/daemon_offline.go"
	if err := d.call(context.Background(), protocol.MethodDiffnotesAdd, map[string]any{
		"path": otherPath, "side": 0, "line": 3, "text": "from another client",
	}, nil); err != nil {
		t.Fatalf("daemon diffnotes.add: %v", err)
	}
	state.applyLocalEvent(protocol.Event{Type: protocol.EventDiffnotesChanged})
	if got := diffNotesFor(otherPath); len(got) != 1 || got[0].Text != "from another client" {
		t.Fatalf("diffnotes.changed did not refresh cache: %+v", got)
	}

	if err := state.deleteDiffNote(notePath, 0); err != nil {
		t.Fatalf("deleteDiffNote: %v", err)
	}
	if got := diffNotesFor(notePath); len(got) != 0 {
		t.Fatalf("note still cached after delete: %+v", got)
	}
	if err := state.clearDiffNotes(otherPath); err != nil {
		t.Fatalf("clearDiffNotes: %v", err)
	}
	if got := diffNotesFor(otherPath); len(got) != 0 {
		t.Fatalf("note still cached after clear: %+v", got)
	}
}

// Sessions list, search, archive and project scan all travel over daemon RPCs.
func TestDesktopSessionsAndScanFlowThroughDaemonRPC(t *testing.T) {
	settingsTestHome(t)
	d := testDaemonForDataDir(paths.DataDir())
	root := t.TempDir()
	p := projects.Project{ID: "11111111-1111-4111-8111-111111111111", Name: "Harbor", Path: root}
	addTestProject(t, p)

	state := New()
	var archiveCalls atomic.Int32
	state.localRPCFn = func(ctx context.Context, method string, params, out any) error {
		if method == protocol.MethodSessionsArchive {
			defer archiveCalls.Add(1)
		}
		return d.call(ctx, method, params, out)
	}
	state.reload()
	if state.daemonUnavailable {
		t.Fatalf("reload should reach the in-process daemon: %s", state.daemonDownReason)
	}

	now := time.Now().UTC().Truncate(time.Second)
	seeded := agentsession.AgentSession{
		ID: "sess-1", Agent: agentsession.ClaudeCode, ProjectID: p.ID,
		Title: "Refactor daemon", LastActiveAt: now,
	}
	if err := d.index.Upsert(context.Background(), []agentsession.AgentSession{seeded}, "test", now); err != nil {
		t.Fatalf("seed session index: %v", err)
	}

	// sessions.list through the desktop RPC path.
	state.loadSessions(p.ID)
	waitAppCondition(t, func() bool {
		return !state.loading[p.ID] && len(state.sessions[p.ID]) == 1
	}, "sessions.list to load")
	if got := state.sessions[p.ID][0]; got.ID != "sess-1" || got.Title != "Refactor daemon" {
		t.Fatalf("sessions.list returned %+v", got)
	}

	// sessions.search through the desktop RPC path.
	found, err := state.searchSessionsRPC(context.Background(), "Refactor", 10)
	if err != nil {
		t.Fatalf("searchSessionsRPC: %v", err)
	}
	if len(found) != 1 || found[0].ID != "sess-1" {
		t.Fatalf("sessions.search returned %+v", found)
	}

	// agents.scan followed by sessions.list replaces the session cache.
	state.sessions[p.ID] = nil
	state.err = ""
	state.scanProject(p)
	waitAppCondition(t, func() bool {
		return !state.loading[p.ID] && state.sessions[p.ID] != nil
	}, "agents.scan to finish")
	if state.err != "" {
		t.Fatalf("scanProject: %s", state.err)
	}

	// sessions.archive goes through the daemon and reloads the list.
	state.sessions[p.ID] = []agentsession.AgentSession{seeded}
	state.archiveSession(p, seeded)
	waitAppCondition(t, func() bool {
		return archiveCalls.Load() == 1 && !state.loading[p.ID] && len(state.sessions[p.ID]) == 0
	}, "sessions.archive to finish")
	if state.err != "" {
		t.Fatalf("archiveSession: %s", state.err)
	}
}
