package chatbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// MobileProjection shares the compact serializers with legacy HTTP clients.
type MobileProjection struct {
	Path, Scope string
	Write       bool
	render      func(*Server, http.ResponseWriter, *http.Request)
}

type projectionKey struct{}
type projectionContext struct {
	server *Server
	parent context.Context
}
type projectionResponse struct {
	bytes.Buffer
	status int
	header http.Header
}

func (p *projectionResponse) Header() http.Header  { return p.header }
func (p *projectionResponse) WriteHeader(code int) { p.status = code }

func (m MobileProjection) Run(ctx context.Context, params json.RawMessage, key string) (any, error) {
	pc, ok := ctx.Value(projectionKey{}).(projectionContext)
	if !ok {
		return nil, protocol.Errorf(protocol.CodeUnauthorized, "mobile transport required")
	}
	// Nested reads must not inherit the outer write's ledger key.
	parent := withIdempotencyKey(pc.parent, key)
	verb := "GET"
	query := url.Values{}
	if m.Write {
		verb = "POST"
	} else if len(params) > 0 {
		var fields map[string]string
		if json.Unmarshal(params, &fields) != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "expected string parameters")
		}
		for k, v := range fields {
			query.Set(k, v)
		}
	}
	r, err := http.NewRequestWithContext(parent, verb, "/"+m.Path, bytes.NewReader(params))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.URL.RawQuery = query.Encode()
	w := &projectionResponse{header: http.Header{}}
	m.render(pc.server, w, r)
	if w.status >= 200 && w.status < 300 && json.Valid(w.Bytes()) {
		return json.RawMessage(w.Bytes()), nil
	}
	code := map[int]string{400: protocol.CodeInvalidParams, 401: protocol.CodeUnauthorized, 403: protocol.CodeForbiddenScope, 404: protocol.CodeNotFound, 409: protocol.CodeConflict, 413: protocol.CodePayloadTooLarge, 429: protocol.CodeBusy, 503: protocol.CodeHostUnavailable}[w.status]
	if code == "" {
		code = protocol.CodeInternal
	}
	var body errorResponse
	if json.Unmarshal(w.Bytes(), &body) == nil && body.Error != "" {
		return nil, protocol.Errorf(code, "%s", body.Error)
	}
	return nil, protocol.Errorf(code, "projection failed (%d)", w.status)
}
func (m MobileProjection) Method() string {
	name := "mobile." + strings.ReplaceAll(strings.ReplaceAll(m.Path, "/", "."), "-", "_")
	if m.Write && m.Path == "topics" {
		return name + ".create"
	}
	if m.Write && m.Path == "messages" {
		return name + ".send"
	}
	return name
}

var MobileProjections = []MobileProjection{
	{"mesh", protocol.ScopeChatRead, false, (*Server).handleMesh},
	{"groups", protocol.ScopeChatRead, false, (*Server).handleGroups},
	{"inbox", protocol.ScopeChatRead, false, (*Server).handleGroups},
	{"topics", protocol.ScopeChatRead, false, (*Server).handleTopics},
	{"topics", protocol.ScopeChatSend, true, (*Server).handleCreateTopic},
	{"messages", protocol.ScopeChatRead, false, (*Server).handleMessages},
	{"messages", protocol.ScopeChatSend, true, (*Server).handleSendMessage},
	{"dm", protocol.ScopeChatSend, true, (*Server).handleOpenDM},
	{"messages/resend", protocol.ScopeChatSend, true, (*Server).handleRuntimeResend},
	{"messages/edit", protocol.ScopeChatSend, true, (*Server).handleRuntimeEdit},
	{"messages/delete", protocol.ScopeChatSend, true, (*Server).handleRuntimeDelete},
	{"runtime", protocol.ScopeRuntimeRead, false, (*Server).handleRuntimeSnapshot},
	{"runtime/approve", protocol.ScopeRuntimeControl, true, (*Server).handleRuntimeApprove},
	{"runtime/elicit", protocol.ScopeRuntimeControl, true, (*Server).handleRuntimeElicit},
	{"runtime/cancel", protocol.ScopeRuntimeControl, true, (*Server).handleRuntimeCancel},
	{"runtime/pause", protocol.ScopeRuntimeControl, true, (*Server).handleRuntimePause},
	{"runtime/reset", protocol.ScopeRuntimeControl, true, (*Server).handleRuntimeReset},
	{"runtime/queue", protocol.ScopeRuntimeControl, true, (*Server).handleRuntimeQueue},
	{"channel/hide", protocol.ScopeChatSend, true, (*Server).handleHideChannel},
	{"topics/status", protocol.ScopeRuntimeControl, true, (*Server).handleTopicStatus},
	{"members", protocol.ScopeMembersRead, false, (*Server).handleListMembers},
	{"members/add", protocol.ScopeMembersWrite, true, (*Server).handleAddMember},
	{"members/update", protocol.ScopeMembersWrite, true, (*Server).handleUpdateMember},
	{"members/delete", protocol.ScopeMembersWrite, true, (*Server).handleDeleteMember},
	{"members/enabled", protocol.ScopeMembersWrite, true, (*Server).handleSetMemberEnabled},
	{"members/reset", protocol.ScopeMembersWrite, true, (*Server).handleResetMember},
	{"members/copy", protocol.ScopeMembersWrite, true, (*Server).handleCopyMember},
	{"profiles", protocol.ScopeProfilesRead, false, (*Server).handleListProfiles},
	{"profiles/save", protocol.ScopeProfilesWrite, true, (*Server).handleSaveProfile},
	{"profiles/delete", protocol.ScopeProfilesWrite, true, (*Server).handleDeleteProfile},
	{"profiles/duplicate", protocol.ScopeProfilesWrite, true, (*Server).handleDuplicateProfile},
	{"profiles/promote", protocol.ScopeProfilesWrite, true, (*Server).handlePromoteMember},
	{"profiles/sync", protocol.ScopeProfilesWrite, true, (*Server).handleSyncProfile},
	{"profiles/unlink", protocol.ScopeProfilesWrite, true, (*Server).handleUnlinkProfile},
	{"member-options", protocol.ScopeMembersRead, false, (*Server).handleMemberOptions},
	{"groups/detail", protocol.ScopeChatRead, false, (*Server).handleGroupDetail},
	{"groups/create", protocol.ScopeRuntimeControl, true, (*Server).handleCreateGroup},
	{"groups/update", protocol.ScopeRuntimeControl, true, (*Server).handleUpdateGroup},
	{"groups/delete", protocol.ScopeRuntimeControl, true, (*Server).handleDeleteGroup},
	{"topics/detail", protocol.ScopeChatRead, false, (*Server).handleTopicDetail},
	{"topics/update", protocol.ScopeRuntimeControl, true, (*Server).handleUpdateTopic},
	{"topics/clear", protocol.ScopeRuntimeControl, true, (*Server).handleClearTopic},
	{"topics/delete", protocol.ScopeRuntimeControl, true, (*Server).handleDeleteTopic},
	{"topics/verify", protocol.ScopeRuntimeControl, true, (*Server).handleVerifyTopic},
	{"workspace/search", protocol.ScopeWorkspaceRead, false, (*Server).handleWorkspaceSearch},
	{"workspace/knowledge", protocol.ScopeChatRead, false, (*Server).handleWorkspaceKnowledge},
	{"messages/context", protocol.ScopeChatRead, false, (*Server).handleMessageContext},
	{"workspace/deliverables", protocol.ScopeWorkspaceRead, false, (*Server).handleDeliverables},
	{"workspace/deliverable/artifact/blob", protocol.ScopeWorkspaceRead, false, (*Server).handleDeliverableArtifactBlob},
	{"workspace/deliverable/blob", protocol.ScopeWorkspaceRead, false, (*Server).handleDeliverableBlob},
	{"workspace/deliverables/milestone", protocol.ScopeChatSend, true, (*Server).handleDeliverableMilestone},
	{"workspace/artifacts", protocol.ScopeWorkspaceRead, false, (*Server).handleWorkspaceArtifacts},
	{"workspace/snapshots", protocol.ScopeWorkspaceRead, false, (*Server).handleWorkspaceSnapshots},
	{"workspace/snapshot/diff", protocol.ScopeWorkspaceRead, false, (*Server).handleWorkspaceSnapshotDiff},
	{"quota", protocol.ScopeQuotaRead, false, (*Server).handleQuota},
	{"tools", protocol.ScopeChatRead, false, (*Server).handleMessageTools},
	{"file/preview", protocol.ScopeFilesRead, false, (*Server).handleFilePreview},
}
