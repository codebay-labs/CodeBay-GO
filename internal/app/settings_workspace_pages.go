package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Settings is a separate window. Hand operations requiring the main window to
// their existing entry point instead of creating a second controller.
func (a *App) settingsWorkspaceMain(open func()) {
	a.closeSettings()
	a.showWindow()
	open()
}

func (a *App) settingsWorkspaceLink(key, label string) {
	a.settingsSmallButton(label, "ghost").OnClick(func() { a.navigateSettingsPage(settingsPageIndex(key)) })
}

func (a *App) settingsWorkspacePage(key string) {
	switch key {
	case "daemon":
		a.settingsWorkspaceDaemon()
	case "mesh":
		a.settingsWorkspaceMesh()
	case "pairing":
		a.settingsWorkspacePairing()
	case "quota":
		a.settingsWorkspaceQuota()
	case "tasks":
		a.settingsWorkspaceTasks()
	case "inbox":
		a.settingsWorkspaceInbox()
	}
}

func (a *App) settingsWorkspaceDaemon() {
	st := a.daemonState()
	p := a.settingsPalette()
	// Read only the local status snapshot; never start or restart a service
	// simply because somebody opened a Settings page.
	if !st.snap.Probed && !st.loading {
		a.refreshDaemonStatus(false)
	}
	ui.OnCleanup(func() { st.confirmRestart = false })
	watchUI(func() string {
		return fmt.Sprintf("%v|%t|%t|%t|%t|%s|%s", st.snap, st.loading, st.restarting, st.confirmRestart, st.details, st.statusMsg, st.actionErr)
	}, func(string) {
		snap := st.snap
		label, tint := a.daemonStatusPill(st)
		detail := t("启动后可以配对手机、同步工作空间", "Start the service to pair phones and sync the workspace")
		if snap.Running && snap.StartedAt > 0 {
			detail = t("已运行 ", "Uptime ") + daemonClock(snap.StartedAt)
			if snap.PID > 0 {
				detail += fmt.Sprintf(" · PID %d", snap.PID)
			}
		}
		if !snap.Probed {
			detail = t("尚未读取服务状态", "Service status not yet available")
		}
		actionLabel := t("重启 Daemon", "Restart daemon")
		if st.restarting {
			actionLabel = t("正在重启…", "Restarting…")
		} else if snap.Probed && !snap.Running {
			actionLabel = t("启动 Daemon", "Start daemon")
		}
		ui.Row().Style(panelCardStyle(p), s.Width(s.Fill), s.Padding(16), s.Gap(12), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Width(44), s.Height(44), s.Radius(10), s.Background(hexaAlpha(p.Brand, .12)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() { ui.Icon(Chrome("power")).Style(s.Width(25), s.Height(25), s.TextColor(p.Brand)) })
			ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(4)).Children(func() {
				ui.Text(t("本机后台服务", "Local daemon")).Style(s.FontSize(17), s.FontWeight(550), s.TextColor(p.Ink))
				ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(label).Style(s.FontSize(11), s.TextColor(tint), s.Background(hexaAlpha(tint, .12)), s.Radius(10), s.Padding(3, 8))
					ui.Text(detail).Style(s.FontSize(12), s.TextColor(p.Muted), s.Wrap(true))
				})
			})
			a.settingsButton(actionLabel, "primary").Disabled(!snap.Probed || st.loading || st.restarting || st.confirmRestart).OnClick(a.requestDaemonRestart)
		})
		a.daemonRestartConfirm(st)
		if st.actionErr != "" {
			ui.Text(st.actionErr).Style(s.FontSize(12), s.TextColor(p.Red), s.Wrap(true))
		} else if st.statusMsg != "" {
			ui.Text(st.statusMsg).Style(s.FontSize(12), s.TextColor(p.Brand), s.Wrap(true))
		} else if snap.Err != "" {
			ui.Text(snap.Err).Style(s.FontSize(12), s.TextColor(p.Amber), s.Wrap(true))
		} else if snap.NeedsRestart && snap.StaleReason != "" {
			ui.Text(snap.StaleReason).Style(s.FontSize(12), s.TextColor(p.Amber), s.Wrap(true))
		}
		a.settingsSection(t("运行状态", "Runtime status"), "", func() {
			version := t("未知", "Unknown")
			if snap.DaemonVersion != "" {
				version = snap.DaemonVersion
			}
			versionDetail := t("应用与服务版本", "Application and service versions")
			if snap.NeedsRestart {
				versionDetail = t("版本或二进制不一致，需要重启", "Version or binary differs; restart required")
			}
			a.settingsRow(t("本机服务版本", "Local daemon version"), versionDetail, func() { ui.Text(version).Style(s.FontSize(12), s.TextColor(p.Muted)) })
			a.settingsRow(t("会话与任务", "Sessions and tasks"), t("终端、Agent 会话及群聊协作", "Terminals, agent sessions and group collaboration"), func() {
				value := t("未读取", "Not read")
				if snap.Probed && snap.Running {
					value = fmt.Sprintf(t("%d 终端 · %d Agent · %d 群聊", "%d terminals · %d agents · %d groups"), snap.TerminalSessions, snap.AgentSessions, snap.ChannelRunning)
				}
				ui.Text(value).Style(s.FontSize(12), s.TextColor(p.Muted))
			})
			a.settingsRow(t("远端 SSH 桥接", "Remote SSH bridges"), t("同步状态可在组网中查看", "Mesh shows synchronization status"), func() {
				if snap.Probed && snap.Running {
					ui.Text(fmt.Sprintf(t("%d / %d 已连接", "%d / %d connected"), snap.connectedHosts(), len(snap.RemoteHosts))).Style(s.FontSize(12), s.TextColor(p.Muted))
				} else {
					ui.Text(t("未读取", "Not read")).Style(s.FontSize(12), s.TextColor(p.Muted))
				}
				a.settingsWorkspaceLink("mesh", t("组网", "Mesh"))
			})
			for _, rh := range snap.RemoteHosts {
				status, color := t("已连接", "Connected"), p.Green
				if !rh.Connected && rh.Reconnecting {
					status, color = t("重连中…", "Reconnecting…"), p.Amber
				} else if !rh.Connected {
					status, color = t("异常", "Error"), p.Red
				}
				errText := ""
				if rh.Error != "" {
					errText = hostErrorReasonText(rh.ErrorReason, rh.Error)
				}
				a.settingsRow(rh.Host, errText, func() {
					ui.Text(status).Style(s.FontSize(12), s.TextColor(color))
				})
			}
			a.settingsRow(t("手机配对", "Phone pairing"), t("查看设备、线路与授权", "View devices, routes and grants"), func() { a.settingsWorkspaceLink("pairing", t("管理设备", "Manage devices")) })
		})
		a.settingsSection(t("维护", "Maintenance"), t("重启服务可能中断正在运行的任务，有活跃任务时需要确认。", "Restarting may interrupt running tasks. Active tasks require confirmation."), func() {
			checked := t("尚未检查", "Not checked")
			if snap.UpdatedAt > 0 {
				checked = t("最近检查 ", "Last checked ") + time.Unix(snap.UpdatedAt, 0).Local().Format("01-02 15:04:05")
			}
			a.settingsRow(t("服务状态", "Service status"), checked, func() {
				a.settingsSmallButton(t("刷新状态", "Refresh status"), "ghost").Disabled(st.loading || st.restarting).OnClick(func() { a.refreshDaemonStatus(true) })
				a.settingsSmallButton(t("查看日志", "View logs"), "plain").OnClick(a.openDaemonLog)
			})
			a.settingsRow(t("服务详情", "Service details"), "", func() {
				label := t("展开", "Expand")
				if st.details {
					label = t("收起", "Collapse")
				}
				a.settingsSmallButton(label, "plain").OnClick(func() { st.details = !st.details })
			})
			if st.details {
				for _, item := range []struct{ label, value, hash string }{
					{t("Daemon 版本", "Daemon version"), snap.DaemonVersion, snap.DaemonBuild},
					{t("当前应用版本", "App version"), snap.AppVersion, snap.AppBuild},
				} {
					value := item.value
					if value == "" {
						value = "—"
					}
					if h := shortBuildHash(item.hash); h != "" {
						value += " (" + h + ")"
					}
					a.settingsRow(item.label, "", func() { ui.Text(value).Style(s.FontSize(12), s.TextColor(p.Muted)).Tooltip(item.hash) })
				}
				if snap.Running && snap.StartedAt > 0 {
					a.settingsRow(t("启动时间", "Started"), "", func() {
						ui.Text(time.Unix(snap.StartedAt, 0).Format("2006-01-02 15:04:05")).Style(s.FontSize(12), s.TextColor(p.Muted))
					})
				}
				socket := snap.Socket
				if socket == "" {
					socket = a.socket()
				}
				a.settingsRow("Socket", "", func() { ui.Text(filepath.Base(socket)).Style(s.FontSize(12), s.TextColor(p.Muted)).Tooltip(socket) })
			}
		})
	})
}

func (a *App) settingsWorkspaceMesh() {
	p, st := a.settingsPalette(), a.uiSt()
	if st.meshTopology == nil && !st.meshTopologyBusy && st.meshRequestAt.IsZero() {
		a.fetchMeshTopology()
	}
	// The existing membership action refreshes the Projects page itself. When
	// only Settings is showing, refresh the topology after its committed epoch.
	epoch := st.meshRequestEpoch
	ui.OnFrame(func(ui.Frame) bool {
		if epoch != st.meshRequestEpoch {
			epoch = st.meshRequestEpoch
			if !st.meshTopologyBusy && !st.machineMeshPage {
				a.fetchMeshTopology()
			}
		}
		return true
	})
	confirmHost := settingsLocal(a, "settings-mesh-confirm-host", func() string { return "" })
	ui.OnCleanup(func() { *confirmHost = "" })
	size := ui.Current().Size()
	watchUI(func() string {
		var hosts strings.Builder
		for _, m := range a.machines() {
			fmt.Fprintf(&hosts, "%s|%s|%t|%t|%t|%s;", m.host, a.machineDisplayName(m.host), a.meshRequested(m.host), a.isMachineDisabled(m.host), a.machineUnavailable(m.host), st.meshStates[m.host])
		}
		return fmt.Sprintf("%p|%s|%t|%s|%s|%s|%s|%v", st.meshTopology, st.meshTopologyErr, st.meshTopologyBusy, st.meshActionErr, st.meshActionHost, *confirmHost, hosts.String(), size.Get().Width)
	}, func(string) {
		addMachine := func() { a.settingsWorkspaceMain(func() { a.openStudioManager(); a.openAddMachineDialog() }) }
		a.settingsPageHeader(t("工作空间组网", "Workspace mesh"), t("各节点独立保存协作数据，项目代码不会自动同步。", "Nodes retain independent collaboration data. Project source code is not synchronized."), func() {
			a.settingsIconButton("refresh", t("刷新拓扑", "Refresh topology"), "plain").Disabled(st.meshTopologyBusy).OnClick(a.fetchMeshTopology)
			a.settingsButton(t("添加机器", "Add machine"), "primary").OnClick(addMachine)
		})
		if top := st.meshTopology; top != nil {
			width := min(settingsPageMaxWidth, size.Get().Width-settingsNavWidth-2*settingsPagePadding)
			a.meshTopologyGraph(max(220, width), top)
		} else {
			a.settingsCard(func() {
				msg := t("尚未读取组网状态", "Mesh status not yet available")
				if st.meshTopologyBusy {
					msg = t("正在读取组网状态…", "Reading mesh status…")
				} else if st.meshTopologyErr != "" {
					msg = st.meshTopologyErr
				}
				ui.Text(msg).Style(s.Padding(16), s.FontSize(13), s.TextColor(p.Muted), s.Wrap(true))
			})
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			a.settingsSectionHead(t("成员管理", "Member management"), nil)
			ui.Text(t("加入后，该服务器会共享工作空间的会话、附件及适用的手机授权。仅点击加入组网后才开始。", "Joining shares workspace conversations, attachments and applicable phone grants. It only begins after selecting Join mesh.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Wrap(true))
			if st.meshActionErr != "" {
				ui.Text(st.meshActionErr).Style(s.FontSize(12), s.TextColor(p.Red), s.Wrap(true))
			}
			if *confirmHost != "" {
				ui.Column().Style(panelCardStyle(p), s.Width(s.Fill), s.Padding(12), s.Gap(8), s.BorderColor(hexaAlpha(p.Red, .3))).Children(func() {
					ui.Text(fmt.Sprintf(t("将 %s 移出工作空间？这不会删除远端历史。远端重新联网后才能确认撤销。", "Remove %s from this workspace? Its existing history is retained. Revocation reaches it when connectivity returns."), a.machineDisplayName(*confirmHost))).Style(s.FontSize(13), s.TextColor(p.Muted), s.Wrap(true))
					panelActions().Children(func() {
						a.settingsButton(t("取消", "Cancel"), "plain").OnClick(func() { *confirmHost = "" })
						a.settingsButton(t("确认退出", "Confirm leave"), "danger").OnClick(func() { host := *confirmHost; *confirmHost = ""; a.setMeshMembership(host, false) })
					})
				})
			}
			nodes := map[string]protocol.MeshTopologyNode{}
			top := st.meshTopology
			if top != nil {
				for _, node := range top.Nodes {
					if node.Host != "" {
						nodes[node.Host] = node
					}
				}
			}
			seen := 0
			for _, m := range a.machines() {
				if m.host == "" {
					continue
				}
				host := m.host
				a.meshMembershipRowWithLeave(host, nodes[host], top != nil, func() { *confirmHost = host })
				delete(nodes, m.host)
				seen++
			}
			if top != nil {
				for _, node := range top.Nodes {
					if node.Host != "" && nodes[node.Host].Retired {
						host := node.Host
						a.meshMembershipRowWithLeave(host, node, true, func() { *confirmHost = host })
						seen++
					}
				}
			}
			if seen == 0 {
				a.settingsCard(func() {
					a.settingsRow(t("还没有远程机器", "No remote machines"), t("添加机器后可加入工作空间。", "Add a machine to join the workspace."), func() {})
				})
			}
			ui.Text(t("新增空节点默认同步最近 7 天；已存在副本不裁剪。仅通过已验证的直连或 Relay 才有独立同步保证。", "New empty nodes sync the last 7 days by default. Existing replicas are retained. Independent synchronization requires a verified direct or Relay route.")).Style(s.FontSize(11.5), s.TextColor(p.Faint), s.Wrap(true))
		})
		a.settingsSection(t("移动设备", "Mobile devices"), "", func() {
			a.settingsRow(t("手机配对", "Phone pairing"), t("通过已授权节点访问工作空间。", "Access the workspace through authorized nodes."), func() { a.settingsWorkspaceLink("pairing", t("管理设备", "Manage devices")) })
		})
	})
}

// The settings page only holds a sanitized read-only snapshot. An invitation
// is created exclusively by the original pairing controller after user action.
type settingsPairingReadState struct {
	snap            daemonPairingSnapshot
	loaded, loading bool
	err             string
}

func (a *App) settingsWorkspacePairing() {
	p := a.settingsPalette()
	state := settingsLocal(a, "workspace-pairing-read", func() settingsPairingReadState { return settingsPairingReadState{} })
	refresh := func() {
		if state.loading {
			return
		}
		state.loading = true
		hook := a.pairingState().snapshotFn
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), pairingRPCSnapshotTimeout)
			defer cancel()
			var snap daemonPairingSnapshot
			var err error
			if hook != nil {
				snap, err = hook(ctx)
			} else {
				snap, err = a.pairingSnapshotRPC(ctx)
			}
			snap.Payload, snap.Code, snap.ExpiresAt = "", "", ""
			snap.RemainingMS = 0
			a.post(func() {
				state.loading = false
				state.loaded = true
				state.err = ""
				if err != nil {
					state.err = pairingErrorMessage(err)
					state.snap = daemonPairingSnapshot{}
				} else {
					state.snap = snap
				}
				if a.settingsWin != nil {
					a.settingsWin.Invalidate()
				}
			})
		}()
	}
	if !state.loaded && !state.loading {
		refresh()
	}
	manage := func() { a.openSettingsPairingPopover(false, "") }
	invite := func() { a.openSettingsPairingPopover(true, "") }
	// Reload the sanitized overview after a management or invitation session closes.
	watchUI(func() bool { st := a.pairingState(); return st.open && st.settingsOwner }, func(open bool) {
		if !open && state.loaded {
			refresh()
		}
	})
	watchUI(func() string { return fmt.Sprintf("%v|%t|%s", state.snap, state.loading, state.err) }, func(string) {
		snap := state.snap
		ui.Row().Style(panelCardStyle(p), s.Width(s.Fill), s.Padding(16), s.Gap(16), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Width(138), s.Height(138), s.Radius(12), s.Background(p.DrawerWell), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() { ui.Icon(Chrome("smartphone")).Style(s.Width(64), s.Height(64), s.TextColor(p.Brand)) })
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(func() {
				ui.Text(t("连接新设备", "Connect a new device")).Style(s.FontSize(17), s.FontWeight(550), s.TextColor(p.Ink))
				ui.Text(t("支持局域网、Tailscale 和 HTTPS 中继。生成二维码前请选择有效线路。", "Supports LAN, Tailscale and HTTPS relay. Choose an available route before generating a QR code.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Wrap(true))
				a.settingsButton(t("打开配对 · 生成二维码", "Open pairing · Generate QR"), "primary").OnClick(invite)
			})
		})
		label := t("已配对设备", "Paired devices")
		if state.loaded && state.err == "" {
			label += fmt.Sprintf(" · %d", len(snap.Devices))
		}
		a.settingsSection(label, "", func() {
			if state.loading {
				a.settingsRow(t("正在读取设备…", "Reading devices…"), "", func() {})
			} else if state.err != "" {
				a.settingsRow(t("无法读取设备", "Could not read devices"), state.err, func() { a.settingsSmallButton(t("重试", "Retry"), "plain").OnClick(refresh) })
			} else if len(snap.Devices) == 0 {
				a.settingsRow(t("暂无已配对设备", "No paired devices"), t("添加手机后可管理其权限。", "Pair a phone to manage its permissions."), func() {})
			} else {
				for _, dev := range snap.Devices {
					a.settingsRow(dev.Peer, fmt.Sprintf(t("%d 项权限 · %s", "%d permissions · %s"), len(dev.Scopes), shortPairingDeviceID(dev.ID)), func() {
						a.settingsSmallButton(t("权限与解除配对", "Permissions & unpair"), "plain").OnClick(manage)
					})
				}
			}
		})
		a.settingsSection(t("连接选项", "Connection options"), "", func() {
			a.settingsRow(t("监听端口", "Listen port"), fmt.Sprint(a.configuredPairingPort()), func() {
				a.settingsSmallButton(t("管理配对设置", "Manage pairing settings"), "plain").OnClick(manage)
			})
			if state.loaded && state.err == "" {
				relay := t("未配置", "Not configured")
				if snap.RelayURL != "" {
					relay = snap.RelayURL
				}
				a.settingsRow(t("中继地址", "Relay URL"), relay, func() {
					a.settingsSmallButton(t("管理中继", "Manage relay"), "ghost").OnClick(func() { a.openSettingsPairingPopover(false, "relay") })
				})
			}
			a.settingsRow(t("工作空间 Mesh", "Workspace Mesh"), t("检查设备可用的同步线路", "Inspect routes available to your devices"), func() { a.settingsWorkspaceLink("mesh", t("查看拓扑", "View topology")) })
		})
	})
}

func (a *App) settingsWorkspaceQuota() {
	st, p := a.quotaState(), a.settingsPalette()
	if st.expandedDetails == nil {
		st.expandedDetails = map[string]bool{}
	}
	if st.expandedModels == nil {
		st.expandedModels = map[string]bool{}
	}
	if st.tokenPeriods == nil {
		st.tokenPeriods = map[string]string{}
	}
	// Sidebar navigation, like the global shortcut, first reads the daemon's
	// cached configuration; an upstream refresh requires a deliberate action.
	if st.snapshots[st.scopeHost].UpdatedAt == 0 && !st.loading[st.scopeHost] {
		a.refreshQuotaCached(st.scopeHost)
	}
	// The settings page owns the same selection and real source editor as the
	// former overview popover. No second workspace window is opened.
	watchUI(func() string { return a.quotaViewKey(st) }, func(string) {
		host := st.scopeHost
		snapshot := st.snapshots[host].Current(time.Now())
		a.settingsPageHeader(t("订阅与额度", "Subscriptions & quota"), quotaUpdatedLabel(snapshot.UpdatedAt, st.loading[host]), func() {
			a.settingsIconButton("refresh", t("刷新额度", "Refresh quota"), "plain").Disabled(st.loading[host]).OnClick(func() { a.refreshQuota(host, true) })
			a.settingsButton(t("添加自定义额度", "Add custom quota"), "primary").OnClick(func() { a.openQuotaEditor(nil) })
		})
		choices := []settingsChoice{}
		for _, h := range a.quotaScopeHosts() {
			name := h
			if h == "" {
				name = t("本机", "Local")
			}
			choices = append(choices, settingsChoice{value: h, label: name})
		}
		if len(choices) > 1 {
			a.settingsSegmented(choices, host, func(v string) {
				st.scopeHost = v
				if st.snapshots[v].UpdatedAt == 0 {
					a.refreshQuotaCached(v)
				}
			})
		}
		if peak, ok := quotaPeak(snapshot); ok {
			a.settingsCard(func() {
				a.settingsRow(t("最高使用比例", "Highest usage"), t("当前所选机器已知额度窗口", "Known quota windows on the selected machine"), func() { ui.Text(fmt.Sprintf("%.0f%%", peak)).Style(s.FontSize(20), s.TextColor(p.Brand)) })
			})
		}
		var builtins []int
		cards := map[string]int{}
		for i, provider := range snapshot.Providers {
			if !quotaVisibleProvider(provider) {
				continue
			}
			if provider.CustomID == "" {
				builtins = append(builtins, i)
			} else {
				cards[provider.CustomID] = i
			}
		}
		if len(builtins) > 0 {
			a.settingsWorkspaceQuotaGrid(len(builtins), func(i int) { a.quotaProviderCard(st, snapshot.Providers[builtins[i]]) })
		}
		var visibleSources []quotaSourceView
		sources := quotaScopedSources(st, host)
		for _, src := range sources {
			if _, ok := cards[src.ID]; ok {
				visibleSources = append(visibleSources, src)
			}
		}
		if len(visibleSources) > 0 {
			ui.Text(t("自定义中转站", "Custom relays")).Style(panelSection(p.Ink))
			a.settingsWorkspaceQuotaGrid(len(visibleSources), func(i int) {
				src := visibleSources[i]
				a.quotaCustomCard(st, src, snapshot.Providers[cards[src.ID]])
			})
		}
		if len(builtins)+len(visibleSources) == 0 {
			a.settingsCard(func() {
				if st.loading[host] {
					a.settingsRow(t("正在查询订阅与额度…", "Checking subscriptions & balances…"), "", func() { ui.Spinner() })
				} else {
					a.settingsRow(t("暂无可显示的额度", "No quota available"), t("没有已读取的有效额度。可手动刷新或管理额度来源。", "No valid quota has been read. Refresh manually or manage sources."), nil)
				}
			})
		}
		if err := st.fetchErr[host]; err != "" {
			ui.Text(err).Style(s.FontSize(12), s.TextColor(p.Muted), s.Wrap(true))
		}
		// Configuration remains editable, even if no valid metric is shown.
		// Do not present failed endpoints as provider cards or zero balances.
		if len(sources) > 0 {
			a.settingsSection(t("管理额度来源", "Manage quota sources"), "", func() {
				for _, src := range sources {
					src := src
					a.settingsRow(src.Name, src.Protocol, func() { a.quotaSourceActions(src) })
				}
			})
		}
	})
}

// Settings-specific grid accounts for the sidebar and settings page padding,
// rather than measuring the width of a separate quota dialog.
func (a *App) settingsWorkspaceQuotaGrid(count int, render func(int)) {
	size := ui.Current().Size()
	watchUI(func() int {
		if count > 1 && min(settingsPageMaxWidth, size.Get().Width-settingsNavWidth-2*settingsPagePadding-2) >= 706 {
			return 2
		}
		return 1
	}, func(cols int) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			for i := 0; i < count; i += cols {
				start := i
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Start)).Children(func() {
					for j := start; j < min(count, start+cols); j++ {
						index := j
						ui.Column().Style(s.Width(0), s.Grow(1), s.MinWidth(0)).Children(func() { render(index) })
					}
				})
			}
		})
	})
}

func (a *App) settingsWorkspaceTasks() {
	m, p := a.bgTaskState(), a.settingsPalette()
	tab := settingsLocal(a, "workspace-task-tab", func() string { return "tasks" })
	watchUI(func() string {
		return fmt.Sprintf("%d|%s|%t|%d", m.rev, *tab, m.errorsOnly, len(a.remoteBackgroundTasks()))
	}, func(string) {
		a.settingsPageHeader(t("后台任务与日志", "Background tasks & logs"), t("查看运行进度、错误和后台服务事件。", "Inspect progress, errors and service events."), nil)
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
			a.settingsSegmented([]settingsChoice{{value: "tasks", label: t("后台任务", "Background tasks")}, {value: "logs", label: t("日志与错误", "Logs & errors")}}, *tab, func(v string) { *tab = v })
			ui.Spacer()
			if *tab == "tasks" {
				a.settingsSmallButton(t("清空已完成", "Clear finished"), "ghost").OnClick(a.clearFinishedBgTasks)
			} else {
				panelChoice(p, t("仅错误", "Errors only"), m.errorsOnly, compactChoice).OnClick(func() { m.errorsOnly = !m.errorsOnly; m.rev++ })
				a.settingsSmallButton(t("清空日志", "Clear logs"), "ghost").OnClick(a.clearBgEvents)
			}
		})
		if *tab == "tasks" {
			tasks := append(append([]*bgTask(nil), m.tasks...), a.remoteBackgroundTasks()...)
			if len(tasks) == 0 {
				a.settingsCard(func() { a.settingsRow(t("暂无后台任务", "No background tasks"), "", func() {}) })
			}
			for _, task := range tasks {
				a.bgTaskCardViewWithOpen(m, task, p, time.Now(), a.settingsWorkspaceMain)
			}
			a.settingsActiveSessionLinks()
		} else {
			shown := 0
			for _, ev := range m.events {
				if m.errorsOnly && ev.Level != bgEventError {
					continue
				}
				shown++
				a.bgEventCardView(ev, p)
			}
			if shown == 0 {
				a.settingsCard(func() { a.settingsRow(t("暂无错误或事件日志", "No errors or event logs"), "", func() {}) })
			}
		}
	})
}

func (a *App) settingsWorkspaceInbox() {
	m := a.bgTaskState()
	p := a.settingsPalette()
	approvals := settingsLocal(a, "workspace-inbox-approvals", func() bool { return false })
	watchUI(func() bool { return *approvals }, func(showApprovals bool) {
		selected := "notices"
		if showApprovals {
			selected = "approvals"
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
			a.settingsSegmented([]settingsChoice{
				{value: "notices", label: t("通知", "Notifications")},
				{value: "approvals", label: t("审批与追问", "Approvals & questions")},
			}, selected, func(v string) {
				*approvals = v == "approvals"
				if *approvals {
					a.prepareSettingsApprovals()
				}
			})
			ui.Spacer()
			a.settingsWorkspaceLink("notifications", t("通知偏好", "Notification preferences"))
		})
		if showApprovals {
			a.desktopQueue()
			return
		}
		watchUI(func() string { return fmt.Sprintf("%d|%d", m.rev, m.inbox.filter) }, func(string) {
			ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
				for i, label := range []string{t("全部", "All"), t("未读", "Unread"), t("待处理", "Pending"), t("异常", "Issues")} {
					panelChoice(p, label, i == m.inbox.filter, compactChoice).OnClick(func() { m.inbox.filter = i; m.rev++ })
				}
				ui.Spacer()
				ui.Textf(t("%d 条未读", "%d unread"), m.unreadNotices()).Style(s.TextColor(p.Muted), s.FontSize(12))
				a.settingsSmallButton(t("全部已读", "Mark all read"), "ghost").OnClick(func() {
					for i := range m.inbox.items {
						m.inbox.items[i].read = true
					}
					m.rev++
				})
			})
			shown := 0
			for _, it := range m.inbox.items {
				if m.inbox.filter == 1 && it.read || m.inbox.filter == 2 && !a.pendingNotice(it.target) || m.inbox.filter == 3 && !it.failed {
					continue
				}
				shown++
				a.settingsCard(func() {
					a.noticeRowWithVisit(it, false, func(dst noticeTarget) {
						// A settings-related notification stays in this window;
						// conversation and machine targets open their workspace.
						if dst.tab != "" || dst.topic != "" || (dst.kind == noticeMesh && !a.meshRequested(dst.host)) {
							a.settingsWorkspaceMain(func() { a.visitNotice(dst) })
						} else {
							a.visitNotice(dst)
						}
					})
				})
			}
			if shown == 0 {
				a.settingsCard(func() { a.settingsRow(t("暂无通知", "No notifications"), "", func() {}) })
			}
		})
	})
}
