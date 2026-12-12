package daemoncmd

import (
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// TestSubscribeAllKindsCarriesSnapshot pins the missing-event regression: an
// empty-kinds subscribe expands to systemapi.Events, so any event missing from
// that catalog (such as agent.snapshot, agent.queue, agent.elicit, or
// agent.stderr) never reaches any client.
func TestSubscribeAllKindsCarriesSnapshot(t *testing.T) {
	h := &handler{hub: rpc.NewHub(), rpc: rpc.NewRegistry()}
	payload, _ := json.Marshal(map[string]any{
		"id": 1, "method": "events.subscribe", "params": map[string]any{"kinds": []string{}},
	})
	if _, ok := h.subscribe("c1", ipc.Frame{Type: ipc.TypeRPC, Payload: payload}); !ok {
		t.Fatal("subscribe not intercepted")
	}
	for _, kind := range []string{
		protocol.EventAgentSnapshot,
		protocol.EventAgentQueue,
		protocol.EventAgentElicit,
		protocol.EventAgentStderr,
	} {
		targets, _, err := h.hub.Publish(h.rpc, kind, map[string]any{})
		if err != nil {
			t.Fatalf("publish %s: %v", kind, err)
		}
		if len(targets) != 1 || targets[0] != "c1" {
			t.Fatalf("%s targets = %v, want [c1]", kind, targets)
		}
	}
}
