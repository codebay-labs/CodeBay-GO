package chatbridge

import "sync"

// DirectInfo is the public LAN-direct connection info returned by /v1/direct.
// Version is always 1. Port and fingerprint are omitted while LAN TLS is off.
type DirectInfo struct {
	V              int    `json:"v"`
	ID             string `json:"id"`
	Direct         bool   `json:"direct"`
	TLSPort        int    `json:"tls_port,omitempty"`
	TLSFingerprint string `json:"tls_fingerprint,omitempty"`
}

// DirectDirectory stores the current device's LAN direct status behind its
// own lock so handlers can read it without touching pairing controller state.
type DirectDirectory struct {
	mu   sync.RWMutex
	info DirectInfo
}

// NewDirectDirectory creates an empty directory with protocol version 1.
func NewDirectDirectory() *DirectDirectory {
	return &DirectDirectory{info: DirectInfo{V: 1}}
}

// Set replaces the current direct info, normalizing the protocol version.
func (d *DirectDirectory) Set(info DirectInfo) {
	if d == nil {
		return
	}
	info.V = 1
	if !info.Direct {
		info.TLSPort = 0
		info.TLSFingerprint = ""
	}
	d.mu.Lock()
	d.info = info
	d.mu.Unlock()
}

// Get returns a copy of the current direct info.
func (d *DirectDirectory) Get() DirectInfo {
	if d == nil {
		return DirectInfo{V: 1}
	}
	d.mu.RLock()
	info := d.info
	d.mu.RUnlock()
	info.V = 1
	return info
}
