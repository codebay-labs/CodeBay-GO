package quota

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultClaudeUsageURL    = "https://api.anthropic.com/api/oauth/usage"
	defaultClaudeMessagesURL = "https://api.anthropic.com/v1/messages"
	claudeOAuthBetaHeader    = "oauth-2025-04-20"
	claudeAnthropicVersion   = "2023-06-01"
	claudeProbeModel         = "claude-haiku-4-5-20251001"
	claudeProbeUserAgent     = "claude-cli/2.1.322 (external, cli)"
)

type claudeCredentials struct {
	ClaudeAiOauth *struct {
		AccessToken      string `json:"accessToken"`
		SubscriptionType string `json:"subscriptionType"`
		RateLimitTier    string `json:"rateLimitTier"`
	} `json:"claudeAiOauth"`
	fromSetupToken bool
}

type claudeUsageResponse struct {
	FiveHour       *claudeBucket `json:"five_hour"`
	SevenDay       *claudeBucket `json:"seven_day"`
	SevenDayOpus   *claudeBucket `json:"seven_day_opus"`
	SevenDaySonnet *claudeBucket `json:"seven_day_sonnet"`
	SevenDayCowork *claudeBucket `json:"seven_day_cowork"`
	ExtraUsage     *claudeExtra  `json:"extra_usage"`
}

type claudeBucket struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at"`
}

type claudeExtra struct {
	IsEnabled    bool     `json:"is_enabled"`
	MonthlyLimit *float64 `json:"monthly_limit"`
	UsedCredits  *float64 `json:"used_credits"`
	Utilization  *float64 `json:"utilization"`
}

func (s *Service) fetchClaude(ctx context.Context) ProviderSnapshot {
	snap := ProviderSnapshot{
		ID:        KindClaude,
		Kind:      KindClaude,
		Name:      "Claude",
		LoginHint: "claude auth login",
		UpdatedAt: s.now().Unix(),
	}
	creds, err := s.readClaudeCredentials(ctx)
	if err != nil || creds.ClaudeAiOauth == nil || strings.TrimSpace(creds.ClaudeAiOauth.AccessToken) == "" {
		// No OAuth token (e.g. API key / relay / Bedrock / Vertex): fall back to
		// local Claude Code JSONL transcripts when present.
		if tokens, ok := s.readClaudeLocalTokens(); ok {
			snap.Plan = "Local"
			snap.Tokens = tokens
			snap.Status = StatusOK
			return snap
		}
		snap.Status = StatusNotConfigured
		return snap
	}
	snap.Plan = formatClaudePlan(creds.ClaudeAiOauth.SubscriptionType, creds.ClaudeAiOauth.RateLimitTier)

	// Setup tokens lack user:profile. A 429 on the unsupported usage
	// endpoint must not prevent the header probe or transcript scan.
	if creds.fromSetupToken {
		return s.fetchClaudeSetup(ctx, snap, creds.ClaudeAiOauth.AccessToken)
	}
	endpoint := s.ClaudeEndpoint
	if endpoint == "" {
		endpoint = defaultClaudeUsageURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		snap.Status = StatusError
		snap.Error = err.Error()
		return snap
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(creds.ClaudeAiOauth.AccessToken))
	req.Header.Set("anthropic-beta", claudeOAuthBetaHeader)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CodeBay-Go")

	resp, err := s.httpClient().Do(req)
	if err != nil {
		snap.Status = StatusError
		snap.Error = err.Error()
		return snap
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode == http.StatusTooManyRequests {
		snap.Status = StatusRateLimited
		snap.Error = "rate limited (429)"
		return snap
	}
	if resp.StatusCode == http.StatusForbidden && isClaudeScopeInsufficient(body) {
		return s.fetchClaudeSetup(ctx, snap, creds.ClaudeAiOauth.AccessToken)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		snap.Status = StatusError
		snap.Error = fmt.Sprintf("auth expired (%d), run claude auth login", resp.StatusCode)
		return snap
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snap.Status = StatusError
		snap.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return snap
	}

	var parsed claudeUsageResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		snap.Status = StatusError
		snap.Error = "invalid response: " + err.Error()
		return snap
	}
	appendBucket := func(label string, b *claudeBucket) {
		if b == nil || b.Utilization == nil {
			return
		}
		snap.Windows = append(snap.Windows, QuotaWindow{
			Label:       label,
			UsedPercent: clampPercent(*b.Utilization),
			ResetAt:     parseISOUnix(b.ResetsAt),
		})
	}
	appendBucket("5h", parsed.FiveHour)
	appendBucket("7d", parsed.SevenDay)
	appendBucket("7d Sonnet", parsed.SevenDaySonnet)
	appendBucket("7d Opus", parsed.SevenDayOpus)

	if parsed.ExtraUsage != nil && parsed.ExtraUsage.IsEnabled {
		used, limit := 0.0, 0.0
		if parsed.ExtraUsage.UsedCredits != nil {
			used = *parsed.ExtraUsage.UsedCredits / 100.0
		}
		if parsed.ExtraUsage.MonthlyLimit != nil {
			limit = *parsed.ExtraUsage.MonthlyLimit / 100.0
		}
		rem := limit - used
		if rem < 0 {
			rem = 0
		}
		if limit > 0 || used > 0 {
			snap.Balance = &BalanceInfo{
				Remaining: rem,
				Used:      used,
				Total:     limit,
				Currency:  "$",
				Group:     "Extra Usage",
			}
		}
	}
	snap.Status = StatusOK
	return snap
}

func (s *Service) claudeConfigDir() string {
	if s.ClaudeConfigDir != "" {
		return s.ClaudeConfigDir
	}
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return dir
	}
	if home := s.homeDir(); home != "" {
		return filepath.Join(home, ".claude")
	}
	return ""
}

func (s *Service) readClaudeCredentials(ctx context.Context) (claudeCredentials, error) {
	if s.ReadClaudeCreds != nil {
		raw, err := s.ReadClaudeCreds(ctx)
		if err != nil {
			return claudeCredentials{}, err
		}
		var c claudeCredentials
		return c, json.Unmarshal(raw, &c)
	}
	configDir := s.claudeConfigDir()
	// 1. Check ~/.claude/.credentials.json first (Linux/Windows, or mirrored on macOS).
	if configDir != "" {
		path := filepath.Join(configDir, ".credentials.json")
		if raw, err := os.ReadFile(path); err == nil {
			var c claudeCredentials
			if json.Unmarshal(raw, &c) == nil && c.ClaudeAiOauth != nil && strings.TrimSpace(c.ClaudeAiOauth.AccessToken) != "" {
				return c, nil
			}
		}
	}
	// 2. macOS Keychain (interactive `claude auth login` on macOS).
	if runtime.GOOS == "darwin" && s.ClaudeConfigDir == "" {
		kctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(kctx, "security", "find-generic-password", "-s", "Claude Code-credentials", "-w").Output()
		if err == nil && len(out) > 0 {
			var c claudeCredentials
			if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &c); err == nil && c.ClaudeAiOauth != nil && strings.TrimSpace(c.ClaudeAiOauth.AccessToken) != "" {
				return c, nil
			}
		}
	}
	// 3. Process environment variable (CLAUDE_CODE_OAUTH_TOKEN).
	if tok := strings.TrimSpace(os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")); tok != "" {
		return claudeSetupTokenCreds(tok), nil
	}
	// 4. ~/.claude/settings.local.json and ~/.claude/settings.json env block
	// (standard headless/SSH setup via `claude setup-token`).
	if configDir != "" {
		for _, name := range []string{"settings.local.json", "settings.json"} {
			if tok := readClaudeSettingsOAuthToken(filepath.Join(configDir, name)); tok != "" {
				return claudeSetupTokenCreds(tok), nil
			}
		}
	}
	return claudeCredentials{}, errors.New("no claude credentials")
}

func claudeSetupTokenCreds(tok string) claudeCredentials {
	c := claudeCredentials{fromSetupToken: true}
	c.ClaudeAiOauth = &struct {
		AccessToken      string `json:"accessToken"`
		SubscriptionType string `json:"subscriptionType"`
		RateLimitTier    string `json:"rateLimitTier"`
	}{AccessToken: tok}
	return c
}

func readClaudeSettingsOAuthToken(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var cfg struct {
		Env map[string]string `json:"env"`
	}
	if json.Unmarshal(raw, &cfg) != nil || cfg.Env == nil {
		return ""
	}
	return strings.TrimSpace(cfg.Env["CLAUDE_CODE_OAUTH_TOKEN"])
}

func isClaudeScopeInsufficient(body []byte) bool {
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "oauth_scope_insufficient") || strings.Contains(lower, "user:profile")
}

var errClaudeProbeLimited = errors.New("rate limited (429)")

func (s *Service) fetchClaudeSetup(ctx context.Context, snap ProviderSnapshot, token string) ProviderSnapshot {
	if snap.Plan == "" {
		snap.Plan = "Setup Token"
	}
	windows, err := s.probeClaudeUnifiedHeaders(ctx, strings.TrimSpace(token))
	snap.Tokens, _ = s.readClaudeLocalTokens()
	snap.Windows = windows
	snap.Status = StatusOK
	if err != nil {
		snap.Status = StatusError
		if errors.Is(err, errClaudeProbeLimited) {
			snap.Status = StatusRateLimited
		}
		snap.Error = err.Error()
	}
	return snap
}

// probeClaudeUnifiedHeaders issues a minimal 1-token Haiku request under
// `user:inference` scope to capture Anthropic's real-time
// `anthropic-ratelimit-unified-*` subscription quota headers.
func (s *Service) probeClaudeUnifiedHeaders(ctx context.Context, token string) ([]QuotaWindow, error) {
	endpoint := s.ClaudeMessagesEndpoint
	if endpoint == "" {
		endpoint = defaultClaudeMessagesURL
	}
	payload := `{"model":"` + claudeProbeModel + `","max_tokens":1,"messages":[{"role":"user","content":"."}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-version", claudeAnthropicVersion)
	req.Header.Set("anthropic-beta", claudeOAuthBetaHeader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", claudeProbeUserAgent)

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32*1024))
	// Unified rate-limit headers are returned on both 200 OK and 429 rate-limited responses.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusTooManyRequests {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	windows := parseClaudeUnifiedHeaders(resp.Header)
	if len(windows) == 0 && resp.StatusCode == http.StatusTooManyRequests {
		return nil, errClaudeProbeLimited
	}
	if len(windows) == 0 {
		return nil, fmt.Errorf("missing quota headers (HTTP %d)", resp.StatusCode)
	}
	return windows, nil
}

func parseClaudeUnifiedHeaders(h http.Header) []QuotaWindow {
	type spec struct {
		label     string
		utilKey   string
		resetKey  string
		statusKey string
	}
	specs := []spec{
		{
			label:     "5h",
			utilKey:   "anthropic-ratelimit-unified-5h-utilization",
			resetKey:  "anthropic-ratelimit-unified-5h-reset",
			statusKey: "anthropic-ratelimit-unified-5h-status",
		},
		{
			label:     "7d",
			utilKey:   "anthropic-ratelimit-unified-7d-utilization",
			resetKey:  "anthropic-ratelimit-unified-7d-reset",
			statusKey: "anthropic-ratelimit-unified-7d-status",
		},
		{
			label:    "7d Sonnet",
			utilKey:  "anthropic-ratelimit-unified-7d_sonnet-utilization",
			resetKey: "anthropic-ratelimit-unified-7d_sonnet-reset",
		},
		{
			label:    "7d Opus",
			utilKey:  "anthropic-ratelimit-unified-7d_opus-utilization",
			resetKey: "anthropic-ratelimit-unified-7d_opus-reset",
		},
	}

	var windows []QuotaWindow
	for _, sp := range specs {
		rawUtil := strings.TrimSpace(h.Get(sp.utilKey))
		if rawUtil == "" {
			continue
		}
		frac, err := strconv.ParseFloat(rawUtil, 64)
		if err != nil {
			continue
		}
		// Header reports a 0..1 fraction (e.g. 0.95 = 95%).
		pct := frac
		if pct <= 1.0 {
			pct = frac * 100.0
		}
		resetAt, _ := strconv.ParseInt(strings.TrimSpace(h.Get(sp.resetKey)), 10, 64)
		windows = append(windows, QuotaWindow{
			Label:       sp.label,
			UsedPercent: clampPercent(pct),
			ResetAt:     resetAt,
			Detail:      strings.TrimSpace(h.Get(sp.statusKey)),
		})
	}
	// Fallback: if Anthropic only returned the generic representative-claim header.
	if len(windows) == 0 {
		rawUtil := strings.TrimSpace(h.Get("anthropic-ratelimit-unified-utilization"))
		if frac, err := strconv.ParseFloat(rawUtil, 64); err == nil {
			pct := frac
			if pct <= 1.0 {
				pct = frac * 100.0
			}
			claim := strings.ToLower(strings.TrimSpace(h.Get("anthropic-ratelimit-unified-representative-claim")))
			label := "7d"
			if claim == "five_hour" || claim == "5h" {
				label = "5h"
			}
			resetAt, _ := strconv.ParseInt(strings.TrimSpace(h.Get("anthropic-ratelimit-unified-reset")), 10, 64)
			windows = append(windows, QuotaWindow{
				Label:       label,
				UsedPercent: clampPercent(pct),
				ResetAt:     resetAt,
			})
		}
	}
	return windows
}

type claudeLogEntry struct {
	Timestamp string  `json:"timestamp"`
	RequestID string  `json:"requestId"`
	CostUSD   float64 `json:"costUSD"`
	Message   *struct {
		ID    string `json:"id"`
		Role  string `json:"role"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type claudeUsageRecord struct {
	ts         time.Time
	model      string
	input      int64
	output     int64
	cacheWrite int64
	cacheRead  int64
	costUSD    float64
}

// readClaudeLocalTokens aggregates Claude Code's local JSONL transcripts under
// ~/.claude/projects/**/*.jsonl into today / 7d / 30d TokenSummary buckets,
// deduplicating streaming updates by (message.id, requestId).
func (s *Service) readClaudeLocalTokens() (map[string]TokenSummary, bool) {
	configDir := s.claudeConfigDir()
	if configDir == "" {
		return nil, false
	}
	projectsDir := filepath.Join(configDir, "projects")
	if info, err := os.Stat(projectsDir); err != nil || !info.IsDir() {
		return nil, false
	}

	now := s.now()
	startToday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	start7d := startToday.AddDate(0, 0, -6)
	start30d := startToday.AddDate(0, 0, -29)

	dedup := map[string]claudeUsageRecord{}
	var anonymous []claudeUsageRecord

	_ = filepath.WalkDir(projectsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.ModTime().Before(start30d) {
			return nil
		}
		scanClaudeJSONL(path, start30d, dedup, &anonymous)
		return nil
	})

	buckets := map[string]*TokenSummary{
		"today": {Period: "today"},
		"7d":    {Period: "7d"},
		"30d":   {Period: "30d"},
	}
	models := map[string]map[string]*ModelUsage{
		"today": {},
		"7d":    {},
		"30d":   {},
	}

	addRec := func(r claudeUsageRecord) {
		if r.ts.Before(start30d) {
			return
		}
		cost := r.costUSD
		if cost <= 0 {
			cost = estimateClaudeCostUSD(r.model, r.input, r.output, r.cacheWrite, r.cacheRead)
		}
		billableInput := r.input + r.cacheWrite
		periods := []string{"30d"}
		if !r.ts.Before(start7d) {
			periods = append(periods, "7d")
		}
		if !r.ts.Before(startToday) {
			periods = append(periods, "today")
		}
		for _, p := range periods {
			b := buckets[p]
			b.InputTokens += billableInput
			b.OutputTokens += r.output
			b.CacheReadTokens += r.cacheRead
			b.TotalCostUSD += cost
			b.Messages++
			if r.model != "" {
				mu := models[p][r.model]
				if mu == nil {
					mu = &ModelUsage{Model: r.model}
					models[p][r.model] = mu
				}
				mu.Tokens += billableInput + r.output + r.cacheRead
				mu.CostUSD += cost
			}
		}
	}

	for _, r := range dedup {
		addRec(r)
	}
	for _, r := range anonymous {
		addRec(r)
	}

	out := make(map[string]TokenSummary, 3)
	for period, b := range buckets {
		list := make([]ModelUsage, 0, len(models[period]))
		for _, mu := range models[period] {
			list = append(list, *mu)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].CostUSD != list[j].CostUSD {
				return list[i].CostUSD > list[j].CostUSD
			}
			return list[i].Tokens > list[j].Tokens
		})
		if len(list) > 3 {
			list = list[:3]
		}
		b.TopModels = list
		out[period] = *b
	}
	return out, out["30d"].Messages > 0
}

var usageNeedle = []byte(`"usage"`)

func scanClaudeJSONL(path string, cutoff time.Time, dedup map[string]claudeUsageRecord, anonymous *[]claudeUsageRecord) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	br := bufio.NewReaderSize(f, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, usageNeedle) {
			var entry claudeLogEntry
			if json.Unmarshal(line, &entry) == nil && entry.Message != nil && entry.Message.Usage != nil {
				u := entry.Message.Usage
				model := strings.TrimSpace(entry.Message.Model)
				if model != "<synthetic>" && (u.InputTokens+u.OutputTokens+u.CacheCreationInputTokens+u.CacheReadInputTokens) > 0 {
					ts := parseISOTime(entry.Timestamp)
					if !ts.IsZero() && !ts.Before(cutoff) {
						rec := claudeUsageRecord{
							ts:         ts,
							model:      model,
							input:      u.InputTokens,
							output:     u.OutputTokens,
							cacheWrite: u.CacheCreationInputTokens,
							cacheRead:  u.CacheReadInputTokens,
							costUSD:    entry.CostUSD,
						}
						if entry.Message.ID != "" {
							key := entry.Message.ID + ":" + entry.RequestID
							prev, exists := dedup[key]
							if !exists || rec.output >= prev.output {
								dedup[key] = rec
							}
						} else {
							*anonymous = append(*anonymous, rec)
						}
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
}

func parseISOTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts
		}
	}
	return time.Time{}
}

// estimateClaudeCostUSD approximates Anthropic API list pricing per 1M tokens
// when a JSONL transcript entry does not include an explicit costUSD field.
func estimateClaudeCostUSD(model string, input, output, cacheWrite, cacheRead int64) float64 {
	m := strings.ToLower(model)
	// Rates in USD per 1M tokens: input, output, cache_creation, cache_read.
	inRate, outRate, cwRate, crRate := 3.0, 15.0, 3.75, 0.30 // Sonnet default
	switch {
	case strings.Contains(m, "opus-4-5") || strings.Contains(m, "opus-4-6") || strings.Contains(m, "opus-5"):
		inRate, outRate, cwRate, crRate = 5.0, 25.0, 6.25, 0.50
	case strings.Contains(m, "opus"):
		inRate, outRate, cwRate, crRate = 15.0, 75.0, 18.75, 1.50
	case strings.Contains(m, "haiku-4-5") || strings.Contains(m, "haiku-5"):
		inRate, outRate, cwRate, crRate = 1.0, 5.0, 1.25, 0.10
	case strings.Contains(m, "haiku"):
		inRate, outRate, cwRate, crRate = 0.80, 4.0, 1.00, 0.08
	}
	return (float64(input)*inRate +
		float64(output)*outRate +
		float64(cacheWrite)*cwRate +
		float64(cacheRead)*crRate) / 1_000_000.0
}

func formatClaudePlan(subType, tier string) string {
	lowerTier := strings.ToLower(tier)
	switch {
	case strings.Contains(lowerTier, "max_20x"):
		return "Max 20x"
	case strings.Contains(lowerTier, "max_5x"):
		return "Max 5x"
	case strings.EqualFold(subType, "max"):
		return "Max"
	case strings.EqualFold(subType, "pro"):
		return "Pro"
	case strings.EqualFold(subType, "team"):
		return "Team"
	case strings.EqualFold(subType, "enterprise"):
		return "Enterprise"
	}
	if subType != "" {
		return strings.ToUpper(subType[:1]) + subType[1:]
	}
	return ""
}

func parseISOUnix(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.Unix()
		}
	}
	return 0
}
