package protocol

import (
	"fmt"
	"strconv"
	"strings"
)

// Host router RPC methods. Management calls are LocalOnly: only the local
// desktop daemon connection may drive SSH connections, password challenges and
// connection logs.
const (
	MethodHostsConnect        = "hosts.connect"
	MethodHostsDisconnect     = "hosts.disconnect"
	MethodHostsRetry          = "hosts.retry"
	MethodHostsProbe          = "hosts.probe"
	MethodHostsSetPassword    = "hosts.setPassword"
	MethodHostsCancelPassword = "hosts.cancelPassword"
	MethodHostsList           = "hosts.list"
	MethodHostsStatus         = "hosts.status"
	MethodHostsLog            = "hosts.log"
)

// HostConnectionState is the coarse lifecycle state of one SSH host link.
type HostConnectionState string

const (
	HostStateDisconnected HostConnectionState = "disconnected"
	HostStateConnecting   HostConnectionState = "connecting"
	HostStateConnected    HostConnectionState = "connected"
	HostStateReconnecting HostConnectionState = "reconnecting"
	HostStateFailed       HostConnectionState = "failed"
	HostStateDisabled     HostConnectionState = "disabled"
)

// HostProgressPhase is a stable machine-readable bootstrap stage; the UI
// decides its language. Step is retained for older daemon/client versions.
type HostProgressPhase string

const (
	HostPhaseConnecting   HostProgressPhase = "connecting"
	HostPhaseSSH          HostProgressPhase = "ssh"
	HostPhaseChecking     HostProgressPhase = "checking"
	HostPhaseArchitecture HostProgressPhase = "checking_architecture"
	HostPhaseBinary       HostProgressPhase = "checking_binary"
	HostPhaseUpload       HostProgressPhase = "uploading_component"
	HostPhaseVerify       HostProgressPhase = "verifying_component"
	HostPhaseInstall      HostProgressPhase = "installing"
	HostPhaseStarting     HostProgressPhase = "starting"
	HostPhaseTunnel       HostProgressPhase = "tunnel"
	HostPhaseHandshake    HostProgressPhase = "handshake"
	HostPhaseReady        HostProgressPhase = "ready"
)

// HostProgress is the coarse bootstrap progress shown while a host connects.
// StagedBytes is an observed, unverified remote file size, not confirmed data.
// TotalBytes > 0 means a byte count is available (including a zero stage).
type HostProgress struct {
	Frac        float64           `json:"frac,omitempty"`
	Step        string            `json:"step,omitempty"`
	Phase       HostProgressPhase `json:"phase,omitempty"`
	StagedBytes int64             `json:"staged_bytes,omitempty"`
	TotalBytes  int64             `json:"total_bytes,omitempty"`
	StartedAtMS int64             `json:"started_at_ms,omitempty"`
}

// HostProgressForPhase creates structured progress without encoding localized
// strings into the protocol. The legacy Step keeps older clients functional.
func HostProgressForPhase(frac float64, phase HostProgressPhase) HostProgress {
	step := string(phase)
	switch phase {
	case HostPhaseArchitecture:
		step = "checking architecture"
	case HostPhaseBinary:
		step = "checking binary"
	case HostPhaseUpload:
		step = "uploading component"
	case HostPhaseVerify:
		step = "verifying component"
	}
	return HostProgress{Frac: frac, Phase: phase, Step: step}
}
func HostUploadProgress(frac float64, staged, total int64) HostProgress {
	p := HostProgressForPhase(frac, HostPhaseUpload)
	if staged >= 0 && total > 0 {
		p.StagedBytes = staged
		p.TotalBytes = total
		p.Step = fmt.Sprintf("uploading component · staged %d / %d bytes (unverified)", staged, total)
	}
	return p
}

// NormalizeHostProgress accepts an older Step-only daemon. Parse only the
// exact historical upload wire format; preserve unknown Step text verbatim.
func NormalizeHostProgress(p HostProgress) HostProgress {
	if p.Phase != "" {
		return p
	}
	switch strings.TrimSpace(p.Step) {
	case "connecting":
		p.Phase = HostPhaseConnecting
	case "ssh", "SSH":
		p.Phase = HostPhaseSSH
	case "checking":
		p.Phase = HostPhaseChecking
	case "checking architecture":
		p.Phase = HostPhaseArchitecture
	case "checking binary":
		p.Phase = HostPhaseBinary
	case "uploading component":
		p.Phase = HostPhaseUpload
	case "verifying component":
		p.Phase = HostPhaseVerify
	case "installing":
		p.Phase = HostPhaseInstall
	case "starting":
		p.Phase = HostPhaseStarting
	case "tunnel", "建立隧道":
		p.Phase = HostPhaseTunnel
	case "handshake":
		p.Phase = HostPhaseHandshake
	case "ready":
		p.Phase = HostPhaseReady
	default:
		const prefix = "uploading component · staged "
		const suffix = " bytes (unverified)"
		if strings.HasPrefix(p.Step, prefix) && strings.HasSuffix(p.Step, suffix) {
			body := strings.TrimSuffix(strings.TrimPrefix(p.Step, prefix), suffix)
			a, b, ok := strings.Cut(body, " / ")
			staged, e1 := strconv.ParseInt(a, 10, 64)
			total, e2 := strconv.ParseInt(b, 10, 64)
			if ok && e1 == nil && e2 == nil && staged >= 0 && total > 0 {
				p.Phase = HostPhaseUpload
				p.StagedBytes = staged
				p.TotalBytes = total
			}
		}
	}
	return p
}

// HostError is a machine-readable connection failure. Reason is a stable
// machine token such as auth_required, auth_cancelled, auth_failed,
// connect_failed, daemon_unreachable, disconnected, disabled, not_configured,
// timeout, cancelled, upload_stalled, upgrade_blocked or component_failed.
type HostError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// HostAuth describes an in-flight SSH password challenge.
type HostAuth struct {
	Pending     bool   `json:"pending,omitempty"`
	ChallengeID string `json:"challenge_id,omitempty"`
	Attempt     uint64 `json:"attempt,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Declined    bool   `json:"declined,omitempty"`
}

// HostStatus is the authoritative state of one SSH host managed by the local
// daemon. Tunnel is the local unix socket path that proxies raw IPC frames to
// the daemon on that host once the link is ready.
type HostStatus struct {
	Mesh         string              `json:"mesh,omitempty"`
	Host         string              `json:"host"`
	Known        bool                `json:"known,omitempty"`
	Disabled     bool                `json:"disabled,omitempty"`
	Connected    bool                `json:"connected,omitempty"`
	Connecting   bool                `json:"connecting,omitempty"`
	Reconnecting bool                `json:"reconnecting,omitempty"`
	State        HostConnectionState `json:"state"`
	Attempt      uint64              `json:"attempt,omitempty"`
	Progress     HostProgress        `json:"progress"`
	Installed    bool                `json:"installed,omitempty"`
	Arch         string              `json:"arch,omitempty"`
	Home         string              `json:"home,omitempty"`
	Version      string              `json:"version,omitempty"`
	Tunnel       string              `json:"tunnel,omitempty"`
	Error        *HostError          `json:"error,omitempty"`
	Auth         HostAuth            `json:"auth"`
}

// HostsConnectParams asks the daemon to establish a host link.
type HostsConnectParams struct {
	Host      string `json:"host"`
	Automatic bool   `json:"automatic,omitempty"`
}

// HostsHostParams names one host for disconnect, retry, status, probe and log.
type HostsHostParams struct {
	Host string `json:"host"`
	Tail int    `json:"tail,omitempty"`
}

// HostsSetPasswordParams answers one password challenge.
type HostsSetPasswordParams struct {
	Host        string `json:"host"`
	ChallengeID string `json:"challenge_id"`
	Password    string `json:"password"`
	Remember    bool   `json:"remember,omitempty"`
}

// HostsCancelPasswordParams declines one password challenge.
type HostsCancelPasswordParams struct {
	Host        string `json:"host"`
	ChallengeID string `json:"challenge_id"`
}

// HostsListResult lists every host the daemon can manage.
type HostsListResult struct {
	Hosts []HostStatus `json:"hosts"`
}

// HostsLogResult is the tail of one host's connection log.
type HostsLogResult struct {
	Host  string   `json:"host"`
	Lines []string `json:"lines,omitempty"`
	Text  string   `json:"text,omitempty"`
}

// HostsProbeResult reports whether a machine is reachable over SSH without
// changing any persistent connection state.
type HostsProbeResult struct {
	Host     string `json:"host"`
	OK       bool   `json:"ok"`
	Arch     string `json:"arch,omitempty"`
	Platform string `json:"platform,omitempty"`
	Home     string `json:"home,omitempty"`
	Error    string `json:"error,omitempty"`
}
