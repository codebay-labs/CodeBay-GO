package chatbridge

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// MinLANPasswordLength is the minimum length of a LAN pairing password.
	MinLANPasswordLength = 8
	// MaxLANPasswordLength bounds LAN password input.
	MaxLANPasswordLength = 128
	// lanPBKDF2Iterations is the default work factor for LAN verifiers.
	lanPBKDF2Iterations = 210_000
	lanVerifierPrefix   = "pbkdf2-sha256"
)

// LANAuth stores a salted PBKDF2 verifier for the LAN pairing password. The
// plaintext password is never retained or persisted.
type LANAuth struct {
	salt       [16]byte
	hash       [32]byte
	iterations int
}

// NewLANAuth derives a verifier from a user-chosen LAN password.
func NewLANAuth(password string) (*LANAuth, error) {
	if len(password) < MinLANPasswordLength || len(password) > MaxLANPasswordLength {
		return nil, errors.New("lan password must be 8 to 128 characters")
	}
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, errors.New("lan password verifier unavailable")
	}
	return newLANAuthWithSalt(password, salt, lanPBKDF2Iterations)
}

func newLANAuthWithSalt(password string, salt [16]byte, iterations int) (*LANAuth, error) {
	if iterations <= 0 {
		return nil, errors.New("invalid lan verifier")
	}
	derived, err := pbkdf2.Key(sha256.New, password, salt[:], iterations, sha256.Size)
	if err != nil {
		return nil, errors.New("lan password verifier unavailable")
	}
	a := &LANAuth{salt: salt, iterations: iterations}
	copy(a.hash[:], derived)
	return a, nil
}

// Encode returns the portable verifier representation persisted in the
// private pairing data directory.
func (a *LANAuth) Encode() string {
	if a == nil {
		return ""
	}
	return fmt.Sprintf("%s$%d$%s$%s", lanVerifierPrefix, a.iterations,
		base64.RawStdEncoding.EncodeToString(a.salt[:]),
		base64.RawStdEncoding.EncodeToString(a.hash[:]))
}

// ParseLANAuth decodes a persisted verifier.
func ParseLANAuth(encoded string) (*LANAuth, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != lanVerifierPrefix {
		return nil, errors.New("invalid lan verifier")
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 10_000 || iter > 5_000_000 {
		return nil, errors.New("invalid lan verifier")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(salt) != 16 {
		return nil, errors.New("invalid lan verifier")
	}
	hash, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(hash) != sha256.Size {
		return nil, errors.New("invalid lan verifier")
	}
	a := &LANAuth{iterations: iter}
	copy(a.salt[:], salt)
	copy(a.hash[:], hash)
	return a, nil
}

// Verify compares password against the stored verifier in constant time.
func (a *LANAuth) Verify(password string) bool {
	if a == nil || len(password) < MinLANPasswordLength || len(password) > MaxLANPasswordLength {
		return false
	}
	derived, err := pbkdf2.Key(sha256.New, password, a.salt[:], a.iterations, sha256.Size)
	if err != nil || len(derived) != len(a.hash) {
		return false
	}
	return subtle.ConstantTimeCompare(derived, a.hash[:]) == 1
}

// lanPairLimiter throttles password guesses per peer address.
type lanPairLimiter struct {
	mu      sync.Mutex
	entries map[string]lanPairEntry
	now     func() time.Time
}

type lanPairEntry struct {
	failures int
	resetAt  time.Time
}

func (l *lanPairLimiter) allow(peer string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string]lanPairEntry)
	}
	now := time.Now()
	if l.now != nil {
		now = l.now()
	}
	if len(l.entries) > 512 {
		for k, v := range l.entries {
			if now.After(v.resetAt) {
				delete(l.entries, k)
			}
		}
	}
	entry, ok := l.entries[peer]
	if ok && now.Before(entry.resetAt) && entry.failures >= 5 {
		return false
	}
	return true
}

func (l *lanPairLimiter) fail(peer string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string]lanPairEntry)
	}
	now := time.Now()
	if l.now != nil {
		now = l.now()
	}
	entry := l.entries[peer]
	if !now.Before(entry.resetAt) {
		entry = lanPairEntry{resetAt: now.Add(time.Minute)}
	}
	entry.failures++
	l.entries[peer] = entry
}

func (l *lanPairLimiter) reset(peer string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, peer)
}

// isLANPeerIP limits password-authenticated LAN access to private, link-local,
// and loopback addresses. Tailscale and relay requests have their own checks.
func isLANPeerIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
}
