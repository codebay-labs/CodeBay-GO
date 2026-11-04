package rpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestHubTargetsOnlySubscribers(t *testing.T) {
	registry := NewRegistry()
	hub := NewHub()
	hub.Subscribe("a", []string{protocol.EventSessionExit})
	hub.Subscribe("b", nil)
	hub.Subscribe("c", []string{protocol.EventSessionAttention})

	targets, payload, err := hub.Publish(registry, protocol.EventSessionExit, map[string]string{"id": "s"})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 || targets[0] != "a" || targets[1] != "b" {
		t.Fatalf("targets %v", targets)
	}
	var event protocol.Event
	if err := json.Unmarshal(payload, &event); err != nil {
		t.Fatal(err)
	}
	if event.Type != protocol.EventSessionExit || event.Seq == 0 {
		t.Fatalf("event %+v", event)
	}
}

func TestHubSequenceIsMonotonic(t *testing.T) {
	registry := NewRegistry()
	hub := NewHub()
	hub.Subscribe("a", nil)
	var last uint64
	for i := 0; i < 5; i++ {
		_, payload, err := hub.Publish(registry, protocol.EventSessionTitle, map[string]string{})
		if err != nil {
			t.Fatal(err)
		}
		var event protocol.Event
		_ = json.Unmarshal(payload, &event)
		if event.Seq <= last {
			t.Fatalf("seq %d after %d", event.Seq, last)
		}
		last = event.Seq
	}
}

func TestHubUnsubscribeStopsDelivery(t *testing.T) {
	registry := NewRegistry()
	hub := NewHub()
	hub.Subscribe("a", nil)
	hub.Unsubscribe("a")
	targets, _, err := hub.Publish(registry, protocol.EventSessionExit, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 0 {
		t.Fatalf("targets %v", targets)
	}
}

func TestRegistryMethodsAreSorted(t *testing.T) {
	registry := NewRegistry()
	for _, name := range []string{"b", "a", "c"} {
		registry.Register(name, func(context.Context, json.RawMessage) (any, error) { return nil, nil })
	}
	methods := registry.Methods()
	if len(methods) != 3 || methods[0] != "a" || methods[2] != "c" {
		t.Fatalf("methods %v", methods)
	}
}
