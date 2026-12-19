package app

import (
	"sort"
	"strings"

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
	ms := channelMentions(ch)
	var out []ui.Span
	pos := 0
	for i := 0; i < len(text); {
		if text[i] == '@' {
			if _, e, ok := matchChannelMention(ms, text, i); ok {
				if i > pos {
					s := base
					s.Text = text[pos:i]
					out = append(out, s)
				}
				s := mention
				s.Text = text[i:e]
				out = append(out, s)
				pos, i = e, e
				continue
			}
		}
		i++
	}
	if pos < len(text) {
		s := base
		s.Text = text[pos:]
		out = append(out, s)
	}
	if len(out) == 0 {
		s := base
		s.Text = text
		out = append(out, s)
	}
	return out
}
