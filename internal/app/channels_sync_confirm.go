package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

const (
	syncConfirmOverwriteLinked = "overwrite-linked"
	syncConfirmPushProfile     = "push-profile"
	syncConfirmFollowProfile   = "follow-profile"
)

type syncConfirmOverrideRow struct {
	member string
	fields []string
}

type syncConfirmPreview struct {
	action         string
	profileName    string
	linkedCount    int
	otherCount     int
	changedFields  []string
	ownOverrides   []string
	overrides      []syncConfirmOverrideRow
	otherOverrides []syncConfirmOverrideRow
}

// memberModalProfileDraft builds the profile that "Overwrite linked" would save
// from the current profile modal draft, with the same validation as saving.
func (a *App) memberModalProfileDraft(st *channelsState) (channels.MemberProfile, error) {
	if st == nil || st.store == nil || st.memModalProfileID == "" {
		return channels.MemberProfile{}, errors.New(t("群聊存储尚未就绪。", "Group store is not ready."))
	}
	name := strings.TrimSpace(st.memModalDisplay)
	if name == "" {
		name = strings.TrimSpace(st.memModalHandle)
	}
	if name == "" {
		st.memModalTab = 1
		return channels.MemberProfile{}, errors.New(t("请填写机器人名称。", "Bot name is required."))
	}
	agentKind := strings.TrimSpace(st.memModalAgent)
	if agentKind == "" {
		agentKind = string(launch.Claude)
	}
	remote := strings.TrimSpace(st.memModalRemote)
	old, _ := st.store.GetMemberProfile(st.memModalProfileID)
	if st.memModalBillionContext && !a.biliHostReady(remote) && (!old.BillionContext || strings.TrimSpace(old.Remote) != remote) {
		return channels.MemberProfile{}, errors.New(t("请先在对应机器设置中安装 billion-context", "Install billion-context on this machine first"))
	}
	handle := channels.NormalizeHandle(st.memModalHandle)
	if handle == "" {
		handle = channels.NormalizeHandle(name)
	}
	return channels.MemberProfile{
		ID:             st.memModalProfileID,
		Handle:         handle,
		Name:           name,
		Avatar:         st.memModalAvatar,
		AgentKind:      agentKind,
		Model:          strings.TrimSpace(st.memModalModel),
		ThoughtLevel:   strings.TrimSpace(st.memModalThought),
		PermissionMode: st.memModalMode,
		Kind:           st.memModalKind,
		RoleKind:       st.memModalRoleKind,
		Remote:         remote,
		WorkDir:        strings.TrimSpace(st.memModalWorkDir),
		Role:           strings.TrimSpace(st.memModalRole),
		Persona:        st.memModalPersona,
		SkillMode:      st.memSkillMode,
		Skills:         splitSkillsInput(st.memModalSkills),
		AutoApprove:    st.memModalAutoApprove,
		CompactPercent: st.memModalCompactPercent,
		BillionContext: st.memModalBillionContext,
	}, nil
}

// pushMemberDraftFromModal returns the profile that "Save to profile" would
// persist from the current member draft.
func pushMemberDraftFromModal(st *channelsState, prof channels.MemberProfile) channels.MemberProfile {
	prof.Handle = channels.NormalizeHandle(st.memModalHandle)
	prof.Name = strings.TrimSpace(st.memModalDisplay)
	if prof.Name == "" {
		prof.Name = st.memModalHandle
	}
	if prof.Handle == "" {
		prof.Handle = channels.NormalizeHandle(prof.Name)
	}
	prof.Avatar = st.memModalAvatar
	prof.AgentKind = st.memModalAgent
	prof.Model = strings.TrimSpace(st.memModalModel)
	prof.ThoughtLevel = strings.TrimSpace(st.memModalThought)
	prof.PermissionMode = st.memModalMode
	prof.Kind = st.memModalKind
	prof.RoleKind = st.memModalRoleKind
	prof.Remote = strings.TrimSpace(st.memModalRemote)
	prof.WorkDir = strings.TrimSpace(st.memModalWorkDir)
	prof.Role = strings.TrimSpace(st.memModalRole)
	prof.Persona = st.memModalPersona
	prof.SkillMode = st.memSkillMode
	prof.Skills = splitSkillsInput(st.memModalSkills)
	prof.AutoApprove = st.memModalAutoApprove
	prof.CompactPercent = st.memModalCompactPercent
	prof.BillionContext = st.memModalBillionContext
	return prof
}

func syncBoolValue(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func syncSkillsValue(skills []string) string {
	return strings.Join(channels.CleanSkills(skills), "\x00")
}

func memberSyncValues(m channels.Member) map[string]string {
	return map[string]string{
		"display_name":    strings.TrimSpace(m.DisplayName),
		"avatar":          m.Avatar,
		"agent_kind":      strings.TrimSpace(m.AgentKind),
		"model":           strings.TrimSpace(m.Model),
		"thought_level":   strings.TrimSpace(m.ThoughtLevel),
		"permission_mode": m.PermissionMode,
		"kind":            string(channels.NormalizeMemberKind(m.Kind)),
		"role_kind":       string(channels.NormalizeRoleKind(m.RoleKind)),
		"remote":          strings.TrimSpace(m.Remote),
		"work_dir":        strings.TrimSpace(m.WorkDir),
		"role":            strings.TrimSpace(m.Role),
		"persona":         m.Persona,
		"skill_mode":      string(m.SkillMode),
		"skills":          syncSkillsValue(m.Skills),
		"auto_approve":    syncBoolValue(m.AutoApprove),
		"compact_percent": strconv.Itoa(channels.NormalizeCompactPercent(m.CompactPercent)),
		"billion_context": syncBoolValue(m.BillionContext),
	}
}

func profileSyncValues(p channels.MemberProfile) map[string]string {
	agentKind := strings.TrimSpace(p.AgentKind)
	if agentKind == "" {
		agentKind = string(launch.Claude)
	}
	return map[string]string{
		"display_name":    strings.TrimSpace(p.Name),
		"avatar":          p.Avatar,
		"agent_kind":      agentKind,
		"model":           strings.TrimSpace(p.Model),
		"thought_level":   strings.TrimSpace(p.ThoughtLevel),
		"permission_mode": p.PermissionMode,
		"kind":            string(channels.NormalizeMemberKind(p.Kind)),
		"role_kind":       string(channels.NormalizeRoleKind(p.RoleKind)),
		"remote":          strings.TrimSpace(p.Remote),
		"work_dir":        strings.TrimSpace(p.WorkDir),
		"role":            strings.TrimSpace(p.Role),
		"persona":         p.Persona,
		"skill_mode":      string(p.SkillMode),
		"skills":          syncSkillsValue(p.Skills),
		"auto_approve":    syncBoolValue(p.AutoApprove),
		"compact_percent": strconv.Itoa(channels.NormalizeCompactPercent(p.CompactPercent)),
		"billion_context": syncBoolValue(p.BillionContext),
	}
}

// diffSyncFieldKeys returns the synced field keys whose values differ between
// from and to, in canonical display order. An empty profile work directory
// leaves linked members' directories untouched, so work_dir is skipped then.
func diffSyncFieldKeys(from, to map[string]string, skipEmptyWorkDir bool) []string {
	var keys []string
	for _, key := range profileSyncFieldOrder {
		if key == "work_dir" && skipEmptyWorkDir && to["work_dir"] == "" {
			continue
		}
		if from[key] != to[key] {
			keys = append(keys, key)
		}
	}
	return keys
}

func overrideFieldKeys(overrides map[string]bool) map[string]bool {
	out := map[string]bool{}
	for key, on := range overrides {
		if on {
			out[key] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *App) syncMemberLabel(m channels.Member) string {
	base := strings.TrimSpace(m.Label())
	if h := strings.TrimSpace(m.Handle); h != "" && !strings.EqualFold(h, base) {
		base = fmt.Sprintf("%s (@%s)", base, h)
	}
	if base == "" {
		base = m.ID
	}
	var target string
	for _, ch := range a.channels.list {
		if ch.ID != m.ChannelID {
			continue
		}
		if ch.IsDM() {
			target = t("私聊", "DM")
		} else if name := strings.TrimSpace(ch.Name); name != "" {
			target = "#" + name
		}
		break
	}
	if target == "" {
		return base
	}
	return base + " · " + target
}

func (a *App) buildSyncConfirmPreview(st *channelsState, action string) (syncConfirmPreview, error) {
	preview := syncConfirmPreview{action: action}
	if st == nil || st.store == nil || st.memModalProfileID == "" {
		return preview, errors.New(t("群聊存储尚未就绪。", "Group store is not ready."))
	}
	switch action {
	case syncConfirmOverwriteLinked:
		draft, err := a.memberModalProfileDraft(st)
		if err != nil {
			return preview, err
		}
		preview.profileName = draft.Name
		_, _, linked, _ := a.profileSyncSummary(st.memModalProfileID)
		preview.linkedCount = len(linked)
		to := profileSyncValues(draft)
		changedKeys := map[string]bool{}
		for _, m := range linked {
			from := memberSyncValues(m)
			for _, key := range diffSyncFieldKeys(from, to, true) {
				changedKeys[key] = true
			}
			overrideKeys := overrideFieldKeys(m.ProfileOverrides)
			if len(overrideKeys) > 0 {
				preview.overrides = append(preview.overrides, syncConfirmOverrideRow{
					member: a.syncMemberLabel(m),
					fields: profileSyncFieldLabels(overrideKeys),
				})
			}
		}
		preview.changedFields = profileSyncFieldLabels(changedKeys)
	case syncConfirmPushProfile:
		prof, err := st.store.GetMemberProfile(st.memModalProfileID)
		if err != nil {
			return preview, err
		}
		draft := pushMemberDraftFromModal(st, prof)
		preview.profileName = prof.Name
		from := profileSyncValues(prof)
		to := profileSyncValues(draft)
		preview.changedFields = profileSyncFieldLabels(overrideKeysFromKeys(diffSyncFieldKeys(from, to, false)))
		preview.ownOverrides = profileSyncFieldLabels(overrideFieldKeys(st.memModalOverrides))
		_, _, linked, _ := a.profileSyncSummary(st.memModalProfileID)
		for _, m := range linked {
			if m.ID == st.memModalEditID {
				continue
			}
			preview.otherCount++
			if keys := overrideFieldKeys(m.ProfileOverrides); len(keys) > 0 {
				preview.otherOverrides = append(preview.otherOverrides, syncConfirmOverrideRow{
					member: a.syncMemberLabel(m),
					fields: profileSyncFieldLabels(keys),
				})
			}
		}
	case syncConfirmFollowProfile:
		prof, err := st.store.GetMemberProfile(st.memModalProfileID)
		if err != nil {
			return preview, err
		}
		preview.profileName = prof.Name
		keys := overrideFieldKeys(st.memModalOverrides)
		preview.ownOverrides = profileSyncFieldLabels(keys)
		preview.changedFields = preview.ownOverrides
	default:
		return preview, errors.New("unknown sync action")
	}
	return preview, nil
}

func overrideKeysFromKeys(keys []string) map[string]bool {
	out := map[string]bool{}
	for _, key := range keys {
		out[key] = true
	}
	return out
}

// openSyncConfirm validates the modal draft and opens the preview dialog for
// the requested sync action. Errors stay in the member modal banner.
func (a *App) openSyncConfirm(st *channelsState, action string) {
	if st == nil {
		return
	}
	if _, err := a.buildSyncConfirmPreview(st, action); err != nil {
		st.memModalErr = err.Error()
		return
	}
	st.memModalErr = ""
	st.syncConfirmAction = action
}

// applySyncConfirm performs a confirmed sync action and returns toast text.
func (a *App) applySyncConfirm(st *channelsState, action string) (string, string, error) {
	switch action {
	case syncConfirmOverwriteLinked:
		count, err := a.syncProfileToAllLinked(st)
		if err != nil {
			return "", "", err
		}
		return fmt.Sprintf(t("已覆盖 %d 个关联成员", "Overwrote %d linked members"), count), "", nil
	case syncConfirmPushProfile:
		saved, err := a.pushMemberToProfile(st)
		if err != nil {
			return "", "", err
		}
		a.refreshChannelsCache(st.memModalChannelID, st.activeTopicID)
		return fmt.Sprintf(t("已写回全局档案「%s」", "Saved to global profile %q"), saved.Name),
			t("关联成员的本地覆写已清除", "Local overrides on this member were cleared"), nil
	case syncConfirmFollowProfile:
		if err := a.restoreMemberToProfile(st); err != nil {
			return "", "", err
		}
		return t("已恢复跟随全局档案", "Following the global profile again"), "", nil
	default:
		return "", "", errors.New("unknown sync action")
	}
}

func (a *App) syncFieldChipRow(labels []string) {
	if len(labels) == 0 {
		return
	}
	p := a.palette
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
		for _, label := range labels {
			ui.Text(label).Style(s.FontSize(11), s.FontWeight(550), s.TextColor(p.Brand), s.Padding(2, 7), s.Radius(5), s.Background(hexaAlpha(p.Brand, 0.09)))
		}
	})
}

func (a *App) syncOverrideRows(rows []syncConfirmOverrideRow, warning bool) {
	p := a.palette
	ink := p.Ink
	if warning {
		ink = p.Amber
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		for _, row := range rows {
			ui.Textf(t("%s：%s", "%s: %s"), row.member, strings.Join(row.fields, "、")).Style(s.FontSize(11.5), s.TextColor(ink), s.Width(s.Fill))
		}
	})
}

func (a *App) channelSyncConfirmModal() {
	st := a.channels
	if st == nil || st.syncConfirmAction == "" {
		return
	}
	p := a.palette
	c := ui.Current()
	action := st.syncConfirmAction
	preview, previewErr := a.buildSyncConfirmPreview(st, action)
	open := ui.NewSignal(true)
	panelDialog(open, func(panel ui.Element) {
		panelForm(460).Children(func() {
			title := t("确认同步", "Confirm sync")
			intro := ""
			confirmLabel := t("确认", "Confirm")
			switch action {
			case syncConfirmOverwriteLinked:
				title = t("覆盖关联成员", "Overwrite linked members")
				intro = fmt.Sprintf(t("将用当前档案覆盖 %d 个关联成员（%s），并清除它们的本地覆写。",
					"Will overwrite %d linked members with profile %q and clear their local overrides."), preview.linkedCount, preview.profileName)
				confirmLabel = fmt.Sprintf(t("覆盖 %d 个成员", "Overwrite %d members"), preview.linkedCount)
			case syncConfirmPushProfile:
				title = t("写回全局档案", "Save to global profile")
				intro = fmt.Sprintf(t("将把当前成员配置写入全局档案「%s」，并清除本成员的本地覆写；其他关联成员会跟随档案更新（有本地覆写的字段除外）。",
					"Write this member's settings to global profile %q and clear this member's local overrides; other linked members follow the profile except fields overridden locally."), preview.profileName)
				confirmLabel = t("写回档案", "Save to profile")
			case syncConfirmFollowProfile:
				title = t("恢复跟随档案", "Follow global profile")
				intro = fmt.Sprintf(t("将丢弃本成员的本地覆写，并按全局档案「%s」恢复以下字段：",
					"Discard this member's local overrides and restore these fields from global profile %q:"), preview.profileName)
				confirmLabel = t("恢复跟随", "Follow profile")
			}
			ui.Text(title).Style(panelTitle(p.Ink))
			if previewErr != nil {
				ui.Text(previewErr.Error()).Style(s.FontSize(12), s.TextColor(p.dangerInk()))
			} else {
				ui.Text(intro).Style(s.FontSize(12), s.TextColor(p.Muted))
			}
			if previewErr == nil {
				panelFormScroll(a.scrollState("ch-sync-confirm:"+action), 330, 180, func() {
					switch action {
					case syncConfirmOverwriteLinked:
						if len(preview.changedFields) > 0 {
							ui.Text(t("将同步的字段", "Fields to sync")).Style(panelSection(p.Ink))
							a.syncFieldChipRow(preview.changedFields)
						} else {
							ui.Text(t("关联成员的配置已与档案一致，无需更新字段。", "Linked members already match the profile; no fields will change.")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						}
						if len(preview.overrides) > 0 {
							ui.Text(fmt.Sprintf(t("将清除 %d 个成员的本地覆写：", "Local overrides to clear on %d members:"), len(preview.overrides))).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Amber))
							a.syncOverrideRows(preview.overrides, true)
						}
					case syncConfirmPushProfile:
						if len(preview.changedFields) > 0 {
							ui.Text(t("将写入档案的字段", "Fields to write to the profile")).Style(panelSection(p.Ink))
							a.syncFieldChipRow(preview.changedFields)
						} else {
							ui.Text(t("全局档案没有字段变化。", "No profile fields will change.")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						}
						if len(preview.ownOverrides) > 0 {
							ui.Text(fmt.Sprintf(t("将清除本成员的本地覆写：%s", "Local overrides to clear on this member: %s"), strings.Join(preview.ownOverrides, "、"))).Style(s.FontSize(11.5), s.TextColor(p.Amber), s.Width(s.Fill))
						}
						if preview.otherCount > 0 {
							ui.Text(fmt.Sprintf(t("其他 %d 个关联成员会跟随档案更新。", "%d other linked members will follow the profile."), preview.otherCount)).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						}
						if len(preview.otherOverrides) > 0 {
							ui.Text(t("以下成员的本地覆写字段保持不变：", "Local overrides kept on other members:")).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Ink))
							a.syncOverrideRows(preview.otherOverrides, false)
						}
					case syncConfirmFollowProfile:
						if len(preview.ownOverrides) > 0 {
							ui.Text(t("将按全局档案恢复的字段", "Fields restored from the profile")).Style(panelSection(p.Ink))
							a.syncFieldChipRow(preview.ownOverrides)
						} else {
							ui.Text(t("该成员没有本地覆写。", "This member has no local overrides.")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						}
						ui.Text(t("本页尚未保存的修改也会一并丢弃。", "Unsaved edits on this page will also be discarded.")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
					}
					ui.Text(t("成员 @ 标识与启用状态仅在本群聊生效，不随档案同步。", "Member @handles and enabled state are channel-local and never synced by the profile.")).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.Width(s.Fill))
				})
			}
			panelActions().Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					st.syncConfirmAction = ""
					open.Set(false)
				})
				if previewErr == nil {
					panelPrimaryButton(confirmLabel).OnClick(func() {
						toastID := "channel-sync-confirm"
						switch action {
						case syncConfirmOverwriteLinked:
							toastID = "channel-profile-sync"
						case syncConfirmPushProfile:
							toastID = "channel-member-profile-push"
						case syncConfirmFollowProfile:
							toastID = "channel-member-profile-follow"
						}
						title, desc, err := a.applySyncConfirm(st, action)
						st.syncConfirmAction = ""
						open.Set(false)
						if err != nil {
							st.memModalErr = err.Error()
							return
						}
						st.memModalErr = ""
						c.AddToast(ui.Toast{
							ID:          toastID,
							Title:       title,
							Description: desc,
							Type:        "success",
							Timeout:     3 * time.Second,
						})
					})
				}
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			return
		}
		st.syncConfirmAction = ""
	})
}
