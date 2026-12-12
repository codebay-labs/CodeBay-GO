package acp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildInlineDiffAndExtractDiffs(t *testing.T) {
	oldText := "line1\nline2\nold_value\nline4\nline5\n"
	newText := "line1\nline2\nnew_value\nextra\nline4\nline5\n"
	patch := buildInlineDiff(oldText, newText)
	if !strings.Contains(patch, "@@ ") || !strings.Contains(patch, "-old_value") || !strings.Contains(patch, "+new_value") || !strings.Contains(patch, "+extra") {
		t.Fatalf("unexpected inline diff:\n%s", patch)
	}
	raw, _ := json.Marshal([]map[string]any{{
		"type":    "diff",
		"path":    "/repo/main.go",
		"oldText": oldText,
		"newText": newText,
	}})
	diffs := ExtractDiffs(raw)
	if len(diffs) != 1 || diffs[0].Path != "/repo/main.go" || diffs[0].Patch == "" {
		t.Fatalf("ExtractDiffs = %+v", diffs)
	}
}
