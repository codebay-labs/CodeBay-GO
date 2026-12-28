package relay

import (
	"context"
	"encoding/json"
)

// Frame is one JSON message exchanged between desktop tunnel and relay.
type Frame struct {
	Type     string            `json:"type"`
	ID       any               `json:"id,omitempty"`
	ReqID    uint64            `json:"req_id,omitempty"`
	Key      string            `json:"key,omitempty"`
	Target   string            `json:"target,omitempty"`
	Name     string            `json:"name,omitempty"`
	Method   string            `json:"method,omitempty"`
	Path     string            `json:"path,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Body     string            `json:"body,omitempty"`
	Status   int               `json:"status,omitempty"`
	Error    string            `json:"error,omitempty"`
	Remote   string            `json:"remote,omitempty"`
	Protocol int               `json:"proto,omitempty"`
}

func marshalFrame(f Frame) ([]byte, error) { return json.Marshal(f) }

type trustedPeerKey struct{}

// WithTrustedPeer marks a request as forwarded by the authenticated relay
// tunnel. Only the local in-process tunnel sets this context value.
func WithTrustedPeer(ctx context.Context, peer string) context.Context {
	return context.WithValue(ctx, trustedPeerKey{}, peer)
}

// TrustedPeer reports the relay-forwarded peer address, if any.
func TrustedPeer(ctx context.Context) (string, bool) {
	peer, ok := ctx.Value(trustedPeerKey{}).(string)
	return peer, ok
}
