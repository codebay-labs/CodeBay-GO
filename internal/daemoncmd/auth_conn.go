package daemoncmd

import (
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// deviceConn tracks one live paired-device transport connection so a scope
// revision bump or an unpair can close it immediately.
type deviceConn struct {
	deviceID string
	scopeRev uint64
	close    func()
	// revoked marks a connection whose device lost authorization. The entry
	// stays in the map until the transport closes so callerForConn fails
	// closed instead of falling back to CallerLocalIPC.
	revoked bool
}

// MarkOptionalConn attributes a connection to the opt-in loopback TCP or
// WebSocket listener. Unix IPC connections stay local by default.
func (h *handler) MarkOptionalConn(connID string) {
	if h == nil || connID == "" {
		return
	}
	h.authMu.Lock()
	if h.optional == nil {
		h.optional = make(map[string]bool)
	}
	h.optional[connID] = true
	h.authMu.Unlock()
}

func (h *handler) unmarkConn(connID string) {
	if h == nil || connID == "" {
		return
	}
	h.authMu.Lock()
	delete(h.optional, connID)
	delete(h.deviceConns, connID)
	h.authMu.Unlock()
}

// callerForConn builds the transport identity for one daemon connection.
func (h *handler) callerForConn(connID string) *protocol.CallerContext {
	h.authMu.Lock()
	dc, paired := h.deviceConns[connID]
	optional := h.optional[connID]
	h.authMu.Unlock()
	if paired {
		// A revoked or anonymous device connection must never fall through to
		// local IPC privileges.
		if dc.revoked || dc.deviceID == "" {
			return nil
		}
		return &protocol.CallerContext{
			Kind:     protocol.CallerPairedDevice,
			DeviceID: dc.deviceID,
			ScopeRev: dc.scopeRev,
		}
	}
	if optional {
		return &protocol.CallerContext{Kind: protocol.CallerOptionalToken}
	}
	return &protocol.CallerContext{Kind: protocol.CallerLocalIPC}
}

// RegisterDeviceConn records a paired-device connection so revocation can
// disconnect it without waiting for the next request.
func (h *handler) RegisterDeviceConn(connID, deviceID string, scopeRev uint64, closeFn func()) {
	if h == nil || connID == "" || deviceID == "" {
		return
	}
	h.authMu.Lock()
	if h.deviceConns == nil {
		h.deviceConns = make(map[string]deviceConn)
	}
	h.deviceConns[connID] = deviceConn{deviceID: deviceID, scopeRev: scopeRev, close: closeFn}
	h.authMu.Unlock()
}

// RevokeDeviceConnections closes tracked connections for deviceID whose scope
// revision is older than currentRev. currentRev == 0 means the device is
// unpaired, so every connection for it is closed. It returns the number of
// connections asked to close.
func (h *handler) RevokeDeviceConnections(deviceID string, currentRev uint64) int {
	if h == nil || deviceID == "" {
		return 0
	}
	type revokedConn struct {
		connID string
		close  func()
	}
	var revoked []revokedConn
	h.authMu.Lock()
	for connID, conn := range h.deviceConns {
		if conn.deviceID != deviceID {
			continue
		}
		if currentRev != 0 && conn.scopeRev >= currentRev {
			continue
		}
		if conn.revoked {
			continue
		}
		conn.revoked = true
		h.deviceConns[connID] = conn
		revoked = append(revoked, revokedConn{connID: connID, close: conn.close})
	}
	h.authMu.Unlock()
	// Detach hub subscriptions before closing the transport so no broadcast
	// after this call can still be delivered to a revoked connection.
	if h.hub != nil {
		for _, target := range revoked {
			h.hub.Unsubscribe(target.connID)
		}
	}
	for _, target := range revoked {
		if target.close != nil {
			target.close()
		}
	}
	return len(revoked)
}

// handleScopeRevoked is the pairing layer's revocation hook: it disconnects
// connections carrying the stale revision and broadcasts the event so every
// client re-authenticates. It runs outside the pairing lock.
func (h *handler) handleScopeRevoked(deviceID string, newScopeRev uint64) {
	h.RevokeDeviceConnections(deviceID, newScopeRev)
	h.broadcast(protocol.EventAuthScopeRevoked, map[string]any{
		"device_id": deviceID,
		"scope_rev": newScopeRev,
	})
}

// deviceSnapshot resolves live authoritative device state for AuthMiddleware.
func (h *handler) deviceSnapshot(deviceID string) (rpc.DeviceSnapshot, bool) {
	if h == nil || h.pairing == nil || deviceID == "" {
		return rpc.DeviceSnapshot{}, false
	}
	device, ok := h.pairing.deviceByID(deviceID)
	if !ok {
		return rpc.DeviceSnapshot{}, false
	}
	return rpc.DeviceSnapshot{
		DeviceID: device.ID,
		Scopes:   append([]string(nil), device.Scopes...),
		ScopeRev: device.ScopeRev,
		Paired:   true,
	}, true
}
