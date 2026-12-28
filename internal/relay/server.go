package relay

import (
	"crypto/subtle"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// MaxBodyBytes bounds request and response bodies relayed through the tunnel.
	MaxBodyBytes = 6 << 20
	// RequestTimeout bounds one relayed HTTP request.
	RequestTimeout = 25 * time.Second
)

// Server forwards HTTP requests from phones to registered desktop tunnels over
// outbound WebSockets. It stores no conversation data and keeps requests only
// in memory while in flight.
type Server struct {
	Key      string
	upgrader websocket.Upgrader

	mu        sync.Mutex
	desktops  map[string]*desktopConn
	nextReqID uint64
	pending   map[uint64]chan Frame
}

type desktopConn struct {
	conn   *websocket.Conn
	target string
	write  sync.Mutex
}

// NewServer creates a relay server that authenticates desktops with key.
func NewServer(key string) *Server {
	return &Server{
		Key:      key,
		upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		desktops: make(map[string]*desktopConn),
		pending:  make(map[uint64]chan Frame),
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
		s.serveRelayHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(MaxBodyBytes * 2)
	var target string
	dc := &desktopConn{conn: conn}
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var f Frame
		if err := jsonUnmarshal(raw, &f); err != nil {
			continue
		}
		switch f.Type {
		case "register":
			if s.Key == "" || subtle.ConstantTimeCompare([]byte(f.Key), []byte(s.Key)) != 1 || !validID(f.Target) {
				_ = dc.writeJSON(Frame{Type: "error", Error: "unauthorized"})
				_ = conn.Close()
				return
			}
			target = f.Target
			dc.target = target
			s.mu.Lock()
			if old := s.desktops[target]; old != nil && old != dc {
				_ = old.conn.Close()
			}
			s.desktops[target] = dc
			s.mu.Unlock()
			_ = dc.writeJSON(Frame{Type: "registered", Target: target})
		case "response":
			s.mu.Lock()
			ch := s.pending[f.ReqID]
			delete(s.pending, f.ReqID)
			s.mu.Unlock()
			if ch != nil {
				select {
				case ch <- f:
				default:
				}
			}
		}
	}
	if target != "" {
		s.mu.Lock()
		if s.desktops[target] == dc {
			delete(s.desktops, target)
		}
		s.mu.Unlock()
	}
	_ = conn.Close()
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

func (s *Server) serveRelayHTTP(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/r/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		http.NotFound(w, r)
		return
	}
	target := rest[:slash]
	if !validID(target) {
		http.NotFound(w, r)
		return
	}
	path := rest[slash:]
	if !strings.HasPrefix(path, "/v1/") {
		http.NotFound(w, r)
		return
	}
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	s.mu.Lock()
	dc := s.desktops[target]
	if dc == nil {
		s.mu.Unlock()
		http.Error(w, "computer offline", http.StatusBadGateway)
		return
	}
	s.nextReqID++
	reqID := s.nextReqID
	ch := make(chan Frame, 1)
	s.pending[reqID] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, reqID)
		s.mu.Unlock()
	}()

	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
	if err != nil || len(body) > MaxBodyBytes {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	headers := make(map[string]string)
	for _, name := range []string{"Authorization", "Content-Type", "Cache-Control", "Accept"} {
		if v := r.Header.Get(name); v != "" {
			headers[name] = v
		}
	}
	remote := r.RemoteAddr
	if host, _, err := splitHostPort(remote); err == nil {
		remote = host
	}
	f := Frame{
		Type:    "request",
		ReqID:   reqID,
		Method:  r.Method,
		Path:    path,
		Headers: headers,
		Body:    base64.StdEncoding.EncodeToString(body),
		Remote:  remote,
	}
	if err := dc.writeJSON(f); err != nil {
		http.Error(w, "computer offline", http.StatusBadGateway)
		return
	}
	select {
	case resp := <-ch:
		if resp.Error != "" {
			http.Error(w, "tunnel error", http.StatusBadGateway)
			return
		}
		for name, value := range resp.Headers {
			if strings.EqualFold(name, "Content-Type") || strings.EqualFold(name, "Cache-Control") || strings.EqualFold(name, "WWW-Authenticate") {
				w.Header().Set(name, value)
			}
		}
		payload, err := base64.StdEncoding.DecodeString(resp.Body)
		if err != nil {
			http.Error(w, "tunnel error", http.StatusBadGateway)
			return
		}
		status := resp.Status
		if status == 0 {
			status = http.StatusBadGateway
		}
		w.WriteHeader(status)
		_, _ = w.Write(payload)
	case <-time.After(RequestTimeout):
		http.Error(w, "computer timeout", http.StatusGatewayTimeout)
	case <-r.Context().Done():
	}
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
