package app

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
)

// skillScan is what one member's machine reported about the skills it can invoke.
// Found is the truth; the member's own Skills list is a claim, and the gap
// between them is the whole point of scanning.
type skillScan struct {
	skills []skillsapi.Skill
	dirs   []string
	err    string
	at     time.Time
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
	if st == nil || !m.Enabled {
		return
	}
	if _, ok := st.skills.get(m.ID); ok && !force {
		return
	}
	// Mark in flight so a redraw does not start a second scan.
	st.skills.put(m.ID, skillScan{at: time.Now()})
	go a.runSkillScan(ch.ID, m)
}

func (a *App) runSkillScan(chID string, m channels.Member) {
	sc := skillScan{at: time.Now()}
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
	a.post(func() {
		if a.channels == nil {
			return
		}
		a.channels.skills.put(m.ID, sc)
		a.refreshChannelsCache(chID, a.channels.activeTopicID)
	})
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
	for _, s := range st.sessions {
		if s.memberID == memberID && len(s.commands) > 0 {
			return s.commands
		}
	}
	return nil
}

// skillSource says where an answer came from, so the owner can weigh it: the
// agent's own advertisement, or a folder scan standing in until it speaks.
type skillSource string

const (
	sourceAgent  skillSource = "agent"
	sourceFolder skillSource = "folder"
	sourceNone   skillSource = ""
)

// memberSkills resolves a member's invocable skills, preferring the agent's own
// list and falling back to the folder scan only when it has not spoken.
func (a *App) memberSkills(m channels.Member) (map[string]skillsapi.Skill, skillSource) {
	if cmds := a.memberCommands(m.ID); len(cmds) > 0 {
		out := map[string]skillsapi.Skill{}
		for _, c := range cmds {
			out[strings.ToLower(c.Name)] = skillsapi.Skill{
				Name: c.Name, Description: c.Description, Scope: "agent",
			}
		}
		return out, sourceAgent
	}
	if a.channels == nil {
		return nil, sourceNone
	}
	sc, ok := a.channels.skills.get(m.ID)
	if !ok || sc.err != "" {
		return nil, sourceNone
	}
	out := map[string]skillsapi.Skill{}
	for _, sk := range sc.skills {
		out[strings.ToLower(sk.Name)] = sk
	}
	return out, sourceFolder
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

// skillDescription is the "use when…" line for a skill a member has, empty when
// the machine has not been asked. This is what the roster carries so another
// member can tell when to hand work here.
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
	for _, have := range m.Skills {
		if strings.EqualFold(have, name) {
			return
		}
	}
	m.Skills = append(m.Skills, name)
	if _, _, err := st.store.UpdateMember(m); err != nil {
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
	a.scanMemberSkills(ch, m, true)
}

// fillSkillNotes attaches the scanned "use when…" lines to a roster copy, so the
// prompt other members read says when to hand work here rather than only naming
// a skill.
func (a *App) fillSkillNotes(ch channels.Channel) channels.Channel {
	if a.channels == nil {
		return ch
	}
	for i := range ch.Members {
		m := &ch.Members[i]
		found, _ := a.memberSkills(*m)
		if len(found) == 0 {
			continue
		}
		notes := map[string]string{}
		for _, name := range m.Skills {
			if desc := found[strings.ToLower(strings.TrimSpace(name))].Description; desc != "" {
				notes[name] = desc
			}
		}
		if len(notes) > 0 {
			m.SkillNotes = notes
		}
	}
	return ch
}
