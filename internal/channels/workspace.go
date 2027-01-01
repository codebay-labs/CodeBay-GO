package channels

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// Publication order differs from placeholder order when two members work in parallel.
func initWorkspace(db *sql.DB) error {
	if err := migrateColumns(db, "channel_topic_member_state", map[string]string{"read_seq": "INTEGER NOT NULL DEFAULT 0"}); err != nil {
		return err
	}
	if err := migrateColumns(db, "channel_messages", map[string]string{"work_json": "TEXT NOT NULL DEFAULT ''"}); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Remove the legacy uniqueness by filename: two nodes may independently
	// publish different bodies with the same filename and version during a
	// network partition. The globally unique artifact ID identifies a branch.
	var legacyArtifact int
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='channel_artifacts' AND instr(sql, 'UNIQUE(topic,member,name,kind,version)')>0`).Scan(&legacyArtifact); err != nil {
		return err
	}
	if legacyArtifact > 0 {
		if _, err := tx.Exec(`ALTER TABLE channel_artifacts RENAME TO channel_artifacts_legacy;` + artifactSchema + `
 INSERT INTO channel_artifacts(topic,message,artifact,version,member,author,name,kind,digest,mime,description,body)
 SELECT topic,message,artifact,version,member,author,name,kind,digest,mime,description,body FROM channel_artifacts_legacy;
 DROP TABLE channel_artifacts_legacy;`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(artifactSchema + deliverableSchema + `
 CREATE TABLE IF NOT EXISTS channel_publications(
 seq INTEGER PRIMARY KEY AUTOINCREMENT, topic TEXT NOT NULL,
 message INTEGER NOT NULL UNIQUE REFERENCES channel_messages(id) ON DELETE CASCADE);
 CREATE INDEX IF NOT EXISTS channel_pub_topic ON channel_publications(topic,seq);
 CREATE TRIGGER IF NOT EXISTS publish_new AFTER INSERT ON channel_messages WHEN NEW.status='done'
 BEGIN INSERT INTO channel_publications(topic,message) VALUES(NEW.topic_id,NEW.id); END;
 CREATE TRIGGER IF NOT EXISTS publish_final AFTER UPDATE OF status ON channel_messages WHEN NEW.status='done' AND OLD.status!='done'
 BEGIN INSERT OR REPLACE INTO channel_publications(topic,message) VALUES(NEW.topic_id,NEW.id); END;
 CREATE TABLE IF NOT EXISTS channel_stop(topic TEXT PRIMARY KEY REFERENCES channel_topics(id) ON DELETE CASCADE, mode TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS channel_history_topic ON channel_messages(topic_id,id);
 CREATE TABLE IF NOT EXISTS channel_workspace_version(version INTEGER PRIMARY KEY);
 `)
	if err != nil {
		return err
	}
	// New large artifacts use local-only immutable bodies. Existing historical
	// artifacts retain the original replicated bytes and schema defaults.
	for _, col := range []struct{ name, decl string }{{"source_only", "INTEGER NOT NULL DEFAULT 0"}, {"source_node", "INTEGER NOT NULL DEFAULT 0"}, {"body_size", "INTEGER NOT NULL DEFAULT 0"}} {
		var exists bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('channel_artifacts') WHERE name=?)", col.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err = tx.Exec("ALTER TABLE channel_artifacts ADD COLUMN " + col.name + " " + col.decl); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS channel_artifact_local(message INTEGER PRIMARY KEY REFERENCES channel_artifacts(message) ON DELETE CASCADE,body BLOB NOT NULL)"); err != nil {
		return err
	}
	// Backfill legacy turns only once. Never replay an old cursor across a reset.
	res, err := tx.Exec("INSERT OR IGNORE INTO channel_workspace_version VALUES(1)")
	if err != nil {
		return err
	}
	if changed, _ := res.RowsAffected(); changed > 0 {
		_, err = tx.Exec(`
 INSERT INTO channel_publications(topic,message) SELECT topic_id,id FROM channel_messages m WHERE status='done'
 AND NOT EXISTS (SELECT 1 FROM channel_publications WHERE message=m.id) ORDER BY id;
 UPDATE channel_topic_member_state SET read_seq=coalesce((SELECT max(seq) FROM channel_publications
 WHERE topic=topic_id AND message<=last_seen_msg_id),0) WHERE last_seen_msg_id>0 AND read_seq=0;
 UPDATE channel_messages SET work_json=json_object('Tools',json_array_length(tools_json))
 WHERE sender_type='member' AND work_json='' AND json_valid(tools_json) AND tools_json NOT IN ('[]','null');
 `)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type Note struct {
	Kind, Text string
	Source     int64
}
type Request struct{ Member, Text string }
type WorkTurn struct {
	PublicationTurn      int64            `json:",omitempty"`
	DispatchMode         string           `json:",omitempty"`
	Context              *acp.TurnContext `json:"context,omitempty"`
	HandoffPlan          string           `json:",omitempty"`
	ReassignedFrom       string           `json:",omitempty"` // Original assignee of an automatically reassigned task.
	Failovers            int              `json:",omitempty"`
	Replaces             int64            `json:",omitempty"` // Failed turn being continued by this member.
	Group                string           `json:",omitempty"` // Stable link between a reply and its in-turn publications.
	Verdict              string           `json:",omitempty"`
	Action               string           `json:",omitempty"`
	Reference            int64            `json:",omitempty"`
	PatchID              int64            `json:",omitempty"`
	PatchVersion         int              `json:",omitempty"`
	ID, Root, Trigger    int64
	Hop                  int
	ReadOnly             bool
	Skipped              string
	Author, Member, Task string
	Status               MessageStatus
	Notes                []Note
	Requests             []Request
	Paragraphs           []string `json:",omitempty"`
	RepeatOf             int64    `json:",omitempty"`
	Summary, Stop        string
	Millis               int64
	Tokens               uint64
	Cost                 *acp.Cost
	Tools                int
}
type TopicPrompt struct {
	ID     int64
	Author string
	Text   string
}

type TaskRelation struct {
	RootID    int64
	Initiator string
	Task      string
	Assignees []string
	Verifiers []string
	Verdict   string
	Status    string
	Result    string
	LatestID  int64
	TurnCount int
}

type TopicSummary struct {
	english     bool
	Goal        string
	GoalID      int64
	Progress    []string
	Blockers    []string
	Conclusions []string
	NextSteps   []string
}

type Workspace struct {
	Goal, Latest             string
	GoalID, LatestID         int64
	Mode                     string
	Prompts                  map[int64]TopicPrompt `json:"-"` // Owner-only index, never part of workspace_get.
	Turns                    []WorkTurn
	Notes                    []Note
	Costs                    map[string]float64
	MemberTokens             map[string]uint64
	Tokens                   uint64
	Millis                   int64
	Tools, Reported, Running int
}

func (s *Store) SetStopMode(topic, mode string) error {
	switch mode {
	case "normal", "direct", "once":
	default:
		return fmt.Errorf("unknown relay mode")
	}
	_, err := s.db.Exec("INSERT INTO channel_stop VALUES(?,?) ON CONFLICT(topic) DO UPDATE SET mode=excluded.mode", topic, mode)
	return err
}

// PendingCount is the small dock projection; the full task history is
// loaded only when the user opens the workspace.
func (s *Store) PendingCount(topic string) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT count(*) FROM channel_messages m,
        json_each(nullif(m.work_json,''),'$.Notes') n WHERE m.topic_id=? AND m.status='done'
        AND json_extract(n.value,'$.Kind') IN ('待决','阻塞')`, topic).Scan(&count)
	return count, err
}

// Workspace reads only compact metadata, never tool outputs or image payloads.
func (s *Store) Workspace(topic string) (Workspace, error) {
	var prefs Collaboration
	if err := s.db.QueryRow("SELECT collaboration_json FROM channels c JOIN channel_topics t ON c.id=t.channel_id WHERE t.id=?", topic).Scan(&prefs); err != nil && err != sql.ErrNoRows {
		return Workspace{}, err
	}
	w := Workspace{
		Mode:         "normal",
		Prompts:      map[int64]TopicPrompt{},
		Costs:        map[string]float64{},
		MemberTokens: map[string]uint64{},
	}
	if err := s.db.QueryRow("SELECT mode FROM channel_stop WHERE topic=?", topic).Scan(&w.Mode); err != nil && err != sql.ErrNoRows {
		return w, err
	}
	rows, err := s.db.Query(`SELECT m.id,sender_type,sender_name,sender_id,status,trigger_id,work_json,
 CASE WHEN sender_type IN ('user','external') THEN text ELSE substr(text,1,160) END
 FROM channel_messages m LEFT JOIN channel_publications p ON p.message=m.id WHERE m.topic_id=? AND sender_type!='system'
 ORDER BY coalesce(p.seq,9223372036854775807),m.id`, topic)
	if err != nil {
		return w, err
	}
	defer rows.Close()
	for rows.Next() {
		var r WorkTurn
		var typ SenderType
		var raw, body string
		if err = rows.Scan(&r.ID, &typ, &r.Author, &r.Member, &r.Status, &r.Trigger, &raw, &body); err != nil {
			return w, err
		}
		if typ != SenderMember && raw == "" {
			if w.GoalID == 0 {
				w.GoalID, w.Goal = r.ID, body
			}
			w.Prompts[r.ID] = TopicPrompt{ID: r.ID, Author: r.Author, Text: brief(body, 160)}
			w.LatestID, w.Latest = r.ID, body
			continue
		}
		if raw != "" {
			status := r.Status
			if err = json.Unmarshal([]byte(raw), &r); err != nil {
				return w, err
			}
			r.Status = status
			if strings.HasPrefix(r.Action, "workspace_") {
				continue
			}
		}
		if r.Status == MessageStreaming {
			w.Running++
		}
		if r.Status == MessageDone {
			if r.Summary == "" {
				r.Summary = brief(body, 140)
			}
			for _, n := range r.Notes {
				w.merge(n, prefs.DuplicateDetectEnabled())
			}
		}
		w.Millis += r.Millis
		w.Tools += r.Tools
		w.Tokens += r.Tokens
		if r.Tokens > 0 {
			w.Reported++
			if r.Member != "" {
				w.MemberTokens[r.Member] += r.Tokens
			}
		}
		if r.Cost != nil {
			w.Costs[r.Cost.Currency] += r.Cost.Amount
		}
		w.Turns = append(w.Turns, r)
	}
	return w, rows.Err()
}

func (w *Workspace) merge(n Note, dedup bool) {
	if n.Kind != "待决" && n.Kind != "阻塞" && n.Kind != "已处理" {
		return
	}
	for _, p := range w.Notes {
		if dedup && p.Kind == n.Kind && (p.Text == n.Text || n.Kind == "待决" && sameWork(p.Text, n.Text)) {
			return
		}
	}
	w.Notes = append(w.Notes, n)
}

func (w Workspace) Turn(id int64) WorkTurn {
	for i := len(w.Turns) - 1; i >= 0; i-- {
		if w.Turns[i].ID == id {
			return w.Turns[i]
		}
	}
	return WorkTurn{}
}

func (s *Store) startWork(r WorkTurn) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE channel_messages SET work_json=? WHERE id=? AND status='streaming'", string(raw), r.ID)
	return err
}

// A failed turn cannot acknowledge a publication. Commit the answer, its
// effects and the consumed snapshot together.
func (s *Store) finishWork(msg Message, r WorkTurn, seq, seen int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r.Status = msg.Status
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	mentions, _ := json.Marshal(msg.Mentions)
	tools, _ := json.Marshal(msg.Tools)
	res, err := tx.Exec(`UPDATE channel_messages SET text=?,mentions_json=?,tools_json=?,status=?,work_json=? WHERE id=? AND status='streaming'`, msg.Text, string(mentions), string(tools), msg.Status, string(raw), msg.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	if msg.Status == MessageDone {
		_, err = tx.Exec(`INSERT INTO channel_topic_member_state(topic_id,member_id,read_seq,last_seen_msg_id,updated_at) VALUES(?,?,?,?,?)
 ON CONFLICT(topic_id,member_id) DO UPDATE SET read_seq=MAX(read_seq,excluded.read_seq),last_seen_msg_id=MAX(last_seen_msg_id,excluded.last_seen_msg_id),updated_at=excluded.updated_at`, msg.TopicID, msg.SenderID, seq, seen, time.Now().UnixMilli())
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) unread(topic, member string, trigger, goal int64) ([]Message, int64, error) {
	return s.memberDelta(topic, member, trigger, goal, Collaboration{}, false)
}
func (s *Store) memberDelta(topic, member string, trigger, goal int64, c Collaboration, replay bool) ([]Message, int64, error) {
	var seq int64
	if err := s.db.QueryRow("SELECT coalesce(max(seq),0) FROM channel_publications WHERE topic=?", topic).Scan(&seq); err != nil {
		return nil, 0, err
	}
	// Limit background history before loading payloads. Trigger and root stay
	// intact even for a retry outside the window. Older images are available
	// via image_read, without sending every previous attachment on a cold start.
	// Provider handoff needs both ends of each diagnostic for redaction and
	// excerpting. Other history only needs one rune past the truncation point.
	const recentPublications = 24
	rows, err := s.db.Query(`SELECT m.id,channel_id,topic_id,sender_type,sender_id,sender_name,sender_handle,sender_kind,sender_remote,source,
 CASE WHEN :replay OR m.id IN (:trigger,:root) THEN text
      WHEN :files AND images_json NOT IN ('','[]','null') THEN substr(text,1,:cap) || ' [历史图片，可按消息编号查阅]'
      ELSE substr(text,1,:cap) END,mentions_json,'[]',
 CASE WHEN m.id=:trigger OR (m.id=:root AND :files) THEN images_json ELSE '[]' END,
 status,error,hop,created_at,trigger_id,work_json
 FROM channel_publications p JOIN channel_messages m ON p.message=m.id
 WHERE p.topic=:topic AND p.seq<=:seq AND m.status='done' `+c.historyFilter()+`
 AND (m.id IN (:trigger,:root) OR (NOT (sender_type='member' AND sender_id=:member)
 AND p.seq>coalesce((SELECT seq FROM channel_publications WHERE topic=:topic AND seq<=:seq ORDER BY seq DESC LIMIT 1 OFFSET :recent),0)
 AND (:replay OR p.seq>coalesce((SELECT read_seq FROM channel_topic_member_state WHERE topic_id=:topic AND member_id=:member),0))))
 ORDER BY p.seq`, sql.Named("trigger", trigger), sql.Named("root", goal), sql.Named("files", c.SharedFilesEnabled()),
		sql.Named("topic", topic), sql.Named("seq", seq), sql.Named("member", member), sql.Named("replay", replay),
		sql.Named("cap", historyMessageRunes+1), sql.Named("recent", recentPublications))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	msgs, err := scanMessages(rows)
	return msgs, seq, err
}

// Search is scoped to published text in this topic, including messages
// outside the desktop timeline's display window.
func (s *Store) Search(topic, q string) (string, error) {
	return s.searchShared(topic, q, Collaboration{})
}
func (s *Store) searchShared(topic, q string, c Collaboration) (string, error) {
	if c.DisableSharedChat {
		return "", errChatOff
	}
	rows, err := s.db.Query(`SELECT id,sender_name,text FROM channel_messages WHERE topic_id=? AND status='done' `+c.historyFilter()+` AND
 (('#'||id)=? OR (substr(?,1,1)!='#' AND instr(lower(text),lower(?))>0)) ORDER BY id DESC LIMIT 6`, topic, q, q, q)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id int64
		var name, body string
		if err = rows.Scan(&id, &name, &body); err != nil {
			return "", err
		}
		if !strings.HasPrefix(q, "#") {
			body = brief(body, 650)
		}
		fmt.Fprintf(&b, "#%d %s %s\n", id, name, body)
	}
	if b.Len() == 0 {
		return "", nil
	}
	return b.String(), rows.Err()
}

// CloseNote marks the owner's decision without approving or starting work.
func (s *Store) CloseNote(topic string, n Note) error {
	if n.Kind != "待决" && n.Kind != "阻塞" {
		return ErrNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	if err = tx.QueryRow("SELECT work_json FROM channel_messages WHERE topic_id=? AND id=? AND status='done'", topic, n.Source).Scan(&raw); err != nil {
		return err
	}
	var r WorkTurn
	if err = json.Unmarshal([]byte(raw), &r); err != nil {
		return err
	}
	for i, p := range r.Notes {
		if p == n {
			r.Notes[i].Kind = "已处理"
			data, err := json.Marshal(r)
			if err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE channel_messages SET work_json=? WHERE id=?", string(data), n.Source); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	return ErrNotFound
}

// Digest keeps the latest response per member for the same user request.
func (w Workspace) Digest() []WorkTurn {
	var out []WorkTurn
	seen := map[string]bool{}
	for i := len(w.Turns) - 1; i >= 0; i-- {
		r := w.Turns[i]
		if r.Root != w.LatestID && !(r.Root == 0 && r.ID > w.LatestID) {
			continue
		}
		if r.Action != "" || seen[r.Member] || r.Status != MessageDone || r.RepeatOf != 0 {
			continue
		}
		seen[r.Member] = true
		out = append(out, r)
	}
	return out
}

func appendUniqueStr(dst []string, s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return dst
	}
	for _, x := range dst {
		if x == s {
			return dst
		}
	}
	return append(dst, s)
}

// TaskRelations groups workspace turns by root request to show who initiated,
// who took over, who verified, and the final outcome of each task chain.
func (w Workspace) TaskRelations() []TaskRelation {
	if len(w.Turns) == 0 {
		return nil
	}
	activePending := map[int64]string{}
	for _, n := range w.Notes {
		if n.Kind == "待决" || n.Kind == "阻塞" {
			activePending[n.Source] = n.Kind
		}
	}
	type group struct {
		root  int64
		turns []WorkTurn
	}
	index := map[int64]int{}
	var groups []group
	for _, r := range w.Turns {
		root := r.Root
		if root == 0 {
			if r.Trigger > 0 {
				root = r.Trigger
			} else if w.GoalID > 0 {
				root = w.GoalID
			} else {
				root = r.ID
			}
		}
		pos, ok := index[root]
		if !ok {
			pos = len(groups)
			index[root] = pos
			groups = append(groups, group{root: root})
		}
		groups[pos].turns = append(groups[pos].turns, r)
	}
	out := make([]TaskRelation, 0, len(groups))
	for i := len(groups) - 1; i >= 0; i-- {
		g := groups[i]
		rel := TaskRelation{RootID: g.root}
		if pr, ok := w.Prompts[g.root]; ok {
			rel.Initiator = strings.TrimSpace(pr.Author)
			rel.Task = brief(pr.Text, 84)
		}
		var hasRunning, hasPending, hasBlocked, hasFailure, hasCancelled, hasComplete bool
		type assignment struct {
			id    int64
			owner string
		}
		waiting := map[assignment]bool{}
		progress := map[assignment]bool{}
		verdicts := map[int64]string{}
		var verifyResult, conclusionResult, doneResult, fallbackResult string
		replaced := map[int64]bool{}
		reassigned := map[assignment]bool{}
		for _, r := range g.turns {
			if r.Replaces != 0 {
				replaced[r.Replaces] = true
			}
			if r.ReassignedFrom != "" {
				reassigned[assignment{r.Trigger, r.ReassignedFrom}] = true
			}
		}
		for _, r := range g.turns {
			if r.ID > rel.LatestID {
				rel.LatestID = r.ID
			}
			if rel.Task == "" && strings.TrimSpace(r.Task) != "" {
				rel.Task = brief(r.Task, 84)
			}
			if rel.Initiator == "" && r.Action == "" && strings.TrimSpace(r.Author) != "" {
				rel.Initiator = strings.TrimSpace(r.Author)
			}
			switch activePending[r.ID] {
			case "待决":
				hasPending = true
			case "阻塞":
				hasBlocked = true
			}
			for _, q := range r.Requests {
				if r.Status == MessageDone {
					if key := (assignment{r.ID, q.Member}); !reassigned[key] {
						waiting[key] = true
					}
				}
			}
			key := assignment{r.Trigger, r.Member}
			switch r.Action {
			case "", "channel_reply":
				delete(waiting, key)
			case "task_complete", "verify_report":
				delete(waiting, key)
				delete(progress, key)
			case "task_update":
				delete(waiting, key)
				if !reassigned[key] {
					progress[key] = true
				}
			}
			if r.Status == MessageDone {
				switch r.Action {
				case "task_block":
					if len(r.Notes) == 0 {
						hasBlocked = true
					}
				case "task_request_decision":
					if len(r.Notes) == 0 {
						hasPending = true
					}
				}
				if r.Stop == "完成" {
					hasComplete = true
				}
			}
			if r.Verdict != "" && r.Status == MessageDone {
				verdicts[r.Trigger] = r.Verdict
			}

			isVerify := r.Action == "verify_report" || r.Verdict != ""
			if isVerify {
				rel.Verifiers = appendUniqueStr(rel.Verifiers, r.Author)
				if r.Verdict != "" {
					rel.Verdict = r.Verdict
				}
				if strings.TrimSpace(r.Summary) != "" {
					verifyResult = r.Summary
				}
			} else if r.Action == "" || r.Action == "task_update" || r.Action == "task_complete" {
				rel.Assignees = appendUniqueStr(rel.Assignees, r.Author)
			}
			if r.Action == "" {
				rel.TurnCount++
				hasFailure = hasFailure || r.Status == MessageError && !replaced[r.ID]
				hasCancelled = hasCancelled || r.Status == MessageCancelled
			}
			if r.Action == "task_complete" && r.Status == MessageDone {
				hasComplete = true
			}
			if r.Status == MessageStreaming {
				hasRunning = true
			}
			if r.Status == MessageDone {
				if r.Action == "task_complete" || r.Stop == "完成" {
					delete(progress, key)
					conclusionResult = r.Summary
				}
				if r.Action == "" && strings.TrimSpace(r.Summary) != "" {
					doneResult = r.Summary
				}
			}
			if strings.TrimSpace(r.Summary) != "" {
				fallbackResult = r.Summary
			}
		}
		if rel.Initiator == "" {
			rel.Initiator = "我"
		}
		if rel.Task == "" {
			rel.Task = brief(fallbackResult, 84)
		}
		for _, v := range verdicts {
			switch v {
			case "fail":
				hasFailure = true
			case "blocked":
				hasBlocked = true
			case "pass":
				hasComplete = true
			}
		}
		switch {
		case hasFailure:
			rel.Status = "失败"
		case hasBlocked:
			rel.Status = "阻塞"
		case hasRunning:
			rel.Status = "执行中"
		case hasPending:
			rel.Status = "待决"
		case hasCancelled:
			rel.Status = "中断"
		case len(waiting) > 0:
			rel.Status = "等待响应"
		case len(progress) > 0:
			rel.Status = "进行中"
		case hasComplete:
			rel.Status = "完成"
		case doneResult != "":
			rel.Status = "已回复"
		default:
			rel.Status = "进行中"
		}
		switch {
		case verifyResult != "":
			rel.Result = brief(verifyResult, 120)
		case conclusionResult != "":
			rel.Result = brief(conclusionResult, 120)
		case doneResult != "":
			rel.Result = brief(doneResult, 120)
		default:
			rel.Result = brief(fallbackResult, 120)
		}
		out = append(out, rel)
	}
	return out
}

// AutoSummary synthesizes Goal, Progress, Blockers, Conclusions and NextSteps
// from the topic's workspace metadata without requiring an extra model call.
func (w Workspace) AutoSummary(topic Topic) TopicSummary {
	return w.LocalizedSummary(topic, func(zh, en string) string { return zh })
}

func (w Workspace) LocalizedSummary(topic Topic, t func(string, string) string) TopicSummary {
	s := TopicSummary{GoalID: w.GoalID, english: t("zh", "en") == "en"}
	statusNames := map[string]string{"已回复": "Answered", "执行中": "Running", "等待响应": "Awaiting response", "进行中": "In progress", "中断": "Interrupted", "失败": "Failed", "完成": "Completed", "待决": "Decision needed", "阻塞": "Blocked", "结论": "Conclusion"}
	local := func(v string) string {
		if en := statusNames[v]; en != "" {
			return t(v, en)
		}
		return v
	}
	switch {
	case strings.TrimSpace(w.Goal) != "":
		s.Goal = brief(w.Goal, 160)
	case strings.TrimSpace(topic.Description) != "":
		s.Goal = brief(topic.Description, 160)
	case strings.TrimSpace(topic.Title) != "":
		s.Goal = strings.TrimSpace(topic.Title)
	}

	if w.Running > 0 {
		s.Progress = appendUniqueStr(s.Progress, fmt.Sprintf(t("当前有 %d 个成员正在执行", "%d members running"), w.Running))
	}
	rels := w.TaskRelations()
	var failedCount, interruptedCount, pendingCount int
	noteRoots := map[int64]bool{}
	for _, note := range w.Notes {
		if note.Kind == "阻塞" {
			noteRoots[w.Turn(note.Source).Root] = true
		}
	}
	for _, rel := range rels {
		if rel.Status == "等待响应" || rel.Status == "进行中" {
			pendingCount++
		}
		if rel.Status == "失败" {
			failedCount++
		} else if rel.Status == "中断" {
			interruptedCount++
		}
		if rel.Status == "阻塞" && len(s.Blockers) < 4 && !noteRoots[rel.RootID] {
			s.Blockers = appendUniqueStr(s.Blockers, fmt.Sprintf("#%d %s", rel.RootID, brief(rel.Result, 100)))
		}
		if len(s.Progress) >= 3 {
			continue
		}
		actor := strings.Join(rel.Assignees, "、")
		if actor == "" {
			actor = rel.Initiator
		}
		if actor == "我" || actor == "你" {
			actor = t(actor, "You")
		}
		line := fmt.Sprintf(t("#%d %s（%s）", "#%d %s (%s)"), rel.RootID, brief(rel.Task, 48), local(rel.Status))
		if actor != "" {
			line = fmt.Sprintf("%s · %s", actor, line)
		}
		s.Progress = appendUniqueStr(s.Progress, line)
	}

	for i := len(w.Notes) - 1; i >= 0; i-- {
		n := w.Notes[i]
		switch n.Kind {
		case "阻塞", "待决":
			if len(s.Blockers) < 4 {
				s.Blockers = appendUniqueStr(s.Blockers, fmt.Sprintf("[%s #%d] %s", local(n.Kind), n.Source, brief(n.Text, 100)))
			}
		}
	}
	for _, rel := range rels {
		if (rel.Status == "完成" || rel.Status == "已回复") && rel.Result != "" && len(s.Conclusions) < 4 {
			s.Conclusions = appendUniqueStr(s.Conclusions, fmt.Sprintf("[#%d] %s", rel.LatestID, brief(rel.Result, 110)))
		}
	}
	switch topic.Verify.State {
	case VerifyPass:
		s.Conclusions = appendUniqueStr(s.Conclusions, t("验收命令已通过", "Verification passed"))
	case VerifyFail, VerifyError:
		s.Blockers = appendUniqueStr(s.Blockers, fmt.Sprintf(t("验收命令失败（退出码 %d）", "Verification failed (exit %d)"), topic.Verify.ExitCode))
	}
	if pendingCount > 0 && topic.Status != TopicResolved {
		s.NextSteps = appendUniqueStr(s.NextSteps, fmt.Sprintf(t("跟进 %d 项尚未确认完成的任务", "Follow up on %d unconfirmed tasks"), pendingCount))
	}
	if len(s.Blockers) > 0 {
		s.NextSteps = appendUniqueStr(s.NextSteps, fmt.Sprintf(t("优先处理 %d 项待决/阻塞事项", "Resolve %d pending decisions or blockers first"), len(s.Blockers)))
	}
	if w.Running > 0 {
		s.NextSteps = appendUniqueStr(s.NextSteps, t("等待运行中的成员返回结果", "Wait for active members to report back"))
	}
	if failedCount > 0 || interruptedCount > 0 {
		s.NextSteps = appendUniqueStr(s.NextSteps, t("检查失败或中断的任务并决定是否重试", "Review failed or interrupted tasks before retrying"))
	}
	if topic.HasVerify() && topic.Verify.State != VerifyPass {
		s.NextSteps = appendUniqueStr(s.NextSteps, t("运行验收命令确认结果", "Run verification to confirm the result"))
	}
	if len(s.NextSteps) == 0 {
		if topic.Status == TopicResolved {
			s.NextSteps = append(s.NextSteps, t("话题已标记完成", "Topic marked complete"))
		} else if len(s.Conclusions) > 0 {
			s.NextSteps = append(s.NextSteps, t("确认当前结论并标记话题完成，或继续发起下一轮任务", "Review the findings and resolve the topic or continue"))
		} else {
			s.NextSteps = append(s.NextSteps, t("发送任务指令或 @ 成员开始协作", "Send a task or mention a member to start"))
		}
	}
	return s
}

// FormatText renders the summary as clean plain text suitable for clipboard copy.
func (s TopicSummary) FormatText() string {
	t := func(zh, en string) string {
		if s.english {
			return en
		}
		return zh
	}
	var b strings.Builder
	if s.Goal != "" {
		if s.GoalID > 0 {
			fmt.Fprintf(&b, t("目标 (#%d)：%s\n", "Goal (#%d): %s\n"), s.GoalID, s.Goal)
		} else {
			fmt.Fprintf(&b, t("目标：%s\n", "Goal: %s\n"), s.Goal)
		}
	}
	writeList := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, t("\n%s：\n", "\n%s:\n"), title)
		for _, it := range items {
			fmt.Fprintf(&b, "- %s\n", it)
		}
	}
	writeList(t("进展", "Progress"), s.Progress)
	writeList(t("阻塞", "Blockers"), s.Blockers)
	writeList(t("结论", "Conclusions"), s.Conclusions)
	writeList(t("下一步", "Next steps"), s.NextSteps)
	return strings.TrimSpace(b.String())
}
