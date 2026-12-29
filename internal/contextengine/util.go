package contextengine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// EstimateTokens is a conservative, dependency-free token estimate: ASCII
// text is counted at four characters per token, non-ASCII code points at one
// token each. It is only used for budgeting and reporting estimated savings,
// never presented as actual provider billing.
func EstimateTokens(s string) int {
	var ascii, nonASCII int
	for _, r := range s {
		if r < 0x80 {
			ascii++
		} else {
			nonASCII++
		}
	}
	return (ascii+3)/4 + nonASCII
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func shortHash(s string, n int) string {
	h := sha256Hex(s)
	if n > len(h) {
		n = len(h)
	}
	return h[:n]
}

func randomHex(n int) string {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is fatal for route security; fall back to a
		// high-entropy-ish value rather than returning an empty token.
		return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%p", b))))[:n]
	}
	return hex.EncodeToString(b)[:n]
}

// splitLines returns logical lines without a trailing empty element for a
// final newline. Carriage returns are preserved inside the line text.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	trimmed := strings.TrimSuffix(s, "\n")
	lines := strings.Split(trimmed, "\n")
	return lines
}

func snippet(line, needle string) string {
	const radius = 80
	lower := strings.ToLower(line)
	idx := strings.Index(lower, needle)
	if idx < 0 {
		idx = 0
	}
	// Work on runes so a match near multibyte text does not split a code point.
	runes := []rune(line)
	idxRunes := utf8.RuneCountInString(lower[:idx])
	start := idxRunes - radius
	if start < 0 {
		start = 0
	}
	end := idxRunes + utf8.RuneCountInString(needle) + radius
	if end > len(runes) {
		end = len(runes)
	}
	out := string(runes[start:end])
	out = strings.ReplaceAll(out, "\r", "")
	out = strings.ReplaceAll(out, "\t", " ")
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

func encodePlan(p plan) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodePlan(raw string) (plan, error) {
	var p plan
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return plan{}, err
	}
	return p, nil
}

const (
	summaryFirstChars = 600
	summaryLastChars  = 600
	summaryMaxErrors  = 8
	summaryLineChars  = 200
)

// makeSummary builds the compact replacement shown to the model in place of a
// folded tool result. It always includes the reference needed to recover the
// full text with context_read.
func makeSummary(ref, raw string) string {
	lines := splitLines(raw)
	var b strings.Builder
	fmt.Fprintf(&b, "[context-engine] Older tool output folded into ref=%s (chars=%d lines=%d).", ref, utf8.RuneCountInString(raw), len(lines))
	if first := headTail(raw, true, summaryFirstChars); first != "" {
		b.WriteString("\nFirst:\n")
		b.WriteString(first)
	}
	if errs := errorLines(lines); len(errs) > 0 {
		b.WriteString("\nError lines:\n")
		for _, line := range errs {
			b.WriteString(truncateRunes(line, summaryLineChars))
			b.WriteByte('\n')
		}
	}
	// Surface decisions and constraints buried between the excerpts.
	if len(lines) > 8 {
		count := 0
		for _, line := range lines[4 : len(lines)-4] {
			lower := strings.ToLower(line)
			for _, term := range []string{"decision", "must ", "todo", "constraint", "requirement", "决定", "必须", "禁止", "约束", "待办", "结论"} {
				if strings.Contains(lower, term) {
					b.WriteString("\n• " + truncateRunes(strings.TrimSpace(line), summaryLineChars))
					count++
					break
				}
			}
			if count == 4 {
				break
			}
		}
	}
	last := headTail(raw, false, summaryLastChars)
	if len(lines) == 1 && utf8.RuneCountInString(raw) > summaryLineChars {
		last = tailText(raw, summaryLineChars)
	}
	if last != "" && !strings.HasSuffix(b.String(), last) {
		b.WriteString("\nLast:\n")
		b.WriteString(last)
	}
	fmt.Fprintf(&b, "\nUse context_read(ref=%q) for the original (paginated by lines); context_search searches only this session. Read originals and proactively consolidate related refs with context_compress.", ref)
	return b.String()
}

func headTail(raw string, head bool, maxChars int) string {
	lines := splitLines(raw)
	if len(lines) == 0 {
		return ""
	}
	var picked []string
	if head {
		for _, line := range lines {
			if len(strings.TrimSpace(line)) == 0 {
				continue
			}
			picked = append(picked, truncateRunes(line, summaryLineChars))
			if len(picked) >= 4 {
				break
			}
		}
	} else {
		for i := len(lines) - 1; i >= 0 && len(picked) < 4; i-- {
			if len(strings.TrimSpace(lines[i])) == 0 {
				continue
			}
			picked = append([]string{truncateRunes(lines[i], summaryLineChars)}, picked...)
		}
	}
	out := strings.Join(picked, "\n")
	return truncateRunes(out, maxChars)
}

func errorLines(lines []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range lines {
		lower := strings.ToLower(line)
		if !strings.Contains(lower, "error") && !strings.Contains(lower, "fail") &&
			!strings.Contains(lower, "panic") && !strings.Contains(lower, "fatal") &&
			!strings.Contains(lower, "exception") && !strings.Contains(lower, "traceback") {
			continue
		}
		t := strings.TrimSpace(line)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) >= summaryMaxErrors {
			break
		}
	}
	return out
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
