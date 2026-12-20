package acp

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Update is one session/update notification body.
type Update struct {
	SessionID     string          `json:"sessionId,omitempty"`
	SessionUpdate string          `json:"sessionUpdate"`
	Content       json.RawMessage `json:"content,omitempty"`

	ToolCallID string          `json:"toolCallId,omitempty"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	Locations  []ToolLocation  `json:"locations,omitempty"`

	// Plan is the entries of a plan update.
	Plan []PlanItem `json:"entries,omitempty"`
	// Commands is the agent's slash-command list.
	Commands []Command `json:"availableCommands,omitempty"`

	// ConfigOptions is a config_option_update advertisement.
	ConfigOptions json.RawMessage `json:"configOptions,omitempty"`
	// CurrentModeID is a current_mode_update.
	CurrentModeID string `json:"currentModeId,omitempty"`
	// Used/Size/Cost are a usage_update.
	Used uint64 `json:"used,omitempty"`
	Size uint64 `json:"size,omitempty"`
	Cost *Cost  `json:"cost,omitempty"`
}

// PlanItem is one step of an agent plan.
type PlanItem struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// Command is one slash command the agent advertises.
type Command struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Entry kinds CodeBay draws.
const (
	EntryUser    = "user"
	EntryAgent   = "agent"
	EntryThought = "thought"
	EntryTool    = "tool"
	EntryPlan    = "plan"
	EntryError   = "error"
)

// ToolDiff is one file a tool call edited, with its line statistics and an
// optional compact unified diff preview so the timeline and approval bar can
// show what changed inline.
type ToolDiff struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Patch   string `json:"patch,omitempty"`
}

// Image is a picture a prompt or a tool carried, kept as base64 so the timeline
// can draw it without touching the disk again.
type Image struct {
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
	URI      string `json:"uri,omitempty"`
}

// Tool is one tool call as the timeline keeps it.
type Tool struct {
	commandFailed bool
	ID            string     `json:"id"`
	Title         string     `json:"title,omitempty"`
	Kind          string     `json:"kind,omitempty"`
	Status        string     `json:"status,omitempty"`
	Command       string     `json:"command,omitempty"`
	Output        string     `json:"output,omitempty"`
	Locations     []string   `json:"locations,omitempty"`
	Diffs         []ToolDiff `json:"diffs,omitempty"`
	Images        []Image    `json:"images,omitempty"`
	StartedMs     int64      `json:"startedMs,omitempty"`
	EndedMs       int64      `json:"endedMs,omitempty"`
}

// Entry is one item of a conversation.
type Entry struct {
	Kind        string     `json:"kind"`
	Text        string     `json:"text,omitempty"`
	Tool        *Tool      `json:"tool,omitempty"`
	Plan        []PlanItem `json:"plan,omitempty"`
	Images      []Image    `json:"images,omitempty"`
	Attachments []string   `json:"attachments,omitempty"`
	StartedMs   int64      `json:"startedMs,omitempty"`
	EndedMs     int64      `json:"endedMs,omitempty"`
	// Tokens and Cost are what the turn consumed, stamped by CloseTurn on its
	// concluding agent message for the turn's footer.
	Tokens uint64 `json:"tokens,omitempty"`
	Cost   *Cost  `json:"cost,omitempty"`
	// Checkpoint is the git tree hash captured before this user turn began,
	// enabling per-turn diff inspection and one-click rollback.
	Checkpoint string `json:"checkpoint,omitempty"`
}

// Change says what one update did to the timeline: Index names the entry, and
// a non-empty Append is text added to its tail (a streamed chunk). Created
// marks the chunk that made the entry, which a client must be told whole.
type Change struct {
	Index   int    `json:"index"`
	Append  string `json:"append,omitempty"`
	Created bool   `json:"-"`
}

// Timeline folds session updates into entries. One timeline per session.
type Timeline struct {
	Entries []Entry `json:"entries"`
	tools   map[string]int
	plan    int
}

// NewTimeline returns an empty timeline.
func NewTimeline() *Timeline { return &Timeline{plan: -1} }

// Restore rebuilds the lookup tables of a saved timeline.
func (t *Timeline) Restore(entries []Entry) {
	t.Entries = entries
	t.tools = map[string]int{}
	t.plan = -1
	for i, e := range entries {
		if e.Kind == EntryTool && e.Tool != nil {
			t.tools[e.Tool.ID] = i
		}
		if e.Kind == EntryPlan {
			t.plan = i
		}
	}
}

// PushUser appends the user's message and returns its index.
func (t *Timeline) PushUser(text string) int {
	t.Entries = append(t.Entries, Entry{Kind: EntryUser, Text: text})
	return len(t.Entries) - 1
}

// PushError appends an error card.
func (t *Timeline) PushError(message string) int {
	t.Entries = append(t.Entries, Entry{Kind: EntryError, Text: message})
	return len(t.Entries) - 1
}

// Apply folds one update into the timeline.
func (t *Timeline) Apply(u Update) []Change {
	switch u.SessionUpdate {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk":
		text := contentText(u.Content)
		images := contentImages(u.Content)
		if text == "" && len(images) == 0 {
			return nil
		}
		kind := EntryAgent
		switch u.SessionUpdate {
		case "agent_thought_chunk":
			kind = EntryThought
		case "user_message_chunk":
			kind = EntryUser
		}
		if len(t.Entries) == 0 || t.Entries[len(t.Entries)-1].Kind != kind {
			t.closeThought()
			entry := Entry{Kind: kind, Text: text, Images: images, StartedMs: nowMs()}
			t.Entries = append(t.Entries, entry)
			i := len(t.Entries) - 1
			return []Change{{Index: i, Append: text, Created: true}}
		}
		i := len(t.Entries) - 1
		t.Entries[i].Text += text
		t.Entries[i].Images = append(t.Entries[i].Images, images...)
		return []Change{{Index: i, Append: text}}

	case "tool_call", "tool_call_update":
		if u.ToolCallID == "" {
			return nil
		}
		tool := &Tool{ID: u.ToolCallID}
		i, exists := t.tools[u.ToolCallID]
		if exists && t.Entries[i].Tool != nil {
			copy := *t.Entries[i].Tool
			tool = &copy
		}
		if u.Title != "" {
			tool.Title = u.Title
		}
		if u.Kind != "" {
			tool.Kind = u.Kind
		}
		if u.Status != "" {
			tool.Status = u.Status
		}
		if cmd := commandOf(u.RawInput); cmd != "" {
			tool.Command = cmd
		}
		if tool.StartedMs == 0 {
			tool.StartedMs = nowMs()
		}
		if u.Status == "completed" || u.Status == "failed" {
			tool.EndedMs = nowMs()
		}
		if len(u.Locations) > 0 {
			seen := map[string]bool{}
			for _, l := range tool.Locations {
				seen[l] = true
			}
			for _, l := range u.Locations {
				if l.Path != "" && !seen[l.Path] {
					tool.Locations = append(tool.Locations, l.Path)
					seen[l.Path] = true
				}
			}
		}
		text, diffs, images := toolContent(u.Content)
		if text != "" {
			if tool.Output != "" {
				tool.Output += "\n"
			}
			tool.Output += text
			if tool.Kind == "execute" && commandExitFailed(tool.Output) {
				tool.commandFailed = true
			}
			if len(tool.Output) > 64<<10 {
				tool.Output = tool.Output[len(tool.Output)-(64<<10):]
			}
		}
		if tool.commandFailed && tool.Status == "completed" {
			tool.Status = "failed"
		}
		tool.Diffs = mergeDiffs(tool.Diffs, diffs)
		tool.Images = append(tool.Images, images...)
		for _, d := range diffs {
			if !containsPath(tool.Locations, d.Path) {
				tool.Locations = append(tool.Locations, d.Path)
			}
		}
		if tool.Title == "" {
			tool.Title = tool.Kind
		}
		if exists {
			t.Entries[i] = Entry{Kind: EntryTool, Tool: tool}
		} else {
			t.Entries = append(t.Entries, Entry{Kind: EntryTool, Tool: tool})
			i = len(t.Entries) - 1
			if t.tools == nil {
				t.tools = map[string]int{}
			}
			t.tools[u.ToolCallID] = i
		}
		changes := []Change{{Index: i}}
		// DSH reports its todo list as a todo_write call, never a plan update;
		// fold the call's input into the same plan card a native plan uses.
		if tool.Title == "todo_write" {
			if items := todosOf(u.RawInput); len(items) > 0 {
				changes = append(changes, t.applyPlan(items)...)
			}
		}
		return changes

	case "plan":
		if len(u.Plan) == 0 {
			return nil
		}
		return t.applyPlan(u.Plan)
	}
	return nil
}

// applyPlan replaces the session's single plan entry with items.
func (t *Timeline) applyPlan(items []PlanItem) []Change {
	entry := Entry{Kind: EntryPlan, Plan: append([]PlanItem(nil), items...)}
	if t.plan >= 0 && t.plan < len(t.Entries) {
		t.Entries[t.plan] = entry
		return []Change{{Index: t.plan}}
	}
	t.Entries = append(t.Entries, entry)
	t.plan = len(t.Entries) - 1
	return []Change{{Index: t.plan}}
}

// todosOf reads the todo list a todo_write call carries in its input.
func todosOf(raw json.RawMessage) []PlanItem {
	if len(raw) == 0 {
		return nil
	}
	var input struct {
		Todos []PlanItem `json:"todos"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return nil
	}
	for _, item := range input.Todos {
		if item.Content == "" {
			return nil
		}
	}
	return input.Todos
}

// contentText reads the text of a prompt or update content block. Agents send
// one block or an array of them.
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &block) == nil && block.Text != "" {
		return block.Text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var out strings.Builder
	for _, b := range blocks {
		if b.Text != "" {
			out.WriteString(b.Text)
		}
	}
	return out.String()
}

// toolContent reads what a tool call reported: its text output, the files it
// edited with their line statistics, and any pictures it returned.
func toolContent(raw json.RawMessage) (string, []ToolDiff, []Image) {
	if len(raw) == 0 {
		return "", nil, nil
	}
	var items []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
		Path    string          `json:"path"`
		OldText *string         `json:"oldText"`
		NewText string          `json:"newText"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return contentText(raw), nil, contentImages(raw)
	}
	var out strings.Builder
	var diffs []ToolDiff
	var images []Image
	for _, item := range items {
		switch item.Type {
		case "content":
			text := contentText(item.Content)
			if text != "" {
				if out.Len() > 0 {
					out.WriteByte('\n')
				}
				out.WriteString(text)
			}
			images = append(images, contentImages(item.Content)...)
		case "diff":
			if item.Path == "" {
				continue
			}
			oldText := ""
			if item.OldText != nil {
				oldText = *item.OldText
			}
			added, removed := lineStats(oldText, item.NewText)
			patch := buildInlineDiff(oldText, item.NewText)
			diffs = append(diffs, ToolDiff{Path: item.Path, Added: added, Removed: removed, Patch: patch})
		}
	}
	return out.String(), diffs, images
}

// ExtractDiffs pulls any inline file diffs out of a tool call's content payload,
// used by approval surfaces to preview pending edits before the user allows them.
func ExtractDiffs(raw json.RawMessage) []ToolDiff {
	_, diffs, _ := toolContent(raw)
	return diffs
}

const (
	maxInlineDiffLines = 200
	maxInlineDiffBytes = 16 << 10
)

// buildInlineDiff produces a compact unified-style diff excerpt between oldText
// and newText, trimmed at prefix/suffix equality with up to 3 lines of context.
func buildInlineDiff(oldText, newText string) string {
	if oldText == newText {
		return ""
	}
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		s = strings.TrimSuffix(s, "\n")
		return strings.Split(s, "\n")
	}
	a, b := split(oldText), split(newText)
	// Strip common prefix and suffix to focus on the changed region.
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ctxBefore := min(3, pre)
	ctxAfter := min(3, suf)

	var out strings.Builder
	lines := 0
	writeLine := func(prefix, text string) bool {
		if lines >= maxInlineDiffLines || out.Len() >= maxInlineDiffBytes {
			return false
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(prefix)
		out.WriteString(text)
		lines++
		return true
	}

	oldStart := pre - ctxBefore + 1
	newStart := pre - ctxBefore + 1
	oldCount := (len(a) - pre - suf) + ctxBefore + ctxAfter
	newCount := (len(b) - pre - suf) + ctxBefore + ctxAfter
	header := fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount)
	writeLine("", header)

	for i := pre - ctxBefore; i < pre; i++ {
		if !writeLine(" ", a[i]) {
			out.WriteString("\n… (diff truncated)")
			return out.String()
		}
	}
	for i := pre; i < len(a)-suf; i++ {
		if !writeLine("-", a[i]) {
			out.WriteString("\n… (diff truncated)")
			return out.String()
		}
	}
	for i := pre; i < len(b)-suf; i++ {
		if !writeLine("+", b[i]) {
			out.WriteString("\n… (diff truncated)")
			return out.String()
		}
	}
	for i := len(a) - suf; i < len(a)-suf+ctxAfter; i++ {
		if !writeLine(" ", a[i]) {
			out.WriteString("\n… (diff truncated)")
			return out.String()
		}
	}
	return out.String()
}

// contentImages reads the image blocks of a content value.
func contentImages(raw json.RawMessage) []Image {
	if len(raw) == 0 {
		return nil
	}
	type block struct {
		Type     string `json:"type"`
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
		URI      string `json:"uri"`
	}
	var one block
	if json.Unmarshal(raw, &one) == nil && one.Type == "image" {
		return []Image{{MimeType: one.MimeType, Data: one.Data, URI: one.URI}}
	}
	var many []block
	if json.Unmarshal(raw, &many) != nil {
		return nil
	}
	var out []Image
	for _, b := range many {
		if b.Type == "image" {
			out = append(out, Image{MimeType: b.MimeType, Data: b.Data, URI: b.URI})
		}
	}
	return out
}

// lineStats counts the lines an edit added and removed.
// ponytail: multiset line difference, not a real diff — cheap and close enough
// for a card's hint; the accurate numbers come from git numstat. Swap in a
// Myers diff if the hint must match git exactly.
func lineStats(oldText, newText string) (added, removed int) {
	count := func(text string) map[string]int {
		m := map[string]int{}
		for _, line := range strings.Split(text, "\n") {
			m[line]++
		}
		return m
	}
	oldLines, newLines := count(oldText), count(newText)
	for line, n := range newLines {
		if d := n - oldLines[line]; d > 0 {
			added += d
		}
	}
	for line, n := range oldLines {
		if d := n - newLines[line]; d > 0 {
			removed += d
		}
	}
	return added, removed
}

func mergeDiffs(current, fresh []ToolDiff) []ToolDiff {
	for _, d := range fresh {
		replaced := false
		for i, c := range current {
			if c.Path == d.Path {
				current[i] = d
				replaced = true
				break
			}
		}
		if !replaced {
			current = append(current, d)
		}
	}
	return current
}

func containsPath(paths []string, path string) bool {
	for _, p := range paths {
		if p == path {
			return true
		}
	}
	return false
}

func nowMs() int64 { return time.Now().UnixMilli() }

// closeThought stamps the end of a trailing thought when the conversation moves
// on, so the UI can show how long the reasoning took.
func (t *Timeline) closeThought() {
	if len(t.Entries) == 0 {
		return
	}
	last := &t.Entries[len(t.Entries)-1]
	if last.Kind == EntryThought && last.EndedMs == 0 {
		last.EndedMs = nowMs()
	}
}

// CloseTurn stamps the turn's end on its last entry and what the turn consumed
// on its concluding agent message, so the timeline can draw a turn footer. It
// returns the entries to republish.
func (t *Timeline) CloseTurn(tokens uint64, cost *Cost) []Change {
	n := len(t.Entries)
	if n == 0 {
		return nil
	}
	t.Entries[n-1].EndedMs = nowMs()
	changes := []Change{{Index: n - 1}}
	for i := n - 1; i >= 0 && t.Entries[i].Kind != EntryUser; i-- {
		if t.Entries[i].Kind == EntryAgent {
			if tokens > 0 || cost != nil {
				t.Entries[i].Tokens, t.Entries[i].Cost = tokens, cost
			}
			if i != n-1 {
				changes = append(changes, Change{Index: i})
			}
			break
		}
	}
	return changes
}

// PushUserMessage appends the user's message with its attachments and images.
func (t *Timeline) PushUserMessage(text string, attachments []string, images []Image) int {
	t.closeThought()
	t.Entries = append(t.Entries, Entry{
		Kind: EntryUser, Text: text, Attachments: attachments, Images: images, StartedMs: nowMs(),
	})
	return len(t.Entries) - 1
}

// commandOf reads the command an execute tool call names in its structured input.
func commandOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var input struct {
		Command string `json:"command"`
		Cmd     string `json:"cmd"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return ""
	}
	if input.Command != "" {
		return input.Command
	}
	return input.Cmd
}

// A completed ACP transport call may contain a failed shell command.
func commandExitFailed(output string) bool {
	line, _, _ := strings.Cut(output, "\n")
	code, ok := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "Command exited with code ")
	if !ok || !strings.HasSuffix(code, ".") {
		return false
	}
	n, err := strconv.Atoi(strings.TrimSuffix(code, "."))
	return err == nil && n != 0
}
