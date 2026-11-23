package gitlog

import (
	"strings"
	"testing"
	"time"
)

const testHash = "0123456789abcdef0123456789abcdef01234567"

// recordFormat joins fields the way LogFormat prints them: unit separators, a
// record separator and the newline git adds after each record.
func recordFormat(fields ...string) string {
	return strings.Join(fields, "\x1f") + "\x1e\n"
}

func validFields() []string {
	return []string{
		testHash,
		"1111111111111111111111111111111111111111 2222222222222222222222222222222222222222",
		"Tëst Üser",
		"t@example.com",
		"2026-01-01T10:00:00+08:00",
		"Committer Name",
		"c@example.com",
		"2026-01-02T11:30:00Z",
		"HEAD -> main, tag: v1",
		"subject here",
		"body line one\nbody line two",
	}
}

func TestParseLogReadsEveryField(t *testing.T) {
	commits := ParseLog(recordFormat(validFields()...))
	if len(commits) != 1 {
		t.Fatalf("commits = %d, want 1", len(commits))
	}
	commit := commits[0]
	if commit.Hash != testHash {
		t.Errorf("hash = %q", commit.Hash)
	}
	if len(commit.Parents) != 2 || commit.Parents[0] != strings.Repeat("1", 40) {
		t.Errorf("parents = %v", commit.Parents)
	}
	if commit.AuthorName != "Tëst Üser" || commit.AuthorEmail != "t@example.com" {
		t.Errorf("author = %q <%q>", commit.AuthorName, commit.AuthorEmail)
	}
	authoredWant := time.Date(2026, 1, 1, 10, 0, 0, 0, time.FixedZone("", 8*60*60))
	if !commit.AuthoredAt.Equal(authoredWant) {
		t.Errorf("authored = %v, want %v", commit.AuthoredAt, authoredWant)
	}
	if commit.CommitterName != "Committer Name" || commit.CommitterEmail != "c@example.com" {
		t.Errorf("committer = %q <%q>", commit.CommitterName, commit.CommitterEmail)
	}
	committedWant := time.Date(2026, 1, 2, 11, 30, 0, 0, time.UTC)
	if !commit.CommittedAt.Equal(committedWant) {
		t.Errorf("committed = %v, want %v", commit.CommittedAt, committedWant)
	}
	if commit.Subject != "subject here" {
		t.Errorf("subject = %q", commit.Subject)
	}
	if commit.Body != "body line one\nbody line two" {
		t.Errorf("body = %q", commit.Body)
	}
	if len(commit.Refs) != 2 || commit.Refs[0] != "main" || commit.Refs[1] != "v1" {
		t.Errorf("refs = %v", commit.Refs)
	}
}

func TestParseLogEmptyBodyAndRoot(t *testing.T) {
	fields := validFields()
	fields[1] = ""
	fields[10] = ""
	commits := ParseLog(recordFormat(fields...))
	if len(commits) != 1 {
		t.Fatalf("commits = %d, want 1", len(commits))
	}
	if commits[0].Body != "" {
		t.Errorf("body = %q, want empty", commits[0].Body)
	}
	if len(commits[0].Parents) != 0 {
		t.Errorf("parents = %v, want none", commits[0].Parents)
	}
}

func TestParseLogKeepsSeveralRecordsInOrder(t *testing.T) {
	first := validFields()
	first[0] = strings.Repeat("a", 40)
	first[10] = ""
	second := validFields()
	second[0] = strings.Repeat("b", 40)
	commits := ParseLog(recordFormat(first...) + recordFormat(second...))
	if len(commits) != 2 {
		t.Fatalf("commits = %d, want 2", len(commits))
	}
	if commits[0].Hash != strings.Repeat("a", 40) || commits[1].Hash != strings.Repeat("b", 40) {
		t.Errorf("order = %q, %q", commits[0].Hash, commits[1].Hash)
	}
}

func TestParseLogDropsBadRecords(t *testing.T) {
	short := strings.Join([]string{testHash, "", "author"}, "\x1f") + "\x1e\n"
	noHash := validFields()
	noHash[0] = ""
	// A read cut at LogLimit ends mid-record, without the terminator.
	half := strings.Join(validFields()[:6], "\x1f")
	text := short + recordFormat(noHash...) + recordFormat(validFields()...) + half

	commits := ParseLog(text)
	if len(commits) != 1 {
		t.Fatalf("commits = %d, want the one good record", len(commits))
	}
	if commits[0].Hash != testHash {
		t.Errorf("hash = %q", commits[0].Hash)
	}
}

func TestParseLogKeepsBodyWithSeparatorBytes(t *testing.T) {
	fields := validFields()
	fields[10] = "body with \x1f unit separator"
	commits := ParseLog(recordFormat(fields...))
	if len(commits) != 1 {
		t.Fatalf("commits = %d, want 1", len(commits))
	}
	if commits[0].Body != "body with \x1f unit separator" {
		t.Errorf("body = %q", commits[0].Body)
	}
}

func TestParseLogKeepsBadDateAsZero(t *testing.T) {
	fields := validFields()
	fields[4] = "not a date"
	commits := ParseLog(recordFormat(fields...))
	if len(commits) != 1 {
		t.Fatalf("commits = %d, want 1", len(commits))
	}
	if !commits[0].AuthoredAt.IsZero() {
		t.Errorf("authored = %v, want zero", commits[0].AuthoredAt)
	}
}

func TestParseLogEmptyText(t *testing.T) {
	if commits := ParseLog(""); len(commits) != 0 {
		t.Errorf("commits = %d, want none", len(commits))
	}
}

func TestParseRefs(t *testing.T) {
	tests := []struct {
		name       string
		decoration string
		want       []string
	}{
		{name: "empty", decoration: ""},
		{name: "head", decoration: "HEAD -> main", want: []string{"main"}},
		{
			name:       "head and tag",
			decoration: "HEAD -> main, tag: v1, origin/main",
			want:       []string{"main", "v1", "origin/main"},
		},
		{
			name:       "symbolic remote",
			decoration: "origin/HEAD -> origin/main",
			want:       []string{"origin/main"},
		},
		{name: "tag only", decoration: "tag: v1.0.0", want: []string{"v1.0.0"}},
		{name: "messy spacing", decoration: "  main ,  tag: v2  ", want: []string{"main", "v2"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseRefs(tc.decoration)
			if len(got) != len(tc.want) {
				t.Fatalf("refs = %v, want %v", got, tc.want)
			}
			for index := range tc.want {
				if got[index] != tc.want[index] {
					t.Errorf("ref %d = %q, want %q", index, got[index], tc.want[index])
				}
			}
		})
	}
}
