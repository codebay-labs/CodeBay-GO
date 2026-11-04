package rpc

import (
	"sort"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Hub fans control-plane events out to subscribed connections. It owns the
// event sequence, so two producers cannot hand out the same number.
type Hub struct {
	mu   sync.Mutex
	subs map[string]map[string]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[string]map[string]struct{}{}} }

// Subscribe records one connection's kinds; an empty list means all of them.
func (h *Hub) Subscribe(connID string, kinds []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := map[string]struct{}{}
	for _, kind := range kinds {
		set[kind] = struct{}{}
	}
	h.subs[connID] = set
}

// Unsubscribe forgets a connection, called when its socket closes.
func (h *Hub) Unsubscribe(connID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, connID)
}

// Publish encodes one event and returns the connections that asked for it,
// together with the payload to send. A connection that cannot take the frame is
// the caller's to drop: the hub never blocks on a slow client.
func (h *Hub) Publish(registry *Registry, typ string, payload any) ([]string, []byte, error) {
	seq := registry.NextSeq()
	body, err := protocol.EncodeEvent(seq, typ, payload)
	if err != nil {
		return nil, nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var targets []string
	for connID, kinds := range h.subs {
		if len(kinds) == 0 {
			targets = append(targets, connID)
			continue
		}
		if _, wanted := kinds[typ]; wanted {
			targets = append(targets, connID)
		}
	}
	sort.Strings(targets)
	return targets, body, nil
}

// Subscribers reports how many connections are subscribed, for tests and logs.
func (h *Hub) Subscribers(typ string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for _, kinds := range h.subs {
		if len(kinds) == 0 {
			count++
			continue
		}
		if _, ok := kinds[typ]; ok {
			count++
		}
	}
	return count
}
