package daemoncmd

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

const (
	maxQuotaSourceNameBytes = 120
	maxQuotaSourceURLBytes  = 1024
	maxQuotaSourceUserBytes = 128
	maxQuotaSourceHostBytes = 200
)

type quotaRemoteBridge interface {
	QuotaSnapshot(ctx context.Context, remote string, custom []quota.CustomSource, force bool) (quota.SnapshotResult, error)
	QuotaTest(ctx context.Context, remote string, src quota.CustomSource) (quota.ProviderSnapshot, error)
}

type quotaSourceView struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Protocol     string  `json:"protocol"`
	BaseURL      string  `json:"base_url"`
	UserID       string  `json:"user_id,omitempty"`
	QuotaPerUnit float64 `json:"quota_per_unit,omitempty"`
	Currency     string  `json:"currency,omitempty"`
	RemoteHost   string  `json:"remote_host,omitempty"`
	HasSecret    bool    `json:"has_secret"`
}

func toQuotaSourceView(src quota.CustomSource, hasSecret bool) quotaSourceView {
	return quotaSourceView{
		ID:           src.ID,
		Name:         src.Name,
		Protocol:     src.Protocol,
		BaseURL:      src.BaseURL,
		UserID:       src.UserID,
		QuotaPerUnit: src.QuotaPerUnit,
		Currency:     src.EffectiveCurrency(),
		RemoteHost:   strings.TrimSpace(src.RemoteHost),
		HasSecret:    hasSecret,
	}
}

func (h *handler) currentQuotaRemoteBridge() quotaRemoteBridge {
	if h == nil || h.remoteBridge == nil {
		return nil
	}
	return h.remoteBridge
}

func (h *handler) registerQuotaRPCs(quotaSvc *quota.Service, quotaStore *quota.Store, settingsStore *settings.Store) {
	h.registerQuotaRPCsWithRemote(quotaSvc, quotaStore, settingsStore, h.currentQuotaRemoteBridge)
}

func (h *handler) registerQuotaRPCsWithRemote(quotaSvc *quota.Service, quotaStore *quota.Store, settingsStore *settings.Store, remoteFn func() quotaRemoteBridge) {
	h.rpc.RegisterWithMeta(protocol.MethodQuotaSnapshot, rpc.ScopedMeta(false, true, protocol.ScopeQuotaRead), func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		var p struct {
			Host            string               `json:"host,omitempty"`
			Custom          []quota.CustomSource `json:"custom,omitempty"`
			Force           bool                 `json:"force,omitempty"`
			UseStoredCustom bool                 `json:"use_stored_custom,omitempty"`
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
			}
		}
		host := strings.TrimSpace(p.Host)
		if err := validateQuotaText(host, maxQuotaSourceHostBytes, true); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid host")
		}
		custom := p.Custom
		if p.UseStoredCustom && len(custom) == 0 && quotaStore != nil {
			all, err := quotaStore.ListWithSecrets()
			if err != nil {
				return nil, err
			}
			for _, src := range all {
				if strings.TrimSpace(src.RemoteHost) == host {
					custom = append(custom, src)
				}
			}
		}
		if host != "" {
			var rb quotaRemoteBridge
			if remoteFn != nil {
				rb = remoteFn()
			}
			if rb == nil {
				return nil, protocol.Errorf(protocol.CodeInternal, "remote bridge unavailable")
			}
			res, err := rb.QuotaSnapshot(ctx, host, custom, p.Force)
			if err != nil {
				return nil, err
			}
			res.Host = host
			return res, nil
		}
		res := quotaSvc.Snapshot(ctx, custom, p.Force)
		res.Host = ""
		return res, nil
	})

	h.rpc.RegisterWithMeta(protocol.MethodQuotaTest, rpc.LocalOnlyMeta(true, false), func(ctx context.Context, params json.RawMessage) (any, error) {
		applyDaemonProxy(settingsStore)
		var p struct {
			Source          quota.CustomSource `json:"source"`
			UseStoredSecret bool               `json:"use_stored_secret,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
		src := normalizeQuotaSource(p.Source)
		if err := validateQuotaSourceFields(src); err != nil {
			return nil, err
		}
		if src.Secret == "" && src.ID != "" && p.UseStoredSecret && quotaStore != nil {
			src.Secret = strings.TrimSpace(quotaStore.Secret(src.ID))
		}
		if src.Secret == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "token or API key is required")
		}
		if host := strings.TrimSpace(src.RemoteHost); host != "" {
			var rb quotaRemoteBridge
			if remoteFn != nil {
				rb = remoteFn()
			}
			if rb == nil {
				return nil, protocol.Errorf(protocol.CodeInternal, "remote bridge unavailable")
			}
			fwd := src
			fwd.RemoteHost = ""
			snap, err := rb.QuotaTest(ctx, host, fwd)
			if err != nil {
				return nil, err
			}
			snap.Host = host
			return snap, nil
		}
		return quotaSvc.TestCustom(ctx, src), nil
	})

	h.rpc.RegisterWithMeta(protocol.MethodQuotaSourcesList, rpc.LocalOnlyMeta(false, true), func(_ context.Context, _ json.RawMessage) (any, error) {
		if quotaStore == nil {
			return struct {
				Sources []quotaSourceView `json:"sources"`
			}{Sources: []quotaSourceView{}}, nil
		}
		list, err := quotaStore.List()
		if err != nil {
			return nil, err
		}
		views := make([]quotaSourceView, 0, len(list))
		for _, src := range list {
			views = append(views, toQuotaSourceView(src, quotaStore.Secret(src.ID) != ""))
		}
		return struct {
			Sources []quotaSourceView `json:"sources"`
		}{Sources: views}, nil
	})

	h.rpc.RegisterWithMeta(protocol.MethodQuotaSourcesSave, rpc.LocalOnlyMeta(true, false), func(_ context.Context, params json.RawMessage) (any, error) {
		if quotaStore == nil {
			return nil, protocol.Errorf(protocol.CodeInternal, "quota store unavailable")
		}
		var p struct {
			Source        quota.CustomSource `json:"source"`
			Secret        string             `json:"secret,omitempty"`
			ReplaceSecret bool               `json:"replace_secret,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
		src := normalizeQuotaSource(p.Source)
		if err := validateQuotaSourceFields(src); err != nil {
			return nil, err
		}
		secret := strings.TrimSpace(p.Secret)
		if secret == "" {
			secret = strings.TrimSpace(src.Secret)
		}
		src.Secret = ""
		if strings.TrimSpace(src.ID) == "" {
			if secret == "" {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "token or API key is required")
			}
		} else {
			if secret == "" && p.ReplaceSecret {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "token or API key is required")
			}
			if secret == "" && quotaStore.Secret(src.ID) == "" {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "token or API key is required")
			}
		}
		replace := p.ReplaceSecret || src.ID == ""
		saved, err := quotaStore.Save(src, secret, replace)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
		}
		return struct {
			Source quotaSourceView `json:"source"`
		}{Source: toQuotaSourceView(saved, quotaStore.Secret(saved.ID) != "")}, nil
	})

	h.rpc.RegisterWithMeta(protocol.MethodQuotaSourcesDelete, rpc.LocalOnlyMeta(true, false), func(_ context.Context, params json.RawMessage) (any, error) {
		if quotaStore == nil {
			return nil, protocol.Errorf(protocol.CodeInternal, "quota store unavailable")
		}
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
		id := strings.TrimSpace(p.ID)
		if id == "" || validateQuotaText(id, maxQuotaSourceHostBytes, false) != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid id")
		}
		if err := quotaStore.Delete(id); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	})
}

func normalizeQuotaSource(src quota.CustomSource) quota.CustomSource {
	src.ID = strings.TrimSpace(src.ID)
	src.Name = strings.TrimSpace(src.Name)
	src.Protocol = strings.TrimSpace(src.Protocol)
	if src.Protocol == "" {
		src.Protocol = quota.KindNewAPI
	}
	src.BaseURL = strings.TrimRight(strings.TrimSpace(src.BaseURL), "/")
	src.UserID = strings.TrimSpace(src.UserID)
	src.RemoteHost = strings.TrimSpace(src.RemoteHost)
	src.Currency = strings.TrimSpace(src.Currency)
	if src.Currency == "" {
		src.Currency = "$"
	}
	src.Secret = strings.TrimSpace(src.Secret)
	return src
}

func validateQuotaSourceFields(src quota.CustomSource) error {
	if src.Name == "" || validateQuotaText(src.Name, maxQuotaSourceNameBytes, false) != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid name")
	}
	if src.BaseURL == "" || len(src.BaseURL) > maxQuotaSourceURLBytes || !utf8.ValidString(src.BaseURL) {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid base URL")
	}
	u, err := url.Parse(src.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return protocol.Errorf(protocol.CodeInvalidParams, "base URL must start with http:// or https://")
	}
	if src.Protocol != quota.KindNewAPI && src.Protocol != quota.KindAPIKey {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid protocol")
	}
	if err := validateQuotaText(src.UserID, maxQuotaSourceUserBytes, true); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid user_id")
	}
	if err := validateQuotaText(src.RemoteHost, maxQuotaSourceHostBytes, true); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid remote_host")
	}
	if src.Currency != "$" && src.Currency != "¥" {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid currency")
	}
	if src.QuotaPerUnit < 0 {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid quota_per_unit")
	}
	if src.ID != "" {
		if err := validateQuotaText(src.ID, maxQuotaSourceHostBytes, false); err != nil {
			return protocol.Errorf(protocol.CodeInvalidParams, "invalid id")
		}
	}
	return nil
}

func validateQuotaText(s string, maxBytes int, allowEmpty bool) error {
	if s == "" {
		if allowEmpty {
			return nil
		}
		return protocol.Errorf(protocol.CodeInvalidParams, "empty value")
	}
	if !utf8.ValidString(s) || len(s) > maxBytes {
		return protocol.Errorf(protocol.CodeInvalidParams, "value too long")
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return protocol.Errorf(protocol.CodeInvalidParams, "control character not allowed")
		}
	}
	return nil
}
