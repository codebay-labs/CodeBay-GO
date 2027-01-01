package channels

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"
)

const MeshReceiptVersion = 1
const MaxMeshSnapshotBytes = 64 << 20

// A legacy binary must never mistake a compressed event for a real tombstone.
// The sentinel is valid JSON but deliberately not a compatible business row.
const meshReceiptSentinel = `"codebay-mesh-receipt-v1"`

var ErrMeshHistoryUnavailable = errors.New("mesh history body unavailable; request a full-history peer")
var ErrMeshBootstrapUnavailable = errors.New("bounded mesh bootstrap unavailable")

type MeshSnapshot struct {
	Version        int
	Workspace      string
	Source, Target int
	Cutoff, Cursor int64
	Progress       map[int]int64
	Events         []MeshEvent
}

func migrateMeshSnapshot(tx *sql.Tx) error {
	var has bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('mesh_log') WHERE name='omitted')").Scan(&has); err != nil {
		return err
	}
	if !has {
		if _, err := tx.Exec("ALTER TABLE mesh_log ADD COLUMN omitted INTEGER NOT NULL DEFAULT 0; ALTER TABLE mesh_log ADD COLUMN digest TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE mesh_log SET body=? WHERE omitted=1 AND body IS NULL", meshReceiptSentinel); err != nil {
		return err
	}
	_, err := tx.Exec("CREATE TABLE IF NOT EXISTS mesh_snapshot_state(cutoff INTEGER NOT NULL,source INTEGER NOT NULL,position INTEGER NOT NULL); CREATE TABLE IF NOT EXISTS mesh_join_state(state TEXT NOT NULL)")
	return err
}
func meshDeleted(e MeshEvent) bool { return !e.Omitted && (len(e.Row) == 0 || string(e.Row) == "null") }
func meshBodyDigest(raw []byte) (string, error) {
	if len(raw) == 0 {
		raw = []byte("null")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return "", err
	}
	canonical, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(canonical)
	return hex.EncodeToString(h[:]), nil
}
func receiptTable(table string) bool {
	return table == "channel_messages" || table == "channel_artifacts" || table == "channel_topic_archives"
}
func validateMeshReceipt(e MeshEvent) error {
	if !e.Omitted {
		if e.Digest != "" {
			return errors.New("unexpected receipt digest")
		}
		return nil
	}
	if !receiptTable(e.Table) || len(e.Row) != 0 && string(e.Row) != "null" {
		return errors.New("invalid history receipt")
	}
	b, err := hex.DecodeString(e.Digest)
	if err != nil || len(b) != sha256.Size {
		return errors.New("invalid history digest")
	}
	return nil
}
func sameMeshEventBody(body []byte, omitted bool, digest string, e MeshEvent) bool {
	if !omitted && !e.Omitted {
		return equalMeshRows(body, e.Row)
	}
	var err error
	if !omitted {
		digest, err = meshBodyDigest(body)
		if err != nil {
			return false
		}
	}
	if e.Omitted {
		return digest == e.Digest
	}
	other, err := meshBodyDigest(e.Row)
	return err == nil && digest == other
}
func (m *MeshStore) HistoryCutoff() (int64, error) {
	var cutoff int64
	err := m.store.db.QueryRow("SELECT coalesce((SELECT cutoff FROM mesh_snapshot_state),0)").Scan(&cutoff)
	return cutoff, err
}
func (m *MeshStore) CanBootstrap() (bool, error) {
	var ok bool
	err := m.store.db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM mesh_log WHERE entity!='mesh_projects') AND NOT EXISTS(SELECT 1 FROM mesh_cursor WHERE position>0) AND NOT EXISTS(SELECT 1 FROM mesh_snapshot_state)").Scan(&ok)
	return ok, err
}
func (m *MeshStore) HasReceipts() (bool, error) {
	var ok bool
	err := m.store.db.QueryRow("SELECT EXISTS(SELECT 1 FROM mesh_log WHERE omitted=1)").Scan(&ok)
	return ok, err
}

// BuildSnapshot never modifies the source. The only bodies it can omit are
// events whose sequence is proven present on every already enrolled active
// peer. Metadata, tombstones, current recent rows and their dependency closure
// always retain the full event bodies.
func (m *MeshStore) BuildSnapshot(target int, cutoff int64, confirmed map[int]int64) (MeshSnapshot, error) {
	return m.BuildSnapshotContext(context.Background(), target, cutoff, confirmed)
}

func (m *MeshStore) BuildSnapshotContext(ctx context.Context, target int, cutoff int64, confirmed map[int]int64) (result MeshSnapshot, resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	defer func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result = MeshSnapshot{}
			resultErr = ErrMeshBootstrapUnavailable
		}
	}()
	var snap MeshSnapshot
	if target < 1 || target > 255 || target == m.Node || cutoff <= 0 {
		return snap, ErrMeshBootstrapUnavailable
	}
	tx, err := m.store.db.BeginTx(ctx, nil)
	if err != nil {
		return snap, err
	}
	defer tx.Rollback()
	var sparse bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM mesh_log WHERE omitted=1)").Scan(&sparse); err != nil {
		return snap, err
	}
	if sparse {
		return snap, ErrMeshBootstrapUnavailable
	}
	roots := `SELECT id FROM channel_messages WHERE created_at>=? OR status='streaming'
 UNION SELECT parent_msg_id FROM channel_topics WHERE parent_msg_id>0
 UNION SELECT source_msg_id FROM channel_knowledge WHERE source_msg_id>0
 UNION SELECT message_id FROM channel_deliverables WHERE message_id>0
 UNION SELECT a.message FROM channel_artifacts a JOIN channel_deliverables d ON d.topic_id=a.topic JOIN json_each(d.payload,'$.artifacts') j ON a.artifact=json_extract(j.value,'$.id') AND a.version=json_extract(j.value,'$.version')`
	rows, err := tx.QueryContext(ctx, meshMessageClosure(roots), cutoff)
	if err != nil {
		return snap, err
	}
	kept := map[string]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return snap, err
		}
		kept[strconv.FormatInt(id, 10)] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return snap, err
	}
	rows, err = tx.QueryContext(ctx, "SELECT id FROM channel_topic_archives WHERE created_at>=?", cutoff)
	if err != nil {
		return snap, err
	}
	archives := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return snap, err
		}
		archives[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return snap, err
	}
	snap = MeshSnapshot{Version: MeshReceiptVersion, Workspace: m.Workspace, Source: m.Node, Target: target, Cutoff: cutoff, Progress: map[int]int64{}}
	rows, err = tx.QueryContext(ctx, "SELECT offset,origin,seq,clock,entity,ref,body FROM mesh_log ORDER BY offset")
	if err != nil {
		return MeshSnapshot{}, err
	}
	defer rows.Close()
	estimated := 0
	omitted := 0
	for rows.Next() {
		var e MeshEvent
		var offset int64
		var raw []byte
		if err = rows.Scan(&offset, &e.Origin, &e.Seq, &e.Clock, &e.Table, &e.Key, &raw); err != nil {
			return MeshSnapshot{}, err
		}
		if offset != snap.Cursor+1 || e.Seq != snap.Progress[e.Origin]+1 {
			return MeshSnapshot{}, errors.New("inconsistent snapshot journal")
		}
		e.Row = raw
		omit := receiptTable(e.Table) && e.Seq <= confirmed[e.Origin] && !meshDeleted(e)
		if e.Table == "channel_topic_archives" {
			omit = omit && !archives[e.Key]
		} else {
			omit = omit && !kept[e.Key]
		}
		if omit {
			e.Digest, err = meshBodyDigest(e.Row)
			if err != nil {
				return MeshSnapshot{}, err
			}
			e.Row = nil
			e.Omitted = true
			omitted++
		}
		estimated += len(e.Row) + len(e.Key) + len(e.Digest) + 160
		if estimated > MaxMeshSnapshotBytes {
			return MeshSnapshot{}, ErrMeshBootstrapUnavailable
		}
		snap.Events = append(snap.Events, e)
		snap.Cursor = offset
		snap.Progress[e.Origin] = e.Seq
	}
	if err = rows.Err(); err != nil {
		return MeshSnapshot{}, err
	}
	if omitted == 0 {
		return MeshSnapshot{}, ErrMeshBootstrapUnavailable
	}
	raw, err := json.Marshal(snap)
	if err != nil || len(raw) > MaxMeshSnapshotBytes {
		return MeshSnapshot{}, ErrMeshBootstrapUnavailable
	}
	return snap, nil
}

func (m *MeshStore) ApplySnapshot(peer int, snap MeshSnapshot) (bool, error) {
	if snap.Version != MeshReceiptVersion || snap.Workspace != m.Workspace || snap.Source != peer || snap.Target != m.Node || peer == m.Node || snap.Cutoff <= 0 || snap.Cursor != int64(len(snap.Events)) {
		return false, errors.New("invalid mesh snapshot")
	}
	seen := map[int]int64{}
	for _, e := range snap.Events {
		if e.Seq != seen[e.Origin]+1 {
			return false, errors.New("snapshot origin gap")
		}
		seen[e.Origin] = e.Seq
	}
	if !reflect.DeepEqual(seen, snap.Progress) {
		return false, errors.New("snapshot progress mismatch")
	}
	tx, err := m.store.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var eligible bool
	if err = tx.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM mesh_log WHERE entity!='mesh_projects') AND NOT EXISTS(SELECT 1 FROM mesh_cursor WHERE position>0) AND NOT EXISTS(SELECT 1 FROM mesh_snapshot_state) AND NOT EXISTS(SELECT 1 FROM mesh_join_state WHERE state='fallback')").Scan(&eligible); err != nil {
		return false, err
	}
	if !eligible {
		return false, ErrMeshBootstrapUnavailable
	}
	if _, err = tx.Exec("UPDATE mesh_identity SET applying=1"); err != nil {
		return false, err
	}
	changed := false
	for _, e := range snap.Events {
		ok, err := m.mergeEvent(tx, e, true)
		if err != nil {
			return false, fmt.Errorf("snapshot %d/%d: %w", e.Origin, e.Seq, err)
		}
		changed = changed || ok
	}
	if _, err = tx.Exec("INSERT INTO mesh_snapshot_state VALUES(?,?,?); INSERT OR REPLACE INTO mesh_cursor VALUES(?,?); UPDATE mesh_identity SET applying=0; UPDATE mesh_join_state SET state='ready'", snap.Cutoff, peer, snap.Cursor, peer, snap.Cursor); err != nil {
		return false, err
	}
	return changed, tx.Commit()
}

// A hydration carries the original event identity and materializes a verified
// receipt without advancing the origin sequence or assigning a fresh LWW clock.
func (m *MeshStore) hydrate(tx *sql.Tx, e MeshEvent) (bool, error) {
	if e.Omitted || meshDeleted(e) || !receiptTable(e.Table) {
		return false, errors.New("invalid hydration")
	}
	var omitted bool
	var body []byte
	var digest, table, key string
	var clock int64
	err := tx.QueryRow("SELECT omitted,body,digest,entity,ref,clock FROM mesh_log WHERE origin=? AND seq=?", e.Origin, e.Seq).Scan(&omitted, &body, &digest, &table, &key, &clock)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if e.Table != table || e.Key != key || e.Clock != clock || !sameMeshEventBody(body, omitted, digest, e) {
		return false, errors.New("invalid hydration receipt")
	}
	if !omitted {
		return false, nil
	}
	if _, err = tx.Exec("UPDATE mesh_log SET omitted=0,digest='',body=? WHERE origin=? AND seq=?", string(e.Row), e.Origin, e.Seq); err != nil {
		return false, err
	}
	return m.materialize(tx, e)
}

// timelineReferences extracts stable message and artifact IDs from replicated
// rows. A hydration uses their ORIGINAL known journal version; it never
// manufactures a newer winner or changes an origin frontier.
func (m *MeshStore) timelineReferences(e MeshEvent) []int64 {
	if e.Omitted || meshDeleted(e) {
		return nil
	}
	t, ok := m.tables[e.Table]
	fields := meshEventFields(e, t)
	if !ok || len(fields) != len(t.columns) {
		return nil
	}
	var ids []int64
	add := func(id int64) {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	for i, col := range t.columns {
		include := e.Table == "channel_topics" && col == "parent_msg_id" || e.Table == "channel_knowledge" && col == "source_msg_id" || e.Table == "channel_messages" && col == "trigger_id" || e.Table == "channel_artifacts" && (col == "artifact" || col == "message")
		if include {
			id, _ := strconv.ParseInt(string(fields[i]), 10, 64)
			add(id)
		}
		if e.Table == "channel_deliverables" && col == "payload" {
			var raw string
			var d Deliverable
			if json.Unmarshal(fields[i], &raw) == nil && json.Unmarshal([]byte(raw), &d) == nil {
				add(d.MessageID)
				for _, a := range d.Artifacts {
					add(a.MessageID)
				}
			}
		}
		if e.Table == "channel_messages" && col == "work_json" {
			var raw string
			if json.Unmarshal(fields[i], &raw) != nil {
				continue
			}
			var work WorkTurn
			if json.Unmarshal([]byte(raw), &work) == nil {
				for _, id := range []int64{work.Root, work.Trigger, work.Reference, work.PatchID, work.Replaces, work.RepeatOf} {
					add(id)
				}
				for _, note := range work.Notes {
					add(note.Source)
				}
			}
		}
	}
	return ids
}
func (m *MeshStore) knownEvent(tx *sql.Tx, table, key string, known map[int]int64) (MeshEvent, bool, error) {
	rows, err := tx.Query("SELECT origin,seq,clock,entity,ref,body,omitted,digest FROM mesh_log WHERE entity=? AND ref=? ORDER BY clock DESC,origin DESC", table, key)
	if err != nil {
		return MeshEvent{}, false, err
	}
	defer rows.Close()
	var chosen MeshEvent
	var found bool
	for rows.Next() {
		var event MeshEvent
		var raw []byte
		if err = rows.Scan(&event.Origin, &event.Seq, &event.Clock, &event.Table, &event.Key, &raw, &event.Omitted, &event.Digest); err != nil {
			return MeshEvent{}, false, err
		}
		if event.Seq > known[event.Origin] {
			continue
		}
		event.Row = raw
		// A tombstone is final even if a later concurrent stale edit exists.
		if meshDeleted(event) {
			return event, true, nil
		}
		if !found {
			chosen = event
			found = true
		}
	}
	return chosen, found, rows.Err()
}
func (m *MeshStore) messageCreated(e MeshEvent) int64 {
	var fields []json.RawMessage
	if json.Unmarshal(e.Row, &fields) != nil {
		return 0
	}
	t := m.tables[e.Table]
	if len(fields) != len(t.columns) {
		return 0
	}
	for i, col := range t.columns {
		if col == "created_at" {
			at, _ := strconv.ParseInt(string(fields[i]), 10, 64)
			return at
		}
	}
	return 0
}

// PageFor carries original known dependency bodies for bounded receivers. The
// receiver's pre-page frontier identifies exactly which event identities could
// already be receipts. Missing newer dependencies still arrive via normal
// events. This also works if the source record was deleted after that frontier.
func (m *MeshStore) PageFor(after, cutoff int64, known map[int]int64) (MeshPage, error) {
	p, err := m.Page(after)
	if err != nil || cutoff <= 0 || len(p.Events) == 0 {
		return p, err
	}
	tx, err := m.store.db.Begin()
	if err != nil {
		return MeshPage{}, err
	}
	defer tx.Rollback()
	seen := map[int64]bool{}
	var messages, artifacts []MeshEvent
	var visit func(int64) error
	visit = func(id int64) error {
		if id <= 0 || seen[id] {
			return nil
		}
		seen[id] = true
		e, ok, err := m.knownEvent(tx, "channel_messages", strconv.FormatInt(id, 10), known)
		if err != nil {
			return err
		}
		if !ok || e.Omitted || meshDeleted(e) {
			return nil
		}
		if at := m.messageCreated(e); at <= 0 || at >= cutoff {
			return nil
		}
		for _, ref := range m.timelineReferences(e) {
			if err = visit(ref); err != nil {
				return err
			}
		}
		messages = append(messages, e)
		a, ok, err := m.knownEvent(tx, "channel_artifacts", e.Key, known)
		if err != nil {
			return err
		}
		if ok && !a.Omitted && !meshDeleted(a) {
			for _, ref := range m.timelineReferences(a) {
				if err = visit(ref); err != nil {
					return err
				}
			}
			artifacts = append(artifacts, a)
		}
		return nil
	}
	max := MaxMeshSnapshotBytes
	size := 0
	for i, e := range p.Events {
		beforeMessages, beforeArtifacts := len(messages), len(artifacts)
		if e.Seq <= known[e.Origin] {
			// A full peer may relay the same old journal to a bounded node.
			// Never hydrate duplicate events or send their large bodies again.
			if receiptTable(e.Table) && !e.Omitted && !meshDeleted(e) {
				e.Digest, err = meshBodyDigest(e.Row)
				if err != nil {
					return MeshPage{}, err
				}
				e.Row = nil
				e.Omitted = true
				p.Events[i] = e
			}
		} else {
			refs := m.timelineReferences(e)
			if e.Table == "channel_messages" && !meshDeleted(e) && !e.Omitted {
				id, _ := strconv.ParseInt(e.Key, 10, 64)
				refs = append(refs, id)
			}
			for _, ref := range refs {
				if err = visit(ref); err != nil {
					return MeshPage{}, err
				}
			}
		}
		size += len(e.Row) + 512
		for _, h := range messages[beforeMessages:] {
			size += len(h.Row) + 512
		}
		for _, h := range artifacts[beforeArtifacts:] {
			size += len(h.Row) + 512
		}
		if size > max/2 {
			if i == 0 {
				return MeshPage{}, errors.New("mesh dependency hydration exceeds page budget")
			}
			p.Events = p.Events[:i]
			p.Cursor = after + int64(i)
			messages = messages[:beforeMessages]
			artifacts = artifacts[:beforeArtifacts]
			break
		}
	}
	p.Hydrations = append(messages, artifacts...)
	return p, nil
}

// A bounded node must not silently accept a new logical reference to an
// intentionally omitted message. Another full-history peer can retry the page
// with the original-body hydration. A genuine tombstone remains final.
func (m *MeshStore) requireHydrated(tx *sql.Tx, e MeshEvent) error {
	var bounded bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM mesh_snapshot_state)").Scan(&bounded); err != nil || !bounded {
		return err
	}
	for _, id := range m.timelineReferences(e) {
		if e.Table == "channel_messages" && e.Key == strconv.FormatInt(id, 10) {
			continue
		}
		var missing bool
		key := strconv.FormatInt(id, 10)
		if err := tx.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM channel_messages WHERE id=?)
 AND EXISTS(SELECT 1 FROM mesh_log WHERE entity='channel_messages' AND ref=? AND omitted=1)
 AND NOT EXISTS(SELECT 1 FROM mesh_log WHERE entity='channel_messages' AND ref=? AND omitted=0 AND body IS NULL)`, id, key, key).Scan(&missing); err != nil {
			return err
		}
		if missing {
			return ErrMeshHistoryUnavailable
		}
	}
	return nil
}
