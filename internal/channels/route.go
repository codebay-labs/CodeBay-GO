package channels

import (
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/policy"
)

// Route is one arbitration decision: who should do the work, and the sentence
// that says why. The reason is not decoration — a routing the owner cannot read
// is a routing they cannot correct, so every pick carries its argument and the
// UI offers a one-click override beside it.
type Route struct {
	Member Member
	Why    string
	// Blocked names the members that could have done it but are forbidden, with
	// the rule that stopped them, so "why not the VM?" has an answer.
	Blocked []Blocked
	// Ask is set when the order cannot decide: the owner is asked one short
	// question instead of the system guessing.
	Ask string
}

// Blocked is one candidate a prohibition ruled out.
type Blocked struct {
	Member Member
	Rule   policy.Rule
}

// RouteInput is what the arbitration knows. It is deliberately made of facts a
// person or a probe can supply — never a guess about what the task means.
type RouteInput struct {
	Channel Channel
	// Need is the capability the work requires; CapExec means "runs a command".
	Need policy.Capability
	// WorkDir is where the files live. Locality outranks raw compute: moving a
	// checkout costs more than a slower machine.
	WorkDir string
	// PreferRemote is the machine the owner is looking at, because verification
	// has to happen where they can see it.
	PreferRemote string
	// Busy lists members already running a turn.
	Busy map[string]bool
}

// Arbitrate picks the member for one piece of work, in a fixed, readable order:
//
//  1. prohibitions filter the candidates out
//  2. the machine that already holds the files wins
//  3. a machine only one member can reach wins
//  4. the machine the owner is on wins, so they can verify in place
//  5. an idle member beats a busy one
//  6. still tied: ask the owner one short question
//
// The order is the product's opinion, stated once here rather than left to a
// model to improvise per turn.
func Arbitrate(in RouteInput) (Route, bool) {
	var allowed []Member
	var blocked []Blocked
	for _, m := range in.Channel.Members {
		if !m.Enabled || !m.Executes() || in.Channel.IsCoordinator(m) {
			continue
		}
		if rule := policy.Check(in.Channel.Policies, m.Remote, []policy.Capability{in.Need}, ""); rule != nil {
			blocked = append(blocked, Blocked{Member: m, Rule: *rule})
			continue
		}
		allowed = append(allowed, m)
	}
	if len(allowed) == 0 {
		return Route{Blocked: blocked}, false
	}
	if len(allowed) == 1 {
		return Route{
			Member:  allowed[0],
			Why:     onlyOneReason(allowed[0], blocked),
			Blocked: blocked,
		}, true
	}

	// Each step keeps the survivors and records the argument that separated them.
	steps := []struct {
		keep func(Member) bool
		why  func(Member) string
	}{
		{
			keep: func(m Member) bool { return sameDir(m.WorkDir, in.WorkDir) },
			why: func(m Member) string {
				return fmt.Sprintf("代码就在 %s 上（%s），不必搬运", policy.HostLabel(m.Remote), m.WorkDir)
			},
		},
		{
			keep: func(m Member) bool { return uniqueHost(allowed, m.Remote) },
			why: func(m Member) string {
				return fmt.Sprintf("只有 %s 这台机器可选", policy.HostLabel(m.Remote))
			},
		},
		{
			keep: func(m Member) bool { return strings.TrimSpace(m.Remote) == strings.TrimSpace(in.PreferRemote) },
			why: func(m Member) string {
				return fmt.Sprintf("你正在 %s 上，验收就在眼前发生", policy.HostLabel(m.Remote))
			},
		},
		{
			keep: func(m Member) bool { return !in.Busy[m.ID] },
			why:  func(Member) string { return "它当前空闲" },
		},
	}
	candidates := allowed
	var reasons []string
	for _, step := range steps {
		var next []Member
		for _, m := range candidates {
			if step.keep(m) {
				next = append(next, m)
			}
		}
		if len(next) == 0 {
			continue
		}
		if len(next) < len(candidates) {
			reasons = append(reasons, step.why(next[0]))
		}
		candidates = next
		if len(candidates) == 1 {
			break
		}
	}
	if len(candidates) == 1 {
		return Route{
			Member:  candidates[0],
			Why:     joinReasons(reasons, blocked),
			Blocked: blocked,
		}, true
	}
	names := make([]string, 0, len(candidates))
	for _, m := range candidates {
		names = append(names, m.Label())
	}
	return Route{
		Blocked: blocked,
		Ask:     "这件事 " + strings.Join(names, " / ") + " 都能做，交给谁？",
	}, false
}

func onlyOneReason(m Member, blocked []Blocked) string {
	base := fmt.Sprintf("只有 %s 能做", m.Label())
	if len(blocked) == 0 {
		return base
	}
	return base + "；" + blockedReason(blocked)
}

func joinReasons(reasons []string, blocked []Blocked) string {
	parts := append([]string(nil), reasons...)
	if len(blocked) > 0 {
		parts = append(parts, blockedReason(blocked))
	}
	if len(parts) == 0 {
		return "按频道成员顺序"
	}
	return strings.Join(parts, "；")
}

func blockedReason(blocked []Blocked) string {
	var parts []string
	for _, b := range blocked {
		s := b.Member.Label() + " 被禁止" + b.Rule.DeniedLabel()
		if why := strings.TrimSpace(b.Rule.Why); why != "" {
			s += "（" + why + "）"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "，")
}

func sameDir(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	return a != "" && b != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

func uniqueHost(members []Member, host string) bool {
	count := 0
	for _, m := range members {
		if strings.TrimSpace(m.Remote) == strings.TrimSpace(host) {
			count++
		}
	}
	return count == 1
}

// RerouteFor answers "this member was forbidden — who instead?". It prefers the
// rule's own named target, then arbitrates among the rest, so a hand-written
// reroute always wins over the computed order.
func RerouteFor(ch Channel, from Member, rule policy.Rule, in RouteInput) (Route, bool) {
	if handle := strings.TrimSpace(rule.Reroute); handle != "" {
		if m, ok := ch.MemberByHandle(handle); ok && m.Enabled && !ch.IsCoordinator(m) {
			return Route{
				Member: m,
				Why:    "频道策略指定由 " + m.Label() + " 承担" + becauseOf(rule),
			}, true
		}
	}
	in.Channel = ch
	if in.Need == "" {
		in.Need = rule.Deny
	}
	return Arbitrate(in)
}

func becauseOf(rule policy.Rule) string {
	if why := strings.TrimSpace(rule.Why); why != "" {
		return "（" + why + "）"
	}
	return ""
}
