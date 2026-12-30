package app

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

func TestChannelSideQuerySidebarPreservesDraft(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	top := ch.Topics[0]
	a.selectTopic(ch.ID, top.ID)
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
	messages, _ := a.channels.store.ListTopicMessages(top.ID, 0)
	if len(messages) != 0 {
		tst.Fatalf("side query created messages: %+v", messages)
	}
}

type legacySideDaemonServer struct {
	snapshot channelRuntimeSnapshot
}

func (s *legacySideDaemonServer) Handle(_ string, f ipc.Frame) ([]ipc.Frame, error) {
	switch f.Type {
	case ipc.TypeHello:
		body, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: body}}, nil
	case ipc.TypeRPC:
		var req protocol.Request
		if err := json.Unmarshal(f.Payload, &req); err != nil {
			return nil, nil
		}
		switch req.Method {
		case "events.subscribe":
			return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, map[string]bool{"ok": true}, nil)}}, nil
		case protocol.MethodChannelsSideStart:
			return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, protocol.Errorf(protocol.CodeMethodNotFound, "unknown method %q", req.Method))}}, nil
		case protocol.MethodChannelsRuntimeSnapshot:
			return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, s.snapshot, nil)}}, nil
		default:
			return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, map[string]any{}, nil)}}, nil
		}
	}
	return nil, nil
}

func TestChannelSideQueryFallsBackOnLegacyDaemon(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	top := ch.Topics[0]
	a.selectTopic(ch.ID, top.ID)

	srv := &legacySideDaemonServer{
		snapshot: channelRuntimeSnapshot{
			RunningCount: 1,
			Topics: map[string]channelTopicRuntimeSnapshot{
				top.ID: {
					Members: map[string]channels.MemberRuntime{
						mac.ID: {
							State:      channels.MemberRunning,
							StartedAt:  time.Now().Add(-12 * time.Second),
							Queued:     2,
							ToolCount:  3,
							ActiveTool: "read",
						},
					},
				},
			},
		},
	}
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		for {
			frame, err := ipc.ReadFrame(server)
			if err != nil {
				return
			}
			replies, err := srv.Handle("", frame)
			if err != nil {
				return
			}
			for _, reply := range replies {
				if ipc.WriteFrame(server, reply) != nil {
					return
				}
			}
		}
	}()
	a.agentRPC = newAgentClientForTest(ipc.NewClient(client))
	a.channels.daemonBacked = true
	a.channels.daemonSideQuery = true

	d := a.openChannelSideQuery(ch.ID, top.ID, mac.ID, "")
	if d == nil {
		tst.Fatal("failed to open side query")
	}
	a.runChannelSideQuery(d, sidequery.Request{Kind: "progress"})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.stateMu.Lock()
		done := !d.busy
		a.stateMu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if d.busy {
		tst.Fatal("side query stayed busy")
	}
	if strings.Contains(d.result, "旁路查询不可用") || strings.Contains(d.result, "unavailable") {
		tst.Fatalf("expected fallback result, got unavailable error: %s", d.result)
	}
	if !strings.Contains(d.result, "Mac") || !strings.Contains(d.result, "排队 2 条") || !strings.Contains(d.result, "工具 3 次") {
		tst.Fatalf("fallback result missing live daemon snapshot fields: %s", d.result)
	}
	if a.channels.daemonSideQuery {
		tst.Fatal("daemonSideQuery should be marked false after method_not_found fallback")
	}
}

func TestChannelSideQueryAISummaryAction(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	top := ch.Topics[0]
	a.selectTopic(ch.ID, top.ID)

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
	msgs, _ := a.channels.store.ListTopicMessages(top.ID, 0)
	if len(msgs) != 0 {
		tst.Fatalf("AI summary created topic messages: %+v", msgs)
	}
}
