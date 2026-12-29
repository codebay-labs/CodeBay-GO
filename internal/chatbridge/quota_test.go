package chatbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
)

func newQuotaTestServer(t *testing.T, b Backend) *Server {
	t.Helper()
	ts := &fakeTailscale{
		status: TailscaleStatus{
			Running: true,
			SelfIPs: []netip.Addr{netip.MustParseAddr("100.64.0.1")},
			Peers: []TailscalePeer{
				{IPs: []netip.Addr{netip.MustParseAddr("100.64.0.2")}, Online: true},
			},
		},
	}
	srv, err := NewServer(Config{
		Backend:   b,
		Tailscale: ts,
		Token:     testToken,
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	return srv
}

func doQuotaRequest(srv http.Handler, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	req.RemoteAddr = "100.64.0.2:41234"
	req.Header.Set("Authorization", "Bearer "+testToken)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestQuotaEndpointCachingCooldownAndFallback(t *testing.T) {
	now := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	snapCalls := 0
	var snapErr error
	sources := []quotaSourceView{
		{
			ID:         "src-1",
			Name:       "Team Relay",
			Protocol:   quota.KindNewAPI,
			BaseURL:    "https://api.example.com",
			Currency:   "$",
			RemoteHost: "dev-server",
			HasSecret:  true,
		},
	}
	fake := newFakeIPC(t, func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodProjectsList:
			return map[string]any{"projects": []map[string]any{{"remote": "build-box"}}}, nil
		case protocol.MethodChannelsRemoteStatus:
			return map[string]any{"dev-server": map[string]any{"host": "dev-server", "connected": true}}, nil
		case protocol.MethodQuotaSourcesList:
			mu.Lock()
			defer mu.Unlock()
			return map[string]any{"sources": sources}, nil
		case protocol.MethodQuotaSnapshot:
			mu.Lock()
			snapCalls++
			err := snapErr
			mu.Unlock()
			if err != nil {
				return nil, err
			}
			var p struct {
				Host string `json:"host"`
			}
			_ = json.Unmarshal(raw, &p)
			return quota.SnapshotResult{
				Host:      p.Host,
				UpdatedAt: now.Unix(),
				Providers: []quota.ProviderSnapshot{
					{
						ID:     quota.KindClaude,
						Kind:   quota.KindClaude,
						Name:   "Claude Code",
						Status: quota.StatusOK,
						Windows: []quota.QuotaWindow{
							{Label: "5h", UsedPercent: 42, ResetAt: now.Add(2 * time.Hour).Unix()},
						},
					},
					{
						ID:       "src-1",
						CustomID: "src-1",
						Kind:     quota.KindNewAPI,
						Name:     "Team Relay",
						Status:   quota.StatusOK,
						Balance:  &quota.BalanceInfo{Remaining: 8, Used: 2, Total: 10, Currency: "$"},
					},
				},
			}, nil
		case protocol.MethodQuotaSourcesSave:
			return map[string]any{
				"source": quotaSourceView{
					ID:        "src-2",
					Name:      "Saved Relay",
					Protocol:  quota.KindAPIKey,
					BaseURL:   "https://relay.example.com",
					Currency:  "$",
					HasSecret: true,
				},
			}, nil
		case protocol.MethodQuotaSourcesDelete:
			mu.Lock()
			sources = nil
			mu.Unlock()
			return map[string]bool{"ok": true}, nil
		case protocol.MethodQuotaTest:
			return quota.ProviderSnapshot{
				ID:      "src-1",
				Kind:    quota.KindNewAPI,
				Name:    "Team Relay",
				Status:  quota.StatusOK,
				Balance: &quota.BalanceInfo{Remaining: 10, Used: 0, Total: 10, Currency: "$"},
			}, nil
		default:
			return nil, errors.New("unexpected rpc: " + method)
		}
	})

	cachePath := filepath.Join(t.TempDir(), "remote-cache.sqlite")
	backend := NewIPCBackend(fake.socket, time.Second)
	backend.CachePath = cachePath
	backend.quotaNow = func() time.Time { return now }
	srv := newQuotaTestServer(t, backend)

	// cached_only on empty cache returns immediately without hitting quota.snapshot.
	rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota?cached_only=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("cached_only status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res quotaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode cached_only: %v", err)
	}
	if snapCalls != 0 || res.Cached || len(res.Hosts) != 3 || res.Hosts[0] != "" || res.Hosts[1] != "build-box" || res.Hosts[2] != "dev-server" {
		t.Fatalf("unexpected cached_only response: calls=%d res=%+v", snapCalls, res)
	}

	// First normal fetch populates cache.
	rec = doQuotaRequest(srv, http.MethodGet, "/v1/quota", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("first fetch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode first: %v", err)
	}
	if snapCalls != 1 || !res.PeakKnown || res.PeakPercent != 42 || res.Cached {
		t.Fatalf("unexpected first fetch: calls=%d res=%+v", snapCalls, res)
	}

	// Second normal fetch hits fresh cache without upstream call.
	rec = doQuotaRequest(srv, http.MethodGet, "/v1/quota", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("second fetch status=%d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode second: %v", err)
	}
	if snapCalls != 1 || !res.Cached || !res.Fresh {
		t.Fatalf("expected cache hit: calls=%d res=%+v", snapCalls, res)
	}

	// Force refresh calls upstream once, immediate second force hits 5s cooldown.
	rec = doQuotaRequest(srv, http.MethodGet, "/v1/quota?force=1", "")
	if rec.Code != http.StatusOK || snapCalls != 2 {
		t.Fatalf("force 1 failed: code=%d calls=%d body=%s", rec.Code, snapCalls, rec.Body.String())
	}
	rec = doQuotaRequest(srv, http.MethodGet, "/v1/quota?force=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("force 2 status=%d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode cooldown: %v", err)
	}
	if snapCalls != 2 || res.CooldownSeconds <= 0 {
		t.Fatalf("expected cooldown hit: calls=%d res=%+v", snapCalls, res)
	}

	// After cooldown expires, upstream failure falls back to cache with fetch_error.
	now = now.Add(6 * time.Second)
	mu.Lock()
	snapErr = errors.New("upstream down")
	mu.Unlock()
	rec = doQuotaRequest(srv, http.MethodGet, "/v1/quota?force=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("fallback status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode fallback: %v", err)
	}
	if !res.Cached || !strings.Contains(res.FetchError, "upstream error") || len(res.Providers) != 2 {
		t.Fatalf("unexpected fallback response: %+v", res)
	}

	// Save never echoes secret.
	const secretVal = "sk-do-not-echo-999"
	rec = doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/save", `{"name":"Saved Relay","protocol":"api_key","base_url":"https://relay.example.com","currency":"$","secret":"`+secretVal+`"}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("save failed or leaked secret: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Test using stored secret works without passing secret.
	rec = doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/test", `{"id":"src-1","name":"Team Relay","protocol":"newapi_user","base_url":"https://api.example.com","currency":"$","use_stored_secret":true}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("test failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Delete removes custom source card from cached snapshots.
	rec = doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/delete", `{"id":"src-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doQuotaRequest(srv, http.MethodGet, "/v1/quota?cached_only=1", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode after delete: %v", err)
	}
	for _, p := range res.Providers {
		if p.CustomID == "src-1" {
			t.Fatalf("deleted custom source still in cached snapshot: %+v", res.Providers)
		}
	}
}

func TestQuotaEndpointsValidationAndMethod(t *testing.T) {
	srv := newQuotaTestServer(t, NewIPCBackend("", time.Second))
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota", "{}"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota?force=maybe", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad force, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/save", `{"name":"x","protocol":"newapi_user","base_url":"ftp://example.com","secret":"s"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on ftp url, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/test", `{"name":"x","protocol":"newapi_user","base_url":"https://api.example.com"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing secret, got %d", rec.Code)
	}
	// Oversized request rejected.
	big := `{"name":"` + strings.Repeat("a", 70*1024) + `","protocol":"newapi_user","base_url":"https://api.example.com","secret":"s"}`
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/save", big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized body, got %d", rec.Code)
	}
}
