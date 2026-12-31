package relay

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"time"
)

// TunnelProtocolVersion is the relay stream multiplexing protocol. Version 1
// forwarded plaintext HTTP frames and is intentionally rejected.
const TunnelProtocolVersion = 2

const (
	// MaxStreamFrameBytes bounds one opaque binary frame in either direction.
	MaxStreamFrameBytes = 64 << 10
	// Both directions share a bounded grace period for a temporarily full queue.
	streamBurstTimeout = 500 * time.Millisecond
	// StreamLifetime bounds one phone tunnel stream, including TLS handshake.
	StreamLifetime = 120 * time.Second
)

// Frame is one JSON control message exchanged between desktop tunnel and relay.
// Binary data never travels in JSON: it uses binary frames prefixed with an
// 8-byte big-endian stream ID on the desktop socket and raw binary frames on
// the phone socket. TLS is terminated inside that opaque byte stream.
type Frame struct {
	Type     string `json:"type"`
	Key      string `json:"key,omitempty"`
	Target   string `json:"target,omitempty"`
	Name     string `json:"name,omitempty"`
	Error    string `json:"error,omitempty"`
	Remote   string `json:"remote,omitempty"`
	Protocol int    `json:"proto,omitempty"`
	Stream   uint64 `json:"stream,omitempty"`
}

func marshalFrame(f Frame) ([]byte, error) { return json.Marshal(f) }

func encodeStreamFrame(id uint64, payload []byte) []byte {
	frame := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint64(frame[:8], id)
	copy(frame[8:], payload)
	return frame
}

func decodeStreamFrame(raw []byte) (uint64, []byte, bool) {
	if len(raw) < 9 {
		return 0, nil, false
	}
	return binary.BigEndian.Uint64(raw[:8]), raw[8:], true
}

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
