package rpc

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type fakeHostCaller struct {
	mu      sync.Mutex
	hosts   []string
	methods []string
	params  []string
	raw     json.RawMessage
	err     error
}

func (f *fakeHostCaller) CallHost(_ context.Context, host, method string, params json.RawMessage) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts = append(f.hosts, host)
	f.methods = append(f.methods, method)
	f.params = append(f.params, string(params))
	if f.err != nil {
		return nil, f.err
	}
	if len(f.raw) > 0 {
		return f.raw, nil
	}
	return json.RawMessage(`{"from":"remote"}`), nil
}

func (f *fakeHostCaller) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.hosts)
}

func (f *fakeHostCaller) last() (string, string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.hosts) == 0 {
		return "", "", ""
	}
	i := len(f.hosts) - 1
	return f.hosts[i], f.methods[i], f.params[i]
}

type hostRouteTestEnv struct {
	reg       *Registry
	caller    *fakeHostCaller
	localSeen []string
}

func newHostRouteTestEnv(t *testing.T, validator DeviceValidator, caller HostCaller) *hostRouteTestEnv {
	t.Helper()
	env := &hostRouteTestEnv{reg: NewRegistry(), localSeen: nil}
	if fc, ok := caller.(*fakeHostCaller); ok {
		env.caller = fc
	}
	record := func(name string) Handler {
		return func(_ context.Context, raw json.RawMessage) (any, error) {
			env.localSeen = append(env.localSeen, name+":"+string(raw))
			return map[string]string{"local": name}, nil
		}
	}
	env.reg.RegisterWithMeta(protocol.MethodFilesRead, ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), record("files.read"))
	env.reg.RegisterWithMeta(protocol.MethodFilesWrite, ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), record("files.write"))
	env.reg.RegisterWithMeta(protocol.MethodAgentPrompt, LocalOnlyMeta(true, false).HostRouted(), record("agent.prompt"))
	// A non-host-routed method keeps its local handler even when params carry a
	// host field (for example a project path payload).
	env.reg.RegisterWithMeta("plain.op", ScopedMeta(false, true, protocol.ScopeWorkspaceRead), record("plain.op"))
	env.reg.Use(AuthMiddleware(env.reg, validator))
	env.reg.Use(HostRouteMiddleware(env.reg, caller))
	return env
}

func (e *hostRouteTestEnv) call(t *testing.T, ctx context.Context, method string, params string) protocol.Response {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"id": 1, "method": method, "params": json.RawMessage(params)})
	if err != nil {
		t.Fatal(err)
	}
	out := e.reg.Handle(ctx, payload)
	var resp protocol.Response
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("decode response: %v (%s)", err, out)
	}
	return resp
}

func hostRouteLocalCtx() context.Context {
	return protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
}

func TestHostRouteForwardsOnlyHostRoutedWithHost(t *testing.T) {
	fc := &fakeHostCaller{}
	env := newHostRouteTestEnv(t, nil, fc)
	ctx := hostRouteLocalCtx()

	resp := env.call(t, ctx, protocol.MethodFilesRead, `{"host":"devbox","path":"/srv/app"}`)
	if resp.Error != nil {
		t.Fatalf("files.read with host: %+v", resp.Error)
	}
	host, method, params := fc.last()
	if host != "devbox" || method != protocol.MethodFilesRead || params != `{"path":"/srv/app"}` {
		t.Fatalf("forwarded = (%q, %q, %q)", host, method, params)
	}
	resultJSON, _ := json.Marshal(resp.Result)
	if string(resultJSON) != `{"from":"remote"}` {
		t.Fatalf("result = %s, want remote result", resultJSON)
	}
	if len(env.localSeen) != 0 {
		t.Fatalf("local handler ran for host-routed call: %v", env.localSeen)
	}
}

func TestHostRouteEmptyHostStaysLocal(t *testing.T) {
	fc := &fakeHostCaller{}
	env := newHostRouteTestEnv(t, nil, fc)

	resp := env.call(t, hostRouteLocalCtx(), protocol.MethodFilesRead, `{"host":"","path":"/local"}`)
	if resp.Error != nil {
		t.Fatalf("empty host call: %+v", resp.Error)
	}
	if fc.count() != 0 {
		t.Fatalf("empty host forwarded to caller %d times", fc.count())
	}
	if len(env.localSeen) != 1 || env.localSeen[0] != `files.read:{"path":"/local"}` {
		t.Fatalf("local handler saw %v, want stripped params", env.localSeen)
	}

	// Params without any host key also stay local untouched.
	env.localSeen = nil
	resp = env.call(t, hostRouteLocalCtx(), protocol.MethodFilesRead, `{"path":"/local2"}`)
	if resp.Error != nil {
		t.Fatalf("missing host call: %+v", resp.Error)
	}
	if fc.count() != 0 {
		t.Fatalf("missing host forwarded to caller %d times", fc.count())
	}
	if len(env.localSeen) != 1 || env.localSeen[0] != `files.read:{"path":"/local2"}` {
		t.Fatalf("local handler saw %v", env.localSeen)
	}
}

func TestHostRouteNonHostRoutedPassesHostThrough(t *testing.T) {
	fc := &fakeHostCaller{}
	env := newHostRouteTestEnv(t, nil, fc)

	params := `{"host":"devbox","path":"/srv/app"}`
	resp := env.call(t, hostRouteLocalCtx(), "plain.op", params)
	if resp.Error != nil {
		t.Fatalf("plain.op: %+v", resp.Error)
	}
	if fc.count() != 0 {
		t.Fatalf("non-host-routed method forwarded %d times", fc.count())
	}
	if len(env.localSeen) != 1 || env.localSeen[0] != "plain.op:"+params {
		t.Fatalf("local handler saw %v, want original params", env.localSeen)
	}
}

func TestHostRoutePairedDeviceMissingScopeRejectedBeforeCaller(t *testing.T) {
	snap := DeviceSnapshot{
		DeviceID: "dev-1",
		Scopes:   []string{protocol.ScopeChatRead},
		ScopeRev: 4,
		Paired:   true,
	}
	fc := &fakeHostCaller{}
	env := newHostRouteTestEnv(t, func(id string) (DeviceSnapshot, bool) {
		if id != "dev-1" {
			return DeviceSnapshot{}, false
		}
		return snap, true
	}, fc)
	ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: "dev-1",
		Scopes:   []string{protocol.ScopeChatRead},
		ScopeRev: 4,
	})

	resp := env.call(t, ctx, protocol.MethodFilesRead, `{"host":"devbox","path":"/srv/app"}`)
	if resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("missing scope: got %+v, want forbidden_scope", resp.Error)
	}
	if fc.count() != 0 {
		t.Fatalf("host caller invoked despite missing scope: %d", fc.count())
	}
	if len(env.localSeen) != 0 {
		t.Fatalf("local handler invoked despite missing scope: %v", env.localSeen)
	}
}

func TestHostRoutePairedDeviceWithScopeCanForward(t *testing.T) {
	snap := DeviceSnapshot{
		DeviceID: "dev-1",
		Scopes:   []string{protocol.ScopeFilesRead},
		ScopeRev: 5,
		Paired:   true,
	}
	fc := &fakeHostCaller{}
	env := newHostRouteTestEnv(t, func(id string) (DeviceSnapshot, bool) {
		if id != "dev-1" {
			return DeviceSnapshot{}, false
		}
		return snap, true
	}, fc)
	ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: "dev-1",
		Scopes:   []string{protocol.ScopeFilesRead},
		ScopeRev: 5,
	})
	resp := env.call(t, ctx, protocol.MethodFilesRead, `{"host":"devbox","path":"/srv/app"}`)
	if resp.Error != nil {
		t.Fatalf("scoped paired device files.read: %+v", resp.Error)
	}
	if host, method, _ := fc.last(); host != "devbox" || method != protocol.MethodFilesRead {
		t.Fatalf("forwarded = (%q, %q)", host, method)
	}
}

func TestHostRouteLocalOnlyMethodForwardsForLocalCaller(t *testing.T) {
	fc := &fakeHostCaller{}
	env := newHostRouteTestEnv(t, nil, fc)
	resp := env.call(t, hostRouteLocalCtx(), protocol.MethodAgentPrompt, `{"host":"devbox","id":"chan:c:t:m","text":"hi"}`)
	if resp.Error != nil {
		t.Fatalf("local agent.prompt with host: %+v", resp.Error)
	}
	host, method, params := fc.last()
	if host != "devbox" || method != protocol.MethodAgentPrompt || params != `{"id":"chan:c:t:m","text":"hi"}` {
		t.Fatalf("forwarded = (%q, %q, %q)", host, method, params)
	}

	// A paired device still fails local-only before host routing.
	paired := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerPairedDevice, DeviceID: "dev-1"})
	resp = env.call(t, paired, protocol.MethodAgentPrompt, `{"host":"devbox","id":"x"}`)
	if resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
		t.Fatalf("paired agent.prompt: got %+v, want local_only", resp.Error)
	}
	if fc.count() != 1 {
		t.Fatalf("paired local-only call reached host caller: %d", fc.count())
	}
}

func TestHostRouteInvalidParamsAndCallerErrors(t *testing.T) {
	fc := &fakeHostCaller{}
	env := newHostRouteTestEnv(t, nil, fc)
	ctx := hostRouteLocalCtx()

	for _, params := range []string{`{"host":123}`, `{"host":null}`, `{"host":["a"]}`, `[]`, `"devbox"`} {
		resp := env.call(t, ctx, protocol.MethodFilesRead, params)
		if resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
			t.Fatalf("params %s: got %+v, want invalid_params", params, resp.Error)
		}
	}
	if fc.count() != 0 {
		t.Fatalf("invalid params reached host caller: %d", fc.count())
	}

	// Validation errors produced by the router are preserved verbatim.
	fc.err = protocol.Errorf(protocol.CodeInvalidParams, "invalid host %q", "-oProxyCommand=x")
	resp := env.call(t, ctx, protocol.MethodFilesRead, `{"host":"-oProxyCommand=x","path":"/x"}`)
	if resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("router invalid host: got %+v, want invalid_params", resp.Error)
	}
	if host, _, _ := fc.last(); host != "-oProxyCommand=x" {
		t.Fatalf("caller host = %q", host)
	}

	// A host_unavailable error from the router survives transport.
	fc.err = &protocol.Error{Code: protocol.CodeHostUnavailable, Message: "host is not connected", Data: map[string]any{"reason": "disconnected"}}
	resp = env.call(t, ctx, protocol.MethodFilesRead, `{"host":"devbox","path":"/x"}`)
	if resp.Error == nil || resp.Error.Code != protocol.CodeHostUnavailable {
		t.Fatalf("router unavailable: got %+v", resp.Error)
	}
	data, _ := resp.Error.Data.(map[string]any)
	if reason, _ := data["reason"].(string); reason != "disconnected" {
		t.Fatalf("reason = %v, want disconnected", data["reason"])
	}
}

func TestHostRouteNilCallerReturnsHostUnavailable(t *testing.T) {
	env := newHostRouteTestEnv(t, nil, nil)
	ctx := hostRouteLocalCtx()

	resp := env.call(t, ctx, protocol.MethodFilesRead, `{"host":"devbox","path":"/x"}`)
	if resp.Error == nil || resp.Error.Code != protocol.CodeHostUnavailable {
		t.Fatalf("nil caller with host: got %+v, want host_unavailable", resp.Error)
	}
	if len(env.localSeen) != 0 {
		t.Fatalf("local handler ran for forwarded call: %v", env.localSeen)
	}

	// Without a host the same method still runs locally even when no caller
	// is installed (for example an in-process host with no SSH transport).
	resp = env.call(t, ctx, protocol.MethodFilesRead, `{"path":"/x"}`)
	if resp.Error != nil {
		t.Fatalf("nil caller local call: %+v", resp.Error)
	}
	if len(env.localSeen) != 1 {
		t.Fatalf("local handler calls = %d, want 1", len(env.localSeen))
	}
}

func TestHostRouteNullRawResultIsNil(t *testing.T) {
	fc := &fakeHostCaller{raw: json.RawMessage(`null`)}
	env := newHostRouteTestEnv(t, nil, fc)
	resp := env.call(t, hostRouteLocalCtx(), protocol.MethodFilesRead, `{"host":"devbox"}`)
	if resp.Error != nil {
		t.Fatalf("null remote result: %+v", resp.Error)
	}
	if resp.Result != nil {
		t.Fatalf("result = %#v, want nil", resp.Result)
	}
}
