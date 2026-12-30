package rpc

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// HostCaller forwards one host-routed RPC to the daemon running on host and
// returns its raw JSON result. Implementations must reject unknown or disabled
// hosts and map link failures to protocol errors (for example host_unavailable).
type HostCaller interface {
	CallHost(ctx context.Context, host, method string, params json.RawMessage) (json.RawMessage, error)
}

// HostRouteMiddleware routes HostRoutable methods whose params carry a
// non-empty "host" to the daemon that owns that machine. The "host" field is
// stripped before either the local handler or the remote call runs, so every
// handler keeps working against local paths on whichever machine executes it.
//
// Authorization runs before this middleware: a paired device must hold the
// method's scopes locally before anything is forwarded, and LocalOnly methods
// are rejected for paired devices before routing. Methods without HostRoutable
// metadata are never forwarded, even if their params happen to contain "host".
func HostRouteMiddleware(reg *Registry, caller HostCaller) Middleware {
	return func(next Handler) Handler {
		return func(ctx context.Context, params json.RawMessage) (any, error) {
			method := MethodFromContext(ctx)
			meta, ok := reg.MethodMeta(method)
			if !ok || !meta.HostRoutable {
				return next(ctx, params)
			}
			host, stripped, err := StripHostParam(params)
			if err != nil {
				return nil, err
			}
			if host == "" {
				return next(ctx, stripped)
			}
			if caller == nil {
				return nil, protocol.Errorf(protocol.CodeHostUnavailable, "host router is unavailable")
			}
			raw, err := caller.CallHost(ctx, host, method, stripped)
			if err != nil {
				return nil, err
			}
			if len(raw) == 0 || string(raw) == "null" {
				return nil, nil
			}
			return json.RawMessage(raw), nil
		}
	}
}

// StripHostParam removes the top-level "host" string from a JSON object body.
// A missing or empty host yields an empty host and the original params (minus
// the empty field). Non-object params with a host are rejected.
func StripHostParam(params json.RawMessage) (host string, stripped json.RawMessage, err error) {
	trimmed := strings.TrimSpace(string(params))
	if trimmed == "" || trimmed == "null" {
		return "", params, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return "", params, protocol.Errorf(protocol.CodeInvalidParams, "params must be a JSON object when host routing is enabled")
	}
	rawHost, present := fields["host"]
	if !present {
		return "", params, nil
	}
	var hostPtr *string
	if err := json.Unmarshal(rawHost, &hostPtr); err != nil || hostPtr == nil {
		return "", params, protocol.Errorf(protocol.CodeInvalidParams, "host must be a string")
	}
	host = strings.TrimSpace(*hostPtr)
	delete(fields, "host")
	if len(fields) == 0 {
		return host, json.RawMessage("{}"), nil
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return "", params, protocol.Errorf(protocol.CodeInternal, "encode params: %v", err)
	}
	return host, out, nil
}
