package chatbridge

// Group is the public /v1/groups item shape (covers both group chats and 1v1 DMs).
type Group struct {
	Avatar      string   `json:"avatar,omitempty"`
	ID          string   `json:"id"`
	Kind        string   `json:"kind,omitempty"`
	Pinned      bool     `json:"pinned,omitempty"`
	HiddenInAll bool     `json:"hidden_in_all,omitempty"`
	Name        string   `json:"name"`
	CreatedAt   int64    `json:"created_at,omitempty"`
	UpdatedAt   int64    `json:"updated_at,omitempty"`
	Members     []Member `json:"members"`
}

// Member is the public group member shape.
type Member struct {
	ProfileID string `json:"profile_id,omitempty"`
	Avatar    string `json:"avatar,omitempty"`
	ID        string `json:"id,omitempty"`
	Handle    string `json:"handle"`
	Name      string `json:"name"`
	Remote    string `json:"remote,omitempty"`
	AgentKind string `json:"agent_kind,omitempty"`
	Model     string `json:"model,omitempty"`
	Enabled   bool   `json:"enabled"`
}

// Topic is the public topic shape.
type Topic struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Kind        string `json:"kind,omitempty"`
	Status      string `json:"status,omitempty"`
	IsMain      bool   `json:"is_main,omitempty"`
	ParentMsgID int64  `json:"parent_msg_id,omitempty"`
	DoneMeans   string `json:"done_means,omitempty"`
	VerifyState string `json:"verify_state,omitempty"`
	CreatedAt   int64  `json:"created_at,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
}

// Tool is the phone-facing summary of one tool call in a member turn. The
// desktop timeline shows the same bounded command and output.
type Tool struct {
	Name        string `json:"name"`
	Kind        string `json:"kind,omitempty"`
	Status      string `json:"status,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Command     string `json:"command,omitempty"`
	Output      string `json:"output,omitempty"`
	PhaseIdx    int    `json:"phase_idx,omitempty"`
	Phase       string `json:"phase,omitempty"`
	StartedMs   int64  `json:"started_ms,omitempty"`
	EndedMs     int64  `json:"ended_ms,omitempty"`
	SavedTokens int64  `json:"saved_tokens,omitempty"`
}

// Image is one bounded, browser-friendly attachment on a message or send.
type Image struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

// ContextUsage is the numeric token-window snapshot of one reply turn.
type ContextUsage struct {
	Used          uint64 `json:"used"`
	Size          uint64 `json:"size"`
	Managed       bool   `json:"managed,omitempty"`
	ProxyInput    uint64 `json:"proxy_input,omitempty"`
	ProxyOutput   uint64 `json:"proxy_output,omitempty"`
	Compact       string `json:"compact,omitempty"`
	AfterUsed     uint64 `json:"after_used,omitempty"`
	AfterSize     uint64 `json:"after_size,omitempty"`
	BuiltinHealth string `json:"builtin_health,omitempty"`
	BuiltinReason string `json:"builtin_reason,omitempty"`
	ProxyUsage    string `json:"proxy_usage,omitempty"`
	FoldedItems   int    `json:"folded_items,omitempty"`
	SavedTokens   int    `json:"saved_tokens,omitempty"`
	StorageBytes  int64  `json:"storage_bytes,omitempty"`
}

// Message is the public message shape. Only whitelisted fields are exposed.
type Message struct {
	SenderID          string        `json:"sender_id,omitempty"`
	ID                int64         `json:"id"`
	Sender            string        `json:"sender"`
	SenderRemote      string        `json:"sender_remote,omitempty"`
	Kind              string        `json:"kind"`
	Text              string        `json:"text"`
	ProgressText      string        `json:"progress_text,omitempty"`
	Status            string        `json:"status"`
	Editable          bool          `json:"editable,omitempty"`
	Retryable         bool          `json:"retryable,omitempty"`
	Deletable         bool          `json:"deletable,omitempty"`
	CreatedAt         int64         `json:"created_at,omitempty"`
	ToolNames         []string      `json:"tool_names,omitempty"`
	Tools             []Tool        `json:"tools,omitempty"`
	ToolCount         int           `json:"tool_count,omitempty"`
	InputReceipts     []Tool        `json:"input_receipts,omitempty"`
	InputReceiptCount int           `json:"input_receipt_count,omitempty"`
	ToolIssueCount    int           `json:"tool_issue_count,omitempty"`
	Images            []Image       `json:"images,omitempty"`
	Mentions          []string      `json:"mentions,omitempty"`
	TriggerID         int64         `json:"trigger_id,omitempty"`
	DurationMs        int64         `json:"duration_ms,omitempty"`
	WorkAction        string        `json:"work_action,omitempty"`
	DispatchMode      string        `json:"dispatch_mode,omitempty"`
	Hop               int           `json:"hop,omitempty"`
	Context           *ContextUsage `json:"context,omitempty"`
}

type groupsResponse struct {
	Groups []Group `json:"groups"`
}

type topicsResponse struct {
	Topics []Topic `json:"topics"`
}

type messagesResponse struct {
	Split    bool      `json:"split,omitempty"`
	NextPart string    `json:"next_part,omitempty"`
	Messages []Message `json:"messages"`
	HasMore  bool      `json:"has_more"`
}

type createTopicRequest struct {
	GroupID string `json:"group_id"`
	Title   string `json:"title"`
}

type sendMessageRequest struct {
	GroupID string  `json:"group_id"`
	TopicID string  `json:"topic_id"`
	Text    string  `json:"text"`
	Images  []Image `json:"images,omitempty"`
	ReplyTo int64   `json:"reply_to,omitempty"`
}

type hideChannelRequest struct {
	GroupID string `json:"group_id"`
	Hidden  *bool  `json:"hidden"`
}

type topicStatusRequest struct {
	GroupID string `json:"group_id"`
	TopicID string `json:"topic_id"`
	Status  string `json:"status"`
}

type okResponse struct {
	OK bool `json:"ok"`
}

type pairResponse struct {
	Token string `json:"token"`
}

type errorResponse struct {
	Error string `json:"error"`
}

// ChannelInfo is the sanitized view of one desktop channel.
type ChannelInfo struct {
	Avatar      string
	ID          string
	Kind        string
	Pinned      bool
	HiddenInAll bool
	Name        string
	CreatedAt   int64
	UpdatedAt   int64
	Members     []MemberInfo
	Topics      []TopicInfo
}

// MemberInfo is the sanitized view of one channel member.
type MemberInfo struct {
	ProfileID string `json:"profile_id,omitempty"`
	Avatar    string `json:"avatar,omitempty"`
	ID        string `json:"id,omitempty"`
	Handle    string `json:"handle"`
	Name      string `json:"name"`
	Remote    string `json:"remote,omitempty"`
	AgentKind string `json:"agent_kind,omitempty"`
	Model     string `json:"model,omitempty"`
	Enabled   bool   `json:"enabled"`
}

// TopicInfo is the sanitized view of one topic.
type TopicInfo struct {
	ID          string
	Title       string
	Kind        string
	Status      string
	IsMain      bool
	ParentMsgID int64
	DoneMeans   string
	VerifyState string
	CreatedAt   int64
	UpdatedAt   int64
}

// MessageInfo is the sanitized view of one message.
type MessageInfo struct {
	SenderID          string
	ID                int64
	Sender            string
	SenderRemote      string
	Kind              string
	Text              string
	ProgressText      string
	Status            string
	Editable          bool
	Retryable         bool
	Deletable         bool
	CreatedAt         int64
	ToolNames         []string
	Tools             []Tool
	ToolCount         int
	InputReceipts     []Tool
	InputReceiptCount int
	ToolIssueCount    int
	Images            []Image
	Mentions          []string
	TriggerID         int64
	DurationMs        int64
	WorkAction        string
	DispatchMode      string
	Hop               int
	Context           *ContextUsage
}

// MessagePage is one ascending page of sanitized messages.
type MessagePage struct {
	Split    bool   `json:"split,omitempty"`
	NextPart string `json:"next_part,omitempty"`
	Messages []MessageInfo
	HasMore  bool
}

// MessageToolPage is one ascending page of older sanitized tools.
type MessageToolPage struct {
	Tools   []Tool
	Total   int
	Start   int
	HasMore bool
}

type toolPageResponse struct {
	Tools   []Tool `json:"tools"`
	Total   int    `json:"total"`
	Start   int    `json:"start"`
	HasMore bool   `json:"has_more"`
}

// FilePreviewRequest describes one bounded preview lookup for a message file.
type FilePreviewRequest struct {
	ChannelID string `json:"channel_id"`
	TopicID   string `json:"topic_id,omitempty"`
	MessageID int64  `json:"message_id"`
	Path      string `json:"path"`
	Line      int    `json:"line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	Offset    int    `json:"offset,omitempty"`
}

// FilePreview is the bounded preview payload returned over HTTP.
type FilePreview struct {
	Path          string `json:"path"`
	Name          string `json:"name"`
	Remote        string `json:"remote,omitempty"`
	Source        string `json:"source,omitempty"`
	Digest        string `json:"digest,omitempty"`
	Kind          string `json:"kind"`
	MimeType      string `json:"mime_type,omitempty"`
	Bytes         int64  `json:"bytes"`
	ModTime       int64  `json:"mod_time"`
	Text          string `json:"text,omitempty"`
	StartLine     int    `json:"start_line,omitempty"`
	EndLine       int    `json:"end_line,omitempty"`
	TotalLines    int    `json:"total_lines,omitempty"`
	TargetLine    int    `json:"target_line,omitempty"`
	TargetEndLine int    `json:"target_end_line,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
	HasMore       bool   `json:"has_more,omitempty"`
	NextOffset    int    `json:"next_offset,omitempty"`
	Data          string `json:"data,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
}
