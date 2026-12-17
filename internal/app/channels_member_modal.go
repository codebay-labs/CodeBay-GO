package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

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
	st.memModalAgent = src.AgentKind
	st.memModalModel = src.Model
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
	st.memModalEnabled = src.Enabled
	st.memModalProjectPopover = false
	st.memModalErr = ""
	if strings.TrimSpace(srcChannelName) == "" {
		srcChannelName = t("其他频道", "another channel")
	} else {
		srcChannelName = "#" + srcChannelName
	}
	st.memModalReuseNotice = fmt.Sprintf(
		t("已复用 %s · @%s 的配置；保存后成为当前频道的独立成员，会话独立。",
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

func memberSectionTitle(c *ui.Context, p Palette, title string, trailing func()) {
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(title)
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

// The avatar follows the draft engine. Session actions still target the saved member.
func (a *App) memberModalHeader(c *ui.Context, st *channelsState, closeModal func(), compact bool) {
	p := a.palette
	ch, m, editing := a.memberModalEditing(st)
	title := t("添加成员", "Add member")
	if editing {
		title = t("编辑成员", "Edit member")
	}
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
	actions := func() {
		if editing {
			a.memberModalActions(c, st, ch, m, closeModal)
		} else {
			ui.PopoverMenuButton(c, t("复用已有成员", "Reuse member"), func(menu *ui.Menu) {
				menu.MaxWidth(320)
				count := 0
				for _, ch := range a.channels.list {
					for _, mem := range ch.Members {
						label := fmt.Sprintf("#%s · %s (@%s)", ch.Name, mem.Label(), mem.Handle)
						if menu.Item(label).ID("mem-reuse:" + mem.ID).Chosen() {
							a.openMemberReuseModal(st.memModalChannelID, mem)
						}
						count++
					}
				}
				if count == 0 {
					menu.Item(t("暂无可复用成员", "No members to reuse")).Disabled(true)
				}
			})
		}
	}
	ui.Column(c).FillWidth().Shrink(0).Gap(10).Padding(14, 20, 8, 20).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			a.memberAgentAvatar(c, st.memModalAgent, 42, st.memModalEnabled)
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, title).FontSize(14).Bold().TextColor(p.Ink).SingleLine()
					if editing && ch.LeadMemberID == m.ID {
						ui.Row(c).Height(18).Padding(0, 6).Radius(5).Background(hexaAlpha(p.Brand, 0.11)).AlignItems(ui.Center).Children(func() {
							ui.Text(c, t("主理", "Lead")).FontSize(10).FontWeight(500).TextColor(p.Brand)
						})
					}
					if editing {
						rt := channels.MemberRuntime{State: channels.MemberIdle}
						if id := a.memberModalTopicID(st, ch); id != "" && st.hub != nil {
							rt = st.hub.MemberStatus(ch.ID, id, m.ID)
						}
						label, _ := memberStateBadge(rt.State, p)
						if !st.memModalEnabled {
							label = t("已停用", "Disabled")
						} else if rt.Queued > 0 {
							label = fmt.Sprintf(t("%s · 队列 %d", "%s · queued %d"), label, rt.Queued)
						}
						ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(memberStateColor(rt.State, st.memModalEnabled, p))
						ui.Text(c, label).FontSize(11).TextColor(p.Muted).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(label)
					}
				})
				ui.Text(c, subtitle).FillWidth().FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").Tooltip(subtitle)
			})
			if !compact {
				actions()
			}
			a.iconButton(c, "x", t("关闭", "Close"), closeModal)
		})
		if compact {
			ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(actions)
		}
	})
}

func (a *App) memberModalActions(c *ui.Context, st *channelsState, ch channels.Channel, m channels.Member, closeModal func()) {
	if ui.Button(c, t("发消息", "Message")).FontSize(11.5).Clicked() {
		if topicID := a.memberModalTopicID(st, ch); topicID != "" {
			a.addChannelDraftMention(topicID, m.ID)
		}
		closeModal()
	}
	ui.PopoverMenuButton(c, t("复制到…", "Copy…"), func(menu *ui.Menu) {
		menu.MaxWidth(300)
		if menu.Item(t("当前频道副本", "Duplicate in this channel")).ID("mem-copy:same").Chosen() {
			a.openMemberReuseModal(ch.ID, m)
		}
		menu.Separator()
		for _, target := range a.channels.list {
			if target.ID == ch.ID {
				continue
			}
			label := fmt.Sprintf(t("复制到 #%s", "Copy to #%s"), target.Name)
			if menu.Item(label).ID("mem-copy:" + target.ID).Chosen() {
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
			}
		}
	})
	ui.PopoverMenuButton(c, t("更多操作", "More"), func(menu *ui.Menu) {
		menu.MaxWidth(260)
		if menu.Item(t("重置当前话题会话", "Reset session in this topic")).ID("mem-more:reset").Chosen() {
			if topicID := a.memberModalTopicID(st, ch); topicID != "" && st.hub != nil {
				_ = st.hub.ResetTopicMember(ch.ID, topicID, m.ID)
			}
		}
		menu.Separator()
		if menu.Item(t("移除成员", "Remove member")).ID("mem-more:remove").Chosen() {
			a.deleteChannelMember(ch.ID, m.ID)
			closeModal()
		}
	})
}

func (a *App) memberModalWorkspace(c *ui.Context, st *channelsState) {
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
	btn := ui.Row(c.Key("mem-all-projects")).Height(26).MaxWidthPercent(48).Padding(0, 8).Gap(6).Radius(6).AlignItems(ui.Center).Label(t("选择工作区", "Choose workspace")).Tooltip(label)
	btn.Background(p.Raised)
	if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Icon(c, Chrome("folder")).Size(13, 13).TextColor(p.Muted).Shrink(0)
		ui.Text(c, label).FontSize(11.5).TextColor(p.Ink).MinWidth(0).SingleLine().Ellipsis("…")
		ui.Icon(c, Chrome("chevron-down")).Size(12, 12).TextColor(p.Muted).Shrink(0)
	})
	if btn.Clicked() {
		st.memModalProjectPopover = !st.memModalProjectPopover
	}
	ui.Popover(c, btn, &st.memModalProjectPopover, func() {
		w, _ := c.Size()
		ui.Column(c).Width(min(float32(360), max(260, w-56))).Padding(4).Children(func() {
			ui.Scroll(c).MaxHeight(260).Children(func() {
				for _, pr := range a.projectList {
					item := ui.Column(c.Key("mem-ws:"+pr.ID)).FillWidth().Padding(7, 9).Gap(3).Radius(6).Label(pr.Name).Tooltip(pr.Path)
					if selected(pr) {
						item.Background(p.SelectedRow)
					} else if item.Hovered() {
						item.Background(p.Hover)
					}
					item.Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, pr.Name).FontSize(12).FontWeight(500).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							host, tint := t("本地", "Local"), p.Green
							if pr.Remote != "" {
								host, tint = pr.Remote, p.Brand
							}
							ui.Text(c, host).FontSize(10.5).TextColor(tint).MaxWidthPercent(42).SingleLine().Ellipsis("…")
						})
						ui.Text(c, pr.Path).Font(homeMonoFont).FontSize(10).TextColor(p.Muted).FillWidth().SingleLine().Ellipsis("…")
					})
					if item.Clicked() {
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
					}
				}
			})
		})
	})
}

func (a *App) memberModalEnvCard(c *ui.Context, st *channelsState) {
	p := a.palette
	ui.Column(c.Key("mem-sec-env")).FillWidth().Gap(10).Children(func() {
		memberSectionTitle(c, p, t("工作环境与项目目录", "Environment & project directory"), func() { a.memberModalWorkspace(c, st) })
		w, _ := c.Size()
		var fields ui.Element
		narrow := w < 510
		if narrow {
			fields = ui.Column(c).FillWidth().Gap(9)
		} else {
			fields = ui.Row(c).FillWidth().Gap(12)
		}
		fields.Children(func() {
			host := ui.Column(c).Gap(5)
			if narrow {
				host.FillWidth()
			} else {
				host.Width(166).Shrink(0)
			}
			host.Children(func() {
				ui.Text(c, t("SSH 主机", "SSH host")).FontSize(11.5).TextColor(p.Muted)
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c, &st.memModalRemote).Placeholder(t("本地", "Local")).Grow(1).MinWidth(0)
					if strings.TrimSpace(st.memModalRemote) != "" {
						if ui.Button(c, t("本地", "Local")).FontSize(10.5).Tooltip(t("切换到本地", "Switch to local")).Clicked() {
							st.memModalRemote = ""
						}
					}
				})
			})
			dir := ui.Column(c).Gap(5).MinWidth(0)
			if narrow {
				dir.FillWidth()
			} else {
				dir.Grow(1)
			}
			dir.Children(func() {
				ui.Text(c, t("项目目录", "Project directory")).FontSize(11.5).TextColor(p.Muted)
				ui.TextInput(c, &st.memModalWorkDir).Placeholder(t("输入项目的绝对路径", "Absolute project path")).FillWidth().Tooltip(st.memModalWorkDir)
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
			Installed map[string]string `json:"installed"`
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
			a.cacheRemoteMemberAgents(key, st.memModalAgentInstalls)
			a.syncMemberAgentSelection(st)
		})
	}()
}

func (a *App) memberModalAgentCard(c *ui.Context, st *channelsState, width float32) {
	p := a.palette
	a.ensureMemberAgentList(st)
	available := a.memberModalAvailableKinds(st)
	allKinds := launch.BuiltinKinds()
	total := len(allKinds)
	hasInstalls := len(st.memModalAgentInstalls) > 0
	ui.Column(c.Key("mem-sec-agent")).FillWidth().Gap(12).Children(func() {
		memberSectionTitle(c, p, t("Agent 执行引擎", "Agent engine"), func() {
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
			ui.Text(c, label).FontSize(11).TextColor(p.Muted).SingleLine()
		})

		if st.memModalAgentNotice != "" {
			ui.Row(c).FillWidth().Padding(6, 9).Radius(9).
				Background(hexaAlpha(p.Amber, 0.10)).Border(1, hexaAlpha(p.Amber, 0.25)).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, st.memModalAgentNotice).FontSize(9.5).TextColor(p.Amber).
					Grow(1).MinWidth(0).MaxLines(2)
			})
		}

		if !hasInstalls && st.memModalAgentsLoading {
			ui.Row(c).FillWidth().Padding(8, 10).Radius(10).Background(p.Raised).
				Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf(t("正在连接 %s 并检测已安装的 Agent CLI…",
					"Connecting to %s and checking installed agent CLIs…"), strings.TrimSpace(st.memModalRemote))).
					FontSize(10).TextColor(p.Muted).MaxLines(2)
			})
		} else if !hasInstalls && st.memModalAgentsErr != "" {
			ui.Row(c).FillWidth().Gap(8).Padding(8, 10).Radius(10).
				Background(hexaAlpha(p.Red, 0.06)).Border(1, hexaAlpha(p.Red, 0.25)).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("无法读取远端可用引擎：", "Failed to read remote engines: ")+st.memModalAgentsErr).
					FontSize(9.5).TextColor(p.Red).Grow(1).MinWidth(0).MaxLines(2).Ellipsis("…")
				if ui.Button(c, t("重试", "Retry")).FontSize(9.5).Clicked() {
					a.resetMemberAgentDiscovery(st)
				}
			})
		} else if !hasInstalls {
			ui.Row(c).FillWidth().Gap(8).Padding(8, 10).Radius(10).Background(p.Raised).
				Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("当前环境未检测到可用的 Agent CLI，请先安装或配置可执行文件后重试。",
					"No available agent CLI found in this environment. Install or configure one, then retry.")).
					FontSize(9.5).TextColor(p.Muted).Grow(1).MinWidth(0).MaxLines(2)
				if ui.Button(c, t("重试", "Retry")).FontSize(9.5).Clicked() {
					a.resetMemberAgentDiscovery(st)
				}
			})
		} else {
			if st.memModalAgentsErr != "" {
				ui.Row(c).FillWidth().Gap(8).Padding(6, 10).Radius(10).
					Background(hexaAlpha(p.Red, 0.06)).Border(1, hexaAlpha(p.Red, 0.25)).
					AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("刷新远端引擎失败，显示上次检测结果：", "Refresh failed, showing last detected engines: ")+st.memModalAgentsErr).
						FontSize(9.5).TextColor(p.Red).Grow(1).MinWidth(0).MaxLines(2).Ellipsis("…")
					if ui.Button(c, t("重试", "Retry")).FontSize(9.5).Clicked() {
						a.resetMemberAgentDiscovery(st)
					}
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
			ui.Grid(c).FillWidth().Columns(cols).Gap(8).Children(func() {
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
					btn := ui.ButtonBase(c.Key("mem-ag:"+kind)).MinWidth(0).FillWidth().Height(54).Padding(0, 10).Radius(9).Label(ag.Name).Tooltip(ag.Name + " · " + desc)
					ink := p.Ink
					switch {
					case !enabled:
						btn.Disabled(true).DimDisabled(false).Background(p.Raised).Border(1, p.Hairline)
						ink = p.Muted
					case selected:
						btn.Background(hexaAlpha(p.Brand, 0.07)).Border(1.25, p.Brand)
					case btn.Hovered():
						btn.Background(p.Hover).Border(1, p.Edge)
					default:
						btn.Border(1, p.Hairline)
					}
					btn.Children(func() {
						ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
							mark := AgentMark(c, kind, 22, p.Ink).Shrink(0)
							if !enabled {
								mark.Opacity(0.45)
							}
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, ag.Name).FontSize(12).FontWeight(600).TextColor(ink).FillWidth().SingleLine().Ellipsis("…")
								ui.Text(c, desc).FontSize(10.5).TextColor(p.Muted).FillWidth().SingleLine().Ellipsis("…")
							})
							if selected && enabled {
								ui.Icon(c, Chrome("check")).Size(15, 15).TextColor(p.Brand).Shrink(0)
							}
						})
					})
					if enabled && btn.Clicked() {
						if !selected {
							st.memModalModel = ""
							st.memModalMode = ""
						}
						st.memModalAgent = kind
						st.memModalAgentNotice = ""
					}
				}
			})
		}

	})
}

func (a *App) memberModalIdentityCard(c *ui.Context, st *channelsState) {
	p := a.palette
	ui.Column(c.Key("mem-sec-identity")).FillWidth().Gap(12).Children(func() {
		memberSectionTitle(c, p, t("群内身份与工种", "Identity & trade"), nil)
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, t("@ 标识 · 频道内唯一", "@Handle · unique in channel")).
					FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
				ui.TextInput(c, &st.memModalHandle).AutoFocus().
					Placeholder(t("新成员留空时自动生成", "Generated for new members if blank")).FillWidth()
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, t("显示名", "Display name · shown first")).
					FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
				ui.TextInput(c, &st.memModalDisplay).
					Placeholder(t("如 Dev / Mac", "e.g. Dev / Mac")).FillWidth()
			})
		})

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, t("工种 · 决定默认模型与该派什么活", "Trade · default model and what work fits")).
				FontSize(10).TextColor(p.Muted)
			ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
				for _, rk := range a.roleKindChoices() {
					role := rk
					label := role.Label()
					chip := ui.ButtonBase(c.Key("mem-role:"+string(role))).Height(23).Padding(0, 8).Radius(6).Label(label)
					if st.memModalRoleKind == role {
						chip.Background(hexaAlpha(p.Brand, 0.11)).Border(1, hexaAlpha(p.Brand, 0.4))
					} else {
						chip.Background(p.Chip)
						if chip.Hovered() {
							chip.Background(p.ChipHover)
						}
					}
					chip.Children(func() {
						col := p.Muted
						if st.memModalRoleKind == role {
							col = p.Brand
						}
						ui.Text(c, label).FontSize(10).FontWeight(500).TextColor(col).
							MaxWidth(120).SingleLine().Ellipsis("…")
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
			hint := st.memModalRoleKind.DefaultModelHint()
			if hint == "" {
				if channels.NormalizeRoleKind(st.memModalRoleKind) == channels.RoleNone {
					hint = t("通用默认配置：平衡速度与代码理解能力", "General default: balanced speed and code understanding")
				} else {
					hint = t("自定义工种：结合职责和可用技能参与分工", "Custom trade: assigned by responsibilities and available skills")
				}
			}
			ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Background(p.Raised).Border(1, p.Hairline).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("此类活通常用：", "Usually wants: ")+hint).FontSize(10).TextColor(p.Muted).MaxLines(2)
			})
		})

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, t("成员类型", "Member type")).FontSize(11).TextColor(p.Muted)
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				kindCard := func(mk channels.MemberKind, title, desc string) {
					active := st.memModalKind == mk
					tint := p.Green
					switch mk {
					case channels.MemberJudge:
						tint = p.Brand
					case channels.MemberDesign:
						tint = p.Cyan
					}
					btn := ui.ButtonBase(c.Key("mem-kind:"+string(mk))).Padding(7, 8).Radius(9).
						Grow(1).MinWidth(0).Basis(0).Label(title).Tooltip(title + " · " + desc)
					if active {
						btn.Background(hexaAlpha(tint, 0.10)).Border(1, tint)
					} else {
						btn.Background(p.Surface).Border(1, p.Hairline)
						if btn.Hovered() {
							btn.Background(p.Hover)
						}
					}
					btn.Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Row(c).Width(13).Height(13).Radius(7).Shrink(0).
								Border(1.5, func() ui.Color {
									if active {
										return tint
									}
									return p.Faint
								}()).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								if active {
									ui.Box(c).Width(5).Height(5).Radius(3).Background(tint)
								}
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(c, memberKindLabel(mk)).FontSize(11.5).FontWeight(600).TextColor(p.Ink).
									SingleLine().Ellipsis("…")
								ui.Text(c, desc).FontSize(9).TextColor(p.Muted).SingleLine().Ellipsis("…")
							})
						})
					})
					if btn.Clicked() {
						st.memModalKind = mk
					}
				}
				kindCard(channels.MemberExec, t("产能型（在机器上干活）", "Executes on a machine"),
					t("可改代码、跑命令、执行构建", "Edits files, runs commands, builds"))
				kindCard(channels.MemberDesign, t("设计型（文档与方案设计）", "Designs & docs"),
					t("写文档、架构/前端/API 设计", "Docs, architecture, frontend & API design"))
				kindCard(channels.MemberJudge, t("判断型（只读与给意见）", "Judges only"),
					t("只读分析、方案评审，不改仓库", "Read-only analysis and review"))
			})
			tint := p.Green
			hint := t("产能型可改代码、执行命令与构建，受底部「自动审批工具调用」开关约束。",
				"Executes: edits files, runs commands and builds, governed by the Auto-approve switch below.")
			switch st.memModalKind {
			case channels.MemberJudge:
				tint = p.Brand
				hint = t("判断型默认采用只读分析策略，不改文件、不执行命令；建议关闭底部「自动审批工具调用」。",
					"Judges: read-only analysis, no edits or commands; turning off Auto-approve below is recommended.")
			case channels.MemberDesign:
				tint = p.Cyan
				hint = t("设计型负责文档、架构/前端/API 设计等方案产出，可写文档与设计稿；不执行编译测试或改业务代码，落地请 @ 产能型成员。",
					"Designs: writes docs and architecture, frontend or API design proposals; no builds or business-code edits, hand implementation to an executing member.")
			}
			ui.Row(c).FillWidth().Padding(6, 8).Radius(8).
				Background(hexaAlpha(tint, 0.07)).Border(1, hexaAlpha(tint, 0.22)).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, hint).FontSize(10.5).TextColor(p.Muted).Grow(1).MinWidth(0).MaxLines(4)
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

func (a *App) memberModalDutiesCard(c *ui.Context, st *channelsState) {
	p := a.palette
	ui.Column(c.Key("mem-sec-duties")).FillWidth().Gap(12).Children(func() {
		memberSectionTitle(c, p, t("成员职责", "Member responsibilities"), nil)
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Text(c, t("描述负责的工作和范围，其他成员会据此分工。", "Describe the scope of this member’s work to guide assignments.")).
				FontSize(10).TextColor(p.Muted)
			ui.TextArea(c, &st.memModalRole).Height(62).FontSize(12).FillWidth().
				Placeholder(t("例如：负责编写与重构代码 / 负责本机编译验证与查测试库",
					"e.g. Implement code / Local build verification & DB queries"))
		})

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			memberSectionTitle(c, p, t("技能来源", "Skill source"), nil)
			ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
				for _, mode := range []channels.SkillMode{channels.SkillAuto, channels.SkillManual, channels.SkillOff} {
					label := skillModeLabel(mode)
					btn := ui.ButtonBase(c.Key("mode:"+string(mode))).Height(29).Padding(0, 10).Radius(7).Label(label)
					color := p.Muted
					if st.memSkillMode == mode {
						color = p.Brand
						btn.Background(hexaAlpha(p.Brand, 0.1)).Border(1, hexaAlpha(p.Brand, 0.32))
					} else if btn.Hovered() {
						btn.Background(p.Hover)
					} else {
						btn.Background(p.Raised)
					}
					btn.Children(func() { ui.Text(c, label).FontSize(12).TextColor(color) })
					if btn.Clicked() {
						st.memSkillMode = mode
						st.memSkillsOpen = mode == channels.SkillManual
						st.memSkillSearch = ""
					}
				}
			})
			if st.memSkillMode == channels.SkillOff {
				ui.Text(c, t("频道不推荐该成员的技能。Agent 自身的工具和权限不变。", "Channel recommendations are off. Agent tools and permissions are unchanged.")).FillWidth().FontSize(11).TextColor(p.Muted)
				return
			}
			a.ensureMemberSkillList(st)
			selected := splitSkillsInput(st.memModalSkills)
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
				ui.Text(c, t("合并 Agent 上报的技能和工作环境扫描结果，过滤常用内置命令。", "Combines agent skills with workspace discoveries and filters common built-in commands.")).FillWidth().FontSize(11).TextColor(p.Muted)
			} else {
				ui.Text(c, t("只推荐选中的技能。切换模式会保留此清单。", "Only selected skills are recommended. Switching modes keeps your list.")).FontSize(11).TextColor(p.Muted).FillWidth()
			}
			if len(options) > 0 || len(selected) > 8 && manual {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					summary := fmt.Sprintf(t("已发现 %d 项", "%d discovered"), len(options))
					if manual {
						summary = fmt.Sprintf(t("已指定 %d 项", "%d selected"), len(selected))
					}
					ui.Text(c, summary).FontSize(11).TextColor(p.Muted).Grow(1)
					if !manual || len(options) > 8 || len(selected) > 8 {
						label := t("展开技能", "Show skills")
						if st.memSkillsOpen {
							label = t("收起技能", "Hide skills")
						}
						if ui.Button(c, label).Height(24).Clicked() {
							st.memSkillsOpen = !st.memSkillsOpen
						}
					}
					if ui.Button(c, t("刷新", "Refresh")).Height(24).Clicked() {
						a.resetMemberSkillDiscovery(st)
						a.ensureMemberSkillList(st)
					}
				})
				if !st.memSkillsOpen && (!manual || len(options) > 8 || len(selected) > 8) {
					return
				}
				if len(options) > 8 {
					ui.TextInput(c, &st.memSkillSearch).FillWidth().Placeholder(t("搜索技能名称或说明", "Search skill names or descriptions"))
				}
			}
			if manual {
				ui.Column(c).FillWidth().Padding(4, 6).Gap(4).Radius(9).Background(p.Surface).
					Border(1, p.Hairline).Children(func() {
					if len(selected) == 0 {
						ui.Text(c, t("尚未选择技能", "No skills selected")).
							FontSize(9.5).TextColor(p.Faint).Padding(1, 2)
						return
					}
					ui.Row(c).FillWidth().Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
						for i, name := range selected {
							idx, label := i, name
							ui.Row(c).Height(20).Padding(0, 5).Gap(3).Radius(10).Background(p.Chip).
								Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
								ui.Text(c, label).Font(homeMonoFont).FontSize(9).TextColor(p.Ink).SingleLine()
								del := ui.ButtonBase(c.Key(fmt.Sprintf("mem-skill-del:%d:%s", idx, label))).
									Height(14).Width(14).Padding(0, 0).Radius(7).
									Label(t("移除 ", "Remove ") + label)
								if del.Hovered() {
									del.Background(hexaAlpha(p.Red, 0.12))
								}
								del.AlignItems(ui.Center).Justify(ui.Center)
								del.Children(func() {
									ui.Text(c, "×").FontSize(9.5).TextColor(p.Faint)
								})
								if del.Clicked() {
									toggleMemberSkill(st, label)
								}
							})
						}
					})
				})
			}
			switch {
			case st.memModalSkillsLoading && len(options) == 0:
				ui.Row(c).FillWidth().Padding(6, 9).Radius(9).Background(p.Raised).
					Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("正在读取当前环境可用的技能…", "Loading skills available in this environment…")).
						FontSize(9.5).TextColor(p.Muted).MaxLines(2)
				})
			case st.memModalSkillsErr != "" && len(options) == 0:
				ui.Row(c).FillWidth().Gap(8).Padding(6, 9).Radius(9).
					Background(hexaAlpha(p.Red, 0.06)).Border(1, hexaAlpha(p.Red, 0.25)).
					AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("读取技能失败：", "Failed to load skills: ")+st.memModalSkillsErr).
						FontSize(9.5).TextColor(p.Red).Grow(1).MinWidth(0).MaxLines(2).Ellipsis("…")
					if ui.Button(c, t("重试", "Retry")).FontSize(9).Clicked() {
						a.resetMemberSkillDiscovery(st)
						a.ensureMemberSkillList(st)
					}
				})
			case len(options) == 0:
				ui.Row(c).FillWidth().Padding(6, 9).Radius(9).Background(p.Raised).
					Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("当前环境未发现可用技能", "No skills found in this environment")).
						FontSize(9.5).TextColor(p.Muted).MaxLines(2)
				})
			default:
				if st.memModalSkillsErr != "" {
					ui.Row(c).FillWidth().Padding(5, 8).Radius(8).
						Background(hexaAlpha(p.Amber, 0.10)).Border(1, hexaAlpha(p.Amber, 0.25)).
						AlignItems(ui.Center).Children(func() {
						ui.Text(c, t("刷新技能列表失败，当前显示上次结果", "Could not refresh skills; showing the last result")).
							FontSize(9).TextColor(p.Amber).Grow(1).MinWidth(0).MaxLines(2)
					})
				}
				ui.Row(c).FillWidth().Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
					for _, opt := range options {
						sk := opt
						if q := strings.ToLower(strings.TrimSpace(st.memSkillSearch)); q != "" && !strings.Contains(strings.ToLower(sk.Name+" "+sk.Description), q) {
							continue
						}
						if !manual {
							ui.Text(c, sk.Name).Font(homeMonoFont).FontSize(10.5).TextColor(p.Ink).Padding(4, 7).Radius(7).Background(p.Chip).Tooltip(sk.Description)
							continue
						}
						picked := memberSkillSelected(st, sk.Name)
						label := sk.Name
						if picked {
							label = "✓ " + sk.Name
						}
						btn := ui.ButtonBase(c.Key("mem-skill-opt:"+sk.Name)).
							Height(22).Padding(0, 8).Radius(11).
							Label(t("技能：", "Skill: ") + sk.Name)
						if sk.Description != "" {
							btn.Tooltip(sk.Description)
						}
						if picked {
							btn.Background(hexaAlpha(p.Brand, 0.12)).
								Border(1, hexaAlpha(p.Brand, 0.5))
						} else {
							btn.Background(p.Raised).Border(1, p.Hairline)
							if btn.Hovered() {
								btn.Background(p.ChipHover)
							}
						}
						btn.Children(func() {
							color := p.Ink
							if picked {
								color = p.Brand
							}
							ui.Text(c, label).Font(homeMonoFont).FontSize(9.5).
								TextColor(color).SingleLine()
						})
						if btn.Clicked() {
							toggleMemberSkill(st, sk.Name)
						}
					}
				})
			}
		})

		ui.Column(c).FillWidth().Gap(7).Padding(10, 12).Radius(9).Background(p.DrawerWell).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, t("协作能力", "Collaboration")).FontSize(12).FontWeight(600).TextColor(p.Ink).Grow(1)
				ui.Text(c, t("系统管理", "System managed")).FontSize(11).TextColor(p.Muted)
			})
			for _, cap := range []string{
				t("共享聊天记录", "Shared chat history"),
				t("共享事实与证据", "Shared facts and evidence"),
				t("跨机器文件交换", "Cross-machine file exchange"),
				t("成员发现与任务分派", "Member discovery and task dispatch"),
				t("重复任务检测", "Duplicate task detection"),
			} {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, Chrome("check")).Size(12, 12).TextColor(p.Green).Shrink(0)
					ui.Text(c, cap).FontSize(11).TextColor(p.Muted).Grow(1).MinWidth(0)
				})
			}
		})
		summary := t("可选", "Optional")
		if strings.TrimSpace(st.memModalPersona) != "" {
			summary = t("已配置补充指令", "Instructions saved")
		}
		a.channelDisclosure(c, "gear", t("高级设置", "Advanced settings"), summary, &st.memAdvancedOpen)
		if st.memAdvancedOpen {
			ui.Text(c, t("补充指令 · 仅提供给本成员", "Additional instructions · this member only")).FontSize(11).TextColor(p.Muted)
			ui.TextArea(c, &st.memModalPersona).FillWidth().Height(96).FontSize(12).Placeholder(t("例如：列出原始证据，注明还未验证的推测。", "Example: Cite evidence and mark unverified assumptions."))
			ui.Text(c, t("保留原有自定义内容。分派和接力遵循频道规则，无需填写 @ 成员。", "Existing instructions are preserved. Channel rules govern handoffs. No mentions needed.")).FillWidth().FontSize(11).TextColor(p.Muted)
		}
	})
}

func (a *App) memberModalTabs(c *ui.Context, st *channelsState) {
	p := a.palette
	w, _ := c.Size()
	compact := w < 490
	gap := float32(20)
	if compact {
		gap = 10
	}
	ui.Row(c).FillWidth().Shrink(0).Gap(gap).Padding(0, 20).Children(func() {
		tabs := []struct{ icon, label string }{
			{"folder", t("环境与 Agent", "Environment & Agent")},
			{"user", t("成员属性", "Member profile")},
			{"sparkles", t("职责与技能", "Role & skills")},
		}
		for i, item := range tabs {
			label := item.label
			active := st.memModalTab == i
			tab := ui.Column(c.Key(fmt.Sprintf("mem-tab:%d", i))).Label(label).MinWidth(0).Height(38)
			color := p.Muted
			if active || tab.Hovered() {
				color = p.Ink
			}
			tab.Children(func() {
				ui.Row(c).Height(36).AlignItems(ui.Center).Gap(6).Children(func() {
					if !compact {
						ui.Icon(c, Chrome(item.icon)).Size(14, 14).TextColor(color).Shrink(0)
					}
					ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(color).SingleLine().Ellipsis("…")
				})
				if active {
					ui.Box(c).FillWidth().Height(2).Radius(1).Background(p.Brand)
				}
			})
			if tab.Clicked() && !active {
				st.memModalTab = i
				st.memModalProjectPopover = false
			}
		}
	})
}

// Only the form scrolls. The member and the pending changes stay in view.
func (a *App) channelMemberModal(c *ui.Context, open *bool, panel ui.Element) {
	st := a.channels
	p := a.palette
	closeModal := func() {
		st.memModalOpen = false
		a.resetMemberAgentDiscovery(st)
		a.resetMemberSkillDiscovery(st)
		*open = false
	}
	w, h := c.Size()
	modalW := min(float32(708), max(float32(300), w-40))
	modalH := min(float32(604), max(float32(340), h-40))
	compact := modalW < 610 && st.memModalEditID != ""
	a.ensureMemberAgentList(st)

	panel.Children(func() {
		ui.Column(c).Width(modalW).Height(modalH).Gap(0).Background(p.Surface).Children(func() {
			a.memberModalHeader(c, st, closeModal, compact)
			a.memberModalTabs(c, st)
			ui.Box(c).FillWidth().Height(1).Shrink(0).Background(p.Separator)
			if st.memModalReuseNotice != "" {
				ui.Row(c).FillWidth().Padding(7, 16).Gap(6).AlignItems(ui.Center).
					Background(hexaAlpha(p.Brand, 0.07)).Children(func() {
					ui.Box(c).Width(5).Height(5).Radius(3).Background(p.Brand).Shrink(0)
					ui.Text(c, st.memModalReuseNotice).FontSize(10).TextColor(p.Brand).
						Grow(1).SingleLine().Ellipsis("…")
				})
			}

			ui.Scroll(c.Key(fmt.Sprintf("mem-tab-scroll:%d", st.memModalTab))).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(18, 20).Gap(18).Children(func() {
					switch st.memModalTab {
					case 1:
						a.memberModalIdentityCard(c, st)
					case 2:
						a.memberModalDutiesCard(c, st)
					default:
						if st.memModalEditID == "" {
							ui.Column(c.Key("mem-quick-name")).FillWidth().Gap(5).Children(func() {
								memberSectionTitle(c, p, t("成员名称", "Member name"), func() {
									ui.Text(c, t("必填 · 留空 @标识 自动生成", "Required · @handle auto-generated")).FontSize(10.5).TextColor(p.Muted)
								})
								ui.TextInput(c, &st.memModalDisplay).AutoFocus().Placeholder(t("例如：BUG排查 / 开发主力 / Mac", "e.g. Investigator / Dev / Mac")).FillWidth()
							})
							a.channelDockDivider(c)
						}
						a.memberModalEnvCard(c, st)
						a.channelDockDivider(c)
						a.memberModalAgentCard(c, st, modalW)
						a.memberOptionsSection(c, st, modalW)
						if st.memModalEditID == "" {
							a.channelDockDivider(c)
							ui.Column(c.Key("mem-quick-role")).FillWidth().Gap(5).Children(func() {
								memberSectionTitle(c, p, t("成员职责", "Member responsibilities"), func() {
									ui.Text(c, t("技能默认自动发现", "Skills auto-discovered")).FontSize(10.5).TextColor(p.Muted)
								})
								ui.TextArea(c, &st.memModalRole).Height(58).FontSize(12).FillWidth().
									Placeholder(t("例如：负责客伴 BUG 排查、线上日志查询、数据核验及业务原因分析", "e.g. Bug triage, production log queries, data verification"))
							})
						}
					}
				})
			})
			if st.memModalErr != "" {
				ui.Row(c).FillWidth().Padding(8, 16).Background(hexaAlpha(p.Red, 0.06)).Children(func() {
					ui.Text(c, st.memModalErr).FontSize(10.5).TextColor(p.Red).MaxLines(2)
				})
			}

			ui.Box(c).FillWidth().Height(1).Shrink(0).Background(p.Separator)
			ui.Row(c).FillWidth().Shrink(0).Wrap().Padding(12, 20).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Wrap().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						a.switchControl(c, &st.memModalEnabled)
						ui.Text(c, t("启用成员", "Enabled")).FontSize(11).FontWeight(500).TextColor(p.Ink)
					})
					ui.Box(c).Width(1).Height(14).Background(p.Separator)
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						a.switchControl(c, &st.memModalAutoApprove)
						ui.Text(c, t("自动审批工具调用", "Auto-approve tool calls")).FontSize(11).FontWeight(500).TextColor(p.Ink).Tooltip(t("仅自动选择允许一次。频道禁令仍生效，交互提问仍需回答。", "Approves one-time tool requests only. Rules still apply and interactive questions need a reply."))
						if st.memModalAutoApprove {
							ui.Row(c).Height(16).Padding(0, 5).Radius(4).Background(hexaAlpha(p.Amber, 0.16)).
								AlignItems(ui.Center).Children(func() {
								ui.Text(c, t("单次放行", "Once per call")).FontSize(8.5).FontWeight(600).TextColor(p.Amber)
							})
						}
					})
				})
				ui.Row(c).Grow(1).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
					if ui.Button(c, t("重置", "Reset")).FontSize(11).Tooltip(t("恢复为已保存的成员配置", "Restore the saved member settings")).Clicked() {
						if st.memModalEditID != "" {
							if m, err := st.store.GetMember(st.memModalEditID); err == nil {
								a.openEditMemberModal(m)
								return
							}
						}
						a.openAddMemberModal(st.memModalChannelID)
					}
					if ui.Button(c, t("取消", "Cancel")).FontSize(11).Clicked() {
						closeModal()
					}
					saveLabel := t("添加成员", "Add member")
					if st.memModalEditID != "" {
						saveLabel = t("保存更新", "Save changes")
					}
					if ui.PrimaryButton(c, saveLabel).FontSize(11).Clicked() {
						if a.commitMemberModal() {
							closeModal()
						}
					}
				})
			})
		})
	})
}
