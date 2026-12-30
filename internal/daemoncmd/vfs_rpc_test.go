package daemoncmd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func vfsRPC(t *testing.T, h *handler, ctx context.Context, method string, params any) (json.RawMessage, *protocol.Error) {
	t.Helper()
	req := map[string]any{"id": 1, "method": method}
	if params != nil {
		req["params"] = params
	}
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	raw := h.rpc.Handle(ctx, payload)
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return env.Result, env.Error
}

// TestVFSRPCsDeclaredLocalOnly verifies every vfs.* method declares metadata
// and rejects non-local callers with local_only.
func TestVFSRPCsDeclaredLocalOnly(t *testing.T) {
	h := newMetaTestHandler(t)
	t.Cleanup(h.runShutdownHooks)
	if h.metaErr != nil {
		t.Fatalf("metaErr = %v", h.metaErr)
	}
	methods := []string{
		protocol.MethodVFSMount,
		protocol.MethodVFSUnmount,
		protocol.MethodVFSRemount,
		protocol.MethodVFSList,
		protocol.MethodVFSStatus,
	}
	local := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	paired := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: "dev-1",
		Scopes:   protocol.DefaultMobileScopes(),
		ScopeRev: 1,
	})
	for _, method := range methods {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || !meta.Declared || !meta.LocalOnly {
			t.Fatalf("%s meta = %+v ok=%v, want declared local-only", method, meta, ok)
		}
		if _, perr := vfsRPC(t, h, paired, method, map[string]any{}); perr == nil || perr.Code != protocol.CodeLocalOnly {
			t.Fatalf("%s paired caller err = %v, want local_only", method, perr)
		}
	}
	// A local caller reaches the handlers.
	res, perr := vfsRPC(t, h, local, protocol.MethodVFSList, map[string]any{})
	if perr != nil {
		t.Fatalf("vfs.list error = %v", perr)
	}
	var list protocol.VFSListResult
	if err := json.Unmarshal(res, &list); err != nil || len(list.Mounts) != 0 {
		t.Fatalf("vfs.list = %s (%v), want empty list", res, err)
	}
}

// TestVFSRPCValidationAndUnmount covers input validation and idempotent
// unmount without touching SSH.
func TestVFSRPCValidationAndUnmount(t *testing.T) {
	h := newMetaTestHandler(t)
	t.Cleanup(h.runShutdownHooks)
	local := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})

	if _, perr := vfsRPC(t, h, local, protocol.MethodVFSMount, map[string]any{"project_id": "p1"}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("vfs.mount missing host err = %v, want invalid_params", perr)
	}
	if _, perr := vfsRPC(t, h, local, protocol.MethodVFSStatus, map[string]any{"project_id": "../bad"}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("vfs.status bad id err = %v, want invalid_params", perr)
	}
	res, perr := vfsRPC(t, h, local, protocol.MethodVFSStatus, map[string]any{"project_id": "demo"})
	if perr != nil {
		t.Fatalf("vfs.status err = %v", perr)
	}
	var st protocol.VFSStatus
	if err := json.Unmarshal(res, &st); err != nil || st.State != protocol.VFSStateUnmounted {
		t.Fatalf("vfs.status = %s, want unmounted", res)
	}
	res, perr = vfsRPC(t, h, local, protocol.MethodVFSUnmount, map[string]any{"project_id": "demo"})
	if perr != nil {
		t.Fatalf("vfs.unmount err = %v", perr)
	}
	var ack map[string]any
	if err := json.Unmarshal(res, &ack); err != nil || ack["unmounted"] != true {
		t.Fatalf("vfs.unmount = %s, want unmounted ack", res)
	}
}
