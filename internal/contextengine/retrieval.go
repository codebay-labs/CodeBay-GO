package contextengine

import (
	"fmt"
	"strings"
)

// Serialized by planMu. A round covers all parallel tool calls between
// consecutive model requests, not individual misses in a parallel batch.
type retrievalState struct {
	task                                     string
	rounds, stale, calls, spent, limit, room int
	attempted, progress                      bool
	seen                                     map[string]bool
	read                                     map[string]map[int]int
}

func (s *retrievalState) begin(scope string, index int, query string, budget int) {
	key := fmt.Sprintf("%s:%d:%s", scope, index, shortHash(query, 16))
	if s.task != key {
		*s = retrievalState{task: key, seen: map[string]bool{}, read: map[string]map[int]int{}}
	} else if s.attempted {
		s.rounds++
		if s.progress {
			s.stale = 0
		} else {
			s.stale++
		}
		s.attempted = false
		s.progress = false
	}
	s.limit = min(32768, max(1536, budget/6))
}
func (s *retrievalState) setHeadroom(room int) {
	// Allow a small precise lookup even when the next request needs a fold.
	s.room = max(1024, room/2)
}
func (s *retrievalState) remaining() int { return max(0, min(s.room, s.limit-s.spent)) }
func (s *retrievalState) paused() bool {
	return s.stale >= 2 || s.rounds >= 5 || s.calls >= 32 || s.remaining() < 128
}

const enoughEvidence = "[context-engine] No additional evidence. Use the material already in this turn to complete the task. If a critical fact is missing, identify it explicitly instead of guessing."

func (s *retrievalState) start(key string) bool {
	if s.paused() {
		return false
	}
	s.attempted = true
	s.calls++
	if s.seen[key] {
		return false
	}
	s.seen[key] = true
	return true
}
func (s *retrievalState) charge(text string) {
	n := EstimateTokens(text)
	s.spent += n
	s.room -= n
}
func (s *retrievalState) noteRead(ref string, line, start, end int) {
	if s.read[ref] == nil {
		s.read[ref] = map[int]int{}
	}
	if old, ok := s.read[ref][line]; !ok || end > old {
		s.progress = true
		// A partial read starting after an unseen prefix does not cover it.
		if start <= old {
			s.read[ref][line] = end
		}
	}
}
func (s *retrievalState) covered(ref string, lines []string, first, last int) bool {
	for i := first; i <= last; i++ {
		if n, ok := s.read[ref][i]; !ok || n < len(lines[i-1]) {
			return false
		}
	}
	return true
}
func (s *retrievalState) recordHit(h searchHit) {
	key := fmt.Sprintf("hit:%s:%s:%d", h.ContentID, h.Kind, h.Line)
	if !s.seen[key] {
		s.seen[key] = true
		s.progress = true
	}
}

// Only references bound to the current plan are searchable. Explicit reads
// may additionally recover an older revision of a still-present call.
func (rt *Route) activeIDs() []string {
	ids := make([]string, 0, len(rt.lastEntries))
	for _, e := range rt.lastEntries {
		ids = append(ids, e.ContentID)
	}
	return ids
}
func (rt *Route) allowsOriginal(row contentRow) bool {
	for _, e := range rt.lastEntries {
		if e.ContentID == row.ID || (row.Conversation == rt.planKey && e.Key == row.CallID) {
			return true
		}
	}
	return false
}

func (s *retrievalState) advice() string {
	if s.paused() {
		return enoughEvidence
	}
	if s.stale > 0 || s.rounds >= 2 {
		return "[context-engine] Review the evidence already returned. Complete the requested work now if possible. Only look up a specific remaining gap."
	}
	return ""
}

func (s *retrievalState) finish(text string) string {
	s.charge(text)
	if hint := s.advice(); hint != "" {
		return strings.TrimRight(text, "\n") + "\n" + hint + "\n"
	}
	return text
}

// Guide tool use without modifying instructions, hiding other tools or
// forcing a terminal response. A fresh user request starts a new budget.
func (s *retrievalState) guide(p *parsedRequest, apply map[string]string) {
	hint := s.advice()
	var traits constraints
	source := false
	for _, v := range apply {
		if strings.HasPrefix(v, "[context-engine] Source excerpts") {
			source = true
			traits |= classifyConstraints(v)
		}
	}
	if source {
		if hint == "" {
			hint = "Use the numbered excerpts first. When the contract is available, implement directly. Retrieve only a specific missing fact, not general confirmation."
		}
		traits |= classifyConstraints(p.Query)
		if traits == 0 {
			hint += " Before submitting code, check types, progress and boundary cases against the latest contract."
		} else {
			hint += traits.review()
		}
	}
	if hint != "" {
		for _, name := range []string{"context_read", "context_search"} {
			p.annotateTool(name, hint)
		}
	}
}
