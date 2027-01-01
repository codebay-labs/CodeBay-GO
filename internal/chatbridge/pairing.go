package chatbridge

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	// PairProtocolType is the fixed QR payload type.
	PairProtocolType = "codebay.chat.pair"
	// PairProtocolVersion is the QR payload version for direct Tailscale
	// endpoints; relay endpoints use PairProtocolVersionRelay with a pin.
	PairProtocolVersion = 1
	// PairProtocolVersionRelay adds the desktop TLS SPKI fingerprint pin.
	PairProtocolVersionRelay = 2
	// PairProtocolVersionRoutes carries multiple reachable routes in one QR.
	PairProtocolVersionRoutes = 3
	// PairCodeBytes is the raw entropy size of a one-time pairing code.
	PairCodeBytes = 32
	// PairCodeLength is the unpadded base64url length of a pairing code.
	PairCodeLength = 43
	// PairCodeTTL is how long a one-time pairing code remains valid.
	PairCodeTTL = 120 * time.Second
	// SessionTokenLength is the lowercase hex length of a session token.
	SessionTokenLength = 64
	// MaxPairPayloadBytes bounds the encoded QR payload.
	MaxPairPayloadBytes = 512
	// DefaultMaxPairedDevices bounds in-memory session tokens.
	DefaultMaxPairedDevices = 8
)

// PairState is the UI-visible state of the pairing window.
type PairState string

const (
	// PairStateEmpty means no pairing code has been generated yet.
	PairStateEmpty PairState = "empty"
	// PairStateActive means the displayed code is currently usable.
	PairStateActive PairState = "active"
	// PairStateExpired means the last code reached its TTL.
	PairStateExpired PairState = "expired"
	// PairStatePaired means the last code was consumed successfully.
	PairStatePaired PairState = "paired"
	// PairStateRevoked means the unused code was explicitly revoked.
	PairStateRevoked PairState = "revoked"
)

var (
	// ErrInvalidPairCode reports a malformed or non-canonical pair code.
	ErrInvalidPairCode = errors.New("invalid pairing code")
	// ErrInvalidSessionToken reports a malformed session token.
	ErrInvalidSessionToken = errors.New("invalid session token")
)

// PairingConfig configures a Pairing manager. Now and Rand are injectable for
// deterministic tests; their defaults are time.Now and crypto/rand.Reader.
type PairingConfig struct {
	SessionFile string // Optional private local store; never stores QR codes or raw tokens.
	Endpoint    string
	Now         func() time.Time
	Rand        io.Reader
	TTL         time.Duration
	MaxSessions int
	// Standalone allows an empty Tailscale endpoint so LAN-only and relay-only
	// daemons can pair without Tailscale.
	Standalone bool
}

// PairRoutes describes every route currently reachable for this desktop.
type PairRoutes struct {
	Tailscale   string   `json:"tailscale,omitempty"`
	Relay       string   `json:"relay,omitempty"`
	LAN         []string `json:"lan,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
}

// PairingSnapshot is the safe view of pairing state for the local window.
// Payload is only non-empty while State is active.
type PairingSnapshot struct {
	State         PairState
	Endpoint      string
	Payload       string
	Code          string
	ExpiresAt     time.Time
	Remaining     time.Duration
	PairedDevices int
	Devices       []PairedDevice
}

// PairedDevice contains only display data and an independent management ID.
type PairedDevice struct {
	ID       string    `json:"id"`
	Peer     string    `json:"peer"`
	PairedAt time.Time `json:"paired_at"`
	LastSeen time.Time `json:"last_seen"`
	// Scopes is the per-device permission set. ScopeRev starts at 1 for every
	// device and increments atomically whenever Scopes changes, so connections
	// authenticated against an older revision can be invalidated immediately.
	Scopes   []string `json:"scopes,omitempty"`
	ScopeRev uint64   `json:"scope_rev,omitempty"`
}

// HasScope reports whether the device currently holds scope.
func (d PairedDevice) HasScope(scope string) bool {
	for _, s := range d.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

func (d PairedDevice) clone() PairedDevice {
	out := d
	if len(d.Scopes) > 0 {
		out.Scopes = append([]string(nil), d.Scopes...)
	}
	return out
}

type sessionEntry struct {
	device     PairedDevice
	order      uint64
	pendingKey [sha256.Size]byte
	hasPending bool
}

// Pairing owns a volatile one-time code and a bounded set of session digests.
type Pairing struct {
	sessionFile       string
	endpoint          string
	publicEndpoint    string      // Optional relay URL used in QR payloads instead of endpoint.
	publicFingerprint string      // Desktop TLS SPKI pin paired with publicEndpoint.
	routes            *PairRoutes // Unified multi-route QR payload when set.
	now               func() time.Time
	rand              io.Reader
	ttl               time.Duration
	maxSessions       int

	mu        sync.Mutex
	state     PairState
	code      string
	expiresAt time.Time
	sessions  map[[sha256.Size]byte]sessionEntry
	nextOrder uint64
	// onScopeRevoked is invoked after unlock on any scope change or unbind.
	// newScopeRev is 0 when the device was unpaired.
	onScopeRevoked func(deviceID string, newScopeRev uint64)
}

// NewPairing validates the endpoint and creates an empty in-memory manager.
// Call Refresh to generate the first active code.
func NewPairing(cfg PairingConfig) (*Pairing, error) {
	var endpoint string
	if cfg.Endpoint != "" || !cfg.Standalone {
		addr, err := ValidateListenAddr(cfg.Endpoint)
		if err != nil {
			return nil, err
		}
		endpoint = addr.String()
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	r := cfg.Rand
	if r == nil {
		r = rand.Reader
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = PairCodeTTL
	}
	maxSessions := cfg.MaxSessions
	if maxSessions <= 0 {
		maxSessions = DefaultMaxPairedDevices
	}
	return &Pairing{
		sessionFile: cfg.SessionFile,
		endpoint:    endpoint,
		now:         now,
		rand:        r,
		ttl:         ttl,
		maxSessions: maxSessions,
		state:       PairStateEmpty,
		sessions:    make(map[[sha256.Size]byte]sessionEntry),
	}, nil
}

func generatePairCode(r io.Reader) (string, error) {
	buf := make([]byte, PairCodeBytes)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", fmt.Errorf("generate pairing code: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// ValidatePairCode checks the exact 43-character unpadded base64url encoding
// of 32 random bytes.
func ValidatePairCode(code string) error {
	if len(code) != PairCodeLength {
		return ErrInvalidPairCode
	}
	raw, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil || len(raw) != PairCodeBytes {
		return ErrInvalidPairCode
	}
	if base64.RawURLEncoding.EncodeToString(raw) != code {
		return ErrInvalidPairCode
	}
	return nil
}

func validatePublicEndpoint(endpoint string) (string, error) {
	if addr, err := ValidateListenAddr(endpoint); err == nil {
		return addr.String(), nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || strings.TrimRight(u.Path, "/") != u.Path {
		return "", errors.New("invalid pairing endpoint")
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != "r" || len(parts[1]) < 8 || len(parts[1]) > 64 {
		return "", errors.New("invalid pairing endpoint")
	}
	for _, c := range parts[1] {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return "", errors.New("invalid pairing endpoint")
		}
	}
	return "https://" + u.Host + "/r/" + parts[1], nil
}

func validatePairFingerprint(fp string) error {
	if len(fp) != 64 {
		return errors.New("invalid pairing fingerprint")
	}
	for i := 0; i < len(fp); i++ {
		c := fp[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return errors.New("invalid pairing fingerprint")
		}
	}
	return nil
}

func isRelayEndpoint(normalized string) bool {
	return strings.HasPrefix(normalized, "https://")
}

func buildPairPayload(endpoint, fingerprint, code string) (string, error) {
	normalized, err := validatePublicEndpoint(endpoint)
	if err != nil {
		return "", err
	}
	if err := ValidatePairCode(code); err != nil {
		return "", err
	}
	var payload []byte
	if isRelayEndpoint(normalized) {
		if err := validatePairFingerprint(fingerprint); err != nil {
			return "", err
		}
		payload, err = json.Marshal(struct {
			Type        string `json:"type"`
			Version     int    `json:"v"`
			Endpoint    string `json:"endpoint"`
			Code        string `json:"code"`
			Fingerprint string `json:"fingerprint"`
		}{
			Type:        PairProtocolType,
			Version:     PairProtocolVersionRelay,
			Endpoint:    normalized,
			Code:        code,
			Fingerprint: fingerprint,
		})
	} else {
		if fingerprint != "" {
			return "", errors.New("fingerprint is only valid for relay endpoints")
		}
		payload, err = json.Marshal(struct {
			Type     string `json:"type"`
			Version  int    `json:"v"`
			Endpoint string `json:"endpoint"`
			Code     string `json:"code"`
		}{
			Type:     PairProtocolType,
			Version:  PairProtocolVersion,
			Endpoint: normalized,
			Code:     code,
		})
	}
	if err != nil {
		return "", errors.New("encode pairing payload")
	}
	if len(payload) == 0 || len(payload) > MaxPairPayloadBytes {
		return "", errors.New("pairing payload too large")
	}
	return string(payload), nil
}

func validateLANEndpoint(raw string) (string, error) {
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		return "", errors.New("invalid LAN pairing endpoint")
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is4() || addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() {
		return "", errors.New("invalid LAN pairing endpoint")
	}
	if addr.IsPrivate() != true && !addr.IsLinkLocalUnicast() {
		return "", errors.New("invalid LAN pairing endpoint")
	}
	// Tailscale addresses (100.64/10) are not LAN routes.
	if addr.As4()[0] == 100 && addr.As4()[1]&0xc0 == 64 {
		return "", errors.New("invalid LAN pairing endpoint")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return "", errors.New("invalid LAN pairing endpoint")
	}
	return netip.AddrPortFrom(addr, uint16(p)).String(), nil
}

func normalizePairRoutes(routes PairRoutes) (PairRoutes, error) {
	var out PairRoutes
	if strings.TrimSpace(routes.Tailscale) != "" {
		addr, err := ValidateListenAddr(strings.TrimSpace(routes.Tailscale))
		if err != nil {
			return out, errors.New("invalid Tailscale pairing route")
		}
		out.Tailscale = addr.String()
	}
	if strings.TrimSpace(routes.Relay) != "" {
		normalized, err := validatePublicEndpoint(strings.TrimSpace(routes.Relay))
		if err != nil || !isRelayEndpoint(normalized) {
			return out, errors.New("invalid relay pairing route")
		}
		out.Relay = normalized
	}
	seen := map[string]bool{}
	for _, entry := range routes.LAN {
		normalized, err := validateLANEndpoint(strings.TrimSpace(entry))
		if err != nil {
			return out, err
		}
		if !seen[normalized] {
			seen[normalized] = true
			out.LAN = append(out.LAN, normalized)
		}
	}
	sort.Strings(out.LAN)
	out.Fingerprint = strings.TrimSpace(routes.Fingerprint)
	needsPin := out.Relay != "" || len(out.LAN) > 0
	if needsPin {
		if err := validatePairFingerprint(out.Fingerprint); err != nil {
			return PairRoutes{}, err
		}
	} else if out.Fingerprint != "" {
		return PairRoutes{}, errors.New("fingerprint requires a pinned route")
	}
	return out, nil
}

func buildRoutesPayload(routes PairRoutes, code string) (string, error) {
	if err := ValidatePairCode(code); err != nil {
		return "", err
	}
	normalized, err := normalizePairRoutes(routes)
	if err != nil {
		return "", err
	}
	if normalized.Tailscale == "" && normalized.Relay == "" && len(normalized.LAN) == 0 {
		return "", errors.New("no pairing routes are available")
	}
	if len(normalized.LAN) == 0 && normalized.Relay == "" {
		return buildPairPayload(normalized.Tailscale, "", code)
	}
	if len(normalized.LAN) == 0 && normalized.Tailscale == "" {
		return buildPairPayload(normalized.Relay, normalized.Fingerprint, code)
	}
	payload, err := json.Marshal(struct {
		Type        string `json:"type"`
		Version     int    `json:"v"`
		Code        string `json:"code"`
		Fingerprint string `json:"fingerprint"`
		Routes      struct {
			Tailscale string   `json:"t,omitempty"`
			Relay     string   `json:"r,omitempty"`
			LAN       []string `json:"l,omitempty"`
		} `json:"routes"`
	}{
		Type:        PairProtocolType,
		Version:     PairProtocolVersionRoutes,
		Code:        code,
		Fingerprint: normalized.Fingerprint,
		Routes: struct {
			Tailscale string   `json:"t,omitempty"`
			Relay     string   `json:"r,omitempty"`
			LAN       []string `json:"l,omitempty"`
		}{
			Tailscale: normalized.Tailscale,
			Relay:     normalized.Relay,
			LAN:       normalized.LAN,
		},
	})
	if err != nil {
		return "", errors.New("encode pairing payload")
	}
	if len(payload) == 0 || len(payload) > MaxPairPayloadBytes {
		return "", errors.New("pairing payload too large")
	}
	return string(payload), nil
}

// SetRoutes sets the multi-route QR payload. Existing sessions and the active
// code are preserved. Passing an empty route set clears the routes.
func (p *Pairing) SetRoutes(routes PairRoutes) error {
	normalized, err := normalizePairRoutes(routes)
	if err != nil {
		return err
	}
	if normalized.Tailscale == "" && normalized.Relay == "" && len(normalized.LAN) == 0 {
		p.mu.Lock()
		p.routes = nil
		p.mu.Unlock()
		return nil
	}
	if _, err := buildRoutesPayload(normalized, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); err != nil {
		return err
	}
	p.mu.Lock()
	p.routes = &normalized
	p.mu.Unlock()
	return nil
}

func (p *Pairing) buildPayloadLocked(code string) (string, error) {
	if p.routes != nil {
		return buildRoutesPayload(*p.routes, code)
	}
	return buildPairPayload(p.effectiveEndpointLocked(), p.effectiveFingerprintLocked(), code)
}

func (p *Pairing) hasRoutesLocked() bool {
	if p.routes != nil {
		r := *p.routes
		return r.Tailscale != "" || r.Relay != "" || len(r.LAN) > 0
	}
	return p.effectiveEndpointLocked() != ""
}

func generateSessionToken(r io.Reader) (string, error) {
	buf := make([]byte, 32)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// ValidateSessionToken checks the exact lowercase hex encoding of 32 bytes.
func ValidateSessionToken(token string) error {
	if len(token) != SessionTokenLength {
		return ErrInvalidSessionToken
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ErrInvalidSessionToken
		}
	}
	return nil
}

// Refresh invalidates the previous code, then generates and persists a new
// active code in memory. It returns the QR payload that must stay local.
func (p *Pairing) Refresh() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code = ""
	p.expiresAt = time.Time{}
	p.state = PairStateRevoked
	code, err := generatePairCode(p.rand)
	if err != nil {
		return "", err
	}
	payload, err := p.buildPayloadLocked(code)
	if err != nil {
		return "", err
	}
	p.code = code
	p.state = PairStateActive
	p.expiresAt = p.now().Add(p.ttl)
	return payload, nil
}

// SetPublicEndpoint switches the endpoint embedded in QR payloads to a relay
// URL (or back to the local Tailscale endpoint when empty). Relay endpoints
// require the desktop certificate's SPKI fingerprint pin. Existing sessions
// and the active code are preserved; the next Snapshot encodes the new URL.
func (p *Pairing) SetPublicEndpoint(endpoint, fingerprint string) error {
	if endpoint != "" {
		normalized, err := validatePublicEndpoint(endpoint)
		if err != nil {
			return err
		}
		if _, err := ValidateListenAddr(normalized); err == nil {
			if fingerprint != "" {
				return errors.New("fingerprint is only valid for relay endpoints")
			}
			endpoint = ""
		} else {
			if err := validatePairFingerprint(fingerprint); err != nil {
				return err
			}
			endpoint = normalized
		}
	} else if fingerprint != "" {
		return errors.New("fingerprint requires relay endpoint")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.publicEndpoint = endpoint
	p.publicFingerprint = fingerprint
	p.routes = nil
	return nil
}

func (p *Pairing) effectiveEndpointLocked() string {
	if p.publicEndpoint != "" {
		return p.publicEndpoint
	}
	return p.endpoint
}

func (p *Pairing) effectiveFingerprintLocked() string {
	if p.publicEndpoint != "" {
		return p.publicFingerprint
	}
	return ""
}

// Revoke invalidates the current unused code. Existing sessions are kept.
func (p *Pairing) Revoke() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == PairStateActive {
		p.code = ""
		p.expiresAt = time.Time{}
		p.state = PairStateRevoked
	}
}

func (p *Pairing) expireLocked(now time.Time) {
	if p.state == PairStateActive && !now.Before(p.expiresAt) {
		p.code = ""
		p.expiresAt = time.Time{}
		p.state = PairStateExpired
	}
}

// Snapshot returns the current local-window state. It advances an active code
// to expired when its TTL has elapsed.
func (p *Pairing) Snapshot() PairingSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.expireLocked(now)
	snap := PairingSnapshot{
		State:         p.state,
		Endpoint:      p.endpoint,
		PairedDevices: len(p.sessions),
	}
	for _, entry := range p.sessions {
		snap.Devices = append(snap.Devices, entry.device.clone())
	}
	sort.Slice(snap.Devices, func(i, j int) bool {
		a, b := snap.Devices[i], snap.Devices[j]
		if a.PairedAt.Equal(b.PairedAt) {
			return a.ID < b.ID
		}
		return a.PairedAt.After(b.PairedAt)
	})
	if p.state == PairStateActive {
		payload, err := p.buildPayloadLocked(p.code)
		if err == nil {
			snap.Payload = payload
			snap.Code = p.code
			snap.ExpiresAt = p.expiresAt
			snap.Remaining = p.expiresAt.Sub(now)
		}
	}
	return snap
}

// CheckPairCode reports whether code is the current active code without
// consuming it. Expired codes transition to the expired state.
func (p *Pairing) CheckPairCode(code string) bool {
	if ValidatePairCode(code) != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.expireLocked(now)
	if p.state != PairStateActive || p.code == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) == 1
}

// IssueSession issues a session token for a device already authenticated by
// another mechanism (for example the LAN password endpoint).
func (p *Pairing) IssueSession(peer string) (string, error) {
	return p.IssueSessionWithPrevious(peer, "")
}

// IssueSessionWithPrevious issues a token for peer. When previousToken names an
// existing session, that session is rotated in place: its device ID and
// PairedAt are preserved, the new token becomes pending, and no extra quota
// slot is consumed. The old token stays valid until the pending token is first
// authenticated, so a failed local save or lost response can be retried. Issuing
// another token with a pending proof confirms that proof first. Persistence failure
// leaves the active and pending tokens unchanged.
func (p *Pairing) IssueSessionWithPrevious(peer, previousToken string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.issueSessionLocked(peer, previousToken)
}

func (p *Pairing) issueSessionLocked(peer, previousToken string) (string, error) {
	now := p.now()
	token, err := generateSessionToken(p.rand)
	if err != nil {
		return "", err
	}
	previous, order := maps.Clone(p.sessions), p.nextOrder
	if p.rotateSessionLocked(previousToken, peer, token, now) {
		// Rotated in place above; existing device identity is preserved.
	} else {
		p.storeSessionLocked(token, PairedDevice{
			ID:       rand.Text(),
			Peer:     peer,
			PairedAt: now,
			LastSeen: now,
			Scopes:   protocol.DefaultMobileScopes(),
			ScopeRev: 1,
		})
	}
	if err := p.saveLocked(); err != nil {
		p.sessions, p.nextOrder = previous, order
		return "", err
	}
	return token, nil
}

func (p *Pairing) rotateSessionLocked(previousToken, peer, token string, now time.Time) bool {
	if ValidateSessionToken(previousToken) != nil {
		return false
	}
	oldKey := sha256.Sum256([]byte(previousToken))
	newKey := sha256.Sum256([]byte(token))
	var activeKey [sha256.Size]byte
	entry, found := p.sessions[oldKey]
	if found {
		activeKey = oldKey
	} else {
		for key, candidate := range p.sessions {
			if candidate.hasPending && candidate.pendingKey == oldKey && candidate.pendingKey != newKey {
				activeKey, entry, found = key, candidate, true
				break
			}
		}
	}
	if !found || strings.HasPrefix(entry.device.ID, "mesh-") || oldKey == newKey || newKey == activeKey {
		return false
	}
	if _, exists := p.sessions[newKey]; exists {
		return false
	}
	for key, candidate := range p.sessions {
		if key != activeKey && candidate.hasPending && candidate.pendingKey == newKey {
			return false
		}
	}
	// A pending proof is the credential the phone saved. Keep it usable
	// even if the response carrying the next token never arrives.
	if activeKey != oldKey {
		delete(p.sessions, activeKey)
		activeKey = oldKey
		entry.device.LastSeen = now
	}
	entry.device.Peer = peer
	p.nextOrder++
	entry.order = p.nextOrder
	entry.pendingKey = newKey
	entry.hasPending = true
	p.sessions[activeKey] = entry
	return true
}

// ConsumePairCode atomically validates and consumes code, then issues a
// session token. Concurrent calls with the same code yield at most one true.
func (p *Pairing) ConsumePairCode(code string) (string, bool, error) {
	return p.consumeFrom(code, "", "")
}

// ConsumePairCodeWithPrevious consumes code like ConsumePairCode and rotates
// previousToken's session in place when it is still valid.
func (p *Pairing) ConsumePairCodeWithPrevious(code, peer, previousToken string) (string, bool, error) {
	return p.consumeFrom(code, peer, previousToken)
}

func (p *Pairing) consumeFrom(code, peer, previousToken string) (string, bool, error) {
	if ValidatePairCode(code) != nil {
		return "", false, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.expireLocked(now)
	if p.state != PairStateActive || p.code == "" {
		return "", false, nil
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) != 1 {
		return "", false, nil
	}
	token, err := p.issueSessionLocked(peer, previousToken)
	if err != nil {
		return "", false, err
	}
	p.code = ""
	p.expiresAt = time.Time{}
	p.state = PairStatePaired
	return token, true, nil
}

func (p *Pairing) storeSessionLocked(token string, device PairedDevice) {
	key := sha256.Sum256([]byte(token))
	if len(p.sessions) >= p.maxSessions {
		var oldestKey [sha256.Size]byte
		var oldestOrder uint64
		first := true
		for k, entry := range p.sessions {
			if first || entry.order < oldestOrder {
				oldestKey = k
				oldestOrder = entry.order
				first = false
			}
		}
		if !first {
			delete(p.sessions, oldestKey)
		}
	}
	p.nextOrder++
	p.sessions[key] = sessionEntry{order: p.nextOrder, device: device}
}

// ValidSession reports whether token is one of the issued in-memory session
// tokens. A pending rotation token is promoted atomically on first use: the
// previous active token is removed and the change is persisted. Pair codes and
// the legacy static token are never session tokens.
func (p *Pairing) ValidSession(token string) bool {
	ok, _ := p.AuthenticateSession(token)
	return ok
}

// AuthenticateSession validates token and atomically commits a pending
// rotation on its first authenticated use. A persistence failure rolls back the
// promotion and returns an error so callers do not treat it as an invalid token.
func (p *Pairing) AuthenticateSession(token string) (bool, error) {
	_, ok, err := p.AuthenticateDevice(token)
	return ok, err
}

// AuthenticateDevice validates token and returns the current device snapshot,
// promoting a pending rotation token atomically on first use. A persistence
// failure rolls back the promotion and returns an error.
func (p *Pairing) AuthenticateDevice(token string) (PairedDevice, bool, error) {
	if ValidateSessionToken(token) != nil {
		return PairedDevice{}, false, nil
	}
	key := sha256.Sum256([]byte(token))
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if entry, ok := p.sessions[key]; ok {
		entry.device.LastSeen = now
		p.sessions[key] = entry
		return entry.device.clone(), true, nil
	}
	for activeKey, entry := range p.sessions {
		if !entry.hasPending || entry.pendingKey != key {
			continue
		}
		previous := maps.Clone(p.sessions)
		delete(p.sessions, activeKey)
		entry.hasPending = false
		entry.pendingKey = [sha256.Size]byte{}
		entry.device.LastSeen = now
		p.sessions[key] = entry
		if err := p.saveLocked(); err != nil {
			p.sessions = previous
			return PairedDevice{}, false, err
		}
		return entry.device.clone(), true, nil
	}
	return PairedDevice{}, false, nil
}

// DeviceByID returns a snapshot of a paired device by its stable ID.
func (p *Pairing) DeviceByID(id string) (PairedDevice, bool) {
	if id == "" {
		return PairedDevice{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, entry := range p.sessions {
		if entry.device.ID == id {
			return entry.device.clone(), true
		}
	}
	return PairedDevice{}, false
}

// SetDeviceScopes replaces a device's scopes, normalizes and de-duplicates
// them, atomically increments ScopeRev, and persists the change. On persistence
// failure the in-memory state is rolled back and the revocation hook is not
// called. The revocation hook fires outside the lock after a successful change.
func (p *Pairing) SetDeviceScopes(id string, scopes []string) (PairedDevice, error) {
	return p.SetDeviceScopesAt(id, scopes, 0)
}

// SetDeviceScopesAt rejects stale panel writes while holding the session lock.
func (p *Pairing) SetDeviceScopesAt(id string, scopes []string, expected uint64) (PairedDevice, error) {
	if id == "" {
		return PairedDevice{}, errors.New("device id is required")
	}
	normalized := protocol.NormalizeScopes(scopes)
	for _, scope := range normalized {
		if !protocol.IsAssignableMobileScope(scope) {
			return PairedDevice{}, fmt.Errorf("scope %q cannot be granted to a paired device", scope)
		}
	}
	p.mu.Lock()
	for key, entry := range p.sessions {
		if entry.device.ID != id {
			continue
		}
		previous := maps.Clone(p.sessions)
		if expected != 0 && entry.device.ScopeRev != expected {
			p.mu.Unlock()
			return PairedDevice{}, protocol.Errorf(protocol.CodeConflict, "scope revision changed")
		}
		nextRev := entry.device.ScopeRev
		if nextRev == 0 {
			nextRev = 1
		}
		nextRev++
		entry.device.Scopes = append([]string(nil), normalized...)
		entry.device.ScopeRev = nextRev
		p.sessions[key] = entry
		if err := p.saveLocked(); err != nil {
			p.sessions = previous
			p.mu.Unlock()
			return PairedDevice{}, err
		}
		device := entry.device.clone()
		p.mu.Unlock()
		p.notifyScopeRevoked(id, nextRev)
		return device, nil
	}
	p.mu.Unlock()
	return PairedDevice{}, fmt.Errorf("paired device %q not found", id)
}

// SetScopeRevokedHandler installs the callback fired after a device's scopes
// change or the device is unpaired. newScopeRev is 0 for unpairing.
func (p *Pairing) SetScopeRevokedHandler(fn func(deviceID string, newScopeRev uint64)) {
	p.mu.Lock()
	p.onScopeRevoked = fn
	p.mu.Unlock()
}

func (p *Pairing) notifyScopeRevoked(deviceID string, newRev uint64) {
	p.mu.Lock()
	fn := p.onScopeRevoked
	p.mu.Unlock()
	if fn != nil {
		fn(deviceID, newRev)
	}
}

// Unpair removes exactly one session. A stale UI ID cannot revoke a new pairing.
func (p *Pairing) Unpair(id string) bool {
	ok, _ := p.UnpairDevice(id)
	return ok
}

// UnpairDevice distinguishes a stale ID from a failed durable revocation.
func (p *Pairing) UnpairDevice(id string) (bool, error) {
	p.mu.Lock()
	removedID := ""
	for key, entry := range p.sessions {
		if id != "" && entry.device.ID == id {
			removedID = entry.device.ID
			ok, err := p.removeLocked(key)
			p.mu.Unlock()
			if ok && err == nil {
				p.notifyScopeRevoked(removedID, 0)
			}
			return ok, err
		}
	}
	p.mu.Unlock()
	return false, nil
}

func (p *Pairing) unpairToken(token string) (bool, error) {
	p.mu.Lock()
	key := sha256.Sum256([]byte(token))
	removedID := ""
	if entry, ok := p.sessions[key]; ok {
		removedID = entry.device.ID
	} else {
		for _, entry := range p.sessions {
			if entry.hasPending && entry.pendingKey == key {
				removedID = entry.device.ID
				break
			}
		}
	}
	ok, err := p.removeLocked(key)
	p.mu.Unlock()
	if ok && err == nil && removedID != "" {
		p.notifyScopeRevoked(removedID, 0)
	}
	return ok, err
}

func (p *Pairing) removeLocked(key [sha256.Size]byte) (bool, error) {
	activeKey, ok := key, false
	if _, exists := p.sessions[activeKey]; !exists {
		for candidateKey, entry := range p.sessions {
			if entry.hasPending && entry.pendingKey == key {
				activeKey, ok = candidateKey, true
				break
			}
		}
		if !ok {
			return false, nil
		}
	}
	entry, ok := p.sessions[activeKey]
	if !ok {
		return false, nil
	}
	delete(p.sessions, activeKey)
	if err := p.saveLocked(); err != nil {
		p.sessions[activeKey] = entry
		return false, err
	}
	if len(p.sessions) == 0 && p.state == PairStatePaired {
		p.state = PairStateRevoked
	}
	return true, nil
}

// TrimPairCode validates and trims outer whitespace from a pairing code.
// It is intended for locally generated or parsed values; strict validation
// still rejects padding, wrong length, and non-canonical encodings.
func TrimPairCode(raw string) (string, error) {
	code := strings.TrimSpace(raw)
	if err := ValidatePairCode(code); err != nil {
		return "", err
	}
	return code, nil
}
