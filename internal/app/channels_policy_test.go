package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// A refusal must become something the owner can act on: the topic says why, and
// one click hands the work to the machine the rule names.
func TestPolicyRefusalOffersAOneClickReroute(tst *testing.T) {
	state, ch, vm, mac := policyTestApp(tst, []policy.Rule{{
		Remote: "vm121", Deny: policy.CapBuild, Why: "共享 VM，磁盘曾写满", Reroute: "Mac",
	}})
	h := daemonFor(tst, state)
	top := ch.Topics[0]
	raw, err := json.Marshal(acpservice.PolicyEvent{
		ID: channels.SessionKey(ch.ID, top.ID, vm.ID), Rule: ch.Policies[0],
		Title: "go build ./...", ToolCallID: "t1",
	})
	if err != nil {
		tst.Fatal(err)
	}
	state.applyAgentEvent(protocol.Event{Type: protocol.EventChannelPolicy, Payload: raw})

	msgs, err := h.store.ListTopicMessages(top.ID, 20)
	if err != nil {
		tst.Fatal(err)
	}
	var note string
	for _, m := range msgs {
		if m.SenderType == channels.SenderSystem {
			note = m.Text
		}
	}
	for _, want := range []string{"共享 VM", "go build", "开发主力"} {
		if !strings.Contains(note, want) {
			tst.Fatalf("the topic note must carry %q: %s", want, note)
		}
	}
	act, ok := state.topicAction(top.ID)
	if !ok || act.ToMember != mac.ID {
		tst.Fatalf("no reroute prepared for the named member: %+v", act)
	}

	state.acceptTopicAction(ch.ID, top.ID)
	msgs, _ = h.store.ListTopicMessages(top.ID, 20)
	var handed bool
	for _, m := range msgs {
		if m.SenderType == channels.SenderUser && strings.Contains(m.Text, "@Mac") {
			handed = true
		}
	}
	if !handed {
		tst.Fatalf("accepting must send the owner's own @request; messages = %+v", msgs)
	}
	if _, still := state.topicAction(top.ID); still {
		tst.Fatal("the prepared action must be consumed")
	}
}

// A passing check resolves the topic and leaves its evidence behind; the member
// never grades itself.
func TestVerifyPassResolvesTheTopicWithEvidence(tst *testing.T) {
	state, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, state)
	h.register(protocol.MethodVerifyRun, rpc.LocalOnlyMeta(true, true), func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"exit_code": 0, "output": "ok"}, nil
	})
	top := ch.Topics[0]
	top.DoneMeans = "全量单测通过"
	top.VerifyCommand = "go test ./..."
	top.VerifyWorkDir = mac.WorkDir
	if _, err := h.store.UpdateTopic(top); err != nil {
		tst.Fatal(err)
	}
	state.runTopicVerify(ch.ID, top.ID)
	deadline := time.Now().Add(5 * time.Second)
	var got channels.Topic
	var note string
	for time.Now().Before(deadline) {
		got, _ = h.store.GetTopic(top.ID)
		// SetTopicVerify runs before PostSystemNote in finishTopicVerify: wait
		// for the evidence message too, not just the state flip.
		msgs, _ := h.store.ListTopicMessages(top.ID, 20)
		for _, m := range msgs {
			if m.SenderType == channels.SenderSystem {
				note = m.Text
			}
		}
		if got.Verify.State == channels.VerifyPass && strings.Contains(note, "验收通过") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got.Verify.State != channels.VerifyPass || got.Status != channels.TopicResolved {
		tst.Fatalf("a passing check must resolve the topic: %+v", got)
	}
	for _, want := range []string{"验收通过", "go test ./...", "全量单测通过"} {
		if !strings.Contains(note, want) {
			tst.Fatalf("evidence missing %q: %s", want, note)
		}
	}
}

// A failing check keeps the topic open and prepares a fix, but wakes nobody by
// itself: an automatic hand-off here is how a channel becomes a loop.
func TestVerifyFailPreparesAFixWithoutWakingAnyone(tst *testing.T) {
	state, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, state)
	h.register(protocol.MethodVerifyRun, rpc.LocalOnlyMeta(true, true), func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"exit_code": 1, "output": "3 tests failed"}, nil
	})
	top := ch.Topics[0]
	top.VerifyCommand = "go test ./..."
	top.VerifyWorkDir = mac.WorkDir
	if _, err := h.store.UpdateTopic(top); err != nil {
		tst.Fatal(err)
	}
	state.runTopicVerify(ch.ID, top.ID)
	deadline := time.Now().Add(5 * time.Second)
	var act pendingAction
	var ok bool
	for time.Now().Before(deadline) {
		act, ok = state.topicAction(top.ID)
		if ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := h.store.GetTopic(top.ID)
	if !ok || act.Kind != "fix" || act.ToMember != mac.ID {
		tst.Fatalf("a failed check must prepare a fix: act=%+v verify=%+v", act, got.Verify)
	}
	if got.Status != channels.TopicOpen {
		tst.Fatal("a failed check must not resolve the topic")
	}
	msgs, _ := h.store.ListTopicMessages(top.ID, 20)
	for _, m := range msgs {
		if m.SenderType == channels.SenderUser {
			tst.Fatalf("the verdict must not send a message as the owner: %s", m.Text)
		}
	}
}

// The rules reach the daemon that would run the command, and only the ones
// written for that machine.
func TestOnlyThisMachinesRulesAreSent(tst *testing.T) {
	_, ch, _, _ := policyTestApp(tst, []policy.Rule{
		{Remote: "vm121", Deny: policy.CapBuild, Why: "共享 VM"},
		{Remote: "", Deny: policy.CapInstall, Why: "本机保持干净"},
	})
	rules := policiesForHost(ch, "vm121")
	if len(rules) != 1 || rules[0].Deny != policy.CapBuild {
		tst.Fatalf("another machine's rule leaked: %+v", rules)
	}
	if got := policiesForHost(ch, ""); len(got) != 1 || got[0].Deny != policy.CapInstall {
		tst.Fatalf("local rules wrong: %+v", got)
	}
}

// The prohibition editor is reachable and a reasonless rule is refused in the UI,
// not only in the store.
func TestPolicyEditorRequiresAReason(tst *testing.T) {
	state, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, state)
	state.openPolicyModal(ch)
	state.channels.polModalWhy = ""
	if state.commitPolicyModal() {
		tst.Fatal("a reasonless rule must be refused")
	}
	if state.channels.polModalErr == "" {
		tst.Fatal("the refusal must say why")
	}
	state.channels.polModalWhy = "共享 VM"
	state.channels.polModalRemote = "vm121"
	state.channels.polModalReroute = "Mac"
	if !state.commitPolicyModal() {
		tst.Fatalf("a complete rule was refused: %s", state.channels.polModalErr)
	}
	fresh, _ := h.store.GetChannel(ch.ID)
	if len(fresh.Policies) != 1 {
		tst.Fatalf("rule not stored: %+v", fresh.Policies)
	}

	// Match the save button, which closes the editor after a successful commit.
	state.channels.polModalOpen = false
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false
	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	if tt.HasText("共享 VM") {
		tst.Fatal("rule details must start collapsed")
	}
	if err := tt.Click(t("群聊设置", "Group settings")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("飞书与规则", "Feishu & rules")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{t("执行规则", "Execution rules"), "共享 VM", "vm121", "改派给 @Mac"} {
		if !tt.HasText(want) {
			tst.Fatalf("the panel must show %q; texts = %v", want, tt.Texts())
		}
	}
}

// The prepared decision sits above the draft field with its reason and a single
// button, because it is a question about what to send next.
func TestActionCardShowsReasonAndOneButton(tst *testing.T) {
	state, ch, vm, mac := policyTestApp(tst, []policy.Rule{{
		Remote: "vm121", Deny: policy.CapBuild, Why: "共享 VM", Reroute: "Mac",
	}})
	h := daemonFor(tst, state)
	top := ch.Topics[0]
	raw, _ := json.Marshal(acpservice.PolicyEvent{
		ID: channels.SessionKey(ch.ID, top.ID, vm.ID), Rule: ch.Policies[0], Title: "go build",
	})
	state.applyAgentEvent(protocol.Event{Type: protocol.EventChannelPolicy, Payload: raw})
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false
	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	want := t("改派给 ", "Hand to ") + mac.Label()
	if !tt.HasText(want) {
		tst.Fatalf("the one-click reroute is missing; texts = %v", tt.Texts())
	}
	if err := tt.Click(want); err != nil {
		tst.Fatalf("the reroute button is not clickable: %v", err)
	}
	msgs, _ := h.store.ListTopicMessages(top.ID, 20)
	var handed bool
	for _, m := range msgs {
		if m.SenderType == channels.SenderUser && strings.Contains(m.Text, "@Mac") {
			handed = true
		}
	}
	if !handed {
		tst.Fatal("clicking must hand the work over")
	}
}

// "Judges only" must be a boundary, not a suggestion: a judging member carries an
// implicit ban on running anything, and the denial points at a peer that can.
func TestJudgeMemberCarriesAnImplicitExecBan(tst *testing.T) {
	state, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, state)
	judge, err := h.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "design", DisplayName: "设计", AgentKind: "claudeCode",
		Kind: channels.MemberJudge, RoleKind: channels.RoleDesign, WorkDir: mac.WorkDir, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	fresh, _ := h.store.GetChannel(ch.ID)
	rules := memberPolicies(fresh, judge)
	if len(rules) != 2 || rules[0].Deny != policy.CapExec || rules[1].Deny != policy.CapWrite {
		tst.Fatalf("a judging member must be forbidden to execute and write: %+v", rules)
	}
	for _, r := range rules {
		if r.Reroute == "" {
			tst.Fatal("the denial must name a member that can do the work")
		}
	}
	caps, text := policy.Classify("ls", "execute", nil)
	if policy.Check(rules, judge.Remote, caps, text) == nil {
		tst.Fatal("a judging member's command was allowed")
	}
	writeCaps, writeText := policy.Classify("Edit", "edit", nil)
	if policy.Check(rules, judge.Remote, writeCaps, writeText) == nil {
		tst.Fatal("a judging member's file edit was allowed")
	}
	// An executing member on the same machine is unaffected.
	if len(memberPolicies(fresh, mac)) != 0 {
		tst.Fatal("the judge's ban leaked onto an executing member")
	}
	// A design member keeps file tools to write docs/design proposals.
	design, err := h.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "doc", DisplayName: "文档设计", AgentKind: "claudeCode",
		Kind: channels.MemberDesign, RoleKind: channels.RoleDesign, WorkDir: mac.WorkDir, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	fresh, _ = h.store.GetChannel(ch.ID)
	designRules := memberPolicies(fresh, design)
	docCaps, docText := policy.Classify("Write", "edit", nil)
	if r := policy.CheckPaths(designRules, design.Remote, docCaps, docText, []string{"docs/design.md"}); r != nil {
		tst.Fatalf("a design member must be allowed to write docs, got %+v", r)
	}
	codeCaps, codeText := policy.Classify("Edit", "edit", nil)
	if r := policy.CheckPaths(designRules, design.Remote, codeCaps, codeText, []string{"internal/app/app.go"}); r == nil {
		tst.Fatalf("a design member must not edit business code, got %+v", designRules)
	}
}

// Editing a rule must reach a live session without discarding its conversation.
func TestRuleEditReachesLiveSessionsWithoutReset(tst *testing.T) {
	state, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, state)
	sess := state.channelSession(ch.ID, ch.Topics[0].ID, mac.ID, "")
	state.channels.sessMu.Lock()
	sess.started = true
	state.channels.sessMu.Unlock()
	h.resetCounts()

	state.openPolicyModal(ch)
	state.channels.polModalWhy = "本机保持干净"
	state.channels.polModalDeny = policy.CapInstall
	if !state.commitPolicyModal() {
		tst.Fatalf("rule refused: %s", state.channels.polModalErr)
	}
	// The session survives: no reset, so its transcript and context stay.
	if state.channelSession(ch.ID, ch.Topics[0].ID, mac.ID, "") != sess {
		tst.Fatal("a rule edit must not replace the member's session")
	}
	// Policy persistence goes through the daemon RPC; the daemon pushes the new
	// rules to live sessions itself, so the app must not send agent.setPolicies.
	if h.count(protocol.MethodChannelsPolicyAdd) != 1 {
		tst.Fatalf("expected one policy.add RPC, saw=%+v", h.callCounts())
	}
	fresh, err := h.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if len(fresh.Policies) != 1 || fresh.Policies[0].Deny != policy.CapInstall || fresh.Policies[0].Why != "本机保持干净" {
		tst.Fatalf("rule not persisted through daemon: %+v", fresh.Policies)
	}
}

// A refusal's reason and a check's log are things the owner reads to decide, so
// they get reading width; a one-line notice stays a pill.
func TestEvidenceGetsReadingWidthNotABubble(tst *testing.T) {
	if systemNoteIsEvidence(t("已达到本频道最大自动接力轮次", "Hop cap reached")) {
		tst.Fatal("a short notice should stay a pill")
	}
	if !systemNoteIsEvidence("🚫 被拦下\n原因：共享 VM") {
		tst.Fatal("a multi-line record must get a card")
	}
	state, ch, vm, _ := policyTestApp(tst, []policy.Rule{{
		Remote: "vm121", Deny: policy.CapBuild, Why: "共享 VM，磁盘上限曾写满导致升级损坏", Reroute: "Mac",
	}})
	top := ch.Topics[0]
	raw, _ := json.Marshal(acpservice.PolicyEvent{
		ID: channels.SessionKey(ch.ID, top.ID, vm.ID), Rule: ch.Policies[0], Title: "go build",
	})
	state.applyAgentEvent(protocol.Event{Type: protocol.EventChannelPolicy, Payload: raw})
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false
	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	if !tt.HasText(t("系统记录", "System")) {
		tst.Fatalf("the record must be drawn as a readable card; texts = %v", tt.Texts())
	}
}

// Once a topic passes, later turns must not keep rebuilding it.
func TestSettledTopicStopsReVerifying(tst *testing.T) {
	state, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, state)
	top := ch.Topics[0]
	top.VerifyCommand = "go test ./..."
	top.VerifyWorkDir = mac.WorkDir
	if _, err := h.store.UpdateTopic(top); err != nil {
		tst.Fatal(err)
	}
	if _, err := h.store.SetTopicVerify(top.ID, channels.Verify{State: channels.VerifyPass}); err != nil {
		tst.Fatal(err)
	}
	state.maybeVerifyAfterTurn(ch.ID, top.ID, mac.ID)
	got, _ := h.store.GetTopic(top.ID)
	if got.Verify.State != channels.VerifyPass {
		tst.Fatalf("a settled topic was re-checked: %+v", got.Verify)
	}
}

func TestChannelDraftTargetsMatchesRouteAndReadOnlyToggle(tst *testing.T) {
	state, ch, vm, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, state)
	ch.LeadMemberID = vm.ID
	ch.Collaboration.RoutesCustomized = true
	ch.Collaboration.Routes = []channels.TaskRoute{
		{Key: string(channels.RoleBuild), Name: "编译验收", Keywords: []string{"打包"}, MemberID: mac.ID},
	}
	ch, err := h.store.UpdateChannel(ch)
	if err != nil {
		tst.Fatal(err)
	}
	targets := state.channelDraftTargets(ch, "帮我打包一下", nil)
	if len(targets) != 1 || targets[0].ID != mac.ID {
		tst.Fatalf("expected preview targets to match keyword route (%s), got %+v", mac.ID, targets)
	}
	top := ch.Topics[0]
	top.ExecMode = "read_only"
	state.saveTopicQuickUpdate(top)
	saved, err := h.store.GetTopic(top.ID)
	if err != nil || saved.ExecMode != "read_only" {
		tst.Fatalf("ExecMode did not persist: %+v %v", saved, err)
	}
}
