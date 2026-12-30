package rpc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func authTestRegistry(t *testing.T, validator DeviceValidator) *Registry {
	t.Helper()
	reg := NewRegistry()
	reg.RegisterWithMeta("local.op", LocalOnlyMeta(false, true), func(context.Context, json.RawMessage) (any, error) {
		return "ok", nil
	})
	reg.RegisterWithMeta("chat.read", ScopedMeta(false, true, protocol.ScopeChatRead),
		func(context.Context, json.RawMessage) (any, error) { return "ok", nil })
	reg.RegisterWithMeta("runtime.control", ScopedMeta(true, false, protocol.ScopeRuntimeControl),
		func(context.Context, json.RawMessage) (any, error) { return "ok", nil })
	reg.RegisterWithMeta("public.ping", PublicMeta(true), func(context.Context, json.RawMessage) (any, error) {
		return "ok", nil
	})
	reg.Use(AuthMiddleware(reg, validator))
	return reg
}

func callAuth(t *testing.T, reg *Registry, ctx context.Context, method string) protocol.Response {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"id": 1, "method": method})
	var raw json.RawMessage
	if err := json.Unmarshal(payload, &raw); err != nil {
		t.Fatal(err)
	}
	_ = raw
	out := reg.Handle(ctx, payload)
	var resp protocol.Response
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("decode response: %v (%s)", err, out)
	}
	return resp
}

func TestValidateAllMeta(t *testing.T) {
	reg := authTestRegistry(t, nil)
	if err := reg.ValidateAllMeta(); err != nil {
		t.Fatalf("ValidateAllMeta() = %v, want nil", err)
	}
	bad := NewRegistry()
	bad.Register("legacy", func(context.Context, json.RawMessage) (any, error) { return nil, nil })
	bad.RegisterWithMeta("empty", MethodMeta{}, func(context.Context, json.RawMessage) (any, error) { return nil, nil })
	bad.RegisterWithMeta("conflict", MethodMeta{LocalOnly: true, Public: true}, func(context.Context, json.RawMessage) (any, error) { return nil, nil })
	bad.RegisterWithMeta("public-scoped", MethodMeta{Public: true, RequiredScopes: []string{protocol.ScopeChatRead}}, func(context.Context, json.RawMessage) (any, error) { return nil, nil })
	err := bad.ValidateAllMeta()
	if err == nil {
		t.Fatal("ValidateAllMeta() = nil for invalid metadata")
	}
	for _, want := range []string{"legacy", "empty", "conflict", "public-scoped"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("ValidateAllMeta() error %q does not mention %q", err, want)
		}
	}
}

func TestAuthMiddlewareFailsClosed(t *testing.T) {
	reg := authTestRegistry(t, nil)
	ctx := context.Background()

	// Missing caller context is always rejected.
	if resp := callAuth(t, reg, ctx, "public.ping"); resp.Error == nil || resp.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("missing caller: got %+v, want unauthorized", resp.Error)
	}

	// Undeclared handler metadata fails closed even for local IPC.
	legacy := NewRegistry()
	legacy.Use(AuthMiddleware(legacy, nil))
	legacy.Register("legacy.op", func(context.Context, json.RawMessage) (any, error) { return "ok", nil })
	localCtx := protocol.WithCaller(ctx, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	if resp := callAuth(t, legacy, localCtx, "legacy.op"); resp.Error == nil || resp.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("undeclared method: got %+v, want unauthorized", resp.Error)
	}
}

func TestAuthMiddlewareLocalOnlyAndScopedDevice(t *testing.T) {
	snap := DeviceSnapshot{
		DeviceID: "dev-1",
		Scopes:   []string{protocol.ScopeChatRead, protocol.ScopeRuntimeRead},
		ScopeRev: 3,
		Paired:   true,
	}
	reg := authTestRegistry(t, func(id string) (DeviceSnapshot, bool) {
		if id != "dev-1" {
			return DeviceSnapshot{}, false
		}
		return snap, true
	})
	ctx := context.Background()
	localCtx := protocol.WithCaller(ctx, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	optionalCtx := protocol.WithCaller(ctx, &protocol.CallerContext{Kind: protocol.CallerOptionalToken})
	deviceCtx := protocol.WithCaller(ctx, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1",
		Scopes: []string{protocol.ScopeChatRead}, ScopeRev: 3,
	})

	if resp := callAuth(t, reg, localCtx, "local.op"); resp.Error != nil {
		t.Fatalf("local IPC local.op: %+v", resp.Error)
	}
	for _, ctx := range []context.Context{optionalCtx, deviceCtx} {
		if resp := callAuth(t, reg, ctx, "local.op"); resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
			t.Fatalf("local.op non-local: got %+v, want local_only", resp.Error)
		}
	}
	if resp := callAuth(t, reg, deviceCtx, "chat.read"); resp.Error != nil {
		t.Fatalf("paired device chat.read: %+v", resp.Error)
	}
	if resp := callAuth(t, reg, deviceCtx, "public.ping"); resp.Error != nil {
		t.Fatalf("paired device public.ping: %+v", resp.Error)
	}
	if resp := callAuth(t, reg, deviceCtx, "runtime.control"); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("paired device runtime.control: got %+v, want forbidden_scope", resp.Error)
	}

	// Stale scope_rev is rejected immediately.
	stale := protocol.WithCaller(ctx, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1",
		Scopes: []string{protocol.ScopeChatRead, protocol.ScopeRuntimeControl}, ScopeRev: 2,
	})
	if resp := callAuth(t, reg, stale, "runtime.control"); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("stale scope_rev: got %+v, want forbidden_scope", resp.Error)
	}

	// Unpaired device is unauthorized even if the caller claims scopes.
	unknown := protocol.WithCaller(ctx, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-gone",
		Scopes: []string{protocol.ScopeChatRead}, ScopeRev: 3,
	})
	if resp := callAuth(t, reg, unknown, "chat.read"); resp.Error == nil || resp.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("unpaired device: got %+v, want unauthorized", resp.Error)
	}
}

func TestAuthMiddlewareAuthoritativeCallerAndZeroRev(t *testing.T) {
	snap := DeviceSnapshot{
		DeviceID: "dev-1",
		Scopes:   []string{protocol.ScopeChatRead, protocol.ScopeRuntimeRead},
		ScopeRev: 4,
		Paired:   true,
	}
	reg := NewRegistry()
	reg.RegisterWithMeta("echo.caller", ScopedMeta(false, true, protocol.ScopeChatRead),
		func(ctx context.Context, _ json.RawMessage) (any, error) {
			caller, ok := protocol.CallerFromContext(ctx)
			if !ok || caller == nil {
				return nil, protocol.Errorf(protocol.CodeUnauthorized, "missing caller")
			}
			return map[string]any{
				"kind":      string(caller.Kind),
				"device_id": caller.DeviceID,
				"scopes":    append([]string(nil), caller.Scopes...),
				"scope_rev": caller.ScopeRev,
			}, nil
		})
	reg.RegisterWithMeta("runtime.control", ScopedMeta(true, false, protocol.ScopeRuntimeControl),
		func(context.Context, json.RawMessage) (any, error) { return "ok", nil })
	reg.Use(AuthMiddleware(reg, func(id string) (DeviceSnapshot, bool) {
		if id != "dev-1" {
			return DeviceSnapshot{}, false
		}
		return snap, true
	}))

	// The request claims extra scopes it was never granted; the handler must
	// only observe the authoritative snapshot returned by the validator.
	forged := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1",
		Scopes:   []string{protocol.ScopeChatRead, protocol.ScopeRuntimeControl, protocol.ScopeLocalAdmin},
		ScopeRev: 4,
	})
	resp := callAuth(t, reg, forged, "echo.caller")
	if resp.Error != nil {
		t.Fatalf("echo.caller: %+v", resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var got struct {
		Kind     string   `json:"kind"`
		DeviceID string   `json:"device_id"`
		Scopes   []string `json:"scopes"`
		ScopeRev uint64   `json:"scope_rev"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode result: %v (%s)", err, raw)
	}
	if got.Kind != string(protocol.CallerPairedDevice) || got.DeviceID != "dev-1" || got.ScopeRev != 4 {
		t.Fatalf("authoritative caller mismatch: %+v", got)
	}
	if len(got.Scopes) != len(snap.Scopes) {
		t.Fatalf("handler scopes = %v, want exactly %v", got.Scopes, snap.Scopes)
	}
	for i, want := range snap.Scopes {
		if got.Scopes[i] != want {
			t.Fatalf("handler scopes = %v, want exactly %v", got.Scopes, snap.Scopes)
		}
	}

	// Forged runtime:control must not satisfy a scoped method, even though the
	// request claims it.
	if resp := callAuth(t, reg, forged, "runtime.control"); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("forged runtime.control: got %+v, want forbidden_scope", resp.Error)
	}

	// A zero revision in the validator snapshot must fail closed.
	zeroReg := NewRegistry()
	zeroReg.RegisterWithMeta("echo.caller", ScopedMeta(false, true, protocol.ScopeChatRead),
		func(context.Context, json.RawMessage) (any, error) { return "ok", nil })
	zeroReg.Use(AuthMiddleware(zeroReg, func(id string) (DeviceSnapshot, bool) {
		return DeviceSnapshot{DeviceID: "dev-1", Scopes: []string{protocol.ScopeChatRead}, ScopeRev: 0, Paired: true}, true
	}))
	zeroCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1",
		Scopes: []string{protocol.ScopeChatRead}, ScopeRev: 0,
	})
	if resp := callAuth(t, zeroReg, zeroCtx, "echo.caller"); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("zero scope_rev: got %+v, want forbidden_scope", resp.Error)
	}
}

func TestValidateAllMetaAnyOfRules(t *testing.T) {
	bad := NewRegistry()
	handler := func(context.Context, json.RawMessage) (any, error) { return nil, nil }
	bad.RegisterWithMeta("both", MethodMeta{
		RequiredScopes: []string{protocol.ScopeChatRead},
		AnyOfScopes:    []string{protocol.ScopeRuntimeRead},
	}, handler)
	bad.RegisterWithMeta("local-anyof", MethodMeta{
		LocalOnly:   true,
		AnyOfScopes: []string{protocol.ScopeChatRead},
	}, handler)
	bad.RegisterWithMeta("public-anyof", MethodMeta{
		Public:      true,
		AnyOfScopes: []string{protocol.ScopeChatRead},
	}, handler)
	bad.RegisterWithMeta("unknown-anyof", ScopedAnyMeta(false, true, "not:a:scope"), handler)
	bad.RegisterWithMeta("admin-anyof", ScopedAnyMeta(false, true, protocol.ScopeLocalAdmin), handler)

	err := bad.ValidateAllMeta()
	if err == nil {
		t.Fatal("ValidateAllMeta() = nil for invalid any_of metadata")
	}
	for _, want := range []string{"both", "local-anyof", "public-anyof", "unknown-anyof", "admin-anyof"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("ValidateAllMeta() error %q does not mention %q", err, want)
		}
	}

	good := NewRegistry()
	good.RegisterWithMeta("read.any", ScopedAnyMeta(false, true, protocol.ScopeChatRead, protocol.ScopeRuntimeRead), handler)
	if err := good.ValidateAllMeta(); err != nil {
		t.Fatalf("ValidateAllMeta() = %v, want nil", err)
	}
}

func TestAuthMiddlewareAnyOfScopes(t *testing.T) {
	validate := func(scopes ...string) DeviceValidator {
		return func(id string) (DeviceSnapshot, bool) {
			if id != "dev-1" {
				return DeviceSnapshot{}, false
			}
			return DeviceSnapshot{DeviceID: id, Scopes: scopes, ScopeRev: 7, Paired: true}, true
		}
	}
	build := func(scopes ...string) *Registry {
		reg := NewRegistry()
		reg.RegisterWithMeta("read.any", ScopedAnyMeta(false, true, protocol.ScopeChatRead, protocol.ScopeRuntimeRead),
			func(context.Context, json.RawMessage) (any, error) { return "ok", nil })
		reg.Use(AuthMiddleware(reg, validate(scopes...)))
		return reg
	}
	ctx := func(rev uint64) context.Context {
		return protocol.WithCaller(context.Background(), &protocol.CallerContext{
			Kind: protocol.CallerPairedDevice, DeviceID: "dev-1", ScopeRev: rev,
		})
	}

	for name, scopes := range map[string][]string{
		"chat read only":    {protocol.ScopeChatRead},
		"runtime read only": {protocol.ScopeRuntimeRead},
		"both":              {protocol.ScopeChatRead, protocol.ScopeRuntimeRead},
	} {
		reg := build(scopes...)
		if resp := callAuth(t, reg, ctx(7), "read.any"); resp.Error != nil {
			t.Fatalf("%s: unexpected error %+v", name, resp.Error)
		}
	}

	// Holding an unrelated scope must not satisfy the any-of requirement.
	reg := build(protocol.ScopeMembersRead)
	if resp := callAuth(t, reg, ctx(7), "read.any"); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("unrelated scope: got %+v, want forbidden_scope", resp.Error)
	}

	// A valid revision with an empty scope set is still forbidden, never an
	// authorization bypass.
	emptyReg := build()
	if resp := callAuth(t, emptyReg, ctx(7), "read.any"); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("empty scopes: got %+v, want forbidden_scope", resp.Error)
	}

	// A stale revision is rejected before any scope evaluation.
	if resp := callAuth(t, build(protocol.ScopeChatRead, protocol.ScopeRuntimeRead), ctx(6), "read.any"); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("stale revision: got %+v, want forbidden_scope", resp.Error)
	}

	// Local IPC bypasses scope checks, including any-of metadata.
	local := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	if resp := callAuth(t, emptyReg, local, "read.any"); resp.Error != nil {
		t.Fatalf("local caller: %+v", resp.Error)
	}
}
