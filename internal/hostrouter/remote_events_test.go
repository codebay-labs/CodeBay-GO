package hostrouter

import (
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestRemoteHostScopedEventsForwardedWithHost(t *testing.T) {
	rec := &hostEventRecorder{}
	r := New(Options{PulseInterval: -1, OnHostEvent: rec.on})
	defer r.Close()
	r.mu.Lock()
	r.hosts["devbox"] = &hostState{state: protocol.HostStateConnected, attempt: 2}
	r.mu.Unlock()

	r.handleRemoteEvent("devbox", 2, protocol.EventLSPDiagnostics, json.RawMessage(
		`{"host":"","workspace":"/srv/app","path":"/srv/app/main.go","uri":"file:///srv/app/main.go","version":3,"diagnostics":[]}`))
	// Stale attempts must be dropped before forwarding.
	r.handleRemoteEvent("devbox", 1, protocol.EventLSPDiagnostics, json.RawMessage(`{"workspace":"/srv/app"}`))
	r.handleRemoteEvent("devbox", 2, protocol.EventLSPStatus, json.RawMessage(`{"state":"running"}`))
	r.handleRemoteEvent("devbox", 2, protocol.EventLSPInstall, json.RawMessage(`{"spec_id":"gopls","state":"installed"}`))

	events := rec.snapshot()
	if len(events) != 3 {
		t.Fatalf("forwarded events = %+v, want 3", events)
	}
	wantKinds := []string{protocol.EventLSPDiagnostics, protocol.EventLSPStatus, protocol.EventLSPInstall}
	for i, want := range wantKinds {
		if events[i].kind != want {
			t.Fatalf("event %d kind = %q, want %q", i, events[i].kind, want)
		}
		payload, ok := events[i].payload.(map[string]any)
		if !ok || payload["host"] != "devbox" {
			t.Fatalf("event %d payload = %#v, want host devbox", i, events[i].payload)
		}
	}
}
