// Package mobilechat contains the Android chat client's transport, DTOs and
// state model. It speaks the fixed /v1 JSON contract of the local chat bridge
// and deliberately knows nothing about the desktop daemon or its IPC.
package mobilechat

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Message kinds defined by the /v1 contract.
const (
	KindUser   = "user"
	KindMember = "member"
	KindSystem = "system"
)

// Message statuses defined by the /v1 contract.
const (
	StatusRunning  = "running"
	StatusDone     = "done"
	StatusFailed   = "failed"
	StatusCanceled = "canceled"
)

// Limits enforced before any request is sent. They keep accidental huge
// payloads off the Tailscale link and the bridge.
const (
	MaxIDBytes          = 200
	MaxTopicTitleRunes  = 200
	MaxMessageRunes     = 16000
	MaxResponseBytes    = 1 << 20 // 1 MiB
	MaxErrorBodyBytes   = 4 << 10 // 4 KiB
	MaxDisplayErrorRune = 200
)

// Validation errors exposed to the UI so it can localize them.
var (
	ErrEmptyGroupID      = errors.New("mobilechat: group id is empty")
	ErrEmptyTopicID      = errors.New("mobilechat: topic id is empty")
	ErrInvalidID         = errors.New("mobilechat: id contains control characters or is too long")
	ErrEmptyTopicTitle   = errors.New("mobilechat: topic title is empty")
	ErrTopicTitleTooLong = errors.New("mobilechat: topic title is too long")
	ErrEmptyMessage      = errors.New("mobilechat: message text is empty")
	ErrMessageTooLong    = errors.New("mobilechat: message text is too long")
	ErrEmptyHandle       = errors.New("mobilechat: contact handle is empty")
	ErrHandleTooLong     = errors.New("mobilechat: contact handle is too long")
	ErrInvalidHandle     = errors.New("mobilechat: contact handle contains invalid characters")
)

// Member is one member of a group.
type Member struct {
	Handle string `json:"handle"`
	Name   string `json:"name"`
}

// Group is one group and its members.
type Group struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []Member `json:"members"`
}

// DM is one direct conversation with a single contact.
type DM struct {
	ID      string `json:"id"`
	Peer    Member `json:"peer"`
	TopicID string `json:"topic_id"`
	Title   string `json:"title"`
}

// Contact is one person in the address book.
type Contact struct {
	Handle string `json:"handle"`
	Name   string `json:"name"`
}

// DMsResponse is the body of GET /v1/dms.
type DMsResponse struct {
	DMs []DM `json:"dms"`
}

// ContactsResponse is the body of GET /v1/contacts.
type ContactsResponse struct {
	Contacts []Contact `json:"contacts"`
}

// OpenDMRequest is the body of POST /v1/dms.
type OpenDMRequest struct {
	Handle string `json:"handle"`
}

// Verify is the sanitized machine-verify conclusion of a topic.
type Verify struct {
	State   string `json:"state,omitempty"`
	Command string `json:"command,omitempty"`
	At      string `json:"at,omitempty"`
}

// Topic is one topic inside a group.
type Topic struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Status      string `json:"status,omitempty"`
	IsMain      bool   `json:"is_main,omitempty"`
	ParentMsgID int64  `json:"parent_msg_id,omitempty"`
	DoneMeans   string `json:"done_means,omitempty"`
	Verify      Verify `json:"verify"`
}

// Tool is one whitelisted tool-call summary attached to a message.
type Tool struct {
	Name       string `json:"name"`
	Kind       string `json:"kind,omitempty"`
	Status     string `json:"status,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

// Message is one chat message.
type Message struct {
	ID           int64  `json:"id"`
	Sender       string `json:"sender"`
	SenderHandle string `json:"sender_handle,omitempty"`
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	Status       string `json:"status"`
	CreatedAt    string `json:"created_at,omitempty"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
	Tools        []Tool `json:"tools,omitempty"`
}

// GroupsResponse is the body of GET /v1/groups.
type GroupsResponse struct {
	Groups []Group `json:"groups"`
}

// TopicsResponse is the body of GET /v1/topics.
type TopicsResponse struct {
	Topics []Topic `json:"topics"`
}

// CreateTopicRequest is the body of POST /v1/topics.
type CreateTopicRequest struct {
	GroupID string `json:"group_id"`
	Title   string `json:"title"`
}

// MessagesResponse is the body of GET /v1/messages.
type MessagesResponse struct {
	Messages []Message `json:"messages"`
	HasMore  bool      `json:"has_more"`
}

// SendMessageRequest is the body of POST /v1/messages.
type SendMessageRequest struct {
	GroupID string `json:"group_id"`
	TopicID string `json:"topic_id"`
	Text    string `json:"text"`
}

// OKResponse is the success body of POST /v1/messages.
type OKResponse struct {
	OK bool `json:"ok"`
}

// ErrorResponse is the body of any non-2xx response.
type ErrorResponse struct {
	Error string `json:"error"`
}

// NormalizeContactHandle mirrors the bridge normalization: trim, strip a
// leading @, and join whitespace-separated fields with "-".
func NormalizeContactHandle(raw string) string {
	s := strings.TrimSpace(raw)
	for strings.HasPrefix(s, "@") {
		s = strings.TrimPrefix(s, "@")
	}
	s = strings.TrimSpace(s)
	return strings.Join(strings.Fields(s), "-")
}

// ValidateContactHandle normalizes and validates a contact handle before a
// POST /v1/dms request.
func ValidateContactHandle(raw string) (string, error) {
	handle := NormalizeContactHandle(raw)
	if handle == "" {
		return "", ErrEmptyHandle
	}
	if len(handle) > MaxIDBytes {
		return "", ErrHandleTooLong
	}
	for _, r := range handle {
		if r < 0x20 || r == 0x7f {
			return "", ErrInvalidHandle
		}
	}
	return handle, nil
}

// ValidateID checks an opaque group or topic identifier.
func ValidateID(name, id string) error {
	if id == "" {
		if name == "group" {
			return ErrEmptyGroupID
		}
		return ErrEmptyTopicID
	}
	if len(id) > MaxIDBytes {
		return fmt.Errorf("%w: %s id too long", ErrInvalidID, name)
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: %s id has control characters", ErrInvalidID, name)
		}
	}
	return nil
}

// ValidateGroupID checks a group identifier.
func ValidateGroupID(id string) error { return ValidateID("group", id) }

// ValidateTopicID checks a topic identifier.
func ValidateTopicID(id string) error { return ValidateID("topic", id) }

// ValidateTopicTitle trims and validates a topic title.
func ValidateTopicTitle(title string) (string, error) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return "", ErrEmptyTopicTitle
	}
	if utf8.RuneCountInString(trimmed) > MaxTopicTitleRunes {
		return "", ErrTopicTitleTooLong
	}
	if strings.ContainsAny(trimmed, "\x00") {
		return "", errors.New("mobilechat: topic title contains invalid characters")
	}
	return trimmed, nil
}

// ValidateMessageText trims and validates a chat message.
func ValidateMessageText(text string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", ErrEmptyMessage
	}
	if utf8.RuneCountInString(trimmed) > MaxMessageRunes {
		return "", ErrMessageTooLong
	}
	if strings.ContainsAny(trimmed, "\x00") {
		return "", errors.New("mobilechat: message contains invalid characters")
	}
	return trimmed, nil
}

// ValidKind reports whether kind is one of the contract values.
func ValidKind(kind string) bool {
	switch kind {
	case KindUser, KindMember, KindSystem:
		return true
	default:
		return false
	}
}

// ValidStatus reports whether status is one of the contract values.
func ValidStatus(status string) bool {
	switch status {
	case StatusRunning, StatusDone, StatusFailed, StatusCanceled:
		return true
	default:
		return false
	}
}
