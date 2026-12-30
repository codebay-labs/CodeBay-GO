package daemoncmd

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

func newEventTestHandler(instanceID string) *handler {
	return &handler{
		rpc:         rpc.NewRegistry(),
		hub:         rpc.NewHub(),
		conns:       map[string]*connState{},
		instanceID:  instanceID,
		optional:    map[string]bool{},
		deviceConns: map[string]deviceConn{},
	}
}

type frameSink struct {
	mu     sync.Mutex
	frames []ipc.Frame
}

func (s *frameSink) add(f ipc.Frame) bool {
	s.mu.Lock()
	s.frames = append(s.frames, f)
	s.mu.Unlock()
	return true
}

func (s *frameSink) reset() {
	s.mu.Lock()
	s.frames = nil
	s.mu.Unlock()
}

func (s *frameSink) snapshot() []ipc.Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ipc.Frame(nil), s.frames...)
}

func addSinkConn(h *handler, id string) *frameSink {
	sink := &frameSink{}
	h.conns[id] = &connState{send: sink.add, done: make(chan struct{}), attached: map[string]string{}}
	return sink
}

func subscribeThroughHandler(t *testing.T, h *handler, from, params string) (protocol.SubscribeResult, *protocol.Error) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"id":     "sub-1",
		"method": "events.subscribe",
		"params": json.RawMessage(params),
	})
	if err != nil {
		t.Fatal(err)
	}
	frame, ok := h.subscribe(from, ipc.Frame{Type: ipc.TypeRPC, Payload: payload})
	if !ok {
		t.Fatal("subscribe was not intercepted")
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(frame.Payload, &resp); err != nil {
		t.Fatalf("decode subscribe response: %v (%s)", err, frame.Payload)
	}
	if resp.Error != nil {
		return protocol.SubscribeResult{}, resp.Error
	}
	var result protocol.SubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode subscribe result: %v (%s)", err, resp.Result)
	}
	return result, nil
}

func eventSeqs(t *testing.T, raws []json.RawMessage) []uint64 {
	t.Helper()
	out := make([]uint64, 0, len(raws))
	for _, raw := range raws {
		var ev protocol.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("decode event: %v (%s)", err, raw)
		}
		out = append(out, ev.Seq)
	}
	return out
}

func localCaller() *protocol.CallerContext {
	return &protocol.CallerContext{Kind: protocol.CallerLocalIPC}
}

func pairedCaller(deviceID string, scopes ...string) *protocol.CallerContext {
	return &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: deviceID,
		ScopeRev: 1,
		Scopes:   scopes,
	}
}

func TestBroadcastUnifiesSequenceEnvelopeAndReason(t *testing.T) {
	h := newEventTestHandler("instance-1")
	sink := addSinkConn(h, "c1")
	if _, ok := subscribeThroughHandler(t, h, "c1", `{"kinds":[]}`); ok != nil {
		t.Fatalf("subscribe failed: %+v", ok)
	}

	// A non-broadcast sequence reservation must be reflected in the next
	// broadcast, proving envelope and ring share the registry sequence.
	_ = h.rpc.NextSeq() // seq 1 reserved elsewhere
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message", "reason": "message.created"})
	h.broadcast(protocol.EventAgentStatus, map[string]any{"state": "running"})

	if h.evSeq != 3 {
		t.Fatalf("evSeq = %d, want 3", h.evSeq)
	}
	if len(h.evRing) != 2 {
		t.Fatalf("status ring len = %d, want 2", len(h.evRing))
	}
	if h.evRing[0].seq != 2 || h.evRing[1].seq != 3 {
		t.Fatalf("ring seqs = %d,%d, want 2,3", h.evRing[0].seq, h.evRing[1].seq)
	}
	frames := sink.snapshot()
	if len(frames) != 2 {
		t.Fatalf("delivered frames = %d, want 2", len(frames))
	}
	if string(frames[0].Payload) != string(h.evRing[0].body) {
		t.Fatalf("delivered body differs from buffered body")
	}
	var first protocol.Event
	if err := json.Unmarshal(frames[0].Payload, &first); err != nil {
		t.Fatal(err)
	}
	if first.Seq != 2 || first.InstanceID != "instance-1" {
		t.Fatalf("envelope = %+v", first)
	}
	if first.Type != protocol.EventChannelEvent || first.Event != protocol.EventChannelEvent {
		t.Fatalf("type/event = %q/%q", first.Type, first.Event)
	}
	if first.Reason != "message.created" {
		t.Fatalf("reason = %q, want message.created", first.Reason)
	}
	if first.TS <= 0 {
		t.Fatalf("ts = %d, want unix millis", first.TS)
	}
}

func TestStatusRingSurvivesStreamingDeltaFlood(t *testing.T) {
	h := newEventTestHandler("instance-1")
	// Fill the status ring to capacity and force exactly one eviction.
	for i := 0; i < statusRingCapacity; i++ {
		h.broadcast(protocol.EventCronChanged, map[string]any{"i": i})
	}
	if len(h.evRing) != statusRingCapacity || h.statusEvictedMaxSeq != 0 {
		t.Fatalf("filled ring len=%d evicted=%d", len(h.evRing), h.statusEvictedMaxSeq)
	}
	h.broadcast(protocol.EventCronChanged, map[string]any{"i": -1})
	if len(h.evRing) != statusRingCapacity || h.statusEvictedMaxSeq != 1 {
		t.Fatalf("after eviction len=%d evicted=%d, want %d/1", len(h.evRing), h.statusEvictedMaxSeq, statusRingCapacity)
	}
	statusHead := h.evRing[len(h.evRing)-1].seq
	lastStatus := h.evSeq

	// A long streaming turn appends append/stderr/stream_delta events; none of
	// them may evict the status recovery window.
	for i := 0; i < 700; i++ {
		h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "chunk"})
		h.broadcast(protocol.EventAgentStderr, map[string]any{"text": "err"})
	}
	for i := 0; i < 200; i++ {
		h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": string(channels.ChangeStreamDelta), "delta": "x"})
	}
	if len(h.evRing) != statusRingCapacity {
		t.Fatalf("status ring len changed to %d after delta flood", len(h.evRing))
	}
	if h.statusEvictedMaxSeq != 1 {
		t.Fatalf("statusEvictedMaxSeq = %d after delta flood, want 1", h.statusEvictedMaxSeq)
	}
	if got := h.evRing[len(h.evRing)-1].seq; got != statusHead {
		t.Fatalf("status head moved from %d to %d during delta flood", statusHead, got)
	}
	if len(h.deltaRing) != deltaRingCapacity {
		t.Fatalf("delta ring len = %d, want %d", len(h.deltaRing), deltaRingCapacity)
	}
	if got := h.deltaRing[len(h.deltaRing)-1].seq; got != h.evSeq {
		t.Fatalf("delta ring head = %d, want %d", got, h.evSeq)
	}

	// A client resuming right after the evicted boundary still recovers all
	// retained status events; resuming from 0 requires a resync.
	okRes := pollEventsForTest(t, h, localCaller(), `{"since_seq":1,"instance_id":"instance-1"}`)
	if okRes.ResyncRequired {
		t.Fatalf("since 1 unexpectedly asked for resync: %+v", okRes)
	}
	if okRes.HeadSeq != h.evSeq || okRes.Seq != int64(h.evSeq) {
		t.Fatalf("head/legacy seq = %d/%d, want %d", okRes.HeadSeq, okRes.Seq, h.evSeq)
	}
	// Only status events are replayed under the full window plus retained deltas.
	statusCount := 0
	for _, raw := range okRes.Events {
		var ev protocol.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Type == protocol.EventCronChanged {
			statusCount++
		}
	}
	if statusCount != statusRingCapacity {
		t.Fatalf("replayed status events = %d, want %d", statusCount, statusRingCapacity)
	}
	overflow := pollEventsForTest(t, h, localCaller(), `{"since_seq":0,"instance_id":"instance-1"}`)
	if !overflow.ResyncRequired || overflow.ResyncReason != protocol.ResyncBufferOverflow || len(overflow.Events) != 0 {
		t.Fatalf("since 0 result = %+v, want buffer_overflow with no events", overflow)
	}
	if lastStatus == 0 {
		t.Fatal("sanity: status events must have been produced")
	}
}

func pollEventsForTest(t *testing.T, h *handler, caller *protocol.CallerContext, params string) pollResult {
	t.Helper()
	out, err := h.pollEvents(caller, json.RawMessage(params))
	if err != nil {
		t.Fatalf("pollEvents(%s): %v", params, err)
	}
	return out.(pollResult)
}

func TestResyncProtocolInstanceChangedAndBufferOverflow(t *testing.T) {
	h := newEventTestHandler("inst-a")
	h.broadcast(protocol.EventCronChanged, map[string]any{"n": 1})
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	h.broadcast(protocol.EventAgentStatus, map[string]any{"state": "idle"})

	// Wrong daemon generation: resync, never a partial increment.
	changed := pollEventsForTest(t, h, localCaller(), `{"instance_id":"inst-old","since_seq":0}`)
	if !changed.ResyncRequired || changed.ResyncReason != protocol.ResyncInstanceChanged || len(changed.Events) != 0 {
		t.Fatalf("instance change result = %+v", changed)
	}
	if changed.InstanceID != "inst-a" || changed.HeadSeq != 3 {
		t.Fatalf("instance change handshake = %s/%d", changed.InstanceID, changed.HeadSeq)
	}

	// Correct instance, cursor beyond head: overflow.
	beyond := pollEventsForTest(t, h, localCaller(), `{"instance_id":"inst-a","since_seq":9}`)
	if !beyond.ResyncRequired || beyond.ResyncReason != protocol.ResyncBufferOverflow || len(beyond.Events) != 0 {
		t.Fatalf("cursor beyond head result = %+v", beyond)
	}

	// Normal replay from an explicit since_seq, plus legacy "since" compatibility.
	inc := pollEventsForTest(t, h, localCaller(), `{"instance_id":"inst-a","since_seq":1}`)
	if inc.ResyncRequired || !reflect.DeepEqual(eventSeqs(t, inc.Events), []uint64{2, 3}) {
		t.Fatalf("since_seq=1 result = %+v seqs=%v", inc, eventSeqs(t, inc.Events))
	}
	legacy := pollEventsForTest(t, h, localCaller(), `{"since":2}`)
	if legacy.ResyncRequired || legacy.Seq != 3 || !reflect.DeepEqual(eventSeqs(t, legacy.Events), []uint64{3}) {
		t.Fatalf("legacy since=2 result = %+v", legacy)
	}
	legacyAll := pollEventsForTest(t, h, localCaller(), `{}`)
	if legacyAll.ResyncRequired || len(legacyAll.Events) != 3 {
		t.Fatalf("default legacy poll = %+v", legacyAll)
	}
	empty := pollEventsForTest(t, h, localCaller(), `{"since_seq":3,"instance_id":"inst-a"}`)
	if empty.ResyncRequired || len(empty.Events) != 0 {
		t.Fatalf("since_seq=head result = %+v", empty)
	}
	if _, err := h.pollEvents(localCaller(), json.RawMessage(`{"kinds":["not.a.kind"]}`)); err == nil {
		t.Fatal("unknown event kind accepted by poll")
	}

	// The subscribe intercept follows the same instance/overflow rules.
	addSinkConn(h, "c1")
	subChanged, subErr := subscribeThroughHandler(t, h, "c1", `{"instance_id":"inst-old","since_seq":0}`)
	if subErr != nil {
		t.Fatalf("subscribe with stale instance failed: %+v", subErr)
	}
	if !subChanged.ResyncRequired || subChanged.ResyncReason != protocol.ResyncInstanceChanged || len(subChanged.Events) != 0 {
		t.Fatalf("stale instance subscribe = %+v", subChanged)
	}
	subOK, subErr := subscribeThroughHandler(t, h, "c1", `{"instance_id":"inst-a","since_seq":0}`)
	if subErr != nil {
		t.Fatalf("subscribe replay failed: %+v", subErr)
	}
	if subOK.ResyncRequired || !reflect.DeepEqual(eventSeqs(t, subOK.Events), []uint64{1, 2, 3}) {
		t.Fatalf("subscribe replay = %+v seqs=%v", subOK, eventSeqs(t, subOK.Events))
	}
	subBeyond, subErr := subscribeThroughHandler(t, h, "c1", `{"instance_id":"inst-a","since_seq":99}`)
	if subErr != nil {
		t.Fatalf("subscribe beyond head failed: %+v", subErr)
	}
	if !subBeyond.ResyncRequired || subBeyond.ResyncReason != protocol.ResyncBufferOverflow || len(subBeyond.Events) != 0 {
		t.Fatalf("subscribe beyond head = %+v", subBeyond)
	}
}

func TestEventPollAppliesCallerScopeFiltering(t *testing.T) {
	h := newEventTestHandler("inst-1")
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "stream"})
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": string(channels.ChangeStreamDelta)})
	h.broadcast(protocol.EventChannelMCP, map[string]any{"tool": "member_manage"})
	h.broadcast(protocol.EventAuthScopeRevoked, map[string]any{"device_id": "dev-1", "scope_rev": 2})
	h.broadcast(protocol.EventCronChanged, map[string]any{})

	all := pollEventsForTest(t, h, localCaller(), `{"since_seq":0}`)
	if len(all.Events) != 6 {
		t.Fatalf("local sees %d events, want all 6", len(all.Events))
	}

	// A chat-only device still sees its own scope revocation (device-scoped).
	chatOnly := pollEventsForTest(t, h, pairedCaller("dev-1", protocol.ScopeChatRead), `{"since_seq":0}`)
	if !reflect.DeepEqual(eventSeqs(t, chatOnly.Events), []uint64{1, 3, 5}) {
		t.Fatalf("chat-only paired sees seqs %v, want [1 3 5]", eventSeqs(t, chatOnly.Events))
	}

	reader := pollEventsForTest(t, h, pairedCaller("dev-1", protocol.ScopeChatRead, protocol.ScopeRuntimeRead), `{"since_seq":0}`)
	if !reflect.DeepEqual(eventSeqs(t, reader.Events), []uint64{1, 2, 3, 5, 6}) {
		t.Fatalf("paired reader sees seqs %v, want [1 2 3 5 6]", eventSeqs(t, reader.Events))
	}
	// channelmcp.Event (seq 4) must never reach any paired device.
	for _, raw := range reader.Events {
		var ev protocol.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Type == protocol.EventChannelMCP {
			t.Fatalf("channelmcp event leaked to paired device: %s", raw)
		}
	}
	// auth.scope_revoked is device-scoped.
	other := pollEventsForTest(t, h, pairedCaller("dev-2", protocol.ScopeChatRead, protocol.ScopeRuntimeRead), `{"since_seq":0}`)
	if !reflect.DeepEqual(eventSeqs(t, other.Events), []uint64{1, 2, 3, 6}) {
		t.Fatalf("other device sees seqs %v, want [1 2 3 6]", eventSeqs(t, other.Events))
	}

	// Kind filter is intersected with visibility.
	filtered := pollEventsForTest(t, h, pairedCaller("dev-1", protocol.ScopeChatRead), `{"since_seq":0,"kinds":["agent.append"]}`)
	if len(filtered.Events) != 0 {
		t.Fatalf("chat-only device received agent events via kinds filter: %v", eventSeqs(t, filtered.Events))
	}
}

func setupPairedTestDevice(t *testing.T) (sessionFile, deviceID string) {
	t.Helper()
	sessionFile = filepath.Join(t.TempDir(), "phone-pairing.json")
	p, err := chatbridge.NewPairing(chatbridge.PairingConfig{
		SessionFile: sessionFile,
		Endpoint:    "100.64.0.1:8787",
		MaxSessions: 4,
	})
	if err != nil {
		t.Fatalf("new pairing: %v", err)
	}
	token, err := p.IssueSession("test-phone")
	if err != nil {
		t.Fatalf("issue session: %v", err)
	}
	device, ok, err := p.AuthenticateDevice(token)
	if err != nil || !ok {
		t.Fatalf("authenticate device: ok=%v err=%v", ok, err)
	}
	return sessionFile, device.ID
}

func TestSubscribeAuthenticatesConnectionAndFiltersLiveEvents(t *testing.T) {
	sessionFile, deviceID := setupPairedTestDevice(t)
	h := newEventTestHandler("instance-1")
	h.pairing = &pairingController{sessionFile: sessionFile, enabled: true, now: time.Now}
	h.pairing.scopeRevoked = h.handleScopeRevoked

	// Existing events fill the replay window.
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "x"})
	h.broadcast(protocol.EventChannelMCP, map[string]any{"tool": "x"})
	h.broadcast(protocol.EventAuthScopeRevoked, map[string]any{"device_id": deviceID, "scope_rev": 2})

	// A paired connection is authenticated live and replayed only within its
	// granted scopes (default mobile scopes include chat:read + runtime:read,
	// but never channelmcp or LocalOnly events).
	pairedSink := addSinkConn(h, "paired-conn")
	h.RegisterDeviceConn("paired-conn", deviceID, 1, nil)
	pairedRes, err := subscribeThroughHandler(t, h, "paired-conn", `{"since_seq":0}`)
	if err != nil {
		t.Fatalf("paired subscribe failed: %+v", err)
	}
	if !reflect.DeepEqual(eventSeqs(t, pairedRes.Events), []uint64{1, 2, 4}) {
		t.Fatalf("paired replay seqs = %v, want [1 2 4]", eventSeqs(t, pairedRes.Events))
	}

	// Live push obeys the same scope filter: agent events arrive, channelmcp
	// stays local, and scope revocation reaches the matching device.
	pairedSink.reset()
	localSink := addSinkConn(h, "local-conn")
	if _, err := subscribeThroughHandler(t, h, "local-conn", `{}`); err != nil {
		t.Fatalf("local subscribe failed: %+v", err)
	}
	localSink.reset()
	h.broadcast(protocol.EventChannelMCP, map[string]any{"tool": "member_manage"})
	if len(pairedSink.snapshot()) != 0 {
		t.Fatalf("channelmcp leaked to paired connection: %+v", pairedSink.snapshot())
	}
	if len(localSink.snapshot()) != 1 {
		t.Fatalf("local connection missed channelmcp frame")
	}
	localSink.reset()
	pairedSink.reset()
	h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "live"})
	if len(pairedSink.snapshot()) != 1 || len(localSink.snapshot()) != 1 {
		t.Fatalf("live agent frame: paired=%d local=%d, want 1/1", len(pairedSink.snapshot()), len(localSink.snapshot()))
	}

	// Optional-token loopback connections never receive local-only events.
	optSink := addSinkConn(h, "optional-conn")
	h.MarkOptionalConn("optional-conn")
	if _, err := subscribeThroughHandler(t, h, "optional-conn", `{}`); err != nil {
		t.Fatalf("optional subscribe failed: %+v", err)
	}
	optSink.reset()
	h.broadcast(protocol.EventChannelMCP, map[string]any{"tool": "x"})
	if len(optSink.snapshot()) != 0 {
		t.Fatalf("channelmcp leaked to optional-token connection")
	}
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	if len(optSink.snapshot()) != 1 {
		t.Fatalf("optional-token connection missed channel.event")
	}

	// Unknown device: unauthorized.
	addSinkConn(h, "ghost-conn")
	h.RegisterDeviceConn("ghost-conn", "missing-device", 1, nil)
	if _, err := subscribeThroughHandler(t, h, "ghost-conn", `{}`); err == nil || err.Code != protocol.CodeUnauthorized {
		t.Fatalf("unknown device subscribe error = %+v, want unauthorized", err)
	}
	// Stale scope revision: forbidden_scope.
	addSinkConn(h, "stale-conn")
	h.RegisterDeviceConn("stale-conn", deviceID, 99, nil)
	if _, err := subscribeThroughHandler(t, h, "stale-conn", `{}`); err == nil || err.Code != protocol.CodeForbiddenScope {
		t.Fatalf("stale rev subscribe error = %+v, want forbidden_scope", err)
	}
	// Unknown event kind is rejected before subscribing.
	if _, err := subscribeThroughHandler(t, h, "local-conn", `{"kinds":["bogus.event"]}`); err == nil || err.Code != protocol.CodeInvalidParams {
		t.Fatalf("bogus kind subscribe error = %+v, want invalid_params", err)
	}
}

func TestSubscribeEnvelopeIDAndResyncKeepalive(t *testing.T) {
	h := newEventTestHandler("inst-sub")
	sink := addSinkConn(h, "sub-conn")
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})

	// The subscribe envelope id is validated like protocol.DecodeRequest before
	// any subscription is created.
	for _, raw := range []string{
		`{"method":"events.subscribe","params":{}}`,
		`{"id":null,"method":"events.subscribe","params":{}}`,
	} {
		frame, ok := h.subscribe("sub-conn", ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(raw)})
		if !ok {
			t.Fatalf("subscribe not intercepted for %s", raw)
		}
		var resp struct {
			Error *protocol.Error `json:"error"`
		}
		if err := json.Unmarshal(frame.Payload, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Error == nil || resp.Error.Code != protocol.CodeInvalidRequest {
			t.Fatalf("subscribe id payload %s error = %+v, want invalid_request", raw, resp.Error)
		}
	}

	// A resync_required replay must still leave the live subscription active.
	res, subErr := subscribeThroughHandler(t, h, "sub-conn", `{"since_seq":999}`)
	if subErr != nil {
		t.Fatalf("resync subscribe failed: %+v", subErr)
	}
	if !res.ResyncRequired || res.ResyncReason != protocol.ResyncBufferOverflow || len(res.Events) != 0 {
		t.Fatalf("resync subscribe = %+v, want buffer_overflow with no events", res)
	}
	sink.reset()
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	if got := len(sink.snapshot()); got != 1 {
		t.Fatalf("live frames after resync subscribe = %d, want 1", got)
	}
}

type handlerRPCResult struct {
	Result json.RawMessage `json:"result"`
	Error  *protocol.Error `json:"error"`
}

func callHandlerRPC(t *testing.T, h *handler, ctx context.Context, raw string) handlerRPCResult {
	t.Helper()
	out := h.rpc.Handle(ctx, []byte(raw))
	var resp handlerRPCResult
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("decode handler response: %v (%s)", err, out)
	}
	return resp
}

func TestHandlerRPCAuthIdempotencyAndDescribeIntegration(t *testing.T) {
	h := newMetaTestHandler(t)
	if err := h.rpc.ValidateAllMeta(); err != nil {
		t.Fatalf("ValidateAllMeta() = %v, want nil", err)
	}

	sessionFile, deviceID := setupPairedTestDevice(t)
	h.pairing = &pairingController{sessionFile: sessionFile, enabled: true, now: time.Now}
	h.pairing.scopeRevoked = h.handleScopeRevoked

	var mutations atomic.Int32
	h.rpc.RegisterWithMeta("test.mutating", rpc.ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			return map[string]int32{"mutation": mutations.Add(1)}, nil
		})
	h.rpc.RegisterWithMeta("test.local", rpc.LocalOnlyMeta(true, false),
		func(context.Context, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
	h.rpc.Register("test.undeclared", func(context.Context, json.RawMessage) (any, error) {
		return map[string]bool{"ok": true}, nil
	})

	localCtx := protocol.WithCaller(context.Background(), localCaller())
	pairedCtx := func(rev uint64, scopes ...string) context.Context {
		return protocol.WithCaller(context.Background(), &protocol.CallerContext{
			Kind:     protocol.CallerPairedDevice,
			DeviceID: deviceID,
			Scopes:   scopes,
			ScopeRev: rev,
		})
	}

	// Missing caller context is rejected even for a public handshake.
	if res := callHandlerRPC(t, h, context.Background(), `{"id":"1","method":"daemon.describe"}`); res.Error == nil || res.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("missing caller describe = %+v, want unauthorized", res.Error)
	}

	// Local caller sees the full handshake and its own instance generation.
	localDescribe := callHandlerRPC(t, h, localCtx, `{"id":"2","method":"daemon.describe"}`)
	if localDescribe.Error != nil {
		t.Fatalf("local describe failed: %+v", localDescribe.Error)
	}
	var desc protocol.DescribeResult
	if err := json.Unmarshal(localDescribe.Result, &desc); err != nil {
		t.Fatal(err)
	}
	if desc.InstanceID != h.instanceID || desc.MaxFrameBytes != protocol.MaxFrameBytes || desc.SchemaVersion != protocol.ContractSchemaVersion {
		t.Fatalf("describe negotiation = %+v", desc)
	}
	if !reflect.DeepEqual(desc.GrantedScopes, []string{protocol.ScopeLocalAdmin}) {
		t.Fatalf("local granted scopes = %v", desc.GrantedScopes)
	}
	for _, method := range []string{protocol.MethodDaemonDescribe, "events.poll", protocol.MethodChatPairScopesGet, protocol.MethodChatPairScopesSet} {
		found := false
		for _, listed := range desc.Methods {
			if listed == method {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("describe methods missing %q", method)
		}
	}

	// A paired client spoofing extra scopes only gets its authoritative ones.
	pairedDescribe := callHandlerRPC(t, h, pairedCtx(1, protocol.ScopeLocalAdmin, protocol.ScopeTerminalUse), `{"id":"3","method":"daemon.describe"}`)
	if pairedDescribe.Error != nil {
		t.Fatalf("paired describe failed: %+v", pairedDescribe.Error)
	}
	var pairedDesc protocol.DescribeResult
	if err := json.Unmarshal(pairedDescribe.Result, &pairedDesc); err != nil {
		t.Fatal(err)
	}
	wantDefault := map[string]bool{}
	for _, scope := range protocol.DefaultMobileScopes() {
		wantDefault[scope] = true
	}
	if len(pairedDesc.GrantedScopes) != len(wantDefault) {
		t.Fatalf("paired granted scopes = %v, want default mobile scopes", pairedDesc.GrantedScopes)
	}
	for _, scope := range pairedDesc.GrantedScopes {
		if !wantDefault[scope] {
			t.Fatalf("paired granted scope %q is not a default mobile scope", scope)
		}
	}
	if pairedDesc.InstanceID != h.instanceID {
		t.Fatalf("paired describe instance_id = %q, want %q", pairedDesc.InstanceID, h.instanceID)
	}

	// events.poll goes through the real middleware chain and applies event-level
	// visibility: paired callers receive channel/agent events, never channelmcp.
	h.broadcast(protocol.EventChannelEvent, map[string]any{"reason": "message.created"})
	h.broadcast(channelmcp.Event, map[string]any{"ok": true})
	h.broadcast(protocol.EventAgentAppend, map[string]any{"turn": "t1"})
	pairedPoll := callHandlerRPC(t, h, pairedCtx(1), `{"id":"poll-1","method":"events.poll","params":{"since_seq":0}}`)
	if pairedPoll.Error != nil {
		t.Fatalf("paired events.poll failed: %+v", pairedPoll.Error)
	}
	var pollOut struct {
		InstanceID string            `json:"instance_id"`
		HeadSeq    uint64            `json:"head_seq"`
		Events     []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal(pairedPoll.Result, &pollOut); err != nil {
		t.Fatal(err)
	}
	if pollOut.InstanceID != h.instanceID || pollOut.HeadSeq != 3 {
		t.Fatalf("paired poll envelope = %+v", pollOut)
	}
	var pairedTypes []string
	for _, raw := range pollOut.Events {
		var env struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		pairedTypes = append(pairedTypes, env.Type)
	}
	if !reflect.DeepEqual(pairedTypes, []string{protocol.EventChannelEvent, protocol.EventAgentAppend}) {
		t.Fatalf("paired poll event types = %v, want channel + agent only", pairedTypes)
	}
	localPoll := callHandlerRPC(t, h, localCtx, `{"id":"poll-2","method":"events.poll","params":{"since_seq":3}}`)
	if localPoll.Error != nil {
		t.Fatalf("local events.poll failed: %+v", localPoll.Error)
	}
	if !json.Valid(localPoll.Result) || (!strings.Contains(string(localPoll.Result), `"events":null`) && !strings.Contains(string(localPoll.Result), `"events":[]`)) {
		t.Fatalf("empty poll response must keep events array for v1 compatibility: %s", localPoll.Result)
	}

	// Stale scope revision is rejected before idempotency bookkeeping.
	if res := callHandlerRPC(t, h, pairedCtx(0, protocol.ScopeChatSend), `{"id":"4","method":"test.mutating","idempotency_key":"k0","params":{}}`); res.Error == nil || res.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("stale rev call = %+v, want forbidden_scope", res.Error)
	}

	// Paired callers must supply idempotency_key for mutating non-idempotent
	// methods; local and optional-token callers remain compatible without one.
	if res := callHandlerRPC(t, h, pairedCtx(1), `{"id":"5","method":"test.mutating","params":{}}`); res.Error == nil || res.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("paired missing key = %+v, want invalid_params", res.Error)
	}
	if res := callHandlerRPC(t, h, localCtx, `{"id":"6","method":"test.mutating","params":{}}`); res.Error != nil {
		t.Fatalf("local without key failed: %+v", res.Error)
	}
	optionalCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerOptionalToken})
	if res := callHandlerRPC(t, h, optionalCtx, `{"id":"7","method":"test.mutating","params":{}}`); res.Error != nil {
		t.Fatalf("optional-token without key failed: %+v", res.Error)
	}

	// End-to-end replay and conflict detection through the real handler chain.
	before := mutations.Load()
	first := callHandlerRPC(t, h, pairedCtx(1), `{"id":"8","method":"test.mutating","idempotency_key":"mut-1","params":{"x":1}}`)
	if first.Error != nil {
		t.Fatalf("paired keyed call failed: %+v", first.Error)
	}
	replay := callHandlerRPC(t, h, pairedCtx(1), `{"id":"9","method":"test.mutating","idempotency_key":"mut-1","params":{"x":1}}`)
	if replay.Error != nil || string(replay.Result) != string(first.Result) {
		t.Fatalf("pair replay = %+v / %s, want %s", replay.Error, replay.Result, first.Result)
	}
	if mutations.Load() != before+1 {
		t.Fatalf("handler mutations = %d, want %d", mutations.Load(), before+1)
	}
	if res := callHandlerRPC(t, h, pairedCtx(1), `{"id":"10","method":"test.mutating","idempotency_key":"mut-1","params":{"x":2}}`); res.Error == nil || res.Error.Code != protocol.CodeIdempotencyConflict {
		t.Fatalf("conflict = %+v, want idempotency_conflict", res.Error)
	}

	// Local-only and undeclared methods fail closed for paired callers.
	if res := callHandlerRPC(t, h, pairedCtx(1), `{"id":"11","method":"test.local","params":{}}`); res.Error == nil || res.Error.Code != protocol.CodeLocalOnly {
		t.Fatalf("paired local-only = %+v, want local_only", res.Error)
	}
	if res := callHandlerRPC(t, h, pairedCtx(1), `{"id":"12","method":"test.undeclared","params":{}}`); res.Error == nil {
		t.Fatal("undeclared method succeeded for paired caller")
	}
	if res := callHandlerRPC(t, h, localCtx, `{"id":"13","method":"test.local","params":{}}`); res.Error != nil {
		t.Fatalf("local call to local-only failed: %+v", res.Error)
	}
}

func TestDeltaRingOverflowRecoveryPolicy(t *testing.T) {
	h := newEventTestHandler("inst-delta")
	h.broadcast(protocol.EventCronChanged, map[string]any{"n": 0})
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	// Three early channel stream deltas are guaranteed to be evicted by the
	// following agent append flood.
	for i := 0; i < 3; i++ {
		h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": string(channels.ChangeStreamDelta)})
	}
	for i := 0; i < deltaRingCapacity+8; i++ {
		h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "chunk"})
	}
	// 3 + 520 delta events were appended; 11 were evicted (seq 3..13).
	if h.deltaEvictedMaxSeq != 13 {
		t.Fatalf("deltaEvictedMaxSeq = %d, want 13", h.deltaEvictedMaxSeq)
	}

	// Explicit agent.append across the incomplete delta window must resync.
	resync := pollEventsForTest(t, h, localCaller(), `{"since_seq":1,"kinds":["agent.append"]}`)
	if !resync.ResyncRequired || resync.ResyncReason != protocol.ResyncBufferOverflow || len(resync.Events) != 0 {
		t.Fatalf("explicit agent.append overflow = %+v, want buffer_overflow with no events", resync)
	}

	// Status-only requests still recover from the complete status ring and omit
	// the truncated delta tail instead of stitching partial deltas.
	statusOnly := pollEventsForTest(t, h, localCaller(), `{"since_seq":1}`)
	if statusOnly.ResyncRequired || !reflect.DeepEqual(eventSeqs(t, statusOnly.Events), []uint64{2}) {
		t.Fatalf("status-only poll = %+v seqs=%v, want [2]", statusOnly, eventSeqs(t, statusOnly.Events))
	}
	// channel.event is not an explicit streaming-agent request: status channel
	// events survive, stream deltas from the incomplete delta ring are omitted.
	channelOnly := pollEventsForTest(t, h, localCaller(), `{"since_seq":1,"kinds":["channel.event"]}`)
	if channelOnly.ResyncRequired || !reflect.DeepEqual(eventSeqs(t, channelOnly.Events), []uint64{2}) {
		t.Fatalf("channel-only poll = %+v seqs=%v, want [2]", channelOnly, eventSeqs(t, channelOnly.Events))
	}
	// Legacy default replay also omits the incomplete delta ring.
	legacyAll := pollEventsForTest(t, h, localCaller(), `{}`)
	if legacyAll.ResyncRequired || !reflect.DeepEqual(eventSeqs(t, legacyAll.Events), []uint64{1, 2}) {
		t.Fatalf("legacy poll = %+v seqs=%v, want [1 2]", legacyAll, eventSeqs(t, legacyAll.Events))
	}

	// Once the cursor reaches the retained delta boundary, agent deltas replay
	// completely without a resync.
	complete := pollEventsForTest(t, h, localCaller(), `{"since_seq":13,"kinds":["agent.append"]}`)
	if complete.ResyncRequired {
		t.Fatalf("complete delta window requested resync: %+v", complete)
	}
	if len(complete.Events) != deltaRingCapacity {
		t.Fatalf("retained delta events = %d, want %d", len(complete.Events), deltaRingCapacity)
	}
	seqs := eventSeqs(t, complete.Events)
	if seqs[0] != 14 || seqs[len(seqs)-1] != 525 {
		t.Fatalf("retained delta seqs = %d..%d, want 14..525", seqs[0], seqs[len(seqs)-1])
	}
}

func TestLiveOnlySubscribeSurvivesDeltaOverflow(t *testing.T) {
	h := newEventTestHandler("inst-live")
	sink := addSinkConn(h, "live-conn")
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	for i := 0; i < deltaRingCapacity+8; i++ {
		h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "chunk"})
	}
	if h.deltaEvictedMaxSeq == 0 {
		t.Fatal("delta ring did not evict; test setup is wrong")
	}

	// A live-only subscription carries no cursor, so it must not be rejected
	// just because historical deltas were evicted, and must stay live.
	live, subErr := subscribeThroughHandler(t, h, "live-conn", `{"kinds":["agent.append"]}`)
	if subErr != nil {
		t.Fatalf("live-only subscribe failed: %+v", subErr)
	}
	if live.ResyncRequired || live.ResyncReason != "" || len(live.Events) != 0 {
		t.Fatalf("live-only subscribe = %+v, want no resync and no replay", live)
	}
	sink.reset()
	h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "after"})
	if got := len(sink.snapshot()); got != 1 {
		t.Fatalf("live frames after delta overflow = %d, want 1", got)
	}

	// An explicit cursor that reaches into the evicted delta window still
	// reports buffer_overflow so the caller can recover from a snapshot.
	addSinkConn(h, "cursor-conn")
	overflow, subErr := subscribeThroughHandler(t, h, "cursor-conn", `{"since_seq":0,"kinds":["agent.append"]}`)
	if subErr != nil {
		t.Fatalf("cursor subscribe failed: %+v", subErr)
	}
	if !overflow.ResyncRequired || overflow.ResyncReason != protocol.ResyncBufferOverflow || len(overflow.Events) != 0 {
		t.Fatalf("cursor subscribe = %+v, want buffer_overflow with no events", overflow)
	}
}

func TestFrameLimitDegradesRecoveryToResync(t *testing.T) {
	h := newMetaTestHandler(t)
	bigPad := strings.Repeat("a", 1100)
	for i := 0; i < statusRingCapacity; i++ {
		h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message", "pad": bigPad})
	}
	localCtx := protocol.WithCaller(context.Background(), localCaller())

	// events.poll goes through the real middleware chain and must degrade an
	// unframeable replay into an explicit resync instead of payload_too_large.
	pollRes := callHandlerRPC(t, h, localCtx, `{"id":"big-poll","method":"events.poll","params":{"since_seq":0}}`)
	if pollRes.Error != nil {
		t.Fatalf("oversized events.poll returned transport error: %+v", pollRes.Error)
	}
	var pollOut struct {
		HeadSeq        uint64            `json:"head_seq"`
		ResyncRequired bool              `json:"resync_required"`
		ResyncReason   string            `json:"resync_reason"`
		Events         []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal(pollRes.Result, &pollOut); err != nil {
		t.Fatal(err)
	}
	if !pollOut.ResyncRequired || pollOut.ResyncReason != protocol.ResyncBufferOverflow || len(pollOut.Events) != 0 {
		t.Fatalf("oversized poll result = %+v, want buffer_overflow with no events", pollOut)
	}
	if pollOut.HeadSeq != statusRingCapacity {
		t.Fatalf("oversized poll head_seq = %d, want %d", pollOut.HeadSeq, statusRingCapacity)
	}

	// events.subscribe degrades the same way but keeps the live subscription.
	subSink := addSinkConn(h, "big-sub")
	subRes, subErr := subscribeThroughHandler(t, h, "big-sub", `{"since_seq":0}`)
	if subErr != nil {
		t.Fatalf("oversized subscribe failed: %+v", subErr)
	}
	if !subRes.ResyncRequired || subRes.ResyncReason != protocol.ResyncBufferOverflow || len(subRes.Events) != 0 {
		t.Fatalf("oversized subscribe result = resync=%v reason=%q events=%d, want buffer_overflow with none",
			subRes.ResyncRequired, subRes.ResyncReason, len(subRes.Events))
	}
	subSink.reset()
	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	if got := len(subSink.snapshot()); got != 1 {
		t.Fatalf("live frames after degraded subscribe = %d, want 1", got)
	}
}

func TestEventsPollIndependentScopeThroughMiddleware(t *testing.T) {
	sessionFile, deviceID := setupPairedTestDevice(t)
	h := newMetaTestHandler(t)
	h.pairing = &pairingController{sessionFile: sessionFile, enabled: true, now: time.Now}
	// Keep the event stream deterministic: scope changes here must not emit
	// auth.scope_revoked broadcasts.
	h.pairing.scopeRevoked = nil

	h.broadcast(protocol.EventChannelEvent, map[string]any{"kind": "message"})
	h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "chunk"})
	h.broadcast(protocol.EventQuotaChanged, map[string]any{"source": "s1"})
	h.broadcast(channelmcp.Event, map[string]any{"ok": true})

	poll := func(rev uint64) ([]string, *protocol.Error) {
		ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
			Kind:     protocol.CallerPairedDevice,
			DeviceID: deviceID,
			ScopeRev: rev,
		})
		res := callHandlerRPC(t, h, ctx, `{"id":"poll","method":"events.poll","params":{"since_seq":0}}`)
		if res.Error != nil {
			return nil, res.Error
		}
		var out struct {
			Events []json.RawMessage `json:"events"`
		}
		if err := json.Unmarshal(res.Result, &out); err != nil {
			t.Fatal(err)
		}
		var types []string
		for _, raw := range out.Events {
			var env struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatal(err)
			}
			types = append(types, env.Type)
		}
		return types, nil
	}
	setScopes := func(scopes []string) uint64 {
		device, err := h.pairing.setDeviceScopes(deviceID, scopes)
		if err != nil {
			t.Fatalf("setDeviceScopes(%v): %v", scopes, err)
		}
		return device.ScopeRev
	}

	// Default mobile scopes include chat:read, runtime:read and quota:read, so
	// channel, runtime and quota events are visible while local-only events
	// (channelmcp) stay hidden.
	initial, ok := h.pairing.deviceByID(deviceID)
	if !ok {
		t.Fatal("paired test device missing")
	}
	types, pollErr := poll(initial.ScopeRev)
	if pollErr != nil {
		t.Fatalf("default-scope poll failed: %+v", pollErr)
	}
	if !reflect.DeepEqual(types, []string{
		protocol.EventChannelEvent,
		protocol.EventAgentAppend,
		protocol.EventQuotaChanged,
	}) {
		t.Fatalf("default-scope event types = %v, want channel + agent + quota", types)
	}

	// Every authenticated device may subscribe/poll; individual scopes only
	// expose their own event kinds.
	cases := []struct {
		name   string
		scopes []string
		want   []string
	}{
		{"chat:read", []string{protocol.ScopeChatRead}, []string{protocol.EventChannelEvent}},
		{"runtime:read", []string{protocol.ScopeRuntimeRead}, []string{protocol.EventAgentAppend}},
		{"quota:read", []string{protocol.ScopeQuotaRead}, []string{protocol.EventQuotaChanged}},
		{"files:read", []string{protocol.ScopeFilesRead}, nil},
		{"no scopes", nil, nil},
	}
	for _, tc := range cases {
		rev := setScopes(tc.scopes)
		got, err := poll(rev)
		if err != nil {
			t.Fatalf("%s poll failed: %+v", tc.name, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s poll event types = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Subscription being public must not widen scoped domain methods: a
	// quota:read-only or files:read-only device still cannot list channels.
	for _, scopes := range [][]string{{protocol.ScopeQuotaRead}, {protocol.ScopeFilesRead}, nil} {
		rev := setScopes(scopes)
		ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
			Kind:     protocol.CallerPairedDevice,
			DeviceID: deviceID,
			ScopeRev: rev,
		})
		res := callHandlerRPC(t, h, ctx, `{"id":"list","method":"channels.list","params":{}}`)
		if res.Error == nil || res.Error.Code != protocol.CodeForbiddenScope {
			t.Fatalf("scopes %v channels.list error = %+v, want forbidden_scope", scopes, res.Error)
		}
	}

	// A stale scope revision is still rejected for the public subscription method.
	if _, pollErr = poll(1); pollErr == nil || pollErr.Code != protocol.CodeForbiddenScope {
		t.Fatalf("stale-revision poll error = %+v, want forbidden_scope", pollErr)
	}
}
