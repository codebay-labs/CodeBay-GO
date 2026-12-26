package app

import (
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

type projectMachine struct {
	host  string
	items []projects.Project
}

// Keep SSH aliases distinct, including different logins on the same host.
func projectMachines(list []projects.Project, hosts ...string) []projectMachine {
	byHost := make(map[string][]projects.Project)
	byHost[""] = nil
	for _, host := range hosts {
		byHost[host] = nil
	}
	for _, pr := range list {
		host := strings.TrimSpace(pr.Remote)
		byHost[host] = append(byHost[host], pr)
	}
	groups := make([]projectMachine, 0, len(byHost))
	for host, items := range byHost {
		groups = append(groups, projectMachine{host, items})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].host < groups[j].host })
	return groups
}

func (a *App) projectTile(pr projects.Project, latest string) {
	p := a.palette
	card := ui.Column().Key(pr.ID).Style(style.Width(0), style.Grow(1), style.MinWidth(0), style.Padding(10, 12), style.Gap(7), style.Radius(10), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.CardEdge))
	card.Style(style.Hover(style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.42))))
	card.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7)).Children(func() {
			a.projectMark(pr, 22)
			ui.Text(pr.Name).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(pr.Name)
			a.chromeButton("ellipsis", controlSize, t("项目操作", "Project actions"), false, nil).PopoverMenuButton(func(m *ui.Menu) {
				m.Item(t("重命名", "Rename")).OnClick(func() {
					a.beginRename(pr)
				})
				m.Item(t("项目设置", "Project settings")).OnClick(func() {
					a.beginProjectSettings(pr)
				})
				m.Item(t("移除项目…", "Remove project…")).Danger().OnClick(func() {
					a.uiSt().removeID, a.uiSt().removeName = pr.ID, pr.Name
				})
			}, ui.PopoverMenuButtonOptions{
				Placement: ui.Placement{Side: ui.SideBottom, Align: style.End},
			})
		})
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7)).Children(func() {
			path := pr.Path
			if pr.Remote == "" {
				path = shorten(path)
			}
			ui.Icon(Chrome("folder")).Style(style.Width(12), style.Height(12), style.TextColor(p.Faint))
			ui.Text(path).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(pr.Path)
		})
		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.DrawerDivider))
		ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Children(func() {
			if latest == "" && !pr.CreatedAt.IsZero() {
				latest = fmt.Sprintf(t("%s 添加", "Added %s"), pr.CreatedAt.Local().Format("2006-01-02"))
			}
			ui.Text(latest).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			copyLabel := t("复制路径", "Copy path")
			a.chromeButton("copy", controlSize, copyLabel, false, func() { a.copyEntryPath(pr, "", false) }).Tooltip(copyLabel)
			editLabel := t("在编辑器中打开", "Open in editor")
			a.chromeButton("code", controlSize, editLabel, false, func() { a.switchProject(pr.ID); a.navigate(workspace.Code) }).Tooltip(editLabel)
		})
	})
}

func (a *App) projectGuide() {
	st := a.uiSt()
	modalUI(&st.projectGuideOpen, func() {
		ui.Column().Style(style.Width(430), style.Gap(12)).Children(func() {
			ui.Text(t("配置指南", "Setup guide")).Style(style.FontSize(19), style.FontWeight(style.Bold), style.TextColor(a.palette.Ink))
			section := func(title, detail string) {
				ui.Text(title).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(a.palette.Ink))
				ui.Text(detail).Style(style.FontSize(13), style.TextColor(a.palette.Muted))
			}
			section(t("添加机器", "Add a machine"), t("本机可直接使用。点击机器列表的 ＋，填写 SSH 别名或 user@host。首次连接会在远程安装并启动 CodeBay 服务。", "Use this Mac directly. To add a remote, click + and enter an SSH alias or user@host. The first connection installs and starts the CodeBay service."))
			section(t("添加项目", "Add a project"), t("先选中机器，再添加项目。本机选择仓库根目录，远程填写服务器上的绝对路径。项目保存在各自机器下。", "Select a machine first. Choose a local repository root or enter an absolute path on the remote host."))
			section(t("多台机器如何协作？", "How do machines collaborate?"), t("群聊不会自动同步代码。独立仓库使用分支推送和拉取提交。共享挂载的改动会彼此可见，建议使用不同工作树，避免同时改写同一文件。", "Groups do not sync code. Push and pull branches between clones. For shared mounts use separate worktrees to avoid concurrent edits."))
			ui.Button(t("关闭", "Close")).OnClick(func() {
				st.projectGuideOpen = false
			})
		})
	})
}

const (
	machineHostsKey         = "projectMachineHosts"
	disabledMachineHostsKey = "projectDisabledMachineHosts"
	machineNamesKey         = "projectMachineNames"
)

func (a *App) machines() []projectMachine {
	return projectMachines(a.projectList, settingsStringList(a.settingsValues, machineHostsKey)...)
}

func (a *App) machineNames() map[string]string {
	raw, _ := a.settingsValues[machineNamesKey].(map[string]any)
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if text, ok := v.(string); ok {
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				out[k] = trimmed
			}
		}
	}
	return out
}

func (a *App) machineDisplayName(host string) string {
	if host == "" {
		return t("本机", "This Mac")
	}
	if name := a.machineNames()[host]; name != "" {
		return name
	}
	return host
}

func (a *App) isMachineDisabled(host string) bool {
	if host == "" {
		return false
	}
	return slices.Contains(settingsStringList(a.settingsValues, disabledMachineHostsKey), host)
}

func (g projectMachine) title() string {
	if g.host == "" {
		return t("本机", "This Mac")
	}
	return g.host
}

func (a *App) machineStatus(host string) (string, style.Color) {
	p := a.palette
	if host == "" {
		return t("可用", "Available"), p.Green
	}
	if a.isMachineDisabled(host) {
		return t("已停用", "Disabled"), p.Faint
	}
	if a.remoteBackendFor(host) != nil {
		return t("已连接", "Connected"), p.Green
	}
	busy, failure := a.remoteConnection(host)
	if busy {
		return t("连接中…", "Connecting…"), p.Amber
	}
	if a.remotePasswordPrompt(host) {
		return t("等待认证", "Authentication required"), p.Amber
	}
	if failure != "" {
		return t("连接失败", "Connection failed"), p.Red
	}
	return t("未连接", "Disconnected"), p.Faint
}

func (a *App) disconnectMachine(host string) {
	if host == "" {
		return
	}
	var unmountIDs []string
	for _, pr := range a.projectList {
		if strings.TrimSpace(pr.Remote) == host && pr.Shared {
			unmountIDs = append(unmountIDs, pr.ID)
		}
	}
	a.remotesMu.Lock()
	b := a.remotes[host]
	delete(a.remotes, host)
	delete(a.remoteStates, host)
	delete(a.remoteBoots, host)
	a.remotesMu.Unlock()
	if b != nil {
		b.closePipes()
	}
	a.post(func() { a.dropRemoteLSPWorkspaces(host) })
	if a.win != nil {
		a.win.Invalidate()
	}
	go func() {
		for _, id := range unmountIDs {
			a.unmountProjectVFS(id)
		}
		_ = exec.Command("ssh", "-o", "ControlPath="+sshControlPath(host), "-O", "exit", host).Run()
	}()
}

func (a *App) setMachineEnabled(host string, enabled bool) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil
	}
	disabled := slices.Clone(settingsStringList(a.settingsValues, disabledMachineHostsKey))
	disabled = slices.DeleteFunc(disabled, func(h string) bool { return h == host })
	if !enabled {
		disabled = append(disabled, host)
	}
	if err := a.saveSetting([]string{disabledMachineHostsKey}, stringListValue(disabled)); err != nil {
		return err
	}
	if !enabled {
		a.disconnectMachine(host)
		return nil
	}
	a.remotesMu.Lock()
	if st := a.remoteStates[host]; st != nil {
		st.err = ""
		st.connecting = false
	}
	a.remotesMu.Unlock()
	if a.win != nil {
		a.connectMachine(host)
		a.win.Invalidate()
	}
	return nil
}

func validateMachineHost(host string) (string, error) {
	host = strings.TrimSpace(host)
	h, port := launch.SplitSSHPort(host)
	if h == "" || strings.HasPrefix(h, "-") || strings.ContainsAny(h, " \t\r\n/:") || strings.HasSuffix(h, "@") || strings.HasPrefix(h, "@") || strings.Count(h, "@") > 1 {
		return "", fmt.Errorf("%s", t("请输入有效的 SSH 目标或别名。", "Enter a valid SSH destination or alias."))
	}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%s", t("端口应在 1 到 65535 之间。", "Use a port between 1 and 65535."))
		}
	}
	return host, nil
}

func (a *App) editMachine(oldHost, newHost, displayName string, enabled bool) error {
	oldHost = strings.TrimSpace(oldHost)
	newHost, err := validateMachineHost(newHost)
	if err != nil {
		return err
	}
	displayName = strings.TrimSpace(displayName)
	if newHost != oldHost {
		for _, g := range a.machines() {
			if g.host == newHost {
				return fmt.Errorf("%s", t("该 SSH 目标已存在。", "This SSH destination already exists."))
			}
		}
	}
	hosts := slices.Clone(settingsStringList(a.settingsValues, machineHostsKey))
	replaced := false
	for i, h := range hosts {
		if h == oldHost {
			hosts[i] = newHost
			replaced = true
		}
	}
	if !replaced && !slices.Contains(hosts, newHost) {
		hosts = append(hosts, newHost)
	}
	hosts = slices.Compact(hosts)

	disabled := slices.Clone(settingsStringList(a.settingsValues, disabledMachineHostsKey))
	disabled = slices.DeleteFunc(disabled, func(h string) bool { return h == oldHost || h == newHost })
	if !enabled {
		disabled = append(disabled, newHost)
	}

	namePatch := map[string]any{}
	if newHost != oldHost {
		namePatch[oldHost] = nil
	}
	if displayName != "" {
		namePatch[newHost] = displayName
	} else {
		namePatch[newHost] = nil
	}

	if err := a.saveSetting([]string{machineHostsKey}, stringListValue(hosts)); err != nil {
		return err
	}
	if err := a.saveSetting([]string{disabledMachineHostsKey}, stringListValue(disabled)); err != nil {
		return err
	}
	if err := a.saveSetting([]string{machineNamesKey}, namePatch); err != nil {
		return err
	}

	if newHost != oldHost {
		for i := range a.projectList {
			if strings.TrimSpace(a.projectList[i].Remote) == oldHost {
				if a.projectsStore != nil {
					if err := a.projectsStore.SetRemote(a.projectList[i].ID, newHost); err != nil {
						return err
					}
				}
				a.projectList[i].Remote = newHost
			}
		}
		a.disconnectMachine(oldHost)
		a.uiSt().machineHost = newHost
	}

	if !enabled {
		a.disconnectMachine(newHost)
	} else if a.win != nil {
		a.connectMachine(newHost)
	}
	if a.win != nil {
		a.win.Invalidate()
	}
	return nil
}

func (a *App) removeMachine(host string) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil
	}
	for _, pr := range a.projectList {
		if strings.TrimSpace(pr.Remote) == host {
			return fmt.Errorf("%s", t("请先移除该机器下的项目。", "Remove all projects on this machine first."))
		}
	}
	a.disconnectMachine(host)
	hosts := slices.Clone(settingsStringList(a.settingsValues, machineHostsKey))
	hosts = slices.DeleteFunc(hosts, func(h string) bool { return h == host })
	disabled := slices.Clone(settingsStringList(a.settingsValues, disabledMachineHostsKey))
	disabled = slices.DeleteFunc(disabled, func(h string) bool { return h == host })
	if err := a.saveSetting([]string{machineHostsKey}, stringListValue(hosts)); err != nil {
		return err
	}
	if err := a.saveSetting([]string{disabledMachineHostsKey}, stringListValue(disabled)); err != nil {
		return err
	}
	if err := a.saveSetting([]string{machineNamesKey}, map[string]any{host: nil}); err != nil {
		return err
	}
	if a.uiSt().machineHost == host {
		a.uiSt().machineHost = ""
	}
	if a.win != nil {
		a.win.Invalidate()
	}
	return nil
}

func (a *App) openAddMachineDialog() {
	st := a.uiSt()
	st.machineEditHost = ""
	st.machineNameDraft = ""
	st.machineDraft = ""
	st.machineEnabledDraft = true
	st.machineError = ""
	st.machineOpen = true
}

func (a *App) openEditMachineDialog(host string) {
	st := a.uiSt()
	st.machineEditHost = host
	st.machineNameDraft = a.machineNames()[host]
	st.machineDraft = host
	st.machineEnabledDraft = !a.isMachineDisabled(host)
	st.machineError = ""
	st.machineOpen = true
}

func (a *App) machineActionMenu(m *ui.Menu, g projectMachine) {
	if g.host == "" {
		return
	}
	disabled := a.isMachineDisabled(g.host)
	connected := a.remoteBackendFor(g.host) != nil
	busy, _ := a.remoteConnection(g.host)
	m.Item(t("编辑机器", "Edit machine")).OnClick(func() {
		a.openEditMachineDialog(g.host)
	})
	if disabled {
		m.Item(t("启用机器", "Enable machine")).OnClick(func() {
			if err := a.setMachineEnabled(g.host, true); err != nil {
				a.err = err.Error()
			}
		})
	} else {
		m.Item(t("停用机器", "Disable machine")).OnClick(func() {
			if err := a.setMachineEnabled(g.host, false); err != nil {
				a.err = err.Error()
			}
		})
		switch {
		case connected:
			m.Item(t("断开连接", "Disconnect")).OnClick(func() { a.disconnectMachine(g.host) })
		case busy:
			m.Item(t("取消连接", "Cancel connection")).OnClick(func() { a.disconnectMachine(g.host) })
		default:
			m.Item(t("重新连接", "Reconnect")).OnClick(func() { a.connectMachine(g.host) })
		}
	}
	m.Item(t("机器 Agent 设置", "Machine agent settings")).OnClick(func() {
		a.openAgentSettingsFor(g.host)
	})
	if len(g.items) == 0 {
		m.Separator()
		m.Item(t("移除机器", "Remove machine")).Danger().OnClick(func() {
			if err := a.removeMachine(g.host); err != nil {
				a.err = err.Error()
			}
		})
	}
}

func (a *App) machineSidebar() {
	p, st := a.palette, a.uiSt()
	openMachine := func() { a.openAddMachineDialog() }

	watchUI(func() int { return len(a.machines()) }, func(count int) {
		a.collectionHeader(workspace.Projects, t("机器列表", "Machines"), fmt.Sprint(count), t("添加机器", "Add machine"), openMachine)
	})
	a.railSearchWell(t("搜索机器…", "Search machines…"), &st.machineSearch, nil, nil)
	type sidebarListKey struct {
		host, query, state string
	}
	watchUI(func() sidebarListKey {
		var sb strings.Builder
		for _, g := range a.machines() {
			lbl, _ := a.machineStatus(g.host)
			fmt.Fprintf(&sb, "%s|%s|%d|%t|%s;", g.host, a.machineDisplayName(g.host), len(g.items), a.isMachineDisabled(g.host), lbl)
		}
		return sidebarListKey{st.machineHost, strings.ToLower(strings.TrimSpace(st.machineSearch)), sb.String()}
	}, func(k sidebarListKey) {
		machines := a.machines()
		query := k.query
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 10, 12, 10), style.Gap(2)).Children(func() {
			shown := false
			for _, g := range machines {
				displayName := a.machineDisplayName(g.host)
				if query != "" && !strings.Contains(strings.ToLower(displayName), query) && !strings.Contains(strings.ToLower(g.host), query) {
					continue
				}
				shown = true
				disabled := a.isMachineDisabled(g.host)
				label, tint := a.machineStatus(g.host)
				tip := displayName
				if g.host != "" && displayName != g.host {
					tip += "\n" + g.host
				}
				row := ui.ButtonBase().Key("machine:"+g.host).Style(style.Width(style.Fill), style.Height(40), style.Radius(7), style.Padding(0, 9)).Label(displayName).Tooltip(tip)
				ink := p.DrawerMuted
				if disabled {
					ink = p.DrawerFaint
				} else if st.machineHost == g.host {
					ink = p.Ink
				}
				if st.machineHost == g.host {
					row.Style(style.Background(p.DrawerSelected), style.BorderWidth(1), style.BorderColor(p.DrawerSelectedEdge))
				} else {
					row.Style(style.Hover(style.Background(p.DrawerHover)))
				}
				row.Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
						icon := "machine-remote"
						if g.host == "" {
							icon = "machine-local"
						}
						iconColor := p.DrawerMuted
						if disabled {
							iconColor = p.DrawerFaint
						}
						ui.Icon(Chrome(icon)).Style(style.Width(16), style.Height(16), style.TextColor(iconColor))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
							ui.Text(displayName).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(ink), style.SingleLine(true), style.Ellipsis("…"))
							ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(tint))
								ui.Text(label).Style(style.FontSize(metaFont), style.TextColor(p.DrawerMuted))
							})
						})
						ui.Text(fmt.Sprint(len(g.items))).Style(style.FontSize(metaFont), style.TextColor(p.DrawerFaint))
					})
				})
				row.OnClick(func() {
					st.machineHost = g.host
				})
				if g.host != "" {
					machine := g
					row.ContextMenu(func(m *ui.Menu) { a.machineActionMenu(m, machine) })
				}
			}
			if !shown {
				ui.Text(t("没有匹配的机器", "No matching machines")).Style(style.FontSize(metaFont), style.TextColor(p.DrawerMuted), style.Padding(8))
			}
		})
	})
}

func (a *App) addMachine(host string) error {
	host, err := validateMachineHost(host)
	if err != nil {
		return err
	}
	hosts := settingsStringList(a.settingsValues, machineHostsKey)
	if !slices.Contains(hosts, host) {
		if err := a.saveSetting([]string{machineHostsKey}, stringListValue(append(hosts, host))); err != nil {
			return err
		}
	}
	a.uiSt().machineSearch = ""
	a.uiSt().machineHost = host
	return nil
}

func (a *App) machineDialog() {
	st := a.uiSt()
	editing := st.machineEditHost != ""
	modalUI(&st.machineOpen, func() {
		ui.Column().Style(style.Width(390), style.Gap(12)).Children(func() {
			title := t("添加远程机器", "Add remote machine")
			submitLabel := t("添加并连接", "Add and connect")
			if editing {
				title = t("编辑远程机器", "Edit remote machine")
				submitLabel = t("保存", "Save")
			}
			ui.Text(title).Style(style.FontSize(18), style.FontWeight(style.Bold))

			submit := func() {
				if editing {
					if err := a.editMachine(st.machineEditHost, st.machineDraft, st.machineNameDraft, st.machineEnabledDraft); err != nil {
						st.machineError = err.Error()
						return
					}
					st.machineError = ""
					st.machineOpen = false
					return
				}
				if err := a.addMachine(st.machineDraft); err != nil {
					st.machineError = err.Error()
					return
				}
				if name := strings.TrimSpace(st.machineNameDraft); name != "" {
					_ = a.saveSetting([]string{machineNamesKey}, map[string]any{st.machineHost: name})
				}
				st.machineError = ""
				st.machineOpen = false
				a.connectMachine(st.machineHost)
			}

			ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
				ui.Text(t("显示名称（可选）", "Display name (optional)")).Style(style.FontSize(13))
				ui.TextInput(bindUI(&st.machineNameDraft)).
					Label(t("显示名称", "Display name")).
					Placeholder(t("例如：生产排查机", "e.g. Prod debug host")).
					Style(style.Width(style.Fill))
			})

			ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
				ui.Text(t("SSH 目标", "SSH destination")).Style(style.FontSize(13))
				input := ui.TextInput(bindUI(&st.machineDraft)).
					Placeholder(t("用户名@主机:端口 或 SSH 别名", "user@host:port or SSH alias"))
				input.Label(t("SSH 目标", "SSH destination"))
				input.AutoFocus()
				input.Style(style.Width(style.Fill))
				input.OnSubmit(submit)
			})

			if editing {
				ui.Text(t("修改 SSH 目标会自动更新这台机器下所有项目的连接地址。", "Changing the SSH destination updates all projects under this machine.")).Style(style.FontSize(12), style.TextColor(a.palette.Muted))
				watchUI(func() bool { return st.machineEnabledDraft }, func(bool) {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Text(t("启用此机器", "Enable this machine")).Style(style.FontSize(13), style.FontWeight(500), style.TextColor(a.palette.Ink))
							ui.Text(t("停用后会立即断开，且不再自动发起 SSH 连接。", "Disabling disconnects immediately and prevents automatic SSH connections.")).Style(style.FontSize(11.5), style.TextColor(a.palette.Muted))
						})
						a.switchControl(&st.machineEnabledDraft)
					})
				})
			} else {
				ui.Text(t("也可以填写 ~/.ssh/config 中的别名。首次连接会在远程安装并启动 CodeBay 服务。", "You can use an alias from ~/.ssh/config. The first connection installs and starts the CodeBay service.")).Style(style.FontSize(12), style.TextColor(a.palette.Muted))
			}

			watchUI(func() string { return st.machineError }, func(msg string) {
				if msg != "" {
					ui.Text(msg).Style(style.FontSize(12), style.TextColor(a.palette.Red))
				}
			})

			ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Justify(style.End)).Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					st.machineOpen = false
				})
				ui.PrimaryButton(submitLabel).OnClick(submit)
			})
		})
	})
}

func (a *App) connectMachine(host string) {
	if a.isMachineDisabled(host) {
		return
	}
	if a.remotePasswordPrompt(host) {
		a.pwModalHost = host
		return
	}
	if busy, _ := a.remoteConnection(host); !busy {
		a.retryRemoteConnect(host)
	}
}

func (a *App) projectHub(width func() float32) {
	type hubKey struct {
		width                  float32
		host, editHost         string
		machineOpen, guideOpen bool
		projects, sessions     int
		machines               int
		remote                 string
	}
	read := func() hubKey {
		st := a.uiSt()
		var remote strings.Builder
		for _, m := range a.machines() {
			busy, failure := a.remoteConnection(m.host)
			_, step, progressing := a.remoteProgressFor(m.host)
			fmt.Fprintf(&remote, "%s|%s|%t|%t|%s|%t|%s|%t|%t;", m.host, a.machineDisplayName(m.host), a.isMachineDisabled(m.host), busy, failure, a.remoteBackendFor(m.host) != nil, step, progressing, a.remotePasswordPrompt(m.host))
		}
		return hubKey{width(), st.machineHost, st.machineEditHost, st.machineOpen, st.projectGuideOpen, len(a.projectList), len(a.sessions), len(a.machines()), remote.String()}
	}
	watchUI(read, func(k hubKey) { a.projectHubBody(k.width) })
}

func (a *App) projectHubBody(width float32) {
	st, p := a.uiSt(), a.palette
	machines := a.machines()
	g := machines[0]
	for _, machine := range machines {
		if machine.host == st.machineHost {
			g = machine
			break
		}
	}
	st.machineHost = g.host
	displayName := a.machineDisplayName(g.host)
	disabled := a.isMachineDisabled(g.host)
	cols := min(3, max(1, int((width-20)/270)))
	recent, latest := a.machineRecent(g.items)
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(topBarHeight), style.Padding(0, 14), style.Gap(8), style.Align(style.Center)).DragWindow().Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Center)).Children(func() {
				if width >= 450 {
					ui.Text(t("项目管理", "Projects")).Style(style.FontSize(listItemFont), style.TextColor(p.Muted))
					ui.Icon(Chrome("chevron-right")).Style(style.Width(10), style.Height(10), style.TextColor(p.Faint))
				}
				ui.Text(displayName).Style(style.FontSize(workspaceTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(displayName)
				if width >= 600 {
					info := runtime.GOOS
					if info == "darwin" {
						info = "macOS"
					}
					info += " · " + runtime.GOARCH
					if g.host != "" {
						info = "SSH"
						if displayName != g.host {
							info += " · " + g.host
						}
						if b := a.remoteBackendFor(g.host); b != nil && b.arch != "" {
							info += " · " + b.arch
						}
					}
					ui.Text(info).Style(style.FontSize(metaFont), style.TextColor(p.Faint))
				}
				if g.host != "" && disabled {
					ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(p.Faint))
					ui.Text(t("已停用", "Disabled")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				} else if g.host != "" && a.remoteBackendFor(g.host) != nil {
					ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(p.Green))
					ui.Text(t("已连接", "Connected")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				}
			})
			if g.host != "" {
				enabled := !disabled
				a.switchControl(&enabled, func() {
					if err := a.setMachineEnabled(g.host, enabled); err != nil {
						a.err = err.Error()
					}
				}).Label(t("启用机器", "Enable machine")).Tooltip(t("停用后会立即断开，且不再自动发起 SSH 连接", "Disable to disconnect and prevent automatic SSH connections"))
				editTip := t("编辑机器", "Edit machine")
				a.iconButton("pencil", editTip, func() { a.openEditMachineDialog(g.host) }).Tooltip(editTip)
				actionsTip := t("机器操作", "Machine actions")
				a.chromeButton("ellipsis", controlSize, actionsTip, false, nil).Tooltip(actionsTip).PopoverMenuButton(func(m *ui.Menu) {
					a.machineActionMenu(m, g)
				}, ui.PopoverMenuButtonOptions{
					Placement: ui.Placement{Side: ui.SideBottom, Align: style.End},
				})
			}
			agents := t("机器 Agent 设置", "Machine agent settings")
			a.iconButton("cpu", agents, func() { a.openAgentSettingsFor(g.host) }).Tooltip(agents)
			guide := t("配置指南", "Setup guide")
			a.iconButton("help", guide, func() { st.projectGuideOpen = true }).Tooltip(guide)
			label := t("添加项目", "Add project")
			add := ui.ButtonBase().Style(style.Height(26), style.Padding(0, 9), style.Radius(7), style.Align(style.Center), style.Justify(style.Center), style.Background(hexaAlpha(p.Brand, 0.09))).Label(label)
			add.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.16))))
			add.Children(func() {
				ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
					ui.Icon(Chrome("plus")).Style(style.Width(12), style.Height(12), style.TextColor(p.Brand))
					ui.Text(label).Style(style.FontSize(listItemFont), style.FontWeight(500), style.TextColor(p.Brand))
				})
			})
			add.OnClick(func() {
				if g.host == "" {
					a.pickProject()
				} else {
					a.beginRemoteProject()
					st.setHost = g.host
					st.machineProject = true
				}
			})
		})
		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.DrawerDivider))
		ui.ScrollView().Key("projects:"+g.host).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Background(mixColor(p.Surface, p.Rail, 0.58)), style.Padding(16), style.Gap(10)).Children(func() {
			if g.host != "" && (disabled || a.remoteBackendFor(g.host) == nil || len(g.items) == 0) {
				a.machineConnectionRow(g)
			}
			if len(g.items) > 0 {
				ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
					ui.Text(t("项目", "Projects")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
					ui.Text(fmt.Sprint(len(g.items))).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				})
			}
			if len(g.items) == 0 {
				ui.Column().Style(style.Width(style.Fill), style.Height(132), style.Align(style.Center), style.Justify(style.Center), style.Gap(6), style.Radius(rowRadius), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
					ui.Icon(Chrome("folder-plus")).Style(style.Width(22), style.Height(22), style.TextColor(p.Brand))
					ui.Text(t("还没有项目", "No projects yet")).Style(style.FontSize(workspaceTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
					hint := t("点击「添加项目」选择本机上的仓库目录。", "Choose Add project to select a local repository.")
					if g.host != "" {
						hint = t("点击「添加项目」填写远程仓库的绝对路径。", "Choose Add project to enter the absolute remote repository path.")
					}
					ui.Text(hint).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				})
			}
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				for start := 0; start < len(g.items); start += cols {
					ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						for i := start; i < start+cols; i++ {
							if i >= len(g.items) {
								ui.Box().Style(style.Grow(1), style.Width(0), style.Padding(10, 12))
								continue
							}
							a.projectTile(g.items[i], latest[g.items[i].ID])
						}
					})
				}
			})
			if len(recent) > 0 {
				a.machineRecentList(recent)
			}
		})
	})
	if st.machineOpen {
		a.machineDialog()
	}
	if st.projectGuideOpen {
		a.projectGuide()
	}
}

func (a *App) machineConnectionRow(g projectMachine) {
	p := a.palette
	disabled := a.isMachineDisabled(g.host)
	label, tint := a.machineStatus(g.host)
	busy, errText := a.remoteConnection(g.host)
	ui.Row().Style(style.Width(style.Fill), style.Padding(5, 10), style.Radius(rowRadius), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.CardEdge), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(tint))
		ui.Text(label).Style(style.FontSize(listItemFont), style.FontWeight(500), style.TextColor(p.Ink))
		if disabled {
			errText = t("已停用，不会自动建立 SSH 连接。", "Disabled; automatic SSH connections are paused.")
		} else if _, step, ok := a.remoteProgressFor(g.host); ok {
			errText = step
		}
		ui.Text(errText).Style(style.Grow(1), style.MinWidth(0), style.MaxLines(2), style.FontSize(metaFont), style.TextColor(p.Muted)).Tooltip(errText)
		if disabled {
			ui.Button(t("启用", "Enable")).Style(style.Height(controlSize), style.FontSize(metaFont)).OnClick(func() {
				if err := a.setMachineEnabled(g.host, true); err != nil {
					a.err = err.Error()
				}
			})
			ui.Button(t("编辑", "Edit")).Style(style.Height(controlSize), style.FontSize(metaFont)).OnClick(func() {
				a.openEditMachineDialog(g.host)
			})
		} else if busy {
			ui.Button(t("取消", "Cancel")).Style(style.Height(controlSize), style.FontSize(metaFont)).OnClick(func() {
				a.disconnectMachine(g.host)
			})
			ui.Button(t("停用", "Disable")).Style(style.Height(controlSize), style.FontSize(metaFont)).OnClick(func() {
				if err := a.setMachineEnabled(g.host, false); err != nil {
					a.err = err.Error()
				}
			})
		} else if a.remoteBackendFor(g.host) == nil {
			action := t("连接", "Connect")
			if errText != "" {
				action = t("重试", "Retry")
			}
			if a.remotePasswordPrompt(g.host) {
				action = t("输入密码…", "Password…")
			}
			ui.Button(action).Style(style.Height(controlSize), style.FontSize(metaFont)).OnClick(func() {
				a.connectMachine(g.host)
			})
			ui.Button(t("停用", "Disable")).Style(style.Height(controlSize), style.FontSize(metaFont)).OnClick(func() {
				if err := a.setMachineEnabled(g.host, false); err != nil {
					a.err = err.Error()
				}
			})
		}
		if !busy && len(g.items) == 0 {
			ui.Button(t("移除机器", "Remove machine")).Style(style.Height(controlSize), style.FontSize(metaFont)).OnClick(func() {
				if err := a.removeMachine(g.host); err != nil {
					a.err = err.Error()
				}
			})
		}
	})
}

type projectRecent struct {
	project projects.Project
	session agentsession.AgentSession
	title   string
}

// Read only the in-memory index. Browsing a machine must never start SSH.
func (a *App) machineRecent(items []projects.Project) ([]projectRecent, map[string]string) {
	// Bound the work per frame even for machines with thousands of sessions.
	const limit = 6
	rows := make([]projectRecent, 0, limit+1)
	latest := make(map[string]string, len(items))
	for _, pr := range items {
		var last time.Time
		for _, s := range a.sessionsOf(pr.ID) {
			title := homeSessionTitle(s)
			if title == "" || s.LastActiveAt.IsZero() {
				continue
			}
			if s.LastActiveAt.After(last) {
				last = s.LastActiveAt
			}
			if len(rows) == limit && !s.LastActiveAt.After(rows[limit-1].session.LastActiveAt) {
				continue
			}
			duplicate := slices.IndexFunc(rows, func(r projectRecent) bool { return r.project.ID == pr.ID && r.title == title })
			if duplicate >= 0 {
				if !s.LastActiveAt.After(rows[duplicate].session.LastActiveAt) {
					continue
				}
				rows = slices.Delete(rows, duplicate, duplicate+1)
			}
			pos := sort.Search(len(rows), func(i int) bool { return s.LastActiveAt.After(rows[i].session.LastActiveAt) })
			rows = firstN(slices.Insert(rows, pos, projectRecent{pr, s, title}), limit)
		}
		if !last.IsZero() {
			latest[pr.ID] = fmt.Sprintf(t("最近话题 · %s", "Last topic · %s"), relative(last))
		}
	}
	return rows, latest
}

func (a *App) machineRecentList(rows []projectRecent) {
	p := a.palette
	ui.Text(t("最近话题", "Recent topics")).Style(style.Padding(12, 0, 0, 0), style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
	ui.Column().Style(style.Width(style.Fill), style.Padding(4), style.Radius(10), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
		for _, r := range rows {
			row := ui.Row().Key(r.project.ID+":"+r.session.StableIdentity()).Style(style.Width(style.Fill), style.Height(36), style.Padding(0, 9), style.Align(style.Center), style.Radius(6), style.Gap(9), style.Cursor(style.CursorPointer)).Tooltip(t("双击继续会话", "Double-click to resume"))
			row.Style(style.Hover(style.Background(p.Hover)))
			row.Children(func() {
				AgentMark(string(r.session.Agent), 15, agentColor(p, r.session.Agent))
				ui.Text(r.title).Style(style.FontSize(listItemFont), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				ui.Text(r.project.Name).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Width(96), style.SingleLine(true), style.Ellipsis("…"))
				ui.Text(relative(r.session.LastActiveAt)).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Width(74), style.TextAlign(style.End))
			})
			row.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
					a.openSession(r.project, r.session)
				}
			})
		}
	})
}
