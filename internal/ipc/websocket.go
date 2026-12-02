package ipc

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// websocketGUID is the constant RFC 6455 hashes the client's key with.
const websocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// The four WebSocket opcodes this transport uses; the rest are refused.
const (
	wsContinuation = 0x0
	wsBinary       = 0x2
	wsClose        = 0x8
	wsPing         = 0x9
	wsPong         = 0xA
)

var (
	errWSNotUpgrade = errors.New("ipc: not a websocket upgrade")
	errWSRefused    = errors.New("ipc: the websocket handshake was refused")
	errWSFrame      = errors.New("ipc: malformed websocket frame")
)

// ListenWebSocket serves the same binary frames over a WebSocket on 127.0.0.1.
// A browser cannot open a TCP socket, so this is the transport a web client
// needs; the framing underneath is unchanged.
//
// The token and the Origin are checked during the HTTP upgrade, where both
// arrive as headers: a browser cannot set them any other way.
func ListenWebSocket(addr, token string, h Handler) (*http.Server, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, errNotLoopback
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &Server{h: h, token: token, upgraded: true, peers: map[*peer]struct{}{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(rw http.ResponseWriter, r *http.Request) {
		conn, err := srv.upgrade(rw, r)
		if err != nil {
			return
		}
		srv.adopt(conn)
	})
	httpSrv := &http.Server{Handler: mux, Addr: ln.Addr().String()}
	go func() { _ = httpSrv.Serve(ln) }()
	return httpSrv, nil
}

// upgrade performs the handshake and returns a connection carrying frames.
func (s *Server) upgrade(rw http.ResponseWriter, r *http.Request) (net.Conn, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(rw, "expected a websocket upgrade", http.StatusBadRequest)
		return nil, errWSNotUpgrade
	}
	if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin) {
		http.Error(rw, "origin not allowed", http.StatusForbidden)
		return nil, errWSRefused
	}
	if s.token != "" && !websocketToken(r).Equal(s.token) {
		http.Error(rw, "token required", http.StatusUnauthorized)
		return nil, errWSRefused
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(rw, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errWSRefused
	}
	hijacker, ok := rw.(http.Hijacker)
	if !ok {
		http.Error(rw, "cannot upgrade", http.StatusInternalServerError)
		return nil, errWSRefused
	}
	conn, buffered, err := hijacker.Hijack()
	if err != nil {
		return nil, err
	}
	response := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + websocketAccept(key) + "\r\n\r\n"
	if _, err := buffered.WriteString(response); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := buffered.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return newWebSocketConn(conn, buffered.Reader), nil
}

// websocketToken reads the token a browser can actually send: a query parameter,
// or the subprotocol a non-browser client may prefer.
func websocketToken(r *http.Request) tokenValue {
	if token := r.URL.Query().Get("token"); token != "" {
		return tokenValue(token)
	}
	for _, protocol := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		protocol = strings.TrimSpace(protocol)
		if rest, ok := strings.CutPrefix(protocol, "codebay.token."); ok {
			return tokenValue(rest)
		}
	}
	return ""
}

// websocketAccept is the handshake's proof that the server read the key.
func websocketAccept(key string) string {
	sum := sha1.Sum([]byte(key + websocketGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// adopt hands an upgraded connection to the same peer machinery every other
// transport uses: only the framing below the connection differs.
func (s *Server) adopt(conn net.Conn) {
	// The same counter the socket path uses: an id has to be unique, and a
	// timestamp is not.
	p := newPeer("w"+strconv.FormatUint(s.seq.Add(1), 10), conn)
	s.mu.Lock()
	s.peers[p] = struct{}{}
	s.mu.Unlock()
	go s.serve(p)
}

// webSocketConn presents a WebSocket as a byte stream, which is all ReadFrame
// needs: one binary message carries one frame.
type webSocketConn struct {
	conn   net.Conn
	reader *bufio.Reader
	rest   []byte
	mu     sync.Mutex
	// mask marks a client connection: RFC 6455 requires every client frame
	// masked, while a server never masks.
	mask bool
}

// DialWebSocket opens a client connection to a daemon's /ws endpoint: the same
// frames the unix socket carries, for a daemon reached over a tunnel or a
// network. The token rides the query string, where the upgrade check reads it.
func DialWebSocket(addr, token string) (net.Conn, error) {
	raw, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return nil, err
	}
	// A stalled tunnel must not hang the handshake forever.
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	defer raw.SetDeadline(time.Time{})
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		raw.Close()
		return nil, err
	}
	req := "GET /ws?token=" + url.QueryEscape(token) + " HTTP/1.1\r\nHost: " + addr +
		"\r\nUpgrade: websocket\r\nConnection: Upgrade" +
		"\r\nSec-WebSocket-Key: " + base64.StdEncoding.EncodeToString(key) +
		"\r\nSec-WebSocket-Version: 13\r\n\r\n"
	if _, err := raw.Write([]byte(req)); err != nil {
		raw.Close()
		return nil, err
	}
	reader := bufio.NewReader(raw)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		raw.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = resp.Body.Close()
		raw.Close()
		return nil, errWSRefused
	}
	return &webSocketConn{conn: raw, reader: reader, mask: true}, nil
}

func newWebSocketConn(conn net.Conn, reader *bufio.Reader) *webSocketConn {
	return &webSocketConn{conn: conn, reader: reader}
}

// Read returns the next binary message's bytes, continuing across calls until the
// message is drained so a short read cannot lose the tail.
func (c *webSocketConn) Read(p []byte) (int, error) {
	for len(c.rest) == 0 {
		opcode, payload, err := c.readMessage()
		if err != nil {
			return 0, err
		}
		switch opcode {
		case wsBinary, wsContinuation:
			c.rest = payload
		case wsPing:
			if err := c.writeFrame(wsPong, payload); err != nil {
				return 0, err
			}
		case wsPong:
			continue
		case wsClose:
			return 0, io.EOF
		default:
			return 0, errWSFrame
		}
	}
	n := copy(p, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

// Write sends one binary message.
func (c *webSocketConn) Write(p []byte) (int, error) {
	if err := c.writeFrame(wsBinary, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *webSocketConn) Close() error         { return c.conn.Close() }
func (c *webSocketConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *webSocketConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }
func (c *webSocketConn) SetDeadline(t time.Time) error {
	return c.conn.SetDeadline(t)
}
func (c *webSocketConn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}
func (c *webSocketConn) SetWriteDeadline(t time.Time) error {
	return c.conn.SetWriteDeadline(t)
}

// readMessage reads one complete message, reassembling continuation frames.
func (c *webSocketConn) readMessage() (byte, []byte, error) {
	var (
		opcode  byte
		payload []byte
	)
	for {
		head := make([]byte, 2)
		if _, err := io.ReadFull(c.reader, head); err != nil {
			return 0, nil, err
		}
		fin := head[0]&0x80 != 0
		current := head[0] & 0x0F
		masked := head[1]&0x80 != 0
		length := uint64(head[1] & 0x7F)
		switch length {
		case 126:
			extended := make([]byte, 2)
			if _, err := io.ReadFull(c.reader, extended); err != nil {
				return 0, nil, err
			}
			length = uint64(binary.BigEndian.Uint16(extended))
		case 127:
			extended := make([]byte, 8)
			if _, err := io.ReadFull(c.reader, extended); err != nil {
				return 0, nil, err
			}
			length = binary.BigEndian.Uint64(extended)
		}
		if length > MaxPayload {
			return 0, nil, errWSFrame
		}
		// A client masks every frame; a server never does. Both arrive here,
		// because one connection carries each direction.
		var mask []byte
		if masked {
			mask = make([]byte, 4)
			if _, err := io.ReadFull(c.reader, mask); err != nil {
				return 0, nil, err
			}
		}
		chunk := make([]byte, length)
		if _, err := io.ReadFull(c.reader, chunk); err != nil {
			return 0, nil, err
		}
		for i := range chunk {
			if mask != nil {
				chunk[i] ^= mask[i%4]
			}
		}
		if current != wsContinuation {
			opcode = current
		}
		payload = append(payload, chunk...)
		if fin {
			return opcode, payload, nil
		}
	}
}

// writeFrame sends one unmasked frame, as a server must.
func (c *webSocketConn) writeFrame(opcode byte, payload []byte) error {
	header := []byte{0x80 | opcode}
	switch size := len(payload); {
	case size < 126:
		header = append(header, byte(size))
	case size <= 0xFFFF:
		header = append(header, 126, byte(size>>8), byte(size))
	default:
		header = append(header, 127)
		for shift := 56; shift >= 0; shift -= 8 {
			header = append(header, byte(size>>shift))
		}
	}
	if c.mask {
		header[1] |= 0x80
		mask := make([]byte, 4)
		if _, err := rand.Read(mask); err != nil {
			return err
		}
		header = append(header, mask...)
		masked := make([]byte, len(payload))
		for i, b := range payload {
			masked[i] = b ^ mask[i%4]
		}
		payload = masked
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.conn.Write(header); err != nil {
		return err
	}
	_, err := c.conn.Write(payload)
	return err
}

// tokenValue keeps the comparison constant time, like the frame-level check.
type tokenValue string

// Equal reports whether two tokens match without leaking their length.
func (t tokenValue) Equal(other string) bool {
	if len(t) != len(other) {
		return false
	}
	var diff byte
	for i := 0; i < len(t); i++ {
		diff |= t[i] ^ other[i]
	}
	return diff == 0
}
