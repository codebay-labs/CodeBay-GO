package app

import (
	"context"
	"fmt"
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
	"github.com/codebay-labs/codebay-go/internal/protocol"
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
	card := panelCard(ui.Column().Key(pr.ID), p).Style(style.Width(0), style.Grow(1), style.MinWidth(0), style.Padding(12, 14), style.Gap(7))
	card.Style(style.Hover(style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Brand, 0.42))))
	card.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7)).Children(func() {
			a.projectMark(pr, 22)
			ui.Text(pr.Name).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(pr.Name)
			menu := a.desktopTopButton("ellipsis", t("项目操作", "Project actions"), false, nil)
			a.desktopActionSheet(menu, t("项目操作", "Project actions"), func() []desktopAction {
				return []desktopAction{
					{icon: "square-pen", label: t("重命名", "Rename"), run: func() { a.beginRename(pr) }},
					{icon: "gear", label: t("项目设置", "Project settings"), run: func() { a.beginProjectSettings(pr) }},
					{separator: true},
					{icon: "trash", label: t("移除项目…", "Remove project…"), danger: true, run: func() { a.uiSt().removeID, a.uiSt().removeName = pr.ID, pr.Name }},
				}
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
		panelForm(430).Children(func() {
			a.desktopDialogHeader(t("配置指南", "Setup guide"), t("关闭", "Close"), func() { st.projectGuideOpen = false })
			section := func(title, detail string) {
				ui.Text(title).Style(panelSection(a.palette.Ink))
				ui.Text(detail).Style(style.FontSize(13), style.TextColor(a.palette.Muted))
			}
			section(t("添加机器", "Add a machine"), t("本机可直接使用。点击机器列表的 ＋，填写 SSH 别名或 user@host。首次连接会在远程安装并启动 CodeBay 服务。", "Use this Mac directly. To add a remote, click + and enter an SSH alias or user@host. The first connection installs and starts the CodeBay service."))
			section(t("添加项目", "Add a project"), t("先选中机器，再添加项目。本机选择仓库根目录，远程填写服务器上的绝对路径。项目保存在各自机器下。", "Select a machine first. Choose a local repository root or enter an absolute path on the remote host."))
			section(t("多台机器如何协作？", "How do machines collaborate?"), t("群聊不会自动同步代码。独立仓库使用分支推送和拉取提交。共享挂载的改动会彼此可见，建议使用不同工作树，避免同时改写同一文件。", "Groups do not sync code. Push and pull branches between clones. For shared mounts use separate worktrees to avoid concurrent edits."))
			panelActions().Children(func() {
				dialogPrimaryButton(t("关闭", "Close")).OnClick(func() {
					st.projectGuideOpen = false
				})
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
	var values map[string]any
	if snapshot := a.settingsSnapshot.Load(); snapshot != nil {
		values = *snapshot
	} else {
		values = a.settingsValues
	}
	return slices.Contains(settingsStringList(values, disabledMachineHostsKey), host)
}

// machineUnavailable separates active work from retained historical records.
func (a *App) machineUnavailable(host string) bool {
	if host == "" {
		return false
	}
	if a.isMachineDisabled(host) {
		return true
	}
	var values map[string]any
	if snapshot := a.settingsSnapshot.Load(); snapshot != nil {
		values = *snapshot
	} else {
		values = a.settingsValues
	}
	if _, explicit := values[machineHostsKey]; explicit {
		return !slices.Contains(settingsStringList(values, machineHostsKey), host)
	}
	return false
}
func (a *App) activeProjects() []projects.Project {
	out := make([]projects.Project, 0, len(a.projectList))
	for _, p := range a.projectList {
		if !a.machineUnavailable(p.Remote) {
			out = append(out, p)
		}
	}
	return out
}
func (a *App) reconcileActiveProject() {
	if a.runs != nil {
		if tab := a.runs.Get(a.activeTab); tab != nil && a.tabUnavailable(tab) {
			a.activeTab = ""
		}
	}
	if a.activeProject != "" {
		if p, ok := a.project(a.activeProject); !ok || !a.machineUnavailable(p.Remote) {
			return
		}
	}
	a.activeProject = ""
	for _, p := range a.activeProjects() {
		a.activeProject = p.ID
		break
	}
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

func (a *App) disconnectMachine(host string) { a.detachMachine(host, true) }

func (a *App) detachMachine(host string, disconnect bool) {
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
		if !disconnect {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var status protocol.HostStatus
		_ = a.daemonCall(ctx, protocol.MethodHostsDisconnect, protocol.HostsHostParams{Host: host}, &status)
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
		a.stopMachineTabs(host)
	}
	if err := a.saveSetting([]string{disabledMachineHostsKey}, stringListValue(disabled)); err != nil {
		return err
	}
	if !enabled {
		a.detachMachine(host, false)
		a.reconcileActiveProject()
		if a.daemonState().open {
			a.refreshDaemonStatus(false)
		}
		return nil
	}
	a.remotesMu.Lock()
	if st := a.remoteStates[host]; st != nil {
		st.setHostFailure(nil)
		st.connecting = false
	}
	a.remotesMu.Unlock()
	if a.win != nil {
		a.connectMachine(host)
		a.win.Invalidate()
	}
	if a.daemonState().open {
		a.refreshDaemonStatus(false)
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
		if oldHost == newHost {
			a.stopMachineTabs(newHost)
		}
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
				if a.daemonAvailable() {
					if err := a.daemonCallNow(protocol.MethodProjectsSetRemote, map[string]any{
						"id":     a.projectList[i].ID,
						"remote": newHost,
					}, nil); err != nil {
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
		a.detachMachine(newHost, false)
		a.reconcileActiveProject()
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
	if err := a.saveMachineMesh(host, "", false); err != nil {
		return err
	}
	a.detachMachine(host, false)
	a.reconcileActiveProject()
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
	st.machineMeshDraft = true
	st.machineError = ""
	a.resetScrollState("machine-dialog-form")
	a.resetScrollState("machine-dialog-ssh-hosts")
	st.machineOpen = true
}

func (a *App) openEditMachineDialog(host string) {
	st := a.uiSt()
	st.machineEditHost = host
	st.machineNameDraft = a.machineNames()[host]
	st.machineDraft = host
	st.machineEnabledDraft = !a.isMachineDisabled(host)
	st.machineMeshDraft = a.meshRequested(host)
	st.machineError = ""
	a.resetScrollState("machine-dialog-form")
	a.resetScrollState("machine-dialog-ssh-hosts")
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
	if !disabled {
		m.Item(t("机器 Agent 设置", "Machine agent settings")).OnClick(func() { a.openAgentSettingsFor(g.host) })
	}
	if len(g.items) == 0 {
		m.Separator()
		m.Item(t("移除机器", "Remove machine")).Danger().OnClick(func() {
			if err := a.removeMachine(g.host); err != nil {
				a.err = err.Error()
			}
		})
	}
}

// Use the same readable, full-width back affordance as the artifact sidebar.
func (a *App) machineSidebarBack() {
	p := a.palette
	label := t("返回工作台", "Back to Studio")
	ui.Column().Style(style.Width(style.Fill), style.Padding(6, 12, 3, 12)).Children(func() {
		back := ui.ButtonBase().Label(label).Style(style.Width(style.Fill), style.Height(34), style.Padding(0, 7), style.Gap(8), style.Radius(6), style.Align(style.Center), style.Justify(style.Start), style.Hover(style.Background(p.DrawerHover)), style.Pressed(style.Background(p.SelectedRow)))
		back.Children(func() {
			ui.Icon(Chrome("arrow-left")).Style(style.Width(17), style.Height(17), style.TextColor(p.Muted), style.NoShrink(true))
			ui.Text(label).Style(style.FontSize(13), style.FontWeight(400), style.TextColor(p.Ink))
		})
		back.OnClick(a.closeStudioManager)
	})
}

func (a *App) machineSidebar() {
	p, st := a.palette, a.uiSt()
	openMachine := func() { a.openAddMachineDialog() }

	watchUI(func() int { return len(a.machines()) }, func(count int) {
		ui.Row().Style(style.Height(28), style.Padding(0, 10), style.Align(style.Center)).Children(func() {
			ui.Textf(t("机器 · %d", "Machines · %d"), count).Style(style.FontSize(12), style.TextColor(p.DrawerMuted), style.Grow(1))
			a.headerButton("plus", t("添加机器", "Add machine"), false, openMachine)
		})
	})
	watchUI(func() bool { return st.machineMeshPage }, func(selected bool) {
		ui.Column().Style(style.Width(style.Fill), style.Padding(0, 10, 7, 10)).Children(func() {
			row := ui.ButtonBase().Style(style.Width(style.Fill), style.Height(42), style.Radius(panelRowRadius), style.Padding(0, 9)).Label(t("Mesh 组网", "Mesh network"))
			styleDrawerRow(row, p, selected)
			row.Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Icon(Chrome("git-branch")).Style(style.Width(16), style.Height(16), style.TextColor(p.Brand))
					ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
						ui.Text(t("Mesh 组网", "Mesh network")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
						ui.Text(t("拓扑与成员设置", "Topology & members")).Style(style.FontSize(metaFont), style.TextColor(p.DrawerMuted))
					})
					ui.Icon(Chrome("chevron-right")).Style(style.Width(10), style.Height(10), style.TextColor(p.DrawerMuted))
				})
			})
			row.OnClick(a.openMeshTopology)
		})
	})
	a.railSearchWell(t("搜索机器…", "Search machines…"), &st.machineSearch, nil, nil)
	type sidebarListKey struct {
		host, query, state string
		mesh               bool
	}
	watchUI(func() sidebarListKey {
		var sb strings.Builder
		for _, g := range a.machines() {
			lbl, _ := a.machineStatus(g.host)
			fmt.Fprintf(&sb, "%s|%s|%d|%t|%s;", g.host, a.machineDisplayName(g.host), len(g.items), a.isMachineDisabled(g.host), lbl)
		}
		return sidebarListKey{st.machineHost, strings.ToLower(strings.TrimSpace(st.machineSearch)), sb.String(), st.machineMeshPage}
	}, func(k sidebarListKey) {
		machines := a.machines()
		query := k.query
		ui.ScrollView().TrackScroll(a.scrollState("machines-sidebar")).Style(style.Grow(1), style.MinHeight(0), style.Padding(6, 10, 12, 10), style.Gap(2)).Children(func() {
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
				row := ui.ButtonBase().Key("machine:"+g.host).Style(style.Width(style.Fill), style.Height(40), style.Radius(panelRowRadius), style.Padding(0, 9)).Label(displayName).Tooltip(tip)
				ink := p.DrawerMuted
				if disabled {
					ink = p.DrawerFaint
				} else if !st.machineMeshPage && st.machineHost == g.host {
					ink = p.Ink
				}
				styleDrawerRow(row, p, !st.machineMeshPage && st.machineHost == g.host)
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
					st.machineMeshPage = false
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
	a.uiSt().machineMeshPage = false
	return nil
}

func (a *App) machineDialog() {
	st, p := a.uiSt(), a.palette
	editing := st.machineEditHost != ""
	hosts := a.readSSHConfigHosts()
	modalUI(&st.machineOpen, func() {
		panelForm(470).Children(func() {
			title := t("添加远程机器", "Add remote machine")
			submitLabel := t("添加并连接", "Add and connect")
			if editing {
				title = t("编辑远程机器", "Edit remote machine")
				submitLabel = t("保存", "Save")
			}
			a.desktopDialogHeader(title, t("关闭", "Close"), func() { st.machineOpen = false })

			nameSig := bindUI(&st.machineNameDraft)
			hostSig := bindUI(&st.machineDraft)
			submit := func() {
				st.machineDraft, st.machineNameDraft = hostSig.Get(), nameSig.Get()
				if strings.TrimSpace(st.machineDraft) == "" {
					return
				}
				if editing {
					if err := a.editMachine(st.machineEditHost, st.machineDraft, st.machineNameDraft, st.machineEnabledDraft); err != nil {
						st.machineError = err.Error()
						return
					}
					if err := a.saveMachineMesh(st.machineEditHost, strings.TrimSpace(st.machineDraft), st.machineMeshDraft); err != nil {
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
				if err := a.saveMachineMesh("", st.machineHost, st.machineMeshDraft); err != nil {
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

			panelFormScroll(a.scrollState("machine-dialog-form"), 410, 120, func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
					ui.Text(t("SSH 目标", "SSH destination")).Style(style.FontSize(11.5), style.TextColor(p.Muted))
					input := panelTextInput(p, hostSig).
						Placeholder(t("用户名@主机:端口 或 SSH 别名", "user@host:port or SSH alias"))
					input.Label(t("SSH 目标", "SSH destination"))
					input.AutoFocus()
					input.Style(style.Width(style.Fill))
					input.OnSubmit(submit)
				})

				a.sshConfigHostChips(hosts, hostSig.Get, func(h string) {
					hostSig.Set(h)
					st.machineDraft = h
				}, a.scrollState("machine-dialog-ssh-hosts"))

				ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
					ui.Text(t("显示名称（可选）", "Display name (optional)")).Style(style.FontSize(11.5), style.TextColor(p.Muted))
					nameInput := panelTextInput(p, nameSig).
						Placeholder(t("例如：开发服务器", "e.g. Development server"))
					nameInput.Label(t("显示名称", "Display name"))
					nameInput.Style(style.Width(style.Fill))
					nameInput.OnSubmit(submit)
				})

				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(10), style.Padding(10), style.Radius(8), style.Background(p.DrawerWell)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
						ui.Text(t("加入工作空间组网", "Join workspace mesh")).Style(style.FontSize(12), style.FontWeight(500), style.TextColor(p.Ink))
						ui.Text(t("仅限可信服务器。默认回填最近 7 天会话与必要引用，自动同步附件、成员设置、手机授权及后续变更；快照不可用时完整回填。共享已配置的中继密钥，支持时启用用户级自启动。", "Trusted servers only. Backfill the last 7 days and required references by default; sync attachments, member settings, phone access and future changes. Fall back to full replay when unavailable. Share the configured relay key and enable user autostart where supported.")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
					})
					a.switchControl(&st.machineMeshDraft)
				})
				if editing {
					ui.Text(t("修改 SSH 目标会自动更新这台机器下所有项目的连接地址。", "Changing the SSH destination updates all projects under this machine.")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Text(t("启用此机器", "Enable this machine")).Style(style.FontSize(12), style.FontWeight(500), style.TextColor(p.Ink))
							ui.Text(t("停用后会立即断开，且不再自动发起 SSH 连接。", "Disabling disconnects immediately and prevents automatic SSH connections.")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
						})
						a.switchControl(&st.machineEnabledDraft)
					})
				} else {
					ui.Text(t("也可以填写 ~/.ssh/config 中的别名。首次连接会在远程安装并启动 CodeBay 服务。", "You can use an alias from ~/.ssh/config. The first connection installs and starts the CodeBay service.")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
				}

			})

			watchUI(func() string { return st.machineError }, func(msg string) {
				if msg != "" {
					ui.Text(msg).Style(style.FontSize(11), style.TextColor(p.Red))
				}
			})

			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					st.machineOpen = false
				})
				dialogPrimaryButton(submitLabel).Disabled(func() bool {
					return strings.TrimSpace(hostSig.Get()) == ""
				}).OnClick(submit)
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
		width               float32
		host                string
		guideOpen, meshPage bool
		projects, sessions  int
		machines            int
		remote              string
	}
	read := func() hubKey {
		st := a.uiSt()
		var remote strings.Builder
		if st.machineMeshPage {
			return hubKey{width: width(), meshPage: true, guideOpen: st.projectGuideOpen}
		}
		for _, m := range a.machines() {
			busy, failure := a.remoteConnection(m.host)
			_, step, progressing := a.remoteProgressFor(m.host)
			fmt.Fprintf(&remote, "%s|%s|%t|%t|%s|%t|%s|%t|%t;", m.host, a.machineDisplayName(m.host), a.isMachineDisabled(m.host), busy, failure, a.remoteBackendFor(m.host) != nil, step, progressing, a.remotePasswordPrompt(m.host))
		}
		fmt.Fprintf(&remote, "mesh=%t/%s", a.meshRequested(st.machineHost), st.meshStates[st.machineHost])
		return hubKey{width(), st.machineHost, st.projectGuideOpen, false, len(a.projectList), len(a.sessions), len(a.machines()), remote.String()}
	}
	watchUI(read, func(k hubKey) { a.projectHubBody(k.width) })
	watchUI(func() bool { return a.uiSt().machineOpen }, func(open bool) {
		if open {
			a.machineDialog()
		}
	})
}

func (a *App) projectHubBody(width float32) {
	st, p := a.uiSt(), a.palette
	if st.machineMeshPage {
		a.meshTopologyPage(width)
		return
	}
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
	_, latest := a.machineRecent(g.items)
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(lightsRowHeight), style.Padding(0, 14), style.Gap(8), style.Align(style.Center)).DragWindow().Children(func() {
			a.desktopRevealControls()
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
			if disabled {
				return
			}
			agents := t("机器 Agent 设置", "Machine agent settings")
			a.iconButton("cpu", agents, func() { a.openAgentSettingsFor(g.host) }).Tooltip(agents)
			guide := t("配置指南", "Setup guide")
			a.iconButton("help", guide, func() { st.projectGuideOpen = true }).Tooltip(guide)
			label := t("添加项目", "Add project")
			add := ui.ButtonBase().Style(style.Height(panelToolHeight), style.Padding(0, 9), style.Align(style.Center), style.Justify(style.Center), panelPrimaryStyle(p)).Label(label)
			add.Children(func() {
				ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
					ui.Icon(Chrome("plus")).Style(style.Width(12), style.Height(12), style.TextColor(p.primaryInk()))
					ui.Text(label).Style(style.FontSize(listItemFont), style.FontWeight(500), style.TextColor(p.primaryInk()))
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
		ui.ScrollView().TrackScroll(a.scrollState("projects:"+g.host)).Key("projects:"+g.host).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(16), style.Gap(10)).Children(func() {
			if g.host != "" && (disabled || a.remoteBackendFor(g.host) == nil || len(g.items) == 0) {
				a.machineConnectionRow(g)
			}
			if g.host != "" && a.meshRequested(g.host) && !disabled {
				ui.Text(meshStateText(st.meshStates[g.host])).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Wrap(true))
			}
			if len(g.items) > 0 {
				ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
					ui.Text(t("项目", "Projects")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
					ui.Text(fmt.Sprint(len(g.items))).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				})
			}
			if disabled {
				ui.Text(fmt.Sprintf(t("已停用 · %d 个项目已保留。启用机器后恢复访问。远端进程退出状态未确认。", "Disabled · %d projects retained. Enable to restore access. Remote process exit is not confirmed."), len(g.items))).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				return
			}
			if len(g.items) == 0 {
				ui.Column().Style(style.Width(style.Fill), style.Height(132), style.Align(style.Center), style.Justify(style.Center), style.Gap(6), panelCardStyle(p)).Children(func() {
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
		})
	})
	if st.projectGuideOpen {
		a.projectGuide()
	}
}

func (a *App) machineConnectionRow(g projectMachine) {
	p := a.palette
	disabled := a.isMachineDisabled(g.host)
	label, tint := a.machineStatus(g.host)
	busy, errText := a.remoteConnection(g.host)
	ui.Row().Style(style.Width(style.Fill), style.Padding(8, 12), panelCardStyle(p), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(tint))
		ui.Text(label).Style(style.FontSize(listItemFont), style.FontWeight(500), style.TextColor(p.Ink))
		if disabled {
			errText = t("已停用，不会自动建立 SSH 连接。", "Disabled; automatic SSH connections are paused.")
		} else if _, step, ok := a.remoteProgressFor(g.host); ok {
			errText = step
		}
		detail := errText
		if failureDetail := a.remoteFailureDetail(g.host); failureDetail != "" && !disabled {
			detail = failureDetail
		}
		if progressDetail := a.remoteProgressDetail(g.host); progressDetail != "" {
			detail = progressDetail
		}
		ui.Text(errText).Style(style.Grow(1), style.MinWidth(0), style.MaxLines(2), style.FontSize(metaFont), style.TextColor(p.Muted)).Tooltip(detail)
		if disabled {
			ui.Button(t("启用", "Enable")).Style(style.Height(panelToolHeight), style.FontSize(metaFont)).OnClick(func() {
				if err := a.setMachineEnabled(g.host, true); err != nil {
					a.err = err.Error()
				}
			})
			ui.Button(t("编辑", "Edit")).Style(style.Height(panelToolHeight), style.FontSize(metaFont)).OnClick(func() {
				a.openEditMachineDialog(g.host)
			})
		} else if busy {
			ui.Button(t("取消", "Cancel")).Style(style.Height(panelToolHeight), style.FontSize(metaFont)).OnClick(func() {
				a.disconnectMachine(g.host)
			})
			ui.Button(t("停用", "Disable")).Style(style.Height(panelToolHeight), style.FontSize(metaFont)).OnClick(func() {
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
			ui.Button(action).Style(style.Height(panelToolHeight), style.FontSize(metaFont)).OnClick(func() {
				a.connectMachine(g.host)
			})
			ui.Button(t("停用", "Disable")).Style(style.Height(panelToolHeight), style.FontSize(metaFont)).OnClick(func() {
				if err := a.setMachineEnabled(g.host, false); err != nil {
					a.err = err.Error()
				}
			})
		}
		if !busy && len(g.items) == 0 {
			dangerButton(t("移除机器", "Remove machine")).Style(style.Height(panelToolHeight), style.FontSize(metaFont)).OnClick(func() {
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

func (a *App) meshRequested(host string) bool {
	return slices.Contains(settingsStringList(a.settingsValues, protocol.SettingMeshHosts), host)
}
func (a *App) saveMachineMesh(old, host string, on bool) error {
	list := slices.Clone(settingsStringList(a.settingsValues, protocol.SettingMeshHosts))
	if old == host && slices.Contains(list, host) == on {
		return nil
	}
	list = slices.DeleteFunc(list, func(v string) bool { return v == old || v == host })
	if on && host != "" {
		list = append(list, host)
	}
	if err := a.saveSetting([]string{protocol.SettingMeshHosts}, stringListValue(list)); err != nil {
		return err
	}
	delete(a.uiSt().meshStates, old)
	return nil
}
func (a *App) setMeshState(host, state string) {
	st := a.uiSt()
	if st.meshStates == nil {
		st.meshStates = map[string]string{}
	}
	st.meshStates[host] = state
}
func meshStateText(state string) string {
	switch state {
	case "ready":
		return t("独立同步已验证 · 后台自启动已确认", "Independent sync verified · Remote autostart confirmed")
	case "ssh_only":
		return t("仅 SSH 连通 · 桌面离线后无法确认同步", "SSH only · Sync unavailable with desktop offline")
	case "mesh_route_unconfirmed":
		return t("组网线路待确认 · 正在检测服务器间同步", "Mesh route unconfirmed · Checking peer sync")
	case "service_unconfirmed":
		return t("组网已连接 · 远端后台自启动未确认", "Mesh connected · Remote autostart unconfirmed")
	case "detach_pending":
		return t("已移出组网 · 等待远端确认撤销", "Removed from mesh · Awaiting remote revocation")
	case "replicating":
		return t("组网同步中 · 正在补齐历史", "Mesh sync · Catching up on history")
	case "syncing":
		return t("已加入组网 · 等待手机配对或可用线路", "Mesh joined · Waiting for phone pairing or a route")
	case "joining":
		return t("正在通过 SSH 加入组网…", "Joining mesh over SSH…")
	case "conflict":
		return t("无法入网 · 服务器已有消息或属于其他工作空间，原数据已保留", "Cannot join · Existing history or another workspace detected. Data preserved.")
	case "failed":
		return t("组网未完成 · 正在重试，请确认远端后台已更新", "Mesh incomplete · Retrying. Check the remote daemon version.")
	case "phone_failed":
		return t("手机授权未同步 · 请检查配对名额和网络", "Phone access pending · Check device capacity and connectivity")
	default:
		return t("组网等待 SSH 连接", "Mesh waiting for SSH")
	}
}

// projectModeActive keeps the mesh page tied to the Projects workspace.
func (a *App) projectModeActive() bool { return a.mode() == workspace.Projects }
