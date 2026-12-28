package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func mentionTestChannel() channels.Channel {
	return channels.Channel{Members: []channels.Member{
		{ID: "m1", Handle: "dev-lead", DisplayName: "开发主力", AgentKind: "claude"},
		{ID: "m2", Handle: "Mac", AgentKind: "codex"},
	}}
}

func TestChannelMentionMarkdownRewritesOnlyProse(t *testing.T) {
	ch := mentionTestChannel()
	src := "@开发主力 复验通过：@Mac 看 `@Mac` 与\n```\n@开发主力 code\n```\n[链接@Mac](https://x.dev) 邮 a@b.com @Machine"
	got := channelMentionMarkdown(ch, src)
	for _, want := range []string{
		"[@开发主力](cb-mention:dev-lead)",
		"[@Mac](cb-mention:Mac)",
		"`@Mac`",
		"@开发主力 code",
		"[链接@Mac](https://x.dev)",
		"a@b.com",
		"@Machine",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rewrite missing %q\ngot: %s", want, got)
		}
	}
	if strings.Contains(got, "[@Machine]") || strings.Count(got, "cb-mention:Mac)") != 1 {
		t.Fatalf("rewrite touched a protected range or a longer login:\n%s", got)
	}
}

func TestChannelMentionSpansHighlightTokens(t *testing.T) {
	ch := mentionTestChannel()
	base := ui.Span{Style: style.Of(style.FontSize(13), style.TextColor(hex(0x111111)))}
	hi := ui.Span{Style: style.Of(style.FontSize(13), style.TextColor(hex(0x2266ff)), style.FontWeight(600))}
	spans := channelMentionSpans(ch, "找@开发主力 和@Mac复验", base, hi)
	var joined string
	var mentions int
	for _, s := range spans {
		joined += s.Text
		if style.Resolve(s.Style).FontWeight() == 600 {
			mentions++
		}
	}
	if joined != "找@开发主力 和@Mac复验" || mentions != 2 {
		t.Fatalf("spans = %+v, want text intact with 2 highlighted tokens", spans)
	}
	if plain := channelMentionSpans(ch, "没有 at", base, hi); len(plain) != 1 || plain[0].Text != "没有 at" {
		t.Fatalf("plain text spans = %+v, want one base span", plain)
	}
}

func TestMentionTokenPrefersSpacedDisplayName(t *testing.T) {
	ch := channels.Channel{Members: []channels.Member{
		{ID: "m1", Handle: "cc", DisplayName: "Claude Code", Enabled: true},
		{ID: "m2", Handle: "local-02", DisplayName: "DeepSeek", Enabled: true},
	}}
	if got := draftMentionToken(ch, ch.Members[0]); got != "@Claude Code " {
		t.Fatalf("draftMentionToken(Claude Code) = %q, want @Claude Code", got)
	}
	if got := draftMentionToken(ch, ch.Members[1]); got != "@DeepSeek " {
		t.Fatalf("draftMentionToken(DeepSeek) = %q, want @DeepSeek", got)
	}
	ranges := draftMentionRanges(ch, "@Claude Code 你好", Light())
	if len(ranges) != 1 {
		t.Fatalf("draftMentionRanges = %+v, want 1 range for @Claude Code", ranges)
	}
	if got := string([]rune("@Claude Code 你好")[ranges[0].Start:ranges[0].End]); got != "@Claude Code" {
		t.Fatalf("highlighted range = %q, want @Claude Code", got)
	}
	got := channelMentionMarkdown(ch, "请 @Claude Code 看一下")
	if !strings.Contains(got, "[@Claude Code](cb-mention:cc)") {
		t.Fatalf("markdown rewrite = %q, want spaced display name link", got)
	}
	if targets, kind := ch.ResolveUserTargets("@Claude Code 看一下", nil); kind != "mention" || len(targets) != 1 || targets[0].ID != "m1" {
		t.Fatalf("ResolveUserTargets = %v (%q), want mention m1", targets, kind)
	}
	var joined strings.Builder
	for _, span := range channelUserSpans(ch, "请 @Claude Code 看一下", []string{"cc"}, ui.Span{}, ui.Span{}) {
		joined.WriteString(span.Text)
	}
	if joined.String() != "请 @Claude Code 看一下" {
		t.Fatalf("bubble spans = %q, want text intact without duplicated legacy mention", joined.String())
	}
	if got := appendMention("", "@Claude Code"); got != "@Claude Code " {
		t.Fatalf("appendMention display name = %q, want @Claude Code", got)
	}
	if got := appendMention("你好", "cc"); got != "你好 @cc " {
		t.Fatalf("appendMention handle = %q, want 你好 @cc", got)
	}
}

// The view highlights an @token and the router wakes it; they must agree. A
// highlighted @ that wakes nobody is the bug this pins — 汉字 glued to the token
// used to light up in the bubble while ExtractMentions refused to trigger a turn.
func TestChannelMentionHighlightMatchesRouting(t *testing.T) {
	ch := channels.Channel{Members: []channels.Member{
		{ID: "m1", Handle: "local-01", DisplayName: "Mac", Enabled: true},
		{ID: "m2", Handle: "cc-01", DisplayName: "开发主力", Enabled: true},
		{ID: "m3", Handle: "cc", DisplayName: "Claude Code", Enabled: true},
	}}
	base := ui.Span{Style: style.FontSize(13)}
	hi := ui.Span{Style: style.Of(style.FontSize(13), style.FontWeight(600))}
	for _, text := range []string{
		"可以@Mac机器，让他拉取代码",
		"改完代码交给@Mac进行编译或单测",
		"验证完成后@开发主力，将结果告诉他",
		"请 @Mac 编译",
		"请 @Claude Code 看一下",
		"请 @claude code 看一下",
		"邮箱 foo@Mac.com 不该匹配",
		"@Macbook 不是 Mac",
	} {
		lit := map[string]bool{}
		for _, s := range channelMentionSpans(ch, text, base, hi) {
			if style.Resolve(s.Style).FontWeight() != 600 {
				continue
			}
			tok := strings.TrimPrefix(s.Text, "@")
			for _, m := range ch.Members {
				if strings.EqualFold(m.Label(), tok) || strings.EqualFold(m.Handle, tok) {
					lit[m.ID] = true
				}
			}
		}
		routed := map[string]bool{}
		for _, m := range channels.ExtractMentions(text, ch.Members, "") {
			routed[m.ID] = true
		}
		if len(lit) != len(routed) {
			t.Fatalf("%q: 高亮 %v 但唤醒 %v", text, lit, routed)
		}
		for id := range lit {
			if !routed[id] {
				t.Fatalf("%q: %s 被高亮却没被唤醒", text, id)
			}
		}
	}
}

// TestChannelMentionClickAnswersMember proves the highlighted @token in a
// member card is a live link: clicking it drafts a reply mention, as the
// footer's reply action does.
func TestChannelMentionClickAnswersMember(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "高亮群"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := state.channels.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev-lead", DisplayName: "开发主力", AgentKind: "claudeCode", WorkDir: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	top, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "高亮", Kind: channels.TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: m.ID,
		Text: "@开发主力 复验通过：`@开发主力` 不在代码里高亮", Status: channels.MessageDone, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	if err := tt.Click("@开发主力"); err != nil {
		t.Fatalf("mention link not clickable: %v", err)
	}
	tt.Frame()
	if !state.hasChannelDraftMention(top.ID, m.ID) {
		t.Fatal("clicking the @token did not draft a reply mention")
	}
}

func TestChannelMessageRefMarkdownRewritesOnlyProse(t *testing.T) {
	ch := mentionTestChannel()
	src := "回复 #469 与 #472，跳过 `#470`、#0、#fff、foo#471、#472a、\n```\n#475 code\n```\n[链接 #473](cb-mention:Mac)"
	got := channelMentionMarkdown(ch, src)
	for _, want := range []string{
		"[#469](cb-msg:469)",
		"[#472](cb-msg:472)",
		"`#470`",
		"#0",
		"#fff",
		"foo#471",
		"#472a",
		"#475 code",
		"[链接 #473](cb-mention:Mac)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("message ref rewrite missing %q\ngot: %s", want, got)
		}
	}
	if strings.Count(got, "cb-msg:") != 2 {
		t.Fatalf("expected exactly 2 cb-msg links, got:\n%s", got)
	}
}

func TestChannelInlineMentions(t *testing.T) {
	ch := mentionTestChannel()
	for i := range ch.Members {
		ch.Members[i].Enabled = true
	}
	text := "👋 @开发主力 分析，@Mac 验证，@mac 跟进。邮箱 a@Mac.com 和 `@Mac`"
	ranges := draftMentionRanges(ch, text, Light())
	if len(ranges) != 3 {
		t.Fatalf("ranges = %+v", ranges)
	}
	for i, want := range []string{"@开发主力", "@Mac", "@mac"} {
		r := ranges[i]
		if got := string([]rune(text)[r.Start:r.End]); got != want {
			t.Fatalf("range %d = %q", i, got)
		}
	}
	if targets, kind := ch.ResolveUserTargets(text, []string{"m1", "m2"}); kind != "mention" || len(targets) != 2 {
		t.Fatalf("targets = %v", targets)
	}
	for body, want := range map[string]string{text: text, "请 @Mac 验证": "@开发主力 请 @Mac 验证", "": "@开发主力 @Mac"} {
		var out strings.Builder
		for _, span := range channelUserSpans(ch, body, []string{"dev-lead", "Mac"}, ui.Span{}, ui.Span{}) {
			out.WriteString(span.Text)
		}
		if out.String() != want {
			t.Fatalf("bubble = %q, want %q", out.String(), want)
		}
	}
	if got := channelDraftBody(ch, "@开发主力 /progress"); got != "/progress" {
		t.Fatalf("command = %q", got)
	}
}

func TestChannelDisabledMentionKeepsDraft(tst *testing.T) {
	a := &App{}
	a.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	defer a.closeChannels()
	st := a.channels
	d := &stubChannelDriver{}
	st.hub = channels.NewHub(st.store, d, nil)
	ch, err := st.store.CreateChannel(channels.Channel{ProjectKey: "p", Name: "test"})
	if err != nil {
		tst.Fatal(err)
	}
	for _, name := range []string{"开发", "开发主力"} {
		m, err := st.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: name, AgentKind: "codex", WorkDir: "/repo", Enabled: true})
		if err != nil {
			tst.Fatal(err)
		}
		if name == "开发主力" {
			if err := st.store.SetMemberEnabled(ch.ID, m.ID, false); err != nil {
				tst.Fatal(err)
			}
		}
	}
	top := ch.Topics[0]
	draft := st.draftPtr(top.ID)
	*draft = "请@开发主力 处理"
	a.sendChannelDraft(ch.ID, top.ID)
	if len(d.turns) != 0 || *draft != "请@开发主力 处理" || a.err == "" {
		tst.Fatalf("turns=%d draft=%q err=%q", len(d.turns), *draft, a.err)
	}
}
