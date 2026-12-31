package channelsapi

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

func TestDaemonDriverRejectsInvalidRecordedEngineOnResume(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "channels.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{store: store, agents: acpservice.New(func(string, any) {})}
	driver := newDaemonDriver(svc)
	err = driver.SendTurn(context.Background(), channels.TurnRequest{
		SessionKey:          "ch:s:k",
		Attempt:             "a1",
		MessageID:           1,
		Prompt:              "continue",
		ResumeSessionID:     "sess-1",
		ResumeContextEngine: "bogus",
		Member:              channels.Member{AgentKind: "claudeCode", WorkDir: t.TempDir(), BillionContext: true},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid context engine") {
		t.Fatalf("expected invalid recorded engine error, got %v", err)
	}
}
