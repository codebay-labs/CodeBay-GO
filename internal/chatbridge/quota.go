package chatbridge

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
)

const (
	quotaUpstreamTimeout  = 18 * time.Second
	quotaRefreshCooldown  = 5 * time.Second
	quotaCacheTable       = "quota_snap_v4"
	maxQuotaResponseBytes = 960 << 10
	maxQuotaErrorBytes    = 512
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

func (b *IPCBackend) quotaNowTime() time.Time {
	if b.quotaNow != nil {
		return b.quotaNow()
	}
	return time.Now()
}

func (b *IPCBackend) quotaCooldownLeft(host string, now time.Time) int {
	if b.quotaMu == nil {
		return 0
	}
	b.quotaMu.Lock()
	defer b.quotaMu.Unlock()
	if b.quotaLastManual == nil {
		return 0
	}
	last, ok := b.quotaLastManual[host]
	if !ok {
		return 0
	}
	rem := quotaRefreshCooldown - now.Sub(last)
	if rem <= 0 {
		return 0
	}
	sec := int(math.Ceil(rem.Seconds()))
	if sec < 1 {
		return 1
	}
	return sec
}

func (b *IPCBackend) markQuotaManual(host string, now time.Time) {
	if b.quotaMu == nil {
		return
	}
	b.quotaMu.Lock()
	defer b.quotaMu.Unlock()
	if b.quotaLastManual == nil {
		b.quotaLastManual = map[string]time.Time{}
	}
	b.quotaLastManual[host] = now
}

func (b *IPCBackend) clearQuotaManual(host string, all bool) {
	if b.quotaMu == nil {
		return
	}
	b.quotaMu.Lock()
	defer b.quotaMu.Unlock()
	if b.quotaLastManual == nil {
		return
	}
	if all {
		clear(b.quotaLastManual)
		return
	}
	delete(b.quotaLastManual, host)
}

func (b *IPCBackend) quotaHostsAndSources(ctx context.Context) ([]string, []quotaSourceView) {
	hostSet := map[string]struct{}{}
	addHost := func(raw string) {
		h := strings.TrimSpace(raw)
		if h != "" {
			hostSet[h] = struct{}{}
		}
	}

	var projRes struct {
		Projects []struct {
			Remote string `json:"remote"`
		} `json:"projects"`
	}
	if err := b.call(ctx, protocol.MethodProjectsList, struct{}{}, &projRes); err == nil {
		for _, pr := range projRes.Projects {
			addHost(pr.Remote)
		}
	}

	var remoteStatus map[string]HostOption
	if err := b.call(ctx, protocol.MethodChannelsRemoteStatus, struct{}{}, &remoteStatus); err == nil {
		for host, st := range remoteStatus {
			if strings.TrimSpace(st.Host) != "" {
				addHost(st.Host)
			} else {
				addHost(host)
			}
		}
	}

	sources := []quotaSourceView{}
	var srcRes struct {
		Sources []quotaSourceView `json:"sources"`
	}
	if err := b.call(ctx, protocol.MethodQuotaSourcesList, struct{}{}, &srcRes); err == nil {
		for _, s := range srcRes.Sources {
			s.RemoteHost = strings.TrimSpace(s.RemoteHost)
			addHost(s.RemoteHost)
			sources = append(sources, s)
		}
	}

	extras := make([]string, 0, len(hostSet))
	for h := range hostSet {
		extras = append(extras, h)
	}
	sort.Strings(extras)
	hosts := make([]string, 0, len(extras)+1)
	hosts = append(hosts, "")
	hosts = append(hosts, extras...)
	return hosts, sources
}

func loadQuotaCache(cachePath, host string) (quota.SnapshotResult, bool) {
	if strings.TrimSpace(cachePath) == "" {
		return quota.SnapshotResult{}, false
	}
	raw, ok := readCacheValue(cachePath, quotaCacheTable, host)
	if !ok {
		return quota.SnapshotResult{}, false
	}
	var snap quota.SnapshotResult
	if json.Unmarshal([]byte(raw), &snap) != nil {
		return quota.SnapshotResult{}, false
	}
	if len(snap.Providers) == 0 {
		return quota.SnapshotResult{}, false
	}
	snap.Host = host
	return snap, true
}

func saveQuotaCache(cachePath, host string, snap quota.SnapshotResult) {
	if strings.TrimSpace(cachePath) == "" {
		return
	}
	snap.Host = host
	if raw, err := json.Marshal(snap); err == nil {
		writeCacheValue(cachePath, quotaCacheTable, host, string(raw))
	}
}

func listQuotaCacheKeys(cachePath string) []string {
	if strings.TrimSpace(cachePath) == "" {
		return nil
	}
	db, err := openCacheSQLite(cachePath, true)
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(`SELECT k FROM kv WHERE tbl=?`, quotaCacheTable)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			keys = append(keys, k)
		}
	}
	return keys
}

func deleteCustomSourceFromCaches(cachePath, id string) {
	if strings.TrimSpace(cachePath) == "" || strings.TrimSpace(id) == "" {
		return
	}
	for _, host := range listQuotaCacheKeys(cachePath) {
		snap, ok := loadQuotaCache(cachePath, host)
		if !ok {
			continue
		}
		filtered := make([]quota.ProviderSnapshot, 0, len(snap.Providers))
		changed := false
		for _, prov := range snap.Providers {
			if prov.CustomID == id {
				changed = true
				continue
			}
			filtered = append(filtered, prov)
		}
		if changed {
			snap.Providers = filtered
			saveQuotaCache(cachePath, host, snap)
		}
	}
}

func quotaPeakOf(snap quota.SnapshotResult) (float64, bool) {
	for _, prov := range snap.Providers {
		if prov.Status != quota.StatusOK && !prov.Stale {
			continue
		}
		b := prov.Balance
		if len(prov.Windows) > 0 || (b != nil && b.Total > 0 && !b.Unlimited) {
			return quota.HighWaterPercent(snap.Providers), true
		}
	}
	return 0, false
}

func buildQuotaResponse(host string, hosts []string, sources []quotaSourceView, snap quota.SnapshotResult, cached, fresh bool, cooldown int, fetchErr string) quotaResponse {
	providers := snap.Providers
	if providers == nil {
		providers = []quota.ProviderSnapshot{}
	}
	if sources == nil {
		sources = []quotaSourceView{}
	}
	if hosts == nil {
		hosts = []string{""}
	}
	peak, known := quotaPeakOf(snap)
	return quotaResponse{
		Host:            host,
		Hosts:           hosts,
		UpdatedAt:       snap.UpdatedAt,
		Providers:       providers,
		Sources:         sources,
		PeakPercent:     peak,
		PeakKnown:       known,
		Cached:          cached,
		Fresh:           fresh,
		CooldownSeconds: cooldown,
		FetchError:      clipChatText(strings.TrimSpace(fetchErr), maxQuotaErrorBytes, false),
	}
}

func (b *IPCBackend) getQuota(ctx context.Context, host string, force, cachedOnly bool) (quotaResponse, error) {
	host = strings.TrimSpace(host)
	// In-process dispatch must still pass through the daemon AuthMiddleware
	// before any cache read, so a revoked device or quota:read grant cannot
	// keep serving stale cache data.
	if b.Dispatch != nil {
		var desc protocol.DescribeResult
		if err := b.call(ctx, protocol.MethodDaemonDescribe, struct{}{}, &desc); err != nil {
			return quotaResponse{}, err
		}
		if caller, ok := protocol.CallerFromContext(ctx); ok && caller != nil && caller.Kind == protocol.CallerPairedDevice {
			if !scopeSliceContains(desc.GrantedScopes, protocol.ScopeQuotaRead) {
				return quotaResponse{}, ErrForbiddenScope
			}
		}
	}
	now := b.quotaNowTime()
	hosts, sources := b.quotaHostsAndSources(ctx)
	prev, hasCache := loadQuotaCache(b.CachePath, host)
	current := prev.Current(now)
	fresh := hasCache && prev.Fresh(now)

	if cachedOnly {
		return buildQuotaResponse(host, hosts, sources, current, hasCache, fresh, 0, ""), nil
	}
	if !force && fresh {
		return buildQuotaResponse(host, hosts, sources, current, true, true, 0, ""), nil
	}
	if force {
		if rem := b.quotaCooldownLeft(host, now); rem > 0 {
			if hasCache {
				return buildQuotaResponse(host, hosts, sources, current, true, fresh, rem, ""), nil
			}
			return buildQuotaResponse(host, hosts, sources, quota.SnapshotResult{Host: host}, false, false, rem, ""), nil
		}
		b.markQuotaManual(host, now)
	}

	var fetched quota.SnapshotResult
	err := b.call(ctx, protocol.MethodQuotaSnapshot, map[string]any{
		"host":              host,
		"force":             force,
		"use_stored_custom": true,
	}, &fetched)
	if err != nil {
		if force {
			b.clearQuotaManual(host, false)
		}
		if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrForbiddenScope) || errors.Is(err, ErrLocalOnly) {
			return quotaResponse{}, err
		}
		if hasCache {
			return buildQuotaResponse(host, hosts, sources, current, true, false, 0, err.Error()), nil
		}
		return quotaResponse{}, err
	}
	fetched.Host = host
	merged := quota.MergeStaleFallback(prev, fetched)
	merged.Host = host
	saveQuotaCache(b.CachePath, host, merged)
	return buildQuotaResponse(host, hosts, sources, merged.Current(now), false, true, 0, ""), nil
}

func scopeSliceContains(scopes []string, required string) bool {
	for _, scope := range scopes {
		if scope == required {
			return true
		}
	}
	return false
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
	b.clearQuotaManual(src.RemoteHost, true)
	return res.Source, nil
}

func (b *IPCBackend) deleteQuotaSource(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if err := b.call(ctx, protocol.MethodQuotaSourcesDelete, map[string]any{"id": id}, nil); err != nil {
		return err
	}
	b.clearQuotaManual("", true)
	deleteCustomSourceFromCaches(b.CachePath, id)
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
