package app

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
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
	st.chModalAvatar = ""
	st.chModalAvatarReq++
	st.chModalAvatarOpen = false
	st.chModalProject = strings.TrimSpace(projectKey)
	if st.chModalProject == "" {
		st.chModalProject = a.defaultChannelProjectKey()
	}
	st.chModalCollab = channels.Collaboration{}
	st.chModalName = ""
	st.chModalDesc = ""
	st.chModalLeadID = ""
	st.chModalMaxHops = strconv.Itoa(channels.DefaultMaxAutoHops)
	st.chModalIsolation = channels.IsolationAuto
	st.chModalErr = ""
}

func (a *App) openEditChannelModal(ch channels.Channel) {
	a.openEditChannelModalTab(ch, 0)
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
	st.topicModalIsolation = channels.IsolationAuto
	st.topicModalOverrides = map[string]string{}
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
	st.topicModalIsolation = channels.NormalizeIsolationMode(top.IsolationMode)
	overrides := make(map[string]string, len(top.WorkDirOverrides))
	for k, v := range top.WorkDirOverrides {
		overrides[k] = v
	}
	st.topicModalOverrides = overrides
	st.topicModalErr = ""
}

func (a *App) openAddMemberModal(channelID string) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.memberOptions.stop()
	st.memberOptions = memberOptionsState{}
	st.memModalOpen = true
	st.avatarRequest++
	st.avatarLoading = false
	st.memModalChannelID = channelID
	st.memModalEditID = ""
	st.memModalProfileID = ""
	st.memModalHandle = ""
	st.memModalDisplay = ""
	st.memModalAvatar = ""
	st.memModalAgent = string(launch.Claude)
	st.memModalModel = ""
	st.memModalThought = ""
	st.memModalMode = ""
	st.memModalScroll = nil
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
	st.memModalCompactPercent = 0
	st.memModalBillionContext = false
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
	st.avatarRequest++
	st.avatarLoading = false
	st.memModalChannelID = m.ChannelID
	st.memModalEditID = m.ID
	st.memModalProfileID = m.ProfileID
	st.memModalHandle = m.Handle
	st.memModalDisplay = m.DisplayName
	st.memModalAvatar = m.Avatar
	st.memModalAgent = m.AgentKind
	st.memModalModel = m.Model
	st.memModalThought = m.ThoughtLevel
	st.memModalMode = m.PermissionMode
	st.memModalScroll = nil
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
	st.memModalCompactPercent = m.CompactPercent
	st.memModalBillionContext = m.BillionContext
	st.memModalEnabled = m.Enabled
	st.memModalProjectPopover = false
	st.memModalErr = ""
	st.memModalReuseNotice = ""
	st.memModalTab = 0
	a.resetMemberAgentDiscovery(st)
	a.resetMemberSkillDiscovery(st)
	a.notifyChannelsUI()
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
func (a *App) channelsModals() {
	st := a.channels
	if st == nil {
		return
	}
	a.channelEditDialog()
	a.channelProfilesDMModal()
	type modalKey struct {
		channel, topic, member                                                                         bool
		channelEditID                                                                                  string
		deleteChannel, deleteTopic, channelError, topicError, memberError, agent, model, thought, mode string
		skills, remote, workDir, handle, display, avatar, reuseNotice, profileID                       string
		topicKind                                                                                      channels.TopicKind
		tab                                                                                            int
		kind                                                                                           channels.MemberKind
		role                                                                                           channels.RoleKind
		avatarLoading, skillsOpen, advanced, loading, enabled, autoApprove, billionContext             bool
		compactPercent                                                                                 int
		skillsLoading                                                                                  bool
		skillsErr, skillsHost, agentsErr, agentsHost, agentNotice                                      string
		agentInstalls                                                                                  string
		skillMode                                                                                      channels.SkillMode
	}
	channelRegion(a, func() modalKey {
		var installs strings.Builder
		kinds := make([]string, 0, len(st.memModalAgentInstalls))
		for kind := range st.memModalAgentInstalls {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		for _, kind := range kinds {
			fmt.Fprintf(&installs, "%s=%s;", kind, st.memModalAgentInstalls[kind])
		}
		return modalKey{
			channel: st.chModalOpen, topic: st.topicModalOpen, member: st.memModalOpen,
			channelEditID: st.chModalEditID,
			deleteChannel: st.confirmDeleteID, deleteTopic: st.confirmDeleteTopicID,
			channelError: st.chModalErr, topicError: st.topicModalErr, memberError: st.memModalErr,
			agent: st.memModalAgent, model: st.memModalModel, thought: st.memModalThought, mode: st.memModalMode, skills: st.memModalSkills,
			remote: st.memModalRemote, workDir: st.memModalWorkDir, handle: st.memModalHandle, display: st.memModalDisplay, avatar: st.memModalAvatar, avatarLoading: st.avatarLoading,
			topicKind: st.topicModalKind, reuseNotice: st.memModalReuseNotice, profileID: st.memModalProfileID,
			tab: st.memModalTab, kind: st.memModalKind, role: st.memModalRoleKind,
			skillsOpen: st.memSkillsOpen, advanced: st.memAdvancedOpen, loading: st.memModalAgentsLoading,
			enabled: st.memModalEnabled, autoApprove: st.memModalAutoApprove, billionContext: st.memModalBillionContext, compactPercent: st.memModalCompactPercent,
			skillsLoading: st.memModalSkillsLoading, skillsErr: st.memModalSkillsErr, skillsHost: st.memModalSkillsHost,
			agentsErr: st.memModalAgentsErr, agentsHost: st.memModalAgentsHost, agentNotice: st.memModalAgentNotice,
			agentInstalls: installs.String(), skillMode: st.memSkillMode,
		}
	}, a.channelsModalContent)
	a.feishuTopicModal()
}
func (a *App) channelsModalContent() {
	st := a.channels
	if st == nil {
		return
	}
	p := a.palette

	// 1. Create / Edit Channel Modal.
	if st.chModalOpen {
		open := ui.NewSignal(true)
		if st.chModalEditID != "" {
			ui.DialogBase(open, func(backdrop, panel ui.Element) {
				backdrop.Style(s.Background(s.RGBA(15, 23, 42, 0.38)))
				panel.Style(s.Padding(0), s.Radius(14), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Edge), s.Shadow(s.BoxShadow{X: 0, Y: 20, Blur: 50, Spread: 0, Color: s.RGBA(0, 0, 0, 0.28)}), s.Overflow(s.Clip))
				a.channelSettingsModal(open, panel)
			})
			ui.Watch(open.Get, func(shown, _ bool) {
				if shown {
					return
				}
				st.chModalOpen = false
				st.chModalAvatarOpen = false
				st.chRouteAddOpen = false
			})
		} else {
			ui.Dialog(open, func(panel ui.Element) {
				ui.Column().Style(s.Width(460), s.Gap(10)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
						a.groupAvatarPicker(st, false)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(t("新建群聊", "New group chat")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
							ui.Text(t("点击左侧头像可选择预设、用群名生成或上传图片", "Click the avatar to pick a preset, generate from name, or upload")).Style(s.FontSize(10.5), s.TextColor(p.Muted))
						})
					})

					ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						ui.Text(t("所属项目分组", "Project group")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.chModalProject)).Placeholder(t("例如：CodeBay-GO", "e.g. CodeBay-GO")).Style(s.Width(s.Fill))
						if len(a.projectList) > 0 {
							ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4)).Children(func() {
								seen := map[string]bool{}
								for _, pr := range a.projectList {
									if seen[pr.Name] {
										continue
									}
									seen[pr.Name] = true
									name := pr.Name
									chip := ui.ButtonBase().Key("ch-pick-proj:"+name).Style(s.Height(20), s.Padding(0, 7), s.Radius(5), s.Background(p.Chip)).Label(name)
									chip.Style(s.Hover(s.Background(p.ChipHover)))
									chip.Children(func() {
										ui.Text(name).Style(s.FontSize(10), s.TextColor(p.Muted))
									})
									chip.OnClick(func() {
										st.chModalProject = name
									})
								}
							})
						}
					})

					ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						ui.Text(t("群聊名称", "Group name")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.chModalName)).Placeholder(t("例如：客伴开发、主开发群", "e.g. main-dev")).AutoFocus().Style(s.Width(s.Fill))
					})

					ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						ui.Text(t("最大自动接力轮次（1–20，防死循环）", "Max auto-relay hops (1–20)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.chModalMaxHops)).Style(s.Width(s.Fill))
					})

					ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
						ui.Text(t("群聊说明与协作约定（可选）", "Group description & instructions (optional)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
						ui.TextArea(bindUI(&st.chModalCollab.Instructions)).Placeholder(t("例如：远端负责写代码，本机编译验证；先核实日志，汇报区分事实与推测。", "e.g. Remote edits code, local builds; check logs first and separate facts from hypotheses.")).Style(s.Height(76), s.Width(s.Fill), s.FontSize(12))
						ui.Text(t("所有成员共用。负责人和接力方式可在群聊设置中调整。", "Shared by all members. Set owners and relay behavior in group settings.")).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.Width(s.Fill))
					})
					if st.chModalErr != "" {
						ui.Text(st.chModalErr).Style(s.FontSize(11), s.TextColor(p.Red))
					}

					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
						ui.Button(t("取消", "Cancel")).OnClick(func() {
							st.chModalOpen = false
							st.chModalAvatarOpen = false
							open.Set(false)
						})
						ui.PrimaryButton(t("创建群聊", "Create group")).OnClick(func() {
							if a.commitChannelModal() {
								st.chModalOpen = false
								st.chModalAvatarOpen = false
								open.Set(false)
							}
						})
					})
				})
			})
			ui.Watch(open.Get, func(shown, _ bool) {
				if shown {
					return
				}
				st.chModalOpen = false
			})
		}
	}

	// 2. Create / Edit Topic Modal.
	if st.topicModalOpen {
		open := ui.NewSignal(true)
		ui.Dialog(open, func(panel ui.Element) {
			title := t("新建话题", "New Topic")
			if st.topicModalEditID != "" {
				title = t("编辑话题", "Edit Topic")
			}
			ui.Column().Style(s.Width(460), s.Gap(10)).Children(func() {
				ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				ui.Text(t("每个话题拥有独立的消息时间线和 Agent 会话上下文，同时复用本群聊的全部共享成员。", "Each topic has its own isolated message timeline and agent sessions while sharing this group's member roster.")).
					Style(s.FontSize(11), s.TextColor(p.Faint))

				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(t("话题类型", "Topic type")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
						for _, k := range []channels.TopicKind{channels.TopicFeature, channels.TopicBug, channels.TopicInvestigate, channels.TopicGeneral} {
							label, tint := topicKindMeta(k, p)
							active := st.topicModalKind == k
							btn := ui.ButtonBase().Key("modal-top-kind:"+string(k)).Style(s.Height(26), s.Padding(0, 10), s.Radius(6)).Label(label)
							if active {
								btn.Style(s.Background(hexaAlpha(tint, 0.16)), s.BorderWidth(1), s.BorderColor(tint))
							} else {
								btn.Style(s.Background(p.Chip))
								btn.Style(s.Hover(s.Background(p.ChipHover)))
							}
							btn.Children(func() {
								col := p.Ink
								if active {
									col = tint
								}
								ui.Text(label).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(col))
							})
							btn.OnClick(func() {
								st.topicModalKind = k
							})
						}
					})
				})

				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(t("话题标题", "Title")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
					ui.TextInput(bindUI(&st.topicModalTitle)).
						Placeholder(t("例如：导出订单支持分批、修复登录超时 504", "e.g. Add batch export, Fix login timeout 504")).AutoFocus().
						Style(s.Width(s.Fill))
				})

				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(t("背景说明（可选，会注入给本话题内所有成员）", "Context / Goal (optional, shared with members in this topic)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
					ui.TextInput(bindUI(&st.topicModalDesc)).Placeholder(t("补充需求背景、复现路径或验收标准…", "Optional background, repro steps, or acceptance criteria…")).Style(s.Width(s.Fill))
				})

				if st.topicModalEditID != "" {
					if ch, err := st.store.GetChannel(st.topicModalChannelID); err == nil && len(ch.Members) > 0 {
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.Text(t("成员目录覆写（可选，留空使用成员默认目录）", "Member directory overrides (optional)")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
							if st.topicModalOverrides == nil {
								st.topicModalOverrides = map[string]string{}
							}
							for _, mem := range ch.Members {
								if !mem.Executes() {
									continue
								}
								sig := ui.NewSignal(st.topicModalOverrides[mem.ID])
								mID := mem.ID
								ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Text("@"+mem.Label()).Style(s.FontSize(11), s.TextColor(p.Ink), s.Width(96), s.SingleLine(true), s.Ellipsis("…"))
									inp := ui.TextInput(sig).Placeholder(mem.WorkDir).Style(s.Grow(1), s.MinWidth(0))
									inp.OnChange(func() {
										st.topicModalOverrides[mID] = strings.TrimSpace(sig.Peek())
									})
								})
							}
						})
					}
				}

				if st.topicModalErr != "" {
					ui.Text(st.topicModalErr).Style(s.FontSize(11), s.TextColor(p.Red))
				}

				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
					ui.Button(t("取消", "Cancel")).OnClick(func() {
						st.topicModalOpen = false
						open.Set(false)
					})
					saveLabel := t("创建话题", "Create topic")
					if st.topicModalEditID != "" {
						saveLabel = t("保存", "Save")
					}
					ui.PrimaryButton(saveLabel).OnClick(func() {
						if a.commitTopicModal() {
							st.topicModalOpen = false
							open.Set(false)
						}
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			st.topicModalOpen = false
		})
	}

	// 3. Add / Edit Member Modal.
	if st.memModalOpen {
		open := ui.NewSignal(true)
		ui.DialogBase(open, func(backdrop, panel ui.Element) {
			backdrop.Style(s.Background(s.RGBA(15, 23, 42, 0.38)))
			panel.Style(s.Padding(0), s.Radius(14), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Edge), s.Shadow(s.BoxShadow{X: 0, Y: 20, Blur: 50, Spread: 0, Color: s.RGBA(0, 0, 0, 0.28)}), s.Overflow(s.Clip))
			a.channelMemberModal(open, panel)
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			st.memModalOpen = false
			st.memberOptions.stop()
			a.resetMemberAgentDiscovery(st)
			a.resetMemberSkillDiscovery(st)
		})
	}

	// 4. Delete channel confirmation modal.
	if st.confirmDeleteID != "" {
		open := ui.NewSignal(true)
		ui.Dialog(open, func(panel ui.Element) {
			ui.Column().Style(s.Width(380), s.Gap(10)).Children(func() {
				ui.Text(t("删除群聊", "Delete group")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				ui.Textf(t("确认删除群聊「#%s」？该群聊下的全部话题、成员配置与聊天记录将被清除，但不会影响项目文件。", "Delete group \"#%s\"? All topics, member roster, and message history will be removed; project files stay untouched."), st.confirmDeleteName).Style(s.FontSize(12), s.TextColor(p.Muted))
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
					ui.Button(t("取消", "Cancel")).OnClick(func() {
						st.confirmDeleteID = ""
						open.Set(false)
					})
					ui.PrimaryButton(t("删除", "Delete")).OnClick(func() {
						id := st.confirmDeleteID
						st.confirmDeleteID = ""
						open.Set(false)
						a.deleteChannel(id)
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			st.confirmDeleteID = ""
		})
	}

	// 5. Delete topic confirmation modal.
	if st.confirmDeleteTopicID != "" {
		open := ui.NewSignal(true)
		ui.Dialog(open, func(panel ui.Element) {
			ui.Column().Style(s.Width(380), s.Gap(10)).Children(func() {
				ui.Text(t("删除话题", "Delete Topic")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				ui.Textf(t("确认删除话题「%s」？仅清除该话题的聊天记录与会话上下文，群聊成员与其他话题不受影响。", "Delete topic \"%s\"? Only this topic's messages and sessions will be removed; group members and other topics stay untouched."), st.confirmDeleteTopicTitle).Style(s.FontSize(12), s.TextColor(p.Muted))
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
					ui.Button(t("取消", "Cancel")).OnClick(func() {
						st.confirmDeleteTopicID = ""
						open.Set(false)
					})
					ui.PrimaryButton(t("删除", "Delete")).OnClick(func() {
						id := st.confirmDeleteTopicID
						st.confirmDeleteTopicID = ""
						open.Set(false)
						a.deleteTopic(id)
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			st.confirmDeleteTopicID = ""
		})
	}
}

func (a *App) commitChannelModal() bool {
	st := a.channels
	if st == nil || st.store == nil {
		st.chModalErr = t("群聊存储尚未就绪。", "Group store is not ready.")
		return false
	}
	projectKey := strings.TrimSpace(st.chModalProject)
	name := strings.TrimSpace(st.chModalName)
	if projectKey == "" {
		st.chModalErr = t("请填写所属项目分组。", "Project group is required.")
		return false
	}
	if name == "" {
		st.chModalErr = t("请填写群聊名称。", "Group name is required.")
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
			Avatar:        st.chModalAvatar,
			Description:   "",
			MaxAutoHops:   hops,
			IsolationMode: st.chModalIsolation,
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

	existing, err := st.store.GetChannel(st.chModalEditID)
	if err != nil {
		st.chModalErr = err.Error()
		return false
	}
	existing.ProjectKey = projectKey
	existing.Name = name
	existing.Avatar = st.chModalAvatar
	existing.Description = ""
	existing.Collaboration.Instructions = st.chModalCollab.Instructions
	if _, err := st.store.UpdateChannel(existing); err != nil {
		st.chModalErr = err.Error()
		return false
	}
	a.refreshChannelsCache(st.chModalEditID, st.activeTopicID)
	return true
}

func (a *App) commitTopicModal() bool {
	st := a.channels
	if st == nil || st.store == nil {
		st.topicModalErr = t("群聊存储尚未就绪。", "Group store is not ready.")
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
	existing.IsolationMode = channels.NormalizeIsolationMode(st.topicModalIsolation)
	if len(st.topicModalOverrides) > 0 {
		existing.WorkDirOverrides = make(map[string]string, len(st.topicModalOverrides))
		for k, v := range st.topicModalOverrides {
			if tv := strings.TrimSpace(v); tv != "" {
				existing.WorkDirOverrides[k] = tv
			}
		}
	} else {
		existing.WorkDirOverrides = nil
	}
	if _, err := st.store.UpdateTopic(existing); err != nil {
		st.topicModalErr = err.Error()
		return false
	}
	a.refreshChannelsCache(existing.ChannelID, existing.ID)
	return true
}

func (a *App) memberModelPicker(st *channelsState, choices memberChoices) {
	fallback := t("默认（跟随 Agent）", "Default (agent's choice)")
	label := fallback
	if st.memModalModel != "" {
		label = modelDisplayName(acp.HumanValue(st.memModalModel))
	}
	for _, v := range choices.models {
		if v.Value == st.memModalModel {
			label = memberModelLabel(v)
			if v.GroupName != "" {
				label = v.GroupName + " · " + label
			}
			break
		}
	}
	selectModel := func(next string) {
		st.memModalModel = next
		if next == "" || st.memModalThought == "" {
			return
		}
		if known := choices.modelThoughts[next]; len(known) > 0 {
			for _, opt := range known {
				if opt.Value == st.memModalThought {
					return
				}
			}
			st.memModalThought = ""
		}
	}
	memberOptionButton(a.palette, label, func(m *ui.Menu) {
		m.Item(fallback).Checked(st.memModalModel == "").OnClick(func() {
			selectModel("")
		})
		groups := map[string][]acp.ConfigValue{}
		var order []string
		for _, v := range choices.models {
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
					menu.Item(memberModelLabel(v)).Checked(value == st.memModalModel).OnClick(func() {
						selectModel(value)
					})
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

func (a *App) memberThoughtPicker(st *channelsState, choices []acp.ConfigValue) {
	fallback := t("跟随模型默认", "Default (model's choice)")
	label := fallback
	if st.memModalThought != "" {
		label = acp.HumanValue(st.memModalThought)
	}
	for _, v := range choices {
		if v.Value == st.memModalThought {
			label = memberThoughtLabel(v)
			break
		}
	}
	memberOptionButton(a.palette, label, func(m *ui.Menu) {
		m.Item(fallback).Checked(st.memModalThought == "").OnClick(func() {
			st.memModalThought = ""
		})
		if len(choices) == 0 {
			m.Separator()
			m.Item(t("当前未提供思考等级，可先刷新选项", "No thinking levels advertised; try refreshing")).Disabled(true)
			return
		}
		for _, v := range choices {
			value := v.Value
			itemLabel := memberThoughtLabel(v)
			m.Item(itemLabel).ID("member-thought:" + value).Checked(value == st.memModalThought).OnClick(func() {
				st.memModalThought = value
			})
		}
	})
}

func memberThoughtLabel(v acp.ConfigValue) string {
	if name := strings.TrimSpace(v.Name); name != "" {
		return name
	}
	return acp.HumanValue(v.Value)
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
		st.memModalErr = t("群聊存储尚未就绪。", "Group store is not ready.")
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
		Avatar:         st.memModalAvatar,
		AgentKind:      agentKind,
		Model:          strings.TrimSpace(st.memModalModel),
		ThoughtLevel:   strings.TrimSpace(st.memModalThought),
		PermissionMode: st.memModalMode,
		RoleKind:       st.memModalRoleKind,
		Kind:           st.memModalKind,
		Remote:         strings.TrimSpace(st.memModalRemote),
		WorkDir:        workDir,
		Role:           strings.TrimSpace(st.memModalRole),
		Persona:        st.memModalPersona,
		SkillMode:      st.memSkillMode,
		Skills:         skills,
		ProfileID:      st.memModalProfileID,
		AutoApprove:    st.memModalAutoApprove,
		CompactPercent: st.memModalCompactPercent,
		BillionContext: st.memModalBillionContext,
		Enabled:        st.memModalEnabled,
	}
	if mem.ProfileID != "" {
		if prof, perr := st.store.GetMemberProfile(mem.ProfileID); perr == nil {
			mem.ProfileOverrides = channels.ComputeProfileOverrides(mem, prof)
		}
	}

	if st.memModalEditID == "" {
		if mem.BillionContext && !a.biliHostReady(mem.Remote) {
			st.memModalErr = t("请先在对应机器设置中安装 billion-context", "Install billion-context on this machine first")
			return false
		}
		if _, err := st.store.AddMember(mem); err != nil {
			st.memModalErr = err.Error()
			return false
		}
		a.refreshChannelsCache(st.memModalChannelID, st.activeTopicID)
		return true
	}

	old, _ := st.store.GetMember(mem.ID)
	if mem.BillionContext && !a.biliHostReady(mem.Remote) && (!old.BillionContext || strings.TrimSpace(old.Remote) != strings.TrimSpace(mem.Remote)) {
		st.memModalErr = t("请先在对应机器设置中安装 billion-context", "Install billion-context on this machine first")
		return false
	}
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
		a.channelMemberDisabled(updated.ChannelID, updated.ID)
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
			st.clearHistory(top.ID)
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
	st.clearHistory(topicID)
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
