package channels

import "strings"

// MemberKind says whether a member does work on a machine or only judges it.
// The split exists because two questions look alike and are not: "which machine
// compiles?" is a fact about a host, while "which model should review a design?"
// is a judgement no probe can answer.
type MemberKind string

const (
	// MemberExec runs commands on its machine and is bound by its prohibitions.
	MemberExec MemberKind = "exec"
	// MemberJudge only reads and gives an opinion: no toolchain, no worktree.
	MemberJudge MemberKind = "judge"
)

// NormalizeMemberKind defaults an unset kind to exec, which is what every member
// was before the split.
func NormalizeMemberKind(k MemberKind) MemberKind {
	if k == MemberJudge {
		return MemberJudge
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
	RoleOps    RoleKind = "ops"    // 查数据、查日志、杂项
	RoleNone   RoleKind = ""
)

// RoleKinds lists the trades in the order the UI offers them.
var RoleKinds = []RoleKind{RoleDev, RoleReview, RoleDesign, RoleOps}

// Label names a trade for a person.
func (r RoleKind) Label() string {
	switch r {
	case RoleDev:
		return "开发"
	case RoleReview:
		return "评审"
	case RoleDesign:
		return "设计"
	case RoleOps:
		return "查数 / 杂役"
	}
	return "未指定"
}

// NormalizeRoleKind coerces an unknown trade to none.
func NormalizeRoleKind(r RoleKind) RoleKind {
	for _, known := range RoleKinds {
		if r == known {
			return r
		}
	}
	return RoleNone
}

// SuggestedKind is the member kind a trade usually wants: design and review are
// judgement, the rest execute. It is a default the person can change, not a rule.
func (r RoleKind) SuggestedKind() MemberKind {
	switch r {
	case RoleDesign, RoleReview:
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
	case RoleOps:
		return "快而省的模型"
	}
	return ""
}

// JudgePersonaNote is the line a judging member's prompt carries so it does not
// try to run the work it was asked to opine on.
const JudgePersonaNote = "你是判断型成员：只读与给意见，不执行命令、不改文件、不装环境。需要动手的部分请 @ 对应的产能型成员。"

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
	if m.Executes() {
		return "产能"
	}
	return "判断"
}

// normalizeMemberClasses settles the classification fields on write.
func normalizeMemberClasses(m *Member) {
	m.Kind = NormalizeMemberKind(m.Kind)
	m.RoleKind = NormalizeRoleKind(m.RoleKind)
	m.Model = strings.TrimSpace(m.Model)
}
