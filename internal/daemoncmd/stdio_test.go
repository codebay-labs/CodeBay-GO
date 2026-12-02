package daemoncmd

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type stdioFake struct{}

func (stdioFake) Handle(_ string, f ipc.Frame) ([]ipc.Frame, error) {
	if f.Type == ipc.TypeHello {
		welcome, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: welcome}}, nil
	}
	if f.Type != ipc.TypeRPC {
		return nil, nil
	}
	var req protocol.Request
	if err := json.Unmarshal(f.Payload, &req); err != nil {
		return nil, nil
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, map[string]any{"echo": req.Method}, nil)}}, nil
}

// TestRunStdioProxy proves the exec-channel proxy carries the handshake and an
// RPC round trip between a byte stream and the daemon socket.
func TestRunStdioProxy(t *testing.T) {
	socket := t.TempDir() + "/d.sock"
	listener, err := ipc.Listen(socket, stdioFake{})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	clientConn, proxyConn := net.Pipe()
	go RunStdio(socket, proxyConn, proxyConn)
	defer clientConn.Close()
	_ = clientConn.SetDeadline(time.Now().Add(5 * time.Second))
	hello, _ := json.Marshal(map[string]uint8{"min": ipc.ProtocolVersion, "max": ipc.ProtocolVersion})
	if err := ipc.WriteFrame(clientConn, ipc.Frame{Type: ipc.TypeHello, Payload: hello}); err != nil {
		t.Fatal(err)
	}
	welcome, err := ipc.ReadFrame(clientConn)
	if err != nil || welcome.Type != ipc.TypeWelcome {
		t.Fatalf("welcome: %v %d", err, welcome.Type)
	}
	body, _ := json.Marshal(map[string]any{"id": "1", "method": "ping.test"})
	if err := ipc.WriteFrame(clientConn, ipc.Frame{Type: ipc.TypeRPC, Payload: body}); err != nil {
		t.Fatal(err)
	}
	reply, err := ipc.ReadFrame(clientConn)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(reply.Payload, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Result["echo"] != "ping.test" {
		t.Fatalf("echo = %v", resp.Result)
	}
}
