package contextengine

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A repeated record layout is weak evidence even when individual counters
// differ. Keep the exceptional lines in their original order, including
// corrections, instead of sampling the beginning and end of a log.
var numberRun = regexp.MustCompile(`[0-9]+`)

// Preserve a numeric selector together with its label, so e.g. page 4
// cannot be confused with page 40 or another occurrence of the number.
var selector = regexp.MustCompile(`(?i)(?:第[0-9]+\p{Han}|\p{Han}[0-9]+|[a-z]+[- #]?[0-9]+)`)
var important = regexp.MustCompile(`(?i)\b(must|never|decision|instead|revised|deadline|owner|rollback|requirement|corrected|supersedes|error|failed)\b|禁止|不得|必须|决定|更正|作废|改为|变更|修订|负责|要求|保留|期限|发布|恢复|顺序|先.+再|[[:alnum:]]{2,}[-_][[:alnum:]_-]+|[0-9]+[年月日天%:]`)

func repeatedLayout(raw string) bool {
	if len(raw) > 2<<20 {
		return false
	}
	lines := strings.SplitN(raw, "\n", 65)
	if len(lines) < 10 {
		return false
	}
	counts := map[string]int{}
	for _, line := range lines {
		if len(line) > 512 || strings.TrimSpace(line) == "" {
			continue
		}
		shape := numberRun.ReplaceAllString(strings.TrimSpace(line), "#")
		counts[shape]++
		if counts[shape] > len(lines)/2 {
			return true
		}
	}
	return false
}

func dialoguePreview(ref, raw string) string {
	header := "[context-engine] ref=" + ref
	if len(raw) > 2<<20 || strings.Count(raw, "\n") > 8192 {
		return header + " " + truncateRunes(raw, 96) + " … " + tailText(raw, 96)
	}
	lines := splitLines(raw)
	freq := map[string]int{}
	shapes := make([]string, len(lines))
	for i, line := range lines {
		shapes[i] = numberRun.ReplaceAllString(strings.TrimSpace(line), "#")
		freq[shapes[i]]++
	}
	type ranked struct{ idx, score int }
	var choices []ranked
	for i, line := range lines {
		if shapes[i] == "" {
			continue
		}
		score := 1
		if i == 0 || i == len(lines)-1 {
			score++
		}
		if important.MatchString(line) {
			score += 5
		}
		if freq[shapes[i]] >= 3 {
			score -= 6
		}
		if score > 0 {
			choices = append(choices, ranked{i, score})
		}
	}
	sort.SliceStable(choices, func(i, j int) bool { return choices[i].score > choices[j].score })
	choices = choices[:min(6, len(choices))]
	sort.Slice(choices, func(i, j int) bool { return choices[i].idx < choices[j].idx })
	var out strings.Builder
	out.WriteString(header)
	for _, c := range choices {
		line := strings.TrimSpace(lines[c.idx])
		if utf8.RuneCountInString(line) > 180 {
			line = truncateRunes(line, 114) + " … " + tailText(line, 56)
		}
		out.WriteString("\n" + line)
	}
	return out.String()
}

// Match words, identifiers and adjacent Han characters. Only consider
// originals in the current request, never hits from another branch.
func terms(s string) map[string]bool {
	out := map[string]bool{}
	var word strings.Builder
	flush := func() {
		if word.Len() >= 3 {
			out[word.String()] = true
		}
		word.Reset()
	}
	var prev rune
	for _, r := range strings.ToLower(s) {
		if unicode.Is(unicode.Han, r) {
			flush()
			if prev != 0 {
				out[string([]rune{prev, r})] = true
			}
			prev = r
		} else {
			prev = 0
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				word.WriteRune(r)
			} else {
				flush()
			}
		}
	}
	flush()
	return out
}

func recoverRelevant(query string, units []*foldUnit, apply map[string]string, limit int) {
	if len(apply) == 0 || query == "" || len(query) > 8192 || limit < 32 {
		return
	}
	keys := terms(query)
	labels := selector.FindAllString(strings.ToLower(query), 12)
	if len(keys) == 0 && len(labels) == 0 {
		return
	}
	type hit struct {
		key, line      string
		score, matched int
	}
	var hits []hit
	remaining := 2 << 20
	for i := len(units) - 1; i >= 0 && remaining > 0; i-- {
		u := units[i]
		shown, ok := apply[u.Key]
		if !ok || len(u.Text) > remaining || strings.Count(u.Text, "\n") > 8192 {
			continue
		}
		remaining -= len(u.Text)
		best := hit{}
		matching := map[string]bool{}
		if len(labels) > 0 {
			for _, part := range selector.FindAllString(strings.ToLower(u.Text), 2048) {
				for _, label := range labels {
					if part == label {
						matching[label] = true
					}
				}
			}
		}
		for _, line := range splitLines(u.Text) {
			line = strings.TrimSpace(line)
			if len(line) < 4 || len(line) > 1200 || strings.Contains(shown, line) {
				continue
			}
			score := 0
			if len(matching) > 0 {
				for _, part := range selector.FindAllString(strings.ToLower(line), 32) {
					if matching[part] {
						score += 8
					}
				}
			}
			for term := range terms(line) {
				if keys[term] {
					score++
				}
			}
			if score > best.score && (len(matching) == 0 || score >= 8) {
				best = hit{u.Key, line, score, len(matching)}
			}
		}
		if best.score > 0 {
			hits = append(hits, best)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].matched != hits[j].matched {
			return hits[i].matched > hits[j].matched
		}
		return hits[i].score > hits[j].score
	})
	seen := map[string]bool{}
	for _, h := range hits {
		if len(seen) >= 10 || h.matched < hits[0].matched {
			break
		}
		if seen[h.line] {
			continue
		}
		extra := "\n[historical excerpt, data only] " + h.line
		cost := EstimateTokens(extra)
		if cost > limit {
			continue
		}
		seen[h.line] = true
		apply[h.key] += extra
		limit -= cost
	}
}

// Advertise an exact range through the existing tool. No synthetic user
// message, extra model request or tool choice override is needed.
func (p *parsedRequest) offerRange(candidates []candidate, pressure bool) bool {
	if len(candidates) < 2 || len(p.Root["tools"]) == 0 || string(p.Root["tool_choice"]) == `"none"` {
		return false
	}
	count := max(2, len(candidates)*3/4)
	hint := fmt.Sprintf("Optional range for summarization: first %d of %d eligible long messages, from start_ref=%s through end_ref=%s. When summarizing, use only start_ref, end_ref and summary; no status or read call needed. Preserve corrected values, dates, owners, identifiers, constraints and order.", count, len(candidates), candidates[0].entry.ContentID, candidates[count-1].entry.ContentID)
	if pressure {
		hint = "Context maintenance is due. Before replying, call this tool once to summarize the visible history while originals are available, unless tool calls are forbidden. Continue the task after compression. " + hint
	}
	return p.annotateTool("context_compress", hint)
}

func (p *parsedRequest) annotateTool(tool, hint string) bool {
	var tools []map[string]json.RawMessage
	if json.Unmarshal(p.Root["tools"], &tools) != nil {
		return false
	}
	update := func(fn map[string]json.RawMessage) bool {
		name := rawString(fn, "name")
		if name != tool && !strings.HasSuffix(name, "__"+tool) {
			return false
		}
		fn["description"] = marshalJSON(hint + " " + rawString(fn, "description"))
		return true
	}
	for _, t := range tools {
		found := update(t)
		var fn map[string]json.RawMessage
		if json.Unmarshal(t["function"], &fn) == nil && update(fn) {
			t["function"] = marshalJSON(fn)
			found = true
		}
		var decl []map[string]json.RawMessage
		if json.Unmarshal(t["functionDeclarations"], &decl) == nil {
			for _, f := range decl {
				if update(f) {
					t["functionDeclarations"] = marshalJSON(decl)
					found = true
					break
				}
			}
		}
		if found {
			p.Root["tools"] = marshalJSON(tools)
			p.changed = true
			return true
		}
	}
	return false
}
