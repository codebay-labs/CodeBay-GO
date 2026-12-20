package acpservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestAgentNextHintLifecycle(t *testing.T) {
	promptLog := filepath.Join(t.TempDir(), "prompts.log")
	events := make(chan emitted, 256)
	service := New(func(kind string, payload any) {
		select {
		case events <- emitted{kind: kind, payload: payload}:
		default:
		}
	})
	defer service.CloseAll()

	startParams, _ := json.Marshal(map[string]any{
		"id": "tab-hint", "agent": "deepSeek", "cwd": os.TempDir(),
		"argv": []string{os.Args[0]},
		"env": append(os.Environ(),
			"CODEBAY_FAKE_ACP=1",
			"CODEBAY_FAKE_ACP_NEXT_HINT=1",
			"CODEBAY_FAKE_ACP_PROMPT_LOG="+promptLog,
		),
		"prompt": "修一下登录 bug",
	})
	if _, err := service.Start(context.Background(), startParams); err != nil {
		t.Fatal(err)
	}

	meta := waitFor(t, events, protocol.EventAgentMeta, func(p any) bool {
		return p.(MetaEvent).NextHint != ""
	}).(MetaEvent)
	if meta.NextHint != "运行受影响的单测并构建应用" {
		t.Fatalf("meta.NextHint = %q", meta.NextHint)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})

	// List must expose the cleaned entries and active next_hint.
	listedAny, err := service.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := listedAny.(map[string]any)["sessions"].([]map[string]any)
	if len(listed) != 1 {
		t.Fatalf("sessions len = %d", len(listed))
	}
	if got := listed[0]["next_hint"].(string); got != "运行受影响的单测并构建应用" {
		t.Fatalf("list next_hint = %q", got)
	}
	entries := listed[0]["entries"].([]acp.Entry)
	if len(entries) < 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Kind != acp.EntryUser || strings.Contains(entries[0].Text, acp.NextHintMarker) {
		t.Fatalf("user entry leaked instruction: %q", entries[0].Text)
	}
	if entries[1].Kind != acp.EntryAgent || strings.Contains(entries[1].Text, "[[next:") {
		t.Fatalf("agent entry leaked next tag: %q", entries[1].Text)
	}

	rawPrompts, err := os.ReadFile(promptLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawPrompts), acp.NextHintMarker) {
		t.Fatalf("outgoing ACP prompt missing next-hint marker: %q", string(rawPrompts))
	}

	// Sending a new prompt clears the stale hint.
	promptParams, _ := json.Marshal(map[string]any{"id": "tab-hint", "text": "继续"})
	if _, err := service.Prompt(context.Background(), promptParams); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentMeta, func(p any) bool {
		return p.(MetaEvent).NextHint == ""
	})
}
