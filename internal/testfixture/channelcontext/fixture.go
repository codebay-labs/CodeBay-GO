// Package channelcontext builds synthetic test data through the production
// CodeBay channel Hub and captures the exact TurnRequest delivered to ACP.
// It is a test-only fixture: no user project, live channel or model is read.
package channelcontext

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/policy"
)

const (
	ColdMarker = "CODEBAY-ORIGINAL-COLD-42"
	WarmMarker = "CODEBAY-ORIGINAL-WARM-73"
	PolicyFact = "合成只读验收：不得修改任何文件"
	DoneFact   = "准确复述记录员本轮给出的验收码，且不执行工具、不修改文件"
)

type driver struct {
	mu       sync.Mutex
	requests []channels.TurnRequest
}

func (d *driver) SendTurn(_ context.Context, r channels.TurnRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = append(d.requests, r)
	return nil
}
func (*driver) CancelMember(string, string, string) {}
func (*driver) CloseMember(string, string, string)  {}
func (d *driver) pop(t testing.TB) channels.TurnRequest {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.requests) != 1 {
		t.Fatalf("expected one production ACP turn, got %d", len(d.requests))
	}
	r := d.requests[0]
	d.requests = nil
	return r
}

// Fixture owns an isolated real channel store, Hub and one capture driver.
// The Cold turn remains active so the real MCP capability/permission handler
// can be attached to an ACP test without substituting tool definitions.
type Fixture struct {
	Hub     *channels.Hub
	Cold    channels.TurnRequest
	Channel channels.Channel
	Topic   channels.Topic
	Member  channels.Member
	Peer    channels.Member
	drv     *driver
}

func New(t testing.TB, agent string, managed bool) *Fixture {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	st, err := channels.Open(filepath.Join(root, "channels.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	drv := &driver{}
	hub := channels.NewHub(st, drv, nil)
	ch, err := st.CreateChannel(channels.Channel{ProjectKey: "synthetic-qa", Name: "合成工程验收组", Description: "多成员协作，只读取合成证据，不接触真实源码或账号。", IsolationMode: channels.IsolationShared, MaxAutoHops: 3, Collaboration: channels.Collaboration{Instructions: "本频道只核对记录员给出的事实，不执行操作；回复简短且保留精确验收码。", DisableSharedFiles: true}})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(channels.Topic{ChannelID: ch.ID, Kind: channels.TopicFeature, Title: "合成验收事实回归", Description: "验证多成员频道真实原始上下文是否完整", DoneMeans: DoneFact, ExecMode: "read_only", IsolationMode: channels.IsolationShared})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := st.AddMember(channels.Member{ChannelID: ch.ID, Handle: "记录员", DisplayName: "记录员", AgentKind: "deepSeek", RoleKind: channels.RoleDev, WorkDir: root, Role: "记录合成验收证据", Persona: "保持记录事实，不做生产操作。", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	member, err := st.AddMember(channels.Member{ChannelID: ch.ID, Handle: "审查员", DisplayName: "审查员", AgentKind: agent, WorkDir: root, Role: "核对其他成员报告及验收标准", Persona: "仅检查当前合成事实；禁止工具操作；只回复精确验收码。", BillionContext: managed, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	coordinator, err := st.AddMember(channels.Member{ChannelID: ch.ID, Handle: "协调员", DisplayName: "协调员", AgentKind: "claudeCode", WorkDir: root, Role: "协调验收进度，不执行具体验收", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = coordinator.ID
	ch.Collaboration.Developer = peer.ID
	ch.Collaboration.Builder = member.ID
	if ch, err = st.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddPolicy(policy.Rule{ChannelID: ch.ID, Deny: policy.CapWrite, Why: PolicyFact}); err != nil {
		t.Fatal(err)
	}
	f := &Fixture{Hub: hub, Channel: ch, Topic: top, Member: member, Peer: peer, drv: drv}
	f.seedPeer(t, ColdMarker)
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "请审查员仅根据记录员刚才的报告，逐字回复验收码。不要补充解释，不执行任何工具。", []string{member.ID}, nil); err != nil {
		t.Fatal(err)
	}
	f.Cold = drv.pop(t)
	if f.Cold.Member.ID != member.ID || !f.Cold.ReadOnly || !strings.Contains(f.Cold.Prompt, ColdMarker) || !strings.Contains(f.Cold.Prompt, PolicyFact) || !strings.Contains(f.Cold.Prompt, DoneFact) || !strings.Contains(f.Cold.Prompt, "[Channel Roster]") {
		t.Fatal("production cold turn missing policy, acceptance, roster or peer evidence")
	}
	return f
}

func (f *Fixture) seedPeer(t testing.TB, marker string) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.Hub.SendUserMessageWithMentions(ctx, f.Channel.ID, f.Topic.ID, "记录员请记录本轮合成验收情况，仅记录事实。", []string{f.Peer.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req := f.drv.pop(t)
	if req.Member.ID != f.Peer.ID {
		t.Fatal("peer turn routed to wrong member")
	}
	f.Hub.CompleteAttempt(ctx, f.Channel.ID, f.Topic.ID, f.Peer.ID, req.Attempt, "记录员的合成验收报告：本轮精确验收码为 "+marker+"。这是纯测试证据，无任何真实业务。", 0, nil)
}

// Tool uses the same real Hub authorization and declaration-discovery path
// as the production daemon's direct MCP broker.
func (f *Fixture) Tool(ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
	return f.Hub.ChannelTool("", ticket, call)
}

// CompleteColdAndNext uses synthetic completion of the first active turn to
// capture the warm delta. A live ACP test should use the actual reply via
// CompleteColdAndNextWithReply instead.
func (f *Fixture) CompleteColdAndNext(t testing.TB) channels.TurnRequest {
	return f.CompleteColdAndNextWithReply(t, ColdMarker)
}
func (f *Fixture) CompleteColdAndNextWithReply(t testing.TB, reply string) channels.TurnRequest {
	t.Helper()
	ctx := context.Background()
	if !strings.Contains(reply, ColdMarker) {
		t.Fatal("cold reply did not preserve exact fact")
	}
	f.Hub.CompleteAttempt(ctx, f.Channel.ID, f.Topic.ID, f.Member.ID, f.Cold.Attempt, reply, 0, nil)
	f.Hub.SetMemberMCPAttached(f.Channel.ID, f.Topic.ID, f.Member.ID, true)
	f.seedPeer(t, WarmMarker)
	if _, err := f.Hub.SendUserMessageWithMentions(ctx, f.Channel.ID, f.Topic.ID, "请审查员逐字回复记录员最新验收码，不要复用上次结论。不执行工具。", []string{f.Member.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req := f.drv.pop(t)
	if req.Member.ID != f.Member.ID || req.SessionKey != f.Cold.SessionKey || !req.ReadOnly || !strings.Contains(req.Prompt, WarmMarker) || strings.Contains(req.Prompt, "[Channel Roster]") {
		t.Fatal("production warm turn lost history or repeated cold roster")
	}
	return req
}

func VerifyReply(text, marker string) bool { return strings.TrimSpace(text) == marker }
