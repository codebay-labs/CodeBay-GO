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
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// PairProtocolType is the fixed QR payload type.
	PairProtocolType = "codebay.chat.pair"
	// PairProtocolVersion is the fixed QR payload version.
	PairProtocolVersion = 1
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
}

type sessionEntry struct {
	device PairedDevice
	order  uint64
}

// Pairing owns a volatile one-time code and a bounded set of session digests.
type Pairing struct {
	sessionFile    string
	endpoint       string
	publicEndpoint string // Optional relay URL used in QR payloads instead of endpoint.
	now            func() time.Time
	rand           io.Reader
	ttl            time.Duration
	maxSessions    int

	mu        sync.Mutex
	state     PairState
	code      string
	expiresAt time.Time
	sessions  map[[sha256.Size]byte]sessionEntry
	nextOrder uint64
}

// NewPairing validates the endpoint and creates an empty in-memory manager.
// Call Refresh to generate the first active code.
func NewPairing(cfg PairingConfig) (*Pairing, error) {
	addr, err := ValidateListenAddr(cfg.Endpoint)
	if err != nil {
		return nil, err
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
		endpoint:    addr.String(),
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

func buildPairPayload(endpoint, code string) (string, error) {
	normalized, err := validatePublicEndpoint(endpoint)
	if err != nil {
		return "", err
	}
	if err := ValidatePairCode(code); err != nil {
		return "", err
	}
	payload, err := json.Marshal(struct {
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
	if err != nil {
		return "", errors.New("encode pairing payload")
	}
	if len(payload) == 0 || len(payload) > MaxPairPayloadBytes {
		return "", errors.New("pairing payload too large")
	}
	return string(payload), nil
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
	payload, err := buildPairPayload(p.effectiveEndpointLocked(), code)
	if err != nil {
		return "", err
	}
	p.code = code
	p.state = PairStateActive
	p.expiresAt = p.now().Add(p.ttl)
	return payload, nil
}

// SetPublicEndpoint switches the endpoint embedded in QR payloads to a relay
// URL (or back to the local Tailscale endpoint when empty). Existing sessions
// and the active code are preserved; the next Snapshot encodes the new URL.
func (p *Pairing) SetPublicEndpoint(endpoint string) error {
	if endpoint != "" {
		normalized, err := validatePublicEndpoint(endpoint)
		if err != nil {
			return err
		}
		if _, err := ValidateListenAddr(normalized); err == nil {
			endpoint = ""
		} else {
			endpoint = normalized
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.publicEndpoint = endpoint
	return nil
}

func (p *Pairing) effectiveEndpointLocked() string {
	if p.publicEndpoint != "" {
		return p.publicEndpoint
	}
	return p.endpoint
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
		snap.Devices = append(snap.Devices, entry.device)
	}
	sort.Slice(snap.Devices, func(i, j int) bool {
		a, b := snap.Devices[i], snap.Devices[j]
		if a.PairedAt.Equal(b.PairedAt) {
			return a.ID < b.ID
		}
		return a.PairedAt.After(b.PairedAt)
	})
	if p.state == PairStateActive {
		payload, err := buildPairPayload(p.effectiveEndpointLocked(), p.code)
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
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.issueSessionLocked(peer)
}

func (p *Pairing) issueSessionLocked(peer string) (string, error) {
	now := p.now()
	token, err := generateSessionToken(p.rand)
	if err != nil {
		return "", err
	}
	previous, order := maps.Clone(p.sessions), p.nextOrder
	p.storeSessionLocked(token, PairedDevice{ID: rand.Text(), Peer: peer, PairedAt: now, LastSeen: now})
	if err := p.saveLocked(); err != nil {
		p.sessions, p.nextOrder = previous, order
		return "", err
	}
	return token, nil
}

// ConsumePairCode atomically validates and consumes code, then issues a
// session token. Concurrent calls with the same code yield at most one true.
func (p *Pairing) ConsumePairCode(code string) (string, bool, error) {
	return p.consumeFrom(code, "")
}

func (p *Pairing) consumeFrom(code, peer string) (string, bool, error) {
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
	token, err := p.issueSessionLocked(peer)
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
// tokens. Pair codes and the legacy static token are never session tokens.
func (p *Pairing) ValidSession(token string) bool {
	if ValidateSessionToken(token) != nil {
		return false
	}
	key := sha256.Sum256([]byte(token))
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.sessions[key]
	if ok {
		entry.device.LastSeen = p.now()
		p.sessions[key] = entry
	}
	return ok
}

// Unpair removes exactly one session. A stale UI ID cannot revoke a new pairing.
func (p *Pairing) Unpair(id string) bool {
	ok, _ := p.UnpairDevice(id)
	return ok
}

// UnpairDevice distinguishes a stale ID from a failed durable revocation.
func (p *Pairing) UnpairDevice(id string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, entry := range p.sessions {
		if id != "" && entry.device.ID == id {
			return p.removeLocked(key)
		}
	}
	return false, nil
}

func (p *Pairing) unpairToken(token string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.removeLocked(sha256.Sum256([]byte(token)))
}

func (p *Pairing) removeLocked(key [sha256.Size]byte) (bool, error) {
	entry, ok := p.sessions[key]
	if !ok {
		return false, nil
	}
	delete(p.sessions, key)
	if err := p.saveLocked(); err != nil {
		p.sessions[key] = entry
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
