package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

func (a *App) openCreateChannelModal(projectKey string) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.chModalOpen = true
	st.chModalEditID = ""
	st.chModalProject = strings.TrimSpace(projectKey)
	if st.chModalProject == "" {
		st.chModalProject = a.defaultChannelProjectKey()
	}
	st.chModalCollab = channels.Collaboration{}
	st.chModalName = ""
	st.chModalDesc = ""
	st.chModalLeadID = ""
	st.chModalMaxHops = strconv.Itoa(channels.DefaultMaxAutoHops)
	st.chModalErr = ""
}

func (a *App) openEditChannelModal(ch channels.Channel) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.chModalOpen = true
	st.chModalEditID = ch.ID
	st.chModalProject = ch.ProjectKey
	st.chModalCollab = ch.Collaboration
	st.chModalName = ch.Name
	st.chModalDesc = ch.Description
	st.chModalLeadID = ch.LeadMemberID
	st.chModalMaxHops = strconv.Itoa(ch.EffectiveMaxAutoHops())
	st.chModalErr = ""
}

func (a *App) openCreateTopicModal(channelID string) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.topicModalOpen = true
	st.topicModalChannelID = channelID
	st.topicModalEditID = ""
	st.topicModalTitle = ""
	st.topicModalKind = channels.TopicFeature
	st.topicModalDesc = ""
	st.topicModalErr = ""
}

func (a *App) openEditTopicModal(top channels.Topic) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.topicModalOpen = true
	st.topicModalChannelID = top.ChannelID
	st.topicModalEditID = top.ID
	st.topicModalTitle = top.Title
	st.topicModalKind = top.Kind
	st.topicModalDesc = top.Description
	st.topicModalErr = ""
}

func (a *App) openAddMemberModal(channelID string) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.memberOptions.stop()
	st.memberOptions = memberOptionsState{}
	st.memModalOpen = true
	st.memModalChannelID = channelID
	st.memModalEditID = ""
	st.memModalHandle = ""
	st.memModalDisplay = ""
	st.memModalAgent = string(launch.Claude)
	st.memModalModel = ""
	st.memModalMode = ""
	st.memModalRoleKind = channels.RoleNone
	st.memModalRoleCustom = ""
	st.memModalKind = channels.MemberExec
	st.memModalRemote = ""
	st.memModalWorkDir = ""
	st.memModalRole = ""
	st.memModalPersona = ""
	st.resetMemberPreferences(channels.SkillAuto)
	st.memModalSkills = ""
	st.memModalAutoApprove = false
	st.memModalEnabled = true
	st.memModalProjectPopover = false
	st.memModalErr = ""
	st.memModalReuseNotice = ""
	st.memModalTab = 0
	a.resetMemberAgentDiscovery(st)
	a.resetMemberSkillDiscovery(st)

	if ch, ok := a.activeChannel(); ok && ch.ID == channelID {
		for _, pr := range a.projectList {
			if strings.EqualFold(pr.Name, ch.ProjectKey) {
				st.memModalRemote = pr.Remote
				st.memModalWorkDir = pr.Path
				break
			}
		}
	}
}

func (a *App) openEditMemberModal(m channels.Member) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.memberOptions.stop()
	st.memberOptions = memberOptionsState{}
	st.memModalOpen = true
	st.memModalChannelID = m.ChannelID
	st.memModalEditID = m.ID
	st.memModalHandle = m.Handle
	st.memModalDisplay = m.DisplayName
	st.memModalAgent = m.AgentKind
	st.memModalModel = m.Model
	st.memModalMode = m.PermissionMode
	st.memModalRoleKind = channels.NormalizeRoleKind(m.RoleKind)
	st.memModalRoleCustom = ""
	st.memModalKind = channels.NormalizeMemberKind(m.Kind)
	st.memModalRemote = m.Remote
	st.memModalWorkDir = m.WorkDir
	st.memModalRole = m.Role
	st.memModalPersona = m.Persona
	st.resetMemberPreferences(m.EffectiveSkillMode())
	st.memModalSkills = strings.Join(m.Skills, ", ")
	st.memModalAutoApprove = m.AutoApprove
	st.memModalEnabled = m.Enabled
	st.memModalProjectPopover = false
	st.memModalErr = ""
	st.memModalReuseNotice = ""
	st.memModalTab = 0
	a.resetMemberAgentDiscovery(st)
	a.resetMemberSkillDiscovery(st)
}

// roleKindChoices offers the built-in trades plus every custom one already used
// in this workspace, so a trade typed once stays pickable for the next member.
func (a *App) roleKindChoices() []channels.RoleKind {
	out := append([]channels.RoleKind{channels.RoleNone}, channels.RoleKinds...)
	seen := make(map[channels.RoleKind]bool, len(out))
	for _, r := range out {
		seen[r] = true
	}
	custom := func(r channels.RoleKind) {
		r = channels.NormalizeRoleKind(r)
		if r == channels.RoleNone || seen[r] {
			return
		}
		seen[r] = true
		out = append(out, r)
	}
	if a.channels != nil {
		custom(a.channels.memModalRoleKind)
		for _, ch := range a.channels.list {
			for _, m := range ch.Members {
				custom(m.RoleKind)
			}
		}
	}
	return out
}

// channelsModals draws channel, topic, member, and delete confirmation modals.
func (a *App) channelsModals(c *ui.Context) {
	st := a.channels
	if st == nil {
		return
	}
	p := a.palette

	// 1. Create / Edit Channel Modal.
	if st.chModalOpen {
		open := true
		ui.Modal(c, &open, func() {
			title := t("新建项目频道", "New Project Channel")
			if st.chModalEditID != "" {
				title = t("编辑频道设置", "Edit Channel")
			}
			ui.Column(c).Width(460).Gap(10).Children(func() {
				ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("所属项目分组", "Project group")).FontSize(11.5).TextColor(p.Muted)
					ui.TextInput(c, &st.chModalProject).Placeholder(t("例如：CodeBay-GO", "e.g. CodeBay-GO")).FillWidth()
					if len(a.projectList) > 0 {
						ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
							seen := map[string]bool{}
							for _, pr := range a.projectList {
								if seen[pr.Name] {
									continue
								}
								seen[pr.Name] = true
								name := pr.Name
								chip := ui.ButtonBase(c.Key("ch-pick-proj:"+name)).Height(20).Padding(0, 7).Radius(5).
									Background(p.Chip).Label(name)
								if chip.Hovered() {
									chip.Background(p.ChipHover)
								}
								chip.Children(func() {
									ui.Text(c, name).FontSize(10).TextColor(p.Muted)
								})
								if chip.Clicked() {
									st.chModalProject = name
								}
							}
						})
					}
				})

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("频道名称", "Channel name")).FontSize(11.5).TextColor(p.Muted)
					ui.TextInput(c, &st.chModalName).AutoFocus().Placeholder(t("例如：客伴开发、主开发群", "e.g. main-dev")).FillWidth()
				})

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("频道说明（可选，会作为公共背景注入给成员）", "Description (optional, shared with all members)")).FontSize(11.5).TextColor(p.Muted)
					ui.TextInput(c, &st.chModalDesc).Placeholder(t("例如：远端 Claude 写代码，本机 Claude 负责编译验证和查测试库", "e.g. Remote Claude writes code, local Claude builds & queries DB")).FillWidth()
				})

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("最大自动接力轮次（1–20，防死循环）", "Max auto-relay hops (1–20)")).FontSize(11.5).TextColor(p.Muted)
					ui.TextInput(c, &st.chModalMaxHops).FillWidth()
				})

				ui.Column(c).FillWidth().Gap(5).Children(func() {
					ui.Text(c, t("频道协作约定（可选）", "Channel instructions (optional)")).FontSize(11.5).TextColor(p.Muted)
					ui.TextArea(c, &st.chModalCollab.Instructions).Height(64).FillWidth().FontSize(12).Placeholder(t("例如：先核实日志，汇报时区分事实与推测。", "Example: Check logs first and distinguish facts from hypotheses."))
					ui.Text(c, t("所有成员共用。负责人和接力方式可在频道设置中调整。", "Shared by all members. Set owners and relay behavior in channel settings.")).FontSize(10.5).TextColor(p.Muted).FillWidth()
				})
				if st.chModalErr != "" {
					ui.Text(c, st.chModalErr).FontSize(11).TextColor(p.Red)
				}

				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if ui.Button(c, t("取消", "Cancel")).Clicked() {
						st.chModalOpen = false
						open = false
					}
					saveLabel := t("创建频道", "Create")
					if st.chModalEditID != "" {
						saveLabel = t("保存", "Save")
					}
					if ui.PrimaryButton(c, saveLabel).Clicked() {
						if a.commitChannelModal() {
							st.chModalOpen = false
							open = false
						}
					}
				})
			})
		})
		if !open {
			st.chModalOpen = false
		}
	}

	// 2. Create / Edit Topic Modal.
	if st.topicModalOpen {
		open := true
		ui.Modal(c, &open, func() {
			title := t("新建话题", "New Topic")
			if st.topicModalEditID != "" {
				title = t("编辑话题", "Edit Topic")
			}
			ui.Column(c).Width(460).Gap(10).Children(func() {
				ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)
				ui.Text(c, t("每个话题拥有独立的消息时间线和 Agent 会话上下文，同时复用本频道的全部共享成员。", "Each topic has its own isolated message timeline and agent sessions while sharing this channel's member roster.")).
					FontSize(11).TextColor(p.Faint)

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("话题类型", "Topic type")).FontSize(11.5).TextColor(p.Muted)
					ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
						for _, k := range []channels.TopicKind{channels.TopicFeature, channels.TopicBug, channels.TopicInvestigate, channels.TopicGeneral} {
							label, tint := topicKindMeta(k, p)
							active := st.topicModalKind == k
							btn := ui.ButtonBase(c.Key("modal-top-kind:"+string(k))).Height(26).Padding(0, 10).Radius(6).Label(label)
							if active {
								btn.Background(hexaAlpha(tint, 0.16)).Border(1, tint)
							} else {
								btn.Background(p.Chip)
								if btn.Hovered() {
									btn.Background(p.ChipHover)
								}
							}
							btn.Children(func() {
								col := p.Ink
								if active {
									col = tint
								}
								ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(col)
							})
							if btn.Clicked() {
								st.topicModalKind = k
							}
						}
					})
				})

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("话题标题", "Title")).FontSize(11.5).TextColor(p.Muted)
					ui.TextInput(c, &st.topicModalTitle).AutoFocus().
						Placeholder(t("例如：导出订单支持分批、修复登录超时 504", "e.g. Add batch export, Fix login timeout 504")).FillWidth()
				})

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("背景说明（可选，会注入给本话题内所有成员）", "Context / Goal (optional, shared with members in this topic)")).FontSize(11.5).TextColor(p.Muted)
					ui.TextInput(c, &st.topicModalDesc).Placeholder(t("补充需求背景、复现路径或验收标准…", "Optional background, repro steps, or acceptance criteria…")).FillWidth()
				})

				if st.topicModalErr != "" {
					ui.Text(c, st.topicModalErr).FontSize(11).TextColor(p.Red)
				}

				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if ui.Button(c, t("取消", "Cancel")).Clicked() {
						st.topicModalOpen = false
						open = false
					}
					saveLabel := t("创建话题", "Create topic")
					if st.topicModalEditID != "" {
						saveLabel = t("保存", "Save")
					}
					if ui.PrimaryButton(c, saveLabel).Clicked() {
						if a.commitTopicModal() {
							st.topicModalOpen = false
							open = false
						}
					}
				})
			})
		})
		if !open {
			st.topicModalOpen = false
		}
	}

	// 3. Add / Edit Member Modal.
	if st.memModalOpen {
		open := true
		ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
			backdrop.Background(ui.RGBA(15, 23, 42, 0.38))
			panel.Padding(0).Radius(14).Background(p.Surface).Border(1, p.Edge).
				Shadow(0, 20, 50, 0, ui.RGBA(0, 0, 0, 0.28)).Clip()
			a.channelMemberModal(c, &open, panel)
		})
		if !open {
			st.memModalOpen = false
			st.memberOptions.stop()
			a.resetMemberAgentDiscovery(st)
			a.resetMemberSkillDiscovery(st)
		}
	}

	// 4. Delete channel confirmation modal.
	if st.confirmDeleteID != "" {
		open := true
		ui.Modal(c, &open, func() {
			ui.Column(c).Width(380).Gap(10).Children(func() {
				ui.Text(c, t("删除频道", "Delete Channel")).FontSize(15).Bold().TextColor(p.Ink)
				ui.Text(c, fmt.Sprintf(t("确认删除频道「#%s」？该频道下的全部话题、成员配置与聊天记录将被清除，但不会影响项目文件。", "Delete channel \"#%s\"? All topics, member roster, and message history will be removed; project files stay untouched."), st.confirmDeleteName)).FontSize(12).TextColor(p.Muted)
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if ui.Button(c, t("取消", "Cancel")).Clicked() {
						st.confirmDeleteID = ""
						open = false
					}
					if ui.PrimaryButton(c, t("删除", "Delete")).Clicked() {
						id := st.confirmDeleteID
						st.confirmDeleteID = ""
						open = false
						a.deleteChannel(id)
					}
				})
			})
		})
		if !open {
			st.confirmDeleteID = ""
		}
	}

	// 5. Delete topic confirmation modal.
	if st.confirmDeleteTopicID != "" {
		open := true
		ui.Modal(c, &open, func() {
			ui.Column(c).Width(380).Gap(10).Children(func() {
				ui.Text(c, t("删除话题", "Delete Topic")).FontSize(15).Bold().TextColor(p.Ink)
				ui.Text(c, fmt.Sprintf(t("确认删除话题「%s」？仅清除该话题的聊天记录与会话上下文，频道成员与其他话题不受影响。", "Delete topic \"%s\"? Only this topic's messages and sessions will be removed; channel members and other topics stay untouched."), st.confirmDeleteTopicTitle)).FontSize(12).TextColor(p.Muted)
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if ui.Button(c, t("取消", "Cancel")).Clicked() {
						st.confirmDeleteTopicID = ""
						open = false
					}
					if ui.PrimaryButton(c, t("删除", "Delete")).Clicked() {
						id := st.confirmDeleteTopicID
						st.confirmDeleteTopicID = ""
						open = false
						a.deleteTopic(id)
					}
				})
			})
		})
		if !open {
			st.confirmDeleteTopicID = ""
		}
	}
}

func (a *App) commitChannelModal() bool {
	st := a.channels
	if st == nil || st.store == nil {
		st.chModalErr = t("频道存储尚未就绪。", "Channel store is not ready.")
		return false
	}
	projectKey := strings.TrimSpace(st.chModalProject)
	name := strings.TrimSpace(st.chModalName)
	if projectKey == "" {
		st.chModalErr = t("请填写所属项目分组。", "Project group is required.")
		return false
	}
	if name == "" {
		st.chModalErr = t("请填写频道名称。", "Channel name is required.")
		return false
	}
	hops, err := strconv.Atoi(strings.TrimSpace(st.chModalMaxHops))
	if err != nil || hops <= 0 {
		hops = channels.DefaultMaxAutoHops
	}

	if st.chModalEditID == "" {
		created, err := st.store.CreateChannel(channels.Channel{
			ProjectKey:    projectKey,
			Name:          name,
			Description:   strings.TrimSpace(st.chModalDesc),
			MaxAutoHops:   hops,
			Collaboration: st.chModalCollab,
		})
		if err != nil {
			st.chModalErr = err.Error()
			return false
		}
		st.activeID = created.ID
		if len(created.Topics) > 0 {
			st.activeTopicID = created.Topics[0].ID
			st.activeTopicByChannel[created.ID] = created.Topics[0].ID
		}
		a.refreshChannelsCache(created.ID, st.activeTopicID)
		return true
	}

	if _, err := st.store.UpdateChannel(channels.Channel{
		ID:            st.chModalEditID,
		ProjectKey:    projectKey,
		Name:          name,
		Description:   strings.TrimSpace(st.chModalDesc),
		LeadMemberID:  st.chModalLeadID,
		MaxAutoHops:   hops,
		Collaboration: st.chModalCollab,
	}); err != nil {
		st.chModalErr = err.Error()
		return false
	}
	a.refreshChannelsCache(st.chModalEditID, st.activeTopicID)
	return true
}

func (a *App) commitTopicModal() bool {
	st := a.channels
	if st == nil || st.store == nil {
		st.topicModalErr = t("频道存储尚未就绪。", "Channel store is not ready.")
		return false
	}
	title := strings.TrimSpace(st.topicModalTitle)
	if title == "" {
		st.topicModalErr = t("请填写话题标题。", "Topic title is required.")
		return false
	}
	if st.topicModalEditID == "" {
		created, err := st.store.CreateTopic(channels.Topic{
			ChannelID:   st.topicModalChannelID,
			Title:       title,
			Kind:        st.topicModalKind,
			Status:      channels.TopicOpen,
			Description: strings.TrimSpace(st.topicModalDesc),
		})
		if err != nil {
			st.topicModalErr = err.Error()
			return false
		}
		st.collapsedChannels[created.ChannelID] = false
		a.selectTopic(created.ChannelID, created.ID)
		return true
	}

	existing, err := st.store.GetTopic(st.topicModalEditID)
	if err != nil {
		st.topicModalErr = err.Error()
		return false
	}
	existing.Title = title
	existing.Kind = st.topicModalKind
	existing.Description = strings.TrimSpace(st.topicModalDesc)
	if _, err := st.store.UpdateTopic(existing); err != nil {
		st.topicModalErr = err.Error()
		return false
	}
	a.refreshChannelsCache(existing.ChannelID, existing.ID)
	return true
}

func (a *App) memberModelPicker(c *ui.Context, st *channelsState, choices []acp.ConfigValue) {
	fallback := t("默认（跟随 Agent）", "Default (agent's choice)")
	label := fallback
	if st.memModalModel != "" {
		label = modelDisplayName(acp.HumanValue(st.memModalModel))
	}
	for _, v := range choices {
		if v.Value == st.memModalModel {
			label = memberModelLabel(v)
			if v.GroupName != "" {
				label = v.GroupName + " · " + label
			}
			break
		}
	}
	memberOptionButton(c, a.palette, label, func(m *ui.Menu) {
		if m.Item(fallback).Checked(st.memModalModel == "").Chosen() {
			st.memModalModel = ""
		}
		groups := map[string][]acp.ConfigValue{}
		var order []string
		for _, v := range choices {
			if _, seen := groups[v.GroupName]; !seen {
				order = append(order, v.GroupName)
			}
			groups[v.GroupName] = append(groups[v.GroupName], v)
		}
		for _, name := range order {
			items := groups[name]
			add := func(menu *ui.Menu) {
				for _, v := range items {
					value := v.Value
					if menu.Item(memberModelLabel(v)).Checked(value == st.memModalModel).Chosen() {
						st.memModalModel = value
					}
				}
			}
			if name == "" {
				add(m)
				continue
			}
			m.Separator()
			m.Submenu(name, add)
		}
	})
}

// memberModelLabel names one model choice: the agent's own label, else the value
// as a person reads it.
func memberModelLabel(v acp.ConfigValue) string {
	if name := strings.TrimSpace(v.Name); name != "" {
		return name
	}
	return modelDisplayName(acp.HumanValue(v.Value))
}

func (a *App) commitMemberModal() bool {
	st := a.channels
	if st == nil || st.store == nil {
		st.memModalErr = t("频道存储尚未就绪。", "Channel store is not ready.")
		return false
	}
	handle := channels.NormalizeHandle(st.memModalHandle)
	workDir := strings.TrimSpace(st.memModalWorkDir)
	if handle == "" && st.memModalEditID == "" {
		base := strings.TrimSpace(st.memModalDisplay)
		if base == "" && strings.TrimSpace(st.memModalRole) != "" {
			base = st.memModalAgent
		}
		if base != "" {
			handle = uniqueMemberHandleInChannel(a.memberModalTargetChannel(st), base)
		}
	}
	if handle == "" {
		st.memModalErr = t("请填写成员的 @标识。", "Member @handle is required.")
		st.memModalTab = 1
		return false
	}
	if workDir == "" {
		st.memModalErr = t("请填写项目目录。", "Member project directory is required.")
		st.memModalTab = 0
		return false
	}
	agentKind := strings.TrimSpace(st.memModalAgent)
	if agentKind == "" {
		agentKind = string(launch.Claude)
	}
	skills := splitSkillsInput(st.memModalSkills)

	mem := channels.Member{
		ID:             st.memModalEditID,
		ChannelID:      st.memModalChannelID,
		Handle:         handle,
		DisplayName:    strings.TrimSpace(st.memModalDisplay),
		AgentKind:      agentKind,
		Model:          strings.TrimSpace(st.memModalModel),
		PermissionMode: st.memModalMode,
		RoleKind:       st.memModalRoleKind,
		Kind:           st.memModalKind,
		Remote:         strings.TrimSpace(st.memModalRemote),
		WorkDir:        workDir,
		Role:           strings.TrimSpace(st.memModalRole),
		Persona:        st.memModalPersona,
		SkillMode:      st.memSkillMode,
		Skills:         skills,
		AutoApprove:    st.memModalAutoApprove,
		Enabled:        st.memModalEnabled,
	}

	if st.memModalEditID == "" {
		if _, err := st.store.AddMember(mem); err != nil {
			st.memModalErr = err.Error()
			return false
		}
		a.refreshChannelsCache(st.memModalChannelID, st.activeTopicID)
		return true
	}

	old, _ := st.store.GetMember(mem.ID)
	updated, endpointChanged, err := st.store.UpdateMember(mem)
	if err != nil {
		st.memModalErr = err.Error()
		return false
	}
	if endpointChanged {
		st.skills.drop(updated.ID)
	}
	if endpointChanged && st.hub != nil {
		st.hub.NotifyMemberEndpointChanged(updated.ChannelID, updated.ID)
	}
	if !endpointChanged {
		a.pushMemberSettings(old, updated)
	}
	if old.Enabled && !updated.Enabled {
		if st.hub != nil {
			st.hub.CancelMemberAllTopics(updated.ChannelID, updated.ID)
		}
		a.removeMemberFromAllDraftMentions(updated.ID)
	}
	a.refreshChannelsCache(updated.ChannelID, st.activeTopicID)
	return true
}

func (a *App) deleteChannel(channelID string) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	if ch, err := st.store.GetChannel(channelID); err == nil {
		for _, top := range ch.Topics {
			delete(st.messages, top.ID)
			delete(st.drafts, top.ID)
			delete(st.draftMentions, top.ID)
			delete(st.mentionEsc, top.ID)
			if st.hub != nil {
				st.hub.NotifyTopicDeleted(channelID, top.ID)
			}
		}
	}
	if err := st.store.DeleteChannel(channelID); err != nil {
		a.err = err.Error()
		return
	}
	delete(st.activeTopicByChannel, channelID)
	if st.activeID == channelID {
		st.activeID = ""
		st.activeTopicID = ""
	}
	a.refreshChannelsCache("", "")
}

func (a *App) deleteTopic(topicID string) {
	st := a.channels
	if st == nil || st.store == nil {
		return
	}
	chID, err := st.store.DeleteTopic(topicID)
	if err != nil {
		a.err = err.Error()
		return
	}
	if st.hub != nil {
		st.hub.NotifyTopicDeleted(chID, topicID)
	}
	delete(st.messages, topicID)
	delete(st.drafts, topicID)
	delete(st.draftMentions, topicID)
	delete(st.mentionEsc, topicID)
	if st.activeTopicID == topicID {
		st.activeTopicID = ""
		delete(st.activeTopicByChannel, chID)
	}
	a.refreshChannelsCache(chID, "")
}

func splitSkillsInput(raw string) []string {
	replacer := strings.NewReplacer("，", ",", "、", ",", "\n", ",", ";", ",", "；", ",")
	parts := strings.Split(replacer.Replace(raw), ",")
	return channels.CleanSkills(parts)
}
