package app

import (
	"context"
	"fmt"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// setupStreamingChannelFixture creates an in-process daemon fixture with one
// running member turn so stream updates and tool cards have a live target.
// The tester is mounted before events start flowing so all background posts
// queue on the UI loop instead of racing with the test goroutine.
func setupStreamingChannelFixture(t *testing.T, name string) (*channelsTestDaemon, *ui.Tester, channels.Channel, channels.Member, string, int64) {
	t.Helper()
	h := newChannelsDaemon(t)
	a := h.app
	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: "demo-project", Name: name})
	if err != nil {
		t.Fatal(err)
	}
	m, err := h.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	topID := ch.Topics[0].ID
	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 900, 640)
	tt.Frame()
	h.selectTopic(ch.ID, topID)
	tt.Frame()
	if _, err := h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, topID, "start", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	h.settle()
	var msgID int64
	waitForCondition(t, tt, func() bool {
		for _, msg := range a.channels.messages[topID] {
			if msg.SenderType == channels.SenderMember && msg.SenderID == m.ID {
				msgID = msg.ID
				return true
			}
		}
		return false
	}, "streaming member message")
	if msgID == 0 {
		t.Fatal("expected streaming member message")
	}
	return h, tt, ch, m, topID, msgID
}

func TestChannelStreamPatchSkipsFullListReload(t *testing.T) {
	h, tt, ch, m, topID, _ := setupStreamingChannelFixture(t, "stream-test")
	a := h.app

	// Replace st.list sentinel name so we can verify stream deltas never reload st.list.
	a.channels.list[0].Name = "sentinel-cached"
	h.resetCounts()

	h.hub.OnStreamText(ch.ID, topID, m.ID, "part-1 ", false)
	h.hub.OnStreamText(ch.ID, topID, m.ID, "part-2", false)
	h.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{CallID: "c1", Name: "read", Status: "done"})
	h.settle()
	var got channels.Message
	waitForCondition(t, tt, func() bool {
		for _, msg := range a.channels.messages[topID] {
			if msg.SenderType == channels.SenderMember && msg.SenderID == m.ID {
				got = msg
			}
		}
		return got.Text == "part-1 part-2" && len(got.Tools) == 1
	}, "stream patch applied")

	if a.channels.list[0].Name != "sentinel-cached" {
		t.Fatalf("stream delta unexpectedly reloaded st.list: %q", a.channels.list[0].Name)
	}
	if got := h.count(protocol.MethodChannelsList); got != 0 {
		t.Fatalf("stream deltas triggered %d channels.list reload(s)", got)
	}
	if got.Text != "part-1 part-2" {
		t.Fatalf("patched text = %q (status=%s err=%q), want %q", got.Text, got.Status, got.Error, "part-1 part-2")
	}
	if len(got.Tools) != 1 || got.Tools[0].CallID != "c1" {
		t.Fatalf("patched tools = %+v, want c1", got.Tools)
	}
}

func TestChannelStreamingKeepsListMounted(t *testing.T) {
	h, tt, ch, m, topID, msgID := setupStreamingChannelFixture(t, "stream-ui")
	a := h.app

	tt.Frame()

	initialView := a.channels.listPtr(topID).view
	if initialView == nil {
		t.Fatal("expected mounted ui.List view")
	}

	h.hub.OnStreamText(ch.ID, topID, m.ID, "chunk-alpha ", false)
	waitForCondition(t, tt, func() bool { return tt.HasText("chunk-alpha") }, "first stream chunk")
	h.hub.OnStreamText(ch.ID, topID, m.ID, "chunk-beta", false)
	waitForCondition(t, tt, func() bool { return tt.HasText("chunk-beta") }, "second stream chunk")

	afterView := a.channels.listPtr(topID).view
	if afterView != initialView {
		t.Fatalf("ui.List was remounted during streaming: %p != %p", afterView, initialView)
	}
	if !a.channels.listPtr(topID).AtEnd() {
		t.Fatal("expected list to stay pinned at end during streaming")
	}

	h.hub.OnTurnDone(context.Background(), ch.ID, topID, m.ID, "chunk-alpha chunk-beta done")
	h.settle()
	waitForCondition(t, tt, func() bool {
		latest, ok := a.channels.latestMessage(topID, msgID)
		return ok && latest.Status == channels.MessageDone && tt.HasText("chunk-alpha chunk-beta done")
	}, "completed turn")
}

func TestChannelDaemonStopRoutesToRPC(t *testing.T) {
	h, tt, ch, _, topID, _ := setupStreamingChannelFixture(t, "daemon-stop")
	a := h.app

	tt.Frame()
	if err := tt.Click("停止 dev"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool {
		return h.count(protocol.MethodChannelsCancelMember) >= 1
	}, "cancelMember RPC")

	a.channelCancelTopic(ch.ID, topID)
	waitForCondition(t, tt, func() bool {
		return h.count(protocol.MethodChannelsCancelTopic) >= 1
	}, "cancelTopic RPC")
}

func TestChannelToolCardClickPreservesScroll(t *testing.T) {
	h, tt, ch, m, topID, msgID := setupStreamingChannelFixture(t, "tool-scroll")
	a := h.app
	a.channels.expandedTools[msgID] = true

	tt.Frame()
	tt.Frame()

	for i := 0; i < 20; i++ {
		h.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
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
	h.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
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
	h.hub.OnTurnDone(context.Background(), ch.ID, topID, m.ID, "all done")
	h.settle()
	waitForCondition(t, tt, func() bool {
		latest, ok := a.channels.latestMessage(topID, msgID)
		return ok && latest.Status == channels.MessageDone && tt.HasText("all done") && !a.channels.runtimeFetching && !a.channels.refreshIO.running && a.channels.refreshIO.pending.empty()
	}, "completed turn")
	tt.Frame()
	if got := toolScroll.Y(); math.Abs(float64(got-scrollBefore)) > 1 {
		t.Fatalf("tool list scroll jumped on streaming->done rebuild: got %v, want %v", got, scrollBefore)
	}

	// Toggling the same tool row on the completed message must preserve scroll and avoid full refresh.
	// Wait for the completion event and its single-flight metadata projection;
	// a pending unrelated refresh must not be attributed to the tool click.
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

	h, tt, ch, m, topID, msgID := setupStreamingChannelFixture(tst, "non-expandable-tool")
	a := h.app
	a.channels.expandedTools[msgID] = true

	tt.Frame()

	h.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
		CallID:  "t0",
		Name:    "File internal/app/app.go",
		Kind:    "read",
		Status:  "completed",
		Command: "cat app.go",
		Output:  "package app",
	})
	h.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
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

func TestChannelLiveNarrationOnlyLatestAndFinal(t *testing.T) {
	h, tt, ch, m, topID, msgID := setupStreamingChannelFixture(t, "progress-only")
	h.hub.OnStreamText(ch.ID, topID, m.ID, "第一步检查代码", true)
	waitForCondition(t, tt, func() bool { return tt.HasText("第一步检查代码") }, "stage 1")
	h.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{CallID: "tool-a", Name: "RAW_TOOL_A", PhaseIdx: 1, Phase: "第一步检查代码", Status: "running"})
	h.hub.OnStreamText(ch.ID, topID, m.ID, "", true)
	waitForCondition(t, tt, func() bool {
		sig := h.app.channels.streamSigs[msgID]
		return sig != nil && sig.text.Peek() == "第一步检查代码" && tt.HasText("第一步检查代码")
	}, "stage retained during silent execution")
	if tt.HasText("RAW_TOOL_A") {
		t.Fatal("tool details visible by default")
	}
	h.hub.OnStreamText(ch.ID, topID, m.ID, "第二步验证结果", true)
	waitForCondition(t, tt, func() bool { return tt.HasText("第二步验证结果") && !tt.HasText("第一步检查代码") }, "replace stage 1")
	h.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{CallID: "tool-b", Name: "RAW_TOOL_B", PhaseIdx: 2, Phase: "第二步验证结果", Status: "completed"})
	h.hub.OnStreamText(ch.ID, topID, m.ID, "", true)
	waitForCondition(t, tt, func() bool { return tt.HasText("第二步验证结果") && !tt.HasText("第一步检查代码") }, "stage 2 retained")
	h.hub.OnTurnDone(context.Background(), ch.ID, topID, m.ID, "最终结果已验证")
	h.settle()
	waitForCondition(t, tt, func() bool {
		return tt.HasText("最终结果已验证") && !tt.HasText("第二步验证结果") && !tt.HasText("RAW_TOOL_B")
	}, "final replaces progress")
	if err := tt.Click("查看工作过程"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("RAW_TOOL_A") || !tt.HasText("RAW_TOOL_B") {
		t.Fatal("manual tool details unavailable")
	}
}
