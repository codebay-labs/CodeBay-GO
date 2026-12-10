package daemoncmd

import (
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// TestSubscribeAllKindsCarriesSnapshot pins the empty-history regression: an
// empty-kinds subscribe expands to systemapi.Events, so an event missing from
// that catalog (agent.snapshot once was) never reaches any client.
func TestSubscribeAllKindsCarriesSnapshot(t *testing.T) {
	h := &handler{hub: rpc.NewHub(), rpc: rpc.NewRegistry()}
	payload, _ := json.Marshal(map[string]any{
		"id": 1, "method": "events.subscribe", "params": map[string]any{"kinds": []string{}},
	})
	if _, ok := h.subscribe("c1", ipc.Frame{Type: ipc.TypeRPC, Payload: payload}); !ok {
		t.Fatal("subscribe not intercepted")
	}
	targets, _, err := h.hub.Publish(h.rpc, protocol.EventAgentSnapshot, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0] != "c1" {
		t.Fatalf("snapshot targets = %v, want [c1]", targets)
	}
}
