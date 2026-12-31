package contextengine

import (
	"bytes"
	"context"
	"net"
	"sync"
	"testing"
	"time"
)

func TestCancelledPrepareDoesNotMutateRoute(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "cancelled", 100000)
	body := anthropicBody("synthetic prompt", testModel, nil)
	ctx, cancel := context.WithCancel(context.Background())
	rt.planMu.Lock()
	done := make(chan *prepareResult, 1)
	go func() { done <- rt.prepareContext(ctx, body, "anthropic", "/messages", testModel, "cancelled") }()
	cancel()
	rt.planMu.Unlock()
	select {
	case res := <-done:
		if !res.SkipMeter || !bytes.Equal(res.Body, body) || rt.turn != 0 {
			t.Fatal("cancelled request mutated the route")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled preparation did not complete")
	}
}

func TestConcurrentContextMCPSetupKeepsSocketReachable(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "concurrent-mcp", 100000)
	const calls = 16
	var wg sync.WaitGroup
	out := make(chan map[string]any, calls)
	start := make(chan struct{})
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; out <- rt.MCPServer() }()
	}
	close(start)
	wg.Wait()
	close(out)
	for server := range out {
		if server == nil {
			t.Fatal("concurrent setup failed")
		}
		args, ok := server["args"].([]string)
		if !ok || len(args) != 2 {
			t.Fatal("invalid MCP server")
		}
		c, err := net.DialTimeout("unix", args[1], time.Second)
		if err != nil {
			t.Fatalf("MCP socket not reachable: %v", err)
		}
		_ = c.Close()
	}
}

func TestObservePreparationPreservesBodyAndEstimate(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt, err := e.OpenRoute(context.Background(), RouteOptions{SessionID: "observe", Model: testModel, Window: 100000, Tools: false})
	if err != nil {
		t.Fatal(err)
	}
	body := anthropicBody("synthetic prompt", testModel, nil)
	res := rt.prepare(body, "anthropic", "/messages", testModel, "fixture")
	if res.Changed || !bytes.Equal(body, res.Body) || res.EstTokens != EstimateTokens(string(body)) || res.PrepareWait < 0 || res.PrepareTime <= 0 {
		t.Fatal("observe changed body or metering")
	}
}

func TestAuxiliaryRequestsSkipHistoryParsing(t *testing.T) {
	body := anthropicBody("synthetic prompt", "fixture-worker", fourLargeBatches())
	parsed, err := parseRequest(body, "anthropic", "/messages", "")
	if err != nil || parsed.Main || len(parsed.Units) != 0 {
		t.Fatal("auxiliary history was decoded")
	}
}
