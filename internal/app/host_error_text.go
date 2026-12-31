package app

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// hostFailure carries the original diagnostic separately from the UI copy.
// A connect result can outlive a language change without freezing its text.
type hostFailure struct{ reason, diagnostic string }

func (e *hostFailure) Error() string { return hostErrorReasonText(e.reason, e.diagnostic) }

func hostFailureFromError(err error) *hostFailure {
	if err == nil {
		return nil
	}
	var presentation *hostFailure
	if errors.As(err, &presentation) {
		return presentation
	}
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return &hostFailure{protocolErrorReason(err), pe.Error()}
	}
	switch {
	case errors.Is(err, errSSHPasswordPending):
		return &hostFailure{"auth_required", err.Error()}
	case errors.Is(err, errMachineDisabled):
		return &hostFailure{"disabled", err.Error()}
	case errors.Is(err, context.DeadlineExceeded):
		return &hostFailure{"timeout", err.Error()}
	case errors.Is(err, context.Canceled):
		return &hostFailure{"cancelled", err.Error()}
	case errors.Is(err, errLocalDaemonUnavailable):
		return &hostFailure{"local_daemon_unavailable", err.Error()}
	}
	return &hostFailure{diagnostic: err.Error()}
}
func hostFailureFromStatus(s protocol.HostStatus) *hostFailure {
	if s.Disabled || s.State == protocol.HostStateDisabled {
		return &hostFailure{reason: "disabled"}
	}
	if s.Error != nil {
		diagnostic := s.Error.Message
		if s.Error.Code != "" && !strings.HasPrefix(diagnostic, s.Error.Code+":") {
			diagnostic = s.Error.Code + ": " + diagnostic
		}
		return &hostFailure{reason: s.Error.Reason, diagnostic: diagnostic}
	}
	if s.Auth.Pending {
		return &hostFailure{reason: "auth_required"}
	}
	if s.Auth.Declined {
		return &hostFailure{reason: "auth_cancelled"}
	}
	if s.State == protocol.HostStateConnected || s.Connected {
		return nil
	}
	return &hostFailure{reason: "connect_failed"}
}

// New daemon reason codes are preferred; older daemons used broad reasons and
// included a known diagnostic phrase. Recognize only known phrases, never
// rewrite the diagnostic itself or translate identifiers/file paths.
func hostDiagnosticReason(reason, raw string) string {
	lower := strings.ToLower(raw)
	switch reason {
	case "auth_required", "auth_cancelled", "disabled", "not_configured", "local_daemon_unavailable", "upgrade_blocked", "upload_stalled", "timeout", "cancelled", "host_key_failed", "architecture_failed", "component_failed", "ssh_refused", "ssh_transport_failed", "sftp_unavailable", "git_exec_unavailable":
		return reason
	}
	switch {
	case strings.Contains(lower, "password challenge is expired") || strings.Contains(lower, "password verification was superseded"):
		return "auth_expired"
	case strings.Contains(lower, "password verification is already in progress"):
		return "auth_in_progress"
	case strings.Contains(lower, "remote daemon upgrade blocked"):
		return "upgrade_blocked"
	case strings.Contains(lower, "no observable progress") || strings.Contains(lower, "component upload stalled"):
		return "upload_stalled"
	case strings.Contains(lower, "remote host identification has changed") || strings.Contains(lower, "host key verification failed"):
		return "host_key_failed"
	case strings.Contains(lower, "connection refused"):
		return "ssh_refused"
	case strings.Contains(lower, "context deadline exceeded") || strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout"):
		return "timeout"
	case strings.Contains(lower, "context canceled") || strings.Contains(lower, "context cancelled"):
		return "cancelled"
	case strings.Contains(lower, "probe remote architecture") || strings.Contains(lower, "unsupported remote architecture"):
		return "architecture_failed"
	case strings.Contains(lower, "check staged remote component") || strings.Contains(lower, "upload remote daemon") || strings.Contains(lower, "uploaded component checksum") || strings.Contains(lower, "install remote daemon") || strings.Contains(lower, "verify uploaded component") || strings.Contains(lower, "missing bundled linux daemon"):
		return "component_failed"
	case strings.Contains(lower, "permission denied") || strings.Contains(lower, "authentication failed") || strings.Contains(lower, "too many authentication failures") || strings.Contains(raw, "SSH 认证失败"):
		return "auth_failed"
	case strings.Contains(lower, "ssh password required") || raw == errSSHPasswordPending.Error():
		return "auth_required"
	case strings.Contains(lower, "local daemon is unavailable"):
		return "local_daemon_unavailable"
	case strings.Contains(lower, "ssh handshake failed") || strings.Contains(lower, "stdio handshake"):
		return "handshake_failed"
	}
	return reason
}

func hostErrorReasonText(reason, raw string) string {
	switch hostDiagnosticReason(reason, raw) {
	case "auth_required":
		return t("等待输入 SSH 密码", "Waiting for SSH password")
	case "auth_cancelled":
		return t("已取消 SSH 密码认证，请点击重试。", "SSH password authentication was cancelled; retry to connect.")
	case "auth_expired":
		return t("密码验证已过期，请重新连接后输入密码。", "The password challenge expired; reconnect and enter the password again.")
	case "auth_in_progress":
		return t("正在验证 SSH 密码，请稍候。", "SSH password verification is in progress; please wait.")
	case "auth_failed":
		return t("SSH 认证失败，请检查密码或密钥。", "SSH authentication failed; check the password or key.")
	case "disabled":
		return t("该主机已停用。", "This host is disabled.")
	case "not_configured":
		return t("本地后台服务未配置此主机。", "Host routing is not configured in the local daemon.")
	case "daemon_unreachable":
		return t("无法连接远端 CodeBay 后台服务。", "Cannot reach the remote CodeBay daemon.")
	case "disconnected":
		return t("与主机的连接已断开。", "The connection to the host was lost.")
	case "upgrade_blocked":
		return t("远端服务暂无法安全升级，请查看连接日志。", "The remote daemon cannot be upgraded safely yet; check the connection log.")
	case "upload_stalled":
		return t("远端组件上传已停滞，请检查连接后重试。", "Remote component upload stalled; check the connection and retry.")
	case "timeout":
		return t("连接主机超时。", "Timed out connecting to the host.")
	case "cancelled":
		return t("连接操作已取消。", "Connection cancelled.")
	case "host_key_failed":
		return t("SSH 主机密钥校验失败，请核对主机身份。", "SSH host key verification failed; verify the host identity.")
	case "ssh_transport_failed":
		return t("SSH 数据连接不可用，请检查连接后重试。", "SSH data connection unavailable; check the connection and retry.")
	case "sftp_unavailable":
		return t("远端文件传输通道（SFTP）不可用。", "The remote file transfer channel (SFTP) is unavailable.")
	case "git_exec_unavailable":
		return t("远端 Git 命令通道不可用。", "The remote Git command channel is unavailable.")
	case "ssh_refused":
		return t("SSH 连接被拒绝，请检查线路和端口。", "SSH connection refused; check the route and port.")
	case "architecture_failed":
		return t("无法检查远端系统架构，请查看连接日志。", "Could not inspect the remote architecture; check the connection log.")
	case "component_failed":
		return t("远端组件上传、校验或安装失败，请查看连接日志。", "Remote component upload, verification or installation failed; check the connection log.")
	case "handshake_failed":
		return t("远端服务连接验证失败，请查看连接日志。", "Remote service handshake failed; check the connection log.")
	case "local_daemon_unavailable":
		return t("本地后台服务尚未就绪，请稍后重试。", "The local daemon is not ready; try again shortly.")
	case "connect_failed":
		return t("连接主机失败，请检查网络或 SSH 配置。", "Failed to connect to the host; check the network or SSH config.")
	}
	// Legacy app-side localized messages may already be readable Chinese. Keep
	// only the summary line; raw detail is separately available on demand.
	first := strings.TrimSpace(strings.SplitN(raw, "\n", 2)[0])
	if uiLanguage() != "en" && strings.ContainsFunc(first, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		return first
	}
	return t("连接主机失败，请查看连接日志。", "Failed to connect to the host; check the connection log.")
}
func hostErrorDetail(reason, raw string) string {
	summary := hostErrorReasonText(reason, raw)
	if diagnostic := strings.TrimSpace(raw); diagnostic != "" && diagnostic != summary {
		return summary + "\n" + t("原始诊断：", "Diagnostic: ") + raw
	}
	return summary
}
func (st *remoteConnState) setHostFailure(e *hostFailure) {
	if e == nil {
		st.err = ""
		st.failureReason = ""
		return
	}
	st.err = e.diagnostic
	st.failureReason = e.reason
	if st.err == "" {
		st.err = e.reason
	}
}
func (st *remoteConnState) hostFailureText() string {
	if st.err == "" && st.failureReason == "" {
		return ""
	}
	return hostErrorReasonText(st.failureReason, st.err)
}
func (st *remoteConnState) hostFailureDetail() string {
	if st.err == "" && st.failureReason == "" {
		return ""
	}
	return hostErrorDetail(st.failureReason, st.err)
}
func (a *App) remoteFailureDetail(host string) string {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	if st := a.remoteStates[host]; st != nil {
		return st.hostFailureDetail()
	}
	return ""
}

// Operation errors are translated only when they are actually SSH/host errors.
// Other filesystem, Git, and command errors retain their original semantics.
func hostOperationReason(err error) string {
	if err == nil {
		return ""
	}
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.Code == protocol.CodeHostUnavailable {
		if reason := protocolErrorReason(err); reason != "" {
			return reason
		}
		return hostDiagnosticReason("connect_failed", pe.Message)
	}
	var f *hostFailure
	if errors.As(err, &f) {
		return hostDiagnosticReason(f.reason, f.diagnostic)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	return ""
}
func hostOperationErrorText(err error) string {
	if err == nil {
		return ""
	}
	if reason := hostOperationReason(err); reason != "" {
		return hostErrorReasonText(reason, err.Error())
	}
	return err.Error()
}
