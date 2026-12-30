package app

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

// stubSideDaemon answers channels.side.* RPCs in-process so side query tests
// can assert the daemon contract (start/poll/cancel params) without a model or
// a real channels daemon side engine. All other RPCs are forwarded to the
// mounted channels test daemon.
type stubSideDaemon struct {
	mu       sync.Mutex
	starts   []sidequery.Request
	byID     map[string]sidequery.Request
	polls    []string
	cancels  []string
	startErr error
}

func (s *stubSideDaemon) handle(method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case protocol.MethodChannelsSideStart:
		var r sidequery.Request
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, true, err
		}
		s.mu.Lock()
		s.starts = append(s.starts, r)
		if s.byID == nil {
			s.byID = map[string]sidequery.Request{}
		}
		s.byID[r.RequestID] = r
		s.mu.Unlock()
		if s.startErr != nil {
			return nil, true, s.startErr
		}
		return map[string]any{}, true, nil
	case protocol.MethodChannelsSidePoll:
		var p struct {
			RequestID string `json:"RequestID"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, true, err
		}
		s.mu.Lock()
		s.polls = append(s.polls, p.RequestID)
		r := s.byID[p.RequestID]
		s.mu.Unlock()
		queue := 2
		res := sidequery.Result{
			RequestID:  r.RequestID,
			SampledAt:  time.Now(),
			TopicState: "进行中",
			Members: []sidequery.Progress{{
				MemberID: r.MemberID,
				Name:     "Mac",
				State:    channels.MemberRunning,
				Queue:    &queue,
				Tools:    3,
			}},
		}
		if r.Kind == "btw" {
			res.Answer = "AI 解读：已完成核对"
		}
		return sidequery.JobStatus{Done: true, Result: res}, true, nil
	case protocol.MethodChannelsSideCancel:
		var p struct {
			RequestID string `json:"RequestID"`
		}
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		s.cancels = append(s.cancels, p.RequestID)
		s.mu.Unlock()
		return map[string]any{}, true, nil
	}
	return nil, false, nil
}

// attachSideStub swaps the app's control-plane client for a proxy that serves
// channels.side.* from stub and forwards every other RPC to the in-process
// channels daemon. (The harness registry already owns the side method names, so
// overriding them through h.register would panic on duplicate registration.)
func attachSideStub(t *testing.T, a *App, h *channelsTestDaemon, stub *stubSideDaemon) {
	t.Helper()
	client, server := net.Pipe()
	a.agentRPC = newAgentClientForTest(ipc.NewClient(client))
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	go func() {
		defer server.Close()
		for {
			frame, err := ipc.ReadFrame(server)
			if err != nil {
				return
			}
			var head struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(frame.Payload, &head) != nil {
				return
			}
			var out []byte
			if result, handled, err := stub.handle(head.Method, head.Params); handled {
				out = protocol.EncodeResponse(head.ID, result, err)
			} else {
				ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
				out = h.reg.Handle(ctx, frame.Payload)
			}
			if ipc.WriteFrame(server, ipc.Frame{Type: ipc.TypeRPC, Payload: out}) != nil {
				return
			}
		}
	}()
}

func waitSideIdle(t *testing.T, a *App, d *channelSideDialog, desc string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.stateMu.Lock()
		done := !d.busy
		a.stateMu.Unlock()
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestChannelSideQuerySidebarPreservesDraft(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	h.selectTopic(ch.ID, top.ID)
	stub := &stubSideDaemon{}
	attachSideStub(tst, a, h, stub)

	a.dockCollapsed = true
	a.channels.dock.memberID = mac.ID

	draft := a.channels.draftPtr(top.ID)
	*draft = "主任务草稿"
	a.channels.draftMentions[top.ID] = []string{mac.ID}

	tt := ui.NewTester(bindTestView(a, func() { a.channelsDock() }), 360, 900)
	tt.Frame()

	// Opening from member detail / shortcut uncollapses the dock and returns to
	// the main sidebar view where side query lives.
	a.openChannelSideQuery(ch.ID, top.ID, mac.ID, "")
	tt.Frame()
	if a.dockCollapsed {
		tst.Fatal("openChannelSideQuery must expand the right sidebar")
	}
	if a.channels.dock.memberID != "" {
		tst.Fatalf("openChannelSideQuery must leave member detail view, got %q", a.channels.dock.memberID)
	}
	if !tt.HasText(t("旁路提问", "Side question")) {
		tst.Fatalf("sidebar side query not shown: %v", tt.Texts())
	}
	if !tt.HasText("@Mac") {
		tst.Fatalf("target member label missing: %v", tt.Texts())
	}

	if err := tt.Click(t("查看进度", "Progress")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool {
		return a.channels.sideDialog != nil && !a.channels.sideDialog.busy && strings.Contains(a.channels.sideDialog.result, "Mac")
	}, "sidebar progress query result")

	stub.mu.Lock()
	if len(stub.starts) != 1 {
		stub.mu.Unlock()
		tst.Fatalf("side start calls = %d, want 1", len(stub.starts))
	}
	start := stub.starts[0]
	if start.RequestID == "" || start.ChannelID != ch.ID || start.TopicID != top.ID || start.MemberID != mac.ID || start.Kind != "progress" {
		stub.mu.Unlock()
		tst.Fatalf("unexpected side start request: %+v", start)
	}
	if len(stub.polls) == 0 || stub.polls[0] != start.RequestID {
		stub.mu.Unlock()
		tst.Fatalf("side poll request ids = %v, want %q", stub.polls, start.RequestID)
	}
	stub.mu.Unlock()
	waitForCondition(tst, tt, func() bool {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		return len(stub.cancels) == 1 && stub.cancels[0] == start.RequestID
	}, "side cancel after progress query")

	d := a.channels.sideDialog
	d.question = "第二次提问"
	tt.Frame()
	if err := tt.Click(t("话题详情", "Topic details")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !d.collapsed || tt.HasText(t("查看进度", "Progress")) {
		tst.Fatal("side query should be hidden")
	}
	if err := tt.Click(t("旁路提问", "Side question")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if d.collapsed || d.question != "第二次提问" || d.member != mac.ID || len(d.history) != 1 {
		tst.Fatal("lost tab state")
	}
	if err := tt.Click(t("提问", "Ask")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { return len(d.history) == 2 && !d.busy }, "second question")
	if d.question != "" || d.history[0].answer == "" || d.history[1].question != "第二次提问" || d.history[1].answer == "" {
		tst.Fatal("missing side conversation")
	}
	if err := tt.Click(t("清空", "Clear")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.channels.sideDialog == nil || a.channels.sideDialog.result != "" || len(d.history) != 0 {
		tst.Fatalf("clear did not reset result: %+v", a.channels.sideDialog)
	}
	if *draft != "主任务草稿" || !a.hasChannelDraftMention(top.ID, mac.ID) {
		tst.Fatalf("main draft changed: %s", *draft)
	}
	messages, _ := h.store.ListTopicMessages(top.ID, 0)
	if len(messages) != 0 {
		tst.Fatalf("side query created messages: %+v", messages)
	}
}

func TestChannelSideQueryUnsupportedDaemon(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	stub := &stubSideDaemon{
		startErr: protocol.Errorf(protocol.CodeMethodNotFound, "unknown method %q", protocol.MethodChannelsSideStart),
	}
	attachSideStub(tst, a, h, stub)

	d := a.openChannelSideQuery(ch.ID, top.ID, mac.ID, "")
	if d == nil {
		tst.Fatal("failed to open side query")
	}
	a.runChannelSideQuery(d, sidequery.Request{Kind: "progress"})
	waitSideIdle(tst, a, d, "unsupported daemon side query")

	a.stateMu.Lock()
	result := d.result
	daemonSide := a.channels.daemonSideQuery
	a.stateMu.Unlock()
	if !strings.Contains(result, "旁路查询不可用") && !strings.Contains(strings.ToLower(result), "unavailable") {
		tst.Fatalf("expected unavailable error, got: %s", result)
	}
	if daemonSide {
		tst.Fatal("daemonSideQuery should be marked false after method_not_found")
	}
	stub.mu.Lock()
	starts, polls, cancels := len(stub.starts), len(stub.polls), len(stub.cancels)
	stub.mu.Unlock()
	if starts != 1 || polls != 0 || cancels != 0 {
		tst.Fatalf("unsupported start should not poll or cancel: starts=%d polls=%d cancels=%d", starts, polls, cancels)
	}
}

func TestChannelSideQueryUnsupportedFlagSkipsStart(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	stub := &stubSideDaemon{}
	attachSideStub(tst, a, h, stub)

	// probeDaemonChannels derives daemonSideQuery from the daemon's method list;
	// a daemon without channels.side.* leaves this false.
	a.channels.daemonSideQuery = false
	d := a.openChannelSideQuery(ch.ID, top.ID, mac.ID, "")
	if d == nil {
		tst.Fatal("failed to open side query")
	}
	a.runChannelSideQuery(d, sidequery.Request{Kind: "progress"})
	waitSideIdle(tst, a, d, "flagged-unsupported side query")

	a.stateMu.Lock()
	result := d.result
	a.stateMu.Unlock()
	if !strings.Contains(result, "旁路查询不可用") && !strings.Contains(strings.ToLower(result), "unavailable") {
		tst.Fatalf("expected unavailable error, got: %s", result)
	}
	stub.mu.Lock()
	starts := len(stub.starts)
	stub.mu.Unlock()
	if starts != 0 {
		tst.Fatalf("daemon without side support must not receive side.start, got %d calls", starts)
	}
}

func TestChannelSideQueryOfflineDaemon(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	top := ch.Topics[0]
	a.agentRPC = nil

	d := a.openChannelSideQuery(ch.ID, top.ID, mac.ID, "")
	if d == nil {
		tst.Fatal("failed to open side query")
	}
	a.runChannelSideQuery(d, sidequery.Request{Kind: "progress"})
	waitSideIdle(tst, a, d, "offline daemon side query")

	a.stateMu.Lock()
	result := d.result
	a.stateMu.Unlock()
	if !strings.Contains(result, "后台服务未连接") && !strings.Contains(strings.ToLower(result), "daemon disconnected") {
		tst.Fatalf("expected disconnected error, got: %s", result)
	}
}

// TestChannelSideQueryUnavailableWithStaleClient proves a stale daemon client
// handle cannot be used once the daemon link is marked offline: the query fails
// closed before any channels.side.* RPC is attempted.
func TestChannelSideQueryUnavailableWithStaleClient(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	stub := &stubSideDaemon{}
	attachSideStub(tst, a, h, stub)
	a.daemonUnavailable = true

	d := a.openChannelSideQuery(ch.ID, top.ID, mac.ID, "")
	if d == nil {
		tst.Fatal("failed to open side query")
	}
	// Pass the member explicitly so the offline check runs before any member
	// lookup RPC could be attempted.
	a.runChannelSideQuery(d, sidequery.Request{Kind: "progress", MemberID: mac.ID})
	waitSideIdle(tst, a, d, "offline stale-client side query")

	a.stateMu.Lock()
	result := d.result
	a.stateMu.Unlock()
	if !strings.Contains(result, "后台服务未连接") && !strings.Contains(strings.ToLower(result), "daemon disconnected") {
		tst.Fatalf("expected disconnected error, got: %s", result)
	}
	stub.mu.Lock()
	starts, polls, cancels := len(stub.starts), len(stub.polls), len(stub.cancels)
	stub.mu.Unlock()
	if starts != 0 || polls != 0 || cancels != 0 {
		tst.Fatalf("offline stale client issued side RPCs: starts=%d polls=%d cancels=%d", starts, polls, cancels)
	}
}

func TestChannelSideQueryAISummaryAction(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	h.selectTopic(ch.ID, top.ID)
	stub := &stubSideDaemon{}
	attachSideStub(tst, a, h, stub)

	tt := ui.NewTester(bindTestView(a, func() { a.channelsDock() }), 360, 900)
	tt.Frame()
	a.openChannelSideQuery(ch.ID, top.ID, mac.ID, "")
	tt.Frame()
	if !tt.HasText(t("AI 解读进度", "AI summary")) {
		tst.Fatalf("AI summary button missing: %v", tt.Texts())
	}
	if err := tt.Click(t("AI 解读进度", "AI summary")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool {
		return a.channels.sideDialog != nil && !a.channels.sideDialog.busy && len(a.channels.sideDialog.history) == 1 && a.channels.sideDialog.history[0].answer != ""
	}, "AI summary action result")
	if a.channels.sideDialog.last.Kind != "btw" {
		tst.Fatalf("expected btw request, got %+v", a.channels.sideDialog.last)
	}
	stub.mu.Lock()
	if len(stub.starts) != 1 || stub.starts[0].Kind != "btw" || stub.starts[0].Question == "" || stub.starts[0].MemberID != mac.ID {
		stub.mu.Unlock()
		tst.Fatalf("unexpected AI summary start request: %+v", stub.starts)
	}
	stub.mu.Unlock()
	msgs, _ := h.store.ListTopicMessages(top.ID, 0)
	if len(msgs) != 0 {
		tst.Fatalf("AI summary created topic messages: %+v", msgs)
	}
}
