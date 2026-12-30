package rpc

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestHubPublishFiltersEventsByCallerScope(t *testing.T) {
	hub := NewHub()
	hub.Subscribe("local", nil)
	hub.SubscribeWithCaller("optional", nil, &protocol.CallerContext{Kind: protocol.CallerOptionalToken})
	hub.SubscribeWithCaller("paired-chat", nil, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1", ScopeRev: 2,
		Scopes: []string{protocol.ScopeChatRead},
	})
	hub.SubscribeWithCaller("paired-reader", nil, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1", ScopeRev: 2,
		Scopes: []string{protocol.ScopeChatRead, protocol.ScopeRuntimeRead},
	})
	hub.SubscribeWithCaller("paired-other", nil, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-2", ScopeRev: 2,
		Scopes: []string{protocol.ScopeChatRead, protocol.ScopeRuntimeRead},
	})
	hub.SubscribeWithCaller("nil-caller", nil, nil)

	publish := func(typ string, payload any) ([]string, protocol.Event) {
		targets, body, err := hub.PublishAt(42, "instance-abc", typ, payload)
		if err != nil {
			t.Fatalf("publish %s: %v", typ, err)
		}
		var ev protocol.Event
		if err := json.Unmarshal(body, &ev); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		return targets, ev
	}

	chatTargets, ev := publish(protocol.EventChannelEvent, map[string]any{"kind": "message", "reason": "message.created"})
	wantChat := []string{"local", "optional", "paired-chat", "paired-other", "paired-reader"}
	if !reflect.DeepEqual(chatTargets, wantChat) {
		t.Fatalf("channel.event targets = %v, want %v", chatTargets, wantChat)
	}
	if ev.Seq != 42 || ev.InstanceID != "instance-abc" || ev.Event != protocol.EventChannelEvent || ev.Reason != "message.created" {
		t.Fatalf("envelope = %+v", ev)
	}

	agentTargets, _ := publish(protocol.EventAgentAppend, map[string]any{"text": "x"})
	wantAgent := []string{"local", "optional", "paired-other", "paired-reader"}
	if !reflect.DeepEqual(agentTargets, wantAgent) {
		t.Fatalf("agent.append targets = %v, want %v", agentTargets, wantAgent)
	}

	// channelmcp.Event must never leak to non-local callers.
	mcpTargets, _ := publish(protocol.EventChannelMCP, map[string]any{"tool": "member_manage"})
	if !reflect.DeepEqual(mcpTargets, []string{"local"}) {
		t.Fatalf("channelmcp targets = %v, want [local]", mcpTargets)
	}

	// auth.scope_revoked is local-only or visible to the matching device.
	revokedTargets, _ := publish(protocol.EventAuthScopeRevoked, map[string]any{"device_id": "dev-1", "scope_rev": 3})
	wantRevoked := []string{"local", "paired-chat", "paired-reader"}
	if !reflect.DeepEqual(revokedTargets, wantRevoked) {
		t.Fatalf("auth.scope_revoked targets = %v, want %v", revokedTargets, wantRevoked)
	}

	// Unknown event types fail closed for paired devices and optional tokens.
	unknownTargets, _ := publish("custom.event", map[string]any{})
	if !reflect.DeepEqual(unknownTargets, []string{"local"}) {
		t.Fatalf("unknown event targets = %v, want [local]", unknownTargets)
	}
}

func TestHubSubscribeKindsAndUnsubscribe(t *testing.T) {
	hub := NewHub()
	hub.SubscribeWithCaller("c1", []string{protocol.EventCronChanged}, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	hub.SubscribeWithCaller("c2", nil, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})

	targets, _, err := hub.PublishAt(1, "inst", protocol.EventCronChanged, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(targets, []string{"c1", "c2"}) {
		t.Fatalf("cron targets = %v", targets)
	}
	targets, _, err = hub.PublishAt(2, "inst", protocol.EventCronRun, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(targets, []string{"c2"}) {
		t.Fatalf("cron.run targets = %v, want [c2]", targets)
	}

	hub.Unsubscribe("c1")
	hub.Unsubscribe("c2")
	targets, _, err = hub.PublishAt(3, "inst", protocol.EventCronRun, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 0 {
		t.Fatalf("targets after unsubscribe = %v", targets)
	}
}
