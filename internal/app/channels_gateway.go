package app

import (
	"context"
	"errors"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/client"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Existing UI scope and artifact DTOs stay behind the channel gateway.
type channelScope = channels.Channel
type channelTopic = channels.Topic
type channelArtifact = channels.Artifact
type channelNote = channels.Note

// Errors returned by the channel gateway when neither transport can serve a
// call. They are deliberately descriptive and neutral so the UI can map them.
var errChannelDaemonUnavailable = errors.New("the channel daemon is unavailable")

// channelRPCWire is the RPC wire shape for a channel. The core channels structs
// keep Member.Avatar and Channel.KnowledgeCount out of JSON so they never leak
// into agent prompts; this wrapper restores both only on the control plane.
type channelRPCWire struct {
	channels.Channel
	KnowledgeCount int                        `json:"knowledge_count,omitempty"`
	Members        []channelMemberRPCResponse `json:"members,omitempty"`
}

func channelFromWire(w channelRPCWire) channels.Channel {
	ch := w.Channel
	ch.KnowledgeCount = w.KnowledgeCount
	if w.Members != nil {
		members := make([]channels.Member, len(w.Members))
		for i := range w.Members {
			members[i] = w.Members[i].Member
			members[i].Avatar = w.Members[i].Avatar
		}
		ch.Members = members
	}
	return ch
}

type channelTopicStateResult struct {
	PendingCount int                                 `json:"pending_count"`
	Sync         map[string]channels.TopicMemberSync `json:"sync"`
	Latest       int64                               `json:"latest"`
	Messages     []channels.Message                  `json:"messages"`
	Older        bool                                `json:"older"`
}

type channelTopicStateWire struct {
	PendingCount int                                 `json:"pending_count"`
	Sync         map[string]channels.TopicMemberSync `json:"sync"`
	Latest       int64                               `json:"latest"`
	Messages     []channels.Message                  `json:"messages"`
	Older        bool                                `json:"older"`
}

type channelWorkspaceBundle struct {
	Workspace channels.Workspace                  `json:"workspace"`
	Artifacts []channels.Artifact                 `json:"artifacts"`
	Worktrees []channels.TopicWorktree            `json:"worktrees"`
	Sync      map[string]channels.TopicMemberSync `json:"sync"`
	Latest    int64                               `json:"latest"`
}

// channelGateway is the single seam between the app UI and channel data. Every
// call is forwarded over the channels.* RPCs; the app never opens a local
// channel store or hub.
type channelGateway struct {
	app       *App
	st        *channelsState
	transport *agentClient
}

func (a *App) channelGW() *channelGateway {
	var transport *agentClient
	if !a.daemonUnavailable {
		transport = a.agentRPC
	}
	return &channelGateway{app: a, st: a.channels, transport: transport}
}

// channelStoreReady reports whether channel data can be read or written right
// now. It only requires the control-plane link; a local store is never used.
func (a *App) channelStoreReady() bool {
	return a.channels != nil && a.agentRPC != nil && !a.daemonUnavailable
}

// channelUnavailableError describes why a channel write cannot run right now.
func (a *App) channelUnavailableError() error {
	return errChannelDaemonUnavailable
}

func (g *channelGateway) daemon() error {
	if g == nil || g.transport == nil {
		return errChannelDaemonUnavailable
	}
	return nil
}

func (g *channelGateway) rpc(method string, params any, out any) error {
	if err := g.daemon(); err != nil {
		return err
	}
	return g.transport.callRPC(method, params, out)
}

func (g *channelGateway) rpcIdem(method string, params any, out any) error {
	if err := g.daemon(); err != nil {
		return err
	}
	return g.transport.callRPCWithIdempotencyKey(method, params, client.NewIdempotencyKey(), out)
}

// ---- Channels -----------------------------------------------------------------

func (g *channelGateway) ListChannels() ([]channels.Channel, error) {
	var raw []channelRPCWire
	if err := g.rpc(protocol.MethodChannelsList, map[string]any{}, &raw); err != nil {
		return nil, err
	}
	out := make([]channels.Channel, len(raw))
	for i := range raw {
		out[i] = channelFromWire(raw[i])
	}
	return out, nil
}

func (g *channelGateway) GetChannel(id string) (channels.Channel, error) {
	var raw channelRPCWire
	if err := g.rpc(protocol.MethodChannelsGet, map[string]any{"id": id}, &raw); err != nil {
		return channels.Channel{}, err
	}
	return channelFromWire(raw), nil
}

func (g *channelGateway) ListMembers(channelID string) ([]channels.Member, error) {
	ch, err := g.GetChannel(channelID)
	if err != nil {
		return nil, err
	}
	return ch.Members, nil
}

func (g *channelGateway) ChannelPreviews() (map[string]channels.ChannelPreview, error) {
	var out map[string]channels.ChannelPreview
	err := g.rpc(protocol.MethodChannelsChannelPreviews, map[string]any{}, &out)
	return out, err
}

func (g *channelGateway) TopicPreviews(ctx context.Context) (map[string]channels.TopicPreview, error) {
	var out map[string]channels.TopicPreview
	err := g.rpc(protocol.MethodChannelsPreviews, map[string]any{}, &out)
	return out, err
}

func (g *channelGateway) KnownSessionIDs() (map[string]bool, error) {
	var out map[string]bool
	err := g.rpc(protocol.MethodChannelsKnownSessions, map[string]any{}, &out)
	return out, err
}

func (g *channelGateway) CreateChannel(ch channels.Channel) (channels.Channel, error) {
	var raw channelRPCWire
	if err := g.rpcIdem(protocol.MethodChannelsCreate, ch, &raw); err != nil {
		return channels.Channel{}, err
	}
	return channelFromWire(raw), nil
}

func (g *channelGateway) UpdateChannel(ch channels.Channel) (channels.Channel, error) {
	var raw channelRPCWire
	if err := g.rpc(protocol.MethodChannelsUpdate, ch, &raw); err != nil {
		return channels.Channel{}, err
	}
	return channelFromWire(raw), nil
}

func (g *channelGateway) DeleteChannel(id string) error {
	return g.rpc(protocol.MethodChannelsDelete, map[string]any{"id": id}, nil)
}

func (g *channelGateway) SetChannelAvatar(id, avatar string) error {
	return g.rpc(protocol.MethodChannelsSetAvatar, map[string]any{"id": id, "avatar": avatar}, nil)
}

func (g *channelGateway) SetChannelPinned(id string, pinned bool) error {
	return g.rpc(protocol.MethodChannelsSetPinned, map[string]any{"id": id, "pinned": pinned}, nil)
}

func (g *channelGateway) SetChannelHiddenInAll(id string, hidden bool) error {
	return g.rpc(protocol.MethodChannelsSetHiddenInAll, map[string]any{"id": id, "hidden": hidden}, nil)
}

// ---- Topics -------------------------------------------------------------------

func (g *channelGateway) DefaultTopicID(channelID string) (string, error) {
	var out struct {
		TopicID string `json:"topic_id"`
	}
	if err := g.rpc(protocol.MethodChannelsTopicDefault, map[string]any{"channel_id": channelID}, &out); err != nil {
		return "", err
	}
	return out.TopicID, nil
}

func (g *channelGateway) EnsureMainTopic(channelID string) (channels.Topic, error) {
	var out struct {
		TopicID string         `json:"topic_id"`
		Topic   channels.Topic `json:"topic"`
	}
	if err := g.rpc(protocol.MethodChannelsTopicDefault, map[string]any{"channel_id": channelID, "ensure_main": true}, &out); err != nil {
		return channels.Topic{}, err
	}
	return out.Topic, nil
}

func (g *channelGateway) GetTopic(topicID string) (channels.Topic, error) {
	var out channels.Topic
	err := g.rpc(protocol.MethodChannelsTopicGet, map[string]any{"topic_id": topicID}, &out)
	return out, err
}

func (g *channelGateway) CreateTopic(t channels.Topic, autoTitle bool) (channels.Topic, error) {
	params := struct {
		channels.Topic
		AutoTitle bool `json:"auto_title,omitempty"`
	}{Topic: t, AutoTitle: autoTitle}
	var out channels.Topic
	err := g.rpcIdem(protocol.MethodChannelsTopicCreate, params, &out)
	return out, err
}

func (g *channelGateway) UpdateTopic(t channels.Topic, autoTitle bool) (channels.Topic, error) {
	params := struct {
		channels.Topic
		AutoTitle bool `json:"auto_title,omitempty"`
	}{Topic: t, AutoTitle: autoTitle}
	var out channels.Topic
	err := g.rpc(protocol.MethodChannelsTopicUpdate, params, &out)
	return out, err
}

func (g *channelGateway) DeleteTopic(topicID string) (string, error) {
	var out struct {
		ChannelID string `json:"channel_id"`
	}
	if err := g.rpc(protocol.MethodChannelsTopicDelete, map[string]any{"topic_id": topicID}, &out); err != nil {
		return "", err
	}
	return out.ChannelID, nil
}

func (g *channelGateway) SetTopicStatus(topicID string, status channels.TopicStatus) error {
	return g.rpc(protocol.MethodChannelsTopicSetStatus, map[string]any{"topic_id": topicID, "status": string(status)}, nil)
}

func (g *channelGateway) SetTopicVerify(topicID, channelID string, v channels.Verify, systemNote string) (channels.Topic, error) {
	params := map[string]any{
		"channel_id": channelID,
		"topic_id":   topicID,
		"verify":     v,
	}
	if systemNote != "" {
		params["system_note"] = systemNote
	}
	var top channels.Topic
	if err := g.rpc(protocol.MethodChannelsTopicSetVerify, params, &top); err != nil {
		return channels.Topic{}, err
	}
	return top, nil
}

func (g *channelGateway) PostSystemNote(channelID, topicID, text string) error {
	return g.rpcIdem(protocol.MethodChannelsTopicPostSystemNote, map[string]any{
		"channel_id": channelID,
		"topic_id":   topicID,
		"text":       text,
	}, nil)
}

// SendUserReply posts one user message to a topic. The daemon records the
// idempotency key so a transport retry cannot duplicate the message or start
// the same member turn twice.
func (g *channelGateway) TopicState(topicID string, limit int) (channelTopicStateResult, error) {
	var out channelTopicStateWire
	if err := g.rpc(protocol.MethodChannelsTopicState, map[string]any{"topic_id": topicID, "limit": limit}, &out); err != nil {
		return channelTopicStateResult{}, err
	}
	return channelTopicStateResult{
		PendingCount: out.PendingCount,
		Sync:         out.Sync,
		Latest:       out.Latest,
		Messages:     out.Messages,
		Older:        out.Older,
	}, nil
}

// ---- Messages / threads / archives --------------------------------------------

func (g *channelGateway) TopicPage(topicID string, anchor int64, forward bool, limit int) ([]channels.Message, bool, bool, error) {
	var out struct {
		Messages []channels.Message `json:"messages"`
		Older    bool               `json:"older"`
		Newer    bool               `json:"newer"`
	}
	if err := g.rpc(protocol.MethodChannelsMessagesPage, map[string]any{
		"topic_id": topicID,
		"anchor":   anchor,
		"forward":  forward,
		"limit":    limit,
	}, &out); err != nil {
		return nil, false, false, err
	}
	return out.Messages, out.Older, out.Newer, nil
}

func (g *channelGateway) TopicMessage(topicID string, msgID int64) (channels.Message, error) {
	var out channels.Message
	err := g.rpc(protocol.MethodChannelsMessagesGet, map[string]any{"topic_id": topicID, "message_id": msgID}, &out)
	return out, err
}

func (g *channelGateway) GetMessage(msgID int64) (channels.Message, error) {
	var out channels.Message
	err := g.rpc(protocol.MethodChannelsMessagesGet, map[string]any{"message_id": msgID}, &out)
	return out, err
}

func (g *channelGateway) SearchTopicMessageIDs(topicID, query string, beforeID int64) ([]int64, error) {
	var out []int64
	err := g.rpc(protocol.MethodChannelsMessagesSearchIDs, map[string]any{
		"topic_id":  topicID,
		"query":     query,
		"before_id": beforeID,
	}, &out)
	return out, err
}

// ResendMessage resends a failed or cancelled member message with its original
// text and images through the idempotent RPC; without a daemon link the call
// fails closed.
// PublishFile shares a local file into a topic. The daemon reads the path on
// the host so large attachments do not need to be inlined into one IPC frame.
func (g *channelGateway) PublishFile(topicID, name, path string) error {
	return g.rpcIdem(protocol.MethodChannelsPublishFile, map[string]any{
		"topic_id": topicID,
		"name":     name,
		"path":     path,
	}, nil)
}

func (g *channelGateway) ResendMessage(channelID, topicID string, msgID int64) error {
	return g.rpcIdem(protocol.MethodChannelsResend, map[string]any{
		"channel_id": channelID,
		"topic_id":   topicID,
		"message_id": msgID,
	}, nil)
}

func (g *channelGateway) EditPreview(topicID string, messageID int64) (int, int64, error) {
	var out struct {
		Count   int   `json:"count"`
		Through int64 `json:"through"`
	}
	if err := g.rpc(protocol.MethodChannelsEditPreview, map[string]any{"topic_id": topicID, "message_id": messageID}, &out); err != nil {
		return 0, 0, err
	}
	return out.Count, out.Through, nil
}

func (g *channelGateway) FindOrCreateMessageThread(channelID string, parentMsg channels.Message) (channels.Topic, error) {
	var out channels.Topic
	err := g.rpc(protocol.MethodChannelsThreadOpen, map[string]any{
		"channel_id": channelID,
		"message_id": parentMsg.ID,
	}, &out)
	return out, err
}

func (g *channelGateway) ListThreadSummaries(channelID string) (map[int64]channels.ThreadSummary, error) {
	var out map[int64]channels.ThreadSummary
	err := g.rpc(protocol.MethodChannelsThreadSummaries, map[string]any{"channel_id": channelID}, &out)
	return out, err
}

func (g *channelGateway) ListTopicArchives(channelID string) ([]channels.TopicArchive, error) {
	var out []channels.TopicArchive
	err := g.rpc(protocol.MethodChannelsArchivesList, map[string]any{"channel_id": channelID}, &out)
	return out, err
}

func (g *channelGateway) GetTopicArchive(archiveID string) (channels.TopicArchive, error) {
	var out channels.TopicArchive
	err := g.rpc(protocol.MethodChannelsArchiveGet, map[string]any{"archive_id": archiveID}, &out)
	return out, err
}

func (g *channelGateway) DeleteTopicArchive(archiveID string) (string, error) {
	return "", g.rpc(protocol.MethodChannelsArchiveDelete, map[string]any{"archive_id": archiveID}, nil)
}

// ---- Workspace / artifacts ----------------------------------------------------

func (g *channelGateway) WorkspaceBundle(topicID string) (channelWorkspaceBundle, error) {
	var out channelWorkspaceBundle
	err := g.rpc(protocol.MethodChannelsWorkspaceGet, map[string]any{"topic_id": topicID}, &out)
	return out, err
}

func (g *channelGateway) Workspace(topicID string) (channels.Workspace, error) {
	b, err := g.WorkspaceBundle(topicID)
	if err != nil {
		return channels.Workspace{}, err
	}
	return b.Workspace, nil
}

func (g *channelGateway) Artifacts(topicID string, patches bool) ([]channels.Artifact, error) {
	var out []channels.Artifact
	err := g.rpc(protocol.MethodChannelsArtifacts, map[string]any{"topic_id": topicID, "patches": patches}, &out)
	return out, err
}

func (g *channelGateway) ListTopicWorktrees(topicID string) ([]channels.TopicWorktree, error) {
	b, err := g.WorkspaceBundle(topicID)
	if err != nil {
		return nil, err
	}
	return b.Worktrees, nil
}

func (g *channelGateway) ListTopicMemberSync(topicID string) (map[string]channels.TopicMemberSync, int64, int64, error) {
	b, err := g.WorkspaceBundle(topicID)
	if err != nil {
		return nil, 0, 0, err
	}
	return b.Sync, 0, b.Latest, nil
}

func (g *channelGateway) Artifact(topicID string, id int64, version int) (channels.Artifact, []byte, error) {
	var out struct {
		Artifact channels.Artifact `json:"artifact"`
		Data     []byte            `json:"data"`
	}
	if err := g.rpc(protocol.MethodChannelsReadArtifact, map[string]any{
		"topic_id": topicID,
		"id":       id,
		"version":  version,
	}, &out); err != nil {
		return channels.Artifact{}, nil, err
	}
	return out.Artifact, out.Data, nil
}

func (g *channelGateway) Search(topicID, q string) (string, error) {
	var out struct {
		Text string `json:"text"`
	}
	if err := g.rpc(protocol.MethodChannelsSearch, map[string]any{"topic_id": topicID, "query": q}, &out); err != nil {
		return "", err
	}
	return out.Text, nil
}

func (g *channelGateway) CloseNote(topicID string, n channels.Note) error {
	return g.rpc(protocol.MethodChannelsCloseNote, map[string]any{"topic_id": topicID, "note": n}, nil)
}

// ---- Knowledge ----------------------------------------------------------------

func (g *channelGateway) ListChannelKnowledge(channelID string, activeOnly bool) ([]channels.KnowledgeItem, error) {
	var out []channels.KnowledgeItem
	err := g.rpc(protocol.MethodChannelsKnowledgeList, map[string]any{
		"channel_id":  channelID,
		"active_only": activeOnly,
	}, &out)
	return out, err
}

func (g *channelGateway) SearchChannelKnowledge(channelID, query string, limit int, includeHistory bool) ([]channels.KnowledgeItem, error) {
	var out []channels.KnowledgeItem
	err := g.rpc(protocol.MethodChannelsKnowledgeSearch, map[string]any{"channel_id": channelID, "query": query, "limit": limit, "include_history": includeHistory}, &out)
	return out, err
}

func (g *channelGateway) SaveMessageToKnowledge(channelID, topicID string, msgID int64) (channels.KnowledgeItem, error) {
	var out channels.KnowledgeItem
	err := g.rpcIdem(protocol.MethodChannelsKnowledgeSaveMessage, map[string]any{
		"channel_id": channelID,
		"topic_id":   topicID,
		"message_id": msgID,
	}, &out)
	return out, err
}

func (g *channelGateway) UpdateKnowledge(item channels.KnowledgeItem) (channels.KnowledgeItem, error) {
	var out channels.KnowledgeItem
	var err error
	if item.ID == "" {
		err = g.rpcIdem(protocol.MethodChannelsKnowledgeSave, item, &out)
	} else {
		err = g.rpc(protocol.MethodChannelsKnowledgeSave, item, &out)
	}
	return out, err
}

func (g *channelGateway) DeleteKnowledge(id, channelID string) error {
	return g.rpc(protocol.MethodChannelsKnowledgeDelete, map[string]any{"id": id, "channel_id": channelID}, nil)
}

func (g *channelGateway) SavedMessageIDs(channelID string) (map[int64]bool, error) {
	var out map[int64]bool
	err := g.rpc(protocol.MethodChannelsKnowledgeSavedIDs, map[string]any{"channel_id": channelID}, &out)
	return out, err
}

// ---- Members / profiles (read side) -------------------------------------------

func (g *channelGateway) GetMember(id string) (channels.Member, error) {
	var out channelMemberRPCResponse
	if err := g.rpc(protocol.MethodChannelsMemberGet, map[string]any{"member_id": id}, &out); err != nil {
		return channels.Member{}, err
	}
	m := out.Member
	m.Avatar = out.Avatar
	return m, nil
}

func (g *channelGateway) ListMemberProfiles() ([]channels.MemberProfile, error) {
	var out []channels.MemberProfile
	err := g.rpc(protocol.MethodChannelsProfilesList, map[string]any{}, &out)
	return out, err
}

func (g *channelGateway) GetMemberProfile(id string) (channels.MemberProfile, error) {
	var out channels.MemberProfile
	err := g.rpc(protocol.MethodChannelsProfilesGet, map[string]any{"id": id}, &out)
	return out, err
}

func (g *channelGateway) GetTopicMemberState(topicID, memberID string) (string, int64, error) {
	var out struct {
		SessionID string `json:"session_id"`
		LastSeen  int64  `json:"last_seen"`
	}
	if err := g.rpc(protocol.MethodChannelsTopicMemberState, map[string]any{
		"topic_id":  topicID,
		"member_id": memberID,
	}, &out); err != nil {
		return "", 0, err
	}
	return out.SessionID, out.LastSeen, nil
}

// ---- Policies -----------------------------------------------------------------

// ---- Member / profile writes --------------------------------------------------

func (g *channelGateway) AddMember(m channels.Member) (channels.Member, error) {
	var out channelMemberRPCResponse
	if err := g.rpcIdem(protocol.MethodChannelsMemberAdd, encodeMemberRPCPayload(m), &out); err != nil {
		return channels.Member{}, err
	}
	m2 := out.Member
	m2.Avatar = out.Avatar
	return m2, nil
}

func (g *channelGateway) UpdateMember(m channels.Member) (channels.Member, bool, error) {
	var resp struct {
		Member          channelMemberRPCResponse `json:"member"`
		EndpointChanged bool                     `json:"endpoint_changed"`
	}
	if err := g.rpc(protocol.MethodChannelsMemberUpdate, encodeMemberRPCPayload(m), &resp); err != nil {
		return channels.Member{}, false, err
	}
	updated := resp.Member.Member
	updated.Avatar = resp.Member.Avatar
	return updated, resp.EndpointChanged, nil
}

func (g *channelGateway) SetMemberEnabled(channelID, memberID string, enabled bool) error {
	return g.rpc(protocol.MethodChannelsMemberSetEnabled, map[string]any{
		"channel_id": channelID,
		"member_id":  memberID,
		"enabled":    enabled,
	}, nil)
}

func (g *channelGateway) DeleteMember(channelID, memberID string) (string, error) {
	var out struct {
		ChannelID string `json:"channel_id"`
	}
	if err := g.rpc(protocol.MethodChannelsMemberDelete, map[string]any{
		"channel_id": channelID,
		"member_id":  memberID,
	}, &out); err != nil {
		return "", err
	}
	if out.ChannelID != "" {
		return out.ChannelID, nil
	}
	return channelID, nil
}

func (g *channelGateway) SaveProfile(p channels.MemberProfile) (channels.MemberProfile, error) {
	var out channels.MemberProfile
	var err error
	if p.ID == "" {
		err = g.rpcIdem(protocol.MethodChannelsProfilesSave, p, &out)
	} else {
		err = g.rpc(protocol.MethodChannelsProfilesSave, p, &out)
	}
	if err != nil {
		return channels.MemberProfile{}, err
	}
	return out, nil
}

func (g *channelGateway) DeleteProfile(id string) error {
	return g.rpc(protocol.MethodChannelsProfilesDelete, map[string]string{"id": id}, nil)
}

func (g *channelGateway) SyncProfileToLinked(p channels.MemberProfile) (channels.MemberProfile, int, error) {
	var resp struct {
		Profile channels.MemberProfile `json:"profile"`
		Count   int                    `json:"count"`
	}
	if err := g.rpc(protocol.MethodChannelsProfilesSync, p, &resp); err != nil {
		return channels.MemberProfile{}, 0, err
	}
	return resp.Profile, resp.Count, nil
}

func (g *channelGateway) UnlinkAllProfileMembers(profileID string) (int, error) {
	var resp struct {
		Count int `json:"count"`
	}
	if err := g.rpc(protocol.MethodChannelsProfilesUnlinkAll, map[string]string{"id": profileID}, &resp); err != nil {
		return 0, err
	}
	return resp.Count, nil
}

func (g *channelGateway) PromoteMemberToProfile(memberID, name string) (channels.MemberProfile, channels.Member, error) {
	var resp struct {
		Profile channels.MemberProfile   `json:"profile"`
		Member  channelMemberRPCResponse `json:"member"`
	}
	if err := g.rpcIdem(protocol.MethodChannelsProfilesPromote, map[string]string{
		"member_id": memberID,
		"name":      name,
	}, &resp); err != nil {
		return channels.MemberProfile{}, channels.Member{}, err
	}
	m := resp.Member.Member
	m.Avatar = resp.Member.Avatar
	return resp.Profile, m, nil
}

func (g *channelGateway) DuplicateProfile(profileID, suffix string) (channels.MemberProfile, error) {
	var out channels.MemberProfile
	if err := g.rpcIdem(protocol.MethodChannelsProfilesDuplicate, map[string]string{
		"id":     profileID,
		"suffix": suffix,
	}, &out); err != nil {
		return channels.MemberProfile{}, err
	}
	return out, nil
}

func (g *channelGateway) OpenDMByProfile(prof channels.MemberProfile) (channels.Channel, error) {
	var resp struct {
		ID      string          `json:"id"`
		Channel *channelRPCWire `json:"channel"`
	}
	if err := g.rpc(protocol.MethodChannelsOpenDM, map[string]string{"profile_id": prof.ID}, &resp); err != nil {
		return channels.Channel{}, err
	}
	if resp.Channel != nil {
		return channelFromWire(*resp.Channel), nil
	}
	if resp.ID == "" {
		return channels.Channel{}, errChannelDaemonUnavailable
	}
	return g.GetChannel(resp.ID)
}

func (g *channelGateway) OpenDMFromMember(m channels.Member) (channels.Channel, error) {
	var resp struct {
		ID      string          `json:"id"`
		Channel *channelRPCWire `json:"channel"`
	}
	if err := g.rpc(protocol.MethodChannelsOpenDM, map[string]string{
		"group_id":  m.ChannelID,
		"member_id": m.ID,
	}, &resp); err != nil {
		return channels.Channel{}, err
	}
	if resp.Channel != nil {
		return channelFromWire(*resp.Channel), nil
	}
	if resp.ID == "" {
		return channels.Channel{}, errChannelDaemonUnavailable
	}
	return g.GetChannel(resp.ID)
}

// ---- Render-path cache lookups ------------------------------------------------
//
// View() and its row builders must never block on an RPC. These helpers read the
// caches warmed by refreshChannelsCache / refreshTopicMessages / loadTopicWork and
// trigger a deduplicated async fill for cold misses.

func (g *channelGateway) RenderChannel(id string) (channels.Channel, bool) {
	if g == nil || g.st == nil {
		return channels.Channel{}, false
	}
	for _, ch := range g.st.list {
		if ch.ID == id {
			return ch, true
		}
	}
	return channels.Channel{}, false
}

func (g *channelGateway) RenderMember(id string) (channels.Member, bool) {
	if g == nil || g.st == nil {
		return channels.Member{}, false
	}
	for _, ch := range g.st.list {
		for _, m := range ch.Members {
			if m.ID == id {
				return m, true
			}
		}
	}
	return channels.Member{}, false
}

func (g *channelGateway) RenderProfiles() []channels.MemberProfile {
	if g == nil || g.st == nil {
		return nil
	}
	return g.st.profiles
}

// RenderProfile returns one profile from the warmed cache so modal render
// paths never block on a control RPC.
func (g *channelGateway) RenderProfile(id string) (channels.MemberProfile, bool) {
	if g == nil || g.st == nil || id == "" {
		return channels.MemberProfile{}, false
	}
	for _, p := range g.st.profiles {
		if p.ID == id {
			return p, true
		}
	}
	return channels.MemberProfile{}, false
}

func (g *channelGateway) RenderKnowledge(ch channels.Channel) []channels.KnowledgeItem {
	if g == nil || g.st == nil {
		return nil
	}
	return g.st.knowledgeByChannel[ch.ID]
}

func (g *channelGateway) RenderArtifacts(topicID string) []channels.Artifact {
	if g == nil || g.st == nil {
		return nil
	}
	return g.st.artifactsByTopic[topicID]
}

// LookupTopicMessage returns a cached message inside a topic, or schedules one
// async fetch and returns ok=false. Render callers use it instead of blocking
// the frame on channels.messages.get.
func (g *channelGateway) LookupTopicMessage(topicID string, msgID int64) (channels.Message, bool) {
	if g == nil || g.st == nil {
		return channels.Message{}, false
	}
	if g.daemon() != nil {
		return channels.Message{}, false
	}
	if msg, ok := g.st.quotedMsgs[topicID][msgID]; ok {
		return msg, true
	}
	if g.st.quotedMsgs == nil {
		g.st.quotedMsgs = map[string]map[int64]channels.Message{}
	}
	if g.st.quotedFetching == nil {
		g.st.quotedFetching = map[string]bool{}
	}
	if g.st.quotedMissing == nil {
		g.st.quotedMissing = map[string]bool{}
	}
	key := topicID + ":" + itoa64(msgID)
	if g.st.quotedMissing[key] || g.st.quotedFetching[key] {
		return channels.Message{}, false
	}
	g.st.quotedFetching[key] = true
	go func() {
		var msg channels.Message
		err := g.rpc(protocol.MethodChannelsMessagesGet, map[string]any{"topic_id": topicID, "message_id": msgID}, &msg)
		g.app.post(func() {
			if g.app.channels != g.st {
				return
			}
			delete(g.st.quotedFetching, key)
			if isNotFoundRPCError(err) {
				g.st.quotedMissing[key] = true
				return
			}
			if err != nil {
				return
			}
			if g.st.quotedMsgs[topicID] == nil {
				g.st.quotedMsgs[topicID] = map[int64]channels.Message{}
			}
			g.st.quotedMsgs[topicID][msgID] = msg
			g.st.revision++
			g.app.notifyChannelsUI()
		})
	}()
	return channels.Message{}, false
}

// LookupMessage returns a cached message by id, or schedules one async fetch and
// returns ok=false. Used by the thread drawer origin card.
func (g *channelGateway) LookupMessage(msgID int64) (channels.Message, bool) {
	if g == nil || g.st == nil {
		return channels.Message{}, false
	}
	if g.daemon() != nil {
		return channels.Message{}, false
	}
	if msg, ok := g.st.parentMsgs[msgID]; ok {
		return msg, true
	}
	if g.st.parentMsgs == nil {
		g.st.parentMsgs = map[int64]channels.Message{}
	}
	if g.st.parentFetching == nil {
		g.st.parentFetching = map[int64]bool{}
	}
	if g.st.parentMissing == nil {
		g.st.parentMissing = map[int64]bool{}
	}
	if g.st.parentMissing[msgID] || g.st.parentFetching[msgID] {
		return channels.Message{}, false
	}
	g.st.parentFetching[msgID] = true
	go func() {
		var msg channels.Message
		err := g.rpc(protocol.MethodChannelsMessagesGet, map[string]any{"message_id": msgID}, &msg)
		g.app.post(func() {
			if g.app.channels != g.st {
				return
			}
			delete(g.st.parentFetching, msgID)
			if isNotFoundRPCError(err) {
				g.st.parentMissing[msgID] = true
				return
			}
			if err != nil {
				return
			}
			g.st.parentMsgs[msgID] = msg
			g.st.revision++
			g.app.notifyChannelsUI()
		})
	}()
	return channels.Message{}, false
}

// isNotFoundRPCError reports whether err is the standard not_found RPC error
// returned for deleted messages or other missing rows.
func isNotFoundRPCError(err error) bool {
	var pe *protocol.Error
	return errors.As(err, &pe) && pe.Code == protocol.CodeNotFound
}

// itoa64 formats an int64 without importing strconv just for cache keys.
func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	var buf [20]byte
	i := len(buf)
	u := uint64(v)
	if neg {
		u = uint64(-v)
	}
	for u > 0 {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
