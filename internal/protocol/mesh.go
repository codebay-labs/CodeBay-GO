package protocol

// Enrollment and replication are restricted to trusted local IPC, including
// the authenticated SSH daemon channel. Phone callers only see mobile.mesh.
const (
	MethodMeshPrepare  = "mesh.prepare"
	MethodMeshInstall  = "mesh.install"
	MethodMeshExchange = "mesh.exchange"
	MethodMeshStatus   = "mesh.status"
	MethodMeshTopology = "mesh.topology"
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
	Peers          map[int]MeshPeer
	RelayURL       string
	RelayKey       string
	ReceiptVersion int `json:",omitempty"`
}
type MeshExchange struct {
	Workspace      string
	From           int
	After          int64
	Offset         int
	Data           []byte
	More           bool
	ReceiptVersion int           `json:",omitempty"`
	HistoryCutoff  int64         `json:",omitempty"`
	KnownProgress  map[int]int64 `json:",omitempty"`
	Snapshot       bool          `json:",omitempty"`
	AcceptGzip     bool          `json:",omitempty"`
	Encoding       string        `json:",omitempty"`
}
type MeshReply struct {
	Received          int64
	Data              []byte
	More              bool
	ReceiptVersion    int           `json:",omitempty"`
	HistoryCutoff     int64         `json:",omitempty"`
	KnownProgress     map[int]int64 `json:",omitempty"`
	BootstrapEligible bool          `json:",omitempty"`
	AcceptGzip        bool          `json:",omitempty"`
	Encoding          string        `json:",omitempty"`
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

// MeshTopology is a sanitized local-only read model. Observations are made
// by this daemon, never inferred from another node's configuration.
type MeshTopology struct {
	Active     bool               `json:"active"`
	Managed    bool               `json:"managed"`
	LocalSlot  int                `json:"local_slot"`
	Version    uint64             `json:"version"`
	Online     int                `json:"online"`
	Copies     int                `json:"copies"`
	ObservedAt int64              `json:"observed_at"`
	Nodes      []MeshTopologyNode `json:"nodes"`
}
type MeshTopologyNode struct {
	Host             string   `json:"host,omitempty"`
	Slot             int      `json:"slot"`
	Local            bool     `json:"local,omitempty"`
	Retired          bool     `json:"retired,omitempty"`
	State            string   `json:"state,omitempty"`
	DirectConfigured bool     `json:"direct_configured,omitempty"`
	RelayConfigured  bool     `json:"relay_configured,omitempty"`
	ObservedRoute    string   `json:"observed_route,omitempty"`
	HistorySince     int64    `json:"history_since,omitempty"`
	HistoryComplete  bool     `json:"history_complete,omitempty"`
	HistoryKnown     bool     `json:"history_known,omitempty"`
	HistoryReady     bool     `json:"history_ready,omitempty"`
	PhoneRoutes      []string `json:"phone_routes,omitempty"`
}
