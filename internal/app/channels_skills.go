package app

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
)

// skillScan is what one member's machine reported about the skills it can invoke.
// Found is the truth; the member's own Skills list is a claim, and the gap
// between them is the whole point of scanning.
type skillScan struct {
	env     string
	loading bool
	skills  []skillsapi.Skill
	dirs    []string
	err     string
	at      time.Time
}

type skillStore struct {
	mu    sync.Mutex
	scans map[string]skillScan // memberID -> last scan
}

// skillTTL is generous: skills change when a person installs one, not by
// themselves, and the re-scan button is right there.
const skillTTL = 10 * time.Minute

func (s *skillStore) get(memberID string) (skillScan, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.scans[memberID]
	if !ok || time.Since(sc.at) > skillTTL {
		return skillScan{}, false
	}
	return sc, true
}

func (s *skillStore) put(memberID string, sc skillScan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scans == nil {
		s.scans = map[string]skillScan{}
	}
	s.scans[memberID] = sc
}

func (s *skillStore) drop(memberID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.scans, memberID)
}

// scanMemberSkills asks a member's machine what it can actually invoke. It
// returns at once: one round trip per machine must never hold a frame.
func (a *App) scanMemberSkills(ch channels.Channel, m channels.Member, force bool) {
	st := a.channels
	if st == nil || !m.Enabled || m.EffectiveSkillMode() == channels.SkillOff {
		return
	}
	if m.Remote == "" && a.agentRPC == nil {
		return
	}
	env := memberSkillEnvKey(m.Remote, m.AgentKind, m.WorkDir)
	if sc, ok := st.skills.get(m.ID); ok && !force && (sc.env == "" || sc.env == env) {
		return
	}
	// Mark in flight so a redraw does not start a second scan.
	st.skills.put(m.ID, skillScan{at: time.Now(), env: env, loading: true})
	go a.runSkillScan(ch.ID, m)
}

func (a *App) runSkillScan(chID string, m channels.Member) {
	sc := skillScan{at: time.Now(), env: memberSkillEnvKey(m.Remote, m.AgentKind, m.WorkDir)}
	client, _, err := a.channelClientForRemote(m.Remote)
	if err != nil || client == nil {
		sc.err = "连不上这台机器"
	} else {
		var out skillsapi.Result
		callErr := client.callRPC(protocol.MethodSkillsList, map[string]any{
			"agent": m.AgentKind, "work_dir": m.WorkDir,
		}, &out)
		if callErr != nil {
			sc.err = callErr.Error()
		} else {
			sc.skills, sc.dirs = out.Skills, out.Dirs
		}
	}
	apply := func() {
		if a.channels == nil {
			return
		}
		if cur, ok := a.channels.skills.get(m.ID); !ok || cur.env != sc.env {
			return
		}
		a.channels.skills.put(m.ID, sc)
		if chID == a.channels.activeID {
			a.invalidateMainWindow()
			a.notifyChannelsUI()
		}
	}
	if a.win != nil {
		mygo.RunOnMain(apply)
		return
	}
	a.post(apply)
}

// memberCommands is what the member's agent itself advertised it can invoke,
// across any topic it has a live session in. This is the authoritative answer:
// the agent resolves plugins, project skills and its own settings, none of which
// a folder scan can reproduce.
func (a *App) memberCommands(memberID string) []acp.Command {
	st := a.channels
	if st == nil {
		return nil
	}
	st.sessMu.Lock()
	defer st.sessMu.Unlock()
	var keys []string
	for k, s := range st.sessions {
		if s.memberID == memberID && len(s.commands) > 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var commands []acp.Command
	for _, k := range keys {
		commands = append(commands, st.sessions[k].commands...)
	}
	return commands
}

// skillSource says where an answer came from, so the owner can weigh it: the
// agent's own advertisement, or a folder scan standing in until it speaks.
type skillSource string

const (
	sourceAgent  skillSource = "agent"
	sourceFolder skillSource = "folder"
	sourceNone   skillSource = ""
)

// Built-in slash commands are UI actions. Keep a same-named skill only
// when a real SKILL.md was independently discovered.
func mergeMemberSkills(scanned []skillsapi.Skill, commands []acp.Command) (map[string]skillsapi.Skill, bool) {
	out := make(map[string]skillsapi.Skill, len(scanned)+len(commands))
	for _, sk := range scanned {
		out[strings.ToLower(strings.TrimSpace(sk.Name))] = sk
	}
	reported := false
	for _, cmd := range commands {
		name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
		key := strings.ToLower(name)
		switch key {
		case "", "help", "clear", "compact", "model", "review", "init", "config", "context", "cost", "exit", "quit", "login", "logout", "permissions", "resume", "status", "usage", "mcp", "agents", "skills", "theme", "undo", "redo", "new", "reset", "copy", "diff", "rename", "plan", "feedback", "doctor", "export", "session", "sessions", "version", "memory", "settings", "shortcuts", "stop", "cancel", "fork", "debug", "terminal", "tools":
			continue
		}
		sk := out[key]
		sk.Name, sk.Scope = name, "agent"
		if strings.TrimSpace(cmd.Description) != "" {
			sk.Description = cmd.Description
		}
		out[key] = sk
		reported = true
	}
	return out, reported
}

func (a *App) memberSkills(m channels.Member) (map[string]skillsapi.Skill, skillSource) {
	if a.channels == nil || m.EffectiveSkillMode() == channels.SkillOff {
		return nil, sourceNone
	}
	sc, ok := a.channels.skills.get(m.ID)
	if !ok || sc.loading || sc.err != "" || sc.env != "" && sc.env != memberSkillEnvKey(m.Remote, m.AgentKind, m.WorkDir) {
		ok = false
		sc.skills = nil
	}
	out, reported := mergeMemberSkills(sc.skills, a.memberCommands(m.ID))
	if reported {
		return out, sourceAgent
	}
	if ok {
		return out, sourceFolder
	}
	return nil, sourceNone
}

// skillStatus is one claimed skill against the machine's answer.
type skillStatus struct {
	Name    string
	Present bool
	// Known is false while the scan is in flight or the machine is unreachable:
	// an unanswered claim is not a false one.
	Known       bool
	Description string
}

// memberSkillStatuses grades a member's claimed skills against what its machine
// reported, and lists the unclaimed ones the owner may want to add.
func (a *App) memberSkillStatuses(m channels.Member) (claimed []skillStatus, unclaimed []skillsapi.Skill, source skillSource) {
	found, source := a.memberSkills(m)
	known := source != sourceNone
	claimedNames := map[string]bool{}
	for _, name := range m.Skills {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		claimedNames[key] = true
		st := skillStatus{Name: name, Known: known}
		if sk, has := found[key]; has {
			st.Present, st.Description = true, sk.Description
		}
		claimed = append(claimed, st)
	}
	// Only folder-found skills are offered as additions: the agent's command
	// list also holds built-ins like /help, which are not skills to claim.
	if source == sourceFolder {
		for _, sk := range found {
			if !claimedNames[strings.ToLower(sk.Name)] {
				unclaimed = append(unclaimed, sk)
			}
		}
		sort.Slice(unclaimed, func(i, j int) bool { return unclaimed[i].Name < unclaimed[j].Name })
	}
	return claimed, unclaimed, source
}

// skillDescription returns the machine-reported description if available.
func (a *App) skillDescription(m channels.Member, name string) string {
	found, _ := a.memberSkills(m)
	return found[strings.ToLower(strings.TrimSpace(name))].Description
}

// adoptSkill adds a discovered skill to the member's claims, so the rest of the
// channel learns it exists.
func (a *App) adoptSkill(chID string, m channels.Member, name string) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	cur := m
	if fresh, err := st.store.GetMember(m.ID); err == nil {
		cur = fresh
	}
	for _, have := range cur.Skills {
		if strings.EqualFold(have, name) {
			return
		}
	}
	cur.SkillMode = channels.SkillManual
	cur.Skills = append(cur.Skills, name)
	if _, _, err := a.channelUpdateMember(cur); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(chID, st.activeTopicID)
}

func (a *App) rescanMemberSkills(ch channels.Channel, m channels.Member) {
	if a.channels == nil {
		return
	}
	a.channels.skills.drop(m.ID)
	a.notifyChannelsUI()
	a.scanMemberSkills(ch, m, true)
}

// Resolve live recommendations on a copy, keeping saved choices independent.
func (a *App) fillSkillNotes(ch channels.Channel) channels.Channel {
	if a.channels == nil {
		return ch
	}
	ch.Members = append([]channels.Member(nil), ch.Members...)
	for i := range ch.Members {
		m := &ch.Members[i]
		m.DiscoveredSkills = nil
		m.SkillNotes = nil
		if !m.Enabled || m.EffectiveSkillMode() == channels.SkillOff {
			continue
		}
		found, _ := a.memberSkills(*m)
		if m.EffectiveSkillMode() == channels.SkillAuto {
			for _, sk := range found {
				m.DiscoveredSkills = append(m.DiscoveredSkills, sk.Name)
			}
			sort.Strings(m.DiscoveredSkills)
			m.DiscoveredSkills = channels.CleanSkills(m.DiscoveredSkills)
		}
		notes := map[string]string{}
		for _, name := range m.RecommendedSkills() {
			if desc := found[strings.ToLower(strings.TrimSpace(name))].Description; desc != "" {
				notes[name] = desc
			}
		}
		m.SkillNotes = notes
	}
	return ch
}
