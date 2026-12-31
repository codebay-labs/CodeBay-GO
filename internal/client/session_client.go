// Package client is the daemon's Go client SDK. It owns the wire protocol for
// terminal sessions and the control plane, and it never imports UI code.
package client

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Sentinel errors shared by the client. Their text is neutral English so any
// caller can map them to its own localized copy.
var (
	ErrClosed          = errors.New("the daemon connection is closed")
	ErrProtocolVersion = errors.New("the daemon speaks another protocol version")
)

// NewIdempotencyKey returns a fresh key for a mutating RPC. Callers that send
// the same write again should reuse the key so the daemon can replay the reply.
func NewIdempotencyKey() string {
	return rand.Text()
}

// Session is one row of a LIST reply.
type Session struct {
	ID             string `json:"id"`
	Pid            int    `json:"pid"`
	Title          string `json:"title"`
	Agent          string `json:"agent"`
	Cwd            string `json:"cwd"`
	Activity       string `json:"activity"`
	NeedsAttention bool   `json:"needs_attention"`
	RunningSeconds int    `json:"running_seconds"`
}

// ExitInfo is the exit frame one attachment delivers.
type ExitInfo struct {
	ID     string `json:"id"`
	Code   int32  `json:"code"`
	Signal int    `json:"signal"`
	Reason string `json:"reason"`
	Raw    []byte `json:"-"`
}

// Events are the callbacks one attachment delivers, in wire order. They run on
// the client's read goroutine: hand slow work to the UI thread instead of
// blocking, and never call Detach from inside one.
type Events struct {
	Output func([]byte)
	Title  func(string)
	Exit   func(int)
	// Snapshot is the screen to replay, and the size the daemon laid it out
	// at: a client that parses it at another width hard-wraps its lines.
	Snapshot func(vt []byte, cols, rows int)
	// Attention carries the raw attention frame payload, for consumers that
	// render it themselves.
	Attention func([]byte)
	// ExitInfo receives the decoded exit payload; Exit remains for callers that
	// only need the code.
	ExitInfo func(ExitInfo)
	// RawFrame receives TITLE, ATTENTION, and EXIT payloads before the typed
	// callbacks. It lets stream consumers print the daemon's raw frames.
	RawFrame func(typ ipc.Type, payload []byte)
}

// OutputHeader is the number of bytes OUTPUT puts before its stream data:
// stream epoch and byte offset.
const OutputHeader = 12

// A writer without a positive grid is refused, and a 1x1 PTY would wrap every
// line, so an attachment starts at a usable default until Resize speaks.
const (
	DefaultCols = 80
	DefaultRows = 24
)

// Attachment roles accepted by the daemon.
const (
	RoleWriter = "writer"
	RoleReader = "reader"
)

type welcomePayload struct {
	Version uint8  `json:"version"`
	Epoch   uint32 `json:"epoch"`
}

// SpawnRequest is the raw SPAWN body. Agent is optional; it is empty for a plain
// shell and lets the daemon judge attention when set.
type SpawnRequest struct {
	Argv  []string `json:"argv"`
	Env   []string `json:"env"`
	Cwd   string   `json:"cwd"`
	Rows  uint16   `json:"rows"`
	Cols  uint16   `json:"cols"`
	Agent string   `json:"agent,omitempty"`
}

// SpawnReply is the daemon's answer to SPAWN.
type SpawnReply struct {
	ID  string `json:"id"`
	Pid int    `json:"pid"`
}

// AttachRequest is the raw ATTACH body.
type AttachRequest struct {
	ID   string `json:"id"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
	Role string `json:"role"`
}

// SnapshotPayload is the SNAPSHOT body.
type SnapshotPayload struct {
	Epoch  uint32 `json:"epoch"`
	Offset int64  `json:"offset"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	Alt    bool   `json:"alt_screen"`
	VT     string `json:"vt"`
}

// TitlePayload is the TITLE body.
type TitlePayload struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Activity string `json:"activity"`
}

// Ack is one flow-control acknowledgement.
type Ack struct {
	ID    string `json:"id"`
	Bytes int    `json:"bytes"`
}

// SessionClient is one socket to the daemon. Requests are serialized because
// the wire replies carry no request id; frames that name no session belong to
// the one attachment, which is why a connection carries at most one.
type SessionClient struct {
	conn    net.Conn
	done    chan struct{}
	welcome chan welcomePayload
	helloEr chan error

	writeMu sync.Mutex

	mu       sync.Mutex
	closed   bool
	err      error
	welcomed bool
	pending  *reply
	attach   *Attachment

	callMu sync.Mutex
}

type reply struct {
	want ipc.Type
	ch   chan replyResult
}

type replyResult struct {
	frame ipc.Frame
	err   error
}

// DialSession opens the daemon's Unix socket and completes HELLO/WELCOME.
func DialSession(ctx context.Context, socketPath string) (*SessionClient, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, err
	}
	return NewSessionClient(ctx, conn)
}

// NewSessionClient owns conn and performs the handshake over it; tests hand it
// a net.Pipe instead of a socket.
func NewSessionClient(ctx context.Context, conn net.Conn) (*SessionClient, error) {
	return NewSessionClientWithToken(ctx, conn, "")
}

// NewSessionClientWithToken is NewSessionClient for a loopback listener, whose
// HELLO must carry the token file's value.
func NewSessionClientWithToken(ctx context.Context, conn net.Conn, token string) (*SessionClient, error) {
	c := &SessionClient{
		conn:    conn,
		done:    make(chan struct{}),
		welcome: make(chan welcomePayload, 1),
		helloEr: make(chan error, 1),
	}
	go c.readLoop()
	if err := c.send(ipc.HelloFrame(token)); err != nil {
		c.Close()
		return nil, err
	}
	select {
	case welcome := <-c.welcome:
		if welcome.Version != ipc.ProtocolVersion {
			c.Close()
			return nil, ErrProtocolVersion
		}
		return c, nil
	case err := <-c.helloEr:
		c.Close()
		return nil, err
	case <-ctx.Done():
		c.Close()
		return nil, ctx.Err()
	case <-c.done:
		return nil, c.readFailure()
	}
}

// Done reports when the connection has ended. It is closed exactly once.
func (c *SessionClient) Done() <-chan struct{} {
	return c.done
}

// Close ends the socket; the daemon takes that as detaching every session on it.
// A second call does nothing, and it never waits for the read loop, so a
// callback may close its own attachment.
func (c *SessionClient) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	return c.conn.Close()
}

func (c *SessionClient) readLoop() {
	for {
		frame, err := ipc.ReadFrame(c.conn)
		if err != nil {
			c.shutdown(err)
			return
		}
		switch frame.Type {
		case ipc.TypeWelcome:
			var welcome welcomePayload
			if json.Unmarshal(frame.Payload, &welcome) != nil {
				continue
			}
			c.mu.Lock()
			c.welcomed = true
			c.mu.Unlock()
			select {
			case c.welcome <- welcome:
			default:
			}
		case ipc.TypeList, ipc.TypeSpawn, ipc.TypeKill, ipc.TypeRPC:
			c.deliver(frame)
		case ipc.TypeSnapshot:
			if a := c.attachment(); a != nil {
				a.snapshot(frame)
			}
		case ipc.TypeOutput:
			if a := c.attachment(); a != nil {
				a.output(frame)
			}
		case ipc.TypeTitle:
			if a := c.attachment(); a != nil {
				a.title(frame)
			}
		case ipc.TypeAttention:
			if a := c.attachment(); a != nil {
				a.attention(frame)
			}
		case ipc.TypeExit:
			if a := c.attachment(); a != nil {
				a.exit(frame)
			}
		case ipc.TypeError:
			c.fail(errors.New(string(frame.Payload)))
		}
	}
}

func (c *SessionClient) shutdown(err error) {
	c.mu.Lock()
	if !c.closed && c.err == nil {
		c.err = err
	}
	c.closed = true
	att := c.attach
	c.mu.Unlock()
	_ = c.conn.Close()
	close(c.done)
	if att != nil {
		att.fail(err)
	}
}

func (c *SessionClient) send(frame ipc.Frame) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	closed, failure := c.closed, c.failureLocked()
	c.mu.Unlock()
	if closed {
		return failure
	}
	return ipc.WriteFrame(c.conn, frame)
}

func (c *SessionClient) failureLocked() error {
	if c.err != nil {
		return c.err
	}
	return ErrClosed
}

func (c *SessionClient) readFailure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failureLocked()
}

func (c *SessionClient) attachment() *Attachment {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attach
}

func (c *SessionClient) detach(a *Attachment) {
	c.mu.Lock()
	if c.attach == a {
		c.attach = nil
	}
	c.mu.Unlock()
}

// deliver hands a reply to the call waiting for it; a frame of another type is
// an answer to a call that already gave up.
func (c *SessionClient) deliver(frame ipc.Frame) {
	c.mu.Lock()
	reply := c.pending
	c.mu.Unlock()
	if reply == nil || reply.want != frame.Type {
		return
	}
	select {
	case reply.ch <- replyResult{frame: frame}:
	default:
	}
}

func (c *SessionClient) fail(err error) {
	c.mu.Lock()
	reply, att, welcomed := c.pending, c.attach, c.welcomed
	c.mu.Unlock()
	if !welcomed {
		select {
		case c.helloEr <- err:
		default:
		}
		return
	}
	if reply != nil {
		select {
		case reply.ch <- replyResult{err: err}:
		default:
		}
		return
	}
	if att != nil {
		att.fail(err)
	}
}

// call writes one request and waits for its typed reply. A timed-out call closes
// the connection: replies carry no request id, so the late answer would be read
// as the next call's.
func (c *SessionClient) call(ctx context.Context, frame ipc.Frame, want ipc.Type) (ipc.Frame, error) {
	c.callMu.Lock()
	defer c.callMu.Unlock()
	if err := ctx.Err(); err != nil {
		return ipc.Frame{}, err
	}
	reply := &reply{want: want, ch: make(chan replyResult, 1)}
	c.mu.Lock()
	if c.closed {
		failure := c.failureLocked()
		c.mu.Unlock()
		return ipc.Frame{}, failure
	}
	c.pending = reply
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.pending == reply {
			c.pending = nil
		}
		c.mu.Unlock()
	}()
	if err := c.send(frame); err != nil {
		return ipc.Frame{}, err
	}
	select {
	case result := <-reply.ch:
		return result.frame, result.err
	case <-ctx.Done():
		c.Close()
		return ipc.Frame{}, ctx.Err()
	case <-c.done:
		return ipc.Frame{}, c.readFailure()
	}
}

type rpcRequest struct {
	ID             string `json:"id"`
	Method         string `json:"method"`
	Params         any    `json:"params"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	TimeoutMS      int64  `json:"timeout_ms,omitempty"`
}

// RPC sends one control-plane request and decodes its result into out.
func (c *SessionClient) RPC(ctx context.Context, method string, params any, out any) error {
	return c.rpc(ctx, method, params, NewIdempotencyKey(), out)
}

// RPCWithIdempotencyKey is RPC with an explicit idempotency key. An empty key
// generates a new operation key, just like RPC.
func (c *SessionClient) RPCWithIdempotencyKey(ctx context.Context, method string, params any, key string, out any) error {
	if key == "" {
		key = NewIdempotencyKey()
	}
	return c.rpc(ctx, method, params, key, out)
}

// RPCResponse sends one control-plane request and returns the raw JSON-RPC
// response envelope, including coded error envelopes. It lets CLI commands print
// the daemon's answer verbatim without reimplementing the IPC plumbing.
func (c *SessionClient) RPCResponse(ctx context.Context, method string, params any, key string) ([]byte, error) {
	body, err := json.Marshal(rpcRequest{ID: "cli", Method: method, Params: params, IdempotencyKey: key, TimeoutMS: remainingRPCMS(ctx)})
	if err != nil {
		return nil, err
	}
	frame, err := c.call(ctx, ipc.Frame{Type: ipc.TypeRPC, Payload: body}, ipc.TypeRPC)
	if err != nil {
		return nil, err
	}
	return frame.Payload, nil
}

func (c *SessionClient) rpc(ctx context.Context, method string, params any, key string, out any) error {
	body, err := json.Marshal(rpcRequest{ID: "probe", Method: method, Params: params, IdempotencyKey: key, TimeoutMS: remainingRPCMS(ctx)})
	if err != nil {
		return err
	}
	frame, err := c.call(ctx, ipc.Frame{Type: ipc.TypeRPC, Payload: body}, ipc.TypeRPC)
	if err != nil {
		return err
	}
	return decodeRPCResult(frame.Payload, out)
}

func decodeRPCResult(payload []byte, out any) error {
	var response struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(payload, &response); err != nil {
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

// List asks for every session the daemon owns.
func (c *SessionClient) List(ctx context.Context) ([]Session, error) {
	frame, err := c.call(ctx, ipc.Frame{Type: ipc.TypeList}, ipc.TypeList)
	if err != nil {
		return nil, err
	}
	var sessions []Session
	if err := json.Unmarshal(frame.Payload, &sessions); err != nil {
		return nil, err
	}
	return sessions, nil
}

// SpawnSession sends an explicit SPAWN body and returns the daemon's reply.
func (c *SessionClient) SpawnSession(ctx context.Context, req SpawnRequest) (SpawnReply, error) {
	if len(req.Argv) == 0 {
		return SpawnReply{}, errors.New("spawn: argv is empty")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return SpawnReply{}, err
	}
	frame, err := c.call(ctx, ipc.Frame{Type: ipc.TypeSpawn, Payload: payload}, ipc.TypeSpawn)
	if err != nil {
		return SpawnReply{}, err
	}
	var answer SpawnReply
	if err := json.Unmarshal(frame.Payload, &answer); err != nil {
		return SpawnReply{}, err
	}
	if answer.ID == "" {
		return SpawnReply{}, errors.New("spawn: the daemon returned no session")
	}
	return answer, nil
}

// Spawn starts a PTY in dir and returns the daemon's session id.
func (c *SessionClient) Spawn(ctx context.Context, argv []string, dir string, env []string, cols, rows int) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("spawn: argv is empty")
	}
	cols, rows = Grid(cols, rows)
	answer, err := c.SpawnSession(ctx, SpawnRequest{
		Argv: argv, Env: env, Cwd: dir, Cols: uint16(cols), Rows: uint16(rows),
	})
	if err != nil {
		return "", err
	}
	return answer.ID, nil
}

// Kill ends one session, the whole process group with it.
func (c *SessionClient) Kill(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("a session id is required")
	}
	_, err := c.call(ctx, ipc.Frame{Type: ipc.TypeKill, Payload: []byte(id)}, ipc.TypeKill)
	return err
}

// Attach subscribes to one session as a writer. The daemon answers with a
// SNAPSHOT whose offset is where OUTPUT continues, then streams TITLE, ATTENTION,
// and EXIT.
//
// fromOffset is the last byte the caller consumed, or -1; an OUTPUT ending at or
// before it is acknowledged but not delivered again.
func (c *SessionClient) Attach(ctx context.Context, id string, fromOffset int64, on Events) (*Attachment, error) {
	return c.AttachWithSize(ctx, id, fromOffset, RoleWriter, 0, 0, on)
}

// AttachWithRole is Attach with an explicit daemon role ("writer" or "reader").
func (c *SessionClient) AttachWithRole(ctx context.Context, id string, fromOffset int64, role string, on Events) (*Attachment, error) {
	return c.AttachWithSize(ctx, id, fromOffset, role, 0, 0, on)
}

// AttachWithSize is Attach with an explicit role and grid.
func (c *SessionClient) AttachWithSize(ctx context.Context, id string, fromOffset int64, role string, cols, rows int, on Events) (*Attachment, error) {
	if id == "" {
		return nil, errors.New("a session id is required")
	}
	if role == "" {
		role = RoleWriter
	}
	cols, rows = Grid(cols, rows)
	c.callMu.Lock()
	defer c.callMu.Unlock()
	a := &Attachment{
		client: c, id: id, events: on, fromOffset: fromOffset, role: role,
		ready: make(chan error, 1), cols: cols, rows: rows,
		done: make(chan struct{}),
	}
	c.mu.Lock()
	if c.closed {
		failure := c.failureLocked()
		c.mu.Unlock()
		return nil, failure
	}
	if c.attach != nil {
		c.mu.Unlock()
		return nil, errors.New("this connection already carries an attachment")
	}
	c.attach = a
	c.mu.Unlock()
	if err := a.requestSnapshot(); err != nil {
		c.detach(a)
		return nil, err
	}
	select {
	case err := <-a.ready:
		if err != nil {
			c.detach(a)
			c.Close()
			return nil, err
		}
		return a, nil
	case <-ctx.Done():
		c.detach(a)
		c.Close()
		return nil, ctx.Err()
	case <-c.done:
		c.detach(a)
		return nil, c.readFailure()
	}
}

func (c *SessionClient) ack(id string, bytes int) error {
	payload, err := json.Marshal(Ack{ID: id, Bytes: bytes})
	if err != nil {
		return err
	}
	return c.send(ipc.Frame{Type: ipc.TypeAck, Payload: payload})
}

// Attachment is one session's stream over a client connection.
type Attachment struct {
	client     *SessionClient
	id         string
	events     Events
	fromOffset int64
	role       string
	ready      chan error
	done       chan struct{}

	mu         sync.Mutex
	closed     bool
	failed     bool
	signaled   bool
	resync     bool
	haveOffset bool
	epoch      uint32
	offset     int64
	cols       int
	rows       int
	doneClosed bool
	waitErr    error
}

// ID is the session this attachment follows.
func (a *Attachment) ID() string { return a.id }

// finish records the attachment's terminal state exactly once and wakes Wait.
func (a *Attachment) finish(err error) {
	a.mu.Lock()
	if !a.doneClosed {
		a.doneClosed = true
		a.waitErr = err
		close(a.done)
	}
	a.mu.Unlock()
}

// Wait blocks until the session exits, the attachment detaches, or the daemon
// connection fails. It returns nil after a clean exit frame.
func (a *Attachment) Wait() error {
	<-a.done
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.waitErr
}

// Input sends keyboard bytes to the session's PTY.
func (a *Attachment) Input(p []byte) error {
	return a.sendBody(ipc.TypeInput, p)
}

// Resize tells the daemon the grid this attachment draws into; a writer's size
// is the PTY's size.
func (a *Attachment) Resize(cols, rows int) error {
	cols, rows = Grid(cols, rows)
	a.mu.Lock()
	a.cols, a.rows = cols, rows
	a.mu.Unlock()
	var size [4]byte
	binary.BigEndian.PutUint16(size[0:2], uint16(rows))
	binary.BigEndian.PutUint16(size[2:4], uint16(cols))
	return a.sendBody(ipc.TypeResize, size[:])
}

// Detach drops this connection, which is how the daemon is told the client is
// gone; the PTY and its screen stay alive for the next attach. A second call
// does nothing.
func (a *Attachment) Detach() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	a.mu.Unlock()
	a.finish(nil)
	a.client.detach(a)
	return a.client.Close()
}

func (a *Attachment) sendBody(typ ipc.Type, body []byte) error {
	a.mu.Lock()
	closed := a.closed || a.failed
	a.mu.Unlock()
	if closed {
		return ErrClosed
	}
	payload := make([]byte, 0, len(a.id)+1+len(body))
	payload = append(payload, a.id...)
	payload = append(payload, 0)
	payload = append(payload, body...)
	return a.client.send(ipc.Frame{Type: typ, Payload: payload})
}

// requestSnapshot sends the ATTACH the daemon answers with a fresh screen; a
// gap uses the same call, since bytes cannot be spliced.
func (a *Attachment) requestSnapshot() error {
	a.mu.Lock()
	cols, rows, role := a.cols, a.rows, a.role
	a.mu.Unlock()
	payload, err := json.Marshal(AttachRequest{ID: a.id, Cols: cols, Rows: rows, Role: role})
	if err != nil {
		return err
	}
	return a.client.send(ipc.Frame{Type: ipc.TypeAttach, Payload: payload})
}

func (a *Attachment) snapshot(frame ipc.Frame) {
	var snap SnapshotPayload
	if json.Unmarshal(frame.Payload, &snap) != nil {
		return
	}
	a.mu.Lock()
	if a.closed || a.failed {
		a.mu.Unlock()
		return
	}
	a.epoch, a.offset, a.haveOffset = snap.Epoch, snap.Offset, true
	a.resync = false
	first := !a.signaled
	a.signaled = true
	a.mu.Unlock()
	if a.events.Snapshot != nil {
		a.events.Snapshot([]byte(snap.VT), snap.Cols, snap.Rows)
	}
	if first {
		select {
		case a.ready <- nil:
		default:
		}
	}
}

func (a *Attachment) output(frame ipc.Frame) {
	epoch, offset, body, ok := DecodeOutput(frame.Payload)
	if !ok {
		return
	}
	a.mu.Lock()
	if a.closed || a.failed {
		a.mu.Unlock()
		return
	}
	if a.haveOffset && (epoch != a.epoch || offset != a.offset) {
		if !a.resync {
			a.resync = true
			a.mu.Unlock()
			_ = a.requestSnapshot()
			return
		}
		a.mu.Unlock()
		return
	}
	if a.resync {
		a.mu.Unlock()
		return
	}
	duplicate := a.fromOffset >= 0 && offset+int64(len(body)) <= a.fromOffset
	a.offset = offset + int64(len(body))
	a.mu.Unlock()
	if !duplicate && a.events.Output != nil {
		a.events.Output(body)
	}
	// The daemon pauses a client that owes too many unacked bytes, and these
	// bytes have reached the caller, so every OUTPUT is acknowledged.
	if len(body) > 0 {
		_ = a.client.ack(a.id, len(body))
	}
}

func (a *Attachment) title(frame ipc.Frame) {
	var payload TitlePayload
	if json.Unmarshal(frame.Payload, &payload) != nil {
		return
	}
	if payload.ID != "" && payload.ID != a.id {
		return
	}
	a.mu.Lock()
	closed := a.closed || a.failed
	a.mu.Unlock()
	if closed {
		return
	}
	if a.events.RawFrame != nil {
		a.events.RawFrame(ipc.TypeTitle, frame.Payload)
	}
	if a.events.Title != nil {
		a.events.Title(payload.Title)
	}
}

func (a *Attachment) attention(frame ipc.Frame) {
	a.mu.Lock()
	closed := a.closed || a.failed
	a.mu.Unlock()
	if closed {
		return
	}
	if a.events.RawFrame != nil {
		a.events.RawFrame(ipc.TypeAttention, frame.Payload)
	}
	if a.events.Attention != nil {
		a.events.Attention(frame.Payload)
	}
}

func (a *Attachment) exit(frame ipc.Frame) {
	var payload ExitInfo
	if json.Unmarshal(frame.Payload, &payload) != nil {
		return
	}
	if payload.ID != "" && payload.ID != a.id {
		return
	}
	a.mu.Lock()
	closed := a.closed || a.failed
	a.mu.Unlock()
	if closed {
		return
	}
	info := payload
	info.Raw = frame.Payload
	if a.events.RawFrame != nil {
		a.events.RawFrame(ipc.TypeExit, frame.Payload)
	}
	if a.events.ExitInfo != nil {
		a.events.ExitInfo(info)
	}
	if a.events.Exit != nil {
		a.events.Exit(int(payload.Code))
	}
	a.finish(nil)
}

func (a *Attachment) fail(err error) {
	a.mu.Lock()
	if a.closed || a.failed {
		a.mu.Unlock()
		return
	}
	wasSignaled := a.signaled
	a.failed = true
	a.signaled = true
	if !a.doneClosed {
		a.doneClosed = true
		a.waitErr = err
		close(a.done)
	}
	a.mu.Unlock()
	if !wasSignaled {
		select {
		case a.ready <- err:
		default:
		}
	}
}

// DecodeOutput splits an OUTPUT payload into its stream epoch, offset, and data.
func DecodeOutput(p []byte) (epoch uint32, offset int64, body []byte, ok bool) {
	if len(p) < OutputHeader {
		return 0, 0, nil, false
	}
	epoch = binary.BigEndian.Uint32(p[0:4])
	offset = int64(binary.BigEndian.Uint64(p[4:12]))
	return epoch, offset, p[OutputHeader:], true
}

// Grid clamps a caller's requested size to a usable PTY grid.
func Grid(cols, rows int) (int, int) {
	if cols <= 0 {
		cols = DefaultCols
	}
	if rows <= 0 {
		rows = DefaultRows
	}
	if cols > 0xFFFF {
		cols = 0xFFFF
	}
	if rows > 0xFFFF {
		rows = 0xFFFF
	}
	return cols, rows
}

func remainingRPCMS(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	ms := time.Until(deadline).Milliseconds()
	if ms < 1 {
		return 1
	}
	return ms
}
