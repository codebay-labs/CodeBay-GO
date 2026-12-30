package rpc

import (
	"encoding/json"
	"sort"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type hubSubscriber struct {
	kinds  map[string]struct{}
	caller *protocol.CallerContext
}

// Hub fans control-plane events out to subscribed connections. It owns the
// event sequence, so two producers cannot hand out the same number. Each
// subscription carries the caller snapshot used for event-level scope filtering,
// so a paired device never receives events outside its granted scopes.
type Hub struct {
	mu   sync.Mutex
	subs map[string]hubSubscriber
}

func NewHub() *Hub { return &Hub{subs: map[string]hubSubscriber{}} }

// Subscribe records one connection's kinds; an empty list means all of them.
// It defaults to a local-IPC caller so existing local callers and tests keep
// their full visibility.
func (h *Hub) Subscribe(connID string, kinds []string) {
	h.SubscribeWithCaller(connID, kinds, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
}

// SubscribeWithCaller records one connection's kinds together with the
// authenticated caller snapshot. The caller is defensively copied.
func (h *Hub) SubscribeWithCaller(connID string, kinds []string, caller *protocol.CallerContext) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := make(map[string]struct{}, len(kinds))
	for _, kind := range kinds {
		set[kind] = struct{}{}
	}
	h.subs[connID] = hubSubscriber{kinds: set, caller: caller.Clone()}
}

// Unsubscribe forgets a connection, called when its socket closes.
func (h *Hub) Unsubscribe(connID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, connID)
}

// Publish encodes one event and returns the connections that asked for it,
// together with the payload to send. It is the legacy entry point that allocates
// the sequence from the registry and leaves the instance id empty.
func (h *Hub) Publish(registry *Registry, typ string, payload any) ([]string, []byte, error) {
	return h.PublishAt(registry.NextSeq(), "", typ, payload)
}

// PublishAt encodes one event with a caller-supplied sequence and instance id
// and returns only the connections whose subscription matches both the kind and
// the event's caller visibility policy. A connection that cannot take the frame
// is the caller's to drop: the hub never blocks on a slow client.
func (h *Hub) PublishAt(seq uint64, instanceID, typ string, payload any) ([]string, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	return h.PublishRawAt(seq, instanceID, typ, raw)
}

// PublishRawAt is PublishAt with an already-encoded payload, so a caller that
// buffers events can encode and store exactly the frame it fans out.
func (h *Hub) PublishRawAt(seq uint64, instanceID, typ string, raw json.RawMessage) ([]string, []byte, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	body, err := protocol.EncodeEventRaw(instanceID, seq, typ, raw)
	if err != nil {
		return nil, nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var targets []string
	for connID, sub := range h.subs {
		if len(sub.kinds) > 0 {
			if _, wanted := sub.kinds[typ]; !wanted {
				continue
			}
		}
		if !protocol.EventVisibleTo(sub.caller, typ, raw) {
			continue
		}
		targets = append(targets, connID)
	}
	sort.Strings(targets)
	return targets, body, nil
}

// Subscribers reports how many connections are subscribed, for tests and logs.
func (h *Hub) Subscribers(typ string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for _, sub := range h.subs {
		if len(sub.kinds) == 0 {
			count++
			continue
		}
		if _, ok := sub.kinds[typ]; ok {
			count++
		}
	}
	return count
}
