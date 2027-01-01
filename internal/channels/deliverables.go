package channels

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
)

const deliverableSchema = `
CREATE TABLE IF NOT EXISTS channel_deliverables(
 id TEXT PRIMARY KEY, channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
 topic_id TEXT NOT NULL REFERENCES channel_topics(id) ON DELETE CASCADE,
 message_id INTEGER NOT NULL, created_at INTEGER NOT NULL, payload TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS channel_deliverables_scope ON channel_deliverables(channel_id,topic_id,created_at DESC,id);
CREATE INDEX IF NOT EXISTS channel_deliverables_message ON channel_deliverables(topic_id,message_id);
CREATE TABLE IF NOT EXISTS channel_deliverable_chunks(
 id TEXT PRIMARY KEY, channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
 topic_id TEXT NOT NULL REFERENCES channel_topics(id) ON DELETE CASCADE,
 hash TEXT NOT NULL, part INTEGER NOT NULL, parts INTEGER NOT NULL, size INTEGER NOT NULL, data TEXT NOT NULL,
 UNIQUE(topic_id,hash,part));
CREATE TABLE IF NOT EXISTS channel_deliverable_local(topic_id TEXT NOT NULL REFERENCES channel_topics(id) ON DELETE CASCADE,hash TEXT NOT NULL,body BLOB NOT NULL,PRIMARY KEY(topic_id,hash));
CREATE INDEX IF NOT EXISTS channel_deliverable_chunks_scope ON channel_deliverable_chunks(topic_id,hash,part);
CREATE TABLE IF NOT EXISTS channel_deliverable_integrity(
 topic_id TEXT NOT NULL REFERENCES channel_topics(id) ON DELETE CASCADE,
 hash TEXT NOT NULL, PRIMARY KEY(topic_id,hash));
CREATE TRIGGER IF NOT EXISTS deliverable_cancel_deleted_message AFTER DELETE ON channel_messages BEGIN
 UPDATE channel_deliverables SET payload=json_set(payload,'$.status','cancelled','$.coverage','baseline_unavailable','$.version',coalesce(json_extract(payload,'$.version'),1)+1) WHERE message_id=OLD.id AND json_extract(payload,'$.status')='streaming'; END;
CREATE TRIGGER IF NOT EXISTS deliverable_integrity_insert AFTER INSERT ON channel_deliverable_chunks
 BEGIN DELETE FROM channel_deliverable_integrity WHERE topic_id=NEW.topic_id AND hash=NEW.hash; END;
CREATE TRIGGER IF NOT EXISTS deliverable_integrity_update AFTER UPDATE ON channel_deliverable_chunks
 BEGIN DELETE FROM channel_deliverable_integrity WHERE (topic_id=NEW.topic_id AND hash=NEW.hash) OR (topic_id=OLD.topic_id AND hash=OLD.hash); END;
CREATE TRIGGER IF NOT EXISTS deliverable_integrity_delete AFTER DELETE ON channel_deliverable_chunks
 BEGIN DELETE FROM channel_deliverable_integrity WHERE topic_id=OLD.topic_id AND hash=OLD.hash; END;
`

const (
	DeliverableChunkSize          = 128 << 10
	MaxDeliverableBlob            = 16 << 20
	MaxReplicatedDeliverableBlob  = 2 << 20
	MaxReplicatedDeliverableTotal = 4 << 20
	MaxDeliverableTotal           = 32 << 20
	maxDeliverableManifest        = 64 << 10
)

var ErrDeliverableSourceOnly = errors.New("deliverable bytes available only on source node")
var ErrDeliverablePartial = errors.New("deliverable content incomplete or digest mismatch")

type Deliverable = protocol.Deliverable
type DeliverableChange = protocol.DeliverableChange
type DeliverableArtifact = protocol.DeliverableArtifact
type DeliverableTest = protocol.DeliverableTest
type DeliverableList = protocol.DeliverableList
type DeliverableBlob = protocol.DeliverableBlob

func deliverableDigest(b []byte) string {
	a := sha256.Sum256(b)
	return hex.EncodeToString(a[:])
}
func validDeliverableHash(hash string) bool {
	b, err := hex.DecodeString(hash)
	return err == nil && len(b) == sha256.Size && strings.ToLower(hash) == hash
}
func deliverableHashes(d Deliverable) map[string]bool {
	refs := map[string]bool{}
	for _, c := range d.Changes {
		for _, h := range []string{c.BeforeBlob, c.AfterBlob, c.PatchBlob} {
			if h != "" {
				refs[h] = true
			}
		}
	}
	return refs
}

var deliverableSecret = regexp.MustCompile(`(?im)(-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9_]{20,}|AKIA[A-Z0-9]{16})\b|(?:password|passwd|api[_-]?key|access[_-]?token|client[_-]?secret|authorization)\s*["']?\s*[:=]\s*["']?[^\s"'$,{}]{6,})`)

func sensitiveDeliverablePath(p string) bool {
	for _, c := range strings.Split(strings.ToLower(p), "/") {
		if strings.HasPrefix(c, ".env") || strings.Contains(c, "secret") || strings.Contains(c, "credential") || strings.HasSuffix(c, ".pem") || strings.HasSuffix(c, ".key") || strings.HasSuffix(c, ".p12") || strings.HasSuffix(c, ".pfx") || c == ".ssh" || c == ".aws" || c == ".git" || c == ".netrc" || c == ".npmrc" || c == "auth.json" || c == "id_rsa" || c == "id_ed25519" {
			return true
		}
	}
	return false
}
func safeDeliverablePath(p string) bool {
	return p != "" && !strings.HasPrefix(p, "/") && !strings.ContainsAny(p, "\\\x00\n\r") && path.Clean(p) == p && p != "." && p != ".." && !strings.HasPrefix(p, "../")
}
func (s *Store) PutDeliverable(d Deliverable, blobs map[string][]byte) error {
	if d.ChannelID == "" || d.TopicID == "" || d.MessageID <= 0 {
		return errors.New("invalid deliverable scope")
	}
	if d.Kind != "turn" && d.Kind != "artifact" && d.Kind != "milestone" {
		return errors.New("invalid deliverable kind")
	}
	if d.ID == "" {
		d.ID = deliverableDigest([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00%s", d.ChannelID, d.TopicID, d.MessageID, d.Kind)))
	}
	if d.Version == 0 {
		d.Version = 1
	}
	if d.Version < 1 || len(d.ID) > 128 {
		return errors.New("invalid deliverable identity")
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = time.Now().UnixMilli()
	}
	if d.Changes == nil {
		d.Changes = []DeliverableChange{}
	}
	if d.Artifacts == nil {
		d.Artifacts = []DeliverableArtifact{}
	}
	if d.Tests == nil {
		d.Tests = []DeliverableTest{}
	}
	if d.ResultIDs == nil {
		d.ResultIDs = []string{}
	}
	d.SyncState = ""
	d.ReplicaCount = 0
	d.SourceNode = int(s.meshNode.Load())
	refs := deliverableHashes(d)
	for _, c := range d.Changes {
		if !safeDeliverablePath(c.Path) || (sensitiveDeliverablePath(c.Path) && (c.BeforeBlob != "" || c.AfterBlob != "" || c.PatchBlob != "")) {
			return errors.New("invalid deliverable path")
		}
	}
	for h := range refs {
		if !validDeliverableHash(h) {
			return errors.New("invalid deliverable digest")
		}
	}
	total := 0
	for h, b := range blobs {
		total += len(b)
		if !refs[h] || len(b) > MaxDeliverableBlob || total > MaxDeliverableTotal || deliverableDigest(b) != h || deliverableSecret.Match(b) {
			return errors.New("invalid deliverable blob")
		}
	}
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i := range d.Artifacts {
		a := &d.Artifacts[i]
		if err = tx.QueryRow("SELECT message,name,mime,CASE WHEN source_only!=0 THEN body_size ELSE length(body) END,digest,source_only,source_node FROM channel_artifacts WHERE topic=? AND artifact=? AND version=?", d.TopicID, a.ID, a.Version).Scan(&a.MessageID, &a.Name, &a.Mime, &a.Size, &a.Digest, &a.SourceOnly, &a.SourceNode); err != nil {
			return err
		}
	}
	budget := MaxReplicatedDeliverableTotal
	var artifactTotal int
	if err = tx.QueryRow("SELECT coalesce(sum(length(a.body)),0) FROM channel_artifacts a JOIN channel_messages m ON a.message=m.id WHERE a.topic=? AND a.source_only=0 AND json_valid(m.work_json) AND json_extract(m.work_json,'$.PublicationTurn')=?", d.TopicID, d.MessageID).Scan(&artifactTotal); err != nil {
		return err
	}
	for _, a := range d.Artifacts {
		if !a.SourceOnly {
			budget = max(0, budget-a.Size)
		}
	}
	budget = min(budget, max(0, MaxReplicatedDeliverableTotal-artifactTotal))
	hashes := make([]string, 0, len(refs))
	for h := range refs {
		hashes = append(hashes, h)
	}
	sort.Strings(hashes)
	only := map[string]bool{}
	sizes := map[string]int{}
	for _, h := range hashes {
		b, ok := blobs[h]
		if !ok {
			if err = tx.QueryRow("SELECT body FROM channel_deliverable_local WHERE topic_id=? AND hash=?", d.TopicID, h).Scan(&b); err == nil {
				ok = true
			} else if err != sql.ErrNoRows {
				return err
			}
			if !ok {
				b, err = readDeliverableContent(tx, d.ChannelID, d.TopicID, h)
				if err != nil {
					return err
				}
			}
		}
		if len(b) > MaxDeliverableBlob || deliverableDigest(b) != h {
			return ErrDeliverablePartial
		}
		sizes[h] = len(b)
		only[h] = len(b) > MaxReplicatedDeliverableBlob || len(b) > budget
		if only[h] {
			if _, err = tx.Exec("INSERT OR IGNORE INTO channel_deliverable_local VALUES(?,?,?)", d.TopicID, h, b); err != nil {
				return err
			}
		} else {
			budget -= len(b)
		}
	}
	for i := range d.Changes {
		c := &d.Changes[i]
		if c.BeforeBlob != "" {
			c.BeforeSourceOnly = only[c.BeforeBlob]
			c.BeforeSize = sizes[c.BeforeBlob]
		}
		if c.AfterBlob != "" {
			c.AfterSourceOnly = only[c.AfterBlob]
			c.AfterSize = sizes[c.AfterBlob]
		}
		if c.PatchBlob != "" {
			c.PatchSourceOnly = only[c.PatchBlob]
			c.PatchSize = sizes[c.PatchBlob]
		}
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if len(raw) > maxDeliverableManifest {
		return errors.New("deliverable manifest too large")
	}
	var existing string
	err = tx.QueryRow("SELECT payload FROM channel_deliverables WHERE id=?", d.ID).Scan(&existing)
	if err == nil {
		var prior Deliverable
		if json.Unmarshal([]byte(existing), &prior) != nil || prior.ChannelID != d.ChannelID || prior.TopicID != d.TopicID || prior.MessageID != d.MessageID || prior.Kind != d.Kind || prior.Version > d.Version || prior.CreatedAt != d.CreatedAt {
			return errors.New("deliverable identity conflict")
		}
		if prior.Version == d.Version {
			if existing == string(raw) {
				return nil
			}
			return errors.New("deliverable version conflict")
		}
		if prior.Status != "streaming" || d.Status == "streaming" || d.Version != prior.Version+1 {
			return errors.New("terminal deliverable is immutable")
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	var valid int
	if err = tx.QueryRow("SELECT count(*) FROM channel_messages m JOIN channel_topics t ON t.id=m.topic_id WHERE m.id=? AND m.channel_id=? AND m.topic_id=? AND t.channel_id=?", d.MessageID, d.ChannelID, d.TopicID, d.ChannelID).Scan(&valid); err != nil {
		return err
	}
	if valid != 1 {
		return sql.ErrNoRows
	}
	for h := range refs {
		if only[h] {
			continue
		}
		b, ok := blobs[h]
		if !ok {
			if _, e := readDeliverableContent(tx, d.ChannelID, d.TopicID, h); e == nil {
				continue
			}
			if err = tx.QueryRow("SELECT body FROM channel_deliverable_local WHERE topic_id=? AND hash=?", d.TopicID, h).Scan(&b); err != nil {
				return err
			}
		}
		parts := (len(b) + DeliverableChunkSize - 1) / DeliverableChunkSize
		if parts == 0 {
			parts = 1
		}
		for i := 0; i < parts; i++ {
			start := i * DeliverableChunkSize
			end := min(start+DeliverableChunkSize, len(b))
			key := deliverableDigest([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", d.ChannelID, d.TopicID, h, i)))
			if _, err = tx.Exec("INSERT OR IGNORE INTO channel_deliverable_chunks VALUES(?,?,?,?,?,?,?,?)", key, d.ChannelID, d.TopicID, h, i, parts, len(b), base64.StdEncoding.EncodeToString(b[start:end])); err != nil {
				return err
			}
		}
		if _, err = readDeliverableContent(tx, d.ChannelID, d.TopicID, h); err != nil {
			return err
		}
	}
	_, err = tx.Exec("INSERT INTO channel_deliverables(id,channel_id,topic_id,message_id,created_at,payload) VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload", d.ID, d.ChannelID, d.TopicID, d.MessageID, d.CreatedAt, string(raw))
	if err != nil {
		return err
	}
	return tx.Commit()
}

type deliverableQuery interface {
	Query(string, ...any) (*sql.Rows, error)
	Exec(string, ...any) (sql.Result, error)
}

func readDeliverableContent(q deliverableQuery, channel, topic, hash string) ([]byte, error) {
	rows, err := q.Query("SELECT part,parts,size,data FROM channel_deliverable_chunks WHERE channel_id=? AND topic_id=? AND hash=? ORDER BY part", channel, topic, hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []byte{}
	index, wantParts, wantSize := 0, 0, 0
	for rows.Next() {
		var part, parts, size int
		var raw string
		if err = rows.Scan(&part, &parts, &size, &raw); err != nil {
			return nil, err
		}
		if index == 0 {
			wantParts, wantSize = parts, size
		}
		if part != index || parts != wantParts || size != wantSize || size < 0 || size > MaxDeliverableBlob || parts < 1 || parts > max(1, (size+DeliverableChunkSize-1)/DeliverableChunkSize) || len(raw) > base64.StdEncoding.EncodedLen(DeliverableChunkSize) {
			return nil, ErrDeliverablePartial
		}
		b, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(out)+len(b) > wantSize {
			return nil, ErrDeliverablePartial
		}
		out = append(out, b...)
		index++
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if index == 0 || index != wantParts || len(out) != wantSize || deliverableDigest(out) != hash || deliverableSecret.Match(out) {
		return nil, ErrDeliverablePartial
	}
	rows.Close()
	if _, err = q.Exec("INSERT OR IGNORE INTO channel_deliverable_integrity VALUES(?,?)", topic, hash); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) Deliverables(channel, topic string, before int64, beforeID string, limit int) (DeliverableList, error) {
	return s.ListDeliverables(channel, topic, before, beforeID, limit, "turns", "", 0)
}
func (s *Store) ListDeliverables(channel, topic string, before int64, beforeID string, limit int, view, stageID string, messageID int64) (DeliverableList, error) {
	result := DeliverableList{Items: []Deliverable{}}
	if limit <= 0 {
		limit = 30
	}
	limit = min(limit, 100)
	if channel == "" {
		return result, sql.ErrNoRows
	}
	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var valid int
	if topic == "" {
		err = tx.QueryRow("SELECT count(*) FROM channels WHERE id=?", channel).Scan(&valid)
	} else {
		err = tx.QueryRow("SELECT count(*) FROM channel_topics WHERE id=? AND channel_id=?", topic, channel).Scan(&valid)
	}
	if err != nil {
		return result, err
	}
	if valid != 1 {
		return result, sql.ErrNoRows
	}
	query := deliveryStageQuery(view, stageID, messageID)
	rows, err := tx.Query(query, channel, topic, topic, stageID, stageID, messageID, messageID, before, before, before, beforeID, limit+1)

	if err != nil {
		return result, err
	}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return result, err
		}
		var d Deliverable
		if err = json.Unmarshal([]byte(raw), &d); err != nil {
			rows.Close()
			return result, err
		}
		result.Items = append(result.Items, d)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	size := 0
	for i, d := range result.Items {
		b, _ := json.Marshal(d)
		size += len(b)
		if size > 512<<10 && i > 0 {
			limit = i
			break
		}
	}
	if len(result.Items) > limit {
		result.Items = result.Items[:limit]
		last := result.Items[limit-1]
		result.NextBefore = last.CreatedAt
		result.NextID = last.ID
	}
	for i := range result.Items {
		d := &result.Items[i]
		if d.Kind == "stage" {
			if !snapshot.SafeAuditSummary(d.Title) {
				d.Title = "User request"
			}
			d.Title = brief(d.Title, 180)
			d.RequestTitle = d.Title
			if !snapshot.SafeAuditSummary(d.Summary) {
				d.Summary = ""
			}
			d.Summary = brief(d.Summary, 300)
			continue
		}
		d.SyncState = "available"
		if d.Status == "streaming" {
			d.SyncState = "partial"
		}
		for h := range deliverableHashes(*d) {
			if deliverableSourceOnly(*d, h) {
				continue
			}
			var verified bool
			if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_deliverable_integrity WHERE topic_id=? AND hash=?)", d.TopicID, h).Scan(&verified); err != nil || !verified {
				d.SyncState = "partial"
				break
			}
		}
		for _, a := range d.Artifacts {
			if a.SourceOnly {
				continue
			}
			var found bool
			e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_artifacts WHERE topic=? AND artifact=? AND version=? AND digest=? AND length(body)=?)", d.TopicID, a.ID, a.Version, a.Digest, a.Size).Scan(&found)
			if e != nil || !found {
				d.SyncState = "partial"
				break
			}
		}
		if d.Kind == "milestone" {
			for _, id := range d.ResultIDs {
				if strings.HasPrefix(id, "artifact:") {
					continue
				}
				var raw string
				if e := tx.QueryRow("SELECT payload FROM channel_deliverables WHERE id=? AND channel_id=? AND topic_id=?", id, d.ChannelID, d.TopicID).Scan(&raw); e != nil {
					d.SyncState = "partial"
					break
				}
				var selected Deliverable
				if json.Unmarshal([]byte(raw), &selected) != nil || selected.Status == "streaming" {
					d.SyncState = "partial"
					break
				}
				if deliverableHasSourceOnly(selected) && d.SyncState == "available" {
					d.SyncState = "source_only"
				}
				for h := range deliverableHashes(selected) {
					if deliverableSourceOnly(selected, h) {
						continue
					}
					var ok bool
					if e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_deliverable_integrity WHERE topic_id=? AND hash=?)", d.TopicID, h).Scan(&ok); e != nil || !ok {
						d.SyncState = "partial"
						break
					}
				}
			}
		}
		if d.SyncState == "available" && deliverableHasSourceOnly(*d) {
			d.SyncState = "source_only"
		}
		if d.SyncState == "available" {
			d.ReplicaCount = 1
			if s.meshNode.Load() != 0 && d.Kind != "milestone" && !strings.HasPrefix(d.ID, "artifact:") {
				d.ReplicaCount += s.deliverableReplicaCount(tx, *d)
				if d.ReplicaCount > 1 {
					d.SyncState = "replicated"
				}
			}
		}
	}
	if err = hydrateDeliveryTasks(tx, channel, topic, result.Items, messageID); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
func (s *Store) ReadDeliverableBlob(channel, topic, id, hash string, offset, limit int) (DeliverableBlob, error) {
	out := DeliverableBlob{Hash: hash, Data: []byte{}}
	if !validDeliverableHash(hash) || channel == "" || topic == "" || id == "" || offset < 0 {
		return out, sql.ErrNoRows
	}
	if limit <= 0 {
		limit = DeliverableChunkSize
	}
	limit = min(limit, DeliverableChunkSize)
	tx, err := s.db.Begin()
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var raw string
	if err = tx.QueryRow("SELECT payload FROM channel_deliverables WHERE id=? AND channel_id=? AND topic_id=?", id, channel, topic).Scan(&raw); err != nil {
		return out, err
	}
	var d Deliverable
	if err = json.Unmarshal([]byte(raw), &d); err != nil {
		return out, err
	}
	if !deliverableHashes(d)[hash] {
		return out, sql.ErrNoRows
	}
	var data []byte
	if deliverableSourceOnly(d, hash) {
		if d.SourceNode != int(s.meshNode.Load()) {
			return out, ErrDeliverableSourceOnly
		}
		if err = tx.QueryRow("SELECT body FROM channel_deliverable_local WHERE topic_id=? AND hash=?", topic, hash).Scan(&data); err != nil || deliverableDigest(data) != hash {
			return out, ErrDeliverableSourceOnly
		}
	} else {
		data, err = readDeliverableContent(tx, channel, topic, hash)
	}
	if err != nil {
		return out, err
	}
	if offset > len(data) {
		return out, errors.New("invalid offset")
	}
	end := min(offset+limit, len(data))
	out.Size = len(data)
	out.Offset = offset
	out.NextOffset = end
	out.Done = end == len(data)
	out.Data = data[offset:end]
	return out, tx.Commit()
}

// CreateDeliverableMilestone freezes an explicit same-topic result selection.
// Selection references are immutable even if a later turn is captured.
func (s *Store) CreateDeliverableMilestone(channel, topic, title, summary string, ids []string) (Deliverable, error) {
	d := Deliverable{ID: newID("milestone"), ChannelID: channel, TopicID: topic, Kind: "milestone", Title: strings.TrimSpace(title), Summary: summary, Status: "published", Coverage: "selected_results", CreatedAt: time.Now().UnixMilli(), Version: 1, Author: "用户", Node: fmt.Sprint(s.meshNode.Load()), Changes: []DeliverableChange{}, Artifacts: []DeliverableArtifact{}, Tests: []DeliverableTest{}, ResultIDs: []string{}}
	if channel == "" || topic == "" || d.Title == "" || len(title) > 512 || len(summary) > 8192 || len(ids) == 0 || len(ids) > 100 {
		return d, errors.New("invalid milestone")
	}
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	tx, err := s.db.Begin()
	if err != nil {
		return d, err
	}
	defer tx.Rollback()
	var valid int
	if err = tx.QueryRow("SELECT count(*) FROM channel_topics WHERE id=? AND channel_id=?", topic, channel).Scan(&valid); err != nil {
		return d, err
	}
	if valid != 1 {
		return d, sql.ErrNoRows
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		var raw string
		err = tx.QueryRow("SELECT payload FROM channel_deliverables WHERE id=? AND channel_id=? AND topic_id=?", id, channel, topic).Scan(&raw)
		if err == sql.ErrNoRows && strings.HasPrefix(id, "artifact:") {
			var a DeliverableArtifact
			var message int64
			_, e := fmt.Sscanf(id, "artifact:%d", &message)
			if e != nil || fmt.Sprintf("artifact:%d", message) != id {
				return d, sql.ErrNoRows
			}
			err = tx.QueryRow("SELECT a.artifact,a.version,a.name,a.mime,CASE WHEN a.source_only!=0 THEN a.body_size ELSE length(a.body) END,a.digest,a.message,a.source_only,a.source_node FROM channel_artifacts a JOIN channel_messages m ON m.id=a.message WHERE a.topic=? AND m.channel_id=? AND a.message=?", topic, channel, message).Scan(&a.ID, &a.Version, &a.Name, &a.Mime, &a.Size, &a.Digest, &a.MessageID, &a.SourceOnly, &a.SourceNode)
			if err != nil {
				return d, err
			}
			d.Artifacts = append(d.Artifacts, a)
		} else if err != nil {
			return d, err
		} else {
			var result Deliverable
			if json.Unmarshal([]byte(raw), &result) != nil || result.Kind == "milestone" || result.Status == "streaming" {
				return d, errors.New("invalid milestone result")
			}
			// Capture exact published artifact versions as dependencies of the phase.
			for h := range deliverableHashes(result) {
				if deliverableSourceOnly(result, h) {
					continue
				}
				var verified bool
				if e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_deliverable_integrity WHERE topic_id=? AND hash=?)", topic, h).Scan(&verified); e != nil || !verified {
					return d, ErrDeliverablePartial
				}
			}
			d.Artifacts = append(d.Artifacts, result.Artifacts...)
		}
		d.ResultIDs = append(d.ResultIDs, id)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return d, err
	}
	if len(raw) > maxDeliverableManifest {
		return d, errors.New("milestone too large")
	}
	_, err = tx.Exec("INSERT INTO channel_deliverables(id,channel_id,topic_id,message_id,created_at,payload) VALUES(?,?,?,?,?,?)", d.ID, channel, topic, 0, d.CreatedAt, string(raw))
	if err != nil {
		return d, err
	}
	if err = tx.Commit(); err != nil {
		return d, err
	}
	d.SyncState = "available"
	d.ReplicaCount = 1
	for _, a := range d.Artifacts {
		if _, _, err = s.Artifact(d.TopicID, a.ID, a.Version); err != nil {
			d.SyncState = "partial"
			d.ReplicaCount = 0
			break
		}
	}
	return d, nil
}

// RecoverDeliverables records an interrupted capture without fabricating file
// changes. A replica must never generate a version of another node's record.
func (s *Store) RecoverDeliverables() error {
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var mesh bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='mesh_identity')").Scan(&mesh); err != nil {
		return err
	}
	query := "SELECT id,payload FROM channel_deliverables WHERE json_extract(payload,'$.status')='streaming'"
	if mesh {
		query += " AND channel_id IN(SELECT channel FROM mesh_owner WHERE node=(SELECT node FROM mesh_identity))"
	}
	rows, err := tx.Query(query)
	if err != nil {
		return err
	}
	type pending struct {
		id string
		d  Deliverable
	}
	var pendingRows []pending
	for rows.Next() {
		var p pending
		var payload string
		if err = rows.Scan(&p.id, &payload); err != nil {
			rows.Close()
			return err
		}
		if err = json.Unmarshal([]byte(payload), &p.d); err != nil {
			rows.Close()
			return err
		}
		pendingRows = append(pendingRows, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, p := range pendingRows {
		p.d.Status = "cancelled"
		if p.d.Kind == "stage" {
			p.d.TaskStatus = "cancelled"
			p.d.RuntimeMembers = nil
		}
		p.d.Coverage = "baseline_unavailable"
		p.d.Version++
		raw, err := json.Marshal(p.d)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE channel_deliverables SET payload=? WHERE id=?", string(raw), p.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type deliverableObservation struct {
	seen     time.Time
	progress map[int]int64
	complete bool
}

func (m *MeshStore) ObserveDeliverableReplica(peer int, progress map[int]int64, ready, complete bool) {
	if peer <= 0 || peer == m.Node {
		return
	}
	s := m.store
	s.deliverableAckMu.Lock()
	defer s.deliverableAckMu.Unlock()
	if s.deliverableAcks == nil {
		s.deliverableAcks = map[int]deliverableObservation{}
	}
	if !ready {
		delete(s.deliverableAcks, peer)
		return
	}
	copyProgress := map[int]int64{}
	for o, seq := range progress {
		copyProgress[o] = seq
	}
	s.deliverableAcks[peer] = deliverableObservation{time.Now(), copyProgress, complete}
}
func (s *Store) deliverableReplicaCount(tx *sql.Tx, d Deliverable) int {
	frontier := map[int]int64{}
	add := func(entity, key string) bool {
		var origin int
		var seq int64
		if err := tx.QueryRow("SELECT origin,seq FROM mesh_log WHERE entity=? AND ref=? AND body IS NOT NULL ORDER BY clock DESC,origin DESC LIMIT 1", entity, key).Scan(&origin, &seq); err != nil {
			return false
		}
		frontier[origin] = max(frontier[origin], seq)
		return true
	}
	if !add("channel_deliverables", d.ID) {
		return 0
	}
	for hash := range deliverableHashes(d) {
		rows, err := tx.Query("SELECT id FROM channel_deliverable_chunks WHERE topic_id=? AND hash=?", d.TopicID, hash)
		if err != nil {
			return 0
		}
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) != nil {
				rows.Close()
				return 0
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil || len(ids) == 0 {
			return 0
		}
		for _, id := range ids {
			if !add("channel_deliverable_chunks", id) {
				return 0
			}
		}
	}
	for _, a := range d.Artifacts {
		if a.MessageID <= 0 || !add("channel_artifacts", fmt.Sprint(a.MessageID)) {
			return 0
		}
	}
	s.deliverableAckMu.Lock()
	defer s.deliverableAckMu.Unlock()
	n := 0
	for _, obs := range s.deliverableAcks {
		if time.Since(obs.seen) > 30*time.Second || (len(d.Artifacts) > 0 && !obs.complete) {
			continue
		}
		ok := true
		for origin, seq := range frontier {
			if obs.progress[origin] < seq {
				ok = false
				break
			}
		}
		if ok {
			n++
		}
	}
	return n
}

func validateDeliverableMeshRow(table string, row map[string]any) error {
	str := func(k string) string { v, _ := row[k].(string); return v }
	num := func(k string) int64 { v, _ := row[k].(int64); return v }
	channel, topic := str("channel_id"), str("topic_id")
	if channel == "" || topic == "" {
		return errors.New("invalid deliverable scope")
	}
	if table == "channel_deliverables" {
		raw := str("payload")
		var d Deliverable
		if len(raw) > maxDeliverableManifest || json.Unmarshal([]byte(raw), &d) != nil || d.ChannelID != channel || d.TopicID != topic || d.ID != str("id") || d.MessageID != num("message_id") || d.CreatedAt != num("created_at") || d.Version < 1 || d.ReplicaCount != 0 || d.SyncState != "" {
			return errors.New("invalid deliverable manifest")
		}
		for h := range deliverableHashes(d) {
			if !validDeliverableHash(h) {
				return errors.New("invalid deliverable hash")
			}
		}
		return nil
	}
	h := str("hash")
	part, parts, size := num("part"), num("parts"), num("size")
	if !validDeliverableHash(h) || part < 0 || part >= parts || size < 0 || size > MaxReplicatedDeliverableBlob || parts != max(1, (size+DeliverableChunkSize-1)/DeliverableChunkSize) || str("id") != deliverableDigest([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", channel, topic, h, part))) {
		return errors.New("invalid deliverable chunk")
	}
	raw := str("data")
	if len(raw) > base64.StdEncoding.EncodedLen(DeliverableChunkSize) {
		return errors.New("invalid deliverable chunk length")
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || int64(len(b)) != min(int64(DeliverableChunkSize), size-part*DeliverableChunkSize) || deliverableSecret.Match(b) {
		return errors.New("invalid deliverable chunk content")
	}
	return nil
}

func deliverableSourceOnly(d Deliverable, h string) bool {
	for _, c := range d.Changes {
		if c.BeforeBlob == h && c.BeforeSourceOnly || c.AfterBlob == h && c.AfterSourceOnly || c.PatchBlob == h && c.PatchSourceOnly {
			return true
		}
	}
	return false
}
func deliverableHasSourceOnly(d Deliverable) bool {
	for _, a := range d.Artifacts {
		if a.SourceOnly {
			return true
		}
	}
	for h := range deliverableHashes(d) {
		if deliverableSourceOnly(d, h) {
			return true
		}
	}
	return false
}

// ReadArtifactChunk is explicit scoped access to one immutable artifact
// version. Source-only bytes never enter the replication journal.
func (s *Store) ReadArtifactChunk(channel, topic string, id int64, version int, hash string, offset, limit int) (DeliverableBlob, error) {
	out := DeliverableBlob{Hash: hash, Data: []byte{}}
	if channel == "" || topic == "" || id <= 0 || version <= 0 || !validDeliverableHash(hash) || offset < 0 {
		return out, sql.ErrNoRows
	}
	top, err := s.GetTopic(topic)
	if err != nil || top.ChannelID != channel {
		return out, sql.ErrNoRows
	}
	a, b, err := s.Artifact(topic, id, version)
	if errors.Is(err, ErrArtifactSourceOnly) {
		return out, ErrDeliverableSourceOnly
	}
	if err != nil {
		return out, err
	}
	if a.Digest != hash {
		return out, sql.ErrNoRows
	}
	if offset > len(b) {
		return out, errors.New("invalid offset")
	}
	if limit <= 0 {
		limit = DeliverableChunkSize
	}
	limit = min(limit, DeliverableChunkSize)
	end := min(offset+limit, len(b))
	out.Size = len(b)
	out.Offset = offset
	out.NextOffset = end
	out.Data = b[offset:end]
	out.Done = end == len(b)
	return out, nil
}
