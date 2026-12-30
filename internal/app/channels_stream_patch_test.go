package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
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
	a.agentRPC = newAgentClientForTest(ipc.NewClient(clientConn))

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

func TestChannelToolCardClickPreservesScroll(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(a.closeChannels)

	a.channels.hub = channels.NewHub(a.channels.store, noopChannelDriver{}, nil)
	a.channels.hub.SetOnEvent(a.onChannelHubEvent)

	ch, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: "CodeBay-GO", Name: "tool-scroll"})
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

	var msgID int64
	for _, msg := range a.channels.messages[topID] {
		if msg.SenderType == channels.SenderMember && msg.SenderID == m.ID {
			msgID = msg.ID
		}
	}
	if msgID == 0 {
		t.Fatal("expected streaming member message")
	}
	a.channels.expandedTools[msgID] = true

	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 900, 640)
	tt.Frame()
	tt.Frame()

	for i := 0; i < 20; i++ {
		a.channels.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
			CallID:  fmt.Sprintf("c%02d", i),
			Name:    fmt.Sprintf("File internal/app/file_%02d.go", i),
			Kind:    "read",
			Status:  "completed",
			Command: fmt.Sprintf("cat file_%02d.go", i),
			Output:  fmt.Sprintf("output-body-%02d", i),
		})
	}
	waitForCondition(t, tt, func() bool {
		latest, ok := a.channels.latestMessage(topID, msgID)
		return ok && len(latest.Tools) == 20 && tt.HasText("cat file_01.go")
	}, "20 streaming tool updates")
	tt.Frame()

	firstRect, ok := tt.Find("cat file_01.go")
	if !ok {
		t.Fatalf("expected first tool row visible; texts=%v", tt.Texts())
	}
	scrollPt := ui.Point{X: firstRect.X + 40, Y: firstRect.Y + firstRect.H/2}
	tt.Scroll(scrollPt, 0, 260)
	tt.Frame()

	toolScroll := a.channels.toolScrollPtr(msgID)
	scrollBefore := toolScroll.Y()
	if scrollBefore <= 100 {
		t.Fatalf("expected tool list to scroll past 100px, got %v (maxY=%v)", scrollBefore, toolScroll.MaxY())
	}

	// Pick a visible tool row near the middle of the scrolled viewport.
	targetIdx := -1
	var targetLabel string
	for i := 14; i >= 8; i-- {
		label := fmt.Sprintf("cat file_%02d.go", i)
		r, found := tt.Find(label)
		if !found {
			continue
		}
		if r.Y > firstRect.Y+40 && r.Y+r.H < firstRect.Y+220 {
			targetIdx = i
			targetLabel = label
			break
		}
	}
	if targetIdx < 0 {
		t.Fatalf("could not find a visible lower tool row after scrolling to %v (firstRect=%+v)", scrollBefore, firstRect)
	}
	targetOutput := fmt.Sprintf("output-body-%02d", targetIdx)
	revBefore := a.channels.revision

	if err := tt.Click(targetLabel); err != nil {
		t.Fatalf("click %q: %v", targetLabel, err)
	}
	tt.Frame()

	if !tt.HasText(targetOutput) {
		t.Fatalf("expected expanded tool output %q after click", targetOutput)
	}
	if got := toolScroll.Y(); math.Abs(float64(got-scrollBefore)) > 1 {
		t.Fatalf("tool list scroll jumped on streaming click: got %v, want %v", got, scrollBefore)
	}
	if a.channels.revision != revBefore {
		t.Fatalf("clicking streaming tool card unexpectedly bumped revision: %d -> %d", revBefore, a.channels.revision)
	}

	// Streaming update should keep scroll position and expanded drawer intact.
	a.channels.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
		CallID:  "c20",
		Name:    "File internal/app/file_20.go",
		Kind:    "read",
		Status:  "completed",
		Command: "cat file_20.go",
		Output:  "output-body-20",
	})
	waitForCondition(t, tt, func() bool {
		latest, ok := a.channels.latestMessage(topID, msgID)
		return ok && len(latest.Tools) == 21
	}, "21st streaming tool update")
	tt.Frame()
	if got := toolScroll.Y(); math.Abs(float64(got-scrollBefore)) > 1 {
		t.Fatalf("tool list scroll jumped on streaming tool update: got %v, want %v", got, scrollBefore)
	}
	if !tt.HasText(targetOutput) {
		t.Fatalf("expected expanded tool output %q to stay visible after streaming update", targetOutput)
	}

	// Completing the turn rebuilds the row via ui.List; scroll position must persist.
	a.channels.hub.OnTurnDone(context.Background(), ch.ID, topID, m.ID, "all done")
	waitForCondition(t, tt, func() bool { return tt.HasText("all done") }, "completed turn")
	tt.Frame()
	if got := toolScroll.Y(); math.Abs(float64(got-scrollBefore)) > 1 {
		t.Fatalf("tool list scroll jumped on streaming->done rebuild: got %v, want %v", got, scrollBefore)
	}

	// Toggling the same tool row on the completed message must preserve scroll and avoid full refresh.
	revAfterDone := a.channels.revision
	if err := tt.Click(targetLabel); err != nil {
		t.Fatalf("collapse %q on done message: %v", targetLabel, err)
	}
	tt.Frame()
	if tt.HasText(targetOutput) {
		t.Fatalf("expected tool output %q to collapse after click", targetOutput)
	}
	if got := toolScroll.Y(); math.Abs(float64(got-scrollBefore)) > 1 {
		t.Fatalf("tool list scroll jumped on done collapse: got %v, want %v", got, scrollBefore)
	}
	if a.channels.revision != revAfterDone {
		t.Fatalf("collapsing done tool card unexpectedly bumped revision: %d -> %d", revAfterDone, a.channels.revision)
	}

	if err := tt.Click(targetLabel); err != nil {
		t.Fatalf("re-expand %q on done message: %v", targetLabel, err)
	}
	tt.Frame()
	if !tt.HasText(targetOutput) {
		t.Fatalf("expected tool output %q to re-expand after click", targetOutput)
	}
	if got := toolScroll.Y(); math.Abs(float64(got-scrollBefore)) > 1 {
		t.Fatalf("tool list scroll jumped on done re-expand: got %v, want %v", got, scrollBefore)
	}
	if a.channels.revision != revAfterDone {
		t.Fatalf("re-expanding done tool card unexpectedly bumped revision: %d -> %d", revAfterDone, a.channels.revision)
	}
}

func TestChannelNonExpandableToolRowAppearanceAndBehavior(tst *testing.T) {
	if got, want := toolKindLabel("other"), t("其他", "other"); got != want {
		tst.Fatalf("toolKindLabel(other) = %q, want %q", got, want)
	}
	if got, want := toolKindLabel("OTHER"), t("其他", "other"); got != want {
		tst.Fatalf("toolKindLabel(OTHER) = %q, want %q", got, want)
	}

	settingsTestHome(tst)
	a := New()
	a.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(a.closeChannels)

	a.channels.hub = channels.NewHub(a.channels.store, noopChannelDriver{}, nil)
	a.channels.hub.SetOnEvent(a.onChannelHubEvent)

	ch, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: "CodeBay-GO", Name: "non-expandable-tool"})
	if err != nil {
		tst.Fatal(err)
	}
	m, err := a.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", WorkDir: tst.TempDir(), Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	topID := ch.Topics[0].ID
	a.selectTopic(ch.ID, topID)
	if _, err := a.channels.hub.SendUserMessageWithMentions(context.Background(), ch.ID, topID, "start", []string{m.ID}, nil); err != nil {
		tst.Fatal(err)
	}

	var msgID int64
	for _, msg := range a.channels.messages[topID] {
		if msg.SenderType == channels.SenderMember && msg.SenderID == m.ID {
			msgID = msg.ID
		}
	}
	if msgID == 0 {
		tst.Fatal("expected streaming member message")
	}
	a.channels.expandedTools[msgID] = true

	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 900, 640)
	tt.Frame()

	a.channels.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
		CallID:  "t0",
		Name:    "File internal/app/app.go",
		Kind:    "read",
		Status:  "completed",
		Command: "cat app.go",
		Output:  "package app",
	})
	a.channels.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
		CallID: "t1",
		Name:   "Run update_steps",
		Kind:   "other",
		Status: "completed",
	})
	waitForCondition(tst, tt, func() bool {
		return tt.HasText("cat app.go") && tt.HasText("Run update_steps")
	}, "both tool rows rendered")
	tt.Frame()

	wantOther := "· " + t("其他", "other")
	if !tt.HasText(wantOther) {
		tst.Fatalf("expected localized other label %q; texts=%v", wantOther, tt.Texts())
	}

	readRect, foundRead := tt.Find("· " + toolKindLabel("read"))
	otherRect, foundOther := tt.Find(wantOther)
	if !foundRead || !foundOther || readRect.X != otherRect.X {
		tst.Fatalf("tool types misaligned: read=%v other=%v", readRect, otherRect)
	}
	if err := tt.Click("cat app.go"); err != nil {
		tst.Fatalf("click expandable tool: %v", err)
	}
	tt.Frame()
	if !tt.HasText("package app") {
		tst.Fatalf("expected expandable tool output to appear; texts=%v", tt.Texts())
	}
	if !a.channels.expandedToolItems[fmt.Sprintf("%d:0", msgID)] {
		tst.Fatal("expected expandable tool item to be marked open")
	}

	if err := tt.Click("Run update_steps"); err != nil {
		tst.Fatalf("click non-expandable tool: %v", err)
	}
	tt.Frame()
	if a.channels.expandedToolItems[fmt.Sprintf("%d:1", msgID)] {
		tst.Fatal("non-expandable tool item must stay closed after click")
	}
}
