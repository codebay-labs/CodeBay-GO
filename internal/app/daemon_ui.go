package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	codebay "github.com/codebay-labs/codebay-go"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	daemonPopoverWidth float32 = 392
	daemonPopoverMaxH  float32 = 520
)

type daemonRemoteHostStatus struct {
	Host         string `json:"host"`
	Connected    bool   `json:"connected"`
	Reconnecting bool   `json:"reconnecting,omitempty"`
	Error        string `json:"error,omitempty"`
	ErrorReason  string `json:"error_reason,omitempty"`
}

type daemonSnapshot struct {
	Probed           bool
	Running          bool
	Socket           string
	DaemonVersion    string
	AppVersion       string
	DaemonBuild      string
	AppBuild         string
	NeedsRestart     bool
	StaleReason      string
	CanShutdown      bool
	PID              int
	StartedAt        int64
	Protocol         uint8
	TerminalSessions int
	AgentSessions    int
	ChannelRunning   int
	RemoteHosts      []daemonRemoteHostStatus
	UpdatedAt        int64
	Err              string
}

type daemonUIState struct {
	open           bool
	loading        bool
	restarting     bool
	confirmRestart bool
	details        bool
	statusMsg      string
	actionErr      string
	snap           daemonSnapshot

	// Optional hooks injected by unit tests; nil in production.
	probeFn   func(ctx context.Context) daemonSnapshot
	restartFn func(ctx context.Context, startOnly bool) (daemonSnapshot, error)
	openLogFn func(path string)
}

func (a *App) daemonState() *daemonUIState {
	if a.daemonUI == nil {
		a.daemonUI = &daemonUIState{}
	}
	return a.daemonUI
}

func shortBuildHash(h string) string {
	h = strings.TrimSpace(h)
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

func formatDaemonUptime(startedAt int64, now time.Time) string {
	if startedAt <= 0 {
		return ""
	}
	d := now.Sub(time.Unix(startedAt, 0))
	if d < 0 {
		d = 0
	}
	totalMinutes := int(d.Minutes())
	if totalMinutes < 1 {
		return t("<1 分钟", "<1m")
	}
	if totalMinutes < 60 {
		return fmt.Sprintf(t("%d 分钟", "%dm"), totalMinutes)
	}
	hours := totalMinutes / 60
	minutes := totalMinutes % 60
	if hours < 24 {
		if minutes == 0 {
			return fmt.Sprintf(t("%d 小时", "%dh"), hours)
		}
		return fmt.Sprintf(t("%d 小时 %d 分钟", "%dh %dm"), hours, minutes)
	}
	days := hours / 24
	remHours := hours % 24
	if remHours == 0 {
		return fmt.Sprintf(t("%d 天", "%dd"), days)
	}
	return fmt.Sprintf(t("%d 天 %d 小时", "%dd %dh"), days, remHours)
}

func evaluateDaemonStale(desc protocol.DescribeResult, appVersion, appBuild, socket string) (bool, string) {
	if desc.Build != "" && appBuild != "" && desc.Build != appBuild {
		return true, t("二进制版本与应用不一致，建议重启", "Binary differs from app; restart recommended")
	}
	if appVersion != "" && desc.Version != appVersion {
		return true, t("Daemon 版本落后于当前应用，建议重启", "Daemon version differs from app; restart recommended")
	}
	if legacyFeishuDaemon(desc.Methods) || staleChannelsDaemon(desc.Methods) || !hasAllMethods(desc.Methods, localRequiredMethods) {
		return true, t("缺少当前版本所需接口，建议重启升级", "Missing methods required by this build; restart to upgrade")
	}
	if socket != "" && socket != paths.DaemonSocket() {
		return true, t("运行在临时版本 Socket 上，重启可切回默认 Socket", "Running on build-specific socket; restart to reclaim default socket")
	}
	return false, ""
}

func (a *App) probeLocalDaemonSnapshot(ctx context.Context, socket string) daemonSnapshot {
	snap := daemonSnapshot{
		Probed:     true,
		Socket:     socket,
		AppVersion: codebay.Version,
		AppBuild:   codebay.BuildStamp(),
		UpdatedAt:  time.Now().Unix(),
	}
	client, err := dialDaemon(ctx, socket)
	if err != nil {
		snap.Err = err.Error()
		return snap
	}
	defer client.Close()
	snap.Running = true

	var desc protocol.DescribeResult
	if err := client.rpc(ctx, "describe", nil, &desc); err != nil {
		snap.Err = err.Error()
		return snap
	}
	snap.DaemonVersion = desc.Version
	snap.DaemonBuild = desc.Build
	snap.PID = desc.PID
	snap.StartedAt = desc.StartedAt
	snap.Protocol = desc.Protocol
	for _, m := range desc.Methods {
		if m == "daemon.shutdown" {
			snap.CanShutdown = true
			break
		}
	}
	snap.NeedsRestart, snap.StaleReason = evaluateDaemonStale(desc, snap.AppVersion, snap.AppBuild, socket)

	if sessions, err := client.List(ctx); err == nil {
		snap.TerminalSessions = len(sessions)
	}
	var agents struct {
		Sessions []any `json:"sessions"`
	}
	if err := client.rpc(ctx, "agent.list", nil, &agents); err == nil {
		snap.AgentSessions = len(agents.Sessions)
	}
	if hasAllMethods(desc.Methods, []string{protocol.MethodChannelsRuntimeSnapshot}) {
		var rt channelRuntimeSnapshot
		if err := client.rpc(ctx, protocol.MethodChannelsRuntimeSnapshot, nil, &rt); err == nil {
			snap.ChannelRunning = rt.RunningCount
		}
	}
	hostsFromRouter := false
	if hasAllMethods(desc.Methods, []string{protocol.MethodHostsList}) {
		var list protocol.HostsListResult
		if err := client.rpc(ctx, protocol.MethodHostsList, nil, &list); err == nil {
			hosts := make([]daemonRemoteHostStatus, 0, len(list.Hosts))
			for _, s := range list.Hosts {
				host := strings.TrimSpace(s.Host)
				if host == "" {
					continue
				}
				hs := daemonRemoteHostStatus{Host: host, Connected: s.Connected}
				if !s.Connected {
					hs.Reconnecting = s.Reconnecting || s.Connecting
					if s.Error != nil || s.Auth.Pending || s.Auth.Declined || s.State == protocol.HostStateFailed {
						if e := hostFailureFromStatus(s); e != nil {
							hs.Error = e.diagnostic
							hs.ErrorReason = e.reason
							if hs.Error == "" {
								hs.Error = e.reason
							}
						}
					}
				}
				hosts = append(hosts, hs)
			}
			sort.Slice(hosts, func(i, j int) bool { return hosts[i].Host < hosts[j].Host })
			snap.RemoteHosts = hosts
			hostsFromRouter = true
		}
	}
	if !hostsFromRouter && hasAllMethods(desc.Methods, []string{protocol.MethodChannelsRemoteStatus}) {
		var remoteMap map[string]daemonRemoteHostStatus
		if err := client.rpc(ctx, protocol.MethodChannelsRemoteStatus, nil, &remoteMap); err == nil && len(remoteMap) > 0 {
			hosts := make([]daemonRemoteHostStatus, 0, len(remoteMap))
			for host, hs := range remoteMap {
				if hs.Host == "" {
					hs.Host = host
				}
				hosts = append(hosts, hs)
			}
			sort.Slice(hosts, func(i, j int) bool { return hosts[i].Host < hosts[j].Host })
			snap.RemoteHosts = hosts
		}
	}
	return snap
}

func (a *App) refreshDaemonStatus(clearNotices bool) {
	st := a.daemonState()
	if st.loading || st.restarting {
		return
	}
	st.loading = true
	if clearNotices {
		st.actionErr = ""
		st.statusMsg = ""
	}
	socket := a.socket()
	probeFn := st.probeFn
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		defer cancel()
		var snap daemonSnapshot
		if probeFn != nil {
			snap = probeFn(ctx)
		} else {
			snap = a.probeLocalDaemonSnapshot(ctx, socket)
		}
		a.post(func() {
			snap.RemoteHosts = a.mergeWindowRemoteHosts(snap.RemoteHosts)
			st.loading = false
			st.snap = snap
		})
	}()
}

// mergeWindowRemoteHosts hides hosts disabled in settings (even when talking
// to an older daemon) and includes active or connecting window-level SSH hosts
// that do not have a channel member attached (such as project-only machines).
func (a *App) mergeWindowRemoteHosts(daemonHosts []daemonRemoteHostStatus) []daemonRemoteHostStatus {
	merged := make(map[string]daemonRemoteHostStatus, len(daemonHosts))
	for _, h := range daemonHosts {
		host := strings.TrimSpace(h.Host)
		if host == "" || a.isMachineDisabled(host) {
			continue
		}
		h.Host = host
		merged[host] = h
	}
	a.remotesMu.Lock()
	for host, backend := range a.remotes {
		h := strings.TrimSpace(host)
		if h == "" || backend == nil || a.isMachineDisabled(h) {
			continue
		}
		merged[h] = daemonRemoteHostStatus{Host: h, Connected: true}
	}
	for host, rs := range a.remoteStates {
		h := strings.TrimSpace(host)
		if h == "" || rs == nil || a.isMachineDisabled(h) {
			continue
		}
		if cur, ok := merged[h]; ok && cur.Connected {
			continue
		}
		if rs.connecting {
			merged[h] = daemonRemoteHostStatus{Host: h, Connected: false, Reconnecting: true}
		} else if rs.err != "" {
			if _, ok := merged[h]; !ok {
				merged[h] = daemonRemoteHostStatus{Host: h, Connected: false, Error: rs.err}
			}
		}
	}
	a.remotesMu.Unlock()
	if len(merged) == 0 {
		return nil
	}
	out := make([]daemonRemoteHostStatus, 0, len(merged))
	for _, hs := range merged {
		out = append(out, hs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

func (a *App) requestDaemonRestart() {
	st := a.daemonState()
	if st.restarting {
		return
	}
	active := st.snap.TerminalSessions + st.snap.AgentSessions + st.snap.ChannelRunning
	if st.snap.Running && active > 0 && !st.confirmRestart {
		st.confirmRestart = true
		return
	}
	a.executeDaemonRestart(!st.snap.Running)
}

func (a *App) executeDaemonRestart(startOnly bool) {
	st := a.daemonState()
	if st.restarting {
		return
	}
	st.restarting = true
	st.confirmRestart = false
	st.actionErr = ""
	st.statusMsg = ""
	// Keep the restarting/starting state visible while the daemon is brought
	// back, and make sure every terminal branch below clears it.
	a.daemonStarting = true
	a.invalidateMainWindow()

	oldSocket := a.socket()
	restartFn := st.restartFn
	if restartFn == nil {
		// Close existing links on the UI thread before shutdown so the old
		// agentClient reconnect loop cannot race against daemon replacement.
		if a.agentRPC != nil {
			a.agentRPC.Close()
			a.agentRPC = nil
		}
		if a.daemon != nil {
			a.daemon.closeAll()
			a.daemon = nil
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		if restartFn != nil {
			fresh, err := restartFn(ctx, startOnly)
			a.post(func() {
				st.restarting = false
				if fresh.Probed {
					st.snap = fresh
				}
				if err != nil {
					a.daemonStarting = false
					st.actionErr = err.Error()
					if !fresh.Running {
						a.markDaemonUnavailable(err)
					}
					return
				}
				a.clearDaemonUnavailable()
				a.daemonStarting = false
				a.agentDisconnected = false
				if startOnly {
					st.statusMsg = t("后台服务已启动", "Daemon started")
				} else {
					st.statusMsg = t("后台服务已重启", "Daemon restarted")
				}
			})
			return
		}

		targetSocket, fresh, err := a.restartLocalDaemonProcess(oldSocket, startOnly)
		var recoverSocket string
		if err != nil {
			if selected, running, probeErr := a.chooseLocalDaemon(); probeErr == nil && running {
				recoverSocket = selected
			}
		}
		a.post(func() {
			st.restarting = false
			if fresh.Probed {
				st.snap = fresh
			}
			a.daemonStarting = false
			if err != nil {
				// Reconnect only to the single verified compatible owner.
				if recoverSocket != "" {
					a.daemonSocket = recoverSocket
					a.agentDisconnected = false
					a.useDaemon()
				} else {
					a.markDaemonUnavailable(err)
				}
				st.actionErr = err.Error()
				return
			}
			a.daemonSocket = targetSocket
			a.agentDisconnected = false
			a.useDaemon()
			if startOnly {
				st.statusMsg = t("后台服务已启动", "Daemon started")
			} else {
				st.statusMsg = t("后台服务已重启", "Daemon restarted")
			}
		})
	}()
}

func (a *App) restartLocalDaemonProcess(oldSocket string, startOnly bool) (string, daemonSnapshot, error) {
	selected, running, err := a.chooseLocalDaemon()
	if err != nil {
		return selected, daemonSnapshot{}, err
	}
	if startOnly && running {
		ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		defer cancel()
		fresh := a.probeLocalDaemonSnapshot(ctx, selected)
		if !fresh.Running || fresh.Err != "" {
			return selected, fresh, errors.New(t("后台服务未准备就绪，请稍后重试", "Daemon is not ready; retry shortly"))
		}
		return selected, fresh, nil
	}
	if running && selected != oldSocket {
		return selected, daemonSnapshot{}, errors.New(t("后台服务已变化，请重试", "Daemon owner changed; retry"))
	}
	if !startOnly && running {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		client, err := dialDaemon(ctx, oldSocket)
		cancel()
		if err == nil {
			var desc protocol.DescribeResult
			descCtx, descCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			descErr := client.rpc(descCtx, "describe", nil, &desc)
			descCancel()
			if descErr != nil {
				client.Close()
				return oldSocket, daemonSnapshot{}, fmt.Errorf(t("读取 Daemon 信息失败：%v", "Failed to describe daemon: %v"), descErr)
			}
			if !hasAllMethods(desc.Methods, localRequiredMethods) || legacyFeishuDaemon(desc.Methods) || staleChannelsDaemon(desc.Methods) {
				client.Close()
				return oldSocket, daemonSnapshot{}, errors.New(t("旧版后台服务无法安全接管，请保留正在执行的任务", "Cannot safely adopt the older daemon; preserve its running tasks"))
			}
			canStop := false
			for _, m := range desc.Methods {
				if m == "daemon.shutdown" {
					canStop = true
					break
				}
			}
			if !canStop {
				client.Close()
				return oldSocket, daemonSnapshot{}, errors.New(t("当前运行的旧版 Daemon 不支持在线重启，请先手动结束旧进程", "Running daemon does not support remote shutdown; stop it manually"))
			}
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			stopErr := client.rpc(stopCtx, "daemon.shutdown", nil, nil)
			stopCancel()
			client.Close()
			if stopErr != nil {
				return oldSocket, daemonSnapshot{}, fmt.Errorf(t("发送停止请求失败：%v", "Failed to stop daemon: %v"), stopErr)
			}
			stopped := false
			for range 50 {
				time.Sleep(80 * time.Millisecond)
				pingCtx, pingCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				c, dialErr := dialDaemon(pingCtx, oldSocket)
				pingCancel()
				if dialErr != nil {
					stopped = true
					break
				}
				c.Close()
			}
			if !stopped {
				return oldSocket, daemonSnapshot{}, errors.New(t("等待旧 Daemon 退出超时", "Timed out waiting for old daemon to exit"))
			}
		}
	}

	targetSocket, running, err := a.chooseLocalDaemon()
	if err != nil {
		return targetSocket, daemonSnapshot{}, err
	}
	if running {
		return targetSocket, daemonSnapshot{}, errors.New(t("旧后台服务尚未退出，请稍后重试", "The previous daemon has not exited; retry shortly"))
	}

	binary, args := daemonCommand(targetSocket)
	if binary == "" {
		return targetSocket, daemonSnapshot{}, errors.New(t("找不到可执行文件路径，无法启动 Daemon", "Cannot locate executable to start daemon"))
	}
	cmd := exec.Command(binary, args...)
	cmd.Env = os.Environ()
	if logFile := daemonLogFile(); logFile != nil {
		cmd.Stdout, cmd.Stderr = logFile, logFile
		defer logFile.Close()
	}
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return targetSocket, daemonSnapshot{}, fmt.Errorf(t("启动 Daemon 失败：%v", "Failed to start daemon: %v"), err)
	}

	ready := false
	for range 40 {
		time.Sleep(150 * time.Millisecond)
		pingCtx, pingCancel := context.WithTimeout(context.Background(), time.Second)
		client, err := dialDaemon(pingCtx, targetSocket)
		if err == nil {
			var desc protocol.DescribeResult
			descErr := client.rpc(pingCtx, "describe", nil, &desc)
			client.Close()
			pingCancel()
			if descErr == nil {
				selected, running, err := a.chooseLocalDaemon()
				if err != nil {
					return selected, daemonSnapshot{}, err
				}
				if running && selected == targetSocket {
					ready = true
					break
				}
			}
			continue
		}
		pingCancel()
	}
	if !ready {
		return targetSocket, daemonSnapshot{}, errors.New(t("新 Daemon 启动超时，请查看日志", "Timed out waiting for new daemon; check daemon.log"))
	}

	probeCtx, probeCancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer probeCancel()
	fresh := a.probeLocalDaemonSnapshot(probeCtx, targetSocket)
	return targetSocket, fresh, nil
}

func (a *App) openDaemonLog() {
	st := a.daemonState()
	path := daemonLogPath()
	if st.openLogFn != nil {
		st.openLogFn(path)
		return
	}
	if path == "" {
		st.actionErr = t("无法定位日志目录", "Cannot locate log directory")
		return
	}
	mygo.Shell.ShowItemInFolder(path)
}

func (a *App) toggleDaemonPopover() {
	st := a.daemonState()
	if st.open {
		st.open = false
		st.confirmRestart = false
		return
	}
	if a.quota != nil {
		a.quota.open = false
		a.quota.editing = false
	}
	a.closePairingPopover()
	st.open = true
	st.details = false
	st.confirmRestart = false
	a.refreshDaemonStatus(false)
}

func (snap daemonSnapshot) connectedHosts() int {
	n := 0
	for _, host := range snap.RemoteHosts {
		if host.Connected {
			n++
		}
	}
	return n
}

type daemonIndicator struct {
	glyph, tip string
	ink        style.Color
}

func (a *App) daemonIndicator() daemonIndicator {
	st := a.daemonState()
	snap := st.snap
	label, _ := a.daemonStatusPill(st)
	connected := snap.connectedHosts()
	p := a.palette
	mark := daemonIndicator{"ellipsis", t("后台服务", "Daemon") + " · " + label, p.RailToolGlyph}
	switch {
	case st.restarting || (!snap.Probed && st.loading):
		mark.glyph = "refresh"
	case a.agentDisconnected || (snap.Probed && !snap.Running):
		mark.glyph, mark.ink = "x", mixColor(p.RailToolGlyph, p.Red, 0.48)
	case !snap.Probed:
	case snap.NeedsRestart || snap.Err != "" || connected < len(snap.RemoteHosts):
		mark.glyph, mark.ink = "alert", mixColor(p.RailToolGlyph, p.Amber, 0.48)
	default:
		mark.glyph, mark.ink = "check", mixColor(p.RailToolGlyph, p.Green, 0.48)
	}
	if n := len(snap.RemoteHosts); n > 0 {
		mark.tip += fmt.Sprintf(" · SSH %d/%d", connected, n)
	}
	return mark
}

func (a *App) daemonRailButton() {
	type railState struct {
		mark       daemonIndicator
		open, dark bool
	}
	watchUI(func() railState {
		return railState{a.daemonIndicator(), a.daemonState().open, a.palette.Dark}
	}, func(v railState) { a.daemonRailButtonView(v.mark) })
}

func (a *App) daemonRailButtonView(mark daemonIndicator) {
	p := a.palette
	btn := ui.ButtonBase().Style(
		style.Width(36), style.Height(32), style.Radius(8), style.NoShrink(true),
		style.Justify(style.Center), style.Align(style.Center),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Shadow: true}),
	).Label(t("后台服务", "Daemon"))
	a.railTooltip(btn, mark.tip)
	if a.daemonState().open {
		btn.Style(style.Background(p.RailToolHover))
	}
	btn.Style(style.Hover(style.Background(p.RailToolHover)))
	btn.Children(func() {
		if svg := Chrome(mark.glyph); svg != nil {
			ui.Icon(svg).Style(style.Width(20), style.Height(20), style.TextColor(mark.ink))
		}
	})
	btn.OnClick(func() {
		a.toggleDaemonPopover()
	})
}

func (a *App) daemonPopover() {
	a.bindUIContext()
	// Poll while visible and follow an in-flight reconnect even after dismissal.
	// Idle, closed popovers do not schedule any work.
	watchUI(func() time.Duration {
		st := a.daemonState()
		if st.loading || st.restarting || st.confirmRestart {
			return 0
		}
		for _, host := range st.snap.RemoteHosts {
			if host.Reconnecting {
				return 5 * time.Second
			}
		}
		if st.open {
			return 10 * time.Second
		}
		return 0
	}, func(delay time.Duration) {
		if delay == 0 {
			return
		}
		ctx := ui.Current()
		var cancel func()
		var poll func()
		poll = func() {
			st := a.daemonState()
			if !st.confirmRestart {
				a.refreshDaemonStatus(false)
			}
			cancel = ctx.After(delay, poll)
		}
		cancel = ctx.After(delay, poll)
		ui.OnCleanup(func() { cancel() })
	})
	watchUI(a.daemonPopoverKey, func(string) {
		st := a.daemonState()
		if !st.open {
			return
		}
		a.daemonPopoverView(st)
	})
}

func (a *App) daemonPopoverView(st *daemonUIState) {
	p := a.palette
	ui.Overlay(func() {
		panel := ui.Column().Key("daemon-popover").Style(
			style.Position(style.Absolute),
			style.Left(activityRailWidth+10), style.Bottom(14),
			style.Width(dialogWidth(daemonPopoverWidth, activityRailWidth+24)),
			style.MaxHeight(dialogHeight(daemonPopoverMaxH, 28)),
			floatingPanel(p),
			style.Background(p.PopoverGround),
			style.Overflow(style.Clip),
		)
		// Make the panel itself a hit target in gaps between interactive children.
		panel.OnHover(func(bool) {})
		panel.OverlayShortcut(0, ui.KeyEscape, func() {
			st.open = false
			st.confirmRestart = false
		})
		panel.Children(func() {
			a.daemonPopoverBody(st)
			a.daemonRestartConfirm(st)
			a.daemonPopoverFooter(st)
		})
		panel.OnPressOutside(func() {
			st.open = false
			st.confirmRestart = false
		})
	})
}

func (a *App) daemonPopoverKey() string {
	st := a.daemonState()
	if !st.open {
		return "closed"
	}
	remotes, _ := json.Marshal(st.snap.RemoteHosts)
	return uiLanguage() + "|" + fmt.Sprintf("%t|%t|%t|%t|%s|%s|%t|%t|%t|%s|%s|%s|%s|%s|%d|%d|%d|%d|%d|%s|%t|%t|%t|%s|%s",
		st.open, st.loading && !st.snap.Probed, st.restarting, st.confirmRestart,
		st.statusMsg, st.actionErr,
		st.snap.Probed, st.snap.Running, st.snap.NeedsRestart,
		st.snap.StaleReason, st.snap.DaemonVersion, st.snap.AppVersion,
		st.snap.DaemonBuild, st.snap.AppBuild,
		st.snap.PID, st.snap.StartedAt,
		st.snap.TerminalSessions, st.snap.AgentSessions, st.snap.ChannelRunning,
		remotes, a.palette.Dark, st.details, a.agentDisconnected, st.snap.Err, st.snap.Socket)
}

func (a *App) daemonStatusPill(st *daemonUIState) (label string, color style.Color) {
	p := a.palette
	snap := st.snap
	switch {
	case st.restarting:
		return t("重启中…", "Restarting…"), p.Amber
	case !snap.Probed && st.loading:
		return t("检测中…", "Checking…"), p.Muted
	case !snap.Probed:
		return t("未知", "Unknown"), p.Muted
	case !snap.Running:
		return t("未运行", "Stopped"), p.Red
	case a.agentDisconnected:
		return t("连接中断", "Disconnected"), p.Red
	case snap.Err != "":
		return t("检测异常", "Check failed"), p.Amber
	case snap.NeedsRestart:
		return t("需重启升级", "Restart needed"), p.Amber
	default:
		return t("运行中", "Running"), p.Green
	}
}

func daemonTint(c style.Color, alpha float32) style.Color {
	return style.RGBA(c.R, c.G, c.B, alpha)
}

func statusCardColor(p Palette) style.Color { return p.Surface }

func daemonClock(start int64) string {
	seconds := max(int64(0), time.Now().Unix()-start)
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

func (a *App) daemonPopoverHeader(st *daemonUIState) {
	p, snap := a.palette, st.snap
	label, color := a.daemonStatusPill(st)
	bg := statusCardColor(p)
	accent := p.Brand
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(114), style.Padding(14, 16), panelCardStyle(p), style.Background(bg), style.Overflow(style.Clip), style.Align(style.Center)).Children(func() {
		badge := Chrome("daemon-badge")
		ui.Icon(badge).Style(style.Position(style.Absolute), style.Right(-40), style.Top(-39), style.Width(176), style.Height(176), style.TextColor(mixColor(bg, accent, 0.12)))
		ui.Column().Style(style.Grow(1), style.Gap(6)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Text(t("后台服务", "Daemon")).Style(panelTitle(p.Ink))
				ink := color
				if !p.Dark {
					ink = mixColor(color, hex(0), 0.32)
				}
				ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Padding(3, 8), style.Radius(12), style.Background(daemonTint(color, 0.17))).Children(func() {
					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(color))
					ui.Text(label).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(ink))
				})
			})
			clock := ui.NewSignal("--:--:--")
			if snap.Running && snap.StartedAt > 0 && !st.restarting {
				ctx := ui.Current()
				var cancel func()
				var tick func()
				tick = func() {
					clock.Set(daemonClock(snap.StartedAt))
					cancel = ctx.After(time.Second, tick)
				}
				tick()
				ui.OnCleanup(func() { cancel() })
			}
			ui.Text(clock).Style(style.FontSize(26), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true)).Tooltip(formatDaemonUptime(snap.StartedAt, time.Now()))
			caption := t("运行时长", "Uptime")
			if snap.Running && snap.PID > 0 {
				caption += fmt.Sprintf("   ·   PID %d", snap.PID)
			}
			ui.Text(caption).Style(style.FontSize(11), style.TextColor(p.Muted))
		})
		btn := ui.ButtonBase().Style(style.Width(34), style.Height(34), style.Align(style.Center), style.Justify(style.Center), panelPrimaryStyle(p)).Label(t("刷新状态", "Refresh status")).Tooltip(t("重新检测 Daemon 状态", "Re-check daemon status"))
		btn.Children(func() {
			watchUI(func() bool { return st.loading || st.restarting }, func(busy bool) {
				if busy {
					ui.Spinner().Style(style.FontSize(18), style.TextColor(p.primaryInk()))
				} else {
					ui.Icon(Chrome("refresh")).Style(style.Width(21), style.Height(21), style.TextColor(p.primaryInk()))
				}
			})
		})
		btn.OnClick(func() { a.refreshDaemonStatus(true) })
	})
	if !snap.Running {
		return
	}
	ui.Row().Style(style.Width(style.Fill), style.Padding(12, 0), panelCardStyle(p), style.Background(bg), style.Align(style.Center)).Children(func() {
		for i, item := range []struct {
			label string
			count int
		}{
			{t("终端", "Terminals"), snap.TerminalSessions},
			{t("Agent", "Agents"), snap.AgentSessions},
			{t("运行中群聊", "Active groups"), snap.ChannelRunning},
		} {
			if i > 0 {
				ui.Box().Style(style.Width(1), style.Height(26), style.Background(p.Hairline))
			}
			ui.Column().Style(style.Width(0), style.Grow(1), style.Align(style.Center), style.Gap(3)).Children(func() {
				ui.Textf("%d", item.count).Style(style.FontSize(18), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Text(item.label).Style(style.FontSize(11), style.TextColor(p.Muted))
			})
		}
	})
}

func (a *App) daemonBanner(text string, color style.Color) {
	ui.Row().Style(
		style.Width(style.Fill), style.Padding(8, 10), style.Radius(9),
		style.Background(daemonTint(color, 0.12)),
		style.BorderWidth(1), style.BorderColor(daemonTint(color, 0.25)),
		style.Gap(7), style.Align(style.Start),
	).Children(func() {
		ui.Box().Style(style.Width(5), style.Height(5), style.Radius(2.5), style.Background(color), style.Margin(5, 0, 0, 0), style.NoShrink(true))
		ui.Text(text).Style(style.Grow(1), style.FontSize(11.5), style.TextColor(color))
	})
}

func (a *App) daemonInfoRow(label, value string, valueColor style.Color, tip string) {
	p := a.palette
	row := ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center))
	if tip != "" {
		row.Tooltip(tip)
	}
	row.Children(func() {
		ui.Text(label).Style(style.FontSize(11.5), style.TextColor(p.Muted), style.NoShrink(true))
		ui.Box().Style(style.Grow(1))
		ui.Text(value).Style(style.FontSize(11.5), style.FontWeight(500), style.TextColor(valueColor), style.SingleLine(true), style.Ellipsis("…"))
	})
}

func (a *App) daemonPopoverBody(st *daemonUIState) {
	p := a.palette
	snap := st.snap
	maxH := daemonPopoverMaxH - 58
	reserved := float32(28 + 58)
	if st.confirmRestart {
		maxH -= 132
		reserved += 132
	}
	ui.ScrollView().TrackScroll(a.scrollState("daemon-popover")).Style(style.Width(style.Fill), style.MaxHeight(dialogHeight(maxH, reserved))).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 12, 0, 12), style.Gap(9)).Children(func() {
			a.daemonPopoverHeader(st)
			if st.actionErr != "" {
				a.daemonBanner(st.actionErr, p.Red)
			} else if st.statusMsg != "" {
				a.daemonBanner(st.statusMsg, p.Green)
			} else if snap.Probed && !snap.Running {
				a.daemonBanner(t("后台服务未运行，关闭窗口后飞书与终端会话将无法保持", "Daemon is stopped; sessions and Feishu won't stay alive when the window closes"), p.Red)
			} else if snap.Err != "" {
				a.daemonBanner(snap.Err, p.Amber)
			} else if snap.Probed && snap.NeedsRestart && snap.StaleReason != "" {
				a.daemonBanner(snap.StaleReason, p.Amber)
			}

			// Remote SSH bridge status card.
			if len(snap.RemoteHosts) > 0 {
				ui.Column().Style(
					style.Width(style.Fill), style.Padding(panelCardPadY, panelCardPadX), style.Gap(10),
					panelCardStyle(p),
				).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7)).Children(func() {
						ui.Icon(Chrome("terminal")).Style(style.Width(14), style.Height(14), style.TextColor(p.Muted))
						ui.Text(t("远端 SSH 桥接", "Remote SSH bridges")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink))
						ui.Spacer()
						ui.Textf("%d / %d", snap.connectedHosts(), len(snap.RemoteHosts)).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.Muted))
					})
					for _, rh := range snap.RemoteHosts {
						dotColor := p.Green
						stateText := t("已连接", "Connected")
						if !rh.Connected && rh.Reconnecting {
							dotColor = p.Amber
							stateText = t("重连中…", "Reconnecting…")
						} else if !rh.Connected {
							dotColor = p.Red
							stateText = t("异常", "Error")
						}
						ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(dotColor), style.NoShrink(true))
								ui.Text(rh.Host).Style(style.Grow(1), style.FontSize(11.5), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
								ink := dotColor
								if !p.Dark {
									ink = mixColor(dotColor, hex(0), 0.28)
								}
								ui.Text(stateText).Style(style.FontSize(11), style.TextColor(ink), style.FontWeight(500), style.NoShrink(true))
							})
							if rh.Error != "" {
								ui.Text(hostErrorReasonText(rh.ErrorReason, rh.Error)).Style(style.FontSize(11), style.TextColor(p.Muted), style.MaxLines(2), style.Ellipsis("…")).Tooltip(hostErrorDetail(rh.ErrorReason, rh.Error))
							}
						})
					}
				})
			}

			// Process & version card.
			ui.Column().Style(
				style.Width(style.Fill), style.Padding(panelCardPadY, panelCardPadX), style.Gap(7),
				panelCardStyle(p),
			).Children(func() {
				daemonVer := t("未运行", "Stopped")
				daemonVerColor := p.Red
				if snap.Running {
					daemonVer = t("旧版本（未上报）", "Legacy (unreported)")
					daemonVerColor = p.Amber
					if snap.DaemonVersion != "" {
						daemonVer = "v" + snap.DaemonVersion
						daemonVerColor = p.Ink
					}
				} else if !snap.Probed {
					daemonVer = "—"
					daemonVerColor = p.Muted
				}
				btn := ui.ButtonBase().Style(style.Width(style.Fill), style.Height(24), style.Gap(7), style.Align(style.Center)).Label(t("服务详情", "Service details"))
				btn.Children(func() {
					ui.Text(t("服务详情", "Service details")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink))
					ui.Spacer()
					if snap.Running && snap.Err == "" {
						if snap.NeedsRestart {
							ui.Text(t("版本不一致", "Mismatch")).Style(style.FontSize(11), style.TextColor(p.Amber))
						} else {
							ui.Text(t("版本一致", "Up to date")).Style(style.FontSize(11), style.TextColor(p.Muted))
						}
						ui.Text(daemonVer).Style(style.FontSize(11), style.TextColor(daemonVerColor), style.SingleLine(true), style.Ellipsis("…"))
					}
					icon := "chevron-down"
					if st.details {
						icon = "chevron-up"
					}
					ui.Icon(Chrome(icon)).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted))
				})
				btn.OnClick(func() { st.details = !st.details })
				if !st.details {
					return
				}
				ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
				if h := shortBuildHash(snap.DaemonBuild); h != "" {
					daemonVer += " (" + h + ")"
				}
				a.daemonInfoRow(t("Daemon 版本", "Daemon version"), daemonVer, daemonVerColor, snap.DaemonBuild)

				appVerText := codebay.Version
				if snap.AppVersion != "" {
					appVerText = snap.AppVersion
				}
				if appVerText != "" {
					appVerText = "v" + appVerText
				} else {
					appVerText = "—"
				}
				if h := shortBuildHash(snap.AppBuild); h != "" {
					appVerText += " (" + h + ")"
				}
				a.daemonInfoRow(t("当前应用版本", "App version"), appVerText, p.Ink, snap.AppBuild)

				if snap.StartedAt > 0 && snap.Running {
					a.daemonInfoRow(t("启动时间", "Started"), time.Unix(snap.StartedAt, 0).Format("2006-01-02 15:04:05"), p.Ink, "")
				}
				sockPath := snap.Socket
				if sockPath == "" {
					sockPath = a.socket()
				}
				a.daemonInfoRow(t("Socket", "Socket"), filepath.Base(sockPath), p.Muted, sockPath)
			})

		})
	})
}

// daemonRestartConfirm sits above the sticky footer so the confirmation is
// visible even when the scrollable body is scrolled.
func (a *App) daemonRestartConfirm(st *daemonUIState) {
	if !st.confirmRestart {
		return
	}
	p := a.palette
	snap := st.snap
	active := snap.TerminalSessions + snap.AgentSessions + snap.ChannelRunning
	ui.Column().Style(style.Width(style.Fill), style.Padding(0, 12, 0, 12)).Children(func() {
		ui.Column().Style(
			style.Width(style.Fill), style.Padding(panelCardPadY, panelCardPadX), style.Gap(8),
			panelCardStyle(p), style.Background(daemonTint(p.Amber, 0.10)),
			style.BorderColor(daemonTint(p.Amber, 0.30)),
		).Children(func() {
			msg := fmt.Sprintf(t("当前有 %d 个活跃会话或运行中任务，重启会中断它们，是否继续？", "%d active sessions or running tasks will be interrupted. Restart anyway?"), active)
			ui.Text(msg).Style(style.FontSize(actionFont), style.TextColor(p.Ink))
			panelActions().Children(func() {
				ui.Button(t("取消", "Cancel")).Style(style.FontSize(actionFont)).OnClick(func() { st.confirmRestart = false })
				confirmBtn := dangerButton(t("确认重启", "Confirm restart")).Style(style.FontSize(actionFont))
				confirmBtn.OnClick(func() {
					a.executeDaemonRestart(false)
				})
			})
		})
	})
}

func (a *App) daemonPopoverFooter(st *daemonUIState) {
	p := a.palette
	snap := st.snap
	ui.Row().Style(style.Width(style.Fill), style.Padding(12, 14), style.NoShrink(true), style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
		logBtn := ui.ButtonBase().Style(
			style.Height(panelControlHeight), style.Padding(0, 11), style.Gap(5), panelPlainStyle(p), style.Justify(style.Center), style.Align(style.Center),
		).Label(t("查看日志", "View log"))
		logBtn.Children(func() {
			ui.Icon(Chrome("note")).Style(style.Width(13), style.Height(13), style.TextColor(p.Muted))
			ui.Text(t("查看日志", "View log")).Style(style.FontSize(11.5), style.FontWeight(500), style.TextColor(p.Ink))
		})
		logBtn.OnClick(func() {
			a.openDaemonLog()
		})

		ui.Spacer()
		if snap.UpdatedAt > 0 {
			watchUI(func() int64 { return st.snap.UpdatedAt }, func(ts int64) {
				ui.Text(t("更新于 ", "Updated ")+time.Unix(ts, 0).Format("15:04:05")).Style(style.TextColor(p.Muted), style.FontSize(10.5))
			})
			ui.Spacer()
		}
		actionLabel := t("重启 Daemon", "Restart daemon")
		if st.restarting {
			actionLabel = t("正在重启…", "Restarting…")
		} else if snap.Probed && !snap.Running {
			actionLabel = t("启动 Daemon", "Start daemon")
		}
		actionBtn := ui.ButtonBase().Style(style.Height(panelControlHeight), style.Padding(0, 12), style.Gap(6), panelPrimaryStyle(p), style.Justify(style.Center), style.Align(style.Center)).Label(actionLabel).Disabled(st.restarting)
		actionBtn.Children(func() {
			if st.restarting {
				ui.Spinner().Style(style.FontSize(11), style.TextColor(p.primaryInk()))
			}
			ui.Text(actionLabel).Style(style.FontSize(11.5), style.FontWeight(600), style.TextColor(p.primaryInk()))
		})
		actionBtn.OnClick(func() {
			if !st.restarting {
				a.requestDaemonRestart()
			}
		})
	})
}
