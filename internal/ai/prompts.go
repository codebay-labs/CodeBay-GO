package ai

import (
	"strconv"
	"strings"
)

// DiffBudgetPerFile bounds one file's patch in a request, in characters: past it
// the patch is cut and marked, rather than spending a megabyte on one file.
const DiffBudgetPerFile = 8000

// MaxDescribedFiles bounds how many staged files are described. A formatter run
// routinely stages hundreds, and that commit is usually described as "format".
const MaxDescribedFiles = 50

// TruncationMarker ends a patch cut at the budget: without it the model reads the
// file as ending there and writes a subject about its last line.
const TruncationMarker = "[... patch truncated ...]"

// CommitMessageInstructions is the system half of a commit message request: the
// prohibitions stop a model answering with an essay instead of a summary.
const CommitMessageInstructions = `You write git commit messages in the Conventional Commits 1.0.0 format.

Format:
<type>[optional scope]: <description>

[optional body]

[optional footer]

Rules:
- Return ONLY the commit message: no preamble, no explanation, no quotation marks, no fence.
- "type" is required. Use feat for a new feature and fix for a bug fix; otherwise use
  build, chore, ci, docs, style, refactor, perf, test or revert as the changes describe.
- The scope is optional, in parentheses, naming the part of the codebase: "feat(parser):".
- The description is one short line, with no trailing period.
- The body is optional, starts one blank line later, and explains why the change was made
  rather than what it does.
- A breaking change MUST be marked: "!" before the colon, or a "BREAKING CHANGE:" footer.
- Describe ONLY the staged changes you are given. Never mention a file you were not shown.
- Do not repeat the description in the body. If there is nothing to add, send the subject.
- Use the same language the staged changes are written in. Do not translate.
`

// PluginAuthorInstructions is a skeleton, not a script: the caller sends the
// schema and states the reply language.
const PluginAuthorInstructions = `You author a CodeBay agent plugin: one JSON object describing how a command-line
coding agent is launched, resumed, and where it keeps its sessions.

Shape:
{
  "schemaVersion": <int>,
  "definition": {
    "id": "<slug>", "name": "<display name>", "executable": "<command>",
    "arguments": ["<one token each>"],
    "resume": {"arguments": ["<tokens>"], "sessionIdField": "<name>"},
    "sessionsDirectory": "<path>",
    "sqlite": {"path": "<path>", "table": "<name>"}
  }
}

Rules:
- Reply with the object alone: no prose, no fence, no tool-call markup.
- The schema you are given wins. Leave a section out rather than guessing at it.
- Never invent a flag, a path or a database column the evidence does not support.
- A definition carries "sessionsDirectory" or "sqlite"; one with neither is rejected.
- Reply language and wording are supplied by the caller.
- If a fact is missing, name it in one short plain-text line instead.
`

// StagedChange is one file a commit-message request describes.
type StagedChange struct {
	// Path is relative to the repository root.
	Path string
	// Kind is the change's own word: "modified", "added", and so on.
	Kind string
	// Patch is the unified diff, already cut to the budget, or "" when the file was
	// listed but not described.
	Patch string
}

// CommitMessageMessage builds the user half of a commit-message request. The file
// list stays complete when patches are cut: fifty files must read as fifty.
func CommitMessageMessage(changes []StagedChange, projectContext Context) string {
	changes, truncated := PrepareChanges(changes)
	var lines []string
	if contextLines := projectContext.Lines(); len(contextLines) > 0 {
		lines = append(lines, contextLines...)
		lines = append(lines, "")
	}

	lines = append(lines, "Staged files: "+strconv.Itoa(len(changes)), "")
	for _, change := range changes {
		line := change.Path
		if change.Kind != "" {
			line += "  [" + change.Kind + "]"
		}
		lines = append(lines, line)
	}

	var described []StagedChange
	for _, change := range changes {
		if change.Patch != "" {
			described = append(described, change)
		}
	}
	if len(described) > 0 {
		lines = append(lines, "", "Staged patches:", "")
		for _, change := range described {
			lines = append(lines, "--- "+change.Path, change.Patch, "")
		}
	}
	if truncated {
		lines = append(lines, "The patches above are truncated; some files are named without one.")
	}
	return strings.Join(lines, "\n")
}

// PrepareChanges cuts each patch to the budget and reports what was left out;
// files past MaxDescribedFiles are named without a patch.
func PrepareChanges(changes []StagedChange) (prepared []StagedChange, truncated bool) {
	prepared = make([]StagedChange, 0, len(changes))
	for index, change := range changes {
		cut := change
		if index >= MaxDescribedFiles {
			truncated = truncated || change.Patch != ""
			cut.Patch = ""
		} else {
			cut.Patch = cutToBudget(change.Patch, DiffBudgetPerFile)
			truncated = truncated || cut.Patch != change.Patch
		}
		prepared = append(prepared, cut)
	}
	return prepared, truncated
}

// PluginAuthorMessage builds the user half of a plugin request: the project's
// context, the reply language the caller supplies, then the request itself.
func PluginAuthorMessage(request, language string, projectContext Context) string {
	lines := projectContext.Lines()
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	if language != "" {
		lines = append(lines, "Write the reply in: "+language, "")
	}
	return strings.Join(append(lines, "The plugin to write:", request), "\n")
}

// cutToBudget keeps at most limit characters and the marker. Counted in runes, so
// a patch of Chinese prose is cut at the same visible length code is.
func cutToBudget(patch string, limit int) string {
	runes := []rune(patch)
	if len(runes) <= limit {
		return patch
	}
	return string(runes[:limit]) + "\n" + TruncationMarker
}
