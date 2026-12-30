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
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// channelMemberSession holds the app-side ACP session mirror and pending
// approval/elicitation state for one channel member inside one topic.
type channelMemberSession struct {
	attempt        string
	channelID      string
	topicID        string
	memberID       string
	agentKind      string
	remote         string
	cwd            string
	started        bool
	billionContext bool
	lastStatus     string
	lastError      string
	sessionID      string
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
	usageUsed      uint64
	usageSize      uint64
	usageCost      *acp.Cost
	compactions    int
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

// Cache cleaned text and mention markup between frames.
type channelRenderedMsg struct {
	rawText     string
	memberSig   string
	cleanText   string
	markdownSrc string
	hasMarkdown bool
}

type channelTopicRuntimeSnapshot struct {
	Paused  bool                              `json:"paused"`
	Members map[string]channels.MemberRuntime `json:"members"`
}

type channelRuntimeSnapshot struct {
	RunningCount int                                    `json:"running_count"`
	Topics       map[string]channelTopicRuntimeSnapshot `json:"topics"`
}

type channelStreamSignals struct {
	text     *ui.Signal[string]
	hasBody  *ui.Signal[bool]
	done     *ui.Signal[bool]
	toolsRev *ui.Signal[uint64]
	toolsSig string
	postsRev *ui.Signal[uint64]
	postsSig string
}

// channelsState owns the Channels mode's cached view state and dialogs. All
// channel data lives in the daemon; this struct never opens a local store or hub.
type channelsState struct {
	pendingByTopic  map[string]int
	savedMessages   map[int64]bool
	edit            *channelEdit
	sideDialog      *channelSideDialog
	updates         *ui.Signal[uint64]
	daemonMethods   map[string]bool
	daemonSideQuery bool // true when connected daemon registers channels.side.* RPCs
	daemonRuntime   channelRuntimeSnapshot
	runtimeFetching bool

	// Reactive timeline state keeps ui.List and streaming markdown views mounted.
	shellSig       *ui.Signal[channelTimelineShellKey]
	rowListRev     *ui.Signal[uint64]
	rowListEntries []channelListEntry
	rowListTopic   string
	currentRows    map[int64]channelDisplayRow
	streamSigs     map[int64]*channelStreamSignals

	revision             uint64
	list                 []channels.Channel
	activeID             string
	activeTopicID        string
	draftTopicChannelID  string
	activeTopicByChannel map[string]string
	profiles             []channels.MemberProfile
	knowledgeByChannel   map[string][]channels.KnowledgeItem
	artifactsByTopic     map[string][]channels.Artifact
	quotedMsgs           map[string]map[int64]channels.Message
	quotedFetching       map[string]bool
	quotedMissing        map[string]bool
	parentMsgs           map[int64]channels.Message
	parentFetching       map[int64]bool
	parentMissing        map[int64]bool
	biliHistory          map[int64]biliHistoryItem
	messages             map[string][]channels.Message // topicID -> messages
	collapsedProjects    map[string]bool
	collapsedChannels    map[string]bool
	showResolvedTopics   map[string]bool
	search               string
	sidebarFilter        string                                      // "" / "group" / "dm" / "topic"
	pinnedGridCollapsed  bool                                        // collapse top Feishu pinned/quick avatar grid
	threadTopicID        string                                      // topic currently open in right slide-over drawer
	threadSummaries      map[string]map[int64]channels.ThreadSummary // channelID -> parentMsgID -> summary
	channelPreviews      map[string]channels.ChannelPreview          // channelID -> latest non-system message
	topicPreviews        map[string]channels.TopicPreview            // topicID -> latest non-system message
	profilesModalOpen    bool
	profilesModalQuery   string
	dmCreateErr          string
	drafts               map[string]*string // topicID -> draft buffer
	draftEditor          *ui.TextAreaElement
	draftEditorTopic     string
	draftMentions        map[string][]string          // topicID -> selected member IDs
	draftImages          map[string][]agentAttachment // topicID -> pending pictures
	channelThumbs        map[string]ui.ImageSource    // composer + card thumbnail decode cache
	mentionEsc           map[string]string            // topicID -> escaped draft
	dismissedNextHint    map[string]string            // topicID -> dismissed next-step hint
	mentionIdx           int
	refocus              bool
	expandedTools        map[int64]bool
	expandedToolItems    map[string]bool
	expandedToolPhases   map[string]bool
	toolScrolls          map[int64]*ui.ScrollState
	expandedCodeBlocks   map[string]bool // msgID:blockIndex -> code block fully expanded
	findOpen             bool
	findQuery            string
	findLastQuery        string
	findTopicID          string
	findMatches          []int64
	findIdx              int
	findFocusSeq         uint64
	findHighlight        bool
	findCacheRev         uint64
	findHLSig            *ui.Signal[channelFindHighlightState]
	findHLSlotsDirty     bool
	loaded               bool
	cronOpen             bool
	cron                 cronUIState
	botDir               botDirUIState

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
	postPopMsgID   int64                        // message whose folded MCP process popover is open
	filePopMsgID   int64                        // message whose folded shared files popover is open
	history        channelHistory
	older          map[string]bool
	quotes         map[string]channelQuote
	scrollTarget   int64
	highlightMsgID int64 // message briefly highlighted after reference jump

	sessMu           sync.Mutex
	rpcTail          map[string]chan struct{}
	sessions         map[string]*channelMemberSession
	knownSessions    map[string]bool // provider session IDs owned by any channel topic/member
	memberResets     map[string]int  // topicID:memberID -> session reset count
	memberSync       map[string]map[string]channels.TopicMemberSync
	topicPubLatest   map[string]int64
	streamMu         sync.Mutex
	streamFrameTimer *time.Timer
	pendingDeltas    map[string]channels.ChangeEvent

	// Create / Edit channel modal.
	chModalOpen        bool
	chModalEditID      string
	chModalAvatar      string
	chModalAvatarReq   int
	chModalAvatarOpen  bool
	chModalTab         int
	chModalScroll      map[int]*ui.ScrollState
	chModalProject     string
	chModalName        string
	chModalDesc        string
	chModalLeadID      string
	chModalMaxHops     string
	chModalIsolation   channels.IsolationMode
	chModalCollab      channels.Collaboration
	chModalErr         string
	chRouteAddOpen     bool
	chRouteAddName     string
	chRouteDescription string
	chRouteKeywords    string
	chRouteError       string
	chRouteEditing     int

	// Create / Edit topic modal.
	topicModalOpen      bool
	topicModalChannelID string
	topicModalEditID    string
	topicModalTitle     string
	topicModalKind      channels.TopicKind
	topicModalDesc      string
	topicModalIsolation channels.IsolationMode
	topicModalOverrides map[string]string
	topicModalErr       string

	// Add / Edit member modal.
	memModalOpen                   bool
	memModalChannelID              string
	memModalEditID                 string
	memModalProfileID              string
	memModalProfileOnly            bool
	memModalOverrides              map[string]bool
	memModalHandle                 string
	memModalDisplay                string
	memModalAvatar                 string
	avatarRequest                  uint64
	avatarLoading                  bool
	avatarCache                    map[string]ui.ImageSource
	memModalAgent                  string
	memModalModel                  string
	memModalThought                string
	memModalMode                   string
	memModalScroll                 map[int]*ui.ScrollState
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
	memModalCompactPercent         int
	memModalBillionContext         bool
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

	// Sync confirmation modal: overwrite linked members, write back to the
	// global profile, or restore this member to follow the profile.
	syncConfirmAction string

	// Delete confirmation modals.
	confirmDeleteID         string
	confirmDeleteName       string
	confirmDeleteTopicID    string
	confirmDeleteTopicTitle string

	// Backup-and-clear confirmation and read-only archive viewer.
	confirmClearChannelID   string
	confirmClearTopicID     string
	confirmClearTopicTitle  string
	confirmClearBackupTitle string
	archiveModalOpen        bool
	archiveModalChannelID   string
	archiveModalChannelName string
	archiveModalQuery       string
	archiveModalLoading     bool
	archiveModalErr         string
	archiveModalList        []channels.TopicArchive
	archiveModalSelectedID  string
	archiveModalDetail      *channels.TopicArchive
	archiveModalDetailLoad  bool
	archiveConfirmDeleteID  string
}

// initChannels prepares the Channels mode's in-memory UI caches. Channel data
// itself is owned by the daemon and loaded through channels.* RPCs.
func (a *App) initChannels() {
	a.channels = &channelsState{
		activeTopicByChannel: map[string]string{},
		knowledgeByChannel:   map[string][]channels.KnowledgeItem{},
		artifactsByTopic:     map[string][]channels.Artifact{},
		quotedMsgs:           map[string]map[int64]channels.Message{},
		quotedFetching:       map[string]bool{},
		quotedMissing:        map[string]bool{},
		parentMsgs:           map[int64]channels.Message{},
		parentFetching:       map[int64]bool{},
		parentMissing:        map[int64]bool{},
		messages:             map[string][]channels.Message{},
		collapsedProjects:    map[string]bool{},
		collapsedChannels:    map[string]bool{},
		showResolvedTopics:   map[string]bool{},
		drafts:               map[string]*string{},
		draftMentions:        map[string][]string{},
		draftImages:          map[string][]agentAttachment{},
		channelThumbs:        map[string]ui.ImageSource{},
		mentionEsc:           map[string]string{},
		dismissedNextHint:    map[string]string{},
		expandedTools:        map[int64]bool{},
		expandedToolItems:    map[string]bool{},
		toolScrolls:          map[int64]*ui.ScrollState{},
		expandedCodeBlocks:   map[string]bool{},
		sessions:             map[string]*channelMemberSession{},
		knownSessions:        map[string]bool{},
	}
}

func (a *App) closeChannels() {
	a.closeChannelSideQuery()
	if a.channels == nil {
		return
	}
	a.channels.streamMu.Lock()
	if a.channels.streamFrameTimer != nil {
		a.channels.streamFrameTimer.Stop()
		a.channels.streamFrameTimer = nil
	}
	a.channels.pendingDeltas = nil
	a.channels.streamMu.Unlock()
	a.channels.memberOptions.stop()
	// Closing the window only releases local UI caches; the daemon owns live
	// member sessions and active multi-agent relays.
}

// probeDaemonChannels syncs channel capability flags and runtime status from
// the connected daemon. Channels are only available through the daemon; when it
// does not host channels.* RPCs the UI stays offline.
func (a *App) probeDaemonChannels(client *agentClient) {
	if client == nil {
		return
	}
	var desc protocol.DescribeResult
	if err := client.callRPC("describe", map[string]any{}, &desc); err != nil {
		return
	}
	supported := false
	methods := make(map[string]bool, len(desc.Methods))
	for _, m := range desc.Methods {
		methods[m] = true
		if m == protocol.MethodChannelsList {
			supported = true
		}
	}
	if !supported {
		return
	}
	sideSupported := hasAllMethods(desc.Methods, channelSideMethods)
	var snap channelRuntimeSnapshot
	_ = client.callRPC(protocol.MethodChannelsRuntimeSnapshot, map[string]any{}, &snap)
	a.post(func() {
		if a.channels == nil {
			a.initChannels()
		}
		a.channels.daemonMethods = methods
		a.channels.daemonSideQuery = sideSupported
		a.channels.daemonRuntime = snap
		// A snapshot rebuild (e.g. daemon restart / resync_required) may drop
		// pending approvals that the UI mirrored from an older daemon instance.
		// Clear stale cards unless the snapshot still reports NeedsInput.
		st := a.channels
		st.sessMu.Lock()
		for _, sess := range st.sessions {
			if sess == nil {
				continue
			}
			ts, topicOK := snap.Topics[sess.topicID]
			rt, memberOK := ts.Members[sess.memberID]
			needsInput := topicOK && memberOK && rt.State == channels.MemberNeedsInput
			if needsInput {
				continue
			}
			sess.request = nil
			sess.requestPending = 0
			sess.elicit = nil
			sess.elicitPending = 0
			sess.elicitDraft = nil
			if !topicOK || !memberOK || rt.State == channels.MemberIdle {
				sess.attempt = ""
			}
		}
		st.sessMu.Unlock()
		a.refreshChannelsCache("", "")
		a.refreshCronJobs()
	})
}

func (a *App) refreshDaemonRuntime() {
	st := a.channels
	if st == nil || a.agentRPC == nil || st.runtimeFetching {
		return
	}
	st.runtimeFetching = true
	client := a.agentRPC
	go func() {
		var snap channelRuntimeSnapshot
		err := client.callRPC(protocol.MethodChannelsRuntimeSnapshot, map[string]any{}, &snap)
		a.post(func() {
			if a.channels == nil {
				return
			}
			a.channels.runtimeFetching = false
			if err != nil {
				return
			}
			a.channels.daemonRuntime = snap
			a.channels.revision++
			a.notifyChannelsUI()
			a.syncChannelTimeline()
		})
	}()
}

func isChannelStateActive(s channels.MemberState) bool {
	return s == channels.MemberRunning || s == channels.MemberNeedsInput
}

func (a *App) channelTopicRunningCount(channelID, topicID string) int {
	st := a.channels
	if st == nil {
		return 0
	}
	ts, ok := st.daemonRuntime.Topics[topicID]
	if !ok {
		return 0
	}
	n := 0
	for _, rt := range ts.Members {
		if isChannelStateActive(rt.State) {
			n++
		}
	}
	return n
}

func (a *App) channelChannelRunningCount(channelID string) int {
	st := a.channels
	if st == nil {
		return 0
	}
	n := 0
	for _, ch := range st.list {
		if ch.ID != channelID {
			continue
		}
		for _, top := range ch.Topics {
			n += a.channelTopicRunningCount(channelID, top.ID)
		}
		return n
	}
	return 0
}

func (a *App) channelMemberRuntime(channelID, topicID, memberID string) channels.MemberRuntime {
	st := a.channels
	if st == nil {
		return channels.MemberRuntime{State: channels.MemberIdle}
	}
	if ts, ok := st.daemonRuntime.Topics[topicID]; ok {
		if rt, ok := ts.Members[memberID]; ok {
			return rt
		}
	}
	return channels.MemberRuntime{State: channels.MemberIdle}
}

func (a *App) channelTopicPaused(topicID string) bool {
	st := a.channels
	if st == nil {
		return false
	}
	return st.daemonRuntime.Topics[topicID].Paused
}

func (a *App) recomputeDaemonRunningCount() {
	st := a.channels
	if st == nil {
		return
	}
	n := 0
	for _, ts := range st.daemonRuntime.Topics {
		for _, rt := range ts.Members {
			if isChannelStateActive(rt.State) {
				n++
			}
		}
	}
	st.daemonRuntime.RunningCount = n
}

func (a *App) channelCancelMember(channelID, topicID, memberID string) {
	st := a.channels
	if st == nil {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		return
	}
	if ts, ok := st.daemonRuntime.Topics[topicID]; ok {
		if rt, ok := ts.Members[memberID]; ok {
			rt.State = channels.MemberIdle
			rt.ActiveMsgID = 0
			rt.Queued = 0
			rt.Queue = nil
			ts.Members[memberID] = rt
			st.daemonRuntime.Topics[topicID] = ts
			a.recomputeDaemonRunningCount()
		}
	}
	go func() {
		_ = client.callRPC(protocol.MethodChannelsCancelMember, map[string]any{
			"channel_id": channelID,
			"topic_id":   topicID,
			"member_id":  memberID,
		}, nil)
		a.post(func() {
			a.refreshDaemonRuntime()
			a.refreshChannelsCache(channelID, topicID)
		})
	}()
	st.revision++
	a.notifyChannelsUI()
}

func (a *App) channelCancelTopic(channelID, topicID string) {
	st := a.channels
	if st == nil {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		return
	}
	if st.daemonRuntime.Topics == nil {
		st.daemonRuntime.Topics = map[string]channelTopicRuntimeSnapshot{}
	}
	ts := st.daemonRuntime.Topics[topicID]
	ts.Paused = true
	for mid, rt := range ts.Members {
		rt.State = channels.MemberIdle
		rt.ActiveMsgID = 0
		rt.Queued = 0
		rt.Queue = nil
		ts.Members[mid] = rt
	}
	st.daemonRuntime.Topics[topicID] = ts
	a.recomputeDaemonRunningCount()
	go func() {
		_ = client.callRPC(protocol.MethodChannelsCancelTopic, map[string]any{
			"channel_id": channelID,
			"topic_id":   topicID,
		}, nil)
		a.post(func() {
			a.refreshDaemonRuntime()
			a.refreshChannelsCache(channelID, topicID)
		})
	}()
	st.revision++
	a.notifyChannelsUI()
}

func (a *App) channelSetTopicPaused(channelID, topicID string, paused bool) {
	st := a.channels
	if st == nil {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		return
	}
	if st.daemonRuntime.Topics == nil {
		st.daemonRuntime.Topics = map[string]channelTopicRuntimeSnapshot{}
	}
	ts := st.daemonRuntime.Topics[topicID]
	ts.Paused = paused
	st.daemonRuntime.Topics[topicID] = ts
	go func() {
		_ = client.callRPC(protocol.MethodChannelsPause, map[string]any{
			"channel_id": channelID,
			"topic_id":   topicID,
			"paused":     paused,
		}, nil)
		a.post(func() {
			a.refreshDaemonRuntime()
			a.refreshChannelsCache(channelID, topicID)
		})
	}()
	st.revision++
	a.notifyChannelsUI()
}

func (a *App) channelResetTopicMember(channelID, topicID, memberID string) {
	st := a.channels
	if st == nil {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		return
	}
	go func() {
		_ = client.callRPC(protocol.MethodChannelsResetMember, map[string]any{
			"channel_id": channelID,
			"topic_id":   topicID,
			"member_id":  memberID,
		}, nil)
		a.post(func() {
			a.refreshDaemonRuntime()
			a.refreshChannelsCache(channelID, topicID)
		})
	}()
}

func (a *App) channelClearTopic(channelID, topicID string) {
	st := a.channels
	if st == nil {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		return
	}
	go func() {
		_ = client.callRPC(protocol.MethodChannelsTopicClear, map[string]any{
			"channel_id": channelID,
			"topic_id":   topicID,
		}, nil)
		a.post(func() {
			a.refreshDaemonRuntime()
			a.refreshChannelsCache(channelID, topicID)
		})
	}()
}

func (a *App) openConfirmArchiveClear(ch channels.Channel, top channels.Topic) {
	a.ensureChannelsLoaded()
	st := a.channels
	if st == nil {
		return
	}
	st.confirmClearChannelID = ch.ID
	st.confirmClearTopicID = top.ID
	st.confirmClearTopicTitle = top.Title
	st.confirmClearBackupTitle = ""
	a.notifyChannelsUI()
}

func (a *App) archiveClearToast(arc channels.TopicArchive, err error) {
	if err != nil {
		a.notifyToast(ui.Toast{
			ID:          "ch-archive-clear",
			Title:       t("备份并清空失败", "Backup & clear failed"),
			Description: err.Error(),
			Type:        "error",
			Timeout:     6 * time.Second,
		})
		return
	}
	title := t("当前无消息，已重置会话", "No messages to back up; session reset")
	if arc.MessageCount > 0 {
		title = fmt.Sprintf(t("已备份 %d 条消息并清空当前记录", "Backed up %d messages and cleared the chat"), arc.MessageCount)
	}
	a.notifyToast(ui.Toast{ID: "ch-archive-clear", Title: title, Type: "success", Timeout: 3 * time.Second})
}

func (a *App) channelArchiveAndClearTopic(channelID, topicID, title string) {
	st := a.channels
	if st == nil {
		return
	}
	title = strings.TrimSpace(title)
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		a.archiveClearToast(channels.TopicArchive{}, errChannelDaemonUnavailable)
		return
	}
	go func() {
		var out struct {
			Archive channels.TopicArchive `json:"archive"`
		}
		err := client.callRPC(protocol.MethodChannelsTopicClear, map[string]any{
			"channel_id": channelID,
			"topic_id":   topicID,
			"backup":     true,
			"title":      title,
		}, &out)
		a.post(func() {
			if a.channels != st {
				return
			}
			if err == nil {
				a.refreshDaemonRuntime()
				a.refreshChannelsCache(channelID, topicID)
			}
			a.archiveClearToast(out.Archive, err)
		})
	}()
}

func (a *App) openChannelArchivesModal(ch channels.Channel) {
	a.ensureChannelsLoaded()
	st := a.channels
	if st == nil {
		return
	}
	st.archiveModalOpen = true
	st.archiveModalChannelID = ch.ID
	st.archiveModalChannelName = ch.Name
	st.archiveModalQuery = ""
	st.archiveModalLoading = true
	st.archiveModalErr = ""
	st.archiveModalList = nil
	st.archiveModalSelectedID = ""
	st.archiveModalDetail = nil
	st.archiveModalDetailLoad = false
	st.archiveConfirmDeleteID = ""
	a.resetScrollState("ch-archive-list")
	a.resetScrollState("ch-archive-detail")
	a.notifyChannelsUI()
	a.loadChannelArchiveList(ch.ID, true)
}

func (a *App) loadChannelArchiveList(channelID string, autoSelect bool) {
	st := a.channels
	if st == nil || channelID == "" {
		return
	}
	apply := func(list []channels.TopicArchive, err error) {
		if st.archiveModalChannelID != channelID || !st.archiveModalOpen {
			return
		}
		st.archiveModalLoading = false
		if err != nil {
			st.archiveModalErr = err.Error()
			a.notifyChannelsUI()
			return
		}
		st.archiveModalErr = ""
		st.archiveModalList = list
		if len(list) == 0 {
			st.archiveModalSelectedID = ""
			st.archiveModalDetail = nil
			a.notifyChannelsUI()
			return
		}
		if autoSelect || st.archiveModalSelectedID == "" {
			st.archiveModalSelectedID = list[0].ID
			st.archiveModalDetail = nil
		} else {
			found := false
			for _, arc := range list {
				if arc.ID == st.archiveModalSelectedID {
					found = true
					break
				}
			}
			if !found {
				st.archiveModalSelectedID = list[0].ID
				st.archiveModalDetail = nil
			}
		}
		a.notifyChannelsUI()
		if st.archiveModalSelectedID != "" {
			a.loadChannelArchiveDetail(st.archiveModalSelectedID)
		}
	}
	if !a.channelStoreReady() {
		apply(nil, errChannelDaemonUnavailable)
		return
	}
	go func() {
		list, err := a.channelGW().ListTopicArchives(channelID)
		a.post(func() { apply(list, err) })
	}()
}

func (a *App) loadChannelArchiveDetail(archiveID string) {
	st := a.channels
	if st == nil || archiveID == "" {
		return
	}
	channelID := st.archiveModalChannelID
	st.archiveModalDetailLoad = true
	apply := func(arc channels.TopicArchive, err error) {
		if a.channels != st || st.archiveModalChannelID != channelID || st.archiveModalSelectedID != archiveID {
			return
		}
		st.archiveModalDetailLoad = false
		if err != nil {
			st.archiveModalErr = err.Error()
			st.archiveModalDetail = nil
		} else {
			st.archiveModalErr = ""
			st.archiveModalDetail = &arc
		}
		a.notifyChannelsUI()
	}
	if !a.channelStoreReady() {
		apply(channels.TopicArchive{}, errChannelDaemonUnavailable)
		return
	}
	a.notifyChannelsUI()
	go func() {
		arc, err := a.channelGW().GetTopicArchive(archiveID)
		a.post(func() { apply(arc, err) })
	}()
}

func (a *App) applyChannelArchiveDeleted(channelID, archiveID string) {
	st := a.channels
	if st == nil {
		return
	}
	st.archiveModalErr = ""
	st.archiveConfirmDeleteID = ""
	kept := make([]channels.TopicArchive, 0, len(st.archiveModalList))
	for _, arc := range st.archiveModalList {
		if arc.ID != archiveID {
			kept = append(kept, arc)
		}
	}
	st.archiveModalList = kept
	if st.archiveModalSelectedID == archiveID {
		st.archiveModalDetail = nil
		if len(kept) > 0 {
			st.archiveModalSelectedID = kept[0].ID
		} else {
			st.archiveModalSelectedID = ""
		}
	}
	a.refreshChannelsCache(channelID, st.activeTopicID)
	if st.archiveModalSelectedID != "" && (st.archiveModalDetail == nil || st.archiveModalDetail.ID != st.archiveModalSelectedID) {
		a.loadChannelArchiveDetail(st.archiveModalSelectedID)
	}
	a.notifyChannelsUI()
}

func (a *App) deleteChannelArchive(archiveID string) {
	st := a.channels
	if st == nil || archiveID == "" {
		return
	}
	channelID := st.archiveModalChannelID
	if !a.channelStoreReady() {
		st.archiveModalErr = errChannelDaemonUnavailable.Error()
		st.archiveConfirmDeleteID = ""
		a.notifyChannelsUI()
		return
	}
	go func() {
		deletedChannelID, err := a.channelGW().DeleteTopicArchive(archiveID)
		a.post(func() {
			if a.channels != st {
				return
			}
			if err != nil {
				st.archiveModalErr = err.Error()
				st.archiveConfirmDeleteID = ""
				a.notifyChannelsUI()
				return
			}
			if deletedChannelID != "" {
				channelID = deletedChannelID
			}
			a.applyChannelArchiveDeleted(channelID, archiveID)
		})
	}()
}

func (a *App) channelDeleteMessage(channelID, topicID string, msgID int64) error {
	if a.channels == nil {
		return errChannelDaemonUnavailable
	}
	if a.agentRPC == nil || a.daemonUnavailable {
		return errChannelDaemonUnavailable
	}
	err := a.agentRPC.callRPC(protocol.MethodChannelsDeleteMessage, map[string]any{
		"channel_id": channelID,
		"topic_id":   topicID,
		"message_id": msgID,
	}, nil)
	if err == nil {
		a.refreshDaemonRuntime()
	}
	return err
}

func (a *App) channelQueuePromote(channelID, topicID, memberID, itemID string) {
	st := a.channels
	if st == nil {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		return
	}
	go func() {
		_ = client.callRPC(protocol.MethodChannelsQueuePromote, map[string]any{
			"channel_id": channelID,
			"topic_id":   topicID,
			"member_id":  memberID,
			"item_id":    itemID,
		}, nil)
		a.post(func() {
			a.refreshDaemonRuntime()
			a.refreshChannelsCache(channelID, topicID)
		})
	}()
}

func (a *App) channelQueueRemove(channelID, topicID, memberID, itemID string) {
	st := a.channels
	if st == nil {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		return
	}
	go func() {
		_ = client.callRPC(protocol.MethodChannelsQueueRemove, map[string]any{
			"channel_id": channelID,
			"topic_id":   topicID,
			"member_id":  memberID,
			"item_id":    itemID,
		}, nil)
		a.post(func() {
			a.refreshDaemonRuntime()
			a.refreshChannelsCache(channelID, topicID)
		})
	}()
}

func (a *App) channelRemoveWorktree(topicID, memberID string, force bool) error {
	if a.channels == nil {
		return errChannelDaemonUnavailable
	}
	if a.agentRPC == nil || a.daemonUnavailable {
		return errChannelDaemonUnavailable
	}
	return a.agentRPC.callRPC(protocol.MethodChannelsRemoveWorktree, map[string]any{
		"topic_id":  topicID,
		"member_id": memberID,
		"force":     force,
	}, nil)
}

// recordChannelSessionID remembers a provider session ID owned by a channel
// member in the in-memory exclusion cache so Agent views hide it immediately.
// The daemon owns the channels database and excludes these IDs on its side.
func (a *App) recordChannelSessionID(sessionID string) {
	id := strings.TrimSpace(sessionID)
	if id == "" || a.channels == nil {
		return
	}
	a.rememberChannelSessionID(id)
}

func (a *App) rememberChannelSessionID(sessionID string) bool {
	id := strings.TrimSpace(sessionID)
	if id == "" || a.channels == nil {
		return false
	}
	st := a.channels
	st.sessMu.Lock()
	defer st.sessMu.Unlock()
	if st.knownSessions == nil {
		st.knownSessions = map[string]bool{}
	}
	if st.knownSessions[id] {
		return false
	}
	st.knownSessions[id] = true
	return true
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
	if st == nil || !a.channelStoreReady() {
		return
	}
	gw := a.channelGW()
	list, err := gw.ListChannels()
	if err != nil {
		return
	}
	st.list = list
	if previews, pErr := gw.ChannelPreviews(); pErr == nil {
		st.channelPreviews = previews
	}
	if previews, tErr := gw.TopicPreviews(context.Background()); tErr == nil {
		st.topicPreviews = previews
	}
	st.revision++
	a.notifyChannelsUI()
	defer func() {
		a.syncChannelTimeline()
	}()
	if ids, err := gw.KnownSessionIDs(); err == nil {
		st.sessMu.Lock()
		if st.knownSessions == nil {
			st.knownSessions = map[string]bool{}
		}
		for id := range ids {
			st.knownSessions[id] = true
		}
		st.sessMu.Unlock()
	}
	if profiles, pErr := gw.ListMemberProfiles(); pErr == nil {
		st.profiles = profiles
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
		validTopics := make(map[string]bool, len(activeCh.Topics))
		for _, top := range activeCh.Topics {
			validTopics[top.ID] = true
		}
		for topicID := range st.quotedMsgs {
			if !validTopics[topicID] {
				delete(st.quotedMsgs, topicID)
			}
		}
		for key := range st.quotedMissing {
			if idx := strings.LastIndexByte(key, ':'); idx < 0 || !validTopics[key[:idx]] {
				delete(st.quotedMissing, key)
			}
		}
		for key := range st.quotedFetching {
			if idx := strings.LastIndexByte(key, ':'); idx < 0 || !validTopics[key[:idx]] {
				delete(st.quotedFetching, key)
			}
		}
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
			} else if tid, err := gw.DefaultTopicID(activeCh.ID); err == nil {
				st.activeTopicID = tid
				if refreshed, err := gw.GetChannel(activeCh.ID); err == nil {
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
		a.refreshTopicMessages(targetTopic)
	}
	st.savedMessages = nil
	if activeCh != nil && !activeCh.IsDM() {
		if activeCh.KnowledgeCount > 0 {
			st.savedMessages, _ = gw.SavedMessageIDs(activeCh.ID)
			if items, kErr := gw.ListChannelKnowledge(activeCh.ID, false); kErr == nil {
				if st.knowledgeByChannel == nil {
					st.knowledgeByChannel = map[string][]channels.KnowledgeItem{}
				}
				st.knowledgeByChannel[activeCh.ID] = items
			}
		} else {
			delete(st.knowledgeByChannel, activeCh.ID)
		}
		if sums, sErr := gw.ListThreadSummaries(activeCh.ID); sErr == nil {
			if st.threadSummaries == nil {
				st.threadSummaries = map[string]map[int64]channels.ThreadSummary{}
			}
			st.threadSummaries[activeCh.ID] = sums
		}
		if st.threadTopicID != "" && st.threadTopicID != targetTopic {
			if _, ok := activeCh.TopicByID(st.threadTopicID); ok {
				a.refreshTopicMessages(st.threadTopicID)
			} else {
				st.threadTopicID = ""
			}
		}
	} else if activeCh != nil && activeCh.IsDM() {
		st.threadTopicID = ""
	}
}

const channelStreamFrameInterval = 33 * time.Millisecond

func (a *App) onChannelHubEvent(ev channels.ChangeEvent) {
	st := a.channels
	if st == nil {
		return
	}
	switch ev.Kind {
	case channels.ChangeStreamDelta:
		if a.win == nil {
			hasCtx := a.currentModelContext() != nil
			if !hasCtx {
				a.post(func() { a.applyChannelStreamDeltas([]channels.ChangeEvent{ev}) })
				return
			}
		}
		st.streamMu.Lock()
		if st.pendingDeltas == nil {
			st.pendingDeltas = map[string]channels.ChangeEvent{}
		}
		k := fmt.Sprintf("%s:%d", ev.TopicID, ev.MessageID)
		st.pendingDeltas[k] = ev
		if st.streamFrameTimer == nil {
			st.streamFrameTimer = time.AfterFunc(channelStreamFrameInterval, a.flushChannelStreamDeltas)
		}
		st.streamMu.Unlock()
	case channels.ChangeMemberState:
		a.post(func() {
			st.revision++
			a.notifyChannelsUI()
			a.syncChannelTimeline()
			a.refreshDaemonRuntime()
		})
	case channels.ChangeMessage, channels.ChangeWorkspace:
		a.post(func() {
			if ev.TopicID == "" {
				a.refreshChannelsCache(ev.ChannelID, "")
				a.refreshDaemonRuntime()
				return
			}
			a.refreshTopicMessages(ev.TopicID)
			if ev.Kind == channels.ChangeMessage && a.channelStoreReady() {
				gw := a.channelGW()
				if previews, err := gw.ChannelPreviews(); err == nil {
					st.channelPreviews = previews
				}
				if topicPreviews, err := gw.TopicPreviews(context.Background()); err == nil {
					st.topicPreviews = topicPreviews
				}
				if ev.ChannelID != "" {
					for i := range st.list {
						if st.list[i].ID == ev.ChannelID && st.list[i].HiddenInAll {
							if updated, err := gw.GetChannel(ev.ChannelID); err == nil {
								st.list[i].HiddenInAll = updated.HiddenInAll
							}
							break
						}
					}
				}
			}
			st.revision++
			a.notifyChannelsUI()
			a.syncChannelTimeline()
			if ev.Kind == channels.ChangeMessage {
				a.refreshDaemonRuntime()
			}
		})
	default:
		a.post(func() {
			a.refreshChannelsCache(ev.ChannelID, ev.TopicID)
			a.refreshDaemonRuntime()
		})
	}
}

func (a *App) flushChannelStreamDeltas() {
	st := a.channels
	if st == nil {
		return
	}
	st.streamMu.Lock()
	st.streamFrameTimer = nil
	if len(st.pendingDeltas) == 0 {
		st.streamMu.Unlock()
		return
	}
	batch := make([]channels.ChangeEvent, 0, len(st.pendingDeltas))
	for _, ev := range st.pendingDeltas {
		batch = append(batch, ev)
	}
	st.pendingDeltas = nil
	st.streamMu.Unlock()
	a.post(func() {
		a.applyChannelStreamDeltas(batch)
	})
}

func (st *channelsState) latestMessage(topicID string, msgID int64) (channels.Message, bool) {
	if st == nil || topicID == "" || msgID <= 0 {
		return channels.Message{}, false
	}
	msgs := st.timelineMessages(topicID)
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].ID == msgID {
			return msgs[i], true
		}
	}
	if list := st.messages[topicID]; len(list) > 0 {
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].ID == msgID {
				return list[i], true
			}
		}
	}
	return channels.Message{}, false
}

func channelToolsSig(tools []channels.ToolSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d|", len(tools))
	for _, tl := range tools {
		fmt.Fprintf(&b, "%s:%s:%s:%d:%d:%d:%d:%d:%d|", tl.CallID, tl.Name, tl.Status, len(tl.Output), tl.StartedMs, tl.EndedMs, tl.PhaseIdx, len(tl.Phase), tl.SavedTokens)
	}
	return b.String()
}

func (st *channelsState) ensureStreamSignals(ch channels.Channel, memberSig string, msg channels.Message) *channelStreamSignals {
	if st.streamSigs == nil {
		st.streamSigs = map[int64]*channelStreamSignals{}
	}
	sig := st.streamSigs[msg.ID]
	if sig == nil {
		_, src := st.cachedMessageMarkdown(ch, memberSig, msg)
		sig = &channelStreamSignals{
			text:     ui.NewSignal(src),
			hasBody:  ui.NewSignal(strings.TrimSpace(src) != ""),
			done:     ui.NewSignal(msg.Status != channels.MessageStreaming),
			toolsRev: ui.NewSignal(uint64(0)),
			toolsSig: channelToolsSig(msg.Tools),
			postsRev: ui.NewSignal(uint64(0)),
		}
		st.streamSigs[msg.ID] = sig
		return sig
	}
	st.syncStreamSignals(ch, memberSig, msg)
	return sig
}

func (st *channelsState) syncStreamSignals(ch channels.Channel, memberSig string, msg channels.Message) (toolsChanged, textChanged bool) {
	if st.streamSigs == nil {
		return false, false
	}
	sig := st.streamSigs[msg.ID]
	if sig == nil {
		return false, false
	}
	_, src := st.cachedMessageMarkdown(ch, memberSig, msg)
	if sig.text.Peek() != src {
		sig.text.Set(src)
		textChanged = true
	}
	hasBody := strings.TrimSpace(src) != ""
	if sig.hasBody.Peek() != hasBody {
		sig.hasBody.Set(hasBody)
	}
	done := msg.Status != channels.MessageStreaming
	if sig.done.Peek() != done {
		sig.done.Set(done)
	}
	tsig := channelToolsSig(msg.Tools)
	if sig.toolsSig != tsig {
		sig.toolsSig = tsig
		sig.toolsRev.Set(sig.toolsRev.Peek() + 1)
		toolsChanged = true
	}
	return toolsChanged, textChanged
}

func (a *App) applyChannelStreamDeltas(batch []channels.ChangeEvent) {
	st := a.channels
	if st == nil || len(batch) == 0 {
		return
	}
	needsReload := map[string]bool{}
	toolsChanged := false
	activeCh, activeTop, hasActive := a.activeTopic()
	var memberSig string
	if hasActive {
		memberSig = channelMembersSig(activeCh)
	}
	for _, ev := range batch {
		if ev.TopicID == "" || ev.MessageID <= 0 {
			continue
		}
		patched := false
		var updated channels.Message
		if msgs := st.messages[ev.TopicID]; len(msgs) > 0 {
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i].ID == ev.MessageID {
					msgs[i].Text = ev.Text
					msgs[i].Tools = ev.Tools
					updated = msgs[i]
					patched = true
					break
				}
			}
		}
		if st.history.topic == ev.TopicID {
			for i := len(st.history.page) - 1; i >= 0; i-- {
				if st.history.page[i].ID == ev.MessageID {
					st.history.page[i].Text = ev.Text
					st.history.page[i].Tools = ev.Tools
					if !patched {
						updated = st.history.page[i]
					}
					break
				}
			}
		}
		if !patched {
			needsReload[ev.TopicID] = true
			continue
		}
		if row, ok := st.currentRows[updated.ID]; ok {
			row.msg.Text = updated.Text
			row.msg.Tools = updated.Tools
			st.currentRows[updated.ID] = row
		}
		if hasActive && ev.TopicID == activeTop.ID {
			toolsChangedNow, textChanged := st.syncStreamSignals(activeCh, memberSig, updated)
			if toolsChangedNow {
				toolsChanged = true
			}
			if textChanged && st.findOpen && st.findTopicID == activeTop.ID {
				// Stream text is not stored in the row key; bump the revision only
				// while find is open so match counts and highlights stay current.
				st.revision++
			}
		}
	}
	if len(needsReload) > 0 {
		for topicID := range needsReload {
			a.refreshTopicMessages(topicID)
		}
		st.revision++
		a.notifyChannelsUI()
		a.syncChannelTimeline()
		return
	}
	if toolsChanged {
		st.revision++
		a.notifyChannelsUI()
	}
}

func (a *App) refreshTopicMessages(targetTopic string) {
	st := a.channels
	if st == nil || !a.channelStoreReady() || targetTopic == "" || isDraftTopicID(targetTopic) {
		return
	}
	if st.pendingByTopic == nil {
		st.pendingByTopic = map[string]int{}
	}
	state, err := a.channelGW().TopicState(targetTopic, channelPageSize)
	if err != nil {
		return
	}
	st.pendingByTopic[targetTopic] = state.PendingCount
	if state.Sync != nil || state.Latest != 0 {
		if st.memberSync == nil {
			st.memberSync = map[string]map[string]channels.TopicMemberSync{}
		}
		if st.topicPubLatest == nil {
			st.topicPubLatest = map[string]int64{}
		}
		st.memberSync[targetTopic] = state.Sync
		st.topicPubLatest[targetTopic] = state.Latest
	}
	if st.older == nil {
		st.older = make(map[string]bool)
	}
	st.older[targetTopic] = state.Older
	msgs := state.Messages
	if len(msgs) == 0 {
		st.clearHistory(targetTopic)
	}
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
	preheated := false
	if targetTopic == st.activeTopicID {
		if st.dock.topicID != targetTopic || changed {
			a.loadTopicWork(targetTopic)
		}
	} else if targetTopic == st.threadTopicID {
		if changed || st.artifactsByTopic[targetTopic] == nil {
			if arts, aErr := a.channelGW().Artifacts(targetTopic, false); aErr == nil {
				if st.artifactsByTopic == nil {
					st.artifactsByTopic = map[string][]channels.Artifact{}
				}
				st.artifactsByTopic[targetTopic] = arts
				preheated = true
			}
		}
	}
	// Negative message caches are stale once the message shows up in a page.
	if len(st.quotedMissing) > 0 || len(st.parentMissing) > 0 {
		for _, m := range msgs {
			delete(st.quotedMissing, targetTopic+":"+itoa64(m.ID))
			delete(st.parentMissing, m.ID)
		}
	}
	st.messages[targetTopic] = msgs
	if preheated {
		st.revision++
		a.notifyChannelsUI()
	}
	a.resolveBiliHistory(targetTopic, msgs)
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
	st.cronOpen = false
	st.profilesModalOpen = false
	st.draftTopicChannelID = channelID
	st.activeTopicID = ""
	st.collapsedChannels[channelID] = false
	st.mentionIdx = 0
	st.postPopMsgID = 0
	st.filePopMsgID = 0
	st.highlightMsgID = 0
	st.clearChannelFind()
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
	st := a.channels
	st.activeID = channelID
	st.cronOpen = false
	st.profilesModalOpen = false
	st.draftTopicChannelID = ""
	st.threadTopicID = ""
	// Prefer the channel's main feed topic when switching channels in IM mode.
	var targetTopicID string
	for _, ch := range st.list {
		if ch.ID != channelID {
			continue
		}
		if main, ok := ch.MainTopic(); ok {
			targetTopicID = main.ID
		} else if !ch.IsDM() && a.channelStoreReady() {
			if ensured, err := a.channelGW().EnsureMainTopic(ch.ID); err == nil {
				targetTopicID = ensured.ID
			}
		} else if len(ch.Topics) > 0 {
			targetTopicID = ch.Topics[0].ID
		}
		break
	}
	if targetTopicID == "" {
		targetTopicID = st.activeTopicByChannel[channelID]
	}
	st.activeTopicID = targetTopicID
	if targetTopicID != "" {
		if st.activeTopicByChannel == nil {
			st.activeTopicByChannel = map[string]string{}
		}
		st.activeTopicByChannel[channelID] = targetTopicID
	}
	st.mentionIdx = 0
	st.postPopMsgID = 0
	st.filePopMsgID = 0
	st.highlightMsgID = 0
	st.clearChannelFind()
	st.history = channelHistory{}
	st.scrollTarget = 0
	a.refreshChannelsCache(channelID, targetTopicID)
}

func (a *App) selectTopic(channelID, topicID string) {
	if a.channels == nil {
		return
	}
	if d := a.channels.sideDialog; d != nil && (d.channel != channelID || d.topic != topicID) {
		a.closeChannelSideQuery()
	}
	a.channels.activeID = channelID
	a.channels.cronOpen = false
	a.channels.profilesModalOpen = false
	a.channels.draftTopicChannelID = ""
	a.channels.activeTopicID = topicID
	if a.channels.threadTopicID == topicID {
		a.channels.threadTopicID = ""
	}
	if a.channels.activeTopicByChannel == nil {
		a.channels.activeTopicByChannel = map[string]string{}
	}
	a.channels.activeTopicByChannel[channelID] = topicID
	a.channels.mentionIdx = 0
	a.channels.postPopMsgID = 0
	a.channels.filePopMsgID = 0
	a.channels.highlightMsgID = 0
	a.channels.clearChannelFind()
	a.channels.history = channelHistory{}
	a.channels.scrollTarget = 0
	a.refreshChannelsCache(channelID, topicID)
}

func (a *App) channelRunningCount() int {
	if a.channels == nil {
		return 0
	}
	return a.channels.daemonRuntime.RunningCount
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

// channelSessionSnapshot is a thread-safe read-only view of one member's ACP
// session inside a topic, used by the sidebar and member detail inspector.
type channelSessionSnapshot struct {
	Started     bool
	LastStatus  string
	LastError   string
	SessionID   string
	TurnRunning bool
	HasApproval bool
	PendingReqs int
	CurrentMode string
	AutoApprove bool
	UsageUsed   uint64
	UsageSize   uint64
	UsageCost   *acp.Cost
	Compactions int
	Resets      int
}

func (a *App) channelSessionSnapshot(channelID, topicID, memberID string) channelSessionSnapshot {
	if a.channels == nil {
		return channelSessionSnapshot{}
	}
	key := channels.SessionKey(channelID, topicID, memberID)
	resetKey := topicID + ":" + memberID
	a.channels.sessMu.Lock()
	defer a.channels.sessMu.Unlock()
	resets := a.channels.memberResets[resetKey]
	s := a.channels.sessions[key]
	if s == nil {
		return channelSessionSnapshot{Resets: resets}
	}
	return channelSessionSnapshot{
		Started:     s.started,
		LastStatus:  s.lastStatus,
		LastError:   s.lastError,
		SessionID:   s.sessionID,
		TurnRunning: s.turnRunning,
		HasApproval: s.request != nil || s.elicit != nil,
		PendingReqs: s.requestPending + s.elicitPending,
		CurrentMode: s.currentMode,
		AutoApprove: s.autoApprove,
		UsageUsed:   s.usageUsed,
		UsageSize:   s.usageSize,
		UsageCost:   s.usageCost,
		Compactions: s.compactions,
		Resets:      resets,
	}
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

// channelApprove answers a pending permission request for one channel member in a topic.
func (a *App) channelApprove(channelID, topicID, memberID, optionID string) {
	st := a.channels
	if st == nil {
		return
	}
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		a.err = errChannelDaemonUnavailable.Error()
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
	sess.request = nil
	if sess.requestPending > 0 {
		sess.requestPending--
	}
	st.sessMu.Unlock()
	a.notifyChannelsUI()
	go func() {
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
	client := a.agentRPC
	if client == nil || a.daemonUnavailable {
		a.err = errChannelDaemonUnavailable.Error()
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
	sess.elicit = nil
	if sess.elicitPending > 0 {
		sess.elicitPending--
	}
	sess.elicitDraft = nil
	st.sessMu.Unlock()
	a.notifyChannelsUI()
	go func() {
		_ = client.callRPC(protocol.MethodAgentElicit, map[string]any{
			"id": key, "request_id": reqID, "action": action, "content": content,
		}, nil)
	}()
}

// applyChannelAgentEvent handles ACP daemon events belonging to channel members
// (session IDs with prefix "chan:<channelID>:<topicID>:<memberID>").
func (a *App) applyChannelAgentEvent(ev protocol.Event) bool {
	if ev.Type == protocol.EventChannelEvent {
		var ce channels.ChangeEvent
		if json.Unmarshal(ev.Payload, &ce) == nil {
			a.onChannelHubEvent(ce)
		}
		return true
	}
	if ev.Type == protocol.EventCronRun {
		a.handleCronRunEvent(ev.Payload)
		return true
	}
	if ev.Type == protocol.EventCronChanged {
		a.post(func() { a.refreshCronJobs() })
		return true
	}
	var head struct {
		ID      string `json:"id"`
		Attempt string `json:"channel_attempt"`
	}
	if json.Unmarshal(ev.Payload, &head) != nil {
		return false
	}
	id := head.ID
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
	if st == nil {
		return true
	}
	remoteHost := ""
	approvalEvent := false
	switch ev.Type {
	case protocol.EventChannelApproval:
		// The daemon already checked the attempt against its live Hub; mirror
		// the pending permission/elicitation so the UI can render the card.
		approvalEvent = true
		var input struct {
			Request struct {
				ToolCall json.RawMessage `json:"toolCall"`
			} `json:"request"`
		}
		if json.Unmarshal(ev.Payload, &input) != nil {
			return true
		}
		for _, ch := range st.list {
			if ch.ID == chID {
				if mem, ok := ch.MemberByID(memID); ok {
					remoteHost = mem.Remote
				}
				break
			}
		}
		ev.Type = protocol.EventAgentElicit
		if len(input.Request.ToolCall) > 0 {
			ev.Type = protocol.EventAgentRequest
		}
	case protocol.EventChannelInputClosed:
		var closed struct {
			RequestID int64 `json:"request_id"`
		}
		if json.Unmarshal(ev.Payload, &closed) != nil {
			return true
		}
		st.sessMu.Lock()
		existing := st.sessions[id]
		if existing != nil && (head.Attempt == "" || existing.attempt == head.Attempt) {
			if existing.request != nil && existing.request.ID == closed.RequestID {
				existing.request = nil
				existing.requestPending = 0
			}
			if existing.elicit != nil && existing.elicit.ID == closed.RequestID {
				existing.elicit = nil
				existing.elicitPending = 0
				existing.elicitDraft = nil
			}
		}
		st.sessMu.Unlock()
		a.notifyChannelsUI()
		return true
	case protocol.EventChannelPolicy:
		e, ok := policyEventFrom(ev.Payload)
		if !ok {
			return true
		}
		a.applyPolicyEvent(chID, topicID, memID, e)
		return true
	case protocol.EventAgentPolicy, protocol.EventAgentSnapshot, protocol.EventAgentRequest, protocol.EventAgentElicit, protocol.EventAgentEntry, protocol.EventAgentAppend, protocol.EventAgentStatus, protocol.EventAgentExit:
		// The daemon owns the Hub state machine for channel members. Raw
		// lifecycle events are mirrored only through channel.* / agent.meta so
		// the UI never runs a second state machine or duplicates policy notes.
		return true
	}

	sess := a.channelSession(chID, topicID, memID, remoteHost)
	if head.Attempt != "" {
		st.sessMu.Lock()
		if sess.attempt == "" || approvalEvent || ev.Type == protocol.EventAgentMeta {
			sess.attempt = head.Attempt
		}
		st.sessMu.Unlock()
	}

	switch ev.Type {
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
		if e.Usage != nil {
			if sess.usageUsed > 0 && e.Usage.Used > 0 && e.Usage.Used < sess.usageUsed {
				sess.compactions++
			}
			sess.usageUsed = e.Usage.Used
			sess.usageSize = e.Usage.Size
			sess.usageCost = e.Usage.Cost
		}
		sess.autoApprove = e.AutoApprove
		sess.pendingPerm = e.PendingPermission
		agentKind, remote := sess.agentKind, sess.remote
		st.sessMu.Unlock()
		if agentKind == "" {
			for _, ch := range st.list {
				if ch.ID != chID {
					continue
				}
				if m, ok := ch.MemberByID(memID); ok {
					agentKind, remote = m.AgentKind, m.Remote
					st.sessMu.Lock()
					sess.agentKind = agentKind
					if sess.remote == "" {
						sess.remote = remote
					}
					st.sessMu.Unlock()
				}
				break
			}
		}
		if agentKind != "" && (len(e.Config) > 0 || len(e.Modes) > 0) {
			merged := a.saveMemberOptionsCache(remote, agentKind, agentCatalog{
				At:          time.Now().Unix(),
				Config:      e.Config,
				Modes:       e.Modes,
				CurrentMode: e.CurrentMode,
				Commands:    e.Commands,
			})
			if st.memberOptions.key == memberOptionsCacheKey(remote, agentKind) {
				st.memberOptions.catalog = merged
				st.memberOptions.loaded = true
			}
		}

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
		a.notifyChannelsUI()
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
		a.notifyChannelsUI()
		a.notifyChannelApproval(chID, topicID, memID, e.RequestID, agentElicitSummary(e.Request))
	}
	return true
}

func (sess *channelMemberSession) markExited(e acpservice.ExitEvent) {
	sess.started = false
	sess.turnRunning = false
	sess.lastStatus = acpservice.StatusClosed
	sess.lastError = strings.TrimSpace(e.Error)
	if e.Code != 0 || sess.lastError != "" {
		sess.lastStatus = acpservice.StatusFailed
		if sess.lastError == "" {
			sess.lastError = fmt.Sprintf(t("进程退出（退出码 %d）", "Process exited (code %d)"), e.Code)
		}
	}
	sess.request = nil
	sess.elicit = nil
	sess.requestPending, sess.elicitPending = 0, 0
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
	title := fmt.Sprintf(t("群聊需要审批：#%s", "Group approval needed: #%s"), chName)
	if topicTitle != "" {
		title = fmt.Sprintf(t("群聊需要审批：#%s / %s", "Group approval needed: #%s / %s"), chName, topicTitle)
	}
	a.notifyDetailed(title, memName, body, "", true)
}

// channelSetMemberAutoApprove persists a member's AutoApprove toggle and pushes
// the change immediately to every live ACP session of that member across topics.
func (a *App) channelSetMemberAutoApprove(chID string, m channels.Member, enabled bool) {
	st := a.channels
	if !a.channelStoreReady() {
		return
	}
	cur := m
	if fresh, err := a.channelGW().GetMember(m.ID); err == nil {
		cur = fresh
	}
	if cur.AutoApprove == enabled {
		return
	}
	cur.AutoApprove = enabled
	if _, _, err := a.channelUpdateMember(cur); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(chID, st.activeTopicID)
}

// channelSetMemberCompactPercent persists a member's auto-compaction threshold
// and records a local profile override when the member is linked to a profile.
func (a *App) channelSetMemberCompactPercent(chID string, m channels.Member, percent int) {
	st := a.channels
	if !a.channelStoreReady() {
		return
	}
	percent = channels.NormalizeCompactPercent(percent)
	cur := m
	if fresh, err := a.channelGW().GetMember(m.ID); err == nil {
		cur = fresh
	}
	if cur.BillionContext {
		return
	}
	if cur.CompactPercent == percent {
		return
	}
	cur.CompactPercent = percent
	if _, _, err := a.channelUpdateMember(cur); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(chID, st.activeTopicID)
}

// channelSetMemberBillionContext toggles managed billion-context routing for a
// member, records a profile override when linked to a profile, and resets
// active member sessions so the next turn launches with the updated proxy mode.
func (a *App) channelSetMemberBillionContext(chID string, m channels.Member, enabled bool) {
	st := a.channels
	if !a.channelStoreReady() {
		return
	}
	cur := m
	if fresh, err := a.channelGW().GetMember(m.ID); err == nil {
		cur = fresh
	}
	if enabled {
		if err := a.ensureContextEngineDefault(cur.Remote); err != nil {
			a.err = err.Error()
			return
		}
	}
	if enabled && !a.biliHostReady(cur.Remote) {
		a.err = t("请先在对应机器设置中安装 billion-context", "Install billion-context on this machine first")
		return
	}
	if cur.BillionContext == enabled {
		return
	}
	cur.BillionContext = enabled
	if _, _, err := a.channelUpdateMember(cur); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(chID, st.activeTopicID)
}

// channelSetMemberEnabled toggles a member's Enabled state directly from the
// sidebar. Disabling a member immediately cancels any active or queued turns
// across topics and strips the member from pending draft @mentions.
func (a *App) channelSetMemberEnabled(chID string, m channels.Member, enabled bool) {
	st := a.channels
	if st == nil || !a.channelStoreReady() || m.Enabled == enabled {
		return
	}
	if enabled && m.BillionContext {
		if err := a.ensureContextEngineDefault(m.Remote); err != nil {
			a.err = err.Error()
			return
		}
	}
	if err := a.channelSetMemberEnabledWrite(chID, m.ID, enabled); err != nil {
		a.err = err.Error()
		return
	}
	a.refreshChannelsCache(chID, st.activeTopicID)
}

// Both editors have already persisted the change in the shared database.
// Cancel work without sending a second, lossy copy of the member to the daemon.
func (a *App) channelMemberDisabled(chID, memberID string) {
	st := a.channels
	if st != nil && a.agentRPC != nil && !a.daemonUnavailable {
		client := a.agentRPC
		go func() {
			err := client.callRPC(protocol.MethodChannelsCancelMember, map[string]any{"channel_id": chID, "member_id": memberID, "all_topics": true}, nil)
			a.post(func() {
				if a.channels != st {
					return
				}
				if err != nil {
					a.err = err.Error()
				}
				a.refreshDaemonRuntime()
				a.refreshChannelsCache(chID, st.activeTopicID)
			})
		}()
	}
	a.removeMemberFromAllDraftMentions(memberID)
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
