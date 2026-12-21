package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

// Client is one socket. Send and Read may run at the same time: the reader that
// follows a stream must not block the writes that produce it.
type Client struct {
	conn net.Conn

	readMu  sync.Mutex
	writeMu sync.Mutex
	callMu  sync.Mutex
}

func Dial(sock string) (*Client, error) {
	conn, err := net.DialTimeout("unix", sock, 3*time.Second)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn}, nil
}

// NewClient wraps an already-open connection, for transports other than the
// unix socket (a WebSocket reached over an SSH tunnel).
func NewClient(conn net.Conn) *Client { return &Client{conn: conn} }

func (c *Client) Send(f Frame) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return WriteFrame(c.conn, f)
}

// Read blocks for the next frame, for callers that follow a stream.
func (c *Client) Read() (Frame, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	return ReadFrame(c.conn)
}

// Call writes one frame and reads until a terminal frame arrives. Calls are
// serialized so a reply cannot be matched to the wrong request.
func (c *Client) Call(f Frame, terminal func(Type) bool) ([]Frame, error) {
	c.callMu.Lock()
	defer c.callMu.Unlock()
	if err := c.Send(f); err != nil {
		return nil, err
	}
	var out []Frame
	for {
		in, err := c.Read()
		if err != nil {
			return out, err
		}
		out = append(out, in)
		if terminal != nil && terminal(in.Type) {
			return out, nil
		}
	}
}

func (c *Client) Close() { _ = c.conn.Close() }

// HelloFrame advertises the supported range. Only WELCOME uses "version".
func HelloFrame(token string) Frame {
	payload, _ := json.Marshal(struct {
		Min   uint8  `json:"min"`
		Max   uint8  `json:"max"`
		Token string `json:"token,omitempty"`
	}{ProtocolVersion, ProtocolVersion, token})
	return Frame{Type: TypeHello, Payload: payload}
}

// ProbeHello checks a disposable stdio or authenticated WebSocket connection.
func (c *Client) ProbeHello(ctx context.Context) error {
	stop := context.AfterFunc(ctx, c.Close)
	defer stop()
	if err := c.Send(HelloFrame("")); err != nil {
		return err
	}
	reply, err := c.Read()
	if err != nil {
		return err
	}
	if reply.Type == TypeError {
		return fmt.Errorf("remote hello rejected: %s", reply.Payload)
	}
	if reply.Type != TypeWelcome {
		return fmt.Errorf("unexpected hello reply: %d", reply.Type)
	}
	var welcome struct {
		Version uint8 `json:"version"`
	}
	if err := json.Unmarshal(reply.Payload, &welcome); err != nil {
		return err
	}
	if welcome.Version != ProtocolVersion {
		return fmt.Errorf("remote protocol version %d, want %d", welcome.Version, ProtocolVersion)
	}
	return nil
}
