package channels

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/cron"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// CronManager exposes daemon-backed scheduled tasks scoped to channels.
type CronManager interface {
	ListJobs() []cron.Job
	SaveJob(cron.Job) (cron.Job, error)
	DeleteJob(id string) error
	ToggleJob(id string, enabled bool) (cron.Job, error)
	RunNow(ctx context.Context, id string) (cron.RunRecord, error)
	ListRuns(jobID string, limit int) []cron.RunRecord
}

// SetCronManager attaches the daemon cron scheduler to Hub for MCP tools.
func (h *Hub) SetCronManager(m CronManager) {
	h.mu.Lock()
	h.cron = m
	h.mu.Unlock()
}

func (h *Hub) getCronManager() CronManager {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cron
}

type sharedEvent struct {
	Cursor, ID, ReplyTo          int64
	Author, Handle, Text, Source string
	Images                       int
	Action                       string
	Notes                        []Note
	Requests                     []Request
}

// MessageScope describes what history a member can see in the current topic so
// agents do not misinterpret global cross-topic #ID gaps as missing messages.
type MessageScope struct {
	Channel          string `json:"channel"`
	Topic            string `json:"topic"`
	TopicID          string `json:"topic_id"`
	GlobalMessageIDs bool   `json:"global_message_ids"`
	IDNote           string `json:"id_note"`
	TopicTotal       int    `json:"topic_total"`
	OldestID         int64  `json:"oldest_id,omitempty"`
	NewestID         int64  `json:"newest_id,omitempty"`
	ReturnedCount    int    `json:"returned_count,omitempty"`
	UnreadRemaining  int    `json:"unread_remaining"`
	SharedChat       bool   `json:"shared_chat"`
	SharedWorkspace  bool   `json:"shared_workspace"`
	SharedFiles      bool   `json:"shared_files"`
}

const globalMessageIDNote = "Message IDs increase globally across topics. Gaps are normal and do not indicate missing messages."

func (s *Store) messageScope(topic, member string, prefs Collaboration, cursor int64, returned int) (MessageScope, error) {
	sc := MessageScope{
		TopicID:          topic,
		GlobalMessageIDs: true,
		IDNote:           globalMessageIDNote,
		ReturnedCount:    returned,
		SharedChat:       prefs.SharedChatEnabled(),
		SharedWorkspace:  prefs.SharedWorkspaceEnabled(),
		SharedFiles:      prefs.SharedFilesEnabled(),
	}
	if err := s.db.QueryRow("SELECT c.name, CASE WHEN t.parent_msg_id>0 AND ? THEN '' ELSE t.title END FROM channel_topics t JOIN channels c ON c.id=t.channel_id WHERE t.id=?", prefs.DisableSharedChat, topic).Scan(&sc.Channel, &sc.Topic); err != nil {
		return sc, err
	}
	if !prefs.SharedChatEnabled() {
		return sc, nil
	}
	filter := prefs.historyFilter()
	if err := s.db.QueryRow(`SELECT count(*), coalesce(min(m.id),0), coalesce(max(m.id),0)
 FROM channel_publications p JOIN channel_messages m ON m.id=p.message
 WHERE p.topic=? AND m.status='done'`+filter, topic).Scan(&sc.TopicTotal, &sc.OldestID, &sc.NewestID); err != nil {
		return sc, err
	}
	if err := s.db.QueryRow(`SELECT count(*)
 FROM channel_publications p JOIN channel_messages m ON m.id=p.message
 WHERE p.topic=? AND m.status='done' AND p.seq>? AND NOT(m.sender_type='member' AND m.sender_id=?)`+filter, topic, cursor, member).Scan(&sc.UnreadRemaining); err != nil {
		return sc, err
	}
	return sc, nil
}

func (sc MessageScope) promptNote(deltaCount int) string {
	onOff := func(v bool) string {
		if v {
			return "on"
		}
		return "off"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n[Message Scope] Channel #%s / topic %q (isolated by topic). %s\n", sc.Channel, sc.Topic, sc.IDNote)
	if sc.SharedChat {
		if sc.TopicTotal > 0 {
			fmt.Fprintf(&b, "Visible history: %d messages (#%d to #%d), shown: %d, remaining unread: %d. Use channel_messages or channel_search for earlier context.\n", sc.TopicTotal, sc.OldestID, sc.NewestID, deltaCount, sc.UnreadRemaining)
		} else {
			fmt.Fprintf(&b, "No earlier history. Showing %d triggering messages.\n", deltaCount)
		}
	} else {
		b.WriteString("Shared chat history is off. Only triggering messages are visible.\n")
	}
	fmt.Fprintf(&b, "Sharing: history=%s, workspace=%s, files and images=%s", onOff(sc.SharedChat), onOff(sc.SharedWorkspace), onOff(sc.SharedFiles))
	return b.String()
}

func (s *Store) events(topic, member, method string, a channelmcp.Args) (channelmcp.Result, error) {
	limit := a.Limit
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	after := a.After
	if method == "unread" {
		if err := s.db.QueryRow("SELECT coalesce(max(read_seq),0) FROM channel_topic_member_state WHERE topic_id=? AND member_id=?", topic, member).Scan(&after); err != nil {
			return channelmcp.Result{}, err
		}
	}
	recent := (method == "" || method == "recent") && after == 0
	order := "ASC"
	if recent {
		order = "DESC"
	}
	deadline := time.Now().Add(time.Duration(min(a.Wait, 20)) * time.Second)
	for {
		var prefs Collaboration
		if err := s.db.QueryRow("SELECT collaboration_json FROM channels JOIN channel_topics t ON channels.id=t.channel_id WHERE t.id=?", topic).Scan(&prefs); err != nil {
			return channelmcp.Result{}, err
		}
		if !prefs.SharedChatEnabled() {
			return channelmcp.Result{}, errChatOff
		}
		rows, err := s.db.Query(`SELECT p.seq,m.id,m.trigger_id,m.sender_name,m.sender_handle,m.text,m.source,coalesce(json_array_length(m.images_json),0),m.work_json
 FROM channel_publications p JOIN channel_messages m ON m.id=p.message
 WHERE p.topic=? AND m.status='done' AND p.seq>? AND (?=0 OR m.id=?) AND (?=0 OR NOT(m.sender_type='member' AND m.sender_id=?)) `+prefs.historyFilter()+` ORDER BY p.seq `+order+" LIMIT ?", topic, after, a.ID, a.ID, method == "unread", member, limit+1)
		if err != nil {
			return channelmcp.Result{}, err
		}
		events := []sharedEvent{}
		cursor := after
		for rows.Next() {
			var e sharedEvent
			var raw string
			err = rows.Scan(&e.Cursor, &e.ID, &e.ReplyTo, &e.Author, &e.Handle, &e.Text, &e.Source, &e.Images, &raw)
			if err != nil {
				rows.Close()
				return channelmcp.Result{}, err
			}
			if len(raw) > 0 {
				var r WorkTurn
				if err = json.Unmarshal([]byte(raw), &r); err != nil {
					rows.Close()
					return channelmcp.Result{}, err
				}
				e.Action, e.Notes, e.Requests = r.Action, r.Notes, r.Requests
			}
			if a.ID == 0 && len(e.Text) > 12000 {
				e.Text = brief(e.Text, 3500)
			}
			if !prefs.SharedFilesEnabled() {
				e.Images = 0
			}
			events = append(events, e)
			cursor = max(cursor, e.Cursor)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return channelmcp.Result{}, err
		}
		if len(events) > 0 || time.Now().After(deadline) {
			if a.ID > 0 && len(events) == 0 {
				return channelmcp.Result{}, ErrNotFound
			}
			more := len(events) > limit
			if more {
				events = events[:limit]
				if !recent {
					cursor = events[limit-1].Cursor
				}
			}
			if recent {
				for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
					events[i], events[j] = events[j], events[i]
				}
			}
			scope, err := s.messageScope(topic, member, prefs, cursor, len(events))
			if err != nil {
				return channelmcp.Result{}, err
			}
			r, err := jsonResult(map[string]any{"cursor": cursor, "events": events, "more": more, "scope": scope})
			r.Cursor = cursor
			return r, err
		}
		time.Sleep(350 * time.Millisecond)
	}
}

func jsonResult(v any) (channelmcp.Result, error) {
	b, err := json.Marshal(v)
	return channelmcp.Result{Text: string(b)}, err
}

// ChannelTool never accepts a topic, identity, host or filesystem root from
// tool arguments. The app binds the router to the actual ACP connection.
func (h *Hub) ChannelTool(remote string, t channelmcp.Ticket, c channelmcp.Call) channelmcp.Result {
	res, err := h.channelTool(remote, t, c)
	if err != nil {
		return channelmcp.Result{Error: err.Error()}
	}
	return res
}

func (h *Hub) channelTool(remote string, t channelmcp.Ticket, c channelmcp.Call) (channelmcp.Result, error) {
	var zero channelmcp.Result
	preflight := c.Name == "check.artifact_publish"
	if preflight {
		c.Name = strings.TrimPrefix(c.Name, "check.")
	}
	if c.Name != "_capabilities" {
		if err := channelmcp.Validate(c); err != nil {
			return zero, err
		}
	}
	cid, topic, mid, ok := ParseSessionKey(t.ID)
	if !ok {
		return zero, ErrNotFound
	}
	s := h.store
	ch, err := s.GetChannel(cid)
	if err != nil {
		return zero, err
	}
	m, ok := ch.MemberByID(mid)
	top, valid := ch.TopicByID(topic)
	if !ok || !valid || !m.Enabled || m.Remote != remote {
		return zero, ErrNotFound
	}
	if err := ch.Collaboration.allowTool(c.Name); err != nil {
		return zero, err
	}
	if c.Name == "_capabilities" || c.Name == "member_dispatch" {
		var mode string
		if err := s.db.QueryRow("SELECT coalesce((SELECT mode FROM channel_stop WHERE topic=?),'normal')", topic).Scan(&mode); err != nil {
			return zero, err
		}
		relay := !ch.IsDM() && top.Status != TopicResolved && ch.RelayMode(mode) != "direct"
		if c.Name == "member_dispatch" && !relay {
			return zero, errors.New("relay disabled")
		}
		if c.Name == "_capabilities" {
			return jsonResult(map[string]bool{
				"shared_chat":      ch.Collaboration.SharedChatEnabled(),
				"shared_workspace": ch.Collaboration.SharedWorkspaceEnabled(),
				"shared_files":     ch.Collaboration.SharedFilesEnabled(),
				"relay":            relay,
				"cron":             h.getCronManager() != nil,
			})
		}
	}
	if c.Name == "cron_manage" {
		if top.Status == TopicResolved {
			return zero, errors.New("topic resolved")
		}
		if !h.isActiveMCPTurn(t) {
			return zero, errors.New("expired or inactive turn")
		}
		action := strings.TrimSpace(c.Args.Action)
		if cronActionRequiresControl(action) {
			if err := h.requireMCPCallerScope(h.activeTurnCaller(t), "cron_manage", action, protocol.ScopeRuntimeControl, top.ID); err != nil {
				return zero, err
			}
		}
		return h.handleCronManage(ch, top, c.Args)
	}
	if c.Name == "member_manage" {
		switch strings.TrimSpace(c.Args.Action) {
		case "get", "profiles":
			return h.handleMemberManage(ch, top, m, c.Args)
		default:
			if top.Status == TopicResolved {
				return zero, errors.New("topic resolved")
			}
			if !h.isActiveMCPTurn(t) {
				return zero, errors.New("expired or inactive turn")
			}
			action := strings.TrimSpace(c.Args.Action)
			scope := protocol.ScopeMembersWrite
			if action == "create_profile" || action == "update_profile" {
				scope = protocol.ScopeProfilesWrite
			}
			if err := h.requireMCPCallerScope(h.activeTurnCaller(t), "member_manage", action, scope, top.ID); err != nil {
				return zero, err
			}
			return h.handleMemberManage(ch, top, m, c.Args)
		}
	}
	if c.Name == "topic_manage" {
		if strings.TrimSpace(c.Args.Action) == "list" {
			return h.handleTopicManage(ch, top, m, t, c.Args)
		}
		if ch.IsDM() {
			return zero, errors.New("topic management is only available in group channels")
		}
		if top.Status == TopicResolved {
			return zero, errors.New("topic resolved")
		}
		if !h.isActiveMCPTurn(t) {
			return zero, errors.New("expired or inactive turn")
		}
		action := strings.TrimSpace(c.Args.Action)
		if action == "update" {
			if err := h.requireMCPCallerScope(h.activeTurnCaller(t), "topic_manage", action, protocol.ScopeRuntimeControl, top.ID); err != nil {
				return zero, err
			}
		}
		return h.handleTopicManage(ch, top, m, t, c.Args)
	}
	// Translate validated public operations into journal actions.
	deferTurnEnd := false
	switch c.Name {
	case "channel_messages":
		if c.Args.Mode == "reply" {
			c.Name = "channel_reply"
		} else {
			return s.events(topic, mid, c.Args.Mode, c.Args)
		}
	case "member_list":
		if c.Args.Target != "" {
			c.Name = "member_skills"
		}
	case "member_dispatch":
		deferTurnEnd = !c.Args.Immediate
		switch c.Args.Mode {
		case "notify":
			c.Name = "member_notify"
		case "verify":
			c.Name = "verify_request"
		case "followup":
			deferTurnEnd = false
			c.Name = "member_ask"
		case "assign", "assign_review":
			c.Name = "member_assign"
		default:
			c.Name = "member_ask"
		}
	case "task_report":
		switch c.Args.Status {
		case "complete":
			c.Name = "task_complete"
		case "block":
			c.Name = "task_block"
		case "decision":
			c.Name = "task_request_decision"
		case "pass", "fail", "blocked":
			c.Name = "verify_report"
		default:
			c.Name = "task_update"
		}
	case "artifact_publish":
		if strings.EqualFold(strings.TrimSpace(c.Args.Kind), "patch") {
			c.Name = "change_publish"
		}
	case "artifact_read":
		switch strings.ToLower(strings.TrimSpace(c.Args.Action)) {
		case "list":
			if c.Args.PatchesOnly {
				c.Name = "change_list"
			} else {
				c.Name = "artifact_list"
			}
		case "diff":
			c.Name = "artifact_diff"
		case "download":
			c.Name = "artifact_download"
		case "image":
			c.Name = "image_read"
		default:
			c.Name = "artifact_read"
		}
	}
	if err := ch.Collaboration.allowTool(c.Name); err != nil {
		return zero, err
	}
	a := c.Args
	switch c.Name {
	case "channel_search":
		if strings.EqualFold(strings.TrimSpace(a.Scope), "channel") {
			// Group search remains bound to the active member's channel;
			// an explicit historical/detail read additionally needs its
			// actual current attempt, not a caller-supplied topic identity.
			if t.Turn <= 0 || h.MemberStatus(cid, topic, mid).ActiveMsgID != t.Turn || (t.Attempt != "" && !h.isActiveMCPTurn(t)) || ((a.KnowledgeID != "" || a.IncludeHistory) && !h.isActiveMCPTurn(t)) {
				return zero, errors.New("expired or inactive turn")
			}
			if err := h.requireMCPCallerScope(h.activeTurnCaller(t), "channel_search", "knowledge", protocol.ScopeChatRead, topic); err != nil {
				return zero, err
			}
			result := knowledgeSearchResult{Items: []knowledgeSearchHit{}}
			includeFiles := ch.Collaboration.SharedFilesEnabled()
			if a.KnowledgeID != "" {
				it, err := s.GetChannelKnowledge(cid, a.KnowledgeID)
				if err != nil {
					return zero, ErrNotFound
				}
				if !includeFiles && (it.Artifact != nil || it.CreatedBy == "auto:artifact") {
					return zero, ErrFilesOff
				}
				result.Items = append(result.Items, knowledgeHit(it, true))
				return jsonResult(result)
			}
			if err := s.EnsureAutomaticKnowledge(cid); err != nil {
				return zero, err
			}
			limit := a.Limit
			if limit <= 0 {
				limit = 20
			}
			items, next, err := s.searchKnowledgePage(cid, knowledgeTerms(a.Text, false), min(limit, 20), a.Offset, a.IncludeHistory, includeFiles, false)
			if err != nil {
				return zero, err
			}
			for _, it := range items {
				if !includeFiles && (it.Artifact != nil || it.CreatedBy == "auto:artifact") {
					continue
				}
				result.Items = append(result.Items, knowledgeHit(it, false))
			}
			result.NextOffset = next
			return jsonResult(result)
		}
		text, err := s.searchShared(topic, a.Text, ch.Collaboration)
		return channelmcp.Result{Text: text}, err
	case "image_read":
		var raw string
		if err = s.db.QueryRow("SELECT images_json FROM channel_messages WHERE topic_id=? AND id=? AND status='done'"+ch.Collaboration.historyFilter(), topic, a.ID).Scan(&raw); err != nil {
			return zero, err
		}
		var imgs []acp.Image
		idx := max(1, a.Version) - 1
		if json.Unmarshal([]byte(raw), &imgs) != nil || idx >= len(imgs) {
			return zero, ErrNotFound
		}
		img := imgs[idx]
		data, err := base64.StdEncoding.DecodeString(img.Data)
		if err != nil || len(data) == 0 || len(data) > channelmcp.MaxFile {
			return zero, errors.New("invalid or oversized image")
		}
		return channelmcp.Result{Data: data, Mime: img.MimeType}, nil
	case "artifact_list", "change_list":
		list, err := s.Artifacts(topic, c.Name == "change_list")
		if err != nil {
			return zero, err
		}
		return jsonResult(list)
	case "artifact_read", "artifact_download", "artifact_diff":
		if a.KnowledgeID != "" {
			if !ch.Collaboration.SharedChatEnabled() {
				return zero, errChatOff
			}
			if !h.isActiveMCPTurn(t) {
				return zero, errors.New("knowledge artifact requires an active turn")
			}
			if err := h.requireMCPCallerScope(h.activeTurnCaller(t), "artifact_read", "knowledge_artifact", protocol.ScopeWorkspaceRead, topic); err != nil {
				return zero, err
			}
			if c.Name == "artifact_download" && (m.Kind == MemberJudge || ch.IsCoordinator(m)) {
				return zero, errors.New("download requires an active workspace member")
			}
			file, data, err := s.readKnowledgeArtifact(cid, a.KnowledgeID)
			if err != nil {
				return zero, err
			}
			if c.Name == "artifact_download" {
				return channelmcp.Result{Data: data, Digest: file.Digest, Mime: file.Mime}, nil
			}
			if len(data) > knowledgeDetailBytes || !utf8.Valid(data) || strings.Contains(string(data), "\x00") || file.Kind == "html_bundle" {
				return zero, errors.New("use artifact_read(action=download, knowledge_id=..., path=...) for the exact immutable file")
			}
			return channelmcp.Result{Text: string(data)}, nil
		}
		file, data, err := s.Artifact(topic, a.ID, a.Version)
		if err != nil {
			return zero, err
		}
		if c.Name == "artifact_download" {
			if (m.Kind == MemberJudge || ch.IsCoordinator(m)) || h.MemberStatus(cid, topic, mid).ActiveMsgID != t.Turn || t.Turn == 0 {
				return zero, errors.New("download requires an active workspace member")
			}
			return channelmcp.Result{Data: data, Digest: file.Digest, Mime: file.Mime}, nil
		}
		if c.Name == "artifact_diff" {
			if file.Version < 2 {
				return zero, errors.New("no previous version")
			}
			_, before, err := s.Artifact(topic, a.ID, file.Version-1)
			if err != nil {
				return zero, err
			}
			text, err := artifactDiff(before, data)
			return channelmcp.Result{Text: text}, err
		}
		if len(data) > 1<<20 {
			return zero, errors.New("use artifact_read(action=download) for files above 1 MiB")
		}
		if utf8.Valid(data) && !strings.Contains(string(data), "\x00") {
			return channelmcp.Result{Text: string(data)}, nil
		}
		return channelmcp.Result{Data: data, Mime: file.Mime}, nil
	case "member_skills":
		ch = h.withSkills(ch)
		p, ok := resolveMemberInChannel(ch, "", a.Target)
		if !ok || !p.Enabled {
			return zero, ErrNotFound
		}
		skills := map[string]string{}
		for _, name := range p.RecommendedSkills() {
			desc := oneLineNote(p.SkillNotes[name])
			if strings.Contains(strings.ToLower(name+" "+desc), strings.ToLower(a.Text)) {
				skills[name] = desc
			}
		}
		return jsonResult(map[string]any{"mode": p.EffectiveSkillMode(), "handle": p.Handle, "skills": skills})
	case "member_list":
		ch = h.withSkills(ch)
		var people []map[string]any
		for _, p := range ch.Members {
			if !p.Enabled {
				continue
			}
			state := h.MemberStatus(cid, topic, p.ID)
			role := p.Role
			if ch.IsCoordinator(p) {
				role = "Coordinator: communication, delegation and progress only"
			}
			people = append(people, map[string]any{"id": p.ID, "name": p.Label(), "handle": p.Handle, "role": role, "coordinator": ch.IsCoordinator(p), "skill_count": len(p.RecommendedSkills()), "skill_mode": p.EffectiveSkillMode(), "state": state.State, "queued": state.Queued, "unavailable_until": state.UnavailableUntil})
		}
		return jsonResult(people)
	case "workspace_get":
		w, err := s.Workspace(topic)
		if err != nil {
			return zero, err
		}
		w = w.shared(ch.Collaboration)
		limit := a.Limit
		if limit <= 0 {
			limit = 12
		}
		limit = min(limit, 50)
		tasks := w.TaskRelations()
		assignments := w.Tasks()
		pending := []Note{}
		for i := len(w.Notes) - 1; i >= 0 && len(pending) < limit; i-- {
			n := w.Notes[i]
			if n.Kind == "待决" || n.Kind == "阻塞" {
				n.Text = brief(n.Text, 240)
				pending = append(pending, n)
			}
		}
		return jsonResult(map[string]any{
			"tasks":       tasks[:min(limit, len(tasks))],
			"assignments": assignments[max(0, len(assignments)-limit):],
			"pending":     pending,
		})
	}
	if top.Status == TopicResolved {
		return zero, errors.New("topic resolved")
	}
	return h.postTool(ch, top, m, t, c, preflight, deferTurnEnd)
}

var noteKinds = map[string]string{"task_request_decision": "待决", "task_block": "阻塞"}

func (h *Hub) isActiveMCPTurn(t channelmcp.Ticket) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	live := h.live[t.ID]
	return t.Turn > 0 && live != nil && t.Attempt != "" && live.attempt == t.Attempt && !live.finishing && live.activeMsgID == t.Turn && live.state == MemberRunning && !live.interrupting
}

func validMemberAgentKind(kind string) error {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return errors.New("agent_kind is required")
	}
	if _, err := launch.Builtin(launch.Kind(kind)); err != nil {
		return fmt.Errorf("invalid agent_kind %q", kind)
	}
	return nil
}

func memberSnapshot(m Member) map[string]any {
	skills := m.Skills
	if skills == nil {
		skills = []string{}
	}
	discovered := m.DiscoveredSkills
	if discovered == nil {
		discovered = []string{}
	}
	return map[string]any{
		"id":                m.ID,
		"channel_id":        m.ChannelID,
		"handle":            m.Handle,
		"display_name":      m.DisplayName,
		"agent_kind":        m.AgentKind,
		"model":             m.Model,
		"thought_level":     m.ThoughtLevel,
		"permission_mode":   m.PermissionMode,
		"auto_approve":      m.AutoApprove,
		"member_kind":       string(NormalizeMemberKind(m.Kind)),
		"role_kind":         string(NormalizeRoleKind(m.RoleKind)),
		"remote":            m.Remote,
		"work_dir":          m.WorkDir,
		"role":              m.Role,
		"persona":           m.Persona,
		"skill_mode":        string(m.EffectiveSkillMode()),
		"skills":            skills,
		"discovered_skills": discovered,
		"profile_id":        m.ProfileID,
		"enabled":           m.Enabled,
		"compact_percent":   m.CompactPercent,
		"config_version":    m.ConfigVersion,
	}
}

func profileSnapshot(p MemberProfile) map[string]any {
	skills := p.Skills
	if skills == nil {
		skills = []string{}
	}
	return map[string]any{
		"id":              p.ID,
		"handle":          p.Handle,
		"name":            p.Name,
		"agent_kind":      p.AgentKind,
		"model":           p.Model,
		"thought_level":   p.ThoughtLevel,
		"permission_mode": p.PermissionMode,
		"auto_approve":    p.AutoApprove,
		"member_kind":     string(NormalizeMemberKind(p.Kind)),
		"role_kind":       string(NormalizeRoleKind(p.RoleKind)),
		"remote":          p.Remote,
		"work_dir":        p.WorkDir,
		"role":            p.Role,
		"persona":         p.Persona,
		"skill_mode":      string(p.SkillMode),
		"skills":          skills,
		"compact_percent": p.CompactPercent,
	}
}

func resolveMemberInChannel(ch Channel, memberID, target string) (Member, bool) {
	if id := strings.TrimSpace(memberID); id != "" {
		if m, ok := ch.MemberByID(id); ok {
			return m, true
		}
	}
	if t := strings.TrimSpace(target); t != "" {
		if m, ok := ch.MemberByHandle(t); ok {
			return m, true
		}
		label := strings.TrimSpace(strings.TrimPrefix(t, "@"))
		if label != "" {
			var match Member
			found := false
			for _, m := range ch.Members {
				if strings.EqualFold(strings.TrimSpace(m.Label()), label) || strings.EqualFold(strings.TrimSpace(m.DisplayName), label) {
					if found && match.ID != m.ID {
						return Member{}, false
					}
					match = m
					found = true
				}
			}
			if found {
				return match, true
			}
		}
	}
	return Member{}, false
}

func (h *Hub) handleMemberManage(ch Channel, top Topic, caller Member, a channelmcp.Args) (channelmcp.Result, error) {
	var zero channelmcp.Result
	action := strings.TrimSpace(a.Action)
	switch action {
	case "get":
		ch = h.withSkills(ch)
		found, ok := resolveMemberInChannel(ch, a.MemberID, a.Target)
		if !ok {
			return zero, ErrNotFound
		}
		return jsonResult(map[string]any{"member": memberSnapshot(found)})

	case "profiles":
		list, err := h.store.ListMemberProfiles()
		if err != nil {
			return zero, err
		}
		needle := strings.ToLower(strings.TrimSpace(a.Text))
		out := []map[string]any{}
		for _, p := range list {
			if needle != "" {
				haystack := strings.ToLower(strings.Join([]string{p.Name, p.Handle, p.Role, p.AgentKind}, "\n"))
				if !strings.Contains(haystack, needle) {
					continue
				}
			}
			out = append(out, profileSnapshot(p))
		}
		return jsonResult(map[string]any{"profiles": out})

	case "create":
		if ch.IsDM() {
			return zero, errors.New("cannot add members to a direct message channel")
		}
		m := Member{ChannelID: ch.ID, Enabled: true}
		var prof MemberProfile
		hasProfile := false
		if pid := strings.TrimSpace(a.ProfileID); pid != "" {
			loaded, err := h.store.GetMemberProfile(pid)
			if err != nil {
				return zero, err
			}
			prof, hasProfile = loaded, true
			if prof.Handle != "" {
				if _, taken := ch.MemberByHandle(prof.Handle); !taken {
					m.Handle = prof.Handle
				}
			}
			m.DisplayName = prof.Name
			m.Avatar = prof.Avatar
			m.AgentKind = prof.AgentKind
			m.Model = prof.Model
			m.ThoughtLevel = prof.ThoughtLevel
			m.Kind = prof.Kind
			m.RoleKind = prof.RoleKind
			m.Remote = prof.Remote
			m.WorkDir = prof.WorkDir
			m.Role = prof.Role
			m.Persona = prof.Persona
			m.SkillMode = prof.EffectiveSkillMode()
			m.Skills = append([]string(nil), prof.Skills...)
			m.CompactPercent = prof.CompactPercent
			m.BillionContext = prof.BillionContext
			m.ProfileID = prof.ID
			// Never inherit AutoApprove or PermissionMode from a profile.
		}
		// Incoming handle is intentionally ignored on create: handles are
		// system-generated and immutable.
		if a.Model != nil {
			m.Model = strings.TrimSpace(*a.Model)
		}
		if a.ThoughtLevel != nil {
			m.ThoughtLevel = strings.TrimSpace(*a.ThoughtLevel)
		}
		if v := strings.TrimSpace(a.AgentKind); v != "" {
			m.AgentKind = v
		}
		if v := strings.TrimSpace(a.MemberKind); v != "" {
			m.Kind = MemberKind(v)
		}
		if a.RoleKind != nil {
			m.RoleKind = RoleKind(strings.TrimSpace(*a.RoleKind))
		}
		if a.Remote != nil {
			m.Remote = strings.TrimSpace(*a.Remote)
		}
		if v := strings.TrimSpace(a.WorkDir); v != "" {
			m.WorkDir = v
		}
		if a.Role != nil {
			m.Role = strings.TrimSpace(*a.Role)
		}
		if a.Persona != nil {
			m.Persona = *a.Persona
		}
		if v := strings.TrimSpace(a.SkillMode); v != "" {
			m.SkillMode = SkillMode(v)
		}
		if a.Skills != nil {
			m.Skills = CleanSkills(*a.Skills)
		}
		if a.CompactPercent != nil {
			m.CompactPercent = *a.CompactPercent
		}
		if strings.TrimSpace(m.AgentKind) == "" {
			m.AgentKind = caller.AgentKind
		}
		if strings.TrimSpace(m.Remote) == "" {
			m.Remote = caller.Remote
		}
		if strings.TrimSpace(m.WorkDir) == "" {
			m.WorkDir = caller.WorkDir
		}
		if v := strings.TrimSpace(a.DisplayName); v != "" {
			m.DisplayName = v
		} else if v := strings.TrimSpace(a.Name); v != "" {
			m.DisplayName = v
		}
		if a.Enabled != nil {
			m.Enabled = *a.Enabled
		}
		if err := validMemberAgentKind(m.AgentKind); err != nil {
			return zero, err
		}
		if hasProfile {
			m.ProfileOverrides = ComputeProfileOverrides(m, prof)
		}
		created, err := h.store.AddMember(m)
		if err != nil {
			return zero, err
		}
		h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: ch.ID, TopicID: top.ID})
		return jsonResult(map[string]any{"member": memberSnapshot(created)})

	case "update":
		found, ok := resolveMemberInChannel(ch, a.MemberID, a.Target)
		if !ok {
			return zero, ErrNotFound
		}
		target, err := h.store.GetMember(found.ID)
		if err != nil {
			return zero, err
		}
		if target.ID == caller.ID {
			if a.Enabled != nil && !*a.Enabled {
				return zero, errors.New("cannot disable yourself during an active turn")
			}
			agentChanged := a.AgentKind != "" && strings.TrimSpace(a.AgentKind) != target.AgentKind
			remoteChanged := a.Remote != nil && strings.TrimSpace(*a.Remote) != strings.TrimSpace(target.Remote)
			workDirChanged := strings.TrimSpace(a.WorkDir) != "" && strings.TrimSpace(a.WorkDir) != strings.TrimSpace(target.WorkDir)
			if agentChanged || remoteChanged || workDirChanged {
				return zero, errors.New("cannot change your own agent_kind, remote, or work_dir during an active turn")
			}
		}
		if ch.IsDM() && a.Enabled != nil && !*a.Enabled {
			return zero, errors.New("cannot disable the bot in a direct message channel")
		}
		if strings.TrimSpace(a.Handle) != "" {
			return zero, ErrHandleImmutable
		}
		if v := strings.TrimSpace(a.DisplayName); v != "" {
			target.DisplayName = v
		} else if v := strings.TrimSpace(a.Name); v != "" {
			target.DisplayName = v
		}
		if v := strings.TrimSpace(a.AgentKind); v != "" {
			if err := validMemberAgentKind(v); err != nil {
				return zero, err
			}
			target.AgentKind = v
		}
		if a.Model != nil {
			target.Model = strings.TrimSpace(*a.Model)
		}
		if a.ThoughtLevel != nil {
			target.ThoughtLevel = strings.TrimSpace(*a.ThoughtLevel)
		}
		if v := strings.TrimSpace(a.MemberKind); v != "" {
			target.Kind = MemberKind(v)
		}
		if a.RoleKind != nil {
			target.RoleKind = RoleKind(strings.TrimSpace(*a.RoleKind))
		}
		if a.Remote != nil {
			target.Remote = strings.TrimSpace(*a.Remote)
		}
		if v := strings.TrimSpace(a.WorkDir); v != "" {
			target.WorkDir = v
		}
		if a.Role != nil {
			target.Role = strings.TrimSpace(*a.Role)
		}
		if a.Persona != nil {
			target.Persona = *a.Persona
		}
		if v := strings.TrimSpace(a.SkillMode); v != "" {
			target.SkillMode = SkillMode(v)
		}
		if a.Skills != nil {
			target.Skills = CleanSkills(*a.Skills)
		}
		if a.CompactPercent != nil {
			target.CompactPercent = *a.CompactPercent
		}
		if a.Enabled != nil {
			target.Enabled = *a.Enabled
		}
		// AutoApprove and PermissionMode are read-only and intentionally untouched.
		if target.ProfileID != "" {
			if prof, perr := h.store.GetMemberProfile(target.ProfileID); perr == nil {
				target.ProfileOverrides = ComputeProfileOverrides(target, prof)
			}
		}
		updated, endpointChanged, err := h.store.UpdateMember(target)
		if err != nil {
			return zero, err
		}
		if endpointChanged {
			h.NotifyMemberEndpointChanged(ch.ID, updated.ID)
		}
		h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: ch.ID, TopicID: top.ID})
		return jsonResult(map[string]any{"member": memberSnapshot(updated), "endpoint_changed": endpointChanged})

	case "create_profile":
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = strings.TrimSpace(a.DisplayName)
		}
		agentKind := strings.TrimSpace(a.AgentKind)
		if agentKind == "" {
			agentKind = caller.AgentKind
		}
		if err := validMemberAgentKind(agentKind); err != nil {
			return zero, err
		}
		remote := caller.Remote
		if a.Remote != nil {
			remote = strings.TrimSpace(*a.Remote)
		}
		prof := MemberProfile{
			Name:      name,
			AgentKind: agentKind,
			Remote:    remote,
			WorkDir:   strings.TrimSpace(a.WorkDir),
			SkillMode: SkillMode(strings.TrimSpace(a.SkillMode)),
		}
		if a.Model != nil {
			prof.Model = strings.TrimSpace(*a.Model)
		}
		if a.ThoughtLevel != nil {
			prof.ThoughtLevel = strings.TrimSpace(*a.ThoughtLevel)
		}
		if v := strings.TrimSpace(a.MemberKind); v != "" {
			prof.Kind = MemberKind(v)
		}
		if a.RoleKind != nil {
			prof.RoleKind = RoleKind(strings.TrimSpace(*a.RoleKind))
		}
		if a.Role != nil {
			prof.Role = strings.TrimSpace(*a.Role)
		}
		if a.Persona != nil {
			prof.Persona = *a.Persona
		}
		if a.Skills != nil {
			prof.Skills = CleanSkills(*a.Skills)
		}
		if a.CompactPercent != nil {
			prof.CompactPercent = *a.CompactPercent
		}
		// AutoApprove and PermissionMode stay false/empty for MCP-created profiles.
		created, err := h.store.CreateMemberProfile(prof)
		if err != nil {
			return zero, err
		}
		h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: ch.ID, TopicID: top.ID})
		return jsonResult(map[string]any{"profile": profileSnapshot(created)})

	case "update_profile":
		if strings.TrimSpace(a.Handle) != "" {
			return zero, ErrHandleImmutable
		}
		prof, err := h.store.GetMemberProfile(strings.TrimSpace(a.ProfileID))
		if err != nil {
			return zero, err
		}
		if v := strings.TrimSpace(a.Name); v != "" {
			prof.Name = v
		} else if v := strings.TrimSpace(a.DisplayName); v != "" {
			prof.Name = v
		}
		if v := strings.TrimSpace(a.AgentKind); v != "" {
			if err := validMemberAgentKind(v); err != nil {
				return zero, err
			}
			prof.AgentKind = v
		}
		if a.Model != nil {
			prof.Model = strings.TrimSpace(*a.Model)
		}
		if a.ThoughtLevel != nil {
			prof.ThoughtLevel = strings.TrimSpace(*a.ThoughtLevel)
		}
		if v := strings.TrimSpace(a.MemberKind); v != "" {
			prof.Kind = MemberKind(v)
		}
		if a.RoleKind != nil {
			prof.RoleKind = RoleKind(strings.TrimSpace(*a.RoleKind))
		}
		if a.Remote != nil {
			prof.Remote = strings.TrimSpace(*a.Remote)
		}
		if v := strings.TrimSpace(a.WorkDir); v != "" {
			prof.WorkDir = v
		}
		if a.Role != nil {
			prof.Role = strings.TrimSpace(*a.Role)
		}
		if a.Persona != nil {
			prof.Persona = *a.Persona
		}
		if v := strings.TrimSpace(a.SkillMode); v != "" {
			prof.SkillMode = SkillMode(v)
		}
		if a.Skills != nil {
			prof.Skills = CleanSkills(*a.Skills)
		}
		if a.CompactPercent != nil {
			prof.CompactPercent = *a.CompactPercent
		}
		// AutoApprove and PermissionMode are read-only and intentionally untouched.
		if caller.ProfileID == prof.ID {
			oldAgent, oldRemote, oldWorkDir, oldBili := caller.AgentKind, caller.Remote, caller.WorkDir, caller.BillionContext
			if (strings.TrimSpace(prof.AgentKind) != strings.TrimSpace(oldAgent) && !caller.ProfileOverrides["agent_kind"]) ||
				(strings.TrimSpace(prof.Remote) != strings.TrimSpace(oldRemote) && !caller.ProfileOverrides["remote"]) ||
				(strings.TrimSpace(prof.WorkDir) != strings.TrimSpace(oldWorkDir) && !caller.ProfileOverrides["work_dir"]) ||
				(prof.BillionContext != oldBili && !caller.ProfileOverrides["billion_context"]) {
				return zero, errors.New("cannot change the runtime endpoint of your own linked profile during an active turn")
			}
		}
		updated, affectedMembers, err := h.store.UpdateMemberProfileWithEffects(prof)
		if err != nil {
			return zero, err
		}
		affected := []string{ch.ID}
		seen := map[string]bool{ch.ID: true}
		addAffected := func(id string) {
			if id != "" && !seen[id] {
				seen[id] = true
				affected = append(affected, id)
			}
		}
		for _, eff := range affectedMembers {
			addAffected(eff.ChannelID)
			if eff.EndpointChanged {
				h.NotifyMemberEndpointChanged(eff.ChannelID, eff.MemberID)
			}
		}
		for _, channelID := range affected {
			topicID := ""
			if channelID == ch.ID {
				topicID = top.ID
			}
			h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: channelID, TopicID: topicID})
		}
		return jsonResult(map[string]any{"profile": profileSnapshot(updated)})

	default:
		return zero, fmt.Errorf("unsupported member_manage action %q", action)
	}
}

const maxTopicsPerTurn = 5

func topicSnapshot(top Topic) map[string]any {
	return map[string]any{
		"id":          top.ID,
		"channel_id":  top.ChannelID,
		"title":       top.Title,
		"kind":        string(top.Kind),
		"status":      string(top.Status),
		"is_main":     top.IsMain,
		"description": top.Description,
		"done_means":  top.DoneMeans,
		"created_at":  top.CreatedAt,
		"updated_at":  top.UpdatedAt,
	}
}

func (h *Hub) resolveTopicTargets(ch Channel, caller Member, targetTopicID, sourceTopicID, rawTarget string, rawTargets *[]string) ([]Member, error) {
	ch = h.withSkills(ch)
	raws := []string{}
	if v := strings.TrimSpace(rawTarget); v != "" {
		raws = append(raws, v)
	}
	if rawTargets != nil {
		for _, v := range *rawTargets {
			if s := strings.TrimSpace(v); s != "" {
				raws = append(raws, s)
			}
		}
	}
	targets := []Member{}
	seen := map[string]bool{}
	for _, raw := range raws {
		var found Member
		if strings.HasPrefix(raw, "role:") {
			owner, ok := ch.RouteDuty(RoleKind(strings.TrimSpace(strings.TrimPrefix(raw, "role:"))))
			if !ok {
				return nil, errors.New("no unique eligible owner, use a member handle")
			}
			found = owner
		} else {
			label := strings.TrimPrefix(raw, "@")
			handle := NormalizeHandle(raw)
			matched := false
			for _, p := range ch.Members {
				if !p.Enabled {
					continue
				}
				if p.ID == raw || (handle != "" && strings.EqualFold(p.Handle, handle)) || (label != "" && strings.EqualFold(p.Label(), label)) {
					if found.ID != "" && found.ID != p.ID {
						return nil, errors.New("ambiguous target; use handle")
					}
					found = p
					matched = true
				}
			}
			if !matched {
				return nil, errors.New("unknown or unavailable member")
			}
		}
		if found.ID == caller.ID && (targetTopicID == sourceTopicID || ch.IsCoordinator(caller)) {
			return nil, errors.New("cannot assign to yourself in the same topic")
		}
		if ch.IsCoordinator(found) {
			return nil, errors.New("lead coordinates only; assign the topic to a specialist")
		}
		if seen[found.ID] {
			continue
		}
		seen[found.ID] = true
		targets = append(targets, found)
	}
	if len(targets) == 0 {
		return nil, errors.New("no targets specified")
	}
	return targets, nil
}

func (h *Hub) validateTopicDispatch(ch Channel, sourceTop, targetTop Topic, t channelmcp.Ticket) (parentHop int, callerCron *cronRun, err error) {
	if targetTop.Status == TopicResolved {
		return 0, nil, errors.New("target topic is resolved")
	}
	if h.IsTopicPaused(targetTop.ID) {
		return 0, nil, errors.New("target topic relay is paused")
	}
	srcW, err := h.store.Workspace(sourceTop.ID)
	if err != nil {
		return 0, nil, err
	}
	parent := srcW.Turn(t.Turn)
	parentHop = parent.Hop
	dstW, err := h.store.Workspace(targetTop.ID)
	if err != nil {
		return 0, nil, err
	}
	mode := ch.RelayMode(dstW.Mode)
	if mode == "direct" {
		return 0, nil, errors.New("relay disabled")
	}
	nextHop := parentHop + 1
	if nextHop > ch.EffectiveMaxAutoHops() || (mode == "once" && nextHop > 1) {
		return 0, nil, errors.New("relay hop limit reached")
	}
	h.mu.Lock()
	live := h.live[t.ID]
	if live == nil || t.Turn <= 0 || live.activeMsgID != t.Turn {
		h.mu.Unlock()
		return 0, nil, errors.New("expired or inactive turn")
	}
	callerCron = live.cronRun
	h.mu.Unlock()
	return parentHop, callerCron, nil
}

func (h *Hub) dispatchTopicAssignments(ch Channel, sourceTop, targetTop Topic, caller Member, targets []Member, taskText string, parentHop int, callerCron *cronRun, immediate bool, turnCaller *protocol.CallerContext) ([]map[string]any, error) {
	assignments := []map[string]any{}
	for _, target := range targets {
		r := WorkTurn{Hop: parentHop, Action: "member_assign"}
		r.addRequest(target, taskText)
		body := target.Label() + " · " + taskText
		post, err := h.store.postShared(targetTop.ID, caller, r, body, nil, nil)
		if err != nil {
			return nil, err
		}
		post.cronRun = callerCron
		woke := immediate && target.ID != caller.ID
		if woke {
			h.triggerMemberWith(withCaller(context.Background(), turnCaller), ch.ID, targetTop.ID, target.ID, parentHop+1, &post, false)
		} else {
			h.enqueueDeferredDispatchForTopic(ch.ID, sourceTop.ID, targetTop.ID, caller.ID, target.ID, post)
		}
		assignments = append(assignments, map[string]any{
			"id":                    post.ID,
			"target_id":             target.ID,
			"handle":                target.Handle,
			"name":                  target.Label(),
			"queued_until_turn_end": !woke,
		})
	}
	h.notify(ch.ID, targetTop.ID)
	return assignments, nil
}

func (h *Hub) handleTopicManage(ch Channel, top Topic, caller Member, t channelmcp.Ticket, a channelmcp.Args) (channelmcp.Result, error) {
	var zero channelmcp.Result
	action := strings.TrimSpace(a.Action)
	switch action {
	case "list":
		list, err := h.store.ListTopics(ch.ID)
		if err != nil {
			return zero, err
		}
		limit := a.Limit
		if limit <= 0 {
			limit = 20
		}
		if limit > 50 {
			limit = 50
		}
		status := strings.TrimSpace(a.Status)
		needle := strings.ToLower(strings.TrimSpace(a.Text))
		out := []map[string]any{}
		for _, tp := range list {
			if status != "" && string(tp.Status) != status {
				continue
			}
			if needle != "" &&
				!strings.Contains(strings.ToLower(tp.Title), needle) &&
				!strings.Contains(strings.ToLower(tp.Description), needle) {
				continue
			}
			out = append(out, topicSnapshot(tp))
			if len(out) >= limit {
				break
			}
		}
		return jsonResult(map[string]any{"topics": out})

	case "create":
		h.mu.Lock()
		live := h.live[t.ID]
		if live == nil {
			h.mu.Unlock()
			return zero, errors.New("expired or inactive turn")
		}
		if live.createdTopics >= maxTopicsPerTurn {
			h.mu.Unlock()
			return zero, errors.New("too many topics created in this turn")
		}
		h.mu.Unlock()

		hasTargets := strings.TrimSpace(a.Target) != "" || (a.Targets != nil && len(*a.Targets) > 0)
		taskText := strings.TrimSpace(a.Text)
		var targets []Member
		parentHop := 0
		var callerCron *cronRun
		if hasTargets {
			if taskText == "" {
				return zero, errors.New("text required when assigning targets")
			}
			placeholderID := "__new_topic__"
			if placeholderID == top.ID {
				placeholderID = "__new_topic_pending__"
			}
			resolved, err := h.resolveTopicTargets(ch, caller, placeholderID, top.ID, a.Target, a.Targets)
			if err != nil {
				return zero, err
			}
			targets = resolved
			parentHop, callerCron, err = h.validateTopicDispatch(ch, top, Topic{ID: placeholderID, ChannelID: ch.ID, Status: TopicOpen}, t)
			if err != nil {
				return zero, err
			}
		}
		var description, doneMeans string
		if a.Description != nil {
			description = strings.TrimSpace(*a.Description)
		}
		if a.DoneMeans != nil {
			doneMeans = strings.TrimSpace(*a.DoneMeans)
		}
		created, err := h.store.CreateTopic(Topic{
			ChannelID:   ch.ID,
			Title:       strings.TrimSpace(a.Title),
			Kind:        NormalizeTopicKind(TopicKind(strings.TrimSpace(a.Kind))),
			Status:      TopicOpen,
			Description: description,
			DoneMeans:   doneMeans,
		})
		if err != nil {
			return zero, err
		}
		h.mu.Lock()
		if live := h.live[t.ID]; live != nil {
			live.createdTopics++
		}
		h.mu.Unlock()

		assignments := []map[string]any{}
		if hasTargets {
			assignments, err = h.dispatchTopicAssignments(ch, top, created, caller, targets, taskText, parentHop, callerCron, a.Immediate, h.activeTurnCaller(t))
			if err != nil {
				return zero, err
			}
		}
		h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: ch.ID, TopicID: created.ID})
		h.notify(ch.ID, created.ID)
		note := fmt.Sprintf("已创建「%s」话题「%s」", strings.ToUpper(string(created.Kind)), created.Title)
		if len(targets) > 0 {
			handles := make([]string, 0, len(targets))
			for _, m := range targets {
				handles = append(handles, "@"+m.Handle)
			}
			note += "，已分配给 " + strings.Join(handles, "、")
		}
		h.PostSystemNote(ch.ID, top.ID, note)
		return jsonResult(map[string]any{"topic": topicSnapshot(created), "assignments": assignments})

	case "assign":
		targetTop, err := h.store.GetTopic(strings.TrimSpace(a.TopicID))
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, ErrNotFound
			}
			return zero, err
		}
		if targetTop.ChannelID != ch.ID {
			return zero, ErrNotFound
		}
		targets, err := h.resolveTopicTargets(ch, caller, targetTop.ID, top.ID, a.Target, a.Targets)
		if err != nil {
			return zero, err
		}
		parentHop, callerCron, err := h.validateTopicDispatch(ch, top, targetTop, t)
		if err != nil {
			return zero, err
		}
		assignments, err := h.dispatchTopicAssignments(ch, top, targetTop, caller, targets, strings.TrimSpace(a.Text), parentHop, callerCron, a.Immediate, h.activeTurnCaller(t))
		if err != nil {
			return zero, err
		}
		return jsonResult(map[string]any{"topic_id": targetTop.ID, "assignments": assignments})

	case "update":
		targetTop, err := h.store.GetTopic(strings.TrimSpace(a.TopicID))
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return zero, ErrNotFound
			}
			return zero, err
		}
		if targetTop.ChannelID != ch.ID {
			return zero, ErrNotFound
		}
		if v := strings.TrimSpace(a.Title); v != "" {
			targetTop.Title = v
		}
		if v := strings.TrimSpace(a.Kind); v != "" {
			targetTop.Kind = NormalizeTopicKind(TopicKind(v))
		}
		if a.Description != nil {
			targetTop.Description = strings.TrimSpace(*a.Description)
		}
		if a.DoneMeans != nil {
			targetTop.DoneMeans = strings.TrimSpace(*a.DoneMeans)
		}
		if v := strings.TrimSpace(a.Status); v != "" {
			targetTop.Status = TopicStatus(v)
		}
		if targetTop.IsMain && targetTop.Status == TopicResolved {
			return zero, errors.New("cannot resolve the main channel feed topic")
		}
		var autoTitle []bool
		if strings.TrimSpace(a.Title) != "" || strings.TrimSpace(a.Kind) != "" {
			autoTitle = []bool{false}
		}
		updated, err := h.store.UpdateTopic(targetTop, autoTitle...)
		if err != nil {
			return zero, err
		}
		h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: ch.ID, TopicID: updated.ID})
		return jsonResult(map[string]any{"topic": topicSnapshot(updated)})

	default:
		return zero, fmt.Errorf("unsupported topic_manage action %q", action)
	}
}

func (h *Hub) handleCronManage(ch Channel, _ Topic, a channelmcp.Args) (channelmcp.Result, error) {
	var zero channelmcp.Result
	mgr := h.getCronManager()
	if mgr == nil {
		return zero, errors.New("scheduled tasks (cron) manager is unavailable")
	}
	findScoped := func(jobID string) (cron.Job, error) {
		for _, j := range mgr.ListJobs() {
			if j.ID == jobID && j.ChannelID == ch.ID {
				return j, nil
			}
		}
		return cron.Job{}, ErrNotFound
	}
	switch a.Action {
	case "list":
		out := []cron.Job{}
		for _, j := range mgr.ListJobs() {
			if j.ChannelID == ch.ID {
				out = append(out, j)
			}
		}
		return jsonResult(map[string]any{"jobs": out})
	case "create":
		enabled := true
		if a.Enabled != nil {
			enabled = *a.Enabled
		}
		mode := strings.TrimSpace(a.Mode)
		if mode == "" {
			if ch.IsDM() {
				mode = cron.ModeMain
			} else {
				mode = cron.ModeIsolated
			}
		}
		saved, err := mgr.SaveJob(cron.Job{
			Name:          strings.TrimSpace(a.Name),
			Enabled:       enabled,
			Schedule:      strings.TrimSpace(a.Schedule),
			Timezone:      strings.TrimSpace(a.Timezone),
			ChannelID:     ch.ID,
			Mode:          mode,
			Prompt:        strings.TrimSpace(a.Text),
			OverlapPolicy: strings.TrimSpace(a.Overlap),
		})
		if err != nil {
			return zero, err
		}
		return jsonResult(map[string]any{"job": saved})
	case "update":
		j, err := findScoped(a.JobID)
		if err != nil {
			return zero, err
		}
		if v := strings.TrimSpace(a.Name); v != "" {
			j.Name = v
		}
		if v := strings.TrimSpace(a.Schedule); v != "" {
			j.Schedule = v
		}
		if v := strings.TrimSpace(a.Timezone); v != "" {
			j.Timezone = v
		}
		if v := strings.TrimSpace(a.Text); v != "" {
			j.Prompt = v
		}
		if v := strings.TrimSpace(a.Mode); v != "" {
			j.Mode = v
		}
		if v := strings.TrimSpace(a.Overlap); v != "" {
			j.OverlapPolicy = v
		}
		if a.Enabled != nil {
			j.Enabled = *a.Enabled
		}
		saved, err := mgr.SaveJob(j)
		if err != nil {
			return zero, err
		}
		return jsonResult(map[string]any{"job": saved})
	case "toggle":
		if _, err := findScoped(a.JobID); err != nil {
			return zero, err
		}
		job, err := mgr.ToggleJob(a.JobID, *a.Enabled)
		if err != nil {
			return zero, err
		}
		return jsonResult(map[string]any{"job": job})
	case "delete":
		if _, err := findScoped(a.JobID); err != nil {
			return zero, err
		}
		if err := mgr.DeleteJob(a.JobID); err != nil {
			return zero, err
		}
		return jsonResult(map[string]any{"id": a.JobID, "deleted": true})
	case "run_now":
		if _, err := findScoped(a.JobID); err != nil {
			return zero, err
		}
		rec, err := mgr.RunNow(context.Background(), a.JobID)
		if err != nil {
			return zero, err
		}
		return jsonResult(map[string]any{"run": rec})
	case "runs":
		limit := a.Limit
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		if strings.TrimSpace(a.JobID) != "" {
			if _, err := findScoped(a.JobID); err != nil {
				return zero, err
			}
			runs := mgr.ListRuns(a.JobID, limit)
			if runs == nil {
				runs = []cron.RunRecord{}
			}
			return jsonResult(map[string]any{"runs": runs})
		}
		all := mgr.ListRuns("", max(limit, 50))
		out := []cron.RunRecord{}
		for _, r := range all {
			if r.ChannelID == ch.ID {
				out = append(out, r)
				if len(out) >= limit {
					break
				}
			}
		}
		return jsonResult(map[string]any{"runs": out})
	default:
		return zero, fmt.Errorf("unsupported cron_manage action %q", a.Action)
	}
}

func (h *Hub) postTool(ch Channel, top Topic, m Member, t channelmcp.Ticket, c channelmcp.Call, preflight, deferTurnEnd bool) (result channelmcp.Result, resultErr error) {
	var zero channelmcp.Result
	h.finishMu.Lock()
	var target Member
	var msg Message
	var turnCaller *protocol.CallerContext
	defer func() {
		if msg.ID > 0 && target.ID != "" && deferTurnEnd {
			h.enqueueDeferredDispatch(ch.ID, top.ID, m.ID, target.ID, msg)
		}
		h.finishMu.Unlock()
		if msg.ID > 0 {
			if target.ID != "" && !deferTurnEnd {
				receipt := map[string]any{"id": msg.ID, "published": true}
				if err := h.triggerMemberWithMessage(withCaller(context.Background(), turnCaller), ch.ID, top.ID, target.ID, msg.Hop+1, &msg, false, 0); err != nil {
					receipt["delivery"] = "failed"
					receipt["reason"] = err.Error()
				} else {
					receipt["delivery"] = h.dispatchState(SessionKey(ch.ID, top.ID, target.ID), msg.ID)
				}
				result, resultErr = jsonResult(receipt)
			}
			h.notify(ch.ID, top.ID)
		}
	}()
	h.mu.Lock()
	live := h.live[t.ID]
	if live != nil && t.Turn > 0 && live.activeMsgID == t.Turn && !live.finishing && (t.Attempt == "" || live.attempt == t.Attempt) {
		msg.cronRun = live.cronRun
		turnCaller = cloneCaller(live.caller)
	} else {
		h.mu.Unlock()
		return zero, errors.New("expired or inactive turn")
	}
	h.mu.Unlock()
	w, err := h.store.Workspace(top.ID)
	if err != nil {
		return zero, err
	}
	parent := w.Turn(t.Turn)
	if parent.Member != m.ID || parent.Status != MessageStreaming {
		return zero, ErrNotFound
	}
	r := WorkTurn{PublicationTurn: t.Turn, Group: parent.Group, Root: parent.Root, Hop: parent.Hop, ReadOnly: parent.ReadOnly, Trigger: parent.Trigger, Action: c.Name, Reference: c.Args.ID}
	a := c.Args
	text := strings.TrimSpace(a.Text)
	var file *Artifact
	if strings.HasPrefix(a.Target, "role:") {
		owner, ok := h.withSkills(ch).RouteDuty(RoleKind(strings.TrimPrefix(a.Target, "role:")))
		if !ok || owner.ID == m.ID {
			return zero, errors.New("no unique eligible owner, use a member handle")
		}
		target = owner
	} else if a.Target != "" {
		for _, p := range ch.Members {
			if p.Enabled && p.ID != m.ID && (strings.EqualFold(p.Handle, NormalizeHandle(a.Target)) || strings.EqualFold(p.Label(), strings.TrimPrefix(a.Target, "@"))) {
				if target.ID != "" {
					return zero, errors.New("ambiguous target; use handle")
				}
				target = p
			}
		}
		if target.ID == "" {
			return zero, errors.New("unknown or unavailable member")
		}
	}
	switch c.Name {
	case "artifact_publish", "change_publish":
		if (m.Kind == MemberJudge || ch.IsCoordinator(m)) || c.Name == "change_publish" && (parent.ReadOnly || !m.Executes()) {
			return zero, errors.New("publication outside task scope")
		}
		if preflight {
			return channelmcp.Result{Text: "allowed"}, nil
		}
		f, err := artifactFor(m, c)
		if err != nil {
			return zero, err
		}
		file = &f
	case "channel_reply":
		var source string
		if err = h.store.db.QueryRow("SELECT m.source FROM channel_publications p JOIN channel_messages m ON m.id=p.message WHERE p.topic=? AND p.message=? AND m.status='done'"+ch.Collaboration.historyFilter(), top.ID, a.ID).Scan(&source); err != nil {
			return zero, ErrNotFound
		}
		if source == "feishu" && a.ID == parent.Trigger {
			return jsonResult(map[string]any{"published": false, "instruction": "此请求的最终答复会自动同步。请直接输出最终答复，不要再次调用此工具。"})
		}
		r.Trigger = a.ID
	case "member_notify":
		text = target.Label() + " · " + text
		target = Member{}
	case "verify_request", "member_ask", "member_assign":
		if c.Name == "member_assign" && ch.IsCoordinator(target) {
			return zero, errors.New("lead coordinates only; assign execution to a specialist, use ask for coordination")
		}
		r.DispatchMode = a.Mode
		if r.DispatchMode == "assign_review" && (ch.RelayMode(w.Mode) == "once" || r.Hop+2 > ch.EffectiveMaxAutoHops()) {
			return zero, errors.New("relay policy does not allow a return turn for review")
		}
		if h.IsTopicPaused(top.ID) || (ch.Collaboration.DecisionPauseEnabled() && w.stopped(parent.Root)) {
			return zero, errors.New("relay paused")
		}
		if c.Name == "verify_request" {
			if !ch.SupportsDuty(target, RoleBuild) || parent.ReadOnly {
				return zero, errors.New("verification outside task scope")
			}
			f, _, err := h.store.Artifact(top.ID, a.ID, a.Version)
			if err != nil || f.Kind != "patch" {
				return zero, errors.New("patch version not found")
			}
			r.PatchID, r.PatchVersion = f.ID, f.Version
			text = fmt.Sprintf("验收补丁 E%d v%d SHA256 %s。%s", f.ID, f.Version, f.Digest, text)
		}
		r.addRequest(target, text)
		if len(w.allowRequests(ch, &r)) == 0 {
			return zero, fmt.Errorf("relay skipped: %s%s", r.Skipped, r.Stop)
		}
		text = target.Label() + " · " + text
	case "task_update", "task_complete", "verify_report":
		assignment := w.Turn(a.ID)
		if len(assignment.Requests) != 1 || w.assignmentOwner(assignment) != m.ID || assignment.Root != parent.Root {
			return zero, errors.New("not your assignment: use the dispatch message ID assigned to you; answer direct user requests in final text")
		}
		if assignment.PatchID != 0 && c.Name == "task_complete" {
			return zero, errors.New("verification requires pass, fail or blocked")
		}
		r.Trigger = a.ID
		if c.Name == "verify_report" {
			if assignment.PatchID == 0 || !m.Executes() || ch.IsCoordinator(m) || !(a.Status == "pass" || a.Status == "fail" || a.Status == "blocked") {
				return zero, errors.New("expected a verification assignment and pass/fail/blocked")
			}
			r.Verdict = a.Status
			if a.Status == "blocked" && ch.Collaboration.DecisionPauseEnabled() {
				r.Stop = "阻塞"
			}
			r.PatchID, r.PatchVersion = assignment.PatchID, assignment.PatchVersion
			text = fmt.Sprintf("E%d v%d · %s · %s", r.PatchID, r.PatchVersion, a.Status, text)
		}
	case "task_request_decision", "task_block":
		if a.ID > 0 {
			assignment := w.Turn(a.ID)
			if w.assignmentOwner(assignment) != m.ID || assignment.Root != parent.Root {
				return zero, errors.New("not your assignment")
			}
			r.Trigger = a.ID
		}
		if ch.Collaboration.DecisionPauseEnabled() {
			r.Stop = noteKinds[c.Name]
		}
	default:
		return zero, ErrNotFound
	}
	kind := noteKinds[c.Name]
	if r.Verdict == "blocked" {
		kind = "阻塞"
	}
	if kind != "" {
		for _, n := range w.Notes {
			if ch.Collaboration.DuplicateDetectEnabled() && n.Kind == kind && n.Text == text && c.Name != "verify_report" && w.Turn(n.Source).Root == r.Root {
				return jsonResult(map[string]any{"id": n.Source, "duplicate": true})
			}
		}
		r.Notes = []Note{{Kind: kind, Text: text}}
		text = kind + " · " + text
	}
	post, err := h.store.postShared(top.ID, m, r, text, file, c.Data)
	if err != nil {
		return zero, err
	}
	post.cronRun = msg.cronRun
	msg = post
	if file != nil {
		return jsonResult(file)
	}
	if c.Name == "member_notify" {
		return jsonResult(map[string]any{"id": msg.ID, "published": true, "delivery": "published_only", "wakes_member": false})
	}
	if deferTurnEnd && target.ID != "" {
		return jsonResult(map[string]any{"id": msg.ID, "published": true, "queued_until_turn_end": true, "delivery": "deferred"})
	}
	return jsonResult(map[string]any{"id": msg.ID, "published": true})
}

// SharedTask folds updates by dispatch ID. A reply is distinct from an
// explicit completion or a verification verdict.
type SharedTask struct {
	ID, Root, PatchID           int64
	PatchVersion                int
	Owner, Task, Status, Latest string
}

// assignmentOwner follows system-generated takeover metadata rather than
// pretending that the original assignee reported completion.
func (w Workspace) assignmentOwner(assignment WorkTurn) string {
	if len(assignment.Requests) != 1 {
		return ""
	}
	original := assignment.Requests[0].Member
	owner := original
	var latest int64
	for _, turn := range w.Turns {
		if turn.Trigger == assignment.ID && turn.ReassignedFrom == original && turn.ID > latest {
			latest, owner = turn.ID, turn.Member
		}
	}
	return owner
}

func (w Workspace) Tasks() []SharedTask {
	tasks := []SharedTask{}
	index := map[int64]int{}
	for _, r := range w.Turns {
		if len(r.Requests) == 1 && r.Action != "" {
			index[r.ID] = len(tasks)
			tasks = append(tasks, SharedTask{ID: r.ID, Root: r.Root, PatchID: r.PatchID, PatchVersion: r.PatchVersion, Owner: w.assignmentOwner(r), Task: brief(r.Requests[0].Text, 240), Status: "assigned"})
		}
	}
	for _, r := range w.Turns {
		i, ok := index[r.Trigger]
		if !ok || r.Member != tasks[i].Owner {
			continue
		}
		p := &tasks[i]
		switch r.Action {
		case "task_update":
			p.Status = "in_progress"
		case "task_complete":
			p.Status = "completed"
		case "task_block":
			p.Status = "blocked"
		case "task_request_decision":
			p.Status = "waiting"
		case "verify_report":
			p.Status = r.Verdict
		case "":
			if p.Status != "assigned" {
				continue
			}
			p.Status = string(r.Status)
			if r.Status == MessageDone {
				p.Status = "answered"
			}
		default:
			continue
		}
		p.Latest = brief(r.Summary, 180)
	}
	return tasks
}

// dispatchState reports a queue snapshot, never a read receipt.
func (h *Hub) dispatchState(key string, id int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.live[key]; m != nil {
		for _, q := range m.queue {
			if q.msg != nil && q.msg.ID == id {
				return "queued"
			}
		}
		if m.activeMsgID != 0 && m.work.Trigger == id {
			return "started"
		}
	}
	return "dispatched"
}
