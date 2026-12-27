package channels

import (
	"regexp"
	"strconv"
	"strings"
)

// Only recognize standalone ACP notices, never a generic mention of compression.
var compressionNotice = regexp.MustCompile(`(?m)^[ \t]*(?:📦 *)?\[ACP\] Compressed m[0-9]+[^\n]*? → [0-9]+ block\(s\), ~([0-9]+) tokens saved\.(?: Excluded [^\n]*)?\] folded at [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}[ \t\r]*$`)

func splitCompression(text string) (string, int64) {
	if !strings.Contains(text, "[ACP] Compressed m") {
		return strings.TrimSpace(text), 0
	}
	var saved int64
	clean := compressionNotice.ReplaceAllStringFunc(text, func(line string) string {
		n, err := strconv.ParseInt(compressionNotice.FindStringSubmatch(line)[1], 10, 64)
		if err != nil {
			return line
		}
		saved += n
		return ""
	})
	return strings.TrimSpace(clean), saved
}

// Older clients copied the same narration to every tool in a batch. Fold
// notice-only batches into their predecessor and display the saving once.
func normalizeCompressionHistory(tools []ToolSummary) {
	var prevRaw, prevPhase int
	var prevTitle string
	for i := range tools {
		tl := &tools[i]
		raw := tl.PhaseIdx
		if strings.Contains(tl.Phase, "[ACP] Compressed m") {
			title, saved := splitCompression(tl.Phase)
			if saved > 0 {
				if i == 0 || raw != prevRaw {
					tl.SavedTokens = saved
				}
				tl.Phase = title
				if title == "" && i > 0 {
					tl.PhaseIdx, tl.Phase = prevPhase, prevTitle
				}
			}
		}
		prevRaw, prevPhase, prevTitle = raw, tl.PhaseIdx, tl.Phase
	}
}
