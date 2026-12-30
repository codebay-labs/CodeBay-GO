package app

import (
	"errors"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

type channelMemberRPCPayload struct {
	channels.Member
	Avatar *string `json:"avatar,omitempty"`
}

type channelMemberRPCResponse struct {
	channels.Member
	Avatar string `json:"avatar,omitempty"`
}

func encodeMemberRPCPayload(m channels.Member) channelMemberRPCPayload {
	av := m.Avatar
	return channelMemberRPCPayload{
		Member: m,
		Avatar: &av,
	}
}

// channelGatewayUnavailable reports a consistent, translated error when the
// channel backend is not connected. The gateway is always fail-closed: it never
// pretends a write succeeded by touching a local store.
func (a *App) channelGatewayUnavailable() error {
	return errors.New(t("群聊服务未连接，操作失败", "Group service disconnected. Operation failed."))
}

// channelSetHiddenInAll hides or restores a DM/group conversation in the
// sidebar's All list without changing the active conversation.
func (a *App) channelSetHiddenInAll(channelID string, hidden bool) error {
	st := a.channels
	if !a.channelStoreReady() {
		return a.channelGatewayUnavailable()
	}
	if err := a.channelGW().SetChannelHiddenInAll(channelID, hidden); err != nil {
		return err
	}
	a.refreshChannelsCache(st.activeID, st.activeTopicID)
	return nil
}

// channelSetTopicStatus resolves or reopens a topic without changing the
// active conversation.
func (a *App) channelSetTopicStatus(chID, topicID string, status channels.TopicStatus) error {
	st := a.channels
	if !a.channelStoreReady() {
		return a.channelGatewayUnavailable()
	}
	normalized := channels.TopicOpen
	if status == channels.TopicResolved {
		normalized = channels.TopicResolved
	}
	if err := a.channelGW().SetTopicStatus(topicID, normalized); err != nil {
		return err
	}
	a.refreshChannelsCache(st.activeID, st.activeTopicID)
	return nil
}

func (a *App) dropSkillsForProfileChange(p channels.MemberProfile) {
	st := a.channels
	if st == nil || p.ID == "" {
		return
	}
	for _, ch := range st.list {
		for _, m := range ch.Members {
			if m.ProfileID != p.ID {
				continue
			}
			remoteChanged := !m.ProfileOverrides["remote"] && strings.TrimSpace(m.Remote) != strings.TrimSpace(p.Remote)
			agentChanged := !m.ProfileOverrides["agent_kind"] && strings.TrimSpace(m.AgentKind) != strings.TrimSpace(p.AgentKind)
			workDirChanged := !m.ProfileOverrides["work_dir"] && strings.TrimSpace(p.WorkDir) != "" && strings.TrimSpace(m.WorkDir) != strings.TrimSpace(p.WorkDir)
			if remoteChanged || agentChanged || workDirChanged {
				st.skills.drop(m.ID)
			}
		}
	}
}

func (a *App) channelAddMember(m channels.Member) (channels.Member, error) {
	if !a.channelStoreReady() {
		return channels.Member{}, errors.New(t("群聊服务未连接，添加失败", "Group service disconnected. Add failed."))
	}
	return a.channelGW().AddMember(m)
}

func (a *App) channelUpdateMember(m channels.Member) (channels.Member, bool, error) {
	st := a.channels
	if !a.channelStoreReady() {
		return channels.Member{}, false, errors.New(t("群聊服务未连接，保存失败", "Group service disconnected. Save failed."))
	}
	gw := a.channelGW()
	old, _ := gw.GetMember(m.ID)
	updated, endpointChanged, err := gw.UpdateMember(m)
	if err != nil {
		return channels.Member{}, false, err
	}
	if endpointChanged {
		st.skills.drop(updated.ID)
	}
	if old.Enabled && !updated.Enabled {
		a.removeMemberFromAllDraftMentions(updated.ID)
	}
	return updated, endpointChanged, nil
}

func (a *App) channelSetMemberEnabledWrite(chID, memberID string, enabled bool) error {
	if !a.channelStoreReady() {
		return errors.New(t("群聊服务未连接，切换失败", "Group service disconnected. Toggle failed."))
	}
	if err := a.channelGW().SetMemberEnabled(chID, memberID, enabled); err != nil {
		return err
	}
	if !enabled {
		a.removeMemberFromAllDraftMentions(memberID)
	}
	return nil
}

func (a *App) channelSaveProfile(p channels.MemberProfile) (channels.MemberProfile, error) {
	if !a.channelStoreReady() {
		return channels.MemberProfile{}, errors.New(t("群聊服务未连接，保存档案失败", "Group service disconnected. Failed to save profile."))
	}
	if p.ID != "" {
		a.dropSkillsForProfileChange(p)
	}
	return a.channelGW().SaveProfile(p)
}

func (a *App) channelDeleteProfile(id string) error {
	if !a.channelStoreReady() {
		return errors.New(t("群聊服务未连接，删除档案失败", "Group service disconnected. Failed to delete profile."))
	}
	return a.channelGW().DeleteProfile(id)
}

func (a *App) channelSyncProfileToLinked(p channels.MemberProfile) (channels.MemberProfile, int, error) {
	if !a.channelStoreReady() {
		return channels.MemberProfile{}, 0, errors.New(t("群聊服务未连接，同步失败", "Group service disconnected. Sync failed."))
	}
	a.dropSkillsForProfileChange(p)
	return a.channelGW().SyncProfileToLinked(p)
}

func (a *App) channelUnlinkAllProfileMembers(profileID string) (int, error) {
	if !a.channelStoreReady() {
		return 0, errors.New(t("群聊服务未连接，解除关联失败", "Group service disconnected. Failed to unlink members."))
	}
	return a.channelGW().UnlinkAllProfileMembers(profileID)
}

func (a *App) channelPromoteMemberToProfile(memberID, name string) (channels.MemberProfile, channels.Member, error) {
	if !a.channelStoreReady() {
		return channels.MemberProfile{}, channels.Member{}, errors.New(t("群聊服务未连接，保存档案失败", "Group service disconnected. Failed to save profile."))
	}
	return a.channelGW().PromoteMemberToProfile(memberID, name)
}

func (a *App) channelDuplicateProfile(profileID string) (channels.MemberProfile, error) {
	if !a.channelStoreReady() {
		return channels.MemberProfile{}, errors.New(t("群聊服务未连接，复制档案失败", "Group service disconnected. Failed to duplicate profile."))
	}
	suffix := t("（副本）", " (Copy)")
	return a.channelGW().DuplicateProfile(profileID, suffix)
}

func (a *App) channelOpenDMByProfile(prof channels.MemberProfile) (channels.Channel, error) {
	if !a.channelStoreReady() {
		return channels.Channel{}, errors.New(t("群聊服务未连接，打开私聊失败", "Group service disconnected. Failed to open DM."))
	}
	return a.channelGW().OpenDMByProfile(prof)
}

func (a *App) channelOpenDMFromMember(m channels.Member) (channels.Channel, error) {
	if !a.channelStoreReady() {
		return channels.Channel{}, errors.New(t("群聊服务未连接，打开私聊失败", "Group service disconnected. Failed to open DM."))
	}
	return a.channelGW().OpenDMFromMember(m)
}

func applyProfileFieldsOntoMember(m *channels.Member, prof channels.MemberProfile) {
	if name := strings.TrimSpace(prof.Name); name != "" {
		m.DisplayName = name
	}
	m.Avatar = prof.Avatar
	if kind := strings.TrimSpace(prof.AgentKind); kind != "" {
		m.AgentKind = kind
	}
	m.Model = prof.Model
	m.ThoughtLevel = prof.ThoughtLevel
	m.PermissionMode = prof.PermissionMode
	m.Kind = channels.NormalizeMemberKind(prof.Kind)
	m.RoleKind = channels.NormalizeRoleKind(prof.RoleKind)
	m.Remote = prof.Remote
	if strings.TrimSpace(prof.WorkDir) != "" {
		m.WorkDir = prof.WorkDir
	}
	m.Role = prof.Role
	m.Persona = prof.Persona
	m.SkillMode = prof.EffectiveSkillMode()
	m.Skills = append([]string(nil), prof.Skills...)
	m.AutoApprove = prof.AutoApprove
	m.CompactPercent = channels.NormalizeCompactPercent(prof.CompactPercent)
	m.BillionContext = prof.BillionContext
}
