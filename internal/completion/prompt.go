package completion

import (
	"fmt"
	"strings"
	"time"
)

// NESSystem is the fixed instruction of a next-edit request, in English: it is
// the prompt the model was trained and tuned against, not an interface string.
const NESSystem = `You are a next-edit prediction engine embedded in a code editor. You predict the edit the developer is most likely to make next.

Input format:
- <file_context>: read-only code around the editable region. Never modify it.
- <recent_edits>: the developer's latest edits in this session as simple diffs, oldest first.
- <editable_region>: the ONLY region you may rewrite. The marker <|cursor|> shows the cursor position.

Task:
Infer the developer's intent from <recent_edits>, then rewrite <editable_region> so that it includes the edit(s) the developer is most likely to make next. The edit may be at the cursor or elsewhere inside the region (for example, applying the same rename, signature change or pattern to the remaining places).

Rules:
1. Output the COMPLETE rewritten region inside <edit></edit> tags. Output nothing else: no explanation, no markdown fences.
2. Never output the <|cursor|> marker.
3. Keep everything you do not need to change byte-for-byte identical: indentation, whitespace, comments, blank lines.
4. Match the existing style, naming and idioms of the file.
5. Predict small, high-confidence edits only. Do not refactor, reformat or improve unrelated code.
6. Do not invent functions, imports or APIs that the context does not imply.
7. If the intent is unclear, output the region unchanged.

Example
<recent_edits>
--- a.go @@ line 10 @@
-func load(userID string) error {
+func load(uid string) error {
</recent_edits>
<editable_region>
	log.Printf("loading %s", userID)
	return fetch(userID<|cursor|>)
}
</editable_region>
Expected output:
<edit>
	log.Printf("loading %s", uid)
	return fetch(uid)
}
</edit>`

// CursorMarker is the placeholder that shows the model where the caret is.
const CursorMarker = "<|cursor|>"

// FIMPrompt is the prompt of a continuation request: a comment naming the file,
// then the text before the caret. The suffix travels separately.
func FIMPrompt(comment, path, prefix string) string {
	if path == "" {
		return prefix
	}
	if comment == "" {
		comment = "//"
	}
	return comment + " path: " + path + "\n" + prefix
}

// FIMChatSystem is the instruction of a continuation asked over chat, for the
// servers that answer chat and have no completions endpoint.
const FIMChatSystem = `You are a code completion engine embedded in a code editor. The user message is one file: the marker <|cursor|> shows where the cursor is.
Reply with only the code to insert at the marker: no explanation, no markdown fences, and none of the surrounding code.
Start exactly at the marker: never write again the text that is already there before it.
Match the indentation and style of the file, and stop where the statement or block ends.`

// FIMChatUser is the user message of that continuation: the file split at the
// cursor, the way a completions request splits its prompt and suffix.
func FIMChatUser(prompt, suffix string) string {
	return prompt + CursorMarker + suffix
}

// NESUser is the user message of a next-edit request: the file, its read-only
// context, the recent edits, and the region split at the caret.
func NESUser(path, language string, region Region, history string) string {
	var builder strings.Builder
	builder.WriteString(`<file path="` + path + `" language="` + language + `">` + "\n")
	builder.WriteString("<file_context>\n")
	builder.WriteString(region.Before)
	builder.WriteString("\n[... editable region ...]\n")
	builder.WriteString(region.After)
	builder.WriteString("\n</file_context>\n</file>\n\n<recent_edits>\n")
	builder.WriteString(history)
	builder.WriteString("\n</recent_edits>\n\n<editable_region>\n")
	cursor := min(max(region.Cursor, 0), len(region.Text))
	builder.WriteString(region.Text[:cursor])
	builder.WriteString(CursorMarker)
	builder.WriteString(region.Text[cursor:])
	builder.WriteString("\n</editable_region>")
	return builder.String()
}

// NESUserWithin is NESUser cut to a token budget: the history goes first,
// because the region already shows the edit that is in progress, then the
// context around the region, which is only there to help.
func NESUserWithin(path, language string, region Region, history string, budget int) string {
	if budget <= 0 {
		return NESUser(path, language, region, history)
	}
	limit := int(float64(budget) * 3.5)
	if user := NESUser(path, language, region, history); len(user) <= limit {
		return user
	}
	trimmed := region
	trimmed.Before, trimmed.After = "", ""
	if user := NESUser(path, language, trimmed, ""); len(user) <= limit {
		return user
	}
	return NESUser(path, language, trimmed, "")
}

// Edit is one change the developer made, as the edit history shows it.
type Edit struct {
	At        time.Time
	Path      string
	StartLine int // 0 based
	Old       []string
	New       []string
}

// RenderHistory is the recent_edits block: the newest edits, oldest first, as
// plain line diffs, cut to the configured number of edits and characters.
func RenderHistory(edits []Edit, maxEdits, maxChars int) string {
	if maxEdits > 0 && len(edits) > maxEdits {
		edits = edits[len(edits)-maxEdits:]
	}
	for len(edits) > 0 {
		out := renderEdits(edits)
		if maxChars <= 0 || len(out) <= maxChars || len(edits) == 1 {
			return out
		}
		edits = edits[1:]
	}
	return ""
}

func renderEdits(edits []Edit) string {
	var builder strings.Builder
	for _, edit := range edits {
		name := edit.Path
		if name == "" {
			name = "file"
		}
		fmt.Fprintf(&builder, "--- %s @@ line %d @@\n", name, max(edit.StartLine, 0)+1)
		for _, line := range edit.Old {
			builder.WriteString("-" + strings.TrimSuffix(line, "\r") + "\n")
		}
		for _, line := range edit.New {
			builder.WriteString("+" + strings.TrimSuffix(line, "\r") + "\n")
		}
	}
	return builder.String()
}
