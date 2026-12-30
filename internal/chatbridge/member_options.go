package chatbridge

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const memberOptionsRefreshTimeout = 18 * time.Second

// MemberOptionsRequest captures query parameters for GET /v1/member-options.
type MemberOptionsRequest = agentopts.OptionsRequest

// MemberOptionsResponse is the payload of GET /v1/member-options.
type MemberOptionsResponse = agentopts.OptionsResponse

// WorkspaceOption describes one registered desktop workspace.
type WorkspaceOption = agentopts.WorkspaceOption

// HostOption summarizes one known execution host (local or SSH).
type HostOption = agentopts.HostOption

// EngineOption describes one built-in agent engine and whether it is detected.
type EngineOption = agentopts.EngineOption

// BiliOptionStatus reports context-engine readiness for the requested host.
type BiliOptionStatus = agentopts.BiliOptionStatus

// ChoiceOption is one model, thinking-level, or permission-mode choice.
type ChoiceOption = agentopts.ChoiceOption

// SkillOption describes one discovered agent skill.
type SkillOption = agentopts.SkillOption

type memberOptionsBackend interface {
	memberOptions(ctx context.Context, req MemberOptionsRequest) (MemberOptionsResponse, error)
}

// memberOptions forwards the request to the daemon's agent.options RPC and
// normalizes nil collections so the wire payload always carries JSON arrays.
func (b *IPCBackend) memberOptions(ctx context.Context, req MemberOptionsRequest) (MemberOptionsResponse, error) {
	var resp agentopts.OptionsResponse
	if err := b.call(ctx, protocol.MethodAgentOptions, agentopts.OptionsRequest{
		Remote:    req.Remote,
		AgentKind: req.AgentKind,
		WorkDir:   req.WorkDir,
		Model:     req.Model,
		Refresh:   req.Refresh,
	}, &resp); err != nil {
		return agentopts.OptionsResponse{}, err
	}
	if resp.Workspaces == nil {
		resp.Workspaces = []agentopts.WorkspaceOption{}
	}
	if resp.Hosts == nil {
		resp.Hosts = []agentopts.HostOption{}
	}
	if resp.Engines == nil {
		resp.Engines = []agentopts.EngineOption{}
	}
	if resp.Models == nil {
		resp.Models = []agentopts.ChoiceOption{}
	}
	if resp.Thoughts == nil {
		resp.Thoughts = []agentopts.ChoiceOption{}
	}
	if resp.Modes == nil {
		resp.Modes = []agentopts.ChoiceOption{}
	}
	if resp.Skills == nil {
		resp.Skills = []agentopts.SkillOption{}
	}
	return resp, nil
}

func (s *Server) handleMemberOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, map[string]bool{
		"remote":     true,
		"agent_kind": true,
		"work_dir":   true,
		"model":      true,
		"refresh":    true,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	req := MemberOptionsRequest{
		Remote:    strings.TrimSpace(q["remote"]),
		AgentKind: strings.TrimSpace(q["agent_kind"]),
		WorkDir:   strings.TrimSpace(q["work_dir"]),
		Model:     strings.TrimSpace(q["model"]),
	}
	if !validTextField(req.Remote, maxFieldValueBytes, true, false) ||
		!validTextField(req.AgentKind, maxFieldValueBytes, true, false) ||
		!validTextField(req.WorkDir, maxFieldWorkDirBytes, true, false) ||
		!validTextField(req.Model, maxFieldValueBytes, true, false) {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	if raw, ok := q["refresh"]; ok {
		switch raw {
		case "1", "true":
			req.Refresh = true
		case "0", "false", "":
			req.Refresh = false
		default:
			writeError(w, http.StatusBadRequest, "invalid refresh")
			return
		}
	}
	backend, ok := s.backend.(memberOptionsBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	timeout := s.upstreamTimeout
	if req.Refresh && timeout >= DefaultUpstreamTimeout {
		timeout = memberOptionsRefreshTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	resp, err := backend.memberOptions(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, resp, maxMemberResponseBytes)
}
