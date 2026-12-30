package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type idemResult struct {
	Result json.RawMessage `json:"result"`
	Error  *protocol.Error `json:"error"`
}

func idemCall(t *testing.T, reg *Registry, ctx context.Context, raw []byte) idemResult {
	t.Helper()
	out := reg.Handle(ctx, raw)
	var resp idemResult
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("decode response: %v (%s)", err, out)
	}
	return resp
}

func idemRequest(id, method, key, params string) []byte {
	req := map[string]any{"id": id, "method": method, "params": json.RawMessage(params)}
	if key != "" {
		req["idempotency_key"] = key
	}
	raw, err := json.Marshal(req)
	if err != nil {
		panic(err)
	}
	return raw
}

func localCallerCtx() context.Context {
	return protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
}

func pairedCallerCtx(deviceID string, rev uint64, scopes ...string) context.Context {
	return protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: deviceID,
		Scopes:   scopes,
		ScopeRev: rev,
	})
}

func pairedValidator(rev uint64, scopes ...string) DeviceValidator {
	return func(deviceID string) (DeviceSnapshot, bool) {
		return DeviceSnapshot{
			DeviceID: deviceID,
			Scopes:   append([]string(nil), scopes...),
			ScopeRev: rev,
			Paired:   true,
		}, true
	}
}

func openTestIdemStore(t *testing.T, path string, ttl time.Duration) *IdempotencyStore {
	t.Helper()
	store, err := OpenIdempotencyStoreWithTTL(path, ttl)
	if err != nil {
		t.Fatalf("open idempotency store: %v", err)
	}
	return store
}

func TestIdempotencyReplayAndConflict(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	reg.RegisterWithMeta("write.op", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(_ context.Context, params json.RawMessage) (any, error) {
			n := calls.Add(1)
			var in struct {
				Value int `json:"value"`
			}
			_ = json.Unmarshal(params, &in)
			return map[string]any{"n": n, "value": in.Value}, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))
	ctx := localCallerCtx()

	first := idemCall(t, reg, ctx, idemRequest(`"1"`, "write.op", "key-1", `{"value":1}`))
	if first.Error != nil {
		t.Fatalf("first call failed: %+v", first.Error)
	}
	second := idemCall(t, reg, ctx, idemRequest(`"2"`, "write.op", "key-1", `{"value":1}`))
	if second.Error != nil {
		t.Fatalf("replay failed: %+v", second.Error)
	}
	if string(first.Result) != string(second.Result) {
		t.Fatalf("replay result = %s, want cached %s", second.Result, first.Result)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}

	conflict := idemCall(t, reg, ctx, idemRequest(`"3"`, "write.op", "key-1", `{"value":2}`))
	if conflict.Error == nil || conflict.Error.Code != protocol.CodeIdempotencyConflict {
		t.Fatalf("different params error = %+v, want idempotency_conflict", conflict.Error)
	}
	if calls.Load() != 1 {
		t.Fatalf("conflict reran handler: calls = %d", calls.Load())
	}
}

func TestIdempotencyInProgressConcurrent(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	reg.RegisterWithMeta("write.slow", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			calls.Add(1)
			close(entered)
			<-release
			return map[string]string{"status": "done"}, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))

	done := make(chan idemResult, 1)
	go func() {
		done <- idemCall(t, reg, localCallerCtx(), idemRequest(`"1"`, "write.slow", "slow-key", `{}`))
	}()
	<-entered

	inProgress := idemCall(t, reg, localCallerCtx(), idemRequest(`"2"`, "write.slow", "slow-key", `{}`))
	if inProgress.Error == nil || inProgress.Error.Code != protocol.CodeInProgress {
		t.Fatalf("concurrent call error = %+v, want in_progress", inProgress.Error)
	}

	close(release)
	if res := <-done; res.Error != nil {
		t.Fatalf("first call failed: %+v", res.Error)
	}
	replay := idemCall(t, reg, localCallerCtx(), idemRequest(`"3"`, "write.slow", "slow-key", `{}`))
	if replay.Error != nil {
		t.Fatalf("post-completion replay failed: %+v", replay.Error)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
}

func TestIdempotencyTerminalAndRetryableErrors(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var terminalCalls atomic.Int32
	reg.RegisterWithMeta("write.terminal", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			terminalCalls.Add(1)
			return nil, protocol.Errorf(protocol.CodeNotFound, "missing entity")
		})
	var retryCalls atomic.Int32
	reg.RegisterWithMeta("write.retry", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			if retryCalls.Add(1) == 1 {
				return nil, protocol.Errorf(protocol.CodeInternal, "transient")
			}
			return map[string]bool{"ok": true}, nil
		})
	var typedRetryCalls atomic.Int32
	reg.RegisterWithMeta("write.retry.typed", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			if typedRetryCalls.Add(1) == 1 {
				return nil, errors.New("uncoded transient")
			}
			return map[string]bool{"ok": true}, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))
	ctx := localCallerCtx()

	// A terminal coded error is replayed verbatim without rerunning the handler.
	first := idemCall(t, reg, ctx, idemRequest(`"1"`, "write.terminal", "term-1", `{}`))
	if first.Error == nil || first.Error.Code != protocol.CodeNotFound {
		t.Fatalf("first terminal error = %+v", first.Error)
	}
	second := idemCall(t, reg, ctx, idemRequest(`"2"`, "write.terminal", "term-1", `{}`))
	if second.Error == nil || second.Error.Code != protocol.CodeNotFound || second.Error.Message != "missing entity" {
		t.Fatalf("replayed terminal error = %+v", second.Error)
	}
	if terminalCalls.Load() != 1 {
		t.Fatalf("terminal handler calls = %d, want 1", terminalCalls.Load())
	}

	// Retryable errors release the in-flight row so the same key can rerun.
	if res := idemCall(t, reg, ctx, idemRequest(`"3"`, "write.retry", "retry-1", `{}`)); res.Error == nil || res.Error.Code != protocol.CodeInternal {
		t.Fatalf("first retryable error = %+v", res.Error)
	}
	if res := idemCall(t, reg, ctx, idemRequest(`"4"`, "write.retry", "retry-1", `{}`)); res.Error != nil {
		t.Fatalf("retry after transient failure failed: %+v", res.Error)
	}
	if retryCalls.Load() != 2 {
		t.Fatalf("retry handler calls = %d, want 2", retryCalls.Load())
	}

	// Uncoded errors are internal on the wire, hence retryable as well.
	if res := idemCall(t, reg, ctx, idemRequest(`"5"`, "write.retry.typed", "retry-2", `{}`)); res.Error == nil || res.Error.Code != protocol.CodeInternal {
		t.Fatalf("first uncoded error = %+v", res.Error)
	}
	if res := idemCall(t, reg, ctx, idemRequest(`"6"`, "write.retry.typed", "retry-2", `{}`)); res.Error != nil {
		t.Fatalf("retry after uncoded failure failed: %+v", res.Error)
	}
	if typedRetryCalls.Load() != 2 {
		t.Fatalf("typed retry handler calls = %d, want 2", typedRetryCalls.Load())
	}

	// A cancelled context is retryable too.
	var cancelCalls atomic.Int32
	reg.RegisterWithMeta("write.cancel", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(ctx context.Context, _ json.RawMessage) (any, error) {
			if cancelCalls.Add(1) == 1 {
				return nil, context.Canceled
			}
			return map[string]bool{"ok": true}, nil
		})
	if res := idemCall(t, reg, ctx, idemRequest(`"7"`, "write.cancel", "cancel-1", `{}`)); res.Error == nil || res.Error.Code != protocol.CodeInternal {
		t.Fatalf("cancel error = %+v", res.Error)
	}
	if res := idemCall(t, reg, ctx, idemRequest(`"8"`, "write.cancel", "cancel-1", `{}`)); res.Error != nil {
		t.Fatalf("retry after context cancellation failed: %+v", res.Error)
	}
	if cancelCalls.Load() != 2 {
		t.Fatalf("cancel handler calls = %d, want 2", cancelCalls.Load())
	}

	// Retryable protocol error codes release the in-flight reservation too.
	for _, code := range []string{protocol.CodeTimeout, protocol.CodeBusy, protocol.CodeHostUnavailable} {
		code := code
		method := "write.retry." + code
		var calls atomic.Int32
		reg.RegisterWithMeta(method, ScopedMeta(true, false, protocol.ScopeChatSend),
			func(context.Context, json.RawMessage) (any, error) {
				if calls.Add(1) == 1 {
					return nil, protocol.Errorf(code, "transient %s", code)
				}
				return map[string]bool{"ok": true}, nil
			})
		key := "retry-code-" + code
		first := idemCall(t, reg, ctx, idemRequest(`"r"`, method, key, `{}`))
		if first.Error == nil || first.Error.Code != code {
			t.Fatalf("%s first error = %+v, want %s", code, first.Error, code)
		}
		second := idemCall(t, reg, ctx, idemRequest(`"s"`, method, key, `{}`))
		if second.Error != nil {
			t.Fatalf("retry after %s failed: %+v", code, second.Error)
		}
		if calls.Load() != 2 {
			t.Fatalf("%s handler calls = %d, want 2", code, calls.Load())
		}
	}
}

func TestIdempotencyPanicReleasesInFlight(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	reg.RegisterWithMeta("write.panic", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			if calls.Add(1) == 1 {
				panic("boom")
			}
			return map[string]bool{"recovered": true}, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))

	first := idemCall(t, reg, localCallerCtx(), idemRequest(`"1"`, "write.panic", "panic-1", `{}`))
	if first.Error == nil || first.Error.Code != protocol.CodeInternal {
		t.Fatalf("panic error = %+v, want internal", first.Error)
	}
	second := idemCall(t, reg, localCallerCtx(), idemRequest(`"2"`, "write.panic", "panic-1", `{}`))
	if second.Error != nil {
		t.Fatalf("retry after panic failed: %+v", second.Error)
	}
	if calls.Load() != 2 {
		t.Fatalf("panic handler calls = %d, want 2", calls.Load())
	}
}

func TestIdempotencyPersistsAcrossRestartAndTTL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idem.sqlite")
	store := openTestIdemStore(t, path, time.Minute)
	var calls atomic.Int32
	handler := func(context.Context, json.RawMessage) (any, error) {
		return map[string]int32{"call": calls.Add(1)}, nil
	}
	reg := NewRegistry()
	reg.RegisterWithMeta("write.persist", ScopedMeta(true, false, protocol.ScopeChatSend), handler)
	clock := time.Now()
	reg.Use(IdempotencyMiddleware(reg, store, func() time.Time { return clock }))

	first := idemCall(t, reg, localCallerCtx(), idemRequest(`"1"`, "write.persist", "persist-1", `{"a":1}`))
	if first.Error != nil {
		t.Fatalf("first call failed: %+v", first.Error)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen: the row is a completed result, so it survives the restart.
	reopened := openTestIdemStore(t, path, time.Minute)
	defer reopened.Close()
	reg2 := NewRegistry()
	reg2.RegisterWithMeta("write.persist", ScopedMeta(true, false, protocol.ScopeChatSend), handler)
	reg2.Use(IdempotencyMiddleware(reg2, reopened, func() time.Time { return clock }))
	replay := idemCall(t, reg2, localCallerCtx(), idemRequest(`"2"`, "write.persist", "persist-1", `{"a":1}`))
	if replay.Error != nil {
		t.Fatalf("cross-restart replay failed: %+v", replay.Error)
	}
	if string(replay.Result) != string(first.Result) {
		t.Fatalf("cross-restart result = %s, want %s", replay.Result, first.Result)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls after restart = %d, want 1", calls.Load())
	}

	// Advancing past the TTL makes the same key reusable.
	clock = clock.Add(2 * time.Minute)
	fresh := idemCall(t, reg2, localCallerCtx(), idemRequest(`"3"`, "write.persist", "persist-1", `{"a":1}`))
	if fresh.Error != nil {
		t.Fatalf("expired key reuse failed: %+v", fresh.Error)
	}
	if calls.Load() != 2 {
		t.Fatalf("handler calls after TTL expiry = %d, want 2", calls.Load())
	}
	if string(fresh.Result) == string(first.Result) {
		t.Fatalf("expired key returned stale result %s", fresh.Result)
	}
}

func TestIdempotencyPairedRequiresKeyAndCallerPartition(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	record := func(ctx context.Context, _ json.RawMessage) (any, error) {
		caller, _ := protocol.CallerFromContext(ctx)
		return map[string]any{"n": calls.Add(1), "kind": caller.Kind, "device": caller.DeviceID}, nil
	}
	reg.RegisterWithMeta("write.mutating", ScopedMeta(true, false, protocol.ScopeChatSend), record)
	reg.RegisterWithMeta("write.idempotent", ScopedMeta(true, true, protocol.ScopeChatSend), record)
	reg.Use(AuthMiddleware(reg, pairedValidator(5, protocol.ScopeChatSend)))
	reg.Use(IdempotencyMiddleware(reg, store, nil))

	paired := pairedCallerCtx("dev-1", 5, protocol.ScopeChatSend)

	// A paired device must supply idempotency_key for mutating non-idempotent
	// methods.
	missing := idemCall(t, reg, paired, idemRequest(`"1"`, "write.mutating", "", `{}`))
	if missing.Error == nil || missing.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("paired missing key error = %+v, want invalid_params", missing.Error)
	}
	if calls.Load() != 0 {
		t.Fatalf("handler ran despite missing key")
	}

	// Mutating methods declared Idempotent do not require an explicit key.
	if res := idemCall(t, reg, paired, idemRequest(`"2"`, "write.idempotent", "", `{}`)); res.Error != nil {
		t.Fatalf("paired idempotent method without key failed: %+v", res.Error)
	}

	// Local IPC and optional-token callers stay compatible without a key.
	if res := idemCall(t, reg, localCallerCtx(), idemRequest(`"3"`, "write.mutating", "", `{}`)); res.Error != nil {
		t.Fatalf("local caller without key failed: %+v", res.Error)
	}
	optional := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerOptionalToken})
	if res := idemCall(t, reg, optional, idemRequest(`"4"`, "write.mutating", "", `{}`)); res.Error != nil {
		t.Fatalf("optional-token caller without key failed: %+v", res.Error)
	}

	// The same key on different callers is partitioned, never shared.
	pairedKey := idemRequest(`"5"`, "write.mutating", "shared-key", `{"x":1}`)
	localKey := idemRequest(`"6"`, "write.mutating", "shared-key", `{"x":1}`)
	firstPaired := idemCall(t, reg, paired, pairedKey)
	firstLocal := idemCall(t, reg, localCallerCtx(), localKey)
	if firstPaired.Error != nil || firstLocal.Error != nil {
		t.Fatalf("caller-partition calls failed: %+v / %+v", firstPaired.Error, firstLocal.Error)
	}
	if string(firstPaired.Result) == string(firstLocal.Result) {
		t.Fatalf("different callers shared an idempotency result: %s", firstPaired.Result)
	}
	if calls.Load() != 5 {
		t.Fatalf("handler calls = %d, want 5", calls.Load())
	}
}

func TestIdempotencyTopLevelParamKeyAndCanonicalHash(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	var sawKey atomic.Value
	var sawParams atomic.Value
	reg.RegisterWithMeta("write.params", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(ctx context.Context, params json.RawMessage) (any, error) {
			calls.Add(1)
			sawKey.Store(IdempotencyKeyFromContext(ctx))
			sawParams.Store(string(params))
			return map[string]int32{"n": calls.Add(0)}, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))

	first := idemCall(t, reg, localCallerCtx(), idemRequest(`"1"`, "write.params", "", `{"b":2,"idempotency_key":"param-key","a":1}`))
	if first.Error != nil {
		t.Fatalf("param-key call failed: %+v", first.Error)
	}
	if got := sawKey.Load().(string); got != "param-key" {
		t.Fatalf("ctx idempotency key = %q, want param-key", got)
	}
	if got := sawParams.Load().(string); got != `{"a":1,"b":2}` {
		t.Fatalf("handler params = %s, want idempotency_key stripped", got)
	}

	// Envelope key with reordered params must replay the same cached result.
	second := idemCall(t, reg, localCallerCtx(), idemRequest(`"2"`, "write.params", "param-key", `{"a":1,"b":2}`))
	if second.Error != nil {
		t.Fatalf("envelope-key replay failed: %+v", second.Error)
	}
	if string(second.Result) != string(first.Result) {
		t.Fatalf("param vs envelope key mismatch: %s vs %s", second.Result, first.Result)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
}

func TestIdempotencyRunsAfterAuthAndCannotBePoisoned(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	reg.RegisterWithMeta("write.secure", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			calls.Add(1)
			return map[string]bool{"ok": true}, nil
		})
	// Auth first: unauthenticated requests must not create ledger rows.
	reg.Use(AuthMiddleware(reg, pairedValidator(1, protocol.ScopeChatSend)))
	reg.Use(IdempotencyMiddleware(reg, store, nil))

	// Missing caller context with a valid key must be rejected before the
	// idempotency table is touched.
	unauth := idemCall(t, reg, context.Background(), idemRequest(`"1"`, "write.secure", "poison-key", `{}`))
	if unauth.Error == nil || unauth.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("unauthenticated error = %+v, want unauthorized", unauth.Error)
	}
	var rows int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM rpc_idempotency`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("ledger rows after unauthorized call = %d, want 0", rows)
	}
	if calls.Load() != 0 {
		t.Fatalf("handler ran for unauthorized call")
	}

	// A stale scope revision is also rejected before idempotency claim.
	stale := idemCall(t, reg, pairedCallerCtx("dev-1", 0, protocol.ScopeChatSend), idemRequest(`"2"`, "write.secure", "poison-key", `{}`))
	if stale.Error == nil || stale.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("stale rev error = %+v, want forbidden_scope", stale.Error)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM rpc_idempotency`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("ledger rows after stale call = %d, want 0", rows)
	}

	// A legitimate paired call with the same key now succeeds and owns the row.
	ok := idemCall(t, reg, pairedCallerCtx("dev-1", 1, protocol.ScopeChatSend), idemRequest(`"3"`, "write.secure", "poison-key", `{}`))
	if ok.Error != nil {
		t.Fatalf("authorized call failed: %+v", ok.Error)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
}

func TestIdempotencyNilResultReplayKeepsWireShape(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	reg.RegisterWithMeta("write.nil", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			calls.Add(1)
			return nil, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))

	first := idemCall(t, reg, localCallerCtx(), idemRequest(`"1"`, "write.nil", "nil-key", `{}`))
	second := idemCall(t, reg, localCallerCtx(), idemRequest(`"2"`, "write.nil", "nil-key", `{}`))
	if first.Error != nil || second.Error != nil {
		t.Fatalf("nil-result calls failed: %+v / %+v", first.Error, second.Error)
	}
	if len(first.Result) != 0 || len(second.Result) != 0 {
		t.Fatalf("nil-result replay changed wire shape: first=%q second=%q", first.Result, second.Result)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
}

func TestIdempotencyOpenCleansOrphansAndPurgesExpired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idem.sqlite")
	store, err := OpenIdempotencyStoreWithTTL(path, time.Hour)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	// Leave one in-flight row behind as if the daemon died mid-call, and one
	// completed row whose TTL has already passed.
	if _, claimed, err := store.claim("local-ipc", "write.op", "orphan", "h1", time.Now()); err != nil || !claimed {
		t.Fatalf("claim orphan: claimed=%v err=%v", claimed, err)
	}
	if _, claimed, err := store.claim("local-ipc", "write.op", "stale", "h2", time.Now()); err != nil || !claimed {
		t.Fatalf("claim stale: claimed=%v err=%v", claimed, err)
	}
	if err := store.finishSucceeded("local-ipc", "write.op", "stale", `{"ok":true}`, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE rpc_idempotency SET expires_at = ? WHERE idempotency_key = ?`,
		time.Now().Add(-time.Minute).UnixMilli(), "stale"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenIdempotencyStoreWithTTL(path, time.Hour)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	var remaining int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM rpc_idempotency`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("rows after reopen = %d, want 0 (orphan in-flight and expired purged)", remaining)
	}

	// PurgeExpired removes only rows past their TTL and reports the count.
	for _, key := range []string{"expired", "live"} {
		if _, claimed, err := reopened.claim("local-ipc", "write.op", key, "h-"+key, time.Now()); err != nil || !claimed {
			t.Fatalf("claim %s: claimed=%v err=%v", key, claimed, err)
		}
		if err := reopened.finishSucceeded("local-ipc", "write.op", key, `{"ok":true}`, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reopened.db.Exec(`UPDATE rpc_idempotency SET expires_at = ? WHERE idempotency_key = ?`,
		time.Now().Add(-time.Minute).UnixMilli(), "expired"); err != nil {
		t.Fatal(err)
	}
	purged, err := reopened.PurgeExpired()
	if err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	if purged != 1 {
		t.Fatalf("PurgeExpired removed %d rows, want 1", purged)
	}
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM rpc_idempotency`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("rows after purge = %d, want 1", remaining)
	}
	var liveKey string
	if err := reopened.db.QueryRow(`SELECT idempotency_key FROM rpc_idempotency`).Scan(&liveKey); err != nil {
		t.Fatal(err)
	}
	if liveKey != "live" {
		t.Fatalf("surviving key = %q, want live", liveKey)
	}
}

func TestIdempotencyKeySourceValidation(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	var sawKey atomic.Value
	var sawParams atomic.Value
	reg.RegisterWithMeta("write.params", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(ctx context.Context, params json.RawMessage) (any, error) {
			calls.Add(1)
			sawKey.Store(IdempotencyKeyFromContext(ctx))
			sawParams.Store(string(params))
			return map[string]bool{"ok": true}, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))
	ctx := localCallerCtx()

	// A non-string params-level key (including null) is rejected before the
	// handler runs.
	for _, raw := range []string{
		`{"id":"1","method":"write.params","params":{"idempotency_key":123}}`,
		`{"id":"1b","method":"write.params","params":{"idempotency_key":null}}`,
		`{"id":"1c","method":"write.params","params":{"idempotency_key":true}}`,
	} {
		badType := idemCall(t, reg, ctx, []byte(raw))
		if badType.Error == nil || badType.Error.Code != protocol.CodeInvalidParams {
			t.Fatalf("non-string params key %s error = %+v, want invalid_params", raw, badType.Error)
		}
	}

	// Supplying the key in both the envelope and params is rejected, even when
	// both values are identical.
	for _, raw := range []string{
		`{"id":"2","method":"write.params","idempotency_key":"env","params":{"idempotency_key":"param","a":1}}`,
		`{"id":"3","method":"write.params","idempotency_key":"same","params":{"idempotency_key":"same","a":1}}`,
	} {
		conflict := idemCall(t, reg, ctx, []byte(raw))
		if conflict.Error == nil || conflict.Error.Code != protocol.CodeInvalidParams {
			t.Fatalf("dual key source %s error = %+v, want invalid_params", raw, conflict.Error)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("handler calls after rejected keys = %d, want 0", calls.Load())
	}

	// A well-formed params key is stripped before the handler sees params.
	ok := idemCall(t, reg, ctx, []byte(`{"id":"4","method":"write.params","params":{"idempotency_key":"only-param","a":1}}`))
	if ok.Error != nil {
		t.Fatalf("param key call failed: %+v", ok.Error)
	}
	if got := sawKey.Load().(string); got != "only-param" {
		t.Fatalf("context key = %q, want only-param", got)
	}
	if got := sawParams.Load().(string); got != `{"a":1}` {
		t.Fatalf("handler params = %s, want idempotency_key stripped", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
}

func TestIdempotencyTerminalReplayPreservesData(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	reg.RegisterWithMeta("write.terminal.data", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			calls.Add(1)
			return nil, &protocol.Error{
				Code:    protocol.CodeNotFound,
				Message: "missing entity",
				Data:    map[string]any{"entity": "topic-7", "retryable": false},
			}
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))
	ctx := localCallerCtx()

	first := idemCall(t, reg, ctx, idemRequest(`"1"`, "write.terminal.data", "term-data-1", `{}`))
	if first.Error == nil || first.Error.Code != protocol.CodeNotFound {
		t.Fatalf("first terminal error = %+v, want not_found", first.Error)
	}
	second := idemCall(t, reg, ctx, idemRequest(`"2"`, "write.terminal.data", "term-data-1", `{}`))
	if second.Error == nil || second.Error.Code != protocol.CodeNotFound || second.Error.Message != "missing entity" {
		t.Fatalf("replayed terminal error = %+v, want not_found", second.Error)
	}
	firstData, _ := json.Marshal(first.Error.Data)
	secondData, _ := json.Marshal(second.Error.Data)
	if string(firstData) != string(secondData) || string(secondData) != `{"entity":"topic-7","retryable":false}` {
		t.Fatalf("terminal error data not preserved: first=%s second=%s", firstData, secondData)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
}

func TestIdempotencyFinishFailureReleasesInFlight(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var terminalCalls atomic.Int32
	reg.RegisterWithMeta("write.terminal.failfinish", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			terminalCalls.Add(1)
			return nil, protocol.Errorf(protocol.CodeNotFound, "missing entity")
		})
	var successCalls atomic.Int32
	reg.RegisterWithMeta("write.success.failfinish", ScopedMeta(true, false, protocol.ScopeChatSend),
		func(context.Context, json.RawMessage) (any, error) {
			successCalls.Add(1)
			return map[string]bool{"ok": true}, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))
	ctx := localCallerCtx()

	if _, err := store.db.Exec(`CREATE TRIGGER fail_terminal_state BEFORE UPDATE OF state ON rpc_idempotency
		WHEN NEW.state = 'failed_terminal'
		BEGIN SELECT RAISE(ABORT, 'forced terminal write failure'); END`); err != nil {
		t.Fatalf("create terminal trigger: %v", err)
	}
	first := idemCall(t, reg, ctx, idemRequest(`"1"`, "write.terminal.failfinish", "term-finish-fail", `{}`))
	if first.Error == nil || first.Error.Code != protocol.CodeInternal {
		t.Fatalf("terminal write failure error = %+v, want internal", first.Error)
	}
	var rows int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM rpc_idempotency`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("rows after terminal finish failure = %d, want 0 (in-flight released)", rows)
	}
	if _, err := store.db.Exec(`DROP TRIGGER fail_terminal_state`); err != nil {
		t.Fatalf("drop terminal trigger: %v", err)
	}
	retry := idemCall(t, reg, ctx, idemRequest(`"2"`, "write.terminal.failfinish", "term-finish-fail", `{}`))
	if retry.Error == nil || retry.Error.Code != protocol.CodeNotFound {
		t.Fatalf("retry after finish failure = %+v, want handler's not_found", retry.Error)
	}
	if terminalCalls.Load() != 2 {
		t.Fatalf("terminal handler calls = %d, want 2 (released key reran)", terminalCalls.Load())
	}

	if _, err := store.db.Exec(`CREATE TRIGGER fail_success_state BEFORE UPDATE OF state ON rpc_idempotency
		WHEN NEW.state = 'succeeded'
		BEGIN SELECT RAISE(ABORT, 'forced success write failure'); END`); err != nil {
		t.Fatalf("create success trigger: %v", err)
	}
	firstSuccess := idemCall(t, reg, ctx, idemRequest(`"3"`, "write.success.failfinish", "success-finish-fail", `{}`))
	if firstSuccess.Error == nil || firstSuccess.Error.Code != protocol.CodeInternal {
		t.Fatalf("success write failure error = %+v, want internal", firstSuccess.Error)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM rpc_idempotency WHERE idempotency_key = ?`,
		"success-finish-fail").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("rows after success finish failure = %d, want 0 (in-flight released)", rows)
	}
	if _, err := store.db.Exec(`DROP TRIGGER fail_success_state`); err != nil {
		t.Fatalf("drop success trigger: %v", err)
	}
	retrySuccess := idemCall(t, reg, ctx, idemRequest(`"4"`, "write.success.failfinish", "success-finish-fail", `{}`))
	if retrySuccess.Error != nil {
		t.Fatalf("retry after success finish failure failed: %+v", retrySuccess.Error)
	}
	if successCalls.Load() != 2 {
		t.Fatalf("success handler calls = %d, want 2 (released key reran)", successCalls.Load())
	}
}

func TestIdempotencySkipsReadOnlyMethods(t *testing.T) {
	store := openTestIdemStore(t, filepath.Join(t.TempDir(), "idem.sqlite"), IdempotencyTTL)
	defer store.Close()

	reg := NewRegistry()
	var calls atomic.Int32
	reg.RegisterWithMeta("read.op", ScopedMeta(false, true, protocol.ScopeChatRead),
		func(_ context.Context, params json.RawMessage) (any, error) {
			n := calls.Add(1)
			var in struct {
				Value int `json:"value"`
			}
			_ = json.Unmarshal(params, &in)
			return map[string]any{"n": n, "value": in.Value}, nil
		})
	reg.Use(IdempotencyMiddleware(reg, store, nil))

	callers := map[string]context.Context{
		"local":  localCallerCtx(),
		"paired": pairedCallerCtx("dev-1", 1, protocol.ScopeChatRead),
	}
	for name, ctx := range callers {
		calls.Store(0)
		first := idemCall(t, reg, ctx, idemRequest(`"1"`, "read.op", "read-key", `{"value":1}`))
		if first.Error != nil {
			t.Fatalf("%s: first read failed: %+v", name, first.Error)
		}
		second := idemCall(t, reg, ctx, idemRequest(`"2"`, "read.op", "read-key", `{"value":2}`))
		if second.Error != nil {
			t.Fatalf("%s: second read with different params failed: %+v", name, second.Error)
		}
		var out struct {
			N     int `json:"n"`
			Value int `json:"value"`
		}
		if err := json.Unmarshal(second.Result, &out); err != nil {
			t.Fatalf("%s: decode read result: %v (%s)", name, err, second.Result)
		}
		if out.Value != 2 || out.N != 2 {
			t.Fatalf("%s: second read result = %+v, want fresh handler call with value 2", name, out)
		}
		if calls.Load() != 2 {
			t.Fatalf("%s: handler calls = %d, want 2", name, calls.Load())
		}
	}

	var rows int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM rpc_idempotency`).Scan(&rows); err != nil {
		t.Fatalf("count idempotency rows: %v", err)
	}
	if rows != 0 {
		t.Fatalf("read-only calls wrote %d idempotency rows, want 0", rows)
	}
}
