package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/verifyapi"
)

// pendingAction is one decision the system prepared and the owner may accept
// with a single click: a reroute after a prohibition, or a fix after a failed
// acceptance check. The system proposes, the person decides — an automatic
// hand-off here is how a channel turns into a loop.
type pendingAction struct {
	Kind      string // "reroute" | "fix"
	TopicID   string
	ToMember  string
	ToLabel   string
	Why       string
	Detail    string
	Ask       string // set when arbitration could not decide
	Choices   []string
	CreatedAt time.Time
}

// policiesForHost narrows a channel's rules to the machine a member runs on, so
// the daemon never has to know about other hosts.
func policiesForHost(ch channels.Channel, host string) []policy.Rule {
	var out []policy.Rule
	for _, r := range ch.Policies {
		if r.AppliesTo(host) {
			out = append(out, r)
		}
	}
	return out
}

// memberPolicies is what one member is held to: the channel's rules for its
// machine, plus the ban that being a judging member implies. Without the second
// half "judges only" would be a suggestion the member's own auto-approve could
// wave through. Design members keep file tools so they can write docs and design
// proposals, so they do not get the judging member's command ban.
func memberPolicies(ch channels.Channel, m channels.Member) []policy.Rule {
	return channels.MemberEffectivePolicies(ch, m)
}

// executingPeer names a member that can take the hands-on part, so a judging
// member's denial points somewhere instead of dead-ending.
func executingPeer(ch channels.Channel, self channels.Member) string {
	for _, m := range ch.Members {
		if m.Enabled && m.Executes() && m.ID != self.ID && !ch.IsCoordinator(m) {
			return m.Handle
		}
	}
	return ""
}

// applyPolicyEvent turns a daemon refusal into something the owner can act on:
// the topic says what was refused and why, and a one-click reroute appears.
func (a *App) applyPolicyEvent(chID, topicID, memID string, e acpservice.PolicyEvent) {
	st := a.channels
	if st == nil {
		return
	}
	ch, err := a.channelGW().GetChannel(chID)
	if err != nil {
		return
	}
	from, ok := ch.MemberByID(memID)
	if !ok {
		return
	}
	what := strings.TrimSpace(e.Title)
	if what == "" {
		what = e.Command
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🚫 %s 在 %s 上被频道策略拦下：%s", from.Label(), policy.HostLabel(e.Rule.Remote), e.Rule.DeniedLabel())
	if what != "" {
		fmt.Fprintf(&b, "\n拦下的操作：%s", oneLine(what, 160))
	}
	if why := strings.TrimSpace(e.Rule.Why); why != "" {
		fmt.Fprintf(&b, "\n原因：%s", why)
	}
	if e.Stopped {
		b.WriteString("\n该成员未申请权限就直接执行，已中止本轮。")
	}
	a.channelPostSystemNote(chID, topicID, b.String())

	route, decided := channels.RerouteFor(ch, from, e.Rule, channels.RouteInput{
		Channel:      ch,
		Need:         e.Rule.Deny,
		WorkDir:      from.WorkDir,
		PreferRemote: a.activeRemoteHost(),
		Busy:         a.channelBusyMembers(chID, topicID),
	})
	act := pendingAction{
		Kind: "reroute", TopicID: topicID, Why: route.Why, Ask: route.Ask,
		Detail: oneLine(what, 160), CreatedAt: time.Now(),
	}
	if decided {
		act.ToMember, act.ToLabel = route.Member.ID, route.Member.Label()
	}
	for _, m := range ch.Members {
		if m.Enabled && m.Executes() && m.ID != from.ID && !ch.IsCoordinator(m) {
			act.Choices = append(act.Choices, m.Label())
		}
	}
	st.actMu.Lock()
	if st.actions == nil {
		st.actions = map[string]pendingAction{}
	}
	st.actions[topicID] = act
	st.actMu.Unlock()
	a.refreshChannelsCache(chID, topicID)
}

// acceptTopicAction sends the prepared hand-off as the owner's own message, so
// the receiving member is woken by a request rather than by a status note.
func (a *App) acceptTopicAction(chID, topicID string) {
	st := a.channels
	if st == nil {
		return
	}
	st.actMu.Lock()
	act, ok := st.actions[topicID]
	delete(st.actions, topicID)
	st.actMu.Unlock()
	if !ok || act.ToMember == "" {
		return
	}
	ch, err := a.channelGW().GetChannel(chID)
	if err != nil {
		return
	}
	to, ok := ch.MemberByID(act.ToMember)
	if !ok {
		return
	}
	var text string
	if act.Kind == "fix" {
		text = fmt.Sprintf("@%s 验收没过，请修到通过。\n%s", to.Handle, act.Detail)
	} else {
		text = fmt.Sprintf("@%s 这部分交给你：%s\n（%s）", to.Handle, act.Detail, act.Why)
	}
	if err := a.channelGW().SendUserReply(chID, topicID, text, nil, nil, false, 0); err != nil {
		a.err = err.Error()
	}
	a.refreshChannelsCache(chID, topicID)
}

func (a *App) dismissTopicAction(topicID string) {
	st := a.channels
	if st == nil {
		return
	}
	st.actMu.Lock()
	delete(st.actions, topicID)
	st.actMu.Unlock()
	a.refreshChannelsCache(st.activeID, st.activeTopicID)
}

func (a *App) topicAction(topicID string) (pendingAction, bool) {
	st := a.channels
	if st == nil {
		return pendingAction{}, false
	}
	st.actMu.Lock()
	defer st.actMu.Unlock()
	act, ok := st.actions[topicID]
	return act, ok
}

// channelBusyMembers reports which members are running a turn right now, the
// last thing arbitration consults.
func (a *App) channelBusyMembers(chID, topicID string) map[string]bool {
	out := map[string]bool{}
	if a.channels == nil {
		return out
	}
	ch, err := a.channelGW().GetChannel(chID)
	if err != nil {
		return out
	}
	for _, m := range ch.Members {
		if a.channelMemberRuntime(chID, topicID, m.ID).State == channels.MemberRunning {
			out[m.ID] = true
		}
	}
	return out
}

// verifyExecutor decides which machine runs a topic's acceptance check. An
// explicit choice wins; otherwise arbitration picks by the same readable order
// the roster uses, and its reason is shown beside the command.
func (a *App) verifyExecutor(ch channels.Channel, top channels.Topic) (channels.Member, string, bool) {
	// An explicit machine is a decision, not a hint: if nobody can run it there,
	// say so rather than quietly checking somewhere else.
	host := strings.TrimSpace(top.VerifyRemote)
	for _, m := range ch.Members {
		if !m.Enabled || !m.Executes() || ch.IsCoordinator(m) || strings.TrimSpace(m.Remote) != host {
			continue
		}
		return m, "验收设置里选定的机器", true
	}
	if top.VerifyWorkDir != "" {
		return channels.Member{}, "没有可执行成员在 " + policy.HostLabel(host) + " 上", false
	}
	route, ok := channels.Arbitrate(channels.RouteInput{
		Channel:      ch,
		Need:         policy.CapBuild,
		WorkDir:      a.topicWorkDir(ch, top),
		PreferRemote: a.activeRemoteHost(),
		Busy:         a.channelBusyMembers(ch.ID, top.ID),
	})
	if !ok {
		return channels.Member{}, route.Ask, false
	}
	return route.Member, route.Why, true
}

// topicWorkDir is where the topic's files live: the first executing member's
// directory, which is what the channel was created around.
func (a *App) topicWorkDir(ch channels.Channel, top channels.Topic) string {
	if dir := strings.TrimSpace(top.VerifyWorkDir); dir != "" {
		return dir
	}
	for _, m := range ch.Members {
		if m.Enabled && m.Executes() && !ch.IsCoordinator(m) && strings.TrimSpace(m.WorkDir) != "" {
			return m.WorkDir
		}
	}
	return ""
}

// runTopicVerify runs the acceptance check on the chosen machine and records its
// verdict. The member that did the work never grades itself.
func (a *App) runTopicVerify(chID, topicID string) {
	st := a.channels
	if st == nil || !a.channelStoreReady() {
		return
	}
	ch, err := a.channelGW().GetChannel(chID)
	if err != nil {
		return
	}
	top, ok := ch.TopicByID(topicID)
	if !ok || !top.HasVerify() {
		return
	}
	member, why, ok := a.verifyExecutor(ch, top)
	if !ok {
		a.channelPostSystemNote(chID, topicID, "验收无法执行："+why)
		return
	}
	dir := strings.TrimSpace(top.VerifyWorkDir)
	if dir == "" {
		dir = member.WorkDir
	}
	command := strings.TrimSpace(top.VerifyCommand)
	started := time.Now()
	if _, err := a.channelGW().SetTopicVerify(topicID, chID, channels.Verify{
		State: channels.VerifyRunning, Remote: member.Remote, Command: command, At: started,
	}, ""); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(chID, topicID)

	go func() {
		verdict := channels.Verify{Remote: member.Remote, Command: command, At: time.Now()}
		client, _, err := a.channelClientForRemote(member.Remote)
		if err != nil || client == nil {
			verdict.State = channels.VerifyError
			verdict.Output = "无法连接执行机器：" + errText(err)
		} else {
			var out verifyapi.Result
			callErr := client.callRPC(protocol.MethodVerifyRun, map[string]any{
				"command": command, "cwd": dir,
			}, &out)
			switch {
			case callErr != nil:
				verdict.State = channels.VerifyError
				verdict.Output = callErr.Error()
			case out.TimedOut:
				verdict.State = channels.VerifyError
				verdict.Output = "验收超时被中止。\n" + out.Output
			case out.ExitCode == 0:
				verdict.State = channels.VerifyPass
				verdict.ExitCode, verdict.Output = 0, out.Output
			default:
				verdict.State = channels.VerifyFail
				verdict.ExitCode, verdict.Output = out.ExitCode, out.Output
			}
		}
		current, curErr := a.channelGW().GetTopic(topicID)
		a.post(func() {
			// A rewind or a newer check invalidates this result.
			if a.channels != st {
				return
			}
			if curErr != nil || current.Verify.State != channels.VerifyRunning || !current.Verify.At.Equal(started) {
				return
			}
			a.finishTopicVerify(chID, topicID, member, why, verdict)
		})
	}()
}

// finishTopicVerify stores the verdict and puts the evidence in the topic. A
// failure prepares a one-click fix for the member that owns the work; it does not
// wake anyone by itself.
func (a *App) finishTopicVerify(chID, topicID string, member channels.Member, why string, v channels.Verify) {
	st := a.channels
	if st == nil || !a.channelStoreReady() {
		return
	}
	top, err := a.channelGW().SetTopicVerify(topicID, chID, v, "")
	if err != nil {
		a.err = err.Error()
		return
	}
	var b strings.Builder
	switch v.State {
	case channels.VerifyPass:
		fmt.Fprintf(&b, "✅ 验收通过 · 在 %s 执行 `%s`", policy.HostLabel(v.Remote), v.Command)
	case channels.VerifyFail:
		fmt.Fprintf(&b, "❌ 验收未通过（退出码 %d）· 在 %s 执行 `%s`", v.ExitCode, policy.HostLabel(v.Remote), v.Command)
	default:
		fmt.Fprintf(&b, "⚠️ 验收没能跑起来 · 在 %s 执行 `%s`", policy.HostLabel(v.Remote), v.Command)
	}
	if why != "" {
		fmt.Fprintf(&b, "\n选这台机器的理由：%s", why)
	}
	if means := strings.TrimSpace(top.DoneMeans); means != "" {
		fmt.Fprintf(&b, "\n验收标准：%s", means)
	}
	if out := tailText(v.Output, 1200); out != "" {
		b.WriteString("\n```\n" + out + "\n```")
	}
	a.channelPostSystemNote(chID, topicID, b.String())

	if v.State == channels.VerifyFail {
		st.actMu.Lock()
		if st.actions == nil {
			st.actions = map[string]pendingAction{}
		}
		st.actions[topicID] = pendingAction{
			Kind: "fix", TopicID: topicID, ToMember: member.ID, ToLabel: member.Label(),
			Why: "验收未通过", Detail: tailText(v.Output, 600), CreatedAt: time.Now(),
		}
		st.actMu.Unlock()
	}
	a.refreshChannelsCache(chID, topicID)
}

// channelPostSystemNote posts a system note through the daemon.
func (a *App) channelPostSystemNote(chID, topicID, text string) {
	if err := a.channelGW().PostSystemNote(chID, topicID, text); err != nil {
		a.err = err.Error()
	}
}

// maybeVerifyAfterTurn runs the check once a working member settles, which is the
// moment its claim of "done" becomes testable.
func (a *App) maybeVerifyAfterTurn(chID, topicID, memID string) {
	st := a.channels
	if st == nil || !a.channelStoreReady() {
		return
	}
	ch, err := a.channelGW().GetChannel(chID)
	if err != nil {
		return
	}
	top, ok := ch.TopicByID(topicID)
	if !ok || !top.HasVerify() || top.Verify.State == channels.VerifyRunning {
		return
	}
	// A settled topic stops re-running its check on every later turn: the work is
	// done, and a build per message is not a verification, it is a tax.
	if top.Status == channels.TopicResolved || top.Verify.State == channels.VerifyPass {
		return
	}
	if m, ok := ch.MemberByID(memID); !ok || !m.Executes() || ch.IsCoordinator(m) {
		return
	}
	// Do not start a build for a read-only investigation, a lookup or
	// a pending decision. Wait until parallel work has settled.
	w, err := a.channelGW().Workspace(topicID)
	if err != nil || w.Running > 0 {
		return
	}
	for _, r := range w.Turns {
		if r.Root == w.LatestID && r.Root != 0 && (r.ReadOnly || r.Stop == "待决" || r.Stop == "阻塞") {
			return
		}
	}
	a.runTopicVerify(chID, topicID)
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

// tailText keeps the end of a log: a failure's reason is at the bottom.
func tailText(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		return "…" + string(r[len(r)-max:])
	}
	return s
}

func errText(err error) string {
	if err == nil {
		return "未知原因"
	}
	return err.Error()
}

// policyEventFrom decodes a daemon policy refusal.
func policyEventFrom(raw json.RawMessage) (acpservice.PolicyEvent, bool) {
	var e acpservice.PolicyEvent
	if json.Unmarshal(raw, &e) != nil {
		return e, false
	}
	return e, true
}

// ---- Policy gateway ---------------------------------------------------------

func (g *channelGateway) ListPolicies(channelID string) ([]policy.Rule, error) {
	ch, err := g.GetChannel(channelID)
	if err != nil {
		return nil, err
	}
	return ch.Policies, nil
}

func (g *channelGateway) AddPolicy(r policy.Rule) (policy.Rule, error) {
	var out policy.Rule
	err := g.rpcIdem(protocol.MethodChannelsPolicyAdd, r, &out)
	return out, err
}

func (g *channelGateway) UpdatePolicy(r policy.Rule) (policy.Rule, error) {
	var out policy.Rule
	err := g.rpc(protocol.MethodChannelsPolicyUpdate, r, &out)
	return out, err
}

func (g *channelGateway) RemovePolicy(channelID, id string) error {
	return g.rpc(protocol.MethodChannelsPolicyRemove, map[string]any{"channel_id": channelID, "id": id}, nil)
}
