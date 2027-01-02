package channels

import "strings"

// UI-visible receipts reuse the bounded per-turn tool log, which already has
// persistence, stream updates, history pagination and mesh replication.
func IsChannelInputTool(t ToolSummary) bool {
	return strings.HasPrefix(t.CallID, "channel-input:") && (t.Kind == "channel_permission" || t.Kind == "channel_question")
}
