package chatbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

var (
	// ErrNotFound reports an unknown upstream channel or topic.
	ErrNotFound = errors.New("upstream not found")
	// ErrInvalid reports upstream request validation failure.
	ErrInvalid = errors.New("upstream rejected request")
	// ErrUnavailable reports a missing or unreachable IPC upstream.
	ErrUnavailable = errors.New("upstream unavailable")
	// ErrTimeout reports an upstream call that exceeded its deadline.
	ErrTimeout = errors.New("upstream timeout")
	// ErrUpstream reports any other upstream failure.
	ErrUpstream = errors.New("upstream error")
)

// Backend is the narrow channel-only surface the bridge needs from the desktop.
type Backend interface {
	ListChannels(ctx context.Context) ([]ChannelInfo, error)
	GetChannel(ctx context.Context, id string) (ChannelInfo, error)
	CreateTopic(ctx context.Context, channelID, title string) (TopicInfo, error)
	PageMessages(ctx context.Context, topicID string, before int64, limit int) (MessagePage, error)
	SendMessage(ctx context.Context, channelID, topicID, text string) error
}

// IPCBackend talks to the desktop daemon over its local unix socket.
type IPCBackend struct {
	SelfAvatar func() string
	Socket     string
	Timeout    time.Duration
}

// NewIPCBackend builds a backend with a per-call deadline.
func NewIPCBackend(socket string, timeout time.Duration) *IPCBackend {
	if timeout <= 0 {
		timeout = DefaultUpstreamTimeout
	}
	return &IPCBackend{Socket: socket, Timeout: timeout}
}

type wireMember struct {
	ProfileID   string `json:"profile_id,omitempty"`
	Avatar      string `json:"avatar"`
	ID          string `json:"id"`
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name"`
	Remote      string `json:"remote"`
	AgentKind   string `json:"agent_kind"`
	Model       string `json:"model"`
}

type wireVerify struct {
	State string `json:"state"`
}

type wireTopic struct {
	ID          string          `json:"id"`
	ChannelID   string          `json:"channel_id"`
	Title       string          `json:"title"`
	IsMain      bool            `json:"is_main"`
	ParentMsgID int64           `json:"parent_msg_id"`
	DoneMeans   string          `json:"done_means"`
	Verify      json.RawMessage `json:"verify"`
}

// wireChannel deliberately decodes only whitelisted fields. Sensitive upstream
// fields (paths, persona, policies, session ids, bindings, ...) are dropped.
type wireChannel struct {
	Avatar  string       `json:"avatar"`
	ID      string       `json:"id"`
	Kind    string       `json:"kind"`
	Pinned  bool         `json:"pinned"`
	Name    string       `json:"name"`
	Members []wireMember `json:"members"`
	Topics  []wireTopic  `json:"topics"`
}

type wireTool struct {
	Name string `json:"name"`
}

// wireMessage decodes only the message fields exposed to the phone.
type wireMessage struct {
	SenderID     string            `json:"sender_id"`
	ID           int64             `json:"id"`
	SenderType   string            `json:"sender_type"`
	SenderName   string            `json:"sender_name"`
	SenderHandle string            `json:"sender_handle"`
	SenderRemote string            `json:"sender_remote"`
	Text         string            `json:"text"`
	Status       string            `json:"status"`
	CreatedAt    time.Time         `json:"created_at"`
	Tools        []json.RawMessage `json:"tools"`
}

type wireMessagePage struct {
	Split    bool          `json:"split,omitempty"`
	NextPart string        `json:"next_part,omitempty"`
	Messages []wireMessage `json:"messages"`
	Older    bool          `json:"older"`
	Newer    bool          `json:"newer"`
}

func normalizeChannelKind(kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), "dm") {
		return "dm"
	}
	return "group"
}

func sanitizeVerifyState(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v wireVerify
	if err := json.Unmarshal(raw, &v); err != nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(v.State)) {
	case "running", "pass", "fail", "error":
		return strings.ToLower(strings.TrimSpace(v.State))
	default:
		return ""
	}
}

func sanitizeChannel(w wireChannel) ChannelInfo {
	out := ChannelInfo{
		Avatar: safeAvatar(w.Avatar),
		ID:     w.ID,
		Kind:   normalizeChannelKind(w.Kind),
		Pinned: w.Pinned,
		Name:   w.Name,
	}
	out.Members = make([]MemberInfo, 0, len(w.Members))
	for _, m := range w.Members {
		handle := strings.TrimSpace(m.Handle)
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = handle
		}
		out.Members = append(out.Members, MemberInfo{
			ProfileID: m.ProfileID,
			Avatar:    safeAvatar(m.Avatar),
			ID:        m.ID,
			Handle:    handle,
			Name:      name,
			Remote:    strings.TrimSpace(m.Remote),
			AgentKind: strings.TrimSpace(m.AgentKind),
			Model:     strings.TrimSpace(m.Model),
		})
	}
	out.Topics = make([]TopicInfo, 0, len(w.Topics))
	for _, t := range w.Topics {
		out.Topics = append(out.Topics, sanitizeTopic(t))
	}
	return out
}

func sanitizeTopic(w wireTopic) TopicInfo {
	return TopicInfo{
		ID:          w.ID,
		Title:       w.Title,
		IsMain:      w.IsMain,
		ParentMsgID: w.ParentMsgID,
		DoneMeans:   strings.TrimSpace(w.DoneMeans),
		VerifyState: sanitizeVerifyState(w.Verify),
	}
}

func mapMessageKind(kind string) string {
	switch kind {
	case "user", "member", "system":
		return kind
	default:
		return "system"
	}
}

func mapMessageStatus(status string) string {
	switch status {
	case "streaming", "running":
		return "running"
	case "error", "failed":
		return "failed"
	case "cancelled", "canceled":
		return "canceled"
	case "", "done":
		return "done"
	default:
		return "done"
	}
}

func sanitizeToolNames(raw []json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	const maxTools = 20
	out := make([]string, 0, min(len(raw), maxTools))
	for _, item := range raw {
		if len(out) >= maxTools {
			break
		}
		var wt wireTool
		if err := json.Unmarshal(item, &wt); err != nil {
			continue
		}
		name := strings.TrimSpace(wt.Name)
		if name != "" {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeMessage(w wireMessage) MessageInfo {
	sender := strings.TrimSpace(w.SenderName)
	if sender == "" {
		sender = strings.TrimSpace(w.SenderHandle)
	}
	var createdAt int64
	if !w.CreatedAt.IsZero() {
		createdAt = w.CreatedAt.UnixMilli()
	}
	return MessageInfo{
		SenderID:     w.SenderID,
		ID:           w.ID,
		Sender:       sender,
		SenderRemote: strings.TrimSpace(w.SenderRemote),
		Kind:         mapMessageKind(w.SenderType),
		Text:         w.Text,
		Status:       mapMessageStatus(w.Status),
		CreatedAt:    createdAt,
		ToolNames:    sanitizeToolNames(w.Tools),
	}
}

func (b *IPCBackend) call(ctx context.Context, method string, params any, out any) error {
	if strings.TrimSpace(b.Socket) == "" {
		return ErrUnavailable
	}
	timeout := b.Timeout
	if timeout <= 0 {
		timeout = DefaultUpstreamTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := callCtx.Deadline()

	var dialer net.Dialer
	conn, err := dialer.DialContext(callCtx, "unix", b.Socket)
	if err != nil {
		return classifyCallError(callCtx, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return ErrUnavailable
	}
	stop := context.AfterFunc(callCtx, func() { _ = conn.Close() })
	defer stop()

	if params == nil {
		params = map[string]any{}
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return ErrUpstream
	}
	req, err := json.Marshal(struct {
		ID     string          `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}{ID: "chatbridge", Method: method, Params: rawParams})
	if err != nil {
		return ErrUpstream
	}

	client := ipc.NewClient(conn)
	frames, err := client.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: req}, func(t ipc.Type) bool {
		return t == ipc.TypeRPC || t == ipc.TypeError
	})
	if err != nil {
		return classifyCallError(callCtx, err)
	}
	if len(frames) == 0 {
		return ErrUpstream
	}
	last := frames[len(frames)-1]
	if last.Type == ipc.TypeError {
		return ErrUpstream
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(last.Payload, &resp); err != nil {
		return ErrUpstream
	}
	if resp.Error != nil {
		return classifyRPCError(resp.Error.Code, resp.Error.Message)
	}
	if out != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return ErrUpstream
		}
	}
	return nil
}

func classifyCallError(callCtx context.Context, err error) error {
	if errors.Is(callCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrTimeout
	}
	return ErrUnavailable
}

func classifyRPCError(rawCode json.RawMessage, message string) error {
	code := strings.TrimSpace(string(rawCode))
	var s string
	if json.Unmarshal(rawCode, &s) == nil {
		code = s
	}
	code = strings.Trim(code, `"`)
	switch code {
	case protocol.CodeNotFound:
		return ErrNotFound
	case protocol.CodeInternal:
		// The channels store returns a plain ErrNotFound, which the RPC encoder
		// wraps as an internal error with this exact message. Never forward the
		// upstream message to the client.
		if strings.TrimSpace(message) == "channels: not found" {
			return ErrNotFound
		}
		return ErrUpstream
	case protocol.CodeInvalidParams, protocol.CodeInvalidRequest:
		return ErrInvalid
	case protocol.CodeTimeout:
		return ErrTimeout
	case protocol.CodeBusy:
		return ErrUnavailable
	default:
		return ErrUpstream
	}
}

// ListChannels maps channels.list to sanitized group metadata.
func (b *IPCBackend) ListChannels(ctx context.Context) ([]ChannelInfo, error) {
	var wire []wireChannel
	if err := b.call(ctx, protocol.MethodChannelsList, map[string]any{"mobile": true}, &wire); err != nil {
		return nil, err
	}
	out := make([]ChannelInfo, 0, len(wire))
	for _, ch := range wire {
		out = append(out, sanitizeChannel(ch))
	}
	return out, nil
}

// GetChannel maps channels.get to sanitized channel metadata.
func (b *IPCBackend) GetChannel(ctx context.Context, id string) (ChannelInfo, error) {
	var wire wireChannel
	if err := b.call(ctx, protocol.MethodChannelsGet, map[string]string{"id": id}, &wire); err != nil {
		return ChannelInfo{}, err
	}
	return sanitizeChannel(wire), nil
}

// CreateTopic maps channels.topic.create with only channel_id and title.
func (b *IPCBackend) CreateTopic(ctx context.Context, channelID, title string) (TopicInfo, error) {
	var wire wireTopic
	params := map[string]string{"channel_id": channelID, "title": title}
	if err := b.call(ctx, protocol.MethodChannelsTopicCreate, params, &wire); err != nil {
		return TopicInfo{}, err
	}
	return sanitizeTopic(wire), nil
}

// PageMessages maps channels.messages.page. before is strictly exclusive.
func (b *IPCBackend) PageMessages(ctx context.Context, topicID string, before int64, limit int) (MessagePage, error) {
	anchor := int64(math.MaxInt64)
	if before > 0 {
		anchor = before - 1
	}
	params := struct {
		TopicID string `json:"topic_id"`
		Anchor  int64  `json:"anchor"`
		Mobile  bool   `json:"mobile"`
		Forward bool   `json:"forward"`
		Limit   int    `json:"limit"`
	}{TopicID: topicID, Anchor: anchor, Mobile: true, Forward: false, Limit: limit}
	var wire wireMessagePage
	if err := b.call(ctx, protocol.MethodChannelsMessagesPage, params, &wire); err != nil {
		return MessagePage{}, err
	}
	out := MessagePage{Split: wire.Split, NextPart: wire.NextPart, Messages: make([]MessageInfo, 0, len(wire.Messages)), HasMore: wire.Older}
	for _, m := range wire.Messages {
		out.Messages = append(out.Messages, sanitizeMessage(m))
	}
	return out, nil
}

type textPart struct {
	ID       int64  `json:"id"`
	Text     string `json:"text"`
	NextPart string `json:"next_part,omitempty"`
}

func (b *IPCBackend) messagePart(ctx context.Context, topic, part string) (textPart, error) {
	var out textPart
	err := b.call(ctx, protocol.MethodChannelsMessagesPage, map[string]any{"topic_id": topic, "mobile": true, "part": part}, &out)
	return out, err
}

// SendMessage maps channels.send exactly once; callers must not retry writes.
func (b *IPCBackend) SendMessage(ctx context.Context, channelID, topicID, text string) error {
	params := map[string]string{
		"channel_id": channelID,
		"topic_id":   topicID,
		"text":       text,
	}
	if err := b.call(ctx, protocol.MethodChannelsSend, params, nil); err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	return nil
}
