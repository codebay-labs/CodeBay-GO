package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// channelMemberSession holds the app-side ACP session mirror and pending
// approval/elicitation state for one channel member inside one topic.
type channelMemberSession struct {
	channelID      string
	topicID        string
	memberID       string
	remote         string
	started        bool
	lastStatus     string
	turnRunning    bool
	entries        []acp.Entry
	turnBase       int
	request        *agentPendingRequest
	requestPending int
	elicit         *agentPendingElicitation
	elicitPending  int
	elicitDraft    map[string]string
	config         []acp.ConfigOption
	modes          []acp.ModeOption
	currentMode    string
	autoApprove    bool
	pendingPerm    *acpservice.PendingPermission
	// commands is what the agent itself says it can invoke. It is the
	// authoritative capability list: only the agent knows which skills its
	// plugins, project and settings actually resolve to.
	commands []acp.Command
}

// channelModeChoice is one selectable permission mode option for a member.
type channelModeChoice struct {
	ID   string
	Name string
}

// channelPendingApproval summarizes one pending permission/elicitation inside a topic.
type channelPendingApproval struct {
	ChannelID    string
	ChannelName  string
	TopicID      string
	TopicTitle   string
	MemberID     string
	MemberLabel  string
	Handle       string
	AgentKind    string
	Remote       string
	Request      *agentPendingRequest
	Elicit       *agentPendingElicitation
	ElicitDraft  map[string]string
	PendingCount int
}

// channelMessageNote is one structured collaboration note (evidence,
// conclusion, fact, etc.) extracted from a member message for display in the
// card footer popover instead of inline body text.
type channelMessageNote struct {
	Kind     string
	Text     string
	SourceID int64
}

// channelRenderedMsg caches the regex-stripped text, extracted notes, and
// mention-rewritten markdown for one channel message so frames never re-run
// regex/mention scans.
type channelRenderedMsg struct {
	rawText     string
	memberSig   string
	cleanText   string
	markdownSrc string
	notes       []channelMessageNote
	hasMarkdown bool
}

// channelsState owns the Channels mode's hub, cached view state, and dialogs.
type channelsState struct {
	updates        *ui.Signal[uint64]
	settingsPushed <-chan struct{}
	store          *channels.Store
	hub            *channels.Hub

	revision             uint64
	list                 []channels.Channel
	activeID             string
	activeTopicID        string
	draftTopicChannelID  string
	activeTopicByChannel map[string]string
	messages             map[string][]channels.Message // topicID -> messages
	collapsedProjects    map[string]bool
	collapsedChannels    map[string]bool
	showResolvedTopics   map[string]bool
	search               string
	drafts               map[string]*string           // topicID -> draft buffer
	draftMentions        map[string][]string          // topicID -> selected member IDs
	draftImages          map[string][]agentAttachment // topicID -> pending pictures
	channelThumbs        map[string]ui.ImageSource    // composer + card thumbnail decode cache
	mentionEsc           map[string]string            // topicID -> escaped draft
	mentionIdx           int
	refocus              bool
	expandedTools        map[int64]bool
	expandedToolItems    map[string]bool
	expandedCodeBlocks   map[string]bool // msgID:blockIndex -> code block fully expanded
	loaded               bool

	actMu   sync.Mutex
	actions map[string]pendingAction // topicID -> prepared hand-off awaiting one click

	// Prohibition editor.
	polModalOpen      bool
	polModalChannelID string
	polModalEditID    string
	polModalRemote    string
	polModalDeny      policy.Capability
	polModalMatch     string
	polModalWhy       string
	polModalReroute   string
	polModalErr       string

	// Acceptance editor.
	verModalOpen    bool
	verModalTopicID string
	verModalDone    string
	verModalCommand string
	verModalRemote  string
	verModalDir     string
	verModalErr     string

	dock           channelDockState
	expandedVerify map[string]bool // topicID -> verdict output expanded

	skills skillStore // what each member's machine can actually invoke

	// lists holds each topic's virtualized timeline state in the app: the
	// element's own state goes when the mode changes, which left the reader at
	// the top.
	lists          map[string]*listStateUI      // topicID -> virtualized timeline state
	msgRenderCache map[int64]channelRenderedMsg // msgID -> cached cleaned/mention text
	notePopMsgID   int64                        // message whose footer note popover is open
	notePopKind    string                       // active note kind filter in popover ("" = all)

	sessMu        sync.Mutex
	sessions      map[string]*channelMemberSession
	knownSessions map[string]bool // provider session IDs owned by any channel topic/member

	// Create / Edit channel modal.
	chModalOpen    bool
	chModalEditID  string
	chModalProject string
	chModalName    string
	chModalDesc    string
	chModalLeadID  string
	chModalMaxHops string
	chModalCollab  channels.Collaboration
	chModalErr     string

	// Create / Edit topic modal.
	topicModalOpen      bool
	topicModalChannelID string
	topicModalEditID    string
	topicModalTitle     string
	topicModalKind      channels.TopicKind
	topicModalDesc      string
	topicModalErr       string

	// Add / Edit member modal.
	memModalOpen                   bool
	memModalChannelID              string
	memModalEditID                 string
	memModalHandle                 string
	memModalDisplay                string
	memModalAgent                  string
	memModalModel                  string
	memModalMode                   string
	memberOptions                  memberOptionsState
	memModalRoleKind               channels.RoleKind
	memModalRoleCustom             string
	memModalKind                   channels.MemberKind
	memModalRemote                 string
	memModalWorkDir                string
	memModalRole                   string
	memModalPersona                string
	memModalSkills                 string
	memSkillMode                   channels.SkillMode
	memSkillsOpen, memAdvancedOpen bool
	memSkillSearch                 string
	memModalAutoApprove            bool
	memModalEnabled                bool
	memModalProjectPopover         bool
	memModalErr                    string
	memModalReuseNotice            string
	memModalTab                    int
	memModalAgentsHost             string
	memModalAgentsLoading          bool
	memModalAgentsErr              string
	memModalAgentInstalls          map[string]string
	memModalAgentNotice            string
	memModalAgentsSeq              int
	memModalAgentsTimer            *time.Timer
	memModalSkillOptions           []skillsapi.Skill
	memModalSkillsHost             string
	memModalSkillsLoading          bool
	memModalSkillsErr              string
	memModalSkillsSeq              int
	memModalSkillsTimer            *time.Timer

	// Delete confirmation modals.
	confirmDeleteID         string
	confirmDeleteName       string
	confirmDeleteTopicID    string
	confirmDeleteTopicTitle string
}

// appChannelDriver bridges channels.Hub to CodeBay's local and remote ACP daemons.
type appChannelDriver struct {
	app *App
}

func (a *App) initChannels() {
	a.initChannelsAt(paths.ChannelsDB())
}

func (a *App) initChannelsAt(dbPath string) {
	st := &channelsState{
		activeTopicByChannel: map[string]string{},
		messages:             map[string][]channels.Message{},
		collapsedProjects:    map[string]bool{},
		collapsedChannels:    map[string]bool{},
		showResolvedTopics:   map[string]bool{},
		drafts:               map[string]*string{},
		draftMentions:        map[string][]string{},
		draftImages:          map[string][]agentAttachment{},
		channelThumbs:        map[string]ui.ImageSource{},
		mentionEsc:           map[string]string{},
		expandedTools:        map[int64]bool{},
		expandedToolItems:    map[string]bool{},
		expandedCodeBlocks:   map[string]bool{},
		sessions:             map[string]*channelMemberSession{},
		knownSessions:        map[string]bool{},
	}
	if store, err := channels.Open(dbPath); err == nil {
		st.store = store
		if ids, err := store.ListKnownSessionIDs(); err == nil {
			st.knownSessions = ids
		}
		st.hub = channels.NewHub(store, &appChannelDriver{app: a}, func(channelID, topicID string) {
			a.post(func() {
				a.refreshChannelsCache(channelID, topicID)
			})
		})
		st.hub.SetSkillNotes(a.fillSkillNotes)
	}
	a.channels = st
}

func (a *App) closeChannels() {
	if a.channels == nil {
		return
	}
	a.channels.memberOptions.stop()
	a.channels.sessMu.Lock()
	keys := make([]struct {
		chID, topicID, memID string
	}, 0, len(a.channels.sessions))
	for _, s := range a.channels.sessions {
		if s.started {
			keys = append(keys, struct{ chID, topicID, memID string }{s.channelID, s.topicID, s.memberID})
		}
	}
	a.channels.sessMu.Unlock()
	drv := &appChannelDriver{app: a}
	for _, k := range keys {
		drv.CloseMember(k.chID, k.topicID, k.memID)
	}
	if a.channels.store != nil {
		// Keep the closed handle in place: async callbacks race with shutdown
		// and a closed *sql.DB fails queries safely, while a nil store panics.
		_ = a.channels.store.Close()
	}
}

// recordChannelSessionID remembers a provider session ID owned by a channel
// member both in memory and in channels.db so Agent views exclude it immediately.
func (a *App) recordChannelSessionID(sessionID string) {
	id := strings.TrimSpace(sessionID)
	if id == "" || a.channels == nil {
		return
	}
	st := a.channels
	st.sessMu.Lock()
	if st.knownSessions == nil {
		st.knownSessions = map[string]bool{}
	}
	already := st.knownSessions[id]
	st.knownSessions[id] = true
	store := st.store
	st.sessMu.Unlock()
	if !already && store != nil {
		_ = store.RecordKnownSessionID(id)
	}
}

// isChannelSessionID reports whether a provider or daemon session ID belongs to
// a Channels member rather than a standalone Agent session.
func (a *App) isChannelSessionID(sessionID string) bool {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return false
	}
	if strings.HasPrefix(id, "chan:") {
		return true
	}
	if a.channels == nil {
		return false
	}
	st := a.channels
	st.sessMu.Lock()
	ok := st.knownSessions[id]
	st.sessMu.Unlock()
	return ok
}

// isChannelSession reports whether an indexed AgentSession originated inside a
// Channel and should be hidden from standalone Agent session lists and search.
func (a *App) isChannelSession(s agentsession.AgentSession) bool {
	return a.isChannelSessionID(s.ID) || channels.IsChannelSessionTitle(s.Title)
}

// filterNonChannelSessions returns a slice containing only standalone Agent
// sessions, capped to limit when limit > 0.
func (a *App) filterNonChannelSessions(list []agentsession.AgentSession, limit int) []agentsession.AgentSession {
	if len(list) == 0 {
		return list
	}
	out := make([]agentsession.AgentSession, 0, len(list))
	for _, s := range list {
		if a.isChannelSession(s) {
			continue
		}
		out = append(out, s)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// channelKnownSessionIDList snapshots all known channel provider session IDs
// for passing to local and remote agent scans.
func (a *App) channelKnownSessionIDList() []string {
	if a.channels == nil {
		return nil
	}
	st := a.channels
	st.sessMu.Lock()
	if len(st.knownSessions) == 0 {
		st.sessMu.Unlock()
		return nil
	}
	out := make([]string, 0, len(st.knownSessions))
	for id := range st.knownSessions {
		out = append(out, id)
	}
	st.sessMu.Unlock()
	sort.Strings(out)
	return out
}

func (a *App) ensureChannelsLoaded() {
	if a.channels == nil {
		a.initChannels()
	}
	if a.channels.loaded {
		return
	}
	a.channels.loaded = true
	a.refreshChannelsCache("", "")
}

func (a *App) refreshChannelsCache(channelID, topicID string) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	list, err := st.store.ListChannels()
	if err != nil {
		return
	}
	st.list = list
	st.revision++
	a.notifyChannelsUI()
	defer func() {
		if st.updates != nil {
			st.updates.Set(st.revision)
		}
	}()
	if ids, err := st.store.ListKnownSessionIDs(); err == nil {
		st.sessMu.Lock()
		if st.knownSessions == nil {
			st.knownSessions = map[string]bool{}
		}
		for id := range ids {
			st.knownSessions[id] = true
		}
		st.sessMu.Unlock()
	}

	// Ensure activeID points to an existing channel.
	var activeCh *channels.Channel
	for i := range st.list {
		if st.list[i].ID == st.activeID {
			activeCh = &st.list[i]
			break
		}
	}
	if activeCh == nil {
		if len(st.list) > 0 {
			st.activeID = st.list[0].ID
			activeCh = &st.list[0]
		} else {
			st.activeID = ""
			st.activeTopicID = ""
		}
	}
	// Only scan skills for the active channel, and never cold-boot a detached
	// remote host just to refresh its folder skill catalog.
	if activeCh != nil {
		for _, m := range activeCh.Members {
			if !m.Enabled {
				continue
			}
			if m.Remote == "" || a.remoteBackendFor(m.Remote) != nil {
				a.scanMemberSkills(*activeCh, m, false)
			}
		}
	}

	// Ensure activeTopicID belongs to activeCh (unless composing a new draft topic).
	if activeCh != nil && st.draftTopicChannelID != activeCh.ID {
		if _, ok := activeCh.TopicByID(st.activeTopicID); !ok {
			if remembered := st.activeTopicByChannel[activeCh.ID]; remembered != "" {
				if _, ok := activeCh.TopicByID(remembered); ok {
					st.activeTopicID = remembered
				}
			}
		}
		if _, ok := activeCh.TopicByID(st.activeTopicID); !ok {
			if len(activeCh.Topics) > 0 {
				st.activeTopicID = activeCh.Topics[0].ID
			} else if tid, err := st.store.DefaultTopicID(activeCh.ID); err == nil {
				st.activeTopicID = tid
				if refreshed, err := st.store.GetChannel(activeCh.ID); err == nil {
					for i := range st.list {
						if st.list[i].ID == activeCh.ID {
							st.list[i] = refreshed
							break
						}
					}
				}
			}
		}
		if st.activeTopicID != "" {
			st.activeTopicByChannel[activeCh.ID] = st.activeTopicID
		}
	}

	targetTopic := topicID
	if targetTopic == "" && st.draftTopicChannelID == "" {
		targetTopic = st.activeTopicID
	}
	if targetTopic != "" && !isDraftTopicID(targetTopic) {
		if msgs, err := st.store.ListTopicMessages(targetTopic, 200); err == nil {
			if st.dock.workOpen && st.dock.topicID == targetTopic {
				old := st.messages[targetTopic]
				changed := len(old) != len(msgs)
				if !changed {
					for i, m := range msgs {
						if m.ID != old[i].ID || m.Status != old[i].Status {
							changed = true
							break
						}
					}
				}
				if changed {
					a.loadTopicWork(targetTopic)
				}
			}
			st.messages[targetTopic] = msgs
		}
	}
}

func (a *App) activeChannelID() string {
	if a.channels == nil {
		return ""
	}
	return a.channels.activeID
}

func (a *App) activeChannel() (channels.Channel, bool) {
	if a.channels == nil || a.channels.activeID == "" {
		return channels.Channel{}, false
	}
	for _, ch := range a.channels.list {
		if ch.ID == a.channels.activeID {
			return ch, true
		}
	}
	return channels.Channel{}, false
}

func draftTopicID(channelID string) string { return "draft:" + channelID }

func isDraftTopicID(topicID string) bool { return strings.HasPrefix(topicID, "draft:") }

// startNewTopicDraft opens a clean blank conversation for channelID without
// showing a modal form. The actual Topic is created and auto-titled/classified
// when the user sends the first message, and refined by the responding member.
func (a *App) startNewTopicDraft(channelID string) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.activeID = channelID
	st.draftTopicChannelID = channelID
	st.activeTopicID = ""
	st.collapsedChannels[channelID] = false
	st.mentionIdx = 0
	st.notePopMsgID = 0
	st.notePopKind = ""
	st.refocus = true
	a.refreshChannelsCache(channelID, "")
}

func (a *App) activeTopic() (channels.Channel, channels.Topic, bool) {
	ch, ok := a.activeChannel()
	if !ok {
		return channels.Channel{}, channels.Topic{}, false
	}
	if a.channels.draftTopicChannelID == ch.ID {
		return ch, channels.Topic{
			ID:        draftTopicID(ch.ID),
			ChannelID: ch.ID,
			Title:     t("新话题", "New Topic"),
			Kind:      channels.TopicGeneral,
			Status:    channels.TopicOpen,
		}, true
	}
	if a.channels.activeTopicID != "" {
		if top, ok := ch.TopicByID(a.channels.activeTopicID); ok {
			return ch, top, true
		}
	}
	if len(ch.Topics) > 0 {
		a.channels.activeTopicID = ch.Topics[0].ID
		return ch, ch.Topics[0], true
	}
	return ch, channels.Topic{}, false
}

func (a *App) selectChannel(channelID string) {
	if a.channels == nil {
		return
	}
	a.channels.activeID = channelID
	a.channels.draftTopicChannelID = ""
	a.channels.activeTopicID = a.channels.activeTopicByChannel[channelID]
	a.channels.mentionIdx = 0
	a.channels.notePopMsgID = 0
	a.channels.notePopKind = ""
	a.refreshChannelsCache(channelID, a.channels.activeTopicID)
}

func (a *App) selectTopic(channelID, topicID string) {
	if a.channels == nil {
		return
	}
	a.channels.activeID = channelID
	a.channels.draftTopicChannelID = ""
	a.channels.activeTopicID = topicID
	if a.channels.activeTopicByChannel == nil {
		a.channels.activeTopicByChannel = map[string]string{}
	}
	a.channels.activeTopicByChannel[channelID] = topicID
	a.channels.mentionIdx = 0
	a.channels.notePopMsgID = 0
	a.channels.notePopKind = ""
	a.refreshChannelsCache(channelID, topicID)
}

func (a *App) channelRunningCount() int {
	if a.channels == nil || a.channels.hub == nil {
		return 0
	}
	return a.channels.hub.RunningCount()
}

func (a *App) channelPendingApprovals() []channelPendingApproval {
	st := a.channels
	if st == nil {
		return nil
	}
	st.sessMu.Lock()
	defer st.sessMu.Unlock()
	var out []channelPendingApproval
	for _, s := range st.sessions {
		if s.request == nil && s.elicit == nil {
			continue
		}
		pending := s.requestPending + s.elicitPending
		if pending < 1 {
			pending = 1
		}
		item := channelPendingApproval{
			ChannelID:    s.channelID,
			TopicID:      s.topicID,
			MemberID:     s.memberID,
			Remote:       s.remote,
			Request:      s.request,
			Elicit:       s.elicit,
			ElicitDraft:  s.elicitDraft,
			PendingCount: pending,
		}
		for _, ch := range st.list {
			if ch.ID == s.channelID {
				item.ChannelName = ch.Name
				if top, ok := ch.TopicByID(s.topicID); ok {
					item.TopicTitle = top.Title
				}
				if mem, ok := ch.MemberByID(s.memberID); ok {
					item.MemberLabel = mem.Label()
					item.Handle = mem.Handle
					item.AgentKind = mem.AgentKind
				}
				break
			}
		}
		out = append(out, item)
	}
	return out
}

func (a *App) channelPendingApprovalCount() int {
	total := 0
	for _, item := range a.channelPendingApprovals() {
		if item.PendingCount > 0 {
			total += item.PendingCount
		} else {
			total++
		}
	}
	return total
}

func (a *App) channelApprovalsForTopic(channelID, topicID string) []channelPendingApproval {
	all := a.channelPendingApprovals()
	var out []channelPendingApproval
	for _, item := range all {
		if item.ChannelID == channelID && item.TopicID == topicID {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) channelApprovalsForChannel(channelID string) []channelPendingApproval {
	all := a.channelPendingApprovals()
	var out []channelPendingApproval
	for _, item := range all {
		if item.ChannelID == channelID {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) channelSession(channelID, topicID, memberID, remote string) *channelMemberSession {
	st := a.channels
	key := channels.SessionKey(channelID, topicID, memberID)
	st.sessMu.Lock()
	defer st.sessMu.Unlock()
	s := st.sessions[key]
	if s == nil {
		s = &channelMemberSession{
			channelID: channelID,
			topicID:   topicID,
			memberID:  memberID,
			remote:    remote,
		}
		st.sessions[key] = s
	} else if remote != "" {
		s.remote = remote
	}
	return s
}

func (a *App) channelClientForRemote(remote string) (*agentClient, *remoteBackend, error) {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		if a.agentRPC == nil {
			return nil, nil, fmt.Errorf("%s", t("本地后台服务未连接，无法启动本地成员。", "Local background service is not running."))
		}
		return a.agentRPC, nil, nil
	}
	b := a.remoteBackendFor(remote)
	if b == nil {
		var err error
		b, err = a.ensureRemoteBackend(remote)
		if err != nil {
			return nil, nil, fmt.Errorf(t("连接远端主机 %s 失败：%w", "Failed to connect remote host %s: %w"), remote, err)
		}
	}
	if b == nil || b.agent == nil {
		return nil, nil, fmt.Errorf(t("远端主机 %s 的 Agent 服务未就绪。", "Agent service on remote host %s is not ready."), remote)
	}
	return b.agent, b, nil
}

// SendTurn launches or reuses the member's topic-scoped ACP session on its
// configured local or remote daemon and dispatches the formatted group prompt.
func (d *appChannelDriver) SendTurn(_ context.Context, req channels.TurnRequest) error {
	a := d.app
	if req.ResumeSessionID != "" {
		a.recordChannelSessionID(req.ResumeSessionID)
	}
	hub := a.channels.hub
	sess := a.channelSession(req.Channel.ID, req.Topic.ID, req.Member.ID, req.Member.Remote)

	// Inline base64 rides the RPC to local and remote daemons alike; the daemon
	// falls back to a temp resource_link when the agent lacks image capability.
	atts := make([]map[string]any, 0, len(req.Images))
	for _, img := range req.Images {
		atts = append(atts, map[string]any{"mime_type": img.MimeType, "data": img.Data})
	}

	go func() {
		client, backend, err := a.channelClientForRemote(req.Member.Remote)
		if err != nil {
			if a.channels != nil && a.channels.hub != nil {
				a.channels.hub.OnTurnError(req.Channel.ID, req.Topic.ID, req.Member.ID, err.Error())
			}
			return
		}

		remote := req.Member.Remote
		client.mcp.Bind(req.SessionKey, func(t channelmcp.Ticket, c channelmcp.Call) channelmcp.Result { return hub.ChannelTool(remote, t, c) })
		if req.ResetSession {
			_ = client.callRPC(protocol.MethodAgentClose, map[string]any{"id": req.SessionKey, "replacing": true}, nil)
		} else {
			a.channels.sessMu.Lock()
			sess.turnBase = len(sess.entries)
			sess.turnRunning = false
			a.channels.sessMu.Unlock()

			var out map[string]any
			if err := client.callRPC(protocol.MethodAgentPrompt, map[string]any{
				"id":                  req.SessionKey,
				"text":                req.Prompt,
				"channel_turn":        req.MessageID,
				"attachments":         atts,
				"member_auto_approve": req.Member.AutoApprove,
			}, &out); err == nil {
				a.channels.sessMu.Lock()
				sess.started = true
				a.channels.sessMu.Unlock()
				return
			}
			_ = client.callRPC(protocol.MethodAgentClose, map[string]any{"id": req.SessionKey, "replacing": true}, nil)
		}

		agent, err := launch.Builtin(launch.Kind(req.Member.AgentKind))
		if err != nil {
			if a.channels != nil && a.channels.hub != nil {
				a.channels.hub.OnTurnError(req.Channel.ID, req.Topic.ID, req.Member.ID, err.Error())
			}
			return
		}
		synthProject := projects.Project{
			ID:     "ch:" + req.Channel.ID,
			Name:   req.Channel.ProjectKey,
			Path:   req.Member.WorkDir,
			Remote: req.Member.Remote,
		}
		settingsVal := a.agentSettingsFor(synthProject, string(agent.Kind))
		launchReq := a.launchRequest(agent, synthProject, req.Member.WorkDir)

		var argv []string
		if req.Member.Remote != "" {
			resolved, err := a.resolveRemoteACP(backend, launchReq)
			if err != nil {
				if a.channels != nil && a.channels.hub != nil {
					a.channels.hub.OnTurnError(req.Channel.ID, req.Topic.ID, req.Member.ID, err.Error())
				}
				return
			}
			argv = resolved
		} else {
			argv, err = agent.ACPCommand(settingsVal)
			if err != nil {
				if a.channels != nil && a.channels.hub != nil {
					a.channels.hub.OnTurnError(req.Channel.ID, req.Topic.ID, req.Member.ID, err.Error())
				}
				return
			}
		}

		a.channels.sessMu.Lock()
		sess.entries = nil
		sess.turnBase = 0
		sess.started = true
		sess.lastStatus = acpservice.StatusStarting
		sess.turnRunning = false
		sess.request = nil
		sess.elicit = nil
		a.channels.sessMu.Unlock()

		var initialPerm *acpservice.PendingPermission
		if req.Member.PermissionMode != "" {
			initialPerm = &acpservice.PendingPermission{Kind: "mode", Value: req.Member.PermissionMode}
		} else if pref, ok := a.loadPermissionPref(req.Member.Remote, string(agent.Kind)); ok && pref.Kind != "auto_approve" && !req.Member.AutoApprove {
			initialPerm = pref
		}

		params := map[string]any{
			"id":           req.SessionKey,
			"project_id":   synthProject.ID,
			"agent":        string(agent.Kind),
			"cwd":          req.Member.WorkDir,
			"argv":         argv,
			"title":        fmt.Sprintf("#%s / %s · %s", req.Channel.Name, req.Topic.Title, req.Member.Label()),
			"prompt":       req.Prompt,
			"channel_turn": req.MessageID,
			"attachments":  atts,
			"resume":       req.ResumeSessionID,
			"restore":      false,
			"auto_approve": req.Member.AutoApprove,
			"version":      "1",
		}
		if initialPerm != nil {
			params["initial_permission"] = initialPerm
		}
		if req.Member.Remote == "" {
			params["env"] = a.proxyEnvironment()
		}
		if req.Member.Model != "" {
			params["model"] = req.Member.Model
		}
		// The daemon on the executing machine enforces the channel's rules; the
		// window only sends the ones written for that machine.
		if rules := memberPolicies(req.Channel, req.Member); len(rules) > 0 {
			params["policies"] = rules
			params["policy_host"] = req.Member.Remote
		}
		var out map[string]any
		if err := client.callRPC(protocol.MethodAgentStart, params, &out); err != nil {
			a.channels.sessMu.Lock()
			sess.started = false
			a.channels.sessMu.Unlock()
			if a.channels != nil && a.channels.hub != nil {
				a.channels.hub.OnTurnError(req.Channel.ID, req.Topic.ID, req.Member.ID, err.Error())
			}
		}
	}()
	return nil
}

func (d *appChannelDriver) CancelMember(channelID, topicID, memberID string) {
	a := d.app
	go a.cancelChannelMemberRPC(channelID, topicID, memberID)
}

// InterruptMember cancels the member's turn synchronously so a promoted
// follow-up cannot race ahead of the cancel request.
func (d *appChannelDriver) InterruptMember(channelID, topicID, memberID string) {
	d.app.cancelChannelMemberRPC(channelID, topicID, memberID)
}

func (a *App) cancelChannelMemberRPC(channelID, topicID, memberID string) {
	if a.channels == nil {
		return
	}
	key := channels.SessionKey(channelID, topicID, memberID)
	a.channels.sessMu.Lock()
	sess := a.channels.sessions[key]
	remote := ""
	if sess != nil {
		remote = sess.remote
		sess.request = nil
		sess.elicit = nil
	}
	a.channels.sessMu.Unlock()

	client, _, err := a.channelClientForRemote(remote)
	if err != nil || client == nil {
		return
	}
	_ = client.callRPC(protocol.MethodAgentCancel, map[string]any{"id": key}, nil)
}

func (d *appChannelDriver) CloseMember(channelID, topicID, memberID string) {
	a := d.app
	if a.channels == nil {
		return
	}
	key := channels.SessionKey(channelID, topicID, memberID)
	a.channels.sessMu.Lock()
	sess := a.channels.sessions[key]
	remote := ""
	if sess != nil {
		remote = sess.remote
		delete(a.channels.sessions, key)
	}
	a.channels.sessMu.Unlock()

	go func() {
		client, _, err := a.channelClientForRemote(remote)
		if err != nil || client == nil {
			return
		}
		client.mcp.Bind(key, nil)
		_ = client.callRPC(protocol.MethodAgentClose, map[string]any{"id": key}, nil)
	}()
}

// channelApprove answers a pending permission request for one channel member in a topic.
func (a *App) channelApprove(channelID, topicID, memberID, optionID string) {
	st := a.channels
	if st == nil {
		return
	}
	key := channels.SessionKey(channelID, topicID, memberID)
	st.sessMu.Lock()
	sess := st.sessions[key]
	if sess == nil || sess.request == nil {
		st.sessMu.Unlock()
		return
	}
	reqID := sess.request.ID
	remote := sess.remote
	sess.request = nil
	if sess.requestPending > 0 {
		sess.requestPending--
	}
	st.sessMu.Unlock()

	if st.hub != nil && sess.requestPending == 0 && sess.elicit == nil {
		st.hub.OnMemberNeedsInput(channelID, topicID, memberID, false)
	}
	go func() {
		client, _, err := a.channelClientForRemote(remote)
		if err != nil || client == nil {
			return
		}
		_ = client.callRPC(protocol.MethodAgentApprove, map[string]any{
			"id": key, "request_id": reqID, "option_id": optionID,
		}, nil)
	}()
}

// channelElicitAnswer submits or declines an interactive elicitation from a channel member.
func (a *App) channelElicitAnswer(channelID, topicID, memberID, action string, content map[string]any) {
	st := a.channels
	if st == nil {
		return
	}
	key := channels.SessionKey(channelID, topicID, memberID)
	st.sessMu.Lock()
	sess := st.sessions[key]
	if sess == nil || sess.elicit == nil {
		st.sessMu.Unlock()
		return
	}
	reqID := sess.elicit.ID
	remote := sess.remote
	sess.elicit = nil
	if sess.elicitPending > 0 {
		sess.elicitPending--
	}
	sess.elicitDraft = nil
	st.sessMu.Unlock()

	if st.hub != nil && sess.elicitPending == 0 && sess.request == nil {
		st.hub.OnMemberNeedsInput(channelID, topicID, memberID, false)
	}
	go func() {
		client, _, err := a.channelClientForRemote(remote)
		if err != nil || client == nil {
			return
		}
		_ = client.callRPC(protocol.MethodAgentElicit, map[string]any{
			"id": key, "request_id": reqID, "action": action, "content": content,
		}, nil)
	}()
}

// eventSessionID peeks the "id" field of an agent protocol event payload.
func eventSessionID(ev protocol.Event) string {
	var head struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(ev.Payload, &head) != nil {
		return ""
	}
	return head.ID
}

// applyChannelAgentEvent handles ACP daemon events belonging to channel members
// (session IDs with prefix "chan:<channelID>:<topicID>:<memberID>").
func (a *App) applyChannelAgentEvent(ev protocol.Event) bool {
	id := eventSessionID(ev)
	if !strings.HasPrefix(id, "chan:") {
		return false
	}
	if strings.HasPrefix(id, "chan:options-") {
		a.memberOptionsEvent(id, ev)
		return true
	}
	chID, topicID, memID, ok := channels.ParseSessionKey(id)
	if !ok {
		// Swallow legacy/unparseable chan: events so they never pollute Agent tabs.
		return true
	}
	st := a.channels
	if st == nil || st.hub == nil {
		return true
	}
	sess := a.channelSession(chID, topicID, memID, "")

	switch ev.Type {
	case protocol.EventAgentSnapshot:
		var e acpservice.SnapshotEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return true
		}
		st.sessMu.Lock()
		sess.entries = append([]acp.Entry(nil), e.Entries...)
		sess.turnBase = len(sess.entries)
		st.sessMu.Unlock()

	case protocol.EventAgentEntry:
		var e acpservice.EntryEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return true
		}
		st.sessMu.Lock()
		for len(sess.entries) <= e.Index {
			sess.entries = append(sess.entries, acp.Entry{})
		}
		sess.entries[e.Index] = e.Entry
		if e.Entry.Kind == acp.EntryUser {
			sess.turnBase = e.Index + 1
			sess.turnRunning = true
		} else if e.Index >= sess.turnBase && (e.Entry.Kind == acp.EntryAgent || e.Entry.Kind == acp.EntryTool) {
			sess.turnRunning = true
		}
		text := collectTurnAgentText(sess.entries, sess.turnBase)
		var toolUpdate *channels.ToolSummary
		if e.Index >= sess.turnBase && e.Entry.Kind == acp.EntryTool && e.Entry.Tool != nil {
			tool := e.Entry.Tool
			cmd := strings.TrimSpace(tool.Command)
			title := strings.TrimSpace(tool.Title)
			// Some agents (e.g. OpenCode) put multi-line shell scripts in Title
			// instead of Command: treat that as Command so the row shows a crisp
			// single-line headline and the drawer holds the full script.
			if cmd == "" && (tool.Kind == "execute" || strings.Contains(title, "\n")) {
				cmd = title
			}
			detail := cmd
			if detail == "" && len(tool.Locations) > 0 {
				detail = tool.Locations[0]
			}
			name := title
			if name == "" {
				name = tool.Kind
			}
			output := tool.Output
			if len(output) > 32*1024 {
				output = output[len(output)-32*1024:]
			}
			toolUpdate = &channels.ToolSummary{
				CallID:    tool.ID,
				Name:      name,
				Kind:      tool.Kind,
				Status:    tool.Status,
				Detail:    detail,
				Command:   cmd,
				Output:    output,
				StartedMs: tool.StartedMs,
				EndedMs:   tool.EndedMs,
			}
		}
		st.sessMu.Unlock()

		if toolUpdate != nil {
			st.hub.OnToolUpdate(chID, topicID, memID, *toolUpdate)
		}
		if e.Entry.Kind == acp.EntryAgent && text != "" {
			st.hub.OnStreamText(chID, topicID, memID, text, true)
		}

	case protocol.EventAgentAppend:
		var e acpservice.AppendEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return true
		}
		st.sessMu.Lock()
		if e.Index >= 0 && e.Index < len(sess.entries) {
			sess.entries[e.Index].Text += e.Text
		}
		var text string
		isAgent := e.Index >= sess.turnBase && e.Index < len(sess.entries) && sess.entries[e.Index].Kind == acp.EntryAgent
		if isAgent {
			text = collectTurnAgentText(sess.entries, sess.turnBase)
		}
		st.sessMu.Unlock()

		if isAgent {
			st.hub.OnStreamText(chID, topicID, memID, text, true)
		}

	case protocol.EventAgentPolicy:
		e, ok := policyEventFrom(ev.Payload)
		if !ok {
			return true
		}
		a.applyPolicyEvent(chID, topicID, memID, e)
		return true

	case protocol.EventAgentStatus:
		var e acpservice.StatusEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return true
		}
		if e.SessionID != "" {
			a.recordChannelSessionID(e.SessionID)
			st.hub.OnSessionID(chID, topicID, memID, e.SessionID)
		}
		switch e.Status {
		case acpservice.StatusStarting:
			st.sessMu.Lock()
			sess.lastStatus = e.Status
			st.sessMu.Unlock()
		case acpservice.StatusRunning, acpservice.StatusNeedsInput:
			st.sessMu.Lock()
			answered := e.Status == acpservice.StatusRunning && (sess.request != nil || sess.lastStatus == acpservice.StatusNeedsInput)
			sess.lastStatus = e.Status
			sess.started = true
			sess.turnRunning = true
			if answered {
				sess.request = nil
				sess.requestPending = 0
			}
			waiting := sess.elicit != nil
			st.sessMu.Unlock()
			if answered && !waiting {
				st.hub.OnMemberNeedsInput(chID, topicID, memID, false)
			}
		case acpservice.StatusReady:
			st.sessMu.Lock()
			prev := sess.lastStatus
			sess.lastStatus = e.Status
			wasRunning := sess.turnRunning || prev == acpservice.StatusRunning || prev == acpservice.StatusNeedsInput
			if !wasRunning {
				st.sessMu.Unlock()
				return true
			}
			sess.turnRunning = false
			sess.request = nil
			sess.requestPending = 0
			sess.elicit = nil
			sess.elicitPending = 0
			finalText := collectTurnAgentText(sess.entries, sess.turnBase)
			var tokens uint64
			var cost *acp.Cost
			for i := max(0, sess.turnBase); i < len(sess.entries); i++ {
				if entry := sess.entries[i]; entry.Kind == acp.EntryAgent && (entry.Tokens > 0 || entry.Cost != nil) {
					tokens, cost = entry.Tokens, entry.Cost
				}
			}
			turnErr := strings.TrimSpace(e.Error)
			if turnErr == "" && finalText == "" {
				turnErr = collectTurnErrorText(sess.entries, sess.turnBase)
			}
			st.sessMu.Unlock()
			if turnErr != "" && finalText == "" {
				st.hub.OnTurnError(chID, topicID, memID, turnErr)
			} else {
				st.hub.CompleteTurn(context.Background(), chID, topicID, memID, finalText, tokens, cost)
				// The claim is now testable: let the machine that owns the
				// toolchain decide whether the topic is done.
				a.maybeVerifyAfterTurn(chID, topicID, memID)
			}
		case acpservice.StatusFailed:
			st.sessMu.Lock()
			sess.started = false
			sess.lastStatus = e.Status
			sess.turnRunning = false
			sess.request = nil
			sess.requestPending = 0
			sess.elicit = nil
			sess.elicitPending = 0
			st.sessMu.Unlock()
			errMsg := e.Error
			if errMsg == "" {
				errMsg = t("成员会话异常终止", "Member session failed")
			}
			st.hub.OnTurnError(chID, topicID, memID, errMsg)
		}

	case protocol.EventAgentMeta:
		var e acpservice.MetaEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return true
		}
		st.sessMu.Lock()
		sess.started = true
		if len(e.Config) > 0 {
			sess.config = e.Config
		}
		if len(e.Modes) > 0 {
			sess.modes = e.Modes
		}
		if e.CurrentMode != "" {
			sess.currentMode = e.CurrentMode
		}
		if len(e.Commands) > 0 {
			sess.commands = e.Commands
		}
		sess.autoApprove = e.AutoApprove
		sess.pendingPerm = e.PendingPermission
		st.sessMu.Unlock()

	case protocol.EventAgentRequest:
		var e acpservice.RequestEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return true
		}
		st.sessMu.Lock()
		sess.started = true
		sess.request = &agentPendingRequest{ID: e.RequestID, Request: e.Request}
		sess.requestPending = max(1, e.Pending)
		st.sessMu.Unlock()
		st.hub.OnMemberNeedsInput(chID, topicID, memID, true)
		a.notifyChannelApproval(chID, topicID, memID, e.RequestID, agentApprovalSummary(e.Request))

	case protocol.EventAgentElicit:
		var e acpservice.ElicitEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return true
		}
		st.sessMu.Lock()
		sess.elicit = &agentPendingElicitation{ID: e.RequestID, Request: e.Request}
		sess.elicitPending = max(1, e.Pending)
		sess.elicitDraft = map[string]string{}
		st.sessMu.Unlock()
		st.hub.OnMemberNeedsInput(chID, topicID, memID, true)
		a.notifyChannelApproval(chID, topicID, memID, e.RequestID, agentElicitSummary(e.Request))

	case protocol.EventAgentExit:
		var e acpservice.ExitEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return true
		}
		st.sessMu.Lock()
		sess.started = false
		sess.request = nil
		sess.requestPending = 0
		sess.elicit = nil
		sess.elicitPending = 0
		st.sessMu.Unlock()
		rt := st.hub.MemberStatus(chID, topicID, memID)
		if rt.State == channels.MemberRunning || rt.State == channels.MemberNeedsInput {
			st.hub.OnTurnError(chID, topicID, memID, fmt.Sprintf(t("进程退出（退出码 %d）", "Process exited (code %d)"), e.Code))
		}
	}
	return true
}

func collectTurnAgentText(entries []acp.Entry, turnBase int) string {
	if turnBase < 0 {
		turnBase = 0
	}
	var parts []string
	for i := turnBase; i < len(entries); i++ {
		if entries[i].Kind == acp.EntryAgent {
			if s := strings.TrimSpace(entries[i].Text); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func collectTurnErrorText(entries []acp.Entry, turnBase int) string {
	if turnBase < 0 {
		turnBase = 0
	}
	var parts []string
	for i := turnBase; i < len(entries); i++ {
		if entries[i].Kind == acp.EntryError {
			if s := strings.TrimSpace(entries[i].Text); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func (a *App) notifyChannelApproval(chID, topicID, memID string, reqID int64, body string) {
	if a.isWindowForeground() && a.mode() == workspace.Channels && a.activeChannelID() == chID && a.channels != nil && a.channels.activeTopicID == topicID {
		return
	}
	enabled, _, _ := a.notifications()
	if !enabled {
		return
	}
	if !a.markNotifiedOnce(fmt.Sprintf("chan:%s:%s:%s:%d", chID, topicID, memID, reqID)) {
		return
	}

	chName, topicTitle, memName := chID, "", memID
	if a.channels != nil {
		for _, ch := range a.channels.list {
			if ch.ID == chID {
				chName = ch.Name
				if top, ok := ch.TopicByID(topicID); ok {
					topicTitle = top.Title
				}
				if m, ok := ch.MemberByID(memID); ok {
					memName = m.Label()
				}
				break
			}
		}
	}
	title := fmt.Sprintf(t("频道需要审批：#%s", "Channel approval needed: #%s"), chName)
	if topicTitle != "" {
		title = fmt.Sprintf(t("频道需要审批：#%s / %s", "Channel approval needed: #%s / %s"), chName, topicTitle)
	}
	a.notifyDetailed(title, memName, body, "", true)
}

// channelSetMemberAutoApprove persists a member's AutoApprove toggle and pushes
// the change immediately to every live ACP session of that member across topics.
func (a *App) channelSetMemberAutoApprove(chID string, m channels.Member, enabled bool) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	old := m
	m.AutoApprove = enabled
	updated, _, err := st.store.UpdateMember(m)
	if err != nil {
		a.err = err.Error()
		return
	}
	a.pushMemberSettings(old, updated)
	a.refreshChannelsCache(chID, st.activeTopicID)
}

// channelSetMemberEnabled toggles a member's Enabled state directly from the
// sidebar. Disabling a member immediately cancels any active or queued turns
// across topics and strips the member from pending draft @mentions.
func (a *App) channelSetMemberEnabled(chID string, m channels.Member, enabled bool) {
	st := a.channels
	if st == nil || st.store == nil || m.Enabled == enabled {
		return
	}
	m.Enabled = enabled
	updated, _, err := st.store.UpdateMember(m)
	if err != nil {
		a.err = err.Error()
		return
	}
	if !updated.Enabled {
		if st.hub != nil {
			st.hub.CancelMemberAllTopics(chID, updated.ID)
		}
		a.removeMemberFromAllDraftMentions(updated.ID)
	}
	a.refreshChannelsCache(chID, st.activeTopicID)
}

func (a *App) removeMemberFromAllDraftMentions(memberID string) {
	if a.channels == nil || memberID == "" {
		return
	}
	for topicID, ids := range a.channels.draftMentions {
		if len(ids) == 0 {
			continue
		}
		out := ids[:0]
		for _, id := range ids {
			if id != memberID {
				out = append(out, id)
			}
		}
		a.channels.draftMentions[topicID] = out
	}
}

// channelMemberModeOptions returns the live permission mode choices advertised
// by the member's ACP session in topicID (either via configOptions or modes).
func (a *App) channelMemberModeOptions(chID, topicID, memID string) (configID, current string, choices []channelModeChoice, pendingValue string) {
	st := a.channels
	if st == nil {
		return "", "", nil, ""
	}
	key := channels.SessionKey(chID, topicID, memID)
	st.sessMu.Lock()
	defer st.sessMu.Unlock()
	s := st.sessions[key]
	if s == nil {
		return "", "", nil, ""
	}
	if s.pendingPerm != nil && (s.pendingPerm.Kind == "config" || s.pendingPerm.Kind == "mode") {
		pendingValue = s.pendingPerm.Value
	}
	configID, current, choices = memberModeChoices(s.config, s.modes, s.currentMode)
	return
}

func memberModeChoices(config []acp.ConfigOption, modes []acp.ModeOption, currentMode string) (string, string, []channelModeChoice) {
	for _, opt := range config {
		if (opt.Category == "mode" || opt.ID == "mode") && len(opt.Options) > 0 {
			out := make([]channelModeChoice, 0, len(opt.Options))
			for _, v := range opt.Options {
				name := permissionModeLabel(v.Value, v.Name)
				out = append(out, channelModeChoice{ID: v.Value, Name: name})
			}
			return opt.ID, opt.CurrentValue, out
		}
	}
	if len(modes) > 0 {
		out := make([]channelModeChoice, 0, len(modes))
		for _, m := range modes {
			name := permissionModeLabel(m.ID, m.Name)
			out = append(out, channelModeChoice{ID: m.ID, Name: name})
		}
		return "mode", currentMode, out
	}
	return "", "", nil
}

// channelQuickApproveActive answers the first pending permission request in
// the active topic using keyboard shortcuts ("allow_once", "allow_always", or
// "reject"). Returns true if a pending request was handled.
func (a *App) channelQuickApproveActive(action string) bool {
	if a.mode() != workspace.Channels {
		return false
	}
	ch, top, ok := a.activeTopic()
	if !ok {
		return false
	}
	items := a.channelApprovalsForTopic(ch.ID, top.ID)
	for _, it := range items {
		if it.Request == nil {
			continue
		}
		optID, found := pickChannelPermissionOption(it.Request.Request.Options, action)
		if !found {
			return false
		}
		a.channelApprove(it.ChannelID, it.TopicID, it.MemberID, optID)
		return true
	}
	return false
}

func pickChannelPermissionOption(options []acp.PermissionOption, action string) (string, bool) {
	if len(options) == 0 {
		switch action {
		case "allow_once":
			return "allow_once", true
		case "allow_always":
			return "allow_always", true
		case "reject":
			return "", true
		default:
			return "", false
		}
	}
	switch action {
	case "allow_once":
		for _, o := range options {
			if strings.EqualFold(o.Kind, "allow_once") {
				return o.OptionID, true
			}
		}
		for _, o := range options {
			if strings.Contains(strings.ToLower(o.Kind), "allow") {
				return o.OptionID, true
			}
		}
		return "", false
	case "allow_always":
		for _, o := range options {
			if strings.EqualFold(o.Kind, "allow_always") {
				return o.OptionID, true
			}
		}
		return "", false
	case "reject":
		for _, o := range options {
			if strings.EqualFold(o.Kind, "reject_once") {
				return o.OptionID, true
			}
		}
		for _, o := range options {
			if strings.Contains(strings.ToLower(o.Kind), "reject") || strings.Contains(strings.ToLower(o.Kind), "deny") {
				return o.OptionID, true
			}
		}
		return "", true
	}
	return "", false
}
