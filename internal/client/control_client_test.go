package client

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type rpcEnvelope struct {
	ID             json.RawMessage `json:"id"`
	Method         string          `json:"method"`
	Params         json.RawMessage `json:"params"`
	IdempotencyKey string          `json:"idempotency_key"`
}

type subscribeRecord struct {
	conn   net.Conn
	params map[string]any
}

type controlRig struct {
	t        *testing.T
	dials    atomic.Int32
	subCalls atomic.Int32
	mu       sync.Mutex
	conns    []net.Conn
	writeMu  sync.Mutex

	subscribes chan subscribeRecord
	rpcs       chan rpcEnvelope

	onSubscribe func(call int, params map[string]any) any
	onRPC       func(rpcEnvelope) (any, *protocol.Error)
}

func newControlRig(t *testing.T, onSubscribe func(call int, params map[string]any) any, onRPC func(rpcEnvelope) (any, *protocol.Error)) *controlRig {
	t.Helper()
	r := &controlRig{
		t:           t,
		subscribes:  make(chan subscribeRecord, 8),
		rpcs:        make(chan rpcEnvelope, 64),
		onSubscribe: onSubscribe,
		onRPC:       onRPC,
	}
	t.Cleanup(r.Close)
	return r
}

func (r *controlRig) Dial() (*ipc.Client, error) {
	r.dials.Add(1)
	clientSide, serverSide := net.Pipe()
	r.mu.Lock()
	r.conns = append(r.conns, serverSide)
	r.mu.Unlock()
	go r.serve(serverSide)
	return ipc.NewClient(clientSide), nil
}

func (r *controlRig) Close() {
	r.mu.Lock()
	conns := r.conns
	r.conns = nil
	r.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (r *controlRig) writeRaw(conn net.Conn, payload []byte) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if err := ipc.WriteFrame(conn, ipc.Frame{Type: ipc.TypeRPC, Payload: payload}); err != nil {
		r.t.Logf("control rig write: %v", err)
	}
}

func (r *controlRig) writeReply(conn net.Conn, id json.RawMessage, result any, perr *protocol.Error) {
	reply := map[string]any{"id": id}
	if perr != nil {
		reply["error"] = perr
	} else {
		reply["result"] = result
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		r.t.Errorf("marshal reply: %v", err)
		return
	}
	r.writeRaw(conn, raw)
}

func (r *controlRig) serve(conn net.Conn) {
	for {
		f, err := ipc.ReadFrame(conn)
		if err != nil {
			return
		}
		if f.Type != ipc.TypeRPC {
			continue
		}
		var env rpcEnvelope
		if err := json.Unmarshal(f.Payload, &env); err != nil {
			return
		}
		if env.Method == "events.subscribe" {
			var params map[string]any
			_ = json.Unmarshal(env.Params, &params)
			call := int(r.subCalls.Add(1))
			var result any
			if r.onSubscribe != nil {
				result = r.onSubscribe(call, params)
			}
			r.writeReply(conn, env.ID, result, nil)
			// Announce the subscription only after its response was written so
			// tests that send live events after reading this channel observe the
			// response first on the wire.
			r.subscribes <- subscribeRecord{conn: conn, params: params}
			continue
		}
		r.rpcs <- env
		var result any
		var perr *protocol.Error
		if r.onRPC != nil {
			result, perr = r.onRPC(env)
		}
		r.writeReply(conn, env.ID, result, perr)
	}
}

func (r *controlRig) sendEvent(conn net.Conn, seq uint64, instanceID, typ string) {
	payload := json.RawMessage(`{}`)
	raw, err := protocol.EncodeEventRaw(instanceID, seq, typ, payload)
	if err != nil {
		r.t.Fatalf("EncodeEventRaw: %v", err)
	}
	r.writeRaw(conn, raw)
}

func waitState(t *testing.T, ch <-chan bool, want bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case got := <-ch:
			if got == want {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for connection state %v", want)
		}
	}
}

func waitDone(t *testing.T, c *ControlClient) {
	t.Helper()
	select {
	case <-c.loopDone:
	case <-time.After(3 * time.Second):
		t.Fatal("control event loop did not exit after Close")
	}
}

func eventRaw(t *testing.T, instanceID string, seq uint64, typ string) json.RawMessage {
	t.Helper()
	raw, err := protocol.EncodeEventRaw(instanceID, seq, typ, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("EncodeEventRaw: %v", err)
	}
	return raw
}

func eventsRaw(t *testing.T, instanceID string, seqs ...uint64) []json.RawMessage {
	t.Helper()
	out := make([]json.RawMessage, 0, len(seqs))
	for _, seq := range seqs {
		out = append(out, eventRaw(t, instanceID, seq, "channels.message"))
	}
	return out
}

func TestControlReconnectReplaysMissedEvents(t *testing.T) {
	rig := newControlRig(t, func(call int, params map[string]any) any {
		switch call {
		case 1:
			return map[string]any{"instance_id": "inst-1", "head_seq": 0, "events": []json.RawMessage{}}
		case 2:
			return map[string]any{"instance_id": "inst-1", "head_seq": 4, "events": eventsRaw(t, "inst-1", 3, 4)}
		default:
			return map[string]any{"instance_id": "inst-1", "head_seq": 4, "events": []json.RawMessage{}}
		}
	}, nil)

	events := make(chan protocol.Event, 16)
	states := make(chan bool, 32)
	c, err := DialControlWith(rig.Dial, func(ev protocol.Event) { events <- ev }, WithBackoff(5*time.Millisecond, 20*time.Millisecond))
	if err != nil {
		t.Fatalf("DialControlWith: %v", err)
	}
	c.SetOnState(func(ok bool) { states <- ok })
	t.Cleanup(func() {
		c.Close()
		waitDone(t, c)
	})

	first := waitFor(t, rig.subscribes, "first subscribe")
	if _, ok := first.params["instance_id"]; ok {
		t.Fatalf("first subscribe must not carry instance_id: %v", first.params)
	}
	if _, ok := first.params["since_seq"]; ok {
		t.Fatalf("first subscribe must not carry since_seq: %v", first.params)
	}
	kinds, ok := first.params["kinds"].([]any)
	if !ok || len(kinds) != 0 {
		t.Fatalf("first subscribe kinds = %v", first.params["kinds"])
	}

	rig.sendEvent(first.conn, 1, "inst-1", "channels.message")
	rig.sendEvent(first.conn, 2, "inst-1", "channels.message")
	for _, want := range []uint64{1, 2} {
		ev := waitFor(t, events, "live event")
		if ev.Seq != want || ev.InstanceID != "inst-1" {
			t.Fatalf("live event = %+v, want seq %d", ev, want)
		}
	}

	_ = first.conn.Close()
	waitState(t, states, false)

	second := waitFor(t, rig.subscribes, "second subscribe")
	if second.params["instance_id"] != "inst-1" {
		t.Fatalf("second subscribe instance_id = %v", second.params["instance_id"])
	}
	if second.params["since_seq"] != float64(2) {
		t.Fatalf("second subscribe since_seq = %v, want 2", second.params["since_seq"])
	}
	waitState(t, states, true)
	for _, want := range []uint64{3, 4} {
		ev := waitFor(t, events, "replayed event")
		if ev.Seq != want || ev.InstanceID != "inst-1" {
			t.Fatalf("replayed event = %+v, want seq %d", ev, want)
		}
	}

	_ = second.conn.Close()
	waitState(t, states, false)
	third := waitFor(t, rig.subscribes, "third subscribe")
	if third.params["since_seq"] != float64(4) {
		t.Fatalf("third subscribe since_seq = %v, want 4", third.params["since_seq"])
	}

	c.Close()
	c.Close() // idempotent
	waitDone(t, c)
}

func TestControlResyncReasons(t *testing.T) {
	cases := []struct {
		name         string
		firstHead    uint64
		firstEvent   uint64
		firstSince   float64
		resyncResult map[string]any
		wantInfo     ResyncInfo
		wantNextInst string
		wantNextSeq  float64
	}{
		{
			name:       "instance_changed",
			firstHead:  7,
			firstEvent: 8,
			firstSince: 8,
			resyncResult: map[string]any{
				"instance_id": "inst-2", "head_seq": 0, "resync_required": true, "resync_reason": "instance_changed",
			},
			wantInfo:     ResyncInfo{InstanceID: "inst-2", HeadSeq: 0, Reason: "instance_changed"},
			wantNextInst: "inst-2",
			wantNextSeq:  0,
		},
		{
			name:       "buffer_overflow",
			firstHead:  3,
			firstEvent: 0,
			firstSince: 3,
			resyncResult: map[string]any{
				"instance_id": "inst-1", "head_seq": 4096, "resync_required": true, "resync_reason": "buffer_overflow",
			},
			wantInfo:     ResyncInfo{InstanceID: "inst-1", HeadSeq: 4096, Reason: "buffer_overflow"},
			wantNextInst: "inst-1",
			wantNextSeq:  4096,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newControlRig(t, func(call int, params map[string]any) any {
				switch call {
				case 1:
					return map[string]any{"instance_id": "inst-1", "head_seq": tc.firstHead, "events": []json.RawMessage{}}
				case 2:
					return tc.resyncResult
				default:
					return map[string]any{"instance_id": tc.wantNextInst, "head_seq": tc.wantNextSeq, "events": []json.RawMessage{}}
				}
			}, nil)

			events := make(chan protocol.Event, 8)
			resyncs := make(chan ResyncInfo, 4)
			c, err := DialControlWith(rig.Dial, func(ev protocol.Event) { events <- ev }, WithBackoff(5*time.Millisecond, 20*time.Millisecond))
			if err != nil {
				t.Fatalf("DialControlWith: %v", err)
			}
			c.SetOnResync(func(info ResyncInfo) { resyncs <- info })
			t.Cleanup(func() {
				c.Close()
				waitDone(t, c)
			})

			first := waitFor(t, rig.subscribes, "first subscribe")
			if tc.firstEvent > 0 {
				rig.sendEvent(first.conn, tc.firstEvent, "inst-1", "channels.message")
				ev := waitFor(t, events, "live event")
				if ev.Seq != tc.firstEvent {
					t.Fatalf("live event = %+v", ev)
				}
			}
			_ = first.conn.Close()

			second := waitFor(t, rig.subscribes, "second subscribe")
			if second.params["since_seq"] != tc.firstSince {
				t.Fatalf("second subscribe since_seq = %v, want %v", second.params["since_seq"], tc.firstSince)
			}
			info := waitFor(t, resyncs, "resync info")
			if info != tc.wantInfo {
				t.Fatalf("resync info = %+v, want %+v", info, tc.wantInfo)
			}

			_ = second.conn.Close()
			third := waitFor(t, rig.subscribes, "third subscribe")
			if third.params["instance_id"] != tc.wantNextInst {
				t.Fatalf("third subscribe instance_id = %v, want %q", third.params["instance_id"], tc.wantNextInst)
			}
			if third.params["since_seq"] != tc.wantNextSeq {
				t.Fatalf("third subscribe since_seq = %v, want %v", third.params["since_seq"], tc.wantNextSeq)
			}
			c.Close()
			waitDone(t, c)
		})
	}
}

func TestControlLegacySubscribeResponsesCompatible(t *testing.T) {
	cases := []struct {
		name   string
		result map[string]any
	}{
		{name: "empty_object", result: map[string]any{}},
		{name: "ok_true", result: map[string]any{"ok": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newControlRig(t, func(int, map[string]any) any { return tc.result }, nil)
			events := make(chan protocol.Event, 8)
			resyncs := make(chan ResyncInfo, 4)
			states := make(chan bool, 8)
			c, err := DialControlWith(rig.Dial, func(ev protocol.Event) { events <- ev }, WithBackoff(5*time.Millisecond, 20*time.Millisecond))
			if err != nil {
				t.Fatalf("DialControlWith: %v", err)
			}
			c.SetOnResync(func(info ResyncInfo) { resyncs <- info })
			c.SetOnState(func(ok bool) { states <- ok })
			t.Cleanup(func() {
				c.Close()
				waitDone(t, c)
			})

			first := waitFor(t, rig.subscribes, "first subscribe")
			if _, ok := first.params["instance_id"]; ok {
				t.Fatalf("legacy first subscribe carried instance_id: %v", first.params)
			}
			rig.sendEvent(first.conn, 1, "", "channels.message")
			ev := waitFor(t, events, "live event")
			if ev.Seq != 1 {
				t.Fatalf("live event = %+v", ev)
			}
			_ = first.conn.Close()
			waitState(t, states, false)
			second := waitFor(t, rig.subscribes, "second subscribe")
			if _, ok := second.params["instance_id"]; ok {
				t.Fatalf("legacy reconnect carried instance_id: %v", second.params)
			}
			if _, ok := second.params["since_seq"]; ok {
				t.Fatalf("legacy reconnect carried since_seq: %v", second.params)
			}
			select {
			case info := <-resyncs:
				t.Fatalf("legacy response triggered resync: %+v", info)
			case <-time.After(80 * time.Millisecond):
			}
			waitState(t, states, true)
		})
	}
}

func TestControlCallRPCAndIdempotencyKey(t *testing.T) {
	rig := newControlRig(t, func(int, map[string]any) any {
		return map[string]any{"instance_id": "inst-1", "head_seq": 0, "events": []json.RawMessage{}}
	}, func(env rpcEnvelope) (any, *protocol.Error) {
		switch env.Method {
		case "ping":
			return map[string]any{"pong": true}, nil
		case "echo":
			return map[string]any{"key": env.IdempotencyKey}, nil
		case "fail":
			return nil, protocol.Errorf(protocol.CodeForbiddenScope, "denied")
		default:
			return nil, protocol.Errorf(protocol.CodeNotFound, "unknown method")
		}
	})
	c, err := DialControlWith(rig.Dial, nil, WithBackoff(5*time.Millisecond, 20*time.Millisecond))
	if err != nil {
		t.Fatalf("DialControlWith: %v", err)
	}
	t.Cleanup(func() {
		c.Close()
		waitDone(t, c)
	})
	_ = waitFor(t, rig.subscribes, "subscribe")

	var ping struct {
		Pong bool `json:"pong"`
	}
	if err := c.CallRPC("ping", nil, &ping); err != nil || !ping.Pong {
		t.Fatalf("CallRPC ping = (%+v, %v)", ping, err)
	}
	env := waitFor(t, rig.rpcs, "ping envelope")
	if env.Method != "ping" || env.IdempotencyKey == "" {
		t.Fatalf("ping envelope = %+v", env)
	}

	if err := c.CallRPCContext(context.Background(), "ping", map[string]any{"n": 2}, &ping); err != nil || !ping.Pong {
		t.Fatalf("CallRPCContext ping = (%+v, %v)", ping, err)
	}
	env = waitFor(t, rig.rpcs, "context ping envelope")
	if env.Method != "ping" || string(env.Params) != `{"n":2}` {
		t.Fatalf("context ping envelope = %+v params=%s", env, env.Params)
	}

	var echo struct {
		Key string `json:"key"`
	}
	if err := c.CallRPCWithIdempotencyKey(context.Background(), "echo", nil, "key-123", &echo); err != nil {
		t.Fatalf("CallRPCWithIdempotencyKey: %v", err)
	}
	if echo.Key != "key-123" {
		t.Fatalf("echo key = %q", echo.Key)
	}
	env = waitFor(t, rig.rpcs, "echo envelope")
	if env.Method != "echo" || env.IdempotencyKey != "key-123" {
		t.Fatalf("echo envelope = %+v", env)
	}

	err = c.CallRPC("fail", nil, nil)
	var coded *protocol.Error
	if !errors.As(err, &coded) {
		t.Fatalf("CallRPC fail = %T %v, want protocol error", err, err)
	}
	if coded.Code != protocol.CodeForbiddenScope || coded.Message != "denied" {
		t.Fatalf("coded error = %+v", coded)
	}
	failEnv := waitFor(t, rig.rpcs, "fail envelope")
	if failEnv.Method != "fail" {
		t.Fatalf("fail envelope = %+v", failEnv)
	}
}

func TestControlCallContextCancelRecyclesSockets(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	var subCount atomic.Int32
	rig := newControlRig(t, func(call int, params map[string]any) any {
		subCount.Add(1)
		return map[string]any{"instance_id": "inst-1", "head_seq": 0, "events": []json.RawMessage{}}
	}, func(env rpcEnvelope) (any, *protocol.Error) {
		switch env.Method {
		case "slow":
			<-release
			return map[string]any{"ok": true}, nil
		case "ping":
			return map[string]any{"pong": true}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeNotFound, "unknown method")
		}
	})
	states := make(chan bool, 16)
	c, err := DialControlWith(rig.Dial, nil, WithBackoff(5*time.Millisecond, 20*time.Millisecond))
	if err != nil {
		t.Fatalf("DialControlWith: %v", err)
	}
	c.SetOnState(func(ok bool) { states <- ok })
	t.Cleanup(func() {
		c.Close()
		unblock()
		waitDone(t, c)
	})
	_ = waitFor(t, rig.subscribes, "first subscribe")

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if err := c.CallRPCContext(ctx, "slow", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CallRPCContext = %v, want deadline exceeded", err)
	}

	// The cancelled call recycled the event stream, so the control loop must
	// reconnect and the next request must use a fresh call socket.
	_ = waitFor(t, rig.subscribes, "reconnect subscribe")
	waitState(t, states, true)
	var ping struct {
		Pong bool `json:"pong"`
	}
	if err := c.CallRPC("ping", nil, &ping); err != nil || !ping.Pong {
		t.Fatalf("ping after reconnect = (%+v, %v)", ping, err)
	}
	if subCount.Load() < 2 {
		t.Fatalf("subscribe count = %d, want at least 2", subCount.Load())
	}
}

func TestControlMCPEventDispatchedToRouter(t *testing.T) {
	calls := make(chan channelmcp.Call, 2)
	var frames atomic.Int32
	rig := newControlRig(t, func(int, map[string]any) any {
		return map[string]any{"instance_id": "inst-1", "head_seq": 0, "events": []json.RawMessage{}}
	}, func(env rpcEnvelope) (any, *protocol.Error) {
		if env.Method != channelmcp.Method {
			return nil, protocol.Errorf(protocol.CodeNotFound, "unknown method")
		}
		var frame channelmcp.Frame
		if err := json.Unmarshal(env.Params, &frame); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "bad frame: %v", err)
		}
		if frames.Add(1) == 1 {
			body, _ := json.Marshal(channelmcp.Call{Name: "ping"})
			return channelmcp.Frame{Ticket: frame.Ticket, Offset: 0, Bytes: body, Final: true}, nil
		}
		return channelmcp.Frame{Ticket: frame.Ticket}, nil
	})
	events := make(chan protocol.Event, 4)
	c, err := DialControlWith(rig.Dial, func(ev protocol.Event) { events <- ev }, WithBackoff(5*time.Millisecond, 20*time.Millisecond))
	if err != nil {
		t.Fatalf("DialControlWith: %v", err)
	}
	t.Cleanup(func() {
		c.Close()
		waitDone(t, c)
	})
	c.MCP.Bind("sess-1", func(t channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
		calls <- call
		return channelmcp.Result{Text: "done"}
	})
	first := waitFor(t, rig.subscribes, "subscribe")

	ticket := json.RawMessage(`{"Attempt":"a1","ID":"sess-1","Key":"k1","Turn":1}`)
	raw, err := protocol.EncodeEventRaw("inst-1", 1, channelmcp.Event, ticket)
	if err != nil {
		t.Fatalf("EncodeEventRaw: %v", err)
	}
	rig.writeRaw(first.conn, raw)
	call := waitFor(t, calls, "MCP call")
	if call.Name != "ping" {
		t.Fatalf("MCP call = %+v", call)
	}
	select {
	case ev := <-events:
		t.Fatalf("MCP event leaked to onEvent: %+v", ev)
	case <-time.After(80 * time.Millisecond):
	}
}

func TestControlClientForTestHelper(t *testing.T) {
	_, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		if f.Type == ipc.TypeRPC {
			var env rpcEnvelope
			if err := json.Unmarshal(f.Payload, &env); err != nil {
				return
			}
			body, _ := json.Marshal(map[string]any{
				"id":     env.ID,
				"result": map[string]any{"pong": true},
			})
			s.write(ipc.Frame{Type: ipc.TypeRPC, Payload: body})
		}
	})
	cc := NewControlClientForTest(ipc.NewClient(conn))
	var out struct {
		Pong bool `json:"pong"`
	}
	if err := cc.CallRPC("ping", nil, &out); err != nil || !out.Pong {
		t.Fatalf("CallRPC = (%+v, %v)", out, err)
	}
	cc.Close()
	cc.Close()
	waitDone(t, cc)
}
