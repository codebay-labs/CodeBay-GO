package app

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestAgentCoreCommandStripsCdHop(t *testing.T) {
	full := "cd /home/u/.claude/skills/shandian && ./scripts/cli status && ./scripts/cli k8s list"
	if got := agentCoreCommand(full); got != "./scripts/cli status && ./scripts/cli k8s list" {
		t.Fatalf("core = %q", got)
	}
	if got := agentCoreCommand("go test ./..."); got != "go test ./..." {
		t.Fatalf("plain command changed: %q", got)
	}
}

func TestAgentGroupSpan(t *testing.T) {
	group := []acp.Entry{
		{Kind: acp.EntryThought, StartedMs: 1000, EndedMs: 1200},
		{Kind: acp.EntryTool, Tool: &acp.Tool{StartedMs: 1200, EndedMs: 3000}},
	}
	if got := agentGroupSpan(group); got != 2000 {
		t.Fatalf("span = %d", got)
	}
	if got := agentGroupSpan([]acp.Entry{{Kind: acp.EntryThought, StartedMs: 1000}}); got != 0 {
		t.Fatalf("unfinished span = %d", got)
	}
}
