package app

import (
	"fmt"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

type botDirUIState struct {
	rev            uint64
	selectedKey    string
	skillsExpanded bool
	err            string

	// Add-to-group modal state.
	addGroupOpen   bool
	addGroupBotKey string

	// Delete confirmation modal state.
	confirmDeleteID   string
	confirmDeleteName string
}

type botDirGroupLink struct {
	channelID string
	name      string
	color     s.Color
	memberID  string
	override  string
}

func botDirKindLabel(k channels.MemberKind) string {
	switch channels.NormalizeMemberKind(k) {
	case channels.MemberDesign:
		return t("设计型", "Design")
	case channels.MemberJudge:
		return t("判断型", "Judge")
	default:
		return t("产能型", "Executor")
	}
}

func botDirSkillModeLabel(mode channels.SkillMode, skills []string) string {
	switch mode {
	case channels.SkillOff:
		return t("不推荐技能", "Skills off")
	case channels.SkillManual:
		return fmt.Sprintf(t("指定技能 (%d)", "Manual (%d)"), len(skills))
	default:
		if len(skills) > 0 {
			return fmt.Sprintf(t("指定技能 (%d)", "Manual (%d)"), len(skills))
		}
		return t("自动发现", "Auto-discover")
	}
}

func botDirOverrideSummary(ov map[string]bool) string {
	if len(ov) == 0 {
		return ""
	}
	labelOf := func(k string) string {
		switch k {
		case "work_dir":
			return t("目录", "dir")
		case "model":
			return t("模型", "model")
		case "thought_level":
			return t("推理", "effort")
		case "agent_kind":
			return t("引擎", "engine")
		case "remote":
			return t("主机", "host")
		case "display_name":
			return t("名称", "name")
		case "role":
			return t("职责", "role")
		case "persona":
			return t("指令", "persona")
		case "auto_approve":
			return t("审批", "approval")
		case "compact_percent":
			return t("压缩", "compact")
		case "billion_context":
			return t("内置上下文引擎", "Built-in context engine")
		case "skills", "skill_mode":
			return t("技能", "skills")
		default:
			return k
		}
	}
	keys := make([]string, 0, len(ov))
	for k, v := range ov {
		if v {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	parts := make([]string, 0, min(len(keys), 2))
	for _, k := range keys[:min(len(keys), 2)] {
		parts = append(parts, labelOf(k))
	}
	if len(keys) > 2 {
		return fmt.Sprintf(t("已覆写 %s 等 %d 项", "Overridden: %s +%d"), strings.Join(parts, "、"), len(keys)-2)
	}
	return fmt.Sprintf(t("已覆写%s", "Overridden: %s"), strings.Join(parts, "、"))
}

func (a *App) botDirEnvLabel(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return t("本机", "Local")
	}
	return remote
}

func (a *App) botDirEngineLabel(agentKind string) string {
	if name := channelMemberEngine(channels.Member{AgentKind: agentKind}); name != "" {
		return name
	}
	if strings.TrimSpace(agentKind) == "" {
		return t("未指定", "Unset")
	}
	return agentKind
}

func (a *App) botDirGroupsFor(e botDirectoryEntry) []botDirGroupLink {
	st := a.channels
	if st == nil {
		return nil
	}
	var out []botDirGroupLink
	for _, ch := range st.list {
		if ch.IsDM() {
			continue
		}
		for _, m := range ch.Members {
			if m.ProfileID == "" || m.ProfileID != e.profile.ID {
				continue
			}
			out = append(out, botDirGroupLink{
				channelID: ch.ID,
				name:      ch.Name,
				color:     feishuGroupColor(ch.ID),
				memberID:  m.ID,
				override:  botDirOverrideSummary(m.ProfileOverrides),
			})
		}
	}
	return out
}

func (a *App) botDirEntryByKey(key string) (botDirectoryEntry, bool) {
	for _, e := range a.collectBotDirectoryEntries() {
		if e.key == key {
			return e, true
		}
	}
	return botDirectoryEntry{}, false
}

func (a *App) defaultBotWorkDir(remote string) string {
	remote = strings.TrimSpace(remote)
	for _, pr := range a.activeProjects() {
		if strings.TrimSpace(pr.Remote) == remote && strings.TrimSpace(pr.Path) != "" {
			return pr.Path
		}
	}
	if a.channels != nil {
		for _, ch := range a.channels.list {
			for _, m := range ch.Members {
				if strings.TrimSpace(m.Remote) == remote && strings.TrimSpace(m.WorkDir) != "" {
					return m.WorkDir
				}
			}
		}
	}
	return ""
}

func (a *App) botDirDuplicate(e botDirectoryEntry) {
	st := a.channels
	if st == nil || !a.channelStoreReady() {
		return
	}
	if _, err := a.duplicateProfileByID(e.profile.ID); err != nil {
		st.botDir.err = err.Error()
		st.botDir.rev++
	}
}

func (a *App) botDirDeleteProfile(profileID string) {
	st := a.channels
	if st == nil || !a.channelStoreReady() || profileID == "" {
		return
	}
	if err := a.channelDeleteProfile(profileID); err != nil {
		st.botDir.err = err.Error()
		st.botDir.rev++
		return
	}
	if st.botDir.selectedKey == "prof:"+profileID {
		st.botDir.selectedKey = ""
	}
	st.botDir.err = ""
	st.botDir.rev++
	st.revision++
	a.refreshChannelsCache(st.activeID, st.activeTopicID)
	a.notifyChannelsUI()
}

func (a *App) botDirAddToGroup(e botDirectoryEntry, ch channels.Channel) {
	st := a.channels
	if st == nil || !a.channelStoreReady() {
		return
	}
	if _, err := a.copyProfileToChannel(e.profile.ID, ch.ID); err != nil {
		st.botDir.err = err.Error()
		st.botDir.addGroupOpen = false
		st.botDir.rev++
		return
	}
	st.botDir.err = ""
	st.botDir.rev++
}

func (a *App) botDirRemoveFromGroup(memberID string) {
	st := a.channels
	if !a.channelStoreReady() || memberID == "" {
		return
	}
	m, err := a.channelGW().GetMember(memberID)
	if err != nil {
		st.botDir.err = err.Error()
		st.botDir.rev++
		return
	}
	a.err = ""
	a.deleteChannelMember(m.ChannelID, memberID)
	if a.err != "" {
		st.botDir.err = a.err
		st.botDir.rev++
		return
	}
	st.botDir.err = ""
	st.botDir.rev++
	st.revision++
	a.notifyChannelsUI()
}

// botDirTabTitle renders the minimal top bar when the Bot Directory is open.
func (a *App) botDirTabTitle() {
	p := a.palette
	count := a.channelBotDirectoryCount()
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(t("机器人档案", "Bot directory")).Style(s.FontSize(workspaceTitleFont), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true))
		ui.Textf("%d", count).Style(s.FontSize(12), s.TextColor(p.Faint), s.SingleLine(true))
		ui.Spacer()
		panelPrimaryButton(t("+ 新建", "+ New")).Style(s.Height(toolButtonSize), s.FontSize(11.5), s.NoShrink(true)).OnClick(func() {
			a.openCreateProfileModal()
		})
	})
}

// botDirectoryView renders the minimal macOS Contacts-style Master-Detail
// Bot Directory in the right workspace pane.
func (a *App) botDirectoryView() {
	a.ensureChannelsLoaded()
	st := a.channels
	p := a.palette

	ui.Row().Key("bot-dir-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
		// Left Master column: fixed search input (outside watchUI to preserve focus)
		// above a flat, borderless contact list.
		ui.Column().Style(s.Width(248), s.Height(s.Fill), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Padding(10, 10)).Children(func() {
				panelSearchRow(p, func() {
					ui.TextInputBase(bindUI(&st.profilesModalQuery)).Placeholder(t("搜索…", "Search…")).Label(t("筛选机器人", "Filter bots")).Key("ch-bot-dir-search").Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.Ink), s.PlaceholderColor(p.Faint))
				}).Style(s.Width(s.Fill))
			})

			type listKey struct {
				rev      uint64
				listRev  uint64
				query    string
				selected string
				dark     bool
			}
			watchUI(func() listKey {
				return listKey{
					rev:      st.botDir.rev,
					listRev:  st.revision,
					query:    strings.TrimSpace(st.profilesModalQuery),
					selected: st.botDir.selectedKey,
					dark:     p.Dark,
				}
			}, func(k listKey) {
				entries := a.botDirFilteredEntries(k.query)
				selectedKey := a.resolveBotDirSelection(entries, k.selected)
				ui.ScrollView().TrackScroll(a.scrollState("bot-dir-list")).Key("bot-dir-list-scroll").Style(s.Grow(1), s.MinHeight(0), s.Padding(0, 8), s.Gap(2)).Children(func() {
					if len(entries) == 0 {
						ui.Column().Style(s.Width(s.Fill), s.Padding(32, 12), s.Align(s.Center)).Children(func() {
							ui.Text(t("没有匹配的机器人", "No bots found")).Style(s.FontSize(12), s.TextColor(p.Faint))
						})
						return
					}
					for _, e := range entries {
						a.botDirListRow(e, e.key == selectedKey)
					}
				})
			})
		})

		ui.Box().Style(s.Width(1), s.Height(s.Fill), s.NoShrink(true), s.Background(p.Hairline))

		// Right Detail column: generous whitespace, centered max-width 600px.
		type detailKey struct {
			rev      uint64
			listRev  uint64
			selected string
			query    string
			skills   bool
			err      string
			dmErr    string
			dark     bool
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			watchUI(func() detailKey {
				return detailKey{
					rev:      st.botDir.rev,
					listRev:  st.revision,
					selected: st.botDir.selectedKey,
					query:    strings.TrimSpace(st.profilesModalQuery),
					skills:   st.botDir.skillsExpanded,
					err:      st.botDir.err,
					dmErr:    st.dmCreateErr,
					dark:     p.Dark,
				}
			}, func(k detailKey) {
				entries := a.botDirFilteredEntries(k.query)
				selectedKey := a.resolveBotDirSelection(entries, k.selected)
				var active *botDirectoryEntry
				for i := range entries {
					if entries[i].key == selectedKey {
						active = &entries[i]
						break
					}
				}
				a.botDirDetailPane(active, k.err, k.dmErr)
			})
		})
	})
}

func (a *App) botDirFilteredEntries(query string) []botDirectoryEntry {
	entries := a.collectBotDirectoryEntries()
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return entries
	}
	var out []botDirectoryEntry
	for _, e := range entries {
		env := strings.ToLower(a.botDirEnvLabel(e.remote))
		if strings.Contains(strings.ToLower(e.name), q) ||
			strings.Contains(strings.ToLower(e.agentKind), q) ||
			strings.Contains(strings.ToLower(e.remote), q) ||
			strings.Contains(env, q) ||
			strings.Contains(strings.ToLower(e.role), q) ||
			strings.Contains(strings.ToLower(botDirKindLabel(e.kind)), q) {
			out = append(out, e)
		}
	}
	return out
}

func (a *App) resolveBotDirSelection(entries []botDirectoryEntry, current string) string {
	if len(entries) == 0 {
		return ""
	}
	for _, e := range entries {
		if e.key == current {
			return current
		}
	}
	return entries[0].key
}

func (a *App) botDirListRow(e botDirectoryEntry, selected bool) {
	st := a.channels
	p := a.palette
	row := ui.ButtonBase().Key("ch-bot-dir:"+e.key).Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(itemRadius), s.Gap(10), s.Align(s.Center), panelRowState(p, selected)).Label(e.name)
	row.Children(func() {
		a.botDirectoryAvatar(e, 32)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(e.name).Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				ui.Text(a.botDirEnvLabel(e.remote)).Style(s.FontSize(11), s.TextColor(p.Faint), s.NoShrink(true))
			})
			ui.Text(a.botDirEngineLabel(e.agentKind)).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
		})
	})
	row.OnClick(func() {
		st.botDir.selectedKey = e.key
		st.botDir.skillsExpanded = false
		st.botDir.err = ""
		st.botDir.rev++
	})
}

func (a *App) botDirDetailPane(active *botDirectoryEntry, errMsg, dmErr string) {
	st := a.channels
	p := a.palette
	if active == nil {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(10)).Children(func() {
			ui.Text(t("还没有机器人档案", "No bot profiles yet")).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(p.Muted))
			panelPrimaryButton(t("+ 新建", "+ New")).Style(s.Height(28), s.FontSize(12)).OnClick(func() {
				a.openCreateProfileModal()
			})
		})
		return
	}
	e := *active
	sub := strings.Join([]string{
		t("全局档案", "Profile"),
		a.botDirEnvLabel(e.remote),
		a.botDirEngineLabel(e.agentKind),
		botDirKindLabel(e.kind),
	}, " · ")
	workDir := strings.TrimSpace(e.workDir)
	if workDir == "" {
		workDir = "—"
	} else if strings.TrimSpace(e.remote) == "" {
		workDir = shorten(workDir)
	}
	modelText := formatModelDisplay(e.model)
	if modelText == "" {
		modelText = t("默认", "Default")
	}
	if th := formatThoughtDisplay(e.thoughtLevel); th != "" {
		modelText += " · " + th
	}
	ctxText := t("关闭自动压缩", "Compaction off")
	if e.billionContext {
		ctxText = t("内置上下文引擎", "Built-in context engine")
	} else if e.compactPercent > 0 {
		ctxText = fmt.Sprintf(t("自动压缩 %d%%", "Auto-compact %d%%"), e.compactPercent)
	}
	approveText := t("手动确认", "Ask before tools")
	if e.autoApprove {
		approveText = t("自动审批", "Auto-approve")
	}
	permText := approveText + " · " + botDirSkillModeLabel(e.skillMode, e.skills)
	groups := a.botDirGroupsFor(e)

	ui.ScrollView().TrackScroll(a.scrollState("bot-dir-detail:"+e.key)).Key("bot-dir-detail-scroll:"+e.key).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(600), s.Padding(32, 28), s.Gap(24)).Children(func() {
				if errText := strings.TrimSpace(errMsg); errText != "" {
					ui.Text(errText).Style(s.FontSize(11.5), s.TextColor(p.Red))
				}
				if errText := strings.TrimSpace(dmErr); errText != "" {
					ui.Text(errText).Style(s.FontSize(11.5), s.TextColor(p.Red))
				}

				// Identity header & primary actions.
				ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Row().Style(s.Grow(1), s.MinWidth(200), s.Gap(14), s.Align(s.Center)).Children(func() {
						a.botDirectoryAvatar(e, 48)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
							ui.Text(e.name).Style(panelTitle(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
							ui.Text(sub).Style(s.FontSize(12), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
						})
					})
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						dmLabel := t("发私聊", "Message")
						if e.hasDM {
							dmLabel = t("打开私聊", "Open DM")
						}
						panelPrimaryButton(dmLabel).Style(s.Height(30), s.FontSize(12)).OnClick(func() {
							a.openOrCreateDMWithProfile(e.profile)
						})
						ui.Button(t("编辑", "Edit")).Style(s.Height(30), s.FontSize(12)).OnClick(func() {
							a.openEditProfileModal(e)
						})
						moreBtn := ui.ButtonBase().Key("bot-dir-more:"+e.key).Style(s.Width(30), s.Height(30), s.Radius(7), s.Background(p.Chip), s.Align(s.Center), s.Justify(s.Center)).Label(t("更多操作", "More actions"))
						moreBtn.Style(s.Hover(s.Background(p.ChipHover)))
						moreBtn.Children(func() {
							if svg := Chrome("ellipsis"); svg != nil {
								ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Muted))
							} else {
								ui.Text("⋯").Style(s.FontSize(14), s.TextColor(p.Muted))
							}
						})
						moreBtn.PopoverMenuButton(func(m *ui.Menu) {
							m.Item(t("加入群聊…", "Add to group…")).OnClick(func() {
								st.botDir.addGroupOpen = true
								st.botDir.addGroupBotKey = e.key
								st.botDir.rev++
							})
							m.Item(t("复制档案", "Duplicate profile")).OnClick(func() {
								a.botDirDuplicate(e)
							})
							m.Separator()
							m.Item(t("删除", "Delete")).Danger().OnClick(func() {
								st.botDir.confirmDeleteID = e.profile.ID
								st.botDir.confirmDeleteName = e.name
								st.botDir.rev++
							})
						}, ui.PopoverMenuButtonOptions{
							Placement: ui.Placement{Side: ui.SideBottom, Align: s.End},
						})
					})
				})

				// macOS Inset Grouped configuration card (4 clean rows).
				ui.Column().Style(s.Width(s.Fill), panelCardStyle(p), s.Overflow(s.Clip)).Children(func() {
					a.botDirInfoRow(t("工作目录", "Working dir"), workDir, true, false)
					a.botDirInfoRow(t("模型与推理", "Model & effort"), modelText, true, true)
					a.botDirInfoRow(t("上下文", "Context"), ctxText, false, true)
					a.botDirInfoRow(t("权限与技能", "Permissions"), permText, false, true)
				})

				// Role & Instructions (no nested cards).
				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Text(t("职责与指令", "Role & instructions")).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.Muted))
					roleText := strings.TrimSpace(e.role)
					if roleText == "" {
						roleText = t("暂未填写职责说明。", "No role description yet.")
					}
					ui.Text(roleText).Style(s.FontSize(13.5), s.LineHeight(1.55), s.TextColor(p.Ink)).Selectable()
					if persona := strings.TrimSpace(e.persona); persona != "" {
						ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
							ui.Box().Style(s.Width(2), s.Background(p.Edge), s.Radius(1), s.NoShrink(true))
							ui.Text(persona).Style(s.FontSize(12), s.LineHeight(1.55), s.TextColor(p.Muted), s.Grow(1)).Selectable()
						})
					}
					if len(e.skills) > 0 {
						lbl := fmt.Sprintf(t("查看已关联技能 (%d)", "Show linked skills (%d)"), len(e.skills))
						if st.botDir.skillsExpanded {
							lbl = t("收起技能", "Hide skills")
						}
						skBtn := ui.ButtonBase().Key("bot-dir-skills-toggle").Style(s.Padding(2, 0), s.Align(s.Center)).Label(lbl)
						skBtn.Children(func() {
							ui.Text(lbl).Style(s.FontSize(11.5), s.TextColor(p.Faint))
						})
						skBtn.OnClick(func() {
							st.botDir.skillsExpanded = !st.botDir.skillsExpanded
							st.botDir.rev++
						})
						if st.botDir.skillsExpanded {
							ui.Text(strings.Join(e.skills, "  ·  ")).Style(s.Font(homeMonoFont), s.FontSize(11.5), s.LineHeight(1.5), s.TextColor(p.Muted)).Selectable()
						}
					}
				})

				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))

				// Linked groups & DM (flat quiet rows).
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
						ui.Text(t("所在群聊", "Groups & chats")).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.Muted))
						ui.Spacer()
						addBtn := ui.ButtonBase().Key("bot-dir-add-group").Style(s.Padding(2, 4)).Label(t("+ 加入群聊", "+ Add to group"))
						addBtn.Children(func() {
							ui.Text(t("+ 加入群聊", "+ Add to group")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Brand))
						})
						addBtn.OnClick(func() {
							st.botDir.addGroupOpen = true
							st.botDir.addGroupBotKey = e.key
							st.botDir.rev++
						})
					})

					if e.hasDM {
						a.botDirSessionRow("dm:"+e.key, p.Green, t("私聊 · ", "DM · ")+e.name, "", t("打开 →", "Open →"), func() {
							a.openOrCreateDMWithProfile(e.profile)
						}, nil)
					}
					if len(groups) == 0 {
						ui.Text(t("尚未加入任何群聊", "Not in any group chats yet")).Style(s.FontSize(12), s.TextColor(p.Faint), s.Padding(6, 0))
					} else {
						for _, g := range groups {
							gl := g
							a.botDirSessionRow("grp:"+gl.memberID, gl.color, gl.name, gl.override, t("进入 →", "Open →"), func() {
								a.selectChannel(gl.channelID)
							}, func() {
								a.botDirRemoveFromGroup(gl.memberID)
							})
						}
					}
				})
			})
		})
	})
}

func (a *App) botDirInfoRow(label, value string, mono, divider bool) {
	p := a.palette
	if divider {
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(16), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.TextColor(p.Muted), s.NoShrink(true))
		ui.Spacer()
		txt := ui.Text(value).Style(s.FontSize(12), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(value)
		if mono {
			txt.Style(s.Font(homeMonoFont))
		}
	})
}

func (a *App) botDirSessionRow(key string, dot s.Color, name, note, openLabel string, onOpen, onRemove func()) {
	p := a.palette
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.Height(36), s.Padding(0, 8), s.Radius(8), s.Gap(10), s.Align(s.Center))
	row.Style(s.Hover(s.Background(p.Hover)))
	row.OnClick(func() {
		if onOpen != nil {
			onOpen()
		}
	})
	hovered := hoverSignal(row)
	row.Children(func() {
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dot), s.NoShrink(true))
		ui.Text(name).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
		if note != "" {
			ui.Text(note).Style(s.FontSize(11), s.TextColor(p.Faint), s.SingleLine(true), s.Ellipsis("…"))
		}
		ui.Spacer()
		ui.DynamicOn(hovered.Get, func(isHovered bool) {
			if !isHovered {
				return
			}
			ui.Row().Style(s.Gap(10), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				openBtn := ui.ButtonBase().Key(key + ":open").Style(s.Padding(2, 4)).Label(openLabel)
				openBtn.Children(func() {
					ui.Text(openLabel).Style(s.FontSize(11.5), s.TextColor(p.Brand))
				})
				openBtn.OnClick(onOpen)
				if onRemove != nil {
					rmBtn := ui.ButtonBase().Key(key+":rm").Style(s.Width(20), s.Height(20), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).Label(t("移出群聊", "Remove from group")).Tooltip(t("移出群聊", "Remove from group"))
					rmBtn.Children(func() {
						if svg := Chrome("x"); svg != nil {
							ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
						}
					})
					rmBtn.OnClick(onRemove)
				}
			})
		})
	})
}

// botDirModals renders the lightweight Add-to-group picker and Delete
// confirmation dialog. Bot creation/editing reuses the unified channelMemberModal.
func (a *App) botDirModals() {
	st := a.channels
	if st == nil {
		return
	}
	type modalKey struct {
		addOpen   bool
		addBotKey string
		confirmID string
	}
	watchUI(func() modalKey {
		return modalKey{
			addOpen:   st.botDir.addGroupOpen,
			addBotKey: st.botDir.addGroupBotKey,
			confirmID: st.botDir.confirmDeleteID,
		}
	}, func(modalKey) { a.botDirModalsContent() })
}

func (a *App) botDirModalsContent() {
	st := a.channels
	if st == nil {
		return
	}
	p := a.palette

	// 1. Add-to-group picker dialog.
	if st.botDir.addGroupOpen {
		entry, ok := a.botDirEntryByKey(st.botDir.addGroupBotKey)
		if !ok {
			st.botDir.addGroupOpen = false
		} else {
			open := ui.NewSignal(true)
			panelDialog(open, func(panel ui.Element) {
				panelForm(360).Children(func() {
					a.desktopDialogHeader(fmt.Sprintf(t("将「%s」加入群聊", "Add \"%s\" to a group"), entry.name), t("关闭", "Close"), func() { open.Set(false) })
					watchUI(func() uint64 { return st.botDir.rev + st.revision }, func(uint64) {
						joined := map[string]bool{}
						for _, g := range a.botDirGroupsFor(entry) {
							joined[g.channelID] = true
						}
						count := 0
						ui.ScrollView().TrackScroll(a.scrollState("bot-dir-add-group:"+entry.key)).Style(s.Width(s.Fill), s.MaxHeight(280), s.Gap(2)).Children(func() {
							for _, ch := range st.list {
								if ch.IsDM() {
									continue
								}
								count++
								chItem := ch
								isIn := joined[chItem.ID]
								ui.Row().Key("bot-add-grp:"+chItem.ID).Style(s.Width(s.Fill), s.Height(38), s.Padding(0, 8), s.Radius(8), s.Gap(10), s.Align(s.Center)).Children(func() {
									ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(feishuGroupColor(chItem.ID)), s.NoShrink(true))
									ui.Text(chItem.Name).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
									if isIn {
										ui.Text(t("已加入", "Joined")).Style(s.FontSize(11.5), s.TextColor(p.Faint))
									} else {
										addBtn := ui.ButtonBase().Key("bot-add-grp-btn:"+chItem.ID).Style(s.Padding(3, 8), s.Radius(6)).Label(t("添加", "Add"))
										addBtn.Style(s.Hover(s.Background(p.Hover)))
										addBtn.Children(func() {
											ui.Text(t("添加", "Add")).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Brand))
										})
										addBtn.OnClick(func() {
											a.botDirAddToGroup(entry, chItem)
										})
									}
								})
							}
							if count == 0 {
								ui.Text(t("暂无可加入的群聊", "No group chats available")).Style(s.FontSize(12), s.TextColor(p.Faint), s.Padding(12, 0))
							}
						})
					})
					panelActions().Children(func() {
						dialogPrimaryButton(t("完成", "Done")).OnClick(func() {
							st.botDir.addGroupOpen = false
							open.Set(false)
						})
					})
				})
			})
			ui.Watch(open.Get, func(shown, _ bool) {
				if !shown {
					st.botDir.addGroupOpen = false
				}
			})
		}
	}

	// 2. Delete confirmation modal.
	if st.botDir.confirmDeleteID != "" {
		open := ui.NewSignal(true)
		panelDialog(open, func(panel ui.Element) {
			panelForm(360).Children(func() {
				a.desktopDialogHeader(t("删除机器人档案", "Delete Bot Profile"), t("关闭", "Close"), func() { open.Set(false) })
				ui.Textf(t("确认删除「%s」？已加入群聊的成员将保留独立配置副本。", "Delete \"%s\"? Members already in group chats keep their own copy."), st.botDir.confirmDeleteName).Style(s.FontSize(12), s.TextColor(p.Muted))
				panelActions().Children(func() {
					dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
						st.botDir.confirmDeleteID = ""
						open.Set(false)
					})
					dangerButton(t("删除", "Delete")).OnClick(func() {
						id := st.botDir.confirmDeleteID
						st.botDir.confirmDeleteID = ""
						open.Set(false)
						a.botDirDeleteProfile(id)
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if !shown {
				st.botDir.confirmDeleteID = ""
			}
		})
	}
}
