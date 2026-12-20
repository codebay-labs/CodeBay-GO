package remotessh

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

type hostLink struct {
	host    string
	mcp     channelmcp.Router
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
	host string,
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
	subscribe := `{"id":"daemon-remote-events","method":"events.subscribe","params":{"kinds":[]}}`
	// Wait for the subscribe ack so early events emitted by the first RPC on
	// the call socket cannot race ahead of server-side registration.
	if _, err := events.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(subscribe)}, func(typ ipc.Type) bool {
		return typ == ipc.TypeRPC || typ == ipc.TypeError
	}); err != nil {
		call.Close()
		events.Close()
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	l := &hostLink{
		host:    host,
		cleanup: cleanup,
		call:    call,
		events:  events,
		onEvent: onEvent,
		onDead:  onDead,
	}
	go l.eventLoop()
	return l, nil
}

func (l *hostLink) eventLoop() {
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
		if frame.Type != ipc.TypeRPC || len(frame.Payload) == 0 {
			continue
		}
		var ev protocol.Event
		if json.Unmarshal(frame.Payload, &ev) != nil || ev.Type == "" {
			continue
		}
		if ev.Type == channelmcp.Event {
			l.mcp.Dispatch(ev.Payload, l.callRPC)
			continue
		}
		if l.onEvent != nil {
			l.onEvent(l.host, ev.Type, ev.Payload)
		}
	}
	l.dead.Store(true)
	if !l.closed.Load() && l.onDead != nil {
		l.onDead(l.host, l)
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
