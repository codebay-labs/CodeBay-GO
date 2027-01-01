package chatbridge

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type workspaceKnowledgeResponse struct {
	Items []protocol.KnowledgeItem `json:"items"`
}

// Reuse the scoped daemon search for both an empty-query list and a search.
// Artifact links carry immutable source metadata only; reading content remains
// behind the existing workspace/file read permission and explicit user action.
func (s *Server) handleWorkspaceKnowledge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.workspace.knowledge"))
	if err != nil || !validID(q["group_id"]) || len(q["q"]) > 256 || !utf8.ValidString(q["q"]) {
		writeError(w, http.StatusBadRequest, "invalid knowledge query")
		return
	}
	limit := 40
	if raw := q["limit"]; raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 100 {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return
		}
	}
	history := false
	if raw := q["include_history"]; raw != "" {
		history, err = strconv.ParseBool(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid include_history")
			return
		}
	}
	b, ok := s.backend.(deliverablesBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	out := workspaceKnowledgeResponse{Items: []protocol.KnowledgeItem{}}
	err = b.deliverablesCall(ctx, protocol.MethodChannelsKnowledgeSearch, map[string]any{"channel_id": q["group_id"], "query": strings.TrimSpace(q["q"]), "limit": limit, "compact": true, "include_history": history}, &out.Items)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if out.Items == nil {
		out.Items = []protocol.KnowledgeItem{}
	}
	writeBoundedJSON(w, http.StatusOK, out, maxWorkspaceResponseBytes)
}
