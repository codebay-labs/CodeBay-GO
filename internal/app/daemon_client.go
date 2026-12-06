package app

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// daemonSession is one row of a LIST reply.
type daemonSession struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Agent          string `json:"agent"`
	Cwd            string `json:"cwd"`
	Activity       string `json:"activity"`
	NeedsAttention bool   `json:"needs_attention"`
	RunningSeconds int    `json:"running_seconds"`
}

// daemonEvents are the callbacks one attachment delivers, in wire order. They
// run on the client's read goroutine: hand slow work to the UI thread instead
// of blocking, and never call Detach from inside one.
type daemonEvents struct {
	Output func([]byte)
	Title  func(string)
	Exit   func(int)
	// Snapshot is the screen to replay, and the size the daemon laid it out
	// at: a client that parses it at another width hard-wraps its lines.
	Snapshot func(vt []byte, cols, rows int)
}

// OUTPUT puts its stream epoch and offset before the bytes.
const daemonOutputHeader = 12

// A writer without a positive grid is refused, and a 1x1 PTY would wrap every
// line, so an attachment starts at a usable default until Resize speaks.
const (
	daemonDefaultCols = 80
	daemonDefaultRows = 24
)

type daemonWelcome struct {
	Version uint8  `json:"version"`
	Epoch   uint32 `json:"epoch"`
}

type daemonSpawnRequest struct {
	Argv []string `json:"argv"`
	Env  []string `json:"env"`
	Cwd  string   `json:"cwd"`
	Rows uint16   `json:"rows"`
	Cols uint16   `json:"cols"`
}

type daemonSpawnReply struct {
	ID  string `json:"id"`
	Pid int    `json:"pid"`
}

type daemonAttachRequest struct {
	ID   string `json:"id"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
	Role string `json:"role"`
}

type daemonSnapshotPayload struct {
	Epoch  uint32 `json:"epoch"`
	Offset int64  `json:"offset"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	Alt    bool   `json:"alt_screen"`
	VT     string `json:"vt"`
}

type daemonTitlePayload struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Activity string `json:"activity"`
}

type daemonExitPayload struct {
	ID     string `json:"id"`
	Code   int32  `json:"code"`
	Signal int    `json:"signal"`
	Reason string `json:"reason"`
}

type daemonAck struct {
	ID    string `json:"id"`
	Bytes int    `json:"bytes"`
}

// daemonClient is one socket to the daemon. Requests are serialized because the
// wire replies carry no request id; frames that name no session belong to the
// one attachment, which is why a connection carries at most one.
type daemonClient struct {
	conn    net.Conn
	done    chan struct{}
	welcome chan daemonWelcome
	helloEr chan error

	writeMu sync.Mutex

	mu       sync.Mutex
	closed   bool
	err      error
	welcomed bool
	pending  *daemonReply
	attach   *daemonAttachment

	callMu sync.Mutex
}

type daemonReply struct {
	want ipc.Type
	ch   chan daemonReplyResult
}

type daemonReplyResult struct {
	frame ipc.Frame
	err   error
}

// dialDaemon opens the daemon's socket and completes HELLO/WELCOME.
func dialDaemon(ctx context.Context, socketPath string) (*daemonClient, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, err
	}
	return newDaemonClient(ctx, conn)
}

// newDaemonClient owns conn and performs the handshake over it; tests hand it a
// net.Pipe instead of a socket.
func newDaemonClient(ctx context.Context, conn net.Conn) (*daemonClient, error) {
	return newDaemonClientWithToken(ctx, conn, "")
}

// newDaemonClientWithToken is newDaemonClient for a loopback listener, whose
// HELLO must carry the token file's value.
func newDaemonClientWithToken(ctx context.Context, conn net.Conn, token string) (*daemonClient, error) {
	c := &daemonClient{
		conn:    conn,
		done:    make(chan struct{}),
		welcome: make(chan daemonWelcome, 1),
		helloEr: make(chan error, 1),
	}
	go c.readLoop()
	body := map[string]any{
		"min": ipc.ProtocolVersion,
		"max": ipc.ProtocolVersion,
	}
	if token != "" {
		body["token"] = token
	}
	hello, err := json.Marshal(body)
	if err != nil {
		c.Close()
		return nil, err
	}
	if err := c.send(ipc.Frame{Type: ipc.TypeHello, Payload: hello}); err != nil {
		c.Close()
		return nil, err
	}
	select {
	case welcome := <-c.welcome:
		if welcome.Version != ipc.ProtocolVersion {
			c.Close()
			return nil, errors.New(t("后台服务的协议版本不匹配", "the daemon speaks another protocol version"))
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

// Close ends the socket; the daemon takes that as detaching every session on it.
// A second call does nothing, and it never waits for the read loop, so a
// callback may close its own attachment.
func (c *daemonClient) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	return c.conn.Close()
}

func (c *daemonClient) readLoop() {
	for {
		frame, err := ipc.ReadFrame(c.conn)
		if err != nil {
			c.shutdown(err)
			return
		}
		switch frame.Type {
		case ipc.TypeWelcome:
			var welcome daemonWelcome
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
		case ipc.TypeExit:
			if a := c.attachment(); a != nil {
				a.exit(frame)
			}
		case ipc.TypeError:
			c.fail(errors.New(string(frame.Payload)))
		}
	}
}

func (c *daemonClient) shutdown(err error) {
	c.mu.Lock()
	if !c.closed && c.err == nil {
		c.err = err
	}
	c.closed = true
	c.mu.Unlock()
	_ = c.conn.Close()
	close(c.done)
}

func (c *daemonClient) send(frame ipc.Frame) error {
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

func (c *daemonClient) failureLocked() error {
	if c.err != nil {
		return c.err
	}
	return errors.New(t("后台服务连接已关闭", "the daemon connection is closed"))
}

func (c *daemonClient) readFailure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failureLocked()
}

func (c *daemonClient) attachment() *daemonAttachment {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attach
}

func (c *daemonClient) detach(a *daemonAttachment) {
	c.mu.Lock()
	if c.attach == a {
		c.attach = nil
	}
	c.mu.Unlock()
}

// deliver hands a reply to the call waiting for it; a frame of another type is
// an answer to a call that already gave up.
func (c *daemonClient) deliver(frame ipc.Frame) {
	c.mu.Lock()
	reply := c.pending
	c.mu.Unlock()
	if reply == nil || reply.want != frame.Type {
		return
	}
	select {
	case reply.ch <- daemonReplyResult{frame: frame}:
	default:
	}
}

func (c *daemonClient) fail(err error) {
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
		case reply.ch <- daemonReplyResult{err: err}:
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
func (c *daemonClient) call(ctx context.Context, frame ipc.Frame, want ipc.Type) (ipc.Frame, error) {
	c.callMu.Lock()
	defer c.callMu.Unlock()
	reply := &daemonReply{want: want, ch: make(chan daemonReplyResult, 1)}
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

// rpc sends one control-plane request and decodes its result.
func (c *daemonClient) rpc(ctx context.Context, method string, params any, out any) error {
	body, err := json.Marshal(map[string]any{"id": "probe", "method": method, "params": params})
	if err != nil {
		return err
	}
	frame, err := c.call(ctx, ipc.Frame{Type: ipc.TypeRPC, Payload: body}, ipc.TypeRPC)
	if err != nil {
		return err
	}
	var response struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(frame.Payload, &response); err != nil {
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
func (c *daemonClient) List(ctx context.Context) ([]daemonSession, error) {
	frame, err := c.call(ctx, ipc.Frame{Type: ipc.TypeList}, ipc.TypeList)
	if err != nil {
		return nil, err
	}
	var sessions []daemonSession
	if err := json.Unmarshal(frame.Payload, &sessions); err != nil {
		return nil, err
	}
	return sessions, nil
}

// Spawn starts a PTY in dir and returns the daemon's session id.
func (c *daemonClient) Spawn(ctx context.Context, argv []string, dir string, env []string, cols, rows int) (string, error) {
	if len(argv) == 0 {
		return "", errors.New(t("启动会话失败：命令为空", "spawn: argv is empty"))
	}
	cols, rows = daemonGrid(cols, rows)
	payload, err := json.Marshal(daemonSpawnRequest{
		Argv: argv, Env: env, Cwd: dir, Cols: uint16(cols), Rows: uint16(rows),
	})
	if err != nil {
		return "", err
	}
	frame, err := c.call(ctx, ipc.Frame{Type: ipc.TypeSpawn, Payload: payload}, ipc.TypeSpawn)
	if err != nil {
		return "", err
	}
	var reply daemonSpawnReply
	if err := json.Unmarshal(frame.Payload, &reply); err != nil {
		return "", err
	}
	if reply.ID == "" {
		return "", errors.New(t("启动会话失败：后台服务没有返回会话", "spawn: the daemon returned no session"))
	}
	return reply.ID, nil
}

// Kill ends one session, the whole process group with it.
func (c *daemonClient) Kill(ctx context.Context, id string) error {
	if id == "" {
		return errors.New(t("缺少会话 ID", "a session id is required"))
	}
	_, err := c.call(ctx, ipc.Frame{Type: ipc.TypeKill, Payload: []byte(id)}, ipc.TypeKill)
	return err
}

// Attach subscribes to one session. The daemon answers with a SNAPSHOT whose
// offset is where OUTPUT continues, then streams TITLE and EXIT.
//
// fromOffset is the last byte the caller consumed, or -1; an OUTPUT ending at or
// before it is acknowledged but not delivered again.
func (c *daemonClient) Attach(ctx context.Context, id string, fromOffset int64, on daemonEvents) (*daemonAttachment, error) {
	if id == "" {
		return nil, errors.New(t("缺少会话 ID", "a session id is required"))
	}
	c.callMu.Lock()
	defer c.callMu.Unlock()
	a := &daemonAttachment{
		client: c, id: id, events: on, fromOffset: fromOffset,
		ready: make(chan error, 1), cols: daemonDefaultCols, rows: daemonDefaultRows,
	}
	c.mu.Lock()
	if c.closed {
		failure := c.failureLocked()
		c.mu.Unlock()
		return nil, failure
	}
	if c.attach != nil {
		c.mu.Unlock()
		return nil, errors.New(t("这条连接已经附加了一个会话", "this connection already carries an attachment"))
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

func (c *daemonClient) ack(id string, bytes int) error {
	payload, err := json.Marshal(daemonAck{ID: id, Bytes: bytes})
	if err != nil {
		return err
	}
	return c.send(ipc.Frame{Type: ipc.TypeAck, Payload: payload})
}

// daemonAttachment is one session's stream over a client connection.
type daemonAttachment struct {
	client     *daemonClient
	id         string
	events     daemonEvents
	fromOffset int64
	ready      chan error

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
}

// Input sends keyboard bytes to the session's PTY.
func (a *daemonAttachment) Input(p []byte) error {
	return a.sendBody(ipc.TypeInput, p)
}

// Resize tells the daemon the grid this attachment draws into; a writer's size
// is the PTY's size.
func (a *daemonAttachment) Resize(cols, rows int) error {
	cols, rows = daemonGrid(cols, rows)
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
func (a *daemonAttachment) Detach() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	a.mu.Unlock()
	a.client.detach(a)
	return a.client.Close()
}

func (a *daemonAttachment) sendBody(typ ipc.Type, body []byte) error {
	a.mu.Lock()
	closed := a.closed || a.failed
	a.mu.Unlock()
	if closed {
		return errors.New(t("后台服务连接已关闭", "the daemon connection is closed"))
	}
	payload := make([]byte, 0, len(a.id)+1+len(body))
	payload = append(payload, a.id...)
	payload = append(payload, 0)
	payload = append(payload, body...)
	return a.client.send(ipc.Frame{Type: typ, Payload: payload})
}

// requestSnapshot sends the ATTACH the daemon answers with a fresh screen; a
// gap uses the same call, since bytes cannot be spliced.
func (a *daemonAttachment) requestSnapshot() error {
	a.mu.Lock()
	cols, rows := a.cols, a.rows
	a.mu.Unlock()
	payload, err := json.Marshal(daemonAttachRequest{ID: a.id, Cols: cols, Rows: rows, Role: "writer"})
	if err != nil {
		return err
	}
	return a.client.send(ipc.Frame{Type: ipc.TypeAttach, Payload: payload})
}

func (a *daemonAttachment) snapshot(frame ipc.Frame) {
	var snap daemonSnapshotPayload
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

func (a *daemonAttachment) output(frame ipc.Frame) {
	epoch, offset, body, ok := daemonDecodeOutput(frame.Payload)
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

func (a *daemonAttachment) title(frame ipc.Frame) {
	var payload daemonTitlePayload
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
	if a.events.Title != nil {
		a.events.Title(payload.Title)
	}
}

func (a *daemonAttachment) exit(frame ipc.Frame) {
	var payload daemonExitPayload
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
	if a.events.Exit != nil {
		a.events.Exit(int(payload.Code))
	}
}

func (a *daemonAttachment) fail(err error) bool {
	a.mu.Lock()
	if a.closed || a.failed || a.signaled {
		a.mu.Unlock()
		return false
	}
	a.failed = true
	a.signaled = true
	a.mu.Unlock()
	select {
	case a.ready <- err:
	default:
	}
	return true
}

func daemonDecodeOutput(p []byte) (epoch uint32, offset int64, body []byte, ok bool) {
	if len(p) < daemonOutputHeader {
		return 0, 0, nil, false
	}
	epoch = binary.BigEndian.Uint32(p[0:4])
	offset = int64(binary.BigEndian.Uint64(p[4:12]))
	return epoch, offset, p[daemonOutputHeader:], true
}

func daemonGrid(cols, rows int) (int, int) {
	if cols <= 0 {
		cols = daemonDefaultCols
	}
	if rows <= 0 {
		rows = daemonDefaultRows
	}
	if cols > 0xFFFF {
		cols = 0xFFFF
	}
	if rows > 0xFFFF {
		rows = 0xFFFF
	}
	return cols, rows
}
