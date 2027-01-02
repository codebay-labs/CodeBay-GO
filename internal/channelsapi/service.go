// Package channelsapi hosts the channels Store, Hub and local MCP dispatch
// inside the daemon process so multi-agent relays survive GUI window closes.
package channelsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/feishu"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitapi"
	"github.com/codebay-labs/codebay-go/internal/gitwriteapi"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

// Options wires daemon dependencies into a channelsapi.Service.
type Options struct {
	FeishuPath string
	DBPath     string
	Agents     *acpservice.Service
	GitRead    *gitapi.Service
	GitWrite   *gitwriteapi.Service
	Settings   *settings.Store
	Broadcast  func(kind string, payload any)
	Projects   *projects.Store
	Files      *files.Service
	// Driver overrides the Hub driver used for channel turns. Daemon wiring
	// leaves it nil; tests use it to capture turns without launching agents.
	Driver channels.Driver
}

// Service owns the daemon-side channels Store, Hub and RPC handlers.
type Service struct {
	dmMu       sync.Mutex
	feishu     *feishu.Service
	sideJobs   *sidequery.Jobs
	sideEngine *sidequery.Engine
	store      *channels.Store
	hub        *channels.Hub
	driver     *daemonDriver
	agents     *acpservice.Service
	gitRead    *gitapi.Service
	gitWrite   *gitwriteapi.Service
	settings   *settings.Store
	broadcast  func(kind string, payload any)
	projects   *projects.Store
	files      *files.Service
}

// New opens dbPath, recovers turns interrupted by a previous daemon crash, and
// wires the in-process Hub and local direct MCP handler.
func New(opts Options) (*Service, error) {
	store, err := channels.Open(opts.DBPath)
	if err != nil {
		return nil, err
	}
	if err := store.RecoverInterrupted(time.Now()); err != nil {
		_ = store.Close()
		return nil, err
	}
	if err := store.RecoverDeliverables(); err != nil {
		_ = store.Close()
		return nil, err
	}
	// Best-effort correction of unmistakable legacy path-only titles.
	// A title repair failure must not prevent the daemon from starting.
	if _, err := store.RepairLegacyPathTopicTitles(); err != nil {
		fmt.Fprintln(os.Stderr, "channel topic title repair:", err)
	}
	svc := &Service{
		store:     store,
		agents:    opts.Agents,
		gitRead:   opts.GitRead,
		gitWrite:  opts.GitWrite,
		settings:  opts.Settings,
		broadcast: opts.Broadcast,
		projects:  opts.Projects,
		files:     opts.Files,
	}
	if svc.files == nil {
		svc.files = files.New()
	}
	svc.driver = newDaemonDriver(svc)
	hubDriver := channels.Driver(svc.driver)
	if opts.Driver != nil {
		hubDriver = opts.Driver
	}
	svc.hub = channels.NewHub(store, hubDriver, nil)
	svc.hub.SetWorkspaceIsolator(svc.driver)
	svc.hub.SetSnapshotter(svc.driver)
	engine := sidequery.New(store, svc.hub, opts.Settings)
	svc.sideJobs = sidequery.NewJobs(engine)
	svc.sideEngine = engine
	if opts.FeishuPath != "" {
		svc.feishu, err = feishu.Open(opts.FeishuPath, store, svc.hub, combinedInputService{svc: svc}, svc.emitMeta)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Feishu disabled:", err)
		} else {
			svc.feishu.SetSideQuery(engine)
		}
	}
	svc.hub.SetOnEvent(func(ev channels.ChangeEvent) {
		// Never fire external IM sync notifications on pure state-sync/reset/rewind
		// broadcasts; only real message/turn updates should wake Feishu.
		if svc.feishu != nil && ev.Kind != channels.ChangeStreamDelta && !protocol.IsStateSync(ev.Reason) {
			svc.feishu.Notify(ev.TopicID)
		}
		if svc.broadcast != nil {
			svc.broadcast(protocol.EventChannelEvent, ev)
		}
	})
	if svc.agents != nil {
		svc.agents.MCP.SetDirectHandler(func(t channelmcp.Ticket, c channelmcp.Call) channelmcp.Result {
			return svc.hub.ChannelTool("", t, c)
		})
	}
	return svc, nil
}

// Store exposes the underlying store for daemon tests.
func (s *Service) Store() *channels.Store { return s.store }

// Hub exposes the hosted Hub for daemon tests and wiring.
func (s *Service) Hub() *channels.Hub { return s.hub }

// SetRemoteBridge attaches an SSH bridge for remote members.
func (s *Service) SetRemoteBridge(b RemoteBridge) {
	s.driver.setRemote(b)
}

// NotifyTopic wakes Feishu sync for a topic (used when remote pending inputs change).
func (s *Service) NotifyTopic(topicID string) {
	if s.feishu != nil && topicID != "" {
		s.feishu.Notify(topicID)
	}
}

// requireMeshTarget gates node-local execution controls but not replica-safe
// collaboration reads, metadata edits, attachments or knowledge writes.
func (s *Service) requireMeshTarget(channel, topic, member string) error {
	if s.store == nil {
		return nil
	}
	if err := s.store.RequireExecutionTarget(channel, topic, member); err != nil {
		return protocol.Errorf(protocol.CodeConflict, "%s", err.Error())
	}
	return nil
}

// RequirePairedChannelOwner protects direct agent controls exposed to paired
// devices. Trusted SSH/IPC forwarding to the actual provider host remains
// valid even when the initiating channel owner is another mesh node.
func (s *Service) RequirePairedChannelOwner(ctx context.Context, raw json.RawMessage) error {
	caller, ok := protocol.CallerFromContext(ctx)
	if !ok || caller == nil || !caller.IsRestricted() {
		return nil
	}
	var p struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	if ch, topic, member, ok := channels.ParseSessionKey(p.ID); ok {
		return s.requireMeshTarget(ch, topic, member)
	}
	return nil
}

// Approve forwards agent.approve to the remote bridge when raw targets a remote
// channel session.
func (s *Service) Approve(ctx context.Context, raw json.RawMessage) (bool, any, error) {
	if err := s.RequirePairedChannelOwner(ctx, raw); err != nil {
		return true, nil, err
	}
	if rb, ok := s.driver.getRemote().(RemoteInputBridge); ok && rb != nil {
		return rb.Approve(ctx, raw)
	}
	return false, nil, nil
}

// Elicit forwards agent.elicit to the remote bridge when raw targets a remote
// channel session.
func (s *Service) Elicit(ctx context.Context, raw json.RawMessage) (bool, any, error) {
	if err := s.RequirePairedChannelOwner(ctx, raw); err != nil {
		return true, nil, err
	}
	if rb, ok := s.driver.getRemote().(RemoteInputBridge); ok && rb != nil {
		return rb.Elicit(ctx, raw)
	}
	return false, nil, nil
}

// PrewarmRemotes asynchronously connects the remote bridge to enabled SSH hosts
// configured in channels so Feishu turns do not block on first handshake.
func (s *Service) PrewarmRemotes() {
	rp, ok := s.driver.getRemote().(RemoteStatusProvider)
	if !ok || rp == nil || s.store == nil {
		return
	}
	disabled := map[string]bool{}
	if s.settings != nil {
		if doc, err := s.settings.Load(); err == nil {
			switch v := doc.Values["projectDisabledMachineHosts"].(type) {
			case []string:
				for _, h := range v {
					disabled[strings.TrimSpace(h)] = true
				}
			case []any:
				for _, item := range v {
					if h, ok := item.(string); ok {
						disabled[strings.TrimSpace(h)] = true
					}
				}
			}
		}
	}
	chs, err := s.store.ListChannels()
	if err != nil {
		return
	}
	seen := map[string]bool{}
	var hosts []string
	for _, ch := range chs {
		for _, m := range ch.Members {
			if !m.Enabled {
				continue
			}
			if h := strings.TrimSpace(m.Remote); h != "" && !disabled[h] && !seen[h] {
				seen[h] = true
				hosts = append(hosts, h)
			}
		}
	}
	if len(hosts) > 0 {
		rp.Prewarm(hosts)
	}
}

func (s *Service) remoteStatus(context.Context, json.RawMessage) (any, error) {
	if rp, ok := s.driver.getRemote().(RemoteStatusProvider); ok && rp != nil {
		return rp.Status(), nil
	}
	return map[string]any{}, nil
}

// OnAgentEvent routes ACP daemon events belonging to "chan:" sessions into Hub.
func (s *Service) OnAgentEvent(kind string, payload any) {
	s.driver.OnAgentEvent(kind, payload)
}

// Close releases the channels database when the daemon itself shuts down.
func (s *Service) Close() {
	if s.sideJobs != nil {
		s.sideJobs.Close()
	}
	if s.feishu != nil {
		s.feishu.Close()
	}
	if rb, ok := s.driver.getRemote().(RemoteInputBridge); ok && rb != nil {
		rb.Close()
	}
	if s.agents != nil {
		s.agents.MCP.SetDirectHandler(nil)
	}
	if s.store != nil {
		_ = s.store.Close()
	}
}

// Register mounts all channels.* control-plane RPC methods on reg.
func (s *Service) Register(reg *rpc.Registry) {
	if s.feishu != nil {
		// Feishu RPC proxies the local bridge control channel to the desktop UI.
		reg.RegisterWithMeta(protocol.MethodFeishuRPC, rpc.LocalOnlyMeta(true, false), s.feishu.RPC)
		reg.RegisterWithMeta(protocol.MethodFeishuRPCV2, rpc.LocalOnlyMeta(true, false), s.feishu.RPC)
		reg.RegisterWithMeta(protocol.MethodFeishuRPCV3, rpc.LocalOnlyMeta(true, false), s.feishu.RPC)
		reg.RegisterWithMeta(protocol.MethodFeishuRPCV4, rpc.LocalOnlyMeta(true, false), s.feishu.RPC)
	}
	reg.RegisterWithMeta(protocol.MethodChannelsList, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.list)
	reg.RegisterWithMeta(protocol.MethodChannelsPreviews, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), func(ctx context.Context, _ json.RawMessage) (any, error) {
		return s.store.TopicPreviews(ctx)
	})
	reg.RegisterWithMeta(protocol.MethodChannelsGet, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.get)
	reg.RegisterWithMeta(protocol.MethodChannelsOpenDM, rpc.ScopedMeta(true, false, protocol.ScopeChatSend), s.openDM)
	reg.RegisterWithMeta(protocol.MethodChannelsCreate, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.create)
	reg.RegisterWithMeta(protocol.MethodChannelsUpdate, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.update)
	reg.RegisterWithMeta(protocol.MethodChannelsDelete, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.delete)
	reg.RegisterWithMeta(protocol.MethodChannelsSetHiddenInAll, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.channelSetHiddenInAll)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicCreate, rpc.ScopedMeta(true, false, protocol.ScopeChatSend), s.topicCreate)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicUpdate, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.topicUpdate)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicSetStatus, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.topicSetStatus)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicDelete, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.topicDelete)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicClear, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.topicClear)
	reg.RegisterWithMeta(protocol.MethodChannelsMemberAdd, rpc.ScopedMeta(true, false, protocol.ScopeMembersWrite), s.memberAdd)
	reg.RegisterWithMeta(protocol.MethodChannelsMemberUpdate, rpc.ScopedMeta(true, false, protocol.ScopeMembersWrite), s.memberUpdate)
	reg.RegisterWithMeta(protocol.MethodChannelsMemberDelete, rpc.ScopedMeta(true, true, protocol.ScopeMembersWrite), s.memberDelete)
	reg.RegisterWithMeta(protocol.MethodChannelsMemberSetEnabled, rpc.ScopedMeta(true, false, protocol.ScopeMembersWrite), s.memberSetEnabled)
	reg.RegisterWithMeta(protocol.MethodChannelsPolicyAdd, rpc.LocalOnlyMeta(true, false), s.policyAdd)
	reg.RegisterWithMeta(protocol.MethodChannelsPolicyUpdate, rpc.LocalOnlyMeta(true, false), s.policyUpdate)
	reg.RegisterWithMeta(protocol.MethodChannelsPolicyRemove, rpc.LocalOnlyMeta(true, true), s.policyRemove)
	reg.RegisterWithMeta(protocol.MethodChannelsMessagesList, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.messagesList)
	reg.RegisterWithMeta(protocol.MethodChannelsMessagesPage, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.messagesPage)
	reg.RegisterWithMeta(protocol.MethodChannelsMessageTools, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.messagesTools)
	reg.RegisterWithMeta(protocol.MethodChannelsInputReceipts, rpc.LocalOnlyMeta(false, true), s.inputReceipts)
	reg.RegisterWithMeta(protocol.MethodChannelsFilePreview, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead), s.filePreview)
	reg.RegisterWithMeta(protocol.MethodChannelsSend, rpc.ScopedMeta(true, false, protocol.ScopeChatSend), s.send)
	reg.RegisterWithMeta(protocol.MethodChannelsSideStart, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.sideStart)
	reg.RegisterWithMeta(protocol.MethodChannelsSidePoll, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), s.sidePoll)
	reg.RegisterWithMeta(protocol.MethodChannelsSideCancel, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.sideCancel)
	reg.RegisterWithMeta(protocol.MethodChannelsSideMetrics, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), func(context.Context, json.RawMessage) (any, error) { return s.sideEngine.Metrics(), nil })
	reg.RegisterWithMeta(protocol.MethodChannelsEditAndRerun, rpc.ScopedMeta(true, false, protocol.ScopeChatSend), s.editAndRerun)
	reg.RegisterWithMeta(protocol.MethodChannelsResend, rpc.ScopedMeta(true, false, protocol.ScopeChatSend), s.resend)
	reg.RegisterWithMeta(protocol.MethodChannelsDeleteMessage, rpc.ScopedMeta(true, false, protocol.ScopeChatSend), s.deleteMessage)
	reg.RegisterWithMeta(protocol.MethodChannelsCancelTopic, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.cancelTopic)
	reg.RegisterWithMeta(protocol.MethodChannelsCancelMember, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.cancelMember)
	reg.RegisterWithMeta(protocol.MethodChannelsPause, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.pause)
	reg.RegisterWithMeta(protocol.MethodChannelsResetMember, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.resetMember)
	reg.RegisterWithMeta(protocol.MethodChannelsQueuePromote, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.queuePromote)
	reg.RegisterWithMeta(protocol.MethodChannelsQueueRemove, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.queueRemove)
	reg.RegisterWithMeta(protocol.MethodChannelsQueueClear, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.queueClear)
	reg.RegisterWithMeta(protocol.MethodChannelsWorkspaceGet, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead), s.workspaceGet)
	reg.RegisterWithMeta(protocol.MethodChannelsCloseNote, rpc.ScopedMeta(true, false, protocol.ScopeChatSend), s.closeNote)
	reg.RegisterWithMeta(protocol.MethodChannelsSearch, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.search)
	reg.RegisterWithMeta(protocol.MethodChannelsDeliverablesList, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead), s.deliverables)
	reg.RegisterWithMeta(protocol.MethodChannelsDeliverablesArtifactBlob, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead).HostRouted(), s.deliverableArtifactBlob)
	reg.RegisterWithMeta(protocol.MethodChannelsDeliverablesBlob, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead).HostRouted(), s.deliverableBlob)
	reg.RegisterWithMeta(protocol.MethodChannelsDeliverablesMilestone, rpc.ScopedMeta(true, false, protocol.ScopeChatSend), s.deliverableMilestone)
	reg.RegisterWithMeta(protocol.MethodChannelsArtifacts, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead), s.artifacts)
	reg.RegisterWithMeta(protocol.MethodChannelsPublishFile, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite), s.publishFile)
	reg.RegisterWithMeta(protocol.MethodChannelsReadArtifact, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead), s.readArtifact)
	reg.RegisterWithMeta(protocol.MethodChannelsRemoveWorktree, rpc.ScopedMeta(true, true, protocol.ScopeGitWrite), s.removeWorktree)
	reg.RegisterWithMeta(protocol.MethodChannelsRuntimeSnapshot, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), s.runtimeSnapshot)
	reg.RegisterWithMeta(protocol.MethodChannelsRemoteStatus, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), s.remoteStatus)
	reg.RegisterWithMeta(protocol.MethodChannelsPendingInputs, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), s.pendingInputs)
	reg.RegisterWithMeta(protocol.MethodChannelsProfilesList, rpc.ScopedMeta(false, true, protocol.ScopeProfilesRead), s.profilesList)
	reg.RegisterWithMeta(protocol.MethodChannelsProfilesSave, rpc.ScopedMeta(true, false, protocol.ScopeProfilesWrite), s.profilesSave)
	reg.RegisterWithMeta(protocol.MethodChannelsProfilesDelete, rpc.ScopedMeta(true, true, protocol.ScopeProfilesWrite), s.profilesDelete)
	reg.RegisterWithMeta(protocol.MethodChannelsProfilesSync, rpc.ScopedMeta(true, false, protocol.ScopeProfilesWrite), s.profilesSync)
	reg.RegisterWithMeta(protocol.MethodChannelsProfilesUnlinkAll, rpc.ScopedMeta(true, true, protocol.ScopeProfilesWrite), s.profilesUnlinkAll)
	reg.RegisterWithMeta(protocol.MethodChannelsProfilesPromote, rpc.ScopedMeta(true, false, protocol.ScopeProfilesWrite), s.profilesPromote)
	reg.RegisterWithMeta(protocol.MethodChannelsProfilesDuplicate, rpc.ScopedMeta(true, false, protocol.ScopeProfilesWrite), s.profilesDuplicate)
	reg.RegisterWithMeta(protocol.MethodChannelsKnowledgeList, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.knowledgeList)
	reg.RegisterWithMeta(protocol.MethodChannelsKnowledgeSave, rpc.ScopedMeta(true, false, protocol.ScopeRuntimeControl), s.knowledgeSave)
	reg.RegisterWithMeta(protocol.MethodChannelsKnowledgeDelete, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.knowledgeDelete)
	reg.RegisterWithMeta(protocol.MethodChannelsKnowledgeSearch, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.knowledgeSearch)
	reg.RegisterWithMeta(protocol.MethodChannelsArchivesList, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.archivesList)
	reg.RegisterWithMeta(protocol.MethodChannelsArchiveGet, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.archiveGet)
	reg.RegisterWithMeta(protocol.MethodChannelsArchiveDelete, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.archiveDelete)
	reg.RegisterWithMeta(protocol.MethodChannelsSnapshotList, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead), s.snapshotList)
	reg.RegisterWithMeta(protocol.MethodChannelsSnapshotDiff, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead), s.snapshotDiff)
	reg.RegisterWithMeta(protocol.MethodChannelsSnapshotRevert, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite), s.snapshotRevert)
	// Phase-1 control-plane RPCs: daemon-side implementations of channels
	// operations the desktop previously executed against its local store.
	reg.RegisterWithMeta(protocol.MethodChannelsChannelPreviews, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.channelPreviews)
	reg.RegisterWithMeta(protocol.MethodChannelsSetAvatar, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.channelSetAvatar)
	reg.RegisterWithMeta(protocol.MethodChannelsSetPinned, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.channelSetPinned)
	reg.RegisterWithMeta(protocol.MethodChannelsKnownSessions, rpc.LocalOnlyMeta(false, true), s.knownSessions)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicDefault, rpc.ScopedMeta(true, true, protocol.ScopeChatSend), s.topicDefault)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicGet, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.topicGet)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicState, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.topicState)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicMemberState, rpc.LocalOnlyMeta(false, true), s.topicMemberState)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicSetVerify, rpc.LocalOnlyMeta(true, true), s.topicSetVerify)
	reg.RegisterWithMeta(protocol.MethodChannelsTopicPostSystemNote, rpc.LocalOnlyMeta(true, false), s.topicPostSystemNote)
	reg.RegisterWithMeta(protocol.MethodChannelsThreadSummaries, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.threadSummaries)
	reg.RegisterWithMeta(protocol.MethodChannelsThreadOpen, rpc.ScopedMeta(true, true, protocol.ScopeChatSend), s.threadOpen)
	reg.RegisterWithMeta(protocol.MethodChannelsMemberGet, rpc.ScopedMeta(false, true, protocol.ScopeMembersRead), s.memberGet)
	reg.RegisterWithMeta(protocol.MethodChannelsProfilesGet, rpc.ScopedMeta(false, true, protocol.ScopeProfilesRead), s.profilesGet)
	reg.RegisterWithMeta(protocol.MethodChannelsMessagesGet, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.messagesGet)
	reg.RegisterWithMeta(protocol.MethodChannelsMessagesSearchIDs, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.messagesSearchIDs)
	reg.RegisterWithMeta(protocol.MethodChannelsEditPreview, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.editPreview)
	reg.RegisterWithMeta(protocol.MethodChannelsKnowledgeSaveMessage, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), s.knowledgeSaveMessage)
	reg.RegisterWithMeta(protocol.MethodChannelsKnowledgeSavedIDs, rpc.ScopedMeta(false, true, protocol.ScopeChatRead), s.knowledgeSavedIDs)
}

func decodeParams(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return nil
}

func (s *Service) emitMeta(chID, topicID string) {
	if s.feishu != nil {
		s.feishu.Notify(topicID)
	}
	if s.broadcast != nil {
		s.broadcast(protocol.EventChannelEvent, channels.ChangeEvent{
			Kind:      channels.ChangeMeta,
			ChannelID: chID,
			TopicID:   topicID,
		})
	}
}

func (s *Service) list(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Mobile bool `json:"mobile"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	list, err := s.store.ListChannels()
	if err != nil {
		return list, err
	}
	if p.Mobile {
		return mobileChannels(list), nil
	}
	return channelsWithWireMeta(list), nil
}

func (s *Service) get(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	ch, err := s.store.GetChannel(p.ID)
	if err != nil {
		return nil, err
	}
	return channelWithWireMeta(ch), nil
}

func (s *Service) create(_ context.Context, raw json.RawMessage) (any, error) {
	var ch channels.Channel
	if err := decodeParams(raw, &ch); err != nil {
		return nil, err
	}
	out, err := s.store.CreateChannel(ch)
	if err == nil {
		s.emitMeta(out.ID, "")
	}
	if err != nil {
		return nil, err
	}
	return channelWithWireMeta(out), nil
}

func (s *Service) update(_ context.Context, raw json.RawMessage) (any, error) {
	var ch channels.Channel
	if err := decodeParams(raw, &ch); err != nil {
		return nil, err
	}
	out, err := s.store.UpdateChannel(ch)
	if err == nil {
		s.emitMeta(out.ID, "")
	}
	if err != nil {
		return nil, err
	}
	return channelWithWireMeta(out), nil
}

func (s *Service) delete(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	ch, err := s.store.GetChannel(p.ID)
	if err != nil {
		return nil, err
	}
	s.hub.NotifyChannelDeleted(ch)
	err = s.store.DeleteChannel(p.ID)
	if err == nil {
		s.emitMeta(p.ID, "")
	}
	return map[string]bool{"ok": err == nil}, err
}

// memberRPCPayload carries Avatar explicitly on the control-plane RPC wire
// while keeping channels.Member.Avatar json:"-" out of agent prompts.
type memberRPCPayload struct {
	channels.Member
	Avatar *string `json:"avatar,omitempty"`
}

type memberRPCResponse struct {
	channels.Member
	Avatar string `json:"avatar,omitempty"`
}

func memberWithAvatar(m channels.Member) memberRPCResponse {
	return memberRPCResponse{Member: m, Avatar: m.Avatar}
}

// channelRPCResponse preserves Channel.KnowledgeCount and Member.Avatar on the
// control-plane RPC wire while those fields stay json:"-" in internal/channels
// so agent prompts and persisted payloads do not grow.
type channelRPCResponse struct {
	channels.Channel
	KnowledgeCount int                 `json:"knowledge_count,omitempty"`
	Members        []memberRPCResponse `json:"members,omitempty"`
}

func channelWithWireMeta(ch channels.Channel) channelRPCResponse {
	out := channelRPCResponse{Channel: ch, KnowledgeCount: ch.KnowledgeCount}
	if len(ch.Members) > 0 {
		out.Members = make([]memberRPCResponse, 0, len(ch.Members))
		for _, m := range ch.Members {
			out.Members = append(out.Members, memberWithAvatar(m))
		}
	}
	return out
}

func channelsWithWireMeta(list []channels.Channel) []channelRPCResponse {
	out := make([]channelRPCResponse, 0, len(list))
	for _, ch := range list {
		out = append(out, channelWithWireMeta(ch))
	}
	return out
}

// Resolve the member or profile locally. Never accept arbitrary agent settings
// from a phone client.
func (s *Service) openDM(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ProfileID string `json:"profile_id"`
		GroupID   string `json:"group_id"`
		MemberID  string `json:"member_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	s.dmMu.Lock()
	defer s.dmMu.Unlock()
	if pid := strings.TrimSpace(p.ProfileID); pid != "" {
		prof, err := s.store.GetMemberProfile(pid)
		if err != nil {
			return nil, err
		}
		dm, err := s.store.FindOrCreateDMByProfile(prof)
		if err != nil {
			return nil, err
		}
		s.emitMeta(dm.ID, "")
		return map[string]any{"id": dm.ID, "channel": channelWithWireMeta(dm)}, nil
	}
	ch, err := s.store.GetChannel(p.GroupID)
	if err != nil {
		return nil, err
	}
	member, ok := ch.MemberByID(p.MemberID)
	if ch.IsDM() || !ok || !member.Enabled {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid group member")
	}
	dm, err := s.store.CreateDMChannel(member, member.ProfileID)
	if err != nil {
		return nil, err
	}
	s.emitMeta(dm.ID, "")
	return map[string]any{"id": dm.ID, "channel": channelWithWireMeta(dm)}, nil
}

func (s *Service) topicCreate(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		channels.Topic
		AutoTitle bool `json:"auto_title,omitempty"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	out, err := s.store.CreateTopic(p.Topic, p.AutoTitle)
	if err == nil {
		s.emitMeta(out.ChannelID, out.ID)
	}
	return out, err
}

func (s *Service) topicUpdate(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		channels.Topic
		AutoTitle bool `json:"auto_title,omitempty"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	out, err := s.store.UpdateTopic(p.Topic, p.AutoTitle)
	if err == nil {
		s.emitMeta(out.ChannelID, out.ID)
	}
	return out, err
}

func (s *Service) channelSetHiddenInAll(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID     string `json:"id"`
		Hidden bool   `json:"hidden"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ID) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	if err := s.store.SetChannelHiddenInAll(p.ID, p.Hidden); err != nil {
		return nil, err
	}
	s.emitMeta(p.ID, "")
	return map[string]bool{"ok": true}, nil
}

func (s *Service) topicSetStatus(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string `json:"topic_id"`
		Status  string `json:"status"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.TopicID) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	top, err := s.store.GetTopic(p.TopicID)
	if err != nil {
		return nil, err
	}
	if top.IsMain {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "main topic status cannot be changed")
	}
	if err := s.store.SetTopicStatus(top.ID, channels.TopicStatus(p.Status)); err != nil {
		return nil, err
	}
	out, err := s.store.GetTopic(top.ID)
	if err != nil {
		return nil, err
	}
	s.emitMeta(top.ChannelID, top.ID)
	return out, nil
}

func (s *Service) topicDelete(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string `json:"topic_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	chID, err := s.store.DeleteTopic(p.TopicID)
	if err != nil {
		return nil, err
	}
	s.hub.NotifyTopicDeleted(chID, p.TopicID)
	s.emitMeta(chID, "")
	return map[string]string{"channel_id": chID}, nil
}

func (s *Service) topicClear(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		Backup    bool   `json:"backup,omitempty"`
		Title     string `json:"title,omitempty"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, ""); err != nil {
		return nil, err
	}
	if p.Backup {
		arc, err := s.hub.ArchiveAndClearTopic(p.ChannelID, p.TopicID, p.Title)
		if err == nil {
			s.emitMeta(p.ChannelID, p.TopicID)
		}
		return map[string]any{"ok": err == nil, "archive": arc}, err
	}
	err := s.hub.ClearTopic(p.ChannelID, p.TopicID)
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) memberAdd(_ context.Context, raw json.RawMessage) (any, error) {
	var p memberRPCPayload
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	m := p.Member
	if p.Avatar != nil {
		m.Avatar = *p.Avatar
	}
	out, err := s.store.AddMember(m)
	if err == nil {
		s.emitMeta(out.ChannelID, "")
	}
	return memberWithAvatar(out), err
}

func (s *Service) memberUpdate(_ context.Context, raw json.RawMessage) (any, error) {
	var p memberRPCPayload
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	m := p.Member
	old, err := s.store.GetMember(m.ID)
	if err != nil {
		return nil, err
	}
	if p.Avatar != nil {
		m.Avatar = *p.Avatar
	} else {
		m.Avatar = old.Avatar
	}
	updated, endpointChanged, err := s.store.UpdateMember(m)
	if err != nil {
		return nil, err
	}
	if endpointChanged {
		s.hub.NotifyMemberEndpointChanged(updated.ChannelID, updated.ID)
	} else if ch, err := s.store.GetChannel(updated.ChannelID); err == nil {
		s.driver.PushMemberSettings(ch, old, updated)
	}
	if old.Enabled && !updated.Enabled {
		s.hub.CancelMemberAllTopics(updated.ChannelID, updated.ID)
	}
	s.emitMeta(updated.ChannelID, "")
	return map[string]any{"member": memberWithAvatar(updated), "endpoint_changed": endpointChanged}, nil
}

func (s *Service) memberSetEnabled(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		MemberID  string `json:"member_id"`
		Enabled   bool   `json:"enabled"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.store.SetMemberEnabled(p.ChannelID, p.MemberID, p.Enabled); err != nil {
		return nil, err
	}
	if !p.Enabled {
		s.hub.CancelMemberAllTopics(p.ChannelID, p.MemberID)
	}
	s.emitMeta(p.ChannelID, "")
	return map[string]bool{"ok": true}, nil
}

func (s *Service) memberDelete(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		MemberID  string `json:"member_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	m, err := s.store.GetMember(p.MemberID)
	if err != nil {
		return nil, err
	}
	if p.ChannelID != "" && p.ChannelID != m.ChannelID {
		return nil, channels.ErrNotFound
	}
	s.hub.NotifyMemberEndpointChanged(m.ChannelID, m.ID)
	chID, err := s.store.DeleteMember(m.ID)
	if err == nil {
		s.emitMeta(chID, "")
	}
	return map[string]string{"channel_id": chID}, err
}

func (s *Service) policyAdd(_ context.Context, raw json.RawMessage) (any, error) {
	var r policy.Rule
	if err := decodeParams(raw, &r); err != nil {
		return nil, err
	}
	out, err := s.store.AddPolicy(r)
	if err == nil {
		if ch, chErr := s.store.GetChannel(out.ChannelID); chErr == nil {
			s.driver.PushChannelPolicies(ch)
		}
		s.emitMeta(out.ChannelID, "")
	}
	return out, err
}

func (s *Service) policyUpdate(_ context.Context, raw json.RawMessage) (any, error) {
	var r policy.Rule
	if err := decodeParams(raw, &r); err != nil {
		return nil, err
	}
	out, err := s.store.UpdatePolicy(r)
	if err == nil {
		if ch, chErr := s.store.GetChannel(out.ChannelID); chErr == nil {
			s.driver.PushChannelPolicies(ch)
		}
		s.emitMeta(out.ChannelID, "")
	}
	return out, err
}

func (s *Service) policyRemove(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		ID        string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	err := s.store.RemovePolicy(p.ChannelID, p.ID)
	if err == nil {
		if ch, chErr := s.store.GetChannel(p.ChannelID); chErr == nil {
			s.driver.PushChannelPolicies(ch)
		}
		s.emitMeta(p.ChannelID, "")
	}
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) messagesList(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string `json:"topic_id"`
		Limit   int    `json:"limit"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	return s.store.ListTopicMessages(p.TopicID, p.Limit)
}

func (s *Service) messagesPage(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.MessagePageParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.View != "" && p.View != "compact" && p.View != "full" || p.MaxBytes < 0 || pageBudget(true, p.MaxBytes) < 4096 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid projection")
	}
	caller, _ := protocol.CallerFromContext(ctx)
	p.Mobile = p.Mobile || p.View == "compact" || caller.IsRestricted()
	if p.Mobile && p.Part != "" {
		var id int64
		var offset int
		var revision string
		if n, err := fmt.Sscanf(p.Part, "%d:%d:%s", &id, &offset, &revision); err != nil || n != 3 || id <= 0 || offset <= 0 || len(revision) != 64 {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid continuation")
		}
		msgs, _, _, err := s.store.TopicPage(p.TopicID, id, false, 1)
		if err != nil {
			return nil, err
		}
		if len(msgs) != 1 || msgs[0].ID != id {
			return nil, protocol.Errorf(protocol.CodeNotFound, "message unavailable")
		}
		return mobileTextPart(msgs[0], offset, revision, pageBudget(true, p.MaxBytes))
	}
	msgs, older, newer, err := s.store.TopicPage(p.TopicID, p.Anchor, p.Forward, p.Limit)
	if err != nil {
		return nil, err
	}
	return projectPage(msgs, older, newer, p.Forward, p.Mobile, p.MaxBytes)
}

func (s *Service) messagesTools(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID   string `json:"topic_id"`
		MessageID int64  `json:"message_id"`
		Before    int    `json:"before"`
		Limit     int    `json:"limit"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.TopicID) == "" || p.MessageID <= 0 || p.Before < 0 || p.Limit < 0 || p.Limit > mobileMaxTools {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid params")
	}
	msg, err := s.store.TopicMessage(p.TopicID, p.MessageID)
	if err != nil {
		return nil, err
	}
	rows, total, start := mobileToolPage(msg.Tools, p.Before, p.Limit)
	return map[string]any{"tools": rows, "total": total, "start": start, "older": start > 0}, nil
}

func (s *Service) send(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string      `json:"channel_id"`
		TopicID   string      `json:"topic_id"`
		Text      string      `json:"text"`
		Members   []string    `json:"members,omitempty"`
		Images    []acp.Image `json:"images,omitempty"`
		Immediate bool        `json:"immediate,omitempty"`
		ReplyTo   int64       `json:"reply_to,omitempty"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, ""); err != nil {
		return nil, err
	}
	return s.hub.SendUserReply(ctx, p.ChannelID, p.TopicID, p.Text, p.Members, p.Images, p.Immediate, p.ReplyTo)
}

func (s *Service) editAndRerun(ctx context.Context, raw json.RawMessage) (any, error) {
	var p channels.EditRequest
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.RevertWorkspace {
		if caller, ok := protocol.CallerFromContext(ctx); ok && caller.IsRestricted() && !caller.HasScope(protocol.ScopeFilesWrite) {
			return nil, protocol.Errorf(protocol.CodeForbiddenScope,
				"reverting workspace changes requires scope %s", protocol.ScopeFilesWrite)
		}
	}
	msg, err := s.hub.EditAndRerun(ctx, p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"message_id": msg.ID}, nil
}

func (s *Service) resend(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		MessageID int64  `json:"message_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, ""); err != nil {
		return nil, err
	}
	err := s.hub.ResendMessage(ctx, p.ChannelID, p.TopicID, p.MessageID)
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) deleteMessage(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		MessageID int64  `json:"message_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	err := s.hub.DeleteMessage(p.ChannelID, p.TopicID, p.MessageID)
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) cancelTopic(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, ""); err != nil {
		return nil, err
	}
	s.hub.CancelTopic(p.ChannelID, p.TopicID)
	return map[string]bool{"ok": true}, nil
}

func (s *Service) cancelMember(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		AllTopics bool   `json:"all_topics"`
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		MemberID  string `json:"member_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, p.MemberID); err != nil {
		return nil, err
	}
	if p.AllTopics {
		if p.ChannelID == "" || p.MemberID == "" || p.TopicID != "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "all_topics requires channel_id and member_id only")
		}
		s.hub.CancelMemberAllTopics(p.ChannelID, p.MemberID)
		s.emitMeta(p.ChannelID, "")
	} else {
		s.hub.CancelMember(p.ChannelID, p.TopicID, p.MemberID)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Service) pause(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		Paused    bool   `json:"paused"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, ""); err != nil {
		return nil, err
	}
	s.hub.SetTopicPaused(p.ChannelID, p.TopicID, p.Paused)
	return map[string]bool{"ok": true}, nil
}

func (s *Service) resetMember(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		MemberID  string `json:"member_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, p.MemberID); err != nil {
		return nil, err
	}
	err := s.hub.ResetTopicMember(p.ChannelID, p.TopicID, p.MemberID)
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) queuePromote(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		MemberID  string `json:"member_id"`
		ItemID    string `json:"item_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, p.MemberID); err != nil {
		return nil, err
	}
	s.hub.PromoteQueued(p.ChannelID, p.TopicID, p.MemberID, p.ItemID)
	return map[string]bool{"ok": true}, nil
}

func (s *Service) queueRemove(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		MemberID  string `json:"member_id"`
		ItemID    string `json:"item_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, p.MemberID); err != nil {
		return nil, err
	}
	s.hub.RemoveQueued(p.ChannelID, p.TopicID, p.MemberID, p.ItemID)
	return map[string]bool{"ok": true}, nil
}

func (s *Service) queueClear(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		MemberID  string `json:"member_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, p.MemberID); err != nil {
		return nil, err
	}
	s.hub.ClearQueued(p.ChannelID, p.TopicID, p.MemberID)
	return map[string]bool{"ok": true}, nil
}

func (s *Service) workspaceGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string `json:"topic_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	w, err := s.store.Workspace(p.TopicID)
	if err != nil {
		return nil, err
	}
	files, _ := s.store.Artifacts(p.TopicID, false)
	wts, _ := s.store.ListTopicWorktrees(p.TopicID)
	syncMap, _, latest, _ := s.store.ListTopicMemberSync(p.TopicID)
	return map[string]any{
		"workspace": w,
		"artifacts": files,
		"worktrees": wts,
		"sync":      syncMap,
		"latest":    latest,
	}, nil
}

func (s *Service) closeNote(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string        `json:"topic_id"`
		Note    channels.Note `json:"note"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	err := s.store.CloseNote(p.TopicID, p.Note)
	if err == nil {
		if top, e := s.store.GetTopic(p.TopicID); e == nil && s.broadcast != nil {
			s.broadcast(protocol.EventChannelEvent, channels.ChangeEvent{Kind: channels.ChangeWorkspace, ChannelID: top.ChannelID, TopicID: top.ID})
		}
	}
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) search(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string `json:"topic_id"`
		Query   string `json:"query"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	text, err := s.store.Search(p.TopicID, p.Query)
	if err != nil {
		return nil, err
	}
	return map[string]string{"text": text}, nil
}

func (s *Service) artifacts(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string `json:"topic_id"`
		Patches bool   `json:"patches"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	return s.store.Artifacts(p.TopicID, p.Patches)
}

func (s *Service) checkBlobTopic(ctx context.Context, topic, group string) error {
	if protocol.BlobFromContext(ctx) == nil {
		return nil
	}
	top, err := s.store.GetTopic(topic)
	if err != nil {
		return mapStoreErr(err)
	}
	if group != "" && top.ChannelID != group {
		return protocol.Errorf(protocol.CodeNotFound, "topic not found")
	}
	ch, err := s.store.GetChannel(top.ChannelID)
	if err != nil {
		return mapStoreErr(err)
	}
	if !ch.Collaboration.SharedFilesEnabled() {
		return protocol.Errorf(protocol.CodeForbiddenScope, "shared files disabled")
	}
	return nil
}

// publishFile shares a local file into a topic. Small files may travel inline
// through Data; desktop clients on the local IPC socket can instead hand over a
// host Path so a 16 MiB attachment never has to be base64-encoded inside a
// single RPC frame. Paired devices are never allowed to read host paths.
func (s *Service) publishFile(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		GroupID string `json:"group_id"`
		TopicID string `json:"topic_id"`
		Name    string `json:"name"`
		Data    []byte `json:"data"`
		Path    string `json:"path"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.checkBlobTopic(ctx, p.TopicID, p.GroupID); err != nil {
		return nil, err
	}
	if b := protocol.BlobFromContext(ctx); b != nil {
		p.Data = b.Data
	}
	if strings.TrimSpace(p.Path) != "" {
		caller, ok := protocol.CallerFromContext(ctx)
		if !ok || caller == nil || caller.Kind != protocol.CallerLocalIPC {
			return nil, protocol.Errorf(protocol.CodeLocalOnly, "publishing a host file by path is only available over the local IPC socket")
		}
		if p.Data != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "pass either data or path, not both")
		}
		info, err := os.Stat(p.Path)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "cannot read the selected file: %v", err)
		}
		if !info.Mode().IsRegular() {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "selected path is not a regular file")
		}
		if info.Size() > channelmcp.MaxFile {
			return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "file exceeds %d MiB", channelmcp.MaxFile>>20)
		}
		f, err := os.Open(p.Path)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "cannot read the selected file: %v", err)
		}
		data, readErr := io.ReadAll(io.LimitReader(f, channelmcp.MaxFile+1))
		_ = f.Close()
		if readErr != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "cannot read the selected file: %v", readErr)
		}
		if len(data) > channelmcp.MaxFile {
			return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "file exceeds %d MiB", channelmcp.MaxFile>>20)
		}
		p.Data = data
		if strings.TrimSpace(p.Name) == "" {
			p.Name = filepath.Base(p.Path)
		}
	}
	err := s.hub.PublishFile(p.TopicID, p.Name, p.Data)
	switch {
	case errors.Is(err, channels.ErrFilesOff):
		return nil, protocol.Errorf(protocol.CodeForbiddenScope, "shared files disabled")
	case errors.Is(err, channels.ErrTopicResolved):
		return nil, protocol.Errorf(protocol.CodeConflict, "topic resolved")
	}
	return map[string]bool{"ok": err == nil}, mapStoreErr(err)
}

func (s *Service) readArtifact(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		GroupID string `json:"group_id"`
		TopicID string `json:"topic_id"`
		ID      int64  `json:"id"`
		Version int    `json:"version"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.checkBlobTopic(ctx, p.TopicID, p.GroupID); err != nil {
		return nil, err
	}
	file, data, err := s.store.Artifact(p.TopicID, p.ID, p.Version)
	if errors.Is(err, channels.ErrArtifactSourceOnly) {
		return nil, protocol.Errorf(protocol.CodeHostUnavailable, "artifact source node %d required", file.SourceNode)
	}
	if err != nil {
		return nil, err
	}
	if b := protocol.BlobFromContext(ctx); b != nil {
		b.Data = data
		return map[string]any{"artifact": file}, nil
	}
	if len(data) > channels.MaxReplicatedArtifact {
		return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "use scoped artifact chunk read")
	}
	return map[string]any{"artifact": file, "data": data}, nil
}

func (s *Service) removeWorktree(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID  string `json:"topic_id"`
		MemberID string `json:"member_id"`
		Force    bool   `json:"force"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget("", p.TopicID, p.MemberID); err != nil {
		return nil, err
	}
	err := s.hub.RemoveTopicWorktree(ctx, p.TopicID, p.MemberID, p.Force)
	return map[string]bool{"ok": err == nil}, err
}

// RuntimeSnapshot captures live channel runtime status so a reconnecting GUI
// window restores running indicators, queues and pause states immediately.
type RuntimeSnapshot struct {
	RunningCount int                             `json:"running_count"`
	Topics       map[string]TopicRuntimeSnapshot `json:"topics"`
}

// TopicRuntimeSnapshot summarizes live runtime state for one topic.
type TopicRuntimeSnapshot struct {
	Paused  bool                              `json:"paused"`
	Members map[string]channels.MemberRuntime `json:"members"`
}

func (s *Service) runtimeSnapshot(context.Context, json.RawMessage) (any, error) {
	return s.RuntimeSnapshot()
}

func (s *Service) profilesList(context.Context, json.RawMessage) (any, error) {
	return s.store.ListMemberProfiles()
}

func (s *Service) applyProfileEffects(affected []channels.ProfileAffectedMember) {
	seen := map[string]bool{}
	chCache := map[string]channels.Channel{}
	for _, eff := range affected {
		seen[eff.ChannelID] = true
		if eff.EndpointChanged {
			s.hub.NotifyMemberEndpointChanged(eff.ChannelID, eff.MemberID)
			continue
		}
		ch, ok := chCache[eff.ChannelID]
		if !ok {
			if loaded, err := s.store.GetChannel(eff.ChannelID); err == nil {
				ch = loaded
				chCache[eff.ChannelID] = loaded
			}
		}
		if ch.ID != "" {
			s.driver.PushMemberSettings(ch, eff.Before, eff.After)
		}
	}
	if len(seen) == 0 {
		s.emitMeta("", "")
		return
	}
	for chID := range seen {
		s.emitMeta(chID, "")
	}
}

func (s *Service) profilesSave(_ context.Context, raw json.RawMessage) (any, error) {
	var p channels.MemberProfile
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" {
		out, err := s.store.CreateMemberProfile(p)
		if err == nil {
			s.emitMeta("", "")
		}
		return out, err
	}
	out, affected, err := s.store.UpdateMemberProfileWithEffects(p)
	if err == nil {
		s.applyProfileEffects(affected)
	}
	return out, err
}

func (s *Service) profilesDelete(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	chIDs, err := s.store.DeleteMemberProfileWithChannels(p.ID)
	if err == nil {
		if len(chIDs) == 0 {
			s.emitMeta("", "")
		} else {
			for _, chID := range chIDs {
				s.emitMeta(chID, "")
			}
		}
	}
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) profilesSync(_ context.Context, raw json.RawMessage) (any, error) {
	var p channels.MemberProfile
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	saved, affected, err := s.store.SyncProfileToLinked(p)
	if err != nil {
		return nil, err
	}
	s.applyProfileEffects(affected)
	return map[string]any{"profile": saved, "count": len(affected)}, nil
}

func (s *Service) profilesUnlinkAll(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	affected, err := s.store.UnlinkAllProfileMembers(p.ID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, eff := range affected {
		seen[eff.ChannelID] = true
	}
	if len(seen) == 0 {
		s.emitMeta("", "")
	} else {
		for chID := range seen {
			s.emitMeta(chID, "")
		}
	}
	return map[string]any{"count": len(affected)}, nil
}

func (s *Service) profilesPromote(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		MemberID string `json:"member_id"`
		Name     string `json:"name"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	prof, updated, err := s.store.PromoteMemberToProfile(p.MemberID, p.Name)
	if err != nil {
		return nil, err
	}
	s.emitMeta(updated.ChannelID, "")
	return map[string]any{"profile": prof, "member": memberWithAvatar(updated)}, nil
}

func (s *Service) profilesDuplicate(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID     string `json:"id"`
		Suffix string `json:"suffix"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	out, err := s.store.DuplicateMemberProfile(p.ID, p.Suffix)
	if err != nil {
		return nil, err
	}
	s.emitMeta("", "")
	return out, nil
}

func (s *Service) knowledgeList(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID  string `json:"channel_id"`
		ActiveOnly bool   `json:"active_only"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ChannelID) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	out, err := s.store.ListChannelKnowledge(p.ChannelID, p.ActiveOnly)
	if errors.Is(err, channels.ErrNotFound) {
		return nil, protocol.Errorf(protocol.CodeNotFound, "knowledge channel not found")
	}
	return out, err
}

func (s *Service) knowledgeSave(ctx context.Context, raw json.RawMessage) (any, error) {
	var item channels.KnowledgeItem
	if err := decodeParams(raw, &item); err != nil {
		return nil, err
	}
	var out channels.KnowledgeItem
	var err error
	if item.ID == "" {
		if err = s.requireKnowledgeChannel(item.ChannelID); err != nil {
			return nil, err
		}
		out, err = s.store.AddKnowledge(item)
	} else {
		prior, e := s.requireKnowledgeItem(ctx, item.ID, item.ChannelID)
		if e != nil {
			return nil, e
		}
		item.ChannelID = prior.ChannelID
		// A compact search result is not a complete editable note. Pin/archive
		// operations may use its metadata, but must preserve the original text.
		if item.ContentTruncated {
			if !strings.HasPrefix(prior.Content, strings.TrimSuffix(item.Content, "…")) {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "reload complete knowledge content before editing")
			}
			item.Content = prior.Content
			item.ContentTruncated = false
			if strings.HasPrefix(prior.Title, strings.TrimSuffix(item.Title, "…")) {
				item.Title = prior.Title
			}
		}
		out, err = s.store.UpdateKnowledge(item)
	}
	if err == nil {
		s.emitMeta(out.ChannelID, out.TopicID)
	}
	return out, err
}

func (s *Service) knowledgeDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID        string `json:"id"`
		ChannelID string `json:"channel_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	prior, err := s.requireKnowledgeItem(ctx, p.ID, p.ChannelID)
	if err != nil {
		return nil, err
	}
	err = s.store.DeleteKnowledge(p.ID)
	if err == nil {
		s.emitMeta(prior.ChannelID, "")
	}
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) requireKnowledgeItem(ctx context.Context, id, channelID string) (channels.KnowledgeItem, error) {
	if strings.TrimSpace(id) == "" {
		return channels.KnowledgeItem{}, protocol.Errorf(protocol.CodeInvalidParams, "knowledge id is required")
	}
	// Legacy trusted local clients could send the item ID alone. Remote/restricted
	// callers must name the selected group; a mismatching group never resolves.
	if strings.TrimSpace(channelID) == "" {
		caller, ok := protocol.CallerFromContext(ctx)
		if !ok || caller.Kind != protocol.CallerLocalIPC {
			return channels.KnowledgeItem{}, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
		}
	}
	item, err := s.store.GetKnowledge(id)
	if errors.Is(err, channels.ErrNotFound) || err == nil && channelID != "" && channelID != item.ChannelID {
		return channels.KnowledgeItem{}, protocol.Errorf(protocol.CodeNotFound, "knowledge item not found in channel")
	}
	return item, err
}
func (s *Service) requireKnowledgeChannel(channelID string) error {
	if strings.TrimSpace(channelID) == "" {
		return protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	if _, err := s.store.GetChannel(channelID); errors.Is(err, channels.ErrNotFound) {
		return protocol.Errorf(protocol.CodeNotFound, "knowledge channel not found")
	} else {
		return err
	}
}
func (s *Service) knowledgeSearch(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID      string `json:"channel_id"`
		Query          string `json:"query"`
		Limit          int    `json:"limit"`
		Compact        bool   `json:"compact"`
		IncludeHistory bool   `json:"include_history"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ChannelID) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	if p.Limit < 0 || len(p.Query) > 4096 || p.Compact && len(p.Query) > 256 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid knowledge query or limit")
	}
	if p.Limit <= 0 {
		p.Limit = 20
	}
	p.Limit = min(p.Limit, 100)
	out, err := s.store.SearchChannelKnowledgeWithHistory(p.ChannelID, p.Query, p.Limit, p.IncludeHistory)
	if errors.Is(err, channels.ErrNotFound) {
		return nil, protocol.Errorf(protocol.CodeNotFound, "knowledge channel not found")
	}
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []channels.KnowledgeItem{}
	}
	// Only compact mobile reads are clipped. Desktop/Agent may use their existing
	// bounded search and explicitly open the exact source for full context.
	if p.Compact {
		for i := range out {
			it := &out[i]
			n := len(it.Content)
			if n > 4096 {
				it.Content = clipMobileText(it.Content, 4093, false)
			}
			it.ContentTruncated = it.ContentTruncated || n > 4096
			if len(it.Title) > 512 {
				it.Title = clipMobileText(it.Title, 509, false)
			}
		}
	}
	return out, nil
}

func (s *Service) archivesList(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	return s.store.ListTopicArchives(p.ChannelID)
}

func (s *Service) archiveGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ArchiveID string `json:"archive_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	return s.store.GetTopicArchive(p.ArchiveID)
}

func (s *Service) archiveDelete(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ArchiveID string `json:"archive_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID, err := s.store.DeleteTopicArchive(p.ArchiveID)
	if err == nil {
		s.emitMeta(channelID, "")
	}
	return map[string]bool{"ok": err == nil}, err
}

// RuntimeSnapshot builds the current live snapshot across all channels/topics.
func (s *Service) RuntimeSnapshot() (RuntimeSnapshot, error) {
	list, err := s.store.ListChannels()
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	snap := RuntimeSnapshot{
		RunningCount: s.hub.RunningCount(),
		Topics:       map[string]TopicRuntimeSnapshot{},
	}
	for _, ch := range list {
		for _, top := range ch.Topics {
			ts := TopicRuntimeSnapshot{
				Paused:  s.hub.IsTopicPaused(top.ID),
				Members: map[string]channels.MemberRuntime{},
			}
			for _, m := range ch.Members {
				rt := s.hub.MemberStatus(ch.ID, top.ID, m.ID)
				if rt.State != channels.MemberIdle || rt.Queued > 0 || rt.LastError != "" || rt.WorktreeBranch != "" {
					ts.Members[m.ID] = rt
				}
			}
			if ts.Paused || len(ts.Members) > 0 {
				snap.Topics[top.ID] = ts
			}
		}
	}
	return snap, nil
}

var _ = fmt.Sprintf

func (s *Service) sideStart(_ context.Context, raw json.RawMessage) (any, error) {
	var p sidequery.Request
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, p.MemberID); err != nil {
		return nil, err
	}
	// Retain the legacy read-only progress RPC for older clients, but never
	// admit a new AI side question after the feature has been retired.
	if p.Kind != "progress" {
		return nil, protocol.Errorf(protocol.CodeMethodNotFound, "AI side questions have been retired; send a normal topic message")
	}
	return struct{}{}, s.sideJobs.Start(sidequery.Principal{Key: "desktop"}, p)
}
func (s *Service) sidePoll(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct{ RequestID string }
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	return s.sideJobs.Poll(sidequery.Principal{Key: "desktop"}, p.RequestID)
}
func (s *Service) sideCancel(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct{ RequestID string }
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	s.sideJobs.Cancel(sidequery.Principal{Key: "desktop"}, p.RequestID)
	return struct{}{}, nil
}

func (s *Service) snapshotList(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string `json:"topic_id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.TopicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	snaps, err := s.hub.ListTopicSnapshots(p.TopicID)
	if err != nil {
		return nil, err
	}
	if snaps == nil {
		snaps = []channels.TurnSnapshot{}
	}
	return map[string]any{"snapshots": snaps}, nil
}

func (s *Service) snapshotDiff(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		MessageID int64 `json:"message_id"`
		ToCurrent bool  `json:"to_current,omitempty"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.MessageID <= 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "message_id is required")
	}
	if s.store != nil && s.store.MeshEnabled() {
		msg, err := s.store.GetMessage(p.MessageID)
		if err != nil {
			return nil, err
		}
		if err := s.requireMeshTarget(msg.ChannelID, msg.TopicID, ""); err != nil {
			return nil, err
		}
	}
	patch, err := s.hub.SnapshotDiff(ctx, p.MessageID, p.ToCurrent)
	if err != nil {
		return nil, err
	}
	return map[string]any{"message_id": p.MessageID, "patch": patch}, nil
}

func (s *Service) snapshotRevert(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		MessageID int64 `json:"message_id"`
		ToAfter   bool  `json:"to_after,omitempty"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.MessageID <= 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "message_id is required")
	}
	if s.store != nil && s.store.MeshEnabled() {
		msg, err := s.store.GetMessage(p.MessageID)
		if err != nil {
			return nil, err
		}
		if err := s.requireMeshTarget(msg.ChannelID, msg.TopicID, ""); err != nil {
			return nil, err
		}
	}
	undoTree, err := s.hub.RevertSnapshot(ctx, p.MessageID, p.ToAfter)
	if err != nil {
		return nil, err
	}
	return map[string]any{"message_id": p.MessageID, "undo_tree": undoTree}, nil
}
