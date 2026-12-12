package attention

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Activity is what a session's OSC title reports about itself.
type Activity string

const (
	ActivityUnknown Activity = ""
	ActivityIdle    Activity = "idle"
	ActivityWorking Activity = "working"
	ActivityWaiting Activity = "waiting"
)

// Agent is the launch identity of the agent a session was started with.
type Agent struct {
	ShortName string
	CustomID  string
}

// Adoption is an agent's own title normalized for display.
type Adoption struct {
	Title    string
	Activity Activity
}

// Adopt reads an agent's state out of its OSC title, reporting false when the
// title belongs to a shell or says nothing about an agent.
func Adopt(rawTitle string, agent *Agent) (Adoption, bool) {
	title := strings.TrimSpace(rawTitle)
	if title == "" || isManagementTitle(title) {
		return Adoption{}, false
	}
	// pi's dash form is read structurally: what follows the brand is a name and
	// a directory, neither of them a status.
	if brand, name, ok := piDashForm(title); ok {
		if name == "" {
			return Adoption{}, false
		}
		act := ActivityOf(title, agent)
		if act == ActivityUnknown {
			act = ActivityIdle
		}
		return Adoption{Title: brand + " - " + name, Activity: act}, true
	}
	act := ActivityOf(title, agent)
	if act == ActivityUnknown {
		return Adoption{}, false
	}
	label := DisplayLabel(title)
	if label == "" {
		label = collapse(title)
	}
	return Adoption{Title: label, Activity: act}, true
}

// ActivityOf is what the title reports, or ActivityUnknown when it names no agent.
func ActivityOf(title string, agent *Agent) Activity {
	// Gemini CLI's glyph says both which agent this is and what it is doing.
	if strings.ContainsRune(title, geminiWaiting) {
		return ActivityWaiting
	}
	if strings.ContainsRune(title, geminiWorking) || strings.ContainsRune(title, geminiSilentWorking) {
		return ActivityWorking
	}
	if strings.ContainsRune(title, geminiIdle) {
		return ActivityIdle
	}
	// Claude Code prefixes its idle title with ✳ and animates braille or
	// quarter circles while working.
	if firstVisibleRune(title) == claudeIdle {
		return ActivityIdle
	}
	if hasSpinnerFrame(title) {
		return ActivityWorking
	}
	// A turn marker between brand and label wins over the keyword gate, whose
	// label is free text that may itself contain a keyword.
	if marker, ok := piMarker(title); ok {
		return piMarkers[marker]
	}
	// pi's dash form carries no state; the keywords would read a session named
	// "waiting for review" as waiting.
	if _, _, ok := piDashForm(title); ok {
		return ActivityIdle
	}
	if !hasAgentIdentity(title, agent) {
		return ActivityUnknown
	}
	if containsAnyToken(title, waitingWords) || strings.Contains(strings.ToLower(title), "action required") {
		return ActivityWaiting
	}
	if containsAnyToken(title, idleWords) {
		return ActivityIdle
	}
	if containsAnyToken(title, workingWords) {
		return ActivityWorking
	}
	// Named and saying nothing else: the agent is open and not busy.
	return ActivityIdle
}

// DisplayLabel drops the status glyphs and collapses whitespace, so every frame
// of an animation yields one label and a π brand survives.
func DisplayLabel(title string) string {
	var b strings.Builder
	for _, r := range title {
		if !isStatusGlyph(r) {
			b.WriteRune(r)
		}
	}
	label := collapse(b.String())
	// Claude's older ". " / "* " prefixes are a status mark in text form.
	if strings.HasPrefix(label, ". ") || strings.HasPrefix(label, "* ") {
		label = collapse(label[2:])
	}
	return label
}

// hasAgentIdentity tells a title that names an agent apart from a directory.
func hasAgentIdentity(title string, agent *Agent) bool {
	for _, name := range knownAgentNames {
		if containsToken(title, name) {
			return true
		}
	}
	if _, ok := piBrandToken(title); ok {
		return true
	}
	if agent == nil {
		return false
	}
	if containsToken(title, agent.ShortName) {
		return true
	}
	return agent.CustomID != "" && containsToken(title, agent.CustomID)
}

// isManagementTitle rejects `claude agents`, which lists sessions rather than being one.
func isManagementTitle(title string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(title)), "claude agents")
}

// knownAgentNames is narrower than the launchable set: "amp" alone would read
// "no time to waste" as an activity.
var knownAgentNames = []string{
	"claude", "openclaude", "codex", "copilot", "cursor", "gemini",
	"antigravity", "agy", "opencode", "dsh", "deepseek", "omp", "pi",
	"aider", "grok", "devin",
}

var (
	idleWords    = []string{"ready", "idle", "done"}
	workingWords = []string{"working", "thinking", "running"}
	waitingWords = []string{"permission", "waiting"}
)

const piBrand = "π"

// piMarkers is what Pi/OMP write between brand and label.
var piMarkers = map[rune]Activity{
	':': ActivityWorking,
	'!': ActivityWaiting,
	'>': ActivityIdle,
}

// piBrandToken is the brand as a whole whitespace-delimited token: π inside a
// word or a path is not one.
func piBrandToken(title string) (string, bool) {
	for _, token := range strings.Fields(title) {
		if isBrand(token) {
			return token, true
		}
	}
	return "", false
}

func isBrand(token string) bool {
	if bareBrand(token) {
		return true
	}
	runes := []rune(token)
	if len(runes) != 2 || runes[0] != 'π' {
		return false
	}
	_, ok := piMarkers[runes[1]]
	return ok
}

// bareBrand is unused piBrand, or Pi/OMP once its owner gave it a profile name.
func bareBrand(token string) bool {
	return token == piBrand || token == "Pi" || token == "OMP"
}

// piDashForm splits pi's dash title into brand and session name; ok is false
// when the title is not that shape, name is empty when only a directory is there.
func piDashForm(title string) (brand, name string, ok bool) {
	tokens := strings.Fields(DisplayLabel(title))
	if len(tokens) < 2 || !bareBrand(tokens[0]) || tokens[1] != "-" {
		return "", "", false
	}
	record := tokens[2:]
	last := -1
	for i, token := range record {
		if token == "-" {
			last = i
		}
	}
	// Split on the last dash so a session named "release - notes" keeps its name.
	if last <= 0 {
		return tokens[0], "", true
	}
	return tokens[0], strings.Join(record[:last], " "), true
}

// piMarker is the turn marker between brand and label, false for a title that
// is not pi's. The leftmost brand wins, because the label may contain another.
func piMarker(title string) (rune, bool) {
	tokens := strings.Fields(title)
	for i, token := range tokens {
		if !isBrand(token) {
			continue
		}
		if runes := []rune(token); len(runes) == 2 {
			if _, ok := piMarkers[runes[1]]; ok {
				return runes[1], true
			}
		}
		if i+1 < len(tokens) {
			next := []rune(tokens[i+1])
			if len(next) == 1 {
				if _, ok := piMarkers[next[0]]; ok {
					return next[0], true
				}
			}
		}
		return 0, false
	}
	return 0, false
}

// containsToken matches token on its own, not glued to a letter, digit, dot,
// hyphen or slash: plain containment reads the worktree `codex-fork` as the agent.
func containsToken(title, token string) bool {
	if token == "" {
		return false
	}
	hay := strings.ToLower(title)
	needle := strings.ToLower(token)
	for from := 0; from < len(hay); {
		i := strings.Index(hay[from:], needle)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(needle)
		if !isGlueBefore(hay, start) && !isGlueAfter(hay, end) {
			return true
		}
		from = end
	}
	return false
}

func containsAnyToken(title string, tokens []string) bool {
	for _, token := range tokens {
		if containsToken(title, token) {
			return true
		}
	}
	return false
}

func isGlueBefore(s string, start int) bool {
	if start == 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s[:start])
	return isGlue(r)
}

func isGlueAfter(s string, end int) bool {
	if end >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[end:])
	return isGlue(r)
}

func isGlue(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) ||
		r == '-' || r == '_' || r == '.' || r == '/' || r == '\\'
}

const (
	// geminiWaiting is Gemini CLI waiting on the user.
	geminiWaiting rune = '\u270B'
	// geminiWorking and geminiSilentWorking are Gemini CLI working.
	geminiWorking       rune = '\u2726'
	geminiSilentWorking rune = '\u23F2'
	// geminiIdle is Gemini CLI idle.
	geminiIdle rune = '\u25C7'
	// claudeIdle is Claude Code idle.
	claudeIdle rune = '\u2733'
)

func isSpinnerFrame(r rune) bool {
	return (r >= 0x2800 && r <= 0x28FF) || (r >= 0x25D0 && r <= 0x25D3)
}

func isStatusGlyph(r rune) bool {
	if isSpinnerFrame(r) {
		return true
	}
	switch r {
	case geminiWaiting, geminiWorking, geminiSilentWorking, geminiIdle, claudeIdle:
		return true
	}
	return false
}

func firstVisibleRune(s string) rune {
	for _, r := range s {
		if !unicode.IsSpace(r) {
			return r
		}
	}
	return 0
}

func hasSpinnerFrame(s string) bool {
	for _, r := range s {
		if isSpinnerFrame(r) {
			return true
		}
	}
	return false
}

func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
