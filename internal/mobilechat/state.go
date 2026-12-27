package mobilechat

import (
	"errors"
	"slices"
	"sort"
	"strings"
)

// State errors returned by Chat operations.
var (
	ErrNoOlder       = errors.New("mobilechat: no older messages")
	ErrOlderInFlight = errors.New("mobilechat: older page already loading")
	ErrSendInFlight  = errors.New("mobilechat: a message is already being sent")
)

// ChatKey identifies one conversation in one group.
type ChatKey struct {
	GroupID string
	TopicID string
}

// Chat holds all client-side state of one topic. It is owned by the UI
// thread (through Manager); network goroutines never touch it directly.
type Chat struct {
	GroupID string
	TopicID string

	Messages     []Message // ascending by ID, unique IDs
	HasMore      bool      // older messages may exist before Messages[0]
	Loaded       bool      // at least one latest fetch succeeded
	LoadingOlder bool
	OlderErr     error

	Sending bool
	Draft   string
	SendErr error

	// pagedBack records that at least one older page was applied. After
	// that, a latest-window response's has_more describes a boundary we
	// already crossed, so it no longer overwrites HasMore.
	pagedBack bool
}

// MessagesCopy returns a shallow copy of the message slice for rendering.
func (c *Chat) MessagesCopy() []Message {
	return append([]Message(nil), c.Messages...)
}

// ApplyLatest merges the latest window into the conversation. Messages
// missing from the window (older ones already loaded) are kept; messages
// present in the window replace earlier versions by ID, so streaming status
// and text updates are reflected.
func (c *Chat) ApplyLatest(resp MessagesResponse) {
	var oldEarliest int64
	if len(c.Messages) > 0 {
		oldEarliest = c.Messages[0].ID
	}
	c.merge(resp.Messages)
	c.Loaded = true
	if c.pagedBack {
		return
	}
	if oldEarliest == 0 {
		c.HasMore = resp.HasMore
		return
	}
	// The latest window's has_more describes what lies before the window's
	// earliest message. When that window starts after messages already held
	// locally (for example after a catch-up filled the whole thread), a
	// has_more=true only refers to those local messages and must not resurrect
	// the older-paging boundary. has_more=false still proves there is nothing
	// older than the oldest known message.
	if len(resp.Messages) == 0 {
		return
	}
	windowEarliest := minMessageID(resp.Messages)
	if windowEarliest > 0 && windowEarliest <= oldEarliest {
		c.HasMore = resp.HasMore
	} else if !resp.HasMore {
		c.HasMore = false
	}
}

// ApplyLatestWithCatchUp merges a latest window together with older pages
// fetched to bridge the gap back to the newest message already loaded.
// olderPages is ordered newest first: each page was fetched with
// before=<lowest ID of the previous page>, and the last page reached at or
// below the previously known newest ID (or the start of the thread).
//
// Overlapping IDs are deduplicated and the latest window wins so streaming
// status updates are reflected. HasMore is only moved by the catch-up when
// no older page was ever applied (pagedBack) and the oldest catch-up page
// reached at or below the earliest message already loaded; otherwise the
// existing bottom boundary is preserved.
func (c *Chat) ApplyLatestWithCatchUp(latest MessagesResponse, olderPages []MessagesResponse) {
	if len(olderPages) == 0 {
		c.ApplyLatest(latest)
		return
	}
	var oldEarliest int64
	if len(c.Messages) > 0 {
		oldEarliest = c.Messages[0].ID
	}
	// Merge from oldest to newest, then the latest window last so its newer
	// state wins on any overlapping ID.
	for i := len(olderPages) - 1; i >= 0; i-- {
		c.merge(olderPages[i].Messages)
	}
	c.merge(latest.Messages)
	c.Loaded = true
	if c.pagedBack {
		// Older paging owns the bottom boundary and in-flight flags.
		return
	}
	oldest := olderPages[len(olderPages)-1]
	oldestID := minMessageID(oldest.Messages)
	if oldestID > 0 && (oldEarliest == 0 || oldestID <= oldEarliest) {
		c.HasMore = oldest.HasMore
	}
}

// MaxID returns the newest message ID held, or 0 when there are none.
func (c *Chat) MaxID() int64 {
	if len(c.Messages) == 0 {
		return 0
	}
	return c.Messages[len(c.Messages)-1].ID
}

func minMessageID(list []Message) int64 {
	var minID int64
	for _, m := range list {
		if m.ID <= 0 {
			continue
		}
		if minID == 0 || m.ID < minID {
			minID = m.ID
		}
	}
	return minID
}

// ApplyOlder merges a page fetched with before=<oldest ID>.
func (c *Chat) ApplyOlder(resp MessagesResponse) {
	c.merge(resp.Messages)
	c.pagedBack = true
	c.HasMore = resp.HasMore
	c.LoadingOlder = false
	c.OlderErr = nil
}

func (c *Chat) merge(incoming []Message) {
	byID := make(map[int64]Message, len(c.Messages)+len(incoming))
	for _, m := range c.Messages {
		byID[m.ID] = m
	}
	for _, m := range incoming {
		if m.ID <= 0 {
			continue
		}
		byID[m.ID] = m
	}
	merged := make([]Message, 0, len(byID))
	for _, m := range byID {
		merged = append(merged, m)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].ID < merged[j].ID })
	c.Messages = merged
}

// BeginOlder marks an older-page request as in flight and returns the
// cursor (oldest loaded ID).
func (c *Chat) BeginOlder() (int64, error) {
	if c.LoadingOlder {
		return 0, ErrOlderInFlight
	}
	if !c.HasMore || len(c.Messages) == 0 {
		return 0, ErrNoOlder
	}
	c.LoadingOlder = true
	c.OlderErr = nil
	return c.Messages[0].ID, nil
}

// FailOlder clears the in-flight flag and records the error.
func (c *Chat) FailOlder(err error) {
	c.LoadingOlder = false
	c.OlderErr = err
}

// BeginSend validates and claims the single send slot of this conversation.
// It returns the trimmed text to POST. The draft is deliberately left
// untouched so a failed or ambiguous write never loses the user's text.
func (c *Chat) BeginSend(text string) (string, error) {
	if c.Sending {
		return "", ErrSendInFlight
	}
	clean, err := ValidateMessageText(text)
	if err != nil {
		return "", err
	}
	c.Sending = true
	c.SendErr = nil
	return clean, nil
}

// FinishSend completes an in-flight send. On success the draft is cleared
// only if it still holds exactly the text that was sent; edits made while
// the write was in flight are kept. The return value reports whether the
// draft was cleared.
func (c *Chat) FinishSend(sent string, err error) bool {
	c.Sending = false
	if err != nil {
		c.SendErr = err
		return false
	}
	c.SendErr = nil
	if strings.TrimSpace(c.Draft) == sent {
		c.Draft = ""
		return true
	}
	return false
}

// SetDraft stores the current input text for this conversation.
func (c *Chat) SetDraft(text string) { c.Draft = text }

// ClearSendError drops a previous send error.
func (c *Chat) ClearSendError() { c.SendErr = nil }

// EqualMessages reports whether two message slices are identical, including
// tool-call summaries and timing metadata.
func EqualMessages(a, b []Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		ma, mb := a[i], b[i]
		if ma.ID != mb.ID || ma.Sender != mb.Sender || ma.SenderHandle != mb.SenderHandle ||
			ma.Kind != mb.Kind || ma.Text != mb.Text || ma.Status != mb.Status ||
			ma.CreatedAt != mb.CreatedAt || ma.DurationMs != mb.DurationMs ||
			!slices.Equal(ma.Tools, mb.Tools) {
			return false
		}
	}
	return true
}

// Manager is the in-memory client model: groups, topics and per-topic
// conversations. It is not safe for concurrent use; only the UI thread
// mutates it, while network results are applied through posted callbacks.
type Manager struct {
	groups   []Group
	dms      []DM
	contacts []Contact
	topics   map[string][]Topic
	chats    map[ChatKey]*Chat
}

// NewManager returns an empty model.
func NewManager() *Manager {
	return &Manager{
		topics: make(map[string][]Topic),
		chats:  make(map[ChatKey]*Chat),
	}
}

// SetGroups replaces the group list.
func (m *Manager) SetGroups(groups []Group) {
	out := make([]Group, 0, len(groups))
	for _, g := range groups {
		g.Members = append([]Member(nil), g.Members...)
		out = append(out, g)
	}
	m.groups = out
}

// Groups returns a copy of the group list.
func (m *Manager) Groups() []Group {
	out := make([]Group, 0, len(m.groups))
	for _, g := range m.groups {
		g.Members = append([]Member(nil), g.Members...)
		out = append(out, g)
	}
	return out
}

// SetDMs replaces the direct conversation list.
func (m *Manager) SetDMs(dms []DM) {
	m.dms = append([]DM(nil), dms...)
}

// DMs returns a copy of the direct conversations.
func (m *Manager) DMs() []DM { return append([]DM(nil), m.dms...) }

// DM finds a direct conversation by channel ID.
func (m *Manager) DM(id string) (DM, bool) {
	for _, dm := range m.dms {
		if dm.ID == id {
			return dm, true
		}
	}
	return DM{}, false
}

// AddDM inserts or replaces a direct conversation.
func (m *Manager) AddDM(dm DM) {
	for i, existing := range m.dms {
		if existing.ID == dm.ID {
			m.dms[i] = dm
			return
		}
	}
	m.dms = append([]DM{dm}, m.dms...)
}

// SetContacts replaces the address book.
func (m *Manager) SetContacts(contacts []Contact) {
	m.contacts = append([]Contact(nil), contacts...)
}

// Contacts returns a copy of the address book.
func (m *Manager) Contacts() []Contact { return append([]Contact(nil), m.contacts...) }

// Group finds a group by ID.
func (m *Manager) Group(id string) (Group, bool) {
	for _, g := range m.groups {
		if g.ID == id {
			return g, true
		}
	}
	return Group{}, false
}

// Members returns the members of a group.
func (m *Manager) Members(groupID string) []Member {
	if g, ok := m.Group(groupID); ok {
		return append([]Member(nil), g.Members...)
	}
	return nil
}

// SetTopics replaces the topic list of a group.
func (m *Manager) SetTopics(groupID string, topics []Topic) {
	m.topics[groupID] = append([]Topic(nil), topics...)
}

// AddTopic inserts a newly created topic at the front of its group's list,
// replacing an existing entry with the same ID.
func (m *Manager) AddTopic(groupID string, topic Topic) {
	list := m.topics[groupID]
	for i, t := range list {
		if t.ID == topic.ID {
			list[i] = topic
			m.topics[groupID] = list
			return
		}
	}
	m.topics[groupID] = append([]Topic{topic}, list...)
}

// Topics returns a copy of a group's topics.
func (m *Manager) Topics(groupID string) []Topic {
	return append([]Topic(nil), m.topics[groupID]...)
}

// Topic finds a topic inside a group.
func (m *Manager) Topic(groupID, topicID string) (Topic, bool) {
	for _, t := range m.topics[groupID] {
		if t.ID == topicID {
			return t, true
		}
	}
	return Topic{}, false
}

// Chat returns the conversation for a topic, creating it on first use.
func (m *Manager) Chat(groupID, topicID string) *Chat {
	key := ChatKey{GroupID: groupID, TopicID: topicID}
	if c, ok := m.chats[key]; ok {
		return c
	}
	c := &Chat{GroupID: groupID, TopicID: topicID}
	m.chats[key] = c
	return c
}
