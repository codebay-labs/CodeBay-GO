package channels

import (
	"strings"

	"github.com/codebay-labs/codebay-go/internal/policy"
)

// MemberKind says what kind of role a member fills: hands-on execution,
// documentation/design, or read-only judgement.
// The split exists because two questions look alike and are not: "which machine
// compiles?" is a fact about a host, while "which model should review a design?"
// is a judgement no probe can answer.
type MemberKind string

const (
	// MemberExec runs commands on its machine and is bound by its prohibitions.
	MemberExec MemberKind = "exec"
	// MemberDesign writes docs and design proposals without being an execution
	// candidate for builds, tests, or acceptance verification.
	MemberDesign MemberKind = "design"
	// MemberJudge only reads and gives an opinion: no toolchain, no worktree.
	MemberJudge MemberKind = "judge"
)

// NormalizeMemberKind defaults an unset kind to exec, which is what every member
// was before the split.
func NormalizeMemberKind(k MemberKind) MemberKind {
	switch k {
	case MemberDesign, MemberJudge:
		return k
	}
	return MemberExec
}

// Executes reports whether the member may run commands at all.
func (m Member) Executes() bool { return NormalizeMemberKind(m.Kind) == MemberExec }

// RoleKind is a trade, not a persona: it picks a default model and says what kind
// of work to hand the member. A person overrides the default freely.
type RoleKind string

const (
	RoleDev    RoleKind = "dev"    // 写代码、改代码
	RoleReview RoleKind = "review" // 评审、验收把关
	RoleDesign RoleKind = "design" // 方案与交互设计
	RoleBuild  RoleKind = "build"  // 编译、打包、跑测试
	RoleDebug  RoleKind = "debug"  // BUG 排查、复现定位
	RoleOps    RoleKind = "ops"    // 查数据、查日志、杂项
	RoleNone   RoleKind = ""
)

// RoleKinds lists the built-in trades in the order the UI offers them. A trade
// outside this list is one the owner typed, and is just as valid.
var RoleKinds = []RoleKind{RoleDev, RoleReview, RoleDesign, RoleBuild, RoleDebug, RoleOps}

// Label names a trade for a person: a built-in gets its Chinese name, a custom
// trade names itself.
func (r RoleKind) Label() string {
	switch r {
	case RoleDev:
		return "开发"
	case RoleReview:
		return "评审"
	case RoleDesign:
		return "设计"
	case RoleBuild:
		return "编译"
	case RoleDebug:
		return "BUG 排查"
	case RoleOps:
		return "查数 / 杂役"
	case RoleNone:
		return "未指定"
	}
	return strings.TrimSpace(string(r))
}

// NormalizeRoleKind trims a trade but keeps a custom one: the built-in list is a
// starting set, not the set of work a team can do.
func NormalizeRoleKind(r RoleKind) RoleKind {
	return RoleKind(strings.TrimSpace(string(r)))
}

// SuggestedKind is the member kind a trade usually wants: design writes docs and
// proposals, review judges, the rest execute. It is a default the person can
// change, not a rule.
func (r RoleKind) SuggestedKind() MemberKind {
	switch r {
	case RoleDesign:
		return MemberDesign
	case RoleReview:
		return MemberJudge
	}
	return MemberExec
}

// DefaultModelHint is the model a trade wants, as words a person reads. It is a
// hint rather than a config value because every agent names its models its own
// way; the picker uses it to preselect when the agent offers a match.
func (r RoleKind) DefaultModelHint() string {
	switch r {
	case RoleDev:
		return "强代码模型 + 高思考档"
	case RoleReview:
		return "强推理模型，读得细"
	case RoleDesign:
		return "长于表达与权衡的模型"
	case RoleBuild:
		return "快而稳的模型，读得懂编译报错"
	case RoleDebug:
		return "强推理模型，能顺着日志追"
	case RoleOps:
		return "快而省的模型"
	}
	return ""
}

// JudgePersonaNote is the line a judging member's prompt carries so it does not
// try to run the work it was asked to opine on.
const JudgePersonaNote = "Read and advise only. Never run commands, edit files or install tools. Delegate execution to a hands-on member."

// DesignPersonaNote keeps a design member on docs and proposals instead of
// drifting into implementation work that belongs to an executing member.
const DesignPersonaNote = "Design documents, architecture, interfaces and APIs. Use file tools for standalone HTML/CSS/JS prototypes only in workspace or subproject .docs/shared/<task>/demo/, docs prototype directories or designs/. Never run arbitrary scripts, build, test, install or change application code. Delegate implementation to a hands-on member."

// RoleLabel names a member's trade for the roster, empty when unset.
func (m Member) RoleLabel() string {
	r := NormalizeRoleKind(m.RoleKind)
	if r == RoleNone {
		return ""
	}
	return r.Label()
}

// KindLabel names the member's kind for the roster.
func (m Member) KindLabel() string {
	switch NormalizeMemberKind(m.Kind) {
	case MemberDesign:
		return "设计"
	case MemberJudge:
		return "判断"
	default:
		return "产能"
	}
}

// normalizeMemberClasses settles the classification fields on write.
func normalizeMemberClasses(m *Member) {
	m.Kind = NormalizeMemberKind(m.Kind)
	m.RoleKind = NormalizeRoleKind(m.RoleKind)
	m.Model = strings.TrimSpace(m.Model)
	m.ThoughtLevel = strings.TrimSpace(m.ThoughtLevel)
}

// IsCoordinator is a channel-local assignment, not a permanent profile role.
// A DM uses LeadMemberID to identify its sole bot, not to designate a coordinator.
func (c Channel) IsCoordinator(m Member) bool {
	return !c.IsDM() && c.LeadMemberID != "" && m.ID == c.LeadMemberID
}

// CoordinatorPolicies are turn-scoped: switching leads must not leave stale
// restrictions on the previous lead's warm session.
func CoordinatorPolicies(ch Channel, m Member) []policy.Rule {
	if !ch.IsCoordinator(m) {
		return nil
	}
	var rules []policy.Rule
	for _, cap := range policy.Capabilities {
		rules = append(rules, policy.Rule{Remote: m.Remote, Deny: cap, CoordinatorOnly: true, Why: "主理人仅负责沟通、任务分配和进度汇报，请交给专业成员执行"})
	}
	return rules
}

func MemberEffectivePolicies(ch Channel, m Member) []policy.Rule {
	return append(MemberConfiguredPolicies(ch, m), CoordinatorPolicies(ch, m)...)
}

// MemberConfiguredPolicies returns the persistent hard prohibitions enforced on m's daemon.
// Judging members cannot run commands or modify files; design members are
// restricted to docs/design paths and cannot run builds or installs.
func MemberConfiguredPolicies(ch Channel, m Member) []policy.Rule {
	var rules []policy.Rule
	for _, r := range ch.Policies {
		if r.AppliesTo(m.Remote) {
			rules = append(rules, r)
		}
	}
	peer := ""
	for _, cand := range ch.Members {
		if cand.Enabled && cand.Executes() && cand.ID != m.ID && !ch.IsCoordinator(cand) {
			peer = cand.Handle
			break
		}
	}
	switch NormalizeMemberKind(m.Kind) {
	case MemberJudge:
		rules = append(rules,
			policy.Rule{Remote: m.Remote, Deny: policy.CapExec, Why: "判断型成员只读与给意见", Reroute: peer},
			policy.Rule{Remote: m.Remote, Deny: policy.CapWrite, Why: "判断型成员禁止修改文件", Reroute: peer},
		)
	case MemberDesign:
		rules = append(rules,
			policy.Rule{Remote: m.Remote, Deny: policy.CapBuild, Why: "设计型成员不执行编译或测试", Reroute: peer},
			policy.Rule{Remote: m.Remote, Deny: policy.CapInstall, Why: "设计型成员不安装依赖或工具链", Reroute: peer},
			policy.Rule{
				Remote:     m.Remote,
				Deny:       policy.CapWrite,
				DesignOnly: true,
				Why:        "设计型成员可以在工作区文档及独立原型目录使用文件工具，禁止修改业务代码或越界",
				Reroute:    peer,
			},
			policy.Rule{Remote: m.Remote, Deny: policy.CapExec, DesignOnly: true, Why: "设计型成员只使用文件工具、受限只读命令和频道协作工具，不执行任意脚本", Reroute: peer},
		)
	}
	return rules
}
