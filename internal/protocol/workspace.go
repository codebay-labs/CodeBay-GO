package protocol

// WorkspaceMode identifies a saved desktop workspace, independently of storage.
type WorkspaceMode int

const (
	// WorkspaceAgent is the session-first workspace: project sidebar, terminal, dock.
	WorkspaceAgent WorkspaceMode = iota
	// WorkspaceCode is the editor workspace: files, diff, dock.
	WorkspaceCode
	// WorkspaceGit is the change workspace: changes, commit, log, details.
	WorkspaceGit
	// WorkspaceChannels is the project-scoped multi-agent group chat workspace.
	WorkspaceChannels
	WorkspaceProjects
)

// Valid reports whether this build recognizes the mode.
func (m WorkspaceMode) Valid() bool { return m >= WorkspaceAgent && m <= WorkspaceProjects }
