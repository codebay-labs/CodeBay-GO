package contextlaunch

import (
	"encoding/json"
	"strings"
)

// CodexWireModelName accepts an exact string model identifier advertised by
// the running ACP adapter, including a provider-qualified custom model id.
// This is not permission to borrow its window from the official model catalog;
// CodexModelName remains intentionally more restrictive for catalog lookup.
func CodexWireModelName(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "\"") {
		var decoded string
		if json.Unmarshal([]byte(value), &decoded) != nil {
			return ""
		}
		value = decoded
	}
	if value == "" || len(value) > 256 {
		return ""
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return ""
		}
		for _, r := range segment {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
				return ""
			}
		}
	}
	return value
}
