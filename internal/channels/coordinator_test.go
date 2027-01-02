package channels

import (
	"context"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/policy"
)

func TestCoordinatorDelegatesWithoutExecution(t *testing.T) {
	h, d, ch, top, lead, worker := team(t)
	ctx := context.Background()
	iso, snap := &fakeIsolator{}, &fakeSnapshotter{}
	h.SetWorkspaceIsolator(iso)
	h.SetSnapshotter(snap)
	top.IsolationMode = IsolationWorktree
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	root, err := h.SendUserMessage(ctx, ch.ID, top.ID, "实现订单导出")
	if err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok || first.Member.ID != lead.ID || first.WorktreeBranch != "" || iso.calls != 0 || snap.seq != 0 || first.ReadOnly {
		t.Fatalf("lead took an execution workspace: %+v, worktrees=%d snapshots=%d", first, iso.calls, snap.seq)
	}
	if !strings.Contains(first.Prompt, promptLeadWarmHint) || !strings.Contains(first.Prompt, "Never execute concrete work") {
		t.Fatal("missing coordination-only instruction")
	}
	for _, cap := range policy.Capabilities {
		if policy.Check(first.ExecutionPolicies(), lead.Remote, []policy.Capability{cap}, "") == nil {
			t.Fatalf("coordinator allowed %v", cap)
		}
	}
	ticket := channelmcp.Ticket{ID: first.SessionKey, Turn: first.MessageID}
	result := h.ChannelTool(lead.Remote, ticket, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Path: "result.txt"}, Data: []byte("not a real result")})
	if result.Error == "" {
		t.Fatal("coordinator published an artifact")
	}
	result = h.ChannelTool(lead.Remote, ticket, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Mode: "assign_review", Target: worker.Handle, Text: "实现订单导出"}})
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, lead.ID, "已交给专业成员")
	next, ok := d.pop()
	if !ok || next.Member.ID != worker.ID || next.WorktreeBranch == "" || iso.calls != 1 || snap.seq != 1 || len(next.ExecutionPolicies()) != 0 {
		t.Fatalf("worker not dispatched with execution rights: %+v", next)
	}
	if !strings.Contains(next.Prompt, "实现订单导出") {
		t.Fatal("lost task")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, worker.ID, "实现完成，相关测试通过")
	ret, ok := d.pop()
	if !ok || ret.Member.ID != lead.ID || !strings.Contains(ret.Prompt, "Summarize confirmed progress") || !strings.Contains(ret.Prompt, "相关测试通过") {
		t.Fatalf("missing progress return: %+v", ret)
	}
	if iso.calls != 1 || snap.seq != 2 || len(ret.ExecutionPolicies()) != len(policy.Capabilities) {
		t.Fatal("lead return acquired execution capacity")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, lead.ID, "已完成订单导出，成员报告相关测试通过")
	w, err := h.store.Workspace(top.ID)
	if err != nil || w.Turn(next.MessageID).Root != root.ID {
		t.Fatal("lost task root", err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("unwanted relay")
	}
}

func TestCoordinatorRoleIsGroupScopedAndDynamic(t *testing.T) {
	lead := Member{ID: "lead", Handle: "lead", Enabled: true, Kind: MemberExec, RoleKind: RoleDev, Remote: "vm"}
	worker := Member{ID: "dev", Handle: "dev", Enabled: true, Kind: MemberExec, RoleKind: RoleDev, Remote: "vm"}
	ch := Channel{LeadMemberID: lead.ID, Members: []Member{lead, worker}}
	route := TaskRoute{Key: string(RoleDev), Name: "开发", MemberID: lead.ID}
	if m, ok := ch.RouteTask(route); !ok || m.ID != worker.ID {
		t.Fatalf("route selected coordinator: %+v", m)
	}
	if ch.SupportsDuty(lead, RoleDev) || ch.SupportsDuty(lead, RoleBuild) || ch.SupportsDuty(lead, RoleDebug) {
		t.Fatal("coordinator eligible for execution")
	}
	if r, ok := Arbitrate(RouteInput{Channel: ch, Need: policy.CapExec}); !ok || r.Member.ID != worker.ID {
		t.Fatal("arbitration selected coordinator")
	}
	if r, ok := RerouteFor(ch, worker, policy.Rule{Deny: policy.CapBuild, Reroute: lead.Handle}, RouteInput{Need: policy.CapBuild}); ok && r.Member.ID == lead.ID {
		t.Fatal("policy reroute selected coordinator")
	}
	if len(MemberConfiguredPolicies(ch, lead)) != 0 {
		t.Fatal("coordinator leaked into persistent policies")
	}
	ch.LeadMemberID = worker.ID
	if len((TurnRequest{Channel: ch, Member: lead}).ExecutionPolicies()) != 0 || len((TurnRequest{Channel: ch, Member: worker}).ExecutionPolicies()) != len(policy.Capabilities) {
		t.Fatal("role change left stale restrictions")
	}
	ch.Kind = ChannelDM
	if ch.IsCoordinator(worker) || len((TurnRequest{Channel: ch, Member: worker}).ExecutionPolicies()) != 0 || strings.Contains(BuildPrompt(ch, Topic{}, worker, nil, nil, false, false), promptLeadWarmHint) {
		t.Fatal("DM was treated as lead")
	}
}

func TestCoordinatorNotQuotaReplacement(t *testing.T) {
	h, _, ch, top, lead, worker := quotaTeam(t)
	if _, ok := h.quotaReplacement(ch, top, worker, WorkTurn{}, worker.WorkDir); ok {
		t.Fatal("coordinator picked as quota fallback")
	}
	if _, ok := h.quotaReplacement(ch, top, lead, WorkTurn{}, lead.WorkDir); ok {
		t.Fatal("coordinator task silently converted to execution")
	}
}

func TestCoordinatorRoleSwitchOnWarmHubTurn(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	if _, err := h.SendUserMessage(ctx, ch.ID, top.ID, "你好"); err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok || first.Member.ID != a.ID || len(first.ExecutionPolicies()) == 0 {
		t.Fatal("missing lead turn")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "你好")
	ch.LeadMemberID = b.ID
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "具体开发任务", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	former, ok := d.pop()
	if !ok || former.Member.ID != a.ID || len(former.ExecutionPolicies()) != 0 || strings.Contains(former.Prompt, promptLeadWarmHint) {
		t.Fatal("former lead retained coordination restrictions")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "已完成")
	if _, err := h.SendUserMessage(ctx, ch.ID, top.ID, "当前进展？"); err != nil {
		t.Fatal(err)
	}
	current, ok := d.pop()
	if !ok || current.Member.ID != b.ID || len(current.ExecutionPolicies()) == 0 || !strings.Contains(current.Prompt, promptLeadWarmHint) {
		t.Fatal("new lead not restricted")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, b.ID, "开发已完成")
	if _, ok := d.pop(); ok {
		t.Fatal("status reply relayed unexpectedly")
	}
}
