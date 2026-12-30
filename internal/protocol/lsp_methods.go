package protocol

// LSP method names. The daemon owns language server processes, documents,
// diagnostics and the editor queries that used to run inside the app; these
// constants are the wire names for that surface.
const (
	// Workspace lifecycle.
	MethodLSPWorkspaceOpen    = "lsp.workspace.open"
	MethodLSPWorkspaceList    = "lsp.workspace.list"
	MethodLSPWorkspaceRestart = "lsp.workspace.restart"
	MethodLSPWorkspaceClose   = "lsp.workspace.close"
	MethodLSPShutdown         = "lsp.shutdown"

	// Document shadow state.
	MethodLSPDocumentOpen   = "lsp.document.open"
	MethodLSPDocumentChange = "lsp.document.change"
	MethodLSPDocumentSync   = "lsp.document.sync"
	MethodLSPDocumentClose  = "lsp.document.close"
	MethodLSPDocumentSave   = "lsp.document.save"

	// Diagnostics cache.
	MethodLSPDiagnosticsGet = "lsp.diagnostics.get"

	// Editor queries and edits.
	MethodLSPCompletion        = "lsp.completion"
	MethodLSPCompletionResolve = "lsp.completion.resolve"
	MethodLSPHover             = "lsp.hover"
	MethodLSPDefinition        = "lsp.definition"
	MethodLSPReferences        = "lsp.references"
	MethodLSPRename            = "lsp.rename"
	MethodLSPFormat            = "lsp.format"
	MethodLSPCodeAction        = "lsp.codeAction"
	MethodLSPInlayHints        = "lsp.inlayHints"
	MethodLSPSignatureHelp     = "lsp.signatureHelp"
	MethodLSPDocumentSymbols   = "lsp.documentSymbols"
	MethodLSPWorkspaceSymbols  = "lsp.workspaceSymbols"

	// Server inventory, status, installation and settings.
	MethodLSPServers       = "lsp.servers"
	MethodLSPStatus        = "lsp.status"
	MethodLSPInstall       = "lsp.install"
	MethodLSPInstallStatus = "lsp.install.status"
	MethodLSPReload        = "lsp.reload"
	MethodLSPConfigSet     = "lsp.config.set"
)
