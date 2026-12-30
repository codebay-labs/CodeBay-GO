package app

import (
	"github.com/codebay-labs/codebay-go/internal/client"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// agentClient is the window's control-plane link to the daemon's ACP sessions.
// It is a thin adapter over internal/client: the control-plane RPCs, MCP event
// routing, reconnect policy, and event recovery cursor all live in the SDK.
type agentClient struct {
	*client.ControlClient
}

// dialAgentClient opens both sockets and starts following the agent events.
func dialAgentClient(socket string, onEvent func(protocol.Event)) (*agentClient, error) {
	c, err := client.DialControl(socket, onEvent)
	if err != nil {
		return nil, err
	}
	return &agentClient{ControlClient: c}, nil
}

// dialAgentClientWith is transport-agnostic: the local client dials the unix
// socket, a remote one dials the WebSocket at the end of an SSH tunnel.
func dialAgentClientWith(dial func() (*ipc.Client, error), onEvent func(protocol.Event)) (*agentClient, error) {
	c, err := client.DialControlWith(dial, onEvent)
	if err != nil {
		return nil, err
	}
	return &agentClient{ControlClient: c}, nil
}

// newAgentClientForTest wraps an already-open IPC client without a reconnect
// loop. It is used by tests that only exercise control-plane RPCs.
func newAgentClientForTest(call *ipc.Client) *agentClient {
	return &agentClient{ControlClient: client.NewControlClientForTest(call)}
}

// callRPC sends one request and decodes its answer into out.
func (c *agentClient) callRPC(method string, params any, out any) error {
	return c.CallRPC(method, params, out)
}
