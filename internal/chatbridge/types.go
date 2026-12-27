package chatbridge

// Group is the public /v1/groups item shape (covers both group chats and 1v1 DMs).
type Group struct {
	Avatar  string   `json:"avatar,omitempty"`
	ID      string   `json:"id"`
	Kind    string   `json:"kind,omitempty"`
	Pinned  bool     `json:"pinned,omitempty"`
	Name    string   `json:"name"`
	Members []Member `json:"members"`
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
}

// Topic is the public topic shape.
type Topic struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	IsMain      bool   `json:"is_main,omitempty"`
	ParentMsgID int64  `json:"parent_msg_id,omitempty"`
	DoneMeans   string `json:"done_means,omitempty"`
	VerifyState string `json:"verify_state,omitempty"`
}

// Message is the public message shape. Only whitelisted fields are exposed.
type Message struct {
	SenderID     string   `json:"sender_id,omitempty"`
	ID           int64    `json:"id"`
	Sender       string   `json:"sender"`
	SenderRemote string   `json:"sender_remote,omitempty"`
	Kind         string   `json:"kind"`
	Text         string   `json:"text"`
	Status       string   `json:"status"`
	CreatedAt    int64    `json:"created_at,omitempty"`
	ToolNames    []string `json:"tool_names,omitempty"`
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
	GroupID string `json:"group_id"`
	TopicID string `json:"topic_id"`
	Text    string `json:"text"`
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
	Avatar  string
	ID      string
	Kind    string
	Pinned  bool
	Name    string
	Members []MemberInfo
	Topics  []TopicInfo
}

// MemberInfo is the sanitized view of one channel member.
type MemberInfo struct {
	ProfileID string
	Avatar    string
	ID        string
	Handle    string
	Name      string
	Remote    string
	AgentKind string
	Model     string
}

// TopicInfo is the sanitized view of one topic.
type TopicInfo struct {
	ID          string
	Title       string
	IsMain      bool
	ParentMsgID int64
	DoneMeans   string
	VerifyState string
}

// MessageInfo is the sanitized view of one message.
type MessageInfo struct {
	SenderID     string
	ID           int64
	Sender       string
	SenderRemote string
	Kind         string
	Text         string
	Status       string
	CreatedAt    int64
	ToolNames    []string
}

// MessagePage is one ascending page of sanitized messages.
type MessagePage struct {
	Split    bool   `json:"split,omitempty"`
	NextPart string `json:"next_part,omitempty"`
	Messages []MessageInfo
	HasMore  bool
}
