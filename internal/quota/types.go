// Package quota fetches subscription usage, rolling rate-limit windows, local
// token costs, and custom New-API / OpenAI-compatible balances for both local
// and SSH-remote hosts.
package quota

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Provider kinds rendered in the quota popover.
const (
	KindClaude   = "claudeCode"
	KindCodex    = "codex"
	KindAgy      = "antigravity"
	KindOpenCode = "openCode"
	KindNewAPI   = "newapi_user"
	KindAPIKey   = "api_key"
)

// Status describes the fetch outcome of one provider.
type Status string

const (
	StatusOK            Status = "ok"
	StatusNotConfigured Status = "not_configured"
	StatusRateLimited   Status = "rate_limited"
	StatusError         Status = "error"
)

// DefaultQuotaPerUnit is the standard New-API / One-API quota multiplier
// (500,000 internal quota units = 1 currency unit).
const DefaultQuotaPerUnit = 500000.0

// QuotaWindow is one rolling rate-limit or quota bucket (e.g. 5h, 7d, model group).
type QuotaWindow struct {
	Label       string  `json:"label"`
	UsedPercent float64 `json:"used_percent"` // 0..100
	ResetAt     int64   `json:"reset_at,omitempty"`
	Detail      string  `json:"detail,omitempty"`
}

// BalanceInfo is a prepaid or credit balance (New-API, API key, Codex credits).
type BalanceInfo struct {
	Remaining    float64 `json:"remaining"`
	Used         float64 `json:"used"`
	Total        float64 `json:"total"`
	Currency     string  `json:"currency"` // "$" or "¥"
	Unlimited    bool    `json:"unlimited,omitempty"`
	RequestCount int64   `json:"request_count,omitempty"`
	Group        string  `json:"group,omitempty"`
}

// ModelUsage is one model's share inside a TokenSummary.
type ModelUsage struct {
	Model   string  `json:"model"`
	Tokens  int64   `json:"tokens"`
	CostUSD float64 `json:"cost_usd"`
}

// TokenSummary aggregates local token and cost usage over one period.
type TokenSummary struct {
	Period          string       `json:"period"` // "today" | "7d" | "30d"
	InputTokens     int64        `json:"input_tokens"`
	OutputTokens    int64        `json:"output_tokens"`
	CacheReadTokens int64        `json:"cache_read_tokens"`
	TotalCostUSD    float64      `json:"total_cost_usd"`
	Messages        int64        `json:"messages"`
	TopModels       []ModelUsage `json:"top_models,omitempty"`
}

// ProviderSnapshot is the normalized UI-ready view of one quota source.
type ProviderSnapshot struct {
	ID        string                  `json:"id"`
	Kind      string                  `json:"kind"`
	Name      string                  `json:"name"`
	Subtitle  string                  `json:"subtitle,omitempty"`
	Plan      string                  `json:"plan,omitempty"`
	Status    Status                  `json:"status"`
	Error     string                  `json:"error,omitempty"`
	Stale     bool                    `json:"stale,omitempty"`
	UpdatedAt int64                   `json:"updated_at"`
	Windows   []QuotaWindow           `json:"windows,omitempty"`
	Balance   *BalanceInfo            `json:"balance,omitempty"`
	Tokens    map[string]TokenSummary `json:"tokens,omitempty"`
	LoginHint string                  `json:"login_hint,omitempty"`
	CustomID  string                  `json:"custom_id,omitempty"`
	Host      string                  `json:"host,omitempty"`
}

// CustomSource is one user-configured relay/balance endpoint (e.g. New-API).
// Secret tokens are never serialized into quota-sources.json; they live in a
// dedicated 0600 secret store and are only passed inline when testing or
// querying over an SSH remote daemon RPC.
type CustomSource struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Protocol     string  `json:"protocol"` // KindNewAPI | KindAPIKey
	BaseURL      string  `json:"base_url"`
	UserID       string  `json:"user_id,omitempty"`
	QuotaPerUnit float64 `json:"quota_per_unit,omitempty"`
	Currency     string  `json:"currency,omitempty"`
	RemoteHost   string  `json:"remote_host,omitempty"`
	// Secret is populated in-memory for RPC / test calls only; omitted on disk.
	Secret string `json:"secret,omitempty"`
}

// EffectiveQuotaPerUnit returns the divisor converting raw New-API quota units
// into display currency units.
func (c CustomSource) EffectiveQuotaPerUnit() float64 {
	if c.QuotaPerUnit > 0 {
		return c.QuotaPerUnit
	}
	return DefaultQuotaPerUnit
}

// EffectiveCurrency returns the currency symbol for display.
func (c CustomSource) EffectiveCurrency() string {
	if s := strings.TrimSpace(c.Currency); s != "" {
		return s
	}
	return "$"
}

// SnapshotResult is returned by local and remote snapshot queries.
type SnapshotResult struct {
	Host      string             `json:"host,omitempty"`
	UpdatedAt int64              `json:"updated_at"`
	Providers []ProviderSnapshot `json:"providers"`
}

// clampPercent bounds a utilization percentage to [0, 100].
func clampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*10) / 10
}

// FormatReset formats a Unix reset timestamp as a short bilingual countdown.
func FormatReset(resetAt int64, now time.Time, zh bool) string {
	if resetAt <= 0 {
		return ""
	}
	target := time.Unix(resetAt, 0)
	d := target.Sub(now)
	if d <= 0 {
		if zh {
			return "即将重置"
		}
		return "resets soon"
	}
	if d < time.Minute {
		if zh {
			return "<1m 后重置"
		}
		return "resets in <1m"
	}
	totalMins := int(d.Minutes())
	days := totalMins / (60 * 24)
	hours := (totalMins % (60 * 24)) / 60
	mins := totalMins % 60
	if days >= 1 {
		if zh {
			if hours > 0 {
				return fmt.Sprintf("%dd %dh 后重置", days, hours)
			}
			return fmt.Sprintf("%d 天后重置", days)
		}
		if hours > 0 {
			return fmt.Sprintf("resets in %dd %dh", days, hours)
		}
		return fmt.Sprintf("resets in %dd", days)
	}
	if hours >= 1 {
		if zh {
			return fmt.Sprintf("%dh %dm 后重置", hours, mins)
		}
		return fmt.Sprintf("resets in %dh %dm", hours, mins)
	}
	if zh {
		return fmt.Sprintf("%dm 后重置", mins)
	}
	return fmt.Sprintf("resets in %dm", mins)
}

// HighWaterPercent returns the maximum utilization percentage across all
// healthy (or stale-cached) quota windows and finite balances.
func HighWaterPercent(providers []ProviderSnapshot) float64 {
	maxPct := 0.0
	for _, p := range providers {
		if p.Status != StatusOK && !p.Stale {
			continue
		}
		for _, w := range p.Windows {
			if w.UsedPercent > maxPct {
				maxPct = w.UsedPercent
			}
		}
		if p.Balance != nil && !p.Balance.Unlimited && p.Balance.Total > 0 {
			pct := clampPercent((p.Balance.Used / p.Balance.Total) * 100)
			if pct > maxPct {
				maxPct = pct
			}
		}
	}
	return maxPct
}
