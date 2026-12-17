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
	_, err = tx.Exec(artifactSchema + `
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
	Verdict              string `json:",omitempty"`
	Action               string `json:",omitempty"`
	Reference            int64  `json:",omitempty"`
	PatchID              int64  `json:",omitempty"`
	PatchVersion         int    `json:",omitempty"`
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
type Workspace struct {
	Goal, Latest             string
	GoalID, LatestID         int64
	Mode                     string
	Scope                    map[int64]bool
	Turns                    []WorkTurn
	Notes                    []Note
	Costs                    map[string]float64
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

// Workspace reads only compact metadata, never tool outputs or image payloads.
func (s *Store) Workspace(topic string) (Workspace, error) {
	var prefs Collaboration
	if err := s.db.QueryRow("SELECT collaboration_json FROM channels c JOIN channel_topics t ON c.id=t.channel_id WHERE t.id=?", topic).Scan(&prefs); err != nil && err != sql.ErrNoRows {
		return Workspace{}, err
	}
	w := Workspace{Mode: "normal", Scope: map[int64]bool{}, Costs: map[string]float64{}}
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
	var limited bool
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
			if readonly.MatchString(body) || containsAny(body, []string{"不允许改", "不可以改", "不同意修改", "不要改", "不要开始", "不要修改", "只做排查"}) {
				limited = true
			} else if containsAny(body, []string{"可以改", "开始改", "按方案改", "允许修改", "开始实现", "可以修改", "同意修改", "开始开发", "允许改"}) {
				limited = false
			}
			w.Scope[r.ID] = limited
			w.LatestID, w.Latest = r.ID, body
			continue
		}
		if raw != "" {
			status := r.Status
			if err = json.Unmarshal([]byte(raw), &r); err != nil {
				return w, err
			}
			r.Status = status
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
		}
		if r.Cost != nil {
			w.Costs[r.Cost.Currency] += r.Cost.Amount
		}
		w.Turns = append(w.Turns, r)
	}
	return w, rows.Err()
}

func (w *Workspace) merge(n Note, dedup bool) {
	for i, p := range w.Notes {
		if n.Kind == "排除" && (p.Kind == "假设" || p.Kind == "事实") && (sameWork(p.Text, n.Text) || strings.HasPrefix(n.Text+" ", fmt.Sprintf("#%d ", p.Source))) {
			w.Notes[i].Kind = "已撤销"
		}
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
	return s.memberDelta(topic, member, trigger, goal, Collaboration{})
}
func (s *Store) memberDelta(topic, member string, trigger, goal int64, c Collaboration) ([]Message, int64, error) {
	var seq int64
	if err := s.db.QueryRow("SELECT coalesce(max(seq),0) FROM channel_publications WHERE topic=?", topic).Scan(&seq); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT m.id,channel_id,topic_id,sender_type,sender_id,sender_name,sender_handle,sender_kind,sender_remote,source,text,mentions_json,'[]',images_json,status,error,hop,created_at,trigger_id
 FROM channel_publications p JOIN channel_messages m ON p.message=m.id
 WHERE p.topic=? AND p.seq<=? AND m.status='done' `+c.historyFilter()+` AND (m.id IN (?,?) OR (p.seq>coalesce((SELECT read_seq FROM channel_topic_member_state WHERE topic_id=? AND member_id=?),0) AND NOT (sender_type='member' AND sender_id=?))) ORDER BY p.seq`, topic, seq, trigger, goal, topic, member, member)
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
