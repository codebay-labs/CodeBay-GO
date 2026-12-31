package protocol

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

// HostProgress is the coarse bootstrap progress shown while a host connects.
type HostProgress struct {
	Frac float64 `json:"frac,omitempty"`
	Step string  `json:"step,omitempty"`
}

// HostError is a machine-readable connection failure. Reason is a stable
// machine token such as auth_required, auth_cancelled, auth_failed,
// connect_failed, daemon_unreachable, disconnected, disabled or not_configured.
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
	Host string `json:"host"`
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
