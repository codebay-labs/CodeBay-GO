package contextlaunch

import (
	"encoding/json"
	"strings"
)

// ClaudeDeclaredModelWindow resolves only a concrete Claude ACP picker value
// bearing its explicit [1m] context suffix. Claude Code removes that suffix
// from the Anthropic Messages model ID. The numeric budget is the client's
// declaration, not an independent claim about the upstream provider.
//
// Aliases, unqualified custom names, other suffixes, and malformed selectors
// do not identify an exact wire model/window and must not donate a budget.
func ClaudeDeclaredModelWindow(selected string) (wire string, window int) {
	base, ok := strings.CutSuffix(ClaudeModelSelector(selected), "[1m]")
	if !ok || len(base) == 0 || len(base) > 256 {
		return "", 0
	}
	parts := strings.Split(base, "/")
	if len(parts) == 1 {
		// A bare Claude alias (opus, sonnet, default...) is not a wire ID.
		// Accept a concrete native Claude name carrying version digits;
		// third-party names must retain their provider qualifier.
		if !strings.HasPrefix(base, "claude-") || !strings.ContainsAny(base, "0123456789") || strings.HasSuffix(base, "-latest") {
			return "", 0
		}
	}
	for _, part := range parts {
		if part == "" {
			return "", 0
		}
		for i, c := range part {
			alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
			if !alnum && (i == 0 || !strings.ContainsRune("._:-", c)) {
				return "", 0
			}
		}
	}
	return base, 1_000_000
}

// ClaudeModelSelector preserves the ACP picker identity (including its mode
// suffix) when the picker is transported as a JSON string.
func ClaudeModelSelector(selected string) string {
	selected = strings.TrimSpace(selected)
	var unquoted string
	if json.Unmarshal([]byte(selected), &unquoted) == nil {
		return unquoted
	}
	return selected
}
