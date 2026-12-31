package contextengine

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMainMeterWaitsForFinalSampleAndDoesNotReuseEarlierRequest(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt, err := e.OpenRoute(context.Background(), RouteOptions{SessionID: "meter", ProviderID: "p", Agent: "codex", Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	first := rt.beginMainMeter(&prepareResult{Main: true, At: at})
	rt.finishMainMeter(first, usageSample{found: true, input: 123, output: 45})
	next := rt.beginMainMeter(&prepareResult{Main: true, At: at.Add(time.Millisecond)})
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(10 * time.Millisecond)
		rt.finishMainMeter(next, usageSample{found: true, input: 321, output: 54})
	}()
	q := usageQueryFor("meter", "p", at.Add(-time.Second), at.Add(time.Second))
	got := e.Usage(context.Background(), q)
	<-done
	if got.ProxyUsage != "measured" || got.Input != 321 || got.Output != 54 {
		t.Fatalf("wrong last sample: %+v", got)
	}
	missing := rt.beginMainMeter(&prepareResult{Main: true, At: at.Add(2 * time.Millisecond)})
	rt.finishMainMeter(missing, usageSample{})
	got = e.Usage(context.Background(), q)
	if got.ProxyUsage != "missing_sample" || got.Input != 0 || got.Output != 0 {
		t.Fatalf("stale use: %+v", got)
	}
	if got := e.Usage(context.Background(), usageQueryFor("meter", "p", at.Add(time.Second), at.Add(2*time.Second))); got.ProxyUsage != "no_main_request" || got.Reason != "no_main_request" {
		t.Fatalf("stale state: %+v", got)
	}
}

func TestCodexResponsesMeteringNegotiatesReadableSSE(t *testing.T) {
	e := newTestEngine(t, "", 0)
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "text/event-stream")
		const response = "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-fixture\",\"usage\":{\"input_tokens\":300,\"output_tokens\":25,\"input_tokens_details\":{\"cached_tokens\":100}}}}\n\n"
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			_, _ = io.WriteString(zw, response)
			_ = zw.Close()
			return
		}
		_, _ = io.WriteString(w, response)
	})
	rt, err := e.OpenRoute(context.Background(), RouteOptions{SessionID: "responses-meter", ProviderID: "p", Agent: "codex", Protocol: "openai", Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	base, err := rt.BindURL(up.srv.URL, "openai")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Second)
	body := []byte(`{"model":"test-model","previous_response_id":"resp-prev","input":"hello","stream":true}`)
	req, err := http.NewRequest(http.MethodPost, base+"/v1/responses", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || !bytes.Contains(data, []byte("response.completed")) {
		t.Fatalf("wrong response: %v", err)
	}
	got := e.Usage(context.Background(), usageQueryFor("responses-meter", "p", start, time.Now().Add(time.Second)))
	if got.ProxyUsage != "measured" || got.Input != 300 || got.Output != 25 || got.Health != "observe" || got.Reason != "unsupported_request" {
		t.Fatalf("wrong metering: %+v", got)
	}
}

func TestAcceptsIdentityRespectsExplicitExclusion(t *testing.T) {
	for _, tt := range []struct {
		header string
		want   bool
	}{
		{"gzip, br", true}, {"gzip, identity;q=0", false}, {"*;q=0", false},
		{"*;q=0, identity;q=1", true}, {"identity;q=1,identity;q=0", false},
		{"identity;q=invalid", false},
	} {
		if got := acceptsIdentity(tt.header); got != tt.want {
			t.Fatalf("acceptsIdentity(%q) = %v, want %v", tt.header, got, tt.want)
		}
	}
}
