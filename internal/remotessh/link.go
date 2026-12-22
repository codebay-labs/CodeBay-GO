package remotessh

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

type hostLink struct {
	host    string
	mcp     *channelmcp.Router
	cleanup func()

	connMu  sync.Mutex
	call    *ipc.Client
	events  *ipc.Client
	onEvent func(host string, kind string, raw json.RawMessage)
	onDead  func(host string, link *hostLink)

	callMu sync.Mutex
	next   atomic.Int64
	dead   atomic.Bool
	closed atomic.Bool
	once   sync.Once
}

func openHostLink(
	ctx context.Context,
	host string,
	router *channelmcp.Router,
	dial func() (*ipc.Client, error),
	cleanup func(),
	onEvent func(host, kind string, raw json.RawMessage),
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
		l.onEvent(l.host, ev.Type, ev.Payload)
	}
}

func (l *hostLink) callRPC(method string, params any, out any) error {
	id := fmt.Sprintf("drem-%d", l.next.Add(1))
	body, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	l.callMu.Lock()
	l.connMu.Lock()
	conn := l.call
	l.connMu.Unlock()
	if conn == nil {
		l.callMu.Unlock()
		return errors.New("remote daemon link is closed")
	}
	frames, err := conn.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: body}, func(typ ipc.Type) bool {
		return typ == ipc.TypeRPC || typ == ipc.TypeError
	})
	l.callMu.Unlock()
	if err != nil {
		return err
	}
	if len(frames) == 0 {
		return errors.New("remote daemon answered nothing")
	}
	last := frames[len(frames)-1]
	if last.Type == ipc.TypeError {
		return errors.New(string(last.Payload))
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(last.Payload, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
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
