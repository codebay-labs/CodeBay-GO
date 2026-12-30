package app

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// testQuotaCall records one quota RPC the desktop app sent to the in-process
// daemon so tests can assert the single-RPC contract and cooldown parameters.
type testQuotaCall struct {
	Method          string
	Host            string
	Force           bool
	CachedOnly      bool
	UseStoredCustom bool
	UseStoredSecret bool
	SourceName      string
	SecretGiven     bool
}

// registerQuota wires an in-memory quota surface into the test daemon. It keeps
// the real quota.Store for custom sources and lets tests seed snapshots and
// cooldowns directly.
func (d *testDaemon) registerQuota(reg *rpc.Registry) {
	d.quotaSnaps = map[string]quota.SnapshotResult{}
	d.quotaCooldown = map[string]int{}
	d.quotaFetchErr = map[string]string{}
	d.quotaExtraHosts = []string{}
	reg.RegisterWithMeta(protocol.MethodQuotaSnapshot, rpc.ScopedMeta(false, true, protocol.ScopeQuotaRead), d.handleTestQuotaSnapshot)
	reg.RegisterWithMeta(protocol.MethodQuotaTest, rpc.LocalOnlyMeta(true, false), d.handleTestQuotaTest)
	reg.RegisterWithMeta(protocol.MethodQuotaSourcesList, rpc.LocalOnlyMeta(false, true), d.handleTestQuotaSourcesList)
	reg.RegisterWithMeta(protocol.MethodQuotaSourcesSave, rpc.LocalOnlyMeta(true, false), d.handleTestQuotaSourcesSave)
	reg.RegisterWithMeta(protocol.MethodQuotaSourcesDelete, rpc.LocalOnlyMeta(true, false), d.handleTestQuotaSourcesDelete)
}

func (d *testDaemon) quotaStore() *quota.Store {
	return quota.StoreIn(d.quotaDir)
}

func testQuotaSourceView(src quota.CustomSource) quotaSourceView {
	return quotaSourceView{
		ID:           src.ID,
		Name:         src.Name,
		Protocol:     src.Protocol,
		BaseURL:      src.BaseURL,
		UserID:       src.UserID,
		QuotaPerUnit: src.QuotaPerUnit,
		Currency:     src.EffectiveCurrency(),
		RemoteHost:   strings.TrimSpace(src.RemoteHost),
		HasSecret:    strings.TrimSpace(src.Secret) != "",
	}
}

func testQuotaPeak(snap quota.SnapshotResult) (float64, bool) {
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

func (d *testDaemon) testQuotaHostList() []string {
	seen := map[string]bool{"": true}
	hosts := []string{""}
	add := func(raw string) {
		h := strings.TrimSpace(raw)
		if h != "" && !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	d.quotaMu.Lock()
	for _, h := range d.quotaExtraHosts {
		add(h)
	}
	d.quotaMu.Unlock()
	if list, err := projects.Open(paths.ProjectsFile()).Load(); err == nil {
		for _, pr := range list {
			add(pr.Remote)
		}
	}
	if sources, err := d.quotaStore().List(); err == nil {
		for _, src := range sources {
			add(src.RemoteHost)
		}
	}
	rest := hosts[1:]
	sort.Strings(rest)
	return append(hosts[:1], rest...)
}

func (d *testDaemon) recordQuotaCall(call testQuotaCall) {
	d.quotaMu.Lock()
	defer d.quotaMu.Unlock()
	d.quotaCalls = append(d.quotaCalls, call)
}

func (d *testDaemon) handleTestQuotaSnapshot(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Host            string `json:"host"`
		Force           bool   `json:"force"`
		CachedOnly      bool   `json:"cached_only"`
		UseStoredCustom bool   `json:"use_stored_custom"`
	}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
	}
	host := strings.TrimSpace(p.Host)
	d.recordQuotaCall(testQuotaCall{
		Method:          protocol.MethodQuotaSnapshot,
		Host:            host,
		Force:           p.Force,
		CachedOnly:      p.CachedOnly,
		UseStoredCustom: p.UseStoredCustom,
	})
	sources, _ := d.quotaStore().List()
	views := make([]quotaSourceView, 0, len(sources))
	for _, src := range sources {
		hasSecret := strings.TrimSpace(d.quotaStore().Secret(src.ID)) != ""
		v := testQuotaSourceView(src)
		v.HasSecret = hasSecret
		views = append(views, v)
	}

	d.quotaMu.Lock()
	snap := d.quotaSnaps[host]
	cooldown := d.quotaCooldown[host]
	fetchErr := d.quotaFetchErr[host]
	d.quotaMu.Unlock()

	hosts := d.testQuotaHostList()
	peak, known := testQuotaPeak(snap)
	resp := quotaSnapshotResponse{
		Hosts:           hosts,
		Sources:         views,
		PeakPercent:     peak,
		PeakKnown:       known,
		Cached:          p.CachedOnly || !p.Force,
		Fresh:           !p.CachedOnly,
		CooldownSeconds: cooldown,
		FetchError:      fetchErr,
	}
	resp.SnapshotResult = snap
	resp.SnapshotResult.Host = host
	if resp.Providers == nil {
		resp.Providers = []quota.ProviderSnapshot{}
	}
	return resp, nil
}

func (d *testDaemon) handleTestQuotaTest(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Source          quota.CustomSource `json:"source"`
		UseStoredSecret bool               `json:"use_stored_secret"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	src := p.Source
	secret := strings.TrimSpace(src.Secret)
	if secret == "" && p.UseStoredSecret && src.ID != "" {
		secret = strings.TrimSpace(d.quotaStore().Secret(src.ID))
	}
	d.recordQuotaCall(testQuotaCall{
		Method:          protocol.MethodQuotaTest,
		UseStoredSecret: p.UseStoredSecret,
		SourceName:      src.Name,
		SecretGiven:     secret != "",
	})
	if secret == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "token or API key is required")
	}
	return quota.ProviderSnapshot{
		ID: "test-" + src.Name, Kind: src.Protocol, Name: src.Name, Status: quota.StatusOK,
		Balance: &quota.BalanceInfo{Remaining: 12.5, Used: 2.5, Total: 15, Currency: "$"},
	}, nil
}

func (d *testDaemon) handleTestQuotaSourcesList(_ context.Context, _ json.RawMessage) (any, error) {
	sources, err := d.quotaStore().List()
	if err != nil {
		return nil, err
	}
	views := make([]quotaSourceView, 0, len(sources))
	for _, src := range sources {
		v := testQuotaSourceView(src)
		v.HasSecret = strings.TrimSpace(d.quotaStore().Secret(src.ID)) != ""
		views = append(views, v)
	}
	return struct {
		Sources []quotaSourceView `json:"sources"`
	}{Sources: views}, nil
}

func (d *testDaemon) handleTestQuotaSourcesSave(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Source        quota.CustomSource `json:"source"`
		Secret        string             `json:"secret"`
		ReplaceSecret bool               `json:"replace_secret"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	src := p.Source
	secret := strings.TrimSpace(p.Secret)
	if secret == "" {
		secret = strings.TrimSpace(src.Secret)
	}
	saved, err := d.quotaStore().Save(src, secret, p.ReplaceSecret || src.ID == "")
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "%s", err.Error())
	}
	d.recordQuotaCall(testQuotaCall{Method: protocol.MethodQuotaSourcesSave, SourceName: saved.Name, SecretGiven: secret != ""})
	v := testQuotaSourceView(saved)
	v.HasSecret = strings.TrimSpace(d.quotaStore().Secret(saved.ID)) != ""
	return struct {
		Source quotaSourceView `json:"source"`
	}{Source: v}, nil
}

func (d *testDaemon) handleTestQuotaSourcesDelete(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if err := d.quotaStore().Delete(p.ID); err != nil {
		return nil, err
	}
	d.recordQuotaCall(testQuotaCall{Method: protocol.MethodQuotaSourcesDelete})
	d.quotaMu.Lock()
	for host, snap := range d.quotaSnaps {
		filtered := make([]quota.ProviderSnapshot, 0, len(snap.Providers))
		for _, prov := range snap.Providers {
			if prov.CustomID != p.ID {
				filtered = append(filtered, prov)
			}
		}
		snap.Providers = filtered
		d.quotaSnaps[host] = snap
	}
	d.quotaMu.Unlock()
	return map[string]any{"ok": true}, nil
}

func (d *testDaemon) setTestQuotaSnapshot(host string, snap quota.SnapshotResult) {
	d.quotaMu.Lock()
	defer d.quotaMu.Unlock()
	d.quotaSnaps[host] = snap
}

func (d *testDaemon) setTestQuotaCooldown(host string, seconds int) {
	d.quotaMu.Lock()
	defer d.quotaMu.Unlock()
	if d.quotaCooldown == nil {
		d.quotaCooldown = map[string]int{}
	}
	d.quotaCooldown[host] = seconds
}

func (d *testDaemon) setTestQuotaExtraHost(host string) {
	d.quotaMu.Lock()
	defer d.quotaMu.Unlock()
	d.quotaExtraHosts = append(d.quotaExtraHosts, host)
}

func (d *testDaemon) testQuotaCalls() []testQuotaCall {
	d.quotaMu.Lock()
	defer d.quotaMu.Unlock()
	return append([]testQuotaCall{}, d.quotaCalls...)
}

func (d *testDaemon) resetTestQuotaCalls() {
	d.quotaMu.Lock()
	defer d.quotaMu.Unlock()
	d.quotaCalls = nil
}

// seedTestQuotaSource writes one custom source through the daemon's real quota
// store so tests can render or refresh it without the editor.
func seedTestQuotaSource(t *testing.T, d *testDaemon, src quota.CustomSource, secret string) quotaSourceView {
	t.Helper()
	saved, err := d.quotaStore().Save(src, secret, true)
	if err != nil {
		t.Fatalf("seed quota source: %v", err)
	}
	v := testQuotaSourceView(saved)
	v.HasSecret = strings.TrimSpace(d.quotaStore().Secret(saved.ID)) != ""
	return v
}

// waitQuotaApp polls until cond holds while holding the app state lock, so
// tests never observe a half-applied UI-thread update.
func waitQuotaApp(t *testing.T, a *App, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.stateMu.Lock()
		ok := cond()
		a.stateMu.Unlock()
		if ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}
