package acpservice

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// Called with sess.mu held. Keep StatusRunning until maintenance finishes so
// a queued prompt cannot race /compact on the same provider session.
func (sess *Session) finishChannelContextLocked(p PromptParams, completed bool, cr ContextReading) {
	before := sess.usage
	if !sess.channelMember() || sess.closed || before == nil || before == sess.turnUsage || before.Size == 0 {
		return
	}
	snapshot := &acp.TurnContext{Used: before.Used, Size: before.Size, Managed: sess.builtinContext}
	sess.turnContext = snapshot
	if sess.billionContext {
		// Only use native maintenance for a degraded built-in route. A healthy
		// proxy can have a large ACP history while its actual input is small.
		if !sess.builtinContext || cr.Health == "ok" {
			return
		}
		p.CompactPercent = 85
		if cr.Health == "budget" {
			p.CompactPercent = 1
		}
	}
	if !completed || sess.cancelling || p.ChannelTurn <= 0 || p.CompactPercent <= 0 || p.CompactPercent >= 100 ||
		float64(before.Used)*100 <= float64(before.Size)*float64(p.CompactPercent) {
		return
	}
	supported := false
	for _, cmd := range sess.commands {
		if strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/") == "compact" {
			supported = true
			break
		}
	}
	if !supported {
		snapshot.Compact = "unsupported"
		return
	}
	client, id := sess.client, sess.provider
	sess.compacting = true
	sess.channelTurn.Store(0)
	sess.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	result, err := client.Prompt(ctx, id, []acp.ContentBlock{{Type: "text", Text: "/compact"}})
	cancel()
	sess.mu.Lock()
	// A transport failure or timeout leaves the provider in an unknown state.
	// Invalidate it before shutdown so the next turn reopens a clean connection.
	var rpcErr *acp.RPCError
	if err != nil && !errors.As(err, &rpcErr) {
		sess.retired = true
		if sess.cancel != nil {
			sess.cancel()
		}
	}
	sess.compacting = false
	sess.channelTurn.Store(p.ChannelTurn)
	if sess.retired || err != nil || result.StopReason != "end_turn" || sess.cancelling {
		snapshot.Compact = "failed"
		return
	}
	snapshot.Compact = "sent"
	if after := sess.usage; after != nil && after != before && after.Size > 0 {
		snapshot.AfterUsed, snapshot.AfterSize = after.Used, after.Size
		if after.Used < before.Used {
			snapshot.Compact = "compacted"
		}
	}
}
