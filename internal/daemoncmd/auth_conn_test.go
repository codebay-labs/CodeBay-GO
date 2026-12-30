package daemoncmd

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

func newRevocationTestHandler() *handler {
	return &handler{
		rpc:   rpc.NewRegistry(),
		hub:   rpc.NewHub(),
		conns: map[string]*connState{},
	}
}

func TestHandleScopeRevokedDisconnectsStaleConnectionsAndBroadcasts(t *testing.T) {
	h := newRevocationTestHandler()
	var closed []string
	h.RegisterDeviceConn("conn-old", "dev-1", 3, func() { closed = append(closed, "conn-old") })
	h.RegisterDeviceConn("conn-new", "dev-1", 4, func() { closed = append(closed, "conn-new") })
	h.RegisterDeviceConn("conn-other", "dev-2", 1, func() { closed = append(closed, "conn-other") })

	h.handleScopeRevoked("dev-1", 4)

	if !reflect.DeepEqual(closed, []string{"conn-old"}) {
		t.Fatalf("closed connections = %v, want [conn-old]", closed)
	}
	if len(h.evRing) != 1 {
		t.Fatalf("broadcast events = %d, want 1", len(h.evRing))
	}
	var ev protocol.Event
	if err := json.Unmarshal(h.evRing[0].body, &ev); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	if ev.Type != protocol.EventAuthScopeRevoked {
		t.Fatalf("event type = %q, want %q", ev.Type, protocol.EventAuthScopeRevoked)
	}
	var payload struct {
		DeviceID string `json:"device_id"`
		ScopeRev uint64 `json:"scope_rev"`
	}
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload.DeviceID != "dev-1" || payload.ScopeRev != 4 {
		t.Fatalf("payload = %+v, want dev-1 rev 4", payload)
	}
}

func TestUnpairRevokesAllConnectionsForDevice(t *testing.T) {
	h := newRevocationTestHandler()
	var closed []string
	h.RegisterDeviceConn("conn-a", "dev-1", 1, func() { closed = append(closed, "conn-a") })
	h.RegisterDeviceConn("conn-b", "dev-1", 9, func() { closed = append(closed, "conn-b") })
	h.RegisterDeviceConn("conn-c", "dev-2", 1, func() { closed = append(closed, "conn-c") })

	h.handleScopeRevoked("dev-1", 0)

	got := map[string]bool{}
	for _, id := range closed {
		got[id] = true
	}
	if !got["conn-a"] || !got["conn-b"] || got["conn-c"] {
		t.Fatalf("closed connections = %v, want conn-a and conn-b only", closed)
	}
	var ev protocol.Event
	if err := json.Unmarshal(h.evRing[0].body, &ev); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	var payload struct {
		DeviceID string `json:"device_id"`
		ScopeRev uint64 `json:"scope_rev"`
	}
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload.DeviceID != "dev-1" || payload.ScopeRev != 0 {
		t.Fatalf("payload = %+v, want dev-1 rev 0", payload)
	}
}

func TestRequireApprovalCallerScopes(t *testing.T) {
	h := newMetaTestHandler(t)
	ctx := context.Background()

	if err := h.requireApprovalCaller(ctx, nil); err == nil {
		t.Fatal("missing caller was allowed to approve")
	} else if pe, ok := err.(*protocol.Error); !ok || pe.Code != protocol.CodeUnauthorized {
		t.Fatalf("missing caller error = %v, want unauthorized", err)
	}

	local := protocol.WithCaller(ctx, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	if err := h.requireApprovalCaller(local, nil); err != nil {
		t.Fatalf("local caller approval rejected: %v", err)
	}

	chatOnly := protocol.WithCaller(ctx, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1", ScopeRev: 1,
		Scopes: protocol.DefaultMobileScopes(),
	})
	if err := h.requireApprovalCaller(chatOnly, nil); err == nil {
		t.Fatal("paired device without runtime:control was allowed to approve")
	} else if pe, ok := err.(*protocol.Error); !ok || pe.Code != protocol.CodeForbiddenScope {
		t.Fatalf("chat-only approval error = %v, want forbidden_scope", err)
	}

	controller := protocol.WithCaller(ctx, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1", ScopeRev: 1,
		Scopes: append(protocol.DefaultMobileScopes(), protocol.ScopeRuntimeControl),
	})
	// When the pending tool cannot be resolved locally (unknown session or no
	// request id), runtime:control alone must fail closed.
	unknownPending := json.RawMessage(`{"id":"session-without-local-record","request_id":7}`)
	for name, raw := range map[string]json.RawMessage{"nil params": nil, "unknown pending session": unknownPending} {
		if err := h.requireApprovalCaller(controller, raw); err == nil {
			t.Fatalf("%s: runtime:control-only paired device was allowed to approve without execution scopes", name)
		} else if pe, ok := err.(*protocol.Error); !ok || pe.Code != protocol.CodeForbiddenScope {
			t.Fatalf("%s: approval error = %v, want forbidden_scope", name, err)
		}
	}

	fullExec := protocol.WithCaller(ctx, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1", ScopeRev: 1,
		Scopes: append(protocol.DefaultMobileScopes(),
			protocol.ScopeRuntimeControl, protocol.ScopeFilesWrite,
			protocol.ScopeGitWrite, protocol.ScopeTerminalUse),
	})
	for name, raw := range map[string]json.RawMessage{"nil params": nil, "unknown pending session": unknownPending} {
		if err := h.requireApprovalCaller(fullExec, raw); err != nil {
			t.Fatalf("%s: paired device holding all execution scopes rejected: %v", name, err)
		}
	}
}

// TestRevokedConnectionFailsClosedBeforeUnmark verifies that between revoking a
// paired connection and the transport actually unmarking it, the connection
// cannot fall back to CallerLocalIPC, cannot call RPC or resubscribe, and receives
// no further live events.
func TestRevokedConnectionFailsClosedBeforeUnmark(t *testing.T) {
	sessionFile, deviceID := setupPairedTestDevice(t)
	h := newMetaTestHandler(t)
	h.pairing = &pairingController{sessionFile: sessionFile, enabled: true, now: time.Now}
	h.pairing.scopeRevoked = h.handleScopeRevoked

	sink := addSinkConn(h, "paired-conn")
	var closed []string
	h.RegisterDeviceConn("paired-conn", deviceID, 1, func() { closed = append(closed, "paired-conn") })
	if _, err := subscribeThroughHandler(t, h, "paired-conn", `{"since_seq":0}`); err != nil {
		t.Fatalf("initial paired subscribe failed: %+v", err)
	}
	sink.reset()
	h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "before"})
	if got := len(sink.snapshot()); got != 1 {
		t.Fatalf("live frames before revocation = %d, want 1", got)
	}

	h.handleScopeRevoked(deviceID, 2)
	if !reflect.DeepEqual(closed, []string{"paired-conn"}) {
		t.Fatalf("closed connections = %v, want [paired-conn]", closed)
	}
	// The transport has not called unmarkConn yet: identity must stay nil and
	// never degrade to local IPC.
	if caller := h.callerForConn("paired-conn"); caller != nil {
		t.Fatalf("callerForConn after revocation = %+v, want nil", caller)
	}
	revokedCtx := protocol.WithCaller(context.Background(), h.callerForConn("paired-conn"))
	if res := callHandlerRPC(t, h, revokedCtx, `{"id":"1","method":"daemon.describe"}`); res.Error == nil || res.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("revoked connection describe = %+v, want unauthorized", res.Error)
	}
	if res := callHandlerRPC(t, h, revokedCtx, `{"id":"2","method":"chat.pair.scopes.get","params":{}}`); res.Error == nil || res.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("revoked connection local-only call = %+v, want unauthorized", res.Error)
	}
	if _, err := subscribeThroughHandler(t, h, "paired-conn", `{"since_seq":0}`); err == nil || err.Code != protocol.CodeUnauthorized {
		t.Fatalf("revoked connection resubscribe error = %+v, want unauthorized", err)
	}
	sink.reset()
	h.broadcast(protocol.EventAgentAppend, map[string]any{"text": "after"})
	if got := len(sink.snapshot()); got != 0 {
		t.Fatalf("frames delivered after revocation = %d, want 0", got)
	}

	// Only the transport teardown clears the attribution entry.
	h.unmarkConn("paired-conn")
	if caller := h.callerForConn("paired-conn"); caller == nil || caller.Kind != protocol.CallerLocalIPC {
		t.Fatalf("callerForConn after unmark = %+v, want local IPC fallback", caller)
	}
}

func TestApprovalRequiredScopes(t *testing.T) {
	raw := json.RawMessage(`{"command":"git push origin main"}`)
	cases := []struct {
		name string
		tool acp.ToolCall
		want []string
	}{
		{name: "write", tool: acp.ToolCall{Kind: "edit", Title: "Write file"}, want: []string{protocol.ScopeFilesWrite}},
		{name: "git exec", tool: acp.ToolCall{Kind: "execute", Title: "git push", RawInput: raw}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "read", tool: acp.ToolCall{Kind: "read", Title: "Read file"}, want: nil},
		{name: "unknown fails safe", tool: acp.ToolCall{Kind: "mystery", Title: "Mystery"}, want: []string{protocol.ScopeTerminalUse}},
		{name: "other fails safe", tool: acp.ToolCall{Kind: "other", Title: "Mystery action"}, want: []string{protocol.ScopeTerminalUse}},
		{name: "other git status needs terminal only", tool: acp.ToolCall{Kind: "other", Title: "git status", RawInput: json.RawMessage(`{"command":"git status"}`)}, want: []string{protocol.ScopeTerminalUse}},
		{name: "git status read", tool: acp.ToolCall{Kind: "execute", Title: "git status", RawInput: json.RawMessage(`{"command":"git status"}`)}, want: []string{protocol.ScopeTerminalUse}},
		{name: "git diff read", tool: acp.ToolCall{Kind: "execute", Title: "git diff", RawInput: json.RawMessage(`{"command":"git diff --stat"}`)}, want: []string{protocol.ScopeTerminalUse}},
		{name: "git log read", tool: acp.ToolCall{Kind: "execute", Title: "git log", RawInput: json.RawMessage(`{"command":"git --no-pager log --oneline"}`)}, want: []string{protocol.ScopeTerminalUse}},
		{name: "git -C push", tool: acp.ToolCall{Kind: "execute", Title: "Run git push", RawInput: json.RawMessage(`{"command":"git -C repo push origin main"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git -C -c push", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git -C repo -c user.name=dev push"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git branch -D", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git branch -D old"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git tag --delete", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git tag --delete v1"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git config", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git config user.name dev"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git remote add", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git remote add origin https://example.invalid/repo.git"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git remote set-url", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git remote set-url origin https://example.invalid/repo.git"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git remote remove", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git remote remove origin"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git submodule", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git submodule status"}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "git branch list read", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git branch --list 'feat*'"}`)}, want: []string{protocol.ScopeTerminalUse}},
		{name: "git log grep read", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"git log --grep \"git push\" --oneline"}`)}, want: []string{protocol.ScopeTerminalUse}},
		{name: "shell wrapper git push", tool: acp.ToolCall{Kind: "execute", Title: "Run command", RawInput: json.RawMessage(`{"command":"bash -lc \"cd repo && git push\""}`)}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
		{name: "title only git push", tool: acp.ToolCall{Kind: "execute", Title: "git push"}, want: []string{protocol.ScopeTerminalUse, protocol.ScopeGitWrite}},
	}
	for _, tc := range cases {
		got := approvalRequiredScopes(tc.tool)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: approvalRequiredScopes = %v, want %v", tc.name, got, tc.want)
		}
	}
}
