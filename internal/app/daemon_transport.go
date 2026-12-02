package app

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

// daemonDialer opens one connection to the daemon. Tests hand in a client over
// a net.Pipe; the app dials the socket.
type daemonDialer func(ctx context.Context) (*daemonClient, error)

// daemonTransport is the app's link to the daemon. A connection carries one
// attachment, so every session opened through it gets a connection of its own.
type daemonTransport struct {
	dial daemonDialer

	mu      sync.Mutex
	clients map[*daemonClient]struct{}
}

func newDaemonTransport(dial daemonDialer) *daemonTransport {
	return &daemonTransport{dial: dial, clients: map[*daemonClient]struct{}{}}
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

// live lists the sessions the daemon holds, over a connection that is closed
// before it returns: listing must not hold an attachment.
func (d *daemonTransport) live(ctx context.Context) ([]daemonSession, error) {
	client, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.List(ctx)
}

// rpc sends one control-plane request over a connection that is closed before
// it returns: a call must not hold an attachment.
func (d *daemonTransport) rpc(ctx context.Context, method string, params any, out any) error {
	if d == nil {
		return errors.New(t("远程项目还没有连接", "the remote project is not connected yet"))
	}
	client, err := d.dial(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.rpc(ctx, method, params, out)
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

// closeAll ends the connections; the daemon takes that as detaching, so the
// sessions stay alive for the next attach.
func (d *daemonTransport) closeAll() {
	d.mu.Lock()
	clients := make([]*daemonClient, 0, len(d.clients))
	for client := range d.clients {
		clients = append(clients, client)
	}
	d.clients = map[*daemonClient]struct{}{}
	d.mu.Unlock()
	for _, client := range clients {
		client.Close()
	}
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
