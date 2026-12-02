package ipc

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"
)

// A browser cannot open a TCP socket, so a web client needs this transport. It
// authenticates during the HTTP upgrade, where a browser can actually put a
// token; requiring one again per frame would refuse every message.
func TestWebSocketCarriesFramesAfterTheUpgrade(t *testing.T) {
	srv, err := ListenWebSocket("127.0.0.1:0", "tok", echoHandler{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	raw, conn := dialUpgraded(t, listenAddr(srv), "tok", "http://localhost:5173")
	defer conn.Close()
	payload, _ := json.Marshal(map[string]any{"min": 1, "max": 2})
	if err := writeMaskedFrame(raw, TypeHello, payload); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	f, err := ReadFrame(conn)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	if f.Type != TypeHello {
		t.Fatalf("type = %d, want %d", f.Type, TypeHello)
	}
}

// The same refusals the TCP listener makes, but at the handshake instead.
func TestWebSocketRefusesBadCredentials(t *testing.T) {
	srv, err := ListenWebSocket("127.0.0.1:0", "tok", echoHandler{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	addr := listenAddr(srv)
	for _, tc := range []struct{ name, token, origin string }{
		{"no token", "", ""},
		{"wrong token", "nope", ""},
		{"foreign origin", "tok", "https://evil.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, conn := dialUpgraded(t, addr, tc.token, tc.origin); conn != nil {
				conn.Close()
				t.Fatal("the handshake was accepted")
			}
		})
	}
}

func listenAddr(srv *http.Server) string {
	if srv == nil {
		return ""
	}
	return srv.Addr
}

// dialUpgraded performs the handshake by hand: the standard library has no
// client, and this is the exact shape a browser sends.
// Returns the raw connection for writing frames by hand, and a wrapper for
// reading them: writing through the wrapper would frame them twice.
func dialUpgraded(t *testing.T, addr, token, origin string) (net.Conn, net.Conn) {
	t.Helper()
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	path := "/ws"
	if token != "" {
		path += "?token=" + token
	}
	req := "GET " + path + " HTTP/1.1\r\nHost: " + addr +
		"\r\nUpgrade: websocket\r\nConnection: Upgrade" +
		"\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==" +
		"\r\nSec-WebSocket-Version: 13\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	if _, err := raw.Write([]byte(req + "\r\n")); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(raw)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A 101 hands the connection over: reading its body would take the socket
	// with it, so only a refused handshake closes anything here.
	if response.StatusCode != http.StatusSwitchingProtocols {
		_ = response.Body.Close()
		raw.Close()
		return nil, nil
	}
	return raw, newWebSocketConn(raw, reader)
}

// writeMaskedFrame is what a browser sends: every client frame is masked.
func writeMaskedFrame(conn net.Conn, frameType Type, payload []byte) error {
	body := encode(Frame{Type: frameType, Payload: payload})
	mask := []byte{1, 2, 3, 4}
	header := []byte{0x82}
	switch size := len(body); {
	case size < 126:
		header = append(header, byte(0x80|size))
	case size <= 0xFFFF:
		header = append(header, 0x80|126, byte(size>>8), byte(size))
	default:
		header = append(header, 0x80|127)
		for shift := 56; shift >= 0; shift -= 8 {
			header = append(header, byte(size>>shift))
		}
	}
	header = append(header, mask...)
	masked := make([]byte, len(body))
	for i, b := range body {
		masked[i] = b ^ mask[i%4]
	}
	if _, err := conn.Write(header); err != nil {
		return err
	}
	_, err := conn.Write(masked)
	return err
}

// TestDialWebSocketCarriesFrames proves the client dial speaks the same frames
// as the socket path: a HELLO goes out masked and the echo comes back whole.
func TestDialWebSocketCarriesFrames(t *testing.T) {
	srv, err := ListenWebSocket("127.0.0.1:0", "tok", echoHandler{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	conn, err := DialWebSocket(listenAddr(srv), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	payload, _ := json.Marshal(map[string]any{"min": 1, "max": 2})
	if err := WriteFrame(conn, Frame{Type: TypeHello, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	f, err := ReadFrame(conn)
	if err != nil {
		t.Fatalf("reading the echo: %v", err)
	}
	if f.Type != TypeHello || string(f.Payload) != string(payload) {
		t.Fatalf("echo = %d %s, want %d %s", f.Type, f.Payload, TypeHello, payload)
	}
	if _, err := DialWebSocket(listenAddr(srv), "nope"); err == nil {
		t.Fatal("a wrong token was accepted")
	}
}
