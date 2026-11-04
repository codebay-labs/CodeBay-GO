package indexdb

import (
	"context"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// Scans canonicalise a project UUID before writing it, so a row is stored under
// the uppercase spelling whatever the caller passed. A read that skipped the same
// step would look like an empty project rather than a mismatch.
func TestLoadFindsARowByEitherUUIDSpelling(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()

	// The spelling a scan writes, as buildSession produces it. The letters matter:
	// a digits-only id spells the same in both cases and would prove nothing.
	const stored = "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	const lower = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

	row := agentsession.AgentSession{
		ID: "s-1", Agent: agentsession.ClaudeCode, ProjectID: stored,
		Title: "A session", LastActiveAt: now,
	}
	if err := s.Upsert(ctx, []agentsession.AgentSession{row}, "claudeCode", now); err != nil {
		t.Fatal(err)
	}

	for _, spelling := range []string{stored, lower} {
		got, err := s.Load(ctx, spelling, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("Load(%q) returned %d sessions, want 1", spelling, len(got))
		}
		if got[0].ID != "s-1" {
			t.Fatalf("Load(%q) returned %q", spelling, got[0].ID)
		}
	}
}
