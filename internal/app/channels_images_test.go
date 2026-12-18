package app

import (
	"encoding/base64"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// a 1x1 transparent PNG, enough to exercise decode/compress/attach paths.
const testPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestChannelComposerImageSend(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	drv := &stubChannelDriver{}
	state.channels.hub = channels.NewHub(state.channels.store, drv, func(chID, topicID string) {
		state.post(func() { state.refreshChannelsCache(chID, topicID) })
	})
	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "图片群"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := state.channels.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev-lead", DisplayName: "开发主力", AgentKind: "claudeCode", WorkDir: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = m.ID
	if _, err := state.channels.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	top, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "看图", Kind: channels.TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)

	seed := func() {
		state.channels.draftImages[top.ID] = []agentAttachment{
			{Name: "shot.png", IsImage: true, MimeType: "image/png", Data: testPNGBase64},
		}
	}
	seed()
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("shot.png"); !ok {
		t.Fatalf("draft picture chip not rendered; texts = %v", tt.Texts())
	}
	if err := tt.Click("移除图片"); err != nil {
		t.Fatalf("chip remove not clickable: %v", err)
	}
	tt.Frame()
	if len(state.channels.draftImages[top.ID]) != 0 {
		t.Fatalf("remove badge left %d draft images", len(state.channels.draftImages[top.ID]))
	}

	seed()
	state.refreshModel()
	tt.Frame()
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("send with only a picture not clickable: %v", err)
	}
	tt.Frame()
	if len(drv.turns) != 1 || len(drv.turns[0].Images) != 1 || drv.turns[0].Images[0].Data != testPNGBase64 {
		t.Fatalf("turn images = %+v, want the drafted picture", drv.turns)
	}
	if len(state.channels.draftImages[top.ID]) != 0 {
		t.Fatal("send must drain the draft pictures")
	}
	msgs, err := state.channels.store.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var userMsg channels.Message
	for _, msg := range msgs {
		if msg.SenderType == channels.SenderUser {
			userMsg = msg
		}
	}
	if len(userMsg.Images) != 1 || userMsg.Images[0].Data != testPNGBase64 {
		t.Fatalf("stored user message images = %+v, want the sent picture", userMsg.Images)
	}
}

func TestChannelAddImageBytes(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	raw, err := base64.StdEncoding.DecodeString(testPNGBase64)
	if err != nil {
		t.Fatal(err)
	}
	state.channelAddImageBytes("top-x", raw)
	waitFor(t, func() bool { return len(state.channels.draftImages["top-x"]) == 1 }, "pasted picture never attached")
	att := state.channels.draftImages["top-x"][0]
	if !att.IsImage || att.MimeType == "" || att.Data == "" {
		t.Fatalf("attachment = %+v, want an encoded image", att)
	}
	state.channelAddImageBytes("top-x", make([]byte, (8<<20)+1))
	if len(state.channels.draftImages["top-x"]) != 1 {
		t.Fatal("an over-8MB paste must be rejected")
	}
}
