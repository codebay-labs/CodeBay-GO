package acpservice

import (
	"os"
	"testing"
)

func TestProbeRealLocalStore(t *testing.T) {
	home, _ := os.UserHomeDir()
	updates := opencodeHistoryUpdates(home, "ses_db61f4e20ffeZvA0Q6kasdiZgX")
	t.Logf("local fold updates = %d", len(updates))
	if len(updates) == 0 {
		t.Fatal("fold produced nothing from the real local store")
	}
}
