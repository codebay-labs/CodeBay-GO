package ipc

import (
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
)

// Handler answers one frame. Returning nil frames is a valid no-op.
type Handler interface {
	Handle(from string, f Frame) ([]Frame, error)
}

// Conn is one accepted socket. Send queues a frame for that client alone, blocks
// while its queue is full, and returns false once the socket is gone.
type Conn struct {
	ID   string
	Send func(Frame) bool
}

// Connector is an optional Handler that pushes frames nobody asked for: the
// server opens one Conn per socket and closes it when the socket goes away.
type Connector interface {
	Open(c Conn) (close func())
}

// sendQueue bounds how far one client may fall behind; frames beyond it are
// dropped rather than stalling the reader.
const sendQueue = 256

type peer struct {
	id     string
	conn   net.Conn
	out    chan []byte
	closed chan struct{}
	once   sync.Once
}

func newPeer(id string, conn net.Conn) *peer {
	p := &peer{id: id, conn: conn, out: make(chan []byte, sendQueue), closed: make(chan struct{})}
	go p.writeLoop()
	return p
}

// writeLoop owns every write to the socket: frames encoded by several
// goroutines must not interleave on the wire.
func (p *peer) writeLoop() {
	for {
		select {
		case b := <-p.out:
			if _, err := p.conn.Write(b); err != nil {
				p.close()
				return
			}
		case <-p.closed:
			return
		}
	}
}

// send blocks the caller's connection goroutine until the queue has room.
func (p *peer) send(b []byte) bool {
	select {
	case p.out <- b:
		return true
	case <-p.closed:
		return false
	}
}

// enqueue drops the frame when the queue is full: a slow client must never
// stall the PTY pump that produced it.
func (p *peer) enqueue(b []byte) bool {
	select {
	case p.out <- b:
		return true
	case <-p.closed:
		return false
	default:
		return false
	}
}

func (p *peer) close() {
	p.once.Do(func() {
		close(p.closed)
		_ = p.conn.Close()
	})
}

type Server struct {
	ln    net.Listener
	h     Handler
	mu    sync.Mutex
	peers map[*peer]struct{}
	seq   atomic.Uint64
	// token is empty for a UDS listener, whose socket permissions are the
	// credential; a loopback listener always sets it.
	token string
	// upgraded marks a WebSocket listener, whose clients authenticated during the
	// HTTP upgrade rather than in a frame.
	upgraded bool
}

// Listen removes a stale socket file first: the flock already proved we are the
// only daemon, so anything at this path is a crash leftover and bind would fail
// on it.
func Listen(sock string, h Handler) (*Server, error) {
	if err := os.Remove(sock); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	s := &Server{ln: ln, h: h, peers: map[*peer]struct{}{}}
	go s.accept()
	return s, nil
}

// sendFrame is the only way out. A payload past the frame limit cannot be framed,
// and a short header would desynchronise the peer instead of failing one message,
// so it becomes an error the peer can read.
func sendFrame(p *peer, f Frame) bool {
	if len(f.Payload) > MaxPayload {
		f = Frame{Type: TypeError, Payload: []byte("ipc: payload too large")}
	}
	return p.send(encode(f))
}

func (s *Server) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		p := newPeer("c"+strconv.FormatUint(s.seq.Add(1), 10), conn)
		s.mu.Lock()
		s.peers[p] = struct{}{}
		s.mu.Unlock()
		go s.serve(p)
	}
}

func (s *Server) serve(p *peer) {
	conn := Conn{ID: p.id, Send: func(f Frame) bool { return sendFrame(p, f) }}
	closeFn := func() {}
	if c, ok := s.h.(Connector); ok {
		if fn := c.Open(conn); fn != nil {
			closeFn = fn
		}
	}
	defer func() {
		closeFn()
		s.mu.Lock()
		delete(s.peers, p)
		s.mu.Unlock()
		p.close()
	}()
	for {
		f, err := ReadFrame(p.conn)
		if err != nil {
			return
		}
		// A loopback connection has to prove itself before any method runs. The
		// check is per frame, so a refused client cannot slide one in later.
		if err := s.authorize(f); err != nil {
			_ = sendFrame(p, Frame{Type: TypeError, Payload: []byte(err.Error())})
			return
		}
		out, err := s.h.Handle(conn.ID, f)
		if err != nil {
			if !sendFrame(p, Frame{Type: TypeError, Payload: []byte(err.Error())}) {
				return
			}
			continue
		}
		for _, o := range out {
			if !sendFrame(p, o) {
				return
			}
		}
	}
}

// Broadcast pushes a frame to every connected client, dropping the ones that
// cannot keep up: a slow reader must never stall the PTY.
func (s *Server) Broadcast(f Frame) {
	b := encode(f)
	s.mu.Lock()
	peers := make([]*peer, 0, len(s.peers))
	for p := range s.peers {
		peers = append(peers, p)
	}
	s.mu.Unlock()
	for _, p := range peers {
		p.enqueue(b)
	}
}

func (s *Server) Close() {
	_ = s.ln.Close()
	s.mu.Lock()
	for p := range s.peers {
		p.close()
	}
	s.mu.Unlock()
}
