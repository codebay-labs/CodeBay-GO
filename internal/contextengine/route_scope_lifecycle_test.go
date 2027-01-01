package contextengine

import (
	"context"
	"testing"
	"time"
)

// Simulate the transport's response completion after the route has already
// been revoked and its durable state explicitly cleared.
func TestClearSessionRejectsLateUsage(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "clear-late", 32000)
	body := []byte(`{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`)
	meta := rt.prepare(body, "openai", "/v1/chat/completions", testModel, "late")
	if err := e.ClearSession("clear-late"); err != nil {
		t.Fatal(err)
	}
	rt.recordUsage(meta, usageSample{found: true, input: 123, output: 4}, 0, time.Now())
	q := usageQueryFor("clear-late", "p", meta.At.Add(-time.Second), time.Now().Add(time.Second))
	if row, ok := e.store.lastUsage(context.Background(), q.SessionID, q.ProviderID, q.Start, q.End); ok {
		t.Fatalf("cleared session resurrected by late response: input=%d", row.Input)
	}
}

// An old provider response can finish after ACP changes the selected provider.
// It belongs to its original request, not the new provider or calibration.
func TestProviderSwitchRejectsMisattributedLateUsage(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "provider-late", 32000)
	body := []byte(`{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`)
	meta := rt.prepare(body, "openai", "/v1/chat/completions", testModel, "old")
	if err := e.UpdateRoute("provider-late", RouteUpdate{ProviderID: "new", Model: testModel, Window: 32000}); err != nil {
		t.Fatal(err)
	}
	rt.recordUsage(meta, usageSample{found: true, input: 123, output: 4}, 0, time.Now())
	start, end := meta.At.Add(-time.Second).UnixMilli(), time.Now().Add(time.Second).UnixMilli()
	if row, ok := e.store.lastUsage(context.Background(), "provider-late", "new", start, end); ok {
		t.Fatalf("old provider response attributed to new provider: input=%d", row.Input)
	}
	if row, ok := e.store.lastUsage(context.Background(), "provider-late", "p", start, end); !ok || row.Input != 123 {
		t.Fatalf("old provider's usage lost: present=%v input=%d", ok, row.Input)
	}
}

func TestClearSessionGateIsLocalAndRejectsPreviousRoutes(t *testing.T) {
	e := newTestEngine(t, "", 0)
	const id = "clear-gate"
	raw := []byte(`{"model":"test-model","messages":[{"role":"user","content":"same"}]}`)
	old := historyRoute(t, e, id, 32000)
	oldMeta := old.prepare(raw, "openai", "/v1/chat/completions", testModel, "old")
	current := historyRoute(t, e, id, 32000)
	if !current.beginSessionAccess() {
		t.Fatal("active route unexpectedly invalid")
	}
	held := true
	defer func() {
		if held {
			current.endSessionAccess()
		}
	}()
	cleared := make(chan error, 1)
	go func() { cleared <- e.ClearSession(id) }()
	select {
	case err := <-cleared:
		t.Fatalf("clear did not wait for current persistent operation: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	otherDone := make(chan error, 1)
	go func() {
		_, err := e.OpenRoute(context.Background(), RouteOptions{SessionID: "independent"})
		otherDone <- err
	}()
	select {
	case err := <-otherDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("unrelated route blocked by clear")
	}
	current.endSessionAccess()
	held = false
	select {
	case err := <-cleared:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("clear did not finish")
	}
	next := historyRoute(t, e, id, 32000)
	nextMeta := next.prepare(raw, "openai", "/v1/chat/completions", testModel, "new")
	next.recordUsage(nextMeta, usageSample{found: true, input: 42}, 0, time.Now())
	old.recordUsage(oldMeta, usageSample{found: true, input: 99}, 0, time.Now())
	if !current.prepare(raw, "openai", "/v1/chat/completions", testModel, "retired").SkipMeter {
		t.Fatal("cleared route accepted a new request")
	}
	q := usageQueryFor(id, "p", oldMeta.At.Add(-time.Second), time.Now().Add(time.Second))
	if row, ok := e.store.lastUsage(context.Background(), id, "p", q.Start, q.End); !ok || row.Input != 42 {
		t.Fatalf("old route displaced new usage: %v %+v", ok, row)
	}
}

func TestProviderGenerationRejectsLateMeterAndCalibration(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "provider-generation", 32000)
	raw := []byte(`{"model":"test-model","messages":[{"role":"user","content":"same"}]}`)
	prev := rt.prepare(raw, "openai", "/v1/chat/completions", testModel, "old")
	prev.EstTokens, prev.Budget = 2000, 30000
	if err := e.UpdateRoute(rt.sessionID, RouteUpdate{ProviderID: "new", Model: testModel, Window: 32000}); err != nil {
		t.Fatal(err)
	}
	next := rt.prepare(raw, "openai", "/v1/chat/completions", testModel, "new")
	next.At = prev.At.Add(time.Millisecond)
	n := rt.beginMainMeter(next)
	rt.finishMainMeter(n, usageSample{found: true, input: 42})
	late := rt.beginMainMeter(prev)
	rt.recordUsage(prev, usageSample{found: true, input: 4000}, 0, time.Now())
	rt.finishMainMeter(late, usageSample{found: true, input: 4000})
	rt.mu.Lock()
	meter, calibration := rt.meter, rt.calibration
	rt.mu.Unlock()
	if meter != n || calibration != 0 {
		t.Fatalf("old generation changed current meter/calibration: %d", calibration)
	}
}
