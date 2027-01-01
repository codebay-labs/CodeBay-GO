package chatbridge

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Each node receives a verifier for a different bearer. The desktop's raw
// bearer, verifier, pending rotation and other nodes' keys never travel to it.
func (p *Pairing) MeshGrants(workspace string, node int) []protocol.MeshGrant {
	p.mu.Lock()
	defer p.mu.Unlock()
	grants := []protocol.MeshGrant{}
	for key, entry := range p.sessions {
		d := entry.device
		if strings.HasPrefix(d.ID, "mesh-") || !d.HasScope(protocol.ScopeChatRead) {
			continue
		}
		mac := hmac.New(sha256.New, key[:])
		fmt.Fprintf(mac, "codebay-mesh-v1/%s/%d", workspace, node)
		digest := sha256.Sum256([]byte(hex.EncodeToString(mac.Sum(nil))))
		grants = append(grants, protocol.MeshGrant{ID: "mesh-" + d.ID, Digest: hex.EncodeToString(digest[:]), Scopes: slices.Clone(d.Scopes), Revision: d.ScopeRev, PairedAt: d.PairedAt.UnixMilli()})
	}
	slices.SortFunc(grants, func(a, b protocol.MeshGrant) int { return strings.Compare(a.ID, b.ID) })
	return grants
}

// Reconcile only managed grants. Explicitly paired devices keep their own
// lifecycle, and a full store cannot silently evict any of them.
func (p *Pairing) SetMeshGrants(grants []protocol.MeshGrant) error {
	p.mu.Lock()
	removed := map[string]uint64{}
	defer func() {
		p.mu.Unlock()
		for id, rev := range removed {
			p.notifyScopeRevoked(id, rev)
		}
	}()
	next := maps.Clone(p.sessions)
	order := p.nextOrder
	for key, entry := range next {
		if strings.HasPrefix(entry.device.ID, "mesh-") {
			delete(next, key)
		}
	}
	seen := map[string]bool{}
	if len(next)+len(grants) > p.maxSessions {
		return errors.New("phone pairing capacity exceeded")
	}
	for _, g := range grants {
		key, ok := decodeSessionDigest(g.Digest)
		if !ok || !strings.HasPrefix(g.ID, "mesh-") || len(g.ID) > 128 || seen[g.ID] || g.Revision == 0 || g.PairedAt <= 0 {
			return errors.New("invalid phone grant")
		}
		seen[g.ID] = true
		if _, ok := next[key]; ok {
			return errors.New("duplicate phone grant")
		}
		for _, scope := range g.Scopes {
			if !protocol.IsAssignableMobileScope(scope) {
				return errors.New("invalid grant scope")
			}
		}
		entry, ok := p.sessions[key]
		if !ok {
			order++
			at := time.UnixMilli(g.PairedAt)
			entry = sessionEntry{order: order, device: PairedDevice{ID: g.ID, Peer: "mesh", PairedAt: at, LastSeen: at}}
		} else if entry.device.ID != g.ID {
			return errors.New("phone grant identity changed")
		}
		entry.hasPending = false
		entry.pendingKey = [sha256.Size]byte{}
		entry.device.ScopeRev = g.Revision
		entry.device.Scopes = protocol.NormalizeScopes(g.Scopes)
		next[key] = entry
	}
	if maps.EqualFunc(p.sessions, next, func(a, b sessionEntry) bool {
		return a.device.ID == b.device.ID && a.device.ScopeRev == b.device.ScopeRev && a.hasPending == b.hasPending && a.pendingKey == b.pendingKey && slices.Equal(a.device.Scopes, b.device.Scopes)
	}) {
		return nil
	}
	old := p.sessions
	p.sessions = next
	if err := p.saveLocked(); err != nil {
		p.sessions = old
		return err
	}
	p.nextOrder = order
	for key, entry := range old {
		if other, ok := next[key]; !ok || other.device.ScopeRev != entry.device.ScopeRev || !slices.Equal(other.device.Scopes, entry.device.Scopes) {
			removed[entry.device.ID] = other.device.ScopeRev
		}
	}
	if p.state != PairStateActive {
		if len(next) == 0 {
			p.state = PairStateRevoked
		} else {
			p.state = PairStatePaired
		}
	}
	return nil
}

func (p *Pairing) MeshRoutes() PairRoutes {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.routes == nil {
		return PairRoutes{}
	}
	routes := *p.routes
	routes.LAN = slices.Clone(routes.LAN)
	return routes
}

// MeshGrantFingerprint commits to the target-specific grant and scope revision
// without transporting its verifier (or bearer). A rotation therefore retires
// the previous token even when its scopes have not changed.
func MeshGrantFingerprint(g protocol.MeshGrant) string {
	digest, ok := decodeSessionDigest(g.Digest)
	if !ok {
		return ""
	}
	sum := sha256.Sum256(digest[:])
	return fmt.Sprintf("%d:%x", g.Revision, sum)
}
func (p *Pairing) PruneMeshGrants(allowed map[string]string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := maps.Clone(p.sessions)
	removed := map[string]bool{}
	for key, entry := range next {
		if !strings.HasPrefix(entry.device.ID, "mesh-") {
			continue
		}
		sum := sha256.Sum256(key[:])
		if allowed[entry.device.ID] != fmt.Sprintf("%d:%x", entry.device.ScopeRev, sum) {
			delete(next, key)
			removed[entry.device.ID] = true
		}
	}
	if len(removed) == 0 {
		return nil
	}
	old := p.sessions
	p.sessions = next
	if err := p.saveLocked(); err != nil {
		p.sessions = old
		return err
	}
	if p.state != PairStateActive {
		if len(next) == 0 {
			p.state = PairStateRevoked
		} else {
			p.state = PairStatePaired
		}
	}
	p.mu.Unlock()
	for id := range removed {
		p.notifyScopeRevoked(id, 0)
	}
	p.mu.Lock()
	return nil
}
