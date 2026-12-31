package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// daemonUnavailableView is the whole window body when the local daemon cannot
// be reached. It shows why the app is offline and how to repair it instead of
// letting the UI write data files while the daemon is down.
func (a *App) daemonUnavailableView() {
	p := a.palette
	starting := a.daemonStarting
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(topBarHeight), s.NoShrink(true)).DragWindow()
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(0, 24, 0, 24)).Children(func() {
			ui.Text(t("本地 Daemon", "Local daemon")).Style(s.FontSize(11), s.TextColor(p.Faint))
			if starting {
				ui.Text(t("正在启动本地 Daemon…", "Starting the local daemon…")).Style(panelTitle(p.Ink))
				ui.Text(t("正在连接后台服务，稍候片刻。", "Connecting to the background service; this takes a moment.")).
					Style(s.FontSize(12), s.TextColor(p.Muted), s.TextAlign(s.Center), s.MaxWidth(560))
				return
			}
			ui.Text(t("无法连接本地 Daemon", "Local daemon unavailable")).Style(panelTitle(p.Ink))
			ui.Text(t("CodeBay Go 尚未连接到唯一的兼容后台服务。为保护任务和共享数据，界面不会启动第二个写入服务或回退到直接改写本地数据文件。", "CodeBay Go has not connected to a single compatible background service. To protect tasks and shared data, it will not start a second writer or write local data files directly.")).
				Style(s.FontSize(12), s.TextColor(p.Muted), s.TextAlign(s.Center), s.MaxWidth(600))
			if reason := a.daemonDownReason; reason != "" {
				ui.Text(reason).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.TextAlign(s.Center), s.MaxWidth(680), s.MaxLines(6))
			}
			a.daemonOfflineInfoRow(t("Socket 路径", "Socket path"), a.socket())
			a.daemonOfflineInfoRow(t("日志路径", "Log path"), daemonLogPath())
			ui.Row().Style(s.Gap(8), s.Padding(0, 8, 0, 0)).Children(func() {
				panelPrimaryButton(t("重试启动", "Retry start")).Style(s.FontSize(11)).OnClick(func() {
					a.retryDaemonFromOffline()
				})
				ui.Button(t("打开 Daemon 日志", "Open daemon log")).Style(s.FontSize(11)).OnClick(func() {
					a.openDaemonLog()
				})
			})
		})
	})
}

// daemonOfflineInfoRow shows one labelled path on the offline card.
func (a *App) daemonOfflineInfoRow(label, value string) {
	if value == "" {
		return
	}
	p := a.palette
	ui.Row().Style(s.MaxWidth(760), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.Width(88), s.NoShrink(true))
		ui.Text(value).Style(s.Font("SF Mono, Menlo, monospace"), s.FontSize(10.5), s.TextColor(p.Muted), s.MaxLines(2)).Selectable()
	})
}

// retryDaemonFromOffline runs the start action from the offline card. The
// restart worker does the probing and waiting off the UI thread.
func (a *App) retryDaemonFromOffline() {
	st := a.daemonState()
	if st.restarting {
		return
	}
	a.executeDaemonRestart(true)
}
