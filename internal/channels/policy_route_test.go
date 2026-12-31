package channels

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/policy"
)

func policyStore(t *testing.T) (*Store, Channel) {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "channels.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ch, err := st.CreateChannel(Channel{ProjectKey: "app", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	return st, ch
}

// A prohibition without a reason is what makes an agent install its way around
// it, so the store refuses to keep one.
func TestPolicyNeedsAReasonAndSurvivesReopen(t *testing.T) {
	st, ch := policyStore(t)
	if _, err := st.AddPolicy(policy.Rule{ChannelID: ch.ID, Remote: "vm121", Deny: policy.CapBuild}); err == nil {
		t.Fatal("a reasonless prohibition was accepted")
	}
	if _, err := st.AddPolicy(policy.Rule{ChannelID: ch.ID, Deny: "nonsense", Why: "x"}); err == nil {
		t.Fatal("an unknown capability was accepted")
	}
	r, err := st.AddPolicy(policy.Rule{
		ChannelID: ch.ID, Remote: "vm121", Deny: policy.CapBuild,
		Why: "共享 VM，磁盘曾写满", Reroute: "@Mac",
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Reroute != "Mac" {
		t.Fatalf("reroute handle not normalized: %q", r.Reroute)
	}
	fresh, err := st.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(fresh.Policies) != 1 || fresh.Policies[0].Why != "共享 VM，磁盘曾写满" {
		t.Fatalf("channel lost its policy: %+v", fresh.Policies)
	}
	// A rule changes what every member may do, so their prompts must be rebuilt.
	if st.ChannelRosterVersion(ch.ID) <= 1 {
		t.Fatal("adding a rule must bump the roster version")
	}
	if err := st.RemovePolicy(ch.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	if rules, _ := st.ListPolicies(ch.ID); len(rules) != 0 {
		t.Fatalf("policy not removed: %+v", rules)
	}
}

// "Done" is the machine's verdict: a pass resolves the topic, a failure keeps it
// open however the member described its own work.
func TestVerifyDecidesWhetherTheTopicIsDone(t *testing.T) {
	st, ch := policyStore(t)
	top, err := st.CreateTopic(Topic{
		ChannelID: ch.ID, Title: "导出报表", Kind: TopicFeature,
		DoneMeans: "全量单测通过", VerifyCommand: "go test ./...", VerifyRemote: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !top.HasVerify() {
		t.Fatal("topic should be machine-checkable")
	}
	failed, err := st.SetTopicVerify(top.ID, Verify{State: VerifyFail, ExitCode: 1, Output: "3 failed"})
	if err != nil {
		t.Fatal(err)
	}
	if failed.Status != TopicOpen || failed.Verify.Output != "3 failed" {
		t.Fatalf("a failed check must keep the topic open: %+v", failed)
	}
	passed, err := st.SetTopicVerify(top.ID, Verify{State: VerifyPass, ExitCode: 0})
	if err != nil {
		t.Fatal(err)
	}
	if passed.Status != TopicResolved {
		t.Fatalf("a passing check must resolve the topic: %+v", passed)
	}
	// The verdict survives a reopen, so the evidence is not lost with the window.
	again, err := st.GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Verify.State != VerifyPass || again.DoneMeans != "全量单测通过" {
		t.Fatalf("verdict or acceptance lost: %+v", again)
	}
}

// The whole point of the split: a judging member owns no toolchain, so it is
// never a candidate for work that runs a command.
func TestJudgeMembersAreNotRoutedExecWork(t *testing.T) {
	m := Member{Handle: "design", Kind: MemberJudge, RoleKind: RoleDesign, Enabled: true}
	if m.Executes() {
		t.Fatal("a judging member must not execute")
	}
	ch := Channel{Members: []Member{
		m,
		{Handle: "mac", Kind: MemberExec, Enabled: true, WorkDir: "/app"},
	}}
	route, ok := Arbitrate(RouteInput{Channel: ch, Need: policy.CapBuild, WorkDir: "/app"})
	if !ok || route.Member.Handle != "mac" {
		t.Fatalf("exec work went to a judge: %+v", route)
	}
	if got := NormalizeRoleKind("  编译验证 "); got != RoleKind("编译验证") || got.Label() != "编译验证" {
		t.Fatalf("a custom trade must survive and name itself: %q", got)
	}
	if NormalizeRoleKind("   ") != RoleNone {
		t.Fatal("a blank trade is unset")
	}
	if RoleDesign.SuggestedKind() != MemberDesign || RoleReview.SuggestedKind() != MemberJudge || RoleDev.SuggestedKind() != MemberExec {
		t.Fatal("trade defaults are wrong")
	}
}

// A design member is not an execution candidate, but its prompt still carries
// the docs/design scope so it hands implementation to an executing member.
func TestDesignMemberKindPrompt(t *testing.T) {
	m := Member{ID: "d", Handle: "design", Kind: NormalizeMemberKind(MemberDesign), RoleKind: RoleDesign, Enabled: true}
	if m.Executes() {
		t.Fatal("a design member must not be an execution candidate")
	}
	if m.KindLabel() != "设计" {
		t.Fatalf("kind label = %q, want 设计", m.KindLabel())
	}
	ch := Channel{Name: "team", Members: []Member{m}}
	out := BuildPrompt(ch, Topic{}, m, nil, nil, true, false)
	if !strings.Contains(out, DesignPersonaNote) {
		t.Fatalf("design prompt missing design persona note:\n%s", out)
	}
}

// Arbitration must be readable: the VM is forbidden, the Mac holds the files,
// and the sentence says both so the owner can correct it.
func TestArbitrationExplainsItself(t *testing.T) {
	ch := Channel{
		Policies: []policy.Rule{{Remote: "vm121", Deny: policy.CapBuild, Why: "共享 VM", Reroute: "Mac"}},
		Members: []Member{
			{ID: "v", Handle: "dev", DisplayName: "开发主力", Remote: "vm121", WorkDir: "/home/wu/app", Enabled: true},
			{ID: "m", Handle: "Mac", DisplayName: "Mac", Remote: "", WorkDir: "/Users/wu/app", Enabled: true},
		},
	}
	in := RouteInput{Channel: ch, Need: policy.CapBuild, WorkDir: "/Users/wu/app"}
	route, ok := Arbitrate(in)
	if !ok || route.Member.ID != "m" {
		t.Fatalf("forbidden host was chosen: %+v", route)
	}
	// The prohibition already decided it, so the reason names the blocked
	// candidate and its why rather than a locality step that never ran.
	for _, want := range []string{"只有 Mac 能做", "开发主力 被禁止", "共享 VM"} {
		if !strings.Contains(route.Why, want) {
			t.Fatalf("reason missing %q: %s", want, route.Why)
		}
	}
	if len(route.Blocked) != 1 || route.Blocked[0].Member.ID != "v" {
		t.Fatalf("blocked candidate not reported: %+v", route.Blocked)
	}
	// A hand-written reroute outranks the computed order.
	again, ok := RerouteFor(ch, ch.Members[0], ch.Policies[0], in)
	if !ok || again.Member.Handle != "Mac" || !strings.Contains(again.Why, "频道策略指定") {
		t.Fatalf("named reroute lost: %+v", again)
	}
}

// Locality outranks compute: the machine holding the checkout wins even when
// another is idle and the owner is looking elsewhere.
func TestLocalityOutranksEverythingBelowIt(t *testing.T) {
	ch := Channel{Members: []Member{
		{ID: "a", Handle: "far", Remote: "vm121", WorkDir: "/elsewhere", Enabled: true},
		{ID: "b", Handle: "near", Remote: "other", WorkDir: "/app", Enabled: true},
	}}
	route, ok := Arbitrate(RouteInput{
		Channel: ch, Need: policy.CapExec, WorkDir: "/app",
		PreferRemote: "vm121", Busy: map[string]bool{"b": true},
	})
	if !ok || route.Member.ID != "b" {
		t.Fatalf("locality did not win: %+v", route)
	}
}

// A genuine tie asks one short question instead of guessing.
func TestATieAsksTheOwner(t *testing.T) {
	ch := Channel{Members: []Member{
		{ID: "a", Handle: "one", DisplayName: "One", Enabled: true, WorkDir: "/app"},
		{ID: "b", Handle: "two", DisplayName: "Two", Enabled: true, WorkDir: "/app"},
	}}
	route, ok := Arbitrate(RouteInput{Channel: ch, Need: policy.CapExec, WorkDir: "/app"})
	if ok || route.Ask == "" {
		t.Fatalf("a tie must ask, not pick: %+v", route)
	}
	if !strings.Contains(route.Ask, "One") || !strings.Contains(route.Ask, "Two") {
		t.Fatalf("the question must name the choices: %s", route.Ask)
	}
}

func TestDesignMemberArtifactScope(t *testing.T) {
	root := t.TempDir()
	m := Member{ID: "design", Kind: MemberDesign, Remote: "fixture"}
	ch := Channel{Members: []Member{m, {ID: "dev", Kind: MemberExec, Handle: "dev", Enabled: true}}}
	path := "repo/.docs/shared/task/demo/index.html"
	rules := MemberEffectivePolicies(ch, m)
	if rule := policy.CheckScopedTool(rules, m.Remote, root, "File", "edit", nil, []string{path}, false); rule != nil {
		t.Fatalf("generated design rule blocks prototype: %+v", rule)
	}
	if rule := policy.CheckScopedTool(rules, m.Remote, root, "File", "edit", nil, []string{"repo/src/app.js"}, false); rule == nil || rule.Reroute != "dev" {
		t.Fatalf("business source bypassed or reroute lost: %+v", rule)
	}
	if rule := policy.CheckScopedTool(rules, m.Remote, root, "shell", "execute", []byte(`{"command":"npm install"}`), nil, false); rule == nil || rule.Deny != policy.CapInstall {
		t.Fatalf("install prohibition lost: %+v", rule)
	}
	ch.Policies = []policy.Rule{{Remote: m.Remote, Deny: policy.CapWrite, Why: "explicit"}}
	if rule := policy.CheckScopedTool(MemberEffectivePolicies(ch, m), m.Remote, root, "File", "edit", nil, []string{path}, false); rule == nil || rule.Why != "explicit" {
		t.Fatalf("custom prohibition lost: %+v", rule)
	}
}
