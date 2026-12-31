package chatbridge

import (
	"context"
	"net/http"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type preview struct {
	ID        int64  `json:"id"`
	Text      string `json:"text"`
	CreatedAt int64  `json:"created_at"`
}

type inboxResponse struct {
	SelfAvatar string             `json:"self_avatar,omitempty"`
	Groups     []Group            `json:"groups"`
	Topics     map[string][]Topic `json:"topics"`
	Previews   map[string]preview `json:"previews"`
}

func (b *IPCBackend) previews(ctx context.Context) (map[string]preview, error) {
	var out map[string]preview
	err := b.call(ctx, protocol.MethodChannelsPreviews, struct{}{}, &out)
	return out, err
}

func (s *Server) writeInbox(w http.ResponseWriter, r *http.Request, channels []ChannelInfo, groups []Group) {
	backend, ok := s.backend.(interface {
		previews(context.Context) (map[string]preview, error)
	})
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	latest, err := backend.previews(ctx)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	topics := make(map[string][]Topic)
	visible := make(map[string]preview)
	for _, ch := range channels {
		topics[ch.ID] = publicTopics(ch)
		for _, topic := range ch.Topics {
			if item, ok := latest[topic.ID]; ok {
				visible[topic.ID] = item
			}
		}
	}
	var avatar string
	if b, ok := s.backend.(*IPCBackend); ok && b.SelfAvatar != nil {
		avatar = safeAvatar(b.SelfAvatar())
	}
	writeJSON(w, http.StatusOK, inboxResponse{avatar, groups, topics, visible})
}
