package channels

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/policy"
)

type SkillMode string

const (
	SkillAuto   SkillMode = "auto"
	SkillManual SkillMode = "manual"
	SkillOff    SkillMode = "off"
)

// NormalizeSkillMode resolves legacy or unset skill modes consistently for
// both members and global profiles.
func NormalizeSkillMode(mode SkillMode, skills []string) SkillMode {
	switch mode {
	case SkillAuto, SkillManual, SkillOff:
		return mode
	}
	if len(skills) > 0 {
		return SkillManual
	}
	return SkillAuto
}

// Old rows with selected skills keep the owner's explicit choices.
func (m Member) EffectiveSkillMode() SkillMode {
	return NormalizeSkillMode(m.SkillMode, m.Skills)
}

// EffectiveSkillMode resolves the normalized skill mode for a global profile.
func (p MemberProfile) EffectiveSkillMode() SkillMode {
	return NormalizeSkillMode(p.SkillMode, p.Skills)
}

// RecommendedSkills is a runtime projection. Switching modes never discards
// the saved selection or saves a machine's entire catalog as manual choices.
func (m Member) RecommendedSkills() []string {
	switch m.EffectiveSkillMode() {
	case SkillAuto:
		return m.DiscoveredSkills
	case SkillManual:
		return m.Skills
	default:
		return nil
	}
}

// TaskRoute maps a user-configurable task type (built-in or custom) to an
// optional owner member ID. Empty MemberID means automatic matching.
type TaskRoute struct {
	Description string   `json:"description,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
	Key         string   `json:"key,omitempty"`
	Name        string   `json:"name"`
	MemberID    string   `json:"member_id,omitempty"`
}

// Collaboration is shared by every topic. Owner IDs survive handle changes.
// Capability flags default to enabled (false means enabled) so existing
// records and zero values keep all collaboration features on.
type Collaboration struct {
	CompactPercent           int         `json:"compact_percent,omitempty"` // Deprecated: kept for backward-compatible JSON; superseded by Member.CompactPercent.
	DisableQuotaFailover     bool        `json:"disable_quota_failover,omitempty"`
	QuotaFallbackMemberID    string      `json:"quota_fallback_member_id,omitempty"`
	Instructions             string      `json:"instructions,omitempty"`
	Mode                     string      `json:"mode,omitempty"`
	Developer                string      `json:"developer,omitempty"`
	Builder                  string      `json:"builder,omitempty"`
	Investigator             string      `json:"investigator,omitempty"`
	Routes                   []TaskRoute `json:"routes,omitempty"`
	RoutesCustomized         bool        `json:"routes_customized,omitempty"`
	DisableSharedChat        bool        `json:"disable_shared_chat,omitempty"`
	DisableSharedWorkspace   bool        `json:"disable_shared_workspace,omitempty"`
	DisableSharedFiles       bool        `json:"disable_shared_files,omitempty"`
	DisableDuplicateDetect   bool        `json:"disable_duplicate_detect,omitempty"`
	DisableIncrementalReport bool        `json:"disable_incremental_report,omitempty"`
	DisableDecisionPause     bool        `json:"disable_decision_pause,omitempty"`
	EnableLegacyMentionRelay bool        `json:"enable_legacy_mention_relay,omitempty"`
}

func (c Collaboration) SharedChatEnabled() bool        { return !c.DisableSharedChat }
func (c Collaboration) SharedWorkspaceEnabled() bool   { return !c.DisableSharedWorkspace }
func (c Collaboration) SharedFilesEnabled() bool       { return !c.DisableSharedFiles }
func (c Collaboration) DuplicateDetectEnabled() bool   { return !c.DisableDuplicateDetect }
func (c Collaboration) IncrementalReportEnabled() bool { return !c.DisableIncrementalReport }
func (c Collaboration) DecisionPauseEnabled() bool     { return !c.DisableDecisionPause }

// EffectiveRoutes returns the channel's configured task routing slots.
// Uncustomized channels default to the three built-in engineering roles.
func (c Collaboration) EffectiveRoutes() []TaskRoute {
	if c.RoutesCustomized || len(c.Routes) > 0 {
		out := make([]TaskRoute, 0, len(c.Routes))
		for _, r := range c.Routes {
			if strings.TrimSpace(r.Name) == "" {
				continue
			}
			out = append(out, r)
		}
		return out
	}
	return []TaskRoute{
		{Key: string(RoleDev), Name: "开发任务", MemberID: c.Developer},
		{Key: string(RoleBuild), Name: "编译验收", MemberID: c.Builder},
		{Key: string(RoleDebug), Name: "线上排查", MemberID: c.Investigator},
	}
}

func (c Collaboration) Value() (driver.Value, error) {
	b, err := json.Marshal(c)
	return string(b), err
}
func (c *Collaboration) Scan(v any) error {
	switch value := v.(type) {
	case string:
		return json.Unmarshal([]byte(value), c)
	case []byte:
		return json.Unmarshal(value, c)
	default:
		return fmt.Errorf("invalid collaboration settings")
	}
}

func (c Channel) RelayMode(topicMode string) string {
	if c.Collaboration.Mode == "direct" || topicMode == "direct" {
		return "direct"
	}
	if c.Collaboration.Mode == "once" || topicMode == "once" {
		return "once"
	}
	return "normal"
}

func (c Channel) SupportsDuty(m Member, role RoleKind) bool {
	if !m.Enabled || c.IsCoordinator(m) {
		return false
	}
	switch role {
	case RoleBuild:
		if containsAny(m.Role, []string{"不编译", "禁止编译", "不构建", "不做编译", "不负责编译", "不执行编译", "只读"}) {
			return false
		}
		return m.Executes() && policy.Check(c.Policies, m.Remote, []policy.Capability{policy.CapExec, policy.CapBuild}, "") == nil
	case RoleDev:
		return m.Executes() && !containsAny(m.Role, []string{"不改代码", "不修改代码", "不做开发", "不负责开发", "只读"})
	case RoleDebug:
		return true
	}
	return false
}

func routeName(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func (c Collaboration) ValidateRoutes() error {
	seen := map[string]int{}
	for i, r := range c.Routes {
		if routeName(r.Name) == "" || strings.ContainsAny(r.Name, "[]\r\n") {
			return fmt.Errorf("invalid task name")
		}
		for _, label := range []string{r.Name, r.Key} {
			k := routeName(label)
			if k == "" {
				continue
			}
			if prior, ok := seen[k]; ok && prior != i {
				return fmt.Errorf("duplicate task name: %s", label)
			}
			seen[k] = i
		}
	}
	return nil
}

func (c Channel) splitRequest(value string) (string, string, bool) {
	if strings.HasPrefix(value, "role:") {
		rest := strings.TrimPrefix(value, "role:")
		fields := strings.Fields(rest)
		best := 0
		for _, r := range c.Collaboration.EffectiveRoutes() {
			for _, label := range []string{r.Name, r.Key} {
				n := len(strings.Fields(label))
				if n > best && n < len(fields) && routeName(strings.Join(fields[:n], " ")) == routeName(label) {
					best = n
				}
			}
		}
		if best > 0 {
			return "role:" + strings.Join(fields[:best], " "), strings.Join(fields[best:], " "), true
		}
	}
	return strings.Cut(value, " ")
}

// ResolveUserTargets is the single source of truth shared by Hub dispatch and
// the composer target preview: explicit/inline mentions -> keyword route -> lead.
func (c Channel) ResolveUserTargets(text string, explicitIDs []string) ([]Member, string) {
	var targets []Member
	seen := map[string]bool{}
	for _, id := range explicitIDs {
		if m, ok := c.MemberByID(id); ok && m.Enabled && !seen[m.ID] {
			seen[m.ID] = true
			targets = append(targets, m)
		}
	}
	// Match the entire roster before filtering so a disabled addressee
	// cannot fall through to a shorter alias, keyword route or lead.
	hits := mentionRanges(text, c.Members, "", true)
	for _, hit := range hits {
		m := c.Members[hit.MemberIndex]
		if m.Enabled && !seen[m.ID] {
			seen[m.ID] = true
			targets = append(targets, m)
		}
	}
	if len(targets) > 0 {
		return targets, "mention"
	}
	if len(hits) > 0 || len(explicitIDs) > 0 {
		return nil, "unavailable"
	}
	if c.Collaboration.Mode != "direct" && len(c.Collaboration.EffectiveRoutes()) > 0 {
		if owner, name, ok := c.matchTaskNamed(text); ok {
			return []Member{owner}, "route:" + name
		}
	}
	if c.LeadMemberID != "" {
		if lead, ok := c.MemberByID(c.LeadMemberID); ok && lead.Enabled {
			return []Member{lead}, "lead"
		}
	}
	return nil, ""
}

// Only explicitly configured keywords bypass the lead. A tie is not a dispatch.
func (c Channel) MatchTask(text string) (Member, bool) {
	owner, _, ok := c.matchTaskNamed(text)
	return owner, ok
}

func (c Channel) matchTaskNamed(text string) (Member, string, bool) {
	body := strings.ToLower(text)
	best, count := 0, 0
	var winner TaskRoute
	for _, r := range c.Collaboration.EffectiveRoutes() {
		score := 0
		seen := map[string]bool{}
		for _, word := range r.Keywords {
			word = strings.TrimSpace(strings.ToLower(word))
			if word != "" && !seen[word] && strings.Contains(body, word) {
				score++
				seen[word] = true
			}
		}
		if score > best {
			winner = r
			best = score
			count = 1
		} else if score == best {
			count++
		}
	}
	if best == 0 || count != 1 {
		return Member{}, "", false
	}
	owner, ok := c.RouteTask(winner)
	return owner, winner.Name, ok
}

func (c Channel) RouteDuty(role RoleKind) (Member, bool) {
	target := routeName(string(role))
	if target == "" {
		return Member{}, false
	}
	for _, r := range c.Collaboration.EffectiveRoutes() {
		if target == routeName(r.Key) || target == routeName(r.Name) {
			return c.RouteTask(r)
		}
	}
	return Member{}, false
}

func needForRole(role RoleKind) policy.Capability {
	switch role {
	case RoleBuild:
		return policy.CapBuild
	default:
		return policy.CapExec
	}
}

func (c Channel) RouteTask(route TaskRoute) (Member, bool) {
	role := RoleKind(route.Key)
	words := strings.Fields(routeName(route.Name))
	builtin := true
	switch role {
	case RoleDev:
		words = []string{"开发", "修改代码", "编写代码", "编程", "developer"}
	case RoleBuild:
		words = []string{"编译", "构建", "验收", "build", "测试"}
	case RoleDebug:
		words = []string{"排查", "日志", "诊断", "debug", "diagnos"}
	default:
		builtin = false
	}
	for _, k := range route.Keywords {
		if s := routeName(k); s != "" {
			words = append(words, s)
		}
	}
	best := 0
	var tied []Member
	for _, m := range c.Members {
		if !m.Enabled || c.IsCoordinator(m) || builtin && !c.SupportsDuty(m, role) {
			continue
		}
		if route.MemberID != "" && route.MemberID == m.ID {
			return m, true
		}
		score := 0
		if (builtin && m.RoleKind == role) || (!builtin && routeName(m.RoleLabel()) == routeName(route.Name)) {
			score += 4
		}
		profile := strings.ToLower(m.Role + " " + m.Label())
		skills := strings.ToLower(strings.Join(m.RecommendedSkills(), " "))
		if containsAny(profile, words) {
			score += 2
		}
		if containsAny(skills, words) {
			score++
		}
		for _, kw := range route.Keywords {
			if v := routeName(kw); v != "" && (strings.Contains(profile, v) || strings.Contains(skills, v)) {
				score += 2
			}
		}
		if score > best {
			tied = []Member{m}
			best = score
		} else if score == best && score > 0 {
			tied = append(tied, m)
		}
	}
	if best == 0 {
		return Member{}, false
	}
	if len(tied) == 1 {
		return tied[0], true
	}
	sub := c
	sub.Members = tied
	if res, ok := Arbitrate(RouteInput{Channel: sub, Need: needForRole(role)}); ok {
		return res.Member, true
	}
	return Member{}, false
}

// EffectiveInstructions merges Description and Collaboration.Instructions into
// one deduplicated text block shared across channel prompts and settings UI.
func (c Channel) EffectiveInstructions() string {
	desc := strings.TrimSpace(c.Description)
	inst := strings.TrimSpace(c.Collaboration.Instructions)
	if desc == "" {
		return inst
	}
	if inst == "" || desc == inst {
		return desc
	}
	if strings.Contains(inst, desc) {
		return inst
	}
	return desc + "\n" + inst
}

func (c Channel) rulesText() string {
	var b strings.Builder
	b.WriteString("\n[Channel Rules]\n")

	switch c.Collaboration.Mode {
	case "direct":
		b.WriteString("Respond only to user requests. No automatic dispatch.\n")
	case "once":
		b.WriteString("At most one automatic handoff.\n")
	default:
		fmt.Fprintf(&b, "At most %d automatic handoffs.\n", c.EffectiveMaxAutoHops())
	}
	for _, route := range c.Collaboration.EffectiveRoutes() {
		if c.Collaboration.Mode == "direct" {
			break
		}
		if route.Description != "" || len(route.Keywords) > 0 {
			fmt.Fprintf(&b, "Task %s (%s) %s\n", route.Name, strings.Join(route.Keywords, ", "), route.Description)
		}
		if m, ok := c.RouteTask(route); ok {
			name := route.Name
			if !c.Collaboration.RoutesCustomized && len(c.Collaboration.Routes) == 0 {
				name = route.Key
			}
			target := route.Key
			if target == "" {
				target = route.Name
			}
			fmt.Fprintf(&b, "%s owner: %s (@%s). Prefer role:%s for dispatch.\n", name, m.Label(), m.Handle, target)
		}
	}
	var disabled []string
	if !c.Collaboration.SharedChatEnabled() {
		disabled = append(disabled, "chat history")
	}
	if !c.Collaboration.SharedWorkspaceEnabled() {
		disabled = append(disabled, "workspace")
	}
	if !c.Collaboration.SharedFilesEnabled() {
		disabled = append(disabled, "files")
	}
	if len(disabled) > 0 {
		fmt.Fprintf(&b, "Disabled sharing: %s. Related MCP tools are unavailable.\n", strings.Join(disabled, ", "))
	}
	if v := c.EffectiveInstructions(); v != "" {
		fmt.Fprintf(&b, "Channel preferences: %s\n", v)
	}
	return b.String()
}
