package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

type noopChannelDriver struct{}

func (noopChannelDriver) SendTurn(context.Context, channels.TurnRequest) error { return nil }
func (noopChannelDriver) CancelMember(string, string, string)                  {}
func (noopChannelDriver) CloseMember(string, string, string)                   {}

func TestChannelStreamPatchSkipsFullListReload(t *testing.T) {
	a := &App{}
	a.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(a.closeChannels)

	// Replace the default daemon-backed driver so no background RPC failure races with streaming.
	a.channels.hub = channels.NewHub(a.channels.store, noopChannelDriver{}, nil)
	a.channels.hub.SetOnEvent(a.onChannelHubEvent)

	ch, err := a.channels.store.CreateChannel(channels.Channel{
		ProjectKey: "CodeBay-GO",
		Name:       "stream-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	topID := ch.Topics[0].ID
	a.selectTopic(ch.ID, topID)

	if _, err := a.channels.hub.SendUserMessageWithMentions(context.Background(), ch.ID, topID, "hello", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	// Replace st.list sentinel name so we can verify stream deltas never reload st.list.
	a.channels.list[0].Name = "sentinel-cached"
	a.channels.hub.OnStreamText(ch.ID, topID, m.ID, "part-1 ", false)
	a.channels.hub.OnStreamText(ch.ID, topID, m.ID, "part-2", false)
	a.channels.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{CallID: "c1", Name: "read", Status: "done"})

	if a.channels.list[0].Name != "sentinel-cached" {
		t.Fatalf("stream delta unexpectedly reloaded st.list: %q", a.channels.list[0].Name)
	}
	msgs := a.channels.messages[topID]
	var got channels.Message
	for _, msg := range msgs {
		if msg.SenderType == channels.SenderMember && msg.SenderID == m.ID {
			got = msg
		}
	}
	if got.Text != "part-1 part-2" {
		t.Fatalf("patched text = %q (status=%s err=%q), want %q", got.Text, got.Status, got.Error, "part-1 part-2")
	}
	if len(got.Tools) != 1 || got.Tools[0].CallID != "c1" {
		t.Fatalf("patched tools = %+v, want c1", got.Tools)
	}
}
