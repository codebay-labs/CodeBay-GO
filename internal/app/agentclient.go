package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// agentClient is the window's control-plane link to the daemon's ACP sessions.
// It uses its own socket, apart from the per-session terminal attachments: a
// call must not have to share a stream with a PTY, and the event subscription
// has to survive every call.
type agentClient struct {
	call   *ipc.Client
	events *ipc.Client

	callMu sync.Mutex
	next   atomic.Int64
	closed chan struct{}
	once   sync.Once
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
	client := &agentClient{call: call, events: events, closed: make(chan struct{})}
	// An empty kind list asks for every event, which is what a window that
	// may show any agent tab needs.
	subscribe := `{"id":"agent-events","method":"events.subscribe","params":{"kinds":[]}}`
	if err := events.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(subscribe)}); err != nil {
		client.Close()
		return nil, err
	}
	go client.readEvents(onEvent)
	return client, nil
}

func (c *agentClient) readEvents(onEvent func(protocol.Event)) {
	for {
		frame, err := c.events.Read()
		if err != nil {
			return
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
		onEvent(event)
	}
}

// call sends one request and decodes its answer into out.
func (c *agentClient) callRPC(method string, params any, out any) error {
	id := fmt.Sprintf("agent-%d", c.next.Add(1))
	body, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	c.callMu.Lock()
	frames, err := c.call.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: body}, func(typ ipc.Type) bool {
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
		c.call.Close()
		c.events.Close()
	})
}
