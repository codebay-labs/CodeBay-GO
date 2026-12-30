package chatbridge

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
)

const (
	quotaUpstreamTimeout  = 18 * time.Second
	maxQuotaResponseBytes = 960 << 10
	maxQuotaHostBytes     = 200
	maxQuotaNameBytes     = 120
	maxQuotaURLBytes      = 1024
	maxQuotaUserBytes     = 128
)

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

type quotaResponse struct {
	Host            string                   `json:"host"`
	Hosts           []string                 `json:"hosts"`
	UpdatedAt       int64                    `json:"updated_at"`
	Providers       []quota.ProviderSnapshot `json:"providers"`
	Sources         []quotaSourceView        `json:"sources"`
	PeakPercent     float64                  `json:"peak_percent"`
	PeakKnown       bool                     `json:"peak_known"`
	Cached          bool                     `json:"cached,omitempty"`
	Fresh           bool                     `json:"fresh,omitempty"`
	CooldownSeconds int                      `json:"cooldown_seconds,omitempty"`
	FetchError      string                   `json:"fetch_error,omitempty"`
}

type quotaSourceSaveRequest struct {
	ID            string  `json:"id,omitempty"`
	Name          string  `json:"name"`
	Protocol      string  `json:"protocol"`
	BaseURL       string  `json:"base_url"`
	UserID        string  `json:"user_id,omitempty"`
	QuotaPerUnit  float64 `json:"quota_per_unit,omitempty"`
	Currency      string  `json:"currency,omitempty"`
	RemoteHost    string  `json:"remote_host,omitempty"`
	Secret        string  `json:"secret,omitempty"`
	ReplaceSecret bool    `json:"replace_secret,omitempty"`
}

type quotaSourceDeleteRequest struct {
	ID string `json:"id"`
}

type quotaSourceTestRequest struct {
	ID              string  `json:"id,omitempty"`
	Name            string  `json:"name"`
	Protocol        string  `json:"protocol"`
	BaseURL         string  `json:"base_url"`
	UserID          string  `json:"user_id,omitempty"`
	QuotaPerUnit    float64 `json:"quota_per_unit,omitempty"`
	Currency        string  `json:"currency,omitempty"`
	RemoteHost      string  `json:"remote_host,omitempty"`
	Secret          string  `json:"secret,omitempty"`
	UseStoredSecret bool    `json:"use_stored_secret,omitempty"`
}

type quotaBackend interface {
	getQuota(ctx context.Context, host string, force, cachedOnly bool) (quotaResponse, error)
	saveQuotaSource(ctx context.Context, req quotaSourceSaveRequest) (quotaSourceView, error)
	deleteQuotaSource(ctx context.Context, id string) error
	testQuotaSource(ctx context.Context, req quotaSourceTestRequest) (quota.ProviderSnapshot, error)
}

func (b *IPCBackend) getQuota(ctx context.Context, host string, force, cachedOnly bool) (quotaResponse, error) {
	host = strings.TrimSpace(host)
	// The daemon owns caching, cooldown, stale fallback, aggregation and
	// quota:read authorization; the bridge is a pure single-RPC proxy.
	var resp quotaResponse
	if err := b.call(ctx, protocol.MethodQuotaSnapshot, map[string]any{
		"host":              host,
		"force":             force,
		"cached_only":       cachedOnly,
		"use_stored_custom": true,
	}, &resp); err != nil {
		return quotaResponse{}, err
	}
	if resp.Hosts == nil {
		resp.Hosts = []string{""}
	}
	if resp.Providers == nil {
		resp.Providers = []quota.ProviderSnapshot{}
	}
	if resp.Sources == nil {
		resp.Sources = []quotaSourceView{}
	}
	return resp, nil
}

func (b *IPCBackend) saveQuotaSource(ctx context.Context, req quotaSourceSaveRequest) (quotaSourceView, error) {
	src := quota.CustomSource{
		ID:           strings.TrimSpace(req.ID),
		Name:         strings.TrimSpace(req.Name),
		Protocol:     strings.TrimSpace(req.Protocol),
		BaseURL:      strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"),
		UserID:       strings.TrimSpace(req.UserID),
		QuotaPerUnit: req.QuotaPerUnit,
		Currency:     strings.TrimSpace(req.Currency),
		RemoteHost:   strings.TrimSpace(req.RemoteHost),
	}
	var res struct {
		Source quotaSourceView `json:"source"`
	}
	if err := b.call(ctx, protocol.MethodQuotaSourcesSave, map[string]any{
		"source":         src,
		"secret":         strings.TrimSpace(req.Secret),
		"replace_secret": req.ReplaceSecret,
	}, &res); err != nil {
		return quotaSourceView{}, err
	}
	return res.Source, nil
}

func (b *IPCBackend) deleteQuotaSource(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if err := b.call(ctx, protocol.MethodQuotaSourcesDelete, map[string]any{"id": id}, nil); err != nil {
		return err
	}
	return nil
}

func (b *IPCBackend) testQuotaSource(ctx context.Context, req quotaSourceTestRequest) (quota.ProviderSnapshot, error) {
	src := quota.CustomSource{
		ID:           strings.TrimSpace(req.ID),
		Name:         strings.TrimSpace(req.Name),
		Protocol:     strings.TrimSpace(req.Protocol),
		BaseURL:      strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"),
		UserID:       strings.TrimSpace(req.UserID),
		QuotaPerUnit: req.QuotaPerUnit,
		Currency:     strings.TrimSpace(req.Currency),
		RemoteHost:   strings.TrimSpace(req.RemoteHost),
		Secret:       strings.TrimSpace(req.Secret),
	}
	var snap quota.ProviderSnapshot
	if err := b.call(ctx, protocol.MethodQuotaTest, map[string]any{
		"source":            src,
		"use_stored_secret": req.UseStoredSecret,
	}, &snap); err != nil {
		return quota.ProviderSnapshot{}, err
	}
	return snap, nil
}

func parseQuotaBoolQuery(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true":
		return true, true
	case "0", "false", "":
		return false, true
	default:
		return false, false
	}
}

func validQuotaField(s string, maxBytes int, allowEmpty bool) bool {
	if s == "" {
		return allowEmpty
	}
	if !utf8.ValidString(s) || len(s) > maxBytes {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validQuotaBaseURL(raw string) bool {
	if raw == "" || len(raw) > maxQuotaURLBytes || !utf8.ValidString(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && strings.TrimSpace(u.Host) != ""
}

func (s *Server) handleQuota(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, err := parseQuery(r.URL.RawQuery, map[string]bool{
		"host":        true,
		"force":       true,
		"cached_only": true,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	host := strings.TrimSpace(q["host"])
	if !validQuotaField(host, maxQuotaHostBytes, true) {
		writeError(w, http.StatusBadRequest, "invalid host")
		return
	}
	force, ok := parseQuotaBoolQuery(q["force"])
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid force")
		return
	}
	cachedOnly, ok := parseQuotaBoolQuery(q["cached_only"])
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid cached_only")
		return
	}
	backend, ok := s.backend.(quotaBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	timeout := s.upstreamTimeout
	if !cachedOnly && timeout < quotaUpstreamTimeout {
		timeout = quotaUpstreamTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	resp, err := backend.getQuota(ctx, host, force, cachedOnly)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, resp, maxQuotaResponseBytes)
}

func (s *Server) handleQuotaSourceSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req quotaSourceSaveRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	req.Name = strings.TrimSpace(req.Name)
	req.Protocol = strings.TrimSpace(req.Protocol)
	if req.Protocol == "" {
		req.Protocol = quota.KindNewAPI
	}
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	req.UserID = strings.TrimSpace(req.UserID)
	req.RemoteHost = strings.TrimSpace(req.RemoteHost)
	req.Currency = strings.TrimSpace(req.Currency)
	if req.Currency == "" {
		req.Currency = "$"
	}
	req.Secret = strings.TrimSpace(req.Secret)

	if !validQuotaField(req.ID, maxQuotaHostBytes, true) ||
		!validQuotaField(req.Name, maxQuotaNameBytes, false) ||
		!validQuotaBaseURL(req.BaseURL) ||
		(req.Protocol != quota.KindNewAPI && req.Protocol != quota.KindAPIKey) ||
		!validQuotaField(req.UserID, maxQuotaUserBytes, true) ||
		!validQuotaField(req.RemoteHost, maxQuotaHostBytes, true) ||
		(req.Currency != "$" && req.Currency != "¥") ||
		req.QuotaPerUnit < 0 {
		writeError(w, http.StatusBadRequest, "invalid source")
		return
	}
	if req.ID == "" && req.Secret == "" {
		writeError(w, http.StatusBadRequest, "secret is required")
		return
	}
	backend, ok := s.backend.(quotaBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.upstreamTimeout)
	defer cancel()
	saved, err := backend.saveQuotaSource(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, struct {
		Source quotaSourceView `json:"source"`
	}{Source: saved}, maxQuotaResponseBytes)
}

func (s *Server) handleQuotaSourceDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req quotaSourceDeleteRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if !validQuotaField(req.ID, maxQuotaHostBytes, false) {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	backend, ok := s.backend.(quotaBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.upstreamTimeout)
	defer cancel()
	if err := backend.deleteQuotaSource(ctx, req.ID); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleQuotaSourceTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req quotaSourceTestRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	req.Name = strings.TrimSpace(req.Name)
	req.Protocol = strings.TrimSpace(req.Protocol)
	if req.Protocol == "" {
		req.Protocol = quota.KindNewAPI
	}
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	req.UserID = strings.TrimSpace(req.UserID)
	req.RemoteHost = strings.TrimSpace(req.RemoteHost)
	req.Currency = strings.TrimSpace(req.Currency)
	if req.Currency == "" {
		req.Currency = "$"
	}
	req.Secret = strings.TrimSpace(req.Secret)

	if !validQuotaField(req.ID, maxQuotaHostBytes, true) ||
		!validQuotaField(req.Name, maxQuotaNameBytes, false) ||
		!validQuotaBaseURL(req.BaseURL) ||
		(req.Protocol != quota.KindNewAPI && req.Protocol != quota.KindAPIKey) ||
		!validQuotaField(req.UserID, maxQuotaUserBytes, true) ||
		!validQuotaField(req.RemoteHost, maxQuotaHostBytes, true) ||
		(req.Currency != "$" && req.Currency != "¥") ||
		req.QuotaPerUnit < 0 {
		writeError(w, http.StatusBadRequest, "invalid source")
		return
	}
	if req.Secret == "" && !(req.UseStoredSecret && req.ID != "") {
		writeError(w, http.StatusBadRequest, "secret is required")
		return
	}
	backend, ok := s.backend.(quotaBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	timeout := s.upstreamTimeout
	if timeout < quotaUpstreamTimeout {
		timeout = quotaUpstreamTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	snap, err := backend.testQuotaSource(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeBoundedJSON(w, http.StatusOK, snap, maxQuotaResponseBytes)
}
