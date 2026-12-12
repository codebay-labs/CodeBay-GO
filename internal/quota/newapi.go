package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func (s *Service) fetchCustom(ctx context.Context, src CustomSource) ProviderSnapshot {
	snap := ProviderSnapshot{
		ID:        src.ID,
		CustomID:  src.ID,
		Kind:      src.Protocol,
		Name:      src.Name,
		Subtitle:  hostOfURL(src.BaseURL),
		Host:      src.RemoteHost,
		UpdatedAt: s.now().Unix(),
	}
	if src.Protocol == KindAPIKey {
		snap.Plan = "API Key"
		return s.fetchAPIKeyBalance(ctx, src, snap)
	}
	snap.Kind = KindNewAPI
	snap.Plan = "New-API"
	return s.fetchNewAPIUser(ctx, src, snap)
}

// fetchNewAPIUser queries GET <base>/api/user/self with System Access Token +
// New-Api-User header, the native New-API / One-API account quota endpoint.
func (s *Service) fetchNewAPIUser(ctx context.Context, src CustomSource, snap ProviderSnapshot) ProviderSnapshot {
	base := strings.TrimRight(strings.TrimSpace(src.BaseURL), "/")
	if base == "" || strings.TrimSpace(src.Secret) == "" {
		snap.Status = StatusNotConfigured
		snap.Error = "missing base URL or access token"
		return snap
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/user/self", nil)
	if err != nil {
		snap.Status = StatusError
		snap.Error = err.Error()
		return snap
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(src.Secret))
	if uid := strings.TrimSpace(src.UserID); uid != "" {
		req.Header.Set("New-Api-User", uid)
		req.Header.Set("Rix-Api-User", uid)
	}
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
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snap.Status = StatusError
		snap.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return snap
	}

	var parsed struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    *struct {
			Username     string  `json:"username"`
			Group        string  `json:"group"`
			Quota        float64 `json:"quota"`
			UsedQuota    float64 `json:"used_quota"`
			RequestCount int64   `json:"request_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		snap.Status = StatusError
		snap.Error = "invalid JSON: " + err.Error()
		return snap
	}
	if !parsed.Success || parsed.Data == nil {
		snap.Status = StatusError
		if parsed.Message != "" {
			snap.Error = parsed.Message
		} else {
			snap.Error = "unexpected /api/user/self response"
		}
		return snap
	}

	div := src.EffectiveQuotaPerUnit()
	rem := parsed.Data.Quota / div
	used := parsed.Data.UsedQuota / div
	total := rem + used
	snap.Balance = &BalanceInfo{
		Remaining:    rem,
		Used:         used,
		Total:        total,
		Currency:     src.EffectiveCurrency(),
		RequestCount: parsed.Data.RequestCount,
		Group:        parsed.Data.Group,
	}
	snap.Status = StatusOK
	return snap
}

// fetchAPIKeyBalance tries New-API's GET /api/usage/token first, then falls
// back to OpenAI-compatible /v1/dashboard/billing/{subscription,usage}.
func (s *Service) fetchAPIKeyBalance(ctx context.Context, src CustomSource, snap ProviderSnapshot) ProviderSnapshot {
	base := strings.TrimRight(strings.TrimSpace(src.BaseURL), "/")
	if base == "" || strings.TrimSpace(src.Secret) == "" {
		snap.Status = StatusNotConfigured
		snap.Error = "missing base URL or API key"
		return snap
	}
	key := strings.TrimSpace(src.Secret)

	// 1) Try New-API lightweight token usage endpoint: GET /api/usage/token
	if bal, ok := s.tryNewAPITokenUsage(ctx, base, key, src); ok {
		snap.Balance = bal
		snap.Status = StatusOK
		return snap
	}

	// 2) Fallback: OpenAI-compatible billing/subscription + billing/usage.
	subReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/dashboard/billing/subscription", nil)
	if err != nil {
		snap.Status = StatusError
		snap.Error = err.Error()
		return snap
	}
	subReq.Header.Set("Authorization", "Bearer "+key)
	subReq.Header.Set("Accept", "application/json")
	subResp, err := s.httpClient().Do(subReq)
	if err != nil {
		snap.Status = StatusError
		snap.Error = err.Error()
		return snap
	}
	defer subResp.Body.Close()
	subBody, _ := io.ReadAll(io.LimitReader(subResp.Body, 256*1024))
	if subResp.StatusCode == http.StatusTooManyRequests {
		snap.Status = StatusRateLimited
		snap.Error = "rate limited (429)"
		return snap
	}
	if subResp.StatusCode < 200 || subResp.StatusCode >= 300 {
		snap.Status = StatusError
		snap.Error = fmt.Sprintf("HTTP %d", subResp.StatusCode)
		return snap
	}
	var sub struct {
		HardLimitUSD       float64 `json:"hard_limit_usd"`
		SystemHardLimitUSD float64 `json:"system_hard_limit_usd"`
		SoftLimitUSD       float64 `json:"soft_limit_usd"`
	}
	if err := json.Unmarshal(subBody, &sub); err != nil {
		snap.Status = StatusError
		snap.Error = "invalid billing response: " + err.Error()
		return snap
	}
	total := sub.HardLimitUSD
	if total <= 0 {
		total = sub.SystemHardLimitUSD
	}
	if total <= 0 {
		total = sub.SoftLimitUSD
	}

	now := s.now()
	start := now.AddDate(0, 0, -90).Format("2006-01-02")
	end := now.AddDate(0, 0, 1).Format("2006-01-02")
	used := 0.0
	if uReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/v1/dashboard/billing/usage?start_date=%s&end_date=%s", base, start, end), nil); err == nil {
		uReq.Header.Set("Authorization", "Bearer "+key)
		uReq.Header.Set("Accept", "application/json")
		if uResp, err := s.httpClient().Do(uReq); err == nil {
			defer uResp.Body.Close()
			if uResp.StatusCode >= 200 && uResp.StatusCode < 300 {
				var u struct {
					TotalUsage float64 `json:"total_usage"` // cents
				}
				raw, _ := io.ReadAll(io.LimitReader(uResp.Body, 256*1024))
				if json.Unmarshal(raw, &u) == nil {
					used = u.TotalUsage / 100.0
				}
			}
		}
	}
	rem := total - used
	if rem < 0 {
		rem = 0
	}
	snap.Balance = &BalanceInfo{
		Remaining: rem,
		Used:      used,
		Total:     total,
		Currency:  src.EffectiveCurrency(),
	}
	snap.Status = StatusOK
	return snap
}

func (s *Service) tryNewAPITokenUsage(ctx context.Context, base, key string, src CustomSource) (*BalanceInfo, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/usage/token", nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	var parsed struct {
		Code bool `json:"code"`
		Data *struct {
			TotalGranted   float64 `json:"total_granted"`
			TotalUsed      float64 `json:"total_used"`
			TotalAvailable float64 `json:"total_available"`
			UnlimitedQuota bool    `json:"unlimited_quota"`
			Name           string  `json:"name"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &parsed) != nil || !parsed.Code || parsed.Data == nil {
		return nil, false
	}
	div := src.EffectiveQuotaPerUnit()
	d := parsed.Data
	// Some New-API deployments already return USD amounts (< 10000), while others
	// return raw quota units (>= 10000). When QuotaPerUnit was explicitly set we
	// honor it; otherwise auto-scale raw units.
	scale := 1.0
	if src.QuotaPerUnit > 0 {
		scale = div
	} else if d.TotalGranted >= 10000 || d.TotalAvailable >= 10000 || d.TotalUsed >= 10000 {
		scale = DefaultQuotaPerUnit
	}
	return &BalanceInfo{
		Remaining: d.TotalAvailable / scale,
		Used:      d.TotalUsed / scale,
		Total:     d.TotalGranted / scale,
		Currency:  src.EffectiveCurrency(),
		Unlimited: d.UnlimitedQuota,
		Group:     d.Name,
	}, true
}

func hostOfURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimSpace(raw)
	}
	return u.Host
}
