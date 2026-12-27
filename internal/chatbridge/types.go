package chatbridge

// Group is the public /v1/groups item shape.
type Group struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []Member `json:"members"`
}

// Member is the public group member shape.
type Member struct {
	Handle string `json:"handle"`
	Name   string `json:"name"`
}

// Topic is the public topic shape.
type Topic struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// DM is the public direct-message conversation shape. Only the peer and the
// default topic are exposed; no profile settings or workspace paths leak.
type DM struct {
	ID      string `json:"id"`
	Peer    Member `json:"peer"`
	TopicID string `json:"topic_id"`
	Title   string `json:"title"`
}

// Contact is one person shown in the phone address book.
type Contact struct {
	Handle string `json:"handle"`
	Name   string `json:"name"`
}

// Message is the public message shape. Only whitelisted fields are exposed.
type Message struct {
	ID     int64  `json:"id"`
	Sender string `json:"sender"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Status string `json:"status"`
}

type groupsResponse struct {
	Groups []Group `json:"groups"`
}

type topicsResponse struct {
	Topics []Topic `json:"topics"`
}

type dmsResponse struct {
	DMs []DM `json:"dms"`
}

type contactsResponse struct {
	Contacts []Contact `json:"contacts"`
}

type openDMRequest struct {
	Handle string `json:"handle"`
}

type messagesResponse struct {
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
	ID      string
	Kind    string
	Name    string
	Members []MemberInfo
	Topics  []TopicInfo
}

// MemberInfo is the sanitized view of one channel member.
type MemberInfo struct {
	Handle string
	Name   string
}

// TopicInfo is the sanitized view of one topic.
type TopicInfo struct {
	ID    string
	Title string
}

// MessageInfo is the sanitized view of one message.
type MessageInfo struct {
	ID     int64
	Sender string
	Kind   string
	Text   string
	Status string
}

// MessagePage is one ascending page of sanitized messages.
type MessagePage struct {
	Messages []MessageInfo
	HasMore  bool
}
