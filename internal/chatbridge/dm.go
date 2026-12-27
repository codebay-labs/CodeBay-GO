package chatbridge

import (
	"context"
	"net/http"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type dmRequest struct {
	GroupID  string `json:"group_id"`
	MemberID string `json:"member_id"`
}

func (b *IPCBackend) openDM(ctx context.Context, req dmRequest) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := b.call(ctx, protocol.MethodChannelsOpenDM, req, &out); err != nil {
		return "", err
	}
	if !validID(out.ID) {
		return "", ErrUpstream
	}
	return out.ID, nil
}

func (s *Server) handleOpenDM(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	var req dmRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if r.URL.RawQuery != "" || !validID(req.GroupID) || !validID(req.MemberID) {
		writeError(w, http.StatusBadRequest, "invalid member")
		return
	}
	backend, ok := s.backend.(interface {
		openDM(context.Context, dmRequest) (string, error)
	})
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	id, err := backend.openDM(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}
