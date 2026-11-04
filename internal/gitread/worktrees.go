package gitread

import "strings"

// Worktree is one entry of git worktree list --porcelain.
type Worktree struct {
	Path string
	// Head is empty for a bare entry.
	Head string
	// Branch is empty when the entry is detached or bare.
	Branch string
	Bare   bool
	// Prunable reports that git flagged the entry: its directory is gone.
	Prunable bool
}

// ParseWorktrees reads git worktree list --porcelain.
//
// Records are a run of "key [value]" lines ended by a blank one, and one entry's
// "worktree" line is the only thing that starts the next — so the parse is a small
// state machine rather than a line-per-field map.
func ParseWorktrees(text string) []Worktree {
	var (
		entries []Worktree
		current *Worktree
	)
	flush := func() {
		if current != nil && current.Path != "" {
			entries = append(entries, *current)
		}
		current = nil
	}

	for _, rawLine := range strings.Split(text, "\n") {
		if rawLine == "" {
			flush()
			continue
		}
		key, value, _ := strings.Cut(rawLine, " ")
		switch key {
		case "worktree":
			// The previous entry ends where the next one's path begins, whether or
			// not git printed the blank line between them.
			flush()
			current = &Worktree{Path: value}
		case "HEAD":
			if current != nil {
				current.Head = value
			}
		case "branch":
			if current != nil {
				current.Branch = strings.TrimPrefix(value, "refs/heads/")
			}
		case "bare":
			if current != nil {
				current.Bare = true
			}
		case "prunable":
			if current != nil {
				current.Prunable = true
			}
		}
	}
	flush()
	return entries
}
