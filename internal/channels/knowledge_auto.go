package channels

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/snapshot"
)

const (
	autoArtifactAuthor = "auto:artifact"
	autoStageAuthor    = "auto:stage"
	autoStageBatch     = 32
	autoLegacyBatch    = 16
)

func initAutoKnowledgeSchema(db *sql.DB) error {
	// The durable queue and checkpoints are local implementation state, not
	// replicated data. Replicate ordinary knowledge rows using the established
	// journal schema; only the execution owner materializes automatic entries.
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS channel_knowledge_pending(
 id TEXT PRIMARY KEY,channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
 topic_id TEXT NOT NULL,version INTEGER NOT NULL,after_message INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS channel_knowledge_pending_channel ON channel_knowledge_pending(channel_id,id);
CREATE TABLE IF NOT EXISTS channel_knowledge_indexed(
 id TEXT PRIMARY KEY,channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,version INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS channel_knowledge_backfill(
 channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,stages_done INTEGER NOT NULL DEFAULT 0,legacy_done INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS channel_knowledge_legacy_seen(
 message INTEGER PRIMARY KEY REFERENCES channel_messages(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS channel_knowledge_suppressed(id TEXT PRIMARY KEY);
CREATE TRIGGER IF NOT EXISTS knowledge_auto_deleted AFTER DELETE ON channel_knowledge
 WHEN OLD.created_by LIKE 'auto:%' AND OLD.id LIKE 'kn-auto-%'
 BEGIN INSERT OR IGNORE INTO channel_knowledge_suppressed VALUES(OLD.id); END;
`)
	if err != nil {
		return err
	}
	for _, event := range []string{"INSERT", "UPDATE OF payload"} {
		name := "knowledge_auto_stage_insert"
		if event != "INSERT" {
			name = "knowledge_auto_stage_update"
		}
		_, err = db.Exec(fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS %s AFTER %s ON channel_deliverables
 WHEN json_extract(NEW.payload,'$.kind')='stage' AND json_extract(NEW.payload,'$.status')='done'
 AND EXISTS(SELECT 1 FROM channels WHERE id=NEW.channel_id AND kind!='dm')
 BEGIN INSERT INTO channel_knowledge_pending(id,channel_id,topic_id,version) VALUES(NEW.id,NEW.channel_id,NEW.topic_id,coalesce(json_extract(NEW.payload,'$.version'),1))
 ON CONFLICT(id) DO UPDATE SET version=excluded.version,after_message=0 WHERE channel_knowledge_pending.version<excluded.version;
 END;`, name, event))
		if err != nil {
			return err
		}
	}
	return nil
}

func autoKnowledgeID(kind string, fields ...any) string {
	h := sha256.New()
	for _, f := range fields {
		fmt.Fprintf(h, "%v\x00", f)
	}
	return "kn-auto-" + kind + "-" + hex.EncodeToString(h.Sum(nil))[:40]
}

var autoPrivatePath = regexp.MustCompile(`(?i)(?:/(?:users|home|private|var|tmp|mnt|root)/[^\s"'<>),;]+|[a-z]:\\[^\s"'<>),;]+)`)

func safeKnowledgeText(text string, limit int) string {
	if !snapshot.SafeAuditSummary(text) || deliverableSecret.MatchString(text) || strings.Contains(text, "```") {
		return ""
	}
	text = autoPrivatePath.ReplaceAllString(text, "[path]")
	text = strings.Join(strings.Fields(text), " ")
	if len([]rune(text)) > limit {
		text = brief(text, limit)
	}
	return text
}

func isReusableConclusion(text string) bool {
	text = strings.ToLower(text)
	if len([]rune(text)) < 18 {
		return false
	}
	for _, term := range []string{"已实现", "已完成", "已修复", "已验证", "验证通过", "验收通过", "最终结论", "结论：", "结论:", "设计方案", "方案：", "确定采用", "实现方案", "架构方案", "implemented", "fixed", "verified", "verification passed", "decision:", "design:", "conclusion:"} {
		if strings.Contains(text, term) {
			return true
		}
	}
	return false
}

func (s *Store) automaticKnowledgeOwner(channel string) (bool, error) {
	var kind string
	if err := s.db.QueryRow("SELECT kind FROM channels WHERE id=?", channel).Scan(&kind); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, err
	}
	if kind == "dm" {
		return false, nil
	}
	if !s.MeshEnabled() {
		return true, nil
	}
	owner, err := s.MeshOwner(channel)
	return err == nil && owner == int(s.meshNode.Load()), err
}

// EnsureAutomaticKnowledge advances a small batch of durable stage work and
// one bounded legacy scan. The caller never reads artifact bodies or invokes
// an agent. New stage completions are indexed outside Hub.mu immediately.
func (s *Store) EnsureAutomaticKnowledge(channel string) error {
	own, err := s.automaticKnowledgeOwner(channel)
	if err != nil || !own {
		return err
	}
	if _, err = s.db.Exec("INSERT OR IGNORE INTO channel_knowledge_backfill(channel_id) VALUES(?)", channel); err != nil {
		return err
	}
	var stagesDone, legacyDone bool
	if err = s.db.QueryRow("SELECT stages_done,legacy_done FROM channel_knowledge_backfill WHERE channel_id=?", channel).Scan(&stagesDone, &legacyDone); err != nil {
		return err
	}
	if !stagesDone {
		// Only legacy successful stage markers not already covered by the queue.
		res, e := s.db.Exec(`INSERT OR IGNORE INTO channel_knowledge_pending(id,channel_id,topic_id,version)
 SELECT d.id,d.channel_id,d.topic_id,coalesce(json_extract(d.payload,'$.version'),1)
 FROM channel_deliverables d WHERE d.channel_id=? AND json_extract(d.payload,'$.kind')='stage' AND json_extract(d.payload,'$.status')='done'
 AND NOT EXISTS(SELECT 1 FROM channel_knowledge_indexed i WHERE i.id=d.id AND i.version>=coalesce(json_extract(d.payload,'$.version'),1))
 AND NOT EXISTS(SELECT 1 FROM channel_knowledge_pending p WHERE p.id=d.id)
 ORDER BY d.created_at DESC,d.id LIMIT 8`, channel)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n < 8 {
			if _, err = s.db.Exec("UPDATE channel_knowledge_backfill SET stages_done=1 WHERE channel_id=?", channel); err != nil {
				return err
			}
		}
	}
	rows, err := s.db.Query("SELECT id FROM channel_knowledge_pending WHERE channel_id=? ORDER BY id LIMIT 4", channel)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = s.indexPendingKnowledgeStage(channel, id); err != nil {
			return err
		}
	}
	if !legacyDone {
		return s.indexLegacyKnowledge(channel)
	}
	return nil
}

type autoArtifact struct {
	id, message                           int64
	version, size                         int
	name, kind, mime, digest, description string
	created                               int64
}

const autoArtifactSQL = `SELECT a.artifact,a.message,a.version,CASE WHEN a.source_only!=0 THEN a.body_size ELSE length(a.body) END,a.name,a.kind,a.mime,a.digest,substr(a.description,1,32769),m.created_at FROM channel_artifacts a JOIN channel_messages m ON m.id=a.message`

func scanAutoArtifact(rows *sql.Rows) (autoArtifact, error) {
	var a autoArtifact
	err := rows.Scan(&a.id, &a.message, &a.version, &a.size, &a.name, &a.kind, &a.mime, &a.digest, &a.description, &a.created)
	return a, err
}

func (s *Store) indexPendingKnowledgeStage(channel, id string) error {
	own, err := s.automaticKnowledgeOwner(channel)
	if err != nil || !own {
		return err
	}
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var topic, raw string
	var version int
	var after int64
	err = tx.QueryRow(`SELECT p.topic_id,p.version,p.after_message,d.payload FROM channel_knowledge_pending p JOIN channel_deliverables d ON d.id=p.id AND d.channel_id=p.channel_id AND d.topic_id=p.topic_id WHERE p.id=? AND p.channel_id=?`, id, channel).Scan(&topic, &version, &after, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var stage Deliverable
	if err = json.Unmarshal([]byte(raw), &stage); err != nil {
		return err
	}
	if stage.Kind != "stage" || stage.Status != "done" || stage.RequestMessageID <= 0 || stage.Version != version {
		_, err = tx.Exec("DELETE FROM channel_knowledge_pending WHERE id=?", id)
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	// A completed lifecycle marker does not mean a failed verification was
	// successful. A later passing report for the same assignment can recover.
	var failedVerification bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM channel_messages m WHERE m.channel_id=? AND m.topic_id=? AND m.status='done' AND json_valid(m.work_json) AND json_extract(m.work_json,'$.Root')=? AND json_extract(m.work_json,'$.Action')='verify_report' AND json_extract(m.work_json,'$.Verdict') IN ('fail','blocked') AND NOT EXISTS(SELECT 1 FROM channel_messages newer WHERE newer.channel_id=m.channel_id AND newer.topic_id=m.topic_id AND newer.status='done' AND newer.id>m.id AND json_valid(newer.work_json) AND json_extract(newer.work_json,'$.Root')=json_extract(m.work_json,'$.Root') AND json_extract(newer.work_json,'$.Trigger')=json_extract(m.work_json,'$.Trigger') AND json_extract(newer.work_json,'$.Action')='verify_report' AND json_extract(newer.work_json,'$.Verdict')='pass'))`, channel, topic, stage.RequestMessageID).Scan(&failedVerification); err != nil {
		return err
	}
	if failedVerification {
		if _, err = tx.Exec("INSERT INTO channel_knowledge_indexed VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET version=excluded.version", id, channel, version); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM channel_knowledge_pending WHERE id=?", id); err != nil {
			return err
		}
		return tx.Commit()
	}
	// Modern publications include the actual executing turn. Do not preserve
	// artifacts from failed/cancelled turns even when a different member later
	// completes the stage. Older completed stages may lack that field.
	rows, err := tx.Query(autoArtifactSQL+`
 WHERE m.channel_id=? AND m.topic_id=? AND m.sender_type='member' AND m.status='done' AND a.message>? AND json_valid(m.work_json)
 AND json_extract(m.work_json,'$.Root')=?
 AND (coalesce(json_extract(m.work_json,'$.PublicationTurn'),0)=0 OR EXISTS(SELECT 1 FROM channel_messages parent WHERE parent.id=json_extract(m.work_json,'$.PublicationTurn') AND parent.channel_id=m.channel_id AND parent.topic_id=m.topic_id AND parent.status='done'))
 ORDER BY a.message LIMIT ?`, channel, topic, after, stage.RequestMessageID, autoStageBatch+1)
	if err != nil {
		return err
	}
	var artifacts []autoArtifact
	for rows.Next() {
		a, e := scanAutoArtifact(rows)
		if e != nil {
			rows.Close()
			return e
		}
		artifacts = append(artifacts, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	more := len(artifacts) > autoStageBatch
	if more {
		artifacts = artifacts[:autoStageBatch]
	}
	for _, a := range artifacts {
		if err = putAutoArtifact(tx, channel, topic, a, false); err != nil {
			return err
		}
	}
	if more {
		if _, err = tx.Exec("UPDATE channel_knowledge_pending SET after_message=? WHERE id=?", artifacts[len(artifacts)-1].message, id); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err = putAutoStage(tx, stage, false); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO channel_knowledge_indexed VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET version=excluded.version", id, channel, version); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM channel_knowledge_pending WHERE id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) indexLegacyKnowledge(channel string) error {
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Published historical artifact evidence only. An old artifact with no
	// stage audit is labeled as such, never presented as verified work.
	rows, err := tx.Query(autoArtifactSQL+`
 WHERE m.channel_id=? AND m.sender_type='member' AND m.status='done'
 AND NOT EXISTS(SELECT 1 FROM channel_knowledge_legacy_seen x WHERE x.message=a.message)
 AND NOT EXISTS(SELECT 1 FROM channel_deliverables d WHERE d.id='stage:'||m.topic_id||':'||CASE WHEN json_valid(m.work_json) THEN coalesce(json_extract(m.work_json,'$.Root'),0) ELSE 0 END AND json_extract(d.payload,'$.kind')='stage')
 AND (NOT json_valid(m.work_json) OR coalesce(json_extract(m.work_json,'$.PublicationTurn'),0)=0 OR EXISTS(SELECT 1 FROM channel_messages parent WHERE parent.id=json_extract(m.work_json,'$.PublicationTurn') AND parent.channel_id=m.channel_id AND parent.topic_id=m.topic_id AND parent.status='done'))
 ORDER BY a.message DESC LIMIT ?`, channel, autoLegacyBatch)
	if err != nil {
		return err
	}
	var artifacts []autoArtifact
	for rows.Next() {
		a, e := scanAutoArtifact(rows)
		if e != nil {
			rows.Close()
			return e
		}
		artifacts = append(artifacts, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	type historicalRoot struct {
		topic string
		root  int64
	}
	roots := map[historicalRoot]Deliverable{}
	for _, a := range artifacts {
		var topic string
		var root int64
		var rootTitle string
		var rootAt int64
		if err = tx.QueryRow(`SELECT a.topic,coalesce(r.id,0),coalesce(substr(r.text,1,32769),''),coalesce(r.created_at,0) FROM channel_artifacts a JOIN channel_messages m ON m.id=a.message
 LEFT JOIN channel_messages r ON r.id=CASE WHEN json_valid(m.work_json) THEN coalesce(json_extract(m.work_json,'$.Root'),0) ELSE 0 END
 AND r.channel_id=m.channel_id AND r.topic_id=m.topic_id AND r.sender_type IN ('user','external')
 WHERE a.message=?`, a.message).Scan(&topic, &root, &rootTitle, &rootAt); err != nil {
			return err
		}
		if err = putAutoArtifact(tx, channel, topic, a, true); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO channel_knowledge_legacy_seen VALUES(?)", a.message); err != nil {
			return err
		}
		if root > 0 {
			roots[historicalRoot{topic, root}] = Deliverable{ChannelID: channel, TopicID: topic, RequestMessageID: root, RequestTitle: rootTitle, RequestCreatedAt: rootAt, CreatedAt: rootAt}
		}
	}
	// Multiple publications of one old request form one source snapshot.
	// Defer a very large root until every eligible historical publication
	// is processed, rather than saving intermediate duplicate snapshots.
	keys := make([]historicalRoot, 0, len(roots))
	for k := range roots {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].topic != keys[j].topic {
			return keys[i].topic < keys[j].topic
		}
		return keys[i].root < keys[j].root
	})
	for _, key := range keys {
		var outstanding bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM channel_artifacts a JOIN channel_messages m ON m.id=a.message WHERE m.channel_id=? AND m.topic_id=? AND m.sender_type='member' AND m.status='done' AND json_valid(m.work_json) AND json_extract(m.work_json,'$.Root')=?
 AND (coalesce(json_extract(m.work_json,'$.PublicationTurn'),0)=0 OR EXISTS(SELECT 1 FROM channel_messages parent WHERE parent.id=json_extract(m.work_json,'$.PublicationTurn') AND parent.channel_id=m.channel_id AND parent.topic_id=m.topic_id AND parent.status='done'))
 AND NOT EXISTS(SELECT 1 FROM channel_knowledge_legacy_seen x WHERE x.message=a.message))`, channel, key.topic, key.root).Scan(&outstanding); err != nil {
			return err
		}
		if outstanding {
			continue
		}
		if err = putAutoStage(tx, roots[key], true); err != nil {
			return err
		}
	}
	if len(artifacts) < autoLegacyBatch {
		if _, err = tx.Exec("UPDATE channel_knowledge_backfill SET legacy_done=1 WHERE channel_id=?", channel); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func insertAutoKnowledge(tx *sql.Tx, k KnowledgeItem, created int64) (bool, error) {
	res, err := tx.Exec(`INSERT INTO channel_knowledge(id,channel_id,topic_id,source_msg_id,kind,title,content,status,pinned,created_by,superseded_by,created_at,updated_at)
 SELECT ?,?,?,?,?,?,?,?,0,?,?,?,? WHERE NOT EXISTS(SELECT 1 FROM channel_knowledge_suppressed WHERE id=?)
 ON CONFLICT(id) DO NOTHING`, k.ID, k.ChannelID, k.TopicID, k.SourceMsgID, k.Kind, k.Title, k.Content, k.Status, k.CreatedBy, k.SupersededBy, created, created, k.ID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
func putAutoArtifact(tx *sql.Tx, channel, topic string, a autoArtifact, historical bool) error {
	if a.id <= 0 || a.message <= 0 || a.version <= 0 || !validDeliverableHash(a.digest) {
		return nil
	}
	id := autoKnowledgeID("artifact", channel, topic, a.id, a.version, a.digest)
	name := safeKnowledgeText(a.name, 120)
	if name == "" || sensitiveDeliverablePath(name) {
		name = fmt.Sprintf("成果 E%d", a.id)
	}
	title := fmt.Sprintf("%s · v%d", name, a.version)
	kind := a.kind
	switch kind {
	case "file":
		kind = "文件"
	case "patch":
		kind = "补丁"
	case "html_bundle":
		kind = "HTML Demo"
	default:
		kind = "成果"
	}
	content := fmt.Sprintf("已发布可复用成果 %s · E%d v%d · 来源 #%d · %d B。复用固定版本原文件。", kind, a.id, a.version, a.message, a.size)
	if historical {
		content += " 历史发布记录，未留存完成阶段审计。"
	}
	if d := safeKnowledgeText(a.description, 500); d != "" {
		content += " 用途：" + d
	}
	// The same artifact branch is versioned, never conflated by display name
	// across topics or independent publishers. Out-of-order backfill preserves
	// the newest existing version as active.
	var newest string
	err := tx.QueryRow(`SELECT k.id FROM channel_knowledge k JOIN channel_artifacts a ON a.message=k.source_msg_id AND a.topic=k.topic_id
 WHERE k.channel_id=? AND k.topic_id=? AND k.created_by=? AND a.artifact=? AND a.version>? ORDER BY a.version DESC,k.id LIMIT 1`, channel, topic, autoArtifactAuthor, a.id, a.version).Scan(&newest)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	status := KnowledgeActive
	if newest != "" {
		status = KnowledgeSuperseded
	}
	k := KnowledgeItem{ID: id, ChannelID: channel, TopicID: topic, SourceMsgID: a.message, Kind: KnowledgeFact, Title: title, Content: content, Status: status, CreatedBy: autoArtifactAuthor, SupersededBy: newest}
	inserted, err := insertAutoKnowledge(tx, k, a.created)
	if err != nil || !inserted || newest != "" {
		return err
	}
	_, err = tx.Exec(`UPDATE channel_knowledge SET status='superseded',superseded_by=?,updated_at=? WHERE channel_id=? AND topic_id=? AND created_by=? AND id!=? AND source_msg_id IN(SELECT message FROM channel_artifacts WHERE topic=? AND artifact=? AND version<?) AND (status!='superseded' OR superseded_by IS NOT ?)`, id, a.created, channel, topic, autoArtifactAuthor, id, topic, a.id, a.version, id)
	return err
}

func putAutoStage(tx *sql.Tx, stage Deliverable, historical bool) error {
	// Read a bounded set of actual terminal evidence from this exact stage.
	channel, topic, root := stage.ChannelID, stage.TopicID, stage.RequestMessageID
	var actualRoot bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_messages WHERE id=? AND channel_id=? AND topic_id=? AND sender_type IN ('user','external'))", root, channel, topic).Scan(&actualRoot); err != nil || !actualRoot {
		return err
	}
	rows, err := tx.Query(`SELECT d.payload FROM channel_deliverables d JOIN channel_messages m ON m.id=d.message_id AND m.channel_id=d.channel_id AND m.topic_id=d.topic_id
 WHERE d.channel_id=? AND d.topic_id=? AND json_extract(d.payload,'$.kind')='turn' AND json_extract(d.payload,'$.status')='done' AND m.status='done'
 AND (json_extract(d.payload,'$.request_message_id')=? OR (json_valid(m.work_json) AND json_extract(m.work_json,'$.Root')=?))
 ORDER BY d.created_at DESC,d.id LIMIT 32`, channel, topic, root, root)
	if err != nil {
		return err
	}
	var results, paths, tests, refs []string
	add := func(dst *[]string, value string, limit int) {
		if value == "" || len(*dst) >= limit {
			return
		}
		for _, s := range *dst {
			if s == value {
				return
			}
		}
		*dst = append(*dst, value)
	}
	audit := false
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		var d Deliverable
		if json.Unmarshal([]byte(raw), &d) != nil {
			continue
		}
		if len(d.Changes) > 0 || len(d.Tests) > 0 || len(d.Artifacts) > 0 {
			audit = true
			add(&results, safeKnowledgeText(d.Summary, 320), 3)
		}
		for _, c := range d.Changes {
			if safeDeliverablePath(c.Path) && !sensitiveDeliverablePath(c.Path) {
				add(&paths, safeKnowledgeText(c.Path, 140), 8)
			}
		}
		for _, t := range d.Tests {
			if t.Status == "completed" {
				add(&tests, safeKnowledgeText(t.Name+" · "+t.Status, 100), 8)
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Explicit successful publications are independently verified by the
	// source records. Evidence from a plain final chat reply is conservative.
	rows, err = tx.Query(`SELECT substr(m.text,1,32769),coalesce(json_extract(m.work_json,'$.Action'),''),coalesce(json_extract(m.work_json,'$.Verdict'),'')
 FROM channel_messages m WHERE m.channel_id=? AND m.topic_id=? AND m.sender_type='member' AND m.status='done' AND json_valid(m.work_json) AND json_extract(m.work_json,'$.Root')=?
 AND (coalesce(json_extract(m.work_json,'$.PublicationTurn'),0)=0 OR EXISTS(SELECT 1 FROM channel_messages parent WHERE parent.id=json_extract(m.work_json,'$.PublicationTurn') AND parent.channel_id=m.channel_id AND parent.topic_id=m.topic_id AND parent.status='done'))
 ORDER BY m.id DESC LIMIT 32`, channel, topic, root)
	if err != nil {
		return err
	}
	for rows.Next() {
		var text, action, verdict string
		if err = rows.Scan(&text, &action, &verdict); err != nil {
			rows.Close()
			return err
		}
		if action == "task_complete" || action == "verify_report" && verdict == "pass" || (action == "" || action == "channel_reply") && isReusableConclusion(text) {
			add(&results, safeKnowledgeText(text, 320), 3)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	rows, err = tx.Query(`SELECT k.id,a.artifact,a.version FROM channel_knowledge k JOIN channel_artifacts a ON a.message=k.source_msg_id JOIN channel_messages m ON m.id=a.message WHERE k.channel_id=? AND k.topic_id=? AND k.created_by=? AND json_valid(m.work_json) AND json_extract(m.work_json,'$.Root')=? ORDER BY a.version DESC,a.message DESC LIMIT 8`, channel, topic, autoArtifactAuthor, root)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var a int64
		var v int
		if err = rows.Scan(&id, &a, &v); err != nil {
			rows.Close()
			return err
		}
		add(&refs, fmt.Sprintf("E%d v%d (%s)", a, v, id), 8)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if historical && len(refs) == 0 {
		return nil
	}
	if len(paths) == 0 && len(tests) == 0 && len(refs) == 0 && len(results) == 0 {
		return nil
	}
	sort.Strings(paths)
	sort.Strings(tests)
	sort.Strings(refs)
	title := safeKnowledgeText(stage.RequestTitle, 140)
	if title == "" {
		title = fmt.Sprintf("阶段成果 #%d", root)
	}
	sections := []string{fmt.Sprintf("已完成阶段 #%d。", root)}
	if historical {
		sections = []string{fmt.Sprintf("历史阶段 #%d · 已发布成果，非完整完成阶段审计。", root)}
	}
	if len(results) > 0 {
		sections = append(sections, "结果："+strings.Join(results, " | "))
	}
	if len(paths) > 0 {
		sections = append(sections, "已观察到的变更文件："+strings.Join(paths, ", "))
	}
	if len(tests) > 0 {
		sections = append(sections, "已记录完成的测试工具："+strings.Join(tests, ", "))
	}
	if len(refs) > 0 {
		sections = append(sections, "已发布可复用成果："+strings.Join(refs, ", "))
	}
	if !audit {
		sections = append(sections, "此阶段未留存代码变更/测试审计，仅有来源结果。")
	}
	content := brief(strings.Join(sections, "\n"), 1800)
	id := autoKnowledgeID("stage", channel, topic, root, title, content)
	k := KnowledgeItem{ID: id, ChannelID: channel, TopicID: topic, SourceMsgID: root, Kind: KnowledgeFact, Title: title, Content: content, Status: KnowledgeActive, CreatedBy: autoStageAuthor}
	created := stage.RequestCreatedAt
	if created <= 0 {
		created = stage.CreatedAt
	}
	if created <= 0 {
		created = time.Now().UnixMilli()
	}
	inserted, err := insertAutoKnowledge(tx, k, created)
	if err != nil || !inserted {
		return err
	}
	_, err = tx.Exec(`UPDATE channel_knowledge SET status='superseded',superseded_by=?,updated_at=? WHERE channel_id=? AND topic_id=? AND source_msg_id=? AND created_by=? AND id!=? AND status!='superseded'`, id, time.Now().UnixMilli(), channel, topic, root, autoStageAuthor, id)
	return err
}

// Stage callbacks run after Hub.mu is released. A streaming update has no
// pending index job and does not emit a knowledge metadata event.
func (h *Hub) indexClosedKnowledge(ref stageRef) {
	var pending bool
	if err := h.store.db.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_knowledge_pending WHERE id=? AND channel_id=?)", ref.id(), ref.channel).Scan(&pending); err != nil || !pending {
		return
	}
	if err := h.store.indexPendingKnowledgeStage(ref.channel, ref.id()); err == nil {
		h.notify(ref.channel, "")
	}
}
