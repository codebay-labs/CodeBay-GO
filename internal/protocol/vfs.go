package protocol

// VFS methods expose the daemon-managed shared-directory lifecycle for remote
// projects: the daemon owns the local SFTP server, the reverse SSH tunnel, and
// the remote FUSE agent instead of each desktop window.
const (
	MethodVFSMount   = "vfs.mount"
	MethodVFSUnmount = "vfs.unmount"
	MethodVFSRemount = "vfs.remount"
	MethodVFSList    = "vfs.list"
	MethodVFSStatus  = "vfs.status"
)

// VFSState is the visible lifecycle state of one shared-directory mount.
type VFSState string

const (
	VFSStateMounting     VFSState = "mounting"
	VFSStateMounted      VFSState = "mounted"
	VFSStateDisconnected VFSState = "disconnected"
	VFSStateError        VFSState = "error"
	// VFSStateUnmounted is emitted once when a live mount is torn down so the
	// UI clears its per-project state without polling.
	VFSStateUnmounted VFSState = "unmounted"
)

// VFSStatus describes one project's shared-directory mount. Reason is a stable
// machine-readable code so clients can localize failures; Error carries the
// underlying detail.
type VFSStatus struct {
	ProjectID string   `json:"project_id"`
	Host      string   `json:"host,omitempty"`
	Path      string   `json:"path,omitempty"`
	Mirror    string   `json:"mirror,omitempty"`
	State     VFSState `json:"state"`
	Reason    string   `json:"reason,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// VFSReason values are stable machine-readable failure codes carried in
// VFSStatus.Reason so every client can localize the message itself.
const (
	VFSReasonMirrorMissing      = "mirror_missing"
	VFSReasonMirrorNotDir       = "mirror_not_dir"
	VFSReasonRemoteNonEmpty     = "remote_nonempty"
	VFSReasonAgentInstallFailed = "agent_install_failed"
	VFSReasonAgentStartFailed   = "agent_start_failed"
	VFSReasonTunnelFailed       = "tunnel_failed"
	VFSReasonTunnelTimeout      = "tunnel_timeout"
	VFSReasonMountFailed        = "mount_failed"
	VFSReasonSSHFailed          = "ssh_failed"
	VFSReasonServerFailed       = "server_failed"
	VFSReasonConnectionDropped  = "connection_dropped"
	VFSReasonCanceled           = "canceled"
	VFSReasonRemoteCleanup      = "cleanup_failed"
	// VFSReasonDaemonUnavailable is synthesised by the desktop client when no
	// local control plane is connected; the daemon never sends it.
	VFSReasonDaemonUnavailable = "daemon_unavailable"
)

// VFSMountParams asks the daemon to mount p.Path on the remote host over the
// local shared directory mirror.
type VFSMountParams struct {
	ProjectID string `json:"project_id"`
	Host      string `json:"host"`
	Path      string `json:"path"`
	Mirror    string `json:"mirror"`
}

// VFSUnmountParams tears one project's mount down.
type VFSUnmountParams struct {
	ProjectID string `json:"project_id"`
}

// VFSStatusParams reads one project's mount state.
type VFSStatusParams struct {
	ProjectID string `json:"project_id"`
}

// VFSListResult lists every project the daemon knows a mount or failure for.
type VFSListResult struct {
	Mounts []VFSStatus `json:"mounts"`
}
