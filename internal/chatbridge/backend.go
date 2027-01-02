package chatbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

var (
	// ErrNotFound reports an unknown upstream channel or topic.
	ErrNotFound = errors.New("upstream not found")
	// ErrInvalid reports upstream request validation failure.
	ErrInvalid = errors.New("upstream rejected request")
	// ErrHandleImmutable reports an attempt to change an existing @handle.
	ErrHandleImmutable = errors.New("handle is immutable")
	// ErrUnavailable reports a missing or unreachable IPC upstream.
	ErrUnavailable = errors.New("upstream unavailable")
	// ErrTimeout reports an upstream call that exceeded its deadline.
	ErrTimeout = errors.New("upstream timeout")
	// ErrUpstream reports any other upstream failure.
	ErrUpstream = errors.New("upstream error")
	// ErrUnauthorized reports a missing, revoked, or unbound caller identity.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrForbiddenScope reports a caller lacking the required permission scope.
	ErrForbiddenScope = errors.New("forbidden_scope")
	// ErrLocalOnly reports a host-only capability invoked from a remote caller.
	ErrLocalOnly = errors.New("local_only")
	// ErrConflict reports an idempotency key reused with different parameters.
	ErrConflict = errors.New("conflict")
	// ErrInProgress reports a write already executing for the same idempotency key.
	ErrInProgress = errors.New("in_progress")
	// ErrPayloadTooLarge reports an upstream request rejected for exceeding limits.
	ErrPayloadTooLarge = errors.New("payload_too_large")
)

// Backend is the narrow channel-only surface the bridge needs from the desktop.
type Backend interface {
	ListChannels(ctx context.Context) ([]ChannelInfo, error)
	GetChannel(ctx context.Context, id string) (ChannelInfo, error)
	CreateTopic(ctx context.Context, channelID, title string) (TopicInfo, error)
	PageMessages(ctx context.Context, topicID string, before int64, limit int) (MessagePage, error)
	SendMessage(ctx context.Context, channelID, topicID, text string, images []Image, replyTo int64) error
	SetChannelHiddenInAll(ctx context.Context, channelID string, hidden bool) error
	SetTopicStatus(ctx context.Context, topicID, status string) error
	FilePreview(ctx context.Context, req FilePreviewRequest) (FilePreview, error)
}

// RPCDoFunc executes one raw JSON-RPC request in-process and returns the raw
// JSON-RPC response frame. It must not bypass the daemon's middleware chain.
type RPCDoFunc func(ctx context.Context, rawRequest []byte) ([]byte, error)

type idempotencyKeyContextKey struct{}

// withIdempotencyKey attaches a validated HTTP Idempotency-Key to ctx so the
// backend can forward it in the JSON-RPC request envelope.
func withIdempotencyKey(ctx context.Context, key string) context.Context {
	if key == "" {
		return ctx
	}
	return context.WithValue(ctx, idempotencyKeyContextKey{}, key)
}

func idempotencyKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	key, _ := ctx.Value(idempotencyKeyContextKey{}).(string)
	return key
}

// IPCBackend talks to the desktop daemon either over its local unix socket or
// through an in-process dispatch callback.
type IPCBackend struct {
	MeshProjects func() ([]string, error)
	Mesh         func(string) (MeshStatus, error)
	V2           RPCDoFunc
	Wake         func() <-chan struct{}
	SelfAvatar   func() string
	Socket       string
	Dispatch     RPCDoFunc
	Timeout      time.Duration
}

// NewIPCBackend builds a backend with a per-call deadline.
func NewIPCBackend(socket string, timeout time.Duration) *IPCBackend {
	if timeout <= 0 {
		timeout = DefaultUpstreamTimeout
	}
	return &IPCBackend{Socket: socket, Timeout: timeout}
}

// NewInProcessBackend builds a backend that dispatches JSON-RPC directly into
// the daemon handler without opening a unix socket.
func NewInProcessBackend(dispatch RPCDoFunc, timeout time.Duration) *IPCBackend {
	if timeout <= 0 {
		timeout = DefaultUpstreamTimeout
	}
	return &IPCBackend{Dispatch: dispatch, Timeout: timeout}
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
	Enabled     bool   `json:"enabled"`
}

type wireVerify struct {
	State string `json:"state"`
}

type wireTopic struct {
	ID          string          `json:"id"`
	ChannelID   string          `json:"channel_id"`
	Title       string          `json:"title"`
	Kind        string          `json:"kind"`
	Status      string          `json:"status"`
	IsMain      bool            `json:"is_main"`
	ParentMsgID int64           `json:"parent_msg_id"`
	DoneMeans   string          `json:"done_means"`
	Verify      json.RawMessage `json:"verify"`
	CreatedAt   wireMillis      `json:"created_at"`
	UpdatedAt   wireMillis      `json:"updated_at"`
}

// wireMillis accepts both the mobile API's Unix milliseconds and the desktop
// store's RFC3339 timestamps, exposing one integer millisecond shape.
type wireMillis int64

func (m *wireMillis) UnmarshalJSON(raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == `""` {
		*m = 0
		return nil
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		*m = wireMillis(n)
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if strings.TrimSpace(s) == "" {
			*m = 0
			return nil
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			*m = wireMillis(t.UnixMilli())
			return nil
		}
	}
	return fmt.Errorf("chatbridge: invalid timestamp %s", trimmed)
}

// wireChannel deliberately decodes only whitelisted fields. Sensitive upstream
// fields (paths, persona, policies, session ids, bindings, ...) are dropped.
type wireChannel struct {
	Avatar      string       `json:"avatar"`
	ID          string       `json:"id"`
	Kind        string       `json:"kind"`
	Pinned      bool         `json:"pinned"`
	HiddenInAll bool         `json:"hidden_in_all"`
	Name        string       `json:"name"`
	CreatedAt   wireMillis   `json:"created_at"`
	UpdatedAt   wireMillis   `json:"updated_at"`
	Members     []wireMember `json:"members"`
	Topics      []wireTopic  `json:"topics"`
}

type wireTool struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	Command     string `json:"command"`
	Output      string `json:"output"`
	PhaseIdx    int    `json:"phase_idx"`
	Phase       string `json:"phase"`
	StartedMs   int64  `json:"started_ms"`
	EndedMs     int64  `json:"ended_ms"`
	SavedTokens int64  `json:"saved_tokens"`
}

type wireImage struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

type wireContext struct {
	Used          uint64 `json:"used"`
	Size          uint64 `json:"size"`
	Managed       bool   `json:"managed"`
	ProxyInput    uint64 `json:"proxy_input"`
	ProxyOutput   uint64 `json:"proxy_output"`
	Compact       string `json:"compact"`
	AfterUsed     uint64 `json:"after_used"`
	AfterSize     uint64 `json:"after_size"`
	BuiltinHealth string `json:"builtin_health"`
	BuiltinReason string `json:"builtin_reason"`
	ProxyUsage    string `json:"proxy_usage"`
	FoldedItems   int    `json:"folded_items"`
	SavedTokens   int    `json:"saved_tokens"`
	StorageBytes  int64  `json:"storage_bytes"`
}

// wireMessage decodes only the message fields exposed to the phone.
type wireMessage struct {
	SenderID          string            `json:"sender_id"`
	ID                int64             `json:"id"`
	SenderType        string            `json:"sender_type"`
	Source            string            `json:"source"`
	SenderName        string            `json:"sender_name"`
	SenderHandle      string            `json:"sender_handle"`
	SenderRemote      string            `json:"sender_remote"`
	Text              string            `json:"text"`
	ProgressText      string            `json:"progress_text"`
	Status            string            `json:"status"`
	CreatedAt         time.Time         `json:"created_at"`
	Tools             []json.RawMessage `json:"tools"`
	ToolCount         int               `json:"tool_count"`
	InputReceipts     []json.RawMessage `json:"input_receipts"`
	InputReceiptCount int               `json:"input_receipt_count"`
	ToolIssueCount    int               `json:"tool_issue_count"`
	Images            []json.RawMessage `json:"images"`
	Mentions          []string          `json:"mentions"`
	TriggerID         int64             `json:"trigger_id"`
	DurationMs        int64             `json:"duration_ms"`
	WorkAction        string            `json:"work_action"`
	DispatchMode      string            `json:"dispatch_mode"`
	Hop               int               `json:"hop"`
	Context           json.RawMessage   `json:"context"`
}

type wireMessagePage struct {
	Split    bool          `json:"split,omitempty"`
	NextPart string        `json:"next_part,omitempty"`
	Messages []wireMessage `json:"messages"`
	Older    bool          `json:"older"`
	Newer    bool          `json:"newer"`
}

type wireToolPage struct {
	Tools []json.RawMessage `json:"tools"`
	Total int               `json:"total"`
	Start int               `json:"start"`
	Older bool              `json:"older"`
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

// normalizeModel unwraps JSON-quoted model values, including nested strings
// and string arrays, so the phone never renders escaped quotes or brackets.
func normalizeModel(raw string) string {
	v := strings.TrimSpace(raw)
	for i := 0; i < 6 && v != ""; i++ {
		var quoted string
		if err := json.Unmarshal([]byte(v), &quoted); err == nil {
			next := strings.TrimSpace(quoted)
			if next == v {
				break
			}
			v = next
			continue
		}
		var parts []any
		if err := json.Unmarshal([]byte(v), &parts); err == nil {
			cleaned := make([]string, 0, len(parts))
			for _, item := range parts {
				switch value := item.(type) {
				case string:
					if s := normalizeModel(value); s != "" {
						cleaned = append(cleaned, s)
					}
				}
			}
			v = strings.Join(cleaned, " / ")
			break
		}
		break
	}
	v = strings.TrimSpace(v)
	if len(v) > 300 {
		v = clipChatText(v, 300, false)
	}
	return v
}

func clipChatText(raw string, limit int, tail bool) string {
	if raw == "" || limit <= 0 {
		return ""
	}
	s := strings.ToValidUTF8(raw, "")
	if len(s) <= limit {
		return s
	}
	if tail {
		start := len(s) - limit
		for start < len(s) && !utf8.RuneStart(s[start]) {
			start++
		}
		return "…" + s[start:]
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}

func sanitizeTopicKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "feature", "bug", "investigate", "general":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func sanitizeTopicStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "open", "resolved":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func sanitizeChannel(w wireChannel) ChannelInfo {
	out := ChannelInfo{
		Avatar:      safeAvatar(w.Avatar),
		ID:          w.ID,
		Kind:        normalizeChannelKind(w.Kind),
		Pinned:      w.Pinned,
		HiddenInAll: w.HiddenInAll,
		Name:        w.Name,
		CreatedAt:   int64(w.CreatedAt),
		UpdatedAt:   int64(w.UpdatedAt),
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
			Model:     normalizeModel(m.Model),
			Enabled:   m.Enabled,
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
		Kind:        sanitizeTopicKind(w.Kind),
		Status:      sanitizeTopicStatus(w.Status),
		IsMain:      w.IsMain,
		ParentMsgID: w.ParentMsgID,
		DoneMeans:   strings.TrimSpace(w.DoneMeans),
		VerifyState: sanitizeVerifyState(w.Verify),
		CreatedAt:   int64(w.CreatedAt),
		UpdatedAt:   int64(w.UpdatedAt),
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

const maxMessageTools = 20

func sanitizeTool(wt wireTool) (Tool, bool) {
	name := strings.TrimSpace(clipChatText(wt.Name, 2048, false))
	if name == "" {
		return Tool{}, false
	}
	return Tool{
		Name:        name,
		Kind:        strings.TrimSpace(clipChatText(wt.Kind, 64, false)),
		Status:      strings.TrimSpace(clipChatText(wt.Status, 64, false)),
		Detail:      strings.TrimSpace(clipChatText(wt.Detail, 2<<10, false)),
		Command:     strings.TrimSpace(clipChatText(wt.Command, 4<<10, false)),
		Output:      strings.TrimSpace(clipChatText(wt.Output, 8<<10, true)),
		PhaseIdx:    max(0, wt.PhaseIdx),
		Phase:       strings.TrimSpace(clipChatText(wt.Phase, 512, false)),
		StartedMs:   max(0, wt.StartedMs),
		EndedMs:     max(0, wt.EndedMs),
		SavedTokens: max(0, wt.SavedTokens),
	}, true
}

// sanitizeTools keeps the newest valid tools and the total valid count declared
// by mobile projection. Old upstreams omit the count; their tools are used as-is.
func sanitizeTools(raw []json.RawMessage, declaredTotal int) ([]Tool, []string, int) {
	total := 0
	var tools []Tool
	if len(raw) > 0 {
		tools = make([]Tool, 0, min(len(raw), maxMessageTools))
	}
	for _, item := range raw {
		var wt wireTool
		if err := json.Unmarshal(item, &wt); err != nil {
			continue
		}
		tool, ok := sanitizeTool(wt)
		if !ok {
			continue
		}
		total++
		if len(tools) == maxMessageTools {
			copy(tools, tools[1:])
			tools[len(tools)-1] = tool
		} else {
			tools = append(tools, tool)
		}
	}
	if declaredTotal > total {
		total = declaredTotal
	}
	if len(tools) == 0 {
		return nil, nil, total
	}
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	return tools, names, total
}

func sanitizeImages(raw []json.RawMessage) []Image {
	if len(raw) == 0 {
		return nil
	}
	const maxImages = 4
	const maxImageBudget = 600 << 10
	out := make([]Image, 0, min(len(raw), maxImages))
	total := 0
	for _, item := range raw {
		if len(out) >= maxImages {
			break
		}
		var wi wireImage
		if err := json.Unmarshal(item, &wi); err != nil {
			continue
		}
		mime := strings.ToLower(strings.TrimSpace(wi.MimeType))
		switch mime {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			continue
		}
		data := strings.TrimSpace(wi.Data)
		decoded, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(decoded) == 0 || len(decoded) > 2<<20 {
			continue
		}
		if base64.StdEncoding.EncodeToString(decoded) != data {
			continue
		}
		if total+len(data) > maxImageBudget {
			continue
		}
		total += len(data)
		out = append(out, Image{MimeType: mime, Data: data})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeContext(raw json.RawMessage) *ContextUsage {
	if len(raw) == 0 {
		return nil
	}
	var wc wireContext
	if err := json.Unmarshal(raw, &wc); err != nil || wc.Size == 0 {
		return nil
	}
	compact := strings.ToLower(strings.TrimSpace(wc.Compact))
	switch compact {
	case "compacted", "sent", "unsupported", "failed":
	default:
		compact = ""
	}
	health, reason, proxyUsage := wc.BuiltinHealth, wc.BuiltinReason, wc.ProxyUsage
	switch health {
	case "ok", "observe", "budget", "storage", "tools", "missing":
	default:
		health = ""
	}
	switch reason {
	case "unknown_window", "unsupported_request", "unparsable_request", "recovery_tools_unavailable", "reserve_exceeds_window", "storage_unavailable", "over_budget", "plan_conflict", "no_main_request", "unknown":
	default:
		reason = ""
	}
	switch proxyUsage {
	case "measured", "no_main_request", "missing_sample", "store_unavailable", "unknown":
	default:
		proxyUsage = ""
	}
	return &ContextUsage{
		BuiltinHealth: health, BuiltinReason: reason, ProxyUsage: proxyUsage,
		FoldedItems: max(0, wc.FoldedItems), SavedTokens: max(0, wc.SavedTokens), StorageBytes: max(0, wc.StorageBytes),
		Used:        wc.Used,
		Size:        wc.Size,
		Managed:     wc.Managed,
		ProxyInput:  wc.ProxyInput,
		ProxyOutput: wc.ProxyOutput,
		Compact:     compact,
		AfterUsed:   wc.AfterUsed,
		AfterSize:   wc.AfterSize,
	}
}

func sanitizeMentions(handles []string) []string {
	if len(handles) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(handles), 32))
	for _, handle := range handles {
		handle = strings.TrimSpace(handle)
		if handle == "" || len(handle) > 200 || !utf8.ValidString(handle) {
			continue
		}
		out = append(out, handle)
		if len(out) == 32 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeWorkAction(raw string) string {
	switch strings.TrimSpace(raw) {
	case "verify_request", "member_assign", "member_ask", "member_notify",
		"verify_report", "task_complete", "task_block", "task_request_decision",
		"artifact_publish", "change_publish":
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

func sanitizeDispatchMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ask", "assign", "notify", "followup", "assign_review", "verify":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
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
	tools, toolNames, toolCount := sanitizeTools(w.Tools, w.ToolCount)
	var receipts []Tool
	for _, raw := range w.InputReceipts {
		if len(receipts) >= 8 {
			break
		}
		var wt wireTool
		if json.Unmarshal(raw, &wt) != nil || (wt.Kind != "channel_permission" && wt.Kind != "channel_question") {
			continue
		}
		if t, ok := sanitizeTool(wt); ok {
			receipts = append(receipts, t)
		}
	}
	images := sanitizeImages(w.Images)
	mentions := sanitizeMentions(w.Mentions)
	context := sanitizeContext(w.Context)
	triggerID := max(0, w.TriggerID)
	durationMs := max(0, w.DurationMs)
	hop := w.Hop
	if hop < 0 {
		hop = 0
	}
	if hop > 100 {
		hop = 100
	}
	kind := mapMessageKind(w.SenderType)
	status := mapMessageStatus(w.Status)
	progressText := ""
	if status == "running" && kind == "member" && strings.TrimSpace(w.Text) == "" {
		progressText = clipChatText(strings.TrimSpace(w.ProgressText), 2048, false)
	}
	rawStatus := strings.ToLower(strings.TrimSpace(w.Status))
	editable := kind == "user" && strings.TrimSpace(w.Source) == "codebay_ui" && rawStatus == "done" &&
		(strings.TrimSpace(w.Text) != "" || len(images) > 0)
	retryable := kind == "member" && (rawStatus == "error" || rawStatus == "failed" || rawStatus == "cancelled" || rawStatus == "canceled")
	deletable := rawStatus == "error" || rawStatus == "failed"
	return MessageInfo{
		SenderID:          w.SenderID,
		ID:                w.ID,
		Sender:            sender,
		SenderRemote:      strings.TrimSpace(w.SenderRemote),
		Kind:              kind,
		Text:              w.Text,
		ProgressText:      progressText,
		Status:            status,
		Editable:          editable,
		Retryable:         retryable,
		Deletable:         deletable,
		CreatedAt:         createdAt,
		ToolNames:         toolNames,
		Tools:             tools,
		ToolCount:         toolCount,
		InputReceipts:     receipts,
		InputReceiptCount: max(len(receipts), w.InputReceiptCount),
		ToolIssueCount:    max(0, w.ToolIssueCount),
		Images:            images,
		Mentions:          mentions,
		TriggerID:         triggerID,
		DurationMs:        durationMs,
		WorkAction:        sanitizeWorkAction(w.WorkAction),
		DispatchMode:      sanitizeDispatchMode(w.DispatchMode),
		Hop:               hop,
		Context:           context,
	}
}

func (b *IPCBackend) call(ctx context.Context, method string, params any, out any) error {
	timeout := b.Timeout
	if timeout <= 0 {
		timeout = DefaultUpstreamTimeout
	}
	if method == protocol.MethodQuotaSnapshot {
		timeout = max(timeout, quotaUpstreamTimeout)
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if params == nil {
		params = map[string]any{}
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return ErrUpstream
	}
	req, err := json.Marshal(struct {
		ID             string          `json:"id"`
		Method         string          `json:"method"`
		Params         json.RawMessage `json:"params"`
		IdempotencyKey string          `json:"idempotency_key,omitempty"`
	}{
		ID:             "chatbridge",
		Method:         method,
		Params:         rawParams,
		IdempotencyKey: idempotencyKeyFromContext(ctx),
	})
	if err != nil {
		return ErrUpstream
	}
	if b.Dispatch != nil {
		payload, err := b.Dispatch(callCtx, req)
		if err != nil {
			return classifyCallError(callCtx, err)
		}
		return decodeRPCResponse(payload, out)
	}
	if strings.TrimSpace(b.Socket) == "" {
		return ErrUnavailable
	}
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
	return decodeRPCResponse(last.Payload, out)
}

func decodeRPCResponse(payload []byte, out any) error {
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(payload, &resp); err != nil {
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
	case protocol.CodeUnauthorized:
		return ErrUnauthorized
	case protocol.CodeForbiddenScope:
		return ErrForbiddenScope
	case protocol.CodeLocalOnly:
		return ErrLocalOnly
	case protocol.CodeConflict, protocol.CodeIdempotencyConflict:
		return ErrConflict
	case protocol.CodeInProgress:
		return ErrInProgress
	case protocol.CodePayloadTooLarge:
		return ErrPayloadTooLarge
	case protocol.CodeNotFound:
		return ErrNotFound
	case protocol.CodeInternal:
		// The channels store returns a plain ErrNotFound, which the RPC encoder
		// wraps as an internal error with this exact message. Never forward the
		// upstream message to the client.
		if strings.TrimSpace(message) == "channels: not found" {
			return ErrNotFound
		}
		if strings.TrimSpace(message) == "channels: handle cannot be modified after creation" {
			return ErrHandleImmutable
		}
		if trimmed := strings.TrimSpace(message); strings.HasPrefix(trimmed, "channels: ") &&
			(strings.Contains(trimmed, "is required") || strings.Contains(trimmed, "already exists")) {
			return ErrInvalid
		}
		if isRuntimeValidationError(message) {
			return ErrInvalid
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

// SetChannelHiddenInAll maps channels.setHiddenInAll to hide or restore a
// DM/group row in the mobile "All" list.
func (b *IPCBackend) SetChannelHiddenInAll(ctx context.Context, channelID string, hidden bool) error {
	params := map[string]any{"id": channelID, "hidden": hidden}
	return b.call(ctx, protocol.MethodChannelsSetHiddenInAll, params, nil)
}

// SetTopicStatus maps channels.topic.setStatus to resolve or reopen a topic.
func (b *IPCBackend) SetTopicStatus(ctx context.Context, topicID, status string) error {
	params := map[string]any{"topic_id": topicID, "status": status}
	return b.call(ctx, protocol.MethodChannelsTopicSetStatus, params, nil)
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

// PageMessageTools maps channels.messages.tools; before <= 0 requests the newest window.
func (b *IPCBackend) PageMessageTools(ctx context.Context, topicID string, messageID int64, before int) (MessageToolPage, error) {
	params := struct {
		TopicID   string `json:"topic_id"`
		MessageID int64  `json:"message_id"`
		Before    int    `json:"before,omitempty"`
		Limit     int    `json:"limit"`
	}{TopicID: topicID, MessageID: messageID, Before: max(0, before), Limit: maxMessageTools}
	var wire wireToolPage
	if err := b.call(ctx, protocol.MethodChannelsMessageTools, params, &wire); err != nil {
		return MessageToolPage{}, err
	}
	out := MessageToolPage{
		Tools:   make([]Tool, 0, len(wire.Tools)),
		Total:   max(0, wire.Total),
		Start:   max(0, wire.Start),
		HasMore: wire.Older,
	}
	for _, item := range wire.Tools {
		var wt wireTool
		if err := json.Unmarshal(item, &wt); err != nil {
			continue
		}
		if tool, ok := sanitizeTool(wt); ok {
			out.Tools = append(out.Tools, tool)
		}
	}
	if out.Total < out.Start+len(out.Tools) {
		out.Total = out.Start + len(out.Tools)
	}
	return out, nil
}

func (b *IPCBackend) messagePart(ctx context.Context, topic, part string) (textPart, error) {
	var out textPart
	err := b.call(ctx, protocol.MethodChannelsMessagesPage, map[string]any{"topic_id": topic, "mobile": true, "part": part}, &out)
	return out, err
}

// SendMessage maps channels.send exactly once; callers must not retry writes.
func (b *IPCBackend) SendMessage(ctx context.Context, channelID, topicID, text string, images []Image, replyTo int64) error {
	params := map[string]any{
		"channel_id": channelID,
		"topic_id":   topicID,
		"text":       text,
	}
	if len(images) > 0 {
		wireImages := make([]map[string]string, 0, len(images))
		for _, img := range images {
			wireImages = append(wireImages, map[string]string{
				"mimeType": img.MimeType,
				"data":     img.Data,
			})
		}
		params["images"] = wireImages
	}
	if replyTo > 0 {
		params["reply_to"] = replyTo
	}
	if err := b.call(ctx, protocol.MethodChannelsSend, params, nil); err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	return nil
}

// FilePreview maps channels.file.preview: a bounded, root-confined file read.
func (b *IPCBackend) FilePreview(ctx context.Context, req FilePreviewRequest) (FilePreview, error) {
	params := map[string]any{
		"channel_id": req.ChannelID,
		"message_id": req.MessageID,
		"path":       req.Path,
	}
	if req.TopicID != "" {
		params["topic_id"] = req.TopicID
	}
	if req.Line > 0 {
		params["line"] = req.Line
	}
	if req.EndLine > 0 {
		params["end_line"] = req.EndLine
	}
	if req.Offset > 0 {
		params["offset"] = req.Offset
	}
	var out FilePreview
	if err := b.call(ctx, protocol.MethodChannelsFilePreview, params, &out); err != nil {
		return FilePreview{}, err
	}
	return out, nil
}
