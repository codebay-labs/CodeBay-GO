package daemoncmd

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// lspMethodSpec is the declared metadata every lsp.* method must carry. The
// table is intentionally explicit so a permission regression in either
// direction (scoped -> local-only, or read -> mutating) fails the test.
type lspMethodSpec struct {
	localOnly  bool
	mutating   bool
	idempotent bool
}

var lspMethodSpecs = map[string]lspMethodSpec{
	// Process and configuration management: local-only because these start
	// child processes or rewrite settings.json.
	protocol.MethodLSPWorkspaceOpen:    {localOnly: true, mutating: true, idempotent: true},
	protocol.MethodLSPWorkspaceRestart: {localOnly: true, mutating: true, idempotent: false},
	protocol.MethodLSPWorkspaceClose:   {localOnly: true, mutating: true, idempotent: true},
	protocol.MethodLSPShutdown:         {localOnly: true, mutating: true, idempotent: true},
	protocol.MethodLSPInstall:          {localOnly: true, mutating: true, idempotent: false},
	protocol.MethodLSPInstallStatus:    {localOnly: true, mutating: false, idempotent: true},
	protocol.MethodLSPReload:           {localOnly: true, mutating: true, idempotent: true},
	protocol.MethodLSPConfigSet:        {localOnly: true, mutating: true, idempotent: true},
	// External formatter commands run as child processes and are only
	// reachable through local-only desktop helpers.
	protocol.MethodLSPFormatCommand: {localOnly: true, mutating: true, idempotent: false},

	// Read-only inventory and editor queries: scoped workspace:read.
	protocol.MethodLSPWorkspaceList:     {mutating: false, idempotent: true},
	protocol.MethodLSPServers:           {mutating: false, idempotent: true},
	protocol.MethodLSPStatus:            {mutating: false, idempotent: true},
	protocol.MethodLSPDiagnosticsGet:    {mutating: false, idempotent: true},
	protocol.MethodLSPCompletion:        {mutating: false, idempotent: true},
	protocol.MethodLSPCompletionResolve: {mutating: false, idempotent: true},
	protocol.MethodLSPHover:             {mutating: false, idempotent: true},
	protocol.MethodLSPDefinition:        {mutating: false, idempotent: true},
	protocol.MethodLSPReferences:        {mutating: false, idempotent: true},
	protocol.MethodLSPRename:            {mutating: false, idempotent: true},
	protocol.MethodLSPFormat:            {mutating: false, idempotent: true},
	protocol.MethodLSPCodeAction:        {mutating: false, idempotent: true},
	protocol.MethodLSPInlayHints:        {mutating: false, idempotent: true},
	protocol.MethodLSPSignatureHelp:     {mutating: false, idempotent: true},
	protocol.MethodLSPDocumentSymbols:   {mutating: false, idempotent: true},
	protocol.MethodLSPWorkspaceSymbols:  {mutating: false, idempotent: true},

	// Shadow document synchronization: the editor's scoped write path.
	protocol.MethodLSPDocumentOpen:   {mutating: true, idempotent: true},
	protocol.MethodLSPDocumentChange: {mutating: true, idempotent: true},
	protocol.MethodLSPDocumentSync:   {mutating: true, idempotent: true},
	protocol.MethodLSPDocumentClose:  {mutating: true, idempotent: true},
	protocol.MethodLSPDocumentSave:   {mutating: true, idempotent: true},
}

func lspMethods() []string {
	out := make([]string, 0, len(lspMethodSpecs))
	for method := range lspMethodSpecs {
		out = append(out, method)
	}
	return out
}

// TestLSPMethodMetadata guards the permission table: every lsp.* method is
// registered with explicit metadata, reads are scoped workspace:read, process
// management is local-only, and none of them is public or mixes local-only with
// scopes.
func TestLSPMethodMetadata(t *testing.T) {
	h := newMetaTestHandler(t)
	if h.metaErr != nil {
		t.Fatalf("ValidateAllMeta failed: %v", h.metaErr)
	}

	registered := 0
	for _, method := range h.rpc.Methods() {
		if !strings.HasPrefix(method, "lsp.") {
			continue
		}
		registered++
		if _, ok := lspMethodSpecs[method]; !ok {
			t.Fatalf("unexpected lsp method registered: %s", method)
		}
	}
	if registered != len(lspMethodSpecs) {
		t.Fatalf("registered lsp methods = %d, want %d", registered, len(lspMethodSpecs))
	}

	for _, method := range lspMethods() {
		want := lspMethodSpecs[method]
		meta, ok := h.rpc.MethodMeta(method)
		if !ok {
			t.Fatalf("%s is not registered", method)
		}
		if !meta.Declared {
			t.Fatalf("%s has no declared metadata", method)
		}
		if meta.Public {
			t.Fatalf("%s must not be public", method)
		}
		if meta.LocalOnly != want.localOnly {
			t.Fatalf("%s LocalOnly = %v, want %v", method, meta.LocalOnly, want.localOnly)
		}
		if meta.Mutating != want.mutating {
			t.Fatalf("%s Mutating = %v, want %v", method, meta.Mutating, want.mutating)
		}
		if meta.Idempotent != want.idempotent {
			t.Fatalf("%s Idempotent = %v, want %v", method, meta.Idempotent, want.idempotent)
		}
		if !meta.HostRoutable {
			t.Fatalf("%s must be host-routable", method)
		}
		if want.localOnly {
			if len(meta.RequiredScopes) != 0 || len(meta.AnyOfScopes) != 0 {
				t.Fatalf("%s mixes local-only with scopes: %+v", method, meta)
			}
			continue
		}
		if len(meta.AnyOfScopes) != 0 {
			t.Fatalf("%s has unexpected AnyOfScopes: %v", method, meta.AnyOfScopes)
		}
		if len(meta.RequiredScopes) != 1 || meta.RequiredScopes[0] != protocol.ScopeWorkspaceRead {
			t.Fatalf("%s RequiredScopes = %v, want [%s]", method, meta.RequiredScopes, protocol.ScopeWorkspaceRead)
		}
	}
}

// TestLSPShutdownHookClosesManager verifies the minimal handler path: LSP
// registration validates on its own and the manager it owns is closed by the
// daemon shutdown hook, after which management calls report a closed service.
func TestLSPShutdownHookClosesManager(t *testing.T) {
	h := &handler{rpc: rpc.NewRegistry(), instanceID: protocol.NewInstanceID()}
	h.registerLSPRPCs()

	if err := h.rpc.ValidateAllMeta(); err != nil {
		t.Fatalf("ValidateAllMeta failed: %v", err)
	}
	if len(h.shutdownHooks) == 0 {
		t.Fatal("registerLSPRPCs did not register a shutdown hook")
	}

	// Before shutdown the service is live.
	res := callHandlerRPC(t, h, localRPCContext(), rawTestRPC(t, protocol.MethodLSPWorkspaceList, map[string]any{}))
	if res.Error != nil {
		t.Fatalf("lsp.workspace.list before shutdown: %+v", res.Error)
	}

	h.runShutdownHooks()

	res = callHandlerRPC(t, h, localRPCContext(), rawTestRPC(t, protocol.MethodLSPReload, map[string]any{}))
	pe := wantProtocolError(t, res, protocol.CodeNotFound)
	if !strings.Contains(pe.Message, "closed") {
		t.Fatalf("reload after shutdown = %v, want closed error", pe)
	}

	// Running the hooks again must be a no-op (no double close panic).
	h.runShutdownHooks()
}

// TestLSPAuthorizationAndScopes checks the RPC boundary for local IPC and
// paired devices: local callers may manage servers, paired devices may only
// use the workspace:read surface and never start processes or change settings.
func TestLSPAuthorizationAndScopes(t *testing.T) {
	h := newMetaTestHandler(t)
	local := localRPCContext()

	// Local IPC can read inventory and status.
	var servers protocol.LSPServersResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPServers, map[string]any{}, &servers)
	if len(servers.Servers) == 0 {
		t.Fatal("lsp.servers returned no builtin servers")
	}
	foundGopls := false
	for _, server := range servers.Servers {
		if server.ID == "gopls" {
			foundGopls = true
		}
	}
	if !foundGopls || len(servers.Languages) == 0 {
		t.Fatalf("lsp.servers inventory missing gopls/languages: %+v", servers)
	}
	var status protocol.LSPStatusResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPStatus, map[string]any{}, &status)
	var installs protocol.LSPInstallStatusResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPInstallStatus, map[string]any{}, &installs)

	// Local management calls reach the handler and fail policy checks rather
	// than authorization: an unregistered directory is rejected.
	unregistered := t.TempDir()
	res := callTestRPC(t, h, local, protocol.MethodLSPWorkspaceOpen, protocol.LSPWorkspaceOpenParams{
		Workspace: unregistered, Path: filepath.Join(unregistered, "a.go"), SpecID: "gopls",
	})
	pe := wantProtocolError(t, res, protocol.CodeInvalidParams)
	if !strings.Contains(pe.Message, "registered project") {
		t.Fatalf("unregistered workspace error = %v", pe)
	}
	if got := len(h.shutdownHooks); got == 0 {
		t.Fatal("expected shutdown hooks on the daemon handler")
	}

	// Paired devices with the default mobile scopes hold workspace:read.
	deviceID, scopes := setupPairedHandler(t, h)
	paired := pairedRPCContext(deviceID, 1, scopes...)
	if !containsScope(scopes, protocol.ScopeWorkspaceRead) {
		t.Fatalf("default mobile scopes missing %s: %v", protocol.ScopeWorkspaceRead, scopes)
	}
	mustCallTestRPC(t, h, paired, protocol.MethodLSPServers, map[string]any{}, &servers)
	var list protocol.LSPWorkspaceListResult
	mustCallTestRPC(t, h, paired, protocol.MethodLSPWorkspaceList, map[string]any{}, &list)
	var snapshot protocol.LSPDiagnosticsSnapshot
	mustCallTestRPC(t, h, paired, protocol.MethodLSPDiagnosticsGet, protocol.LSPDiagnosticsGetParams{
		Workspace: unregistered, Path: filepath.Join(unregistered, "a.go"), SpecID: "gopls",
	}, &snapshot)
	if len(snapshot.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics for unknown workspace: %+v", snapshot)
	}

	// Scoped document writes pass authorization and are then subject to the
	// same workspace root validation as local calls.
	res = callTestRPC(t, h, paired, protocol.MethodLSPDocumentOpen, protocol.LSPDocumentOpenParams{
		Workspace: unregistered, Path: filepath.Join(unregistered, "a.go"), SpecID: "gopls",
		Version: 1, Text: "package main\n",
	})
	pe = wantProtocolError(t, res, protocol.CodeInvalidParams)
	if !strings.Contains(pe.Message, "registered project") {
		t.Fatalf("paired document.open error = %v", pe)
	}

	// Every management method is local-only for a paired caller.
	for _, method := range []string{
		protocol.MethodLSPWorkspaceOpen,
		protocol.MethodLSPWorkspaceRestart,
		protocol.MethodLSPWorkspaceClose,
		protocol.MethodLSPShutdown,
		protocol.MethodLSPInstall,
		protocol.MethodLSPInstallStatus,
		protocol.MethodLSPReload,
		protocol.MethodLSPConfigSet,
	} {
		params := map[string]any{}
		if method == protocol.MethodLSPInstall {
			params["spec_id"] = "gopls"
		}
		if method == protocol.MethodLSPWorkspaceOpen {
			params = map[string]any{"workspace": unregistered, "path": filepath.Join(unregistered, "a.go"), "spec_id": "gopls"}
		}
		if method == protocol.MethodLSPConfigSet {
			params = map[string]any{"servers": []any{}, "languages": map[string]any{}}
		}
		res := callTestRPC(t, h, paired, method, params)
		wantProtocolError(t, res, protocol.CodeLocalOnly)
	}

	// Revoking workspace:read from the device forbids the scoped surface even
	// if the caller still claims the scope.
	updated, err := h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeChatRead})
	if err != nil {
		t.Fatalf("revoke workspace:read: %v", err)
	}
	revoked := pairedRPCContext(deviceID, updated.ScopeRev, protocol.ScopeChatRead, protocol.ScopeWorkspaceRead)
	res = callTestRPC(t, h, revoked, protocol.MethodLSPServers, map[string]any{})
	pe = wantProtocolError(t, res, protocol.CodeForbiddenScope)
	if !strings.Contains(pe.Message, protocol.ScopeWorkspaceRead) {
		t.Fatalf("forbidden_scope message = %q, want mention of workspace:read", pe.Message)
	}
	// A stale revision is rejected before scope checks.
	stale := pairedRPCContext(deviceID, 1, scopes...)
	res = callTestRPC(t, h, stale, protocol.MethodLSPServers, map[string]any{})
	wantProtocolError(t, res, protocol.CodeForbiddenScope)
}

func containsScope(scopes []string, want string) bool {
	for _, scope := range scopes {
		if scope == want {
			return true
		}
	}
	return false
}

// TestLSPHostRouting verifies the daemon's host routing middleware covers the
// lsp.* surface: requests carrying an unknown host fail with host_unavailable
// before any local handler runs, malformed host names are rejected, and an
// empty host stays local.
func TestLSPHostRouting(t *testing.T) {
	h := newMetaTestHandler(t)
	local := localRPCContext()

	// Empty host routes locally.
	var list protocol.LSPWorkspaceListResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPWorkspaceList, map[string]any{"host": ""}, &list)

	// Unknown host on a scoped method.
	res := callTestRPC(t, h, local, protocol.MethodLSPWorkspaceList, map[string]any{"host": "devbox-unknown"})
	pe := wantProtocolError(t, res, protocol.CodeHostUnavailable)
	if reason, _ := lspErrorReason(pe); reason != "not_configured" {
		t.Fatalf("unknown host reason = %q, want not_configured", reason)
	}

	// Unknown host on a local-only management method: authorization passes for
	// local IPC, then routing reports the host as unavailable. The config must
	// not be applied locally.
	res = callTestRPC(t, h, local, protocol.MethodLSPConfigSet, protocol.LSPConfigSetParams{
		Host:      "devbox-unknown",
		Servers:   []protocol.LSPServerSetting{{ID: "custom-z", Command: "zed-lsp", Extensions: []string{".zed"}}},
		Languages: map[string]protocol.LSPLanguageSettings{},
	})
	wantProtocolError(t, res, protocol.CodeHostUnavailable)
	doc, err := h.settingsStore.Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if tree, ok := doc.Values["lsp"].(map[string]any); ok {
		if rows, _ := tree["servers"].([]any); len(rows) != 0 {
			t.Fatalf("host-routed config.set persisted locally: %+v", tree)
		}
	}

	// Invalid host names are rejected by the router.
	res = callTestRPC(t, h, local, protocol.MethodLSPWorkspaceOpen, map[string]any{
		"host": "bad host!", "workspace": t.TempDir(), "path": "/tmp/a.go", "spec_id": "gopls",
	})
	wantProtocolError(t, res, protocol.CodeInvalidParams)
}

func lspErrorReason(pe *protocol.Error) (string, bool) {
	if pe == nil {
		return "", false
	}
	data, ok := pe.Data.(map[string]any)
	if !ok {
		return "", false
	}
	reason, ok := data["reason"].(string)
	return reason, ok
}

// TestLSPConfigSetPersistsAndReloads exercises the local-only configuration
// path end to end: settings are persisted under the "lsp" subtree without
// touching the rest of the document, the inventory reflects the change,
// invalid configuration is rejected, and reload succeeds.
func TestLSPConfigSetPersistsAndReloads(t *testing.T) {
	h := newMetaTestHandler(t)
	t.Cleanup(func() {
		lsp.SetCustom(nil)
		lsp.SetLanguages(nil)
	})
	local := localRPCContext()

	// Seed an unrelated setting to prove config.set preserves it.
	if _, err := h.settingsStore.Patch(map[string]any{"editor": map[string]any{"tabSize": 7}}); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	var before protocol.LSPServersResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPServers, map[string]any{}, &before)
	for _, server := range before.Servers {
		if server.ID == "custom-z" {
			t.Fatalf("custom server present before config.set: %+v", server)
		}
	}

	params := protocol.LSPConfigSetParams{
		Servers: []protocol.LSPServerSetting{{
			ID:         "custom-z",
			Name:       "Zed LSP",
			Command:    "zed-lsp",
			Args:       []string{"--stdio"},
			Extensions: []string{".zed"},
			LanguageID: "zed",
		}},
		Languages: map[string]protocol.LSPLanguageSettings{
			"go": {Server: "gopls", Formatter: "command", FormatCommand: "gofmt"},
		},
	}
	var after protocol.LSPServersResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPConfigSet, params, &after)

	var custom *protocol.LSPServerInfo
	for i := range after.Servers {
		if after.Servers[i].ID == "custom-z" {
			custom = &after.Servers[i]
		}
	}
	if custom == nil || !custom.Custom || custom.Command != "zed-lsp" || custom.Name != "Zed LSP" ||
		custom.LanguageID != "zed" || len(custom.Extensions) != 1 || custom.Extensions[0] != ".zed" {
		t.Fatalf("custom server not reflected in inventory: %+v", custom)
	}
	foundLanguage := false
	for _, language := range after.Languages {
		if language.Key == "go" {
			foundLanguage = true
			if language.Settings.Formatter != "command" || language.Settings.FormatCommand != "gofmt" {
				t.Fatalf("go language settings = %+v", language.Settings)
			}
		}
	}
	if !foundLanguage {
		t.Fatalf("go language settings missing from inventory: %+v", after.Languages)
	}

	// Settings on disk contain the lsp subtree and keep unrelated settings.
	doc, err := h.settingsStore.Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	editor, _ := doc.Values["editor"].(map[string]any)
	if got := fmt.Sprint(editor["tabSize"]); got != "7" {
		t.Fatalf("editor.tabSize after config.set = %v, want 7 (settings outside lsp must be preserved)", editor["tabSize"])
	}
	lspTree, ok := doc.Values["lsp"].(map[string]any)
	if !ok {
		t.Fatalf("settings missing lsp subtree: %+v", doc.Values)
	}
	rows, _ := lspTree["servers"].([]any)
	if len(rows) != 1 {
		t.Fatalf("persisted lsp.servers = %+v", lspTree["servers"])
	}
	row, _ := rows[0].(map[string]any)
	if row["id"] != "custom-z" || row["command"] != "zed-lsp" || row["languageId"] != "zed" {
		t.Fatalf("persisted custom server row = %+v", row)
	}
	extensions, _ := row["extensions"].([]any)
	if len(extensions) != 1 || extensions[0] != ".zed" {
		t.Fatalf("persisted custom server extensions = %+v", row["extensions"])
	}
	languages, _ := lspTree["languages"].(map[string]any)
	goSettings, _ := languages["go"].(map[string]any)
	if goSettings["formatter"] != "command" || goSettings["formatCommand"] != "gofmt" {
		t.Fatalf("persisted go language settings = %+v", languages)
	}

	// Invalid configuration is rejected without touching settings.
	res := callTestRPC(t, h, local, protocol.MethodLSPConfigSet, protocol.LSPConfigSetParams{
		Servers:   []protocol.LSPServerSetting{{ID: "broken", Extensions: []string{".bad"}}},
		Languages: map[string]protocol.LSPLanguageSettings{},
	})
	wantProtocolError(t, res, protocol.CodeInvalidParams)
	res = callTestRPC(t, h, local, protocol.MethodLSPConfigSet, protocol.LSPConfigSetParams{
		Servers:   []protocol.LSPServerSetting{},
		Languages: map[string]protocol.LSPLanguageSettings{"go": {Server: "not a valid server"}},
	})
	wantProtocolError(t, res, protocol.CodeInvalidParams)
	doc, err = h.settingsStore.Load()
	if err != nil {
		t.Fatalf("load settings after invalid config: %v", err)
	}
	lspTree, _ = doc.Values["lsp"].(map[string]any)
	rows, _ = lspTree["servers"].([]any)
	if len(rows) != 1 {
		t.Fatalf("invalid config changed persisted servers: %+v", lspTree)
	}

	// Reload succeeds and returns a concrete (non-nil) workspace slice.
	var reloaded protocol.LSPReloadResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPReload, map[string]any{}, &reloaded)
	if reloaded.Workspaces == nil {
		t.Fatal("lsp.reload returned nil workspaces; want an empty JSON array")
	}

	// Install errors are mapped safely: unknown spec -> not_found, and a spec
	// without an install plan -> invalid_params. Neither starts a process or
	// touches the network.
	res = callTestRPC(t, h, local, protocol.MethodLSPInstall, protocol.LSPInstallParams{SpecID: "does-not-exist"})
	wantProtocolError(t, res, protocol.CodeNotFound)
	res = callTestRPC(t, h, local, protocol.MethodLSPInstall, protocol.LSPInstallParams{SpecID: "custom-z"})
	pe := wantProtocolError(t, res, protocol.CodeInvalidParams)
	if reason, _ := lspErrorReason(pe); reason != "no_installer" {
		t.Fatalf("install without plan reason = %q, want no_installer", reason)
	}
}

// TestLSPWorkspaceRootSecurity verifies the daemon only starts language
// servers for registered local project roots, and that a registered project
// with an uninstalled custom server fails cleanly with server_missing (no
// arbitrary command execution path exists through RPC).
func TestLSPWorkspaceRootSecurity(t *testing.T) {
	h := newMetaTestHandler(t)
	t.Cleanup(func() {
		lsp.SetCustom(nil)
		lsp.SetLanguages(nil)
	})
	local := localRPCContext()

	projectDir := t.TempDir()
	if err := h.projectsStore.Add(projects.Project{
		ID:        "proj-lsp",
		Name:      "backend/api",
		Path:      projectDir,
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("register project: %v", err)
	}

	// Configure a custom server whose command does not exist. The command is
	// fixed in settings, never supplied by the caller at launch time.
	var servers protocol.LSPServersResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPConfigSet, protocol.LSPConfigSetParams{
		Servers: []protocol.LSPServerSetting{{
			ID:         "missing-lsp",
			Name:       "Missing LSP",
			Command:    "codebay-missing-lsp-binary-xyz",
			Extensions: []string{".go"},
			LanguageID: "go",
		}},
		Languages: map[string]protocol.LSPLanguageSettings{},
	}, &servers)

	// Registered root is accepted and the missing executable is reported as a
	// missing server, not as an internal error or a spawned process.
	res := callTestRPC(t, h, local, protocol.MethodLSPWorkspaceOpen, protocol.LSPWorkspaceOpenParams{
		Workspace: projectDir,
		Path:      filepath.Join(projectDir, "a.go"),
		SpecID:    "missing-lsp",
	})
	pe := wantProtocolError(t, res, protocol.CodeNotFound)
	if reason, _ := lspErrorReason(pe); reason != "server_missing" {
		t.Fatalf("missing server reason = %q, want server_missing (%v)", reason, pe)
	}
	data, _ := pe.Data.(map[string]any)
	if data["spec_id"] != "missing-lsp" {
		t.Fatalf("missing server data = %+v", data)
	}

	// The same workspace with an unknown spec id is rejected as not_found.
	res = callTestRPC(t, h, local, protocol.MethodLSPWorkspaceOpen, protocol.LSPWorkspaceOpenParams{
		Workspace: projectDir,
		Path:      filepath.Join(projectDir, "a.go"),
		SpecID:    "ghost-server",
	})
	pe = wantProtocolError(t, res, protocol.CodeNotFound)
	if reason, _ := lspErrorReason(pe); reason != "unknown_server" {
		t.Fatalf("unknown server reason = %q, want unknown_server (%v)", reason, pe)
	}

	// Paths outside the registered workspace are rejected before any spec work.
	res = callTestRPC(t, h, local, protocol.MethodLSPWorkspaceOpen, protocol.LSPWorkspaceOpenParams{
		Workspace: projectDir,
		Path:      filepath.Join(t.TempDir(), "outside.go"),
		SpecID:    "missing-lsp",
	})
	wantProtocolError(t, res, protocol.CodeInvalidParams)

	// A remote-only project is not a valid local workspace root.
	remoteDir := t.TempDir()
	if err := h.projectsStore.Add(projects.Project{
		ID:        "proj-remote",
		Name:      "remote/api",
		Path:      remoteDir,
		Remote:    "devbox",
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("register remote project: %v", err)
	}
	res = callTestRPC(t, h, local, protocol.MethodLSPWorkspaceOpen, protocol.LSPWorkspaceOpenParams{
		Workspace: remoteDir,
		Path:      filepath.Join(remoteDir, "a.go"),
		SpecID:    "missing-lsp",
	})
	wantProtocolError(t, res, protocol.CodeInvalidParams)

	// A foreign host is never served locally: host routing reports it as
	// unavailable instead of running a local status probe.
	res = callTestRPC(t, h, local, protocol.MethodLSPStatus, protocol.LSPStatusParams{Host: "ghostbox"})
	wantProtocolError(t, res, protocol.CodeHostUnavailable)
}

// TestLSPWorkspaceListEmpty daemon smoke test: a fresh daemon reports an empty
// workspace list and no install attempts, and workspace close/restart on an
// empty table are well-defined.
func TestLSPWorkspaceListEmpty(t *testing.T) {
	h := newMetaTestHandler(t)
	local := localRPCContext()

	var list protocol.LSPWorkspaceListResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPWorkspaceList, map[string]any{}, &list)
	if len(list.Workspaces) != 0 {
		t.Fatalf("fresh daemon workspaces = %+v", list.Workspaces)
	}
	var installs protocol.LSPInstallStatusResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPInstallStatus, map[string]any{}, &installs)
	if len(installs.Installs) != 0 {
		t.Fatalf("fresh daemon installs = %+v", installs.Installs)
	}

	// Closing a filter that matches nothing reports zero closed workspaces.
	var closed protocol.LSPWorkspaceCloseResult
	mustCallTestRPC(t, h, local, protocol.MethodLSPWorkspaceClose, protocol.LSPWorkspaceFilter{SpecID: "gopls"}, &closed)
	if closed.Closed != 0 {
		t.Fatalf("closed = %d, want 0", closed.Closed)
	}
}
