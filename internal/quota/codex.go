package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const defaultCodexUsageURL = "https://chatgpt.com/backend-api/wham/usage"

type codexAuthFile struct {
	Tokens *struct {
		AccessToken string `json:"access_token"`
		AccountID   string `json:"account_id"`
	} `json:"tokens"`
	AccessToken string `json:"access_token"`
	AccountID   string `json:"account_id"`
}

type codexUsageResponse struct {
	PlanType  string `json:"plan_type"`
	Email     string `json:"email"`
	RateLimit *struct {
		Allowed         bool         `json:"allowed"`
		LimitReached    bool         `json:"limit_reached"`
		PrimaryWindow   *codexWindow `json:"primary_window"`
		SecondaryWindow *codexWindow `json:"secondary_window"`
	} `json:"rate_limit"`
	Credits *struct {
		HasCredits bool `json:"has_credits"`
		Unlimited  bool `json:"unlimited"`
		Balance    any  `json:"balance"`
	} `json:"credits"`
}

type codexWindow struct {
	UsedPercent        float64 `json:"used_percent"`
	LimitWindowSeconds int64   `json:"limit_window_seconds"`
	ResetAfterSeconds  int64   `json:"reset_after_seconds"`
	ResetAt            int64   `json:"reset_at"`
}

func (s *Service) fetchCodex(ctx context.Context) ProviderSnapshot {
	snap := ProviderSnapshot{
		ID:        KindCodex,
		Kind:      KindCodex,
		Name:      "Codex",
		LoginHint: "codex login",
		UpdatedAt: s.now().Unix(),
	}
	token, accountID, err := s.readCodexAuth()
	if err != nil || token == "" {
		snap.Status = StatusNotConfigured
		return snap
	}

	endpoint := s.CodexEndpoint
	if endpoint == "" {
		endpoint = defaultCodexUsageURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		snap.Status = StatusError
		snap.Error = err.Error()
		return snap
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CodeBay-Go")
	if accountID != "" {
		req.Header.Set("ChatGPT-Account-Id", accountID)
	}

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
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		snap.Status = StatusError
		snap.Error = fmt.Sprintf("auth expired (%d), run codex login", resp.StatusCode)
		return snap
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snap.Status = StatusError
		snap.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return snap
	}

	var parsed codexUsageResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		snap.Status = StatusError
		snap.Error = "invalid response: " + err.Error()
		return snap
	}
	if parsed.PlanType != "" {
		snap.Plan = strings.ToUpper(parsed.PlanType[:1]) + parsed.PlanType[1:]
	}
	if parsed.RateLimit != nil {
		if w := parsed.RateLimit.PrimaryWindow; w != nil {
			snap.Windows = append(snap.Windows, QuotaWindow{
				Label:       codexWindowLabel(w.LimitWindowSeconds, "5h"),
				UsedPercent: clampPercent(w.UsedPercent),
				ResetAt:     codexResetAt(w, s.now().Unix()),
			})
		}
		if w := parsed.RateLimit.SecondaryWindow; w != nil {
			snap.Windows = append(snap.Windows, QuotaWindow{
				Label:       codexWindowLabel(w.LimitWindowSeconds, "7d"),
				UsedPercent: clampPercent(w.UsedPercent),
				ResetAt:     codexResetAt(w, s.now().Unix()),
			})
		}
	}
	if parsed.Credits != nil && (parsed.Credits.HasCredits || parsed.Credits.Unlimited) {
		bal := parseAnyFloat(parsed.Credits.Balance)
		snap.Balance = &BalanceInfo{
			Remaining: bal,
			Total:     bal,
			Currency:  "$",
			Unlimited: parsed.Credits.Unlimited,
			Group:     "Credits",
		}
	}
	snap.Status = StatusOK
	return snap
}

func (s *Service) readCodexAuth() (token, accountID string, err error) {
	if s.ReadCodexAuth != nil {
		raw, err := s.ReadCodexAuth()
		if err != nil {
			return "", "", err
		}
		return parseCodexAuthBytes(raw)
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		if home := s.homeDir(); home != "" {
			codexHome = filepath.Join(home, ".codex")
		}
	}
	if codexHome == "" {
		return "", "", errors.New("no codex home")
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "auth.json"))
	if err != nil {
		return "", "", err
	}
	return parseCodexAuthBytes(raw)
}

func parseCodexAuthBytes(raw []byte) (string, string, error) {
	var auth codexAuthFile
	if err := json.Unmarshal(raw, &auth); err != nil {
		return "", "", err
	}
	if auth.Tokens != nil && strings.TrimSpace(auth.Tokens.AccessToken) != "" {
		return strings.TrimSpace(auth.Tokens.AccessToken), strings.TrimSpace(auth.Tokens.AccountID), nil
	}
	if strings.TrimSpace(auth.AccessToken) != "" {
		return strings.TrimSpace(auth.AccessToken), strings.TrimSpace(auth.AccountID), nil
	}
	return "", "", errors.New("no oauth token in codex auth.json")
}

func codexWindowLabel(sec int64, fallback string) string {
	switch {
	case sec >= 6*24*3600:
		return fmt.Sprintf("%dd", sec/(24*3600))
	case sec >= 3600:
		return fmt.Sprintf("%dh", sec/3600)
	default:
		return fallback
	}
}

func codexResetAt(w *codexWindow, nowUnix int64) int64 {
	if w.ResetAt > 0 {
		return w.ResetAt
	}
	if w.ResetAfterSeconds > 0 {
		return nowUnix + w.ResetAfterSeconds
	}
	return 0
}

func parseAnyFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	}
	return 0
}
