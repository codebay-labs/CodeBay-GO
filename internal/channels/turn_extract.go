package channels

import (
	"strings"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// LatestTurnNarration is the latest non-empty public agent narration preceding
// a tool batch. Pick by phase order (not update time), retaining it across
// silent batches. Never use a tool name, arguments, output, or private thought.
func LatestTurnNarration(tools []ToolSummary) string {
	bestPhase := -1
	var latest string
	for _, tool := range tools {
		if IsChannelInputTool(tool) {
			continue
		}
		narration, _ := splitCompression(tool.Phase)
		narration, _, _, _ = ExtractTopicMetaTag(narration)
		narration, _, _ = acp.ExtractNextHint(narration, true)
		narration = strings.TrimSpace(narration)
		if narration == "" || tool.PhaseIdx < bestPhase {
			continue
		}
		bestPhase, latest = tool.PhaseIdx, narration
	}
	return latest
}

// TurnReadingText returns only one visible text region. The latest streaming
// text wins, then the most recent public narration; terminal text is untouched.
func TurnReadingText(msg Message) string {
	if msg.Status == MessageStreaming && strings.TrimSpace(msg.Text) == "" {
		return LatestTurnNarration(msg.Tools)
	}
	return msg.Text
}

// ExtractTurnText returns the conclusion text shown below a turn's process
// phases. Only agent text emitted after the last tool call belongs there;
// earlier agent text stays attached to the tool phase that followed it.
// When final is true and a turn ended with a tool call after emitting text, it
// falls back to the last non-empty agent text so the completed reply is never blank.
func ExtractTurnText(entries []acp.Entry, turnBase int, final bool) string {
	if turnBase < 0 {
		turnBase = 0
	}
	if turnBase >= len(entries) {
		return ""
	}
	lastToolIdx := -1
	for i := turnBase; i < len(entries); i++ {
		if entries[i].Kind == acp.EntryTool {
			lastToolIdx = i
		}
	}
	start := turnBase
	if lastToolIdx >= 0 {
		start = lastToolIdx + 1
	}
	var parts []string
	for i := start; i < len(entries); i++ {
		if entries[i].Kind == acp.EntryAgent {
			if s, _ := splitCompression(entries[i].Text); s != "" {
				parts = append(parts, s)
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n\n")
	}
	if !final {
		return ""
	}
	for i := len(entries) - 1; i >= turnBase; i-- {
		if entries[i].Kind == acp.EntryAgent {
			if s, _ := splitCompression(entries[i].Text); s != "" {
				return s
			}
		}
	}
	return ""
}

// ExtractToolPhase returns the 1-based phase index and preceding narration text
// for the tool call at toolIdx within the turn starting at turnBase.
func ExtractToolPhase(entries []acp.Entry, turnBase int, toolIdx int) (phaseIdx int, narration string) {
	phaseIdx, narration, _ = ExtractToolPhaseDetails(entries, turnBase, toolIdx)
	return phaseIdx, narration
}

// ExtractToolPhaseDetails attaches savings only to the next tool, not the whole batch.
func ExtractToolPhaseDetails(entries []acp.Entry, turnBase, toolIdx int) (phaseIdx int, narration string, saved int64) {
	if turnBase < 0 {
		turnBase = 0
	}
	if toolIdx < turnBase || toolIdx >= len(entries) {
		return 0, "", 0
	}
	curPhase := 0
	curNarration := ""
	var pending []string
	inToolBatch := false
	for i := turnBase; i <= toolIdx; i++ {
		switch entries[i].Kind {
		case acp.EntryAgent:
			s, n := splitCompression(entries[i].Text)
			saved += n
			if s != "" {
				if inToolBatch {
					inToolBatch = false
					pending = pending[:0]
				}
				pending = append(pending, s)
			}
		case acp.EntryTool:
			if i != toolIdx {
				saved = 0
			}
			if !inToolBatch {
				curPhase++
				curNarration = strings.Join(pending, "\n\n")
				pending = pending[:0]
				inToolBatch = true
			}
		}
	}
	return curPhase, curNarration, saved
}
