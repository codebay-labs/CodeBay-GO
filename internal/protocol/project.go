package protocol

import "time"

// Project mirrors CodeBayCore.Project's JSON. Bookmark data stays opaque: it is
// a macOS security-scoped bookmark the Go side must preserve, not interpret.
type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	// Remote is the SSH destination whose daemon owns this project's files,
	// git, terminals and agents; empty means the local machine.
	Remote       string     `json:"remote,omitempty"`
	BookmarkData []byte     `json:"bookmarkData,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastOpenedAt *time.Time `json:"lastOpenedAt,omitempty"`
	GroupPath    *string    `json:"groupPath,omitempty"`
	// LocalMirror is the Mac folder mounted at this remote project's server
	// path; Shared says whether the mount is wanted. The folder survives
	// switching sharing off, so turning it back on restores the choice.
	LocalMirror string `json:"localMirror,omitempty"`
	Shared      bool   `json:"shared,omitempty"`
	// GitRepos holds optional user-specified Git repository paths (relative to
	// Path or absolute). When non-empty, Git discovery uses these instead of
	// scanning subdirectories.
	GitRepos []string `json:"gitRepos,omitempty"`
}
