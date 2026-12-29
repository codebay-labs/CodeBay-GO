package daemoncmd

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/lanmdns"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/relay"
)

const (
	lanConfigName   = "phone-pairing-lan.json"
	relayConfigName = "phone-pairing-relay.json"
)

type lanConfigFile struct {
	Enabled  bool   `json:"enabled"`
	Port     int    `json:"port,omitempty"`
	Verifier string `json:"verifier"`
}

type relayConfigFile struct {
	URL  string `json:"url"`
	Key  string `json:"key"`
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type lanRun struct {
	server   *http.Server
	listener net.Listener
	port     int
	done     chan struct{}
	mdns     *lanmdns.Advertiser
}

func (c *pairingController) lanConfigPath() string {
	if c.sessionFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(c.sessionFile), lanConfigName)
}

func (c *pairingController) relayConfigPath() string {
	if c.sessionFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(c.sessionFile), relayConfigName)
}

func loadJSONFile(path string, out any) bool {
	if path == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 64<<10 {
		return false
	}
	return json.Unmarshal(data, out) == nil
}

func writePrivateJSON(path string, v any) error {
	if path == "" {
		return errors.New("missing config path")
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pairing-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func generateRelayID() (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

func newRelayID() string {
	id, _ := generateRelayID()
	if id == "" {
		return "codebay-computer"
	}
	return id
}

// loadExtensionsLocked reads LAN and relay settings from private files. The
// files are optional so existing installations and tests stay LAN-off.
func (c *pairingController) loadExtensionsLocked() {
	if c.extLoaded {
		return
	}
	c.extLoaded = true
	if c.sessionFile == "" {
		c.syncDirectLocked()
		return
	}
	var lanCfg lanConfigFile
	if loadJSONFile(c.lanConfigPath(), &lanCfg) {
		c.lanEnabled = lanCfg.Enabled
		c.lanPort = lanCfg.Port
		if lanCfg.Verifier != "" {
			if auth, err := chatbridge.ParseLANAuth(lanCfg.Verifier); err == nil {
				c.lanAuth = auth
				c.lanConfigured = true
			}
		}
	}
	var relayCfg relayConfigFile
	if loadJSONFile(c.relayConfigPath(), &relayCfg) {
		c.relay = relayCfg
	}
	if c.relay.ID == "" {
		c.relay.ID = newRelayID()
	}
	c.lanSave = lanCfg
	c.relaySave = relayCfg
	c.syncDirectLocked()
}

func (c *pairingController) saveLANLocked(enabled bool, port int, auth *chatbridge.LANAuth) error {
	verifier := ""
	if auth != nil {
		verifier = auth.Encode()
	}
	cfg := lanConfigFile{Enabled: enabled, Port: port, Verifier: verifier}
	if err := writePrivateJSON(c.lanConfigPath(), cfg); err != nil {
		return pairingInternalError("lan storage")
	}
	c.lanEnabled = enabled
	c.lanPort = port
	c.lanAuth = auth
	c.lanConfigured = auth != nil
	c.syncDirectLocked()
	return nil
}

func (c *pairingController) saveRelayLocked(cfg relayConfigFile) error {
	if cfg.ID == "" {
		cfg.ID = c.relay.ID
	}
	if cfg.ID == "" {
		cfg.ID = newRelayID()
	}
	if cfg.URL == "" {
		cfg.Key = ""
	}
	if err := writePrivateJSON(c.relayConfigPath(), cfg); err != nil {
		return pairingInternalError("relay storage")
	}
	c.relay = cfg
	c.syncDirectLocked()
	return nil
}

func (c *pairingController) desiredLANPortLocked() (int, error) {
	port := c.lanPort
	if port == 0 {
		port = c.port + 1
	}
	if port < 1 || port > 65535 || port == c.port {
		return 0, errors.New("invalid lan port")
	}
	return port, nil
}

// syncDirectLocked publishes LAN/TLS direct state without taking any lock that
// can call back into the controller. DirectDirectory has its own lock.
func (c *pairingController) syncDirectLocked() {
	if c.direct == nil {
		return
	}
	info := chatbridge.DirectInfo{ID: c.relay.ID}
	if c.lanActive && c.lanRun != nil {
		info.Direct = true
		info.TLSPort = c.lanRun.port
		info.TLSFingerprint = c.lanFingerprint
	}
	c.direct.Set(info)
}

func (c *pairingController) startLANLocked(force bool) {
	if !c.running || !c.lanEnabled || c.lanAuth == nil || c.lanAuth == c.lanRunAuth && !force && c.lanRun != nil {
		if !c.lanEnabled || c.lanAuth == nil {
			c.stopLANLocked()
		} else {
			c.syncDirectLocked()
		}
		return
	}
	c.stopLANLocked()
	port, err := c.desiredLANPortLocked()
	if err != nil {
		c.lanErr = "invalid lan port"
		c.syncDirectLocked()
		return
	}
	material, err := c.ensurePairingTLS()
	if err != nil {
		c.lanErr = "lan certificate unavailable"
		c.syncDirectLocked()
		return
	}
	addr := fmt.Sprintf("0.0.0.0:%d", port)
	ln, err := c.listen("tcp4", addr)
	if err != nil {
		c.lanErr = "lan listener unavailable"
		c.syncDirectLocked()
		return
	}
	srv, err := chatbridge.NewServer(chatbridge.Config{
		Backend:          c.backend,
		Tailscale:        c.tailscale,
		Pairing:          c.pairing,
		UpstreamTimeout:  c.upstreamTimeout,
		TailscaleTimeout: c.tailscaleTimeout,
		AllowLAN:         true,
		LANAuth:          c.lanAuth,
		Direct:           c.direct,
	})
	if err != nil {
		_ = ln.Close()
		c.lanErr = "lan server unavailable"
		c.syncDirectLocked()
		return
	}
	tlsLn := tls.NewListener(ln, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{material.certificate},
	})
	httpSrv := newPairingHTTPServer(srv, c.upstreamTimeout)
	done := make(chan struct{})
	run := &lanRun{server: httpSrv, listener: tlsLn, port: port, done: done}
	c.lanRun = run
	c.lanRunAuth = c.lanAuth
	c.lanErr = ""
	c.lanActive = true
	c.lanFingerprint = material.fingerprint
	go func() {
		_ = httpSrv.Serve(tlsLn)
		close(done)
		c.serveExitedLAN(run)
	}()

	adv, err := lanmdns.New(lanmdns.Config{
		Instance: "CodeBay Go",
		Port:     port,
		ID:       c.relay.ID,
		TXT: map[string]string{
			"name": "CodeBay Go",
			"fp":   material.fingerprint,
		},
	})
	if err == nil {
		run.mdns = adv
		ctx, cancel := context.WithCancel(context.Background())
		c.mdnsCancel = cancel
		go func() { _ = adv.Run(ctx) }()
	}
	c.syncDirectLocked()
}

func (c *pairingController) stopLANLocked() {
	if c.mdnsCancel != nil {
		c.mdnsCancel()
		c.mdnsCancel = nil
	}
	if c.lanRun != nil {
		_ = c.lanRun.server.Close()
		_ = c.lanRun.listener.Close()
		<-c.lanRun.done
	}
	c.lanRun = nil
	c.lanRunAuth = nil
	c.lanActive = false
	c.lanFingerprint = ""
	c.lanErr = ""
	c.syncDirectLocked()
}

func (c *pairingController) serveExitedLAN(run *lanRun) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lanRun != run {
		return
	}
	_ = run.server.Close()
	_ = run.listener.Close()
	c.lanRun = nil
	c.lanRunAuth = nil
	c.lanActive = false
	c.lanFingerprint = ""
	if c.mdnsCancel != nil {
		c.mdnsCancel()
		c.mdnsCancel = nil
	}
	c.syncDirectLocked()
}

func (c *pairingController) startRelayLocked() {
	c.stopRelayLocked()
	if !c.running || c.pairing == nil || c.relay.URL == "" || c.relay.Key == "" {
		return
	}
	if c.run == nil || c.run.handler == nil {
		return
	}
	material, err := c.ensurePairingTLS()
	if err != nil {
		c.relayErr = "pairing certificate unavailable"
		return
	}
	c.relayFingerprint = material.fingerprint
	tunnel, err := relay.NewTunnel(relay.TunnelConfig{
		URL:     c.relay.URL,
		Key:     c.relay.Key,
		Target:  c.relay.ID,
		Name:    c.relay.Name,
		Handler: c.run.handler,
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{material.certificate},
			MinVersion:   tls.VersionTLS13,
		},
	})
	if err != nil {
		c.relayErr = "invalid relay settings"
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.relayCancel = cancel
	c.relayConnected = false
	c.relayErr = ""
	gen := c.relayGen + 1
	c.relayGen = gen
	pairing := c.pairing
	fingerprint := material.fingerprint
	base := strings.TrimRight(c.relay.URL, "/") + "/r/" + c.relay.ID
	go tunnel.Run(ctx)
	// OnChange callback is attached separately via a tiny adapter below.
	go c.watchRelay(ctx, gen, base, fingerprint, pairing, tunnel)
}

// watchRelay waits for the tunnel's connection state through a shared flag.
func (c *pairingController) watchRelay(ctx context.Context, gen int, base, fingerprint string, pairing *chatbridge.Pairing, tunnel *relay.Tunnel) {
	connected := false
	for {
		state := tunnel.Connected()
		if state != connected {
			connected = state
			c.mu.Lock()
			if c.relayGen == gen && c.pairing == pairing {
				c.relayConnected = connected
				if connected {
					c.relayErr = ""
					_ = pairing.SetPublicEndpoint(base, fingerprint)
				} else {
					c.relayErr = "reconnecting"
					_ = pairing.SetPublicEndpoint("", "")
				}
			}
			c.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (c *pairingController) stopRelayLocked() {
	if c.relayCancel != nil {
		c.relayCancel()
		c.relayCancel = nil
	}
	c.relayGen++
	c.relayConnected = false
	c.relayErr = ""
	if c.pairing != nil {
		_ = c.pairing.SetPublicEndpoint("", "")
	}
}

func (c *pairingController) snapshotExtensionsLocked(out *pairingSnapshot) {
	out.LanEnabled = c.lanEnabled
	out.LanRunning = c.lanActive
	out.LanPasswordSet = c.lanConfigured
	out.LanPort = 0
	if c.lanRun != nil {
		out.LanPort = c.lanRun.port
	}
	out.LanError = c.lanErr
	out.RelayURL = c.relay.URL
	out.RelayID = c.relay.ID
	out.RelayFingerprint = c.relayFingerprint
	out.RelayConnected = c.relayConnected
	out.RelayError = c.relayErr
}

func parseLANRPC(raw json.RawMessage) (enabled *bool, password *string, port *int, err error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil, nil, errors.New("missing lan options")
	}
	var req struct {
		Enabled  *bool   `json:"enabled"`
		Password *string `json:"password"`
		Port     *int    `json:"port"`
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, nil, nil, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, nil, nil, errors.New("trailing data")
	}
	if req.Port != nil && (*req.Port < 1 || *req.Port > 65535) {
		return nil, nil, nil, errors.New("invalid lan port")
	}
	return req.Enabled, req.Password, req.Port, nil
}

func (c *pairingController) configureLAN(enabled *bool, password *string, port *int) (pairingSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return pairingSnapshot{}, pairingInternalError("stopped")
	}
	c.loadExtensionsLocked()
	nextEnabled := c.lanEnabled
	if enabled != nil {
		nextEnabled = *enabled
	}
	nextPort := c.lanPort
	if port != nil {
		nextPort = *port
	}
	nextAuth := c.lanAuth
	if password != nil && *password != "" {
		auth, err := chatbridge.NewLANAuth(*password)
		if err != nil {
			return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "lan password must be 8 to 128 characters")
		}
		nextAuth = auth
	}
	if nextEnabled && nextAuth == nil {
		return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "lan password is required")
	}
	if password == nil && port == nil && enabled == nil {
		return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "missing lan options")
	}
	if err := c.saveLANLocked(nextEnabled, nextPort, nextAuth); err != nil {
		return pairingSnapshot{}, err
	}
	if c.running {
		if nextEnabled {
			c.startLANLocked(true)
		} else {
			c.stopLANLocked()
		}
	}
	return c.snapshotLocked(), nil
}

func (c *pairingController) configureRelay(rawURL, key string) (pairingSnapshot, error) {
	urlValue := strings.TrimSpace(rawURL)
	keyValue := strings.TrimSpace(key)
	if len(urlValue) > 512 || len(keyValue) > 256 {
		return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "relay settings too long")
	}
	c.mu.Lock()
	fingerprint := c.relayFingerprint
	c.mu.Unlock()
	if urlValue != "" {
		if keyValue == "" {
			return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "relay key is required")
		}
		normalized, err := relay.NormalizeBaseURL(urlValue)
		if err != nil {
			return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "relay url must be an https origin without query or path")
		}
		material, err := c.ensurePairingTLS()
		if err != nil {
			return pairingSnapshot{}, protocol.Errorf(protocol.CodeInternal, "pairing certificate unavailable")
		}
		fingerprint = material.fingerprint
		if _, err := relay.NewTunnel(relay.TunnelConfig{
			URL: normalized, Key: keyValue, Target: "validation-target",
			Handler: http.NotFoundHandler(),
			TLSConfig: &tls.Config{
				Certificates: []tls.Certificate{material.certificate},
				MinVersion:   tls.VersionTLS13,
			},
		}); err != nil {
			return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "relay url must use https")
		}
		urlValue = normalized
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return pairingSnapshot{}, pairingInternalError("stopped")
	}
	c.loadExtensionsLocked()
	next := c.relay
	next.URL = urlValue
	next.Key = keyValue
	if err := c.saveRelayLocked(next); err != nil {
		return pairingSnapshot{}, err
	}
	if urlValue != "" {
		c.relayFingerprint = fingerprint
	} else {
		c.relayFingerprint = ""
	}
	if c.running {
		c.stopRelayLocked()
		c.startRelayLocked()
	}
	return c.snapshotLocked(), nil
}
