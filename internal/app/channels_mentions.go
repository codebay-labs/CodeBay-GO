package app

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

// mentionScheme marks a link the channel view made of an @token, so OnLink
// can tell it from a real address.
const mentionScheme = "cb-mention:"

// msgRefScheme marks a link the channel view made of a #123 message reference,
// so OnLink can jump directly to that message in the topic timeline.
const msgRefScheme = "cb-msg:"

type channelMention struct {
	token  string // "@label" / "@handle", as a message writes it
	handle string
}

// channelMentions lists the @tokens a channel's members answer to, longest
// first so a label wins over a shorter token prefixing it.
func channelMentions(ch channels.Channel) []channelMention {
	var out []channelMention
	seen := map[string]bool{}
	add := func(tok, handle string) {
		if tok == "@" || seen[tok] {
			return
		}
		seen[tok] = true
		out = append(out, channelMention{token: tok, handle: handle})
	}
	for _, m := range ch.Members {
		add("@"+m.Label(), m.Handle)
		add("@"+m.Handle, m.Handle)
		add("@"+channels.NormalizeHandle(m.Handle), m.Handle)
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i].token) > len(out[j].token) })
	return out
}

func mentionWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_'
}

func matchMessageRef(s string, i int) (digits string, end int, ok bool) {
	if i >= len(s) || s[i] != '#' {
		return "", 0, false
	}
	if i > 0 {
		prev := s[i-1]
		if mentionWordByte(prev) || prev == '#' || prev == '/' || prev == '&' {
			return "", 0, false
		}
	}
	j := i + 1
	if j >= len(s) || s[j] < '1' || s[j] > '9' {
		return "", 0, false
	}
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j-(i+1) > 9 {
		return "", 0, false
	}
	if j < len(s) && mentionWordByte(s[j]) {
		return "", 0, false
	}
	return s[i+1 : j], j, true
}

// matchChannelMention reports the mention at s[i:], if any: an @ inside a
// word (an email) is none, nor is a token an ASCII login continues (@Mac
// inside @Machine). CJK text may follow a token without a space.
func matchChannelMention(ms []channelMention, s string, i int) (channelMention, int, bool) {
	if i > 0 && mentionWordByte(s[i-1]) {
		return channelMention{}, 0, false
	}
	for _, m := range ms {
		if !strings.HasPrefix(s[i:], m.token) {
			continue
		}
		e := i + len(m.token)
		if e < len(s) && mentionWordByte(s[e]) {
			continue
		}
		return m, e, true
	}
	return channelMention{}, 0, false
}

var mentionLinkEscaper = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`)

// channelMentionMarkdown rewrites @tokens and #id message citations into links
// the channel view colors and clicks. Code, existing links and images stay
// untouched: the parser marks their ranges, and only the prose between them is
// rewritten.
func channelMentionMarkdown(ch channels.Channel, src string) string {
	ms := channelMentions(ch)
	hasAt := len(ms) > 0 && strings.Contains(src, "@")
	hasHash := strings.Contains(src, "#")
	if !hasAt && !hasHash {
		return src
	}
	d := parser.Parse(src)
	type rng struct{ a, b int }
	var prot []rng
	for bi := 0; bi < d.Len(); bi++ {
		blk := d.Block(bi)
		if blk.Kind == parser.CodeBlock {
			prot = append(prot, rng{blk.Start, blk.End})
			continue
		}
		for _, in := range d.Inlines(bi) {
			switch in.Kind {
			case parser.Code, parser.Link, parser.Image, parser.HTML, parser.Math:
				prot = append(prot, rng{in.Start, in.End})
			}
		}
	}
	sort.Slice(prot, func(i, j int) bool { return prot[i].a < prot[j].a })
	var b strings.Builder
	pos := 0
	prose := func(end int) {
		for i := pos; i < end; {
			if hasAt && src[i] == '@' {
				if m, e, ok := matchChannelMention(ms, src, i); ok && e <= end {
					b.WriteString(src[pos:i])
					b.WriteString("[" + mentionLinkEscaper.Replace(m.token) + "](" + mentionScheme + m.handle + ")")
					pos, i = e, e
					continue
				}
			}
			if hasHash && src[i] == '#' {
				if idStr, e, ok := matchMessageRef(src, i); ok && e <= end {
					b.WriteString(src[pos:i])
					b.WriteString("[#" + idStr + "](" + msgRefScheme + idStr + ")")
					pos, i = e, e
					continue
				}
			}
			i++
		}
		b.WriteString(src[pos:end])
		pos = end
	}
	for _, r := range prot {
		if r.a < pos {
			continue // a code span inside a link the link already covers
		}
		prose(r.a)
		b.WriteString(src[r.a:r.b])
		pos = r.b
	}
	prose(len(src))
	return b.String()
}

// channelMentionSpans splits plain message text into base and highlighted
// spans, for bubbles that render no markdown.
func channelMentionSpans(ch channels.Channel, text string, base, mention ui.Span) []ui.Span {
	return channelUserSpans(ch, text, nil, base, mention)
}

// Older messages only stored recipient handles. Prefix only those missing
// from the body, leaving new inline mentions exactly where they were typed.
func channelUserSpans(ch channels.Channel, text string, handles []string, base, mention ui.Span) []ui.Span {
	if len(handles) == 0 && !strings.Contains(text, "@") {
		base.Text = text
		return []ui.Span{base}
	}
	members := append([]channels.Member(nil), ch.Members...)
	for i := range members {
		members[i].Enabled = true
	}
	hits := channels.MentionRanges(text, members, "")
	seen := map[string]bool{}
	for _, hit := range hits {
		seen[strings.ToLower(members[hit.MemberIndex].Handle)] = true
	}
	var out []ui.Span
	add := func(span ui.Span, v string) {
		span.Text = v
		out = append(out, span)
	}
	for _, h := range handles {
		m := channelMentionMember(ch, h)
		key := strings.ToLower(m.Handle)
		if seen[key] || key == "" {
			continue
		}
		seen[key] = true
		if len(out) > 0 {
			add(base, " ")
		}
		add(mention, "@"+m.Label())
	}
	if len(out) > 0 && text != "" {
		add(base, " ")
	}
	pos := 0
	for _, hit := range hits {
		if hit.Start > pos {
			add(base, text[pos:hit.Start])
		}
		add(mention, text[hit.Start:hit.End])
		pos = hit.End
	}
	if pos < len(text) || len(out) == 0 {
		add(base, text[pos:])
	}
	return out
}

func draftMentionRanges(ch channels.Channel, text string, p Palette) []ui.TextRange {
	var ranges []ui.TextRange
	pos, n := 0, 0
	for _, hit := range channels.MentionRanges(text, ch.Members, "") {
		start := n + utf8.RuneCountInString(text[pos:hit.Start])
		n = start + utf8.RuneCountInString(text[hit.Start:hit.End])
		ranges = append(ranges, ui.TextRange{Start: start, End: n, Color: p.Brand, Weight: 500})
		pos = hit.End
	}
	return ranges
}

func draftMentionToken(ch channels.Channel, m channels.Member) string {
	token := "@" + m.Label()
	if hits := channels.MentionRanges(token, ch.Members, ""); len(hits) != 1 || hits[0].End != len(token) || ch.Members[hits[0].MemberIndex].ID != m.ID {
		token = "@" + m.Handle
	}
	return token + " "
}

func (st *channelsState) syncDraftMentions(ch channels.Channel, topicID, text string) {
	var ids []string
	for _, m := range channels.ExtractMentions(text, ch.Members, "") {
		ids = append(ids, m.ID)
	}
	if st.draftMentions == nil {
		st.draftMentions = map[string][]string{}
	}
	st.draftMentions[topicID] = ids
	if q := st.quotes[topicID]; q.autoMention != "" && !slices.Contains(ids, q.autoMention) {
		q.autoMention = ""
		st.quotes[topicID] = q
	}
}

func mentionAtCaret(input *ui.TextAreaElement, text string) (prefix, query string, ok bool) {
	start, end := input.TextSelection()
	if start != end || !strings.Contains(text, "@") {
		return "", "", false
	}
	if end == utf8.RuneCountInString(text) {
		return trailingMentionQuery(text)
	}
	runes := []rune(text)
	if end < 0 || end > len(runes) {
		return "", "", false
	}
	return trailingMentionQuery(string(runes[:end]))
}

func deleteDraftMention(input *ui.TextAreaElement, ch channels.Channel, text string) bool {
	start, end := input.TextSelection()
	if start != end || start == 0 || input.Composing() {
		return false
	}
	for _, r := range draftMentionRanges(ch, text, Palette{}) {
		if end == r.End || (end == r.End+1 && []rune(text)[r.End] == ' ') {
			input.ReplaceText(r.Start, end, "")
			return true
		}
	}
	return false
}

// Preserve slash commands when a recipient was picked before typing them.
func channelDraftBody(ch channels.Channel, text string) string {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "@") {
		return text
	}
	pos := 0
	for _, hit := range channels.MentionRanges(text, ch.Members, "") {
		if strings.TrimSpace(text[pos:hit.Start]) != "" {
			break
		}
		pos = hit.End
	}
	return strings.TrimSpace(text[pos:])
}
