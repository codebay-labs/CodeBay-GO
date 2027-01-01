package mesh

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/relay"
	"github.com/gorilla/websocket"
)

// The relay sees only the same opaque v2 streams used by phones. Peer
// authentication is mutual TLS inside the WebSocket.
type Relay struct {
	URL, Key string
	Dialer   *websocket.Dialer
}

func target(workspace string, slot int) string {
	hash := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", workspace, slot)))
	return fmt.Sprintf("mesh-%x", hash[:16])
}

type relayStream struct {
	*websocket.Conn
	unread []byte
}

func (s *relayStream) SetDeadline(t time.Time) error {
	if err := s.SetReadDeadline(t); err != nil {
		return err
	}
	return s.SetWriteDeadline(t)
}
func (s *relayStream) Read(p []byte) (int, error) {
	for len(s.unread) == 0 {
		kind, b, err := s.ReadMessage()
		if err != nil {
			return 0, err
		}
		if kind == websocket.BinaryMessage {
			s.unread = b
		}
	}
	n := copy(p, s.unread)
	s.unread = s.unread[n:]
	return n, nil
}
func (s *relayStream) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := min(len(p), relay.MaxStreamFrameBytes)
		if err := s.WriteMessage(websocket.BinaryMessage, p[:n]); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

func (r Relay) dial(ctx context.Context, workspace string, node int) (net.Conn, error) {
	base, err := relay.NormalizeBaseURL(r.URL)
	if err != nil {
		return nil, err
	}
	endpoint := "ws" + strings.TrimPrefix(base, "http") + "/r/" + target(workspace, node) + "/tunnel"
	dialer := r.Dialer
	if dialer == nil {
		dialer = websocket.DefaultDialer
	}
	conn, resp, err := dialer.DialContext(ctx, endpoint, nil)
	if err != nil {
		if resp != nil {
			resp.Body.Close()
		}
		return nil, err
	}
	conn.SetReadLimit(relay.MaxStreamFrameBytes)
	return &relayStream{Conn: conn}, nil
}

func (r Relay) start(n *Network, c Config, mux http.Handler, tc *tls.Config) error {
	tunnel, err := relay.NewTunnel(relay.TunnelConfig{URL: r.URL, Key: r.Key, Target: target(c.Workspace, c.Node), Handler: mux, TLSConfig: tc, Dialer: r.Dialer})
	if err != nil {
		return err
	}
	n.wg.Go(func() { tunnel.Run(n.ctx) })
	return nil
}
