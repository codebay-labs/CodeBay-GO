package channels

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// MemberState reports live runtime status for one channel member in a topic.
type MemberState string

const (
	MemberIdle       MemberState = "idle"
	MemberRunning    MemberState = "running"
	MemberNeedsInput MemberState = "needs_input"
	MemberError      MemberState = "error"
)

// Label names a runtime state for the roster, so a member can tell whether the
// one it wants to hand work to is mid-turn, waiting on the owner, or free.
func (s MemberState) Label() string {
	switch s {
	case MemberRunning:
		return "执行中"
	case MemberNeedsInput:
		return "等待用户批准"
	case MemberError:
		return "上次出错"
	}
	return "空闲"
}

// MemberRuntime is the live snapshot of one member inside one topic.
type MemberRuntime struct {
	State       MemberState
	ActiveMsgID int64
	Queued      int
	LastError   string
	Queue       []QueuedMemberMessage
}

// QueuedMemberMessage is one follow-up waiting behind a busy member.
type QueuedMemberMessage struct {
	ID     string
	Text   string
	Images int
}

// TurnRequest is handed to Driver to execute one member's turn over ACP inside
// one isolated topic.
type TurnRequest struct {
	Channel         Channel
	Topic           Topic
	Member          Member
	SessionKey      string
	ResumeSessionID string
	MessageID       int64
	Prompt          string
	ResetSession    bool
	Images          []acp.Image
}

// Driver connects Hub to local and remote ACP daemons.
type Driver interface {
	SendTurn(ctx context.Context, req TurnRequest) error
	CancelMember(channelID, topicID, memberID string)
	CloseMember(channelID, topicID, memberID string)
}

type queuedTrigger struct {
	id  string
	hop int
	msg *Message
}

type memberLive struct {
	state            MemberState
	activeMsgID      int64
	activeHop        int
	streamText       strings.Builder
	tools            []ToolSummary
	lastError        string
	queue            []queuedTrigger
	injectedRoster   int
	injectedMember   int
	hasActiveSession bool
	interrupting     bool
	skippedMsgIDs    map[int64]bool
}

// Hub coordinates channel persistence, per-topic member state machines,
// @mention relay routing, and optional external ChannelAdapters.
type Hub struct {
	store    *Store
	driver   Driver
	onChange func(channelID, topicID string)
	// skillNotes fills the roster's skill descriptions; guarded by mu.
	skillNotes func(Channel) Channel

	mu         sync.Mutex
	live       map[string]*memberLive // SessionKey(chID, topicID, memID) -> runtime
	paused     map[string]bool        // topicID -> auto-relay paused
	autoTitles map[string]string      // topicID -> provisional title awaiting agent [[topic:...]] refinement
	adapters   []ChannelAdapter
	queueSeq   int
}

// NewHub constructs a Hub backed by store and driver. onChange is invoked
// outside internal locks whenever channel/topic state or messages update.
func NewHub(store *Store, driver Driver, onChange func(channelID, topicID string)) *Hub {
	return &Hub{
		store:      store,
		driver:     driver,
		onChange:   onChange,
		live:       map[string]*memberLive{},
		paused:     map[string]bool{},
		autoTitles: map[string]string{},
	}
}

// MarkTopicAutoTitle marks topicID so the first responding ACP member is asked
// to emit a hidden [[topic:kind|title]] tag that refines provisionalTitle.
func (h *Hub) MarkTopicAutoTitle(topicID, provisionalTitle string) {
	if topicID == "" {
		return
	}
	h.mu.Lock()
	h.autoTitles[topicID] = provisionalTitle
	h.mu.Unlock()
}

// Store returns the underlying SQLite store.
func (h *Hub) Store() *Store { return h.store }

// SetSkillNotes supplies the roster's skill descriptions. The Hub owns routing,
// not machine facts, so the app hands them in rather than the Hub scanning.
func (h *Hub) SetSkillNotes(fn func(Channel) Channel) {
	h.mu.Lock()
	h.skillNotes = fn
	h.mu.Unlock()
}

// RegisterAdapter registers a future external IM/bot adapter and starts
// listening for inbound messages from it.
func (h *Hub) RegisterAdapter(ctx context.Context, adapter ChannelAdapter) error {
	if adapter == nil {
		return nil
	}
	h.mu.Lock()
	h.adapters = append(h.adapters, adapter)
	h.mu.Unlock()
	return adapter.Start(ctx, func(in InboundMessage) {
		_, _ = h.SendExternalMessage(ctx, in)
	})
}

// SetTopicPaused pauses or resumes autonomous member-to-member relay in topicID.
func (h *Hub) SetTopicPaused(channelID, topicID string, paused bool) {
	h.mu.Lock()
	h.paused[topicID] = paused
	h.mu.Unlock()
	h.notify(channelID, topicID)
}

// IsTopicPaused reports whether autonomous relay is currently paused for topicID.
func (h *Hub) IsTopicPaused(topicID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.paused[topicID]
}

// MemberStatus returns the live runtime snapshot for one member in one topic.
func (h *Hub) MemberStatus(channelID, topicID, memberID string) MemberRuntime {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.live[SessionKey(channelID, topicID, memberID)]
	if m == nil {
		return MemberRuntime{State: MemberIdle}
	}
	queue := make([]QueuedMemberMessage, 0, len(m.queue))
	for _, q := range m.queue {
		item := QueuedMemberMessage{ID: q.id}
		if q.msg != nil {
			item.Text = q.msg.Text
			item.Images = len(q.msg.Images)
		}
		queue = append(queue, item)
	}
	return MemberRuntime{
		State:       m.state,
		ActiveMsgID: m.activeMsgID,
		Queued:      len(m.queue),
		LastError:   m.lastError,
		Queue:       queue,
	}
}

// topicMemberStates snapshots every member's runtime state in one topic so the
// roster can say who is mid-turn instead of leaving the reader to guess from
// whether a reply happens to be in the delta.
func (h *Hub) topicMemberStates(channelID, topicID string, members []Member) map[string]MemberState {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]MemberState, len(members))
	for _, m := range members {
		if live := h.live[SessionKey(channelID, topicID, m.ID)]; live != nil {
			out[m.ID] = live.state
		}
	}
	return out
}

// RunningCount reports the total number of currently running or waiting members
// across all channels and topics (used for the Activity Rail badge).
func (h *Hub) RunningCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, m := range h.live {
		if m.state == MemberRunning || m.state == MemberNeedsInput {
			n++
		}
	}
	return n
}

// TopicRunningCount reports how many members are active in one topic.
func (h *Hub) TopicRunningCount(channelID, topicID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	prefix := "chan:" + channelID + ":" + topicID + ":"
	n := 0
	for k, m := range h.live {
		if strings.HasPrefix(k, prefix) && (m.state == MemberRunning || m.state == MemberNeedsInput) {
			n++
		}
	}
	return n
}

// ChannelRunningCount reports how many members are currently active across all
// topics in channelID.
func (h *Hub) ChannelRunningCount(channelID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	prefix := "chan:" + channelID + ":"
	n := 0
	for k, m := range h.live {
		if strings.HasPrefix(k, prefix) && (m.state == MemberRunning || m.state == MemberNeedsInput) {
			n++
		}
	}
	return n
}

// SendUserMessage records a user message in topicID, resumes auto-relay for
// the new round, and routes to @mentioned members (or the channel LeadMemberID).
func (h *Hub) SendUserMessage(ctx context.Context, channelID, topicID, text string) (Message, error) {
	return h.sendHumanMessage(ctx, channelID, topicID, SenderUser, "", "你", SourceCodeBayUI, text, nil, nil, false)
}

// SendUserMessageWithMentions records a user message with explicit structured
// member mentions (from UI @member chips) merged with any inline @mentions in text.
// images ride along as inline base64 attachments for the responding members.
func (h *Hub) SendUserMessageWithMentions(ctx context.Context, channelID, topicID, text string, explicitMemberIDs []string, images []acp.Image) (Message, error) {
	return h.sendHumanMessage(ctx, channelID, topicID, SenderUser, "", "你", SourceCodeBayUI, text, explicitMemberIDs, images, false)
}

// SendUserMessageWithOptions records a user message and routes it. When
// immediate is true, busy targets interrupt their current turn and run this
// message next; otherwise the message waits in each target's queue.
func (h *Hub) SendUserMessageWithOptions(ctx context.Context, channelID, topicID, text string, explicitMemberIDs []string, images []acp.Image, immediate bool) (Message, error) {
	return h.sendHumanMessage(ctx, channelID, topicID, SenderUser, "", "你", SourceCodeBayUI, text, explicitMemberIDs, images, immediate)
}

// SendExternalMessage handles an inbound message arriving from a ChannelAdapter.
func (h *Hub) SendExternalMessage(ctx context.Context, in InboundMessage) (Message, error) {
	source := in.Source
	if source == "" {
		source = "external"
	}
	topicID := in.TopicID
	if topicID == "" {
		tid, err := h.store.DefaultTopicID(in.ChannelID)
		if err != nil {
			return Message{}, err
		}
		topicID = tid
	}
	return h.sendHumanMessage(ctx, in.ChannelID, topicID, SenderExternal, in.SenderID, in.SenderName, source, in.Text, nil, nil, false)
}

func (h *Hub) sendHumanMessage(ctx context.Context, channelID, topicID string, senderType SenderType, senderID, senderName, source, text string, explicitMemberIDs []string, images []acp.Image, immediate bool) (Message, error) {
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return Message{}, nil
	}
	ch, err := h.store.GetChannel(channelID)
	if err != nil {
		return Message{}, err
	}
	if topicID == "" {
		tid, err := h.store.DefaultTopicID(channelID)
		if err != nil {
			return Message{}, err
		}
		topicID = tid
	}

	var targets []Member
	seen := map[string]bool{}
	for _, id := range explicitMemberIDs {
		if m, ok := ch.MemberByID(id); ok && m.Enabled && !seen[m.ID] {
			seen[m.ID] = true
			targets = append(targets, m)
		}
	}
	for _, m := range ExtractMentions(text, ch.Members, "") {
		if !seen[m.ID] {
			seen[m.ID] = true
			targets = append(targets, m)
		}
	}
	mentionHandles := make([]string, 0, len(targets))
	for _, m := range targets {
		mentionHandles = append(mentionHandles, m.Handle)
	}

	msg, err := h.store.AppendMessage(Message{
		ChannelID:  channelID,
		TopicID:    topicID,
		SenderType: senderType,
		SenderID:   senderID,
		SenderName: senderName,
		Source:     source,
		Text:       text,
		Mentions:   mentionHandles,
		Images:     images,
		Status:     MessageDone,
		Hop:        0,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		return Message{}, err
	}

	// A new user message unpauses auto-relay for this topic's new chain.
	h.mu.Lock()
	h.paused[topicID] = false
	h.mu.Unlock()

	if len(targets) == 0 && ch.LeadMemberID != "" {
		if lead, ok := ch.MemberByID(ch.LeadMemberID); ok && lead.Enabled {
			targets = []Member{lead}
		}
	}

	if len(targets) == 0 {
		_, _ = h.store.AppendMessage(Message{
			ChannelID:  channelID,
			TopicID:    topicID,
			SenderType: SenderSystem,
			SenderName: "System",
			Source:     SourceCodeBayUI,
			Text:       "消息已发送，但未 @ 任何成员且频道未设置默认主理人。请使用 @成员 触发对应 Agent，或在右侧设置默认主理人。",
			Status:     MessageDone,
			CreatedAt:  time.Now(),
		})
		h.notify(channelID, topicID)
		return msg, nil
	}

	for _, target := range targets {
		h.triggerMemberWith(ctx, channelID, topicID, target.ID, 0, &msg, immediate, true)
	}
	h.notify(channelID, topicID)
	return msg, nil
}

// CancelTopic stops all running members in topicID, clears queued relays, and
// pauses auto-relay for this topic until the user sends a new message or resumes.
func (h *Hub) CancelTopic(channelID, topicID string) {
	var toCancel []string
	var cancelledMsgs []int64
	prefix := "chan:" + channelID + ":" + topicID + ":"

	h.mu.Lock()
	h.paused[topicID] = true
	for key, m := range h.live {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		msgID, running := cancelLiveLocked(m)
		if !running {
			continue
		}
		if _, _, memID, ok := ParseSessionKey(key); ok {
			toCancel = append(toCancel, memID)
		}
		if msgID > 0 {
			cancelledMsgs = append(cancelledMsgs, msgID)
		}
	}
	h.mu.Unlock()

	for _, memID := range toCancel {
		if h.driver != nil {
			h.driver.CancelMember(channelID, topicID, memID)
		}
	}
	for _, msgID := range cancelledMsgs {
		h.finalizeCancelledMessage(topicID, msgID)
	}
	h.notify(channelID, topicID)
}

// cancelLiveLocked clears m's queue and, if it is running or waiting for
// input, resets it to Idle, returning the message to finalize. Caller holds h.mu.
func cancelLiveLocked(m *memberLive) (msgID int64, running bool) {
	markQueuedSkippedLocked(m, m.queue)
	m.queue = nil
	if m.state == MemberRunning || m.state == MemberNeedsInput {
		msgID, running = m.activeMsgID, true
		m.state = MemberIdle
		m.activeMsgID = 0
	}
	return msgID, running
}

func markQueuedSkippedLocked(m *memberLive, items []queuedTrigger) {
	for _, q := range items {
		if q.msg == nil || q.msg.ID == 0 {
			continue
		}
		if m.skippedMsgIDs == nil {
			m.skippedMsgIDs = map[int64]bool{}
		}
		m.skippedMsgIDs[q.msg.ID] = true
	}
}

// CancelMember stops one member's turn and queued relays in topicID, leaving
// the other members and the topic's auto-relay untouched: the stopped member's
// late events early-return on activeMsgID==0, so no relay continues from it.
func (h *Hub) CancelMember(channelID, topicID, memberID string) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	var msgID int64
	var running bool
	if m := h.live[key]; m != nil {
		msgID, running = cancelLiveLocked(m)
	}
	h.mu.Unlock()

	if running && h.driver != nil {
		h.driver.CancelMember(channelID, topicID, memberID)
	}
	if msgID > 0 {
		h.finalizeCancelledMessage(topicID, msgID)
	}
	h.notify(channelID, topicID)
}

// ResendMessage retries an interrupted member message with the original
// prompt text and images from the message that triggered it. It re-runs the
// same member without appending a duplicate user message.
func (h *Hub) ResendMessage(ctx context.Context, channelID, topicID string, msgID int64) error {
	msgs, err := h.store.ListTopicMessages(topicID, 0)
	if err != nil {
		return err
	}
	idx := -1
	for i := range msgs {
		if msgs[i].ID == msgID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrNotFound
	}
	target := msgs[idx]
	if target.SenderType != SenderMember {
		return fmt.Errorf("channels: message %d is not a member message", msgID)
	}
	if target.Status != MessageError && target.Status != MessageCancelled {
		return fmt.Errorf("channels: message %d is not retryable", msgID)
	}
	var src *Message
	for i := idx - 1; i >= 0; i-- {
		m := &msgs[i]
		if m.SenderType == SenderSystem || m.Status == MessageStreaming {
			continue
		}
		if m.SenderType == SenderMember && m.SenderID == target.SenderID {
			continue
		}
		if strings.TrimSpace(m.Text) == "" && len(m.Images) == 0 {
			continue
		}
		src = m
		break
	}
	if src == nil {
		return fmt.Errorf("channels: no source message to resend for %d", msgID)
	}
	return h.triggerMemberWithMessage(ctx, channelID, topicID, target.SenderID, target.Hop, src, false, false, msgID)
}

// DeleteMessage removes one failed message card from a topic timeline.
func (h *Hub) DeleteMessage(channelID, topicID string, msgID int64) error {
	msgs, err := h.store.ListTopicMessages(topicID, 0)
	if err != nil {
		return err
	}
	found := false
	for _, m := range msgs {
		if m.ID == msgID {
			if m.ChannelID != channelID || m.Status != MessageError {
				return fmt.Errorf("channels: message %d is not a deletable error", msgID)
			}
			found = true
			break
		}
	}
	if !found {
		return ErrNotFound
	}
	h.mu.Lock()
	for _, live := range h.live {
		if live.activeMsgID == msgID {
			h.mu.Unlock()
			return fmt.Errorf("channels: message %d is still streaming", msgID)
		}
	}
	h.mu.Unlock()
	if err := h.store.DeleteMessage(msgID); err != nil {
		return err
	}
	h.notify(channelID, topicID)
	return nil
}

func (h *Hub) finalizeCancelledMessage(topicID string, msgID int64) {
	msgs, err := h.store.ListTopicMessages(topicID, 50)
	if err != nil {
		return
	}
	for _, m := range msgs {
		if m.ID == msgID && m.Status == MessageStreaming {
			m.Status = MessageCancelled
			_ = h.store.UpdateMessage(m)
			break
		}
	}
}

// ResetTopicMember closes one member's live ACP session inside topicID and
// resets its stored session/cursor for this topic.
func (h *Hub) ResetTopicMember(channelID, topicID, memberID string) error {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	delete(h.live, key)
	h.mu.Unlock()
	if h.driver != nil {
		h.driver.CloseMember(channelID, topicID, memberID)
	}
	err := h.store.ResetTopicMemberSession(topicID, memberID)
	h.notify(channelID, topicID)
	return err
}

// ClearTopic clears all messages in topicID and resets every member's live ACP
// session for this topic only (other topics in the channel remain untouched).
func (h *Hub) ClearTopic(channelID, topicID string) error {
	ch, err := h.store.GetChannel(channelID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.paused[topicID] = false
	for _, m := range ch.Members {
		delete(h.live, SessionKey(channelID, topicID, m.ID))
	}
	h.mu.Unlock()
	for _, m := range ch.Members {
		if h.driver != nil {
			h.driver.CloseMember(channelID, topicID, m.ID)
		}
	}
	if err := h.store.ClearTopicMessages(topicID); err != nil {
		return err
	}
	h.notify(channelID, topicID)
	return nil
}

// NotifyTopicDeleted closes all live ACP sessions belonging to topicID.
func (h *Hub) NotifyTopicDeleted(channelID, topicID string) {
	prefix := "chan:" + channelID + ":" + topicID + ":"
	var toClose []string
	h.mu.Lock()
	delete(h.paused, topicID)
	for key := range h.live {
		if strings.HasPrefix(key, prefix) {
			if _, _, memID, ok := ParseSessionKey(key); ok {
				toClose = append(toClose, memID)
			}
			delete(h.live, key)
		}
	}
	h.mu.Unlock()
	for _, memID := range toClose {
		if h.driver != nil {
			h.driver.CloseMember(channelID, topicID, memID)
		}
	}
	h.notify(channelID, "")
}

// NotifyMemberEndpointChanged closes all live ACP sessions for memberID across
// every topic in channelID (when its agent kind, remote host, or work dir changed
// or when the member is removed).
func (h *Hub) NotifyMemberEndpointChanged(channelID, memberID string) {
	prefix := "chan:" + channelID + ":"
	suffix := ":" + memberID
	var topicIDs []string
	h.mu.Lock()
	for key := range h.live {
		if strings.HasPrefix(key, prefix) && strings.HasSuffix(key, suffix) {
			if _, tid, _, ok := ParseSessionKey(key); ok {
				topicIDs = append(topicIDs, tid)
			}
			delete(h.live, key)
		}
	}
	h.mu.Unlock()
	for _, tid := range topicIDs {
		if h.driver != nil {
			h.driver.CloseMember(channelID, tid, memberID)
		}
	}
	h.notify(channelID, "")
}

// triggerMember starts a turn for (topicID, memberID), or enqueues a follow-up
// trigger if that member is already running inside this topic.
func (h *Hub) triggerMember(ctx context.Context, channelID, topicID, memberID string, hop int) {
	_ = h.triggerMemberWithMessage(ctx, channelID, topicID, memberID, hop, nil, false, false, 0)
}

func (h *Hub) triggerMemberWith(ctx context.Context, channelID, topicID, memberID string, hop int, queuedMsg *Message, immediate, direct bool) {
	_ = h.triggerMemberWithMessage(ctx, channelID, topicID, memberID, hop, queuedMsg, immediate, direct, 0)
}

// triggerMemberWithMessage starts one member turn. reuseMsgID reuses an
// existing error/cancelled card as the streaming placeholder instead of
// appending a new one.
func (h *Hub) triggerMemberWithMessage(ctx context.Context, channelID, topicID, memberID string, hop int, queuedMsg *Message, immediate, direct bool, reuseMsgID int64) error {
	ch, err := h.store.GetChannel(channelID)
	if err != nil {
		return err
	}
	topic, err := h.store.GetTopic(topicID)
	if err != nil {
		return err
	}
	member, ok := ch.MemberByID(memberID)
	if !ok || !member.Enabled {
		return fmt.Errorf("channels: member %s is unavailable", memberID)
	}

	key := SessionKey(channelID, topicID, memberID)
	rosterVer := h.store.ChannelRosterVersion(channelID)

	h.mu.Lock()
	live := h.live[key]
	if live == nil {
		live = &memberLive{state: MemberIdle}
		h.live[key] = live
	}
	if live.state == MemberRunning || live.state == MemberNeedsInput {
		if reuseMsgID > 0 {
			h.mu.Unlock()
			return fmt.Errorf("channels: member %s is still running", memberID)
		}
		h.queueSeq++
		item := queuedTrigger{id: fmt.Sprintf("q%d", h.queueSeq), hop: hop, msg: queuedMsg}
		needInterrupt := false
		if immediate {
			live.queue = append([]queuedTrigger{item}, live.queue...)
			live.interrupting = true
			needInterrupt = true
		} else {
			live.queue = append(live.queue, item)
		}
		h.mu.Unlock()
		if needInterrupt {
			h.interruptMember(channelID, topicID, memberID)
		}
		h.notify(channelID, topicID)
		return nil
	}

	includeRoster := !live.hasActiveSession || live.injectedRoster != rosterVer || live.injectedMember != member.ConfigVersion
	_, needTopicMeta := h.autoTitles[topicID]
	skipped := make(map[int64]bool, len(live.skippedMsgIDs))
	for id := range live.skippedMsgIDs {
		skipped[id] = true
	}
	if reuseMsgID > 0 {
		delete(live.skippedMsgIDs, reuseMsgID)
		delete(skipped, reuseMsgID)
	}
	live.state = MemberRunning
	live.activeHop = hop
	live.streamText.Reset()
	live.tools = nil
	live.lastError = ""
	h.mu.Unlock()

	resumeSessionID, lastSeen, err := h.store.GetTopicMemberState(topicID, memberID)
	if err != nil {
		h.OnTurnError(channelID, topicID, memberID, err.Error())
		return nil
	}

	filtered := make([]Message, 0)
	maxSeen := lastSeen
	if queuedMsg != nil && !direct {
		filtered = append(filtered, *queuedMsg)
		if queuedMsg.ID > maxSeen {
			maxSeen = queuedMsg.ID
		}
	} else {
		delta, err := h.store.ListTopicMessagesAfter(topicID, lastSeen)
		if err != nil {
			h.OnTurnError(channelID, topicID, memberID, err.Error())
			return nil
		}
		for _, m := range delta {
			if m.Status == MessageStreaming || skipped[m.ID] {
				continue
			}
			if m.ID > maxSeen {
				maxSeen = m.ID
			}
			filtered = append(filtered, m)
		}
		if len(filtered) == 0 {
			recent, _ := h.store.ListTopicMessages(topicID, 6)
			for _, m := range recent {
				if m.Status != MessageStreaming && !skipped[m.ID] {
					filtered = append(filtered, m)
				}
			}
		}
	}
	// Pictures ride the delta, so queued and relay turns pick them up from the
	// store exactly like the prompt text does.
	// shortcut: the recent-6 fallback re-attaches old pictures on self-queued
	// turns; bandwidth only, cap the count if it ever bites.
	var images []acp.Image
	for _, m := range filtered {
		images = append(images, m.Images...)
	}

	var placeholder Message
	if reuseMsgID > 0 {
		placeholder = Message{ID: reuseMsgID, Status: MessageStreaming}
		err = h.store.UpdateMessage(placeholder)
	} else {
		placeholder, err = h.store.AppendMessage(Message{
			ChannelID:    channelID,
			TopicID:      topicID,
			SenderType:   SenderMember,
			SenderID:     member.ID,
			SenderName:   member.Label(),
			SenderHandle: member.Handle,
			SenderKind:   member.AgentKind,
			SenderRemote: member.Remote,
			Source:       SourceCodeBayUI,
			Status:       MessageStreaming,
			Hop:          hop,
			CreatedAt:    time.Now(),
		})
	}
	if err != nil {
		h.OnTurnError(channelID, topicID, memberID, err.Error())
		return nil
	}

	// The roster's "use when…" lines come from what each member's machine
	// reported, which only the app knows; without them a skill is just a name.
	if h.skillNotes != nil {
		ch = h.skillNotes(ch)
		if fresh, ok := ch.MemberByID(member.ID); ok {
			member = fresh
		}
	}
	prompt := BuildPrompt(ch, topic, member, filtered, h.topicMemberStates(channelID, topicID, ch.Members), includeRoster, needTopicMeta)

	h.mu.Lock()
	if cur := h.live[key]; cur != nil {
		cur.activeMsgID = placeholder.ID
		cur.injectedRoster = rosterVer
		cur.injectedMember = member.ConfigVersion
		cur.hasActiveSession = true
	}
	h.mu.Unlock()

	if maxSeen > lastSeen {
		_ = h.store.UpdateTopicMemberLastSeen(topicID, member.ID, maxSeen)
	}
	h.notify(channelID, topicID)

	if h.driver == nil {
		h.OnTurnError(channelID, topicID, memberID, "no agent driver attached")
		return nil
	}
	req := TurnRequest{
		Channel:         ch,
		Topic:           topic,
		Member:          member,
		SessionKey:      key,
		ResumeSessionID: resumeSessionID,
		MessageID:       placeholder.ID,
		Prompt:          prompt,
		ResetSession:    false,
		Images:          images,
	}
	if err := h.driver.SendTurn(ctx, req); err != nil {
		h.OnTurnError(channelID, topicID, memberID, err.Error())
	}
	return nil
}

func (h *Hub) interruptMember(channelID, topicID, memberID string) {
	if h.driver == nil {
		return
	}
	if d, ok := h.driver.(interface {
		InterruptMember(channelID, topicID, memberID string)
	}); ok {
		d.InterruptMember(channelID, topicID, memberID)
		return
	}
	h.driver.CancelMember(channelID, topicID, memberID)
}

// PromoteQueued moves one queued follow-up to the front and, if the member is
// busy, interrupts the current turn so it runs next.
func (h *Hub) PromoteQueued(channelID, topicID, memberID, itemID string) {
	key := SessionKey(channelID, topicID, memberID)
	var item queuedTrigger
	var runNow bool
	var interrupt bool

	h.mu.Lock()
	live := h.live[key]
	if live != nil {
		for i, q := range live.queue {
			if q.id != itemID {
				continue
			}
			item = q
			live.queue = append(live.queue[:i], live.queue[i+1:]...)
			if live.state == MemberRunning || live.state == MemberNeedsInput {
				live.queue = append([]queuedTrigger{item}, live.queue...)
				live.interrupting = true
				interrupt = true
			} else {
				runNow = true
			}
			break
		}
	}
	h.mu.Unlock()

	if interrupt {
		h.interruptMember(channelID, topicID, memberID)
	}
	if runNow {
		h.triggerMemberWith(context.Background(), channelID, topicID, memberID, item.hop, item.msg, false, false)
	}
	if interrupt || runNow {
		h.notify(channelID, topicID)
	}
}

// RemoveQueued drops one queued follow-up and keeps its message from being
// replayed as part of a later delta.
func (h *Hub) RemoveQueued(channelID, topicID, memberID, itemID string) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	removed := false
	if live := h.live[key]; live != nil {
		for i, q := range live.queue {
			if q.id != itemID {
				continue
			}
			markQueuedSkippedLocked(live, []queuedTrigger{q})
			live.queue = append(live.queue[:i], live.queue[i+1:]...)
			removed = true
			break
		}
	}
	h.mu.Unlock()
	if removed {
		h.notify(channelID, topicID)
	}
}

// ClearQueued drops every queued follow-up for one member.
func (h *Hub) ClearQueued(channelID, topicID, memberID string) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	cleared := false
	if live := h.live[key]; live != nil && len(live.queue) > 0 {
		markQueuedSkippedLocked(live, live.queue)
		live.queue = nil
		cleared = true
	}
	h.mu.Unlock()
	if cleared {
		h.notify(channelID, topicID)
	}
}

// OnSessionID persists the ACP session_id reported by the daemon for (topic, member).
func (h *Hub) OnSessionID(channelID, topicID, memberID, sessionID string) {
	if sessionID == "" {
		return
	}
	_ = h.store.UpdateTopicMemberSession(topicID, memberID, sessionID)
}

// OnMemberNeedsInput marks (topic, member) as waiting for permission approval or elicitation.
func (h *Hub) OnMemberNeedsInput(channelID, topicID, memberID string, waiting bool) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	if m := h.live[key]; m != nil {
		if waiting {
			m.state = MemberNeedsInput
		} else if m.state == MemberNeedsInput {
			m.state = MemberRunning
		}
	}
	h.mu.Unlock()
	h.notify(channelID, topicID)
}

// OnStreamText appends or replaces streaming assistant text for the active turn.
func (h *Hub) OnStreamText(channelID, topicID, memberID, chunk string, replace bool) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	m := h.live[key]
	if m == nil || m.activeMsgID == 0 {
		h.mu.Unlock()
		return
	}
	if replace {
		m.streamText.Reset()
	}
	m.streamText.WriteString(chunk)
	msgID := m.activeMsgID
	rawText := m.streamText.String()
	tools := append([]ToolSummary(nil), m.tools...)
	h.mu.Unlock()

	cleaned, autoTitle, autoKind, foundMeta := ExtractTopicMetaTag(rawText)
	if foundMeta {
		h.applyAgentTopicMeta(topicID, autoTitle, autoKind)
	}

	_ = h.store.UpdateMessage(Message{
		ID:     msgID,
		Text:   cleaned,
		Tools:  tools,
		Status: MessageStreaming,
	})
	h.notify(channelID, topicID)
}

// OnToolUpdate records or updates a tool call summary on the member's active message.
func (h *Hub) OnToolUpdate(channelID, topicID, memberID string, tool ToolSummary) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	m := h.live[key]
	if m == nil || m.activeMsgID == 0 {
		h.mu.Unlock()
		return
	}
	updated := false
	if tool.CallID != "" {
		for i := range m.tools {
			if m.tools[i].CallID == tool.CallID {
				m.tools[i] = tool
				updated = true
				break
			}
		}
	}
	if !updated {
		m.tools = append(m.tools, tool)
	}
	msgID := m.activeMsgID
	rawText := m.streamText.String()
	tools := append([]ToolSummary(nil), m.tools...)
	h.mu.Unlock()

	cleaned, autoTitle, autoKind, foundMeta := ExtractTopicMetaTag(rawText)
	if foundMeta {
		h.applyAgentTopicMeta(topicID, autoTitle, autoKind)
	}

	_ = h.store.UpdateMessage(Message{
		ID:     msgID,
		Text:   cleaned,
		Tools:  tools,
		Status: MessageStreaming,
	})
	h.notify(channelID, topicID)
}

// OnTurnDone completes a member's active turn inside topicID, saves its final
// message, emits outbound adapter events, drains any queued self-triggers, and
// routes @mentions to downstream members within MaxAutoHops.
func (h *Hub) OnTurnDone(ctx context.Context, channelID, topicID, memberID, finalText string) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	m := h.live[key]
	if m == nil || m.activeMsgID == 0 {
		if m != nil && m.state != MemberError {
			m.state = MemberIdle
		}
		h.mu.Unlock()
		h.notify(channelID, topicID)
		return
	}
	msgID := m.activeMsgID
	hop := m.activeHop
	interrupted := m.interrupting
	m.interrupting = false
	if strings.TrimSpace(finalText) == "" {
		finalText = m.streamText.String()
	}
	cleanedFinal, autoTitle, autoKind, foundMeta := ExtractTopicMetaTag(finalText)
	finalText = strings.TrimSpace(cleanedFinal)
	tools := append([]ToolSummary(nil), m.tools...)
	m.activeMsgID = 0
	m.state = MemberIdle
	m.streamText.Reset()
	m.tools = nil
	var nextQueued *queuedTrigger
	if len(m.queue) > 0 {
		q := m.queue[0]
		m.queue = append([]queuedTrigger(nil), m.queue[1:]...)
		nextQueued = &q
	}
	paused := h.paused[topicID]
	if paused && nextQueued != nil {
		markQueuedSkippedLocked(m, []queuedTrigger{*nextQueued})
		nextQueued = nil
	}
	adapters := append([]ChannelAdapter(nil), h.adapters...)
	h.mu.Unlock()

	if foundMeta {
		h.applyAgentTopicMeta(topicID, autoTitle, autoKind)
	} else {
		// Clear pending auto-title request after the first turn completes even if
		// the agent omitted the tag, so later turns do not keep asking for it.
		h.mu.Lock()
		delete(h.autoTitles, topicID)
		h.mu.Unlock()
	}

	ch, err := h.store.GetChannel(channelID)
	if err != nil {
		h.notify(channelID, topicID)
		return
	}
	self, ok := ch.MemberByID(memberID)
	if !ok {
		h.notify(channelID, topicID)
		return
	}

	var targets []Member
	if !interrupted {
		targets = ExtractMentions(finalText, ch.Members, self.Handle)
	}
	mentionHandles := make([]string, 0, len(targets))
	for _, t := range targets {
		mentionHandles = append(mentionHandles, t.Handle)
	}

	doneMsg := Message{
		ID:           msgID,
		ChannelID:    channelID,
		TopicID:      topicID,
		SenderType:   SenderMember,
		SenderID:     self.ID,
		SenderName:   self.Label(),
		SenderHandle: self.Handle,
		SenderKind:   self.AgentKind,
		SenderRemote: self.Remote,
		Source:       SourceCodeBayUI,
		Text:         finalText,
		Mentions:     mentionHandles,
		Tools:        tools,
		Status:       MessageDone,
		Hop:          hop,
		CreatedAt:    time.Now(),
	}
	if interrupted {
		doneMsg.Status = MessageCancelled
	}
	_ = h.store.UpdateMessage(doneMsg)
	_ = h.store.UpdateTopicMemberLastSeen(topicID, self.ID, msgID)

	for _, adapter := range adapters {
		_ = adapter.Push(ctx, OutboundEvent{ChannelID: channelID, TopicID: topicID, Message: doneMsg})
	}

	if nextQueued != nil && !paused {
		h.triggerMemberWith(ctx, channelID, topicID, memberID, nextQueued.hop, nextQueued.msg, false, false)
	}

	if !paused && len(targets) > 0 {
		maxHops := ch.EffectiveMaxAutoHops()
		if hop >= maxHops {
			_, _ = h.store.AppendMessage(Message{
				ChannelID:  channelID,
				TopicID:    topicID,
				SenderType: SenderSystem,
				SenderName: "System",
				Source:     SourceCodeBayUI,
				Text:       fmt.Sprintf("已达到本频道最大自动接力轮次（%d 轮），已暂停自动触发。你可以继续发送消息或手动 @成员 接力。", maxHops),
				Status:     MessageDone,
				CreatedAt:  time.Now(),
			})
		} else {
			for _, target := range targets {
				h.triggerMember(ctx, channelID, topicID, target.ID, hop+1)
			}
		}
	}
	h.notify(channelID, topicID)
}

// PostSystemNote records something the system decided — a prohibition that
// refused a call, a machine's acceptance verdict — as a message in the topic. It
// wakes nobody: a note is status, and status must not start a turn.
func (h *Hub) PostSystemNote(channelID, topicID, text string) {
	if h == nil || h.store == nil || strings.TrimSpace(text) == "" {
		return
	}
	_, _ = h.store.AppendMessage(Message{
		ChannelID:  channelID,
		TopicID:    topicID,
		SenderType: SenderSystem,
		SenderName: "System",
		Source:     SourceCodeBayUI,
		Text:       text,
		Status:     MessageDone,
		CreatedAt:  time.Now(),
	})
	h.notify(channelID, topicID)
}

// OnTurnError marks a member's active turn failed inside topicID and halts
// further automatic handoffs from this branch.
func (h *Hub) OnTurnError(channelID, topicID, memberID, errMsg string) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	m := h.live[key]
	var msgID int64
	var partial string
	var tools []ToolSummary
	if m != nil {
		msgID = m.activeMsgID
		partial = m.streamText.String()
		tools = append([]ToolSummary(nil), m.tools...)
		m.activeMsgID = 0
		m.state = MemberError
		m.lastError = errMsg
		m.hasActiveSession = false
		markQueuedSkippedLocked(m, m.queue)
		m.queue = nil
		m.interrupting = false
	}
	h.mu.Unlock()

	if msgID > 0 {
		_ = h.store.UpdateMessage(Message{
			ID:     msgID,
			Text:   partial,
			Tools:  tools,
			Status: MessageError,
			Error:  errMsg,
		})
	} else {
		_, _ = h.store.AppendMessage(Message{
			ChannelID:  channelID,
			TopicID:    topicID,
			SenderType: SenderSystem,
			SenderName: "System",
			Source:     SourceCodeBayUI,
			Text:       "成员执行失败：" + errMsg,
			Status:     MessageError,
			Error:      errMsg,
			CreatedAt:  time.Now(),
		})
	}
	h.notify(channelID, topicID)
}

func (h *Hub) applyAgentTopicMeta(topicID, title string, kind TopicKind) {
	if topicID == "" || title == "" {
		return
	}
	h.mu.Lock()
	provisional, pending := h.autoTitles[topicID]
	if !pending {
		h.mu.Unlock()
		return
	}
	delete(h.autoTitles, topicID)
	h.mu.Unlock()

	top, err := h.store.GetTopic(topicID)
	if err != nil {
		return
	}
	// Never overwrite a title the user already edited manually.
	if provisional != "" && top.Title != provisional && top.Title != "默认对话" {
		return
	}
	top.Title = title
	top.Kind = NormalizeTopicKind(kind)
	_, _ = h.store.UpdateTopic(top)
}

func (h *Hub) notify(channelID, topicID string) {
	if h.onChange != nil {
		h.onChange(channelID, topicID)
	}
}
