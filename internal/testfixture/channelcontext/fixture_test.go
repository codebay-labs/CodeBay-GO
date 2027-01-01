package channelcontext

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
)

func TestProductionChannelPromptColdWarm(t *testing.T) {
	f := New(t, "deepSeek", true)
	cold := f.Cold
	caps := f.Tool(channelmcp.Ticket{ID: cold.SessionKey, Turn: cold.MessageID, Attempt: cold.Attempt}, channelmcp.Call{Name: "_capabilities"})
	if caps.Error != "" || !strings.Contains(caps.Text, `"shared_files":false`) || !strings.Contains(caps.Text, `"shared_chat":true`) {
		t.Fatalf("production capability discovery failed: %+v", caps)
	}
	warm := f.CompleteColdAndNext(t)
	t.Logf("production cold bytes=%d chars=%d estimated_tokens=%d; warm bytes=%d chars=%d estimated_tokens=%d", len(cold.Prompt), utf8.RuneCountInString(cold.Prompt), contextengine.EstimateTokens(cold.Prompt), len(warm.Prompt), utf8.RuneCountInString(warm.Prompt), contextengine.EstimateTokens(warm.Prompt))
	if len(warm.Prompt) >= len(cold.Prompt) {
		t.Fatal("warm increment did not reduce repeated context")
	}
	if strings.Contains(warm.Prompt, ColdMarker) {
		t.Fatal("cold fact repeated in new delta")
	}
}

func TestProductionHubDispatchDedupPreservesTask(t *testing.T) {
	f := New(t, "deepSeek", true)
	cold := f.Cold
	task := strings.Repeat("合成任务约束：保留参数 EXACT-42，不执行任何真实操作。\n", 32)
	result := f.Tool(channelmcp.Ticket{ID: cold.SessionKey, Turn: cold.MessageID, Attempt: cold.Attempt}, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Target: f.Peer.Handle, Mode: "assign", Text: task, Immediate: true}})
	if result.Error != "" {
		t.Fatalf("production dispatch failed: %s", result.Error)
	}
	next := f.drv.pop(t)
	if next.Member.ID != f.Peer.ID || !next.ReadOnly {
		t.Fatal("dispatch lost target or read-only policy")
	}
	trimmed := strings.TrimSpace(task)
	if got := strings.Count(next.Prompt, trimmed); got != 1 {
		t.Fatalf("exact dispatched task occurrence=%d, want 1", got)
	}
	if !strings.Contains(next.Prompt, "See full task in #") || !strings.Contains(next.Prompt, "Read-only investigation") {
		t.Fatal("dedup lost task-reference or read-only instruction")
	}
	t.Logf("production dispatch original task chars=%d, prompt chars=%d, estimated tokens=%d, identical task copies=1", utf8.RuneCountInString(task), utf8.RuneCountInString(next.Prompt), contextengine.EstimateTokens(next.Prompt))
}
