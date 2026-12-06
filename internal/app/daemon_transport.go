package app

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// daemonDialer opens one connection to the daemon. Tests hand in a client over
// a net.Pipe; the app dials the socket.
type daemonDialer func(ctx context.Context) (*daemonClient, error)

// daemonPoolSize bounds persistent connections used for control-plane calls.
// Attachments bypass the pool: one connection carries one attachment.
const daemonPoolSize = 4

// daemonTransport is the app's link to the daemon. A connection carries one
// attachment, so every session opened through it gets a connection of its own;
// short RPCs share a small pool of long-lived connections instead of opening a
// fresh SSH channel per request.
type daemonTransport struct {
	dial daemonDialer

	mu      sync.Mutex
	closed  bool
	clients map[*daemonClient]struct{}
	idle    []*daemonClient
	opened  int
	wake    chan struct{}
}

func newDaemonTransport(dial daemonDialer) *daemonTransport {
	return &daemonTransport{
		dial:    dial,
		clients: map[*daemonClient]struct{}{},
		wake:    make(chan struct{}, 1),
	}
}

func (d *daemonTransport) track(client *daemonClient) {
	d.mu.Lock()
	d.clients[client] = struct{}{}
	d.mu.Unlock()
}

func (d *daemonTransport) forget(client *daemonClient) {
	d.mu.Lock()
	delete(d.clients, client)
	d.mu.Unlock()
}

// live lists the sessions the daemon holds over a pooled connection.
func (d *daemonTransport) live(ctx context.Context) ([]daemonSession, error) {
	var sessions []daemonSession
	err := d.withClient(ctx, func(client *daemonClient) error {
		var err error
		sessions, err = client.List(ctx)
		return err
	})
	return sessions, err
}

// rpc sends one control-plane request over a pooled connection. A coded error
// means the daemon answered and the connection is healthy; any other error
// drops it so the next call redials.
func (d *daemonTransport) rpc(ctx context.Context, method string, params any, out any) error {
	return d.withClient(ctx, func(client *daemonClient) error {
		return client.rpc(ctx, method, params, out)
	})
}

func (d *daemonTransport) withClient(ctx context.Context, fn func(*daemonClient) error) error {
	if d == nil {
		return errors.New(t("远程项目还没有连接", "the remote project is not connected yet"))
	}
	client, err := d.acquire(ctx)
	if err != nil {
		return err
	}
	err = fn(client)
	if err == nil {
		d.release(client)
		return nil
	}
	var coded *protocol.Error
	if errors.As(err, &coded) {
		d.release(client)
	} else {
		d.drop(client)
	}
	return err
}

func (d *daemonTransport) acquire(ctx context.Context) (*daemonClient, error) {
	for {
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return nil, errors.New(t("远程项目还没有连接", "the remote project is not connected yet"))
		}
		if n := len(d.idle); n > 0 {
			client := d.idle[n-1]
			d.idle = d.idle[:n-1]
			d.mu.Unlock()
			return client, nil
		}
		if d.opened < daemonPoolSize {
			d.opened++
			d.mu.Unlock()
			client, err := d.dial(ctx)
			if err != nil {
				d.mu.Lock()
				if d.opened > 0 {
					d.opened--
				}
				d.mu.Unlock()
				d.signal()
				return nil, err
			}
			d.mu.Lock()
			if d.closed {
				if d.opened > 0 {
					d.opened--
				}
				d.mu.Unlock()
				client.Close()
				return nil, errors.New(t("远程项目还没有连接", "the remote project is not connected yet"))
			}
			d.mu.Unlock()
			return client, nil
		}
		d.mu.Unlock()
		select {
		case <-d.wake:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (d *daemonTransport) release(client *daemonClient) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		client.Close()
		return
	}
	d.idle = append(d.idle, client)
	d.mu.Unlock()
	d.signal()
}

func (d *daemonTransport) drop(client *daemonClient) {
	client.Close()
	d.mu.Lock()
	if d.opened > 0 {
		d.opened--
	}
	d.mu.Unlock()
	d.signal()
}

func (d *daemonTransport) signal() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// spawn starts a program in the daemon and attaches to it.
func (d *daemonTransport) spawn(ctx context.Context, spec launch.Spec) (*daemonConn, string, error) {
	client, err := d.dial(ctx)
	if err != nil {
		return nil, "", err
	}
	id, err := client.Spawn(ctx, spec.Argv, spec.WorkspacePath, spec.Environ(),
		daemonDefaultCols, daemonDefaultRows)
	if err != nil {
		client.Close()
		return nil, "", err
	}
	conn, err := d.attachWith(ctx, client, id)
	if err != nil {
		client.Close()
		return nil, "", err
	}
	return conn, id, nil
}

// attach subscribes to a session the daemon already holds.
func (d *daemonTransport) attach(ctx context.Context, id string) (*daemonConn, error) {
	client, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := d.attachWith(ctx, client, id)
	if err != nil {
		client.Close()
		return nil, err
	}
	return conn, nil
}

func (d *daemonTransport) attachWith(ctx context.Context, client *daemonClient, id string) (*daemonConn, error) {
	conn := newDaemonConn(client, id)
	attachment, err := client.Attach(ctx, id, -1, conn.events())
	if err != nil {
		return nil, err
	}
	conn.attachment = attachment
	d.track(client)
	return conn, nil
}

// closeAll ends every connection; the daemon takes that as detaching, so the
// sessions stay alive for the next attach.
func (d *daemonTransport) closeAll() {
	d.mu.Lock()
	d.closed = true
	all := make([]*daemonClient, 0, len(d.clients)+len(d.idle))
	for client := range d.clients {
		all = append(all, client)
	}
	for _, client := range d.idle {
		if _, ok := d.clients[client]; !ok {
			all = append(all, client)
		}
	}
	d.clients = map[*daemonClient]struct{}{}
	d.idle = nil
	d.opened = 0
	d.mu.Unlock()
	for _, client := range all {
		client.Close()
	}
	d.signal()
}

// screenSizer is the screen that displays a connection; a terminal is one.
type screenSizer interface{ Resize(cols, rows int) }

// daemonConn is one daemon session as the terminal plugin sees it: a reader of
// the stream the daemon sends, a writer of input, and a grid to resize. The
// plugin makes it a display terminal, so the VT state is local and the program
// is not.
type daemonConn struct {
	client     *daemonClient
	attachment *daemonAttachment
	id         string

	ch   chan []byte
	done chan struct{}

	closeOnce sync.Once
	mu        sync.Mutex
	buf       []byte

	// Read has nothing to hand out until prepare gives the stream a screen:
	// the snapshot carries the width its lines were laid out at, and parsing
	// it at another width would hard-wrap them.
	sendMu  sync.Mutex
	started bool
	screen  screenSizer
	cols    int
	rows    int
	pending [][]byte
}

func newDaemonConn(client *daemonClient, id string) *daemonConn {
	return &daemonConn{
		client: client,
		id:     id,
		ch:     make(chan []byte, 512),
		done:   make(chan struct{}),
	}
}

// events route the session's stream into Read; titles are parsed from the
// bytes themselves, as a local program's would be.
func (c *daemonConn) events() daemonEvents {
	return daemonEvents{
		Snapshot: func(vt []byte, cols, rows int) {
			c.noteSize(cols, rows)
			c.push(vt)
		},
		Output: c.push,
		Title:  func(string) {},
		Exit:   func(int) { c.Close() },
	}
}

// noteSize keeps the screen at the width the daemon laid its bytes out at.
func (c *daemonConn) noteSize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.cols, c.rows = cols, rows
	if c.screen != nil {
		c.screen.Resize(cols, rows)
	}
}

// prepare binds the screen that shows this connection: it takes the daemon's
// size first, then replays what arrived before the screen existed.
func (c *daemonConn) prepare(screen screenSizer) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.started {
		return
	}
	c.started = true
	c.screen = screen
	if screen != nil && c.cols > 0 && c.rows > 0 {
		screen.Resize(c.cols, c.rows)
	}
	for _, chunk := range c.pending {
		c.send(chunk)
	}
	c.pending = nil
}

func (c *daemonConn) push(data []byte) {
	if len(data) == 0 {
		return
	}
	chunk := append([]byte(nil), data...)
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if !c.started {
		c.pending = append(c.pending, chunk)
		return
	}
	c.send(chunk)
}

func (c *daemonConn) send(chunk []byte) {
	// A closed done does not mean the reader stopped: it drains what is already
	// queued before answering EOF, so a frame that raced the exit still counts.
	select {
	case c.ch <- chunk:
	case <-c.done:
		select {
		case c.ch <- chunk:
		default:
		}
	}
}

// Read hands the terminal the next stream chunk, and EOF once the session ends.
// A session that exits right after printing must still deliver that print: the
// buffered chunks are drained before EOF is answered.
func (c *daemonConn) Read(p []byte) (int, error) {
	for len(c.buf) == 0 {
		select {
		case data := <-c.ch:
			c.buf = data
			continue
		default:
		}
		select {
		case data := <-c.ch:
			c.buf = data
		case <-c.done:
			select {
			case data := <-c.ch:
				c.buf = data
			default:
				return 0, io.EOF
			}
		}
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

// Write sends keyboard bytes to the daemon.
func (c *daemonConn) Write(p []byte) (int, error) {
	if c.attachment == nil {
		return 0, io.ErrClosedPipe
	}
	if err := c.attachment.Input(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Resize keeps the screen at the size the daemon's PTY takes, then tells the
// daemon: a screen left at another width wraps every line the program draws.
func (c *daemonConn) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return errors.New(t("会话尺寸无效", "invalid session size"))
	}
	c.sendMu.Lock()
	c.cols, c.rows = cols, rows
	if c.started && c.screen != nil {
		c.screen.Resize(cols, rows)
	}
	c.sendMu.Unlock()
	if c.attachment == nil {
		return errors.New(t("会话还没有附加", "the session is not attached yet"))
	}
	return c.attachment.Resize(cols, rows)
}

// Close detaches; the daemon keeps the session alive.
func (c *daemonConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		if c.attachment != nil {
			go c.attachment.Detach()
		}
	})
	return nil
}

// kill ends the session in the daemon, then detaches.
func (c *daemonConn) kill() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = c.client.Kill(ctx, c.id)
}
