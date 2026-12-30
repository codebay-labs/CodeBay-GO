package chatbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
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

func assertQuotaSnapshotCall(t *testing.T, call recordedIPCCall, wantHost string, wantForce, wantCachedOnly bool) {
	t.Helper()
	if call.Method != protocol.MethodQuotaSnapshot {
		t.Fatalf("method = %q, want %q", call.Method, protocol.MethodQuotaSnapshot)
	}
	keys := paramKeys(call)
	wantKeys := []string{"host", "force", "cached_only", "use_stored_custom"}
	if len(keys) != len(wantKeys) {
		t.Fatalf("%s params = %#v, want keys %v", call.Method, call.Params, wantKeys)
	}
	for _, k := range wantKeys {
		if !keys[k] {
			t.Fatalf("%s missing param %q: %#v", call.Method, k, call.Params)
		}
	}
	var host string
	var force, cachedOnly, useStoredCustom bool
	decodeParam(t, call, "host", &host)
	decodeParam(t, call, "force", &force)
	decodeParam(t, call, "cached_only", &cachedOnly)
	decodeParam(t, call, "use_stored_custom", &useStoredCustom)
	if host != wantHost || force != wantForce || cachedOnly != wantCachedOnly || !useStoredCustom {
		t.Fatalf("%s params host=%q force=%v cached_only=%v use_stored_custom=%v, want host=%q force=%v cached_only=%v use_stored_custom=true",
			call.Method, host, force, cachedOnly, useStoredCustom, wantHost, wantForce, wantCachedOnly)
	}
}

func TestQuotaEndpointSingleRPCProxy(t *testing.T) {
	now := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
	fake := newFakeIPC(t, func(method string, raw json.RawMessage) (any, error) {
		if method != protocol.MethodQuotaSnapshot {
			return nil, errors.New("unexpected rpc: " + method)
		}
		var p struct {
			Host string `json:"host"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Host == "dev-server" {
			return map[string]any{
				"host":             "dev-server",
				"hosts":            []string{"", "dev-server"},
				"updated_at":       now.Add(5 * time.Second).Unix(),
				"providers":        []quota.ProviderSnapshot{},
				"sources":          []quotaSourceView{},
				"peak_percent":     55.5,
				"peak_known":       true,
				"cached":           false,
				"fresh":            false,
				"cooldown_seconds": 0,
				"fetch_error":      "",
			}, nil
		}
		return map[string]any{
			"host":       p.Host,
			"hosts":      []string{"", "build-box", "dev-server"},
			"updated_at": now.Unix(),
			"providers": []quota.ProviderSnapshot{
				{
					ID:     quota.KindClaude,
					Kind:   quota.KindClaude,
					Name:   "Claude Code",
					Status: quota.StatusOK,
					Windows: []quota.QuotaWindow{
						{Label: "5h", UsedPercent: 42.5, ResetAt: now.Add(2 * time.Hour).Unix()},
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
			"sources": []quotaSourceView{
				{
					ID:         "src-1",
					Name:       "Team Relay",
					Protocol:   quota.KindNewAPI,
					BaseURL:    "https://api.example.com",
					Currency:   "$",
					RemoteHost: "dev-server",
					HasSecret:  true,
				},
			},
			"peak_percent":     42.5,
			"peak_known":       true,
			"cached":           true,
			"fresh":            true,
			"cooldown_seconds": 4,
			"fetch_error":      "stale snapshot",
		}, nil
	})
	backend := NewIPCBackend(fake.socket, time.Second)
	srv := newQuotaTestServer(t, backend)

	rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("quota request made %d RPC calls, want 1: %+v", len(calls), calls)
	}
	assertQuotaSnapshotCall(t, calls[0], "", false, false)
	var res quotaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if res.Host != "" || len(res.Hosts) != 3 || res.Hosts[0] != "" || res.Hosts[1] != "build-box" || res.Hosts[2] != "dev-server" {
		t.Fatalf("unexpected hosts: %+v", res)
	}
	if res.UpdatedAt != now.Unix() || len(res.Providers) != 2 || len(res.Sources) != 1 {
		t.Fatalf("unexpected snapshot payload: %+v", res)
	}
	if res.Sources[0].ID != "src-1" || res.Sources[0].RemoteHost != "dev-server" || !res.Sources[0].HasSecret {
		t.Fatalf("unexpected sources: %+v", res.Sources)
	}
	if res.PeakPercent != 42.5 || !res.PeakKnown || !res.Cached || !res.Fresh || res.CooldownSeconds != 4 || res.FetchError != "stale snapshot" {
		t.Fatalf("unexpected daemon metadata: %+v", res)
	}

	// The bridge forwards host/force/cached_only verbatim (host is trimmed) and
	// passes the daemon response through without local cache/aggregation.
	rec = doQuotaRequest(srv, http.MethodGet, "/v1/quota?host=%20dev-server%20&force=1&cached_only=true", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("force status=%d body=%s", rec.Code, rec.Body.String())
	}
	calls = fake.Calls()
	if len(calls) != 2 {
		t.Fatalf("quota request made %d RPC calls, want 2: %+v", len(calls), calls)
	}
	assertQuotaSnapshotCall(t, calls[1], "dev-server", true, true)
	res = quotaResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode force response: %v", err)
	}
	if res.Host != "dev-server" || len(res.Hosts) != 2 || res.Hosts[1] != "dev-server" ||
		res.PeakPercent != 55.5 || !res.PeakKnown || res.Cached || res.Fresh || res.CooldownSeconds != 0 || res.FetchError != "" {
		t.Fatalf("unexpected force response: %+v", res)
	}
}

func TestQuotaEndpointNormalizesNilSlices(t *testing.T) {
	fake := newFakeIPC(t, func(method string, _ json.RawMessage) (any, error) {
		if method != protocol.MethodQuotaSnapshot {
			return nil, errors.New("unexpected rpc: " + method)
		}
		return map[string]any{"host": ""}, nil
	})
	srv := newQuotaTestServer(t, NewIPCBackend(fake.socket, time.Second))

	rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode raw response: %v", err)
	}
	if got := string(raw["hosts"]); got != `[""]` {
		t.Fatalf("hosts = %s, want [\"\"]", got)
	}
	if got := string(raw["providers"]); got != `[]` {
		t.Fatalf("providers = %s, want []", got)
	}
	if got := string(raw["sources"]); got != `[]` {
		t.Fatalf("sources = %s, want []", got)
	}
	var res quotaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if res.Hosts == nil || len(res.Hosts) != 1 || res.Hosts[0] != "" {
		t.Fatalf("normalized hosts = %#v", res.Hosts)
	}
	if res.Providers == nil || len(res.Providers) != 0 {
		t.Fatalf("normalized providers = %#v", res.Providers)
	}
	if res.Sources == nil || len(res.Sources) != 0 {
		t.Fatalf("normalized sources = %#v", res.Sources)
	}
}

func TestQuotaEndpointErrorPropagation(t *testing.T) {
	cases := []struct {
		name       string
		rpcErr     error
		wantStatus int
		wantBody   string
	}{
		{
			name:       "forbidden scope",
			rpcErr:     protocol.Errorf(protocol.CodeForbiddenScope, "missing quota:read scope"),
			wantStatus: http.StatusForbidden,
			wantBody:   "forbidden_scope",
		},
		{
			name:       "unauthorized",
			rpcErr:     protocol.Errorf(protocol.CodeUnauthorized, "revoked device"),
			wantStatus: http.StatusUnauthorized,
			wantBody:   "unauthorized",
		},
		{
			name:       "local only",
			rpcErr:     protocol.Errorf(protocol.CodeLocalOnly, "local only"),
			wantStatus: http.StatusForbidden,
			wantBody:   "local_only",
		},
		{
			name:       "upstream failure",
			rpcErr:     errors.New("boom"),
			wantStatus: http.StatusBadGateway,
			wantBody:   "upstream error",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeIPC(t, func(method string, _ json.RawMessage) (any, error) {
				if method != protocol.MethodQuotaSnapshot {
					return nil, errors.New("unexpected rpc: " + method)
				}
				return nil, tc.rpcErr
			})
			srv := newQuotaTestServer(t, NewIPCBackend(fake.socket, time.Second))
			rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota?force=1", "")
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("body=%s, want %q", rec.Body.String(), tc.wantBody)
			}
			calls := fake.Calls()
			if len(calls) != 1 || calls[0].Method != protocol.MethodQuotaSnapshot {
				t.Fatalf("calls=%+v, want single %s call", calls, protocol.MethodQuotaSnapshot)
			}
		})
	}
}

func TestQuotaInProcessForbiddenScope(t *testing.T) {
	var methods []string
	backend := NewInProcessBackend(func(_ context.Context, raw []byte) ([]byte, error) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		methods = append(methods, req.Method)
		return json.Marshal(protocol.Response{
			ID:    req.ID,
			Error: protocol.Errorf(protocol.CodeForbiddenScope, "missing quota:read scope"),
		})
	}, time.Second)
	srv := newQuotaTestServer(t, backend)

	rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota?cached_only=1", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "forbidden_scope") {
		t.Fatalf("status=%d body=%s, want 403 forbidden_scope", rec.Code, rec.Body.String())
	}
	// In-process dispatch must go straight to quota.snapshot; the daemon
	// AuthMiddleware owns the scope check, so no daemon.describe precheck runs.
	if len(methods) != 1 || methods[0] != protocol.MethodQuotaSnapshot {
		t.Fatalf("dispatched methods = %v, want [%s]", methods, protocol.MethodQuotaSnapshot)
	}
}

func TestQuotaSourceThinProxies(t *testing.T) {
	const secretVal = "sk-do-not-echo-999"
	fake := newFakeIPC(t, func(method string, _ json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodQuotaSourcesSave:
			return map[string]any{
				"source": quotaSourceView{
					ID:         "src-2",
					Name:       "Saved Relay",
					Protocol:   quota.KindAPIKey,
					BaseURL:    "https://relay.example.com",
					UserID:     "user-1",
					Currency:   "¥",
					RemoteHost: "dev-server",
					HasSecret:  true,
				},
			}, nil
		case protocol.MethodQuotaSourcesDelete:
			return map[string]any{"ok": true}, nil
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
	srv := newQuotaTestServer(t, NewIPCBackend(fake.socket, time.Second))

	// Save forwards normalized source fields and the secret without local cache
	// mutation, and the HTTP response never echoes the secret.
	rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/save",
		`{"name":"  Saved Relay  ","protocol":"api_key","base_url":"https://relay.example.com/","user_id":" user-1 ","quota_per_unit":2.5,"currency":"¥","remote_host":" dev-server ","secret":"`+secretVal+`","replace_secret":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("save response leaked secret: %s", rec.Body.String())
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("save made %d RPC calls, want 1: %+v", len(calls), calls)
	}
	saveCall := calls[0]
	if saveCall.Method != protocol.MethodQuotaSourcesSave {
		t.Fatalf("save method = %q", saveCall.Method)
	}
	if keys := paramKeys(saveCall); len(keys) != 3 || !keys["source"] || !keys["secret"] || !keys["replace_secret"] {
		t.Fatalf("save params = %#v", saveCall.Params)
	}
	var savedSrc quota.CustomSource
	decodeParam(t, saveCall, "source", &savedSrc)
	var savedSecret string
	var replaceSecret bool
	decodeParam(t, saveCall, "secret", &savedSecret)
	decodeParam(t, saveCall, "replace_secret", &replaceSecret)
	if savedSrc.ID != "" || savedSrc.Name != "Saved Relay" || savedSrc.Protocol != quota.KindAPIKey ||
		savedSrc.BaseURL != "https://relay.example.com" || savedSrc.UserID != "user-1" ||
		savedSrc.QuotaPerUnit != 2.5 || savedSrc.Currency != "¥" || savedSrc.RemoteHost != "dev-server" {
		t.Fatalf("forwarded source = %+v", savedSrc)
	}
	if savedSecret != secretVal || !replaceSecret {
		t.Fatalf("forwarded secret=%q replace_secret=%v", savedSecret, replaceSecret)
	}
	var saveRes struct {
		Source quotaSourceView `json:"source"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saveRes); err != nil {
		t.Fatalf("decode save response: %v", err)
	}
	if saveRes.Source.ID != "src-2" || saveRes.Source.Name != "Saved Relay" || !saveRes.Source.HasSecret {
		t.Fatalf("save response source = %+v", saveRes.Source)
	}

	// Delete is a single RPC proxy with no bridge-side cache cleanup.
	rec = doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/delete", `{"id":"  src-1  "}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	calls = fake.Calls()
	if len(calls) != 2 {
		t.Fatalf("delete made %d total RPC calls, want 2: %+v", len(calls), calls)
	}
	deleteCall := calls[1]
	if deleteCall.Method != protocol.MethodQuotaSourcesDelete {
		t.Fatalf("delete method = %q", deleteCall.Method)
	}
	if keys := paramKeys(deleteCall); len(keys) != 1 || !keys["id"] {
		t.Fatalf("delete params = %#v", deleteCall.Params)
	}
	var deletedID string
	decodeParam(t, deleteCall, "id", &deletedID)
	if deletedID != "src-1" {
		t.Fatalf("delete id = %q, want src-1", deletedID)
	}

	// Test forwards the source and use_stored_secret and decodes the snapshot.
	rec = doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/test",
		`{"id":"src-1","name":"Team Relay","protocol":"newapi_user","base_url":"https://api.example.com/","user_id":"user-1","quota_per_unit":2.5,"currency":"$","remote_host":"dev-server","use_stored_secret":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("test status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("test response leaked secret: %s", rec.Body.String())
	}
	calls = fake.Calls()
	if len(calls) != 3 {
		t.Fatalf("test made %d total RPC calls, want 3: %+v", len(calls), calls)
	}
	testCall := calls[2]
	if testCall.Method != protocol.MethodQuotaTest {
		t.Fatalf("test method = %q", testCall.Method)
	}
	if keys := paramKeys(testCall); len(keys) != 2 || !keys["source"] || !keys["use_stored_secret"] {
		t.Fatalf("test params = %#v", testCall.Params)
	}
	var testSrc quota.CustomSource
	decodeParam(t, testCall, "source", &testSrc)
	var useStoredSecret bool
	decodeParam(t, testCall, "use_stored_secret", &useStoredSecret)
	if testSrc.ID != "src-1" || testSrc.Name != "Team Relay" || testSrc.Protocol != quota.KindNewAPI ||
		testSrc.BaseURL != "https://api.example.com" || testSrc.UserID != "user-1" ||
		testSrc.QuotaPerUnit != 2.5 || testSrc.Currency != "$" || testSrc.RemoteHost != "dev-server" ||
		testSrc.Secret != "" {
		t.Fatalf("forwarded test source = %+v", testSrc)
	}
	if !useStoredSecret {
		t.Fatal("use_stored_secret = false, want true")
	}
	var testSnap quota.ProviderSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &testSnap); err != nil {
		t.Fatalf("decode test response: %v", err)
	}
	if testSnap.ID != "src-1" || testSnap.Status != quota.StatusOK || testSnap.Balance == nil || testSnap.Balance.Remaining != 10 {
		t.Fatalf("test response snapshot = %+v", testSnap)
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
	if rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota?cached_only=maybe", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad cached_only, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota?unknown=1", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown query, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/save", `{"name":"x","protocol":"newapi_user","base_url":"ftp://example.com","secret":"s"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on ftp url, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/save", `{"name":"x","protocol":"newapi_user","base_url":"https://api.example.com"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing secret, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/test", `{"name":"x","protocol":"newapi_user","base_url":"https://api.example.com"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing secret, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/delete", `{"id":"   "}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty id, got %d", rec.Code)
	}
	if rec := doQuotaRequest(srv, http.MethodGet, "/v1/quota/sources/save", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET save, got %d", rec.Code)
	}
	// Oversized request rejected.
	big := `{"name":"` + strings.Repeat("a", 70*1024) + `","protocol":"newapi_user","base_url":"https://api.example.com","secret":"s"}`
	if rec := doQuotaRequest(srv, http.MethodPost, "/v1/quota/sources/save", big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized body, got %d", rec.Code)
	}
}
