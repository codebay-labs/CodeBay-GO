package chatbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sort"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Records are oldest first. The QR payload and raw bearer never enter this type.
type savedSession struct {
	Digest        string       `json:"digest"`
	PendingDigest string       `json:"pending_digest,omitempty"`
	Device        PairedDevice `json:"device"`
}

type sessionFile struct {
	Version  int            `json:"version"`
	Endpoint string         `json:"endpoint"`
	Sessions []savedSession `json:"sessions"`
}

// RestorePairing returns nil for a new installation. A damaged file must not
// silently turn into a fresh listener that rejects phones with HTTP 401.
func RestorePairing(cfg PairingConfig) (*Pairing, error) {
	const limit = 64 << 10
	data, err := readPrivateFile(cfg.SessionFile, limit+1)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	invalid := errors.New("invalid pairing data")
	var file sessionFile
	if len(data) > limit || json.Unmarshal(data, &file) != nil || (file.Version != 1 && file.Version != 2) {
		return nil, invalid
	}
	if file.Version == 1 && file.Endpoint == "" {
		return nil, invalid
	}
	cfg.Endpoint = file.Endpoint
	if file.Endpoint == "" {
		cfg.Standalone = true
	}
	p, err := NewPairing(cfg)
	if err != nil || len(file.Sessions) > p.maxSessions || len(file.Sessions) == 0 {
		return nil, invalid
	}
	ids := make(map[string]bool)
	digests := make(map[[sha256.Size]byte]bool)
	for _, r := range file.Sessions {
		key, ok := decodeSessionDigest(r.Digest)
		if !ok || r.Device.ID == "" || ids[r.Device.ID] || r.Device.PairedAt.IsZero() {
			return nil, invalid
		}
		// Records written before per-device scopes existed carry neither Scopes
		// nor ScopeRev. Backfill the default mobile scopes and revision 1 instead
		// of treating the file as damaged. A non-zero ScopeRev with empty Scopes
		// is an explicit "no permissions" state persisted with omitempty and must
		// be preserved across restarts.
		device := r.Device
		if device.ScopeRev == 0 && len(device.Scopes) == 0 {
			device.Scopes = protocol.DefaultMobileScopes()
			device.ScopeRev = 1
		} else {
			for _, scope := range device.Scopes {
				if !protocol.IsAssignableMobileScope(scope) {
					return nil, invalid
				}
			}
			device.Scopes = protocol.NormalizeScopes(device.Scopes)
			if device.ScopeRev == 0 {
				device.ScopeRev = 1
			}
		}
		if digests[key] {
			return nil, invalid
		}
		digests[key] = true
		ids[r.Device.ID] = true
		entry := sessionEntry{device: device}
		if r.PendingDigest != "" {
			pending, ok := decodeSessionDigest(r.PendingDigest)
			if !ok || digests[pending] {
				return nil, invalid
			}
			digests[pending] = true
			entry.pendingKey = pending
			entry.hasPending = true
		}
		p.nextOrder++
		entry.order = p.nextOrder
		p.sessions[key] = entry
	}
	p.state = PairStatePaired
	return p, nil
}

func (p *Pairing) saveLocked() error {
	if p.sessionFile == "" {
		return nil
	}
	if len(p.sessions) == 0 {
		err := os.Remove(p.sessionFile)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	keys := make([][sha256.Size]byte, 0, len(p.sessions))
	for key := range p.sessions {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return p.sessions[keys[i]].order < p.sessions[keys[j]].order })
	version := 1
	if p.endpoint == "" {
		version = 2
	}
	file := sessionFile{Version: version, Endpoint: p.endpoint}
	for _, key := range keys {
		entry := p.sessions[key]
		saved := savedSession{Digest: hex.EncodeToString(key[:]), Device: entry.device}
		if entry.hasPending {
			saved.PendingDigest = hex.EncodeToString(entry.pendingKey[:])
		}
		file.Sessions = append(file.Sessions, saved)
	}
	data, err := json.Marshal(file)
	if err != nil {
		return err
	}
	return writePrivateFile(p.sessionFile, data)
}

// Retire drains late HTTP handlers before releasing ownership of the file.
// A successful endpoint change discards credentials; shutdown only checkpoints last seen.
func (p *Pairing) Retire(discard bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if discard && len(p.sessions) > 0 {
		old := p.sessions
		p.sessions = make(map[[sha256.Size]byte]sessionEntry)
		if err := p.saveLocked(); err != nil {
			p.sessions = old
			return err
		}
	} else if len(p.sessions) > 0 {
		_ = p.saveLocked()
	}
	clear(p.sessions)
	p.code = ""
	p.state = PairStateRevoked
	return nil
}

func decodeSessionDigest(raw string) ([sha256.Size]byte, bool) {
	var key [sha256.Size]byte
	b, err := hex.DecodeString(raw)
	if err != nil || len(b) != sha256.Size {
		return key, false
	}
	copy(key[:], b)
	return key, true
}
