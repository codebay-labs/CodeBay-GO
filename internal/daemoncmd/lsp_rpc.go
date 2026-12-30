package daemoncmd

import (
	"errors"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/lspapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// errLSPConfigUnavailable is returned when the handler has no settings store
// to persist language server configuration into.
var errLSPConfigUnavailable = errors.New("settings store is unavailable")

// registerLSPRPCs wires the daemon-managed language server methods. The
// manager lives for the daemon's lifetime and is closed through the shutdown
// hook so no language server outlives the daemon.
//
// Permissions follow the daemon permission matrix:
//   - read queries and editor document synchronization are scoped reads
//     (workspace:read) and may be host-routed;
//   - process management (open/restart/close/shutdown, install, config and
//     reload) is local-only, because it starts processes and changes settings.
func (h *handler) registerLSPRPCs() {
	if h == nil || h.rpc == nil {
		return
	}
	manager := lspapi.New(lspapi.Options{
		ProjectRoots:   h.lspProjectRoots,
		SettingsValues: h.lspSettingsValues,
		SaveConfig:     h.lspSaveConfig,
		Broadcast:      h.broadcast,
	})
	service := lspapi.NewService(manager)
	h.onShutdown(manager.Close)

	readMeta := func() rpc.MethodMeta {
		return rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead).HostRouted()
	}
	editMeta := func() rpc.MethodMeta {
		return rpc.ScopedMeta(true, true, protocol.ScopeWorkspaceRead).HostRouted()
	}
	manageMeta := func(mutating, idempotent bool) rpc.MethodMeta {
		return rpc.LocalOnlyMeta(mutating, idempotent).HostRouted()
	}

	// Workspace and process management (local only).
	h.rpc.RegisterWithMeta(protocol.MethodLSPWorkspaceOpen, manageMeta(true, true), service.WorkspaceOpen)
	h.rpc.RegisterWithMeta(protocol.MethodLSPWorkspaceList, readMeta(), service.WorkspaceList)
	h.rpc.RegisterWithMeta(protocol.MethodLSPWorkspaceRestart, manageMeta(true, false), service.WorkspaceRestart)
	h.rpc.RegisterWithMeta(protocol.MethodLSPWorkspaceClose, manageMeta(true, true), service.WorkspaceClose)
	h.rpc.RegisterWithMeta(protocol.MethodLSPShutdown, manageMeta(true, true), service.Shutdown)
	h.rpc.RegisterWithMeta(protocol.MethodLSPInstall, manageMeta(true, false), service.Install)
	h.rpc.RegisterWithMeta(protocol.MethodLSPInstallStatus, manageMeta(false, true), service.InstallStatus)
	h.rpc.RegisterWithMeta(protocol.MethodLSPReload, manageMeta(true, true), service.Reload)
	h.rpc.RegisterWithMeta(protocol.MethodLSPConfigSet, manageMeta(true, true), service.ConfigSet)

	// Inventory and status (read-only).
	h.rpc.RegisterWithMeta(protocol.MethodLSPServers, readMeta(), service.Servers)
	h.rpc.RegisterWithMeta(protocol.MethodLSPStatus, readMeta(), service.Status)

	// Shadow document synchronization (editor writes to the shadow table).
	h.rpc.RegisterWithMeta(protocol.MethodLSPDocumentOpen, editMeta(), service.DocumentOpen)
	h.rpc.RegisterWithMeta(protocol.MethodLSPDocumentChange, editMeta(), service.DocumentChange)
	h.rpc.RegisterWithMeta(protocol.MethodLSPDocumentSync, editMeta(), service.DocumentSync)
	h.rpc.RegisterWithMeta(protocol.MethodLSPDocumentClose, editMeta(), service.DocumentClose)
	h.rpc.RegisterWithMeta(protocol.MethodLSPDocumentSave, editMeta(), service.DocumentSave)

	// Diagnostics replay and editor queries (read-only).
	h.rpc.RegisterWithMeta(protocol.MethodLSPDiagnosticsGet, readMeta(), service.DiagnosticsGet)
	h.rpc.RegisterWithMeta(protocol.MethodLSPCompletion, readMeta(), service.Completion)
	h.rpc.RegisterWithMeta(protocol.MethodLSPCompletionResolve, readMeta(), service.CompletionResolve)
	h.rpc.RegisterWithMeta(protocol.MethodLSPHover, readMeta(), service.Hover)
	h.rpc.RegisterWithMeta(protocol.MethodLSPDefinition, readMeta(), service.Definition)
	h.rpc.RegisterWithMeta(protocol.MethodLSPReferences, readMeta(), service.References)
	h.rpc.RegisterWithMeta(protocol.MethodLSPRename, readMeta(), service.Rename)
	h.rpc.RegisterWithMeta(protocol.MethodLSPFormat, readMeta(), service.Format)
	h.rpc.RegisterWithMeta(protocol.MethodLSPCodeAction, readMeta(), service.CodeAction)
	h.rpc.RegisterWithMeta(protocol.MethodLSPInlayHints, readMeta(), service.InlayHints)
	h.rpc.RegisterWithMeta(protocol.MethodLSPSignatureHelp, readMeta(), service.SignatureHelp)
	h.rpc.RegisterWithMeta(protocol.MethodLSPDocumentSymbols, readMeta(), service.DocumentSymbols)
	h.rpc.RegisterWithMeta(protocol.MethodLSPWorkspaceSymbols, readMeta(), service.WorkspaceSymbols)
}

// lspProjectRoots returns the local project directories language servers may
// be rooted in. Remote projects are owned by the daemon on their host, so they
// are excluded from local root validation.
func (h *handler) lspProjectRoots() []string {
	if h == nil || h.projectsStore == nil {
		return nil
	}
	list, err := h.projectsStore.Load()
	if err != nil {
		return nil
	}
	roots := make([]string, 0, len(list))
	for _, project := range list {
		if strings.TrimSpace(project.Remote) != "" || strings.TrimSpace(project.Path) == "" {
			continue
		}
		roots = append(roots, project.Path)
	}
	return roots
}

// lspSettingsValues reads the current settings tree for the LSP configuration.
func (h *handler) lspSettingsValues() map[string]any {
	if h == nil || h.settingsStore == nil {
		return nil
	}
	doc, err := h.settingsStore.Load()
	if err != nil {
		return nil
	}
	return doc.Values
}

// lspSaveConfig persists the custom servers and language overrides into the
// settings file's "lsp" subtree. The rest of the settings tree is preserved.
func (h *handler) lspSaveConfig(servers []protocol.LSPServerSetting, languages map[string]protocol.LSPLanguageSettings) error {
	if h == nil || h.settingsStore == nil {
		return errLSPConfigUnavailable
	}
	doc, err := h.settingsStore.Load()
	if err != nil {
		return err
	}
	serverRows := make([]any, 0, len(servers))
	for _, server := range servers {
		row := map[string]any{
			"id":         server.ID,
			"name":       server.Name,
			"command":    server.Command,
			"extensions": server.Extensions,
		}
		if len(server.Args) > 0 {
			row["args"] = server.Args
		}
		if server.LanguageID != "" {
			row["languageId"] = server.LanguageID
		}
		serverRows = append(serverRows, row)
	}
	languageRows := make(map[string]any, len(languages))
	for key, settings := range languages {
		row := map[string]any{}
		if settings.Server != "" {
			row["server"] = settings.Server
		}
		if settings.Command != "" {
			row["command"] = settings.Command
		}
		if len(settings.Args) > 0 {
			row["args"] = settings.Args
		}
		if len(settings.Env) > 0 {
			row["env"] = settings.Env
		}
		if settings.Formatter != "" {
			row["formatter"] = settings.Formatter
		}
		if settings.FormatCommand != "" {
			row["formatCommand"] = settings.FormatCommand
		}
		languageRows[key] = row
	}
	next := make(map[string]any, len(doc.Values)+1)
	for key, value := range doc.Values {
		next[key] = value
	}
	next["lsp"] = map[string]any{
		"servers":   serverRows,
		"languages": languageRows,
	}
	_, err = h.settingsStore.Replace(next)
	return err
}
