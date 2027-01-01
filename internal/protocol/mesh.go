package protocol

// Enrollment and replication are restricted to trusted local IPC, including
// the authenticated SSH daemon channel. Phone callers only see mobile.mesh.
const (
	MethodMeshPrepare  = "mesh.prepare"
	MethodMeshInstall  = "mesh.install"
	MethodMeshExchange = "mesh.exchange"
	MethodMeshStatus   = "mesh.status"
	SettingMeshHosts   = "projectMeshHosts"
)

type MeshPeer struct {
	Address     string
	Certificate string
}
type MeshPrepare struct {
	Workspace string
	Node      int
}
type MeshRoute struct {
	Tailscale   string   `json:"tailscale,omitempty"`
	Relay       string   `json:"relay,omitempty"`
	LAN         []string `json:"lan,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
}

// MeshRoster is signed by the enrollment identity. No private keys,
// pairing token verifiers, or relay credentials travel in this directory.
type MeshRoster struct {
	Workspace         string
	Version           uint64
	Peers             map[int]MeshPeer
	Revoked           map[int]string
	Directory         map[int]MeshRoute
	GrantFingerprints map[int]map[string]string
	Signature         []byte
}

type MeshInstall struct {
	Roster *MeshRoster
	Detach bool
	MeshPrepare
	Peers    map[int]MeshPeer
	RelayURL string
	RelayKey string
}
type MeshExchange struct {
	Workspace string
	From      int
	After     int64
	Offset    int
	Data      []byte
	More      bool
}
type MeshReply struct {
	Received int64
	Data     []byte
	More     bool
}
type MeshHostState struct {
	Host  string `json:"host"`
	State string `json:"state"`
}

const MethodMeshGrants = "mesh.grants"

type MeshGrant struct {
	ID       string
	Digest   string
	Scopes   []string
	Revision uint64
	PairedAt int64
}

type MeshGrants struct {
	Workspace string
	Node      int
	Grants    []MeshGrant
}

const EventHostMesh = "host.mesh"
