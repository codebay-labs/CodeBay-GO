package protocol

import (
	"strings"
	"time"
)

// Git repository DTOs shared by the daemon, the desktop app and remote hosts.
//
// Existing field names intentionally carry no json tags: the shipped daemon and
// app exchanged these structures in their Go field spelling (PascalCase) and
// cached payloads were persisted in that shape. Renaming or retagging a field
// would break those payloads, so new fields are added with snake_case tags and
// zero values that older peers can ignore.

// GitChangeKind is what happened to a file.
type GitChangeKind string

const (
	GitChangeModified    GitChangeKind = "modified"
	GitChangeAdded       GitChangeKind = "added"
	GitChangeDeleted     GitChangeKind = "deleted"
	GitChangeRenamed     GitChangeKind = "renamed"
	GitChangeCopied      GitChangeKind = "copied"
	GitChangeTypeChanged GitChangeKind = "typeChanged"
	GitChangeUnmerged    GitChangeKind = "unmerged"
	GitChangeUntracked   GitChangeKind = "untracked"
)

// GitArea is a property of a change, not a grouping of unique paths: one path
// can be staged and edited again. The order here is the order a list draws.
type GitArea int

const (
	GitAreaConflicted GitArea = iota
	GitAreaStaged
	GitAreaUnstaged
	GitAreaUntracked
)

// IsIndexSide reports whether the patch is the index's rather than the
// worktree's.
func (a GitArea) IsIndexSide() bool { return a == GitAreaStaged }

// GitFileChange is one row: a path in one area.
type GitFileChange struct {
	// Path is relative to the repository root, as git prints it.
	Path string
	// OriginalPath is set only for a rename or a copy.
	OriginalPath string
	Kind         GitChangeKind
	Area         GitArea
	// Added and Removed are nil when git did not say: a binary file, or an
	// untracked one too large to count.
	Added   *int
	Removed *int
	Binary  bool
}

// GitStatus is what a status --porcelain=v2 read said.
type GitStatus struct {
	// Branch is empty when HEAD is detached.
	Branch string
	// DetachedOID is the commit hash reported by branch.oid (empty on unborn HEAD).
	DetachedOID string
	// Upstream is the configured upstream ref (e.g. "origin/main"), empty if unset.
	Upstream string
	// Ahead and Behind are how far HEAD drifted from Upstream.
	Ahead  int
	Behind int
	// RepositoryRoot is git's answer, which differs when the project is a
	// subdirectory of a monorepo.
	RepositoryRoot string
	Changes        []GitFileChange
}

// GitNumstatEntry is one file's line counts as --numstat reports them.
type GitNumstatEntry struct {
	// Added and Removed are nil for a binary file, which prints "-" in both
	// columns.
	Added   *int
	Removed *int
	Binary  bool
}

// GitFilePatchOptions tunes a patch read. The zero value is what a plain patch
// read asks for.
type GitFilePatchOptions struct {
	// IgnoreWhitespace compares lines with all their whitespace removed, so a
	// re-indent is not a change.
	IgnoreWhitespace bool
	// ContextLines is how many unchanged lines each hunk keeps around a change.
	// Zero means git's default of three.
	ContextLines int
}

// The kinds of whole-repository operation git can leave half done. They are the
// names the UI shows, not git's own subcommands.
const (
	GitOperationMerge      = "merge"
	GitOperationRebase     = "rebase"
	GitOperationCherryPick = "cherry-pick"
	GitOperationRevert     = "revert"
)

// GitOperation is a multi-step command paused on a conflict.
type GitOperation struct {
	// Kind is one of the GitOperation constants, empty when nothing is in progress.
	Kind       string
	InProgress bool
	// Step and Total are the rebase's position, zero when the operation is not a
	// rebase or git did not say: a sequencer without an end is still a rebase.
	Step, Total int
}

// GitBranch is one local or remote-tracking branch plus its relation to the
// checkout and to the merge target.
type GitBranch struct {
	Name             string
	Remote           bool
	Upstream         string
	UpstreamGone     bool
	Ahead            int
	Behind           int
	Subject          string
	CommittedAt      *time.Time
	CheckedOutAt     string
	MergedIntoTarget bool
}

// GitUpstreamTrack is how far a branch drifted from its upstream.
type GitUpstreamTrack struct {
	Ahead  int
	Behind int
	Gone   bool
}

// GitRemote is one configured remote.
type GitRemote struct {
	Name string
	URL  string
}

// GitTag is one tag ref, lightweight or annotated.
type GitTag struct {
	Name      string
	Hash      string
	Message   string
	Annotated bool
}

// GitWorktree is one entry of git worktree list.
type GitWorktree struct {
	Path     string
	Head     string
	Branch   string
	Bare     bool
	Prunable bool
}

// GitBlameLine is one attributed line of a file.
type GitBlameLine struct {
	Line    int
	Hash    string
	Author  string
	Time    time.Time
	Summary string
}

// GitCommitFile is one file a commit touched, as its detail list draws it.
type GitCommitFile struct {
	// Path is relative to the repository root, as git prints it. For a rename or
	// a copy it is the destination.
	Path string
	// OriginalPath is set only for a rename or a copy.
	OriginalPath string
	Status       GitChangeKind
	// Added and Removed are nil when git did not count the file: a binary one, or
	// a shape this read does not count.
	Added   *int
	Removed *int
	Binary  bool
}

// GitConflictVersions is the three sides of one conflicted file: stage 1 is the
// common ancestor, stage 2 ours, stage 3 theirs. A side that has no entry — a
// file added on one branch and edited on the other, or deleted on one — is nil,
// which is a normal shape of a conflict rather than a failure.
type GitConflictVersions struct {
	Path string
	// Base, Ours and Theirs are the file's contents at that stage.
	Base, Ours, Theirs []byte
}

// GitDiscoveredRepo describes one Git checkout found under a project root or
// explicitly configured by the user.
type GitDiscoveredRepo struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

const (
	// DefaultRepoScanDepth is the default max directory depth used when
	// auto-discovering Git repositories inside a project folder.
	DefaultRepoScanDepth = 2
	// MinRepoScanDepth is the minimum allowed auto-discovery depth.
	MinRepoScanDepth = 1
	// MaxRepoScanDepth is the maximum allowed auto-discovery depth.
	MaxRepoScanDepth = 5
	// MaxDiscoveredRepos caps auto-discovered repositories per project root.
	MaxDiscoveredRepos = 64
)

// NormalizeRepoScanDepth clamps depth into [MinRepoScanDepth, MaxRepoScanDepth],
// falling back to DefaultRepoScanDepth when depth <= 0.
func NormalizeRepoScanDepth(depth int) int {
	if depth <= 0 {
		return DefaultRepoScanDepth
	}
	if depth < MinRepoScanDepth {
		return MinRepoScanDepth
	}
	if depth > MaxRepoScanDepth {
		return MaxRepoScanDepth
	}
	return depth
}

// ParseCustomRepos splits newline- or comma-separated repository paths,
// trimming whitespace and removing duplicates while preserving order.
func ParseCustomRepos(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ','
	})
	var out []string
	seen := map[string]bool{}
	for _, f := range fields {
		s := strings.TrimSpace(f)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
