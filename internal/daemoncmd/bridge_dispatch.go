package daemoncmd

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// dispatchBridgeRPC executes one in-process bridge JSON-RPC request. It enforces
// fail-closed caller identity and always goes through the full middleware chain.
func (h *handler) dispatchBridgeRPC(ctx context.Context, rawReq []byte) ([]byte, error) {
	caller, ok := protocol.CallerFromContext(ctx)
	if !ok || caller == nil {
		return bridgeUnauthorizedFrame(), nil
	}
	switch caller.Kind {
	case protocol.CallerPairedDevice, protocol.CallerOptionalToken:
	default:
		return bridgeUnauthorizedFrame(), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reqBytes := h.prepareBridgeRequest(rawReq, caller.Kind)
	out := h.rpc.Handle(ctx, reqBytes)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func bridgeUnauthorizedFrame() []byte {
	return protocol.EncodeResponse(nil, nil, protocol.Errorf(protocol.CodeUnauthorized,
		"in-process bridge requires a remote caller identity"))
}

// prepareBridgeRequest normalizes the bridge idempotency key before the request
// enters the RPC middleware chain. Read-only methods always drop any envelope
// key, because one /v1 request may fan out into several reads that must not
// claim ledger entries. Paired devices get a synthetic key only for legacy
// non-idempotent mutating writes that omitted one; optional-token callers keep
// explicit keys untouched.
func (h *handler) prepareBridgeRequest(raw []byte, kind protocol.CallerKind) []byte {
	req, err := protocol.DecodeRequest(raw)
	if err != nil {
		return raw
	}
	meta, ok := h.rpc.MethodMeta(req.Method)
	if !ok || !meta.Mutating {
		return stripEnvelopeIdempotencyKey(raw)
	}
	if kind != protocol.CallerPairedDevice {
		return raw
	}
	if strings.TrimSpace(req.IdempotencyKey) != "" {
		return raw
	}
	if _, _, present, _ := rpc.ExtractIdempotencyKeyFromParams(req.Params); present {
		return raw
	}
	if meta.Idempotent {
		return raw
	}
	return setEnvelopeIdempotencyKey(raw, "v1bridge:"+rand.Text())
}

func stripEnvelopeIdempotencyKey(raw []byte) []byte {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return raw
	}
	if _, exists := envelope["idempotency_key"]; !exists {
		return raw
	}
	delete(envelope, "idempotency_key")
	out, err := json.Marshal(envelope)
	if err != nil {
		return raw
	}
	return out
}

func setEnvelopeIdempotencyKey(raw []byte, key string) []byte {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return raw
	}
	keyJSON, err := json.Marshal(key)
	if err != nil {
		return raw
	}
	envelope["idempotency_key"] = keyJSON
	out, err := json.Marshal(envelope)
	if err != nil {
		return raw
	}
	return out
}

// Arm the wakeup before replay so a concurrent broadcast cannot be lost.
func (h *handler) mobileBackend() *chatbridge.IPCBackend {
	b := chatbridge.NewInProcessBackend(h.dispatchBridgeRPC, chatbridge.DefaultUpstreamTimeout)
	b.V2 = func(ctx context.Context, raw []byte) ([]byte, error) {
		// Never expose desktop-only response shapes through a paired WebSocket.
		if req, err := protocol.DecodeRequest(raw); err == nil && protocol.BlobFromContext(ctx) == nil {
			meta, ok := h.rpc.MethodMeta(req.Method)
			if ok && !meta.LocalOnly && !mobileMethod(req.Method) {
				return protocol.EncodeResponse(req.ID, nil, protocol.Errorf(protocol.CodeForbiddenScope, "method has no mobile projection")), nil
			}
		}
		return h.rpc.Handle(ctx, raw), nil
	}
	b.Wake = func() <-chan struct{} {
		h.evMu.Lock()
		defer h.evMu.Unlock()
		if h.eventWake == nil {
			h.eventWake = make(chan struct{})
		}
		return h.eventWake
	}
	return b
}

func mobileMethod(name string) bool {
	switch name {
	case protocol.MethodPing, protocol.MethodVersion, protocol.MethodDaemonDescribe, protocol.MethodChannelsMessagesPage, "events.poll":
		return true
	}
	return strings.HasPrefix(name, "mobile.")
}
