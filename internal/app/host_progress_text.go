package app

import (
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// hostProgressText is the single rendering boundary for every SSH progress
// surface. It operates on raw structured state so changing the UI language
// never requires a new daemon event or reconnect.
func hostProgressText(progress protocol.HostProgress) string {
	p := protocol.NormalizeHostProgress(progress)
	switch p.Phase {
	case protocol.HostPhaseConnecting:
		return t("正在连接远端…", "Connecting to remote…")
	case protocol.HostPhaseSSH:
		return t("正在建立 SSH 连接", "Opening SSH connection")
	case protocol.HostPhaseChecking:
		return t("正在检查远端…", "Checking remote…")
	case protocol.HostPhaseArchitecture:
		return t("正在检查远端架构", "Checking remote architecture")
	case protocol.HostPhaseBinary:
		return t("正在检查远端组件", "Checking remote component")
	case protocol.HostPhaseUpload:
		if p.TotalBytes > 0 && p.StagedBytes >= 0 {
			return fmt.Sprintf(t("正在上传远端组件 · %s / %s（待校验）", "Uploading remote component · %s / %s (unverified)"), hostProgressBytes(p.StagedBytes), hostProgressBytes(p.TotalBytes))
		}
		return t("正在上传远端组件", "Uploading remote component")
	case protocol.HostPhaseVerify:
		return t("正在校验远端组件", "Verifying remote component")
	case protocol.HostPhaseInstall:
		return t("正在安装远端组件", "Installing remote component")
	case protocol.HostPhaseStarting:
		return t("正在启动远端服务", "Starting remote service")
	case protocol.HostPhaseTunnel:
		return t("建立隧道", "Opening tunnel")
	case protocol.HostPhaseHandshake:
		return t("正在验证远端服务连接", "Verifying remote service connection")
	case protocol.HostPhaseReady:
		return t("已连接", "Connected")
	}
	// A newer daemon can emit an unfamiliar phase. Keep its text available in
	// the detail/tooltip, while the summary always uses readable UI copy.
	return t("正在连接远端…", "Connecting to remote…")
}

func knownHostProgressPhase(phase protocol.HostProgressPhase) bool {
	switch phase {
	case protocol.HostPhaseConnecting, protocol.HostPhaseSSH, protocol.HostPhaseChecking, protocol.HostPhaseArchitecture, protocol.HostPhaseBinary, protocol.HostPhaseUpload, protocol.HostPhaseVerify, protocol.HostPhaseInstall, protocol.HostPhaseStarting, protocol.HostPhaseTunnel, protocol.HostPhaseHandshake, protocol.HostPhaseReady:
		return true
	}
	return false
}

func hostProgressBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	for _, unit := range units {
		value /= 1024
		// Promote rounded 1024.0 to the next unit instead of displaying 1024.0 KiB.
		if value < 1023.95 || unit == "EiB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%d B", n)
}

func (st *remoteConnState) setHostProgress(p protocol.HostProgress) {
	p = protocol.NormalizeHostProgress(p)
	st.progress = p
	st.step, st.frac = p.Step, p.Frac
}
func (st *remoteConnState) currentHostProgress() protocol.HostProgress {
	if st.progress.Step == st.step && st.progress.Frac == st.frac {
		return st.progress
	}
	return protocol.NormalizeHostProgress(protocol.HostProgress{Step: st.step, Frac: st.frac})
}
func (st *remoteConnState) hostProgressText() string {
	return hostProgressText(st.currentHostProgress())
}
func (st *remoteConnState) hostProgressDetail() string {
	p := st.currentHostProgress()
	summary := hostProgressText(p)
	if raw := strings.TrimSpace(p.Step); raw != "" && !knownHostProgressPhase(p.Phase) && raw != summary {
		return summary + "\n" + raw
	}
	return summary
}

func (a *App) remoteProgressDetail(host string) string {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	if st := a.remoteStates[host]; st != nil && st.connecting {
		return st.hostProgressDetail()
	}
	return ""
}
