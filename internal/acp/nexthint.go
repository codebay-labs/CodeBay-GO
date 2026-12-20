package acp

import (
	"strings"
	"unicode/utf8"
)

// NextHintMarker tags the hidden instruction appended to ordinary Agent prompts
// so session load replays can strip it without touching visible user text.
const NextHintMarker = "[codebay:next-hint]"

// NextHintPromptInstruction asks an ACP agent to emit an optional hidden
// [[next:...]] suggestion at the end of its reply.
const NextHintPromptInstruction = NextHintMarker + " 回复末尾可附单独一行隐藏标签 [[next:8-28字建议用户下一步直接发送的指令]]（该行会自动隐藏，不会显示给用户；若无需下一步建议则省略）。"

const (
	nextHintPrefixASCII = "[[next:"
	nextHintPrefixWide  = "[[next："
	nextHintScanMax     = 240
	nextHintMaxRunes    = 120
)

// AppendNextHintInstruction attaches the hidden next-step hint directive to a
// normal user prompt while leaving empty text and slash commands untouched.
func AppendNextHintInstruction(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") {
		return text
	}
	return text + "\n\n" + NextHintPromptInstruction
}

// StripNextHintInstruction removes an appended NextHintMarker instruction
// block from a user prompt (used when replaying stored provider history).
func StripNextHintInstruction(text string) string {
	idx := strings.Index(text, NextHintMarker)
	if idx < 0 {
		return text
	}
	before := text[:idx]
	afterIdx := strings.IndexByte(text[idx:], '\n')
	after := ""
	if afterIdx >= 0 {
		after = text[idx+afterIdx:]
	}
	joined := strings.TrimRight(before, " \t\r\n")
	if trimmedAfter := strings.TrimLeft(after, " \t\r\n"); trimmedAfter != "" {
		if joined != "" {
			joined += "\n" + trimmedAfter
		} else {
			joined = trimmedAfter
		}
	}
	return joined
}

// StripNextHintTags removes all [[next:...]] tags outside fenced code blocks
// and inline code spans.
func StripNextHintTags(text string) string {
	cleaned, _, _ := ExtractNextHint(text, false)
	return cleaned
}

// ExtractNextHint removes [[next:...]] suggestion tags outside fenced code
// blocks and inline code spans, returning the cleaned text and the last
// non-empty suggestion. When streaming is true, trailing unclosed [[next: tags
// and partial prefix lines are withheld so raw markup never flashes in UI.
func ExtractNextHint(text string, streaming bool) (cleaned, hint string, found bool) {
	if text == "" {
		return "", "", false
	}
	if !strings.Contains(text, "[") {
		return text, "", false
	}

	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	fenced := false
	fenceChar := byte(0)
	fenceLen := 0
	modified := false

	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if ch, n, ok := parseFence(trimmed); ok {
			if !fenced {
				fenced = true
				fenceChar = ch
				fenceLen = n
			} else if ch == fenceChar && n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
				fenced = false
				fenceChar = 0
				fenceLen = 0
			}
			out = append(out, line)
			continue
		}
		if fenced {
			out = append(out, line)
			continue
		}

		isLast := i == len(lines)-1
		newLine, lineHint, lineFound, dropLine, lineModified := processNextHintLine(line, streaming && isLast)
		if lineModified {
			modified = true
		}
		if lineFound {
			hint = lineHint
			found = true
		}
		if dropLine {
			continue
		}
		out = append(out, newLine)
	}

	if !modified && !found {
		return text, "", false
	}
	cleaned = strings.Join(out, "\n")
	if modified {
		cleaned = strings.TrimRight(cleaned, " \t\r\n")
		if strings.TrimSpace(text) != "" && strings.TrimLeft(text, " \t\r\n") != "" && strings.HasPrefix(text, "\n") {
			// Preserve intentional leading newlines when only trailing tags were stripped.
		} else if !strings.HasPrefix(strings.TrimLeft(text, " \t"), "\n") {
			// Only trim leading blank lines created by removing a standalone leading tag.
			if len(out) > 0 && strings.TrimSpace(lines[0]) != "" && strings.TrimSpace(cleaned) != "" && strings.HasPrefix(cleaned, "\n") {
				cleaned = strings.TrimLeft(cleaned, "\n")
			}
		}
	}
	return cleaned, hint, found
}

func parseFence(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	return ch, n, true
}

func processNextHintLine(line string, holdPartial bool) (out, hint string, found, dropLine, modified bool) {
	var b strings.Builder
	b.Grow(len(line))

	inCode := false
	codeTicks := 0
	hadOriginalContent := strings.TrimSpace(line) != ""
	i := 0
	for i < len(line) {
		if line[i] == '`' {
			ticks := 0
			for i+ticks < len(line) && line[i+ticks] == '`' {
				ticks++
			}
			if !inCode {
				inCode = true
				codeTicks = ticks
			} else if ticks == codeTicks {
				inCode = false
				codeTicks = 0
			}
			b.WriteString(line[i : i+ticks])
			i += ticks
			continue
		}
		if !inCode {
			if prefixLen := matchNextHintPrefix(line[i:]); prefixLen > 0 {
				rest := line[i+prefixLen:]
				if endRel := strings.Index(rest, "]]"); endRel >= 0 {
					rawBody := rest[:endRel]
					if cleanedHint := cleanNextHintText(rawBody); cleanedHint != "" {
						hint = cleanedHint
						found = true
					}
					modified = true
					i += prefixLen + endRel + 2
					continue
				}
				if holdPartial && len(line[i:]) <= nextHintScanMax {
					modified = true
					break
				}
			}
		}
		b.WriteByte(line[i])
		i++
	}

	out = b.String()
	if holdPartial && !inCode {
		trimmedRight := strings.TrimLeft(out, " \t")
		if trimmedRight != "" && isPartialNextHintPrefix(trimmedRight) {
			idx := strings.Index(out, trimmedRight)
			if idx >= 0 {
				out = out[:idx]
				modified = true
			}
		}
	}

	if modified && hadOriginalContent && strings.TrimSpace(out) == "" {
		return "", hint, found, true, true
	}
	return out, hint, found, false, modified
}

func matchNextHintPrefix(s string) int {
	if len(s) >= len(nextHintPrefixASCII) && strings.EqualFold(s[:len(nextHintPrefixASCII)], nextHintPrefixASCII) {
		return len(nextHintPrefixASCII)
	}
	if len(s) >= len(nextHintPrefixWide) && strings.EqualFold(s[:len(nextHintPrefixWide)], nextHintPrefixWide) {
		return len(nextHintPrefixWide)
	}
	return 0
}

func isPartialNextHintPrefix(s string) bool {
	lower := strings.ToLower(s)
	return (len(lower) < len(nextHintPrefixASCII) && strings.HasPrefix(nextHintPrefixASCII, lower)) ||
		(len(lower) < len(nextHintPrefixWide) && strings.HasPrefix(nextHintPrefixWide, lower))
}

func cleanNextHintText(raw string) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	s = trimMatchingQuotes(s)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if utf8.RuneCountInString(s) > nextHintMaxRunes {
		r := []rune(s)
		return strings.TrimSpace(string(r[:nextHintMaxRunes]))
	}
	return s
}

func trimMatchingQuotes(s string) string {
	pairs := [][2]string{
		{`"`, `"`},
		{`'`, `'`},
		{`“`, `”`},
		{`‘`, `’`},
	}
	for {
		changed := false
		for _, p := range pairs {
			if len(s) >= len(p[0])+len(p[1]) && strings.HasPrefix(s, p[0]) && strings.HasSuffix(s, p[1]) {
				s = strings.TrimSpace(s[len(p[0]) : len(s)-len(p[1])])
				changed = true
			}
		}
		if !changed {
			return s
		}
	}
}
