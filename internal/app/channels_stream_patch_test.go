package app

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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

func TestChannelStreamingKeepsListMounted(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(a.closeChannels)

	a.channels.hub = channels.NewHub(a.channels.store, noopChannelDriver{}, nil)
	a.channels.hub.SetOnEvent(a.onChannelHubEvent)

	ch, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: "CodeBay-GO", Name: "stream-ui"})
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
	if _, err := a.channels.hub.SendUserMessageWithMentions(context.Background(), ch.ID, topID, "start", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 900, 640)
	tt.Frame()
	tt.Frame()

	initialView := a.channels.listPtr(topID).view
	if initialView == nil {
		t.Fatal("expected mounted ui.List view")
	}

	a.channels.hub.OnStreamText(ch.ID, topID, m.ID, "chunk-alpha ", false)
	waitForCondition(t, tt, func() bool { return tt.HasText("chunk-alpha") }, "first stream chunk")
	a.channels.hub.OnStreamText(ch.ID, topID, m.ID, "chunk-beta", false)
	waitForCondition(t, tt, func() bool { return tt.HasText("chunk-beta") }, "second stream chunk")

	afterView := a.channels.listPtr(topID).view
	if afterView != initialView {
		t.Fatalf("ui.List was remounted during streaming: %p != %p", afterView, initialView)
	}
	if !a.channels.listPtr(topID).AtEnd() {
		t.Fatal("expected list to stay pinned at end during streaming")
	}

	a.channels.hub.OnTurnDone(context.Background(), ch.ID, topID, m.ID, "chunk-alpha chunk-beta done")
	waitForCondition(t, tt, func() bool { return tt.HasText("chunk-alpha chunk-beta done") }, "completed turn")
}

func TestChannelDaemonStopRoutesToRPC(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(a.closeChannels)

	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})
	var mu sync.Mutex
	var methods []string
	go func() {
		for {
			f, err := ipc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			var req struct {
				ID     string `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(f.Payload, &req)
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()
			var res any = map[string]any{"ok": true}
			if req.Method == protocol.MethodChannelsRuntimeSnapshot {
				res = channelRuntimeSnapshot{}
			}
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			if err := ipc.WriteFrame(serverConn, ipc.Frame{Type: ipc.TypeRPC, Payload: resp}); err != nil {
				return
			}
		}
	}()
	a.agentRPC = &agentClient{call: ipc.NewClient(clientConn)}

	ch, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: "CodeBay-GO", Name: "daemon-stop"})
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
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: topID, SenderType: channels.SenderMember,
		SenderID: m.ID, SenderName: m.Label(), Status: channels.MessageStreaming, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	a.channels.daemonBacked = true
	a.channels.daemonRuntime = channelRuntimeSnapshot{
		RunningCount: 1,
		Topics: map[string]channelTopicRuntimeSnapshot{
			topID: {Members: map[string]channels.MemberRuntime{
				m.ID: {State: channels.MemberRunning},
			}},
		},
	}
	a.selectTopic(ch.ID, topID)

	hasMethod := func(want string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, got := range methods {
			if got == want {
				return true
			}
		}
		return false
	}

	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 900, 640)
	tt.Frame()
	if err := tt.Click("停止 dev"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return hasMethod(protocol.MethodChannelsCancelMember) }, "cancelMember RPC")

	a.channels.daemonRuntime = channelRuntimeSnapshot{
		RunningCount: 1,
		Topics: map[string]channelTopicRuntimeSnapshot{
			topID: {Members: map[string]channels.MemberRuntime{
				m.ID: {State: channels.MemberRunning},
			}},
		},
	}
	a.channelCancelTopic(ch.ID, topID)
	waitForCondition(t, tt, func() bool { return hasMethod(protocol.MethodChannelsCancelTopic) }, "cancelTopic RPC")
}
