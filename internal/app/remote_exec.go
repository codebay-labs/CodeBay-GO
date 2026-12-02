package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// execConn speaks the daemon's frames over SSH exec channels that exit after
// one answer: some bridges buffer a live stream's stdout until the process
// ends, so terminals and event subscriptions poll instead of streaming.
// Calls ride argv, answers ride stdout, and every exec reuses one ControlMaster
// connection so the bridge's per-connection setup is paid once.
type execConn struct {
	host string
	mode string // auto (daemon), call (agent RPC), stream (agent events)

	mu      sync.Mutex
	closed  bool
	buf     []byte
	queue   chan []byte
	done    chan struct{}
	once    sync.Once
	pollGen int
}

func newExecConn(host, mode string) *execConn {
	return &execConn{host: host, mode: mode, queue: make(chan []byte, 256), done: make(chan struct{})}
}

func (c *execConn) execScript(mode, b64 string) string {
	return remoteEnvPrefix + `exec "$HOME/.codebay/codebay-go" --daemon-exec ` + mode + " " + b64
}

// exec runs one short-lived ssh exec and reads its whole stdout from a file:
// a pipe would be held open by anything the bridge keeps alive, and .Output()
// would wait for it forever.
func (c *execConn) exec(mode, b64 string) ([]byte, error) {
	f, err := os.CreateTemp("", "cb-exec-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append(sshArgs(c.host), c.execScript(mode, b64))...)
	cmd.Stdout = f
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// rpcCall sends one control-plane frame and decodes the result of its answer.
func (c *execConn) rpcCall(method string, params any, out any) error {
	body, err := json.Marshal(map[string]any{"id": "exec", "method": method, "params": params})
	if err != nil {
		return err
	}
	frame := ipc.Frame{Type: ipc.TypeRPC, Payload: body}
	reply, err := c.exec("call", base64.StdEncoding.EncodeToString(ipcEncode(frame)))
	if err != nil {
		return err
	}
	rf, err := ipc.ReadFrame(bytes.NewReader(reply))
	if err != nil {
		return err
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(rf.Payload, &resp); err != nil {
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

func ipcEncode(f ipc.Frame) []byte {
	var b bytes.Buffer
	_ = ipc.WriteFrame(&b, f)
	return b.Bytes()
}

func (c *execConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	f, err := ipc.ReadFrame(bytes.NewReader(p))
	if err != nil {
		return 0, err
	}
	b64 := base64.StdEncoding.EncodeToString(p)
	switch {
	case c.mode == "stream":
		c.startPolls()
		go c.pollEvents()
		return len(p), nil
	case f.Type == ipc.TypeAttach:
		var req daemonAttachRequest
		if json.Unmarshal(f.Payload, &req) != nil {
			return 0, fmt.Errorf("attach: malformed request")
		}
		c.startPolls()
		go c.pollSession(req)
		return len(p), nil
	case c.mode == "auto" && (f.Type == ipc.TypeInput || f.Type == ipc.TypeAck || f.Type == ipc.TypeResize):
		go func() { _, _ = c.exec("input", b64) }()
		return len(p), nil
	default:
		out, err := c.exec("call", b64)
		if err != nil {
			return 0, err
		}
		select {
		case c.queue <- out:
		case <-c.done:
		}
		return len(p), nil
	}
}

// startPolls cancels any previous poll loop: a re-attach asks for a fresh
// screen, and the old range must not interleave with the new one.
func (c *execConn) startPolls() {
	c.mu.Lock()
	c.pollGen++
	c.mu.Unlock()
}

func (c *execConn) generation() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pollGen
}

func (c *execConn) push(b []byte) bool {
	select {
	case c.queue <- b:
		return true
	case <-c.done:
		return false
	}
}

// pollSession pulls the screen once, then output ranges, until the child exits.
func (c *execConn) pollSession(req daemonAttachRequest) {
	gen := c.generation()
	offset := int64(-1)
	for {
		var res struct {
			Epoch  uint32 `json:"epoch"`
			From   int64  `json:"from"`
			Offset int64  `json:"offset"`
			Cols   int    `json:"cols"`
			Rows   int    `json:"rows"`
			VT     string `json:"vt"`
			Data   []byte `json:"data"`
			Exited bool   `json:"exited"`
			Code   int32  `json:"code"`
			Signal int    `json:"signal"`
			Title  string `json:"title"`
		}
		err := c.rpcCall("session.poll", map[string]any{"id": req.ID, "offset": offset, "cols": req.Cols, "rows": req.Rows}, &res)
		if c.generation() != gen {
			return
		}
		if err != nil {
			return
		}
		if offset < 0 {
			snap, _ := json.Marshal(daemonSnapshotPayload{Epoch: res.Epoch, Offset: res.Offset, Cols: res.Cols, Rows: res.Rows, VT: res.VT})
			if !c.push(ipcEncode(ipc.Frame{Type: ipc.TypeSnapshot, Payload: snap})) {
				return
			}
		}
		if len(res.Data) > 0 {
			body := make([]byte, daemonOutputHeader+len(res.Data))
			binary.BigEndian.PutUint32(body[0:4], res.Epoch)
			binary.BigEndian.PutUint64(body[4:12], uint64(res.From))
			copy(body[daemonOutputHeader:], res.Data)
			if !c.push(ipcEncode(ipc.Frame{Type: ipc.TypeOutput, Payload: body})) {
				return
			}
		}
		if res.Title != "" {
			title, _ := json.Marshal(daemonTitlePayload{ID: req.ID, Title: res.Title})
			if !c.push(ipcEncode(ipc.Frame{Type: ipc.TypeTitle, Payload: title})) {
				return
			}
		}
		if res.Exited {
			exit, _ := json.Marshal(daemonExitPayload{ID: req.ID, Code: res.Code, Signal: res.Signal})
			c.push(ipcEncode(ipc.Frame{Type: ipc.TypeExit, Payload: exit}))
			return
		}
		offset = res.Offset
		select {
		case <-time.After(250 * time.Millisecond):
		case <-c.done:
			return
		}
	}
}

// pollEvents pulls broadcasts the subscription missed since its last seq.
func (c *execConn) pollEvents() {
	gen := c.generation()
	var since int64
	for {
		var res struct {
			Seq    int64             `json:"seq"`
			Events []json.RawMessage `json:"events"`
		}
		err := c.rpcCall("events.poll", map[string]any{"since": since}, &res)
		if c.generation() != gen {
			return
		}
		if err != nil {
			return
		}
		for _, e := range res.Events {
			if !c.push(ipcEncode(ipc.Frame{Type: ipc.TypeRPC, Payload: e})) {
				return
			}
		}
		since = res.Seq
		select {
		case <-time.After(250 * time.Millisecond):
		case <-c.done:
			return
		}
	}
}

func (c *execConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()
	select {
	case b := <-c.queue:
		n := copy(p, b)
		if n < len(b) {
			c.mu.Lock()
			c.buf = append(c.buf, b[n:]...)
			c.mu.Unlock()
		}
		return n, nil
	case <-c.done:
		return 0, io.EOF
	}
}

func (c *execConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.once.Do(func() { close(c.done) })
	return nil
}

func (c *execConn) LocalAddr() net.Addr              { return sshAddr{} }
func (c *execConn) RemoteAddr() net.Addr             { return sshAddr{} }
func (c *execConn) SetDeadline(time.Time) error      { return nil }
func (c *execConn) SetReadDeadline(time.Time) error  { return nil }
func (c *execConn) SetWriteDeadline(time.Time) error { return nil }
