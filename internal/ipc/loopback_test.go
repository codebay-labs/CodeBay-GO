package ipc

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// The loopback listener exists for clients that are not processes on this
// machine, so the token is what stands between a web page and the PTYs.
func TestLoopbackNeedsTheToken(t *testing.T) {
	srv, err := ListenLoopback("127.0.0.1:0", "s3cret", echoHandler{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	addr := srv.ln.Addr().String()
	// No token: refused.
	if _, err := helloOverTCP(t, addr, map[string]any{"min": 1, "max": 2}); err == nil {
		t.Fatal("a connection without a token was served")
	}
	// Wrong token: refused.
	if _, err := helloOverTCP(t, addr,
		map[string]any{"min": 1, "max": 2, "token": "wrong"}); err == nil {
		t.Fatal("a wrong token was served")
	}
	// The right token: served.
	if _, err := helloOverTCP(t, addr,
		map[string]any{"min": 1, "max": 2, "token": "s3cret"}); err != nil {
		t.Fatalf("the token was refused: %v", err)
	}
}

// A page on another site cannot read the token, but it can still open a socket,
// so an unexpected Origin is refused even with a valid one.
func TestLoopbackRefusesAForeignOrigin(t *testing.T) {
	srv, err := ListenLoopback("127.0.0.1:0", "tok", echoHandler{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	addr := srv.ln.Addr().String()

	if _, err := helloOverTCP(t, addr, map[string]any{
		"min": 1, "max": 2, "token": "tok", "origin": "https://evil.example",
	}); err == nil {
		t.Fatal("a foreign origin was served")
	}
	if _, err := helloOverTCP(t, addr, map[string]any{
		"min": 1, "max": 2, "token": "tok", "origin": "http://localhost:5173",
	}); err != nil {
		t.Fatalf("a loopback origin was refused: %v", err)
	}
}

// Binding anything but loopback would put the daemon on the network.
func TestLoopbackRefusesANonLoopbackAddress(t *testing.T) {
	if _, err := ListenLoopback("0.0.0.0:0", "tok", echoHandler{}); !errors.Is(err, errNotLoopback) {
		t.Fatalf("err = %v, want errNotLoopback", err)
	}
}

// The token is a credential, so the file it lives in is 0600 and stable across
// reads: a second start must not invalidate the first client's token.
func TestLoadTokenIsStableAndPrivate(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) < 32 {
		t.Fatalf("token is %d chars, want at least 32", len(first))
	}
	second, err := LoadToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("the token changed between reads")
	}
	info, err := os.Stat(filepath.Join(dir, TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("token file is %o, want 600", perm)
	}
}

// originAllowed ignores the port: a dev server is still localhost.
func TestOriginAllowed(t *testing.T) {
	for _, ok := range []string{"http://localhost", "http://localhost:5173", "https://127.0.0.1:8443"} {
		if !originAllowed(ok) {
			t.Errorf("%q was refused", ok)
		}
	}
	for _, bad := range []string{"http://localhost.evil.com", "https://example.com", "null"} {
		if originAllowed(bad) {
			t.Errorf("%q was allowed", bad)
		}
	}
}

// helloOverTCP sends one HELLO and reports whether the daemon answered with a
// frame rather than closing the connection.
func helloOverTCP(t *testing.T, addr string, body map[string]any) (Frame, error) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	payload, _ := json.Marshal(body)
	if _, err := conn.Write(encode(Frame{Type: TypeHello, Payload: payload})); err != nil {
		return Frame{}, err
	}
	return ReadFrame(conn)
}
