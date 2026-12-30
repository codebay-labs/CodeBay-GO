package daemoncmd

import (
	"bytes"
	"encoding/json"
	"sort"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/systemapi"
)

// Event recovery window sizing. Status events feed reconnect/snapshot recovery
// and must survive long streaming output, so they get a much larger ring than
// high-frequency deltas, which are recoverable from an agent snapshot anyway.
const (
	statusRingCapacity = 4096
	deltaRingCapacity  = 512
)

// isDeltaEvent reports whether an event is high-frequency streaming output that
// belongs in the delta ring instead of the state recovery ring.
func isDeltaEvent(kind string, payload json.RawMessage) bool {
	switch kind {
	case protocol.EventAgentAppend, protocol.EventAgentStderr:
		return true
	case protocol.EventChannelEvent:
		var probe struct {
			Kind string `json:"kind"`
		}
		return json.Unmarshal(payload, &probe) == nil && probe.Kind == string(channels.ChangeStreamDelta)
	}
	return false
}

// appendEventLocked records one encoded event in the appropriate ring. Caller
// must hold h.evMu.
func (h *handler) appendEventLocked(seq uint64, kind string, payload json.RawMessage, body []byte) {
	ev := ringEvent{
		seq:     seq,
		typ:     kind,
		payload: append(json.RawMessage(nil), payload...),
		body:    body,
	}
	if isDeltaEvent(kind, payload) {
		h.deltaRing = append(h.deltaRing, ev)
		if len(h.deltaRing) > deltaRingCapacity {
			drop := len(h.deltaRing) - deltaRingCapacity
			for _, evicted := range h.deltaRing[:drop] {
				if evicted.seq > h.deltaEvictedMaxSeq {
					h.deltaEvictedMaxSeq = evicted.seq
				}
			}
			h.deltaRing = h.deltaRing[drop:]
		}
		return
	}
	h.evRing = append(h.evRing, ev)
	if len(h.evRing) > statusRingCapacity {
		drop := len(h.evRing) - statusRingCapacity
		for _, evicted := range h.evRing[:drop] {
			if evicted.seq > h.statusEvictedMaxSeq {
				h.statusEvictedMaxSeq = evicted.seq
			}
		}
		h.evRing = h.evRing[drop:]
	}
}

// eventsQuery is one normalized event recovery request.
type eventsQuery struct {
	InstanceID      string
	Since           uint64
	HasSince        bool
	LegacyReplayAll bool
	Kinds           []string
	// MayWantDelta is true when the caller explicitly asked for a kind that can
	// live in the delta ring. Only then does a truncated delta window force a
	// resync; callers asking for status events can still replay the complete
	// status ring.
	MayWantDelta bool
}

// mayWantDeltaKinds reports whether an explicit kinds list asks for streaming
// agent output. Channel stream deltas are intentionally excluded: a caller
// asking for channel.event can still recover complete channel state events
// from the status ring and fall back to a snapshot for streamed deltas.
func mayWantDeltaKinds(kinds []string) bool {
	for _, kind := range kinds {
		switch kind {
		case protocol.EventAgentAppend, protocol.EventAgentStderr:
			return true
		}
	}
	return false
}

// eventsQueryResult carries the recovery handshake plus matching events.
type eventsQueryResult struct {
	InstanceID     string
	HeadSeq        uint64
	ResyncRequired bool
	ResyncReason   string
	Events         []json.RawMessage
}

// queryEventsLocked resolves one recovery query against both rings. Caller must
// hold h.evMu.
func (h *handler) queryEventsLocked(caller *protocol.CallerContext, q eventsQuery) eventsQueryResult {
	res := eventsQueryResult{InstanceID: h.instanceID, HeadSeq: h.evSeq}
	if q.InstanceID != "" && q.InstanceID != h.instanceID {
		res.ResyncRequired = true
		res.ResyncReason = protocol.ResyncInstanceChanged
		return res
	}
	// A live-only subscription without a cursor never replays history, so a
	// truncated delta ring cannot make it incomplete; it must still receive
	// subsequent real-time events after delta overflow.
	if !q.HasSince && !q.LegacyReplayAll {
		return res
	}
	if q.HasSince {
		if q.Since > h.evSeq || (h.statusEvictedMaxSeq > 0 && q.Since < h.statusEvictedMaxSeq) {
			res.ResyncRequired = true
			res.ResyncReason = protocol.ResyncBufferOverflow
			return res
		}
	}
	deltaIncomplete := h.deltaEvictedMaxSeq > 0 && q.Since < h.deltaEvictedMaxSeq
	if deltaIncomplete && q.MayWantDelta {
		res.ResyncRequired = true
		res.ResyncReason = protocol.ResyncBufferOverflow
		return res
	}
	var wanted map[string]struct{}
	if len(q.Kinds) > 0 {
		wanted = make(map[string]struct{}, len(q.Kinds))
		for _, kind := range q.Kinds {
			wanted[kind] = struct{}{}
		}
	}
	// Live subscribers normally need only the most recent item.
	tail := func(ring []ringEvent) []ringEvent {
		i := sort.Search(len(ring), func(i int) bool { return ring[i].seq > q.Since })
		return ring[i:]
	}
	merged := append([]ringEvent(nil), tail(h.evRing)...)
	if !deltaIncomplete || q.MayWantDelta {
		// An incomplete delta window is only replayed when the caller explicitly
		// asked for streaming agent output; otherwise replay complete status
		// state only rather than stitching a truncated delta tail.
		merged = append(merged, tail(h.deltaRing)...)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].seq < merged[j].seq })
	for _, ev := range merged {
		if ev.seq <= q.Since {
			continue
		}
		if len(wanted) > 0 {
			if _, ok := wanted[ev.typ]; !ok {
				continue
			}
		}
		if !protocol.EventVisibleTo(caller, ev.typ, ev.payload) {
			continue
		}
		res.Events = append(res.Events, ev.body)
	}
	return res
}

// resolveSubscribeCaller authenticates the transport that asked to subscribe,
// resolving live paired-device scopes from authoritative storage.
func (h *handler) resolveSubscribeCaller(connID string) (*protocol.CallerContext, error) {
	caller := h.callerForConn(connID)
	if caller == nil || caller.Kind == "" {
		return nil, protocol.Errorf(protocol.CodeUnauthorized, "caller context is missing")
	}
	if caller.Kind != protocol.CallerPairedDevice {
		return caller, nil
	}
	snap, found := h.deviceSnapshot(caller.DeviceID)
	if !found || !snap.Paired || snap.DeviceID == "" || snap.DeviceID != caller.DeviceID {
		return nil, protocol.Errorf(protocol.CodeUnauthorized, "device is not paired")
	}
	if snap.ScopeRev == 0 || snap.ScopeRev != caller.ScopeRev {
		return nil, protocol.Errorf(protocol.CodeForbiddenScope, "scope revision is stale; re-authenticate the device")
	}
	return &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: snap.DeviceID,
		Scopes:   append([]string(nil), snap.Scopes...),
		ScopeRev: snap.ScopeRev,
	}, nil
}

// validateEventKinds checks requested kinds against the published catalog and
// expands an empty list to every event.
func validateEventKinds(kinds []string) ([]string, error) {
	known := make(map[string]bool, len(systemapi.Events))
	for _, event := range systemapi.Events {
		known[event] = true
	}
	for _, kind := range kinds {
		if !known[kind] {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "unknown event %q", kind)
		}
	}
	if len(kinds) == 0 {
		return append([]string(nil), systemapi.Events...), nil
	}
	return append([]string(nil), kinds...), nil
}

// subscribe intercepts events.subscribe: only this connection's handler knows
// which socket is asking, and the hub is keyed by connection. Subscription and
// replay happen under evMu so no event can slip between the replay and the live
// stream.
func (h *handler) subscribe(from string, f ipc.Frame) (ipc.Frame, bool) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(f.Payload, &req); err != nil || req.Method != "events.subscribe" {
		return ipc.Frame{}, false
	}
	// Match protocol.DecodeRequest: an event.subscribe call without a usable id
	// cannot be correlated, so it is rejected before touching the hub.
	if len(bytes.TrimSpace(req.ID)) == 0 || string(bytes.TrimSpace(req.ID)) == "null" {
		return ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(nil, nil,
			protocol.Errorf(protocol.CodeInvalidRequest, "missing id"))}, true
	}
	replyErr := func(err error) (ipc.Frame, bool) {
		return ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, err)}, true
	}
	caller, err := h.resolveSubscribeCaller(from)
	if err != nil {
		return replyErr(err)
	}
	var params protocol.SubscribeParams
	hasSince := false
	if len(req.Params) > 0 && string(req.Params) != "null" {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return replyErr(protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err))
		}
		var raw map[string]json.RawMessage
		if json.Unmarshal(req.Params, &raw) == nil {
			_, hasSince = raw["since_seq"]
		}
	}
	kinds, err := validateEventKinds(params.Kinds)
	if err != nil {
		return replyErr(err)
	}
	q := eventsQuery{
		InstanceID:   params.InstanceID,
		Since:        params.SinceSeq,
		HasSince:     hasSince,
		Kinds:        kinds,
		MayWantDelta: mayWantDeltaKinds(params.Kinds),
	}
	h.evMu.Lock()
	h.hub.SubscribeWithCaller(from, kinds, caller)
	res := h.queryEventsLocked(caller, q)
	h.evMu.Unlock()
	out := protocol.SubscribeResult{
		Kinds:          kinds,
		InstanceID:     res.InstanceID,
		HeadSeq:        res.HeadSeq,
		ResyncRequired: res.ResyncRequired,
		ResyncReason:   res.ResyncReason,
		Events:         res.Events,
	}
	if !responseFitsFrame(req.ID, out) {
		// The recovery replay cannot be framed without truncation; keep the
		// subscription alive and report resync instead of failing or cutting it.
		out = protocol.SubscribeResult{
			Kinds:          kinds,
			InstanceID:     res.InstanceID,
			HeadSeq:        res.HeadSeq,
			ResyncRequired: true,
			ResyncReason:   protocol.ResyncBufferOverflow,
		}
	}
	return ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, out, nil)}, true
}

// responseFitsFrame reports whether the complete encoded response for id and
// result stays within the shared single-frame limit.
func responseFitsFrame(id json.RawMessage, result any) bool {
	return len(protocol.EncodeResponse(id, result, nil)) <= protocol.MaxResponseBytes
}

// pollResult is the events.poll response. Seq mirrors HeadSeq for v1 polling
// clients while head_seq/instance_id/resync_* carry the v2 recovery contract.
type pollResult struct {
	InstanceID     string `json:"instance_id"`
	HeadSeq        uint64 `json:"head_seq"`
	Seq            int64  `json:"seq"`
	ResyncRequired bool   `json:"resync_required"`
	ResyncReason   string `json:"resync_reason,omitempty"`
	// Events is always present in the response (null when empty, matching v1)
	// so polling clients can rely on the field key existing.
	Events []json.RawMessage `json:"events"`
}

func (h *handler) pollEvents(caller *protocol.CallerContext, rawParams json.RawMessage) (any, error) {
	var p struct {
		LiveOnly   bool     `json:"live_only"`
		Since      *int64   `json:"since"`
		SinceSeq   *uint64  `json:"since_seq"`
		InstanceID string   `json:"instance_id"`
		Kinds      []string `json:"kinds"`
	}
	if len(rawParams) > 0 && string(rawParams) != "null" {
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
	}
	q := eventsQuery{InstanceID: p.InstanceID}
	switch {
	case p.SinceSeq != nil:
		q.Since = *p.SinceSeq
		q.HasSince = true
	case p.Since != nil:
		if *p.Since > 0 {
			q.Since = uint64(*p.Since)
			q.HasSince = true
		} else {
			q.LegacyReplayAll = true
		}
	default:
		q.LegacyReplayAll = !p.LiveOnly
	}
	if len(p.Kinds) > 0 {
		kinds, err := validateEventKinds(p.Kinds)
		if err != nil {
			return nil, err
		}
		q.Kinds = kinds
	}
	q.MayWantDelta = mayWantDeltaKinds(p.Kinds)
	h.evMu.Lock()
	res := h.queryEventsLocked(caller, q)
	h.evMu.Unlock()
	return pollResult{
		InstanceID:     res.InstanceID,
		HeadSeq:        res.HeadSeq,
		Seq:            int64(res.HeadSeq),
		ResyncRequired: res.ResyncRequired,
		ResyncReason:   res.ResyncReason,
		Events:         res.Events,
	}, nil
}
