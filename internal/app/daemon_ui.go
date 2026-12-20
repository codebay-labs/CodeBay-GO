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
	"github.com/codebay-labs/codebay-go/internal/systemapi"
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
		AppBuild:   systemapi.BuildStamp(),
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
	if hasAllMethods(desc.Methods, []string{protocol.MethodChannelsRemoteStatus}) {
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
			st.loading = false
			st.snap = snap
		})
	}()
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
					st.actionErr = err.Error()
					return
				}
				if startOnly {
					st.statusMsg = t("后台服务已启动", "Daemon started")
				} else {
					st.statusMsg = t("后台服务已重启", "Daemon restarted")
				}
			})
			return
		}

		targetSocket, fresh, err := a.restartLocalDaemonProcess(oldSocket, startOnly)
		a.post(func() {
			st.restarting = false
			if fresh.Probed {
				st.snap = fresh
			}
			if err != nil {
				if fresh.Running {
					a.daemonSocket = targetSocket
					a.agentDisconnected = false
					a.useDaemon()
				} else if old := probeDaemon(oldSocket); old.running {
					a.daemonSocket = oldSocket
					a.agentDisconnected = false
					a.useDaemon()
				}
				st.actionErr = err.Error()
				return
			}
			a.daemonSocket = targetSocket
			a.agentDisconnected = false
			a.useDaemon()
			a.restoreTabs()
			go a.cleanupBuildDaemons()
			if startOnly {
				st.statusMsg = t("后台服务已启动", "Daemon started")
			} else {
				st.statusMsg = t("后台服务已重启", "Daemon restarted")
			}
		})
	}()
}

func (a *App) restartLocalDaemonProcess(oldSocket string, startOnly bool) (string, daemonSnapshot, error) {
	if !startOnly {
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
			_ = os.Remove(oldSocket)
		}
	}

	targetSocket := paths.DaemonSocket()
	if oldSocket != targetSocket {
		stopIdleDaemon(targetSocket)
		if probeDaemon(targetSocket).running {
			targetSocket = oldSocket
		}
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
				ready = true
				break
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
	st.open = true
	st.confirmRestart = false
	a.refreshDaemonStatus(false)
}

// daemonRailButton draws the daemon management button directly above the quota
// button in the bottom-left Activity Rail.
func (a *App) daemonRailButton() {
	watchUI(func() string {
		st := a.daemonState()
		return fmt.Sprintf("%t|%t|%t|%t|%t|%s|%t|%t",
			st.open, st.restarting, st.snap.Probed, st.snap.Running, st.snap.NeedsRestart,
			st.snap.DaemonVersion, a.agentDisconnected, a.palette.Dark)
	}, func(string) { a.daemonRailButtonView() })
}

func (a *App) daemonRailButtonView() {
	p := a.palette
	st := a.daemonState()
	snap := st.snap

	tip := t("后台服务（Daemon）", "Background daemon")
	switch {
	case st.restarting:
		tip += t("（重启中…）", " (restarting…)")
	case snap.Probed && !snap.Running:
		tip += t("（未运行）", " (stopped)")
	case a.agentDisconnected:
		tip += t("（连接中断）", " (disconnected)")
	case snap.Probed && snap.Running && snap.NeedsRestart:
		tip += t("（需重启升级）", " (restart recommended)")
	case snap.Probed && snap.Running && snap.DaemonVersion != "":
		tip += " (v" + snap.DaemonVersion + ")"
	case snap.Probed && snap.Running:
		tip += t("（运行中）", " (running)")
	}

	btn := ui.ButtonBase().Style(
		style.Width(36), style.Height(32), style.Radius(8), style.NoShrink(true),
		style.Justify(style.Center), style.Align(style.Center),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Shadow: true}),
	).Label(t("后台服务", "Daemon"))
	a.railTooltip(btn, tip)

	colour := p.RailToolGlyph
	btn.Style(style.Hover(style.Background(p.RailToolHover)))
	if st.open {
		btn.Style(style.Background(p.RailToolHover))
		colour = p.RailToolGlyphHover
	}
	btn.Children(func() {
		if svg := Chrome("cpu"); svg != nil {
			ui.Icon(svg).Style(style.Width(18), style.Height(18), style.TextColor(colour))
		}
		var dot *style.Color
		switch {
		case st.restarting || (snap.Probed && snap.Running && snap.NeedsRestart):
			dot = &p.Amber
		case a.agentDisconnected || (snap.Probed && !snap.Running):
			dot = &p.Red
		case snap.Probed && snap.Running && !snap.NeedsRestart:
			dot = &p.Green
		}
		if dot != nil {
			ui.Box().Style(
				style.Position(style.Absolute), style.Top(6), style.Right(7),
				style.Width(5), style.Height(5), style.Radius(2.5),
				style.Background(*dot),
				style.Shadow(style.BoxShadow{X: 0, Y: 0, Blur: 0, Spread: 1.5, Color: p.Rail}),
			)
		}
	})
	btn.OnClick(func() {
		a.toggleDaemonPopover()
	})
}

func (a *App) daemonPopover() {
	watchUI(a.daemonPopoverKey, func(string) {
		st := a.daemonState()
		if !st.open {
			return
		}
		a.daemonPopoverView(st)
	})
}

func (a *App) daemonPopoverKey() string {
	st := a.daemonState()
	if !st.open {
		return "closed"
	}
	remotes, _ := json.Marshal(st.snap.RemoteHosts)
	return fmt.Sprintf("%t|%t|%t|%t|%s|%s|%t|%t|%t|%s|%s|%s|%s|%s|%d|%d|%d|%d|%d|%s|%t",
		st.open, st.loading, st.restarting, st.confirmRestart,
		st.statusMsg, st.actionErr,
		st.snap.Probed, st.snap.Running, st.snap.NeedsRestart,
		st.snap.StaleReason, st.snap.DaemonVersion, st.snap.AppVersion,
		st.snap.DaemonBuild, st.snap.AppBuild,
		st.snap.PID, st.snap.StartedAt,
		st.snap.TerminalSessions, st.snap.AgentSessions, st.snap.ChannelRunning,
		remotes, a.palette.Dark)
}

func (a *App) daemonPopoverView(st *daemonUIState) {
	p := a.palette
	shadow := hexa(0x000000, 0.22)
	if p.Dark {
		shadow = hexa(0x000000, 0.52)
	}
	ui.Overlay(func() {
		panel := ui.Column().Style(
			style.Position(style.Absolute),
			style.Left(activityRailWidth+10), style.Bottom(14),
			style.Width(daemonPopoverWidth), style.MaxHeight(daemonPopoverMaxH),
			style.Radius(16), style.Background(p.Surface),
			style.BorderWidth(1), style.BorderColor(p.CardEdge),
			style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 34, Spread: 0, Color: shadow}),
			style.Overflow(style.Clip),
		)
		panel.Children(func() {
			a.daemonPopoverHeader(st)
			ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
			a.daemonPopoverBody(st)
			ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
			a.daemonPopoverFooter(st)
		})
		panel.OnPressOutside(func() {
			st.open = false
			st.confirmRestart = false
		})
	})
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
	case snap.NeedsRestart:
		return t("需重启升级", "Restart needed"), p.Amber
	default:
		return t("运行中", "Running"), p.Green
	}
}

func daemonTint(c style.Color, alpha float32) style.Color {
	return style.RGBA(c.R, c.G, c.B, alpha)
}

func (a *App) daemonPopoverHeader(st *daemonUIState) {
	p := a.palette
	statusLabel, statusColor := a.daemonStatusPill(st)
	ui.Row().Style(style.Width(style.Fill), style.Padding(14, 16, 12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(t("后台服务", "Daemon")).Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(p.Ink))
				ui.Row().Style(
					style.Padding(2, 7), style.Gap(4), style.Radius(999),
					style.Background(daemonTint(statusColor, 0.14)), style.Align(style.Center),
				).Children(func() {
					ui.Box().Style(style.Width(5), style.Height(5), style.Radius(2.5), style.Background(statusColor))
					ui.Text(statusLabel).Style(style.FontSize(10.5), style.FontWeight(500), style.TextColor(statusColor))
				})
			})
			sub := t("管理本地后台进程与版本状态", "Manage local daemon process and version")
			if st.snap.UpdatedAt > 0 {
				sub = t("更新于 ", "Updated ") + time.Unix(st.snap.UpdatedAt, 0).Format("15:04:05")
			}
			ui.Text(sub).Style(style.FontSize(10.5), style.TextColor(p.Faint), style.SingleLine(true), style.Ellipsis("…"))
		})
		refreshBtn := ui.ButtonBase().Style(
			style.Width(28), style.Height(28), style.Radius(8),
			style.Justify(style.Center), style.Align(style.Center),
		).Label(t("刷新状态", "Refresh status")).Tooltip(t("重新检测 Daemon 状态", "Re-check daemon status"))
		refreshBtn.Style(style.Hover(style.Background(p.Hover)))
		refreshBtn.Children(func() {
			if st.loading || st.restarting {
				ui.Spinner().Style(style.FontSize(12))
			} else if svg := Chrome("refresh"); svg != nil {
				ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.Muted))
			}
		})
		refreshBtn.OnClick(func() {
			if !st.loading && !st.restarting {
				a.refreshDaemonStatus(true)
			}
		})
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
	ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(daemonPopoverMaxH-126)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(10)).Children(func() {
			if st.actionErr != "" {
				a.daemonBanner(st.actionErr, p.Red)
			} else if st.statusMsg != "" {
				a.daemonBanner(st.statusMsg, p.Green)
			} else if snap.Probed && !snap.Running {
				a.daemonBanner(t("后台服务未运行，关闭窗口后飞书与终端会话将无法保持", "Daemon is stopped; sessions and Feishu won't stay alive when the window closes"), p.Red)
			} else if snap.Probed && snap.NeedsRestart && snap.StaleReason != "" {
				a.daemonBanner(snap.StaleReason, p.Amber)
			}

			// Process & version card.
			ui.Column().Style(
				style.Width(style.Fill), style.Padding(10, 12), style.Gap(7),
				style.Radius(12), style.Background(p.Tile),
				style.BorderWidth(1), style.BorderColor(p.Hairline),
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
					if h := shortBuildHash(snap.DaemonBuild); h != "" {
						daemonVer += " (" + h + ")"
					}
				} else if !snap.Probed {
					daemonVer = "—"
					daemonVerColor = p.Muted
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

				if snap.Running {
					matchLabel := t("版本一致", "Up to date")
					matchColor := p.Green
					if snap.NeedsRestart {
						matchLabel = t("版本不一致", "Mismatch")
						matchColor = p.Amber
					}
					a.daemonInfoRow(t("一致性校验", "Version check"), matchLabel, matchColor, snap.StaleReason)
				}

				if snap.Running && snap.PID > 0 {
					a.daemonInfoRow("PID", fmt.Sprintf("%d", snap.PID), p.Ink, "")
				}
				if snap.Running && snap.StartedAt > 0 {
					uptime := formatDaemonUptime(snap.StartedAt, time.Now())
					a.daemonInfoRow(t("运行时长", "Uptime"), uptime, p.Ink, time.Unix(snap.StartedAt, 0).Format("2006-01-02 15:04:05"))
				}
				if snap.Running {
					activeSummary := fmt.Sprintf(t("终端 %d · Agent %d · 频道运行 %d", "Term %d · Agent %d · Channels %d"),
						snap.TerminalSessions, snap.AgentSessions, snap.ChannelRunning)
					a.daemonInfoRow(t("活跃任务", "Active work"), activeSummary, p.Ink, "")
				}
				sockPath := snap.Socket
				if sockPath == "" {
					sockPath = a.socket()
				}
				a.daemonInfoRow("Socket", filepath.Base(sockPath), p.Muted, sockPath)
			})

			// Remote SSH bridge status card.
			if len(snap.RemoteHosts) > 0 {
				ui.Column().Style(
					style.Width(style.Fill), style.Padding(10, 12), style.Gap(6),
					style.Radius(12), style.Background(p.Tile),
					style.BorderWidth(1), style.BorderColor(p.Hairline),
				).Children(func() {
					ui.Text(t("远端 SSH 桥接", "Remote SSH bridges")).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.Muted))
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
							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(dotColor), style.NoShrink(true))
								ui.Text(rh.Host).Style(style.Grow(1), style.FontSize(11.5), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
								ui.Text(stateText).Style(style.FontSize(11), style.TextColor(dotColor), style.NoShrink(true))
							})
							if rh.Error != "" {
								ui.Text(rh.Error).Style(style.FontSize(10.5), style.TextColor(p.Red), style.SingleLine(true), style.Ellipsis("…"))
							}
						})
					}
				})
			}

			// Inline confirmation before interrupting active sessions.
			if st.confirmRestart {
				active := snap.TerminalSessions + snap.AgentSessions + snap.ChannelRunning
				ui.Column().Style(
					style.Width(style.Fill), style.Padding(10, 12), style.Gap(8),
					style.Radius(12), style.Background(daemonTint(p.Amber, 0.10)),
					style.BorderWidth(1), style.BorderColor(daemonTint(p.Amber, 0.30)),
				).Children(func() {
					msg := fmt.Sprintf(t("当前有 %d 个活跃会话或运行中任务，重启会中断它们，是否继续？", "%d active sessions or running tasks will be interrupted. Restart anyway?"), active)
					ui.Text(msg).Style(style.FontSize(11.5), style.TextColor(p.Ink))
					ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Justify(style.End)).Children(func() {
						cancelBtn := ui.ButtonBase().Style(
							style.Height(26), style.Padding(0, 10), style.Radius(7),
							style.Background(p.Chip), style.Justify(style.Center), style.Align(style.Center),
						).Label(t("取消", "Cancel"))
						cancelBtn.Style(style.Hover(style.Background(p.ChipHover)))
						cancelBtn.Children(func() {
							ui.Text(t("取消", "Cancel")).Style(style.FontSize(11.5), style.TextColor(p.Ink))
						})
						cancelBtn.OnClick(func() {
							st.confirmRestart = false
						})

						confirmBtn := ui.ButtonBase().Style(
							style.Height(26), style.Padding(0, 12), style.Radius(7),
							style.Background(p.Amber), style.Justify(style.Center), style.Align(style.Center),
						).Label(t("确认重启", "Confirm restart"))
						confirmBtn.Children(func() {
							ui.Text(t("确认重启", "Confirm restart")).Style(style.FontSize(11.5), style.FontWeight(600), style.TextColor(hex(0xFFFFFF)))
						})
						confirmBtn.OnClick(func() {
							a.executeDaemonRestart(false)
						})
					})
				})
			}
		})
	})
}

func (a *App) daemonPopoverFooter(st *daemonUIState) {
	p := a.palette
	snap := st.snap
	ui.Row().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(8), style.Align(style.Center)).Children(func() {
		logBtn := ui.ButtonBase().Style(
			style.Height(30), style.Padding(0, 10), style.Radius(8),
			style.Background(p.Chip), style.Justify(style.Center), style.Align(style.Center),
		).Label(t("查看日志", "View log"))
		logBtn.Style(style.Hover(style.Background(p.ChipHover)))
		logBtn.Children(func() {
			ui.Text(t("查看日志", "View log")).Style(style.FontSize(11.5), style.FontWeight(500), style.TextColor(p.Ink))
		})
		logBtn.OnClick(func() {
			a.openDaemonLog()
		})

		ui.Box().Style(style.Grow(1))

		actionLabel := t("重启 Daemon", "Restart daemon")
		bg := p.Chip
		fg := p.Ink
		if st.restarting {
			actionLabel = t("正在重启…", "Restarting…")
		} else if snap.Probed && !snap.Running {
			actionLabel = t("启动 Daemon", "Start daemon")
			bg = p.Accent
			fg = p.OnInk
		} else if snap.NeedsRestart {
			bg = p.Amber
			fg = hex(0xFFFFFF)
		}
		actionBtn := ui.ButtonBase().Style(
			style.Height(30), style.Padding(0, 12), style.Gap(6), style.Radius(8),
			style.Background(bg), style.Justify(style.Center), style.Align(style.Center),
		).Label(actionLabel)
		if !st.restarting && bg == p.Chip {
			actionBtn.Style(style.Hover(style.Background(p.ChipHover)))
		}
		actionBtn.Children(func() {
			if st.restarting {
				ui.Spinner().Style(style.FontSize(11))
			}
			ui.Text(actionLabel).Style(style.FontSize(11.5), style.FontWeight(600), style.TextColor(fg))
		})
		actionBtn.OnClick(func() {
			if !st.restarting {
				a.requestDaemonRestart()
			}
		})
	})
}
