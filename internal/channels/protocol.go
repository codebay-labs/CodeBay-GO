package channels

import (
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/policy"
)

// ExtractMentions finds all distinct enabled members referenced as @handle or
// @displayName in text, ignoring occurrences inside fenced code blocks and
// inline code spans and skipping self so a member never triggers itself.
func ExtractMentions(text string, members []Member, selfHandle string) []Member {
	var out []Member
	seen := make(map[string]bool)
	for _, hit := range MentionRanges(text, members, selfHandle) {
		m := members[hit.MemberIndex]
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	return out
}

// MentionRange indexes the original UTF-8 text in bytes, including the @.
type MentionRange struct {
	Start, End, MemberIndex int
}

// MentionRanges keeps repeated mentions in source order for inline editing.
func MentionRanges(text string, members []Member, selfHandle string) []MentionRange {
	return mentionRanges(text, members, selfHandle, false)
}

func mentionRanges(text string, members []Member, selfHandle string, includeDisabled bool) []MentionRange {
	if !strings.Contains(text, "@") {
		return nil
	}
	selfNorm := strings.ToLower(NormalizeHandle(selfHandle))
	selfID := ""
	if selfNorm != "" {
		for _, m := range members {
			if strings.EqualFold(NormalizeHandle(m.Handle), selfNorm) {
				selfID = m.ID
				break
			}
		}
		if selfID == "" {
			for _, m := range members {
				if strings.EqualFold(NormalizeHandle(m.DisplayName), selfNorm) {
					selfID = m.ID
					break
				}
			}
		}
	}

	// Sort all candidate tokens (both Handle and DisplayName) longest-first so
	// "@remote-api-helper" matches before "@remote-api" and "@Claude Code"
	// matches before a shorter "@Claude" alias.
	type candidate struct {
		index int
		lower string
	}
	cands := make([]candidate, 0, len(members)*2)
	for idx, m := range members {
		if selfID != "" && m.ID == selfID {
			continue
		}
		addHandle := func(raw string) {
			h := NormalizeHandle(raw)
			if h == "" {
				return
			}
			lh := strings.ToLower(h)
			if lh == selfNorm {
				return
			}
			cands = append(cands, candidate{index: idx, lower: lh})
		}
		addDisplayName := func(raw string) {
			// Display names are human labels (for example "Claude Code"), so
			// keep interior spaces instead of normalizing them like handles.
			h := strings.TrimSpace(raw)
			if h == "" {
				return
			}
			lh := strings.ToLower(h)
			if lh == selfNorm {
				return
			}
			cands = append(cands, candidate{index: idx, lower: lh})
		}
		addHandle(m.Handle)
		if !strings.EqualFold(strings.TrimSpace(m.DisplayName), strings.TrimSpace(m.Handle)) {
			addDisplayName(m.DisplayName)
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if len(cands[i].lower) != len(cands[j].lower) {
			return len(cands[i].lower) > len(cands[j].lower)
		}
		a, b := members[cands[i].index], members[cands[j].index]
		if a.Enabled != b.Enabled {
			return a.Enabled
		}
		return a.ID < b.ID
	})

	var out []MentionRange
	for i := 0; i < len(text); i++ {
		if text[i] == '`' {
			if end := codeSegmentEnd(text, i); end > i {
				i = end - 1
				continue
			}
		}
		if text[i] != '@' || (i > 0 && isHandlePart(rune(text[i-1]))) {
			continue
		}
		for _, cand := range cands {
			end := i + 1
			for _, want := range cand.lower {
				r, size := utf8.DecodeRuneInString(text[end:])
				if size == 0 || unicode.ToLower(r) != want {
					end = 0
					break
				}
				end += size
			}
			if end == 0 || (end < len(text) && isHandlePart(rune(text[end]))) {
				continue
			}
			// A longer disabled alias still consumes the token. Do not turn
			// it into a mention of a different member sharing its prefix.
			if includeDisabled || members[cand.index].Enabled {
				out = append(out, MentionRange{Start: i, End: end, MemberIndex: cand.index})
			}
			i = end - 1
			break
		}
	}
	return out
}

func codeSegmentEnd(s string, i int) int {
	if strings.HasPrefix(s[i:], "```") {
		if end := strings.Index(s[i+3:], "```"); end >= 0 {
			return i + 6 + end
		}
		return len(s)
	}
	if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
		return i + 2 + end
	}
	return i
}

// stripCodeSegments replaces fenced and inline code with spaces.
func stripCodeSegments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			if end := codeSegmentEnd(s, i); end > i {
				b.WriteByte(' ')
				i = end - 1
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// isHandlePart reports whether r can continue a handle or an email local part.
// Only ASCII counts: Chinese has no word spaces, so treating 汉字 as handle
// characters silently killed "请@Mac编译" and "完成后@开发主力" — the @ never
// woke anyone. Emails like foo@bar are still refused because they are ASCII.
func isHandlePart(r rune) bool {
	return r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-')
}

// PromptContextHeader is the first line of every channel member's initial prompt.
const PromptContextHeader = "[CodeBay Channel Context]"

// PromptRecentHeader is the section header used for channel message deltas.
const PromptRecentHeader = "[Recent Channel Messages]"

// promptTopicMetaHintPrefix is the first-turn system hint prefix used when the
// roster header is omitted on an already-warm session.
const promptTopicMetaHintPrefix = "[First message in this topic]"

// promptLeadWarmHint repeats the lead's dispatch duty on a warm session, where
// the roster (and the full Lead Router block) is not re-injected.
const promptLeadWarmHint = "[Lead Router] You are the coordinator only. Briefly communicate with the user, route tasks and follow-ups to specialists, track progress, and summarize confirmed results. Never execute concrete work, run commands, edit files, build, test, investigate implementation details, or publish deliverables yourself. Use channel collaboration tools; cite the original message. If no eligible specialist is available, say so and ask the user; never take over."

// IsChannelSessionTitle reports whether an indexed agent session title matches
// a CodeBay channel prompt header (fallback for sessions created before
// channel_known_sessions tracking or scanned on a remote host).
func IsChannelSessionTitle(title string) bool {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return false
	}
	return strings.HasPrefix(trimmed, "[CodeBay 频道协作上下文") ||
		strings.HasPrefix(trimmed, "[最新频道消息 / Recent Channel Messages]") ||
		strings.HasPrefix(trimmed, "[系统提示] 这是本话题的首条消息") ||
		strings.HasPrefix(trimmed, "[CodeBay Channel Instructions]") ||
		strings.HasPrefix(trimmed, "[Lead Router]") ||
		strings.HasPrefix(trimmed, PromptContextHeader) ||
		strings.HasPrefix(trimmed, "[Channel Rules]") ||
		strings.HasPrefix(trimmed, "[Topic Protocol]") ||
		strings.HasPrefix(trimmed, PromptRecentHeader) ||
		strings.HasPrefix(trimmed, "[话题协作协议") || strings.HasPrefix(trimmed, "[频道协作规则") ||
		strings.HasPrefix(trimmed, promptTopicMetaHintPrefix)
}

// oneLineNote keeps a skill's description to one readable line: it is a routing
// hint in a roster, not the skill's manual.
func oneLineNote(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return s
}

// BuildPrompt formats the prompt sent to one channel member inside a specific
// topic. When includeRoster is true (first turn in this topic, session reset,
// or after channel/member configuration changed), it prepends the channel &
// topic context, the member's own persona/role/skills, and the full member
// roster with @mention handoff rules. states carries each member's live runtime
// state so the roster can say who is mid-turn rather than leaving the reader to
// guess from whether a reply happens to be present. When requestTopicMeta is
// true, it also asks the responding member to emit a hidden [[topic:kind|title]]
// line at the start of its reply so the topic title and category auto-refine
// without any separate AI service.
func BuildPrompt(ch Channel, topic Topic, self Member, delta []Message, states map[string]MemberState, includeRoster, requestTopicMeta bool) string {
	return buildTurnPrompt(ch, topic, self, delta, states, includeRoster, requestTopicMeta, true, "")
}

const historyMessageRunes = 2000

// Bound only incidental history. Recent messages get first use of the
// budget, then the selected messages are emitted in publication order.
func boundedTurnHistory(msgs []Message, work WorkTurn) []Message {
	remaining := 12000
	start := len(msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.ID != work.Trigger && msg.ID != work.Root {
			if remaining <= 0 {
				continue
			}
			limit := min(remaining, historyMessageRunes)
			n := utf8.RuneCountInString(msg.Text)
			if n > limit {
				msg.Text = string([]rune(msg.Text)[:limit-1]) + "…"
				n = limit
			}
			remaining -= n
		}
		start--
		msgs[start] = msg
	}
	return msgs[start:]
}

func buildTurnPrompt(ch Channel, topic Topic, self Member, delta []Message, states map[string]MemberState, includeRoster, requestTopicMeta, includeRules bool, workspace string) string {
	var b strings.Builder
	isLead := ch.IsCoordinator(self)

	if includeRoster {
		b.WriteString(PromptContextHeader + "\n")
		if ch.IsDM() {
			fmt.Fprintf(&b, "Conversation: 1v1 direct message (%s)\n", ch.Name)
		} else {
			fmt.Fprintf(&b, "Channel: #%s (project: %s)\n", ch.Name, ch.ProjectKey)
			if topic.Title != "" && (topic.ParentMsgID == 0 || ch.Collaboration.SharedChatEnabled()) {
				fmt.Fprintf(&b, "Topic: [%s] %s\n", NormalizeTopicKind(topic.Kind), topic.Title)
			}
			if tdesc := strings.TrimSpace(topic.Description); tdesc != "" {
				fmt.Fprintf(&b, "Background: %s\n", tdesc)
			}
		}

		b.WriteString("\n[Your Identity]\n")
		fmt.Fprintf(&b, "- Name: %s (@%s)\n", self.Label(), NormalizeHandle(self.Handle))
		fmt.Fprintf(&b, "- Environment: %s\n", formatEndpoint(self.Remote, self.WorkDir))
		if role := strings.TrimSpace(self.Role); role != "" && !isLead {
			fmt.Fprintf(&b, "- Responsibilities: %s\n", role)
		}
		switch {
		case isLead:
			b.WriteString("- Coordination only: use channel state, task records and member reports, not execution skills.\n")
		case self.EffectiveSkillMode() == SkillAuto:
			b.WriteString("- Discover skills in this environment and use them as needed.\n")
		case self.EffectiveSkillMode() == SkillManual:
			if len(self.Skills) > 0 {
				fmt.Fprintf(&b, "- Prefer these installed skills: %s\n", strings.Join(self.Skills, ", "))
			}
		}
		if isLead {
			b.WriteString("- Role: coordinator (not an execution candidate)\n")
		} else if role := NormalizeRoleKind(self.RoleKind); role != "" {
			fmt.Fprintf(&b, "- Role: %s (%s)\n", role, NormalizeMemberKind(self.Kind))
		}
		if persona := strings.TrimSpace(self.Persona); persona != "" {
			fmt.Fprintf(&b, "- Persona preferences (subject to channel rules and execution limits): %s\n", persona)
		}
		switch {
		case isLead:
		case NormalizeMemberKind(self.Kind) == MemberDesign:
			b.WriteString("- " + DesignPersonaNote + "\n")
		case NormalizeMemberKind(self.Kind) == MemberJudge:
			b.WriteString("- " + JudgePersonaNote + "\n")
		}
		// An un-@'d user message lands on the lead, and is usually a follow-up to
		// work another member already owns. Left unsaid, the lead does the work
		// itself and the owner never hears the new requirement.
		if isLead {
			b.WriteString("\n" + promptLeadWarmHint + "\nFor new work use member_dispatch(assign_review) when a return report is useful and allowed; use followup for the existing owner. For progress requests, consult channel records first. Never claim success until actual member reports support it. Direct mode forbids delegation; ask the user to @ a specialist.\n")
		}
		// Prohibitions come after the persona on purpose: a persona is a soft
		// preference and must never read as permission to cross a hard rule.
		if notes := promptPolicies(ch.Policies, self.Remote); notes != "" {
			b.WriteString("\n" + notes + "\n")
		}
		if means := strings.TrimSpace(topic.DoneMeans); means != "" {
			b.WriteString("\n[Definition of done]\n")
			b.WriteString("- " + means + "\n")
			if topic.HasVerify() {
				fmt.Fprintf(&b, "- The system verifies completion on %s with `%s`. A self-report is insufficient.\n",
					promptHost(topic.VerifyRemote), strings.TrimSpace(topic.VerifyCommand))
			}
		}

		b.WriteString("\n[Channel Roster]\n")
		enabledCount := 0
		disabledCount := 0
		for _, m := range ch.Members {
			if m.Enabled {
				enabledCount++
			} else {
				disabledCount++
			}
		}
		fmt.Fprintf(&b, "- %d members including you (%d enabled, %d disabled). This complete roster supersedes history and old roles.\n", len(ch.Members), enabledCount, disabledCount)
		otherCount := 0
		for _, m := range ch.Members {
			if m.ID == self.ID || !m.Enabled {
				continue
			}
			otherCount++
			if !strings.EqualFold(m.Label(), m.Handle) {
				fmt.Fprintf(&b, "- @%s (handle @%s | %s | %s)", m.Label(), NormalizeHandle(m.Handle), m.AgentKind, formatEndpointShort(m.Remote, m.WorkDir))
			} else {
				fmt.Fprintf(&b, "- @%s (%s | %s)", NormalizeHandle(m.Handle), m.AgentKind, formatEndpointShort(m.Remote, m.WorkDir))
			}
			state := states[m.ID]
			if state == "" {
				state = MemberIdle
			}
			fmt.Fprintf(&b, " | Status: %s", state)
			if ch.IsCoordinator(m) {
				b.WriteString(" | Role: coordinator (communication and routing only)")
			} else if trade := NormalizeRoleKind(m.RoleKind); trade != "" {
				fmt.Fprintf(&b, " | Role: %s", trade)
			}
			if role := strings.TrimSpace(m.Role); role != "" && !ch.IsCoordinator(m) {
				fmt.Fprintf(&b, " — Responsibilities: %s", role)
			}
			if names := m.RecommendedSkills(); len(names) > 0 && !ch.IsCoordinator(m) {
				fmt.Fprintf(&b, " | Recommended skills: %d", len(names))
				if m.EffectiveSkillMode() == SkillManual && len(names) <= 4 {
					fmt.Fprintf(&b, " (%s)", strings.Join(names, ", "))
				}
			}
			b.WriteByte('\n')
		}
		if otherCount == 0 {
			b.WriteString("- No other enabled members.\n")
		}
		var disabledNames []string
		for _, m := range ch.Members {
			if m.ID == self.ID || m.Enabled {
				continue
			}
			label := m.Label()
			if trade := NormalizeRoleKind(m.RoleKind); trade != "" {
				label += " (" + string(trade) + ")"
			}
			disabledNames = append(disabledNames, label)
		}
		if len(disabledNames) > 0 {
			fmt.Fprintf(&b, "- Disabled members (do not mention or assign, reroute to active members): %s\n", strings.Join(disabledNames, ", "))
		} else {
			b.WriteString("- Disabled members: none.\n")
		}
		b.WriteString("- Members missing from this roster were removed. Do not mention them or list them as disabled.\n")

		b.WriteString("\n---\n\n")
	} else if isLead {
		b.WriteString(promptLeadWarmHint + "\n\n")
	}
	if requestTopicMeta {
		b.WriteString(promptTopicMetaHintPrefix + " Start your reply with one hidden line [[topic:kind|title]]. Use feature, bug, investigate or general and a concise task title (6-14 characters) in the user's language; summarize the purpose, never use a URL, filesystem path, or repository tree fragment as the title.\n\n")
	}
	if includeRules {
		if ch.IsDM() {
			b.WriteString(groupInstructions)
		}
		b.WriteString(ch.rulesText())
	}
	if workspace != "" {
		b.WriteString(workspace + "\n")
	}
	b.WriteString(PromptRecentHeader + "\n")
	for _, msg := range delta {
		who := formatSender(msg)
		text := strings.TrimSpace(msg.Text)
		if text == "" && len(msg.Images) > 0 {
			text = fmt.Sprintf("[Images x%d]", len(msg.Images))
		}
		if text == "" {
			continue
		}
		if msg.SenderType == SenderUser && len(msg.Mentions) > 0 && !strings.Contains(text, "@") {
			var tags []string
			for _, h := range msg.Mentions {
				if m, ok := ch.MemberByHandle(h); ok {
					tags = append(tags, "@"+m.Label())
				} else {
					tags = append(tags, "@"+h)
				}
			}
			text = strings.Join(tags, " ") + " " + text
		}
		if msg.ID > 0 {
			fmt.Fprintf(&b, "#%d ", msg.ID)
		}
		if msg.SenderType == SenderUser && msg.TriggerID > 0 && ch.Collaboration.SharedChatEnabled() {
			fmt.Fprintf(&b, "[Reply to #%d] ", msg.TriggerID)
		}
		fmt.Fprintf(&b, "%s:\n%s\n\n", who, text)
	}
	if isLead {
		b.WriteString("Coordinate this request; keep the user informed briefly. Assign actual work to specialists.")
	} else if workspace != "" && ch.Collaboration.SharedWorkspaceEnabled() && ch.Collaboration.IncrementalReportEnabled() {
		fmt.Fprintf(&b, "As %s, handle only the triggering task. Use other messages for context. Report results, verification and open issues.", self.Label())
	} else {
		fmt.Fprintf(&b, "Respond to this task as %s.", self.Label())
	}
	return b.String()
}

// InferTopicMeta derives an immediate, clean topic title and TopicKind from a
// user's first message so creating a topic needs zero manual form entry.
func InferTopicMeta(text string, members []Member) (title string, kind TopicKind) {
	cleaned := stripLeadingMentions(stripTopicMetaTags(text), members)
	lower := strings.ToLower(cleaned)

	kind = classifyTopicKind(lower)
	title = deriveTopicTitle(cleaned)
	if title == "" {
		title = "新话题"
	}
	return title, kind
}

const topicMetaScanLimit = 1024

// removeTopicTag removes text[start:end] (a [[topic:...]] tag). If the tag
// sits alone on a line, the whole line goes too, so the surrounding layout and
// paragraph breaks survive.
func removeTopicTag(text string, start, end int) string {
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if nl := strings.IndexByte(text[end:], '\n'); nl >= 0 {
		lineEnd = end + nl + 1
	}
	before := strings.TrimSpace(text[lineStart:start])
	after := strings.TrimSpace(text[end:min(lineEnd, len(text))])
	if before == "" && after == "" {
		return strings.TrimSpace(text[:lineStart] + text[lineEnd:])
	}
	return strings.TrimSpace(text[:start] + text[end:])
}

// stripTopicMetaTags removes every [[topic:...]] metadata tag from text; used
// before deriving fallback titles so raw protocol markup never reaches a title.
func indexTopicMetaTag(text string) int {
	const prefix = "[[topic:"
	for offset := 0; offset < len(text); {
		i := strings.Index(text[offset:], "[[")
		if i < 0 {
			return -1
		}
		idx := offset + i
		if idx+len(prefix) <= len(text) && strings.EqualFold(text[idx:idx+len(prefix)], prefix) {
			return idx
		}
		offset = idx + 1
	}
	return -1
}

func stripTopicMetaTags(text string) string {
	for {
		idx := indexTopicMetaTag(text)
		if idx < 0 {
			return text
		}
		rel := strings.Index(text[idx:], "]]")
		if rel < 0 {
			return strings.TrimSpace(text[:idx])
		}
		text = removeTopicTag(text, idx, idx+rel+2)
	}
}

// ExtractTopicMetaTag extracts and removes a [[topic:kind|title]] tag emitted
// by a responding ACP member on the first turn of an auto-created topic. The
// tag is honored anywhere near the start of the reply (agents sometimes add a
// short preamble first). While streaming, an incomplete tag within that window
// is withheld so raw markup never flashes in UI.
func ExtractTopicMetaTag(text string) (cleaned, title string, kind TopicKind, found bool) {
	const prefix = "[[topic:"
	idx := indexTopicMetaTag(text)
	if idx < 0 || idx > topicMetaScanLimit || strings.Contains(text[:max(0, idx)], "```") {
		trimmed := strings.TrimLeft(text, " \t\r\n")
		lowerTrimmed := strings.ToLower(trimmed)
		if len(lowerTrimmed) < len(prefix) && strings.HasPrefix(prefix, lowerTrimmed) && lowerTrimmed != "" {
			return "", "", TopicGeneral, false
		}
		return text, "", TopicGeneral, false
	}
	relEnd := strings.Index(text[idx:], "]]")
	if relEnd < 0 {
		// Incomplete tag still streaming (cap guard so malformed output doesn't hide forever).
		tail := text[idx:]
		if len(tail) < 120 && !strings.Contains(tail, "\n") {
			return strings.TrimSpace(text[:idx]), "", TopicGeneral, false
		}
		return text, "", TopicGeneral, false
	}
	body := strings.TrimSpace(text[idx+len(prefix) : idx+relEnd])
	rest := removeTopicTag(text, idx, idx+relEnd+2)

	kindPart, titlePart, hasPipe := strings.Cut(body, "|")
	if !hasPipe {
		kindPart, titlePart, hasPipe = strings.Cut(body, "｜")
	}
	if !hasPipe {
		return rest, "", TopicGeneral, false
	}
	title = strings.TrimSpace(titlePart)
	title = strings.Trim(title, `"'“”‘’《》【】[]`)
	if !validAutoTopicTitle(title) {
		return rest, "", TopicGeneral, false
	}
	title = truncateTitleRunes(title, 22)
	if !validAutoTopicTitle(title) {
		return rest, "", TopicGeneral, false
	}
	switch strings.ToLower(strings.TrimSpace(kindPart)) {
	case "feature", "需求":
		kind = TopicFeature
	case "bug", "故障", "缺陷":
		kind = TopicBug
	case "investigate", "debug", "排查", "查询":
		kind = TopicInvestigate
	default:
		kind = TopicGeneral
	}
	return rest, title, kind, true
}

func stripLeadingMentions(text string, members []Member) string {
	s := strings.TrimSpace(text)
	// Build sorted tokens (Handle + DisplayName) longest-first.
	var tokens []string
	for _, m := range members {
		if h := NormalizeHandle(m.Handle); h != "" {
			tokens = append(tokens, h)
		}
		if d := NormalizeHandle(m.DisplayName); d != "" {
			tokens = append(tokens, d)
		}
	}
	sort.Slice(tokens, func(i, j int) bool { return len(tokens[i]) > len(tokens[j]) })

	for strings.HasPrefix(s, "@") {
		rest := s[1:]
		matched := false
		for _, tok := range tokens {
			if len(rest) >= len(tok) && strings.EqualFold(rest[:len(tok)], tok) {
				s = strings.TrimLeft(rest[len(tok):], " \t,:：，")
				matched = true
				break
			}
		}
		if !matched {
			// Generic fallback: skip first @word token.
			if idx := strings.IndexAny(rest, " \t\n\r,，:："); idx > 0 {
				s = strings.TrimLeft(rest[idx+1:], " \t,:：，")
			} else {
				break
			}
		}
	}
	return strings.TrimSpace(s)
}

func classifyTopicKind(lower string) TopicKind {
	investigateKeys := []string{
		"排查", "定位", "查一下", "查下", "查询", "为什么", "原因", "查日志", "看下日志", "看日志",
		"核对", "查库", "查数据", "测试库", "doris", "mongo", "redash", "trace", "debug", "investigate",
	}
	bugKeys := []string{
		"bug", "报错", "异常", "崩溃", "失败", "修复", "修一下", "修掉", "fix", "error", "panic", "crash",
		"timeout", "超时", "不生效", "无法", "卡死", "死循环", "白屏", "500", "502", "504", "404", "不对",
	}
	featureKeys := []string{
		"需求", "新增", "实现", "加一个", "加上", "添加", "开发", "支持", "优化", "重构", "改造", "升级",
		"设计", "做一个", "接入", "导出", "导入", "feature", "implement", "refactor", "support",
	}

	// Prefer Bug if explicit fix/error terms appear alongside investigate,
	// unless it's purely a query/investigation without fix/error wording.
	hasBug := containsAny(lower, bugKeys)
	hasInv := containsAny(lower, investigateKeys)
	hasFeat := containsAny(lower, featureKeys)

	if hasInv && !strings.Contains(lower, "修复") && !strings.Contains(lower, "fix") && !strings.Contains(lower, "bug") {
		return TopicInvestigate
	}
	if hasBug {
		return TopicBug
	}
	if hasInv {
		return TopicInvestigate
	}
	if hasFeat {
		return TopicFeature
	}
	return TopicGeneral
}

func containsAny(s string, keys []string) bool {
	for _, k := range keys {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// A repository tree, absolute file path or standalone URL is context, not a
// topic name. Keep issue IDs (and normal slash-containing prose) meaningful.
func titlePathToken(token string) bool {
	token = strings.Trim(token, "`'\"<>[]()，,。;；")
	lower := strings.ToLower(token)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(token, "/") || strings.HasPrefix(token, "~/") ||
		strings.HasPrefix(token, "./") || strings.HasPrefix(token, "../") ||
		strings.Contains(token, "/-/") || strings.Contains(token, "\\") {
		return true
	}
	if strings.Count(token, "/") >= 2 {
		return true
	}
	if strings.Contains(token, "/") {
		ext := path.Ext(strings.TrimSuffix(token, "…"))
		return ext != "" && len(ext) < 12
	}
	return false
}

func titleIssueID(token string) string {
	u, err := url.Parse(strings.Trim(token, "`'\"<>[]()，,。;；"))
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && strings.Contains(u.Path, "/browse/") {
		return path.Base(u.Path)
	}
	return ""
}

func titlePathOnly(title string) bool {
	f := strings.Fields(title)
	if len(f) == 0 {
		return false
	}
	for _, word := range f {
		if !titlePathToken(word) {
			return false
		}
	}
	return true
}

func validAutoTopicTitle(title string) bool {
	title = strings.TrimSpace(title)
	if title == "" || titlePathOnly(title) {
		return false
	}
	switch strings.ToLower(title) {
	case "新话题", "默认对话", "未命名话题", "new topic", "untitled", "default conversation":
		return false
	}
	return true
}

func deriveTopicTitle(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// Preserve the traditional title behavior for ordinary requests; only
	// path-prefixed beginnings need a richer first-line fallback.
	first := strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
	fields := strings.Fields(first)
	if len(fields) == 0 || !titlePathToken(fields[0]) {
		return legacyDeriveTopicTitle(s)
	}
	var pathContext string
	var issue string
	for _, line := range strings.SplitN(s, "\n", 10) {
		line = strings.TrimSpace(line)
		for {
			toks := strings.Fields(line)
			if len(toks) == 0 || !titlePathToken(toks[0]) {
				break
			}
			token := toks[0]
			if issue == "" {
				issue = titleIssueID(token)
			}
			if pathContext == "" {
				trimmed := strings.Trim(token, "`'\"<>[]()，,。;；")
				if u, e := url.Parse(trimmed); e == nil && u.Host != "" {
					trimmed = u.Path
				}
				trimmed = strings.TrimRight(trimmed, "/")
				if repo, _, ok := strings.Cut(trimmed, "/-/"); ok {
					trimmed = repo
				}
				pathContext = path.Base(strings.ReplaceAll(trimmed, "\\", "/"))
				if pathContext == "." || pathContext == "/" {
					pathContext = ""
				}
			}
			line = strings.TrimSpace(strings.TrimPrefix(line, token))
		}
		if line == "" {
			continue
		}
		for _, prefix := range []string{"你看看", "你看下", "你看一下", "请看一下", "看一下", "看看", "帮我看看", "帮我看下"} {
			if strings.HasPrefix(line, prefix) {
				line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
				break
			}
		}
		// A long request often starts with the subject, then says "now
		// we need ...". Prefer that subject over truncating the path.
		for _, suffix := range []string{"，我们现在需要", ",我们现在需要", "，我们需要", "，现在需要", "，我现在需要"} {
			if k := strings.Index(line, suffix); k > 0 {
				line = strings.TrimSpace(line[:k])
				break
			}
		}
		line = strings.TrimSuffix(line, "的内容")
		line = strings.TrimSuffix(line, "相关内容")
		if issue != "" {
			line = issue + " " + line
		}
		if title := legacyDeriveTopicTitle(line); validAutoTopicTitle(title) {
			return title
		}
	}
	if issue != "" {
		return truncateTitleRunes(issue, 20)
	}
	if pathContext != "" {
		return truncateTitleRunes(pathContext, 20)
	}
	return ""
}

func legacyDeriveTopicTitle(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// Take first non-empty line.
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			s = line
			break
		}
	}
	// Condense raw http(s) URLs to their meaningful trailing ID/slug (e.g.
	// https://jira.example.com/browse/BUG-13195 -> BUG-13195) so titles don't
	// truncate to useless "https://jira.examp…".
	s = condenseURLsForTitle(s)
	// Strip polite lead-in prefixes so the title starts with the action/topic.
	prefixes := []string{
		"请帮我", "麻烦帮我", "帮忙", "帮我", "麻烦", "请问", "请你", "请",
		"我想要", "我想", "我们需要", "需要",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			rest := strings.TrimSpace(strings.TrimPrefix(s, p))
			if len([]rune(rest)) >= 3 {
				s = rest
				break
			}
		}
	}
	// Cut at first major sentence terminator if the prefix is already descriptive.
	for _, sep := range []string{"。", "？", "?", "！", "!", "；", ";"} {
		if idx := strings.Index(s, sep); idx > 0 {
			head := strings.TrimSpace(s[:idx])
			if len([]rune(head)) >= 4 {
				s = head
				break
			}
		}
	}
	s = strings.Trim(s, " \t\r\n，,、:：;；.。")
	return truncateTitleRunes(s, 20)
}

func condenseURLsForTitle(s string) string {
	fields := strings.Fields(s)
	changed := false
	for i, f := range fields {
		lower := strings.ToLower(f)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			continue
		}
		trimmed := strings.TrimRight(f, ".,;:!?)]}，。；：！？")
		if q := strings.IndexAny(trimmed, "?#"); q >= 0 {
			trimmed = trimmed[:q]
		}
		trimmed = strings.TrimRight(trimmed, "/")
		if slash := strings.LastIndexByte(trimmed, '/'); slash >= 0 && slash+1 < len(trimmed) {
			seg := trimmed[slash+1:]
			if len(seg) >= 2 {
				fields[i] = seg
				changed = true
			}
		}
	}
	if !changed {
		return s
	}
	return strings.Join(fields, " ")
}

func truncateTitleRunes(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}

func formatEndpoint(remote, workDir string) string {
	if strings.TrimSpace(remote) == "" {
		return fmt.Sprintf("Local · %s", workDir)
	}
	return fmt.Sprintf("Remote SSH (%s) · %s", remote, workDir)
}

func formatEndpointShort(remote, workDir string) string {
	if strings.TrimSpace(remote) == "" {
		return "local:" + workDir
	}
	return remote + ":" + workDir
}

func formatSender(msg Message) string {
	switch msg.SenderType {
	case SenderUser:
		if msg.SenderName != "" {
			return msg.SenderName + " (User)"
		}
		return "User"
	case SenderExternal:
		if msg.SenderName != "" {
			return fmt.Sprintf("%s (External:%s)", msg.SenderName, msg.Source)
		}
		return fmt.Sprintf("External message (%s)", msg.Source)
	case SenderSystem:
		return "[System]"
	case SenderMember:
		loc := "local"
		if strings.TrimSpace(msg.SenderRemote) != "" {
			loc = "remote: " + msg.SenderRemote
		}
		name := strings.TrimSpace(msg.SenderName)
		h := NormalizeHandle(msg.SenderHandle)
		if name != "" && h != "" && !strings.EqualFold(name, h) {
			return fmt.Sprintf("%s (@%s, %s)", name, h, loc)
		}
		if h != "" {
			return fmt.Sprintf("@%s (%s)", h, loc)
		}
		if name != "" {
			return fmt.Sprintf("%s (%s)", name, loc)
		}
		return "Member"
	default:
		return "Message"
	}
}

func promptHost(host string) string {
	if strings.TrimSpace(host) == "" {
		return "local"
	}
	return host
}

func promptPolicies(rules []policy.Rule, host string) string {
	var b strings.Builder
	for _, r := range rules {
		if !r.AppliesTo(host) {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("[Hard prohibitions on this machine]\n")
		}
		action := string(r.Deny)
		switch r.Deny {
		case policy.CapBuild:
			action = "builds and tests"
		case policy.CapExec:
			action = "command execution"
		case policy.CapWrite:
			action = "file changes and deletions"
		case policy.CapInstall:
			action = "dependency and toolchain installation"
		}
		if r.DesignOnly && r.Deny == policy.CapWrite {
			action = "changes outside permitted documents and standalone designs"
		}
		if r.DesignOnly && r.Deny == policy.CapExec {
			action = "arbitrary scripts and unapproved commands"
		}
		fmt.Fprintf(&b, "- %s: forbid %s", promptHost(r.Remote), action)
		if r.Match != "" {
			fmt.Fprintf(&b, " matching %q", r.Match)
		}
		if r.Why != "" {
			fmt.Fprintf(&b, ". Reason: %s", r.Why)
		}
		if r.Reroute != "" {
			fmt.Fprintf(&b, ". Delegate to @%s", strings.TrimPrefix(r.Reroute, "@"))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
