package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type bridgeHandler struct{ reg *Registry }

func (h bridgeHandler) Handle(_ string, f ipc.Frame) ([]ipc.Frame, error) {
	if f.Type != ipc.TypeRPC {
		return nil, fmt.Errorf("unexpected frame %d", f.Type)
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: h.reg.Handle(context.Background(), f.Payload)}}, nil
}

// The daemon hands TypeRPC payloads to the registry and writes the answer back
// on the same frame type; a mismatch here would strand every client call.
func TestBridgeOverIPC(t *testing.T) {
	reg := NewRegistry()
	reg.Register(protocol.MethodPing, func(context.Context, json.RawMessage) (any, error) {
		return map[string]bool{"pong": true}, nil
	})
	sock := filepath.Join(t.TempDir(), "d.sock")
	srv, err := ipc.Listen(sock, bridgeHandler{reg: reg})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	req := []byte(`{"id":"1","method":"ping","params":null}`)
	if err := client.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: req}); err != nil {
		t.Fatal(err)
	}

	f, err := client.Read()
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != ipc.TypeRPC {
		t.Fatalf("got frame type %d", f.Type)
	}
	var resp protocol.Response
	if err := json.Unmarshal(f.Payload, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != nil {
		t.Fatalf("rpc error %+v", resp.Error)
	}
}
