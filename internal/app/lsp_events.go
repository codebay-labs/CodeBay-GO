package app

import (
	"context"
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/lsp"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// lspWorkspace mirrors one daemon-managed language server workspace. Language
// server processes and their project-level reuse live in the daemon; the
// window only keeps the state its views draw and its requests need.
type lspWorkspace struct {
	spec      *lsp.ServerSpec
	client    editorLanguageClient
	key       string
	host      string
	workspace string
	root      string
	specID    string
	specName  string
	specExts  []string
	state     string
	server    string
	version   string
	language  string
	syncKind  int
	inlay     bool
	resolve   bool
}

// alive reports whether the workspace may already serve editor requests.
func (w *lspWorkspace) alive() bool {
	if w == nil {
		return false
	}
	if w.client != nil {
		return true
	}
	switch w.state {
	case protocol.LSPStateStarting, protocol.LSPStateRunning, protocol.LSPStateRestarting:
		return true
	}
	return false
}

// lspInventory is the daemon's language server catalog for one host.
type lspInventory struct {
	Servers    []protocol.LSPServerInfo
	Languages  []protocol.LSPLanguageInfo
	Workspaces []protocol.LSPWorkspaceInfo
	Installs   []protocol.LSPInstallState
}

// lspWorkspaceKey identifies a server workspace across hosts and roots.
func lspWorkspaceKey(host, specID, root string) string {
	return host + "\x00" + specID + "\x00" + root
}

// applyLSPEvent folds one daemon LSP event (diagnostics, status, install) into
// the mirrored workspace and session state. It reports whether the event
// belonged to the LSP stream. Language server processes live in the daemon;
// the window only mirrors their state.
func (a *App) applyLSPEvent(ev protocol.Event) bool {
	switch ev.Type {
	case protocol.EventLSPDiagnostics:
		var event protocol.LSPDiagnosticsEvent
		if json.Unmarshal(ev.Payload, &event) != nil {
			return true
		}
		a.applyLSPDiagnosticsEvent(event)
		return true
	case protocol.EventLSPStatus:
		var event protocol.LSPStatusEvent
		if json.Unmarshal(ev.Payload, &event) != nil {
			return true
		}
		a.applyLSPStatusEvent(event)
		return true
	case protocol.EventLSPInstall:
		var event protocol.LSPInstallEvent
		if json.Unmarshal(ev.Payload, &event) != nil {
			return true
		}
		a.applyLSPInstallEvent(event)
		return true
	}
	return false
}

// lspTabHost is the remote host a tab's project lives on, or "" for local
// projects.
func (a *App) lspTabHost(tab *readerTab) string {
	if tab == nil {
		return ""
	}
	if project, ok := a.project(tab.projectID); ok {
		return project.Remote
	}
	if tab.lspWorkspace != nil {
		return tab.lspWorkspace.host
	}
	return ""
}

// applyLSPDiagnosticsEvent routes one diagnostics publish to the tabs that
// show the document. Diagnostics carry byte offsets in the daemon's shadow
// text at the event's version.
func (a *App) applyLSPDiagnosticsEvent(event protocol.LSPDiagnosticsEvent) {
	host := event.Host
	path := lspPathForURI(event.URI)
	if path == "" {
		path = event.Path
	}
	if path == "" {
		return
	}
	clean := filepath.Clean(path)
	for _, tab := range a.readerTabs {
		if tab == nil || tab.state == nil || !tab.lspOpen {
			continue
		}
		abs := a.readerTabAbsPath(tab)
		if abs == "" || filepath.Clean(abs) != clean {
			continue
		}
		if a.lspTabHost(tab) != host {
			continue
		}
		a.applyDiagnosticsToTab(tab, event.Version, event.Diagnostics)
	}
}

// applyDiagnosticsToTab converts daemon diagnostics into editor diagnostics.
// The daemon already drops publishes older than its shadow version, so an
// event at or ahead of the tab's synced version is current; anything older is
// stale and skipped.
func (a *App) applyDiagnosticsToTab(tab *readerTab, daemonVersion int, raw []protocol.LSPDiagnostic) {
	if tab == nil || tab.state == nil {
		return
	}

	synced := tab.lspDaemonVersion
	text := tab.lspText
	bufferVersion := tab.lspVersion

	if daemonVersion > 0 && daemonVersion < int(synced) {
		return
	}
	if daemonVersion > int(synced) || text == "" {
		// A sync is still in flight: map offsets against the live buffer so
		// they land on what the user sees.
		text = tab.state.Buffer.String()
		bufferVersion = tab.state.Buffer.Version()
	}
	diagnostics := make([]editor.Diagnostic, 0, len(raw))
	for _, item := range raw {
		start, end := item.StartOffset, item.EndOffset
		if start < 0 {
			start = 0
		}
		if end < start {
			end = start
		}
		if len(text) > 0 {
			if start > len(text) {
				start = len(text)
			}
			if end > len(text) {
				end = len(text)
			}
		} else if start != 0 || end != 0 {
			// No text to anchor the offsets to; fall back to the range.
			start, end = 0, 0
		}
		severity := editor.SeverityError
		switch item.Severity {
		case 2:
			severity = editor.SeverityWarning
		case 3:
			severity = editor.SeverityInfo
		case 4:
			severity = editor.SeverityHint
		}
		diagnostics = append(diagnostics, editor.Diagnostic{
			Start:    start,
			End:      end,
			Severity: severity,
			Message:  item.Message,
			Source:   item.Source,
		})
	}
	tab.lspDiagnostics = nil
	for _, d := range raw {
		tab.lspDiagnostics = append(tab.lspDiagnostics, lsp.Diagnostic{Range: lsp.EditorRange(d.Range), Severity: d.Severity, Code: d.Code, Source: d.Source, Message: d.Message, Tags: d.Tags})
	}
	tab.state.SetDiagnostics(bufferVersion, diagnostics)
}

// applyLSPStatusEvent mirrors a workspace lifecycle transition.
func (a *App) applyLSPStatusEvent(event protocol.LSPStatusEvent) {
	host := event.Host
	key := lspWorkspaceKey(host, event.SpecID, event.Root)
	a.lspMu.Lock()
	ws := a.lspSpaces[key]
	if ws == nil {
		if event.State == protocol.LSPStateStopped || event.State == protocol.LSPStateCrashed || event.State == protocol.LSPStateFailed {
			a.lspMu.Unlock()
			return
		}
		if a.lspSpaces == nil {
			a.lspSpaces = map[string]*lspWorkspace{}
		}
		ws = &lspWorkspace{key: key, host: host}
		a.lspSpaces[key] = ws
	}
	ws.host = host
	ws.workspace = event.Workspace
	ws.root = event.Root
	ws.specID = event.SpecID
	if event.SpecName != "" {
		ws.specName = event.SpecName
	}
	if event.ServerName != "" {
		ws.server = event.ServerName
	}
	if event.ServerVersion != "" {
		ws.version = event.ServerVersion
	}
	ws.state = event.State
	stopped := event.State == protocol.LSPStateStopped
	if stopped {
		delete(a.lspSpaces, key)
	}
	a.lspMu.Unlock()

	for _, tab := range a.readerTabs {
		if tab == nil || tab.lspWorkspace != ws {
			continue
		}
		a.applyLSPStatusToTab(tab, event, stopped)
	}
	if stopped {
		return
	}
	// A server that started for a file that was waiting can now attach.
	if event.State == protocol.LSPStateRunning {
		if tab := a.readerActive; tab != nil && tab.lspWorkspace == ws && !tab.lspOpen && !tab.lspStarting {
			a.ensureReaderLSP(tab)
		}
	}
}

// applyLSPStatusToTab updates the header hint and missing state of one tab
// bound to the workspace whose state just changed.
func (a *App) applyLSPStatusToTab(tab *readerTab, event protocol.LSPStatusEvent, stopped bool) {
	setHint := func(hint string) {
		tab.lspHint = hint
		if a.readerActive == tab {
			a.lspHint = hint
		}
	}
	if stopped {
		a.resetTabLSP(tab)
		return
	}
	switch event.State {
	case protocol.LSPStateRunning, protocol.LSPStateStarting:
		if !tab.lspMissing && tab.lspHint != "" {
			setHint("")
		}
		if tab.lspMissing && !a.lspInstallBusy {
			// The server came back; clear a previous missing banner.
			tab.lspMissing = false
			setHint("")
		}
	case protocol.LSPStateRestarting:
		setHint(t("语言服务正在重启…", "Restarting the language server…"))
	case protocol.LSPStateCrashed:
		setHint(t("语言服务已崩溃，正在重启…", "Language server crashed; restarting…"))
	case protocol.LSPStateFailed:
		if event.Reason == protocol.LSPReasonServerMissing {
			missing := lspServerMissing{
				SpecID:      event.SpecID,
				SpecName:    event.SpecName,
				InstallHint: event.Error,
			}
			if info := a.lspServerInfo(event.Host, event.SpecID); info != nil {
				if info.InstallHint != "" {
					missing.InstallHint = info.InstallHint
				}
				missing.InstallAvailable = len(info.InstallCommand) > 0
			}
			tab.lspMissing = true
			if missing.InstallHint != "" {
				setHint(missing.InstallHint)
			} else {
				setHint(t("缺少语言服务，请点文件头的「安装」。", "Language server missing; use Install in the file header."))
			}
			tab.lspRetryAt = time.Time{}
			a.maybePromptLSPInstall(tab, a.lspInstallSpecFor(tab))
			return
		}
		message := event.Message
		if message == "" {
			message = event.Error
		}
		if message == "" {
			message = t("语言服务启动失败。", "The language server failed to start.")
		}
		setHint(message)
	}
}

// lspWaitingInstall reports whether the tab's missing server has an install
// running right now.
func (a *App) applyLSPInstallEvent(event protocol.LSPInstallEvent) {
	state := protocol.LSPInstallState{
		Host:       event.Host,
		SpecID:     event.SpecID,
		SpecName:   event.SpecName,
		State:      event.State,
		Progress:   event.Progress,
		Message:    event.Message,
		Error:      event.Error,
		Command:    event.Command,
		StartedAt:  event.At,
		FinishedAt: event.At,
	}
	if state.State != protocol.LSPInstallInstalling {
		state.FinishedAt = event.At
	}
	a.applyLSPInstallState(state)
}

// applyLSPInstallState folds one install record into the inventory and the
// active install UI.
func (a *App) applyLSPInstallState(state protocol.LSPInstallState) {
	host := state.Host
	a.lspStoreInstall(host, state)
	if !a.lspInstallBusy || a.lspInstallHost != host || a.lspInstallSpec == nil || a.lspInstallSpec.ID != state.SpecID {
		return
	}
	switch state.State {
	case protocol.LSPInstallInstalling:
		status := state.Message
		if status == "" {
			status = t("正在后台安装 ", "Installing in the background: ") + state.SpecName
		}
		if status != a.lspInstallStatus {
			a.lspInstallStatus = status
			a.status = status
		}
	case protocol.LSPInstallInstalled:
		a.finishLSPInstallEvent(state.SpecName, nil)
	case protocol.LSPInstallFailed:
		errText := state.Error
		if errText == "" {
			errText = state.Message
		}
		if errText == "" {
			errText = t("安装失败", "Install failed")
		}
		a.finishLSPInstallEvent(state.SpecName, errString(errText))
	}
}

// errString is a tiny error wrapper so install failures share one finish path.
type errString string

func (e errString) Error() string { return string(e) }

// lspStoreInstall records the latest install state for a host.
func (a *App) lspStoreInstall(host string, state protocol.LSPInstallState) {
	if a.lspInv == nil {
		a.lspInv = map[string]lspInventory{}
	}
	inv := a.lspInv[host]
	state.Host = host
	replaced := false
	for i := range inv.Installs {
		if inv.Installs[i].SpecID == state.SpecID {
			inv.Installs[i] = state
			replaced = true
			break
		}
	}
	if !replaced {
		inv.Installs = append(inv.Installs, state)
	}
	a.lspInv[host] = inv
}

// lspInventoryFor returns the cached catalog for a host.
func (a *App) lspInventoryFor(host string) lspInventory {
	if a.lspInv == nil {
		return lspInventory{}
	}
	return a.lspInv[host]
}

// lspServerInfo finds one server spec in the cached catalog for a host.
func (a *App) lspServerInfo(host, specID string) *protocol.LSPServerInfo {
	inv := a.lspInventoryFor(host)
	for i := range inv.Servers {
		if inv.Servers[i].ID == specID {
			info := inv.Servers[i]
			return &info
		}
	}
	return nil
}

// lspLanguageForPath resolves the language group and its effective server
// spec for a file path from the cached catalog for host. It mirrors the
// daemon's resolution for display only; daemon requests resolve on their own.
func (a *App) lspLanguageForPath(host, path string) (*protocol.LSPLanguageInfo, *protocol.LSPServerInfo) {
	inv := a.lspInventoryFor(host)
	ext := strings.ToLower(filepath.Ext(path))
	var language *protocol.LSPLanguageInfo
	for i := range inv.Languages {
		for _, candidate := range inv.Languages[i].Extensions {
			if strings.EqualFold(candidate, ext) {
				language = &inv.Languages[i]
				break
			}
		}
		if language != nil {
			break
		}
	}
	if language == nil {
		return nil, nil
	}
	choice := strings.TrimSpace(language.Settings.Server)
	if choice == "none" {
		return language, nil
	}
	find := func(id string) *protocol.LSPServerInfo {
		for i := range inv.Servers {
			if inv.Servers[i].ID == id {
				info := inv.Servers[i]
				return &info
			}
		}
		return nil
	}
	if choice != "" && choice != "auto" {
		return language, find(choice)
	}
	var first *protocol.LSPServerInfo
	for _, id := range language.Candidates {
		info := find(id)
		if info == nil {
			continue
		}
		if first == nil {
			first = info
		}
		if info.Installed {
			return language, info
		}
	}
	return language, first
}

// lspLanguageName returns the display name for a language key or id.
func (a *App) lspLanguageName(host, key string) string {
	for _, language := range a.lspInventoryFor(host).Languages {
		if language.Key == key {
			if language.Name != "" {
				return language.Name
			}
			break
		}
	}
	return languageDisplayName(key)
}

// lspKnownHosts lists the remote hosts the app currently has an interest in.
func (a *App) lspKnownHosts() []string {
	seen := map[string]bool{}
	var hosts []string
	add := func(host string) {
		if host == "" || seen[host] {
			return
		}
		seen[host] = true
		hosts = append(hosts, host)
	}
	for _, project := range a.activeProjects() {
		add(project.Remote)
	}
	for _, tab := range a.readerTabs {
		if tab != nil {
			add(a.lspTabHost(tab))
		}
	}
	for key := range a.lspSpaces {
		ws := a.lspSpaces[key]
		if ws != nil {
			add(ws.host)
		}
	}
	sort.Strings(hosts)
	return hosts
}

// syncLSPStates refreshes the mirrored LSP inventory and workspace status
// from the daemon snapshot. It is safe to call on the UI goroutine: it returns
// without blocking on RPC and posts the result back.
func (a *App) syncLSPStates() {
	hosts := append([]string{""}, a.lspKnownHosts()...)
	go func() {
		type result struct {
			host string
			inv  lspInventory
			err  error
		}
		results := make([]result, len(hosts))
		for i, host := range hosts {
			ctx, cancel := context.WithTimeout(context.Background(), lspHostTimeout(host))
			var servers protocol.LSPServersResult
			err := a.lspRPC(ctx, host, protocol.MethodLSPServers, map[string]any{}, &servers)
			cancel()
			results[i] = result{host: host, inv: lspInventory{
				Servers:    servers.Servers,
				Languages:  servers.Languages,
				Workspaces: servers.Workspaces,
				Installs:   servers.Installs,
			}, err: err}
		}
		a.post(func() {
			for _, item := range results {
				if item.err != nil {
					continue
				}
				a.applyLSPInventory(item.host, item.inv)
			}
		})
	}()
}

// applyLSPInventory installs one host's catalog and reconciles mirrored
// workspaces and installs.
func (a *App) applyLSPInventory(host string, inv lspInventory) {
	if a.lspInv == nil {
		a.lspInv = map[string]lspInventory{}
	}
	a.lspInv[host] = inv
	a.applyLSPWorkspaces(host, inv.Workspaces)
	for _, install := range inv.Installs {
		a.lspStoreInstall(host, install)
	}
	// The inventory may have arrived after a missing banner: fill in hints and
	// prompt once now that the spec's install plan is known.
	for _, tab := range a.readerTabs {
		if tab == nil || !tab.lspMissing || a.lspInstallBusy {
			continue
		}
		if a.lspTabHost(tab) != host {
			continue
		}
		if tab == a.readerActive {
			a.maybePromptLSPInstall(tab, a.lspInstallSpecFor(tab))
		}
	}
}

// applyLSPWorkspaces reconciles the mirrored workspace table for one host
// with the daemon's authoritative list.
func (a *App) applyLSPWorkspaces(host string, infos []protocol.LSPWorkspaceInfo) {
	a.lspMu.Lock()
	defer a.lspMu.Unlock()
	if a.lspSpaces == nil {
		a.lspSpaces = map[string]*lspWorkspace{}
	}
	live := map[string]bool{}
	for _, info := range infos {
		key := lspWorkspaceKey(host, info.SpecID, info.Root)
		live[key] = true
		ws := a.lspSpaces[key]
		if ws == nil {
			ws = &lspWorkspace{key: key, host: host}
			a.lspSpaces[key] = ws
		}
		ws.host = host
		ws.workspace = info.Workspace
		ws.root = info.Root
		ws.specID = info.SpecID
		ws.specName = info.SpecName
		ws.state = info.State
		ws.server = info.ServerName
		ws.version = info.ServerVersion
		ws.syncKind = info.SyncKind
		if ws.spec == nil {
			ws.spec = &lsp.ServerSpec{ID: info.SpecID, Name: info.SpecName}
			if server := a.lspServerInfo(host, info.SpecID); server != nil {
				ws.spec.LanguageID = server.LanguageID
				ws.spec.Extensions = server.Extensions
			}
		}
		ws.inlay = info.SupportsInlayHints
		ws.resolve = info.SupportsResolve
	}
	for key, ws := range a.lspSpaces {
		if ws == nil {
			delete(a.lspSpaces, key)
			continue
		}
		if ws.host != host || strings.HasPrefix(key, lspRenderPrefix) {
			continue
		}
		if !live[key] {
			delete(a.lspSpaces, key)
		}
	}
}
