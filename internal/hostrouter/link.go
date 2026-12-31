package hostrouter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// hostLink is one pair of IPC connections (call + event subscription) to the
// remote daemon on host. Every callback it owns captures the attempt that
// created it so late events are dropped once the attempt is replaced.
type hostLink struct {
	host    string
	attempt uint64
	mcp     *channelmcp.Router
	cleanup func()

	connMu  sync.Mutex
	call    *ipc.Client
	events  *ipc.Client
	onEvent func(host string, attempt uint64, kind string, raw json.RawMessage)
	onDead  func(host string, link *hostLink)

	callMu   sync.Mutex
	next     atomic.Int64
	dead     atomic.Bool
	closed   atomic.Bool
	retiring atomic.Bool
	once     sync.Once
}

func openHostLink(
	ctx context.Context,
	host string,
	attempt uint64,
	router *channelmcp.Router,
	dial func() (*ipc.Client, error),
	cleanup func(),
	onEvent func(host string, attempt uint64, kind string, raw json.RawMessage),
	onDead func(host string, link *hostLink),
) (*hostLink, error) {
	call, err := dial()
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	events, err := dial()
	if err != nil {
		call.Close()
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	early, err := subscribeRemote(ctx, events)
	if err != nil {
		call.Close()
		events.Close()
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	l := &hostLink{
		host:    host,
		attempt: attempt,
		mcp:     router,
		cleanup: cleanup,
		call:    call,
		events:  events,
		onEvent: onEvent,
		onDead:  onDead,
	}
	go l.eventLoop(early)
	return l, nil
}

// The daemon registers a subscriber before sending its reply. Preserve
// intervening pushes and only accept the matching success response.
func subscribeRemote(ctx context.Context, c *ipc.Client) ([]protocol.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, c.Close)
	defer stop()
	const request = `{"id":"daemon-remote-events","method":"events.subscribe","params":{"kinds":[]}}`
	if err := c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(request)}); err != nil {
		return nil, err
	}
	var early []protocol.Event
	for {
		f, err := c.Read()
		if err != nil {
			return nil, err
		}
		if f.Type != ipc.TypeRPC {
			return nil, fmt.Errorf("events.subscribe: unexpected frame %d: %s", f.Type, f.Payload)
		}
		var reply struct {
			protocol.Event
			ID     string          `json:"id"`
			Error  *protocol.Error `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(f.Payload, &reply); err != nil {
			return nil, err
		}
		if reply.Type != "" {
			early = append(early, reply.Event)
			continue
		}
		if reply.Error != nil {
			return nil, reply.Error
		}
		if reply.ID != "daemon-remote-events" || len(reply.Result) == 0 {
			return nil, errors.New("invalid events.subscribe acknowledgement")
		}
		return early, ctx.Err()
	}
}

func (l *hostLink) eventLoop(early []protocol.Event) {
	for _, ev := range early {
		l.dispatch(ev)
	}
	early = nil
	for {
		l.connMu.Lock()
		evConn := l.events
		l.connMu.Unlock()
		if evConn == nil {
			break
		}
		frame, err := evConn.Read()
		if err != nil {
			break
		}
		var ev protocol.Event
		if frame.Type == ipc.TypeRPC && json.Unmarshal(frame.Payload, &ev) == nil && ev.Type != "" {
			l.dispatch(ev)
		}
	}
	l.dead.Store(true)
	if !l.closed.Load() && l.onDead != nil {
		l.onDead(l.host, l)
	}
}

func (l *hostLink) dispatch(ev protocol.Event) {
	if ev.Type == channelmcp.Event {
		l.mcp.Dispatch(ev.Payload, l.callRPC)
	} else if l.onEvent != nil {
		l.onEvent(l.host, l.attempt, ev.Type, ev.Payload)
	}
}

func (l *hostLink) callRPC(method string, params any, out any) error {
	raw, err := l.callRaw(method, mustRawJSON(params))
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 && string(raw) != "null" {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func mustRawJSON(params any) json.RawMessage {
	if params == nil {
		return nil
	}
	if raw, ok := params.(json.RawMessage); ok {
		return raw
	}
	body, err := json.Marshal(params)
	if err != nil {
		return nil
	}
	return body
}

// callRaw sends one RPC over the call connection and returns the raw result.
// Remote protocol errors are returned unchanged so callers can preserve their
// code, message and data (including full *protocol.Error values).
func (l *hostLink) callRaw(method string, params json.RawMessage) (json.RawMessage, error) {
	return l.callRawWithKey(method, params, "")
}

func (l *hostLink) callRawWithKey(method string, params json.RawMessage, key string) (json.RawMessage, error) {
	return l.callRawRetiring(method, params, key, false)
}
func (l *hostLink) callRawRetiring(method string, params json.RawMessage, key string, retirement bool) (json.RawMessage, error) {
	return l.callRawContext(context.Background(), method, params, key, retirement)
}
func (l *hostLink) callRawContext(ctx context.Context, method string, params json.RawMessage, key string, retirement bool) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.callMu.Lock()
	defer l.callMu.Unlock()
	// A canceled request which waited behind another RPC must never reach SSH.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.connMu.Lock()
	conn := l.call
	l.connMu.Unlock()
	if conn == nil || l.closed.Load() || (l.retiring.Load() && !retirement) {
		return nil, errors.New("remote daemon link is closed")
	}
	id := fmt.Sprintf("drem-%d", l.next.Add(1))
	req := struct {
		ID             string          `json:"id"`
		Method         string          `json:"method"`
		Params         json.RawMessage `json:"params,omitempty"`
		IdempotencyKey string          `json:"idempotency_key,omitempty"`
		TimeoutMS      int64           `json:"timeout_ms,omitempty"`
	}{ID: id, Method: method, Params: params, IdempotencyKey: key}
	if deadline, ok := ctx.Deadline(); ok {
		req.TimeoutMS = time.Until(deadline).Milliseconds()
		if req.TimeoutMS < 1 {
			return nil, context.DeadlineExceeded
		}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	frames, err := conn.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: body}, func(typ ipc.Type) bool {
		return typ == ipc.TypeRPC || typ == ipc.TypeError
	})
	if err != nil {
		return nil, err
	}
	if len(frames) == 0 {
		return nil, errors.New("remote daemon answered nothing")
	}
	last := frames[len(frames)-1]
	if last.Type == ipc.TypeError {
		return nil, fmt.Errorf("remote daemon: %s", string(last.Payload))
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(last.Payload, &resp); err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	return resp.Result, nil
}

func (l *hostLink) alive() bool {
	if l == nil || l.closed.Load() || l.dead.Load() {
		return false
	}
	done := make(chan error, 1)
	go func() {
		var out any
		done <- l.callRPC(protocol.MethodPing, nil, &out)
	}()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(3 * time.Second):
		return false
	}
}

func (l *hostLink) Close() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.closed.Store(true)
		l.dead.Store(true)
		l.connMu.Lock()
		call, events := l.call, l.events
		l.call, l.events = nil, nil
		l.connMu.Unlock()
		if call != nil {
			call.Close()
		}
		if events != nil {
			events.Close()
		}
		if l.cleanup != nil {
			l.cleanup()
		}
	})
}
