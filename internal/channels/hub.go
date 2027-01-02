package channels

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// MemberState reports live runtime status for one channel member in a topic.
type MemberState string

const (
	MemberIdle       MemberState = "idle"
	MemberRunning    MemberState = "running"
	MemberNeedsInput MemberState = "needs_input"
	MemberError      MemberState = "error"
	MemberQuota      MemberState = "quota_exhausted"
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
	case MemberQuota:
		return "额度不足，暂不可用"
	}
	return "空闲"
}

// MemberRuntime is the live snapshot of one member inside one topic.
type MemberRuntime struct {
	UnavailableUntil time.Time `json:",omitempty"`
	State            MemberState
	ActiveMsgID      int64
	Queued           int
	LastError        string
	Queue            []QueuedMemberMessage
	StartedAt        time.Time
	ActiveTask       string
	ActiveTool       string
	ToolCount        int
	EffectiveWorkDir string
	WorktreeBranch   string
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
	Attempt         string // Unique even when retrying the same message ID.
	Channel         Channel
	Topic           Topic
	Member          Member
	SessionKey      string
	ResumeSessionID string
	// ResumeContextEngine is the engine recorded for ResumeSessionID, if any.
	ResumeContextEngine string
	MessageID           int64
	Prompt              string
	ResetSession        bool
	Images              []acp.Image
	EffectiveWorkDir    string
	WorktreeBranch      string
	ReadOnly            bool
	// Caller is the authenticated paired-device snapshot that caused this turn.
	// Nil means the turn was started by a local/unrestricted caller.
	Caller *protocol.CallerContext
}

// Driver connects Hub to local and remote ACP daemons.
type Driver interface {
	SendTurn(ctx context.Context, req TurnRequest) error
	CancelMember(channelID, topicID, memberID string)
	CloseMember(channelID, topicID, memberID string)
}

type queuedTrigger struct {
	stage      stageRef
	reuseMsgID int64
	id         string
	hop        int
	msg        *Message
	caller     *protocol.CallerContext
}

type deferredDispatch struct {
	channelID string
	topicID   string
	targetID  string
	msg       Message
	caller    *protocol.CallerContext
}

type memberLive struct {
	stage            stageRef
	cronRun          *cronRun
	createdTopics    int
	finishing        bool
	attempt          string
	titleGeneration  string
	lastAttempt      string
	state            MemberState
	activeMsgID      int64
	activeHop        int
	work             WorkTurn
	started          time.Time
	seq, seen        int64
	streamText       strings.Builder
	dirtyStream      bool
	streamFlush      *time.Timer
	lastCleaned      string
	tools            []ToolSummary
	plan             []acp.PlanItem
	lastThought      string
	lastEventAt      time.Time
	lastError        string
	queue            []queuedTrigger
	deferred         []deferredDispatch
	injectedRoster   int
	injectedMember   int
	sessionAgent     string
	sessionEndpoint  string
	rewound          bool
	mcpAttached      bool
	mcpInjected      bool
	injectedMCP      bool
	hasActiveSession bool
	scope            sharingScope
	interrupting     bool
	skippedMsgIDs    map[int64]bool
	effectiveWorkDir string
	worktreeBranch   string
	workspaceOwner   string
	coordinator      bool
	caller           *protocol.CallerContext
}

// Hub coordinates channel persistence, per-topic member state machines,
// @mention relay routing, and optional external ChannelAdapters.
type Hub struct {
	stageHolds   map[stageKey]int
	stageOpen    map[stageKey]stageState
	transferring map[*cronRun]int
	store        *Store
	driver       Driver
	onChange     func(channelID, topicID string)
	onEvent      func(ChangeEvent)
	// skillNotes fills the roster's skill descriptions; guarded by mu.
	skillNotes  func(Channel) Channel
	isolator    WorkspaceIsolator
	snapshotter Snapshotter
	turnAuditMu sync.Mutex
	turnAudits  map[int64]*turnAudit
	cron        CronManager

	finishMu   sync.Mutex
	mu         sync.Mutex
	auditMu    sync.Mutex
	auditSink  func(AuthzAuditEvent)
	live       map[string]*memberLive // SessionKey(chID, topicID, memID) -> runtime
	activeDirs map[string]dirActivity // hostDirKey -> active writer or rollback guard
	paused     map[string]bool        // topicID -> auto-relay paused
	adapters   []ChannelAdapter
	queueSeq   int
}

// NewHub constructs a Hub backed by store and driver. onChange is invoked
// outside internal locks whenever channel/topic state or messages update.
func NewHub(store *Store, driver Driver, onChange func(channelID, topicID string)) *Hub {
	return &Hub{
		store:    store,
		driver:   driver,
		onChange: onChange,
		live:     map[string]*memberLive{},
		paused:   map[string]bool{},
	}
}

// SetOnEvent installs a fine-grained event callback. When set, stream deltas
// are delivered only to onEvent so UI/daemon subscribers can patch active
// messages without reloading the entire channel list.
func (h *Hub) SetOnEvent(fn func(ChangeEvent)) {
	h.mu.Lock()
	h.onEvent = fn
	h.mu.Unlock()
}

// Store returns the underlying SQLite store.
func (h *Hub) Store() *Store { return h.store }

// Resolve the current skill catalog outside the hub mutex.
func (h *Hub) withSkills(ch Channel) Channel {
	h.mu.Lock()
	fn := h.skillNotes
	h.mu.Unlock()
	if fn != nil {
		return fn(ch)
	}
	return ch
}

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
	cooldown := h.store.quotaCooldown(memberID)
	if m == nil {
		if !cooldown.until.IsZero() {
			return MemberRuntime{State: MemberQuota, LastError: cooldown.reason, UnavailableUntil: cooldown.until}
		}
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
	rt := MemberRuntime{
		State:            m.state,
		ActiveMsgID:      m.activeMsgID,
		Queued:           len(m.queue),
		LastError:        m.lastError,
		Queue:            queue,
		EffectiveWorkDir: m.effectiveWorkDir,
		WorktreeBranch:   m.worktreeBranch,
	}
	if m.state == MemberRunning || m.state == MemberNeedsInput {
		rt.StartedAt = m.started
		rt.ActiveTask = m.work.Task
		rt.ToolCount = len(m.tools)
		rt.ActiveTool = activeMemberToolSummary(m.tools)
	}
	if !cooldown.until.IsZero() && (rt.State == MemberIdle || rt.State == MemberError) {
		rt.State, rt.LastError, rt.UnavailableUntil = MemberQuota, cooldown.reason, cooldown.until
	}
	return rt
}

func activeMemberToolSummary(tools []ToolSummary) string {
	if len(tools) == 0 {
		return ""
	}
	pick := func(tl ToolSummary) string {
		if s := strings.TrimSpace(tl.Name); s != "" {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = strings.TrimSpace(s[:idx])
			}
			if s != "" {
				return s
			}
		}
		if s := strings.TrimSpace(tl.Command); s != "" {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = strings.TrimSpace(s[:idx])
			}
			if s != "" {
				return s
			}
		}
		return strings.TrimSpace(tl.Kind)
	}
	for i := len(tools) - 1; i >= 0; i-- {
		st := strings.ToLower(tools[i].Status)
		if st == "running" || st == "in_progress" || st == "pending" {
			if s := pick(tools[i]); s != "" {
				return s
			}
		}
	}
	return pick(tools[len(tools)-1])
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
		if !h.store.quotaCooldown(m.ID).until.IsZero() && out[m.ID] != MemberRunning && out[m.ID] != MemberNeedsInput {
			out[m.ID] = MemberQuota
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
	return h.sendHumanMessage(ctx, channelID, topicID, SenderUser, "", "你", SourceCodeBayUI, text, nil, nil, false, 0)
}

// SendUserMessageWithMentions records a user message with explicit structured
// member mentions (from UI @member chips) merged with any inline @mentions in text.
// images ride along as inline base64 attachments for the responding members.
func (h *Hub) SendUserMessageWithMentions(ctx context.Context, channelID, topicID, text string, explicitMemberIDs []string, images []acp.Image) (Message, error) {
	return h.sendHumanMessage(ctx, channelID, topicID, SenderUser, "", "你", SourceCodeBayUI, text, explicitMemberIDs, images, false, 0)
}

// SendUserMessageWithOptions records a user message and routes it. When
// immediate is true, busy targets interrupt their current turn and run this
// message next; otherwise the message waits in each target's queue.
func (h *Hub) SendUserMessageWithOptions(ctx context.Context, channelID, topicID, text string, explicitMemberIDs []string, images []acp.Image, immediate bool) (Message, error) {
	return h.sendHumanMessage(ctx, channelID, topicID, SenderUser, "", "你", SourceCodeBayUI, text, explicitMemberIDs, images, immediate, 0)
}

// SendUserReply keeps the quoted text out of routing and permission decisions.
func (h *Hub) SendUserReply(ctx context.Context, channelID, topicID, text string, members []string, images []acp.Image, immediate bool, replyTo int64) (Message, error) {
	return h.sendHumanMessage(ctx, channelID, topicID, SenderUser, "", "你", SourceCodeBayUI, text, members, images, immediate, replyTo)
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
	return h.sendHumanMessage(ctx, in.ChannelID, topicID, SenderExternal, in.SenderID, in.SenderName, source, in.Text, in.Members, in.Images, false, 0)
}

func (h *Hub) sendHumanMessage(ctx context.Context, channelID, topicID string, senderType SenderType, senderID, senderName, source, text string, explicitMemberIDs []string, images []acp.Image, immediate bool, replyTo int64) (Message, error) {
	if err := h.store.RequireExecutionTarget(channelID, topicID, ""); err != nil {
		return Message{}, err
	}
	ctx = withCaller(ctx, callerFromContext(ctx))
	if _, ok, _ := ParseSideCommand(text); ok {
		return Message{}, fmt.Errorf("旁路命令必须通过独立查询入口发送")
	}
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

	if _, ok := ch.TopicByID(topicID); !ok {
		return Message{}, ErrNotFound
	}
	if replyTo != 0 {
		var exists bool
		// Quoting is allowed for any visible message in the topic, including
		// cancelled, failed and still-streaming cards. Only archived messages
		// are hidden from the timeline and must not be quoted.
		if err := h.store.db.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_messages WHERE topic_id=? AND id=? AND status!='archived')", topicID, replyTo).Scan(&exists); err != nil {
			return Message{}, err
		}
		if !exists {
			return Message{}, fmt.Errorf("引用的消息已不可用，请取消引用后重试")
		}
	}
	routeText := text
	// An external handoff explicitly selects its new owner. Mentions copied from
	// the original task must not also restart the unavailable member.
	if senderType == SenderExternal && len(explicitMemberIDs) > 0 {
		routeText = ""
	}
	targets, matchKind := h.withSkills(ch).ResolveUserTargets(routeText, explicitMemberIDs)
	if ch.IsDM() {
		targets = nil
		if dmMem, ok := ch.DMMember(); ok && dmMem.Enabled {
			targets = []Member{dmMem}
			matchKind = "dm"
		}
	}
	if !ch.IsDM() && matchKind == "unavailable" && senderType == SenderUser {
		return Message{}, fmt.Errorf("指定成员已停用或不存在，请重新选择成员")
	}
	if routeText == "" && senderType == SenderExternal && len(explicitMemberIDs) > 0 && matchKind != "mention" {
		return Message{}, ErrNotFound
	}
	var mentionHandles []string
	if matchKind == "mention" {
		mentionHandles = make([]string, 0, len(targets))
		for _, m := range targets {
			mentionHandles = append(mentionHandles, m.Handle)
		}
	}

	msg, err := h.store.AppendMessage(Message{
		ChannelID:  channelID,
		TopicID:    topicID,
		SenderType: senderType, TriggerID: replyTo,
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

	if source == "cron" && senderType == SenderExternal && strings.HasPrefix(senderID, "cron:") {
		msg.cronRun = &cronRun{jobID: strings.TrimPrefix(senderID, "cron:")}
	}

	// A new user message unpauses auto-relay for this topic's new chain.
	_ = h.store.UpdateTopicNextHint(topicID, "")
	h.mu.Lock()
	h.paused[topicID] = false
	h.mu.Unlock()

	if len(targets) == 0 {
		notice := "消息已发送，但未 @ 任何成员且频道未设置默认主理人。请使用 @成员 触发对应 Agent，或在右侧设置默认主理人。"
		if matchKind == "unavailable" {
			notice = "指定成员已停用或不存在，请重新选择成员。"
		}
		if ch.IsDM() {
			notice = "当前私聊机器人已被停用，请在右侧启用后再发送消息。"
		}
		_, _ = h.store.AppendMessage(Message{
			ChannelID:  channelID,
			TopicID:    topicID,
			SenderType: SenderSystem,
			SenderName: "System",
			Source:     SourceCodeBayUI,
			Text:       notice,
			Status:     MessageDone,
			CreatedAt:  time.Now(),
		})
		h.notify(channelID, topicID)
		return msg, nil
	}

	defer h.holdStage(h.store.stageForMessage(channelID, topicID, msg.ID))()
	for _, target := range targets {
		h.triggerMemberWith(ctx, channelID, topicID, target.ID, 0, &msg, immediate)
	}
	h.notify(channelID, topicID)
	return msg, nil
}

// CancelTopic stops all running members in topicID, clears queued relays, and
// pauses auto-relay for this topic until the user sends a new message or resumes.
func (h *Hub) CancelTopic(channelID, topicID string) {
	defer h.refreshStages()
	var toCancel []string
	type cancelledMsg struct {
		id    int64
		text  string
		tools []ToolSummary
		dirty bool
	}
	var cancelledMsgs []cancelledMsg
	prefix := "chan:" + channelID + ":" + topicID + ":"

	h.mu.Lock()
	h.paused[topicID] = true
	for key, m := range h.live {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		text, tools, dirty := snapshotCancelPayloadLocked(m)
		h.markStageCancelledLocked(m)
		msgID, running := cancelLiveLocked(m)
		h.releaseMemberWorkspaceLocked(m)
		if !running {
			continue
		}
		if _, _, memID, ok := ParseSessionKey(key); ok {
			toCancel = append(toCancel, memID)
		}
		if msgID > 0 {
			cancelledMsgs = append(cancelledMsgs, cancelledMsg{id: msgID, text: text, tools: tools, dirty: dirty})
		}
	}
	h.mu.Unlock()

	for _, memID := range toCancel {
		if h.driver != nil {
			h.driver.CancelMember(channelID, topicID, memID)
		}
	}
	for _, cm := range cancelledMsgs {
		if cm.dirty {
			_ = h.store.updateStream(cm.id, cm.text, cm.tools)
		}
		h.finalizeCancelledMessage(topicID, cm.id)
	}
	h.notifyReason(channelID, topicID, protocol.ReasonTurnCancelled)
}

// cancelLiveLocked clears m's queue and, if it is running or waiting for
// input, resets it to Idle, returning the message to finalize. Caller holds h.mu.
func cancelLiveLocked(m *memberLive) (msgID int64, running bool) {
	stopStreamFlushLocked(m)
	markQueuedSkippedLocked(m, m.queue)
	m.queue = nil
	m.deferred = nil
	m.interrupting = false
	if m.state == MemberRunning || m.state == MemberNeedsInput {
		msgID, running = m.activeMsgID, true
		m.state = MemberIdle
		m.activeMsgID = 0
		m.attempt = ""
		m.plan = nil
		m.lastThought = ""
		m.lastEventAt = time.Time{}
	}
	m.caller = nil
	return msgID, running
}

// snapshotCancelPayload extracts any buffered stream text/tools before clearing them.
// Caller holds h.mu.
func snapshotCancelPayloadLocked(m *memberLive) (text string, tools []ToolSummary, dirty bool) {
	if m == nil {
		return "", nil, false
	}
	dirty = m.dirtyStream
	text = m.lastCleaned
	if text == "" && m.streamText.Len() > 0 {
		text = m.streamText.String()
	}
	tools = append([]ToolSummary(nil), m.tools...)
	stopStreamFlushLocked(m)
	m.lastCleaned = ""
	return text, tools, dirty
}

func stopStreamFlushLocked(m *memberLive) {
	if m == nil {
		return
	}
	if m.streamFlush != nil {
		m.streamFlush.Stop()
		m.streamFlush = nil
	}
	m.dirtyStream = false
}

const streamFlushInterval = 150 * time.Millisecond

func (h *Hub) scheduleStreamFlushLocked(key string, m *memberLive) {
	m.dirtyStream = true
	if m.streamFlush != nil {
		return
	}
	m.streamFlush = time.AfterFunc(streamFlushInterval, func() {
		h.flushStream(key, m)
	})
}

func (h *Hub) flushStream(key string, target *memberLive) {
	h.mu.Lock()
	m := h.live[key]
	if m != target {
		h.mu.Unlock()
		return
	}
	m.streamFlush = nil
	if !m.dirtyStream || m.activeMsgID == 0 {
		m.dirtyStream = false
		h.mu.Unlock()
		return
	}
	msgID := m.activeMsgID
	cleaned := m.lastCleaned
	tools := append([]ToolSummary(nil), m.tools...)
	m.dirtyStream = false
	h.mu.Unlock()

	if h.store != nil {
		_ = h.store.updateStream(msgID, cleaned, tools)
	}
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
	defer h.refreshStages()
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	var msgID int64
	var running, dirty bool
	var text string
	var tools []ToolSummary
	m := h.live[key]
	if m != nil {
		text, tools, dirty = snapshotCancelPayloadLocked(m)
		h.markStageCancelledLocked(m)
		msgID, running = cancelLiveLocked(m)
	}
	h.releaseMemberWorkspaceLocked(m)
	h.mu.Unlock()

	if running && h.driver != nil {
		h.driver.CancelMember(channelID, topicID, memberID)
	}
	if msgID > 0 {
		if dirty {
			_ = h.store.updateStream(msgID, text, tools)
		}
		h.finalizeCancelledMessage(topicID, msgID)
	}
	h.notifyReason(channelID, topicID, protocol.ReasonTurnCancelled)
}

// CancelMemberAllTopics stops one member's running turns and clears its queued
// relays across every topic in channelID (used when disabling a member).
func (h *Hub) CancelMemberAllTopics(channelID, memberID string) {
	defer h.refreshStages()
	prefix := "chan:" + channelID + ":"
	suffix := ":" + memberID
	type cancelled struct {
		topicID string
		msgID   int64
		running bool
		dirty   bool
		text    string
		tools   []ToolSummary
	}
	var items []cancelled
	changed := false

	h.mu.Lock()
	for key, m := range h.live {
		if !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
			continue
		}
		_, tid, _, ok := ParseSessionKey(key)
		if !ok {
			continue
		}
		hadQueue := len(m.queue) > 0
		text, tools, dirty := snapshotCancelPayloadLocked(m)
		h.markStageCancelledLocked(m)
		msgID, running := cancelLiveLocked(m)
		h.releaseMemberWorkspaceLocked(m)
		if hadQueue || running || msgID > 0 {
			changed = true
			items = append(items, cancelled{topicID: tid, msgID: msgID, running: running, dirty: dirty, text: text, tools: tools})
		}
	}
	h.mu.Unlock()

	for _, it := range items {
		if it.running && h.driver != nil {
			h.driver.CancelMember(channelID, it.topicID, memberID)
		}
		if it.msgID > 0 {
			if it.dirty {
				_ = h.store.updateStream(it.msgID, it.text, it.tools)
			}
			h.finalizeCancelledMessage(it.topicID, it.msgID)
		}
	}
	if changed {
		h.notifyReason(channelID, "", protocol.ReasonTurnCancelled)
	}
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
	if target.ChannelID != channelID {
		return ErrNotFound
	}
	if target.SenderType != SenderMember {
		return fmt.Errorf("channels: message %d is not a member message", msgID)
	}
	if target.Status != MessageError && target.Status != MessageCancelled {
		return fmt.Errorf("channels: message %d is not retryable", msgID)
	}
	if w, err := h.store.Workspace(topicID); err == nil {
		for _, turn := range w.Turns {
			if turn.Replaces == msgID {
				return fmt.Errorf("channels: message %d has already been handed off", msgID)
			}
		}
	}
	var src *Message
	for i := idx - 1; i >= 0; i-- {
		m := &msgs[i]
		// Legacy replies have no link. A direct turn starts at a human
		// message even when another member answered in between.
		if target.TriggerID != 0 && m.ID != target.TriggerID {
			continue
		}
		if target.TriggerID == 0 && target.Hop == 0 && m.SenderType == SenderMember {
			continue
		}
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
	return h.triggerMemberWithMessage(ctx, channelID, topicID, target.SenderID, target.Hop, src, false, msgID)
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

func (h *Hub) finalizeCancelledMessage(topicID string, msgID int64) error {
	res, err := h.store.db.Exec(cancelStreamingSQL+"topic_id=? AND id=?", MessageCancelled, time.Now().UnixMilli(), MessageStreaming, topicID, msgID)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			if audit := h.takeTurnAudit(msgID); audit != nil {
				go func() { audit.capture(""); h.persistTurnAudit(msgID, audit, MessageCancelled, nil, true, "", "") }()
			}
		}
	}
	return err
}

// IsActiveAttempt rejects callbacks from a cancelled, reset or superseded prompt.
func (h *Hub) IsActiveAttempt(key, attempt string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.live[key]
	return m != nil && attempt != "" && m.attempt == attempt && m.activeMsgID != 0
}

// ResetTopicMember closes one member's live ACP session inside topicID and
// resets its stored session/cursor for this topic.
func (h *Hub) ResetTopicMember(channelID, topicID, memberID string) error {
	defer h.refreshStages()
	if err := h.store.RequireExecutionTarget(channelID, topicID, memberID); err != nil {
		return err
	}
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	h.store.clearQuotaCooldown(memberID)
	m := h.live[key]
	h.markStageCancelledLocked(m)
	h.releaseMemberWorkspaceLocked(m)
	if m != nil {
		text, tools, dirty := snapshotCancelPayloadLocked(m)
		if m.activeMsgID != 0 {
			if dirty {
				_ = h.store.updateStream(m.activeMsgID, text, tools)
			}
			if err := h.finalizeCancelledMessage(topicID, m.activeMsgID); err != nil {
				h.mu.Unlock()
				return err
			}
		}
	}
	delete(h.live, key)
	h.mu.Unlock()
	if h.driver != nil {
		h.driver.CloseMember(channelID, topicID, memberID)
	}
	err := h.store.ResetTopicMemberSession(topicID, memberID)
	h.notifyReason(channelID, topicID, protocol.ReasonReset)
	return err
}

// teardownTopicForClear stops live sessions belonging to topicID before its
// messages are cleared or archived.
func (h *Hub) teardownTopicForClear(channelID, topicID string) error {
	defer h.refreshStages()
	if err := h.store.RequireExecutionTarget(channelID, topicID, ""); err != nil {
		return err
	}
	ch, err := h.store.GetChannel(channelID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.paused[topicID] = false
	for _, m := range ch.Members {
		key := SessionKey(channelID, topicID, m.ID)
		live := h.live[key]
		stopStreamFlushLocked(live)
		h.abandonTurnAuditLocked(live)
		h.markStageCancelledLocked(live)
		h.releaseMemberWorkspaceLocked(live)
		delete(h.live, key)
	}
	h.mu.Unlock()
	for _, m := range ch.Members {
		if h.driver != nil {
			h.driver.CloseMember(channelID, topicID, m.ID)
		}
	}
	return nil
}

// ClearTopic clears all messages in topicID and resets every member's live ACP
// session for this topic only (other topics in the channel remain untouched).
func (h *Hub) ClearTopic(channelID, topicID string) error {
	if err := h.teardownTopicForClear(channelID, topicID); err != nil {
		return err
	}
	if err := h.store.ClearTopicMessages(topicID); err != nil {
		return err
	}
	h.notifyReason(channelID, topicID, protocol.ReasonReset)
	return nil
}

// ArchiveAndClearTopic snapshots topicID's messages into an archive and clears
// the topic and its member sessions in one store transaction.
func (h *Hub) ArchiveAndClearTopic(channelID, topicID, title string) (TopicArchive, error) {
	if err := h.teardownTopicForClear(channelID, topicID); err != nil {
		return TopicArchive{}, err
	}
	arc, err := h.store.ArchiveAndClearTopic(channelID, topicID, title)
	if err != nil {
		return arc, err
	}
	h.notifyReason(channelID, topicID, protocol.ReasonReset)
	h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: channelID, TopicID: topicID})
	return arc, nil
}

// NotifyTopicDeleted closes all live ACP sessions belonging to topicID.
func (h *Hub) NotifyTopicDeleted(channelID, topicID string) {
	h.closeTopicSessions(channelID, []string{topicID}, "chan:"+channelID+":"+topicID+":")
}

// NotifyChannelDeleted closes all sibling sessions for a deleted channel.
func (h *Hub) NotifyChannelDeleted(ch Channel) {
	ids := make([]string, 0, len(ch.Topics))
	for _, top := range ch.Topics {
		ids = append(ids, top.ID)
	}
	h.closeTopicSessions(ch.ID, ids, "chan:"+ch.ID+":")
}

func (h *Hub) closeTopicSessions(channelID string, topics []string, prefix string) {
	defer h.refreshStages()
	var toClose []string
	h.mu.Lock()
	for _, id := range topics {
		delete(h.paused, id)
	}
	for key := range h.live {
		if strings.HasPrefix(key, prefix) {
			live := h.live[key]
			stopStreamFlushLocked(live)
			h.abandonTurnAuditLocked(live)
			h.markStageCancelledLocked(live)
			h.releaseMemberWorkspaceLocked(live)
			toClose = append(toClose, key)
			delete(h.live, key)
		}
	}
	h.mu.Unlock()
	for _, key := range toClose {
		if _, topicID, memID, ok := ParseSessionKey(key); ok && h.driver != nil {
			h.driver.CloseMember(channelID, topicID, memID)
		}
	}
	h.notifyReason(channelID, "", protocol.ReasonReset)
}

// NotifyMemberEndpointChanged closes all live ACP sessions for memberID across
// every topic in channelID (when its agent kind, remote host, or work dir changed
// or when the member is removed).
func (h *Hub) NotifyMemberEndpointChanged(channelID, memberID string) {
	defer h.refreshStages()
	prefix := "chan:" + channelID + ":"
	suffix := ":" + memberID
	var topicIDs []string
	h.mu.Lock()
	h.store.clearQuotaCooldown(memberID)
	for key := range h.live {
		if strings.HasPrefix(key, prefix) && strings.HasSuffix(key, suffix) {
			live := h.live[key]
			text, tools, dirty := snapshotCancelPayloadLocked(live)
			h.markStageCancelledLocked(live)
			h.releaseMemberWorkspaceLocked(live)
			if _, tid, _, ok := ParseSessionKey(key); ok {
				topicIDs = append(topicIDs, tid)
				if id := h.live[key].activeMsgID; id != 0 {
					if dirty {
						_ = h.store.updateStream(id, text, tools)
					}
					_ = h.finalizeCancelledMessage(tid, id)
				}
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
	h.notifyReason(channelID, "", protocol.ReasonReset)
}

func (h *Hub) triggerMemberWith(ctx context.Context, channelID, topicID, memberID string, hop int, queuedMsg *Message, immediate bool) {
	if err := h.triggerMemberWithMessage(ctx, channelID, topicID, memberID, hop, queuedMsg, immediate, 0); err != nil && queuedMsg != nil {
		ref := h.store.stageForMessage(channelID, topicID, queuedMsg.ID)
		h.mu.Lock()
		h.markStageOutcomeLocked(ref, "error")
		h.mu.Unlock()
	}
}

// triggerMemberWithMessage starts one member turn. reuseMsgID reuses an
// existing error/cancelled card as the streaming placeholder instead of
// appending a new one.
func (h *Hub) triggerMemberWithMessage(ctx context.Context, channelID, topicID, memberID string, hop int, queuedMsg *Message, immediate bool, reuseMsgID int64) (retErr error) {
	if err := h.store.RequireExecutionTarget(channelID, topicID, memberID); err != nil {
		return err
	}
	stage := stageRef{}
	if reuseMsgID > 0 {
		stage = h.store.stageForMessage(channelID, topicID, reuseMsgID)
	}
	if stage.request == 0 && queuedMsg != nil {
		stage = h.store.stageForMessage(channelID, topicID, queuedMsg.ID)
	}
	releaseStage := h.holdStage(stage)
	defer func() {
		if retErr != nil {
			h.mu.Lock()
			h.markStageOutcomeLocked(stage, "error")
			h.mu.Unlock()
		}
		releaseStage()
	}()
	caller := callerFromContext(ctx)
	ctx = withCaller(ctx, caller)
	ch, err := h.store.GetChannel(channelID)
	if err != nil {
		return err
	}
	topic, err := h.store.GetTopic(topicID)
	if err != nil {
		return err
	}
	if topic.ChannelID != channelID {
		return ErrNotFound
	}
	// Thread titles are generated from the parent body.
	if !ch.Collaboration.SharedChatEnabled() {
		if topic.ParentMsgID != 0 {
			topic.Title = ""
		}
		for i := range ch.Topics {
			if ch.Topics[i].ParentMsgID != 0 {
				ch.Topics[i].Title = ""
			}
		}
	}
	member, ok := ch.MemberByID(memberID)
	if !ok || !member.Enabled {
		return fmt.Errorf("channels: member %s is unavailable", memberID)
	}

	if queuedMsg != nil && queuedMsg.quotaHandoff != nil {
		q := queuedMsg.quotaHandoff
		w, err := h.store.Workspace(topicID)
		if err != nil {
			return err
		}
		mode := ch.RelayMode(w.Mode)
		if ch.Collaboration.DisableQuotaFailover || !ch.Collaboration.SharedChatEnabled() || mode == "direct" || topic.Status == TopicResolved || h.IsTopicPaused(topicID) ||
			(ch.Collaboration.DecisionPauseEnabled() && w.stopped(q.work.Root)) || hop > ch.EffectiveMaxAutoHops() || mode == "once" && hop > 1 {
			h.PostSystemNote(channelID, topicID, "自动接管已停止：话题状态或频道策略发生变化。")
			return nil
		}
		if ch.IsCoordinator(member) || member.Remote != q.from.Remote || !sameDir(topic.EffectiveWorkDir(member), q.dir) ||
			effectiveIsolationMode(ch, topic) == IsolationWorktree {
			h.PostSystemNote(channelID, topicID, "自动接管已停止：工作区已发生变化。")
			return nil
		}
		if wt, ok, err := h.store.GetTopicWorktree(topicID, memberID); err != nil || ok && wt.WorktreePath != "" && !sameDir(wt.WorktreePath, topic.EffectiveWorkDir(member)) {
			h.PostSystemNote(channelID, topicID, "自动接管已停止：接管成员使用了独立工作区。")
			return nil
		}
	}
	key := SessionKey(channelID, topicID, memberID)
	rosterVer := h.store.ChannelRosterVersion(channelID)

	h.mu.Lock()
	cooldown := h.store.quotaCooldown(memberID)
	if !cooldown.until.IsZero() && reuseMsgID == 0 {
		h.mu.Unlock()
		w, err := h.store.Workspace(topicID)
		if err != nil {
			return err
		}
		work := turnWork(topic, w, member, hop, queuedMsg, "")
		if (queuedMsg != nil && queuedMsg.failureTask != "") || !h.tryQuotaHandoff(ctx, ch, topic, member, work, queuedMsg, 0, "", "", nil, nil) {
			h.mu.Lock()
			h.markStageOutcomeLocked(stage, "error")
			h.mu.Unlock()
			// No candidate: persist a retryable failure instead of leaving the
			// owner's assignment indefinitely waiting for a response.
			if queuedMsg != nil {
				failed, err := h.store.AppendMessage(Message{ChannelID: channelID, TopicID: topicID, TriggerID: work.Trigger, SenderType: SenderMember, SenderID: memberID, SenderName: member.Label(), SenderHandle: member.Handle, SenderKind: member.AgentKind, SenderRemote: member.Remote, Status: MessageStreaming, Hop: hop})
				if err != nil {
					return err
				}
				work.ID, work.Status, work.Summary = failed.ID, MessageError, dispatchFailureReason(cooldown.reason)
				_ = h.store.startWork(work)
				failed.Status, failed.Error = MessageError, cooldown.reason
				if err := h.store.UpdateMessage(failed); err != nil {
					return err
				}
				h.notify(channelID, topicID)
				h.returnDispatchFailure(channelID, topicID, work, cooldown.reason, queuedMsg.scheduledRun(), caller)
			}
		}
		return nil
	}
	live := h.live[key]
	if live == nil {
		live = &memberLive{state: MemberIdle, mcpAttached: true}
		h.live[key] = live
	}
	if live.state == MemberRunning || live.state == MemberNeedsInput {
		if reuseMsgID > 0 {
			h.mu.Unlock()
			return fmt.Errorf("channels: member %s is still running", memberID)
		}
		item := h.newTriggerLocked(hop, queuedMsg, 0)
		item.stage = stage
		item.caller = caller
		needInterrupt := live.enqueue(item, immediate)
		h.mu.Unlock()
		if needInterrupt {
			h.interruptMember(channelID, topicID, memberID)
		}
		h.notify(channelID, topicID)
		return nil
	}

	if reuseMsgID > 0 {
		h.store.clearQuotaCooldown(memberID)
	}

	scope := ch.Collaboration.scope()
	rewound := live.rewound
	endpoint := hostDirKey(member.Remote, topic.EffectiveWorkDir(member))
	moved := live.sessionEndpoint != "" && live.sessionEndpoint != endpoint
	reset := moved || rewound || scope.tighterThan(live.scope) || !live.hasActiveSession && scope != (sharingScope{})
	previousAgent := live.sessionAgent
	includeRoster := reset || !live.hasActiveSession || live.injectedRoster != rosterVer || live.injectedMember != member.ConfigVersion
	mcpAttached := live.mcpAttached
	injectProtocol := includeRoster || !live.mcpInjected || live.injectedMCP != mcpAttached
	titleGeneration := h.store.claimTopicAutoTitle(topicID)
	needTopicMeta := titleGeneration != ""
	skipped := make(map[int64]bool, len(live.skippedMsgIDs))
	for id := range live.skippedMsgIDs {
		skipped[id] = true
	}
	for _, q := range live.queue {
		if q.msg != nil {
			skipped[q.msg.ID] = true
		}
	}
	if reuseMsgID > 0 {
		delete(live.skippedMsgIDs, reuseMsgID)
		delete(skipped, reuseMsgID)
	}
	attempt := newID("turn")
	live.attempt = attempt
	live.titleGeneration = titleGeneration
	live.stage = stage
	live.finishing = false
	live.caller = cloneCaller(caller)
	live.cronRun = queuedMsg.scheduledRun()
	live.createdTopics = 0
	live.lastAttempt = attempt
	live.state = MemberRunning
	live.activeHop = hop
	// Never attribute a startup error to the previous turn.
	live.work = WorkTurn{}
	live.started = time.Now()
	live.streamText.Reset()
	live.lastCleaned = ""
	live.tools = nil
	live.plan = nil
	live.lastThought = ""
	live.lastEventAt = time.Time{}
	live.lastError = ""
	live.workspaceOwner = ""
	live.coordinator = ch.IsCoordinator(member)
	h.mu.Unlock()

	resumeSessionID, lastSeen, err := h.store.GetTopicMemberState(topicID, memberID)
	if err != nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
		return nil
	}

	w, err := h.store.Workspace(topicID)
	if err != nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
		return err
	}
	work := turnWork(topic, w, member, hop, queuedMsg, attempt)
	h.mu.Lock()
	if h.live[key] != live || live.attempt != attempt {
		h.mu.Unlock()
		return nil
	}
	live.work = work
	h.mu.Unlock()
	if reuseMsgID > 0 {
		prior := w.Turn(reuseMsgID)
		if prior.ReassignedFrom != "" {
			work.Root, work.Trigger, work.Task = prior.Root, prior.Trigger, prior.Task
			work.Failovers, work.Replaces, work.ReassignedFrom = prior.Failovers, prior.Replaces, prior.ReassignedFrom
		}
	}
	if previousAgent == "" {
		previousAgent, err = h.store.previousAgent(topicID, memberID)
		if err != nil {
			h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
			return err
		}
	}
	replay := previousAgent != "" && previousAgent != member.AgentKind
	resumeEngine := ""
	if resumeSessionID != "" && member.BillionContext {
		eng, err := h.store.SessionContextEngine(resumeSessionID)
		if err != nil {
			h.FailAttempt(channelID, topicID, memberID, attempt, "read recorded context engine: "+err.Error())
			return nil
		}
		resumeEngine = eng
		// Unmarked managed sessions predate built-in context. Keep the old
		// binding until the replacement session is atomically recorded.
		if eng != acpservice.ContextEngineBuiltin {
			replay = true
		}
	}
	var handoff string
	if replay || rewound {
		reset, includeRoster, injectProtocol = true, true, true
		handoff, err = h.store.agentHandoff(topicID, member, previousAgent, ch.Collaboration)
		if err != nil {
			h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
			return err
		}
	}
	if reset {
		resumeSessionID, resumeEngine = "", ""
	}
	var delta []Message
	var seq int64
	if ch.Collaboration.SharedChatEnabled() {
		deltaTrigger := work.Trigger
		if queuedMsg != nil && queuedMsg.quotaHandoff != nil && queuedMsg.quotaHandoff.work.Trigger > 0 {
			deltaTrigger = queuedMsg.quotaHandoff.work.Trigger
		}
		delta, seq, err = h.store.memberDelta(topicID, memberID, deltaTrigger, work.Root, ch.Collaboration, replay)
	} else if queuedMsg != nil && queuedMsg.SenderType != SenderMember {
		delta = []Message{*queuedMsg}
	}
	if err != nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
		return err
	}
	filtered := make([]Message, 0, len(delta))
	maxSeen := lastSeen
	var images []acp.Image
	for _, msg := range delta {
		if skipped[msg.ID] && msg.ID != work.Trigger && msg.ID != work.Root {
			continue
		}
		if replay && msg.ID != work.Trigger && msg.ID != work.Root && len(msg.Text) > 1600 {
			msg.Text = handoffExcerpt(msg.Text, 1600)
		}
		if ch.Collaboration.IncrementalReportEnabled() && msg.ID != work.Root && msg.ID != work.Trigger && msg.SenderType == SenderMember {
			if len([]rune(msg.Text)) > 900 {
				msg.Text = brief(msg.Text, 900)
			}
		}
		filtered = append(filtered, msg)
		images = append(images, msg.Images...)
		maxSeen = max(maxSeen, msg.ID)
	}
	// A warm session with a confirmed channel MCP can recover the exact
	// source report by ID. Never abbreviate the user root or a full dispatch.
	canReadRelay := mcpAttached && !includeRoster && !reset && !replay && ch.Collaboration.SharedChatEnabled()
	for i := range filtered {
		filtered[i] = shortenRelayReport(w, work, filtered[i], canReadRelay)
	}
	filtered = boundedTurnHistory(filtered, work)
	if skipped[w.GoalID] {
		w.GoalID, w.Goal = 0, ""
	}
	ch.Collaboration.Mode = ch.RelayMode(w.Mode)
	extra := w.shared(ch.Collaboration).context(ch, work, filtered, mcpAttached, injectProtocol) + handoff
	if queuedMsg != nil && queuedMsg.Source == "feishu" && queuedMsg.SenderType == SenderExternal {
		extra += "Feishu syncs your final answer automatically. Reply once in the final answer. Do not resend it via channel_messages(mode=reply). For status queries, summarize existing records without changes or delegation.\n"
	}
	if queuedMsg != nil && queuedMsg.quotaHandoff != nil {
		extra += queuedMsg.quotaHandoff.prompt()
	}
	var cooling []string
	for _, candidate := range ch.Members {
		if candidate.Enabled && !h.store.quotaCooldown(candidate.ID).until.IsZero() {
			cooling = append(cooling, "@"+candidate.Label())
		}
	}
	if len(cooling) > 0 {
		extra += "\n[Availability] Quota exhausted. Do not assign work to: " + strings.Join(cooling, ", ") + ".\n"
	}
	// Knowledge is a compact retrieval hint, not a second history.
	// Keep legacy pins on cold starts; only meaningful fresh direct user
	// tasks can trigger related suggestions on a warm session. Handoff
	// agents do not repeatedly receive the same group index.
	if h.store != nil && ch.Collaboration.SharedChatEnabled() {
		freshUser := hop == 0 && queuedMsg != nil && (queuedMsg.SenderType == SenderUser || queuedMsg.SenderType == SenderExternal) && queuedMsg.ID == work.Trigger
		if includeRoster && hop == 0 || freshUser {
			query := ""
			if freshUser {
				query = queuedMsg.Text
			}
			if includeRoster && hop == 0 && query == "" {
				query = work.Task
			}
			if block := h.store.turnKnowledgePrompt(ch.ID, topicID, query, includeRoster && hop == 0, ch.Collaboration.SharedFilesEnabled()); block != "" {
				extra = block + extra
			}
		}
	}
	if scopeInfo, scopeErr := h.store.messageScope(topicID, memberID, ch.Collaboration, seq, len(filtered)); scopeErr == nil {
		extra += scopeInfo.promptNote(len(filtered))
	}
	// A cited message must be available even after the reader acknowledged it.
	if ch.Collaboration.SharedChatEnabled() && hop == 0 && queuedMsg != nil {
		cited := messageCitation.FindAllString(queuedMsg.Text, 4)
		if queuedMsg.SenderType == SenderUser && queuedMsg.TriggerID > 0 {
			cited = append(cited, fmt.Sprintf("#%d", queuedMsg.TriggerID))
		}
		for _, id := range cited {
			if strings.Contains(extra, "[Reference "+id+"]") {
				continue
			}
			present := false
			for _, m := range filtered {
				if id == fmt.Sprintf("#%d", m.ID) && !strings.HasSuffix(m.Text, "…") {
					present = true
					break
				}
			}
			if !present {
				if found, e := h.store.searchShared(topicID, id, ch.Collaboration); e == nil && found != "" {
					extra += "\n[Reference " + id + "]\n" + found
				}
			}
		}
	}
	if ch.Collaboration.SharedChatEnabled() && strings.HasPrefix(work.Task, "查阅 ") && hop > 0 && queuedMsg != nil && queuedMsg.SenderID == memberID {
		found, err := h.store.searchShared(topicID, strings.TrimPrefix(work.Task, "查阅 "), ch.Collaboration)
		if err != nil {
			h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
			return err
		}
		if found == "" {
			found = "No matches"
		}
		extra += "\n[Lookup results for reference only. Continue the user task.]\n" + found
	}
	var placeholder Message
	claim := h.acquireWorkspace(ctx, ch, topic, member, key, work.ReadOnly)
	if claim.err != nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, claim.err.Error())
		return claim.err
	}
	// Validate ownership under the same lock. The turn may have been
	// cancelled while the workspace was being resolved.
	h.mu.Lock()
	if h.live[key] != live || live.attempt != attempt {
		h.releaseWorkspaceOwnerLocked(claim.owner)
		h.mu.Unlock()
		return nil
	}
	live.workspaceOwner = claim.owner
	if reuseMsgID > 0 {
		placeholder = Message{ID: reuseMsgID, Status: MessageStreaming}
		// A retry keeps its card but may now run on a different agent.
		err = h.store.restartMessage(reuseMsgID, member)
	} else {
		placeholder, err = h.store.AppendMessage(Message{
			TriggerID:    work.Trigger,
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
	h.mu.Unlock()
	if err != nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
		return nil
	}

	// Resolve capabilities for duty matching without persisting the catalog.
	ch = h.withSkills(ch)
	member, _ = ch.MemberByID(member.ID)
	work.ID = placeholder.ID
	if includeRoster && topic.ParentMsgID > 0 && ch.Collaboration.SharedChatEnabled() {
		var parentMsg Message
		if pErr := h.store.db.QueryRow(`SELECT id,sender_type,sender_name,substr(text,1,601) FROM channel_messages
            WHERE id=? AND channel_id=? AND status='done'`+ch.Collaboration.historyFilter(), topic.ParentMsgID, channelID).Scan(&parentMsg.ID, &parentMsg.SenderType, &parentMsg.SenderName, &parentMsg.Text); pErr == nil {
			sender := strings.TrimSpace(parentMsg.SenderName)
			if sender == "" && parentMsg.SenderType == SenderUser {
				sender = "User"
			}
			snippet := strings.TrimSpace(parentMsg.Text)
			if r := []rune(snippet); len(r) > 600 {
				snippet = string(r[:600]) + "…"
			}
			ref := fmt.Sprintf("[Topic source] %s (#%d): %s", sender, parentMsg.ID, snippet)
			if strings.TrimSpace(extra) != "" {
				extra = ref + "\n" + extra
			} else {
				extra = ref
			}
		}
	}
	prompt := buildTurnPrompt(ch, topic, member, filtered, h.topicMemberStates(channelID, topicID, ch.Members), includeRoster, needTopicMeta, injectProtocol, extra)

	h.mu.Lock()
	if cur := h.live[key]; cur != live || cur.attempt != attempt || cur.state != MemberRunning {
		h.releaseWorkspaceOwnerLocked(claim.owner)
		if cur == live && live.workspaceOwner == claim.owner {
			live.workspaceOwner = ""
		}
		h.mu.Unlock()
		h.finalizeCancelledMessage(topicID, placeholder.ID)
		return nil
	} else {
		cur.activeMsgID = placeholder.ID
		if queuedMsg != nil && queuedMsg.quotaHandoff != nil {
			cur.deferred = append(cur.deferred, queuedMsg.quotaHandoff.deferred...)
		}
		cur.seq, cur.seen, cur.work, cur.started = seq, maxSeen, work, time.Now()
		cur.lastEventAt = cur.started
		cur.injectedRoster = rosterVer
		cur.injectedMember = member.ConfigVersion
		cur.sessionEndpoint = endpoint
		cur.sessionAgent = member.AgentKind
		cur.rewound = false
		cur.mcpInjected = true
		cur.injectedMCP = mcpAttached
		cur.scope = scope
		cur.hasActiveSession = true
		cur.effectiveWorkDir = claim.dir
		cur.worktreeBranch = claim.branch
	}
	h.mu.Unlock()

	if err := h.store.startWork(work); err != nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
		return err
	}
	h.notify(channelID, topicID)

	if h.driver == nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, "no agent driver attached")
		return nil
	}
	req := TurnRequest{Attempt: attempt,
		Channel:             ch,
		Topic:               topic,
		Member:              member,
		SessionKey:          key,
		ResumeSessionID:     resumeSessionID,
		ResumeContextEngine: resumeEngine,
		MessageID:           placeholder.ID,
		Prompt:              prompt,
		ResetSession:        reset,
		Images:              images,
		EffectiveWorkDir:    claim.dir,
		WorktreeBranch:      claim.branch,
		ReadOnly:            work.ReadOnly,
		Caller:              caller,
	}
	if !h.IsActiveAttempt(key, attempt) {
		return nil
	}
	var beforeTree string
	if snapper := h.getSnapshotter(); snapper != nil && !ch.IsCoordinator(member) && strings.TrimSpace(claim.dir) != "" {
		if tree := snapper.Capture(ctx, member.Remote, claim.dir); tree != "" {
			beforeTree = tree
			h.mu.Lock()
			if h.live[key] != live || live.attempt != attempt || live.activeMsgID != placeholder.ID {
				h.mu.Unlock()
				return nil
			}
			_ = h.store.SaveTurnSnapshot(TurnSnapshot{
				MessageID:  placeholder.ID,
				ChannelID:  channelID,
				TopicID:    topicID,
				MemberID:   member.ID,
				Remote:     member.Remote,
				WorkDir:    claim.dir,
				BeforeTree: tree,
				CreatedAt:  time.Now(),
			})
			h.mu.Unlock()
		}
	}
	auditDir := claim.dir
	if ch.IsCoordinator(member) {
		auditDir = ""
	}
	h.beginTurnAudit(ctx, key, attempt, placeholder.ID, channelID, topicID, member, auditDir, beforeTree, stage)
	if !h.IsActiveAttempt(key, attempt) {
		return nil
	}
	if err := h.driver.SendTurn(ctx, req); err != nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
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

func (h *Hub) newTriggerLocked(hop int, msg *Message, reuseMsgID int64) queuedTrigger {
	h.queueSeq++
	return queuedTrigger{id: fmt.Sprintf("q%d", h.queueSeq), hop: hop, msg: msg, reuseMsgID: reuseMsgID}
}

// enqueue returns whether a live driver turn must be interrupted.
func (m *memberLive) enqueue(item queuedTrigger, immediate bool) bool {
	if !immediate {
		m.queue = append(m.queue, item)
		return false
	}
	m.queue = append([]queuedTrigger{item}, m.queue...)
	m.interrupting = true
	return true
}

func (h *Hub) runQueued(ctx context.Context, channelID, topicID, memberID string, item queuedTrigger) {
	ctx = withCaller(context.Background(), item.caller)
	if err := h.triggerMemberWithMessage(ctx, channelID, topicID, memberID, item.hop, item.msg, false, item.reuseMsgID); err != nil {
		h.PostSystemNote(channelID, topicID, "队列消息发送失败："+err.Error())
	}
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
				interrupt = live.enqueue(item, true)
			} else {
				defer h.holdRunLocked(item.msg.scheduledRun())()
				defer h.holdStageLocked(item.stage)()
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
		h.runQueued(context.Background(), channelID, topicID, memberID, item)
	}
	if item.id != "" {
		h.notify(channelID, topicID)
	}
}

// RemoveQueued drops one queued follow-up and keeps its message from being
// replayed as part of a later delta.
func (h *Hub) RemoveQueued(channelID, topicID, memberID, itemID string) {
	defer h.refreshStages()
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	removed := false
	if live := h.live[key]; live != nil {
		for i, q := range live.queue {
			if q.id != itemID {
				continue
			}
			h.markStageOutcomeLocked(q.stage, "cancelled")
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
	defer h.refreshStages()
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	cleared := false
	if live := h.live[key]; live != nil && len(live.queue) > 0 {
		for _, q := range live.queue {
			h.markStageOutcomeLocked(q.stage, "cancelled")
		}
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
	_ = h.OnSessionIDWithEngine(channelID, topicID, memberID, sessionID, "")
}

// OnSessionIDWithEngine atomically persists the session binding and its context
// engine. Callers must stop the turn when it returns an error so the previous
// persisted binding stays authoritative across restarts.
func (h *Hub) OnSessionIDWithEngine(channelID, topicID, memberID, sessionID, engine string) error {
	if sessionID == "" {
		return nil
	}
	return h.store.UpdateTopicMemberSessionWithEngine(topicID, memberID, sessionID, engine)
}

// OnMemberNeedsInput marks (topic, member) as waiting for permission approval or elicitation.
func (h *Hub) OnMemberNeedsInput(channelID, topicID, memberID string, waiting bool) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	if m := h.live[key]; m != nil && m.activeMsgID != 0 {
		m.lastEventAt = time.Now()
		if waiting {
			m.state = MemberNeedsInput
		} else if m.state == MemberNeedsInput {
			m.state = MemberRunning
		}
	}
	h.mu.Unlock()
	h.refreshStages()
	h.emitEvent(ChangeEvent{Kind: ChangeMemberState, ChannelID: channelID, TopicID: topicID, MemberID: memberID})
}

// OnStreamText appends or replaces streaming assistant text for the active turn.
// SQLite writes are coalesced by a short timer while subscribers receive
// immediate in-memory delta events.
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
	titleGeneration := m.titleGeneration
	cleaned, autoTitle, autoKind, foundMeta := ExtractTopicMetaTag(rawText)
	cleaned, _, _ = acp.ExtractNextHint(cleaned, true)
	m.lastCleaned = cleaned
	m.lastEventAt = time.Now()
	h.scheduleStreamFlushLocked(key, m)
	h.mu.Unlock()

	if foundMeta {
		h.applyAgentTopicMeta(topicID, titleGeneration, autoTitle, autoKind)
	}

	h.emitEvent(ChangeEvent{
		Kind:      ChangeStreamDelta,
		ChannelID: channelID,
		TopicID:   topicID,
		MemberID:  memberID,
		MessageID: msgID,
		Text:      cleaned,
		Tools:     tools,
	})
}

// OnToolUpdate records or updates a tool call summary on the member's active message.
func (h *Hub) OnToolUpdate(channelID, topicID, memberID string, tool ToolSummary) {
	// ACP tool call IDs are provider-controlled. Never let an ordinary
	// tool occupy the reserved input-receipt namespace.
	if strings.HasPrefix(tool.CallID, "channel-input:") {
		return
	}
	h.onToolUpdate(channelID, topicID, memberID, "", tool, false)
}

// OnInputUpdate attaches an explicit interaction receipt to the exact active
// attempt, refusing a stale close or a duplicate reopening.
func (h *Hub) OnInputUpdate(channelID, topicID, memberID, attempt string, tool ToolSummary, closing bool) {
	// An old provider without attempt metadata may still show a pending
	// card, but must never be attributed to a possibly newer history turn.
	if attempt == "" || !strings.HasPrefix(tool.CallID, "channel-input:") || (!closing && !IsChannelInputTool(tool)) {
		return
	}
	h.onToolUpdate(channelID, topicID, memberID, attempt, tool, closing)
}

func (h *Hub) onToolUpdate(channelID, topicID, memberID, attempt string, tool ToolSummary, closing bool) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	m := h.live[key]
	if m == nil || m.activeMsgID == 0 || (attempt != "" && m.attempt != attempt) {
		h.mu.Unlock()
		return
	}
	updated := false
	if tool.CallID != "" {
		for i := range m.tools {
			if m.tools[i].CallID == tool.CallID {
				if IsChannelInputTool(m.tools[i]) {
					if !closing || (m.tools[i].Status != "pending" && m.tools[i].Status != "closed") {
						h.mu.Unlock()
						return
					}
					// Preserve the original prompt, kind and request time.
					previous := m.tools[i]
					previous.Status, previous.Output, previous.EndedMs = tool.Status, tool.Output, tool.EndedMs
					tool = previous
				}
				m.tools[i] = tool
				updated = true
				break
			}
		}
	}
	if !updated {
		if closing {
			h.mu.Unlock()
			return
		}
		m.tools = append(m.tools, tool)
	}
	msgID := m.activeMsgID
	rawText := m.streamText.String()
	tools := append([]ToolSummary(nil), m.tools...)
	titleGeneration := m.titleGeneration
	cleaned, autoTitle, autoKind, foundMeta := ExtractTopicMetaTag(rawText)
	cleaned, _, _ = acp.ExtractNextHint(cleaned, true)
	m.lastCleaned = cleaned
	m.lastEventAt = time.Now()
	h.scheduleStreamFlushLocked(key, m)
	h.mu.Unlock()

	if foundMeta {
		h.applyAgentTopicMeta(topicID, titleGeneration, autoTitle, autoKind)
	}

	h.emitEvent(ChangeEvent{
		Kind:      ChangeStreamDelta,
		ChannelID: channelID,
		TopicID:   topicID,
		MemberID:  memberID,
		MessageID: msgID,
		Text:      cleaned,
		Tools:     tools,
	})
}

func tailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// OnPlanUpdate keeps the live plan and a compact checkpoint for agent switches.
func (h *Hub) OnPlanUpdate(channelID, topicID, memberID string, plan []acp.PlanItem) {
	if len(plan) == 0 {
		return
	}
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	if m := h.live[key]; m != nil && m.activeMsgID != 0 {
		m.plan = append([]acp.PlanItem(nil), plan...)
		if checkpoint := handoffPlan(plan); checkpoint != m.work.HandoffPlan {
			m.work.HandoffPlan = checkpoint
			_ = h.store.startWork(m.work)
		}
		m.lastEventAt = time.Now()
	}
	h.mu.Unlock()
}

// OnThoughtUpdate stores a bounded UTF-8 tail of the active turn's latest thought text in memory.
func (h *Hub) OnThoughtUpdate(channelID, topicID, memberID, text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	if m := h.live[key]; m != nil && m.activeMsgID != 0 {
		m.lastThought = tailUTF8(trimmed, 2400)
		m.lastEventAt = time.Now()
	}
	h.mu.Unlock()
}

// RecordTurnContext freezes the provider's window reading on this attempt.
// A late status from a replaced session must never change a retried card.
func (h *Hub) RecordTurnContext(key, attempt string, usage *acp.TurnContext) {
	if usage == nil || usage.Size == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.live[key]; m != nil && m.activeMsgID != 0 && m.attempt == attempt {
		snapshot := *usage
		m.work.Context = &snapshot
	}
}

// OnTurnDone completes a member's active turn inside topicID, saves its final
// message, emits outbound adapter events, drains any queued self-triggers, and
// routes @mentions to downstream members within MaxAutoHops.
func (h *Hub) OnTurnDone(ctx context.Context, channelID, topicID, memberID, finalText string) {
	h.CompleteTurn(ctx, channelID, topicID, memberID, finalText, 0, nil)
}

// CompleteTurn records ACP-reported context growth and cost when available.
func (h *Hub) CompleteTurn(ctx context.Context, channelID, topicID, memberID, finalText string, tokens uint64, cost *acp.Cost) {
	h.CompleteAttempt(ctx, channelID, topicID, memberID, "", finalText, tokens, cost)
}

func (h *Hub) CompleteAttempt(ctx context.Context, channelID, topicID, memberID, expected, finalText string, tokens uint64, cost *acp.Cost) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	m := h.live[key]
	if m == nil || m.finishing || m.activeMsgID == 0 || (expected != "" && expected != m.attempt) {

		h.mu.Unlock()
		h.notify(channelID, topicID)
		return
	}
	attempt := m.attempt
	msgID := m.activeMsgID
	hop := m.activeHop

	if strings.TrimSpace(finalText) == "" {
		finalText = m.streamText.String()
	}
	if warning := quotaReplyError(finalText); warning != "" && !m.interrupting {
		h.mu.Unlock()
		h.failAttempt(channelID, topicID, memberID, attempt, warning, &finalText)
		return
	}
	titleGeneration := m.titleGeneration
	cleanedFinal, autoTitle, autoKind, foundMeta := ExtractTopicMetaTag(finalText)
	cleanedFinal, nextHint, foundHint := acp.ExtractNextHint(cleanedFinal, false)
	finalText = strings.TrimSpace(cleanedFinal)
	tools := append([]ToolSummary(nil), m.tools...)
	work, seq, seen := m.work, m.seq, m.seen
	work.Millis = time.Since(m.started).Milliseconds()
	work.Tokens, work.Cost, work.Tools = tokens, cost, len(tools)
	m.finishing = true
	snapDir, snapper := m.effectiveWorkDir, h.snapshotter
	coordinator := m.coordinator
	h.mu.Unlock()

	if foundMeta {
		h.applyAgentTopicMeta(topicID, titleGeneration, autoTitle, autoKind)
	}

	ch, err := h.store.GetChannel(channelID)
	if err != nil {
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
		return
	}
	self, ok := ch.MemberByID(memberID)
	if !ok {
		h.FailAttempt(channelID, topicID, memberID, attempt, "member removed")
		return
	}
	// Capture before releasing the active directory marker. Never hold the
	// hub or publication mutex during local Git or remote I/O.
	var afterTree string
	if snapper != nil && !coordinator && strings.TrimSpace(snapDir) != "" {
		afterTree = snapper.Capture(ctx, self.Remote, snapDir)
	}
	audit := h.captureTurnAudit(msgID, afterTree)
	ch = h.withSkills(ch)
	// Serialize deduplication and publication across parallel completions.
	h.finishMu.Lock()
	w, err := h.store.Workspace(topicID)
	if err != nil {
		h.finishMu.Unlock()
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
		return
	}
	h.mu.Lock()
	if h.live[key] != m || m.activeMsgID != msgID || m.attempt != attempt {
		h.mu.Unlock()
		h.finishMu.Unlock()
		return
	}
	turnCaller := cloneCaller(m.caller)
	interrupted := m.interrupting
	m.interrupting = false
	paused := h.paused[topicID]
	if ch.IsDM() {
		w.Mode = "direct"
	} else {
		w.Mode = ch.RelayMode(w.Mode)
	}
	var targets []Member
	if !interrupted {
		if paused || topicResolved(ch, topicID) {
			work.Stop = "暂停"
		}
		finalText, targets = w.interpret(ch, self, &work, finalText)
	}
	mentionHandles := make([]string, 0, len(targets))
	for _, t := range targets {
		mentionHandles = append(mentionHandles, t.Handle)
	}

	doneMsg := Message{
		Context:      work.Context,
		TriggerID:    work.Trigger,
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
	err = h.store.finishWork(doneMsg, work, seq, seen)
	if err != nil {
		h.mu.Unlock()
		h.finishMu.Unlock()
		h.FailAttempt(channelID, topicID, memberID, attempt, err.Error())
		return
	}
	if afterTree != "" {
		_ = h.store.UpdateTurnSnapshotAfter(msgID, afterTree)
	}
	doneMsg.cronRun = m.cronRun
	defer h.holdRunLocked(m.cronRun)()
	defer h.holdStageLocked(m.stage)()
	stopStreamFlushLocked(m)
	deferred := m.deferred
	m.deferred = nil
	m.activeMsgID = 0
	m.attempt = ""
	m.state = MemberIdle
	m.caller = nil
	m.streamText.Reset()
	m.lastCleaned = ""
	m.tools = nil
	m.plan = nil
	m.lastThought = ""
	m.lastEventAt = time.Time{}
	h.releaseMemberWorkspaceLocked(m)
	adapters := append([]ChannelAdapter(nil), h.adapters...)
	nextQueued := m.nextQueued(ch, topicID, memberID, w, paused, work)
	if nextQueued != nil {
		defer h.holdRunLocked(nextQueued.msg.scheduledRun())()
		defer h.holdStageLocked(nextQueued.stage)()
	}
	h.mu.Unlock()
	h.finishMu.Unlock()
	h.persistTurnAudit(msgID, audit, doneMsg.Status, tools, interrupted, finalText, work.Group)
	if !interrupted && len(targets) == 0 && len(deferred) == 0 {
		if foundHint && nextHint != "" {
			_ = h.store.UpdateTopicNextHint(topicID, nextHint)
		} else {
			_ = h.store.UpdateTopicNextHint(topicID, "")
		}
		h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: channelID, TopicID: topicID})
	}
	for _, adapter := range adapters {
		_ = adapter.Push(ctx, OutboundEvent{ChannelID: channelID, TopicID: topicID, Message: doneMsg})
	}
	if nextQueued != nil {
		h.runQueued(ctx, channelID, topicID, memberID, *nextQueued)
	}
	if work.Stop == "上限" {
		h.PostSystemNote(channelID, topicID, fmt.Sprintf("已达到本频道最大自动接力轮次（%d 轮），本次接力已停止。", ch.EffectiveMaxAutoHops()))
	}
	targetCtx := withCaller(ctx, turnCaller)
	for _, target := range targets {
		h.triggerMemberWith(targetCtx, channelID, topicID, target.ID, hop+1, &doneMsg, false)
	}
	if !interrupted && !paused && !topicResolved(ch, topicID) &&
		!(ch.Collaboration.DecisionPauseEnabled() && (work.Stop == "待决" || work.Stop == "阻塞" || w.stopped(work.Root))) {
		for _, d := range deferred {
			msgCopy := d.msg
			dCaller := cloneCaller(d.caller)
			if dCaller == nil {
				dCaller = turnCaller
			}
			h.triggerMemberWith(withCaller(ctx, dCaller), d.channelID, d.topicID, d.targetID, msgCopy.Hop+1, &msgCopy, false)
		}
	}
	reason := protocol.ReasonTurnComplete
	if interrupted {
		reason = protocol.ReasonTurnCancelled
	}
	h.notifyEvent(ChangeEvent{Kind: ChangeMessage, ChannelID: channelID, TopicID: topicID, MemberID: memberID, MessageID: msgID, Reason: reason})
}

// Recheck autonomous requests when a member turn exits its queue.
// Manual sends and explicit retries remain available while relay is paused.
func (m *memberLive) nextQueued(ch Channel, topicID, memberID string, w Workspace, paused bool, completed WorkTurn) *queuedTrigger {
	mode := ch.RelayMode(w.Mode)
	for len(m.queue) > 0 {
		q := m.queue[0]
		m.queue = m.queue[1:]
		if q.hop > 0 && q.reuseMsgID == 0 && q.msg != nil {
			source := w.Turn(q.msg.ID)
			if ch.Collaboration.DisableSharedFiles && fileAction(source.Action) || ch.Collaboration.DisableSharedChat && source.Member == memberID {
				continue
			}
			root := source.Root
			decisionStopped := ch.Collaboration.DecisionPauseEnabled() && (w.stopped(root) || (root == completed.Root && (completed.Stop == "待决" || completed.Stop == "阻塞")))
			if paused || topicResolved(ch, topicID) || mode == "direct" || mode == "once" && q.hop > 1 || q.hop > ch.EffectiveMaxAutoHops() || decisionStopped {
				continue
			}
		}
		return &q
	}
	return nil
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
	h.FailAttempt(channelID, topicID, memberID, "", errMsg)
}

func (h *Hub) FailAttempt(channelID, topicID, memberID, attempt, errMsg string) {
	h.failAttempt(channelID, topicID, memberID, attempt, errMsg, nil)
}

func (h *Hub) failAttempt(channelID, topicID, memberID, attempt, errMsg string, finalText *string) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	m := h.live[key]
	if m == nil || m.attempt == "" || (attempt != "" && attempt != m.attempt) {
		h.mu.Unlock()
		return
	}
	var msgID int64
	var partial string
	var failed WorkTurn
	var tools []ToolSummary

	msgID = m.activeMsgID
	failed = m.work
	failed.Status = MessageError
	failed.Millis = time.Since(m.started).Milliseconds()
	failed.Tools = len(m.tools)
	partial = m.streamText.String()
	interrupted := m.interrupting
	isQuota := quotaFailure(errMsg) && !interrupted
	if finalText != nil {
		partial = strings.TrimSpace(strings.TrimSuffix(*finalText, errMsg))
	}
	if isQuota {
		failed.Summary = dispatchFailureReason(errMsg)
	}
	var queued []queuedTrigger
	var deferred []deferredDispatch
	run := m.cronRun
	turnCaller := cloneCaller(m.caller)
	defer h.holdRunLocked(run)()
	defer h.holdStageLocked(m.stage)()
	failedStage := m.stage
	dir := m.effectiveWorkDir
	if isQuota {
		for _, q := range m.queue {
			defer h.holdRunLocked(q.msg.scheduledRun())()
			defer h.holdStageLocked(q.stage)()
		}
		h.store.setQuotaCooldown(memberID, errMsg)
		queued = append(queued, m.queue...)
		deferred = append(deferred, m.deferred...)
	}
	tools = append([]ToolSummary(nil), m.tools...)
	stopStreamFlushLocked(m)
	m.activeMsgID = 0
	m.attempt = ""
	m.state = MemberError
	m.caller = nil
	m.lastError = errMsg
	m.hasActiveSession = false
	m.lastCleaned = ""
	m.plan = nil
	m.lastThought = ""
	m.lastEventAt = time.Time{}
	var next *queuedTrigger
	if isQuota {
		markQueuedSkippedLocked(m, m.queue)
		m.queue = nil
	} else {
		// Stop the failed branch, but every owner follow-up is a separate
		// request. Leave later requests queued so their text stays isolated.
		kept := m.queue[:0]
		for _, q := range m.queue {
			if q.hop == 0 || q.reuseMsgID != 0 {
				kept = append(kept, q)
			} else {
				markQueuedSkippedLocked(m, []queuedTrigger{q})
			}
		}
		m.queue = kept
		if len(m.queue) > 0 {
			// The failed request remains retryable on its own card.
			if failed.Trigger != 0 {
				if m.skippedMsgIDs == nil {
					m.skippedMsgIDs = map[int64]bool{}
				}
				m.skippedMsgIDs[failed.Trigger] = true
			}
			q := m.queue[0]
			m.queue = m.queue[1:]
			next = &q
			defer h.holdRunLocked(q.msg.scheduledRun())()
			defer h.holdStageLocked(q.stage)()
		}
	}
	m.deferred = nil
	m.interrupting = false
	audit := h.takeTurnAudit(msgID)
	if audit == nil && !isQuota {
		h.markStageOutcomeLocked(failedStage, "error")
	}
	h.releaseMemberWorkspaceLocked(m)
	h.mu.Unlock()

	// A startup failure can precede creation of the normal reply card.
	if msgID == 0 && failed.Hop > 0 && failed.Trigger != 0 && !interrupted {
		card, err := h.store.AppendMessage(Message{ChannelID: channelID, TopicID: topicID, SenderType: SenderMember, SenderID: memberID, SenderName: failed.Author, TriggerID: failed.Trigger, Hop: failed.Hop, Status: MessageStreaming})
		if err == nil {
			msgID, failed.ID = card.ID, card.ID
		}
	}
	if msgID > 0 {
		_ = h.store.startWork(failed)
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
	if audit != nil {
		audit.capture("")
		h.persistTurnAudit(msgID, audit, MessageError, tools, true, partial, failed.Group)
	}
	if next != nil {
		h.runQueued(context.Background(), channelID, topicID, memberID, *next)
	}
	handedOff := false
	if isQuota {
		ch, chErr := h.store.GetChannel(channelID)
		topic, topicErr := h.store.GetTopic(topicID)
		if from, ok := ch.MemberByID(memberID); ok && chErr == nil && topicErr == nil {
			var msg *Message
			if msgID > 0 {
				msg = &Message{cronRun: run, ID: msgID, ChannelID: channelID, TopicID: topicID, SenderType: SenderMember, SenderID: memberID, SenderName: from.Label(), Status: MessageError, Text: partial, Hop: failed.Hop}
			}
			ctx := withCaller(context.Background(), turnCaller)
			handedOff = h.tryQuotaHandoff(ctx, ch, topic, from, failed, msg, msgID, dir, partial, tools, deferred)
			for _, q := range queued {
				h.runQueued(ctx, channelID, topicID, memberID, q)
			}
		}
		h.notifyReason(channelID, "", protocol.ReasonTurnFailed)
	}
	if isQuota && !handedOff && audit == nil {
		h.mu.Lock()
		h.markStageOutcomeLocked(failedStage, "error")
		h.mu.Unlock()
	}
	if !interrupted && !handedOff && msgID > 0 {
		h.returnDispatchFailure(channelID, topicID, failed, errMsg, run, turnCaller)
	}
	h.notifyEvent(ChangeEvent{Kind: ChangeMessage, ChannelID: channelID, TopicID: topicID, MemberID: memberID, MessageID: msgID, Reason: protocol.ReasonTurnFailed})
}

func (h *Hub) applyAgentTopicMeta(topicID, generation, title string, kind TopicKind) {
	if topicID == "" || generation == "" || !validAutoTopicTitle(title) {
		return
	}
	top, err := h.store.GetTopic(topicID)
	if err != nil || h.store.RequireExecutionOwner(top.ChannelID) != nil {
		return
	}
	if changed, err := h.store.adoptTopicAutoTitle(topicID, generation, title, kind); err == nil && changed {
		h.emitEvent(ChangeEvent{Kind: ChangeMeta, ChannelID: top.ChannelID, TopicID: topicID})
	}
}

func (h *Hub) emitEvent(ev ChangeEvent) {
	h.mu.Lock()
	onEvent := h.onEvent
	onChange := h.onChange
	h.mu.Unlock()
	if onEvent != nil {
		onEvent(ev)
		return
	}
	if onChange != nil && ev.Kind != ChangeStreamDelta {
		onChange(ev.ChannelID, ev.TopicID)
	}
}

func (h *Hub) notify(channelID, topicID string) {
	h.notifyReason(channelID, topicID, protocol.ReasonUserAction)
}

func (h *Hub) notifyReason(channelID, topicID string, reason protocol.EventReason) {
	kind := ChangeMessage
	if topicID == "" {
		kind = ChangeMeta
	}
	h.notifyEvent(ChangeEvent{Kind: kind, ChannelID: channelID, TopicID: topicID, Reason: reason})
}

func (h *Hub) notifyEvent(ev ChangeEvent) {
	h.mu.Lock()
	onEvent := h.onEvent
	onChange := h.onChange
	h.mu.Unlock()
	if onEvent != nil {
		onEvent(ev)
	}
	if onChange != nil {
		onChange(ev.ChannelID, ev.TopicID)
	}
}

// ExecutionPolicies is sent on every cold or warm turn to local and remote
// executors. Coordinator restrictions are intentionally independent of topic
// read-only mode so a lead can delegate write tasks to eligible specialists.
func (r TurnRequest) ExecutionPolicies() []policy.Rule {
	rules := CoordinatorPolicies(r.Channel, r.Member)
	if r.ReadOnly {
		rules = append(rules, ReadOnlyTurnPolicies(r.Member.Remote)...)
	}
	return rules
}

// ReadOnlyTurnPolicies returns hard prohibitions injected for a single
// read-only investigation turn so writes, builds, and installs are blocked.
func ReadOnlyTurnPolicies(remote string) []policy.Rule {
	return []policy.Rule{
		{Remote: remote, Deny: policy.CapWrite, Why: "本轮为只读排查，禁止修改文件"},
		{Remote: remote, Deny: policy.CapBuild, Why: "本轮为只读排查，禁止编译或测试"},
		{Remote: remote, Deny: policy.CapInstall, Why: "本轮为只读排查，禁止安装依赖"},
	}
}

// SetMemberMCPAttached records whether the member's backing ACP session
// successfully attached the codebay-channel MCP server.
func (h *Hub) SetMemberMCPAttached(channelID, topicID, memberID string, attached bool) {
	key := SessionKey(channelID, topicID, memberID)
	h.mu.Lock()
	m := h.live[key]
	if m == nil {
		m = &memberLive{state: MemberIdle, mcpAttached: attached}
		h.live[key] = m
	} else {
		m.mcpAttached = attached
	}
	h.mu.Unlock()
}

func (h *Hub) enqueueDeferredDispatch(channelID, topicID, memberID, targetID string, msg Message) {
	h.enqueueDeferredDispatchForTopic(channelID, topicID, topicID, memberID, targetID, msg)
}

func (h *Hub) enqueueDeferredDispatchForTopic(channelID, sourceTopicID, targetTopicID, memberID, targetID string, msg Message) {
	key := SessionKey(channelID, sourceTopicID, memberID)
	h.mu.Lock()
	if m := h.live[key]; m != nil && m.activeMsgID != 0 {
		m.deferred = append(m.deferred, deferredDispatch{
			channelID: channelID,
			topicID:   targetTopicID,
			targetID:  targetID,
			msg:       msg,
			caller:    cloneCaller(m.caller),
		})
	}
	h.mu.Unlock()
}
