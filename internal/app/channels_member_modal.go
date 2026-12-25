package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
)

// agentEngineDesc is the one-line trade of each built-in engine, shown on the
// member editor's engine cards.
func agentEngineDesc(kind string) string {
	switch launch.Kind(kind) {
	case launch.Claude:
		return t("深度代码库编辑", "Deep codebase editing")
	case launch.Codex:
		return t("沙盒自动化任务", "Sandboxed automation")
	case launch.OpenCode:
		return t("开源多模型 CLI", "Open-source multi-model CLI")
	case launch.DeepSeek:
		return t("高性价比推理", "High-value reasoning")
	case launch.Antigravity:
		return t("本地跨端协同", "Local cross-end coding")
	case launch.OMP:
		return t("本地进程编排", "Local process orchestration")
	}
	return ""
}

// uniqueMemberHandleInChannel keeps copied members from colliding with an
// existing @handle in the target channel.
func uniqueMemberHandleInChannel(ch channels.Channel, base string) string {
	base = channels.NormalizeHandle(base)
	if base == "" {
		base = "member"
	}
	taken := make(map[string]bool, len(ch.Members))
	for _, m := range ch.Members {
		taken[strings.ToLower(m.Handle)] = true
	}
	if !taken[strings.ToLower(base)] {
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !taken[strings.ToLower(candidate)] {
			return candidate
		}
	}
}

func (a *App) memberModalTargetChannel(st *channelsState) channels.Channel {
	for _, ch := range a.channels.list {
		if ch.ID == st.memModalChannelID {
			return ch
		}
	}
	if st.store != nil {
		if ch, err := st.store.GetChannel(st.memModalChannelID); err == nil {
			return ch
		}
	}
	return channels.Channel{ID: st.memModalChannelID}
}

// applyMemberReuseToModal copies another member's configuration into the open
// add form. The copy stays independent: no topic sessions are carried over.
func (a *App) applyMemberReuseToModal(st *channelsState, src channels.Member, srcChannelName string) {
	target := a.memberModalTargetChannel(st)
	st.memModalHandle = uniqueMemberHandleInChannel(target, src.Handle)
	st.memModalDisplay = src.DisplayName
	st.avatarRequest++
	st.avatarLoading = false
	st.memModalAvatar = src.Avatar
	st.memModalAgent = src.AgentKind
	st.memModalModel = src.Model
	st.memModalThought = src.ThoughtLevel
	st.memModalMode = src.PermissionMode
	st.memModalRoleKind = channels.NormalizeRoleKind(src.RoleKind)
	st.memModalRoleCustom = ""
	st.memModalKind = channels.NormalizeMemberKind(src.Kind)
	st.memModalRemote = src.Remote
	st.memModalWorkDir = src.WorkDir
	st.memModalRole = src.Role
	st.memModalPersona = src.Persona
	st.resetMemberPreferences(src.EffectiveSkillMode())
	st.memModalSkills = strings.Join(src.Skills, ", ")
	st.memModalAutoApprove = src.AutoApprove
	st.memModalCompactPercent = src.CompactPercent
	st.memModalBillionContext = src.BillionContext
	st.memModalEnabled = src.Enabled
	st.memModalProjectPopover = false
	st.memModalErr = ""
	if strings.TrimSpace(srcChannelName) == "" {
		srcChannelName = t("其他群聊", "another group")
	} else {
		srcChannelName = "#" + srcChannelName
	}
	st.memModalReuseNotice = fmt.Sprintf(
		t("已复用 %s · @%s 的配置；保存后成为当前群聊的独立成员，会话独立。",
			"Reused %s · @%s; saving adds an independent member in this channel with its own sessions."),
		srcChannelName, src.Handle)
	st.memModalTab = 1
	a.resetMemberAgentDiscovery(st)
	a.resetMemberSkillDiscovery(st)
}

func (a *App) openMemberReuseModal(targetChannelID string, src channels.Member) {
	a.openAddMemberModal(targetChannelID)
	st := a.channels
	srcChannelName := ""
	for _, ch := range st.list {
		if ch.ID == src.ChannelID {
			srcChannelName = ch.Name
			break
		}
	}
	a.applyMemberReuseToModal(st, src, srcChannelName)
}

// copyMemberToChannel clones one member's configuration into another channel.
func (a *App) copyMemberToChannel(src channels.Member, targetID string) (channels.Member, error) {
	c := a.channels
	if c == nil || c.store == nil {
		return channels.Member{}, fmt.Errorf("channel store is not ready")
	}
	target, err := c.store.GetChannel(targetID)
	if err != nil {
		return channels.Member{}, err
	}
	clone := src
	clone.ID = ""
	clone.ChannelID = targetID
	clone.Handle = uniqueMemberHandleInChannel(target, src.Handle)
	clone.Skills = append([]string(nil), src.Skills...)
	clone.SessionID = ""
	clone.ConfigVersion = 0
	clone.LastSeenMsgID = 0
	clone.CreatedAt = time.Time{}
	clone.UpdatedAt = time.Time{}
	created, err := c.store.AddMember(clone)
	if err != nil {
		return channels.Member{}, err
	}
	a.refreshChannelsCache(c.activeID, c.activeTopicID)
	return created, nil
}

func memberSectionTitle(p Palette, title string, trailing func()) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(title)
		if trailing != nil {
			trailing()
		}
	})
}

// memberModalTopicID returns the topic whose live session backs permission settings
// and "message" action in the member dialog.
func (a *App) memberModalTopicID(st *channelsState, ch channels.Channel) string {
	if st.activeID == ch.ID && st.activeTopicID != "" {
		return st.activeTopicID
	}
	if id := st.activeTopicByChannel[ch.ID]; id != "" {
		return id
	}
	if len(ch.Topics) > 0 {
		return ch.Topics[0].ID
	}
	return ""
}

func (a *App) memberModalEditing(st *channelsState) (channels.Channel, channels.Member, bool) {
	ch := a.memberModalTargetChannel(st)
	if st.memModalEditID == "" {
		return ch, channels.Member{}, false
	}
	for _, m := range ch.Members {
		if m.ID == st.memModalEditID {
			return ch, m, true
		}
	}
	if st.store != nil {
		if m, err := st.store.GetMember(st.memModalEditID); err == nil {
			return ch, m, true
		}
	}
	return ch, channels.Member{}, false
}

func memberKindLabel(kind channels.MemberKind) string {
	switch channels.NormalizeMemberKind(kind) {
	case channels.MemberDesign:
		return t("设计型", "Design")
	case channels.MemberJudge:
		return t("判断型", "Judge")
	default:
		return t("产能型", "Exec")
	}
}

// The portrait follows the draft. Session actions still target the saved member.
func (a *App) memberModalHeader(st *channelsState, closeModal func(), compact bool) {
	p := a.palette
	ch, m, editing := a.memberModalEditing(st)
	title := t("添加成员", "Add member")
	if editing {
		title = t("编辑成员", "Edit member")
	}
	actions := func() {
		if editing {
			a.memberModalActions(st, ch, m, closeModal)
		} else {
			ui.PopoverMenuButton(t("复用已有成员", "Reuse member"), func(menu *ui.Menu) {
				menu.MaxWidth(320)
				count := 0
				if st.store != nil {
					if profiles, err := st.store.ListMemberProfiles(); err == nil && len(profiles) > 0 {
						menu.Item(t("全局成员档案", "Global profiles")).Disabled(true)
						for _, prof := range profiles {
							pr := prof
							menu.Item("★ " + pr.Name).ID("mem-profile:" + pr.ID).OnClick(func() {
								target := a.memberModalTargetChannel(st)
								st.memModalProfileID = pr.ID
								st.memModalHandle = uniqueMemberHandleInChannel(target, pr.Name)
								st.memModalDisplay = pr.Name
								st.memModalAvatar = pr.Avatar
								st.memModalAgent = pr.AgentKind
								st.memModalModel = pr.Model
								st.memModalThought = pr.ThoughtLevel
								st.memModalMode = pr.PermissionMode
								st.memModalRoleKind = channels.NormalizeRoleKind(pr.RoleKind)
								st.memModalKind = channels.NormalizeMemberKind(pr.Kind)
								st.memModalRemote = pr.Remote
								st.memModalWorkDir = pr.WorkDir
								st.memModalRole = pr.Role
								st.memModalPersona = pr.Persona
								st.resetMemberPreferences(pr.SkillMode)
								st.memModalSkills = strings.Join(pr.Skills, ", ")
								st.memModalAutoApprove = pr.AutoApprove
								st.memModalCompactPercent = pr.CompactPercent
								st.memModalBillionContext = pr.BillionContext
								st.memModalReuseNotice = fmt.Sprintf(t("同步自全局档案「%s」；修改的字段将作为本群聊覆写保留。", "Synced from global profile %q; edited fields become group overrides."), pr.Name)
								a.resetMemberAgentDiscovery(st)
								a.resetMemberSkillDiscovery(st)
							})
							count++
						}
						menu.Separator()
					}
				}
				for _, ch := range a.channels.list {
					for _, mem := range ch.Members {
						label := fmt.Sprintf("#%s · %s (@%s)", ch.Name, mem.Label(), mem.Handle)
						menu.Item(label).ID("mem-reuse:" + mem.ID).OnClick(func() {
							a.openMemberReuseModal(st.memModalChannelID, mem)
						})
						count++
					}
				}
				if count == 0 {
					menu.Item(t("暂无可复用成员", "No members to reuse")).Disabled(true)
				}
			})
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(10), s.Padding(14, 20, 8, 20)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			type headerKey struct {
				display, handle, agent, avatar string
				kind                           channels.MemberKind
				enabled, avatarLoading         bool
				rev                            uint64
			}
			channelRegion(a, func() headerKey {
				return headerKey{
					display:       st.memModalDisplay,
					handle:        st.memModalHandle,
					agent:         st.memModalAgent,
					avatar:        st.memModalAvatar,
					kind:          st.memModalKind,
					enabled:       st.memModalEnabled,
					avatarLoading: st.avatarLoading,
					rev:           st.revision,
				}
			}, func() {
				parts := []string{}
				if name := strings.TrimSpace(st.memModalDisplay); name != "" {
					parts = append(parts, name)
				}
				if handle := channels.NormalizeHandle(st.memModalHandle); handle != "" {
					parts = append(parts, "@"+handle)
				}
				if ag, err := launch.Builtin(launch.Kind(st.memModalAgent)); err == nil {
					parts = append(parts, ag.Name)
				} else if st.memModalAgent != "" {
					parts = append(parts, st.memModalAgent)
				}
				parts = append(parts, memberKindLabel(st.memModalKind))
				subtitle := strings.Join(parts, " · ")
				a.memberAvatarPicker(st)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.SingleLine(true))
						if editing && ch.LeadMemberID == m.ID {
							ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.Background(hexaAlpha(p.Brand, 0.11)), s.Align(s.Center)).Children(func() {
								ui.Text(t("主理", "Lead")).Style(s.FontSize(10), s.FontWeight(500), s.TextColor(p.Brand))
							})
						}
						if editing {
							rt := channels.MemberRuntime{State: channels.MemberIdle}
							if id := a.memberModalTopicID(st, ch); id != "" {
								rt = a.channelMemberRuntime(ch.ID, id, m.ID)
							}
							label, _ := memberStateBadge(rt.State, p)
							if !st.memModalEnabled {
								label = t("已停用", "Disabled")
							} else if rt.Queued > 0 {
								label = fmt.Sprintf(t("%s · 队列 %d", "%s · queued %d"), label, rt.Queued)
							}
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(memberStateColor(rt.State, st.memModalEnabled, p)))
							ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Muted), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(label)
						}
					})
					ui.Text(subtitle).Style(s.Width(s.Fill), s.FontSize(11.5), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…")).Tooltip(subtitle)
				})
			})
			if !compact {
				actions()
			}
			a.iconButton("x", t("关闭", "Close"), closeModal)
		})
		if compact {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(actions)
		}
	})
}

func (a *App) memberModalActions(st *channelsState, ch channels.Channel, m channels.Member, closeModal func()) {
	c := ui.Current()
	ui.PopoverMenuButton(t("复制到…", "Copy…"), func(menu *ui.Menu) {
		menu.MaxWidth(300)
		menu.Item(t("当前群聊副本", "Duplicate in this group")).ID("mem-copy:same").OnClick(func() {
			a.openMemberReuseModal(ch.ID, m)
		})
		menu.Separator()
		for _, target := range a.channels.list {
			if target.ID == ch.ID {
				continue
			}
			label := fmt.Sprintf(t("复制到 #%s", "Copy to #%s"), target.Name)
			menu.Item(label).ID("mem-copy:" + target.ID).OnClick(func() {
				created, err := a.copyMemberToChannel(m, target.ID)
				if err != nil {
					a.err = err.Error()
					return
				}
				c.AddToast(ui.Toast{
					ID:          "channel-member-copy",
					Title:       fmt.Sprintf(t("已复制 @%s 到 #%s", "Copied @%s to #%s"), created.Handle, target.Name),
					Description: t("新成员配置独立，会话从空白开始。", "The copy has independent settings and fresh sessions."),
					Type:        "success",
					Timeout:     3 * time.Second,
				})
			})
		}
	})
	ui.MenuButton(t("更多操作", "More"), func(menu *ui.Menu) {
		menu.MaxWidth(260)
		if st.memModalProfileID == "" && st.store != nil {
			menu.Item(t("存为全局档案", "Save as global profile")).ID("mem-more:promote").OnClick(func() {
				prof, updated, err := st.store.PromoteMemberToProfile(m.ID, m.Label())
				if err != nil {
					st.memModalErr = err.Error()
					return
				}
				st.memModalProfileID = updated.ProfileID
				a.refreshChannelsCache(ch.ID, st.activeTopicID)
				c.AddToast(ui.Toast{
					ID:      "channel-member-profile",
					Title:   fmt.Sprintf(t("已保存全局档案「%s」", "Saved global profile %q"), prof.Name),
					Type:    "success",
					Timeout: 3 * time.Second,
				})
			})
			menu.Separator()
		}
		menu.Item(t("重置当前话题会话", "Reset session in this topic")).ID("mem-more:reset").OnClick(func() {
			if topicID := a.memberModalTopicID(st, ch); topicID != "" {
				a.channelResetTopicMember(ch.ID, topicID, m.ID)
			}
		})
		menu.Separator()
		menu.Item(t("移除成员", "Remove member")).ID("mem-more:remove").OnClick(func() {
			a.deleteChannelMember(ch.ID, m.ID)
			closeModal()
		})
	})
}

func (a *App) memberModalWorkspace(st *channelsState) {
	c := ui.Current()
	if len(a.projectList) == 0 {
		return
	}
	p := a.palette
	selected := func(pr projects.Project) bool {
		path := strings.TrimSpace(st.memModalWorkDir)
		return path != "" && strings.TrimRight(path, "/") == strings.TrimRight(strings.TrimSpace(pr.Path), "/") &&
			strings.EqualFold(strings.TrimSpace(st.memModalRemote), strings.TrimSpace(pr.Remote))
	}
	label := t("选择工作区", "Choose workspace")
	for _, pr := range a.projectList {
		if selected(pr) {
			label = pr.Name
			break
		}
	}
	btn := ui.Row().Key("mem-all-projects").Style(s.Height(26), s.MaxWidth(s.Percent(48)), s.Padding(0, 8), s.Gap(6), s.Radius(6), s.Align(s.Center)).Label(t("选择工作区", "Choose workspace")).Tooltip(label)
	btn.Style(s.Background(p.Raised))
	btn.Style(s.Hover(s.Background(p.Hover)))
	btn.Children(func() {
		ui.Icon(Chrome("folder")).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted), s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(11.5), s.TextColor(p.Ink), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		ui.Icon(Chrome("chevron-down")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted), s.NoShrink(true))
	})
	btn.OnClick(func() {
		st.memModalProjectPopover = !st.memModalProjectPopover
	})
	ui.Popover(btn, bindUI(&st.memModalProjectPopover), func(panel ui.Element) {
		w := c.Size().Peek().Width
		ui.Column().Style(s.Width(min(float32(360), max(260, w-56))), s.Padding(4)).Children(func() {
			ui.ScrollView().Style(s.MaxHeight(260)).Children(func() {
				for _, pr := range a.projectList {
					item := ui.Column().Key("mem-ws:"+pr.ID).Style(s.Width(s.Fill), s.Padding(7, 9), s.Gap(3), s.Radius(6)).Label(pr.Name).Tooltip(pr.Path)
					if selected(pr) {
						item.Style(s.Background(p.SelectedRow))
					} else {
						item.Style(s.Hover(s.Background(p.Hover)))
					}
					item.Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text(pr.Name).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
							host, tint := t("本地", "Local"), p.Green
							if pr.Remote != "" {
								host, tint = pr.Remote, p.Brand
							}
							ui.Text(host).Style(s.FontSize(10.5), s.TextColor(tint), s.MaxWidth(s.Percent(42)), s.SingleLine(true), s.Ellipsis("…"))
						})
						ui.Text(pr.Path).Style(s.Font(homeMonoFont), s.FontSize(10), s.TextColor(p.Muted), s.Width(s.Fill), s.SingleLine(true), s.Ellipsis("…"))
					})
					item.OnClick(func() {
						st.memModalRemote = pr.Remote
						st.memModalWorkDir = pr.Path
						if strings.TrimSpace(st.memModalHandle) == "" {
							prefix := t("本机-", "local-")
							if pr.Remote != "" {
								prefix = t("远端-", "remote-")
							}
							st.memModalHandle = prefix + pr.Name
						}
						st.memModalProjectPopover = false
					})
				}
			})
		})
	})
}

func (a *App) memberModalEnvCard(st *channelsState) {
	c := ui.Current()
	p := a.palette
	ui.Column().Key("mem-sec-env").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		memberSectionTitle(p, t("工作环境与项目目录", "Environment & project directory"), func() {
			watchUI(func() string { return st.memModalRemote + "|" + st.memModalWorkDir }, func(string) {
				a.memberModalWorkspace(st)
			})
		})
		w := c.Size().Peek().Width
		var fields ui.Element
		narrow := w < 510
		if narrow {
			fields = ui.Column().Style(s.Width(s.Fill), s.Gap(9))
		} else {
			fields = ui.Row().Style(s.Width(s.Fill), s.Gap(12))
		}
		fields.Children(func() {
			host := ui.Column().Style(s.Gap(5))
			if narrow {
				host.Style(s.Width(s.Fill))
			} else {
				host.Style(s.Width(166), s.Shrink(0))
			}
			host.Children(func() {
				ui.Text(t("SSH 主机", "SSH host")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.TextInput(bindUI(&st.memModalRemote)).
						Label(t("SSH 主机", "SSH host")).
						Placeholder(t("本地", "Local")).
						Style(s.Grow(1), s.MinWidth(0))
					watchUI(func() bool { return strings.TrimSpace(st.memModalRemote) != "" }, func(hasRemote bool) {
						if hasRemote {
							ui.Button(t("本地", "Local")).Style(s.FontSize(10.5)).Tooltip(t("切换到本地", "Switch to local")).OnClick(func() {
								st.memModalRemote = ""
							})
						}
					})
				})
			})
			dir := ui.Column().Style(s.Gap(5), s.MinWidth(0))
			if narrow {
				dir.Style(s.Width(s.Fill))
			} else {
				dir.Style(s.Grow(1))
			}
			dir.Children(func() {
				ui.Text(t("项目目录", "Project directory")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
				ui.TextInput(bindUI(&st.memModalWorkDir)).
					Label(t("项目目录", "Project directory")).
					Placeholder(t("输入项目的绝对路径", "Absolute project path")).
					Style(s.Width(s.Fill)).Tooltip(st.memModalWorkDir)
			})
		})
	})
}

func (a *App) resetMemberAgentDiscovery(st *channelsState) {
	if st.memModalAgentsTimer != nil {
		st.memModalAgentsTimer.Stop()
		st.memModalAgentsTimer = nil
	}
	st.memModalAgentsSeq++
	st.memModalAgentsHost = ""
	st.memModalAgentsLoading = false
	st.memModalAgentsErr = ""
	st.memModalAgentInstalls = nil
	st.memModalAgentNotice = ""
}

func memberAgentEnvKey(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return "local"
	}
	return "ssh:" + remote
}

// memberAgentLocalOnly reports engines that cannot run on a remote host.
func memberAgentLocalOnly(kind launch.Kind) bool {
	return kind == launch.Antigravity
}

// Remote agent detection is cached per host so reopening the member dialog
// shows the last known engines at once while the host is re-checked.
const memberAgentsCacheTable = "channel-agents"

func (a *App) cachedRemoteMemberAgents(key string) map[string]string {
	if a.remoteCache == nil {
		return nil
	}
	raw, ok := a.remoteCache.Get(memberAgentsCacheTable, key)
	if !ok {
		return nil
	}
	var installs map[string]string
	if err := json.Unmarshal([]byte(raw), &installs); err != nil {
		return nil
	}
	return installs
}

func (a *App) cacheRemoteMemberAgents(key string, installs map[string]string) {
	if a.remoteCache == nil {
		return
	}
	raw, err := json.Marshal(installs)
	if err != nil {
		return
	}
	a.remoteCache.Put(memberAgentsCacheTable, key, string(raw))
}

func (a *App) memberModalAvailableKinds(st *channelsState) []launch.Kind {
	out := make([]launch.Kind, 0, len(launch.BuiltinKinds()))
	remote := strings.TrimSpace(st.memModalRemote) != ""
	for _, kind := range launch.BuiltinKinds() {
		if remote && memberAgentLocalOnly(kind) {
			continue
		}
		if _, ok := st.memModalAgentInstalls[string(kind)]; ok {
			out = append(out, kind)
		}
	}
	return out
}

func (a *App) memberAgentFallbackNotice(st *channelsState, previous string, next launch.Kind) string {
	if previous == "" || previous == string(next) {
		return ""
	}
	from := previous
	if ag, err := launch.Builtin(launch.Kind(previous)); err == nil {
		from = ag.Name
	}
	to := string(next)
	if ag, err := launch.Builtin(next); err == nil {
		to = ag.Name
	}
	env := t("本地", "Local")
	if remote := strings.TrimSpace(st.memModalRemote); remote != "" {
		env = remote
	}
	return fmt.Sprintf(t("当前环境（%s）下 %s 不可用，已自动切换为 %s",
		"In %s, %s is unavailable; switched to %s"), env, from, to)
}

// syncMemberAgentSelection keeps the selected engine valid for the environment
// that just reported its installed CLIs.
func (a *App) syncMemberAgentSelection(st *channelsState) {
	available := a.memberModalAvailableKinds(st)
	if len(available) == 0 {
		return
	}
	for _, kind := range available {
		if string(kind) == st.memModalAgent {
			return
		}
	}
	previous := st.memModalAgent
	st.memModalAgent = string(available[0])
	st.memModalModel = ""
	st.memModalThought = ""
	st.memModalMode = ""
	st.memModalAgentNotice = a.memberAgentFallbackNotice(st, previous, available[0])
}

// ensureMemberAgentList resolves available engines for the chosen environment.
// Local agents resolve at once; remote hosts are debounced and queried over the
// control plane so typing a host does not cold-boot it on every keystroke.
func (a *App) ensureMemberAgentList(st *channelsState) {
	remote := strings.TrimSpace(st.memModalRemote)
	key := memberAgentEnvKey(remote)
	if st.memModalAgentsHost == key {
		return
	}
	if st.memModalAgentsTimer != nil {
		st.memModalAgentsTimer.Stop()
		st.memModalAgentsTimer = nil
	}
	st.memModalAgentsHost = key
	st.memModalAgentsSeq++
	seq := st.memModalAgentsSeq
	st.memModalAgentsErr = ""
	st.memModalAgentInstalls = nil
	st.memModalAgentNotice = ""
	if remote == "" {
		st.memModalAgentsLoading = false
		st.memModalAgentInstalls = settingsAgentInstalls(a.settingsValues)
		a.ensureBiliStatus("", false)
		a.syncMemberAgentSelection(st)
		return
	}
	st.memModalAgentsLoading = true
	if cached := a.cachedRemoteMemberAgents(key); len(cached) > 0 {
		st.memModalAgentInstalls = cached
		a.syncMemberAgentSelection(st)
	}
	st.memModalAgentsTimer = time.AfterFunc(250*time.Millisecond, func() {
		a.post(func() {
			if !st.memModalOpen || st.memModalAgentsHost != key || st.memModalAgentsSeq != seq {
				return
			}
			st.memModalAgentsTimer = nil
			a.fetchRemoteMemberAgents(st, remote, key, seq)
		})
	})
}

func (a *App) fetchRemoteMemberAgents(st *channelsState, remote, key string, seq int) {
	params := map[string]any{"agents": scanAgentSettings(a.settingsValuesForHost(remote))}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Installed map[string]string   `json:"installed"`
			Bili      *bilicontext.Status `json:"bili,omitempty"`
		}
		err := func() error {
			b, err := a.ensureRemoteBackend(remote)
			if err != nil {
				return err
			}
			return b.transport.rpc(ctx, protocol.MethodAgentsList, params, &out)
		}()
		a.post(func() {
			if !st.memModalOpen || st.memModalAgentsHost != key || st.memModalAgentsSeq != seq {
				return
			}
			st.memModalAgentsLoading = false
			if err != nil {
				st.memModalAgentsErr = err.Error()
				return
			}
			if out.Installed == nil {
				st.memModalAgentInstalls = map[string]string{}
			} else {
				st.memModalAgentInstalls = out.Installed
			}
			if out.Bili != nil {
				a.setBiliHostStatus(remote, *out.Bili)
			}
			a.cacheRemoteMemberAgents(key, st.memModalAgentInstalls)
			a.syncMemberAgentSelection(st)
		})
	}()
}

func (a *App) memberModalAgentCard(st *channelsState, width float32) {
	p := a.palette
	a.ensureMemberAgentList(st)
	available := a.memberModalAvailableKinds(st)
	allKinds := launch.BuiltinKinds()
	total := len(allKinds)
	hasInstalls := len(st.memModalAgentInstalls) > 0
	ui.Column().Key("mem-sec-agent").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		memberSectionTitle(p, t("Agent 执行引擎", "Agent engine"), func() {
			label := fmt.Sprintf(t("%d / %d 个可用", "%d / %d available"), len(available), total)
			if st.memModalAgentsLoading {
				if hasInstalls {
					label = fmt.Sprintf(t("%d / %d · 刷新中", "%d / %d · refreshing"), len(available), total)
				} else {
					label = t("检测中…", "Checking…")
				}
			} else if st.memModalAgentsErr != "" {
				if hasInstalls {
					label = fmt.Sprintf(t("%d / %d · 已缓存", "%d / %d · cached"), len(available), total)
				} else {
					label = t("检测失败", "Unavailable")
				}
			}
			ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true))
		})

		if st.memModalAgentNotice != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(9), s.Background(hexaAlpha(p.Amber, 0.10)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Amber, 0.25)), s.Align(s.Center)).Children(func() {
				ui.Text(st.memModalAgentNotice).Style(s.FontSize(9.5), s.TextColor(p.Amber), s.Grow(1), s.MinWidth(0), s.MaxLines(2))
			})
		}

		if !hasInstalls && st.memModalAgentsLoading {
			ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(10), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center)).Children(func() {
				ui.Textf(t("正在连接 %s 并检测已安装的 Agent CLI…",
					"Connecting to %s and checking installed agent CLIs…"), strings.TrimSpace(st.memModalRemote)).
					Style(s.FontSize(10), s.TextColor(p.Muted), s.MaxLines(2))
			})
		} else if !hasInstalls && st.memModalAgentsErr != "" {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Padding(8, 10), s.Radius(10), s.Background(hexaAlpha(p.Red, 0.06)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Red, 0.25)), s.Align(s.Center)).Children(func() {
				ui.Text(t("无法读取远端可用引擎：", "Failed to read remote engines: ")+st.memModalAgentsErr).
					Style(s.FontSize(9.5), s.TextColor(p.Red), s.Grow(1), s.MinWidth(0), s.MaxLines(2), s.Ellipsis("…"))
				ui.Button(t("重试", "Retry")).Style(s.FontSize(9.5)).OnClick(func() {
					a.resetMemberAgentDiscovery(st)
					a.ensureMemberAgentList(st)
					a.notifyChannelsUI()
				})
			})
		} else if !hasInstalls {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Padding(8, 10), s.Radius(10), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center)).Children(func() {
				ui.Text(t("当前环境未检测到可用的 Agent CLI，请先安装或配置可执行文件后重试。",
					"No available agent CLI found in this environment. Install or configure one, then retry.")).
					Style(s.FontSize(9.5), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.MaxLines(2))
				ui.Button(t("重试", "Retry")).Style(s.FontSize(9.5)).OnClick(func() {
					a.resetMemberAgentDiscovery(st)
					a.ensureMemberAgentList(st)
					a.notifyChannelsUI()
				})
			})
		} else {
			if st.memModalAgentsErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Padding(6, 10), s.Radius(10), s.Background(hexaAlpha(p.Red, 0.06)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Red, 0.25)), s.Align(s.Center)).Children(func() {
					ui.Text(t("刷新远端引擎失败，显示上次检测结果：", "Refresh failed, showing last detected engines: ")+st.memModalAgentsErr).
						Style(s.FontSize(9.5), s.TextColor(p.Red), s.Grow(1), s.MinWidth(0), s.MaxLines(2), s.Ellipsis("…"))
					ui.Button(t("重试", "Retry")).Style(s.FontSize(9.5)).OnClick(func() {
						a.resetMemberAgentDiscovery(st)
						a.ensureMemberAgentList(st)
						a.notifyChannelsUI()
					})
				})
			}
			remote := strings.TrimSpace(st.memModalRemote) != ""
			cols := 3
			if width < 570 {
				cols = 2
			}
			if width < 380 {
				cols = 1
			}
			ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(cols, s.Fr(1))), s.Gap(8)).Children(func() {
				for _, k := range allKinds {
					ag, err := launch.Builtin(k)
					if err != nil {
						continue
					}
					kind := string(k)
					_, installed := st.memModalAgentInstalls[kind]
					blocked := remote && memberAgentLocalOnly(k)
					enabled := installed && !blocked
					selected := st.memModalAgent == kind
					desc := agentEngineDesc(kind)
					if blocked {
						desc = t("仅本地可用", "Local only")
					} else if !installed {
						desc = t("未检测到安装", "Not installed")
					}
					btn := ui.ButtonBase().Key("mem-ag:"+kind).Style(s.MinWidth(0), s.Width(s.Fill), s.Height(54), s.Padding(0, 10), s.Radius(9)).Label(ag.Name).Tooltip(ag.Name + " · " + desc)
					ink := p.Ink
					switch {
					case !enabled:
						btn.Disabled(true).DimDisabled(false).Style(s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline))
						ink = p.Muted
					case selected:
						btn.Style(s.Background(hexaAlpha(p.Brand, 0.07)), s.BorderWidth(1.25), s.BorderColor(p.Brand))
					default:
						btn.Style(s.BorderWidth(1), s.BorderColor(p.Hairline))
						btn.Style(s.Hover(s.Background(p.Hover), s.BorderWidth(1), s.BorderColor(p.Edge)))
					}
					btn.Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Center)).Children(func() {
							mark := AgentMark(kind, 22, p.Ink).Style(s.NoShrink(true))
							if !enabled {
								mark.Style(ui.LiveOpacity(0.45))
							}
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(ag.Name).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(ink), s.Width(s.Fill), s.SingleLine(true), s.Ellipsis("…"))
								ui.Text(desc).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.Width(s.Fill), s.SingleLine(true), s.Ellipsis("…"))
							})
							if selected && enabled {
								ui.Icon(Chrome("check")).Style(s.Width(15), s.Height(15), s.TextColor(p.Brand), s.NoShrink(true))
							}
						})
					})
					btn.OnClick(func() {
						if enabled {
							if !selected {
								st.memModalModel = ""
								st.memModalThought = ""
								st.memModalMode = ""
							}
							st.memModalAgent = kind
							st.memModalAgentNotice = ""
						}
					})
				}
			})
		}

	})
}

func (a *App) memberModalIdentityCard(st *channelsState) {
	p := a.palette
	ui.Column().Key("mem-sec-identity").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		memberSectionTitle(p, t("群内身份与工种", "Identity & trade"), nil)
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start), s.Padding(0, 0, 2, 0)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
				ui.Text(t("@ 标识 · 群聊内唯一", "@Handle · unique in group")).
					Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				ui.TextInput(bindUI(&st.memModalHandle)).
					Label(t("@ 标识", "@Handle")).
					Placeholder(t("新成员留空时自动生成", "Generated for new members if blank")).AutoFocus().
					Style(s.Width(s.Fill))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
				ui.Text(t("显示名", "Display name · shown first")).
					Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				ui.TextInput(bindUI(&st.memModalDisplay)).
					Label(t("显示名", "Display name")).
					Placeholder(t("如 Dev / Mac", "e.g. Dev / Mac")).Style(s.Width(s.Fill))
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text(t("工种 · 决定默认模型与该派什么活", "Trade · default model and what work fits")).
				Style(s.FontSize(10), s.TextColor(p.Muted))
			type roleKey struct {
				role    channels.RoleKind
				choices string
			}
			watchUI(func() roleKey {
				choices := a.roleKindChoices()
				names := make([]string, len(choices))
				for i, r := range choices {
					names[i] = string(r)
				}
				return roleKey{st.memModalRoleKind, strings.Join(names, "\x00")}
			}, func(roleKey) {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
					for _, rk := range a.roleKindChoices() {
						role := rk
						label := role.Label()
						chip := ui.ButtonBase().Key("mem-role:"+string(role)).Style(s.Height(23), s.Padding(0, 8), s.Radius(6)).Label(label)
						if st.memModalRoleKind == role {
							chip.Style(s.Background(hexaAlpha(p.Brand, 0.11)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Brand, 0.4)))
						} else {
							chip.Style(s.Background(p.Chip))
							chip.Style(s.Hover(s.Background(p.ChipHover)))
						}
						chip.Children(func() {
							col := p.Muted
							if st.memModalRoleKind == role {
								col = p.Brand
							}
							ui.Text(label).Style(s.FontSize(10), s.FontWeight(500), s.TextColor(col), s.MaxWidth(120), s.SingleLine(true), s.Ellipsis("…"))
						})
						chip.OnClick(func() {
							st.memModalRoleKind = role
							// Only a built-in trade suggests a kind; a custom one
							// says nothing about tools, so the owner's choice stands.
							if slices.Contains(channels.RoleKinds, role) {
								st.memModalKind = role.SuggestedKind()
								if st.memModalEditID == "" && strings.TrimSpace(st.memModalModel) == "" {
									cat := a.memberCatalog(st, st.memberEndpoint())
									if mVal, tVal := matchDefaultModelForRole(role, cat.models, cat.thoughts); mVal != "" {
										st.memModalModel = mVal
										if strings.TrimSpace(st.memModalThought) == "" && tVal != "" {
											tOpts := catalogThoughtsForModel(st.memberOptions.catalog, mVal)
											if len(tOpts) == 0 {
												tOpts = cat.thoughts
											}
											if _, picked := matchDefaultModelForRole(role, nil, tOpts); picked != "" {
												st.memModalThought = picked
											} else {
												st.memModalThought = tVal
											}
										}
									}
								}
							}
						})
					}
				})
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				add := func() {
					if r := channels.NormalizeRoleKind(channels.RoleKind(st.memModalRoleCustom)); r != channels.RoleNone {
						st.memModalRoleKind = r
						st.memModalRoleCustom = ""
					}
				}
				ui.TextInput(bindUI(&st.memModalRoleCustom)).
					Placeholder(t("自定义工种，如 编译验证 / 数据核对 / 埋点", "Custom trade, e.g. build-verify")).OnSubmit(func() {
					add()
				}).Style(s.Grow(1)).
					Label(t("自定义工种", "Custom trade"))

				ui.Button(t("添加", "Add")).Style(s.FontSize(10)).OnClick(func() {
					add()
				})
			})
			watchUI(func() channels.RoleKind { return st.memModalRoleKind }, func(rk channels.RoleKind) {
				hint := rk.DefaultModelHint()
				if hint == "" {
					if channels.NormalizeRoleKind(rk) == channels.RoleNone {
						hint = t("通用默认配置：平衡速度与代码理解能力", "General default: balanced speed and code understanding")
					} else {
						hint = t("自定义工种：结合职责和可用技能参与分工", "Custom trade: assigned by responsibilities and available skills")
					}
				}
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(8), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center)).Children(func() {
					ui.Text(t("此类活通常用：", "Usually wants: ")+hint).Style(s.FontSize(10), s.TextColor(p.Muted), s.MaxLines(2))
				})
			})
		})

		watchUI(func() channels.MemberKind { return st.memModalKind }, func(curKind channels.MemberKind) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text(t("成员类型", "Member type")).Style(s.FontSize(11), s.TextColor(p.Muted))
				ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					kindCard := func(mk channels.MemberKind, title, desc string) {
						active := curKind == mk
						tint := p.Green
						switch mk {
						case channels.MemberJudge:
							tint = p.Brand
						case channels.MemberDesign:
							tint = p.Cyan
						}
						btn := ui.ButtonBase().Key("mem-kind:"+string(mk)).Style(s.Padding(7, 8), s.Radius(9), s.Grow(1), s.MinWidth(0), s.Basis(0)).Label(title).Tooltip(title + " · " + desc)
						if active {
							btn.Style(s.Background(hexaAlpha(tint, 0.10)), s.BorderWidth(1), s.BorderColor(tint))
						} else {
							btn.Style(s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline))
							btn.Style(s.Hover(s.Background(p.Hover)))
						}
						btn.Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Row().Style(s.Width(13), s.Height(13), s.Radius(7), s.NoShrink(true), s.BorderWidth(1.5), s.BorderColor(func() s.Color {
									if active {
										return tint
									}
									return p.Faint
								}()), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									if active {
										ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(tint))
									}
								})
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									ui.Text(memberKindLabel(mk)).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
									ui.Text(desc).Style(s.FontSize(9), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
								})
							})
						})
						btn.OnClick(func() {
							st.memModalKind = mk
						})
					}
					kindCard(channels.MemberExec, t("产能型（在机器上干活）", "Executes on a machine"),
						t("可改代码、跑命令、执行构建", "Edits files, runs commands, builds"))
					kindCard(channels.MemberDesign, t("设计型（文档与方案设计）", "Designs & docs"),
						t("写文档、架构/前端/API 设计", "Docs, architecture, frontend & API design"))
					kindCard(channels.MemberJudge, t("判断型（只读与给意见）", "Judges only"),
						t("只读分析、方案评审，不改仓库", "Read-only analysis and review"))
				})
				tint := p.Green
				hint := t("产能型可改代码、执行命令与构建，受「运行权限模式」约束。",
					"Executes: edits files, runs commands and builds, governed by Permission mode.")
				switch curKind {
				case channels.MemberJudge:
					tint = p.Brand
					hint = t("判断型默认采用只读分析策略，不改文件、不执行命令；「运行权限模式」建议保持跟随默认。",
						"Judges: read-only analysis, no edits or commands; keep Permission mode at default.")
				case channels.MemberDesign:
					tint = p.Cyan
					hint = t("设计型负责文档、架构/前端/API 设计等方案产出，可写文档与设计稿；不执行编译测试或改业务代码，落地请 @ 产能型成员。",
						"Designs: writes docs and architecture, frontend or API design proposals; no builds or business-code edits, hand implementation to an executing member.")
				}
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(8), s.Background(hexaAlpha(tint, 0.07)), s.BorderWidth(1), s.BorderColor(hexaAlpha(tint, 0.22)), s.Align(s.Center)).Children(func() {
					ui.Text(hint).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.MaxLines(4))
				})
			})
		})
	})
}

func (a *App) resetMemberSkillDiscovery(st *channelsState) {
	if st.memModalSkillsTimer != nil {
		st.memModalSkillsTimer.Stop()
		st.memModalSkillsTimer = nil
	}
	st.memModalSkillsSeq++
	st.memModalSkillsHost = ""
	st.memModalSkillsLoading = false
	st.memModalSkillsErr = ""
	st.memModalSkillOptions = nil
}

func memberSkillEnvKey(remote, agent, workDir string) string {
	return memberAgentEnvKey(remote) + "|" + strings.TrimSpace(agent) + "|" + strings.TrimSpace(workDir)
}

// ensureMemberSkillList discovers the skills available to the member's current
// environment/agent/workdir and refreshes them when any of those changes.
func (a *App) ensureMemberSkillList(st *channelsState) {
	remote := strings.TrimSpace(st.memModalRemote)
	agent := strings.TrimSpace(st.memModalAgent)
	if agent == "" {
		agent = string(launch.Claude)
	}
	workDir := strings.TrimSpace(st.memModalWorkDir)
	key := memberSkillEnvKey(remote, agent, workDir)
	if st.memModalSkillsHost == key {
		return
	}
	if st.memModalSkillsTimer != nil {
		st.memModalSkillsTimer.Stop()
		st.memModalSkillsTimer = nil
	}
	st.memModalSkillsSeq++
	seq := st.memModalSkillsSeq
	st.memModalSkillsHost = key
	st.memModalSkillsErr = ""
	st.memModalSkillOptions = nil
	if remote == "" && a.agentRPC == nil {
		st.memModalSkillsLoading = false
		return
	}
	st.memModalSkillsLoading = true
	st.memModalSkillsTimer = time.AfterFunc(250*time.Millisecond, func() {
		a.post(func() {
			if !st.memModalOpen || st.memModalSkillsHost != key || st.memModalSkillsSeq != seq {
				return
			}
			st.memModalSkillsTimer = nil
			a.fetchMemberSkills(st, remote, agent, workDir, key, seq)
		})
	})
}

func (a *App) fetchMemberSkills(st *channelsState, remote, agent, workDir, key string, seq int) {
	go func() {
		var out skillsapi.Result
		params := skillsapi.Params{Agent: agent, WorkDir: workDir}
		err := func() error {
			if remote == "" {
				if a.agentRPC == nil {
					return nil
				}
				return a.agentRPC.callRPC(protocol.MethodSkillsList, params, &out)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			b, err := a.ensureRemoteBackend(remote)
			if err != nil {
				return err
			}
			return b.transport.rpc(ctx, protocol.MethodSkillsList, params, &out)
		}()
		a.post(func() {
			if !st.memModalOpen || st.memModalSkillsHost != key || st.memModalSkillsSeq != seq {
				return
			}
			st.memModalSkillsLoading = false
			if err != nil {
				st.memModalSkillsErr = err.Error()
				return
			}
			st.memModalSkillOptions = out.Skills
			if st.memModalEditID != "" {
				if _, saved, ok := a.memberModalEditing(st); ok && memberSkillEnvKey(saved.Remote, saved.AgentKind, saved.WorkDir) == key {
					st.skills.put(saved.ID, skillScan{at: time.Now(), env: key, skills: out.Skills, dirs: out.Dirs})
				}
			}
		})
	}()
}

func memberSkillSelected(st *channelsState, name string) bool {
	for _, have := range splitSkillsInput(st.memModalSkills) {
		if strings.EqualFold(have, name) {
			return true
		}
	}
	return false
}

func toggleMemberSkill(st *channelsState, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	skills := splitSkillsInput(st.memModalSkills)
	for i, have := range skills {
		if strings.EqualFold(have, name) {
			rest := append([]string{}, skills[:i]...)
			rest = append(rest, skills[i+1:]...)
			st.memModalSkills = strings.Join(rest, ", ")
			return
		}
	}
	skills = append(skills, name)
	st.memModalSkills = strings.Join(channels.CleanSkills(skills), ", ")
}

func (st *channelsState) resetMemberPreferences(mode channels.SkillMode) {
	st.memSkillMode = mode
	st.memSkillsOpen = false
	st.memAdvancedOpen = false
	st.memSkillSearch = ""
}

func skillModeLabel(mode channels.SkillMode) string {
	switch mode {
	case channels.SkillOff:
		return t("不推荐技能", "No recommendations")
	case channels.SkillManual:
		return t("指定技能", "Selected skills")
	default:
		return t("自动发现", "Auto-discover")
	}
}

func (a *App) memberModalDutiesCard(st *channelsState) {
	p := a.palette
	ui.Column().Key("mem-sec-duties").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		memberSectionTitle(p, t("成员职责", "Member responsibilities"), nil)
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			ui.Text(t("描述负责的工作和范围，其他成员会据此分工。", "Describe the scope of this member’s work to guide assignments.")).
				Style(s.FontSize(10), s.TextColor(p.Muted))
			ui.TextArea(bindUI(&st.memModalRole)).
				Placeholder(t("例如：负责编写与重构代码 / 负责本机编译验证与查测试库",
					"e.g. Implement code / Local build verification & DB queries")).Style(s.Height(62), s.FontSize(12), s.Width(s.Fill))

		})

		type skillSectionKey struct {
			mode                   channels.SkillMode
			open, loading          bool
			err, host              string
			count                  int
			remote, agent, workDir string
		}
		channelRegion(a, func() skillSectionKey {
			return skillSectionKey{
				mode:    st.memSkillMode,
				open:    st.memSkillsOpen,
				loading: st.memModalSkillsLoading,
				err:     st.memModalSkillsErr,
				host:    st.memModalSkillsHost,
				count:   len(st.memModalSkillOptions),
				remote:  strings.TrimSpace(st.memModalRemote),
				agent:   st.memModalAgent,
				workDir: strings.TrimSpace(st.memModalWorkDir),
			}
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				memberSectionTitle(p, t("技能来源", "Skill source"), nil)
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
					for _, mode := range []channels.SkillMode{channels.SkillAuto, channels.SkillManual, channels.SkillOff} {
						label := skillModeLabel(mode)
						btn := ui.ButtonBase().Key("mode:"+string(mode)).Style(s.Height(29), s.Padding(0, 10), s.Radius(7)).Label(label)
						color := p.Muted
						if st.memSkillMode == mode {
							color = p.Brand
							btn.Style(s.Background(hexaAlpha(p.Brand, 0.1)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Brand, 0.32)))
						} else {
							btn.Style(s.Hover(s.Background(p.Hover)))
							btn.Style(s.Background(p.Raised))
						}
						btn.Children(func() {
							ui.Text(label).Style(s.FontSize(12), s.TextColor(color))
						})
						btn.OnClick(func() {
							st.memSkillMode = mode
							st.memSkillsOpen = mode == channels.SkillManual
							st.memSkillSearch = ""
						})
					}
				})
				if st.memSkillMode == channels.SkillOff {
					ui.Text(t("群聊不推荐该成员的技能。Agent 自身的工具和权限不变。", "Group recommendations are off. Agent tools and permissions are unchanged.")).Style(s.Width(s.Fill), s.FontSize(11), s.TextColor(p.Muted))
					return
				}
				a.ensureMemberSkillList(st)
				options := st.memModalSkillOptions
				if _, m, ok := a.memberModalEditing(st); ok && memberSkillEnvKey(m.Remote, m.AgentKind, m.WorkDir) == st.memModalSkillsHost {
					if commands := a.memberCommands(m.ID); len(commands) > 0 {
						merged, _ := mergeMemberSkills(options, commands)
						options = nil
						for _, sk := range merged {
							options = append(options, sk)
						}
						sort.Slice(options, func(i, j int) bool { return options[i].Name < options[j].Name })
					}
				}
				manual := st.memSkillMode == channels.SkillManual
				if !manual {
					ui.Text(t("合并 Agent 上报的技能和工作环境扫描结果，过滤常用内置命令。", "Combines agent skills with workspace discoveries and filters common built-in commands.")).Style(s.Width(s.Fill), s.FontSize(11), s.TextColor(p.Muted))
				} else {
					ui.Text(t("只推荐选中的技能。切换模式会保留此清单。", "Only selected skills are recommended. Switching modes keeps your list.")).Style(s.FontSize(11), s.TextColor(p.Muted), s.Width(s.Fill))
				}
				selectedInit := splitSkillsInput(st.memModalSkills)
				if len(options) > 0 || len(selectedInit) > 8 && manual {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						channelRegion(a, func() string { return st.memModalSkills }, func() {
							selected := splitSkillsInput(st.memModalSkills)
							summary := fmt.Sprintf(t("已发现 %d 项", "%d discovered"), len(options))
							if manual {
								summary = fmt.Sprintf(t("已指定 %d 项", "%d selected"), len(selected))
							}
							ui.Text(summary).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1))
						})
						if !manual || len(options) > 8 || len(selectedInit) > 8 {
							label := t("展开技能", "Show skills")
							if st.memSkillsOpen {
								label = t("收起技能", "Hide skills")
							}
							ui.Button(label).Style(s.Height(24)).OnClick(func() {
								st.memSkillsOpen = !st.memSkillsOpen
							})
						}
						ui.Button(t("刷新", "Refresh")).Style(s.Height(24)).OnClick(func() {
							a.resetMemberSkillDiscovery(st)
							a.ensureMemberSkillList(st)
						})
					})
					if !st.memSkillsOpen && (!manual || len(options) > 8 || len(selectedInit) > 8) {
						return
					}
					if len(options) > 8 {
						ui.TextInput(bindUI(&st.memSkillSearch)).Placeholder(t("搜索技能名称或说明", "Search skill names or descriptions")).Style(s.Width(s.Fill))
					}
				}
				if manual {
					channelRegion(a, func() string { return st.memModalSkills }, func() {
						selected := splitSkillsInput(st.memModalSkills)
						ui.Column().Style(s.Width(s.Fill), s.Padding(4, 6), s.Gap(4), s.Radius(9), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
							if len(selected) == 0 {
								ui.Text(t("尚未选择技能", "No skills selected")).
									Style(s.FontSize(9.5), s.TextColor(p.Faint), s.Padding(1, 2))
								return
							}
							ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4), s.Align(s.Center)).Children(func() {
								for i, name := range selected {
									idx, label := i, name
									ui.Row().Style(s.Height(20), s.Padding(0, 5), s.Gap(3), s.Radius(10), s.Background(p.Chip), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center)).Children(func() {
										ui.Text(label).Style(s.Font(homeMonoFont), s.FontSize(9), s.TextColor(p.Ink), s.SingleLine(true))
										del := ui.ButtonBase().Key(fmt.Sprintf("mem-skill-del:%d:%s", idx, label)).
											Style(s.Height(14), s.Width(14), s.Padding(0, 0), s.Radius(7)).
											Label(t("移除 ", "Remove ") + label)
										del.Style(s.Hover(s.Background(hexaAlpha(p.Red, 0.12))))
										del.Style(s.Align(s.Center), s.Justify(s.Center))
										del.Children(func() {
											ui.Text("×").Style(s.FontSize(9.5), s.TextColor(p.Faint))
										})
										del.OnClick(func() {
											toggleMemberSkill(st, label)
										})
									})
								}
							})
						})
					})
				}
				switch {
				case st.memModalSkillsLoading && len(options) == 0:
					ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(9), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center)).Children(func() {
						ui.Text(t("正在读取当前环境可用的技能…", "Loading skills available in this environment…")).
							Style(s.FontSize(9.5), s.TextColor(p.Muted), s.MaxLines(2))
					})
				case st.memModalSkillsErr != "" && len(options) == 0:
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Padding(6, 9), s.Radius(9), s.Background(hexaAlpha(p.Red, 0.06)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Red, 0.25)), s.Align(s.Center)).Children(func() {
						ui.Text(t("读取技能失败：", "Failed to load skills: ")+st.memModalSkillsErr).
							Style(s.FontSize(9.5), s.TextColor(p.Red), s.Grow(1), s.MinWidth(0), s.MaxLines(2), s.Ellipsis("…"))
						ui.Button(t("重试", "Retry")).Style(s.FontSize(9)).OnClick(func() {
							a.resetMemberSkillDiscovery(st)
							a.ensureMemberSkillList(st)
						})
					})
				case len(options) == 0:
					ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(9), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center)).Children(func() {
						ui.Text(t("当前环境未发现可用技能", "No skills found in this environment")).
							Style(s.FontSize(9.5), s.TextColor(p.Muted), s.MaxLines(2))
					})
				default:
					if st.memModalSkillsErr != "" {
						ui.Row().Style(s.Width(s.Fill), s.Padding(5, 8), s.Radius(8), s.Background(hexaAlpha(p.Amber, 0.10)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Amber, 0.25)), s.Align(s.Center)).Children(func() {
							ui.Text(t("刷新技能列表失败，当前显示上次结果", "Could not refresh skills; showing the last result")).
								Style(s.FontSize(9), s.TextColor(p.Amber), s.Grow(1), s.MinWidth(0), s.MaxLines(2))
						})
					}
					type skillFilterKey struct {
						query, skills string
					}
					channelRegion(a, func() skillFilterKey {
						return skillFilterKey{strings.TrimSpace(st.memSkillSearch), st.memModalSkills}
					}, func() {
						query := strings.TrimSpace(st.memSkillSearch)
						ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4), s.Align(s.Center)).Children(func() {
							for _, opt := range options {
								sk := opt
								if !strings.Contains(strings.ToLower(sk.Name+" "+sk.Description), strings.ToLower(query)) {
									continue
								}
								if !manual {
									ui.Text(sk.Name).Style(s.Font(homeMonoFont), s.FontSize(10.5), s.TextColor(p.Ink), s.Padding(4, 7), s.Radius(7), s.Background(p.Chip)).Tooltip(sk.Description)
									continue
								}
								picked := memberSkillSelected(st, sk.Name)
								label := sk.Name
								if picked {
									label = "✓ " + sk.Name
								}
								btn := ui.ButtonBase().Key("mem-skill-opt:"+sk.Name).
									Style(s.Height(22), s.Padding(0, 8), s.Radius(11)).
									Label(t("技能：", "Skill: ") + sk.Name)
								if sk.Description != "" {
									btn.Tooltip(sk.Description)
								}
								if picked {
									btn.Style(s.Background(hexaAlpha(p.Brand, 0.12)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Brand, 0.5)))
								} else {
									btn.Style(s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline))
									btn.Style(s.Hover(s.Background(p.ChipHover)))
								}
								btn.Children(func() {
									color := p.Ink
									if picked {
										color = p.Brand
									}
									ui.Text(label).Style(s.Font(homeMonoFont), s.FontSize(9.5), s.TextColor(color), s.SingleLine(true))
								})
								btn.OnClick(func() {
									toggleMemberSkill(st, sk.Name)
								})
							}
						})
					})
				}
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(7), s.Padding(10, 12), s.Radius(9), s.Background(p.DrawerWell)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("协作能力", "Collaboration")).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1))
				ui.Text(t("系统管理", "System managed")).Style(s.FontSize(11), s.TextColor(p.Muted))
			})
			for _, cap := range []string{
				t("共享聊天记录", "Shared chat history"),
				t("共享事实与证据", "Shared facts and evidence"),
				t("跨机器文件交换", "Cross-machine file exchange"),
				t("成员发现与任务分派", "Member discovery and task dispatch"),
				t("重复任务检测", "Duplicate task detection"),
			} {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Icon(Chrome("check")).Style(s.Width(12), s.Height(12), s.TextColor(p.Green), s.NoShrink(true))
					ui.Text(cap).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0))
				})
			}
		})
		watchUI(func() bool { return st.memAdvancedOpen }, func(open bool) {
			summary := t("可选", "Optional")
			if strings.TrimSpace(st.memModalPersona) != "" {
				summary = t("已配置补充指令", "Instructions saved")
			}
			a.channelDisclosure("gear", t("高级设置", "Advanced settings"), summary, &st.memAdvancedOpen)
			if open {
				ui.Text(t("补充指令 · 仅提供给本成员", "Additional instructions · this member only")).Style(s.FontSize(11), s.TextColor(p.Muted))
				ui.TextArea(bindUI(&st.memModalPersona)).Placeholder(t("例如：列出原始证据，注明还未验证的推测。", "Example: Cite evidence and mark unverified assumptions.")).Style(s.Width(s.Fill), s.Height(96), s.FontSize(12))
				ui.Text(t("保留原有自定义内容。分派和接力遵循群聊规则，无需填写 @ 成员。", "Existing instructions are preserved. Group rules govern handoffs. No mentions needed.")).Style(s.Width(s.Fill), s.FontSize(11), s.TextColor(p.Muted))
			}
		})
	})
}

func (a *App) memberModalTabs(st *channelsState) {
	c := ui.Current()
	p := a.palette
	w := c.Size().Peek().Width
	compact := w < 490
	gap := float32(20)
	if compact {
		gap = 10
	}
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(gap), s.Padding(0, 20)).Children(func() {
		tabs := []struct{ icon, label string }{
			{"folder", t("环境与 Agent", "Environment & Agent")},
			{"user", t("成员属性", "Member profile")},
			{"sparkles", t("职责与技能", "Role & skills")},
		}
		for i, item := range tabs {
			label := item.label
			active := st.memModalTab == i
			tab := ui.Column().Key(fmt.Sprintf("mem-tab:%d", i)).Label(label).Style(s.MinWidth(0), s.Height(38))
			color := p.Muted
			if active {
				color = p.Ink
			}
			tab.Children(func() {
				ui.Row().Style(s.Height(36), s.Align(s.Center), s.Gap(6)).Children(func() {
					if !compact {
						ui.Icon(Chrome(item.icon)).Style(s.Width(14), s.Height(14), s.TextColor(color), s.NoShrink(true))
					}
					ui.Text(label).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(color), s.SingleLine(true), s.Ellipsis("…"))
				})
				if active {
					ui.Box().Style(s.Width(s.Fill), s.Height(2), s.Radius(1), s.Background(p.Brand))
				}
			})
			tab.OnClick(func() {
				if !active {
					st.memModalTab = i
					st.memModalProjectPopover = false
				}
			})
		}
	})
}

func (st *channelsState) memberModalScroll(tab int) *ui.ScrollState {
	if st.memModalScroll == nil {
		st.memModalScroll = map[int]*ui.ScrollState{}
	}
	scroll := st.memModalScroll[tab]
	if scroll == nil {
		scroll = ui.NewScrollState()
		st.memModalScroll[tab] = scroll
	}
	return scroll
}

func memberAgentInstallsKey(installs map[string]string) string {
	var b strings.Builder
	kinds := make([]string, 0, len(installs))
	for kind := range installs {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		fmt.Fprintf(&b, "%s=%s;", kind, installs[kind])
	}
	return b.String()
}

// Only the form scrolls. The member and the pending changes stay in view.
func (a *App) channelMemberModal(open *ui.Signal[bool], panel ui.Element) {
	c := ui.Current()
	st := a.channels
	p := a.palette
	closeModal := func() {
		st.memModalOpen = false
		a.resetMemberAgentDiscovery(st)
		a.resetMemberSkillDiscovery(st)
		open.Set(false)
	}
	sz := c.Size().Peek()
	w, h := sz.Width, sz.Height
	modalW := min(float32(708), max(float32(300), w-40))
	modalH := min(float32(604), max(float32(340), h-40))
	compact := modalW < 610 && st.memModalEditID != ""

	panel.Children(func() {
		ui.Column().Style(s.Width(modalW), s.Height(modalH), s.Gap(0), s.Background(p.Surface)).Children(func() {
			a.memberModalHeader(st, closeModal, compact)
			watchUI(func() int { return st.memModalTab }, func(activeTab int) {
				a.memberModalTabs(st)
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))
				watchUI(func() string { return st.memModalProfileID + "\x00" + st.memModalEditID }, func(string) {
					if st.memModalProfileID != "" && st.memModalEditID != "" {
						ui.Row().Key("mem-profile-bar").Style(s.Width(s.Fill), s.Padding(7, 16), s.Gap(8), s.Align(s.Center), s.Background(hexaAlpha(p.Brand, 0.06))).Children(func() {
							ui.Text(t("同步自全局档案", "Synced from global profile")).Style(s.FontSize(10.5), s.FontWeight(600), s.TextColor(p.Brand), s.Grow(1))
							ui.Button(t("同步回档案", "Push to profile")).Style(s.Height(22), s.FontSize(10)).OnClick(func() {
								if st.store == nil {
									return
								}
								prof, err := st.store.GetMemberProfile(st.memModalProfileID)
								if err != nil {
									st.memModalErr = err.Error()
									return
								}
								prof.Name = strings.TrimSpace(st.memModalDisplay)
								if prof.Name == "" {
									prof.Name = st.memModalHandle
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
								if _, err := st.store.UpdateMemberProfile(prof); err != nil {
									st.memModalErr = err.Error()
									return
								}
								a.refreshChannelsCache(st.memModalChannelID, st.activeTopicID)
							})
							ui.Button(t("解除同步", "Detach")).Style(s.Height(22), s.FontSize(10)).OnClick(func() {
								st.memModalProfileID = ""
							})
						})
					}
				})
				watchUI(func() string { return st.memModalReuseNotice }, func(notice string) {
					if notice != "" {
						ui.Row().Style(s.Width(s.Fill), s.Padding(7, 16), s.Gap(6), s.Align(s.Center), s.Background(hexaAlpha(p.Brand, 0.07))).Children(func() {
							ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(p.Brand), s.NoShrink(true))
							ui.Text(notice).Style(s.FontSize(10), s.TextColor(p.Brand), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
						})
					}
				})

				ui.ScrollView().Key(fmt.Sprintf("mem-tab-scroll:%d", activeTab)).TrackScroll(st.memberModalScroll(activeTab)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(18, 20), s.Gap(18)).Children(func() {
						switch activeTab {
						case 1:
							a.memberModalIdentityCard(st)
						case 2:
							a.memberModalDutiesCard(st)
						default:
							if st.memModalEditID == "" {
								ui.Column().Key("mem-quick-name").Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
									memberSectionTitle(p, t("成员名称", "Member name"), func() {
										ui.Text(t("必填 · 留空 @标识 自动生成", "Required · @handle auto-generated")).Style(s.FontSize(10.5), s.TextColor(p.Muted))
									})
									ui.TextInput(bindUI(&st.memModalDisplay)).Placeholder(t("例如：BUG排查 / 开发主力 / Mac", "e.g. Investigator / Dev / Mac")).AutoFocus().Style(s.Width(s.Fill))
								})
								a.channelDockDivider()
							}
							a.memberModalEnvCard(st)
							a.channelDockDivider()
							type agentCardKey struct {
								remote, agent, err, host, notice, installs string
								loading                                    bool
							}
							channelRegion(a, func() agentCardKey {
								return agentCardKey{
									remote:   strings.TrimSpace(st.memModalRemote),
									agent:    st.memModalAgent,
									loading:  st.memModalAgentsLoading,
									err:      st.memModalAgentsErr,
									host:     st.memModalAgentsHost,
									notice:   st.memModalAgentNotice,
									installs: memberAgentInstallsKey(st.memModalAgentInstalls),
								}
							}, func() {
								a.memberModalAgentCard(st, modalW)
							})
							type optCardKey struct {
								remote, workDir, agent, model, thought, mode string
								autoApprove, billionContext, optLoaded       bool
								compactPercent                               int
								optID, optErr                                string
								optAt                                        int64
								optConfig, optModes                          int
								biliGen                                      int
							}
							channelRegion(a, func() optCardKey {
								return optCardKey{
									remote:         strings.TrimSpace(st.memModalRemote),
									workDir:        strings.TrimSpace(st.memModalWorkDir),
									agent:          st.memModalAgent,
									model:          st.memModalModel,
									thought:        st.memModalThought,
									mode:           st.memModalMode,
									autoApprove:    st.memModalAutoApprove,
									billionContext: st.memModalBillionContext,
									compactPercent: st.memModalCompactPercent,
									optID:          st.memberOptions.id,
									optErr:         st.memberOptions.err,
									optLoaded:      st.memberOptions.loaded,
									optAt:          st.memberOptions.catalog.At,
									optConfig:      len(st.memberOptions.catalog.Config),
									optModes:       len(st.memberOptions.catalog.Modes),
									biliGen:        a.biliGen,
								}
							}, func() {
								a.memberOptionsSection(st, modalW)
							})
							if st.memModalEditID == "" {
								a.channelDockDivider()
								ui.Column().Key("mem-quick-role").Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
									memberSectionTitle(p, t("成员职责", "Member responsibilities"), func() {
										ui.Text(t("技能默认自动发现", "Skills auto-discovered")).Style(s.FontSize(10.5), s.TextColor(p.Muted))
									})
									ui.TextArea(bindUI(&st.memModalRole)).
										Placeholder(t("例如：负责客伴 BUG 排查、线上日志查询、数据核验及业务原因分析", "e.g. Bug triage, production log queries, data verification")).Style(s.Height(58), s.FontSize(12), s.Width(s.Fill))

								})
							}
						}
					})
				})
			})
			watchUI(func() string { return st.memModalErr }, func(errText string) {
				if errText != "" {
					ui.Row().Style(s.Width(s.Fill), s.Padding(8, 16), s.Background(hexaAlpha(p.Red, 0.06))).Children(func() {
						ui.Text(errText).Style(s.FontSize(10.5), s.TextColor(p.Red), s.MaxLines(2))
					})
				}
			})

			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))
			ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Wrap(true), s.Padding(12, 20), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Wrap(true), s.Gap(10), s.Align(s.Center)).Children(func() {
					ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
						a.switchControl(&st.memModalEnabled, a.notifyChannelsUI)
						ui.Text(t("启用成员", "Enabled")).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.Ink))
					})
				})
				ui.Row().Style(s.Grow(1), s.Gap(8), s.Justify(s.End), s.Align(s.Center)).Children(func() {
					ui.Button(t("重置", "Reset")).Style(s.FontSize(11)).Tooltip(t("恢复为已保存的成员配置", "Restore the saved member settings")).OnClick(func() {
						if st.memModalEditID != "" {
							if m, err := st.store.GetMember(st.memModalEditID); err == nil {
								a.openEditMemberModal(m)
								return
							}
						}
						a.openAddMemberModal(st.memModalChannelID)
					})
					ui.Button(t("取消", "Cancel")).Style(s.FontSize(11)).OnClick(func() {
						closeModal()
					})
					watchUI(func() bool { return st.avatarLoading }, func(loading bool) {
						saveLabel := t("添加成员", "Add member")
						if st.memModalEditID != "" {
							saveLabel = t("保存更新", "Save changes")
						}
						if loading {
							saveLabel = t("处理头像中…", "Loading photo…")
						}
						ui.PrimaryButton(saveLabel).Disabled(loading).Style(s.FontSize(11)).OnClick(func() {
							if a.commitMemberModal() {
								closeModal()
							}
						})
					})
				})
			})
		})
	})
}
