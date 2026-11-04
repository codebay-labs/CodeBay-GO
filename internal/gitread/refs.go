package gitread

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// Branch is one row of a branch table.
//
// Assembled rather than read: the metadata is one for-each-ref and the checkout
// comes from the worktree table — %(worktreepath) would raise the floor to git
// 2.31 for nothing.
type Branch struct {
	// Name is short: "feat/login" locally, "origin/feat/login" for a remote.
	Name string
	// Remote is true for a remote-tracking branch.
	Remote bool
	// Upstream is as git names it, "origin/main". The name rather than a flag,
	// because updating the branch goes through it.
	Upstream string
	// UpstreamGone reports that the upstream was deleted on the remote.
	UpstreamGone bool
	Ahead        int
	Behind       int
	// Subject is the commit this branch points at.
	Subject string
	// CommittedAt is nil when git printed no parseable date.
	CommittedAt *time.Time
	// CheckedOutAt is the worktree holding the branch, empty when none does. git
	// allows a branch in exactly one worktree, so this also answers "can I check
	// this out here".
	CheckedOutAt string
	// MergedIntoTarget is what makes deleting the branch safe.
	MergedIntoTarget bool
}

// BranchFormat is the for-each-ref format: six NUL-separated fields.
//
// NUL rather than a space, because the last field is a commit subject — free text
// that routinely contains spaces — and it is the one separator that cannot appear
// in any field: git forbids NUL in both ref names and commit messages. %x1f is not
// an option either: this is the ref-filter format language, which has %00 and no
// %xNN.
var BranchFormat = strings.Join([]string{
	"%(refname:short)",
	"%(refname)",
	"%(upstream:short)",
	"%(upstream:track)",
	"%(contents:subject)",
	"%(committerdate:iso-strict)",
}, "%00")

// ParseBranches parses the output of for-each-ref --format=BranchFormat over
// refs/heads and refs/remotes. worktrees supplies the checkout column and merged
// the safety column.
func ParseBranches(text string, worktrees []Worktree, merged []string) []Branch {
	mergedSet := make(map[string]bool, len(merged))
	for _, name := range merged {
		mergedSet[name] = true
	}
	checkedOut := make(map[string]string, len(worktrees))
	for _, worktree := range worktrees {
		if worktree.Branch != "" {
			checkedOut[worktree.Branch] = worktree.Path
		}
	}

	var branches []Branch
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\x00")
		if len(fields) < 6 {
			continue
		}
		name := strings.TrimSpace(fields[0])
		reference := fields[1]
		// origin/HEAD is a symbolic ref, not a branch anyone checks out.
		if name == "" || strings.HasSuffix(reference, "/HEAD") {
			continue
		}

		upstream := strings.TrimSpace(fields[2])
		track := ParseUpstreamTrack(fields[3])
		subject := strings.TrimSpace(fields[4])
		branches = append(branches, Branch{
			Name:             name,
			Remote:           strings.HasPrefix(reference, "refs/remotes/"),
			Upstream:         upstream,
			UpstreamGone:     track.Gone,
			Ahead:            track.Ahead,
			Behind:           track.Behind,
			Subject:          subject,
			CommittedAt:      parseDate(strings.TrimSpace(fields[5])),
			CheckedOutAt:     checkedOut[name],
			MergedIntoTarget: mergedSet[name],
		})
	}
	// Local branches first, then remotes, each alphabetical. git's own order is by
	// full refname, which interleaves refs/heads and refs/remotes into something no
	// one reads top-down.
	sort.Slice(branches, func(i, j int) bool {
		left, right := branches[i], branches[j]
		if left.Remote != right.Remote {
			return !left.Remote
		}
		return left.Name < right.Name
	})
	return branches
}

// UpstreamTrack is the parsed %(upstream:track) value.
type UpstreamTrack struct {
	Ahead  int
	Behind int
	Gone   bool
}

// ParseUpstreamTrack reads %(upstream:track), whose only shapes are the empty
// string, "[ahead N]", "[behind N]", "[ahead N, behind M]" and "[gone]". An
// unparsed shape degrades to "nothing to report" rather than to a wrong count.
func ParseUpstreamTrack(text string) UpstreamTrack {
	body := strings.TrimSpace(text)
	if !strings.HasPrefix(body, "[") || !strings.HasSuffix(body, "]") {
		return UpstreamTrack{}
	}
	inner := body[1 : len(body)-1]
	if inner == "" {
		return UpstreamTrack{}
	}
	if inner == "gone" {
		return UpstreamTrack{Gone: true}
	}

	var track UpstreamTrack
	for _, clause := range strings.Split(inner, ",") {
		parts := strings.Fields(clause)
		if len(parts) != 2 {
			continue
		}
		count, err := strconv.Atoi(parts[1])
		if err != nil {
			continue
		}
		switch parts[0] {
		case "ahead":
			track.Ahead = count
		case "behind":
			track.Behind = count
		}
	}
	return track
}

// ParseMerged parses git branch --merged <target> --format=%(refname:short).
func ParseMerged(text string) []string {
	var names []string
	for _, line := range strings.Split(text, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// parseDate reads an ISO-8601 strict git date, nil when it is not one.
func parseDate(text string) *time.Time {
	if text == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return nil
	}
	return &parsed
}
