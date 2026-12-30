package aiapi

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// KeyStatusResult reports whether an API key is stored on this machine. It
// deliberately carries no key material: no AI RPC ever returns the plaintext
// key to a client.
type KeyStatusResult struct {
	Configured bool `json:"configured"`
}

// KeySetParams is the request body of ai.key.set. An empty or whitespace-only
// key removes the stored key.
type KeySetParams struct {
	Key string `json:"key"`
}

// KeyStatus answers ai.key.status.
func (s *Service) KeyStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	return KeyStatusResult{Configured: strings.TrimSpace(s.keyStore.Load()) != ""}, nil
}

// KeySet answers ai.key.set.
func (s *Service) KeySet(ctx context.Context, raw json.RawMessage) (any, error) {
	var p KeySetParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
	}
	if err := s.keyStore.Save(p.Key); err != nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "save AI key: %v", err)
	}
	return KeyStatusResult{Configured: strings.TrimSpace(s.keyStore.Load()) != ""}, nil
}
