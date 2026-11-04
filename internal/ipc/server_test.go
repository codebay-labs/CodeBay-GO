package ipc

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type echoHandler struct{}

func (echoHandler) Handle(_ string, f Frame) ([]Frame, error) {
	return []Frame{{Type: f.Type, Payload: f.Payload}}, nil
}

func startServer(t *testing.T) (string, *Server) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "d.sock")
	srv, err := Listen(sock, echoHandler{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return sock, srv
}

func TestServerRoundTrip(t *testing.T) {
	sock, _ := startServer(t)
	c, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	out, err := c.Call(Frame{Type: TypeList, Payload: []byte("q")}, func(Type) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Type != TypeList || string(out[0].Payload) != "q" {
		t.Fatalf("got %+v", out)
	}
}

func TestSocketIsOwnerOnly(t *testing.T) {
	sock, _ := startServer(t)
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("socket mode = %o, want 600", got)
	}
}

func TestListenReplacesStaleSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	if err := os.WriteFile(sock, []byte("leftover"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, err := Listen(sock, echoHandler{})
	if err != nil {
		t.Fatalf("Listen on stale socket: %v", err)
	}
	srv.Close()
}

// A client that never reads must not stall a broadcast, which runs on the PTY
// pump goroutine.
func TestBroadcastDropsSlowClient(t *testing.T) {
	sock, srv := startServer(t)
	slow, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	done := make(chan struct{})
	go func() {
		for i := 0; i < sendQueue*4; i++ {
			srv.Broadcast(Frame{Type: TypeOutput, Payload: []byte("x")})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Broadcast blocked on a client that does not read")
	}
}

// pushHandler answers one frame and then pushes a second one nobody asked for,
// which is how the daemon streams session output.
type pushHandler struct {
	mu    sync.Mutex
	conns map[string]Conn
}

func (h *pushHandler) Open(c Conn) func() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns == nil {
		h.conns = map[string]Conn{}
	}
	h.conns[c.ID] = c
	return func() {
		h.mu.Lock()
		delete(h.conns, c.ID)
		h.mu.Unlock()
	}
}

func (h *pushHandler) Handle(from string, f Frame) ([]Frame, error) {
	h.mu.Lock()
	c := h.conns[from]
	h.mu.Unlock()
	if c.Send == nil || !c.Send(Frame{Type: TypeOutput, Payload: []byte("pushed")}) {
		return nil, nil
	}
	return []Frame{{Type: f.Type, Payload: []byte("reply")}}, nil
}

func TestConnectorPushesAfterReply(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	srv, err := Listen(sock, &pushHandler{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	c, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Send(Frame{Type: TypeAttach}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		typ  Type
		body string
	}{{TypeOutput, "pushed"}, {TypeAttach, "reply"}} {
		f, err := c.Read()
		if err != nil {
			t.Fatal(err)
		}
		if f.Type != want.typ || string(f.Payload) != want.body {
			t.Fatalf("got %d %q, want %d %q", f.Type, f.Payload, want.typ, want.body)
		}
	}
}

// A reader that is waiting for a frame must not hold up the writes that would
// produce one.
func TestClientSendsWhileAReaderWaits(t *testing.T) {
	sock, _ := startServer(t)
	c, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	read := make(chan struct{})
	go func() {
		_, _ = c.Read()
		close(read)
	}()
	time.Sleep(50 * time.Millisecond)
	sent := make(chan error, 1)
	go func() { sent <- c.Send(Frame{Type: TypeList}) }()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Send blocked behind a blocking Read")
	}
	select {
	case <-read:
	case <-time.After(2 * time.Second):
		t.Fatal("Read never returned")
	}
}
