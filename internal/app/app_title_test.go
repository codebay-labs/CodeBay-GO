package app

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// The ACP tab looks the reopened id up in the rail's scanned list; a blank or
// unknown title stays empty so the caller falls back to agent·id.
func TestScannedTitleFindsTheRailName(t *testing.T) {
	list := []agentsession.AgentSession{
		{ID: "ses_db65d1304", Title: "你好"},
		{ID: "ses_db65226f8", Title: "  "},
	}
	if got := scannedTitle(list, "ses_db65d1304"); got != "你好" {
		t.Fatalf("scanned title = %q, want 你好", got)
	}
	if got := scannedTitle(list, "ses_db65226f8"); got != "" {
		t.Fatalf("blank title = %q, want empty so the caller falls back", got)
	}
	if got := scannedTitle(list, "missing"); got != "" {
		t.Fatalf("unknown id = %q, want empty", got)
	}
	if got := scannedTitle(list, ""); got != "" {
		t.Fatalf("fresh session = %q, want empty", got)
	}
}
