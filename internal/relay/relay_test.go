package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewTunnelValidatesBaseURL(t *testing.T) {
	handler := http.NotFoundHandler()
	valid := []string{
		"https://relay.example.com",
		"https://relay.example.com/",
		"https://relay.example.com:8443",
		"http://127.0.0.1:18787",
		"http://localhost:18787/",
	}
	for _, raw := range valid {
		if _, err := NewTunnel(TunnelConfig{
			URL: raw, Key: "shared-key", Target: "desktop-1234", Handler: handler,
		}); err != nil {
			t.Fatalf("NewTunnel(%q): %v", raw, err)
		}
	}
	invalid := []string{
		"relay.example.com",
		"ftp://relay.example.com",
		"http://relay.example.com",
		"https://user@relay.example.com",
		"https://relay.example.com?x=1",
		"https://relay.example.com#frag",
		"https://relay.example.com/prefix",
		"https:///missing-host",
	}
	for _, raw := range invalid {
		if _, err := NewTunnel(TunnelConfig{
			URL: raw, Key: "shared-key", Target: "desktop-1234", Handler: handler,
		}); err == nil {
			t.Fatalf("NewTunnel(%q) succeeded, want error", raw)
		}
	}
	normalized, err := NormalizeBaseURL(" HTTPS://Relay.Example.com:8443/ ")
	if err != nil || normalized != "https://Relay.Example.com:8443" {
		t.Fatalf("NormalizeBaseURL = %q, %v", normalized, err)
	}
}

func TestTunnelForwardsRequestsThroughRelay(t *testing.T) {
	relayServer := NewServer("shared-key")
	ts := httptest.NewServer(relayServer)
	defer ts.Close()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.IsAbs() || r.URL.Scheme != "" || r.URL.Host != "" {
			http.Error(w, "absolute request URI", http.StatusBadRequest)
			return
		}
		peer, _ := TrustedPeer(r.Context())
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, r.Method+" "+r.URL.RequestURI()+" auth="+r.Header.Get("Authorization")+" peer="+peer)
	})
	tunnel, err := NewTunnel(TunnelConfig{
		URL: ts.URL, Key: "shared-key", Target: "desktop-1234", Handler: handler,
	})
	if err != nil {
		t.Fatalf("NewTunnel: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tunnel.Run(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for !tunnel.Connected() {
		if time.Now().After(deadline) {
			t.Fatal("tunnel did not connect")
		}
		time.Sleep(10 * time.Millisecond)
	}
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/r/desktop-1234/v1/messages?x=1", strings.NewReader(`{"text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer token123")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("relayed request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", resp.Header.Get("Cache-Control"))
	}
	text := string(body)
	if !strings.Contains(text, "POST /v1/messages?x=1") ||
		!strings.Contains(text, "auth=Bearer token123") ||
		!strings.Contains(text, "peer=127.0.0.1") {
		t.Fatalf("unexpected relayed response: %q", text)
	}
	health, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	health.Body.Close()
	if health.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", health.StatusCode)
	}
	offline, err := http.Get(ts.URL + "/r/missing-1234/v1/groups")
	if err != nil {
		t.Fatal(err)
	}
	offline.Body.Close()
	if offline.StatusCode != http.StatusBadGateway {
		t.Fatalf("offline status = %d", offline.StatusCode)
	}
}
