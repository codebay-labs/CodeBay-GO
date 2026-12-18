package completion

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Diagnostic is a compact compiler or language-server diagnostic near the caret.
type Diagnostic struct {
	Line     int // 0-based line number
	Severity string
	Source   string
	Message  string
}

// RenderDiagnostics formats diagnostics near the caret for a Next-Edit prompt,
// keeping the closest entries within maxItems and maxChars.
func RenderDiagnostics(diags []Diagnostic, cursorLine, maxItems, maxChars int) string {
	if len(diags) == 0 {
		return ""
	}
	if maxItems <= 0 {
		maxItems = 8
	}
	if maxChars <= 0 {
		maxChars = 1200
	}
	type scored struct {
		d    Diagnostic
		dist int
		sev  int
	}
	list := make([]scored, 0, len(diags))
	for _, d := range diags {
		if strings.TrimSpace(d.Message) == "" {
			continue
		}
		dist := d.Line - cursorLine
		if dist < 0 {
			dist = -dist
		}
		sev := 2
		switch strings.ToLower(d.Severity) {
		case "error":
			sev = 0
		case "warning":
			sev = 1
		}
		list = append(list, scored{d: d, dist: dist, sev: sev})
	}
	if len(list) == 0 {
		return ""
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].sev != list[j].sev {
			return list[i].sev < list[j].sev
		}
		if list[i].dist != list[j].dist {
			return list[i].dist < list[j].dist
		}
		return list[i].d.Line < list[j].d.Line
	})
	var b strings.Builder
	written := 0
	for _, item := range list {
		if written >= maxItems {
			break
		}
		msg := strings.TrimSpace(strings.ReplaceAll(item.d.Message, "\n", " "))
		if len(msg) > 200 {
			msg = truncateUTF8Bytes(msg, 200) + "…"
		}
		sev := item.d.Severity
		if sev == "" {
			sev = "error"
		}
		src := ""
		if item.d.Source != "" {
			src = " (" + item.d.Source + ")"
		}
		line := fmt.Sprintf("L%d [%s]%s: %s\n", item.d.Line+1, sev, src, msg)
		if b.Len()+len(line) > maxChars && b.Len() > 0 {
			break
		}
		b.WriteString(line)
		written++
	}
	return strings.TrimRight(b.String(), "\n")
}

// NeighborFile is another open tab in the same project that may hold related
// types, signatures, or call sites.
type NeighborFile struct {
	Path string
	Text string
}

// RelatedSnippet is a high-overlap window extracted from a NeighborFile.
type RelatedSnippet struct {
	Path      string
	StartLine int
	Text      string
	Score     float64
}

// SelectRelatedSnippets slides a 30-line window (step 15) across neighbor files
// and returns the top-K windows with highest Jaccard identifier similarity to
// queryText, staying within maxChars.
func SelectRelatedSnippets(queryText string, neighbors []NeighborFile, maxSnippets, maxChars int) []RelatedSnippet {
	if len(neighbors) == 0 || strings.TrimSpace(queryText) == "" {
		return nil
	}
	if maxSnippets <= 0 {
		maxSnippets = 3
	}
	if maxChars <= 0 {
		maxChars = 2400
	}
	queryTokens := identifierSet(queryText)
	if len(queryTokens) == 0 {
		return nil
	}
	const (
		windowLines = 30
		stepLines   = 15
		minScore    = 0.06
	)
	var candidates []RelatedSnippet
	for _, file := range neighbors {
		if file.Path == "" || strings.TrimSpace(file.Text) == "" {
			continue
		}
		lines := Lines(file.Text)
		if len(lines) == 0 {
			continue
		}
		var best RelatedSnippet
		for start := 0; start < len(lines); start += stepLines {
			end := start + windowLines
			if end > len(lines) {
				end = len(lines)
			}
			chunk := strings.TrimSpace(strings.Join(lines[start:end], "\n"))
			if chunk == "" {
				continue
			}
			score := jaccard(queryTokens, identifierSet(chunk))
			if score > best.Score {
				best = RelatedSnippet{
					Path:      file.Path,
					StartLine: start,
					Text:      chunk,
					Score:     score,
				}
			}
			if end == len(lines) {
				break
			}
		}
		if best.Score >= minScore {
			candidates = append(candidates, best)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Score != candidates[j].Score {
			return candidates[i].Score > candidates[j].Score
		}
		return candidates[i].Path < candidates[j].Path
	})
	var out []RelatedSnippet
	total := 0
	for _, cand := range candidates {
		if len(out) >= maxSnippets {
			break
		}
		if total+len(cand.Text) > maxChars {
			remain := maxChars - total
			if remain < 120 {
				break
			}
			cand.Text = truncateUTF8Bytes(cand.Text, remain)
			if cand.Text == "" {
				break
			}
		}
		out = append(out, cand)
		total += len(cand.Text)
	}
	return out
}

// RenderRelatedSnippets formats snippets for an XML-tagged NES prompt.
func RenderRelatedSnippets(snippets []RelatedSnippet) string {
	if len(snippets) == 0 {
		return ""
	}
	var b strings.Builder
	for i, s := range snippets {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "--- %s (L%d) ---\n%s\n", s.Path, s.StartLine+1, s.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}

// FormatRelatedComments prefixes a FIM prompt with commented related snippets
// so continuation models see cross-file types and symbols.
func FormatRelatedComments(comment string, snippets []RelatedSnippet, maxChars int) string {
	if len(snippets) == 0 {
		return ""
	}
	if comment == "" {
		comment = "//"
	}
	if maxChars <= 0 {
		maxChars = 1600
	}
	var b strings.Builder
	for _, s := range snippets {
		header := fmt.Sprintf("%s Related file: %s\n", comment, s.Path)
		if b.Len()+len(header) > maxChars {
			break
		}
		b.WriteString(header)
		for _, line := range strings.Split(s.Text, "\n") {
			entry := comment + " " + line + "\n"
			if b.Len()+len(entry) > maxChars {
				return b.String()
			}
			b.WriteString(entry)
		}
	}
	return b.String()
}

// NextWordPrefix returns the leading word-sized chunk of suggestion for
// partial accept (⌘→): leading whitespace + one identifier or punctuation run,
// or up to the first newline if the suggestion starts with a line break.
func NextWordPrefix(suggestion string) string {
	if suggestion == "" {
		return ""
	}
	runes := []rune(suggestion)
	i := 0
	if runes[0] == '\n' {
		i = 1
		for i < len(runes) && (runes[i] == ' ' || runes[i] == '\t') {
			i++
		}
		if i < len(runes) && runes[i] != '\n' {
			if isIdentRune(runes[i]) {
				for i < len(runes) && isIdentRune(runes[i]) {
					i++
				}
			} else {
				i++
			}
		}
		return string(runes[:i])
	}
	for i < len(runes) && (runes[i] == ' ' || runes[i] == '\t') {
		i++
	}
	if i >= len(runes) {
		return suggestion
	}
	if runes[i] == '\n' {
		if i > 0 {
			return string(runes[:i])
		}
		return "\n"
	}
	if isIdentRune(runes[i]) {
		for i < len(runes) && isIdentRune(runes[i]) {
			i++
		}
		return string(runes[:i])
	}
	for i < len(runes) && !isIdentRune(runes[i]) && runes[i] != ' ' && runes[i] != '\t' && runes[i] != '\n' {
		i++
	}
	return string(runes[:i])
}

func isIdentRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func identifierSet(text string) map[string]struct{} {
	set := make(map[string]struct{}, 64)
	start := -1
	flush := func(stop int) {
		if start < 0 {
			return
		}
		if stop-start >= 3 {
			tok := text[start:stop]
			if !isCommonKeyword(tok) {
				set[tok] = struct{}{}
			}
		}
		start = -1
	}
	for i, r := range text {
		ident := r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
		if ident {
			if start < 0 {
				start = i
			}
			continue
		}
		flush(i)
	}
	flush(len(text))
	return set
}

// truncateUTF8Bytes cuts s to at most maxBytes without splitting a rune.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	union := len(a) + len(b) - inter
	return float64(inter) / float64(union)
}

func isCommonKeyword(tok string) bool {
	switch tok {
	case "the", "and", "for", "return", "func", "var", "const", "type", "struct",
		"import", "package", "nil", "true", "false", "err", "error", "string",
		"int", "bool", "if", "else", "def", "class", "let", "function", "from",
		"export", "default", "async", "await", "this", "self", "null", "void":
		return true
	}
	return false
}
