package acpservice

import (
	"os"
	"testing"
)

func TestProbeRealLocalStore(t *testing.T) {
	// A probe against this machine's own agent store, not a test: the session
	// it folds exists only where it was written.
	if os.Getenv("CODEBAY_REAL_STORE") == "" {
		t.Skip("set CODEBAY_REAL_STORE=1 to fold the real local store")
	}
	home, _ := os.UserHomeDir()
	updates := opencodeHistoryUpdates(home, "ses_db61f4e20ffeZvA0Q6kasdiZgX")
	t.Logf("local fold updates = %d", len(updates))
	if len(updates) == 0 {
		t.Fatal("fold produced nothing from the real local store")
	}
}
