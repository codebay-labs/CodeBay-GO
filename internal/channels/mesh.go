package channels

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Only replicate collaboration records. Execution leases, provider sessions,
// credentials and external integrations belong to the execution host.
var meshTables = []string{"mesh_projects", "member_profiles", "channels", "channel_topics", "channel_members", "channel_policies", "channel_messages", "channel_artifacts", "channel_knowledge", "channel_topic_archives", "channel_deliverable_chunks", "channel_deliverables"}

type MeshEvent struct {
	Origin     int
	Seq, Clock int64
	Table, Key string
	Row        json.RawMessage
	Omitted    bool   `json:",omitempty"`
	Digest     string `json:",omitempty"`
}
type MeshPage struct {
	Progress        map[int]int64
	Cursor          int64
	Events          []MeshEvent
	Hydrations      []MeshEvent `json:",omitempty"`
	ReceiptVersion  int         `json:",omitempty"`
	Ready           bool        `json:",omitempty"`
	HistoryCutoff   int64       `json:",omitempty"`
	HistoryComplete bool        `json:",omitempty"`
}
type meshTable struct {
	key, insert string
	columns     []string
}
type MeshStore struct {
	store     *Store
	tables    map[string]meshTable
	Node      int
	Workspace string
}

const MeshDefaultHistoryDays = 7

// EnableMesh seeds an existing workspace exactly once. Slot 1 owns legacy
// numeric IDs. New IDs use the low eight bits for a permanent node slot.
func (s *Store) EnableMesh(workspace string, node int) (*MeshStore, error) {
	return s.EnableMeshWithHistory(workspace, node, MeshDefaultHistoryDays)
}

// EnableMeshWithHistory bounds the initial legacy import, not the ongoing
// mutation log. It never rewrites an already assigned origin sequence and
// therefore does not retrospectively shrink an existing full-log workspace.
func (s *Store) EnableMeshWithHistory(workspace string, node, historyDays int) (*MeshStore, error) {
	if historyDays < 1 || historyDays > 3650 {
		return nil, errors.New("invalid mesh history days")
	}
	cutoff := time.Now().AddDate(0, 0, -historyDays).UnixMilli()
	s.meshMu.Lock()
	defer s.meshMu.Unlock()
	if workspace == "" || node < 1 || node > 255 {
		return nil, errors.New("invalid mesh identity")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS mesh_identity(workspace TEXT PRIMARY KEY,node INTEGER,clock INTEGER,seq INTEGER,applying INTEGER);
 CREATE TABLE IF NOT EXISTS mesh_log(offset INTEGER PRIMARY KEY,origin INTEGER,seq INTEGER,clock INTEGER,entity TEXT,ref TEXT,body TEXT,UNIQUE(origin,seq));
 CREATE INDEX IF NOT EXISTS mesh_by_row ON mesh_log(entity,ref,clock DESC,origin DESC);
 CREATE TABLE IF NOT EXISTS mesh_frontier(origin INTEGER PRIMARY KEY,seq INTEGER NOT NULL);
 CREATE TRIGGER IF NOT EXISTS mesh_advance AFTER INSERT ON mesh_log BEGIN
 INSERT INTO mesh_frontier VALUES(NEW.origin,NEW.seq) ON CONFLICT(origin) DO UPDATE SET seq=excluded.seq;
 END;
 CREATE TABLE IF NOT EXISTS mesh_cursor(peer INTEGER PRIMARY KEY,position INTEGER);
 CREATE TABLE IF NOT EXISTS mesh_projects(node INTEGER PRIMARY KEY,names TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS mesh_owner(channel TEXT PRIMARY KEY,node INTEGER);
 CREATE TABLE IF NOT EXISTS mesh_seed_policy(cutoff_ms INTEGER NOT NULL,days INTEGER NOT NULL);
 CREATE TRIGGER IF NOT EXISTS mesh_seen AFTER INSERT ON mesh_log WHEN NEW.entity='channels' AND NEW.body IS NOT NULL
 BEGIN INSERT OR IGNORE INTO mesh_owner VALUES(NEW.ref,NEW.origin); END;`)
	if err != nil {
		return nil, err
	}
	if err := migrateMeshSnapshot(tx); err != nil {
		return nil, err
	}
	var id string
	var slot int
	err = tx.QueryRow("SELECT workspace,node FROM mesh_identity").Scan(&id, &slot)
	seed := err == sql.ErrNoRows
	if seed {
		var count int
		if err = tx.QueryRow("SELECT count(*) FROM channel_messages").Scan(&count); err != nil {
			return nil, err
		}
		if node != 1 && count != 0 {
			return nil, errors.New("only the initial node may import legacy message history")
		}
		if _, err = tx.Exec("INSERT INTO mesh_identity VALUES(?,?,0,0,0)", workspace, node); err != nil {
			return nil, err
		}
		if node > 1 {
			if _, err = tx.Exec("INSERT INTO mesh_join_state VALUES('candidate')"); err != nil {
				return nil, err
			}
		}
		if _, err = tx.Exec("INSERT INTO mesh_seed_policy VALUES(?,?)", cutoff, historyDays); err != nil {
			return nil, err
		}
		// A standalone legacy database has no assigned journal identities yet.
		// Preserve its exact large bytes locally and seed only metadata, avoiding
		// a newly introduced large historical transfer.
		if _, err = tx.Exec("INSERT OR IGNORE INTO channel_artifact_local(message,body) SELECT message,body FROM channel_artifacts WHERE source_only=0 AND length(body)>?", MaxReplicatedArtifact); err != nil {
			return nil, err
		}
		if _, err = tx.Exec("UPDATE channel_artifacts SET source_only=1,source_node=?,body_size=length(body),body=X'' WHERE source_only=0 AND length(body)>?", node, MaxReplicatedArtifact); err != nil {
			return nil, err
		}
		if _, err = tx.Exec("UPDATE channel_artifacts SET source_node=? WHERE source_only!=0 AND source_node=0", node); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(`UPDATE channel_deliverables SET payload=json_set(payload,'$.source_node',?,'$.artifacts',json(coalesce((SELECT json_group_array(json(CASE WHEN a.source_only!=0 THEN json_set(j.value,'$.source_only',json('true'),'$.source_node',a.source_node,'$.size',a.body_size) ELSE j.value END)) FROM json_each(payload,'$.artifacts') j LEFT JOIN channel_artifacts a ON a.topic=channel_deliverables.topic_id AND a.artifact=json_extract(j.value,'$.id') AND a.version=json_extract(j.value,'$.version')),'[]'))) WHERE coalesce(json_extract(payload,'$.source_node'),0)=0`, node); err != nil {
			return nil, err
		}
		if _, err = tx.Exec("CREATE TEMP TABLE mesh_seed_keep(id INTEGER PRIMARY KEY)"); err != nil {
			return nil, err
		}
		roots := `SELECT id FROM channel_messages WHERE created_at>=? OR status='streaming'
 UNION SELECT parent_msg_id FROM channel_topics WHERE parent_msg_id>0
 UNION SELECT source_msg_id FROM channel_knowledge WHERE source_msg_id>0
 UNION SELECT message_id FROM channel_deliverables WHERE message_id>0
 UNION SELECT a.message FROM channel_artifacts a JOIN channel_deliverables d ON d.topic_id=a.topic JOIN json_each(d.payload,'$.artifacts') j ON a.artifact=json_extract(j.value,'$.id') AND a.version=json_extract(j.value,'$.version')`
		if _, err = tx.Exec("INSERT INTO mesh_seed_keep "+meshMessageClosure(roots), cutoff); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else if id != workspace || slot != node {
		return nil, errors.New("mesh identity mismatch")
	}
	m := &MeshStore{s, make(map[string]meshTable), node, workspace}
	for _, name := range meshTables {
		if err = m.install(tx, name, seed, cutoff); err != nil {
			return nil, fmt.Errorf("mesh %s: %w", name, err)
		}
	}
	if seed {
		if _, err = tx.Exec("DROP TABLE mesh_seed_keep"); err != nil {
			return nil, err
		}
	}
	if err = m.installJoinGuards(tx); err != nil {
		return nil, err
	}
	if err = m.installHistoryDependencies(tx); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	s.meshNode.Store(int32(node))
	return m, nil
}

func (m *MeshStore) install(tx *sql.Tx, name string, seed bool, cutoff int64) error {
	rows, err := tx.Query("SELECT name,pk FROM pragma_table_info(?) ORDER BY name", name)
	if err != nil {
		return err
	}
	var t meshTable
	var cols, values, sets, marks []string
	for rows.Next() {
		var col string
		var pk int
		if err = rows.Scan(&col, &pk); err != nil {
			rows.Close()
			return err
		}
		if col == "session_id" || col == "last_seen_msg_id" {
			continue
		}
		if pk > 0 {
			t.key = col
		} else {
			sets = append(sets, col+"=excluded."+col)
		}
		cols = append(cols, col)
		v := "NEW." + col
		if name == "channel_artifacts" && col == "body" {
			v = "hex(" + v + ")"
		}
		values = append(values, v)
		marks = append(marks, "?")
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if t.key == "" {
		return errors.New("missing primary key")
	}
	t.columns = cols
	t.insert = "INSERT INTO " + name + "(" + strings.Join(cols, ",") + ") VALUES(" + strings.Join(marks, ",") + ") ON CONFLICT(" + t.key + ") DO UPDATE SET " + strings.Join(sets, ",")
	m.tables[name] = t
	body := "json_array(" + strings.Join(values, ",") + ")"
	if seed {
		// Row numbers and event counters advance in the same transaction.
		q := fmt.Sprintf(`INSERT INTO mesh_log(origin,seq,clock,entity,ref,body)
 SELECT node,seq+n,clock+n,'%s',ref,payload FROM mesh_identity CROSS JOIN
 (SELECT row_number() OVER (ORDER BY %s) n,cast(%s AS TEXT) ref,%s payload FROM %s %s) ORDER BY n;
 UPDATE mesh_identity SET seq=seq+changes(),clock=clock+changes();`, name, t.key, t.key, strings.ReplaceAll(body, "NEW.", ""), name, meshSeedFilter(name))
		var args []any
		if name == "channel_topic_archives" {
			args = append(args, cutoff)
		}
		if _, err = tx.Exec(q, args...); err != nil {
			return err
		}
	}
	for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
		ref, payload, guard := "NEW."+t.key, body, ""
		if op == "DELETE" {
			ref = "OLD." + t.key
			payload = "NULL"
		}
		if op == "UPDATE" {
			// Avoid journaling a full response for every streaming token.
			guard = " AND " + body + " IS NOT " + strings.ReplaceAll(body, "NEW.", "OLD.")
			if name == "channel_messages" {
				guard += " AND (NEW.status!='streaming' OR OLD.status!='streaming')"
			}
		}
		trigger := "mesh_" + name + "_" + op
		q := fmt.Sprintf(`DROP TRIGGER IF EXISTS %s; CREATE TRIGGER %s AFTER %s ON %s
 WHEN (SELECT applying FROM mesh_identity)=0%s BEGIN
 UPDATE mesh_identity SET seq=seq+1,clock=clock+1;
 INSERT INTO mesh_log(origin,seq,clock,entity,ref,body) SELECT node,seq,clock,'%s',cast(%s AS TEXT),%s FROM mesh_identity;
 END;`, trigger, trigger, op, name, guard, name, ref, payload)
		if _, err = tx.Exec(q); err != nil {
			return err
		}
	}
	guard := "mesh_immutable_" + name
	_, err = tx.Exec(fmt.Sprintf(`DROP TRIGGER IF EXISTS %[1]s; CREATE TRIGGER %[1]s BEFORE INSERT ON %[2]s
 WHEN (SELECT applying FROM mesh_identity)=0 AND EXISTS(SELECT 1 FROM mesh_log WHERE entity='%[2]s' AND ref=cast(NEW.%[3]s AS TEXT) AND body IS NULL AND omitted=0)
 BEGIN SELECT RAISE(ABORT,'deleted mesh identity'); END;`, guard, name, t.key))
	return err
}

func (s *Store) messageIDExpr() string {
	n := s.meshNode.Load()
	if n == 0 {
		return "NULL"
	}
	// Advance past imported IDs even with clock regression and multiple writes per millisecond.
	return fmt.Sprintf("(max(unixepoch('subsec')*1000,coalesce((SELECT seq/256+1 FROM sqlite_sequence WHERE name='channel_messages'),1)) >> 0)*256+%d", n)
}

func (m *MeshStore) Progress() (map[int]int64, error) {
	rows, err := m.store.db.Query("SELECT origin,seq FROM mesh_frontier")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]int64{}
	for rows.Next() {
		var n int
		var seq int64
		if err = rows.Scan(&n, &seq); err != nil {
			return nil, err
		}
		out[n] = seq
	}
	return out, rows.Err()
}
func (m *MeshStore) Cursor(peer int) (int64, error) {
	var pos int64
	err := m.store.db.QueryRow("SELECT coalesce((SELECT position FROM mesh_cursor WHERE peer=?),0)", peer).Scan(&pos)
	return pos, err
}
func (m *MeshStore) Page(after int64) (MeshPage, error) {
	p := MeshPage{Cursor: after}
	rows, err := m.store.db.Query("SELECT offset,origin,seq,clock,entity,ref,body,omitted,digest FROM mesh_log WHERE offset>? ORDER BY offset LIMIT 128", after)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	size := 0
	for rows.Next() {
		var e MeshEvent
		var body []byte
		if err = rows.Scan(&p.Cursor, &e.Origin, &e.Seq, &e.Clock, &e.Table, &e.Key, &body, &e.Omitted, &e.Digest); err != nil {
			return p, err
		}
		if !e.Omitted {
			e.Row = body
		}
		p.Events = append(p.Events, e)
		size += len(body)
		if size >= 512<<10 {
			break
		}
	}
	return p, rows.Err()
}

func (m *MeshStore) Apply(peer int, after int64, p MeshPage) (bool, error) {
	if peer < 1 || peer > 255 || peer == m.Node || after < 0 || p.Cursor < after || p.Cursor != after+int64(len(p.Events)) || len(p.Events) > 128 || len(p.Hydrations) > 8192 {
		return false, errors.New("invalid mesh page")
	}
	tx, err := m.store.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE mesh_identity SET applying=1"); err != nil {
		return false, err
	}
	var current int64
	if err = tx.QueryRow("SELECT coalesce((SELECT position FROM mesh_cursor WHERE peer=?),0)", peer).Scan(&current); err != nil {
		return false, err
	}
	if current != after {
		return false, errors.New("stale mesh page")
	}
	changed := false
	for _, e := range p.Hydrations {
		ok, err := m.hydrate(tx, e)
		if err != nil {
			return false, err
		}
		changed = changed || ok
	}
	for _, e := range p.Events {
		ok, err := m.merge(tx, e)
		if err != nil {
			return false, fmt.Errorf("mesh %s %d/%d: %w", e.Table, e.Origin, e.Seq, err)
		}
		changed = changed || ok
	}
	if _, err = tx.Exec("UPDATE mesh_identity SET applying=0"); err != nil {
		return false, err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO mesh_cursor VALUES(?,?)", peer, p.Cursor); err != nil {
		return false, err
	}
	return changed, tx.Commit()
}

func (m *MeshStore) merge(tx *sql.Tx, e MeshEvent) (bool, error) { return m.mergeEvent(tx, e, false) }

func (m *MeshStore) mergeEvent(tx *sql.Tx, e MeshEvent, bootstrap bool) (bool, error) {
	_, ok := m.tables[e.Table]
	if !ok || e.Origin < 1 || e.Origin > 255 || e.Seq < 1 || e.Clock < e.Seq || e.Key == "" {
		return false, errors.New("invalid event")
	}
	if err := validateMeshReceipt(e); err != nil {
		return false, err
	}
	if e.Table == "mesh_projects" && e.Key != strconv.Itoa(e.Origin) {
		return false, errors.New("invalid project owner")
	}
	var seq int64
	if err := tx.QueryRow("SELECT coalesce((SELECT seq FROM mesh_frontier WHERE origin=?),0)", e.Origin).Scan(&seq); err != nil {
		return false, err
	}
	if e.Seq <= seq {
		// Replays from another peer must describe the exact same origin event.
		// Detect a reused node identity or corrupted journal instead of silently
		// allowing divergent data under the same frontier.
		var clock int64
		var entity, ref string
		var body []byte
		var omitted bool
		var digest string
		if err := tx.QueryRow("SELECT clock,entity,ref,body,omitted,digest FROM mesh_log WHERE origin=? AND seq=?", e.Origin, e.Seq).Scan(&clock, &entity, &ref, &body, &omitted, &digest); err != nil {
			return false, err
		}
		if clock != e.Clock || entity != e.Table || ref != e.Key || !sameMeshEventBody(body, omitted, digest, e) {
			return false, errors.New("conflicting replay for origin event")
		}
		return false, nil
	}
	if e.Origin == m.Node || seq+1 != e.Seq {
		return false, errors.New("non-contiguous origin")
	}
	if !bootstrap && !e.Omitted {
		if err := m.requireHydrated(tx, e); err != nil {
			return false, err
		}
	}
	if e.Omitted && !bootstrap {
		return false, ErrMeshHistoryUnavailable
	}
	var body any
	if e.Omitted {
		body = meshReceiptSentinel
	}
	if !meshDeleted(e) && !e.Omitted {
		body = string(e.Row)
	}
	if _, err := tx.Exec("INSERT INTO mesh_log(origin,seq,clock,entity,ref,body,omitted,digest) VALUES(?,?,?,?,?,?,?,?)", e.Origin, e.Seq, e.Clock, e.Table, e.Key, body, e.Omitted, e.Digest); err != nil {
		return false, err
	}
	if _, err := tx.Exec("UPDATE mesh_identity SET clock=max(clock,?)", e.Clock); err != nil {
		return false, err
	}
	if e.Omitted {
		return false, nil
	}
	return m.materialize(tx, e)
}

func (m *MeshStore) materialize(tx *sql.Tx, e MeshEvent) (bool, error) {
	t := m.tables[e.Table]
	del := meshDeleted(e)
	if !del {
		var skip bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM mesh_log WHERE entity=? AND ref=? AND ((body IS NULL AND omitted=0) OR (clock,origin)>(?,?)))", e.Table, e.Key, e.Clock, e.Origin).Scan(&skip); err != nil {
			return false, err
		}
		if skip {
			return false, nil
		}
	}
	if del {
		// Messages predate topic foreign keys. Concurrent offline messages must
		// disappear on every replica when the containing topic is deleted.
		if e.Table == "member_profiles" {
			// Keep linked records, but never let a concurrent update restore a
			// reference to a permanently deleted profile.
			if _, err := tx.Exec("UPDATE channel_members SET profile_id='',overrides_json='{}' WHERE profile_id=?", e.Key); err != nil {
				return false, err
			}
			if _, err := tx.Exec("UPDATE channels SET dm_profile_id='' WHERE dm_profile_id=?", e.Key); err != nil {
				return false, err
			}
		}
		if e.Table == "channel_topics" {
			if _, err := tx.Exec("DELETE FROM channel_messages WHERE topic_id=?", e.Key); err != nil {
				return false, err
			}
		}
		_, err := tx.Exec("DELETE FROM "+e.Table+" WHERE "+t.key+"=?", e.Key)
		return true, err
	}
	fields := meshEventFields(e, t)
	if len(fields) != len(t.columns) {
		return false, errors.New("incompatible mesh schema")
	}
	args := make([]any, len(fields))
	profileDeleted := false
	for i, col := range t.columns {
		var v any
		if len(fields[i]) > 0 && fields[i][0] == '"' {
			var s string
			if err := json.Unmarshal(fields[i], &s); err != nil {
				return false, err
			}
			v = s
			if e.Table == "channel_artifacts" && col == "body" {
				b, err := hex.DecodeString(s)
				if err != nil {
					return false, err
				}
				v = b
			}
		} else {
			n, err := strconv.ParseInt(string(fields[i]), 10, 64)
			if err != nil {
				return false, err
			}
			v = n
		}
		if col == t.key && fmt.Sprint(v) != e.Key {
			return false, errors.New("invalid event key")
		}
		if e.Table != "channel_topic_archives" && (col == "channel_id" || col == "topic_id" || col == "message" || (col == "topic" && e.Table == "channel_artifacts")) {
			parent := map[string]string{"channel_id": "channels", "topic_id": "channel_topics", "message": "channel_messages", "topic": "channel_topics"}[col]
			var removed bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM mesh_log WHERE entity=? AND ref=? AND body IS NULL AND omitted=0)", parent, fmt.Sprint(v)).Scan(&removed); err != nil {
				return false, err
			}
			if removed {
				return false, nil
			}
		}
		if (col == "profile_id" || col == "dm_profile_id") && v != "" {
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM mesh_log WHERE entity='member_profiles' AND ref=? AND body IS NULL AND omitted=0)", v).Scan(&profileDeleted); err != nil {
				return false, err
			}
			if profileDeleted {
				v = ""
			}
		}
		args[i] = v
	}
	if profileDeleted && e.Table == "channel_members" {
		for i, col := range t.columns {
			if col == "overrides_json" {
				args[i] = "{}"
			}
		}
	}
	if e.Table == "channel_artifacts" {
		var sourceOnly, sourceNode, size int64
		var body []byte
		for i, col := range t.columns {
			switch col {
			case "source_only":
				sourceOnly, _ = args[i].(int64)
			case "source_node":
				sourceNode, _ = args[i].(int64)
			case "body_size":
				size, _ = args[i].(int64)
			case "body":
				body, _ = args[i].([]byte)
			}
		}
		if sourceOnly != 0 && (sourceOnly != 1 || sourceNode < 1 || sourceNode > 255 || int(sourceNode) != e.Origin || size <= 0 || len(body) != 0) {
			return false, errors.New("invalid source-only artifact")
		}
	}
	if e.Table == "channel_deliverables" || e.Table == "channel_deliverable_chunks" {
		fieldsMap := map[string]any{}
		for i, col := range t.columns {
			fieldsMap[col] = args[i]
		}
		if err := validateDeliverableMeshRow(e.Table, fieldsMap); err != nil {
			return false, err
		}
	}
	_, err := tx.Exec(t.insert, args...)
	if err == nil && e.Table == "channel_deliverable_chunks" {
		var channel, topic, hash string
		var parts, count int
		err = tx.QueryRow("SELECT channel_id,topic_id,hash,parts FROM channel_deliverable_chunks WHERE id=?", e.Key).Scan(&channel, &topic, &hash, &parts)
		if err == nil {
			err = tx.QueryRow("SELECT count(*) FROM channel_deliverable_chunks WHERE channel_id=? AND topic_id=? AND hash=?", channel, topic, hash).Scan(&count)
		}
		if err == nil && count == parts {
			_, err = readDeliverableContent(tx, channel, topic, hash)
		}
	}
	return true, err
}

// JSON transport may use a different escaping of the same text. Decode with
// exact numbers to compare journal events without lossy float conversion.
func equalMeshRows(a, b []byte) bool {
	decode := func(raw []byte) (any, error) {
		if len(raw) == 0 {
			return nil, nil
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var v any
		err := d.Decode(&v)
		return v, err
	}
	x, ex := decode(a)
	y, ey := decode(b)
	return ex == nil && ey == nil && reflect.DeepEqual(x, y)
}

func (s *Store) MeshEnabled() bool { return s.meshNode.Load() != 0 }

func (s *Store) MeshOwner(channel string) (int, error) {
	if s.meshNode.Load() == 0 {
		return 0, nil
	}
	var owner int
	err := s.db.QueryRow("SELECT node FROM mesh_owner JOIN channels ON channels.id=mesh_owner.channel WHERE channel=?", channel).Scan(&owner)
	return owner, err
}

func (s *Store) RequireExecutionOwner(channel string) error {
	node := int(s.meshNode.Load())
	if node == 0 {
		return nil
	}
	owner, err := s.MeshOwner(channel)
	if err != nil {
		return err
	}
	if owner != node {
		return errors.New("channel execution belongs to another mesh node")
	}
	return nil
}

// PublishProjects exposes display names only, never paths, bookmarks or mounts.
func (m *MeshStore) PublishProjects(names []string) error {
	raw, err := json.Marshal(names)
	if err != nil {
		return err
	}
	_, err = m.store.db.Exec("INSERT INTO mesh_projects VALUES(?,?) ON CONFLICT(node) DO UPDATE SET names=excluded.names WHERE names!=excluded.names", m.Node, string(raw))
	return err
}
func (m *MeshStore) ProjectNames() ([]string, error) {
	rows, err := m.store.db.Query("SELECT names FROM mesh_projects ORDER BY node")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var raw string
		var batch []string
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &batch); err != nil {
			return nil, err
		}
		names = append(names, batch...)
	}
	return names, rows.Err()
}

func (s *Store) CheckMeshJoin() error {
	var has bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_messages)").Scan(&has); err != nil {
		return err
	}
	if has {
		return errors.New("existing message history")
	}
	return nil
}

// requireExecutionOwner retains the Hub's internal owner check.
func (s *Store) requireExecutionOwner(channel string) error { return s.RequireExecutionOwner(channel) }

// RequireExecutionTarget checks the actual topic and member bindings on a mesh.
// The caller cannot substitute a locally owned channel ID for a foreign topic.
func (s *Store) RequireExecutionTarget(channel, topic, member string) error {
	if !s.MeshEnabled() {
		return nil
	}
	if topic != "" {
		t, err := s.GetTopic(topic)
		if err != nil {
			return err
		}
		if channel != "" && channel != t.ChannelID {
			return ErrNotFound
		}
		channel = t.ChannelID
	}
	if member != "" {
		m, err := s.GetMember(member)
		if err != nil {
			return err
		}
		if channel != "" && channel != m.ChannelID {
			return ErrNotFound
		}
		channel = m.ChannelID
	}
	return s.RequireExecutionOwner(channel)
}

// ReconcileMeshRuntime runs after a committed replication page. It never starts
// a turn; it only invalidates existing local attempts whose controlling records
// have disappeared, been disabled, or moved. This preserves the single-owner
// execution contract when a different replica edits collaboration data offline.
func (h *Hub) ReconcileMeshRuntime() {
	defer h.refreshStages()
	if h == nil || h.store == nil || !h.store.MeshEnabled() {
		return
	}
	type target struct{ channel, topic, member string }
	var closed []target
	h.mu.Lock()
	cache := map[string]Channel{}
	for key, live := range h.live {
		channel, topic, member, ok := ParseSessionKey(key)
		if !ok {
			continue
		}
		ch, cached := cache[channel]
		if !cached {
			var err error
			ch, err = h.store.GetChannel(channel)
			if err != nil && !errors.Is(err, ErrNotFound) {
				continue
			}
			cache[channel] = ch
		}
		top, hasTopic := ch.TopicByID(topic)
		mem, hasMember := ch.MemberByID(member)
		invalid := ch.ID == "" || !hasTopic || !hasMember || !mem.Enabled
		if !invalid {
			invalid = (live.sessionAgent != "" && live.sessionAgent != mem.AgentKind) ||
				(live.sessionEndpoint != "" && live.sessionEndpoint != hostDirKey(mem.Remote, top.EffectiveWorkDir(mem))) ||
				(live.hasActiveSession && ch.Collaboration.scope().tighterThan(live.scope))
		}
		if !invalid && live.activeMsgID != 0 {
			msg, err := h.store.GetMessage(live.activeMsgID)
			invalid = errors.Is(err, ErrNotFound) || (err == nil && msg.Status != MessageStreaming)
		}
		if !invalid {
			continue
		}
		h.markStageCancelledLocked(live)
		text, tools, dirty := snapshotCancelPayloadLocked(live)
		stopStreamFlushLocked(live)
		h.releaseMemberWorkspaceLocked(live)
		if live.activeMsgID != 0 {
			if dirty {
				_ = h.store.updateStream(live.activeMsgID, text, tools)
			}
			_ = h.finalizeCancelledMessage(topic, live.activeMsgID)
		}
		h.abandonTurnAuditLocked(live)
		delete(h.live, key)
		if !hasTopic {
			delete(h.paused, topic)
			delete(h.autoTitles, topic)
		}
		closed = append(closed, target{channel, topic, member})
	}
	h.mu.Unlock()
	for _, t := range closed {
		if h.driver != nil {
			h.driver.CloseMember(t.channel, t.topic, t.member)
		}
		h.notifyReason(t.channel, t.topic, protocol.ReasonReset)
	}
}

// Decode the old artifact row shape without rewriting historical origin events.
func meshEventFields(e MeshEvent, t meshTable) []json.RawMessage {
	var fields []json.RawMessage
	if json.Unmarshal(e.Row, &fields) != nil {
		return nil
	}
	if e.Table != "channel_artifacts" || len(fields) == len(t.columns) {
		return fields
	}
	if len(fields) != len(t.columns)-3 {
		return nil
	}
	out := make([]json.RawMessage, 0, len(t.columns))
	i := 0
	for _, col := range t.columns {
		if col == "source_only" || col == "source_node" || col == "body_size" {
			out = append(out, json.RawMessage("0"))
			continue
		}
		out = append(out, fields[i])
		i++
	}
	return out
}
