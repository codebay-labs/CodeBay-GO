package app

import (
	"context"
	"net"

	"github.com/codebay-labs/codebay-go/internal/client"
)

// The app's terminal transport talks to the daemon through the shared client
// SDK. These aliases and wrappers keep the existing app call sites unchanged
// while the protocol, handshake, and attachment flow live in internal/client.

type daemonSession = client.Session
type daemonEvents = client.Events
type daemonAttachment = client.Attachment
type daemonSpawnRequest = client.SpawnRequest
type daemonAttachRequest = client.AttachRequest
type daemonSnapshotPayload = client.SnapshotPayload
type daemonTitlePayload = client.TitlePayload
type daemonExitPayload = client.ExitInfo
type daemonAck = client.Ack

// OUTPUT puts its stream epoch and offset before the bytes.
const daemonOutputHeader = client.OutputHeader

// A writer without a positive grid is refused, and a 1x1 PTY would wrap every
// line, so an attachment starts at a usable default until Resize speaks.
const (
	daemonDefaultCols = client.DefaultCols
	daemonDefaultRows = client.DefaultRows
)

// daemonClient is one session socket to the daemon.
type daemonClient struct {
	*client.SessionClient
}

// dialDaemon opens the daemon's socket and completes HELLO/WELCOME.
func dialDaemon(ctx context.Context, socketPath string) (*daemonClient, error) {
	c, err := client.DialSession(ctx, socketPath)
	if err != nil {
		return nil, err
	}
	return &daemonClient{SessionClient: c}, nil
}

// newDaemonClient owns conn and performs the handshake over it; tests hand it a
// net.Pipe instead of a socket.
func newDaemonClient(ctx context.Context, conn net.Conn) (*daemonClient, error) {
	c, err := client.NewSessionClient(ctx, conn)
	if err != nil {
		return nil, err
	}
	return &daemonClient{SessionClient: c}, nil
}

// newDaemonClientWithToken is newDaemonClient for a loopback listener, whose
// HELLO must carry the token file's value.
func newDaemonClientWithToken(ctx context.Context, conn net.Conn, token string) (*daemonClient, error) {
	c, err := client.NewSessionClientWithToken(ctx, conn, token)
	if err != nil {
		return nil, err
	}
	return &daemonClient{SessionClient: c}, nil
}

// rpc sends one control-plane request and decodes its result into out.
func (c *daemonClient) rpc(ctx context.Context, method string, params any, out any) error {
	return c.RPC(ctx, method, params, out)
}
