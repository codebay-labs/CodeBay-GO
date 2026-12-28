package chatbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sort"
)

// Records are oldest first. The QR payload and raw bearer never enter this type.
type savedSession struct {
	Digest string       `json:"digest"`
	Device PairedDevice `json:"device"`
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
	if len(data) > limit || json.Unmarshal(data, &file) != nil || file.Version != 1 {
		return nil, invalid
	}
	cfg.Endpoint = file.Endpoint
	p, err := NewPairing(cfg)
	if err != nil || len(file.Sessions) > p.maxSessions || len(file.Sessions) == 0 {
		return nil, invalid
	}
	ids := make(map[string]bool)
	for _, r := range file.Sessions {
		b, err := hex.DecodeString(r.Digest)
		if err != nil || len(b) != sha256.Size || r.Device.ID == "" || ids[r.Device.ID] || r.Device.PairedAt.IsZero() {
			return nil, invalid
		}
		key := [sha256.Size]byte(b)
		if _, ok := p.sessions[key]; ok {
			return nil, invalid
		}
		ids[r.Device.ID] = true
		p.nextOrder++
		p.sessions[key] = sessionEntry{device: r.Device, order: p.nextOrder}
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
	file := sessionFile{Version: 1, Endpoint: p.endpoint}
	for _, key := range keys {
		file.Sessions = append(file.Sessions, savedSession{hex.EncodeToString(key[:]), p.sessions[key].device})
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
