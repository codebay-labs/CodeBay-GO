package channelsapi

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

func TestDaemonDriverFailsClosedWhenEngineSettingUnavailable(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "channels.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{store: store, agents: acpservice.New(func(string, any) {})}
	driver := newDaemonDriver(svc)
	req := channels.TurnRequest{
		SessionKey: "ch:s:k",
		Attempt:    "a1",
		MessageID:  1,
		Prompt:     "hello",
		Member:     channels.Member{AgentKind: "claudeCode", WorkDir: t.TempDir(), BillionContext: true},
	}
	if err := driver.SendTurn(context.Background(), req); err == nil || !strings.Contains(err.Error(), "settings are not loaded") {
		t.Fatalf("expected unloaded settings error, got %v", err)
	}

	bad := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(bad, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc.settings = settings.Open(bad)
	if err := driver.SendTurn(context.Background(), req); err == nil || !strings.Contains(err.Error(), "read executor settings") {
		t.Fatalf("expected settings read error, got %v", err)
	}
}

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
	// Sanity: valid names resolve and the session is not reset.
	if got := acpservice.ResolveChannelContextEngine(true, "sess-1", acpservice.ContextEngineBuiltin, acpservice.ContextEngineBillion); got != acpservice.ContextEngineBuiltin {
		t.Fatalf("resume should keep recorded engine, got %q", got)
	}
}
