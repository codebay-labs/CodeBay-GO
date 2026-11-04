package ai

import (
	"strconv"
	"strings"
)

// PromptRewriteInstructions is the system half of a prompt-rewrite request. It
// mirrors the client's copy: one source of truth per prompt, and the model is told
// to answer in the author's language rather than this one.
const PromptRewriteInstructions = `You are a prompt engineer. Rewrite the prompt you are given so it is clearer, more specific and easier for an AI coding assistant to act on.

Rules:
- Return ONLY the rewritten prompt. No preamble, no explanation, no quotation marks, no markdown code fence.
- Keep the author's language. If the prompt is written in Chinese, answer in Chinese. Never translate it.
- Keep what they asked for. Add the detail they left implicit — the files, the behaviour, the acceptance criteria — but invent nothing they did not say, and do not change what they want done.
- If the prompt is a single word, say nothing more than that word needs: expand it into a sentence, not a specification.
- Do not answer the prompt, do not start the task, and do not comment on it. You are improving the description of the work, not doing the work.
- Do not add a title, a heading or a list of assumptions. Reply with the rewritten prompt alone.`

// RewriteMessage builds the user half of a prompt-rewrite request. The project
// comes first and the draft last: a draft followed by context reads as a second
// thing being asked for, and the model answers only the last paragraph.
func RewriteMessage(draft string, attachments []string, projectContext Context) string {
	var lines []string
	if contextLines := projectContext.Lines(); len(contextLines) > 0 {
		lines = append(lines, contextLines...)
		lines = append(lines, "")
	}
	if len(attachments) > 0 {
		lines = append(lines, "The prompt refers to these files:")
		for _, path := range attachments {
			lines = append(lines, "  - "+path)
		}
		lines = append(lines, "")
	}
	lines = append(lines, "The prompt to rewrite:", draft)
	return strings.Join(lines, "\n")
}

// RewriteBudget bounds one rewrite's draft so a pasted document cannot become the
// request; the client's composer has its own limit, and this is the backstop.
const RewriteBudget = 32000

// TrimDraft cuts a draft to the budget and says whether it was cut.
func TrimDraft(draft string) (string, bool) {
	if len(draft) <= RewriteBudget {
		return draft, false
	}
	cut := draft[:RewriteBudget]
	if newline := strings.LastIndex(cut, "\n"); newline > 0 {
		cut = cut[:newline]
	}
	return cut + "\n" + TruncationMarker, true
}

// DraftSize is what a client can show next to a rewrite.
func DraftSize(draft string) string { return strconv.Itoa(len(draft)) }
