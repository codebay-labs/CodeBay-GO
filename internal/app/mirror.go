package app

import (
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
)

// MirrorView is a second view of a session's terminal: the session keeps the
// authoritative terminal and this view shows frames of it, as the plugin's
// multiplexer pattern does.
type MirrorView struct {
	tab  *Tab
	mir  *terminal.Mirror
	term *terminal.Terminal
	conn *frameConn
	// onSize is called when the grid's size changed, on the session's goroutine.
	onSize func()
	done   chan struct{}
	once   sync.Once
}

// frameConn carries frames to the view terminal and keystrokes back.
type frameConn struct {
	mu      sync.Mutex
	buf     []byte
	ready   chan struct{}
	closed  chan struct{}
	once    sync.Once
	onInput func([]byte)
}

func newFrameConn(onInput func([]byte)) *frameConn {
	return &frameConn{ready: make(chan struct{}, 1), closed: make(chan struct{}), onInput: onInput}
}

// push appends a frame for the next Read.
func (c *frameConn) push(p []byte) {
	if len(p) == 0 {
		return
	}
	c.mu.Lock()
	c.buf = append(c.buf, p...)
	c.mu.Unlock()
	select {
	case c.ready <- struct{}{}:
	default:
	}
}

// Read blocks until a frame arrives.
func (c *frameConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.mu.Unlock()
			return n, nil
		}
		c.mu.Unlock()
		select {
		case <-c.ready:
		case <-c.closed:
			return 0, errClosed
		}
	}
}

// Write is what the user typed in this view: it goes to the session.
func (c *frameConn) Write(p []byte) (int, error) {
	if c.onInput != nil {
		c.onInput(p)
	}
	return len(p), nil
}

// Close ends the view's read side.
func (c *frameConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

type closedError struct{}

func (closedError) Error() string { return "mirror view closed" }

var errClosed = closedError{}

// Attach opens a second view of the tab's terminal. The caller must Close it.
func (t *Tab) Attach() (*MirrorView, error) {
	mir, err := t.Term().NewMirror()
	if err != nil {
		return nil, err
	}
	view := &MirrorView{tab: t, mir: mir, done: make(chan struct{})}
	view.conn = newFrameConn(func(p []byte) {
		if t.Term() != nil && !t.closed() {
			t.Term().Send(p)
		}
	})
	opts := baseTerminalOptions()
	opts.Conn = view.conn
	opts.ResizeByConn = true
	term, err := terminal.New(opts)
	if err != nil {
		mir.Close()
		return nil, err
	}
	view.term = term
	go view.pump()
	return view, nil
}

// Term is the terminal the view shows.
func (v *MirrorView) Term() *terminal.Terminal { return v.term }

// Close ends the view; the session keeps running.
func (v *MirrorView) Close() {
	v.once.Do(func() {
		close(v.done)
		v.conn.Close()
		v.mir.Close()
		v.term.Close()
	})
}

// pump copies the session's screen to this view. The plugin has no output
// callback for the authoritative terminal, so a secondary view samples it.
// ponytail: 30 Hz sample while a secondary view is open; wire a real callback
// if a large floating window ever shows visible lag.
func (v *MirrorView) pump() {
	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()
	cols, rows := 0, 0
	for {
		select {
		case <-v.done:
			return
		case <-ticker.C:
		}
		src := v.tab.Term()
		if src == nil || v.tab.closed() {
			return
		}
		if c, r := src.Size(); c != cols || r != rows {
			cols, rows = c, r
			v.term.Resize(cols, rows)
			v.mir.Reset()
			if v.onSize != nil {
				v.onSize()
			}
		}
		if frame, _ := v.mir.Frame(); len(frame) > 0 {
			v.conn.push(frame)
		}
	}
}

// closed reports whether the program ended.
func (t *Tab) closed() bool {
	return t.exited
}
