package channels

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func pairedCaller(deviceID string, rev uint64, extra ...string) *protocol.CallerContext {
	scopes := append(protocol.DefaultMobileScopes(), extra...)
	return &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: deviceID,
		Scopes:   protocol.NormalizeScopes(scopes),
		ScopeRev: rev,
	}
}

func assertCallerSnapshot(t *testing.T, got, want *protocol.CallerContext) {
	t.Helper()
	if got == nil {
		t.Fatalf("missing caller snapshot, want device %s rev %d", want.DeviceID, want.ScopeRev)
	}
	if got.Kind != want.Kind || got.DeviceID != want.DeviceID || got.ScopeRev != want.ScopeRev ||
		!reflect.DeepEqual(protocol.NormalizeScopes(got.Scopes), protocol.NormalizeScopes(want.Scopes)) {
		t.Fatalf("caller snapshot = %+v, want %+v", got, want)
	}
}

func TestPairedCallerInheritedAcrossMultiHopDispatch(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	extra, err := h.store.AddMember(Member{ChannelID: ch.ID, Handle: "qa2", DisplayName: "复核", AgentKind: "codex", WorkDir: "/tmp/c", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	caller := pairedCaller("dev-hop", 3)
	ctx := protocol.WithCaller(context.Background(), caller)

	if _, err := h.SendUserMessage(ctx, ch.ID, top.ID, "检查变更"); err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok || first.Member.ID != a.ID {
		t.Fatalf("missing first turn: ok=%v member=%s", ok, first.Member.ID)
	}
	assertCallerSnapshot(t, first.Caller, caller)

	dispatch := func(req TurnRequest, target, text string) {
		t.Helper()
		tk := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID, Attempt: req.Attempt}
		res := h.ChannelTool("", tk, channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Mode: "assign", Target: target, Text: text}})
		if res.Error != "" {
			t.Fatalf("member_dispatch to %s failed: %s", target, res.Error)
		}
	}
	dispatch(first, b.Handle, "核对结果")
	h.OnTurnDone(context.Background(), ch.ID, top.ID, a.ID, "已交给测试")

	second, ok := d.pop()
	if !ok || second.Member.ID != b.ID {
		t.Fatalf("missing second hop: ok=%v member=%s", ok, second.Member.ID)
	}
	assertCallerSnapshot(t, second.Caller, caller)

	dispatch(second, extra.Handle, "复核结果")
	h.OnTurnDone(context.Background(), ch.ID, top.ID, b.ID, "已转交复核")

	third, ok := d.pop()
	if !ok || third.Member.ID != extra.ID {
		t.Fatalf("missing third hop: ok=%v member=%s", ok, third.Member.ID)
	}
	assertCallerSnapshot(t, third.Caller, caller)
}

func TestQueuedTriggerKeepsOwnCallerSnapshot(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
	firstCaller := pairedCaller("dev-one", 5)
	secondCaller := pairedCaller("dev-two", 9)

	if _, err := h.SendUserMessage(protocol.WithCaller(context.Background(), firstCaller), ch.ID, top.ID, "@dev 第一条"); err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok || first.Member.ID != a.ID {
		t.Fatalf("missing first turn: ok=%v", ok)
	}
	assertCallerSnapshot(t, first.Caller, firstCaller)

	// Queue a second request from a different paired device while the member is busy.
	if _, err := h.SendUserMessage(protocol.WithCaller(context.Background(), secondCaller), ch.ID, top.ID, "@dev 第二条"); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("busy member started a second turn instead of queueing")
	}
	h.OnTurnDone(context.Background(), ch.ID, top.ID, a.ID, "完成第一条")

	next, ok := d.pop()
	if !ok || next.Member.ID != a.ID {
		t.Fatalf("missing queued turn: ok=%v", ok)
	}
	assertCallerSnapshot(t, next.Caller, secondCaller)
}

func TestTopicManageCreateAssignInheritsPairedCaller(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	caller := pairedCaller("dev-topic", 3)
	ctx := protocol.WithCaller(context.Background(), caller)
	if _, err := h.SendUserMessage(ctx, ch.ID, top.ID, "拆分任务"); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok || req.Member.ID != a.ID {
		t.Fatalf("missing active turn: ok=%v", ok)
	}
	tk := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID, Attempt: req.Attempt}
	res := h.ChannelTool("", tk, channelmcp.Call{Name: "topic_manage", Args: channelmcp.Args{
		Action: "create",
		Title:  "核对结果",
		Target: b.Handle,
		Text:   "核对结果",
	}})
	if res.Error != "" {
		t.Fatalf("topic_manage create failed: %s", res.Error)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("deferred topic assignment woke the target before source turn ended")
	}
	h.OnTurnDone(context.Background(), ch.ID, top.ID, a.ID, "已拆分")
	next, ok := d.pop()
	if !ok || next.Member.ID != b.ID || next.Topic.ID == top.ID {
		t.Fatalf("missing deferred topic turn: ok=%v member=%s topic=%s", ok, next.Member.ID, next.Topic.ID)
	}
	assertCallerSnapshot(t, next.Caller, caller)
}

func TestPairedCallerMCPWriteGuardsAndAudit(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
	var mu sync.Mutex
	var audits []AuthzAuditEvent
	h.SetAuditSink(func(ev AuthzAuditEvent) {
		mu.Lock()
		audits = append(audits, ev)
		mu.Unlock()
	})
	takeAudits := func() []AuthzAuditEvent {
		mu.Lock()
		defer mu.Unlock()
		out := append([]AuthzAuditEvent(nil), audits...)
		audits = nil
		return out
	}

	caller := pairedCaller("dev-mcp", 7)
	ctx := protocol.WithCaller(context.Background(), caller)
	if _, err := h.SendUserMessage(ctx, ch.ID, top.ID, "管理成员"); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok || req.Member.ID != a.ID {
		t.Fatalf("missing active turn: ok=%v", ok)
	}
	tk := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID, Attempt: req.Attempt}
	call := func(name string, args channelmcp.Args) channelmcp.Result {
		return h.ChannelTool("", tk, channelmcp.Call{Name: name, Args: args})
	}

	res := call("member_manage", channelmcp.Args{Action: "create", Handle: "helper"})
	if !strings.Contains(res.Error, protocol.CodeForbiddenScope) || !strings.Contains(res.Error, protocol.ScopeMembersWrite) {
		t.Fatalf("member_manage create should be denied for members:write, got %+v", res)
	}
	ev := takeAudits()
	if len(ev) != 1 || ev[0].Kind != "mcp_forbidden_scope" || ev[0].Tool != "member_manage" ||
		ev[0].DeviceID != "dev-mcp" || ev[0].ScopeRev != 7 || ev[0].Action != "create" ||
		ev[0].MissingScope != protocol.ScopeMembersWrite || ev[0].TopicID != top.ID || ev[0].Time == "" {
		t.Fatalf("member_manage audit = %+v", ev)
	}

	res = call("member_manage", channelmcp.Args{Action: "create_profile", Name: "helper"})
	if !strings.Contains(res.Error, protocol.CodeForbiddenScope) || !strings.Contains(res.Error, protocol.ScopeProfilesWrite) {
		t.Fatalf("create_profile should be denied for profiles:write, got %+v", res)
	}
	ev = takeAudits()
	if len(ev) != 1 || ev[0].Tool != "member_manage" || ev[0].Action != "create_profile" ||
		ev[0].MissingScope != protocol.ScopeProfilesWrite || ev[0].DeviceID != "dev-mcp" || ev[0].ScopeRev != 7 {
		t.Fatalf("create_profile audit = %+v", ev)
	}

	res = call("cron_manage", channelmcp.Args{Action: "create", Name: "nightly", Schedule: "@daily", Text: "检查"})
	if !strings.Contains(res.Error, protocol.CodeForbiddenScope) || !strings.Contains(res.Error, protocol.ScopeRuntimeControl) {
		t.Fatalf("cron_manage create should be denied for runtime:control, got %+v", res)
	}
	ev = takeAudits()
	if len(ev) != 1 || ev[0].Kind != "mcp_forbidden_scope" || ev[0].Tool != "cron_manage" ||
		ev[0].DeviceID != "dev-mcp" || ev[0].ScopeRev != 7 || ev[0].Action != "create" ||
		ev[0].MissingScope != protocol.ScopeRuntimeControl || ev[0].TopicID != top.ID {
		t.Fatalf("cron_manage audit = %+v", ev)
	}

	// Default read-only member_manage action stays reachable without members:write.
	res = call("member_manage", channelmcp.Args{Action: "get", MemberID: a.ID})
	if strings.Contains(res.Error, protocol.CodeForbiddenScope) {
		t.Fatalf("read member_manage should not be scope-blocked: %+v", res)
	}
	if got := takeAudits(); len(got) != 0 {
		t.Fatalf("unexpected audit for read action: %+v", got)
	}

	// A paired caller explicitly granted the write scopes can run the write action.
	h.OnTurnDone(context.Background(), ch.ID, top.ID, a.ID, "第一轮完成")
	granted := pairedCaller("dev-granted", 11, protocol.ScopeMembersWrite, protocol.ScopeProfilesWrite, protocol.ScopeRuntimeControl)
	if _, err := h.SendUserMessage(protocol.WithCaller(context.Background(), granted), ch.ID, top.ID, "@dev 继续管理"); err != nil {
		t.Fatal(err)
	}
	next, _ := d.pop()
	nextTk := channelmcp.Ticket{ID: next.SessionKey, Turn: next.MessageID, Attempt: next.Attempt}
	res = h.ChannelTool("", nextTk, channelmcp.Call{Name: "member_manage", Args: channelmcp.Args{Action: "create", Handle: "helper2"}})
	if res.Error != "" {
		t.Fatalf("granted member_manage create rejected: %s", res.Error)
	}
	if got := takeAudits(); len(got) != 0 {
		t.Fatalf("unexpected audit for granted action: %+v", got)
	}
}

func TestCallerTurnPoliciesDeriveFromMissingScopes(t *testing.T) {
	defaultCaller := pairedCaller("dev-default", 1)
	if !CallerNeedsApprovalGuard(defaultCaller) {
		t.Fatal("default mobile caller must suppress AutoApprove")
	}
	rules := CallerTurnPolicies("", defaultCaller)
	if len(rules) == 0 {
		t.Fatal("default mobile caller must receive turn policies")
	}
	denies := map[policy.Capability]int{}
	for _, r := range rules {
		if r.Remote != "" {
			t.Fatalf("unexpected remote rule: %+v", r)
		}
		denies[r.Deny]++
	}
	for _, cap := range []policy.Capability{policy.CapWrite, policy.CapExec, policy.CapBuild, policy.CapInstall} {
		if denies[cap] == 0 {
			t.Fatalf("missing deny rule for %s: %+v", cap, rules)
		}
	}

	// With files:write + terminal:use but no git:write, only git write commands stay blocked.
	partial := pairedCaller("dev-git", 2, protocol.ScopeFilesWrite, protocol.ScopeTerminalUse)
	if !CallerNeedsApprovalGuard(partial) {
		t.Fatal("caller missing git:write must still suppress AutoApprove")
	}
	gitRules := CallerTurnPolicies("", partial)
	if len(gitRules) == 0 {
		t.Fatal("missing git:write caller must receive git write rules")
	}
	for _, r := range gitRules {
		if r.Deny != policy.CapExec || !strings.HasPrefix(r.Match, "git ") {
			t.Fatalf("unexpected non-git rule: %+v", r)
		}
	}
	commitCaps, commitText := policy.ClassifyTool("git commit -m test", "execute", []byte(`{"command":"git commit -m test"}`), nil)
	if rule := policy.Check(gitRules, "", commitCaps, commitText); rule == nil {
		t.Fatal("git commit should be denied when git:write is missing")
	}
	statusCaps, statusText := policy.ClassifyTool("git status", "execute", []byte(`{"command":"git status"}`), nil)
	if rule := policy.Check(gitRules, "", statusCaps, statusText); rule != nil {
		t.Fatalf("git status should stay allowed: %+v", rule)
	}

	full := pairedCaller("dev-full", 3,
		protocol.ScopeRuntimeControl, protocol.ScopeFilesWrite, protocol.ScopeGitWrite, protocol.ScopeTerminalUse)
	if CallerNeedsApprovalGuard(full) {
		t.Fatal("fully scoped caller should keep AutoApprove behavior")
	}
	if rules := CallerTurnPolicies("", full); len(rules) != 0 {
		t.Fatalf("fully scoped caller should add no rules: %+v", rules)
	}
}

func TestTopicManageUpdateRequiresRuntimeControl(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
	var mu sync.Mutex
	var audits []AuthzAuditEvent
	h.SetAuditSink(func(ev AuthzAuditEvent) {
		mu.Lock()
		audits = append(audits, ev)
		mu.Unlock()
	})

	caller := pairedCaller("dev-topic-update", 4)
	if _, err := h.SendUserMessage(protocol.WithCaller(context.Background(), caller), ch.ID, top.ID, "更新话题"); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok || req.Member.ID != a.ID {
		t.Fatalf("missing active turn: ok=%v", ok)
	}
	tk := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID, Attempt: req.Attempt}
	res := h.ChannelTool("", tk, channelmcp.Call{Name: "topic_manage", Args: channelmcp.Args{
		Action:  "update",
		TopicID: top.ID,
		Title:   "更新后的标题",
	}})
	if !strings.Contains(res.Error, protocol.CodeForbiddenScope) || !strings.Contains(res.Error, protocol.ScopeRuntimeControl) {
		t.Fatalf("topic_manage update should require runtime:control, got %+v", res)
	}
	mu.Lock()
	gotAudits := append([]AuthzAuditEvent(nil), audits...)
	mu.Unlock()
	if len(gotAudits) != 1 {
		t.Fatalf("topic_manage update audits = %+v, want 1", gotAudits)
	}
	ev := gotAudits[0]
	if ev.Kind != "mcp_forbidden_scope" || ev.Tool != "topic_manage" || ev.Action != "update" ||
		ev.MissingScope != protocol.ScopeRuntimeControl || ev.DeviceID != "dev-topic-update" ||
		ev.ScopeRev != 4 || ev.TopicID != top.ID || ev.Time == "" {
		t.Fatalf("topic_manage update audit = %+v", ev)
	}
	updated, err := h.store.GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title == "更新后的标题" {
		t.Fatal("denied topic_manage update mutated the topic")
	}

	// A caller holding runtime:control may update the topic.
	h.OnTurnDone(context.Background(), ch.ID, top.ID, a.ID, "第一轮完成")
	granted := pairedCaller("dev-topic-granted", 5, protocol.ScopeRuntimeControl)
	if _, err := h.SendUserMessage(protocol.WithCaller(context.Background(), granted), ch.ID, top.ID, "@dev 继续"); err != nil {
		t.Fatal(err)
	}
	next, _ := d.pop()
	nextTk := channelmcp.Ticket{ID: next.SessionKey, Turn: next.MessageID, Attempt: next.Attempt}
	res = h.ChannelTool("", nextTk, channelmcp.Call{Name: "topic_manage", Args: channelmcp.Args{
		Action:  "update",
		TopicID: top.ID,
		Title:   "已授权更新",
	}})
	if res.Error != "" {
		t.Fatalf("granted topic_manage update rejected: %s", res.Error)
	}
	updated, err = h.store.GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "已授权更新" {
		t.Fatalf("topic title = %q, want updated", updated.Title)
	}
	mu.Lock()
	if len(audits) != 1 {
		t.Fatalf("unexpected new audit for granted action: %+v", audits)
	}
	mu.Unlock()
}
