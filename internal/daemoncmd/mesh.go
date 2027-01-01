package daemoncmd

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/mesh"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

type meshManager struct {
	h             *handler
	path          string
	desktop       bool
	current       atomic.Pointer[mesh.Network]
	mu            sync.Mutex
	cfg           *mesh.Config
	relay         mesh.Relay
	closed        bool
	exchange      mesh.Exchange
	states        sync.Map
	directory     sync.Map
	attempts      map[string]meshAttempt
	cancel        context.CancelFunc
	done          chan struct{}
	rosterUpdates chan *protocol.MeshRoster
}

func (h *handler) registerMesh() {
	h.mesh = &meshManager{h: h, path: filepath.Join(paths.DataDir(), "mesh.json")}
	m := h.mesh
	h.rpc.RegisterWithMeta(protocol.MethodMeshGrants, rpc.LocalOnlyMeta(true, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var q protocol.MeshGrants
		n := m.current.Load()
		if n == nil || m.desktop || !m.h.pairing.available() || json.Unmarshal(raw, &q) != nil || q.Workspace != n.Store.Workspace || q.Node != n.Store.Node || q.Node == 1 {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid mesh target")
		}
		return m.acceptGrants(q.Grants)
	})
	h.rpc.RegisterWithMeta(protocol.MethodMeshPrepare, rpc.LocalOnlyMeta(true, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var q protocol.MeshPrepare
		if json.Unmarshal(raw, &q) != nil || q.Node < 2 || q.Node > 255 || q.Workspace == "" || len(q.Workspace) > 128 {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid mesh identity")
		}
		return m.prepare(q)
	})
	h.rpc.RegisterWithMeta(protocol.MethodMeshInstall, rpc.LocalOnlyMeta(true, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var q protocol.MeshInstall
		if json.Unmarshal(raw, &q) != nil || q.Node < 2 || (!q.Detach && q.Peers[1].Certificate == "") || q.Workspace == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid mesh roster")
		}
		return struct{}{}, m.install(q)
	})
	h.rpc.RegisterWithMeta(protocol.MethodMeshExchange, rpc.LocalOnlyMeta(true, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var q protocol.MeshExchange
		m.mu.Lock()
		defer m.mu.Unlock()
		n := m.current.Load()
		if n == nil || m.h.pairing == nil || !m.h.pairing.available() || json.Unmarshal(raw, &q) != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "mesh not joined")
		}
		return m.exchange.Serve(n, q, m.changed)
	})
	h.rpc.RegisterWithMeta(protocol.MethodMeshTopology, rpc.LocalOnlyMeta(false, true), func(_ context.Context, _ json.RawMessage) (any, error) {
		return m.topology()
	})
	h.rpc.RegisterWithMeta(protocol.MethodMeshStatus, rpc.LocalOnlyMeta(false, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var q protocol.HostsHostParams
		if json.Unmarshal(raw, &q) != nil || q.Host == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "host required")
		}
		state, _ := m.states.Load(q.Host)
		code, _ := state.(string)
		return protocol.MeshHostState{Host: q.Host, State: code}, nil
	})
}

func (m *meshManager) changed() {
	if m.h.channels != nil {
		m.h.channels.Hub().ReconcileMeshRuntime()
	}
	m.h.broadcast(protocol.EventChannelEvent, channels.ChangeEvent{Kind: channels.ChangeMeta})
}
func (m *meshManager) mobile(group string) (chatbridge.MeshStatus, error) {
	n := m.current.Load()
	if n == nil {
		return chatbridge.MeshStatus{}, errors.New("mesh disabled")
	}
	ready, err := n.Store.Ready()
	if err != nil || !ready {
		return chatbridge.MeshStatus{}, errors.New("mesh initial history sync pending")
	}
	cutoff, err := n.Store.HistoryCutoff()
	if err != nil {
		return chatbridge.MeshStatus{}, err
	}
	if has, e := n.Store.HasReceipts(); e != nil {
		return chatbridge.MeshStatus{}, e
	} else if !has {
		cutoff = 0
	}
	status := chatbridge.MeshStatus{Workspace: n.Store.Workspace, Node: n.Store.Node, Progress: map[string]int64{}, HistorySince: cutoff}
	if c := m.snapshot(); c != nil && c.Managed && !c.Detached && c.Roster != nil {
		status.Managed = true
		status.Directory = map[string]chatbridge.PairRoutes{}
		status.DirectoryVersion = c.Roster.Version
		for slot, route := range c.Roster.Directory {
			status.Directory[strconv.Itoa(slot)] = chatbridge.PairRoutes{Tailscale: route.Tailscale, Relay: route.Relay, LAN: route.LAN, Fingerprint: route.Fingerprint}
		}
	}
	if group != "" {
		owner, err := m.h.channels.Store().MeshOwner(group)
		if err != nil {
			return status, err
		}
		status.Owner = owner
	}
	progress, err := n.Store.Progress()
	status.Online, status.Copies = n.Health(progress)
	for k, v := range progress {
		status.Progress[strconv.Itoa(k)] = v
	}
	return status, err
}
func (m *meshManager) projects() ([]string, error) {
	if n := m.current.Load(); n != nil {
		return n.Store.ProjectNames()
	}
	return nil, nil
}
func (m *meshManager) relayConfig() mesh.Relay {
	p := m.h.pairing
	p.mu.Lock()
	defer p.mu.Unlock()
	return mesh.Relay{URL: p.relay.URL, Key: p.relay.Key}
}
func (m *meshManager) address(slot int) string {
	p := m.h.pairing
	if p == nil || p.tailscale == nil {
		return ""
	}
	addr, _ := p.localEndpoint(9480 + slot)
	return addr
}

// Reconfiguration is serialized. In-flight readers keep their immutable
// network snapshot, backed by the same single SQLite writer.
func (m *meshManager) activateLocked(c mesh.Config) error {
	if m.closed || m.h.channels == nil {
		return errors.New("mesh unavailable")
	}
	r := m.relayConfig()
	if !m.desktop && c.Managed && c.Roster != nil {
		r = mesh.Relay{URL: c.MeshRelayURL, Key: c.MeshRelayKey}
		if c.Detached {
			r = mesh.Relay{}
		}
	}
	if reflect.DeepEqual(m.cfg, &c) && m.relay == r && m.current.Load() != nil {
		return nil
	}
	old := m.current.Swap(nil)
	m.exchange.Reset()
	if old != nil {
		old.Close()
	}
	start := func(cfg mesh.Config, relay mesh.Relay) (*mesh.Network, error) {
		n, err := mesh.StartManaged(cfg, m.h.channels.Store(), m.changed, relay, func(roster *protocol.MeshRoster) {
			if m.desktop || m.rosterUpdates == nil {
				return
			}
			select {
			case m.rosterUpdates <- roster:
			default:
			}
		})
		if err == nil && m.h.projectsStore != nil {
			n.WatchProjects(m.h.projectsStore)
		}
		return n, err
	}
	n, err := start(c, r)
	if err == nil {
		err = writePrivateJSON(m.path, c)
	}
	if err != nil {
		if n != nil {
			n.Close()
		}
		if m.cfg != nil {
			previous, _ := start(*m.cfg, m.relay)
			m.current.Store(previous)
		}
		return err
	}
	m.cfg = &c
	m.relay = r
	m.current.Store(n)
	return nil
}

func (m *meshManager) prepare(q protocol.MeshPrepare) (mesh.Peer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.desktop || m.closed || m.h.pairing == nil || m.h.channels == nil {
		return mesh.Peer{}, errors.New("not a remote mesh node")
	}
	cfg := m.cfg
	if cfg == nil {
		pending, err := mesh.Load(m.path + ".pending")
		if err != nil {
			return mesh.Peer{}, err
		}
		if pending != nil && pending.Workspace == q.Workspace && pending.Node == q.Node {
			cfg = pending
		}
	}
	if cfg == nil {
		if err := m.h.channels.Store().CheckMeshJoin(); err != nil {
			return mesh.Peer{}, protocol.Errorf(protocol.CodeConflict, "existing message history")
		}
		identity, err := mesh.Identity(q.Workspace, q.Node, m.address(q.Node))
		if err != nil {
			return mesh.Peer{}, err
		}
		if err = writePrivateJSON(m.path+".pending", identity); err != nil {
			return mesh.Peer{}, err
		}
		cfg = &identity
	}
	if cfg.Workspace != q.Workspace || cfg.Node != q.Node {
		return mesh.Peer{}, protocol.Errorf(protocol.CodeConflict, "mesh identity mismatch")
	}
	peer := cfg.Peers[q.Node]
	if addr := m.address(q.Node); addr != "" {
		peer.Address = addr
	}
	return peer, nil
}

func (m *meshManager) install(q protocol.MeshInstall) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.desktop || m.closed || m.h.pairing == nil {
		return errors.New("not a remote mesh node")
	}
	cfg := m.cfg
	if cfg == nil {
		var err error
		cfg, err = mesh.Load(m.path + ".pending")
		if err != nil {
			return err
		}
	}
	if cfg == nil || !cfg.Managed || cfg.Workspace != q.Workspace || cfg.Node != q.Node || cfg.Peers[q.Node].Certificate != q.Peers[q.Node].Certificate {
		return errors.New("unverified mesh identity")
	}
	authority := q.Peers[1].Certificate
	if cfg.Roster != nil {
		authority = cfg.Roster.Peers[1].Certificate
	}
	if err := mesh.VerifyRoster(q.Roster, cfg.Workspace, authority); err != nil {
		return err
	}
	if cfg.Roster != nil && (q.Roster.Version < cfg.Roster.Version || (q.Roster.Version == cfg.Roster.Version && !reflect.DeepEqual(q.Roster, cfg.Roster))) {
		return errors.New("stale mesh roster")
	}
	peer, member := q.Roster.Peers[cfg.Node]
	if q.Detach == member || (member && peer.Certificate != cfg.Peers[cfg.Node].Certificate) {
		return errors.New("invalid mesh roster member")
	}
	next := *cfg
	if cfg.Roster == nil && q.ReceiptVersion == channels.MeshReceiptVersion && !q.Detach {
		next.BoundedJoin = true
	}
	next.Roster = q.Roster
	next.Peers = maps.Clone(q.Roster.Peers)
	next.Detached = q.Detach
	next.MeshRelayURL, next.MeshRelayKey = q.RelayURL, q.RelayKey
	p := m.h.pairing
	if q.Detach {
		if err := p.pruneMeshGrants(nil); err != nil {
			return err
		}
		if p.available() {
			if _, err := p.acceptMeshGrants(nil); err != nil {
				return err
			}
		}
		next.Peers = map[int]mesh.Peer{cfg.Node: cfg.Peers[cfg.Node]}
		q.RelayURL, q.RelayKey = "", ""
		next.MeshRelayURL, next.MeshRelayKey = "", ""
	}
	old := m.relayConfig()
	if (cfg.ManagedRelay || old.URL == "") && (q.RelayURL != old.URL || q.RelayKey != old.Key) {
		next.ManagedRelay = q.RelayURL != ""
		if _, err := p.configureRelay(q.RelayURL, q.RelayKey); err != nil {
			return err
		}
	}
	if !q.Detach {
		if err := p.pruneMeshGrants(q.Roster.GrantFingerprints[cfg.Node]); err != nil {
			return err
		}
	}
	if err := m.activateLocked(next); err != nil {
		if next.ManagedRelay || cfg.ManagedRelay {
			_, _ = p.configureRelay(old.URL, old.Key)
		}
		return err
	}
	_ = os.Remove(m.path + ".pending")
	p.mu.Lock()
	p.enabled = !q.Detach
	p.mu.Unlock()
	if q.Detach {
		p.Stop()
	} else {
		p.Resume()
	}
	return nil
}

func (m *meshManager) start(desktop bool) error {
	m.desktop = desktop
	m.rosterUpdates = make(chan *protocol.MeshRoster, 32)
	cfg, err := mesh.Load(m.path)
	if err != nil {
		return err
	}
	if cfg != nil {
		if desktop && cfg.Roster != nil {
			for slot, r := range cfg.Roster.Directory {
				m.directory.Store(slot, chatbridge.PairRoutes{Tailscale: r.Tailscale, Relay: r.Relay, LAN: r.LAN, Fingerprint: r.Fingerprint})
			}
		}
		if err = m.activateLocked(*cfg); err != nil {
			return err
		}
		m.h.pairing.enabled = !cfg.Detached
	}
	{
		ctx, cancel := context.WithCancel(context.Background())
		m.cancel = cancel
		m.done = make(chan struct{})
		go func() {
			defer close(m.done)
			for ctx.Err() == nil {
				delay := time.Second
				if desktop && m.reconcile(ctx) {
					delay = 50 * time.Millisecond
				}
				select {
				case <-ctx.Done():
					return
				case roster := <-m.rosterUpdates:
					if !desktop {
						_ = m.receiveRoster(roster)
					}
				case <-time.After(delay):
				}
			}
		}()
	}
	return nil
}

func (m *meshManager) close() {
	if m.cancel != nil {
		m.cancel()
		<-m.done
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	if old := m.current.Swap(nil); old != nil {
		old.Close()
	}
}

func (m *meshManager) remote(ctx context.Context, host, method string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	data, err := m.h.hosts.CallHost(ctx, host, method, raw)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (m *meshManager) desired() ([]string, error) {
	doc, err := m.h.settingsStore.Load()
	if err != nil {
		return nil, err
	}
	return hostrouter.MeshHosts(doc.Values), nil
}

func (m *meshManager) snapshot() *mesh.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg == nil {
		return nil
	}
	c := *m.cfg
	c.Hosts = maps.Clone(c.Hosts)
	c.Retired = maps.Clone(c.Retired)
	c.Peers = maps.Clone(c.Peers)
	return &c
}

func (m *meshManager) save(c mesh.Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.desktop && c.Managed && c.Node == 1 {
		if m.cfg != nil && m.cfg.Roster != nil && (c.Roster == nil || c.Roster.Version != m.cfg.Roster.Version) {
			return errors.New("stale mesh configuration")
		}
		if err := m.signRoster(&c); err != nil {
			return err
		}
	}
	return m.activateLocked(c)
}

func (m *meshManager) request(ctx context.Context, host string, attempt uint64, method string, in, out any) error {
	valid := func() bool {
		st, err := m.h.hosts.router.StatusOf(host)
		if err != nil || !st.Connected || st.Disabled || st.Attempt != attempt {
			return false
		}
		switch method {
		case protocol.MethodMeshPrepare, protocol.MethodMeshGrants, protocol.MethodMeshExchange:
			wanted, e := m.desired()
			if e != nil || !slices.Contains(wanted, host) {
				return false
			}
			if method != protocol.MethodMeshPrepare {
				c := m.snapshot()
				if c == nil || c.Hosts[host] == 0 {
					return false
				}
			}
		}
		return true
	}
	if !valid() {
		return errors.New("host unavailable")
	}
	err := m.remote(ctx, host, method, in, out)
	if !valid() {
		return errors.New("stale host attempt")
	}
	return err
}

func (m *meshManager) enroll(ctx context.Context, host string, attempt uint64) error {
	c := m.snapshot()
	if c == nil {
		cfg, err := mesh.Identity("", 1, m.address(1))
		if err != nil {
			return err
		}
		cfg.LastSlot = 1
		cfg.Hosts = map[string]int{}
		if err = m.save(cfg); err != nil {
			return err
		}
		c = m.snapshot()
	}
	if !c.Managed || c.Node != 1 {
		return errors.New("manual mesh")
	}
	if c.Peers[1].Address == "" {
		if addr := m.address(1); addr != "" {
			self := c.Peers[1]
			self.Address = addr
			c.Peers[1] = self
		}
	}
	slot := c.Hosts[host]
	if slot == 0 {
		slot = c.Retired[host].Node
	}
	if slot == 0 {
		if len(c.Peers) >= 16 || c.LastSlot >= 255 {
			return errors.New("mesh full")
		}
		slot = c.LastSlot + 1
	}
	q := protocol.MeshPrepare{Workspace: c.Workspace, Node: slot}
	var peer mesh.Peer
	if err := m.request(ctx, host, attempt, protocol.MethodMeshPrepare, q, &peer); err != nil {
		return err
	}
	if prior, ok := c.Retired[host]; ok && prior.Certificate != peer.Certificate {
		return errors.New("mesh identity changed")
	}
	if old, ok := c.Peers[slot]; ok && old.Certificate != peer.Certificate {
		return errors.New("mesh identity changed")
	}
	wanted, err := m.desired()
	if err != nil || !slices.Contains(wanted, host) {
		return errors.New("mesh canceled")
	}
	if c.Hosts == nil {
		c.Hosts = map[string]int{}
	}
	delete(c.Retired, host)
	c.Hosts[host] = slot
	c.LastSlot = max(c.LastSlot, slot)
	c.Peers[slot] = peer
	if err = m.save(*c); err != nil {
		return err
	}
	return nil
}

func (m *meshManager) syncHost(ctx context.Context, c *mesh.Config, host string, attempt uint64, install bool) (bool, error) {
	slot := c.Hosts[host]
	n := m.current.Load()
	if n == nil || slot == 0 {
		return false, errors.New("not enrolled")
	}
	if install {
		r := m.relayConfig()
		req := protocol.MeshInstall{MeshPrepare: protocol.MeshPrepare{Workspace: c.Workspace, Node: slot}, Peers: c.Peers, Roster: c.Roster, RelayURL: r.URL, RelayKey: r.Key, ReceiptVersion: channels.MeshReceiptVersion}
		if err := m.request(ctx, host, attempt, protocol.MethodMeshInstall, req, nil); err != nil {
			return false, err
		}
	}
	grantErr := m.publishGrants(ctx, c, host, attempt)
	advanced, err := n.SyncSSH(ctx, slot, func(ctx context.Context, q protocol.MeshExchange) (protocol.MeshReply, error) {
		var reply protocol.MeshReply
		err := m.request(ctx, host, attempt, protocol.MethodMeshExchange, q, &reply)
		return reply, err
	}, m.changed)
	if err == nil {
		if grantErr != nil {
			m.report(host, "phone_failed")
		} else if advanced {
			m.report(host, "replicating")
		} else if c.Peers[slot].Address == "" && m.relayConfig().URL == "" {
			m.report(host, "ssh_only")
		} else if !n.Autonomous(slot) {
			m.report(host, "mesh_route_unconfirmed")
		} else if !m.attempts[host].service {
			m.report(host, "service_unconfirmed")
		} else {
			m.report(host, "ready")
		}
	}
	return advanced, err
}

type meshAttempt struct {
	attempt        uint64
	network        *mesh.Network
	checked        time.Time
	retry          time.Time
	service        bool
	serviceChecked time.Time
}

func (m *meshManager) reconcile(ctx context.Context) bool {
	wanted, err := m.desired()
	if err != nil {
		return false
	}
	c := m.snapshot()
	if c != nil && c.Managed && c.Node == 1 {
		for host, slot := range c.Hosts {
			if !slices.Contains(wanted, host) {
				m.directory.Delete(slot)
				if c.Retired == nil {
					c.Retired = map[string]mesh.Retired{}
				}
				c.Retired[host] = mesh.Retired{Node: slot, Certificate: c.Peers[slot].Certificate}
				delete(c.Peers, slot)
				delete(c.Hosts, host)
				m.states.Delete(host)
				delete(m.attempts, host)
			}
		}
		if err = m.save(*c); err != nil {
			return false
		}
	}
	if len(wanted) == 0 {
		return false
	}
	if m.attempts == nil {
		m.attempts = map[string]meshAttempt{}
	}
	more := false
	for _, host := range wanted {
		st, err := m.h.hosts.router.StatusOf(host)
		if err != nil || !st.Connected || st.Disabled {
			m.report(host, "waiting")
			continue
		}
		prev := m.attempts[host]
		if prev.attempt != st.Attempt {
			prev.service = false
			prev.serviceChecked = time.Time{}
		}
		if prev.attempt == st.Attempt && time.Now().Before(prev.retry) {
			continue
		}
		install := prev.network == nil || prev.network != m.current.Load() || prev.attempt != st.Attempt || time.Since(prev.checked) > time.Minute
		job, cancel := context.WithTimeout(ctx, 20*time.Second)
		if install {
			if prev.network == nil {
				m.report(host, "joining")
			}
			err = m.enroll(job, host, st.Attempt)
		}
		if err == nil {
			var pending bool
			pending, err = m.syncHost(job, m.snapshot(), host, st.Attempt, install)
			more = more || pending
			if err == nil && (prev.serviceChecked.IsZero() || !prev.service && time.Since(prev.serviceChecked) > time.Minute) {
				prev.service = m.h.hosts.router.PrepareMeshService(job, host, st.Attempt)
				prev.serviceChecked = time.Now()
			}
		}
		cancel()
		if err != nil {
			var pe *protocol.Error
			state := "failed"
			if errors.As(err, &pe) && pe.Code == protocol.CodeConflict {
				state = "conflict"
			}
			m.report(host, state)
			m.attempts[host] = meshAttempt{attempt: st.Attempt, retry: time.Now().Add(8 * time.Second)}
			continue
		}
		if install {
			prev.attempt = st.Attempt
			prev.network = m.current.Load()
			prev.checked = time.Now()
			prev.retry = time.Time{}
		}
		m.attempts[host] = prev

	}
	return more
}

func (m *meshManager) publishGrants(ctx context.Context, c *mesh.Config, host string, attempt uint64) error {
	slot := c.Hosts[host]
	q := protocol.MeshGrants{Workspace: c.Workspace, Node: slot}
	p := m.h.pairing
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errors.New("pairing closed")
	}
	if err := p.loadLocked(); err != nil {
		p.mu.Unlock()
		return err
	}
	if p.pairing != nil {
		q.Grants = p.pairing.MeshGrants(c.Workspace, slot)
	}
	if c.Roster == nil || !maps.Equal(grantFingerprints(q.Grants), c.Roster.GrantFingerprints[slot]) {
		p.mu.Unlock()
		return errors.New("mesh grant roster changed")
	}
	p.mu.Unlock()
	var routes chatbridge.PairRoutes
	if err := m.request(ctx, host, attempt, protocol.MethodMeshGrants, q, &routes); err != nil {
		return err
	}
	if routes.Tailscale != "" || routes.Relay != "" || len(routes.LAN) > 0 {
		m.directory.Store(slot, routes)
	}
	if len(q.Grants) == 0 {
		m.directory.Delete(slot)
	}
	return nil
}

func (c *pairingController) acceptMeshGrants(grants []protocol.MeshGrant) (chatbridge.PairRoutes, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled || c.closed {
		return chatbridge.PairRoutes{}, pairingUnavailableError()
	}
	if err := c.loadLocked(); err != nil {
		return chatbridge.PairRoutes{}, err
	}
	if c.pairing == nil && len(grants) == 0 {
		return chatbridge.PairRoutes{}, nil
	}
	if !c.running && len(grants) != 0 {
		if c.sessionFile != "" {
			if _, err := os.Stat(c.lanConfigPath()); os.IsNotExist(err) {
				if err = c.saveLANLocked(true, 0, nil); err != nil {
					return chatbridge.PairRoutes{}, err
				}
			}
		}
		port := c.port
		if port <= 0 {
			port = defaultPairingPort
		}
		endpoint := c.endpoint
		if endpoint == "" && c.tailscale != nil {
			endpoint, _ = c.localEndpoint(port)
		}
		if endpoint == "" && !c.canStandaloneLocked() {
			return chatbridge.PairRoutes{}, errors.New("no phone route")
		}
		if _, err := c.bindLocked(port, endpoint, false); err != nil {
			return chatbridge.PairRoutes{}, err
		}
	}
	if err := c.pairing.SetMeshGrants(grants); err != nil {
		return chatbridge.PairRoutes{}, err
	}
	return c.pairing.MeshRoutes(), nil
}

func (m *meshManager) report(host, state string) {
	if old, _ := m.states.Swap(host, state); old != state {
		m.h.broadcast(protocol.EventHostMesh, protocol.MeshHostState{Host: host, State: state})
	}
}

// Retire the remote grants before host inventory pruning closes the SSH link.
// Local exclusion still proceeds if the removed machine cannot be reached.
func (m *meshManager) withdraw(ctx context.Context) {
	if !m.desktop {
		return
	}
	c := m.snapshot()
	if c == nil || len(c.Hosts) == 0 {
		return
	}
	wanted, err := m.desired()
	if err != nil {
		return
	}
	removed := map[string]mesh.Retired{}
	for host, slot := range c.Hosts {
		if slices.Contains(wanted, host) {
			continue
		}
		removed[host] = mesh.Retired{Node: slot, Certificate: c.Peers[slot].Certificate}
		if c.Retired == nil {
			c.Retired = map[string]mesh.Retired{}
		}
		c.Retired[host] = removed[host]
		delete(c.Peers, slot)
		delete(c.Hosts, host)
		m.directory.Delete(slot)
	}
	if len(removed) == 0 {
		return
	}
	// Publish the signed exclusion locally first. Any already updated peer can
	// forward it even if this desktop subsequently disconnects.
	if err := m.save(*c); err != nil {
		return
	}
	c = m.snapshot()
	for host, prior := range removed {
		status, err := m.h.hosts.router.StatusOf(host)
		if err != nil || !status.Connected {
			continue
		}
		job, cancel := context.WithTimeout(ctx, 2*time.Second)
		q := protocol.MeshInstall{Detach: true, MeshPrepare: protocol.MeshPrepare{Workspace: c.Workspace, Node: prior.Node}, Peers: map[int]mesh.Peer{prior.Node: {Certificate: prior.Certificate}}, Roster: c.Roster}
		err = m.request(job, host, status.Attempt, protocol.MethodMeshInstall, q, nil)
		cancel()
		if err != nil {
			m.report(host, "detach_pending")
		}
	}
	for host, slot := range c.Hosts {
		status, err := m.h.hosts.router.StatusOf(host)
		if err != nil || !status.Connected {
			continue
		}
		job, cancel := context.WithTimeout(ctx, 2*time.Second)
		r := m.relayConfig()
		q := protocol.MeshInstall{MeshPrepare: protocol.MeshPrepare{Workspace: c.Workspace, Node: slot}, Peers: c.Peers, Roster: c.Roster, RelayURL: r.URL, RelayKey: r.Key, ReceiptVersion: channels.MeshReceiptVersion}
		_ = m.request(job, host, status.Attempt, protocol.MethodMeshInstall, q, nil)
		cancel()
	}
}

func grantFingerprints(grants []protocol.MeshGrant) map[string]string {
	out := map[string]string{}
	for _, g := range grants {
		out[g.ID] = chatbridge.MeshGrantFingerprint(g)
	}
	return out
}

func (m *meshManager) signRoster(c *mesh.Config) error {
	next := &protocol.MeshRoster{Workspace: c.Workspace, Peers: maps.Clone(c.Peers), Revoked: map[int]string{}, Directory: map[int]protocol.MeshRoute{}, GrantFingerprints: map[int]map[string]string{}}
	for _, p := range c.Retired {
		next.Revoked[p.Node] = p.Certificate
	}
	p := m.h.pairing
	p.mu.Lock()
	if err := p.loadLocked(); err != nil {
		p.mu.Unlock()
		return err
	}
	for _, slot := range c.Hosts {
		if p.pairing != nil {
			next.GrantFingerprints[slot] = grantFingerprints(p.pairing.MeshGrants(c.Workspace, slot))
		}
		if route, ok := m.directory.Load(slot); ok {
			r := route.(chatbridge.PairRoutes)
			next.Directory[slot] = protocol.MeshRoute{Tailscale: r.Tailscale, Relay: r.Relay, LAN: r.LAN, Fingerprint: r.Fingerprint}
		}
	}
	p.mu.Unlock()
	if c.Roster != nil {
		old := *c.Roster
		old.Signature = nil
		old.Version = 0
		if reflect.DeepEqual(old, *next) {
			return nil
		}
		next.Version = c.Roster.Version + 1
	} else {
		next.Version = 1
	}
	if err := c.SignRoster(next); err != nil {
		return err
	}
	c.Roster = next
	return nil
}

func (m *meshManager) acceptGrants(grants []protocol.MeshGrant) (chatbridge.PairRoutes, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg == nil || m.cfg.Detached || m.cfg.Roster == nil || len(grantFingerprints(grants)) != len(grants) || !maps.Equal(grantFingerprints(grants), m.cfg.Roster.GrantFingerprints[m.cfg.Node]) {
		return chatbridge.PairRoutes{}, errors.New("stale mesh phone grants")
	}
	return m.h.pairing.acceptMeshGrants(grants)
}

func (p *pairingController) pruneMeshGrants(allowed map[string]string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.loadLocked(); err != nil {
		return err
	}
	if p.pairing != nil {
		return p.pairing.PruneMeshGrants(allowed)
	}
	return nil
}

func (m *meshManager) receiveRoster(roster *protocol.MeshRoster) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.cfg
	if c == nil || c.Roster == nil || roster.Version <= c.Roster.Version || m.desktop || c.Detached {
		return nil
	}
	if err := mesh.VerifyRoster(roster, c.Workspace, c.Roster.Peers[1].Certificate); err != nil {
		return err
	}
	next := *c
	next.Roster = roster
	peer, member := roster.Peers[c.Node]
	if member && peer.Certificate != c.Peers[c.Node].Certificate {
		return errors.New("mesh identity changed")
	}
	next.Peers = maps.Clone(roster.Peers)
	next.Detached = !member
	if !member {
		next.Peers = map[int]mesh.Peer{c.Node: c.Peers[c.Node]}
		next.MeshRelayURL, next.MeshRelayKey = "", ""
	}
	if err := m.h.pairing.pruneMeshGrants(roster.GrantFingerprints[c.Node]); err != nil {
		return err
	}
	if err := m.activateLocked(next); err != nil {
		return err
	}
	if !member {
		p := m.h.pairing
		p.mu.Lock()
		p.enabled = false
		p.mu.Unlock()
		p.Stop()
	}
	return nil
}
