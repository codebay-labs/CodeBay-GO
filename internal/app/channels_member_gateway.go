package app

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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

func (st *channelsState) hasDaemonMethod(method string) bool {
	return st != nil && st.daemonMethods != nil && st.daemonMethods[method]
}

// channelSetHiddenInAll hides or restores a DM/group conversation in the
// sidebar's All list without changing the active conversation.
func (a *App) channelSetHiddenInAll(channelID string, hidden bool) error {
	st := a.channels
	if st == nil || st.store == nil {
		return errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return errors.New(t("群聊服务未连接，操作失败", "Group service disconnected. Operation failed."))
		}
		if st.hasDaemonMethod(protocol.MethodChannelsSetHiddenInAll) {
			if err := a.agentRPC.callRPC(protocol.MethodChannelsSetHiddenInAll, map[string]any{
				"id":     channelID,
				"hidden": hidden,
			}, nil); err != nil {
				return err
			}
		} else if err := st.store.SetChannelHiddenInAll(channelID, hidden); err != nil {
			return err
		}
	} else if err := st.store.SetChannelHiddenInAll(channelID, hidden); err != nil {
		return err
	}
	a.refreshChannelsCache(st.activeID, st.activeTopicID)
	return nil
}

// channelSetTopicStatus resolves or reopens a topic without changing the
// active conversation.
func (a *App) channelSetTopicStatus(chID, topicID string, status channels.TopicStatus) error {
	st := a.channels
	if st == nil || st.store == nil {
		return errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	normalized := channels.TopicOpen
	if status == channels.TopicResolved {
		normalized = channels.TopicResolved
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return errors.New(t("群聊服务未连接，操作失败", "Group service disconnected. Operation failed."))
		}
		if st.hasDaemonMethod(protocol.MethodChannelsTopicSetStatus) {
			if err := a.agentRPC.callRPC(protocol.MethodChannelsTopicSetStatus, map[string]any{
				"topic_id": topicID,
				"status":   string(normalized),
			}, nil); err != nil {
				return err
			}
		} else if err := st.store.SetTopicStatus(topicID, normalized); err != nil {
			return err
		}
	} else if err := st.store.SetTopicStatus(topicID, normalized); err != nil {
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

func (a *App) applyLocalProfileEffects(affected []channels.ProfileAffectedMember) {
	st := a.channels
	if st == nil {
		return
	}
	for _, eff := range affected {
		if eff.EndpointChanged {
			st.skills.drop(eff.MemberID)
			if st.hub != nil {
				st.hub.NotifyMemberEndpointChanged(eff.ChannelID, eff.MemberID)
			}
			continue
		}
		a.pushMemberSettings(eff.Before, eff.After)
	}
}

func (a *App) channelAddMember(m channels.Member) (channels.Member, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return channels.Member{}, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return channels.Member{}, errors.New(t("群聊服务未连接，添加失败", "Group service disconnected. Add failed."))
		}
		var out channelMemberRPCResponse
		if err := a.agentRPC.callRPC(protocol.MethodChannelsMemberAdd, encodeMemberRPCPayload(m), &out); err != nil {
			return channels.Member{}, err
		}
		out.Member.Avatar = out.Avatar
		return out.Member, nil
	}
	return st.store.AddMember(m)
}

func (a *App) channelUpdateMember(m channels.Member) (channels.Member, bool, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return channels.Member{}, false, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	old, _ := st.store.GetMember(m.ID)
	if st.daemonBacked {
		if a.agentRPC == nil {
			return channels.Member{}, false, errors.New(t("群聊服务未连接，保存失败", "Group service disconnected. Save failed."))
		}
		var resp struct {
			Member          channelMemberRPCResponse `json:"member"`
			EndpointChanged bool                     `json:"endpoint_changed"`
		}
		if err := a.agentRPC.callRPC(protocol.MethodChannelsMemberUpdate, encodeMemberRPCPayload(m), &resp); err != nil {
			return channels.Member{}, false, err
		}
		updated := resp.Member.Member
		updated.Avatar = resp.Member.Avatar
		if resp.EndpointChanged {
			st.skills.drop(updated.ID)
		}
		if old.Enabled && !updated.Enabled {
			a.removeMemberFromAllDraftMentions(updated.ID)
		}
		return updated, resp.EndpointChanged, nil
	}
	updated, endpointChanged, err := st.store.UpdateMember(m)
	if err != nil {
		return channels.Member{}, false, err
	}
	if endpointChanged {
		st.skills.drop(updated.ID)
		if st.hub != nil {
			st.hub.NotifyMemberEndpointChanged(updated.ChannelID, updated.ID)
		}
	} else {
		a.pushMemberSettings(old, updated)
	}
	if old.Enabled && !updated.Enabled {
		a.channelMemberDisabled(updated.ChannelID, updated.ID)
	}
	return updated, endpointChanged, nil
}

func (a *App) channelSetMemberEnabledWrite(chID, memberID string, enabled bool) error {
	st := a.channels
	if st == nil || st.store == nil {
		return errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return errors.New(t("群聊服务未连接，切换失败", "Group service disconnected. Toggle failed."))
		}
		if st.hasDaemonMethod(protocol.MethodChannelsMemberSetEnabled) {
			if err := a.agentRPC.callRPC(protocol.MethodChannelsMemberSetEnabled, map[string]any{
				"channel_id": chID,
				"member_id":  memberID,
				"enabled":    enabled,
			}, nil); err != nil {
				return err
			}
			if !enabled {
				a.removeMemberFromAllDraftMentions(memberID)
			}
			return nil
		}
		if err := st.store.SetMemberEnabled(chID, memberID, enabled); err != nil {
			return err
		}
		if !enabled {
			a.channelMemberDisabled(chID, memberID)
		}
		return nil
	}
	if err := st.store.SetMemberEnabled(chID, memberID, enabled); err != nil {
		return err
	}
	if !enabled {
		a.channelMemberDisabled(chID, memberID)
	}
	return nil
}

func (a *App) channelSaveProfile(p channels.MemberProfile) (channels.MemberProfile, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return channels.MemberProfile{}, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return channels.MemberProfile{}, errors.New(t("群聊服务未连接，保存档案失败", "Group service disconnected. Failed to save profile."))
		}
		if p.ID != "" {
			a.dropSkillsForProfileChange(p)
		}
		var out channels.MemberProfile
		if err := a.agentRPC.callRPC(protocol.MethodChannelsProfilesSave, p, &out); err != nil {
			return channels.MemberProfile{}, err
		}
		return out, nil
	}
	if p.ID == "" {
		return st.store.CreateMemberProfile(p)
	}
	saved, affected, err := st.store.UpdateMemberProfileWithEffects(p)
	if err != nil {
		return channels.MemberProfile{}, err
	}
	a.applyLocalProfileEffects(affected)
	return saved, nil
}

func (a *App) channelDeleteProfile(id string) error {
	st := a.channels
	if st == nil || st.store == nil {
		return errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return errors.New(t("群聊服务未连接，删除档案失败", "Group service disconnected. Failed to delete profile."))
		}
		return a.agentRPC.callRPC(protocol.MethodChannelsProfilesDelete, map[string]string{"id": id}, nil)
	}
	_, err := st.store.DeleteMemberProfileWithChannels(id)
	return err
}

func (a *App) channelSyncProfileToLinked(p channels.MemberProfile) (channels.MemberProfile, int, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return channels.MemberProfile{}, 0, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return channels.MemberProfile{}, 0, errors.New(t("群聊服务未连接，同步失败", "Group service disconnected. Sync failed."))
		}
		a.dropSkillsForProfileChange(p)
		if st.hasDaemonMethod(protocol.MethodChannelsProfilesSync) {
			var resp struct {
				Profile channels.MemberProfile `json:"profile"`
				Count   int                    `json:"count"`
			}
			if err := a.agentRPC.callRPC(protocol.MethodChannelsProfilesSync, p, &resp); err != nil {
				return channels.MemberProfile{}, 0, err
			}
			return resp.Profile, resp.Count, nil
		}
		saved, err := a.channelSaveProfile(p)
		if err != nil {
			return channels.MemberProfile{}, 0, err
		}
		_, _, linked, _ := a.profileSyncSummary(saved.ID)
		count := 0
		for _, m := range linked {
			applyProfileFieldsOntoMember(&m, saved)
			m.ProfileID = saved.ID
			m.ProfileOverrides = nil
			if _, _, err := a.channelUpdateMember(m); err != nil {
				return saved, count, err
			}
			count++
		}
		return saved, count, nil
	}
	saved, affected, err := st.store.SyncProfileToLinked(p)
	if err != nil {
		return channels.MemberProfile{}, 0, err
	}
	a.applyLocalProfileEffects(affected)
	return saved, len(affected), nil
}

func (a *App) channelUnlinkAllProfileMembers(profileID string) (int, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return 0, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return 0, errors.New(t("群聊服务未连接，解除关联失败", "Group service disconnected. Failed to unlink members."))
		}
		if st.hasDaemonMethod(protocol.MethodChannelsProfilesUnlinkAll) {
			var resp struct {
				Count int `json:"count"`
			}
			if err := a.agentRPC.callRPC(protocol.MethodChannelsProfilesUnlinkAll, map[string]string{"id": profileID}, &resp); err != nil {
				return 0, err
			}
			return resp.Count, nil
		}
		_, _, linked, _ := a.profileSyncSummary(profileID)
		count := 0
		for _, m := range linked {
			m.ProfileID = ""
			m.ProfileOverrides = nil
			if _, _, err := a.channelUpdateMember(m); err != nil {
				return count, err
			}
			count++
		}
		return count, nil
	}
	affected, err := st.store.UnlinkAllProfileMembers(profileID)
	if err != nil {
		return 0, err
	}
	return len(affected), nil
}

func (a *App) channelPromoteMemberToProfile(memberID, name string) (channels.MemberProfile, channels.Member, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return channels.MemberProfile{}, channels.Member{}, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked {
		if a.agentRPC == nil {
			return channels.MemberProfile{}, channels.Member{}, errors.New(t("群聊服务未连接，保存档案失败", "Group service disconnected. Failed to save profile."))
		}
		if st.hasDaemonMethod(protocol.MethodChannelsProfilesPromote) {
			var resp struct {
				Profile channels.MemberProfile   `json:"profile"`
				Member  channelMemberRPCResponse `json:"member"`
			}
			if err := a.agentRPC.callRPC(protocol.MethodChannelsProfilesPromote, map[string]string{
				"member_id": memberID,
				"name":      name,
			}, &resp); err != nil {
				return channels.MemberProfile{}, channels.Member{}, err
			}
			resp.Member.Member.Avatar = resp.Member.Avatar
			return resp.Profile, resp.Member.Member, nil
		}
	}
	return st.store.PromoteMemberToProfile(memberID, name)
}

func (a *App) channelDuplicateProfile(profileID string) (channels.MemberProfile, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return channels.MemberProfile{}, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	suffix := t("（副本）", " (Copy)")
	if st.daemonBacked {
		if a.agentRPC == nil {
			return channels.MemberProfile{}, errors.New(t("群聊服务未连接，复制档案失败", "Group service disconnected. Failed to duplicate profile."))
		}
		if st.hasDaemonMethod(protocol.MethodChannelsProfilesDuplicate) {
			var out channels.MemberProfile
			if err := a.agentRPC.callRPC(protocol.MethodChannelsProfilesDuplicate, map[string]string{
				"id":     profileID,
				"suffix": suffix,
			}, &out); err != nil {
				return channels.MemberProfile{}, err
			}
			return out, nil
		}
		prof, err := st.store.GetMemberProfile(profileID)
		if err != nil {
			return channels.MemberProfile{}, err
		}
		prof.ID = ""
		prof.Handle = ""
		prof.Name += suffix
		return a.channelSaveProfile(prof)
	}
	return st.store.DuplicateMemberProfile(profileID, suffix)
}

func (a *App) channelOpenDMByProfile(prof channels.MemberProfile) (channels.Channel, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return channels.Channel{}, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked && a.agentRPC != nil && st.hasDaemonMethod(protocol.MethodChannelsOpenDM) {
		var resp struct {
			ID string `json:"id"`
		}
		if err := a.agentRPC.callRPC(protocol.MethodChannelsOpenDM, map[string]string{"profile_id": prof.ID}, &resp); err == nil && resp.ID != "" {
			return st.store.GetChannel(resp.ID)
		} else if err != nil {
			// Older daemons only accept group_id + member_id on channels.dm.open.
			if _, ok := st.store.GetMemberProfile(prof.ID); ok != nil {
				return channels.Channel{}, err
			}
		}
	}
	return st.store.FindOrCreateDMByProfile(prof)
}

func (a *App) channelOpenDMFromMember(m channels.Member) (channels.Channel, error) {
	st := a.channels
	if st == nil || st.store == nil {
		return channels.Channel{}, errors.New(t("群聊存储尚未就绪。", "Channel store is not ready."))
	}
	if st.daemonBacked && a.agentRPC != nil && st.hasDaemonMethod(protocol.MethodChannelsOpenDM) {
		var resp struct {
			ID string `json:"id"`
		}
		if err := a.agentRPC.callRPC(protocol.MethodChannelsOpenDM, map[string]string{
			"group_id":  m.ChannelID,
			"member_id": m.ID,
		}, &resp); err != nil {
			return channels.Channel{}, err
		}
		return st.store.GetChannel(resp.ID)
	}
	return st.store.CreateDMChannel(m, m.ProfileID)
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

var _ = json.Marshal
