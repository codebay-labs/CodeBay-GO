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
	ListProfiles(ctx context.Context) ([]MemberInfo, error)
	CreateDM(ctx context.Context, handle string) (ChannelInfo, error)
}

// IPCBackend talks to the desktop daemon over its local unix socket.
type IPCBackend struct {
	Socket  string
	Timeout time.Duration
}

// NewIPCBackend builds a backend with a per-call deadline.
func NewIPCBackend(socket string, timeout time.Duration) *IPCBackend {
	if timeout <= 0 {
		timeout = DefaultUpstreamTimeout
	}
	return &IPCBackend{Socket: socket, Timeout: timeout}
}

type wireMember struct {
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name"`
}

type wireVerify struct {
	State   string    `json:"state"`
	Command string    `json:"command"`
	At      time.Time `json:"at"`
}

type wireTopic struct {
	ID            string     `json:"id"`
	ChannelID     string     `json:"channel_id"`
	Title         string     `json:"title"`
	Status        string     `json:"status"`
	IsMain        bool       `json:"is_main"`
	ParentMsgID   int64      `json:"parent_msg_id"`
	DoneMeans     string     `json:"done_means"`
	VerifyCommand string     `json:"verify_command"`
	Verify        wireVerify `json:"verify"`
}

// wireChannel deliberately decodes only whitelisted fields. Sensitive upstream
// fields (paths, persona, policies, session ids, bindings, ...) are dropped.
type wireChannel struct {
	ID      string       `json:"id"`
	Kind    string       `json:"kind"`
	Name    string       `json:"name"`
	Members []wireMember `json:"members"`
	Topics  []wireTopic  `json:"topics"`
}

// wireTool decodes only the whitelisted tool summary fields; command, output,
// detail and remote/workdir fields are deliberately absent.
type wireTool struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	StartedMs int64  `json:"started_ms"`
	EndedMs   int64  `json:"ended_ms"`
}

// wireMessage decodes only the message fields exposed to the phone.
type wireMessage struct {
	ID           int64      `json:"id"`
	SenderType   string     `json:"sender_type"`
	SenderName   string     `json:"sender_name"`
	SenderHandle string     `json:"sender_handle"`
	Text         string     `json:"text"`
	Status       string     `json:"status"`
	CreatedAt    time.Time  `json:"created_at"`
	DurationMs   int64      `json:"duration_ms"`
	Tools        []wireTool `json:"tools"`
}

type wireMessagePage struct {
	Messages []wireMessage `json:"messages"`
	Older    bool          `json:"older"`
	Newer    bool          `json:"newer"`
}

// wireProfile decodes the profile fields needed to create a DM locally. None
// of these fields are ever returned to the phone; the public contact shape is
// only handle and display name.
type wireProfile struct {
	ID             string   `json:"id"`
	Handle         string   `json:"handle"`
	Name           string   `json:"name"`
	Avatar         string   `json:"avatar"`
	AgentKind      string   `json:"agent_kind"`
	Model          string   `json:"model"`
	ThoughtLevel   string   `json:"thought_level"`
	PermissionMode string   `json:"permission_mode"`
	Kind           string   `json:"kind"`
	RoleKind       string   `json:"role_kind"`
	Remote         string   `json:"remote"`
	WorkDir        string   `json:"work_dir"`
	Role           string   `json:"role"`
	Persona        string   `json:"persona"`
	SkillMode      string   `json:"skill_mode"`
	Skills         []string `json:"skills"`
	AutoApprove    bool     `json:"auto_approve"`
	CompactPercent int      `json:"compact_percent"`
	BillionContext bool     `json:"billion_context"`
}

// normalizeContactHandle mirrors channels.NormalizeHandle so contact handles
// round-trip between the address book and DM creation.
func normalizeContactHandle(raw string) string {
	s := strings.TrimSpace(raw)
	for strings.HasPrefix(s, "@") {
		s = strings.TrimPrefix(s, "@")
	}
	s = strings.TrimSpace(s)
	return strings.Join(strings.Fields(s), "-")
}

func contactHandle(p wireProfile) string {
	h := normalizeContactHandle(p.Handle)
	if h == "" {
		h = normalizeContactHandle(p.Name)
	}
	if h == "" {
		h = "bot"
	}
	return h
}

func contactName(p wireProfile) string {
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	return contactHandle(p)
}

// dmMember converts a profile to the channels.create member payload. The
// values stay local to the daemon socket and are never echoed to the phone.
type dmMemberPayload struct {
	Handle         string   `json:"handle"`
	DisplayName    string   `json:"display_name"`
	Avatar         string   `json:"avatar,omitempty"`
	AgentKind      string   `json:"agent_kind"`
	Model          string   `json:"model,omitempty"`
	ThoughtLevel   string   `json:"thought_level,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	RoleKind       string   `json:"role_kind,omitempty"`
	Remote         string   `json:"remote,omitempty"`
	WorkDir        string   `json:"work_dir"`
	Role           string   `json:"role,omitempty"`
	Persona        string   `json:"persona,omitempty"`
	SkillMode      string   `json:"skill_mode,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	AutoApprove    bool     `json:"auto_approve,omitempty"`
	CompactPercent int      `json:"compact_percent,omitempty"`
	BillionContext bool     `json:"billion_context,omitempty"`
	Enabled        bool     `json:"enabled"`
	ProfileID      string   `json:"profile_id,omitempty"`
}

func dmMemberFromProfile(p wireProfile) dmMemberPayload {
	return dmMemberPayload{
		Handle:         contactHandle(p),
		DisplayName:    contactName(p),
		Avatar:         p.Avatar,
		AgentKind:      strings.TrimSpace(p.AgentKind),
		Model:          p.Model,
		ThoughtLevel:   p.ThoughtLevel,
		PermissionMode: p.PermissionMode,
		Kind:           p.Kind,
		RoleKind:       p.RoleKind,
		Remote:         p.Remote,
		WorkDir:        p.WorkDir,
		Role:           p.Role,
		Persona:        p.Persona,
		SkillMode:      p.SkillMode,
		Skills:         p.Skills,
		AutoApprove:    p.AutoApprove,
		CompactPercent: p.CompactPercent,
		BillionContext: p.BillionContext,
		Enabled:        true,
		ProfileID:      p.ID,
	}
}

func sanitizeChannel(w wireChannel) ChannelInfo {
	out := ChannelInfo{ID: w.ID, Kind: w.Kind, Name: w.Name}
	out.Members = make([]MemberInfo, 0, len(w.Members))
	for _, m := range w.Members {
		handle := strings.TrimSpace(m.Handle)
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = handle
		}
		out.Members = append(out.Members, MemberInfo{Handle: handle, Name: name})
	}
	out.Topics = make([]TopicInfo, 0, len(w.Topics))
	for _, t := range w.Topics {
		out.Topics = append(out.Topics, sanitizeTopic(t))
	}
	return out
}

// cleanLine collapses control characters and whitespace into single spaces and
// truncates to maxRunes so hostile or unbounded upstream text cannot reach the
// phone UI.
func cleanLine(raw string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, raw)), " ")
	if maxRunes <= 0 {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	return string(runes[:maxRunes]) + "…"
}

// cleanBlock keeps line breaks for multi-line completion criteria while
// stripping other control characters.
func cleanBlock(raw string, maxRunes int) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t' || r == '\r':
			return ' '
		case r < 0x20 || r == 0x7f:
			return -1
		}
		return r
	}, raw)
	cleaned = strings.TrimSpace(cleaned)
	if maxRunes <= 0 {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	return string(runes[:maxRunes]) + "…"
}

func sanitizeVerifyState(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pass", "fail", "error", "running":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func sanitizeTopic(w wireTopic) TopicInfo {
	out := TopicInfo{
		ID:          w.ID,
		Title:       cleanLine(w.Title, 200),
		ParentMsgID: w.ParentMsgID,
		IsMain:      w.IsMain,
		DoneMeans:   cleanBlock(w.DoneMeans, 280),
	}
	switch strings.ToLower(strings.TrimSpace(w.Status)) {
	case "open", "resolved":
		out.Status = strings.ToLower(strings.TrimSpace(w.Status))
	}
	state := sanitizeVerifyState(w.Verify.State)
	command := cleanLine(w.Verify.Command, 200)
	if command == "" {
		command = cleanLine(w.VerifyCommand, 200)
	}
	at := ""
	if !w.Verify.At.IsZero() {
		at = w.Verify.At.UTC().Format(time.RFC3339)
	}
	if state != "" || command != "" || at != "" {
		out.Verify = &Verify{State: state, Command: command, At: at}
	}
	return out
}

func sanitizeTools(tools []wireTool) []Tool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]Tool, 0, min(len(tools), maxPublicTools))
	for _, t := range tools {
		if len(out) >= maxPublicTools {
			break
		}
		name := cleanLine(t.Name, 80)
		if name == "" {
			continue
		}
		var duration int64
		if t.EndedMs > t.StartedMs && t.StartedMs > 0 {
			duration = t.EndedMs - t.StartedMs
		}
		out = append(out, Tool{
			Name:       name,
			Kind:       cleanLine(t.Kind, 40),
			Status:     cleanLine(t.Status, 40),
			DurationMs: duration,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// maxPublicTools bounds the number of tool summaries sent per message.
const maxPublicTools = 20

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

func sanitizeMessage(w wireMessage) MessageInfo {
	sender := strings.TrimSpace(w.SenderName)
	if sender == "" {
		sender = strings.TrimSpace(w.SenderHandle)
	}
	createdAt := ""
	if !w.CreatedAt.IsZero() {
		createdAt = w.CreatedAt.UTC().Format(time.RFC3339)
	}
	duration := w.DurationMs
	if duration < 0 {
		duration = 0
	}
	return MessageInfo{
		ID:           w.ID,
		Sender:       sender,
		SenderHandle: cleanLine(w.SenderHandle, 64),
		Kind:         mapMessageKind(w.SenderType),
		Text:         w.Text,
		Status:       mapMessageStatus(w.Status),
		CreatedAt:    createdAt,
		DurationMs:   duration,
		Tools:        sanitizeTools(w.Tools),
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
	if err := b.call(ctx, protocol.MethodChannelsList, map[string]any{}, &wire); err != nil {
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
		Forward bool   `json:"forward"`
		Limit   int    `json:"limit"`
	}{TopicID: topicID, Anchor: anchor, Forward: false, Limit: limit}
	var wire wireMessagePage
	if err := b.call(ctx, protocol.MethodChannelsMessagesPage, params, &wire); err != nil {
		return MessagePage{}, err
	}
	out := MessagePage{Messages: make([]MessageInfo, 0, len(wire.Messages)), HasMore: wire.Older}
	for _, m := range wire.Messages {
		out.Messages = append(out.Messages, sanitizeMessage(m))
	}
	return out, nil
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

// ListProfiles maps channels.profiles.list to public contacts (handle and
// name only), deduplicated by normalized handle.
func (b *IPCBackend) ListProfiles(ctx context.Context) ([]MemberInfo, error) {
	var wire []wireProfile
	if err := b.call(ctx, protocol.MethodChannelsProfilesList, map[string]any{}, &wire); err != nil {
		return nil, err
	}
	out := make([]MemberInfo, 0, len(wire))
	seen := make(map[string]bool, len(wire))
	for _, p := range wire {
		handle := contactHandle(p)
		key := strings.ToLower(handle)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, MemberInfo{Handle: handle, Name: contactName(p)})
	}
	return out, nil
}

// CreateDM reuses an existing 1v1 conversation for handle or asks the desktop
// to create one from the matching member profile. Only whitelisted fields are
// sent upstream and only the sanitized channel is returned.
func (b *IPCBackend) CreateDM(ctx context.Context, handle string) (ChannelInfo, error) {
	want := normalizeContactHandle(handle)
	if want == "" {
		return ChannelInfo{}, ErrInvalid
	}
	channels, err := b.ListChannels(ctx)
	if err != nil {
		return ChannelInfo{}, err
	}
	for _, ch := range channels {
		if !strings.EqualFold(ch.Kind, "dm") {
			continue
		}
		for _, m := range ch.Members {
			if strings.EqualFold(normalizeContactHandle(m.Handle), want) {
				return ch, nil
			}
		}
	}
	var profiles []wireProfile
	if err := b.call(ctx, protocol.MethodChannelsProfilesList, map[string]any{}, &profiles); err != nil {
		return ChannelInfo{}, err
	}
	var match *wireProfile
	for i := range profiles {
		if strings.EqualFold(contactHandle(profiles[i]), want) {
			match = &profiles[i]
			break
		}
	}
	if match == nil {
		return ChannelInfo{}, ErrNotFound
	}
	member := dmMemberFromProfile(*match)
	params := struct {
		Kind          string            `json:"kind"`
		DMProfileID   string            `json:"dm_profile_id,omitempty"`
		Name          string            `json:"name"`
		Collaboration map[string]string `json:"collaboration"`
		Members       []dmMemberPayload `json:"members"`
	}{
		Kind:          "dm",
		DMProfileID:   match.ID,
		Name:          member.DisplayName,
		Collaboration: map[string]string{"mode": "direct"},
		Members:       []dmMemberPayload{member},
	}
	var created wireChannel
	if err := b.call(ctx, protocol.MethodChannelsCreate, params, &created); err != nil {
		return ChannelInfo{}, err
	}
	out := sanitizeChannel(created)
	if out.ID == "" {
		return ChannelInfo{}, ErrUpstream
	}
	return out, nil
}
