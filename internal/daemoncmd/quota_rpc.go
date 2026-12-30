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

func registerQuotaRPCs(reg *rpc.Registry, coord *quotaCoordinator) {
	reg.RegisterWithMeta(protocol.MethodQuotaSnapshot, rpc.ScopedMeta(false, true, protocol.ScopeQuotaRead), coord.handleSnapshot)
	reg.RegisterWithMeta(protocol.MethodQuotaTest, rpc.LocalOnlyMeta(true, false), coord.handleTest)
	reg.RegisterWithMeta(protocol.MethodQuotaSourcesList, rpc.LocalOnlyMeta(false, true), coord.handleSourcesList)
	reg.RegisterWithMeta(protocol.MethodQuotaSourcesSave, rpc.LocalOnlyMeta(true, false), coord.handleSourcesSave)
	reg.RegisterWithMeta(protocol.MethodQuotaSourcesDelete, rpc.LocalOnlyMeta(true, false), coord.handleSourcesDelete)
}

func (c *quotaCoordinator) handleSnapshot(ctx context.Context, params json.RawMessage) (any, error) {
	applyDaemonProxy(c.settings)
	var p quotaSnapshotParams
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
	}
	host := strings.TrimSpace(p.Host)
	if err := validateQuotaText(host, maxQuotaSourceHostBytes, true); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid host")
	}
	return c.snapshot(ctx, host, p)
}

func (c *quotaCoordinator) handleTest(ctx context.Context, params json.RawMessage) (any, error) {
	applyDaemonProxy(c.settings)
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
	if src.Secret == "" && src.ID != "" && p.UseStoredSecret && c.store != nil {
		src.Secret = strings.TrimSpace(c.store.Secret(src.ID))
	}
	if src.Secret == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "token or API key is required")
	}
	if host := strings.TrimSpace(src.RemoteHost); host != "" {
		rb := c.remoteBridge()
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
	return c.svc.TestCustom(ctx, src), nil
}

func (c *quotaCoordinator) handleSourcesList(_ context.Context, _ json.RawMessage) (any, error) {
	if c.store == nil {
		return struct {
			Sources []quotaSourceView `json:"sources"`
		}{Sources: []quotaSourceView{}}, nil
	}
	list, err := c.store.List()
	if err != nil {
		return nil, err
	}
	views := make([]quotaSourceView, 0, len(list))
	for _, src := range list {
		views = append(views, toQuotaSourceView(src, c.store.Secret(src.ID) != ""))
	}
	return struct {
		Sources []quotaSourceView `json:"sources"`
	}{Sources: views}, nil
}

func (c *quotaCoordinator) handleSourcesSave(_ context.Context, params json.RawMessage) (any, error) {
	if c.store == nil {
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
		if secret == "" && c.store.Secret(src.ID) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "token or API key is required")
		}
	}
	replace := p.ReplaceSecret || src.ID == ""
	saved, err := c.saveSource(src, secret, replace)
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	}
	return struct {
		Source quotaSourceView `json:"source"`
	}{Source: toQuotaSourceView(saved, c.store.Secret(saved.ID) != "")}, nil
}

func (c *quotaCoordinator) handleSourcesDelete(_ context.Context, params json.RawMessage) (any, error) {
	if c.store == nil {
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
	if err := c.deleteSource(id); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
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
