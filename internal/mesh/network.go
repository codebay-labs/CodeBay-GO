// Package mesh replicates collaboration records between explicitly trusted daemons.
package mesh

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/relay"
)

type Peer = protocol.MeshPeer
type Retired struct {
	Node        int
	Certificate string
}
type Config struct {
	Roster       *protocol.MeshRoster `json:",omitempty"`
	MeshRelayURL string               `json:",omitempty"`
	MeshRelayKey string               `json:",omitempty"`
	Detached     bool                 `json:",omitempty"`
	ManagedRelay bool                 `json:",omitempty"`
	Retired      map[string]Retired   `json:",omitempty"`
	Managed      bool                 `json:",omitempty"`
	Hosts        map[string]int       `json:",omitempty"`
	LastSlot     int                  `json:",omitempty"`
	Workspace    string
	Node         int
	PrivateKey   string
	Peers        map[int]Peer
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err = json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	if err = c.validate(); err != nil {
		return nil, err
	}
	if c.Roster != nil {
		if err = VerifyRoster(c.Roster, c.Workspace, c.Roster.Peers[1].Certificate); err != nil {
			return nil, err
		}
		member, ok := c.Roster.Peers[c.Node]
		if c.Detached == ok || (ok && member.Certificate != c.Peers[c.Node].Certificate) {
			return nil, errors.New("invalid persisted mesh membership")
		}
	}
	return &c, nil
}

func (c Config) validate() error {
	if c.Workspace == "" || (!c.Managed && len(c.Peers) < 2) || len(c.Peers) > 16 || c.Peers[c.Node].Certificate == "" {
		return errors.New("invalid mesh membership")
	}
	seen := map[string]bool{}
	identities := map[string]bool{}
	for n, p := range c.Peers {
		if n < 1 || n > 255 || p.Certificate == "" {
			return errors.New("invalid mesh member")
		}
		if certificate, err := peerCertificate(n, p.Certificate); err != nil || identities[string(certificate.Raw)] {
			return errors.New("invalid or duplicate mesh certificate")
		} else {
			identities[string(certificate.Raw)] = true
		}
		if c.Managed && p.Address == "" {
			continue
		}
		a, err := netip.ParseAddrPort(p.Address)
		if n < 1 || n > 255 || err != nil || !a.Addr().Is4() || a.Port() == 0 || seen[p.Address] || !(a.Addr().IsPrivate() || a.Addr().IsLoopback() || netip.MustParsePrefix("100.64.0.0/10").Contains(a.Addr())) {
			return errors.New("invalid mesh peer address")
		}
		seen[p.Address] = true
	}
	return nil
}

func peerCertificate(slot int, certificate string) (*x509.Certificate, error) {
	block, rest := pem.Decode([]byte(certificate))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("invalid mesh certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	if err = cert.VerifyHostname(name(slot)); err != nil {
		return nil, err
	}
	return cert, nil
}

func name(slot int) string { return fmt.Sprintf("node-%d.mesh.invalid", slot) }

// Provision generates independent, pinned identities. No signing service is needed.
func Provision(addresses []string) ([]Config, error) {
	return Config{Workspace: rand.Text(), Peers: map[int]Peer{}}.Extend(addresses)
}

// Extend allocates previously unused slots while preserving the existing workspace.
func (c Config) Extend(addresses []string) ([]Config, error) {
	peers := make(map[int]Peer)
	last := 0
	for slot, peer := range c.Peers {
		peers[slot] = peer
		last = max(last, slot)
	}
	if len(addresses) == 0 || last+len(addresses) > 16 {
		return nil, errors.New("expected 2 to 16 mesh nodes")
	}
	configs := make([]Config, len(addresses))
	workspace := c.Workspace
	for i, addr := range addresses {
		n := last + i + 1
		cfg, err := newIdentity(workspace, n, addr)
		if err != nil {
			return nil, err
		}
		peers[n] = cfg.Peers[n]
		cfg.Peers = peers
		cfg.Managed = false
		configs[i] = cfg
	}
	return configs, configs[0].validate()
}

// Identity is generated on the participating host. Only its public peer
// description is returned to the enrolling desktop.
func Identity(workspace string, node int, address string) (Config, error) {
	if node < 1 || node > 255 {
		return Config{}, errors.New("invalid node slot")
	}
	if workspace == "" {
		workspace = rand.Text()
	}
	return newIdentity(workspace, node, address)
}
func newIdentity(workspace string, n int, addr string) (Config, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Config{}, err
	}
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(int64(n)), Subject: pkix.Name{CommonName: name(n)}, DNSNames: []string{name(n)},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(5, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		return Config{}, err
	}
	raw, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return Config{}, err
	}
	peer := Peer{Address: addr, Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
	return Config{Managed: true, Workspace: workspace, Node: n, PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: raw})), Peers: map[int]Peer{n: peer}}, nil
}

type observation struct {
	seen     time.Time
	progress map[int]int64
}
type Network struct {
	ctx          context.Context
	mu           sync.Mutex
	observations map[int]observation
	autonomous   map[int]time.Time
	roster       *protocol.MeshRoster
	Store        *channels.MeshStore
	server       *http.Server
	cancel       context.CancelFunc
	wg           sync.WaitGroup
}

func Start(c Config, store *channels.Store, changed func()) (*Network, error) {
	return StartWithRelay(c, store, changed, Relay{})
}
func StartWithRelay(c Config, store *channels.Store, changed func(), r Relay) (*Network, error) {
	return StartManaged(c, store, changed, r, nil)
}

const rosterHeader = "Mesh-Roster"

func pinned(certPEM string, state tls.ConnectionState) error {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil || len(state.PeerCertificates) != 1 || !bytes.Equal(block.Bytes, state.PeerCertificates[0].Raw) {
		return errors.New("mesh certificate pin mismatch")
	}
	return nil
}

func StartManaged(c Config, store *channels.Store, changed func(), r Relay, rosterChanged func(*protocol.MeshRoster)) (*Network, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	self := c.Peers[c.Node]
	cert, err := tls.X509KeyPair([]byte(self.Certificate), []byte(c.PrivateKey))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	type routes struct{ direct, relay *http.Client }
	clients := map[int]routes{}
	active := map[string]bool{}
	for n, p := range c.Peers {
		if n == c.Node {
			continue
		}
		pin := x509.NewCertPool()
		if !pin.AppendCertsFromPEM([]byte(p.Certificate)) || !roots.AppendCertsFromPEM([]byte(p.Certificate)) {
			return nil, errors.New("invalid mesh certificate")
		}
		block, _ := pem.Decode([]byte(p.Certificate))
		active[string(block.Bytes)] = true
		newClient := func(dial func(context.Context, string, string) (net.Conn, error)) *http.Client {
			return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
				Transport: &http.Transport{IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 5 * time.Second,
					DialContext: dial, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, RootCAs: pin, ServerName: name(n),
						VerifyConnection: func(state tls.ConnectionState) error { return pinned(p.Certificate, state) }}}}
		}
		var route routes
		if p.Address != "" {
			route.direct = newClient(func(ctx context.Context, _, _ string) (net.Conn, error) {
				d := net.Dialer{Timeout: 2 * time.Second}
				return d.DialContext(ctx, "tcp4", p.Address)
			})
		}
		if r.URL != "" {
			route.relay = newClient(func(ctx context.Context, _, _ string) (net.Conn, error) { return r.dial(ctx, c.Workspace, n) })
		}
		if route.direct != nil || route.relay != nil {
			clients[n] = route
		}
	}
	// Retired peers may only receive their signed retirement proof. They can
	// never read a page or obtain a fresh grant from this network.
	retired := map[string]bool{}
	if c.Roster != nil && !c.Detached {
		for _, certPEM := range c.Roster.Revoked {
			if block, _ := pem.Decode([]byte(certPEM)); block != nil && roots.AppendCertsFromPEM([]byte(certPEM)) {
				retired[string(block.Bytes)] = true
			}
		}
	}
	var encodedRoster string
	if c.Roster != nil {
		raw, e := json.Marshal(c.Roster)
		if e != nil {
			return nil, e
		}
		encodedRoster = base64.RawStdEncoding.EncodeToString(raw)
	}
	var ln net.Listener
	if self.Address != "" && !c.Detached {
		ln, err = net.Listen("tcp4", self.Address)
	}
	if err != nil && !errors.Is(err, syscall.EADDRNOTAVAIL) {
		return nil, err
	}
	replica, err := store.EnableMesh(c.Workspace, c.Node)
	if err != nil {
		if ln != nil {
			ln.Close()
		}
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	network := &Network{Store: replica, cancel: cancel, ctx: ctx, observations: map[int]observation{}, autonomous: map[int]time.Time{}, roster: c.Roster}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/changes", func(w http.ResponseWriter, r *http.Request) {
		pos, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		if err != nil || pos < 0 || r.Header.Get("Mesh-Workspace") != c.Workspace {
			http.Error(w, "invalid request", 400)
			return
		}
		tlsState := r.TLS
		if tlsState == nil {
			tlsState = relay.InnerTLSState(r.Context())
		}
		if tlsState == nil || len(tlsState.PeerCertificates) != 1 {
			http.Error(w, "mesh identity required", 403)
			return
		}
		raw := string(tlsState.PeerCertificates[0].Raw)
		if !active[raw] && !retired[raw] {
			http.Error(w, "mesh member unavailable", 403)
			return
		}
		if encodedRoster != "" {
			w.Header().Set(rosterHeader, encodedRoster)
		}
		if !active[raw] {
			http.Error(w, "mesh membership retired", 403)
			return
		}
		page, err := replica.Page(pos)
		if err == nil {
			page.Progress, err = replica.Progress()
		}
		if err != nil {
			http.Error(w, "unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(page)
	})
	server := &http.Server{Handler: mux, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 35 * time.Second, MaxHeaderBytes: 8192}
	network.server = server
	tc := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert}
	if r.URL != "" && !c.Detached {
		if err := r.start(network, c, mux, tc); err != nil {
			cancel()
			if ln != nil {
				ln.Close()
			}
			return nil, err
		}
	}
	if self.Address != "" && !c.Detached {
		network.wg.Go(func() {
			for ln == nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
				}
				var listenErr error
				ln, listenErr = net.Listen("tcp4", self.Address)
				if listenErr != nil {
					continue
				}
			}
			listener := tls.NewListener(ln, tc)
			if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("mesh: %v", err)
			}
		})
	}
	for n, route := range clients {
		network.wg.Go(func() {
			if route.direct != nil {
				defer route.direct.CloseIdleConnections()
			}
			if route.relay != nil {
				defer route.relay.CloseIdleConnections()
			}
			delay := time.Second
			for ctx.Err() == nil {
				var advanced, more bool
				var err error
				if route.direct != nil {
					advanced, more, err = network.pullRoster(ctx, replica, route.direct, n, name(n), rosterChanged)
				}
				if route.relay != nil && (route.direct == nil || err != nil) && ctx.Err() == nil {
					advanced, more, err = network.pullRoster(ctx, replica, route.relay, n, name(n), rosterChanged)
				}
				if err != nil {
					if delay <= time.Second {
						log.Printf("mesh peer %d: %v", n, err)
					}
					delay = min(30*time.Second, max(2*time.Second, delay*2))
				} else {
					if advanced && changed != nil {
						changed()
					}
					delay = time.Second
					if more {
						delay = 25 * time.Millisecond
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		})
	}
	return network, nil
}

func (network *Network) pull(ctx context.Context, m *channels.MeshStore, client *http.Client, peer int, address string) (bool, bool, error) {
	return network.pullRoster(ctx, m, client, peer, address, nil)
}

func (network *Network) pullRoster(ctx context.Context, m *channels.MeshStore, client *http.Client, peer int, address string, rosterChanged func(*protocol.MeshRoster)) (bool, bool, error) {
	pos, err := m.Cursor(peer)
	if err != nil {
		return false, false, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://%s/v1/changes?after=%d", address, pos), nil)
	if err != nil {
		return false, false, err
	}
	req.Header.Set("Mesh-Workspace", m.Workspace)
	resp, err := client.Do(req)
	if err != nil {
		return false, false, err
	}
	defer resp.Body.Close()
	if rosterChanged != nil {
		if value := resp.Header.Get(rosterHeader); value != "" && len(value) < 2<<20 {
			var r protocol.MeshRoster
			if b, e := base64.RawStdEncoding.DecodeString(value); e == nil && json.Unmarshal(b, &r) == nil {
				if network.roster != nil {
					if err := VerifyRoster(&r, m.Workspace, network.roster.Peers[1].Certificate); err != nil {
						return false, false, err
					}
					if r.Version > network.roster.Version {
						rosterChanged(&r)
						if r.Peers[m.Node].Certificate == "" || r.Peers[peer].Certificate == "" {
							return false, false, errors.New("mesh membership retired")
						}
					}
				}
			}
		}
	}
	if resp.StatusCode != 200 {
		return false, false, fmt.Errorf("replication HTTP %d", resp.StatusCode)
	}
	var page channels.MeshPage
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&page); err != nil {
		return false, false, err
	}
	changed, err := m.Apply(peer, pos, page)
	if err == nil {
		network.Observe(peer, page.Progress)
		network.mu.Lock()
		network.autonomous[peer] = time.Now()
		network.mu.Unlock()
	}
	return changed, len(page.Events) > 0, err
}

func (n *Network) Close() {
	n.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if n.server.Shutdown(ctx) != nil {
		n.server.Close()
	}
	n.wg.Wait()
}

// Health counts recently reachable peers that have durably seen the local frontier.
func (n *Network) Health(progress map[int]int64) (online, copies int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	online, copies = 1, 1
	for _, obs := range n.observations {
		if time.Since(obs.seen) > 10*time.Second {
			continue
		}
		online++
		current := true
		for origin, seq := range progress {
			if obs.progress[origin] < seq {
				current = false
				break
			}
		}
		if current {
			copies++
		}
	}
	return
}

func (n *Network) WatchProjects(store *projects.Store) {
	n.wg.Go(func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		var last time.Time
		for {
			info, err := os.Stat(store.Path())
			if errors.Is(err, os.ErrNotExist) || (err == nil && !info.ModTime().Equal(last)) {
				list, err := store.Load()
				if err == nil {
					names := make([]string, 0, len(list))
					for _, p := range list {
						names = append(names, p.Name)
					}
					if err = n.Store.PublishProjects(names); err != nil {
						log.Printf("mesh project catalog: %v", err)
					} else if info != nil {
						last = info.ModTime()
					} else {
						last = time.Time{}
					}
				}
			}
			select {
			case <-n.ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
}

func (n *Network) Observe(peer int, progress map[int]int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.observations[peer] = observation{time.Now(), progress}
}

// Autonomous reports a recent successful authenticated direct/Relay page,
// independent of desktop-owned SSH exchange.
func (n *Network) Autonomous(peer int) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return time.Since(n.autonomous[peer]) <= 10*time.Second
}
