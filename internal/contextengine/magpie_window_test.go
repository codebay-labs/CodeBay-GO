package contextengine

import (
	"context"
	"testing"
	"time"
)

func TestMagpiePickerRetainsQualifiedWindow(t *testing.T) {
	const model = "provider-a/deepseek-v4.1-flash-bailian"
	e := newTestEngine(t, "", 0)
	for _, window := range []int{1000000, 4000} {
		rt, err := e.OpenRoute(contextWithTimeout(t), RouteOptions{SessionID: "magpie", ProviderID: "provider", Agent: "deepSeek", Model: `["magpie","provider-a/deepseek-v4.1-flash-bailian"]`, Tools: true, Window: window, MaxOutput: 512})
		if err != nil {
			t.Fatal(err)
		}
		res := rt.prepare(chatBody("fixture", model, []string{"A", "B", "C", "D"}, 80), "openai", "/v1/chat/completions", model, "fixture")
		if res.Window != window {
			t.Fatalf("qualified model mismatch window=%d want=%d", res.Window, window)
		}
		if window == 4000 && res.AppliedFolds == 0 {
			t.Fatal("test budget did not exercise folding")
		}
		if err := rt.update(RouteUpdate{Model: `["magpie","another/deepseek-v4.1-flash-bailian"]`}); err != nil {
			t.Fatal(err)
		}
		mismatch := rt.prepare(chatBody("fixture", model, nil, 0), "openai", "/v1/chat/completions", model, "mismatch")
		if mismatch.Window == window {
			t.Fatal("different provider reused previous window")
		}
	}
}

func TestMeasuredUsageOverridesOptimisticBudget(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "measured-budget", 4000)
	now := time.Now()
	meta := rt.prepare(chatBody("fixture", testModel, []string{"A", "B", "C", "D"}, 80), "openai", "/v1/chat/completions", testModel, "fixture")
	m := rt.beginMainMeter(meta)
	rt.finishMainMeter(m, usageSample{found: true, input: 5000, output: 20})
	got := e.Usage(context.Background(), UsageQuery{SessionID: "measured-budget", ProviderID: "p", Start: now.UnixMilli(), End: time.Now().UnixMilli() + 1})
	if got.Health != "budget" || got.Reason != "over_budget" || got.ProxyUsage != "measured" {
		t.Fatal("actual measured input should flag budget")
	}
}

func TestProxyTimingDistinguishesMeteredClose(t *testing.T) {
	if got := proxyTimingOutcome("cancelled", usageSample{found: true, input: 26, output: 8}); got != "closed_after_usage" {
		t.Fatal("metered client close was classified as pre-usage cancellation")
	}
	if got := proxyTimingOutcome("cancelled", usageSample{}); got != "cancelled" {
		t.Fatal("no-usage cancellation hidden")
	}
	if got := proxyTimingOutcome("stream_error", usageSample{found: true, input: 26}); got != "stream_error" {
		t.Fatal("stream error hidden")
	}
}
