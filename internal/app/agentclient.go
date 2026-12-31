package app

import (
	"context"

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

// callRPCWithIdempotencyKey sends one mutating request carrying an explicit
// idempotency key so a retry replays the daemon's recorded reply instead of
// writing the same row twice.
func (c *agentClient) callRPCWithIdempotencyKey(method string, params any, key string, out any) error {
	return c.CallRPCWithIdempotencyKey(context.Background(), method, params, key, out)
}

// callRPCIdem sends one non-idempotent mutating request with a fresh
// idempotency key.
func (c *agentClient) callRPCIdem(method string, params any, out any) error {
	return c.CallRPCWithIdempotencyKey(context.Background(), method, params, client.NewIdempotencyKey(), out)
}

// setOnResync runs fn when the control stream could not replay events
// incrementally (daemon restart or buffer overflow), so the window can refetch
// its snapshot instead of trusting a stale cache.
func (c *agentClient) setOnResync(fn func(instanceChanged bool)) {
	if c == nil || c.ControlClient == nil || fn == nil {
		return
	}
	c.ControlClient.SetOnResync(func(info client.ResyncInfo) { fn(info.Reason == "instance_changed") })
}
