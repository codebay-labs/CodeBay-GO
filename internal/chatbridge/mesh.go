package chatbridge

import "net/http"

// MeshStatus advertises authorized routes without pairing codes or tokens.
type MeshStatus struct {
	Directory        map[string]PairRoutes `json:"directory"`
	DirectoryVersion uint64                `json:"directory_version,omitempty"`
	Managed          bool                  `json:"managed,omitempty"`
	Online           int                   `json:"online"`
	Copies           int                   `json:"copies"`
	Workspace        string                `json:"workspace"`
	Node             int                   `json:"node"`
	Owner            int                   `json:"owner"`
	Progress         map[string]int64      `json:"progress"`
	HistorySince     int64                 `json:"history_since,omitempty"`
}

func (s *Server) handleMesh(w http.ResponseWriter, r *http.Request) {
	backend, ok := s.backend.(*IPCBackend)
	if !ok || backend.Mesh == nil {
		writeError(w, http.StatusNotFound, "mesh disabled")
		return
	}
	group := r.URL.Query().Get("group_id")
	if len(group) > defaultMaxIDBytes {
		writeError(w, http.StatusBadRequest, "invalid group")
		return
	}
	status, err := backend.Mesh(group)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "mesh not ready")
		return
	}
	if status.HistorySince > 0 && r.URL.Query().Get("history_window") != "1" {
		writeError(w, http.StatusServiceUnavailable, "client must support bounded mesh history")
		return
	}
	writeJSON(w, http.StatusOK, status)
}
