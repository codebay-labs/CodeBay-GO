package gitlog

import (
	"strings"
	"time"
)

const (
	// fieldSeparator and recordSeparator are the bytes LogFormat prints between
	// fields and records.
	fieldSeparator  = "\x1f"
	recordSeparator = "\x1e"
	// commitFields is how many fields LogFormat prints before the body.
	commitFields = 11
)

// ParseLog parses LogFormat output. A record that does not split into enough
// fields is dropped, never guessed at; a final record without its terminator is
// what a read cut at LogLimit looks like, so it is dropped too rather than kept
// with half a body.
func ParseLog(text string) []Commit {
	records := strings.Split(text, recordSeparator)
	var commits []Commit
	for index, record := range records {
		// git ends each record with a newline, which lands at the start of the
		// next chunk after the split.
		record = strings.TrimLeft(record, "\n")
		if record == "" {
			continue
		}
		if index == len(records)-1 {
			continue
		}
		if commit, ok := parseCommit(record); ok {
			commits = append(commits, commit)
		}
	}
	return commits
}

// parseCommit splits one terminated record. It reports false for a record with
// too few fields or no hash: the caller counts it as dropped, and no panics come
// out of a read that met a truncated line.
func parseCommit(record string) (Commit, bool) {
	fields := strings.Split(record, fieldSeparator)
	if len(fields) < commitFields {
		return Commit{}, false
	}
	hash := strings.TrimSpace(fields[0])
	if hash == "" {
		return Commit{}, false
	}
	return Commit{
		Hash:           hash,
		Parents:        strings.Fields(fields[1]),
		AuthorName:     fields[2],
		AuthorEmail:    fields[3],
		AuthoredAt:     parseTime(fields[4]),
		CommitterName:  fields[5],
		CommitterEmail: fields[6],
		CommittedAt:    parseTime(fields[7]),
		Refs:           ParseRefs(fields[8]),
		Subject:        fields[9],
		// A body holding a unit separator would arrive as extra fields; joining
		// them back is the only way to keep it whole.
		Body: strings.TrimRight(strings.Join(fields[10:], fieldSeparator), "\n"),
	}, true
}

// parseTime reads an ISO-8601 strict date, the %aI and %cI form. A date we
// cannot read leaves the zero time: the commit is still worth keeping, unlike a
// record that never split.
func parseTime(text string) time.Time {
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(text))
	if err != nil {
		return time.Time{}
	}
	return parsed
}

// ParseRefs reads a %D decoration list. Decorations are comma separated;
// symbolic refs ("HEAD -> main", "origin/HEAD -> origin/main") reduce to the
// name they point at, and tag decorations lose their "tag: " prefix.
func ParseRefs(decoration string) []string {
	var refs []string
	for _, part := range strings.Split(decoration, ",") {
		ref := strings.TrimSpace(part)
		if arrow := strings.LastIndex(ref, " -> "); arrow >= 0 {
			ref = strings.TrimSpace(ref[arrow+len(" -> "):])
		}
		ref = strings.TrimPrefix(ref, "tag: ")
		if ref == "" {
			continue
		}
		refs = append(refs, ref)
	}
	return refs
}
