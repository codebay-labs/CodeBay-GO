package chatbridge

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type recordedIPCCall struct {
	Method string
	Params map[string]json.RawMessage
}

type fakeIPC struct {
	mu      sync.Mutex
	calls   []recordedIPCCall
	respond func(method string, params json.RawMessage) (any, error)
	srv     *ipc.Server
	socket  string
}

func newFakeIPC(t *testing.T, respond func(method string, params json.RawMessage) (any, error)) *fakeIPC {
	t.Helper()
	dir, err := os.MkdirTemp("", "cbt-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	sock := filepath.Join(dir, "daemon.sock")
	f := &fakeIPC{respond: respond, socket: sock}
	srv, err := ipc.Listen(sock, f)
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("ipc.Listen: %v", err)
	}
	f.srv = srv
	t.Cleanup(func() {
		srv.Close()
		_ = os.RemoveAll(dir)
	})
	return f
}

func (f *fakeIPC) Handle(_ string, frame ipc.Frame) ([]ipc.Frame, error) {
	if frame.Type != ipc.TypeRPC {
		return nil, fmt.Errorf("unexpected frame type %d", frame.Type)
	}
	req, err := protocol.DecodeRequest(frame.Payload)
	if err != nil {
		return nil, err
	}
	var params map[string]json.RawMessage
	if len(req.Params) > 0 && string(req.Params) != "null" {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	f.calls = append(f.calls, recordedIPCCall{Method: req.Method, Params: params})
	f.mu.Unlock()
	result, err := f.respond(req.Method, req.Params)
	payload := protocol.EncodeResponse(req.ID, result, err)
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: payload}}, nil
}

func (f *fakeIPC) Calls() []recordedIPCCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedIPCCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeIPC) Count(method string) int {
	n := 0
	for _, c := range f.Calls() {
		if c.Method == method {
			n++
		}
	}
	return n
}

func decodeParam(t *testing.T, call recordedIPCCall, key string, out any) {
	t.Helper()
	raw, ok := call.Params[key]
	if !ok {
		t.Fatalf("%s missing param %q: %#v", call.Method, key, call.Params)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s param %q: %v", call.Method, key, err)
	}
}

func paramKeys(call recordedIPCCall) map[string]bool {
	out := make(map[string]bool, len(call.Params))
	for k := range call.Params {
		out[k] = true
	}
	return out
}
