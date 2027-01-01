package channels

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"reflect"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/snapshot"
)

type stageKey struct {
	channel, topic string
	request        int64
}
type stageRef struct {
	stageKey
	title   string
	created int64
}
type stageState struct {
	ref          stageRef
	outcome      string
	runtimeState string
	members      []protocol.DeliveryRuntimeMember
}

func (r stageRef) id() string { return fmt.Sprintf("stage:%s:%d", r.topic, r.request) }

// Follow only explicit persisted causal edges. Human messages always begin a
// new stage, even when their TriggerID quotes an earlier answer.
func (s *Store) stageForMessage(channel, topic string, id int64) stageRef {
	if channel == "" || topic == "" || id <= 0 {
		return stageRef{}
	}
	seen := map[int64]bool{}
	for i := 0; i < 64 && id > 0 && !seen[id]; i++ {
		seen[id] = true
		var typ SenderType
		var body, raw string
		var trigger, created int64
		if err := s.db.QueryRow(`SELECT sender_type,substr(text,1,2000),coalesce(work_json,''),trigger_id,created_at FROM channel_messages WHERE channel_id=? AND topic_id=? AND id=?`, channel, topic, id).Scan(&typ, &body, &raw, &trigger, &created); err != nil {
			return stageRef{}
		}
		if typ == SenderUser || typ == SenderExternal {
			var artifact bool
			if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM channel_artifacts WHERE message=?)`, id).Scan(&artifact); err != nil || artifact {
				return stageRef{}
			}
			var humanWork WorkTurn
			if raw != "" && json.Unmarshal([]byte(raw), &humanWork) == nil && humanWork.Action == "artifact_publish" {
				return stageRef{}
			}
			title := "User request"
			if snapshot.SafeAuditSummary(body) && strings.TrimSpace(body) != "" {
				title = brief(body, 180)
			}
			return stageRef{stageKey: stageKey{channel, topic, id}, title: title, created: created}
		}
		if typ != SenderMember {
			return stageRef{}
		}
		var w WorkTurn
		if raw != "" && json.Unmarshal([]byte(raw), &w) == nil && w.Root > 0 && w.Root != id {
			id = w.Root
			continue
		}
		id = trigger
	}
	return stageRef{}
}

// Stage marker is small mutable lifecycle metadata, not immutable turn evidence.
// It uses the existing Mesh-replicated manifest table and owner write gate.
func (s *Store) writeStageMarker(ref stageRef, status string) error {
	task := ""
	if status == "streaming" {
		task = "pending"
	}
	return s.writeStageState(ref, status, task, nil)
}
func (s *Store) writeStageState(ref stageRef, status, task string, members []protocol.DeliveryRuntimeMember) error {
	if len(members) == 0 {
		members = nil
	}
	if ref.request <= 0 {
		return nil
	}
	if err := s.RequireExecutionTarget(ref.channel, ref.topic, ""); err != nil {
		return err
	}
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := ref.id()
	d := Deliverable{ID: id, StageID: id, RequestMessageID: ref.request, RequestTitle: ref.title, RequestCreatedAt: ref.created, ChannelID: ref.channel, TopicID: ref.topic, MessageID: ref.request, Kind: "stage", Title: ref.title, CreatedAt: ref.created, Status: status, TaskStatus: task, RuntimeMembers: members, Version: 1, SourceNode: int(s.meshNode.Load()), Changes: []DeliverableChange{}, Artifacts: []DeliverableArtifact{}, Tests: []DeliverableTest{}, ResultIDs: []string{}}
	var raw string
	err = tx.QueryRow(`SELECT payload FROM channel_deliverables WHERE id=? AND channel_id=? AND topic_id=?`, id, ref.channel, ref.topic).Scan(&raw)
	if err == nil {
		var prior Deliverable
		if json.Unmarshal([]byte(raw), &prior) != nil || prior.Kind != "stage" || prior.RequestMessageID != ref.request {
			return fmt.Errorf("stage identity conflict")
		}
		if prior.Status == status && prior.TaskStatus == task && reflect.DeepEqual(prior.RuntimeMembers, members) {
			return nil
		}
		d = prior
		d.Status = status
		d.TaskStatus = task
		d.RuntimeMembers = members
		if status == "streaming" {
			d.Title = ref.title
			d.RequestTitle = ref.title
		}
		d.Version++
		d.SyncState = ""
		d.ReplicaCount = 0
	} else if err != sql.ErrNoRows {
		return err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO channel_deliverables(id,channel_id,topic_id,message_id,created_at,payload) VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload`, d.ID, d.ChannelID, d.TopicID, d.MessageID, d.CreatedAt, string(b))
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (h *Hub) holdStage(ref stageRef) func() {
	h.mu.Lock()
	f := h.holdStageLocked(ref)
	h.mu.Unlock()
	return f
}
func (h *Hub) holdStageLocked(ref stageRef) func() {
	if ref.request == 0 {
		return func() {}
	}
	if h.stageHolds == nil {
		h.stageHolds = map[stageKey]int{}
		h.stageOpen = map[stageKey]stageState{}
	}
	if _, ok := h.stageOpen[ref.stageKey]; !ok {
		h.stageOpen[ref.stageKey] = stageState{ref: ref, outcome: "done", runtimeState: "pending"}
		_ = h.store.writeStageMarker(ref, "streaming")
	}
	h.stageHolds[ref.stageKey]++
	return func() {
		h.mu.Lock()
		h.stageHolds[ref.stageKey]--
		if h.stageHolds[ref.stageKey] <= 0 {
			delete(h.stageHolds, ref.stageKey)
		}
		closed := h.refreshStagesLocked()
		h.mu.Unlock()
		for _, r := range closed {
			h.indexClosedKnowledge(r)
			h.notify(r.channel, r.topic)
		}
	}
}
func (h *Hub) markStageOutcomeLocked(ref stageRef, status string) {
	if state, ok := h.stageOpen[ref.stageKey]; ok {
		if status == "error" || state.outcome != "error" {
			state.outcome = status
			h.stageOpen[ref.stageKey] = state
		}
	}
}
func (h *Hub) markStageCancelledLocked(m *memberLive) {
	if m == nil {
		return
	}
	if m.state == MemberRunning || m.state == MemberNeedsInput {
		h.markStageOutcomeLocked(m.stage, "cancelled")
	}
	for _, q := range m.queue {
		h.markStageOutcomeLocked(q.stage, "cancelled")
	}
}
func (h *Hub) refreshStages() {
	h.mu.Lock()
	closed := h.refreshStagesLocked()
	h.mu.Unlock()
	for _, r := range closed {
		h.indexClosedKnowledge(r)
		h.notify(r.channel, r.topic)
	}
}
func (h *Hub) refreshStagesLocked() []stageRef {
	active := map[stageKey]bool{}
	runtime := map[stageKey][]protocol.DeliveryRuntimeMember{}
	for k, n := range h.stageHolds {
		if n > 0 {
			active[k] = true
		}
	}
	for session, m := range h.live {
		_, _, memberID, ok := ParseSessionKey(session)
		if !ok {
			continue
		}
		var who Member
		loaded := false
		add := func(ref stageRef, state, queue string, id int64) {
			if ref.request == 0 {
				return
			}
			active[ref.stageKey] = true
			if len(runtime[ref.stageKey]) >= 64 {
				return
			}
			if !loaded {
				who, _ = h.store.GetMember(memberID)
				loaded = true
			}
			name := who.Label()
			if name == "" {
				name = m.work.Author
			}
			runtime[ref.stageKey] = append(runtime[ref.stageKey], protocol.DeliveryRuntimeMember{MemberID: memberID, Name: safeStageText(name, 180), State: state, QueueID: queue, MessageID: id, Host: safeStageText(who.Remote, 200), AgentKind: safeStageText(who.AgentKind, 64)})
		}
		if m.state == MemberRunning || m.state == MemberNeedsInput {
			state := "running"
			if m.state == MemberNeedsInput {
				state = "awaiting_approval"
			}
			add(m.stage, state, "", m.activeMsgID)
		}
		for _, q := range m.queue {
			add(q.stage, "queued", q.id, 0)
		}
	}
	var changed []stageRef
	for k, state := range h.stageOpen {
		if active[k] {
			members := runtime[k]
			sort.Slice(members, func(i, j int) bool {
				if members[i].MemberID != members[j].MemberID {
					return members[i].MemberID < members[j].MemberID
				}
				return members[i].QueueID < members[j].QueueID
			})
			status := "pending"
			for _, m := range members {
				if m.State == "awaiting_approval" {
					status = "awaiting_approval"
					break
				}
				if m.State == "running" {
					status = "running"
				} else if status == "pending" && m.State == "queued" {
					status = "queued"
				}
			}
			if state.runtimeState != status || !reflect.DeepEqual(state.members, members) {
				if err := h.store.writeStageState(state.ref, "streaming", status, members); err == nil {
					state.runtimeState = status
					state.members = members
					h.stageOpen[k] = state
					changed = append(changed, state.ref)
				}
			}
			continue
		}
		if err := h.store.writeStageMarker(state.ref, state.outcome); err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, sql.ErrNoRows) {
			continue
		}
		delete(h.stageOpen, k)
		changed = append(changed, state.ref)
	}
	return changed
}
