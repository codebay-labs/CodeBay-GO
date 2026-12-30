package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type methodContextKey struct{}

// MethodFromContext returns the RPC method currently being dispatched.
func MethodFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	method, _ := ctx.Value(methodContextKey{}).(string)
	return method
}

// DeviceSnapshot is the live authorization state of a paired device, queried
// on every call so revocations take effect immediately.
type DeviceSnapshot struct {
	DeviceID string
	Scopes   []string
	ScopeRev uint64
	Paired   bool
}

// DeviceValidator resolves a device ID to its current pair state and scopes.
// It must consult authoritative storage, not a stale cache.
type DeviceValidator func(deviceID string) (DeviceSnapshot, bool)

// Valid reports whether the metadata can authorize a method.
func (m MethodMeta) Valid() bool {
	if !m.Declared {
		return false
	}
	if m.LocalOnly && m.Public {
		return false
	}
	if m.LocalOnly {
		return len(m.RequiredScopes) == 0 && len(m.AnyOfScopes) == 0
	}
	if m.Public {
		return len(m.RequiredScopes) == 0 && len(m.AnyOfScopes) == 0
	}
	if len(m.RequiredScopes) > 0 && len(m.AnyOfScopes) > 0 {
		return false
	}
	return len(m.RequiredScopes) > 0 || len(m.AnyOfScopes) > 0
}

// AuthMiddleware enforces caller identity, per-method metadata, local-only
// restrictions and live paired-device scopes. It fails closed: missing caller
// context, undeclared metadata, unknown callers and devices that cannot be
// resolved are rejected.
func AuthMiddleware(reg *Registry, validator DeviceValidator) Middleware {
	return func(next Handler) Handler {
		return func(ctx context.Context, params json.RawMessage) (any, error) {
			caller, ok := protocol.CallerFromContext(ctx)
			if !ok || caller == nil || caller.Kind == "" {
				return nil, protocol.Errorf(protocol.CodeUnauthorized, "caller context is missing")
			}
			method := MethodFromContext(ctx)
			meta, ok := reg.MethodMeta(method)
			if !ok || !meta.Valid() {
				return nil, protocol.Errorf(protocol.CodeUnauthorized,
					"method %q has no valid authorization metadata", method)
			}
			if meta.LocalOnly && caller.Kind != protocol.CallerLocalIPC {
				return nil, localOnlyError(method)
			}
			switch caller.Kind {
			case protocol.CallerLocalIPC:
				return next(ctx, params)
			case protocol.CallerOptionalToken:
				return next(ctx, params)
			case protocol.CallerPairedDevice:
				if validator == nil {
					return nil, protocol.Errorf(protocol.CodeUnauthorized, "device validator is unavailable")
				}
				snap, found := validator(caller.DeviceID)
				if !found || !snap.Paired || snap.DeviceID == "" || snap.DeviceID != caller.DeviceID {
					return nil, protocol.Errorf(protocol.CodeUnauthorized, "device is not paired")
				}
				// Reject zero or mismatched revisions: callers must prove they
				// hold the current revision, and an uninitialized revision must
				// never authorize a request.
				if snap.ScopeRev == 0 || snap.ScopeRev != caller.ScopeRev {
					return nil, protocol.Errorf(protocol.CodeForbiddenScope,
						"scope revision is stale; re-authenticate the device")
				}
				// Downstream handlers must only see the authoritative scopes
				// resolved from storage, never request-supplied scopes.
				authCtx := protocol.WithCaller(ctx, &protocol.CallerContext{
					Kind:      protocol.CallerPairedDevice,
					DeviceID:  snap.DeviceID,
					Scopes:    append([]string(nil), snap.Scopes...),
					ScopeRev:  snap.ScopeRev,
					Transport: caller.Transport,
				})
				if meta.Public {
					return next(authCtx, params)
				}
				for _, required := range meta.RequiredScopes {
					if !scopeHeld(snap.Scopes, required) {
						return nil, protocol.Errorf(protocol.CodeForbiddenScope,
							"device is missing required scope %q", required)
					}
				}
				if len(meta.AnyOfScopes) > 0 {
					held := false
					for _, allowed := range meta.AnyOfScopes {
						if scopeHeld(snap.Scopes, allowed) {
							held = true
							break
						}
					}
					if !held {
						return nil, protocol.Errorf(protocol.CodeForbiddenScope,
							"device is missing one of the required scopes %s", strings.Join(meta.AnyOfScopes, ", "))
					}
				}
				return next(authCtx, params)
			default:
				return nil, protocol.Errorf(protocol.CodeUnauthorized,
					"unknown caller kind %q", caller.Kind)
			}
		}
	}
}

func localOnlyError(method string) error {
	return protocol.Errorf(protocol.CodeLocalOnly, "method %q is only available on the local IPC socket", method)
}

func scopeHeld(scopes []string, required string) bool {
	for _, scope := range scopes {
		if scope == required {
			return true
		}
	}
	return false
}

// ValidateAllMeta verifies that every registered method carries complete,
// valid authorization metadata. It returns one error describing all problems so
// a startup check (and tests) can report the full gap at once.
func (r *Registry) ValidateAllMeta() error {
	r.mu.RLock()
	methods := make([]string, 0, len(r.methods))
	for method := range r.methods {
		methods = append(methods, method)
	}
	metas := make(map[string]MethodMeta, len(r.meta))
	for method, meta := range r.meta {
		if len(meta.RequiredScopes) > 0 {
			meta.RequiredScopes = append([]string(nil), meta.RequiredScopes...)
		}
		if len(meta.AnyOfScopes) > 0 {
			meta.AnyOfScopes = append([]string(nil), meta.AnyOfScopes...)
		}
		metas[method] = meta
	}
	r.mu.RUnlock()
	sort.Strings(methods)

	var problems []string
	for _, method := range methods {
		meta := metas[method]
		if !meta.Declared {
			problems = append(problems, fmt.Sprintf("%s: undeclared metadata", method))
			continue
		}
		if meta.LocalOnly && meta.Public {
			problems = append(problems, fmt.Sprintf("%s: cannot be both local-only and public", method))
		}
		if meta.LocalOnly && (len(meta.RequiredScopes) > 0 || len(meta.AnyOfScopes) > 0) {
			problems = append(problems, fmt.Sprintf("%s: local-only method must not declare scopes", method))
		}
		if !meta.LocalOnly && !meta.Public && len(meta.RequiredScopes) == 0 && len(meta.AnyOfScopes) == 0 {
			problems = append(problems, fmt.Sprintf("%s: no required scopes", method))
		}
		if len(meta.RequiredScopes) > 0 && len(meta.AnyOfScopes) > 0 {
			problems = append(problems, fmt.Sprintf("%s: cannot require both required_scopes and any_of_scopes", method))
		}
		if meta.Public && (len(meta.RequiredScopes) > 0 || len(meta.AnyOfScopes) > 0) {
			problems = append(problems, fmt.Sprintf("%s: public method must not require scopes", method))
		}
		scopes := append(append([]string(nil), meta.RequiredScopes...), meta.AnyOfScopes...)
		for _, scope := range scopes {
			if !protocol.IsKnownScope(scope) {
				problems = append(problems, fmt.Sprintf("%s: unknown scope %q", method, scope))
				continue
			}
			if !meta.LocalOnly && !protocol.IsAssignableMobileScope(scope) {
				problems = append(problems, fmt.Sprintf("%s: scope %q is not assignable to paired devices", method, scope))
			}
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("rpc metadata validation failed: %s", strings.Join(problems, "; "))
	}
	return nil
}
