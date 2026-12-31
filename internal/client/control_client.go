package client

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

// ResyncInfo tells a caller why a reconnect could not replay incremental
// events and what cursor it should restart from.
type ResyncInfo struct {
	InstanceID string
	HeadSeq    uint64
	Reason     string
}

type controlConfig struct {
	kinds      []string
	backoffMin time.Duration
	backoffMax time.Duration
}

// Option configures a ControlClient.
type Option func(*controlConfig)

// WithKinds narrows the event subscription; the default is every kind.
func WithKinds(kinds ...string) Option {
	return func(c *controlConfig) {
		c.kinds = append([]string{}, kinds...)
	}
}

// WithBackoff overrides the reconnect backoff (default 1s growing to 8s).
func WithBackoff(min, max time.Duration) Option {
	return func(c *controlConfig) {
		if min > 0 {
			c.backoffMin = min
		}
		if max >= min && max > 0 {
			c.backoffMax = max
		}
	}
}

// ControlClient is the control-plane link to the daemon's ACP sessions. It uses
// its own sockets apart from the per-session terminal attachments, and its
// event subscription automatically reconnects and recovers with a cursor when
// the daemon restarts or an SSH tunnel drops.
type ControlClient struct {
	// MCP routes channel MCP ticket events to the handlers bound for each agent
	// session. It is safe to bind handlers before the first event arrives.
	MCP channelmcp.Router

	dial func() (*ipc.Client, error)

	connMu   sync.Mutex
	call     *ipc.Client
	events   *ipc.Client
	onEvent  func(protocol.Event)
	onState  func(connected bool)
	onResync func(ResyncInfo)

	kinds      []string
	backoffMin time.Duration
	backoffMax time.Duration

	// Recovery cursor. Guarded by connMu.
	lastInstanceID string
	lastSeq        uint64
	haveInstance   bool

	callMu       sync.Mutex
	next         atomic.Int64
	disconnected atomic.Bool
	wakeReconn   chan struct{}
	closed       chan struct{}
	loopDone     chan struct{}
	once         sync.Once
}

// DialControl opens both sockets on socket and starts following daemon events.
func DialControl(socket string, onEvent func(protocol.Event), opts ...Option) (*ControlClient, error) {
	return DialControlWith(func() (*ipc.Client, error) { return ipc.Dial(socket) }, onEvent, opts...)
}

// DialControlWith is transport-agnostic: the local client dials the unix
// socket, a remote one dials the WebSocket at the end of an SSH tunnel.
func DialControlWith(dial func() (*ipc.Client, error), onEvent func(protocol.Event), opts ...Option) (*ControlClient, error) {
	call, err := dial()
	if err != nil {
		return nil, err
	}
	events, err := dial()
	if err != nil {
		call.Close()
		return nil, err
	}
	cfg := controlConfig{kinds: []string{}, backoffMin: time.Second, backoffMax: 8 * time.Second}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.kinds == nil {
		cfg.kinds = []string{}
	}
	if cfg.backoffMin <= 0 {
		cfg.backoffMin = time.Second
	}
	if cfg.backoffMax < cfg.backoffMin {
		cfg.backoffMax = cfg.backoffMin
	}
	c := &ControlClient{
		dial:       dial,
		call:       call,
		events:     events,
		onEvent:    onEvent,
		kinds:      cfg.kinds,
		backoffMin: cfg.backoffMin,
		backoffMax: cfg.backoffMax,
		wakeReconn: make(chan struct{}, 1),
		closed:     make(chan struct{}),
		loopDone:   make(chan struct{}),
	}
	if err := c.subscribeEvents(events); err != nil {
		c.Close()
		return nil, err
	}
	go c.eventLoop()
	return c, nil
}

// NewControlClientForTest builds a control client that only issues calls over
// an existing IPC client. It starts no event loop; callers that need event
// recovery should use DialControlWith.
func NewControlClientForTest(call *ipc.Client) *ControlClient {
	c := &ControlClient{
		call:       call,
		kinds:      []string{},
		backoffMin: time.Second,
		backoffMax: 8 * time.Second,
		wakeReconn: make(chan struct{}, 1),
		closed:     make(chan struct{}),
		loopDone:   make(chan struct{}),
	}
	close(c.loopDone)
	return c
}

// subscribeEvents sends events.subscribe. The first subscription is live-only;
// a reconnect carries the last instance id and sequence so the daemon can replay
// what was missed or tell us a resync is required.
func (c *ControlClient) subscribeEvents(events *ipc.Client) error {
	c.connMu.Lock()
	kinds := append([]string{}, c.kinds...)
	instance := c.lastInstanceID
	since := c.lastSeq
	haveInstance := c.haveInstance
	c.connMu.Unlock()
	if kinds == nil {
		kinds = []string{}
	}
	params := map[string]any{"kinds": kinds}
	if haveInstance && instance != "" {
		params["instance_id"] = instance
		params["since_seq"] = since
	}
	body, err := json.Marshal(struct {
		ID     string         `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}{ID: "agent-events", Method: "events.subscribe", Params: params})
	if err != nil {
		return err
	}
	return events.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: body})
}

// SetOnState registers a callback fired when the control-plane link drops or
// reconnects.
func (c *ControlClient) SetOnState(fn func(connected bool)) {
	c.connMu.Lock()
	c.onState = fn
	c.connMu.Unlock()
}

// SetOnResync registers a callback fired when incremental recovery cannot be
// honoured and the caller must refetch state.
func (c *ControlClient) SetOnResync(fn func(ResyncInfo)) {
	c.connMu.Lock()
	c.onResync = fn
	c.connMu.Unlock()
}

// Connected reports whether the daemon link is currently live.
func (c *ControlClient) Connected() bool {
	return !c.disconnected.Load()
}

// ReconnectNow wakes the reconnect loop immediately instead of waiting for the
// next backoff tick.
func (c *ControlClient) ReconnectNow() {
	select {
	case c.wakeReconn <- struct{}{}:
	default:
	}
}

// DropEventStream closes the event subscription socket, as a dropped tunnel or
// restarted daemon would. The reconnect loop re-subscribes with the saved
// cursor. It is intended for tests and diagnostics.
func (c *ControlClient) DropEventStream() {
	c.connMu.Lock()
	conn := c.events
	c.connMu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

func (c *ControlClient) notifyState(connected bool) {
	c.connMu.Lock()
	fn := c.onState
	c.connMu.Unlock()
	if fn != nil {
		fn(connected)
	}
}

func (c *ControlClient) eventLoop() {
	defer close(c.loopDone)
	backoff := c.backoffMin
	for {
		c.connMu.Lock()
		evConn := c.events
		c.connMu.Unlock()

		if evConn != nil {
			for {
				frame, err := evConn.Read()
				if err != nil {
					break
				}
				if frame.Type != ipc.TypeRPC || len(frame.Payload) == 0 {
					continue
				}
				c.handleEventFrame(frame.Payload)
			}
		}

		select {
		case <-c.closed:
			return
		default:
		}

		if c.disconnected.CompareAndSwap(false, true) {
			c.notifyState(false)
		}

		// Wait with exponential backoff or an explicit wake-up.
		timer := time.NewTimer(backoff)
		select {
		case <-c.closed:
			timer.Stop()
			return
		case <-c.wakeReconn:
			timer.Stop()
		case <-timer.C:
		}

		if c.tryReconnect() {
			backoff = c.backoffMin
			c.disconnected.Store(false)
			c.notifyState(true)
		} else if backoff < c.backoffMax {
			backoff *= 2
			if backoff > c.backoffMax {
				backoff = c.backoffMax
			}
		}
	}
}

// handleEventFrame distinguishes the subscribe response from live events. The
// subscription answer is a JSON-RPC envelope with an id and no event type;
// legacy test/daemon answers like {} or {"ok":true} are accepted silently.
func (c *ControlClient) handleEventFrame(payload []byte) {
	var probe struct {
		Type   string          `json:"type"`
		Event  string          `json:"event"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(payload, &probe) != nil {
		return
	}
	if probe.Type != "" || probe.Event != "" {
		c.dispatchEvent(payload)
		return
	}
	c.handleSubscribeResponse(probe.Result)
}

func (c *ControlClient) handleSubscribeResponse(result json.RawMessage) {
	if len(result) == 0 || string(result) == "null" {
		return
	}
	var res struct {
		InstanceID     string            `json:"instance_id"`
		HeadSeq        uint64            `json:"head_seq"`
		ResyncRequired bool              `json:"resync_required"`
		ResyncReason   string            `json:"resync_reason"`
		Events         []json.RawMessage `json:"events"`
	}
	if json.Unmarshal(result, &res) != nil {
		return
	}
	// Responses without the recovery handshake are legacy or test stubs.
	if res.InstanceID == "" && res.HeadSeq == 0 && !res.ResyncRequired {
		return
	}
	if res.ResyncRequired {
		c.connMu.Lock()
		c.lastInstanceID = res.InstanceID
		c.haveInstance = res.InstanceID != ""
		c.lastSeq = res.HeadSeq
		cb := c.onResync
		c.connMu.Unlock()
		if cb != nil {
			cb(ResyncInfo{InstanceID: res.InstanceID, HeadSeq: res.HeadSeq, Reason: res.ResyncReason})
		}
		return
	}
	for _, raw := range res.Events {
		c.dispatchEvent(raw)
	}
	c.connMu.Lock()
	if res.InstanceID != "" {
		c.lastInstanceID = res.InstanceID
		c.haveInstance = true
	}
	if res.HeadSeq > c.lastSeq {
		c.lastSeq = res.HeadSeq
	}
	c.connMu.Unlock()
}

func (c *ControlClient) dispatchEvent(raw []byte) {
	var event protocol.Event
	if json.Unmarshal(raw, &event) != nil || event.Type == "" {
		return
	}
	c.connMu.Lock()
	if event.Seq > c.lastSeq {
		c.lastSeq = event.Seq
		if event.InstanceID != "" {
			c.lastInstanceID = event.InstanceID
			c.haveInstance = true
		}
	}
	cb := c.onEvent
	c.connMu.Unlock()

	if event.Type == channelmcp.Event {
		c.MCP.Dispatch(event.Payload, c.CallRPC)
		return
	}
	if cb != nil {
		cb(event)
	}
}

func (c *ControlClient) tryReconnect() bool {
	if c.dial == nil {
		return false
	}
	select {
	case <-c.closed:
		return false
	default:
	}
	newCall, err := c.dial()
	if err != nil {
		return false
	}
	newEvents, err := c.dial()
	if err != nil {
		newCall.Close()
		return false
	}
	if err := c.subscribeEvents(newEvents); err != nil {
		newCall.Close()
		newEvents.Close()
		return false
	}
	c.connMu.Lock()
	select {
	case <-c.closed:
		c.connMu.Unlock()
		newCall.Close()
		newEvents.Close()
		return false
	default:
	}
	oldCall, oldEvents := c.call, c.events
	c.call, c.events = newCall, newEvents
	c.connMu.Unlock()
	if oldCall != nil {
		oldCall.Close()
	}
	if oldEvents != nil {
		oldEvents.Close()
	}
	return true
}

// CallRPC sends one request and decodes its answer into out.
func (c *ControlClient) CallRPC(method string, params any, out any) error {
	return c.callRPC(context.Background(), method, params, NewIdempotencyKey(), out)
}

// CallRPCContext is CallRPC with cancellation. Cancelling closes the call
// socket (a late reply must not be matched to the next request); the control
// loop reconnects on its own.
func (c *ControlClient) CallRPCContext(ctx context.Context, method string, params any, out any) error {
	return c.callRPC(ctx, method, params, NewIdempotencyKey(), out)
}

// CallRPCWithIdempotencyKey is CallRPC with an explicit idempotency key.
func (c *ControlClient) CallRPCWithIdempotencyKey(ctx context.Context, method string, params any, key string, out any) error {
	if key == "" {
		key = NewIdempotencyKey()
	}
	return c.callRPC(ctx, method, params, key, out)
}

func (c *ControlClient) callRPC(ctx context.Context, method string, params any, idemKey string, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	id := fmt.Sprintf("agent-%d", c.next.Add(1))
	envelope := struct {
		ID             string `json:"id"`
		Method         string `json:"method"`
		Params         any    `json:"params"`
		IdempotencyKey string `json:"idempotency_key,omitempty"`
		TimeoutMS      int64  `json:"timeout_ms,omitempty"`
	}{ID: id, Method: method, Params: params, IdempotencyKey: idemKey, TimeoutMS: remainingRPCMS(ctx)}
	body, err := json.Marshal(envelope)
	if err != nil {
		return err
	}

	var started atomic.Bool
	call := func() ([]ipc.Frame, error) {
		c.callMu.Lock()
		defer c.callMu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		started.Store(true)
		defer started.Store(false)
		c.connMu.Lock()
		conn := c.call
		c.connMu.Unlock()
		if conn == nil {
			return nil, errors.New("agent control plane is disconnected")
		}
		return conn.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: body}, func(typ ipc.Type) bool {
			return typ == ipc.TypeRPC || typ == ipc.TypeError
		})
	}

	var frames []ipc.Frame
	if ctx.Done() == nil {
		frames, err = call()
	} else {
		done := make(chan struct{})
		go func() {
			frames, err = call()
			close(done)
		}()
		select {
		case <-done:
		case <-ctx.Done():
			// A queued/canceled RPC doesn't own the in-flight control socket.
			if !started.Load() {
				return ctx.Err()
			}
			c.connMu.Lock()
			conn := c.call
			c.connMu.Unlock()
			if conn != nil {
				conn.Close()
			}
			// Closing the call socket unblocks the in-flight Call but leaves
			// the link unusable; recycle both sockets so the next request gets
			// a fresh connection.
			c.DropEventStream()
			c.ReconnectNow()
			<-done
			return ctx.Err()
		}
	}
	if err != nil {
		return err
	}
	if len(frames) == 0 {
		return errors.New("the daemon answered nothing")
	}
	last := frames[len(frames)-1]
	if last.Type == ipc.TypeError {
		return errors.New(string(last.Payload))
	}
	var response struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(last.Payload, &response); err != nil {
		return err
	}
	if response.Error != nil {
		return response.Error
	}
	if out != nil && len(response.Result) > 0 {
		return json.Unmarshal(response.Result, out)
	}
	return nil
}

// Close ends both sockets. The sessions stay in the daemon, as detached
// terminals do. It is idempotent and returns without waiting for callbacks; the
// read loop exits as soon as its socket closes.
func (c *ControlClient) Close() {
	c.once.Do(func() {
		close(c.closed)
		c.connMu.Lock()
		call, events := c.call, c.events
		c.call, c.events = nil, nil
		c.connMu.Unlock()
		if call != nil {
			call.Close()
		}
		if events != nil {
			events.Close()
		}
	})
}
