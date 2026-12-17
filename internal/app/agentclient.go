package app

import (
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

// agentClient is the window's control-plane link to the daemon's ACP sessions.
// It uses its own socket, apart from the per-session terminal attachments: a
// call must not have to share a stream with a PTY, and the event subscription
// automatically reconnects if the daemon restarts or an SSH tunnel drops.
type agentClient struct {
	mcp  channelmcp.Router
	dial func() (*ipc.Client, error)

	connMu  sync.Mutex
	call    *ipc.Client
	events  *ipc.Client
	onEvent func(protocol.Event)
	onState func(connected bool)

	callMu       sync.Mutex
	next         atomic.Int64
	disconnected atomic.Bool
	wakeReconn   chan struct{}
	closed       chan struct{}
	once         sync.Once
}

// dialAgentClient opens both sockets and starts following the agent events.
func dialAgentClient(socket string, onEvent func(protocol.Event)) (*agentClient, error) {
	return dialAgentClientWith(func() (*ipc.Client, error) { return ipc.Dial(socket) }, onEvent)
}

// dialAgentClientWith is transport-agnostic: the local client dials the unix
// socket, a remote one dials the WebSocket at the end of an SSH tunnel.
func dialAgentClientWith(dial func() (*ipc.Client, error), onEvent func(protocol.Event)) (*agentClient, error) {
	call, err := dial()
	if err != nil {
		return nil, err
	}
	events, err := dial()
	if err != nil {
		call.Close()
		return nil, err
	}
	client := &agentClient{
		dial:       dial,
		call:       call,
		events:     events,
		onEvent:    onEvent,
		wakeReconn: make(chan struct{}, 1),
		closed:     make(chan struct{}),
	}
	if err := subscribeEvents(events); err != nil {
		client.Close()
		return nil, err
	}
	go client.eventLoop()
	return client, nil
}

func subscribeEvents(events *ipc.Client) error {
	// An empty kind list asks for every event, which is what a window that
	// may show any agent tab needs.
	subscribe := `{"id":"agent-events","method":"events.subscribe","params":{"kinds":[]}}`
	return events.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(subscribe)})
}

// SetOnState registers a callback fired when the control-plane link drops or
// reconnects.
func (c *agentClient) SetOnState(fn func(connected bool)) {
	c.connMu.Lock()
	c.onState = fn
	c.connMu.Unlock()
}

// Connected reports whether the daemon link is currently live.
func (c *agentClient) Connected() bool {
	return !c.disconnected.Load()
}

// ReconnectNow wakes the reconnect loop immediately instead of waiting for the
// next backoff tick.
func (c *agentClient) ReconnectNow() {
	select {
	case c.wakeReconn <- struct{}{}:
	default:
	}
}

func (c *agentClient) notifyState(connected bool) {
	c.connMu.Lock()
	fn := c.onState
	c.connMu.Unlock()
	if fn != nil {
		fn(connected)
	}
}

func (c *agentClient) eventLoop() {
	backoff := time.Second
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
				var event protocol.Event
				if json.Unmarshal(frame.Payload, &event) != nil || event.Type == "" {
					// The subscribe answer carries an id and no type; it is the one
					// frame on this socket that is not an event.
					continue
				}
				if event.Type == channelmcp.Event {
					c.mcp.Dispatch(event.Payload, c.callRPC)
					continue
				}
				if c.onEvent != nil {
					c.onEvent(event)
				}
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

		// Wait with exponential backoff (capped at 8s) or an explicit wake-up.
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
			backoff = time.Second
			c.disconnected.Store(false)
			c.notifyState(true)
		} else if backoff < 8*time.Second {
			backoff *= 2
		}
	}
}

func (c *agentClient) tryReconnect() bool {
	if c.dial == nil {
		return false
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
	if err := subscribeEvents(newEvents); err != nil {
		newCall.Close()
		newEvents.Close()
		return false
	}
	c.connMu.Lock()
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

// callRPC sends one request and decodes its answer into out.
func (c *agentClient) callRPC(method string, params any, out any) error {
	id := fmt.Sprintf("agent-%d", c.next.Add(1))
	body, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	c.callMu.Lock()
	c.connMu.Lock()
	conn := c.call
	c.connMu.Unlock()
	if conn == nil {
		c.callMu.Unlock()
		return errors.New("agent control plane is disconnected")
	}
	frames, err := conn.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: body}, func(typ ipc.Type) bool {
		return typ == ipc.TypeRPC || typ == ipc.TypeError
	})
	c.callMu.Unlock()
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
// terminals do.
func (c *agentClient) Close() {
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
