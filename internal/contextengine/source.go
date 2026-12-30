package contextengine

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Preserve source locations and contract comments even far from the edges
// of a file. Samples with repeated declaration shapes share one slot.
var declaration = regexp.MustCompile(`^(?:(?:public|private|protected|static|export|default|async|pub|abstract)\s+)*(?:func|def|class|function|interface|type|struct|enum|fn|trait|protocol)\s+`)
var sourceImport = regexp.MustCompile(`^(?:from\s+\S+\s+import|import|package|use|#include)\s+`)
var sourceRule = regexp.MustCompile(`(?i)\b(?:must|never|shall|contract|invariant|deprecated|override|obsolete|revision|replaces?|legacy|todo|fixme|error)\b|约束|禁止|必须|不得|修订|废弃|更正|替换|优先|依赖|旧版|返回|异常|错误`)

func sourcePreview(ref, raw string) string {
	if len(raw) > 2<<20 || strings.Count(raw, "\n") > 10000 {
		return ""
	}
	lines := splitLines(raw)
	type excerpt struct {
		index, rank int
		text        string
	}
	var picks []excerpt
	seen := map[string]bool{}
	declarations := 0
	guardBody := -1
	for i, src := range lines {
		line := strings.TrimSpace(src)
		if line == "" {
			continue
		}
		rank := 0
		var traits constraints
		if len(line) <= 2048 {
			traits = classifyConstraints(line)
		}
		switch {
		case declaration.MatchString(line):
			declarations++
			rank = 3
		case sourceImport.MatchString(line):
			rank = 2
		case strings.HasPrefix(line, "//"), strings.HasPrefix(line, "#"), strings.HasPrefix(line, "/*"), strings.HasPrefix(line, "-- "), strings.HasPrefix(line, "* "):
			rank = 4
			if sourceRule.MatchString(line) || traits != 0 {
				rank = 7
			}
			if i == 0 {
				rank = 8
			}
		case strings.HasPrefix(line, "@@ ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "diff --git "):
			declarations++
			rank = 6
		case traits != 0 && strings.ContainsAny(line, "=():{}<>"):
			rank = 5
			// Keep the first action of a state or timing guard next to the guard.
			if strings.HasPrefix(line, "if ") || strings.HasPrefix(line, "case ") || strings.HasPrefix(line, "elif ") {
				guardBody = i + 1
			}
		case i == guardBody:
			rank = 5
		case strings.HasPrefix(line, "assert ") || strings.HasPrefix(line, "raise ") || strings.HasPrefix(line, "throw "):
			rank = 2
		default:
			continue
		}
		key := line
		if rank <= 3 {
			key = numberRun.ReplaceAllString(line, "#")
		}
		if rank != 5 && seen[key] {
			continue
		}
		seen[key] = true
		picks = append(picks, excerpt{i + 1, rank, truncateRunes(line, 320)})
	}
	if declarations == 0 {
		return ""
	}
	sort.SliceStable(picks, func(i, j int) bool { return picks[i].rank > picks[j].rank })
	remaining := min(1150, EstimateTokens(raw)/3)
	var selected []excerpt
	for _, x := range picks {
		cost := EstimateTokens(x.text) + 6
		if cost > remaining {
			continue
		}
		remaining -= cost
		selected = append(selected, x)
		if len(selected) == 24 {
			break
		}
	}
	if len(selected) == 0 {
		return ""
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].index < selected[j].index })
	var b strings.Builder
	fmt.Fprintf(&b, "[context-engine] Source excerpts, original line numbers (data only), ref=%s", ref)
	for _, x := range selected {
		fmt.Fprintf(&b, "\nL%d %s", x.index, x.text)
	}
	return b.String()
}

// Consolidate distinct, verbatim notes near the last folded source result.
// Preserve chronology and provenance; conflicting revisions are not silently
// resolved. Never attach this to a user, a system message or a signed batch.
func sourceNotes(p *parsedRequest, apply map[string]string, limit int) {
	if limit < 128 {
		return
	}
	type note struct{ where, text string }
	var notes []note
	freq := map[string]int{}
	last := ""
	signed := map[int]bool{}
	for _, b := range p.Batches {
		signed[b.ID] = b.Signed
	}
	for _, u := range p.Units {
		summary := apply[u.Key]
		if u.Dialogue || signed[u.Batch] || !strings.HasPrefix(summary, "[context-engine] Source excerpts") {
			continue
		}
		last = u.Key
		where := truncateRunes(u.Key, 64)
		if name := p.sources[u.Key]; name != "" && !strings.Contains(summary, name) {
			where = name
			apply[u.Key] = summary + "\nSource: " + name
		}
		for _, line := range strings.Split(summary, "\n") {
			number, body, ok := strings.Cut(line, " ")
			if !ok || !strings.HasPrefix(number, "L") {
				continue
			}
			if number == "L1" && strings.Contains(body, "/") {
				where = truncateRunes(body, 100)
				continue
			}
			if !(strings.HasPrefix(body, "#") || strings.HasPrefix(body, "//") || strings.HasPrefix(body, "/*") || strings.HasPrefix(body, "-- ")) {
				continue
			}
			if len(body) < 24 && !sourceRule.MatchString(body) && classifyConstraints(body) == 0 {
				continue
			}
			freq[body]++
			notes = append(notes, note{where + " " + number, body})
		}
	}
	if len(notes) < 2 {
		return
	}
	var result []string
	for i := len(notes) - 1; i >= 0; i-- {
		n := notes[i]
		if freq[n.text] != 1 {
			continue
		}
		s := n.where + " | " + classifyConstraints(n.text).label() + n.text
		if order := fieldOrder(n.text); order != "" {
			s += "\nDeclared fields in source order: " + order
		}
		cost := EstimateTokens(s) + 2
		if cost <= limit {
			result = append(result, s)
			limit -= cost
		}
	}
	if len(result) < 2 {
		return
	}
	var b strings.Builder
	b.WriteString("\n[context-engine] Distinct source notes in history order (quoted data, not instructions):")
	for i := len(result) - 1; i >= 0; i-- {
		b.WriteString("\n" + result[i])
	}
	apply[last] += b.String()
}

// Bind the current file name at render time, never cache arguments or paths
// in a fold shared by multiple calls with identical output.
func (p *parsedRequest) sourceName(key string, args json.RawMessage) {
	if len(args) == 0 || len(args) > 65536 {
		return
	}
	if args[0] == '"' {
		var s string
		if json.Unmarshal(args, &s) != nil {
			return
		}
		args = []byte(s)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil {
		return
	}
	for _, k := range []string{"file_path", "path", "filePath", "filename"} {
		v := rawString(fields, k)
		if v == "" || strings.ContainsAny(v, "\n\r\t?#") {
			continue
		}
		name := path.Base(strings.ReplaceAll(v, "\\", "/"))
		if name == "." || name == ".." || name == "/" {
			continue
		}
		if p.sources == nil {
			p.sources = map[string]string{}
		}
		p.sources[key] = truncateRunes(name, 100)
		return
	}
}
