package chatbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	maxRuntimeResponseBytes = 960 << 10
	maxRuntimeTopics        = 200
	maxRuntimeMembers       = 200
	maxRuntimeQueueItems    = 50
	maxRuntimePending       = 100
	maxRuntimeLocations     = 10
	maxRuntimeOptions       = 20
	maxRuntimeFields        = 10
	maxRuntimeTitleBytes    = 1024
	maxRuntimeDetailBytes   = 4096
	maxRuntimeErrorBytes    = 1024
	maxRuntimeQueueBytes    = 512
	maxRuntimeFieldBytes    = 1024
)

// RuntimeQueueItem is one follow-up message waiting behind a busy member.
type RuntimeQueueItem struct {
	ID     string `json:"id"`
	Text   string `json:"text,omitempty"`
	Images int    `json:"images,omitempty"`
}

// RuntimeMember is the mobile-safe live state of one member in one topic.
type RuntimeMember struct {
	State            string             `json:"state,omitempty"`
	ActiveMsgID      int64              `json:"active_msg_id,omitempty"`
	Queued           int                `json:"queued,omitempty"`
	LastError        string             `json:"last_error,omitempty"`
	Queue            []RuntimeQueueItem `json:"queue,omitempty"`
	StartedAt        int64              `json:"started_at,omitempty"`
	ActiveTask       string             `json:"active_task,omitempty"`
	ActiveTool       string             `json:"active_tool,omitempty"`
	ToolCount        int                `json:"tool_count,omitempty"`
	WorktreeBranch   string             `json:"worktree_branch,omitempty"`
	UnavailableUntil int64              `json:"unavailable_until,omitempty"`
}

// RuntimeTopic is the live state of one topic the phone may view.
type RuntimeTopic struct {
	GroupID string                   `json:"group_id,omitempty"`
	Paused  bool                     `json:"paused"`
	Members map[string]RuntimeMember `json:"members"`
}

// RuntimeRemoteHost is the connection state of one managed remote host.
type RuntimeRemoteHost struct {
	Host         string `json:"host"`
	Connected    bool   `json:"connected"`
	Reconnecting bool   `json:"reconnecting,omitempty"`
	Error        string `json:"error,omitempty"`
}

// RuntimePendingOption is one permission choice.
type RuntimePendingOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
}

// RuntimeElicitField is one projected question field.
type RuntimeElicitField struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Options     []string `json:"options,omitempty"`
	Multi       bool     `json:"multi,omitempty"`
}

// RuntimePending is one pending tool approval or agent question.
type RuntimePending struct {
	GroupID   string                 `json:"group_id"`
	TopicID   string                 `json:"topic_id"`
	MemberID  string                 `json:"member_id"`
	Kind      string                 `json:"kind"`
	RequestID int64                  `json:"request_id"`
	ExpiresAt int64                  `json:"expires_at,omitempty"`
	Title     string                 `json:"title"`
	Detail    string                 `json:"detail,omitempty"`
	ToolKind  string                 `json:"tool_kind,omitempty"`
	Locations []string               `json:"locations,omitempty"`
	Options   []RuntimePendingOption `json:"options,omitempty"`
	Fields    []RuntimeElicitField   `json:"fields,omitempty"`
}

// RuntimeView is the single live-state payload for the mobile runtime bar,
// pending input cards, queue sheet, and remote host indicators.
type RuntimeView struct {
	RunningCount int                     `json:"running_count"`
	Topics       map[string]RuntimeTopic `json:"topics"`
	Remote       []RuntimeRemoteHost     `json:"remote"`
	Pending      []RuntimePending        `json:"pending"`
	UpdatedAt    int64                   `json:"updated_at"`
}

// Request types double as the public HTTP JSON bodies and backend inputs.
type RuntimeApproveRequest struct {
	GroupID   string `json:"group_id"`
	TopicID   string `json:"topic_id"`
	MemberID  string `json:"member_id"`
	RequestID int64  `json:"request_id"`
	OptionID  string `json:"option_id"`
}

type RuntimeElicitRequest struct {
	GroupID   string         `json:"group_id"`
	TopicID   string         `json:"topic_id"`
	MemberID  string         `json:"member_id"`
	RequestID int64          `json:"request_id"`
	Action    string         `json:"action"`
	Content   map[string]any `json:"content,omitempty"`
}

type RuntimeCancelRequest struct {
	GroupID  string `json:"group_id"`
	TopicID  string `json:"topic_id"`
	MemberID string `json:"member_id,omitempty"`
}

type RuntimePauseRequest struct {
	GroupID string `json:"group_id"`
	TopicID string `json:"topic_id"`
	Paused  bool   `json:"paused"`
}

type RuntimeResetRequest struct {
	GroupID  string `json:"group_id"`
	TopicID  string `json:"topic_id"`
	MemberID string `json:"member_id"`
}

type RuntimeQueueRequest struct {
	GroupID  string `json:"group_id"`
	TopicID  string `json:"topic_id"`
	MemberID string `json:"member_id"`
	Op       string `json:"op"`
	ItemID   string `json:"item_id,omitempty"`
}

type RuntimeResendRequest struct {
	GroupID   string `json:"group_id"`
	TopicID   string `json:"topic_id"`
	MessageID int64  `json:"message_id"`
}

type RuntimeEditRequest struct {
	GroupID          string  `json:"group_id"`
	TopicID          string  `json:"topic_id"`
	MessageID        int64   `json:"message_id"`
	Original         string  `json:"original"`
	ConfirmedThrough int64   `json:"confirmed_through,omitempty"`
	Text             string  `json:"text"`
	Images           []Image `json:"images,omitempty"`
	RevertWorkspace  bool    `json:"revert_workspace,omitempty"`
}

type RuntimeDeleteRequest struct {
	GroupID   string `json:"group_id"`
	TopicID   string `json:"topic_id"`
	MessageID int64  `json:"message_id"`
}

type runtimeEditResponse struct {
	OK        bool  `json:"ok"`
	MessageID int64 `json:"message_id"`
}

// runtimeBackend is the optional daemon-backed extension surface for live
// runtime control; fake test backends implement it in runtime_control_test.go.
type runtimeBackend interface {
	runtimeView(ctx context.Context, groupID, topicID string) (RuntimeView, error)
	approveRuntime(ctx context.Context, req RuntimeApproveRequest) error
	elicitRuntime(ctx context.Context, req RuntimeElicitRequest) error
	cancelRuntime(ctx context.Context, req RuntimeCancelRequest) error
	pauseRuntime(ctx context.Context, req RuntimePauseRequest) error
	resetRuntimeMember(ctx context.Context, req RuntimeResetRequest) error
	queueRuntime(ctx context.Context, req RuntimeQueueRequest) error
	resendRuntimeMessage(ctx context.Context, req RuntimeResendRequest) error
	editRuntimeMessage(ctx context.Context, req RuntimeEditRequest) (int64, error)
	deleteRuntimeMessage(ctx context.Context, req RuntimeDeleteRequest) error
}

type wireQueuedMember struct {
	ID     string `json:"ID"`
	Text   string `json:"Text"`
	Images int    `json:"Images"`
}

type wireMemberRuntime struct {
	State            string             `json:"State"`
	ActiveMsgID      int64              `json:"ActiveMsgID"`
	Queued           int                `json:"Queued"`
	LastError        string             `json:"LastError"`
	Queue            []wireQueuedMember `json:"Queue"`
	StartedAt        time.Time          `json:"StartedAt"`
	ActiveTask       string             `json:"ActiveTask"`
	ActiveTool       string             `json:"ActiveTool"`
	ToolCount        int                `json:"ToolCount"`
	WorktreeBranch   string             `json:"WorktreeBranch"`
	UnavailableUntil time.Time          `json:"UnavailableUntil"`
}

type wireRuntimeSnapshot struct {
	RunningCount int `json:"running_count"`
	Topics       map[string]struct {
		Paused  bool                         `json:"paused"`
		Members map[string]wireMemberRuntime `json:"members"`
	} `json:"topics"`
}

type wireRemoteHost struct {
	Host         string `json:"host"`
	Connected    bool   `json:"connected"`
	Reconnecting bool   `json:"reconnecting"`
	Error        string `json:"error"`
}

type wirePendingInput struct {
	ChannelID string                 `json:"channel_id"`
	TopicID   string                 `json:"topic_id"`
	MemberID  string                 `json:"member_id"`
	Kind      string                 `json:"kind"`
	RequestID int64                  `json:"request_id"`
	ExpiresAt int64                  `json:"expires_at"`
	Title     string                 `json:"title"`
	Detail    string                 `json:"detail"`
	ToolKind  string                 `json:"tool_kind"`
	Locations []string               `json:"locations"`
	Options   []RuntimePendingOption `json:"options"`
	Fields    []RuntimeElicitField   `json:"fields"`
}

type wirePendingResponse struct {
	Inputs []wirePendingInput `json:"inputs"`
}

func (s *Server) runtimeBackend(w http.ResponseWriter) (runtimeBackend, bool) {
	backend, ok := s.backend.(runtimeBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return nil, false
	}
	return backend, true
}

// runtimeView loads the live snapshot, filters it to the authorized channel(s)
// and topic, and attaches remote host and pending-input summaries. An empty
// groupID returns an overview across all authorized channels.
func (b *IPCBackend) runtimeView(ctx context.Context, groupID, topicID string) (RuntimeView, error) {
	topicToGroup := map[string]string{}
	membersByGroup := map[string]map[string]bool{}
	remoteSet := map[string]bool{}

	if groupID != "" {
		var ch wireChannel
		if err := b.call(ctx, protocol.MethodChannelsGet, map[string]string{"id": groupID}, &ch); err != nil {
			return RuntimeView{}, err
		}
		if ch.ID != groupID {
			return RuntimeView{}, ErrNotFound
		}
		for _, top := range ch.Topics {
			if top.ID != "" {
				topicToGroup[top.ID] = groupID
			}
		}
		memberSet := make(map[string]bool, len(ch.Members))
		for _, m := range ch.Members {
			if m.ID != "" {
				memberSet[m.ID] = true
			}
			if h := strings.TrimSpace(m.Remote); h != "" {
				remoteSet[h] = true
			}
		}
		membersByGroup[groupID] = memberSet
	} else {
		var list []wireChannel
		if err := b.call(ctx, protocol.MethodChannelsList, map[string]any{"mobile": true}, &list); err != nil {
			return RuntimeView{}, err
		}
		for _, ch := range list {
			if ch.ID == "" {
				continue
			}
			for _, top := range ch.Topics {
				if top.ID != "" {
					topicToGroup[top.ID] = ch.ID
				}
			}
			memberSet := make(map[string]bool, len(ch.Members))
			for _, m := range ch.Members {
				if m.ID != "" {
					memberSet[m.ID] = true
				}
				if h := strings.TrimSpace(m.Remote); h != "" {
					remoteSet[h] = true
				}
			}
			membersByGroup[ch.ID] = memberSet
		}
	}

	var snap wireRuntimeSnapshot
	if err := b.call(ctx, protocol.MethodChannelsRuntimeSnapshot, nil, &snap); err != nil {
		return RuntimeView{}, err
	}
	view := RuntimeView{
		RunningCount: max(0, snap.RunningCount),
		Topics:       map[string]RuntimeTopic{},
		Remote:       []RuntimeRemoteHost{},
		Pending:      []RuntimePending{},
		UpdatedAt:    time.Now().UnixMilli(),
	}
	for tid, ts := range snap.Topics {
		gid, ok := topicToGroup[tid]
		if !ok || (topicID != "" && tid != topicID) {
			continue
		}
		if len(view.Topics) >= maxRuntimeTopics {
			break
		}
		memberSet := membersByGroup[gid]
		rt := RuntimeTopic{GroupID: gid, Paused: ts.Paused, Members: map[string]RuntimeMember{}}
		for mid, mr := range ts.Members {
			if len(memberSet) > 0 && !memberSet[mid] {
				continue
			}
			if len(rt.Members) >= maxRuntimeMembers {
				break
			}
			rt.Members[mid] = convertMemberRuntime(mr)
		}
		view.Topics[tid] = rt
	}
	if groupID != "" && topicID != "" && topicToGroup[topicID] == groupID {
		if _, ok := view.Topics[topicID]; !ok {
			view.Topics[topicID] = RuntimeTopic{GroupID: groupID, Paused: false, Members: map[string]RuntimeMember{}}
		}
	}

	var remotes map[string]wireRemoteHost
	if len(remoteSet) > 0 {
		if err := b.call(ctx, protocol.MethodChannelsRemoteStatus, nil, &remotes); err == nil {
			hosts := make([]string, 0, len(remotes))
			for key := range remotes {
				hosts = append(hosts, key)
			}
			sort.Strings(hosts)
			for _, key := range hosts {
				h := remotes[key]
				host := strings.TrimSpace(h.Host)
				if host == "" {
					host = strings.TrimSpace(key)
				}
				if host == "" || !remoteSet[host] {
					continue
				}
				view.Remote = append(view.Remote, RuntimeRemoteHost{
					Host:         clipChatText(host, 256, false),
					Connected:    h.Connected,
					Reconnecting: h.Reconnecting,
					Error:        clipChatText(strings.TrimSpace(h.Error), maxRuntimeErrorBytes, false),
				})
			}
		}
	}

	var pending wirePendingResponse
	if err := b.call(ctx, protocol.MethodChannelsPendingInputs, nil, &pending); err == nil {
		for _, in := range pending.Inputs {
			if topicToGroup[in.TopicID] != in.ChannelID {
				continue
			}
			if groupID != "" && in.ChannelID != groupID {
				continue
			}
			if topicID != "" && in.TopicID != topicID {
				continue
			}
			if memberSet := membersByGroup[in.ChannelID]; len(memberSet) > 0 && !memberSet[in.MemberID] {
				continue
			}
			p, ok := sanitizeRuntimePending(in)
			if !ok {
				continue
			}
			view.Pending = append(view.Pending, p)
			if len(view.Pending) >= maxRuntimePending {
				break
			}
		}
	}
	sort.SliceStable(view.Pending, func(i, j int) bool {
		a, b := view.Pending[i], view.Pending[j]
		if a.GroupID != b.GroupID {
			return a.GroupID < b.GroupID
		}
		if a.TopicID != b.TopicID {
			return a.TopicID < b.TopicID
		}
		if a.MemberID != b.MemberID {
			return a.MemberID < b.MemberID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.RequestID < b.RequestID
	})
	boundRuntimeView(&view)
	return view, nil
}

func convertMemberRuntime(mr wireMemberRuntime) RuntimeMember {
	out := RuntimeMember{
		State:          clipChatText(strings.TrimSpace(mr.State), 32, false),
		ActiveMsgID:    max(0, mr.ActiveMsgID),
		Queued:         max(0, mr.Queued),
		LastError:      clipChatText(strings.TrimSpace(mr.LastError), maxRuntimeErrorBytes, false),
		ActiveTask:     clipChatText(strings.TrimSpace(mr.ActiveTask), 256, false),
		ActiveTool:     clipChatText(strings.TrimSpace(mr.ActiveTool), 256, false),
		ToolCount:      max(0, mr.ToolCount),
		WorktreeBranch: clipChatText(strings.TrimSpace(mr.WorktreeBranch), 256, false),
	}
	if !mr.StartedAt.IsZero() && mr.StartedAt.Unix() > 0 {
		out.StartedAt = mr.StartedAt.UnixMilli()
	}
	if !mr.UnavailableUntil.IsZero() && mr.UnavailableUntil.Unix() > 0 {
		out.UnavailableUntil = mr.UnavailableUntil.UnixMilli()
	}
	for _, item := range mr.Queue {
		if len(out.Queue) >= maxRuntimeQueueItems {
			break
		}
		id := clipChatText(strings.TrimSpace(item.ID), 128, false)
		if id == "" {
			continue
		}
		out.Queue = append(out.Queue, RuntimeQueueItem{
			ID:     id,
			Text:   clipChatText(strings.TrimSpace(item.Text), maxRuntimeQueueBytes, false),
			Images: max(0, item.Images),
		})
	}
	return out
}

func sanitizeRuntimePending(in wirePendingInput) (RuntimePending, bool) {
	kind := strings.TrimSpace(in.Kind)
	if kind != "permission" && kind != "elicit" {
		return RuntimePending{}, false
	}
	if in.RequestID <= 0 || !validID(in.MemberID) || !validID(in.TopicID) {
		return RuntimePending{}, false
	}
	out := RuntimePending{
		GroupID:   in.ChannelID,
		TopicID:   in.TopicID,
		MemberID:  in.MemberID,
		Kind:      kind,
		RequestID: in.RequestID,
		ExpiresAt: max(0, in.ExpiresAt),
		Title:     clipChatText(strings.TrimSpace(in.Title), maxRuntimeTitleBytes, false),
		Detail:    clipChatText(strings.TrimSpace(in.Detail), maxRuntimeDetailBytes, false),
		ToolKind:  clipChatText(strings.TrimSpace(in.ToolKind), 128, false),
	}
	if out.Title == "" {
		if kind == "permission" {
			out.Title = "工具调用"
		} else {
			out.Title = "需要你的回答"
		}
	}
	for _, loc := range in.Locations {
		if len(out.Locations) >= maxRuntimeLocations {
			break
		}
		if path := clipChatText(strings.TrimSpace(loc), maxRuntimeFieldBytes, false); path != "" {
			out.Locations = append(out.Locations, path)
		}
	}
	for _, opt := range in.Options {
		if len(out.Options) >= maxRuntimeOptions {
			break
		}
		id := clipChatText(strings.TrimSpace(opt.ID), 256, false)
		if id == "" {
			continue
		}
		out.Options = append(out.Options, RuntimePendingOption{
			ID:   id,
			Name: clipChatText(strings.TrimSpace(opt.Name), 256, false),
			Kind: clipChatText(strings.TrimSpace(opt.Kind), 64, false),
		})
	}
	if kind == "permission" && len(out.Options) == 0 {
		out.Options = []RuntimePendingOption{
			{ID: "allow_once", Name: "允许一次", Kind: "allow_once"},
			{ID: "reject_once", Name: "拒绝", Kind: "reject_once"},
		}
	}
	for _, f := range in.Fields {
		if len(out.Fields) >= maxRuntimeFields {
			break
		}
		name := clipChatText(strings.TrimSpace(f.Name), 128, false)
		if name == "" {
			continue
		}
		field := RuntimeElicitField{
			Name:        name,
			Title:       clipChatText(strings.TrimSpace(f.Title), 256, false),
			Description: clipChatText(strings.TrimSpace(f.Description), maxRuntimeFieldBytes, false),
			Type:        clipChatText(strings.TrimSpace(f.Type), 32, false),
			Required:    f.Required,
			Multi:       f.Multi,
		}
		if field.Title == "" {
			field.Title = field.Name
		}
		for _, opt := range f.Options {
			if len(field.Options) >= maxRuntimeOptions {
				break
			}
			if trimmed := clipChatText(strings.TrimSpace(opt), 256, false); trimmed != "" {
				field.Options = append(field.Options, trimmed)
			}
		}
		out.Fields = append(out.Fields, field)
	}
	return out, true
}

func boundRuntimeView(view *RuntimeView) {
	for tid, topic := range view.Topics {
		for mid, member := range topic.Members {
			for i := range member.Queue {
				member.Queue[i].Text = clipChatText(member.Queue[i].Text, maxRuntimeQueueBytes, false)
			}
			topic.Members[mid] = member
		}
		view.Topics[tid] = topic
	}
}

func writeRuntimeJSON(w http.ResponseWriter, view RuntimeView) {
	data, err := json.Marshal(view)
	if err == nil && len(data)+1 > maxRuntimeResponseBytes {
		shrinkRuntimeView(&view)
		data, err = json.Marshal(view)
	}
	if err != nil || len(data)+1 > maxRuntimeResponseBytes {
		writeBackendError(w, ErrUnavailable)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(data, '\n'))
}

func shrinkRuntimeView(view *RuntimeView) {
	for tid, topic := range view.Topics {
		for mid, member := range topic.Members {
			if len(member.Queue) > 10 {
				member.Queue = member.Queue[:10]
			}
			for i := range member.Queue {
				member.Queue[i].Text = clipChatText(member.Queue[i].Text, 64, false)
			}
			member.LastError = clipChatText(member.LastError, 256, false)
			topic.Members[mid] = member
		}
		view.Topics[tid] = topic
	}
	for i := range view.Pending {
		view.Pending[i].Detail = ""
		view.Pending[i].Locations = nil
	}
}

func isRuntimeValidationError(message string) bool {
	trimmed := strings.TrimSpace(message)
	for _, marker := range []string{
		"is not a member message",
		"is not retryable",
		"has already been handed off",
		"no source message to resend",
		"is not a deletable error",
		"is still streaming",
		"is no longer pending",
		"请输入修改后的消息",
		"旁路命令不能用于重新运行",
		"原消息不可编辑或已变更",
		"请输入消息或添加图片",
		"请 @ 一位已启用的成员后重新运行",
		"话题收到新消息",
		"工作区快照服务不可用",
		"没有可用的工作区快照",
		"正在回滚",
		"正在使用",
	} {
		if strings.Contains(trimmed, marker) {
			return true
		}
	}
	return false
}

func (b *IPCBackend) approveRuntime(ctx context.Context, req RuntimeApproveRequest) error {
	params := map[string]any{
		"id":         channels.SessionKey(req.GroupID, req.TopicID, req.MemberID),
		"request_id": req.RequestID,
		"option_id":  req.OptionID,
	}
	return b.call(ctx, protocol.MethodAgentApprove, params, nil)
}

func (b *IPCBackend) elicitRuntime(ctx context.Context, req RuntimeElicitRequest) error {
	params := map[string]any{
		"id":         channels.SessionKey(req.GroupID, req.TopicID, req.MemberID),
		"request_id": req.RequestID,
		"action":     req.Action,
	}
	if len(req.Content) > 0 {
		params["content"] = req.Content
	}
	return b.call(ctx, protocol.MethodAgentElicit, params, nil)
}

func (b *IPCBackend) cancelRuntime(ctx context.Context, req RuntimeCancelRequest) error {
	if strings.TrimSpace(req.MemberID) == "" {
		return b.call(ctx, protocol.MethodChannelsCancelTopic, map[string]any{
			"channel_id": req.GroupID,
			"topic_id":   req.TopicID,
		}, nil)
	}
	return b.call(ctx, protocol.MethodChannelsCancelMember, map[string]any{
		"channel_id": req.GroupID,
		"topic_id":   req.TopicID,
		"member_id":  req.MemberID,
	}, nil)
}

func (b *IPCBackend) pauseRuntime(ctx context.Context, req RuntimePauseRequest) error {
	return b.call(ctx, protocol.MethodChannelsPause, map[string]any{
		"channel_id": req.GroupID,
		"topic_id":   req.TopicID,
		"paused":     req.Paused,
	}, nil)
}

func (b *IPCBackend) resetRuntimeMember(ctx context.Context, req RuntimeResetRequest) error {
	return b.call(ctx, protocol.MethodChannelsResetMember, map[string]any{
		"channel_id": req.GroupID,
		"topic_id":   req.TopicID,
		"member_id":  req.MemberID,
	}, nil)
}

func (b *IPCBackend) queueRuntime(ctx context.Context, req RuntimeQueueRequest) error {
	switch req.Op {
	case "promote":
		return b.call(ctx, protocol.MethodChannelsQueuePromote, map[string]any{
			"channel_id": req.GroupID,
			"topic_id":   req.TopicID,
			"member_id":  req.MemberID,
			"item_id":    req.ItemID,
		}, nil)
	case "remove":
		return b.call(ctx, protocol.MethodChannelsQueueRemove, map[string]any{
			"channel_id": req.GroupID,
			"topic_id":   req.TopicID,
			"member_id":  req.MemberID,
			"item_id":    req.ItemID,
		}, nil)
	case "clear":
		return b.call(ctx, protocol.MethodChannelsQueueClear, map[string]any{
			"channel_id": req.GroupID,
			"topic_id":   req.TopicID,
			"member_id":  req.MemberID,
		}, nil)
	default:
		return ErrInvalid
	}
}

func (b *IPCBackend) resendRuntimeMessage(ctx context.Context, req RuntimeResendRequest) error {
	return b.call(ctx, protocol.MethodChannelsResend, map[string]any{
		"channel_id": req.GroupID,
		"topic_id":   req.TopicID,
		"message_id": req.MessageID,
	}, nil)
}

func (b *IPCBackend) editRuntimeMessage(ctx context.Context, req RuntimeEditRequest) (int64, error) {
	params := map[string]any{
		"channel_id": req.GroupID,
		"topic_id":   req.TopicID,
		"message_id": req.MessageID,
		"original":   req.Original,
		"text":       req.Text,
	}
	if req.ConfirmedThrough > 0 {
		params["confirmed_through"] = req.ConfirmedThrough
	}
	if len(req.Images) > 0 {
		images := make([]map[string]string, 0, len(req.Images))
		for _, img := range req.Images {
			images = append(images, map[string]string{"mimeType": img.MimeType, "data": img.Data})
		}
		params["images"] = images
	}
	if req.RevertWorkspace {
		params["revert_workspace"] = true
	}
	var resp struct {
		MessageID int64 `json:"message_id"`
	}
	if err := b.call(ctx, protocol.MethodChannelsEditAndRerun, params, &resp); err != nil {
		return 0, err
	}
	return resp.MessageID, nil
}

func (b *IPCBackend) deleteRuntimeMessage(ctx context.Context, req RuntimeDeleteRequest) error {
	return b.call(ctx, protocol.MethodChannelsDeleteMessage, map[string]any{
		"channel_id": req.GroupID,
		"topic_id":   req.TopicID,
		"message_id": req.MessageID,
	}, nil)
}

func (s *Server) runtimeChannelForTopic(w http.ResponseWriter, r *http.Request, groupID, topicID string) (ChannelInfo, bool) {
	ch, err := s.callGetChannel(r, groupID)
	if err != nil {
		writeBackendError(w, err)
		return ChannelInfo{}, false
	}
	if ch.ID != groupID {
		writeError(w, http.StatusForbidden, "forbidden")
		return ChannelInfo{}, false
	}
	if !channelHasTopic(ch, topicID) {
		writeError(w, http.StatusNotFound, "not found")
		return ChannelInfo{}, false
	}
	return ch, true
}

func channelHasMemberID(ch ChannelInfo, memberID string) bool {
	for _, m := range ch.Members {
		if m.ID == memberID {
			return true
		}
	}
	return false
}

func (s *Server) requireRuntimeMember(w http.ResponseWriter, r *http.Request, groupID, topicID, memberID string) (ChannelInfo, bool) {
	if !validID(memberID) {
		writeError(w, http.StatusBadRequest, "invalid member_id")
		return ChannelInfo{}, false
	}
	ch, ok := s.runtimeChannelForTopic(w, r, groupID, topicID)
	if !ok {
		return ChannelInfo{}, false
	}
	if !channelHasMemberID(ch, memberID) {
		writeError(w, http.StatusForbidden, "forbidden")
		return ChannelInfo{}, false
	}
	return ch, true
}

func (s *Server) handleRuntimeSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, map[string]bool{"group_id": true, "topic_id": true})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, hasGroup := q["group_id"]
	topicID, hasTopic := q["topic_id"]
	if !hasGroup && hasTopic {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if hasGroup {
		if !validID(groupID) || (hasTopic && !validID(topicID)) {
			writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
			return
		}
		ch, err := s.callGetChannel(r, groupID)
		if err != nil {
			writeBackendError(w, err)
			return
		}
		if ch.ID != groupID {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		if topicID != "" && !channelHasTopic(ch, topicID) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	view, err := backend.runtimeView(ctx, groupID, topicID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeRuntimeJSON(w, view)
}

func (s *Server) handleRuntimeApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimeApproveRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) || req.RequestID <= 0 || !validID(req.OptionID) {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if _, ok := s.requireRuntimeMember(w, r, req.GroupID, req.TopicID, req.MemberID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.approveRuntime(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleRuntimeElicit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimeElicitRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	action := strings.TrimSpace(req.Action)
	if !validID(req.GroupID) || !validID(req.TopicID) || req.RequestID <= 0 ||
		(action != "accept" && action != "decline" && action != "cancel") {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	req.Action = action
	if _, ok := s.requireRuntimeMember(w, r, req.GroupID, req.TopicID, req.MemberID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.elicitRuntime(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleRuntimeCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimeCancelRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if strings.TrimSpace(req.MemberID) == "" {
		req.MemberID = ""
		if _, ok := s.runtimeChannelForTopic(w, r, req.GroupID, req.TopicID); !ok {
			return
		}
	} else if _, ok := s.requireRuntimeMember(w, r, req.GroupID, req.TopicID, req.MemberID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.cancelRuntime(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleRuntimePause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimePauseRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if _, ok := s.runtimeChannelForTopic(w, r, req.GroupID, req.TopicID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.pauseRuntime(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleRuntimeReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimeResetRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if _, ok := s.requireRuntimeMember(w, r, req.GroupID, req.TopicID, req.MemberID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.resetRuntimeMember(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleRuntimeQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimeQueueRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	switch req.Op {
	case "promote", "remove":
		if !validID(req.ItemID) {
			writeError(w, http.StatusBadRequest, "invalid item_id")
			return
		}
	case "clear":
		if req.ItemID != "" {
			writeError(w, http.StatusBadRequest, "unexpected item_id")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid op")
		return
	}
	if _, ok := s.requireRuntimeMember(w, r, req.GroupID, req.TopicID, req.MemberID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.queueRuntime(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleRuntimeResend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimeResendRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) || req.MessageID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if _, ok := s.runtimeChannelForTopic(w, r, req.GroupID, req.TopicID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.resendRuntimeMessage(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleRuntimeEdit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimeEditRequest
	if !s.decodeSendJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) || req.MessageID <= 0 || req.ConfirmedThrough < 0 {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if len(req.Original) > s.maxTextBytes || !utf8.ValidString(req.Original) ||
		len(req.Text) > s.maxTextBytes || !utf8.ValidString(req.Text) {
		writeError(w, http.StatusBadRequest, "invalid text")
		return
	}
	if len(req.Images) > 0 {
		images, ok := validateSendImages(req.Images)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid images")
			return
		}
		req.Images = images
	}
	if _, ok := s.runtimeChannelForTopic(w, r, req.GroupID, req.TopicID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	messageID, err := backend.editRuntimeMessage(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, runtimeEditResponse{OK: true, MessageID: messageID})
}

func (s *Server) handleRuntimeDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req RuntimeDeleteRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) || req.MessageID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if _, ok := s.runtimeChannelForTopic(w, r, req.GroupID, req.TopicID); !ok {
		return
	}
	backend, ok := s.runtimeBackend(w)
	if !ok {
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := backend.deleteRuntimeMessage(ctx, req); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}
