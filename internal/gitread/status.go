package gitread

import (
	"strings"
)

// ChangeKind is what happened to a file.
type ChangeKind string

const (
	Modified    ChangeKind = "modified"
	Added       ChangeKind = "added"
	Deleted     ChangeKind = "deleted"
	Renamed     ChangeKind = "renamed"
	Copied      ChangeKind = "copied"
	TypeChanged ChangeKind = "typeChanged"
	Unmerged    ChangeKind = "unmerged"
	Untracked   ChangeKind = "untracked"
)

func kindOf(character byte) (ChangeKind, bool) {
	switch character {
	case 'M':
		return Modified, true
	case 'A':
		return Added, true
	case 'D':
		return Deleted, true
	case 'R':
		return Renamed, true
	case 'C':
		return Copied, true
	case 'T':
		return TypeChanged, true
	case 'U':
		return Unmerged, true
	case '?':
		return Untracked, true
	}
	return "", false
}

// Area is a property of the change, not a grouping of unique paths: one path can
// be staged and edited again. The order here is the order a list draws.
type Area int

const (
	Conflicted Area = iota
	Staged
	Unstaged
	UntrackedArea
)

// IsIndexSide reports whether the patch is the index's rather than the
// worktree's.
func (a Area) IsIndexSide() bool { return a == Staged }

// FileChange is one row: a path in one area.
type FileChange struct {
	// Path is relative to the repository root, as git prints it.
	Path string
	// OriginalPath is set only for a rename or a copy.
	OriginalPath string
	Kind         ChangeKind
	Area         Area
	// Added and Removed are nil when git did not say: a binary file, or an
	// untracked one too large to count.
	Added   *int
	Removed *int
	Binary  bool
}

// Status is what a status --porcelain=v2 read said.
type Status struct {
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
	Changes        []FileChange
}

// NumstatEntry is one file's line counts as --numstat reports them.
type NumstatEntry struct {
	// Added and Removed are nil for a binary file, which prints "-" in both
	// columns.
	Added   *int
	Removed *int
	Binary  bool
}

// ParseStatus parses git status --porcelain=v2 --branch -z.
//
// NUL-separated, and one record spans two chunks: a rename prints its destination
// first and its source in the chunk after. The path is the record's remainder
// rather than a field, because a path may contain spaces. Both status columns are
// read — X is the index against HEAD, Y the worktree against the index — so "MM"
// comes out as two changes, which is what it is.
func ParseStatus(text string) Status {
	var status Status
	records := strings.Split(text, "\x00")
	index := 0

	for index < len(records) {
		record := records[index]
		index++
		if record == "" {
			continue
		}

		switch record[0] {
		case '#':
			if oid, ok := headerValue(record, "# branch.oid"); ok && oid != "(initial)" {
				status.DetachedOID = oid
			} else if name, ok := headerValue(record, "# branch.head"); ok && name != "(detached)" {
				status.Branch = name
			} else if up, ok := headerValue(record, "# branch.upstream"); ok {
				status.Upstream = up
			} else if ab, ok := headerValue(record, "# branch.ab"); ok {
				ahead, behind := parseAheadBehind(ab)
				status.Ahead, status.Behind = ahead, behind
			}

		case '1':
			// 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path>
			head, path, ok := splitFields(record, 8)
			if !ok {
				continue
			}
			status.Changes = append(status.Changes, statusChanges(head[1], path, "")...)

		case '2':
			// 2 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <X><score> <path>\0<origPath>
			head, path, ok := splitFields(record, 9)
			if !ok {
				continue
			}
			// The source of the rename is the next record, and is not this record's
			// to consume when it is missing.
			original := ""
			if index < len(records) && records[index] != "" {
				original = records[index]
				index++
			}
			status.Changes = append(status.Changes, statusChanges(head[1], path, original)...)

		case 'u':
			// u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
			_, path, ok := splitFields(record, 10)
			if !ok {
				continue
			}
			status.Changes = append(status.Changes, FileChange{
				Path: path, Kind: Unmerged, Area: Conflicted,
			})

		case '?':
			// Untracked: counts unknown until the file is read.
			status.Changes = append(status.Changes, FileChange{
				Path: record[2:], Kind: Untracked, Area: UntrackedArea,
			})
		}
		// "!" is an ignored file, never asked for; anything else is a shape from a
		// newer git, and skipping it beats failing the read.
	}
	return status
}

// parseAheadBehind reads porcelain v2's "+<ahead> -<behind>" header value.
func parseAheadBehind(value string) (ahead, behind int) {
	fields := strings.Fields(value)
	if len(fields) < 2 {
		return 0, 0
	}
	if a, ok := parseInt(strings.TrimPrefix(fields[0], "+")); ok && a != nil {
		ahead = *a
	}
	if b, ok := parseInt(strings.TrimPrefix(fields[1], "-")); ok && b != nil {
		behind = *b
	}
	return ahead, behind
}

// statusChanges is the two changes one XY pair can describe.
//
// "." means unchanged on this side, so a plain modification appears once and a
// staged-then-edited file appears twice. "U" on either side is an unresolved merge
// and goes to the conflicted section rather than being drawn as a modification the
// user might think they made.
func statusChanges(xy, path, originalPath string) []FileChange {
	if len(xy) != 2 {
		return nil
	}
	var changes []FileChange

	if kind, ok := kindOf(xy[0]); ok {
		area := Staged
		if kind == Unmerged {
			area = Conflicted
		}
		changes = append(changes, FileChange{
			Path: path, OriginalPath: originalPath, Kind: kind, Area: area,
		})
	}
	if kind, ok := kindOf(xy[1]); ok {
		area := Unstaged
		if kind == Unmerged {
			area = Conflicted
		}
		// A path unmerged on both sides is one conflict, not two rows saying the same
		// thing.
		if !(area == Conflicted && len(changes) > 0 && changes[0].Area == Conflicted) {
			changes = append(changes, FileChange{
				Path: path, OriginalPath: originalPath, Kind: kind, Area: area,
			})
		}
	}
	return changes
}

// splitFields splits a record at the field before its path. count includes the
// record's own marker, so "1" records pass 8 and "u" records pass 10; the path is
// everything left over, spaces and all.
func splitFields(record string, count int) (head []string, path string, ok bool) {
	cursor := 0
	for range count {
		space := strings.IndexByte(record[cursor:], ' ')
		if space < 0 {
			return nil, "", false
		}
		head = append(head, record[cursor:cursor+space])
		cursor += space + 1
	}
	if cursor >= len(record) {
		return nil, "", false
	}
	return head, record[cursor:], true
}

// headerValue reads "# key value", reporting false for another key.
func headerValue(record, key string) (string, bool) {
	if !strings.HasPrefix(record, key+" ") {
		return "", false
	}
	value := strings.TrimSpace(record[len(key)+1:])
	return value, value != ""
}

// ParseNumstat parses git diff --numstat -z.
//
// Ordinary records are "<added>\t<removed>\t<path>". A rename is three
// NUL-terminated pieces instead — counts, source, destination — and the
// destination is the one to key by, that being the path the status listing uses.
// "-" in both count columns means binary, not a count of zero.
func ParseNumstat(text string) map[string]NumstatEntry {
	table := make(map[string]NumstatEntry)
	chunks := strings.Split(text, "\x00")
	index := 0

	for index < len(chunks) {
		chunk := chunks[index]
		index++
		if chunk == "" {
			continue
		}
		// Split into at most three: a path may contain tabs, and the third piece
		// must keep them.
		fields := strings.SplitN(chunk, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		added, addedOK := parseInt(fields[0])
		removed, removedOK := parseInt(fields[1])
		path := fields[2]
		if path == "" {
			// The rename shape: two more chunks, source then destination.
			if index+1 >= len(chunks) {
				break
			}
			path = chunks[index+1]
			index += 2
		}
		if path == "" {
			continue
		}
		table[path] = NumstatEntry{
			Added: added, Removed: removed, Binary: !addedOK && !removedOK,
		}
	}
	return table
}

func parseInt(text string) (*int, bool) {
	if text == "-" || text == "" {
		return nil, false
	}
	value := 0
	for index := 0; index < len(text); index++ {
		digit := text[index]
		if digit < '0' || digit > '9' {
			return nil, false
		}
		value = value*10 + int(digit-'0')
	}
	return &value, true
}
