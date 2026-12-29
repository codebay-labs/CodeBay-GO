package relay

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Server forwards opaque encrypted byte streams from phones to registered
// desktop tunnels over outbound WebSockets. It stores no conversation data and
// cannot inspect TLS payloads: HTTP requests, headers, pairing codes, tokens,
// messages and attachments all travel inside the phone-to-desktop TLS 1.3
// session.
type Server struct {
	Key      string
	upgrader websocket.Upgrader

	mu         sync.Mutex
	desktops   map[string]*desktopConn
	streams    map[uint64]*phoneStream
	nextStream uint64
}

type desktopConn struct {
	conn   *websocket.Conn
	target string
	write  sync.Mutex
}

type phoneStream struct {
	id        uint64
	dc        *desktopConn
	conn      *websocket.Conn
	out       chan []byte
	done      chan struct{}
	drain     chan struct{}
	drainOnce sync.Once
	once      sync.Once
}

func (ps *phoneStream) close() {
	ps.once.Do(func() {
		close(ps.done)
		_ = ps.conn.Close()
	})
}

// drainAndClose flushes already-forwarded desktop frames before closing the
// phone socket, so a graceful Connection: close response is never truncated.
func (ps *phoneStream) drainAndClose() {
	ps.drainOnce.Do(func() { close(ps.drain) })
}

// NewServer creates a relay server that authenticates desktops with key.
func NewServer(key string) *Server {
	return &Server{
		Key:      key,
		upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		desktops: make(map[string]*desktopConn),
		streams:  make(map[uint64]*phoneStream),
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case r.URL.Path == "/healthz":
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	case r.URL.Path == "/ws":
		s.serveWS(w, r)
	case strings.HasPrefix(r.URL.Path, "/r/"):
		s.serveRelayPath(w, r)
	default:
		http.NotFound(w, r)
	}
}

func parseRelayPath(path string) (target, tail string, ok bool) {
	rest := strings.TrimPrefix(path, "/r/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return "", "", false
	}
	target = rest[:slash]
	if !validID(target) {
		return "", "", false
	}
	return target, rest[slash:], true
}

func (s *Server) serveRelayPath(w http.ResponseWriter, r *http.Request) {
	target, tail, ok := parseRelayPath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if tail == "/tunnel" {
		s.servePhone(w, r, target)
		return
	}
	// Version 1 forwarded plaintext HTTP through the relay. Never accept it.
	if tail == "/v1" || strings.HasPrefix(tail, "/v1/") {
		http.Error(w, "upgrade required: relay forwards only end-to-end encrypted streams", http.StatusUpgradeRequired)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) servePhone(w http.ResponseWriter, r *http.Request, target string) {
	if r.URL.RawQuery != "" {
		http.Error(w, "unexpected query", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	dc := s.desktops[target]
	s.mu.Unlock()
	if dc == nil {
		http.Error(w, "computer offline", http.StatusBadGateway)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(MaxStreamFrameBytes)
	_ = conn.SetReadDeadline(time.Now().Add(StreamLifetime))
	remote := remoteHost(r.RemoteAddr)
	ps := &phoneStream{
		dc:    dc,
		conn:  conn,
		out:   make(chan []byte, 32),
		done:  make(chan struct{}),
		drain: make(chan struct{}),
	}
	s.mu.Lock()
	s.nextStream++
	ps.id = s.nextStream
	if s.desktops[target] != dc {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	s.streams[ps.id] = ps
	s.mu.Unlock()

	writerDone := make(chan struct{})
	writeBinary := func(data []byte) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
			ps.close()
			return false
		}
		return true
	}
	go func() {
		defer close(writerDone)
		for {
			select {
			case data := <-ps.out:
				if !writeBinary(data) {
					return
				}
			case <-ps.drain:
				for {
					select {
					case data := <-ps.out:
						if !writeBinary(data) {
							return
						}
					default:
						_ = conn.WriteControl(websocket.CloseMessage,
							websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
							time.Now().Add(5*time.Second))
						ps.close()
						return
					}
				}
			case <-ps.done:
				return
			}
		}
	}()

	defer func() {
		s.removeStream(ps)
		ps.close()
		<-writerDone
		_ = dc.writeJSON(Frame{Type: "close", Stream: ps.id})
	}()

	if err := dc.writeJSON(Frame{Type: "open", Stream: ps.id, Remote: remote}); err != nil {
		return
	}
	for {
		_ = conn.SetReadDeadline(time.Now().Add(StreamLifetime))
		typ, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if typ != websocket.BinaryMessage || len(data) == 0 || len(data) > MaxStreamFrameBytes {
			return
		}
		if err := dc.writeBinary(encodeStreamFrame(ps.id, data)); err != nil {
			return
		}
	}
}

func (s *Server) removeStream(ps *phoneStream) {
	s.mu.Lock()
	if s.streams[ps.id] == ps {
		delete(s.streams, ps.id)
	}
	s.mu.Unlock()
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(MaxStreamFrameBytes + 8 + 1024)
	dc := &desktopConn{conn: conn}
	registered := false
	target := ""
	defer func() {
		_ = conn.Close()
		if registered {
			s.mu.Lock()
			if s.desktops[target] == dc {
				delete(s.desktops, target)
			}
			s.mu.Unlock()
			s.closeDesktopStreams(dc)
		}
	}()

	for {
		typ, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if !registered {
			if typ != websocket.TextMessage {
				return
			}
			var f Frame
			if err := jsonUnmarshal(raw, &f); err != nil || f.Type != "register" {
				_ = dc.writeJSON(Frame{Type: "error", Error: "invalid registration"})
				return
			}
			if s.Key == "" || subtle.ConstantTimeCompare([]byte(f.Key), []byte(s.Key)) != 1 || !validID(f.Target) {
				_ = dc.writeJSON(Frame{Type: "error", Error: "unauthorized"})
				return
			}
			if f.Protocol != TunnelProtocolVersion {
				_ = dc.writeJSON(Frame{Type: "error", Error: "upgrade_required"})
				return
			}
			target = f.Target
			dc.target = target
			s.mu.Lock()
			old := s.desktops[target]
			s.desktops[target] = dc
			s.mu.Unlock()
			if old != nil && old != dc {
				_ = old.conn.Close()
				s.closeDesktopStreams(old)
			}
			registered = true
			if err := dc.writeJSON(Frame{Type: "registered", Target: target, Protocol: TunnelProtocolVersion}); err != nil {
				return
			}
			continue
		}
		switch typ {
		case websocket.BinaryMessage:
			s.dispatchBinary(dc, raw)
		case websocket.TextMessage:
			var f Frame
			if err := jsonUnmarshal(raw, &f); err != nil {
				continue
			}
			if f.Type == "close" {
				s.closeDesktopStream(dc, f.Stream)
			}
		}
	}
}

func (s *Server) dispatchBinary(dc *desktopConn, raw []byte) {
	id, payload, ok := decodeStreamFrame(raw)
	if !ok || len(payload) > MaxStreamFrameBytes {
		return
	}
	s.mu.Lock()
	ps := s.streams[id]
	valid := ps != nil && ps.dc == dc
	s.mu.Unlock()
	if !valid {
		return
	}
	select {
	case ps.out <- payload:
	case <-ps.done:
	default:
		// Absorb brief bursts without permanently blocking other multiplexed streams.
		timer := time.NewTimer(500 * time.Millisecond)
		defer timer.Stop()
		select {
		case ps.out <- payload:
		case <-ps.done:
		case <-timer.C:
			ps.close()
		}
	}
}

func (s *Server) closeDesktopStream(dc *desktopConn, id uint64) {
	s.mu.Lock()
	ps := s.streams[id]
	if ps != nil && ps.dc == dc {
		delete(s.streams, id)
	} else {
		ps = nil
	}
	s.mu.Unlock()
	if ps != nil {
		ps.drainAndClose()
	}
}

func (s *Server) closeDesktopStreams(dc *desktopConn) {
	s.mu.Lock()
	var closeList []*phoneStream
	for id, ps := range s.streams {
		if ps.dc == dc {
			delete(s.streams, id)
			closeList = append(closeList, ps)
		}
	}
	s.mu.Unlock()
	for _, ps := range closeList {
		ps.close()
	}
}

func (dc *desktopConn) writeJSON(f Frame) error {
	raw, err := marshalFrame(f)
	if err != nil {
		return err
	}
	dc.write.Lock()
	defer dc.write.Unlock()
	_ = dc.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return dc.conn.WriteMessage(websocket.TextMessage, raw)
}

func (dc *desktopConn) writeBinary(frame []byte) error {
	dc.write.Lock()
	defer dc.write.Unlock()
	_ = dc.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return dc.conn.WriteMessage(websocket.BinaryMessage, frame)
}

func remoteHost(addr string) string {
	if host, _, err := splitHostPort(addr); err == nil {
		return host
	}
	return addr
}

func validID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func splitHostPort(addr string) (string, string, error) {
	i := strings.LastIndexByte(addr, ':')
	if i < 0 {
		return addr, "", nil
	}
	return addr[:i], addr[i+1:], nil
}
