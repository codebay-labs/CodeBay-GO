package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

func (s *Service) fetchAgy(ctx context.Context) ProviderSnapshot {
	snap := ProviderSnapshot{
		ID:        KindAgy,
		Kind:      KindAgy,
		Name:      "Antigravity",
		LoginHint: "agy login",
		UpdatedAt: s.now().Unix(),
	}
	raw, notFound, err := s.runAgyUsage(ctx)
	if notFound {
		snap.Status = StatusNotConfigured
		return snap
	}
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "login") || strings.Contains(lower, "unauth") || strings.Contains(lower, "not signed") || strings.Contains(lower, "credential") {
			snap.Status = StatusNotConfigured
			return snap
		}
		snap.Status = StatusError
		snap.Error = err.Error()
		return snap
	}
	payload := extractJSONBlock(raw)
	if len(payload) == 0 {
		snap.Status = StatusError
		snap.Error = "unexpected agy usage output"
		return snap
	}
	plan, windows, balance := parseAgyUsageJSON(payload)
	if len(windows) == 0 && balance == nil {
		snap.Status = StatusNotConfigured
		return snap
	}
	snap.Plan = plan
	snap.Windows = windows
	snap.Balance = balance
	snap.Status = StatusOK
	return snap
}

func (s *Service) runAgyUsage(ctx context.Context) ([]byte, bool, error) {
	if s.RunAgyUsage != nil {
		return s.RunAgyUsage(ctx)
	}
	bin, err := (launch.Machine{}).Resolver().Resolve("agy")
	if err != nil || bin == "" {
		return nil, true, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "usage", "--json")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, false, fmt.Errorf("agy usage: %s", firstMeaningfulLine(msg))
	}
	return stdout.Bytes(), false, nil
}

// extractJSONBlock strips any diagnostic lines printed before the JSON object
// or array emitted by agy usage --json.
func extractJSONBlock(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	for i, b := range trimmed {
		if b == '{' || b == '[' {
			candidate := trimmed[i:]
			if json.Valid(candidate) {
				return candidate
			}
			// Try trimming trailing non-JSON lines if present.
			end := bytes.LastIndexByte(candidate, '}')
			if b == '[' {
				end = bytes.LastIndexByte(candidate, ']')
			}
			if end > 0 && json.Valid(candidate[:end+1]) {
				return candidate[:end+1]
			}
		}
	}
	return nil
}

// parseAgyUsageJSON extracts plan name, model/window quotas, and optional
// credits from agy usage --json across known schema variants (including the
// canonical command.data.groups[].buckets[] payload).
func parseAgyUsageJSON(raw []byte) (string, []QuotaWindow, *BalanceInfo) {
	plan, windows, balance, grouped := parseAgyUsageValue(raw)
	if !grouped {
		// Sort flat model quotas with highest usage first while keeping 5h/7d at top.
		sort.SliceStable(windows, func(i, j int) bool {
			pi := windowPriority(windows[i].Label)
			pj := windowPriority(windows[j].Label)
			if pi != pj {
				return pi < pj
			}
			return windows[i].UsedPercent > windows[j].UsedPercent
		})
	}
	return plan, windows, balance
}

func parseAgyUsageValue(raw []byte) (string, []QuotaWindow, *BalanceInfo, bool) {
	var top any
	if json.Unmarshal(raw, &top) != nil {
		return "", nil, nil, false
	}
	var plan string
	var windows []QuotaWindow
	var balance *BalanceInfo
	var grouped bool

	switch v := top.(type) {
	case []any:
		w, g := parseAgyWindowSlice(v)
		windows = append(windows, w...)
		grouped = grouped || g
	case map[string]any:
		plan = firstStringKey(v, "plan", "planName", "plan_name", "tier", "subscription", "subscriptionTier", "subscription_tier")
		// Named rolling windows (five_hour / seven_day).
		for _, pair := range [][2]string{
			{"5h", "five_hour"},
			{"5h", "fiveHour"},
			{"7d", "seven_day"},
			{"7d", "sevenDay"},
		} {
			if m, ok := v[pair[1]].(map[string]any); ok {
				if w, ok := parseAgyWindowObject(pair[0], m); ok {
					windows = append(windows, w)
				}
			}
		}
		// Array containers (models / quotas / windows / buckets / pools / groups).
		for _, key := range []string{"quotas", "models", "modelQuotas", "model_quotas", "windows", "buckets", "groups", "pools", "limits"} {
			if list, ok := v[key].([]any); ok {
				w, g := parseAgyWindowSlice(list)
				windows = append(windows, w...)
				grouped = grouped || g
			} else if obj, ok := v[key].(map[string]any); ok {
				keys := make([]string, 0, len(obj))
				for k := range obj {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					if m, ok := obj[k].(map[string]any); ok {
						if w, ok := parseAgyWindowObject(k, m); ok {
							windows = append(windows, w)
						}
					}
				}
			}
		}
		// Nested containers (e.g. {"command":{"data":{"groups":[...]}}} or {"usage":{...}}).
		for _, nested := range []string{"command", "usage", "quota", "data", "account", "result"} {
			if m, ok := v[nested].(map[string]any); ok {
				subRaw, _ := json.Marshal(m)
				subPlan, subWin, subBal, subGrouped := parseAgyUsageValue(subRaw)
				if plan == "" {
					plan = subPlan
				}
				if len(windows) == 0 && len(subWin) > 0 {
					windows = append(windows, subWin...)
					grouped = grouped || subGrouped
				}
				if balance == nil {
					balance = subBal
				}
			}
		}
		// Optional credits object.
		if cred, ok := v["credits"].(map[string]any); ok {
			rem := firstFloatKey(cred, "remaining", "available", "balance")
			used := firstFloatKey(cred, "used", "consumed")
			tot := firstFloatKey(cred, "total", "limit")
			if tot == 0 && (rem > 0 || used > 0) {
				tot = rem + used
			}
			if tot > 0 || rem > 0 || used > 0 {
				balance = &BalanceInfo{
					Remaining: rem,
					Used:      used,
					Total:     tot,
					Currency:  "",
					Group:     "AI Credits",
				}
			}
		}
	}
	return plan, windows, balance, grouped
}

func windowPriority(label string) int {
	switch strings.ToLower(label) {
	case "5h":
		return 0
	case "7d":
		return 1
	default:
		return 2
	}
}

func normalizeAgyWindowTag(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case lower == "5h" || strings.Contains(lower, "five hour") || strings.Contains(lower, "5-hour") || strings.HasSuffix(lower, "-5h"):
		return "5h"
	case lower == "weekly" || lower == "7d" || strings.Contains(lower, "weekly") || strings.Contains(lower, "7-day") || strings.HasSuffix(lower, "-weekly"):
		return "7d"
	default:
		return strings.TrimSpace(raw)
	}
}

func parseAgyWindowSlice(list []any) ([]QuotaWindow, bool) {
	var out []QuotaWindow
	var grouped bool
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		// Canonical agy usage schema: groups[].{name, description, buckets[]}.
		if buckets, ok := m["buckets"].([]any); ok && len(buckets) > 0 {
			groupName := firstStringKey(m, "name", "label", "displayName", "display_name", "group")
			groupDesc := firstStringKey(m, "description")
			var groupWindows []QuotaWindow
			for _, bItem := range buckets {
				bm, ok := bItem.(map[string]any)
				if !ok {
					continue
				}
				usedPct, ok := extractUsedPercent(bm)
				if !ok {
					continue
				}
				winTag := normalizeAgyWindowTag(firstStringKey(bm, "window", "name", "id"))
				label := winTag
				if groupName != "" && winTag != "" {
					label = groupName + " · " + winTag
				} else if groupName != "" {
					label = groupName
				}
				if label == "" {
					continue
				}
				bucketDesc := firstStringKey(bm, "description")
				detail := bucketDesc
				if groupDesc != "" {
					if detail != "" {
						detail = groupDesc + "\n" + detail
					} else {
						detail = groupDesc
					}
				}
				groupWindows = append(groupWindows, QuotaWindow{
					Label:       label,
					UsedPercent: clampPercent(usedPct),
					ResetAt:     extractResetUnix(bm),
					Detail:      detail,
				})
			}
			// Within each model group, put the 5h rolling window before the 7d weekly window.
			sort.SliceStable(groupWindows, func(i, j int) bool {
				return agyGroupBucketOrder(groupWindows[i].Label) < agyGroupBucketOrder(groupWindows[j].Label)
			})
			if len(groupWindows) > 0 {
				grouped = true
				out = append(out, groupWindows...)
				continue
			}
		}
		label := firstStringKey(m, "label", "name", "displayName", "display_name", "model", "modelId", "model_id", "group", "pool", "id")
		if w, ok := parseAgyWindowObject(label, m); ok {
			out = append(out, w)
		}
	}
	return out, grouped
}

func agyGroupBucketOrder(label string) int {
	lower := strings.ToLower(label)
	switch {
	case strings.HasSuffix(lower, "· 5h") || lower == "5h":
		return 0
	case strings.HasSuffix(lower, "· 7d") || lower == "7d":
		return 1
	default:
		return 2
	}
}

func parseAgyWindowObject(defaultLabel string, m map[string]any) (QuotaWindow, bool) {
	label := firstStringKey(m, "label", "name", "displayName", "display_name", "model", "group")
	if label == "" {
		label = defaultLabel
	}
	if label == "" {
		return QuotaWindow{}, false
	}
	usedPct, ok := extractUsedPercent(m)
	if !ok {
		// Some agy schemas nest quotaInfo: {remainingFraction, resetTime}.
		if qi, exists := m["quotaInfo"].(map[string]any); exists {
			usedPct, ok = extractUsedPercent(qi)
			if ok {
				return QuotaWindow{
					Label:       label,
					UsedPercent: clampPercent(usedPct),
					ResetAt:     extractResetUnix(qi),
				}, true
			}
		}
		if qi, exists := m["quota_info"].(map[string]any); exists {
			usedPct, ok = extractUsedPercent(qi)
			if ok {
				return QuotaWindow{
					Label:       label,
					UsedPercent: clampPercent(usedPct),
					ResetAt:     extractResetUnix(qi),
				}, true
			}
		}
		return QuotaWindow{}, false
	}
	return QuotaWindow{
		Label:       label,
		UsedPercent: clampPercent(usedPct),
		ResetAt:     extractResetUnix(m),
	}, true
}

func extractUsedPercent(m map[string]any) (float64, bool) {
	for _, key := range []string{"usedPercent", "used_percent", "utilization", "percentUsed", "percent_used", "usagePercent", "usage_percent"} {
		if v, ok := floatKey(m, key); ok {
			return v, true
		}
	}
	for _, key := range []string{"usedFraction", "used_fraction"} {
		if v, ok := floatKey(m, key); ok {
			return v * 100.0, true
		}
	}
	for _, key := range []string{"remainingPercent", "remaining_percent", "percentRemaining", "percent_remaining"} {
		if v, ok := floatKey(m, key); ok {
			return 100.0 - v, true
		}
	}
	for _, key := range []string{"remainingFraction", "remaining_fraction"} {
		if v, ok := floatKey(m, key); ok {
			return (1.0 - v) * 100.0, true
		}
	}
	used, hasUsed := floatKey(m, "used")
	limit, hasLimit := floatKey(m, "limit")
	if !hasLimit {
		limit, hasLimit = floatKey(m, "total")
	}
	if hasUsed && hasLimit && limit > 0 {
		return (used / limit) * 100.0, true
	}
	return 0, false
}

func extractResetUnix(m map[string]any) int64 {
	for _, key := range []string{"resetAt", "reset_at", "resetsAt", "resets_at", "resetTime", "reset_time", "nextReset", "next_reset"} {
		raw, exists := m[key]
		if !exists || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case float64:
			if v > 1e12 {
				return int64(v / 1000)
			}
			if v > 0 {
				return int64(v)
			}
		case string:
			if ts := parseISOUnix(v); ts > 0 {
				return ts
			}
		}
	}
	return 0
}

func firstStringKey(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func floatKey(m map[string]any, key string) (float64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

func firstFloatKey(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := floatKey(m, k); ok {
			return v
		}
	}
	return 0
}

func firstMeaningfulLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "I") || strings.HasPrefix(line, "W") {
			// Skip glog info/warning preamble lines when a real error follows.
			continue
		}
		if len(line) > 120 {
			return line[:120] + "…"
		}
		return line
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 0 && len(lines[0]) > 120 {
		return lines[0][:120] + "…"
	}
	return strings.TrimSpace(s)
}
