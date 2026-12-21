package quota

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, body any) *http.Response {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func TestNewServiceUsesSystemProxy(t *testing.T) {
	for name, client := range map[string]*http.Client{
		"default":  NewService().Client,
		"fallback": (&Service{}).httpClient(),
	} {
		tr, ok := client.Transport.(*http.Transport)
		if !ok || tr.Proxy == nil {
			t.Fatalf("%s quota client transport = %#v, want system proxy transport", name, client.Transport)
		}
	}
}

func TestClaudeUsageAndRateLimitFallback(t *testing.T) {
	var hitCount atomic.Int32
	svc := NewService()
	svc.ClaudeEndpoint = "https://claude.test/api/oauth/usage"
	svc.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("anthropic-beta"); got != claudeOAuthBetaHeader {
			t.Errorf("anthropic-beta = %q, want %q", got, claudeOAuthBetaHeader)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok-claude" {
			t.Errorf("Authorization = %q", got)
		}
		if hitCount.Add(1) == 2 {
			return jsonResp(http.StatusTooManyRequests, nil), nil
		}
		return jsonResp(http.StatusOK, map[string]any{
			"five_hour": map[string]any{"utilization": 64.2, "resets_at": "2026-12-12T12:00:00Z"},
			"seven_day": map[string]any{"utilization": 31.0, "resets_at": "2026-12-18T00:00:00Z"},
			"extra_usage": map[string]any{
				"is_enabled":    true,
				"monthly_limit": 5000.0,
				"used_credits":  1250.0,
			},
		}), nil
	})}
	svc.ReadClaudeCreds = func(context.Context) ([]byte, error) {
		return []byte(`{"claudeAiOauth":{"accessToken":"tok-claude","subscriptionType":"max","rateLimitTier":"default_claude_max_5x"}}`), nil
	}
	svc.ReadCodexAuth = func() ([]byte, error) { return nil, os.ErrNotExist }
	svc.RunAgyUsage = func(context.Context) ([]byte, bool, error) { return nil, true, nil }
	svc.OpenCodeDBPath = filepath.Join(t.TempDir(), "missing.db")

	res := svc.Snapshot(context.Background(), nil, true)
	claude := findByID(t, res.Providers, KindClaude)
	if claude.Status != StatusOK || claude.Plan != "Max 5x" {
		t.Fatalf("claude = %+v", claude)
	}
	if len(claude.Windows) != 2 || claude.Windows[0].UsedPercent != 64.2 || claude.Windows[1].UsedPercent != 31.0 {
		t.Fatalf("windows = %+v", claude.Windows)
	}
	if claude.Balance == nil || claude.Balance.Used != 12.5 || claude.Balance.Total != 50.0 {
		t.Fatalf("extra usage = %+v", claude.Balance)
	}

	// Second forced fetch hits 429: service must keep previous windows and mark stale.
	res2 := svc.Snapshot(context.Background(), nil, true)
	claude2 := findByID(t, res2.Providers, KindClaude)
	if !claude2.Stale || claude2.Status != StatusRateLimited || len(claude2.Windows) != 2 {
		t.Fatalf("expected stale cached fallback on 429, got %+v", claude2)
	}
}

func TestClaudeSetupTokenFallsBackToLocalJSONL(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	cfgDir := t.TempDir()
	// Remote headless setup: CLAUDE_CODE_OAUTH_TOKEN in ~/.claude/settings.json.
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"env":{"CLAUDE_CODE_OAUTH_TOKEN":"sk-ant-oat01-demo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(cfgDir, "projects", "-home-demo-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.Local)
	tsToday := now.Add(-1 * time.Hour).UTC().Format(time.RFC3339Nano)
	ts3d := now.AddDate(0, 0, -2).UTC().Format(time.RFC3339Nano)
	jsonl := strings.Join([]string{
		// Streaming duplicate pair for msg_1: only the final higher output_tokens counts.
		`{"timestamp":"` + tsToday + `","requestId":"req_1","message":{"id":"msg_1","role":"assistant","model":"claude-opus-5-5","usage":{"input_tokens":1000,"cache_creation_input_tokens":2000,"cache_read_input_tokens":5000,"output_tokens":50}}}`,
		`{"timestamp":"` + tsToday + `","requestId":"req_1","message":{"id":"msg_1","role":"assistant","model":"claude-opus-5-5","usage":{"input_tokens":1000,"cache_creation_input_tokens":2000,"cache_read_input_tokens":5000,"output_tokens":400}}}`,
		// Synthetic entry must be ignored.
		`{"timestamp":"` + tsToday + `","requestId":"req_syn","message":{"id":"msg_syn","role":"assistant","model":"<synthetic>","usage":{"input_tokens":10,"output_tokens":10}}}`,
		// Older 7d message on Sonnet.
		`{"timestamp":"` + ts3d + `","requestId":"req_2","message":{"id":"msg_2","role":"assistant","model":"claude-sonnet-4-5","usage":{"input_tokens":2000,"cache_creation_input_tokens":0,"cache_read_input_tokens":1000,"output_tokens":500}}}`,
	}, "\n") + "\n"
	logPath := filepath.Join(projDir, "session.jsonl")
	if err := os.WriteFile(logPath, []byte(jsonl), 0o600); err != nil {
		t.Fatal(err)
	}
	// Ensure ModTime matches fake now so the 30d file mtime filter keeps it.
	if err := os.Chtimes(logPath, now, now); err != nil {
		t.Fatal(err)
	}

	svc := NewService()
	svc.Now = func() time.Time { return now }
	svc.ClaudeConfigDir = cfgDir
	svc.ClaudeEndpoint = "https://claude.test/api/oauth/usage"
	svc.ClaudeMessagesEndpoint = "https://claude.test/v1/messages"
	svc.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-ant-oat01-demo" {
			t.Errorf("Authorization = %q", got)
		}
		if r.URL.Path == "/v1/messages" {
			resp := jsonResp(http.StatusOK, map[string]any{"id": "msg_probe"})
			resp.Header.Set("anthropic-ratelimit-unified-5h-utilization", "0.24")
			resp.Header.Set("anthropic-ratelimit-unified-5h-reset", "1797100000")
			resp.Header.Set("anthropic-ratelimit-unified-7d-utilization", "0.95")
			resp.Header.Set("anthropic-ratelimit-unified-7d-reset", "1797210000")
			return resp, nil
		}
		t.Errorf("setup token contacted unsupported endpoint %s", r.URL.Path)
		return jsonResp(http.StatusTooManyRequests, nil), nil
	})}

	snap := svc.fetchClaude(context.Background())
	if snap.Status != StatusOK || snap.Plan != "Setup Token" {
		t.Fatalf("claude setup-token fallback = %+v", snap)
	}
	if len(snap.Windows) != 2 || snap.Windows[0].Label != "5h" || snap.Windows[0].UsedPercent != 24.0 || snap.Windows[1].Label != "7d" || snap.Windows[1].UsedPercent != 95.0 || snap.Windows[1].ResetAt != 1797210000 {
		t.Fatalf("claude unified header windows = %+v", snap.Windows)
	}
	today := snap.Tokens["today"]
	if today.Messages != 1 || today.InputTokens != 3000 || today.OutputTokens != 400 || today.CacheReadTokens != 5000 {
		t.Fatalf("today = %+v", today)
	}
	if today.TotalCostUSD <= 0 {
		t.Fatalf("expected non-zero estimated cost, got %+v", today)
	}
	week := snap.Tokens["7d"]
	if week.Messages != 2 || len(week.TopModels) != 2 {
		t.Fatalf("7d = %+v", week)
	}
	svc.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResp(http.StatusTooManyRequests, nil), nil
	})}
	limited := svc.fetchClaude(context.Background())
	if limited.Status != StatusRateLimited || limited.Tokens["7d"].Messages != 2 {
		t.Fatalf("missing independent logs: %+v", limited)
	}

}

func TestClaudeUnifiedHeaderProbeHandles429(t *testing.T) {
	hdr := http.Header{}
	hdr.Set("anthropic-ratelimit-unified-7d-utilization", "1.0")
	hdr.Set("anthropic-ratelimit-unified-7d-reset", "1797210000")
	windows := parseClaudeUnifiedHeaders(hdr)
	if len(windows) != 1 || windows[0].Label != "7d" || windows[0].UsedPercent != 100.0 || windows[0].ResetAt != 1797210000 {
		t.Fatalf("windows = %+v", windows)
	}
}

func TestMergeStaleFallbackPreservesCachedWindows(t *testing.T) {
	prev := SnapshotResult{
		Providers: []ProviderSnapshot{
			{
				ID: KindClaude, Kind: KindClaude, Name: "Claude", Plan: "Setup Token", Status: StatusOK,
				Windows: []QuotaWindow{{Label: "7d", UsedPercent: 95, ResetAt: 1797210000}},
			},
			{
				ID: KindCodex, Kind: KindCodex, Name: "Codex", Status: StatusOK,
				Windows: []QuotaWindow{{Label: "5h", UsedPercent: 30}},
			},
		},
	}
	next := SnapshotResult{
		Providers: []ProviderSnapshot{
			{ID: KindClaude, Kind: KindClaude, Name: "Claude", Status: StatusRateLimited, Error: "rate limited (429)"},
			{ID: KindCodex, Kind: KindCodex, Name: "Codex", Status: StatusNotConfigured},
		},
	}
	merged := MergeStaleFallback(prev, next)
	claude := findByID(t, merged.Providers, KindClaude)
	if !claude.Stale || claude.Status != StatusRateLimited || len(claude.Windows) != 1 || claude.Windows[0].UsedPercent != 95 {
		t.Fatalf("expected cached claude windows preserved as stale, got %+v", claude)
	}
	codex := findByID(t, merged.Providers, KindCodex)
	if codex.Status != StatusNotConfigured || len(codex.Windows) != 0 {
		t.Fatalf("expected explicit not_configured to clear cache, got %+v", codex)
	}
	if ttl := SnapshotCacheTTL(prev); ttl != claudeHeaderProbeTTL {
		t.Fatalf("SnapshotCacheTTL(setup-token) = %v, want %v", ttl, claudeHeaderProbeTTL)
	}
}

func TestCodexUsageParsing(t *testing.T) {
	svc := NewService()
	svc.CodexEndpoint = "https://codex.test/backend-api/wham/usage"
	svc.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("ChatGPT-Account-Id"); got != "acc-99" {
			t.Errorf("ChatGPT-Account-Id = %q", got)
		}
		return jsonResp(http.StatusOK, map[string]any{
			"plan_type": "pro",
			"rate_limit": map[string]any{
				"allowed": true,
				"primary_window": map[string]any{
					"used_percent":         48,
					"limit_window_seconds": 18000,
					"reset_at":             1797100000,
				},
				"secondary_window": map[string]any{
					"used_percent":         19,
					"limit_window_seconds": 604800,
					"reset_at":             1797600000,
				},
			},
			"credits": map[string]any{
				"has_credits": true,
				"unlimited":   false,
				"balance":     "14.50",
			},
		}), nil
	})}
	svc.ReadCodexAuth = func() ([]byte, error) {
		return []byte(`{"tokens":{"access_token":"tok-codex","account_id":"acc-99"}}`), nil
	}
	snap := svc.fetchCodex(context.Background())
	if snap.Status != StatusOK || snap.Plan != "Pro" || len(snap.Windows) != 2 {
		t.Fatalf("codex = %+v", snap)
	}
	if snap.Windows[0].Label != "5h" || snap.Windows[0].UsedPercent != 48 || snap.Windows[1].Label != "7d" {
		t.Fatalf("codex windows = %+v", snap.Windows)
	}
	if snap.Balance == nil || snap.Balance.Remaining != 14.5 {
		t.Fatalf("codex credits = %+v", snap.Balance)
	}
}

func TestAgyUsageJSONParsing(t *testing.T) {
	raw := []byte(`I1212 17:08:51 server.go:10] booting
{
  "plan": "Google AI Ultra",
  "models": [
    {"displayName": "Gemini 3 Pro", "quotaInfo": {"remainingFraction": 0.25, "resetTime": "2026-12-12T15:00:00Z"}},
    {"displayName": "Claude Sonnet", "usedPercent": 88.5, "resetAt": "2026-12-12T14:00:00Z"}
  ]
}`)
	svc := NewService()
	svc.RunAgyUsage = func(context.Context) ([]byte, bool, error) {
		return raw, false, nil
	}
	snap := svc.fetchAgy(context.Background())
	if snap.Status != StatusOK || snap.Plan != "Google AI Ultra" {
		t.Fatalf("agy = %+v", snap)
	}
	if len(snap.Windows) != 2 {
		t.Fatalf("agy windows = %+v", snap.Windows)
	}
	// Sorted by highest utilization first.
	if snap.Windows[0].Label != "Claude Sonnet" || snap.Windows[0].UsedPercent != 88.5 {
		t.Fatalf("first agy window = %+v", snap.Windows[0])
	}
	if snap.Windows[1].Label != "Gemini 3 Pro" || snap.Windows[1].UsedPercent != 75.0 {
		t.Fatalf("second agy window = %+v", snap.Windows[1])
	}
}

func TestAgyUsageRealCommandGroupsSchema(t *testing.T) {
	raw := []byte(`{
  "conversation_id": "",
  "status": "SUCCESS",
  "response": "Gemini Models\tWeekly Limit Remaining\t32%\t2026-12-18T14:07:34Z\n",
  "usage": {"input_tokens":0,"output_tokens":0,"total_tokens":0},
  "command": {
    "name": "usage",
    "data": {
      "description": "Quota limits",
      "groups": [
        {
          "name": "Gemini Models",
          "description": "Models within this group: Gemini 4 Neon, Gemini 4 Carbon",
          "buckets": [
            {
              "id": "gemini-weekly",
              "name": "Weekly Limit Remaining",
              "description": "Weekly refresh in 6 days, 4 hours.",
              "window": "weekly",
              "remaining_fraction": 0.31855854392051697,
              "reset_time": "2026-12-18T14:07:34Z"
            },
            {
              "id": "gemini-5h",
              "name": "Five Hour Limit Remaining",
              "description": "5-hour refresh in 3 hours, 22 minutes.",
              "window": "5h",
              "remaining_fraction": 0.2875412106513977,
              "reset_time": "2026-12-12T12:50:44Z"
            }
          ]
        },
        {
          "name": "Claude and GPT models",
          "description": "Models within this group: Claude Opus 5.5, Claude Sonnet 5.5",
          "buckets": [
            {
              "id": "3p-weekly",
              "name": "Weekly Limit Remaining",
              "description": "Weekly refresh in 6 days, 15 hours.",
              "window": "weekly",
              "remaining_fraction": 0.9680073261260986,
              "reset_time": "2026-12-19T01:07:57Z"
            },
            {
              "id": "3p-5h",
              "name": "Five Hour Limit Remaining",
              "window": "5h",
              "remaining_fraction": 1
            }
          ]
        }
      ]
    }
  }
}`)
	svc := NewService()
	svc.RunAgyUsage = func(context.Context) ([]byte, bool, error) {
		return raw, false, nil
	}
	snap := svc.fetchAgy(context.Background())
	if snap.Status != StatusOK {
		t.Fatalf("agy status = %q (err=%q), want ok", snap.Status, snap.Error)
	}
	if len(snap.Windows) != 4 {
		t.Fatalf("expected 4 grouped windows, got %+v", snap.Windows)
	}
	want := []struct {
		label string
		pct   float64
		reset bool
	}{
		{"Gemini Models · 5h", 71.2, true},
		{"Gemini Models · 7d", 68.1, true},
		{"Claude and GPT models · 5h", 0.0, false},
		{"Claude and GPT models · 7d", 3.2, true},
	}
	for i, w := range want {
		got := snap.Windows[i]
		if got.Label != w.label || got.UsedPercent != w.pct {
			t.Errorf("window[%d] = %+v, want label=%q pct=%.1f", i, got, w.label, w.pct)
		}
		if w.reset && got.ResetAt == 0 {
			t.Errorf("window[%d] expected non-zero ResetAt", i)
		}
		if !w.reset && got.ResetAt != 0 {
			t.Errorf("window[%d] expected zero ResetAt, got %d", i, got.ResetAt)
		}
	}
	if !strings.Contains(snap.Windows[0].Detail, "Gemini 4 Neon") {
		t.Errorf("expected group model list in Detail tooltip, got %q", snap.Windows[0].Detail)
	}
}

func TestOpenCodeSQLiteAggregation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE message (id TEXT, time_created INTEGER, data TEXT)`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.Local)
	rows := []struct {
		id string
		ts int64
		js string
	}{
		{"m1", now.Add(-1 * time.Hour).UnixMilli(), `{"role":"assistant","modelID":"claude-sonnet-4","cost":1.25,"tokens":{"input":10000,"output":2000,"cache":{"read":5000}}}`},
		{"m2", now.AddDate(0, 0, -3).UnixMilli(), `{"role":"assistant","modelID":"gpt-5","cost":2.50,"tokens":{"input":20000,"output":4000,"cache":{"read":1000}}}`},
		{"m3", now.AddDate(0, 0, -20).UnixMilli(), `{"role":"assistant","modelID":"gpt-5","cost":0.75,"tokens":{"input":5000,"output":1000,"cache":{"read":0}}}`},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO message VALUES (?, ?, ?)`, r.id, r.ts, r.js); err != nil {
			t.Fatal(err)
		}
	}

	svc := NewService()
	svc.Now = func() time.Time { return now }
	svc.OpenCodeDBPath = dbPath

	snap := svc.fetchOpenCode(context.Background())
	if snap.Status != StatusOK {
		t.Fatalf("opencode = %+v", snap)
	}
	if got := snap.Tokens["today"]; got.TotalCostUSD != 1.25 || got.InputTokens != 10000 || got.Messages != 1 {
		t.Fatalf("today = %+v", got)
	}
	if got := snap.Tokens["7d"]; got.TotalCostUSD != 3.75 || got.Messages != 2 {
		t.Fatalf("7d = %+v", got)
	}
	if got := snap.Tokens["30d"]; got.TotalCostUSD != 4.50 || got.Messages != 3 || len(got.TopModels) != 2 || got.TopModels[0].Model != "gpt-5" {
		t.Fatalf("30d = %+v", got)
	}
}

func TestNewAPIUserAndAPIKeyFallback(t *testing.T) {
	svc := NewService()
	svc.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host + r.URL.Path {
		case "newapi.test/api/user/self":
			if r.Header.Get("New-Api-User") != "42" || r.Header.Get("Authorization") != "Bearer sys-tok" {
				return jsonResp(http.StatusUnauthorized, nil), nil
			}
			return jsonResp(http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"group":         "vip",
					"quota":         9000000.0,
					"used_quota":    1000000.0,
					"request_count": 321,
				},
			}), nil
		case "billing.test/api/usage/token":
			return jsonResp(http.StatusNotFound, nil), nil
		case "billing.test/v1/dashboard/billing/subscription":
			return jsonResp(http.StatusOK, map[string]any{"hard_limit_usd": 25.0}), nil
		case "billing.test/v1/dashboard/billing/usage":
			return jsonResp(http.StatusOK, map[string]any{"total_usage": 625.0}), nil
		default:
			return jsonResp(http.StatusNotFound, nil), nil
		}
	})}

	// 1) New-API /api/user/self
	snap := svc.TestCustom(context.Background(), CustomSource{
		ID: "c1", Name: "Company Relay", Protocol: KindNewAPI,
		BaseURL: "https://newapi.test", UserID: "42", Secret: "sys-tok", Currency: "¥",
	})
	if snap.Status != StatusOK || snap.Balance == nil {
		t.Fatalf("newapi snap = %+v", snap)
	}
	if snap.Balance.Remaining != 18.0 || snap.Balance.Used != 2.0 || snap.Balance.Total != 20.0 || snap.Balance.Currency != "¥" || snap.Balance.RequestCount != 321 {
		t.Fatalf("newapi balance = %+v", snap.Balance)
	}

	// 2) API Key mode falling back from 404 /api/usage/token to /v1/dashboard/billing/*
	snap2 := svc.TestCustom(context.Background(), CustomSource{
		ID: "c2", Name: "OpenAI Relay", Protocol: KindAPIKey,
		BaseURL: "https://billing.test", Secret: "sk-demo",
	})
	if snap2.Status != StatusOK || snap2.Balance == nil {
		t.Fatalf("billing fallback snap = %+v", snap2)
	}
	if snap2.Balance.Remaining != 18.75 || snap2.Balance.Used != 6.25 || snap2.Balance.Total != 25.0 {
		t.Fatalf("billing balance = %+v", snap2.Balance)
	}
}

func TestStoreSeparatesSecretsWith0600(t *testing.T) {
	dir := t.TempDir()
	store := StoreIn(dir)
	saved, err := store.Save(CustomSource{
		Name: "My Relay", Protocol: KindNewAPI, BaseURL: "https://relay.example.com/", UserID: "7",
	}, "super-secret-token", true)
	if err != nil {
		t.Fatal(err)
	}
	rawSources, err := os.ReadFile(filepath.Join(dir, sourcesFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSources), "super-secret-token") {
		t.Fatal("secret leaked into quota-sources.json")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, secretsFileName))
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("secrets file mode = %o, want 0600", mode)
		}
	}
	withSecrets, err := store.ListWithSecrets()
	if err != nil || len(withSecrets) != 1 || withSecrets[0].Secret != "super-secret-token" {
		t.Fatalf("ListWithSecrets = %+v, %v", withSecrets, err)
	}
	if err := store.Delete(saved.ID); err != nil {
		t.Fatal(err)
	}
	after, _ := store.ListWithSecrets()
	if len(after) != 0 || store.Secret(saved.ID) != "" {
		t.Fatalf("delete did not clean up: %+v", after)
	}
}

func findByID(t *testing.T, list []ProviderSnapshot, id string) ProviderSnapshot {
	t.Helper()
	for _, item := range list {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("provider %q not found in %+v", id, list)
	return ProviderSnapshot{}
}

func TestQuotaResetAndPartialRefresh(t *testing.T) {
	now := time.Unix(1797814800, 0)
	old := ProviderSnapshot{ID: KindClaude, Kind: KindClaude, Plan: "Setup Token", Status: StatusOK, UpdatedAt: now.Unix() - 10, Windows: []QuotaWindow{{Label: "7d", UsedPercent: 100, ResetAt: now.Unix()}, {Label: "5h", UsedPercent: 13, ResetAt: now.Unix() + 600}}, Tokens: map[string]TokenSummary{"7d": {Messages: 1}}}
	prev := SnapshotResult{UpdatedAt: old.UpdatedAt, Providers: []ProviderSnapshot{old}}
	if !prev.Fresh(now.Add(-time.Second)) || prev.Fresh(now) {
		t.Fatal("reset should override TTL")
	}
	svc := NewService()
	svc.Now = func() time.Time { return now.Add(-10 * time.Second) }
	svc.recordAndFallback(old.ID, old)
	svc.Now = func() time.Time { return now }
	if _, ok := svc.freshCached(old.ID); ok {
		t.Fatal("daemon returned expired window")
	}
	failure := ProviderSnapshot{ID: old.ID, Kind: old.Kind, Status: StatusRateLimited, Tokens: map[string]TokenSummary{"7d": {Messages: 7}}}
	next := SnapshotResult{UpdatedAt: now.Unix(), Providers: []ProviderSnapshot{failure}}
	for _, snap := range []SnapshotResult{MergeStaleFallback(prev, next), {UpdatedAt: now.Unix(), Providers: []ProviderSnapshot{svc.recordAndFallback(old.ID, failure)}}} {
		visible := snap.Current(now)
		p := visible.Providers[0]
		if !p.Stale || len(p.Windows) != 1 || HighWaterPercent(visible.Providers) != 13 || p.Tokens["7d"].Messages != 7 {
			t.Fatalf("invalid fallback: %+v", p)
		}
		if !snap.Fresh(now) || snap.Fresh(now.Add(time.Minute)) {
			t.Fatal("retry cooldown")
		}
	}
	if prev.Providers[0].Windows[0].UsedPercent != 100 {
		t.Fatal("original cache mutated")
	}
}
