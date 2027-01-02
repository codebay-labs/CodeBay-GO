package channels

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/policy"
)

func TestChannelRulePersistenceAndDispatch(t *testing.T) {
	h, d, ch, top, lead, qa := team(t)
	ch.Collaboration = Collaboration{Builder: qa.ID, Mode: "once", Instructions: "验收附带日志"}
	saved, err := h.store.UpdateChannel(ch)
	if err != nil || !reflect.DeepEqual(saved.Collaboration, ch.Collaboration) {
		t.Fatal(saved, err)
	}
	list, err := h.store.ListChannels()
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0].Collaboration, ch.Collaboration) {
		t.Fatal(list, err)
	}
	ctx := context.Background()
	h.SendUserMessage(ctx, ch.ID, top.ID, "验证改动")
	first, ok := d.pop()
	if !ok || !strings.Contains(first.Prompt, "验收附带日志") || !strings.Contains(first.Prompt, "role:build") {
		t.Fatal(first.Prompt)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, lead.ID, "[[请求:role:build 编译]]")
	next, ok := d.pop()
	if !ok || next.Member.ID != qa.ID {
		t.Fatal("route missing")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, qa.ID, "[[请求:@dev 复查]]")
	if _, ok = d.pop(); ok {
		t.Fatal("relay escaped channel limit")
	}
	ch.Collaboration.Instructions = "调整后只回复本轮"
	ch.Collaboration.Mode = "direct"
	if _, err = h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	h.SendUserMessage(ctx, ch.ID, top.ID, "验证改动")
	first, _ = d.pop()
	if !strings.Contains(first.Prompt, ch.Collaboration.Instructions) || strings.Contains(first.Prompt, "验收附带日志") || !strings.Contains(first.Prompt, promptLeadWarmHint) {
		t.Fatal("stale rules", first.Prompt)
	}
	call := channelmcp.Call{Name: "member_dispatch", Args: channelmcp.Args{Target: "role:build", Text: "编译"}}
	result := h.ChannelTool(lead.Remote, channelmcp.Ticket{ID: first.SessionKey, Turn: first.MessageID}, call)
	if result.Error == "" {
		t.Fatal("MCP bypassed channel limit")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, lead.ID, "结束")
	h.SendUserMessage(ctx, ch.ID, top.ID, "@qa 手动指定")
	if got, ok := d.pop(); !ok || got.Member.ID != qa.ID {
		t.Fatal("explicit mention lost")
	}
	if _, err = h.store.DeleteMember(qa.ID); err != nil {
		t.Fatal(err)
	}
	fresh, err := h.store.GetChannel(ch.ID)
	if err != nil || fresh.Collaboration.Builder != "" || fresh.Collaboration.Instructions != ch.Collaboration.Instructions {
		t.Fatal(fresh, err)
	}
}

func TestChannelDutySelection(t *testing.T) {
	ch := Channel{Members: []Member{
		{ID: "a", Enabled: true, Remote: "orb", Role: "只读排查，不改代码、不编译"},
		{ID: "b", Enabled: true, Role: "负责本机编译、验收"},
		{ID: "c", Enabled: true, Role: "开发"},
	}}
	for role, want := range map[RoleKind]string{RoleDev: "c", RoleBuild: "b", RoleDebug: "a"} {
		if m, ok := ch.RouteDuty(role); !ok || m.ID != want {
			t.Fatalf("%v: %v %v", role, m, ok)
		}
	}
	ch.Collaboration.Builder = "a"
	if m, ok := ch.RouteDuty(RoleBuild); !ok || m.ID != "b" {
		t.Fatal("read-only member selected")
	}
	ch.Policies = []policy.Rule{{Remote: "", Deny: policy.CapBuild}}
	if _, ok := ch.RouteDuty(RoleBuild); ok {
		t.Fatal("prohibited member selected")
	}
	ch.Members = append(ch.Members, Member{ID: "d", Enabled: true, Role: "开发"})
	if _, ok := ch.RouteDuty(RoleDev); ok {
		t.Fatal("ambiguous owner")
	}
}

func TestChannelSkillModesSurviveEditing(t *testing.T) {
	h, _, _, _, a, _ := team(t)
	a.Persona = "  只引用真实证据\n旧设置 @Mac  "
	a.Skills = []string{"investigate"}
	for _, mode := range []SkillMode{"", SkillOff, SkillAuto, SkillManual} {
		a.SkillMode = mode
		fresh, _, err := h.store.UpdateMember(a)
		if err != nil || fresh.Persona != a.Persona || len(fresh.Skills) != 1 || fresh.EffectiveSkillMode() != a.EffectiveSkillMode() {
			t.Fatal(fresh, err)
		}
	}
}

func TestChannelCollaborationFeatureToggles(t *testing.T) {
	h, d, ch, top, lead, _ := team(t)
	ch.Collaboration = Collaboration{
		DisableSharedChat:        true,
		DisableSharedWorkspace:   true,
		DisableSharedFiles:       true,
		DisableDuplicateDetect:   true,
		DisableIncrementalReport: true,
		DisableDecisionPause:     true,
	}
	saved, err := h.store.UpdateChannel(ch)
	if err != nil || !reflect.DeepEqual(saved.Collaboration, ch.Collaboration) {
		t.Fatal(saved, err)
	}
	ctx := context.Background()
	h.SendUserMessage(ctx, ch.ID, top.ID, "测试开关")
	first, ok := d.pop()
	if !ok {
		t.Fatal("missing first turn")
	}
	ticket := channelmcp.Ticket{ID: first.SessionKey, Turn: first.MessageID}
	if res := h.ChannelTool(lead.Remote, ticket, channelmcp.Call{Name: "channel_messages"}); res.Error == "" {
		t.Fatal("expected shared chat disabled error")
	}
	if res := h.ChannelTool(lead.Remote, ticket, channelmcp.Call{Name: "workspace_get"}); res.Error == "" {
		t.Fatal("expected shared workspace disabled error")
	}
	if res := h.ChannelTool(lead.Remote, ticket, channelmcp.Call{Name: "artifact_read", Args: channelmcp.Args{Action: "list"}}); res.Error == "" {
		t.Fatal("expected shared files disabled error")
	}
}

func TestChannelCustomTaskRoutesAndPolicyUpdate(t *testing.T) {
	h, _, ch, _, lead, qa := team(t)
	ch.Collaboration.RoutesCustomized = true
	ch.Collaboration.Routes = []TaskRoute{
		{Name: "数据分析", MemberID: qa.ID},
		{Name: "文案撰写", MemberID: lead.ID},
	}
	saved, err := h.store.UpdateChannel(ch)
	if err != nil || len(saved.Collaboration.EffectiveRoutes()) != 2 {
		t.Fatal(saved, err)
	}
	if m, ok := saved.RouteDuty(RoleKind("数据分析")); !ok || m.ID != qa.ID {
		t.Fatalf("custom route failed: %v %v", m, ok)
	}
	if !strings.Contains(saved.rulesText(), "数据分析 owner") || !strings.Contains(saved.rulesText(), "role:数据分析") {
		t.Fatalf("rulesText missing custom route: %s", saved.rulesText())
	}

	r, err := h.store.AddPolicy(policy.Rule{
		ChannelID: ch.ID,
		Remote:    "vm121",
		Deny:      policy.CapBuild,
		Why:       "内存太小",
		Reroute:   "qa",
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Deny = policy.CapInstall
	r.Why = "不允许私自装包"
	r.Match = "pip"
	if _, err := h.store.UpdatePolicy(r); err != nil {
		t.Fatal(err)
	}
	pols, err := h.store.ListPolicies(ch.ID)
	if err != nil || len(pols) != 1 || pols[0].Deny != policy.CapInstall || pols[0].Why != "不允许私自装包" || pols[0].Match != "pip" {
		t.Fatalf("policy not updated: %+v %v", pols, err)
	}
}

func TestResolveUserTargetsAndRouteTieBreak(t *testing.T) {
	ch := Channel{
		ID:           "ch1",
		LeadMemberID: "lead",
		Members: []Member{
			{ID: "lead", Handle: "lead", DisplayName: "Lead", Enabled: true, Remote: "vm1", WorkDir: "/repo"},
			{ID: "b1", Handle: "build1", DisplayName: "Build1", Enabled: true, RoleKind: RoleBuild, Remote: "vm1", WorkDir: "/repo"},
			{ID: "b2", Handle: "build2", DisplayName: "Build2", Enabled: true, RoleKind: RoleBuild, Remote: "mac", WorkDir: "/repo"},
		},
		Policies: []policy.Rule{
			{Remote: "vm1", Deny: policy.CapBuild, Why: "shared vm"},
		},
		Collaboration: Collaboration{
			RoutesCustomized: true,
			Routes: []TaskRoute{
				{Key: string(RoleBuild), Name: "编译验收", Keywords: []string{"打包", "build"}},
			},
		},
	}

	if m, ok := ch.MatchTask("只分析打包问题"); !ok || m.ID != "b2" {
		t.Fatal("text disabled configured build route")
	}

	// Mention beats keyword route and lead.
	targets, kind := ch.ResolveUserTargets("打包验证", []string{"lead"})
	if kind != "mention" || len(targets) != 1 || targets[0].ID != "lead" {
		t.Fatalf("expected mention lead, got %s %+v", kind, targets)
	}
	// Keyword route resolves tie via Arbitrate (vm1 blocked by CapBuild -> mac wins).
	targets, kind = ch.ResolveUserTargets("帮我打包一下", nil)
	if !strings.HasPrefix(kind, "route:") || len(targets) != 1 || targets[0].ID != "b2" {
		t.Fatalf("expected route to b2 via policy arbitration, got %s %+v", kind, targets)
	}
	// No mention and no keyword match falls back to lead.
	targets, kind = ch.ResolveUserTargets("随便聊聊", nil)
	if kind != "lead" || len(targets) != 1 || targets[0].ID != "lead" {
		t.Fatalf("expected lead fallback, got %s %+v", kind, targets)
	}

	// Tied scores with unique host on one side: Arbitrate still picks cleanly when neither is blocked.
	ch.Policies = nil
	ch.Members = []Member{
		{ID: "a1", Handle: "a1", Enabled: true, RoleKind: RoleBuild, Remote: "vm1", WorkDir: "/repo"},
		{ID: "a2", Handle: "a2", Enabled: true, RoleKind: RoleBuild, Remote: "vm1", WorkDir: "/repo"},
		{ID: "a3", Handle: "a3", Enabled: true, RoleKind: RoleBuild, Remote: "mac", WorkDir: "/repo"},
	}
	owner, ok := ch.RouteTask(TaskRoute{Key: string(RoleBuild), Name: "编译验收"})
	if !ok || owner.ID != "a3" {
		t.Fatalf("expected unique host a3 to win tie-break, got ok=%v owner=%+v", ok, owner)
	}
}

func TestRulesIncludeWorktreeAndDiskLimits(t *testing.T) {
	text := (TurnRequest{}).SessionInstructions()
	for _, want := range []string{
		"Reuse existing managed and verification worktrees",
		"Never change suffixes to evade the limit of 3 managed worktrees per repository",
		"Serialize builds and tests on the same verification tree",
		"Stop and report low disk space",
		"Never automatically clear shared Go build caches",
		"excludes manual git worktree commands",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("rulesText missing %q:\n%s", want, text)
		}
	}
}
