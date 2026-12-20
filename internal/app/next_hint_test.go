package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestChannelNextHintTabAndEscape(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "提示测试群"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", DisplayName: "开发主力",
		AgentKind: "claudeCode", WorkDir: root, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = dev.ID
	if _, err := state.channels.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	top, err := state.channels.store.CreateTopic(channels.Topic{
		ChannelID: ch.ID, Title: "下一步提示", Kind: channels.TopicFeature,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: dev.ID,
		SenderName: dev.DisplayName, SenderHandle: dev.Handle,
		Text: "实现完毕。\n[[next:跑一下单测并构建应用]]", Status: channels.MessageDone, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.channels.store.UpdateTopicNextHint(top.ID, "跑一下单测并构建应用"); err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, top.ID)
	state.refreshChannelsCache(ch.ID, top.ID)
	state.switchMode(workspace.Channels)

	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	tt.Frame()

	if tt.HasText("[[next:") {
		t.Fatalf("message card must hide [[next:...]] tag; texts = %v", tt.Texts())
	}
	if got := state.channelActiveNextHint(ch.ID, top.ID); got != "跑一下单测并构建应用" {
		t.Fatalf("active next hint = %q", got)
	}

	// Focus the channel composer, press Escape to dismiss the hint.
	state.channels.refocus = true
	state.notifyChannelsUI()
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if got := state.channelActiveNextHint(ch.ID, top.ID); got != "" {
		t.Fatalf("Escape should dismiss next hint, got %q", got)
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := *state.channels.draftPtr(top.ID); got != "" {
		t.Fatalf("dismissed hint must not be inserted on Tab, got %q", got)
	}

	// Clear dismissal, then press Tab on empty input to fill the suggestion.
	delete(state.channels.dismissedNextHint, top.ID)
	state.channels.refocus = true
	state.notifyChannelsUI()
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := *state.channels.draftPtr(top.ID); got != "跑一下单测并构建应用" {
		t.Fatalf("Tab draft = %q, want 跑一下单测并构建应用", got)
	}

	// When @mention popup is open, Tab must still pick the member instead of next hint.
	*state.channels.draftPtr(top.ID) = "@dev"
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !state.hasChannelDraftMention(top.ID, dev.ID) {
		t.Fatalf("Tab with @mention popup should select member @dev")
	}
}

func TestAgentNextHintTabAndHiddenTag(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	tab := state.runs.AdoptAgent("agent-hint-1", project.ID, root, "claudeCode", "Claude Code", "提示测试")
	tab.agentStatus = acpservice.StatusReady
	tab.agentNextHint = "补一条边界用例并跑回归"
	tab.agentEntries = []acp.Entry{
		{Kind: acp.EntryUser, Text: acp.AppendNextHintInstruction("帮我改好")},
		{Kind: acp.EntryAgent, Text: "已完成修改。\n\n[[next:补一条边界用例并跑回归]]"},
	}
	tab.agentRefocus = true
	state.setActiveRun(tab.ID)
	state.switchMode(workspace.Agent)

	tt := ui.NewTester(state.View, 1280, 860)
	tt.Frame()
	tt.Frame()

	for _, s := range tt.Texts() {
		if strings.Contains(s, "[[next:") || strings.Contains(s, acp.NextHintMarker) {
			t.Fatalf("agent timeline leaked hidden markup: %q", s)
		}
	}
	if got := state.agentActiveNextHint(tab); got != "补一条边界用例并跑回归" {
		t.Fatalf("agentActiveNextHint = %q", got)
	}

	// Tab fills the suggestion into the empty composer without dropping focus.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if tab.agentDraft != "补一条边界用例并跑回归" {
		t.Fatalf("tab.agentDraft = %q, want 补一条边界用例并跑回归", tab.agentDraft)
	}
	// Reset and verify Escape dismisses the hint.
	tab.agentDraft = ""
	tab.agentRefocus = true
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if got := state.agentActiveNextHint(tab); got != "" {
		t.Fatalf("Escape should dismiss agent next hint, got %q", got)
	}
}
