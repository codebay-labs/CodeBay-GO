package app

import (
	"fmt"
	"slices"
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
	st.memModalOpen = true
	st.memModalChannelID = channelID
	st.memModalEditID = ""
	st.memModalHandle = ""
	st.memModalDisplay = ""
	st.memModalAgent = string(launch.Claude)
	st.memModalModel = ""
	st.memModalRoleKind = channels.RoleNone
	st.memModalRoleCustom = ""
	st.memModalKind = channels.MemberExec
	st.memModalRemote = ""
	st.memModalWorkDir = ""
	st.memModalRole = ""
	st.memModalPersona = ""
	st.memModalSkills = ""
	st.memModalAutoApprove = false
	st.memModalEnabled = true
	st.memModalErr = ""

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
	st.memModalOpen = true
	st.memModalChannelID = m.ChannelID
	st.memModalEditID = m.ID
	st.memModalHandle = m.Handle
	st.memModalDisplay = m.DisplayName
	st.memModalAgent = m.AgentKind
	st.memModalModel = m.Model
	st.memModalRoleKind = channels.NormalizeRoleKind(m.RoleKind)
	st.memModalRoleCustom = ""
	st.memModalKind = channels.NormalizeMemberKind(m.Kind)
	st.memModalRemote = m.Remote
	st.memModalWorkDir = m.WorkDir
	st.memModalRole = m.Role
	st.memModalPersona = m.Persona
	st.memModalSkills = strings.Join(m.Skills, ", ")
	st.memModalAutoApprove = m.AutoApprove
	st.memModalEnabled = m.Enabled
	st.memModalErr = ""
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
								chip := ui.ButtonBase(c.Key("ch-pick-proj:" + name)).Height(20).Padding(0, 7).Radius(5).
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
							btn := ui.ButtonBase(c.Key("modal-top-kind:" + string(k))).Height(26).Padding(0, 10).Radius(6).Label(label)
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
		ui.Modal(c, &open, func() {
			title := t("添加成员", "Add member")
			if st.memModalEditID != "" {
				title = t("编辑成员", "Edit member")
			}
			ui.Column(c).Width(520).Gap(9).Children(func() {
				ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)

				if len(a.projectList) > 0 {
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, t("从已有项目快速填入地址（本地 / 远端）", "Quick-fill endpoint from existing projects")).FontSize(10.5).TextColor(p.Muted)
						ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
							for _, pr := range a.projectList {
								proj := pr
								loc := t("本地", "local")
								if proj.Remote != "" {
									loc = proj.Remote
								}
								label := fmt.Sprintf("%s (%s)", proj.Name, loc)
								chip := ui.ButtonBase(c.Key("mem-pick-proj:" + proj.ID)).Height(21).Padding(0, 7).Radius(5).
									Background(p.Chip).Label(label).Tooltip(proj.Path)
								if chip.Hovered() {
									chip.Background(p.ChipHover)
								}
								chip.Children(func() {
									ui.Text(c, label).FontSize(10).TextColor(p.Ink)
								})
								if chip.Clicked() {
									st.memModalRemote = proj.Remote
									st.memModalWorkDir = proj.Path
									if strings.TrimSpace(st.memModalHandle) == "" {
										if proj.Remote != "" {
											st.memModalHandle = "远端-" + proj.Name
										} else {
											st.memModalHandle = "本机-" + proj.Name
										}
									}
								}
							}
						})
					})
				}

				ui.Row(c).FillWidth().Gap(8).Children(func() {
					ui.Column(c).Grow(1).Gap(3).Children(func() {
						ui.Text(c, t("@标识（Handle，群内唯一）", "@Handle (unique in channel)")).FontSize(11).TextColor(p.Muted)
						ui.TextInput(c, &st.memModalHandle).AutoFocus().Placeholder(t("如 远端Claude / 本机验证", "e.g. remote-claude / local-verify")).FillWidth()
					})
					ui.Column(c).Grow(1).Gap(3).Children(func() {
						ui.Text(c, t("显示名（优先显示，也可直接 @）", "Display name (shown everywhere & mentionable)")).FontSize(11).TextColor(p.Muted)
						ui.TextInput(c, &st.memModalDisplay).Placeholder(t("如 Dev / Mac", "e.g. Dev / Mac")).FillWidth()
					})
				})

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("工种（决定默认模型与该派什么活，可自定义）", "Trade (sets the default model and what work fits; custom allowed)")).
						FontSize(11).TextColor(p.Muted)
					ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
						for _, rk := range a.roleKindChoices() {
							role := rk
							label := role.Label()
							chip := ui.ButtonBase(c.Key("mem-role:"+string(role))).Height(23).Padding(0, 8).Radius(6).Label(label)
							if st.memModalRoleKind == role {
								chip.Background(hexaAlpha(p.Brand, 0.16)).Border(1, p.Brand)
							} else {
								chip.Background(p.Chip)
								if chip.Hovered() {
									chip.Background(p.ChipHover)
								}
							}
							chip.Children(func() {
								col := p.Ink
								if st.memModalRoleKind == role {
									col = p.Brand
								}
								ui.Text(c, label).FontSize(10.5).TextColor(col).MaxWidth(120).SingleLine().Ellipsis("…")
							})
							if chip.Clicked() {
								st.memModalRoleKind = role
								// Only a built-in trade suggests a kind; a custom one
								// says nothing about tools, so the owner's choice stands.
								if slices.Contains(channels.RoleKinds, role) {
									st.memModalKind = role.SuggestedKind()
								}
							}
						}
					})
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						add := func() {
							if r := channels.NormalizeRoleKind(channels.RoleKind(st.memModalRoleCustom)); r != channels.RoleNone {
								st.memModalRoleKind = r
								st.memModalRoleCustom = ""
							}
						}
						if ui.TextInput(c, &st.memModalRoleCustom).Grow(1).
							Label(t("自定义工种", "Custom trade")).
							Placeholder(t("自定义工种，如 编译验证 / 数据核对 / 埋点", "Custom trade, e.g. build-verify")).Submitted() {
							add()
						}
						if ui.Button(c, t("添加", "Add")).FontSize(10).Clicked() {
							add()
						}
					})
					if hint := st.memModalRoleKind.DefaultModelHint(); hint != "" {
						ui.Text(c, t("这类活通常用：", "Usually wants: ")+hint).FontSize(10).TextColor(p.Faint)
					}
				})

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("成员类型", "Member type")).FontSize(11).TextColor(p.Muted).Shrink(0)
					for _, mk := range []channels.MemberKind{channels.MemberExec, channels.MemberJudge} {
						kind := mk
						label := t("产能型（在机器上干活）", "Executes on a machine")
						if kind == channels.MemberJudge {
							label = t("判断型（只读与给意见）", "Judges only")
						}
						chip := ui.ButtonBase(c.Key("mem-kind:"+string(kind))).Height(23).Padding(0, 8).Radius(6).Label(label)
						if st.memModalKind == kind {
							chip.Background(hexaAlpha(p.Green, 0.16)).Border(1, p.Green)
						} else {
							chip.Background(p.Chip)
							if chip.Hovered() {
								chip.Background(p.ChipHover)
							}
						}
						chip.Children(func() {
							col := p.Ink
							if st.memModalKind == kind {
								col = p.Green
							}
							ui.Text(c, label).FontSize(10.5).TextColor(col)
						})
						if chip.Clicked() {
							st.memModalKind = kind
						}
					}
				})
				if st.memModalKind == channels.MemberJudge {
					ui.Text(c, t("判断型成员不执行命令、不改文件，也不会被派去做需要工具链的活。", "A judging member runs no commands, edits no files, and is never routed toolchain work.")).
						FontSize(10).TextColor(p.Faint).MaxLines(2)
				}

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, t("Agent 类型", "Agent")).FontSize(11).TextColor(p.Muted)
					ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
						for _, k := range launch.BuiltinKinds() {
							ag, err := launch.Builtin(k)
							if err != nil {
								continue
							}
							kind := string(ag.Kind)
							active := st.memModalAgent == kind
							chip := ui.ButtonBase(c.Key("mem-ag:" + kind)).Height(24).Padding(0, 8).Radius(6).Label(ag.Name)
							if active {
								chip.Background(hexaAlpha(p.Brand, 0.16)).Border(1, p.Brand)
							} else {
								chip.Background(p.Chip)
								if chip.Hovered() {
									chip.Background(p.ChipHover)
								}
							}
							chip.Children(func() {
								ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
									AgentMark(c, kind, 12, p.Ink)
									ui.Text(c, ag.Name).FontSize(10.5).TextColor(p.Ink)
								})
							})
							if chip.Clicked() {
								if st.memModalAgent != kind {
									st.memModalModel = "" // another agent's models are its own
								}
								st.memModalAgent = kind
							}
						}
					})
				})

				ui.Row(c).FillWidth().Gap(8).Children(func() {
					ui.Column(c).Width(180).Gap(3).Children(func() {
						ui.Text(c, t("远端 SSH 主机（留空=本地）", "SSH host (empty = local)")).FontSize(11).TextColor(p.Muted)
						ui.TextInput(c, &st.memModalRemote).Placeholder(t("留空表示本机，或填 vm121", "Empty for local, or SSH alias")).FillWidth()
					})
					ui.Column(c).Grow(1).Gap(3).Children(func() {
						ui.Text(c, t("唯一项目地址（绝对路径）", "Project directory (absolute path)")).FontSize(11).TextColor(p.Muted)
						ui.TextInput(c, &st.memModalWorkDir).Placeholder("/Users/... or /home/...").FillWidth()
					})
				})

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("模型（默认跟随 Agent 自己的设置）", "Model (default follows the agent's own setting)")).FontSize(11).TextColor(p.Muted)
					a.memberModelPicker(c, st)
				})

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("职责（Role，展示给全群成员）", "Role (visible to all channel members)")).FontSize(11).TextColor(p.Muted)
					ui.TextInput(c, &st.memModalRole).Placeholder(t("例如：负责编写与重构代码 / 负责本机编译验证与查测试库", "e.g. Implement code / Local build verification & DB queries")).FillWidth()
				})

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("技能标签（逗号分隔，帮助其他成员知道何时 @ 他）", "Skills (comma-separated)")).FontSize(11).TextColor(p.Muted)
					ui.TextInput(c, &st.memModalSkills).Placeholder(t("例如：make test, make build, redash-dev, shandian", "e.g. make test, make build, redash-dev")).FillWidth()
				})

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, t("人设与协作指令（Persona，随时修改即时生效）", "Persona & instructions (hot-reloaded on next turn)")).FontSize(11).TextColor(p.Muted)
					ui.TextInput(c, &st.memModalPersona).Placeholder(t("例如：改完代码后简明总结改动并 @Mac 执行测试", "e.g. Summarize edits and @Mac to run tests")).FillWidth()
				})

				ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						a.switchControl(c, &st.memModalEnabled)
						ui.Text(c, t("启用成员", "Enabled")).FontSize(11.5).TextColor(p.Ink)
					})
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						a.switchControl(c, &st.memModalAutoApprove)
						ui.Text(c, t("自动审批工具调用", "Auto-approve tool calls")).FontSize(11.5).TextColor(p.Ink)
					})
				})

				if st.memModalErr != "" {
					ui.Text(c, st.memModalErr).FontSize(11).TextColor(p.Red)
				}

				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if ui.Button(c, t("取消", "Cancel")).Clicked() {
						st.memModalOpen = false
						open = false
					}
					saveLabel := t("添加成员", "Add member")
					if st.memModalEditID != "" {
						saveLabel = t("保存更新", "Save changes")
					}
					if ui.PrimaryButton(c, saveLabel).Clicked() {
						if a.commitMemberModal() {
							st.memModalOpen = false
							open = false
						}
					}
				})
			})
		})
		if !open {
			st.memModalOpen = false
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
			ProjectKey:  projectKey,
			Name:        name,
			Description: strings.TrimSpace(st.chModalDesc),
			MaxAutoHops: hops,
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
		ID:           st.chModalEditID,
		ProjectKey:   projectKey,
		Name:         name,
		Description:  strings.TrimSpace(st.chModalDesc),
		LeadMemberID: st.chModalLeadID,
		MaxAutoHops:  hops,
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

// memberModelPicker is the member's own model dropdown. The models come from the
// agent, so a member whose agent has not advertised them yet says so rather than
// offering a guess; provider buckets become submenus, as the agent grouped them.
func (a *App) memberModelPicker(c *ui.Context, st *channelsState) {
	p := a.palette
	_, choices := a.channelMemberModels(strings.TrimSpace(st.memModalRemote), st.memModalAgent,
		strings.TrimSpace(st.memModalWorkDir), st.memModalEditID)
	if len(choices) == 0 {
		ui.Text(c, t("尚未拿到该 Agent 的模型列表：先与该成员对话一次，或打开一次该 Agent 的新会话页。", "This agent's model list is not known yet: talk to the member once, or open its new-session page first.")).
			FontSize(10.5).TextColor(p.Faint).MaxLines(2)
		return
	}
	fallback := t("默认（跟随 Agent）", "Default (agent's choice)")
	label := fallback
	for _, v := range choices {
		if v.Value == st.memModalModel {
			label = memberModelLabel(v)
			if v.GroupName != "" {
				label = v.GroupName + " · " + label
			}
			break
		}
	}
	ui.PopoverMenuButton(c, label, func(m *ui.Menu) {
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
	if handle == "" {
		st.memModalErr = t("请填写成员的 @标识（Handle）。", "Member @handle is required.")
		return false
	}
	if workDir == "" {
		st.memModalErr = t("请填写成员的唯一项目地址。", "Member project directory is required.")
		return false
	}
	agentKind := strings.TrimSpace(st.memModalAgent)
	if agentKind == "" {
		agentKind = string(launch.Claude)
	}
	skills := splitSkillsInput(st.memModalSkills)

	mem := channels.Member{
		ID:          st.memModalEditID,
		ChannelID:   st.memModalChannelID,
		Handle:      handle,
		DisplayName: strings.TrimSpace(st.memModalDisplay),
		AgentKind:   agentKind,
		Model:       strings.TrimSpace(st.memModalModel),
		RoleKind:    st.memModalRoleKind,
		Kind:        st.memModalKind,
		Remote:      strings.TrimSpace(st.memModalRemote),
		WorkDir:     workDir,
		Role:        strings.TrimSpace(st.memModalRole),
		Persona:     strings.TrimSpace(st.memModalPersona),
		Skills:      skills,
		AutoApprove: st.memModalAutoApprove,
		Enabled:     st.memModalEnabled,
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
	if endpointChanged && st.hub != nil {
		st.hub.NotifyMemberEndpointChanged(updated.ChannelID, updated.ID)
	}
	// A model change must reach the session already running, not only the next
	// one: the endpoint is unchanged, so nothing else restarts it.
	if !endpointChanged && updated.Model != old.Model && updated.Model != "" {
		if cfgID, _ := a.channelMemberModels(updated.Remote, updated.AgentKind, updated.WorkDir, updated.ID); cfgID != "" {
			a.channelSetMemberConfig(updated.ChannelID, st.activeTopicID, updated.ID, cfgID, updated.Model)
		}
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
