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
)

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

const globalMessageIDNote = "消息 #ID 为全局递增编号，不同话题共享同一序列；编号不连续属于正常的话题隔离，不代表漏收消息。"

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
	if err := s.db.QueryRow("SELECT c.name, t.title FROM channel_topics t JOIN channels c ON c.id=t.channel_id WHERE t.id=?", topic).Scan(&sc.Channel, &sc.Topic); err != nil {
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
			return "开启"
		}
		return "关闭"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n[消息可见范围] 频道 #%s / 话题「%s」（按话题隔离）。%s\n", sc.Channel, sc.Topic, sc.IDNote)
	if sc.SharedChat {
		if sc.TopicTotal > 0 {
			fmt.Fprintf(&b, "本话题可见历史 %d 条（#%d ~ #%d），本轮展示 %d 条增量；未读剩余 %d 条（需要更早上下文可调用 channel_read 或 channel_search）。\n", sc.TopicTotal, sc.OldestID, sc.NewestID, deltaCount, sc.UnreadRemaining)
		} else {
			fmt.Fprintf(&b, "本话题暂无更早历史消息，本轮展示 %d 条触发消息。\n", deltaCount)
		}
	} else {
		b.WriteString("当前频道已关闭共享聊天历史，仅可见本轮触发消息。\n")
	}
	fmt.Fprintf(&b, "当前共享权限：聊天记录=%s · 共享工作区=%s · 文件与图片=%s", onOff(sc.SharedChat), onOff(sc.SharedWorkspace), onOff(sc.SharedFiles))
	return b.String()
}

func (s *Store) events(topic, member, method string, a channelmcp.Args) (channelmcp.Result, error) {
	limit := a.Limit
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	after := a.After
	if method == "channel_get_unread" {
		if err := s.db.QueryRow("SELECT coalesce(max(read_seq),0) FROM channel_topic_member_state WHERE topic_id=? AND member_id=?", topic, member).Scan(&after); err != nil {
			return channelmcp.Result{}, err
		}
	}
	recent := method == "channel_read" && after == 0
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
 WHERE p.topic=? AND m.status='done' AND p.seq>? AND (?=0 OR m.id=?) AND (?=0 OR NOT(m.sender_type='member' AND m.sender_id=?)) `+prefs.historyFilter()+` ORDER BY p.seq `+order+" LIMIT ?", topic, after, a.ID, a.ID, method == "channel_get_unread", member, limit+1)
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
	preflight := c.Name == "check.artifact_publish" || c.Name == "check.change_publish"
	if preflight {
		c.Name = strings.TrimPrefix(c.Name, "check.")
	}
	if err := channelmcp.Validate(c); err != nil {
		return zero, err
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
	if c.Name == "_capabilities" {
		return jsonResult(map[string]bool{
			"shared_chat":      ch.Collaboration.SharedChatEnabled(),
			"shared_workspace": ch.Collaboration.SharedWorkspaceEnabled(),
			"shared_files":     ch.Collaboration.SharedFilesEnabled(),
			"relay":            ch.Collaboration.Mode != "direct",
		})
	}
	// Normalize consolidated 12-tool calls onto existing internal handlers.
	deferTurnEnd := false
	switch c.Name {
	case "channel_messages":
		switch strings.ToLower(strings.TrimSpace(c.Args.Mode)) {
		case "unread":
			c.Name = "channel_get_unread"
		case "sync":
			c.Name = "channel_sync"
		case "get":
			c.Name = "channel_get_message"
		default:
			c.Name = "channel_read"
		}
	case "workspace_get":
		switch strings.ToLower(strings.TrimSpace(c.Args.Section)) {
		case "conclusion":
			c.Name = "workspace_get_conclusion"
		case "tasks":
			c.Name = "task_list"
		}
	case "workspace_note":
		switch strings.ToLower(strings.TrimSpace(c.Args.Kind)) {
		case "fact":
			c.Name = "workspace_add_fact"
		case "hypothesis":
			c.Name = "workspace_add_hypothesis"
		case "invalidate":
			c.Name = "workspace_invalidate"
		case "conclusion":
			c.Name = "workspace_add_evidence"
			c.Args.Text = "结论：" + c.Args.Text
		default:
			c.Name = "workspace_add_evidence"
		}
	case "member_dispatch":
		switch strings.ToLower(strings.TrimSpace(c.Args.Mode)) {
		case "notify":
			c.Name = "member_notify"
		case "assign":
			c.Name = "member_assign"
			deferTurnEnd = !c.Args.Immediate
		default:
			c.Name = "member_ask"
			deferTurnEnd = !c.Args.Immediate
		}
	case "task_report":
		switch strings.ToLower(strings.TrimSpace(c.Args.Status)) {
		case "complete":
			c.Name = "task_complete"
		case "block":
			c.Name = "task_block"
		case "decision":
			c.Name = "task_request_decision"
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
	case "verify":
		if strings.EqualFold(strings.TrimSpace(c.Args.Action), "report") {
			c.Name = "verify_report"
		} else {
			c.Name = "verify_request"
		}
	}
	if err := ch.Collaboration.allowTool(c.Name); err != nil {
		return zero, err
	}
	a := c.Args
	switch c.Name {
	case "channel_read", "channel_sync", "channel_get_unread", "channel_get_message":
		return s.events(topic, mid, c.Name, a)
	case "channel_search":
		if strings.EqualFold(strings.TrimSpace(a.Scope), "channel") {
			var parts []string
			if items, err := s.SearchChannelKnowledge(ch.ID, a.Text, 20); err == nil {
				for _, it := range items {
					parts = append(parts, fmt.Sprintf("[知识·%s] %s: %s", it.Kind.Label(), it.Title, it.Content))
				}
			}
			q := strings.ToLower(strings.TrimSpace(a.Text))
			rows, err := s.db.Query(
				`SELECT t.title, m.id, m.work_json FROM channel_messages m
				 JOIN channel_topics t ON t.id = m.topic_id
				 WHERE m.channel_id=? AND m.status='done' AND m.work_json<>''
				 ORDER BY m.id DESC LIMIT 200`, ch.ID,
			)
			if err == nil {
				for rows.Next() {
					var title, raw string
					var id int64
					if rows.Scan(&title, &id, &raw) != nil {
						continue
					}
					var wt WorkTurn
					if json.Unmarshal([]byte(raw), &wt) != nil {
						continue
					}
					for _, n := range wt.Notes {
						if n.Kind != "结论" {
							continue
						}
						if q == "" || strings.Contains(strings.ToLower(title+" "+n.Text), q) {
							parts = append(parts, fmt.Sprintf("[话题:%s #%d 结论] %s", title, id, n.Text))
						}
					}
				}
				rows.Close()
			}
			return channelmcp.Result{Text: strings.Join(parts, "\n")}, nil
		}
		text, err := s.searchShared(topic, a.Text, ch.Collaboration)
		return channelmcp.Result{Text: text}, err
	case "image_read":
		var raw string
		if err = s.db.QueryRow("SELECT images_json FROM channel_messages WHERE topic_id=? AND id=? AND status='done'", topic, a.ID).Scan(&raw); err != nil {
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
		file, data, err := s.Artifact(topic, a.ID, a.Version)
		if err != nil {
			return zero, err
		}
		if c.Name == "artifact_download" {
			if m.Kind == MemberJudge || h.MemberStatus(cid, topic, mid).ActiveMsgID != t.Turn || t.Turn == 0 {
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
			return zero, errors.New("use artifact_download for files above 1 MiB")
		}
		if utf8.Valid(data) && !strings.Contains(string(data), "\x00") {
			return channelmcp.Result{Text: string(data)}, nil
		}
		return channelmcp.Result{Data: data, Mime: file.Mime}, nil
	case "member_skills":
		ch = h.withSkills(ch)
		p, ok := ch.MemberByHandle(a.Target)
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
	case "member_list", "member_status":
		ch = h.withSkills(ch)
		var people []map[string]any
		for _, p := range ch.Members {
			if !p.Enabled {
				continue
			}
			state := h.MemberStatus(cid, topic, p.ID)
			people = append(people, map[string]any{"id": p.ID, "name": p.Label(), "handle": p.Handle, "role": p.Role, "skill_count": len(p.RecommendedSkills()), "skill_mode": p.EffectiveSkillMode(), "state": state.State, "queued": state.Queued, "unavailable_until": state.UnavailableUntil})
		}
		return jsonResult(people)
	case "workspace_get", "workspace_get_conclusion", "task_list":
		w, err := s.Workspace(topic)
		if err != nil {
			return zero, err
		}
		w = w.shared(ch.Collaboration)
		w.Mode = ch.RelayMode(w.Mode)
		if c.Name == "task_list" {
			return jsonResult(w.Tasks())
		}
		if c.Name == "workspace_get_conclusion" {
			return jsonResult(map[string]any{"digest": w.Digest(), "notes": w.Notes})
		}
		var files []Artifact
		if ch.Collaboration.SharedFilesEnabled() {
			files, err = s.Artifacts(topic, false)
			if err != nil {
				return zero, err
			}
		}
		var readSeq int64
		_ = s.db.QueryRow("SELECT coalesce(max(read_seq),0) FROM channel_topic_member_state WHERE topic_id=? AND member_id=?", topic, mid).Scan(&readSeq)
		scope, err := s.messageScope(topic, mid, ch.Collaboration, readSeq, 0)
		if err != nil {
			return zero, err
		}
		return jsonResult(map[string]any{"workspace": w, "collaboration": ch.Collaboration, "scope": scope, "tasks": w.Tasks(), "digest": w.Digest(), "files": files, "my_turn": w.Turn(t.Turn)})
	}
	if top.Status == TopicResolved {
		return zero, errors.New("topic resolved")
	}
	return h.postTool(ch, top, m, t, c, preflight, deferTurnEnd)
}

var noteKinds = map[string]string{"workspace_add_fact": "事实", "workspace_add_hypothesis": "假设", "workspace_invalidate": "排除", "workspace_add_evidence": "证据", "task_request_decision": "待决", "task_block": "阻塞", "verify_report": "证据"}

func (h *Hub) postTool(ch Channel, top Topic, m Member, t channelmcp.Ticket, c channelmcp.Call, preflight, deferTurnEnd bool) (channelmcp.Result, error) {
	var zero channelmcp.Result
	h.finishMu.Lock()
	var target Member
	var msg Message
	defer func() {
		h.finishMu.Unlock()
		if msg.ID > 0 {
			if target.ID != "" {
				if deferTurnEnd {
					h.enqueueDeferredDispatch(ch.ID, top.ID, m.ID, target.ID, msg)
				} else {
					h.triggerMemberWith(context.Background(), ch.ID, top.ID, target.ID, msg.Hop+1, &msg, false)
				}
			}
			h.notify(ch.ID, top.ID)
		}
	}()
	if t.Turn <= 0 || h.MemberStatus(ch.ID, top.ID, m.ID).ActiveMsgID != t.Turn {
		return zero, errors.New("expired or inactive turn")
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil {
		return zero, err
	}
	parent := w.Turn(t.Turn)
	if parent.Member != m.ID || parent.Status != MessageStreaming {
		return zero, ErrNotFound
	}
	r := WorkTurn{Group: parent.Group, Root: parent.Root, Hop: parent.Hop, ReadOnly: parent.ReadOnly, Trigger: parent.Trigger, Action: c.Name, Reference: c.Args.ID}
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
		if m.Kind == MemberJudge || c.Name == "change_publish" && (parent.ReadOnly || !m.Executes()) {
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
		if err = h.store.db.QueryRow("SELECT m.source FROM channel_publications p JOIN channel_messages m ON m.id=p.message WHERE p.topic=? AND p.message=?", top.ID, a.ID).Scan(&source); err != nil {
			return zero, ErrNotFound
		}
		if source == "feishu" && a.ID == parent.Trigger {
			return jsonResult(map[string]any{"published": false, "instruction": "此请求的最终答复会自动同步。请直接输出最终答复，不要再次调用此工具。"})
		}
		r.Trigger = a.ID
	case "member_notify":
		text = target.Label() + " · " + text
		target = Member{}
	case "verify_request", "member_ask", "member_assign", "task_create":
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
		r.Trigger = a.ID
		if c.Name == "verify_report" {
			if assignment.PatchID == 0 || !m.Executes() || !(a.Status == "pass" || a.Status == "fail" || a.Status == "blocked") {
				return zero, errors.New("expected a verification assignment and pass/fail/blocked")
			}
			r.Verdict = a.Status
			if a.Status == "blocked" && ch.Collaboration.DecisionPauseEnabled() {
				r.Stop = "阻塞"
			}
			r.PatchID, r.PatchVersion = assignment.PatchID, assignment.PatchVersion
			text = fmt.Sprintf("E%d v%d · %s · %s", r.PatchID, r.PatchVersion, a.Status, text)
		}
	case "workspace_invalidate":
		found := false
		for _, n := range w.Notes {
			if n.Source == a.ID && (n.Kind == "假设" || n.Kind == "事实") {
				found = true
			}
		}
		if !found {
			return zero, ErrNotFound
		}
		text = fmt.Sprintf("#%d %s", a.ID, text)
	case "task_request_decision", "task_block":
		if ch.Collaboration.DecisionPauseEnabled() {
			r.Stop = noteKinds[c.Name]
		}
	case "workspace_add_fact", "workspace_add_hypothesis", "workspace_add_evidence":
	default:
		return zero, ErrNotFound
	}
	if kind := noteKinds[c.Name]; kind != "" && ch.Collaboration.SharedWorkspaceEnabled() {
		for _, n := range w.Notes {
			if ch.Collaboration.DuplicateDetectEnabled() && n.Kind == kind && n.Text == text && c.Name != "verify_report" {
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
	msg = post
	if file != nil {
		return jsonResult(file)
	}
	if deferTurnEnd && target.ID != "" {
		return jsonResult(map[string]any{"id": msg.ID, "published": true, "queued_until_turn_end": true})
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
			tasks = append(tasks, SharedTask{ID: r.ID, Root: r.Root, PatchID: r.PatchID, PatchVersion: r.PatchVersion, Owner: w.assignmentOwner(r), Task: r.Requests[0].Text, Status: "assigned"})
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
		p.Latest = r.Summary
	}
	return tasks
}
