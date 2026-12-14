package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	base := ui.Span{Size: 13, Color: hex(0x111111)}
	hi := ui.Span{Size: 13, Color: hex(0x2266ff), Weight: 600}
	spans := channelMentionSpans(ch, "找@开发主力 和@Mac复验", base, hi)
	var joined string
	var mentions int
	for _, s := range spans {
		joined += s.Text
		if s.Weight == 600 {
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
