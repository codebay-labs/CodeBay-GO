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

func (b *IPCBackend) openDMByProfile(ctx context.Context, profileID string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := b.call(ctx, protocol.MethodChannelsOpenDM, map[string]string{"profile_id": profileID}, &out); err != nil {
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
	var req struct {
		ProfileID string `json:"profile_id"`
		GroupID   string `json:"group_id"`
		MemberID  string `json:"member_id"`
	}
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid member")
		return
	}
	hasProfile := req.ProfileID != ""
	hasMember := req.GroupID != "" || req.MemberID != ""
	if hasProfile == hasMember {
		writeError(w, http.StatusBadRequest, "invalid member")
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	var (
		id  string
		err error
	)
	if hasProfile {
		if !validID(req.ProfileID) {
			writeError(w, http.StatusBadRequest, "invalid member")
			return
		}
		backend, ok := s.backend.(interface {
			openDMByProfile(context.Context, string) (string, error)
		})
		if !ok {
			writeBackendError(w, ErrUnavailable)
			return
		}
		id, err = backend.openDMByProfile(ctx, req.ProfileID)
	} else {
		if !validID(req.GroupID) || !validID(req.MemberID) {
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
		id, err = backend.openDM(ctx, dmRequest{GroupID: req.GroupID, MemberID: req.MemberID})
	}
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}
