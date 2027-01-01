package app

import (
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
)

// skillClaimApp is a member claiming two skills, with a machine that has only
// one of them plus another nobody claimed.
func skillClaimApp(tst *testing.T) (*App, channels.Channel, channels.Member) {
	tst.Helper()
	state, ch, _, mac := policyTestApp(tst, nil)
	store := daemonFor(tst, state).store
	mac.Skills = []string{"redash-prod", "mock-dialog"}
	mac.SkillMode = channels.SkillAuto
	if _, _, err := store.UpdateMember(mac); err != nil {
		tst.Fatal(err)
	}
	state.channels.skills.put(mac.ID, skillScan{
		at: time.Now(),
		skills: []skillsapi.Skill{
			{Name: "redash-prod", Description: "Use when 要查正式环境日志", Scope: "user"},
			{Name: "keban-mock-order", Description: "Use when 要造测试订单", Scope: "user"},
		},
	})
	fresh, err := store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	m, _ := fresh.MemberByID(mac.ID)
	return state, fresh, m
}

// The dangerous case is a claim the machine cannot back: the roster would tell
// everyone to hand this member work it cannot do.
func TestClaimedSkillTheMachineLacksIsFlagged(tst *testing.T) {
	state, _, m := skillClaimApp(tst)
	claimed, unclaimed, _ := state.memberSkillStatuses(m)
	if len(claimed) != 2 {
		tst.Fatalf("claims = %+v", claimed)
	}
	byName := map[string]skillStatus{}
	for _, st := range claimed {
		byName[st.Name] = st
	}
	if !byName["redash-prod"].Present || byName["redash-prod"].Description == "" {
		tst.Fatalf("an available skill must be confirmed with its description: %+v", byName["redash-prod"])
	}
	if byName["mock-dialog"].Present || !byName["mock-dialog"].Known {
		tst.Fatalf("a missing skill must be marked absent, not unknown: %+v", byName["mock-dialog"])
	}
	if len(unclaimed) != 1 || unclaimed[0].Name != "keban-mock-order" {
		tst.Fatalf("unclaimed skills = %+v", unclaimed)
	}
}

// An unanswered machine is not a verdict: a claim stays ungraded when the scan
// failed, so an unreachable host does not brand every skill missing.
func TestUnreachableMachineLeavesClaimsUngraded(tst *testing.T) {
	state, _, m := skillClaimApp(tst)
	state.channels.skills.put(m.ID, skillScan{err: "连不上这台机器", at: time.Now()})
	claimed, unclaimed, _ := state.memberSkillStatuses(m)
	for _, st := range claimed {
		if st.Known || st.Present {
			tst.Fatalf("an unreachable machine must not grade claims: %+v", st)
		}
	}
	if len(unclaimed) != 0 {
		tst.Fatalf("nothing can be discovered from an unreachable machine: %+v", unclaimed)
	}
}

// Adopting a discovered skill is what lets the rest of the channel route here.
func TestAdoptingASkillMakesItAClaim(tst *testing.T) {
	state, ch, m := skillClaimApp(tst)
	h := daemonFor(tst, state)
	store := h.store
	// adoptSkill runs on the UI goroutine in production; in a headless test
	// without a Tester its daemon broadcast can be delivered synchronously on
	// the pump goroutine, so hold stateMu to mirror that serialization.
	state.stateMu.Lock()
	state.adoptSkill(ch.ID, m, "keban-mock-order")
	state.stateMu.Unlock()
	h.settle()
	fresh, _ := store.GetMember(m.ID)
	var found bool
	for _, s := range fresh.Skills {
		if s == "keban-mock-order" {
			found = true
		}
	}
	if !found {
		tst.Fatalf("skill not adopted: %+v", fresh.Skills)
	}
	// Adopting twice must not duplicate it.
	state.stateMu.Lock()
	state.adoptSkill(ch.ID, fresh, "keban-mock-order")
	state.stateMu.Unlock()
	h.settle()
	again, _ := store.GetMember(m.ID)
	count := 0
	for _, s := range again.Skills {
		if s == "keban-mock-order" {
			count++
		}
	}
	if count != 1 {
		tst.Fatalf("adopting twice duplicated the skill: %+v", again.Skills)
	}
}

// Detailed descriptions are retrieved on demand without inflating every roster.
func TestRosterUsesSkillLookup(tst *testing.T) {
	state, ch, m := skillClaimApp(tst)
	h := daemonFor(tst, state)
	filled := state.fillSkillNotes(ch)
	got, _ := filled.MemberByID(m.ID)
	if got.SkillNotes["redash-prod"] != "Use when 要查正式环境日志" {
		tst.Fatal(got.SkillNotes)
	}
	other := ch.Members[0]
	prompt := channels.BuildPrompt(filled, ch.Topics[0], other, nil, nil, true, false)
	instructions := (channels.TurnRequest{Channel: filled, Member: other}).SessionInstructions()
	if strings.Contains(prompt+instructions, "要查正式环境日志") || !strings.Contains(instructions, "member_list") || !strings.Contains(prompt, "Recommended skills: 2") {
		tst.Fatal(prompt, instructions)
	}
	h.hub.SetSkillNotes(state.fillSkillNotes)
	lookup := h.hub.ChannelTool(other.Remote, channelmcp.Ticket{ID: channels.SessionKey(ch.ID, ch.Topics[0].ID, other.ID)}, channelmcp.Call{Name: "member_list", Args: channelmcp.Args{Target: m.Handle, Text: "正式"}})
	if lookup.Error != "" || !strings.Contains(lookup.Text, "要查正式环境日志") || strings.Contains(lookup.Text, "mock-dialog") {
		tst.Fatal(lookup)
	}
}

// A runtime fact must never reach storage or the wire.
func TestSkillNotesAreNeverPersisted(tst *testing.T) {
	state, ch, m := skillClaimApp(tst)
	store := daemonFor(tst, state).store
	filled := state.fillSkillNotes(ch)
	got, _ := filled.MemberByID(m.ID)
	if len(got.SkillNotes) == 0 {
		tst.Fatal("notes were not filled")
	}
	stored, err := store.GetMember(m.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if len(stored.SkillNotes) != 0 {
		tst.Fatalf("a runtime fact reached the store: %+v", stored.SkillNotes)
	}
}

// Agent and folder catalogs complement each other.
func TestAgentCommandsMergeWithFolderScan(tst *testing.T) {
	state, ch, m := skillClaimApp(tst)
	key := channels.SessionKey(ch.ID, ch.Topics[0].ID, m.ID)
	sess := state.channelSession(ch.ID, ch.Topics[0].ID, m.ID, m.Remote)
	state.channels.sessMu.Lock()
	sess.commands = []acp.Command{
		{Name: "mock-dialog", Description: "Use when 要造聊天记录"},
		{Name: "postman:api-engineer", Description: "Use when 做 API 设计"},
	}
	state.channels.sessMu.Unlock()
	_ = key

	claimed, unclaimed, source := state.memberSkillStatuses(m)
	if source != sourceAgent {
		tst.Fatalf("the agent's own list must win: source=%q", source)
	}
	byName := map[string]skillStatus{}
	for _, st := range claimed {
		byName[st.Name] = st
	}
	// A plugin can be present even if a folder scan did not find it.
	if !byName["mock-dialog"].Present {
		tst.Fatalf("the agent's answer must override the scan: %+v", byName["mock-dialog"])
	}
	if !byName["redash-prod"].Present {
		tst.Fatal("folder-only skill lost")
	}
	// Built-ins in the command list must not be offered as skills to claim.
	if len(unclaimed) != 0 {
		tst.Fatalf("agent commands must not be offered as claimable skills: %+v", unclaimed)
	}
}

// The roster's "use when…" line comes from the agent too, so a plugin skill's
// description reaches other members.
func TestRosterUsesAgentDescriptions(tst *testing.T) {
	state, ch, m := skillClaimApp(tst)
	sess := state.channelSession(ch.ID, ch.Topics[0].ID, m.ID, m.Remote)
	state.channels.sessMu.Lock()
	sess.commands = []acp.Command{{Name: "redash-prod", Description: "Use when 查生产日志（Agent 自述）"}}
	state.channels.sessMu.Unlock()
	filled := state.fillSkillNotes(ch)
	got, _ := filled.MemberByID(m.ID)
	if got.SkillNotes["redash-prod"] != "Use when 查生产日志（Agent 自述）" {
		tst.Fatalf("notes = %+v", got.SkillNotes)
	}
}

func TestMemberAutoSkillRecommendations(tst *testing.T) {
	a, ch, m := skillClaimApp(tst)
	store := daemonFor(tst, a).store
	for _, mode := range []channels.SkillMode{channels.SkillAuto, channels.SkillOff, channels.SkillManual} {
		m.SkillMode = mode
		if _, _, err := store.UpdateMember(m); err != nil {
			tst.Fatal(err)
		}
		ch, err := store.GetChannel(ch.ID)
		if err != nil {
			tst.Fatal(err)
		}
		ready, _ := a.fillSkillNotes(ch).MemberByID(m.ID)
		names := strings.Join(ready.RecommendedSkills(), ",")
		if mode == channels.SkillAuto && names != "keban-mock-order,redash-prod" || mode == channels.SkillOff && names != "" || mode == channels.SkillManual && names != "redash-prod,mock-dialog" {
			tst.Fatal(mode, names)
		}
		original, _ := ch.MemberByID(m.ID)
		if len(original.DiscoveredSkills) != 0 || len(original.Skills) != 2 {
			tst.Fatal("catalog changed saved choices")
		}
	}
}

func TestChannelSkillCatalogExcludesBuiltins(tst *testing.T) {
	folder := []skillsapi.Skill{{Name: "review", Description: "project review"}, {Name: "db"}, {Name: "Diagnose", Description: "old"}}
	cmds := []acp.Command{{Name: "/help"}, {Name: "/model"}, {Name: "clear"}, {Name: "review"}, {Name: "/diagnose", Description: "new"}, {Name: "/trace"}}
	got, ok := mergeMemberSkills(folder, cmds)
	if !ok || len(got) != 4 || got["review"].Description != "project review" || got["db"].Name == "" || got["diagnose"].Description != "new" || got["trace"].Name != "trace" {
		tst.Fatal(got)
	}
}
