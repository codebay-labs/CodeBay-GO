package chatbridge

import "github.com/codebay-labs/codebay-go/internal/protocol"

// MobileResultShapes lists the actual public wire DTOs used by each projection.
// Multiple shapes represent alternate successful responses (message paging).
func MobileResultShapes(method string) []any {
	switch method {
	case "mobile.mesh":
		return []any{MeshStatus{}}
	case "mobile.groups":
		return []any{groupsResponse{}}
	case "mobile.inbox":
		return []any{inboxResponse{}}
	case "mobile.topics":
		return []any{topicsResponse{}}
	case "mobile.topics.create":
		return []any{Topic{}}
	case "mobile.messages":
		return []any{messagesResponse{}, textPart{}}
	case "mobile.dm":
		return []any{dmResponse{}}
	case "mobile.messages.edit":
		return []any{runtimeEditResponse{}}
	case "mobile.runtime":
		return []any{RuntimeView{}}
	case "mobile.members":
		return []any{membersResponse{}}
	case "mobile.members.add", "mobile.members.copy":
		return []any{MemberDetail{}}
	case "mobile.members.update":
		return []any{memberWriteResult{}}
	case "mobile.profiles":
		return []any{profilesResponse{}}
	case "mobile.profiles.save", "mobile.profiles.duplicate":
		return []any{ProfileDetail{}}
	case "mobile.profiles.promote":
		return []any{profilePromoteResult{}}
	case "mobile.profiles.sync":
		return []any{profileSyncResult{}}
	case "mobile.profiles.unlink":
		return []any{countResponse{}}
	case "mobile.member_options":
		return []any{MemberOptionsResponse{}}
	case "mobile.groups.detail", "mobile.groups.create", "mobile.groups.update":
		return []any{GroupDetail{}}
	case "mobile.topics.detail", "mobile.topics.update":
		return []any{TopicDetail{}}
	case "mobile.topics.clear":
		return []any{TopicClearResult{}}
	case "mobile.topics.verify":
		return []any{TopicVerifyResult{}}
	case "mobile.workspace.search":
		return []any{WorkspaceSearchResponse{}}
	case "mobile.workspace.knowledge":
		return []any{workspaceKnowledgeResponse{}}
	case "mobile.messages.context":
		return []any{MessageContextResponse{}}
	case "mobile.workspace.deliverables":
		return []any{protocol.DeliverableList{}}
	case "mobile.workspace.deliverable.blob", "mobile.workspace.deliverable.artifact.blob":
		return []any{protocol.DeliverableBlob{}}
	case "mobile.workspace.deliverables.milestone":
		return []any{protocol.Deliverable{}}
	case "mobile.workspace.artifacts":
		return []any{WorkspaceArtifactsResponse{}}
	case "mobile.workspace.snapshots":
		return []any{SnapshotListResponse{}}
	case "mobile.workspace.snapshot.diff":
		return []any{SnapshotDiffResponse{}}
	case "mobile.quota":
		return []any{quotaResponse{}}
	case "mobile.tools":
		return []any{toolPageResponse{}}
	case "mobile.file.preview":
		return []any{FilePreview{}}
	case "mobile.messages.send", "mobile.messages.resend", "mobile.messages.delete",
		"mobile.runtime.approve", "mobile.runtime.elicit", "mobile.runtime.cancel",
		"mobile.runtime.pause", "mobile.runtime.reset", "mobile.runtime.queue",
		"mobile.channel.hide", "mobile.topics.status", "mobile.members.delete",
		"mobile.members.enabled", "mobile.members.reset", "mobile.profiles.delete",
		"mobile.groups.delete", "mobile.topics.delete":
		return []any{okResponse{}}
	default:
		return nil
	}
}

type dmResponse struct {
	ID string `json:"id"`
}
type membersResponse struct {
	Members []MemberDetail `json:"members"`
}
type profilesResponse struct {
	Profiles []ProfileDetail `json:"profiles"`
}
type countResponse struct {
	Count int `json:"count"`
}

// MobileRequestShape returns the actual POST body DTO or the GET query
// parameters carried as strings by the projection bridge. Required names are
// the fields common to every valid input; conditional validation remains in
// the handler (e.g. DM uses either a profile or a group/member pair).
func MobileRequestShape(method string) (body any, query []string, required []string, ok bool) {
	bodyShape := func(v any, names ...string) (any, []string, []string, bool) {
		return v, nil, names, true
	}
	queryShape := func(names, required []string) (any, []string, []string, bool) {
		return nil, names, required, true
	}
	group := []string{"group_id"}
	topic := []string{"group_id", "topic_id"}
	message := []string{"group_id", "topic_id", "message_id"}
	switch method {
	case "mobile.mesh":
		return queryShape(group, nil)
	case "mobile.groups", "mobile.inbox", "mobile.profiles":
		return queryShape(nil, nil)
	case "mobile.topics", "mobile.members", "mobile.groups.detail":
		return queryShape(group, group)
	case "mobile.topics.detail", "mobile.workspace.artifacts", "mobile.workspace.snapshots":
		return queryShape(topic, topic)
	case "mobile.runtime":
		return queryShape(topic, nil)
	case "mobile.messages":
		return queryShape([]string{"group_id", "topic_id", "before", "part"}, topic)
	case "mobile.tools":
		return queryShape([]string{"group_id", "topic_id", "message_id", "before"}, message)
	case "mobile.messages.context":
		return queryShape(message, message)
	case "mobile.workspace.search":
		return queryShape([]string{"group_id", "topic_id", "q"}, []string{"group_id", "q"})
	case "mobile.workspace.knowledge":
		return queryShape([]string{"group_id", "q", "limit", "include_history"}, group)
	case "mobile.workspace.deliverables":
		return queryShape([]string{"group_id", "topic_id", "before", "before_id", "limit", "view", "stage_id", "message_id"}, group)
	case "mobile.workspace.deliverable.artifact.blob":
		return queryShape([]string{"group_id", "topic_id", "id", "version", "hash", "offset", "limit"}, []string{"group_id", "topic_id", "id", "version", "hash"})
	case "mobile.workspace.deliverable.blob":
		return queryShape([]string{"group_id", "topic_id", "deliverable_id", "hash", "offset", "limit"}, []string{"group_id", "topic_id", "deliverable_id", "hash"})
	case "mobile.workspace.deliverables.milestone":
		return bodyShape(mobileMilestoneRequest{}, "group_id", "topic_id", "title", "result_ids")
	case "mobile.workspace.snapshot.diff":
		return queryShape([]string{"group_id", "topic_id", "message_id", "to_current"}, message)
	case "mobile.file.preview":
		return queryShape([]string{"channel_id", "topic_id", "message_id", "path", "line", "end_line", "offset"}, []string{"channel_id", "message_id", "path"})
	case "mobile.member_options":
		return queryShape([]string{"remote", "agent_kind", "work_dir", "model", "refresh"}, nil)
	case "mobile.quota":
		return queryShape([]string{"host", "force", "cached_only"}, nil)
	case "mobile.dm":
		return bodyShape(mobileDMRequest{})
	case "mobile.topics.create":
		return bodyShape(topicCreateExtendedRequest{}, "group_id", "title")
	case "mobile.messages.send":
		return bodyShape(sendMessageRequest{}, topic...)
	case "mobile.messages.edit":
		return bodyShape(RuntimeEditRequest{}, "group_id", "topic_id", "message_id")
	case "mobile.messages.delete":
		return bodyShape(RuntimeDeleteRequest{}, message...)
	case "mobile.messages.resend":
		return bodyShape(RuntimeResendRequest{}, message...)
	case "mobile.runtime.approve":
		return bodyShape(RuntimeApproveRequest{}, "group_id", "topic_id", "member_id", "request_id", "option_id")
	case "mobile.runtime.elicit":
		return bodyShape(RuntimeElicitRequest{}, "group_id", "topic_id", "member_id", "request_id", "action")
	case "mobile.runtime.cancel":
		return bodyShape(RuntimeCancelRequest{}, topic...)
	case "mobile.runtime.pause":
		return bodyShape(RuntimePauseRequest{}, "group_id", "topic_id")
	case "mobile.runtime.reset":
		return bodyShape(RuntimeResetRequest{}, "group_id", "topic_id", "member_id")
	case "mobile.runtime.queue":
		return bodyShape(RuntimeQueueRequest{}, "group_id", "topic_id", "member_id", "op")
	case "mobile.channel.hide":
		return bodyShape(hideChannelRequest{}, "group_id", "hidden")
	case "mobile.topics.status":
		return bodyShape(topicStatusRequest{}, "group_id", "topic_id", "status")
	case "mobile.members.add":
		return bodyShape(memberAddRequest{}, "group_id", "agent_kind", "work_dir")
	case "mobile.members.update":
		return bodyShape(memberUpdateRequest{}, "group_id", "member_id", "agent_kind", "work_dir")
	case "mobile.members.delete":
		return bodyShape(memberDeleteRequest{}, "group_id", "member_id")
	case "mobile.members.enabled":
		return bodyShape(memberEnabledRequest{}, "group_id", "member_id", "enabled")
	case "mobile.members.reset":
		return bodyShape(memberResetRequest{})
	case "mobile.members.copy":
		return bodyShape(memberCopyRequest{}, "source_group_id", "source_member_id", "target_group_id")
	case "mobile.profiles.save":
		return bodyShape(profileSaveRequest{}, "name", "agent_kind")
	case "mobile.profiles.delete", "mobile.profiles.unlink":
		return bodyShape(profileIDRequest{}, "id")
	case "mobile.profiles.duplicate":
		return bodyShape(profileDuplicateRequest{}, "id")
	case "mobile.profiles.promote":
		return bodyShape(profilePromoteRequest{}, "member_id")
	case "mobile.profiles.sync":
		return bodyShape(profileSaveRequest{}, "id", "name", "agent_kind")
	case "mobile.groups.create":
		return bodyShape(groupCreateRequest{}, "name", "project_key")
	case "mobile.groups.update":
		return bodyShape(groupUpdateRequest{}, "group_id")
	case "mobile.groups.delete":
		return bodyShape(groupIDRequest{}, "group_id")
	case "mobile.topics.update":
		return bodyShape(topicUpdateRequest{}, topic...)
	case "mobile.topics.clear":
		return bodyShape(topicClearRequest{}, topic...)
	case "mobile.topics.delete":
		return bodyShape(topicIDRequest{}, topic...)
	case "mobile.topics.verify":
		return bodyShape(topicVerifyRequest{}, topic...)
	}
	return nil, nil, nil, false
}

type mobileDMRequest struct {
	ProfileID string `json:"profile_id,omitempty"`
	GroupID   string `json:"group_id,omitempty"`
	MemberID  string `json:"member_id,omitempty"`
}

// GET query validation and the contract generator share the same field list.
func mobileQueryFields(method string) map[string]bool {
	body, fields, _, ok := MobileRequestShape(method)
	if !ok || body != nil {
		panic("missing mobile query contract: " + method)
	}
	out := make(map[string]bool, len(fields))
	for _, field := range fields {
		out[field] = true
	}
	return out
}
