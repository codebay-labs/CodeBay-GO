// Package rpc dispatches control-plane requests over the daemon's IPC socket.
package rpc

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Handler answers one method. Params is the raw JSON body so a handler can
// choose its own request struct without the registry knowing its shape.
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

// Middleware wraps a handler, typically to enforce cross-cutting concerns such
// as authentication. The method name is available through MethodFromContext.
type Middleware func(next Handler) Handler

// MethodMeta is the mandatory authorization metadata for an RPC method.
// Handlers registered without metadata fail closed whenever AuthMiddleware is
// installed.
type MethodMeta struct {
	RequiredScopes []string
	// AnyOfScopes grants access when the caller holds at least one of the
	// listed scopes. It is mutually exclusive with RequiredScopes.
	AnyOfScopes []string
	LocalOnly   bool
	Public      bool
	Mutating    bool
	Idempotent  bool
	// HostRoutable marks a method whose params may carry a "host" field naming
	// an SSH machine. HostRouteMiddleware forwards such calls to the daemon on
	// that host and strips "host" before the local handler runs. Methods that
	// already interpret a "host" param themselves must leave this false.
	HostRoutable bool
	Declared     bool
}

// LocalOnlyMeta builds metadata for a host-only method. LocalOnly methods are
// reachable only through the local IPC socket, regardless of device scopes.
func LocalOnlyMeta(mutating, idempotent bool) MethodMeta {
	return MethodMeta{LocalOnly: true, Mutating: mutating, Idempotent: idempotent}
}

// PublicMeta builds metadata for a method that requires an authenticated caller
// but no specific scope, such as capability/version handshakes.
func PublicMeta(idempotent bool) MethodMeta {
	return MethodMeta{Public: true, Idempotent: idempotent}
}

// ScopedMeta builds metadata for a paired-device-reachable method that requires
// every listed scope.
func ScopedMeta(mutating, idempotent bool, scopes ...string) MethodMeta {
	return MethodMeta{
		RequiredScopes: append([]string(nil), scopes...),
		Mutating:       mutating,
		Idempotent:     idempotent,
	}
}

// ScopedAnyMeta builds metadata for a method that requires any one of the
// listed scopes (OR semantics). RequiredScopes (AND semantics) and AnyOfScopes
// are mutually exclusive.
func ScopedAnyMeta(mutating, idempotent bool, scopes ...string) MethodMeta {
	return MethodMeta{
		AnyOfScopes: append([]string(nil), scopes...),
		Mutating:    mutating,
		Idempotent:  idempotent,
	}
}

// HostRouted marks meta as eligible for forwarding when params carry a host
// machine name. LocalOnly metadata may be routed too: the local daemon checks
// the caller (rejecting paired devices) and the remote daemon receives the
// forwarded call over its local stdio transport.
func (m MethodMeta) HostRouted() MethodMeta {
	m.HostRoutable = true
	return m
}

// Registry maps method names to handlers and owns the event sequence counter.
type Registry struct {
	mu      sync.RWMutex
	methods map[string]Handler
	meta    map[string]MethodMeta
	chain   []Middleware
	seq     atomic.Uint64
}

func NewRegistry() *Registry {
	return &Registry{methods: map[string]Handler{}, meta: map[string]MethodMeta{}}
}

// Register panics on a duplicate: two handlers for one method would make the
// answer depend on registration order. It does not declare authorization
// metadata, so AuthMiddleware refuses the method until it is migrated to
// RegisterWithMeta.
func (r *Registry) Register(method string, h Handler) {
	r.register(method, MethodMeta{}, h)
}

// RegisterWithMeta registers a method together with its authorization metadata.
// The metadata is marked Declared automatically.
func (r *Registry) RegisterWithMeta(method string, meta MethodMeta, h Handler) {
	meta.Declared = true
	if len(meta.RequiredScopes) > 0 {
		meta.RequiredScopes = append([]string(nil), meta.RequiredScopes...)
	}
	if len(meta.AnyOfScopes) > 0 {
		meta.AnyOfScopes = append([]string(nil), meta.AnyOfScopes...)
	}
	r.register(method, meta, h)
}

func (r *Registry) register(method string, meta MethodMeta, h Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.methods[method]; exists {
		panic("rpc: duplicate method " + method)
	}
	r.methods[method] = h
	r.meta[method] = meta
}

// Use appends a middleware to the dispatch chain. Middleware runs in the order
// it was added.
func (r *Registry) Use(mw Middleware) {
	if mw == nil {
		return
	}
	r.mu.Lock()
	r.chain = append(r.chain, mw)
	r.mu.Unlock()
}

// MethodMeta returns a copy of the metadata declared for method.
func (r *Registry) MethodMeta(method string) (MethodMeta, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	meta, ok := r.meta[method]
	if !ok {
		return MethodMeta{}, false
	}
	if len(meta.RequiredScopes) > 0 {
		meta.RequiredScopes = append([]string(nil), meta.RequiredScopes...)
	}
	if len(meta.AnyOfScopes) > 0 {
		meta.AnyOfScopes = append([]string(nil), meta.AnyOfScopes...)
	}
	return meta, true
}

// Methods lists every registered method, sorted, for the capability handshake.
func (r *Registry) Methods() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.methods))
	for name := range r.methods {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// NextSeq reserves the next event sequence number.
func (r *Registry) NextSeq() uint64 { return r.seq.Add(1) }

// Handle decodes one request, runs its handler, and always returns a response
// payload: a client must never be left waiting because a handler panicked.
func (r *Registry) Handle(ctx context.Context, payload []byte) (out []byte) {
	req, err := protocol.DecodeRequest(payload)
	if err != nil {
		return protocol.EncodeResponse(nil, nil, err)
	}
	params := req.Params
	envelopeKey := strings.TrimSpace(req.IdempotencyKey)
	paramKey, stripped, present, keyErr := ExtractIdempotencyKeyFromParams(params)
	if keyErr != nil {
		return protocol.EncodeResponse(req.ID, nil, keyErr)
	}
	if present {
		if envelopeKey != "" {
			return protocol.EncodeResponse(req.ID, nil, protocol.Errorf(protocol.CodeInvalidParams,
				"idempotency_key must not be supplied in both the request envelope and params"))
		}
		params = stripped
	}
	idemKey := envelopeKey
	if present {
		idemKey = paramKey
	}
	r.mu.RLock()
	h, ok := r.methods[req.Method]
	chain := append([]Middleware(nil), r.chain...)
	r.mu.RUnlock()
	if !ok {
		return protocol.EncodeResponse(req.ID, nil,
			protocol.Errorf(protocol.CodeMethodNotFound, "unknown method %q", req.Method))
	}
	// A client deadline follows requests through the local/remote daemon.
	if req.TimeoutMS > 0 {
		ms := req.TimeoutMS
		if ms > 10*60*1000 {
			ms = 10 * 60 * 1000
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
		defer cancel()
	}
	ctx = context.WithValue(ctx, methodContextKey{}, req.Method)
	ctx = context.WithValue(ctx, requestIDContextKey{}, req.ID)
	if idemKey != "" {
		ctx = context.WithValue(ctx, idempotencyKeyContextKey{}, idemKey)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		h = chain[i](h)
	}
	defer func() {
		if p := recover(); p != nil {
			out = protocol.EncodeResponse(req.ID, nil,
				protocol.Errorf(protocol.CodeInternal, "handler panic: %v", p))
		}
	}()
	result, err := h(ctx, params)
	out = protocol.EncodeResponse(req.ID, result, err)
	// A response the transport cannot frame would desynchronise the client's
	// stream, so it becomes an error for this one call instead.
	if len(out) > maxResponse {
		return protocol.EncodeResponse(req.ID, nil,
			protocol.Errorf(protocol.CodePayloadTooLarge,
				"the answer is %d bytes, past the %d byte frame limit", len(out), maxResponse))
	}
	return out
}

// requestIDContextKey carries the raw JSON request id for handlers that need to
// measure the complete response frame (for example event recovery pagination).
type requestIDContextKey struct{}

// RequestIDFromContext returns the raw JSON id of the request being handled, or
// nil when the context did not come from Registry.Handle.
func RequestIDFromContext(ctx context.Context) json.RawMessage {
	if ctx == nil {
		return nil
	}
	id, _ := ctx.Value(requestIDContextKey{}).(json.RawMessage)
	if len(id) == 0 {
		return nil
	}
	return append(json.RawMessage(nil), id...)
}

// maxResponse is the largest response a frame can carry, with room for the
// envelope: a result that does not fit has to become an error, not a short frame.
const maxResponse = protocol.MaxResponseBytes
