package channelsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/systemapi"
)

type fakeDaemonDriver struct {
	mu      sync.Mutex
	started []channels.TurnRequest
}

func (f *fakeDaemonDriver) SendTurn(_ context.Context, req channels.TurnRequest) error {
	f.mu.Lock()
	f.started = append(f.started, req)
	f.mu.Unlock()
	return nil
}

func (f *fakeDaemonDriver) CancelMember(string, string, string) {}
func (f *fakeDaemonDriver) CloseMember(string, string, string)  {}

func (f *fakeDaemonDriver) pop() (channels.TurnRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.started) == 0 {
		return channels.TurnRequest{}, false
	}
	req := f.started[0]
	f.started = f.started[1:]
	return req, true
}

func TestDaemonHostedRelayDirectMCPAndSnapshot(t *testing.T) {
	var evMu sync.Mutex
	var events []string
	agents := acpservice.New(func(string, any) {})
	svc, err := New(Options{
		DBPath: filepath.Join(t.TempDir(), "channels.sqlite"),
		Agents: agents,
		Broadcast: func(kind string, _ any) {
			evMu.Lock()
			events = append(events, kind)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Verify systemapi allows subscribing to all new channel events.
	reg := rpc.NewRegistry()
	svc.Register(reg)
	sys := systemapi.New(reg, rpc.NewHub(), 1)
	subRaw, _ := json.Marshal(protocol.SubscribeParams{
		Kinds: []string{protocol.EventChannelEvent, protocol.EventChannelApproval, protocol.EventChannelPolicy},
	})
	if _, err := sys.Subscribe(context.Background(), subRaw); err != nil {
		t.Fatalf("systemapi rejected channel events: %v", err)
	}
	descAny, err := sys.Describe(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	desc := descAny.(protocol.DescribeResult)
	hasList := false
	for _, m := range desc.Methods {
		if m == protocol.MethodChannelsList {
			hasList = true
		}
	}
	if !hasList {
		t.Fatalf("describe missing %s", protocol.MethodChannelsList)
	}

	// Swap in deterministic driver and run a 2-hop relay with zero GUI clients connected.
	fakeDrv := &fakeDaemonDriver{}
	svc.hub = channels.NewHub(svc.store, fakeDrv, nil)
	svc.hub.SetOnEvent(func(ev channels.ChangeEvent) {
		if svc.broadcast != nil {
			svc.broadcast(protocol.EventChannelEvent, ev)
		}
	})
	agents.MCP.SetDirectHandler(func(tk channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
		return svc.hub.ChannelTool("", tk, call)
	})

	ch, err := svc.store.CreateChannel(channels.Channel{ProjectKey: "CodeBay-GO", Name: "daemon-test", IsolationMode: channels.IsolationShared})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	qa, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "qa", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	topID := ch.Topics[0].ID

	// Send via RPC method with no window attached.
	sendReq, _ := json.Marshal(map[string]any{
		"id":     "1",
		"method": protocol.MethodChannelsSend,
		"params": map[string]any{
			"channel_id": ch.ID,
			"topic_id":   topID,
			"text":       "@dev 请排查并移交",
		},
	})
	respRaw := reg.Handle(context.Background(), sendReq)
	var resp struct {
		Error *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(respRaw, &resp); err != nil || resp.Error != nil {
		t.Fatalf("channels.send RPC failed: err=%v resp=%s", err, string(respRaw))
	}
	r1, ok := fakeDrv.pop()
	if !ok || r1.Member.ID != dev.ID {
		t.Fatalf("expected dev turn, got ok=%v req=%+v", ok, r1)
	}

	// Runtime snapshot must report dev running before completion.
	snap, err := svc.RuntimeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.RunningCount != 1 || snap.Topics[topID].Members[dev.ID].State != channels.MemberRunning {
		t.Fatalf("unexpected runtime snapshot: %+v", snap)
	}

	// Direct in-process MCP call succeeds without any window Router.
	res := svc.hub.ChannelTool("", channelmcp.Ticket{ID: r1.SessionKey, Turn: r1.MessageID}, channelmcp.Call{
		Name: "member_dispatch",
		Args: channelmcp.Args{Mode: "notify", Target: qa.Handle, Text: "daemon-direct-mcp-update"},
	})
	if res.Error != "" {
		t.Fatalf("direct MCP call failed: %s", res.Error)
	}

	// Complete dev turn triggering hop 1 to qa.
	svc.hub.CompleteAttempt(context.Background(), ch.ID, topID, dev.ID, r1.Attempt, "[[请求:@qa 复核]]", 10, &acp.Cost{Amount: 0.01, Currency: "USD"})
	r2, ok := fakeDrv.pop()
	if !ok || r2.Member.ID != qa.ID {
		t.Fatalf("expected qa relay turn, got ok=%v req=%+v", ok, r2)
	}
	if !strings.Contains(r2.Prompt, "daemon-direct-mcp-update") {
		t.Fatalf("qa prompt missing MCP update: %s", r2.Prompt)
	}

	evMu.Lock()
	gotEvents := len(events)
	evMu.Unlock()
	if gotEvents == 0 {
		t.Fatal("expected broadcast channel events")
	}
}

func TestDaemonQuotaWarningTriggersTakeover(t *testing.T) {
	svc, err := New(Options{DBPath: filepath.Join(t.TempDir(), "channels.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	d := &fakeDaemonDriver{}
	svc.hub = channels.NewHub(svc.store, d, nil)
	ch, err := svc.store.CreateChannel(channels.Channel{ProjectKey: "p", Name: "quota"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dev, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "antigravity", WorkDir: dir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "backup", AgentKind: "codex", WorkDir: dir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	_, err = svc.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "原任务", []string{dev.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok {
		t.Fatal("no first turn")
	}
	svc.OnAgentEvent(protocol.EventAgentStatus, acpservice.StatusEvent{ID: first.SessionKey, ChannelAttempt: first.Attempt, Status: acpservice.StatusRunning})
	svc.OnAgentEvent(protocol.EventAgentEntry, acpservice.EntryEvent{ID: first.SessionKey, ChannelAttempt: first.Attempt, Index: 0, Entry: acp.Entry{Kind: acp.EntryAgent, Text: "⚠️ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 2h10m32s."}})
	svc.OnAgentEvent(protocol.EventAgentStatus, acpservice.StatusEvent{ID: first.SessionKey, ChannelAttempt: first.Attempt, Status: acpservice.StatusReady})
	next, ok := d.pop()
	if !ok || next.Member.ID != backup.ID || !strings.Contains(next.Prompt, "原任务") {
		t.Fatal("daemon failed to hand off quota response")
	}
	snap, err := svc.RuntimeSnapshot()
	if err != nil || snap.Topics[top.ID].Members[dev.ID].State != channels.MemberQuota {
		t.Fatal("missing quota runtime", err, snap)
	}
}

func TestMemberDisablePreservesLocalAvatar(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "members.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store, hub: channels.NewHub(store, &fakeDaemonDriver{}, nil)}
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", WorkDir: t.TempDir(), Avatar: "portrait:12", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	topic := ch.Topics[0].ID
	if _, err := svc.hub.SendUserMessageWithMentions(ctx, ch.ID, topic, "hello", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	m.Enabled = false
	if _, _, err := store.UpdateMember(m); err != nil {
		t.Fatal(err)
	}
	// Older windows re-send the saved member over RPC, omitting local-only fields.
	raw, err := json.Marshal(m)
	if err != nil || strings.Contains(string(raw), m.Avatar) {
		t.Fatal("invalid wire member", err)
	}
	if _, err := svc.memberUpdate(ctx, raw); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetMember(m.ID)
	if err != nil || got.Avatar != m.Avatar || got.Enabled {
		t.Fatalf("after RPC: avatar=%q enabled=%v err=%v", got.Avatar, got.Enabled, err)
	}
	req, _ := json.Marshal(map[string]any{"channel_id": ch.ID, "member_id": m.ID, "all_topics": true})
	if _, err := svc.cancelMember(ctx, req); err != nil {
		t.Fatal(err)
	}
	if svc.hub.MemberStatus(ch.ID, topic, m.ID).State != channels.MemberIdle {
		t.Fatal("disabled member still running")
	}
	after, err := store.GetMember(m.ID)
	if err != nil || after.ConfigVersion != got.ConfigVersion || after.Avatar != m.Avatar {
		t.Fatal("cancel rewrote member", err)
	}
}

func TestChannelEditAndRerunRPC(t *testing.T) {
	store, err := channels.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	drv := &fakeDaemonDriver{}
	svc := &Service{store: store, hub: channels.NewHub(store, drv, nil)}
	reg := rpc.NewRegistry()
	svc.Register(reg)
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "测试"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "omp", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: ch.Topics[0].ID, SenderType: channels.SenderUser, Text: "原始消息"})
	if err != nil {
		t.Fatal(err)
	}
	p := channels.EditRequest{ChannelID: ch.ID, TopicID: msg.TopicID, MessageID: msg.ID, Original: msg.Text, Text: "@dev 修改后"}
	raw, _ := json.Marshal(map[string]any{"id": "edit", "method": protocol.MethodChannelsEditAndRerun, "params": p})
	response := reg.Handle(context.Background(), raw)
	if turn, ok := drv.pop(); !ok || turn.Member.ID != m.ID || !turn.ResetSession || !strings.Contains(turn.Prompt, p.Text) {
		t.Fatalf("bad rerun: %s", response)
	}
}

func TestDaemonChannelContextSnapshot(t *testing.T) {
	svc, err := New(Options{DBPath: filepath.Join(t.TempDir(), "channels.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	d := &fakeDaemonDriver{}
	svc.hub = channels.NewHub(svc.store, d, nil)
	ch, err := svc.store.CreateChannel(channels.Channel{ProjectKey: "p", Name: "context"})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "agent", AgentKind: "omp", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	for _, used := range []uint64{81000, 21000} {
		if _, err := svc.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "test", []string{mem.ID}, nil); err != nil {
			t.Fatal(err)
		}
		r, ok := d.pop()
		if !ok {
			t.Fatal("missing request")
		}
		svc.OnAgentEvent(protocol.EventAgentStatus, acpservice.StatusEvent{ID: r.SessionKey, ChannelAttempt: r.Attempt, Status: acpservice.StatusRunning})
		svc.OnAgentEvent(protocol.EventAgentEntry, acpservice.EntryEvent{ID: r.SessionKey, ChannelAttempt: r.Attempt, Index: 0, Entry: acp.Entry{Kind: acp.EntryAgent, Text: "reply", Tokens: 45}})
		svc.OnAgentEvent(protocol.EventAgentStatus, acpservice.StatusEvent{ID: r.SessionKey, ChannelAttempt: r.Attempt, Status: acpservice.StatusReady, Context: &acp.TurnContext{Used: used, Size: 100000}})
	}
	rows, err := svc.store.ListTopicMessages(top.ID, 0)
	if err != nil || len(rows) != 4 || rows[1].Context == nil || rows[3].Context == nil || rows[1].Context.Used != 81000 || rows[3].Context.Used != 21000 {
		t.Fatal("wrong historical usage", rows, err)
	}
}
