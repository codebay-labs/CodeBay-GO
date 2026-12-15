package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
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
	st.memModalRoleKind = channels.NormalizeRoleKind(src.RoleKind)
	st.memModalRoleCustom = ""
	st.memModalKind = channels.NormalizeMemberKind(src.Kind)
	st.memModalRemote = src.Remote
	st.memModalWorkDir = src.WorkDir
	st.memModalRole = src.Role
	st.memModalPersona = src.Persona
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

func (a *App) memberModalSection(c *ui.Context, key string) ui.Element {
	p := a.palette
	return ui.Column(c.Key(key)).FillWidth().Gap(10).Padding(14).Radius(14).
		Background(p.Surface).Border(1, p.CardEdge).Shadow(0, 1, 3, 0, p.CardShadow)
}

func memberSectionTitle(c *ui.Context, p Palette, step, title string, trailing func()) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Width(18).Height(18).Radius(5).Shrink(0).Background(p.Ink).
			AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, step).FontSize(10).Bold().TextColor(p.OnInk)
		})
		ui.Text(c, title).FontSize(12).Bold().TextColor(p.Ink).SingleLine()
		ui.Spacer(c)
		if trailing != nil {
			trailing()
		}
	})
}

func (a *App) memberModalHeader(c *ui.Context, st *channelsState, closeModal func()) {
	p := a.palette
	title := t("添加成员", "Add member")
	if st.memModalEditID != "" {
		title = t("编辑成员", "Edit member")
	}
	handle := strings.TrimSpace(st.memModalHandle)
	if handle == "" {
		handle = t("handle", "handle")
	}
	display := strings.TrimSpace(st.memModalDisplay)
	if display == "" {
		display = t("未命名", "Unnamed")
	}
	env := t("本地", "Local")
	if remote := strings.TrimSpace(st.memModalRemote); remote != "" {
		env = remote
	}
	agentName := st.memModalAgent
	if ag, err := launch.Builtin(launch.Kind(st.memModalAgent)); err == nil {
		agentName = ag.Name
	}
	dot := p.Faint
	if st.memModalEnabled {
		dot = p.Green
	}

	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(14, 20).
		Background(p.Surface).Children(func() {
		ui.Row(c).Width(34).Height(34).Radius(10).Shrink(0).Background(p.Ink).
			AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if svg := Chrome("user"); svg != nil {
				ui.Icon(c, svg).Size(17, 17).TextColor(p.OnInk)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(16).Bold().TextColor(p.Ink)
				ui.Row(c).Height(22).Padding(0, 8).Gap(4).Radius(11).Background(p.Chip).
					Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Width(6).Height(6).Radius(3).Background(dot).Shrink(0)
					ui.Text(c, "@"+handle).Font(homeMonoFont).FontSize(10.5).TextColor(p.Ink).SingleLine()
					ui.Text(c, "·").FontSize(10).TextColor(p.Faint)
					ui.Text(c, display).FontSize(10.5).TextColor(p.Muted).MaxWidth(90).SingleLine().Ellipsis("…")
					ui.Text(c, "→").FontSize(10).TextColor(p.Faint)
					ui.Text(c, env).Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted).SingleLine()
					ui.Text(c, "/").FontSize(10).TextColor(p.Faint)
					ui.Text(c, agentName).FontSize(10.5).Bold().TextColor(p.Ink).SingleLine()
				})
			})
			ui.Text(c, t("先确定运行工作环境与宿主机，再选择该环境下可用的 Agent 执行引擎与群内协作职责",
				"Pick the work environment and host first, then the engine and collaboration duties in this channel")).
				FontSize(10.5).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
		})
		if st.memModalEditID == "" {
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
		a.iconButton(c, "x", t("关闭", "Close"), closeModal)
	})
}

func (a *App) memberModalEnvCard(c *ui.Context, st *channelsState) {
	p := a.palette
	section := a.memberModalSection(c, "mem-sec-env")
	section.Children(func() {
		envLabel := t("本地执行", "Local")
		envTint := p.Green
		if remote := strings.TrimSpace(st.memModalRemote); remote != "" {
			envLabel = "SSH · " + remote
			envTint = p.Brand
		}
		memberSectionTitle(c, p, "1", t("工作环境与项目目录", "Environment & project directory"), func() {
			ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(10).Shrink(0).
				Background(hexaAlpha(envTint, 0.14)).Border(1, hexaAlpha(envTint, 0.4)).
				AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(5).Height(5).Radius(3).Background(envTint).Shrink(0)
				ui.Text(c, envLabel).Font(homeMonoFont).FontSize(9.5).FontWeight(600).TextColor(envTint).SingleLine()
			})
		})

		if len(a.projectList) > 0 {
			selected := func(pr projects.Project) bool {
				normPath := func(s string) string {
					s = strings.TrimSpace(s)
					if s != "/" {
						s = strings.TrimRight(s, "/")
					}
					return s
				}
				curPath := normPath(st.memModalWorkDir)
				if curPath == "" || curPath != normPath(pr.Path) {
					return false
				}
				return strings.EqualFold(strings.TrimSpace(st.memModalRemote), strings.TrimSpace(pr.Remote))
			}
			pick := func(pr projects.Project) {
				st.memModalRemote = pr.Remote
				st.memModalWorkDir = pr.Path
				if strings.TrimSpace(st.memModalHandle) == "" {
					if pr.Remote != "" {
						st.memModalHandle = "远端-" + pr.Name
					} else {
						st.memModalHandle = "本机-" + pr.Name
					}
				}
			}
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t("快速选择工作区 · 自动关联宿主机与可用引擎", "Quick pick a workspace · fills host and project path")).
						FontSize(10).TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…")
					allBtn := ui.ButtonBase(c.Key("mem-all-projects")).Height(20).Padding(0, 6).Radius(5).
						Label(fmt.Sprintf(t("全部 %d 个", "All %d"), len(a.projectList)))
					allBtn.Background(p.Chip)
					if allBtn.Hovered() {
						allBtn.Background(p.ChipHover)
					}
					allBtn.Children(func() {
						ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
							ui.Text(c, fmt.Sprintf(t("全部 %d 个", "All %d"), len(a.projectList))).
								FontSize(9.5).TextColor(p.Muted)
							if svg := Chrome("chevron-down"); svg != nil {
								ui.Icon(c, svg).Size(9, 9).TextColor(p.Faint)
							}
						})
					})
					if allBtn.Clicked() {
						st.memModalProjectPopover = !st.memModalProjectPopover
					}
					ui.Popover(c, allBtn, &st.memModalProjectPopover, func() {
						ui.Column(c).Width(300).Gap(2).Padding(4).Children(func() {
							ui.Text(c, t("点击一键切换工作环境与宿主机", "Click to switch host and directory")).
								FontSize(9.5).TextColor(p.Faint).Padding(2, 4)
							ui.Scroll(c).MaxHeight(230).Children(func() {
								for _, pr := range a.projectList {
									pr := pr
									item := ui.Column(c).Padding(5, 7).Gap(1).Radius(6).Label(pr.Name)
									switch {
									case selected(pr):
										item.Background(p.SelectedRow)
									case item.Hovered():
										item.Background(p.Hover)
									}
									item.Children(func() {
										ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
											ui.Text(c, pr.Name).FontSize(11).Bold().TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…")
											loc := t("本地", "local")
											tint := p.Green
											if pr.Remote != "" {
												loc = pr.Remote
												tint = p.Brand
											}
											ui.Row(c).Height(16).Padding(0, 5).Radius(4).Shrink(0).
												Background(hexaAlpha(tint, 0.14)).AlignItems(ui.Center).Children(func() {
												ui.Text(c, loc).FontSize(9).FontWeight(500).TextColor(tint)
											})
										})
										ui.Text(c, pr.Path).Font(homeMonoFont).FontSize(9).TextColor(p.Faint).
											SingleLine().Ellipsis("…")
									})
									if item.Clicked() {
										pick(pr)
										st.memModalProjectPopover = false
									}
								}
							})
						})
					})
				})

				quick := a.projectList
				if len(quick) > 4 {
					quick = quick[:4]
				}
				for i := 0; i < len(quick); i += 2 {
					row := ui.Row(c).FillWidth().Gap(6)
					row.Children(func() {
						quickChip := func(pr projects.Project) {
							active := selected(pr)
							tint := p.Green
							if pr.Remote != "" {
								tint = p.Brand
							}
							btn := ui.ButtonBase(c.Key("mem-quick-proj:"+pr.ID)).Height(24).Padding(0, 7).Radius(6).
								Grow(1).MinWidth(0).Label(pr.Name).Tooltip(pr.Path)
							switch {
							case active:
								btn.Background(hexaAlpha(tint, 0.10)).Border(1.5, tint)
							default:
								btn.Background(p.Raised).Border(1, p.Hairline)
								if btn.Hovered() {
									btn.Background(p.ChipHover)
								}
							}
							btn.Children(func() {
								ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
									ui.Text(c, pr.Name).FontSize(10).FontWeight(500).TextColor(p.Ink).
										Grow(1).SingleLine().Ellipsis("…")
									ui.Box(c).Width(5).Height(5).Radius(3).Background(tint).Shrink(0)
								})
							})
							if btn.Clicked() {
								pick(pr)
							}
						}
						quickChip(quick[i])
						if i+1 < len(quick) {
							quickChip(quick[i+1])
						} else {
							ui.Spacer(c).Grow(1)
						}
					})
				}
			})
		}

		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Column(c).Width(132).Shrink(0).Gap(3).Children(func() {
				ui.Text(c, t("远程 SSH 主机 · 留空=本地", "SSH host · empty = local")).
					FontSize(10).TextColor(p.Muted).SingleLine().Ellipsis("…")
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c, &st.memModalRemote).Placeholder("vm121").Grow(1).MinWidth(0)
					if strings.TrimSpace(st.memModalRemote) != "" {
						if ui.Button(c, t("本地", "Local")).FontSize(9).Height(20).Clicked() {
							st.memModalRemote = ""
						}
					}
				})
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, t("唯一项目地址 · 绝对路径", "Project directory · absolute path")).
					FontSize(10).TextColor(p.Muted).SingleLine().Ellipsis("…")
				ui.TextInput(c, &st.memModalWorkDir).Placeholder("/Users/... or /home/...").FillWidth()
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

func (a *App) memberModalAgentCard(c *ui.Context, st *channelsState) {
	p := a.palette
	a.ensureMemberAgentList(st)
	available := a.memberModalAvailableKinds(st)
	allKinds := launch.BuiltinKinds()
	total := len(allKinds)
	hasInstalls := len(st.memModalAgentInstalls) > 0
	section := a.memberModalSection(c, "mem-sec-agent")
	section.Children(func() {
		memberSectionTitle(c, p, "2", t("Agent 执行引擎", "Agent engine"), func() {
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
			ui.Row(c).Height(20).Padding(0, 7).Radius(10).Shrink(0).Background(p.Chip).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(9.5).FontWeight(500).TextColor(p.Muted)
			})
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
			for i := 0; i < len(allKinds); i += 3 {
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					engineCard := func(k launch.Kind) {
						ag, err := launch.Builtin(k)
						if err != nil {
							ui.Spacer(c).Grow(1)
							return
						}
						kind := string(ag.Kind)
						_, installed := st.memModalAgentInstalls[kind]
						localOnly := memberAgentLocalOnly(k)
						blocked := remote && localOnly
						enabled := installed && !blocked
						active := st.memModalAgent == kind
						desc := agentEngineDesc(kind)
						if blocked {
							desc = t("仅本地可用", "Local only")
						} else if !installed {
							desc = t("未检测到安装", "Not installed")
						}
						btn := ui.ButtonBase(c.Key("mem-ag:"+kind)).Padding(7, 8).Radius(10).
							Grow(1).MinWidth(0).Label(ag.Name).Tooltip(ag.Name + " · " + desc)
						if !enabled {
							btn.Disabled(true).DimDisabled(false).Background(p.Raised).Border(1, p.Hairline)
						} else if active {
							btn.Background(hexaAlpha(p.Ink, 0.05)).Border(1.5, p.Ink)
						} else {
							btn.Background(p.Surface).Border(1, p.Hairline)
							if btn.Hovered() {
								btn.Background(p.Hover)
								btn.Border(1, p.Edge)
							}
						}
						btn.Children(func() {
							ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
								iconColor := p.Ink
								if !enabled {
									iconColor = p.Faint
								}
								ui.Row(c).Width(24).Height(24).Radius(7).Shrink(0).Background(p.Chip).
									AlignItems(ui.Center).Justify(ui.Center).Children(func() {
									AgentMark(c, kind, 13, iconColor)
								})
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									nameColor := p.Ink
									descColor := p.Muted
									if !enabled {
										nameColor = p.Faint
										descColor = p.Faint
									}
									ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
										ui.Text(c, ag.Name).FontSize(10).FontWeight(600).TextColor(nameColor).
											Grow(1).SingleLine().Ellipsis("…")
										if active {
											ui.Box(c).Width(5).Height(5).Radius(3).Background(p.Green).Shrink(0)
										}
									})
									ui.Text(c, desc).FontSize(8.5).TextColor(descColor).
										SingleLine().Ellipsis("…")
								})
							})
						})
						if enabled && btn.Clicked() {
							if st.memModalAgent != kind {
								st.memModalModel = "" // another agent's models are its own
							}
							st.memModalAgent = kind
							st.memModalAgentNotice = ""
						}
					}
					for j := 0; j < 3; j++ {
						if i+j < len(allKinds) {
							engineCard(allKinds[i+j])
						} else {
							ui.Spacer(c).Grow(1)
						}
					}
				})
			}
		}

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("默认模型配置", "Default model")).FontSize(10.5).FontWeight(500).TextColor(p.Muted).Grow(1)
				ui.Text(c, t("默认跟随 Agent 自身设置", "Follows the agent's own setting")).FontSize(9.5).TextColor(p.Faint)
			})
			ui.Column(c).FillWidth().Padding(7, 9).Radius(10).Background(p.Raised).
				Border(1, p.Hairline).Children(func() {
				a.memberModelPicker(c, st)
			})
		})
	})
}

func (a *App) memberModalIdentityCard(c *ui.Context, st *channelsState) {
	p := a.palette
	section := a.memberModalSection(c, "mem-sec-identity")
	section.Children(func() {
		memberSectionTitle(c, p, "3", t("群内身份与工种", "Identity & trade"), func() {
			ui.Text(c, t("决定 @ 路由与派活倾向", "Drives @ routing and work assignment")).
				FontSize(9.5).TextColor(p.Faint).SingleLine()
		})

		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, t("@标识 (Handle) · 群内唯一", "@Handle · unique in channel")).
					FontSize(10).TextColor(p.Muted).SingleLine().Ellipsis("…")
				ui.TextInput(c, &st.memModalHandle).AutoFocus().
					Placeholder(t("如 远端Claude / 本机验证", "e.g. remote-claude")).FillWidth()
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, t("显示名 · 优先展示", "Display name · shown first")).
					FontSize(10).TextColor(p.Muted).SingleLine().Ellipsis("…")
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
						chip.Background(p.Ink).Border(1, p.Ink)
					} else {
						chip.Background(p.Chip)
						if chip.Hovered() {
							chip.Background(p.ChipHover)
						}
					}
					chip.Children(func() {
						col := p.Muted
						if st.memModalRoleKind == role {
							col = p.OnInk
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
					hint = t("自定义工种：结合职责描述与技能标签进行智能任务路由", "Custom trade: routed from role and skill tags")
				}
			}
			ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Background(p.Raised).Border(1, p.Hairline).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("此类活通常用：", "Usually wants: ")+hint).FontSize(10).TextColor(p.Muted).MaxLines(2)
			})
		})

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, t("成员类型", "Member type")).FontSize(10).TextColor(p.Muted)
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
						Grow(1).MinWidth(0).Label(title)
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
								ui.Text(c, title).FontSize(10.5).FontWeight(600).TextColor(p.Ink).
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
				ui.Text(c, hint).FontSize(9.5).TextColor(p.Muted).Grow(1).MinWidth(0).MaxLines(2)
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

func (a *App) memberModalDutiesCard(c *ui.Context, st *channelsState) {
	p := a.palette
	var others []channels.Member
	if ch, ok := a.activeChannel(); ok && ch.ID == st.memModalChannelID {
		for _, m := range ch.Members {
			if m.ID != st.memModalEditID {
				others = append(others, m)
			}
		}
	}
	section := a.memberModalSection(c, "mem-sec-duties")
	section.Children(func() {
		memberSectionTitle(c, p, "4", t("职责与协作指令", "Role & collaboration instructions"), func() {
			ui.Row(c).Height(18).Padding(0, 6).Radius(9).Shrink(0).
				Background(hexaAlpha(p.Green, 0.12)).Border(1, hexaAlpha(p.Green, 0.35)).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("随时修改即时生效", "Applies immediately")).FontSize(9).FontWeight(500).TextColor(p.Green)
			})
		})

		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Text(c, t("职责 (Role) · 展示给全群成员", "Role · visible to all channel members")).
				FontSize(10).TextColor(p.Muted)
			ui.TextArea(c, &st.memModalRole).Height(48).FontSize(11).FillWidth().
				Placeholder(t("例如：负责编写与重构代码 / 负责本机编译验证与查测试库",
					"e.g. Implement code / Local build verification & DB queries"))
		})

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			a.ensureMemberSkillList(st)
			selected := splitSkillsInput(st.memModalSkills)
			options := st.memModalSkillOptions
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("技能标签 · 直接选择当前环境可用的技能",
					"Skill tags · pick from skills available in this environment")).
					FontSize(10).TextColor(p.Muted).Grow(1).MinWidth(0)
				if !st.memModalSkillsLoading && (len(options) > 0 || st.memModalSkillsErr != "") {
					if ui.Button(c, t("刷新", "Refresh")).FontSize(9).Clicked() {
						a.resetMemberSkillDiscovery(st)
						a.ensureMemberSkillList(st)
					}
				}
			})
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

		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("人设与协作指令 (Persona)", "Persona & instructions")).
					FontSize(10).TextColor(p.Muted).Grow(1)
				if len(others) > 0 {
					ui.Text(c, t("快捷引用:", "Quick mention:")).FontSize(9.5).TextColor(p.Faint)
					if len(others) > 3 {
						others = others[:3]
					}
					for _, m := range others {
						mem := m
						label := "@" + mem.Label()
						chip := ui.ButtonBase(c.Key("mem-mention:"+mem.ID)).Height(19).Padding(0, 5).Radius(5).Label(label)
						chip.Background(p.Chip)
						if chip.Hovered() {
							chip.Background(p.ChipHover)
						}
						chip.Children(func() {
							ui.Text(c, label).Font(homeMonoFont).FontSize(9).TextColor(p.Muted).SingleLine()
						})
						if chip.Clicked() {
							if st.memModalPersona != "" && !strings.HasSuffix(st.memModalPersona, " ") &&
								!strings.HasSuffix(st.memModalPersona, "\n") {
								st.memModalPersona += " "
							}
							st.memModalPersona += label + " "
						}
					}
				}
			})
			ui.TextArea(c, &st.memModalPersona).Height(62).FontSize(11).FillWidth().
				Placeholder(t("例如：改完代码后简明总结改动并 @Mac 执行测试",
					"e.g. Summarize edits and @Mac to run tests"))
		})
	})
}

// channelMemberModal draws the redesigned add/edit member dialog: environment
// and engine on the left, channel identity and duties on the right, with a
// sticky footer for enable/auto-approve and save actions.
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
	modalW := float32(960)
	if w > 0 && w-64 < modalW {
		modalW = w - 64
	}
	if modalW < 320 {
		modalW = 320
	}
	modalH := float32(820)
	if h > 0 && h-64 < modalH {
		modalH = h - 64
	}
	if modalH < 360 {
		modalH = 360
	}
	a.ensureMemberAgentList(st)
	bodyBg := p.Raised
	if p.Dark {
		bodyBg = p.Canvas
	}
	envName := t("本地", "Local")
	if remote := strings.TrimSpace(st.memModalRemote); remote != "" {
		envName = remote
	}
	available := len(a.memberModalAvailableKinds(st))
	envDetail := fmt.Sprintf(t("%d 个引擎可用", "%d engines available"), available)
	switch {
	case st.memModalAgentsLoading && available > 0:
		envDetail = fmt.Sprintf(t("%d 个 · 刷新中", "%d · refreshing"), available)
	case st.memModalAgentsLoading:
		envDetail = t("检测中…", "Checking…")
	case st.memModalAgentsErr != "" && available > 0:
		envDetail = fmt.Sprintf(t("%d 个 · 已缓存", "%d · cached"), available)
	case st.memModalAgentsErr != "":
		envDetail = t("检测失败", "Unavailable")
	}
	railW := float32(196)
	if modalW < 760 {
		railW = 160
	}
	envPill := func() {
		ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
			ui.Row(c).Height(20).Padding(0, 8).Radius(10).Background(p.Surface).
				Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf(t("已按当前环境 (%s) 筛选可用引擎", "Filtered engines for %s"), envName)).
					FontSize(9).TextColor(p.Muted)
			})
		})
	}
	tabButton := func(tab int, icon, title, subtitle string) {
		active := st.memModalTab == tab
		btn := ui.ButtonBase(c.Key(fmt.Sprintf("mem-tab:%d", tab))).
			FillWidth().Padding(9, 10).Radius(11).Label(title)
		if active {
			btn.Background(p.Surface).Border(1, p.Edge).Shadow(0, 1, 3, 0, p.CardShadow)
		} else {
			btn.Background(bodyBg).Border(1, ui.RGBA(0, 0, 0, 0))
			if btn.Hovered() {
				btn.Background(hexaAlpha(p.Ink, 0.05))
			}
		}
		btn.Children(func() {
			ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
				tile := ui.Row(c).Width(28).Height(28).Radius(8).Shrink(0).
					AlignItems(ui.Center).Justify(ui.Center)
				if active {
					tile.Background(p.Ink)
				} else {
					tile.Background(p.Chip)
				}
				tile.Children(func() {
					if svg := Chrome(icon); svg != nil {
						color := p.Muted
						if active {
							color = p.OnInk
						}
						ui.Icon(c, svg).Size(14, 14).TextColor(color)
					}
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					titleColor := p.Muted
					if active {
						titleColor = p.Ink
					}
					ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(titleColor).
						SingleLine().Ellipsis("…")
					ui.Text(c, subtitle).FontSize(9).TextColor(p.Faint).SingleLine().Ellipsis("…")
				})
			})
		})
		if btn.Clicked() && st.memModalTab != tab {
			st.memModalTab = tab
			st.memModalProjectPopover = false
		}
	}

	panel.Children(func() {
		ui.Column(c).Width(modalW).Height(modalH).Gap(0).Background(p.Surface).Children(func() {
			a.memberModalHeader(c, st, closeModal)
			ui.Box(c).FillWidth().Height(1).Background(p.Separator)
			if st.memModalReuseNotice != "" {
				ui.Row(c).FillWidth().Padding(7, 20).Gap(6).AlignItems(ui.Center).
					Background(hexaAlpha(p.Brand, 0.07)).Children(func() {
					ui.Box(c).Width(5).Height(5).Radius(3).Background(p.Brand).Shrink(0)
					ui.Text(c, st.memModalReuseNotice).FontSize(10).TextColor(p.Brand).
						Grow(1).SingleLine().Ellipsis("…")
				})
			}

			ui.Row(c).Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Width(railW).Shrink(0).MinHeight(0).Padding(12, 10).Gap(8).
					Background(bodyBg).Children(func() {
					tabButton(0, "folder", t("环境与 Agent", "Environment & Agent"), envName+" · "+envDetail)
					tabButton(1, "user", t("成员属性", "Member profile"),
						t("身份 · 工种 · 职责 · 人设", "Identity · trade · duties · persona"))
				})
				ui.Box(c).Width(1).FillHeight().Background(p.Separator)
				ui.Scroll(c.Key(fmt.Sprintf("mem-tab-scroll:%d", st.memModalTab))).
					Grow(1).MinWidth(0).MinHeight(0).Background(bodyBg).Children(func() {
					ui.Column(c).FillWidth().Padding(16, 20).Gap(14).Children(func() {
						if st.memModalTab == 1 {
							a.memberModalIdentityCard(c, st)
							a.memberModalDutiesCard(c, st)
						} else {
							a.memberModalEnvCard(c, st)
							envPill()
							a.memberModalAgentCard(c, st)
						}
					})
				})
			})

			if st.memModalErr != "" {
				ui.Row(c).FillWidth().Padding(8, 20).Background(hexaAlpha(p.Red, 0.06)).Children(func() {
					ui.Text(c, st.memModalErr).FontSize(10.5).TextColor(p.Red).MaxLines(2)
				})
			}

			ui.Box(c).FillWidth().Height(1).Background(p.Separator)
			ui.Row(c).FillWidth().Padding(12, 20).Gap(10).AlignItems(ui.Center).Background(p.Surface).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					a.switchControl(c, &st.memModalEnabled)
					ui.Text(c, t("启用成员", "Enabled")).FontSize(11).FontWeight(500).TextColor(p.Ink)
				})
				ui.Box(c).Width(1).Height(14).Background(p.Separator)
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					a.switchControl(c, &st.memModalAutoApprove)
					ui.Text(c, t("自动审批工具调用", "Auto-approve tool calls")).FontSize(11).FontWeight(500).TextColor(p.Ink)
					if st.memModalAutoApprove {
						ui.Row(c).Height(16).Padding(0, 5).Radius(4).Background(hexaAlpha(p.Amber, 0.16)).
							AlignItems(ui.Center).Children(func() {
							ui.Text(c, t("免确认", "No prompts")).FontSize(8.5).FontWeight(600).TextColor(p.Amber)
						})
					}
				})
				ui.Spacer(c)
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
}
