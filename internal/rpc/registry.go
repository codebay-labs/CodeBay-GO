// Package rpc dispatches control-plane requests over the daemon's IPC socket.
package rpc

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Handler answers one method. Params is the raw JSON body so a handler can
// choose its own request struct without the registry knowing its shape.
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

// Registry maps method names to handlers and owns the event sequence counter.
type Registry struct {
	mu      sync.RWMutex
	methods map[string]Handler
	seq     atomic.Uint64
}

func NewRegistry() *Registry {
	return &Registry{methods: map[string]Handler{}}
}

// Register panics on a duplicate: two handlers for one method would make the
// answer depend on registration order.
func (r *Registry) Register(method string, h Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.methods[method]; exists {
		panic("rpc: duplicate method " + method)
	}
	r.methods[method] = h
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
	r.mu.RLock()
	h, ok := r.methods[req.Method]
	r.mu.RUnlock()
	if !ok {
		return protocol.EncodeResponse(req.ID, nil,
			protocol.Errorf(protocol.CodeMethodNotFound, "unknown method %q", req.Method))
	}
	defer func() {
		if p := recover(); p != nil {
			out = protocol.EncodeResponse(req.ID, nil,
				protocol.Errorf(protocol.CodeInternal, "handler panic: %v", p))
		}
	}()
	result, err := h(ctx, req.Params)
	out = protocol.EncodeResponse(req.ID, result, err)
	// A response the transport cannot frame would desynchronise the client's
	// stream, so it becomes an error for this one call instead.
	if len(out) > maxResponse {
		return protocol.EncodeResponse(req.ID, nil,
			protocol.Errorf(protocol.CodeInternal,
				"the answer is %d bytes, past the %d byte frame limit", len(out), maxResponse))
	}
	return out
}

// maxResponse is the largest response a frame can carry, with room for the
// envelope: a result that does not fit has to become an error, not a short frame.
const maxResponse = (4 << 20) - 4096
