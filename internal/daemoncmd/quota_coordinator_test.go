package daemoncmd

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/codebay-labs/codebay-go/internal/systemapi"
)

type quotaBroadcastRecorder struct {
	mu     sync.Mutex
	events []quotaBroadcastEvent
}

type quotaBroadcastEvent struct {
	Kind    string
	Payload map[string]any
}

func (r *quotaBroadcastRecorder) emit(kind string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, quotaBroadcastEvent{Kind: kind, Payload: fields})
}

func (r *quotaBroadcastRecorder) snapshot() []quotaBroadcastEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]quotaBroadcastEvent(nil), r.events...)
}

func (r *quotaBroadcastRecorder) countKind(kind string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, ev := range r.events {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

type quotaTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *quotaTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *quotaTestClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

func (c *quotaTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type quotaCoordFixture struct {
	coord     *quotaCoordinator
	store     *quota.Store
	cache     *remotecache.Store
	projects  *projects.Store
	remote    *fakeQuotaRemote
	broadcast *quotaBroadcastRecorder
	clock     *quotaTestClock

	mu         sync.Mutex
	fetches    int
	lastForce  bool
	lastCustom []quota.CustomSource
	localResp  quota.SnapshotResult
	fetchDelay time.Duration
}

func newQuotaCoordFixture(t *testing.T) *quotaCoordFixture {
	t.Helper()
	dir := t.TempDir()
	cache, err := remotecache.Open(filepath.Join(dir, "remote-cache.sqlite"))
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	f := &quotaCoordFixture{
		store:     quota.StoreIn(dir),
		cache:     cache,
		projects:  projects.Open(filepath.Join(dir, "projects.json")),
		remote:    &fakeQuotaRemote{},
		broadcast: &quotaBroadcastRecorder{},
		clock:     &quotaTestClock{now: time.Unix(1_800_000_000, 0).UTC()},
	}
	f.coord = newQuotaCoordinator(
		quota.NewService(),
		f.store,
		cache,
		nil,
		f.projects,
		func() quotaRemoteBridge {
			if f.remote == nil {
				return nil
			}
			return f.remote
		},
		f.broadcast.emit,
		f.clock.Now,
	)
	f.coord.fetchLocal = func(_ context.Context, custom []quota.CustomSource, force bool) quota.SnapshotResult {
		f.mu.Lock()
		f.fetches++
		f.lastForce = force
		f.lastCustom = append([]quota.CustomSource(nil), custom...)
		delay := f.fetchDelay
		f.mu.Unlock()
		if delay > 0 {
			time.Sleep(delay)
		}
		f.mu.Lock()
		resp := f.localResp
		f.mu.Unlock()
		resp.UpdatedAt = f.clock.Now().Unix()
		return resp
	}
	t.Cleanup(func() { _ = f.coord.Close() })
	return f
}

func (f *quotaCoordFixture) setLocal(percent float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.localResp = quota.SnapshotResult{
		Providers: []quota.ProviderSnapshot{quotaTestProvider("local-1", percent)},
	}
}

func (f *quotaCoordFixture) fetchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fetches
}

func (f *quotaCoordFixture) lastFetchCustom() []quota.CustomSource {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]quota.CustomSource(nil), f.lastCustom...)
}

func (f *quotaCoordFixture) lastFetchForce() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastForce
}

func quotaTestProvider(id string, percent float64) quota.ProviderSnapshot {
	return quota.ProviderSnapshot{
		ID:       id,
		Kind:     quota.KindNewAPI,
		Name:     id,
		Status:   quota.StatusOK,
		Windows:  []quota.QuotaWindow{{Label: "5h", UsedPercent: percent}},
		CustomID: "",
	}
}

func TestQuotaSnapshotCacheHitCachedOnlyAndTTL(t *testing.T) {
	f := newQuotaCoordFixture(t)
	f.setLocal(40)
	ctx := context.Background()

	first, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{})
	if err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	if first.Cached || !first.Fresh || first.CooldownSeconds != 0 || first.FetchError != "" {
		t.Fatalf("first snapshot flags = %+v", first)
	}
	if first.Host != "" || !reflect.DeepEqual(first.Hosts, []string{""}) {
		t.Fatalf("first snapshot host(s) = %q/%v", first.Host, first.Hosts)
	}
	if !first.PeakKnown || first.PeakPercent != 40 {
		t.Fatalf("first snapshot peak = %v/%v", first.PeakPercent, first.PeakKnown)
	}
	if len(first.Providers) != 1 || first.Providers[0].ID != "local-1" {
		t.Fatalf("first snapshot providers = %+v", first.Providers)
	}
	if f.fetchCount() != 1 || f.broadcast.countKind(protocol.EventQuotaChanged) != 1 {
		t.Fatalf("first fetch=%d broadcasts=%d", f.fetchCount(), f.broadcast.countKind(protocol.EventQuotaChanged))
	}
	if got := f.broadcast.snapshot()[0]; got.Kind != protocol.EventQuotaChanged || !reflect.DeepEqual(got.Payload, map[string]any{"host": "", "reason": "refreshed"}) {
		t.Fatalf("refresh broadcast = %+v", got)
	}

	// Within the TTL a non-forced snapshot is a cache hit: no fetch, no broadcast.
	f.clock.Advance(30 * time.Second)
	hit, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{})
	if err != nil {
		t.Fatalf("cache hit snapshot: %v", err)
	}
	if !hit.Cached || !hit.Fresh || hit.CooldownSeconds != 0 {
		t.Fatalf("cache hit flags = %+v", hit)
	}
	if f.fetchCount() != 1 || f.broadcast.countKind(protocol.EventQuotaChanged) != 1 {
		t.Fatalf("cache hit refetched: fetches=%d broadcasts=%d", f.fetchCount(), f.broadcast.countKind(protocol.EventQuotaChanged))
	}

	// cached_only serves the expired entry as cached but no longer fresh.
	f.clock.Advance(6 * time.Minute)
	cached, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{CachedOnly: true})
	if err != nil {
		t.Fatalf("cached_only snapshot: %v", err)
	}
	if !cached.Cached || cached.Fresh || len(cached.Providers) != 1 {
		t.Fatalf("cached_only flags/providers = %+v", cached)
	}
	if f.fetchCount() != 1 || f.broadcast.countKind(protocol.EventQuotaChanged) != 1 {
		t.Fatalf("cached_only touched upstream: fetches=%d broadcasts=%d", f.fetchCount(), f.broadcast.countKind(protocol.EventQuotaChanged))
	}

	// Once the entry is stale, a normal read refreshes it.
	refreshed, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{})
	if err != nil {
		t.Fatalf("stale refresh: %v", err)
	}
	if refreshed.Cached || !refreshed.Fresh {
		t.Fatalf("stale refresh flags = %+v", refreshed)
	}
	if f.fetchCount() != 2 || f.broadcast.countKind(protocol.EventQuotaChanged) != 2 {
		t.Fatalf("stale refresh fetches=%d broadcasts=%d", f.fetchCount(), f.broadcast.countKind(protocol.EventQuotaChanged))
	}

	// A cold cache in cached_only mode never contacts upstream.
	cold := newQuotaCoordFixture(t)
	cold.setLocal(10)
	coldResp, err := cold.coord.snapshot(ctx, "", quotaSnapshotParams{CachedOnly: true})
	if err != nil {
		t.Fatalf("cold cached_only: %v", err)
	}
	if !coldResp.Cached || coldResp.Fresh || len(coldResp.Providers) != 0 {
		t.Fatalf("cold cached_only flags/providers = %+v", coldResp)
	}
	if cold.fetchCount() != 0 || cold.broadcast.countKind(protocol.EventQuotaChanged) != 0 {
		t.Fatalf("cold cached_only fetched=%d broadcasts=%d", cold.fetchCount(), cold.broadcast.countKind(protocol.EventQuotaChanged))
	}
}

func TestQuotaSnapshotForceCooldownPerHost(t *testing.T) {
	f := newQuotaCoordFixture(t)
	f.setLocal(20)
	ctx := context.Background()

	first, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("first force: %v", err)
	}
	if first.Cached || !first.Fresh || first.CooldownSeconds != 0 {
		t.Fatalf("first force flags = %+v", first)
	}
	if f.fetchCount() != 1 || f.broadcast.countKind(protocol.EventQuotaChanged) != 1 {
		t.Fatalf("first force fetches=%d broadcasts=%d", f.fetchCount(), f.broadcast.countKind(protocol.EventQuotaChanged))
	}

	// Within five seconds a forced refresh returns the cached snapshot with the
	// remaining cooldown and never touches upstream.
	f.clock.Advance(time.Second)
	blocked, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("blocked force: %v", err)
	}
	if !blocked.Cached || !blocked.Fresh || blocked.CooldownSeconds != 4 {
		t.Fatalf("blocked force = %+v", blocked)
	}
	if f.fetchCount() != 1 || f.broadcast.countKind(protocol.EventQuotaChanged) != 1 {
		t.Fatalf("blocked force refetched: fetches=%d broadcasts=%d", f.fetchCount(), f.broadcast.countKind(protocol.EventQuotaChanged))
	}

	// The cooldown is tracked per host.
	f.remote.snapResp = quota.SnapshotResult{
		Providers: []quota.ProviderSnapshot{quotaTestProvider("remote-1", 30)},
	}
	other, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("remote force: %v", err)
	}
	if other.Cached || !other.Fresh || other.CooldownSeconds != 0 || f.remote.calls != 1 {
		t.Fatalf("remote force = %+v calls=%d", other, f.remote.calls)
	}

	f.clock.Advance(time.Second)
	otherBlocked, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("remote blocked force: %v", err)
	}
	if otherBlocked.CooldownSeconds != 4 || f.remote.calls != 1 {
		t.Fatalf("remote blocked = %+v calls=%d", otherBlocked, f.remote.calls)
	}

	// Local remains blocked until its own window elapses.
	f.clock.Advance(3 * time.Second) // local: 5s since first force; remote: 4s since its force.
	localRefreshed, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("local force after cooldown: %v", err)
	}
	if localRefreshed.Cached || !localRefreshed.Fresh || localRefreshed.CooldownSeconds != 0 {
		t.Fatalf("local refresh after cooldown = %+v", localRefreshed)
	}
	if f.fetchCount() != 2 || f.broadcast.countKind(protocol.EventQuotaChanged) != 3 {
		t.Fatalf("local refresh fetches=%d broadcasts=%d", f.fetchCount(), f.broadcast.countKind(protocol.EventQuotaChanged))
	}
	// Remote still has one second left at this instant.
	remoteStillBlocked, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("remote still blocked: %v", err)
	}
	if remoteStillBlocked.CooldownSeconds != 1 || f.remote.calls != 1 {
		t.Fatalf("remote still blocked = %+v calls=%d", remoteStillBlocked, f.remote.calls)
	}

	f.clock.Advance(time.Second)
	remoteRefreshed, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("remote force after cooldown: %v", err)
	}
	if remoteRefreshed.Cached || !remoteRefreshed.Fresh || remoteRefreshed.CooldownSeconds != 0 {
		t.Fatalf("remote refresh after cooldown = %+v", remoteRefreshed)
	}
	if f.remote.calls != 2 || f.broadcast.countKind(protocol.EventQuotaChanged) != 4 {
		t.Fatalf("remote refresh calls=%d broadcasts=%d", f.remote.calls, f.broadcast.countKind(protocol.EventQuotaChanged))
	}
}

func TestQuotaSnapshotStaleFallbackOnFetchErrorAndCooldownClear(t *testing.T) {
	f := newQuotaCoordFixture(t)
	ctx := context.Background()
	f.remote.snapResp = quota.SnapshotResult{
		Providers: []quota.ProviderSnapshot{quotaTestProvider("dev-1", 25)},
	}

	okResp, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("seed remote snapshot: %v", err)
	}
	if okResp.Cached || !okResp.Fresh || okResp.Host != "dev-server" || len(okResp.Providers) != 1 {
		t.Fatalf("seed remote snapshot = %+v", okResp)
	}
	if f.remote.calls != 1 || f.broadcast.countKind(protocol.EventQuotaChanged) != 1 {
		t.Fatalf("seed calls=%d broadcasts=%d", f.remote.calls, f.broadcast.countKind(protocol.EventQuotaChanged))
	}

	// Fail the forced refresh after the cache expires: serve the stale snapshot
	// with fetch_error instead of failing, and clear the cooldown so a retry can
	// reach upstream immediately.
	f.clock.Advance(6 * time.Minute)
	f.remote.snapErr = errors.New("ssh: connection refused")
	degraded, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("expected stale fallback, got error: %v", err)
	}
	if !degraded.Cached || degraded.Fresh || degraded.CooldownSeconds != 0 {
		t.Fatalf("degraded flags = %+v", degraded)
	}
	if degraded.FetchError != "ssh: connection refused" {
		t.Fatalf("degraded fetch_error = %q", degraded.FetchError)
	}
	if len(degraded.Providers) != 1 || degraded.Providers[0].ID != "dev-1" {
		t.Fatalf("degraded providers = %+v", degraded.Providers)
	}
	if f.remote.calls != 2 || f.broadcast.countKind(protocol.EventQuotaChanged) != 1 {
		t.Fatalf("degraded calls=%d broadcasts=%d", f.remote.calls, f.broadcast.countKind(protocol.EventQuotaChanged))
	}
	if left := f.coord.cooldownLeft("dev-server", f.clock.Now()); left != 0 {
		t.Fatalf("cooldown after fetch error = %d, want 0", left)
	}

	// A retry at the same instant is allowed through and recovers.
	f.remote.snapErr = nil
	f.remote.snapResp = quota.SnapshotResult{
		Providers: []quota.ProviderSnapshot{quotaTestProvider("dev-1", 55)},
	}
	retry, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("retry after error: %v", err)
	}
	if retry.Cached || !retry.Fresh || retry.FetchError != "" || retry.Providers[0].Windows[0].UsedPercent != 55 {
		t.Fatalf("retry response = %+v", retry)
	}
	if f.remote.calls != 3 || f.broadcast.countKind(protocol.EventQuotaChanged) != 2 {
		t.Fatalf("retry calls=%d broadcasts=%d", f.remote.calls, f.broadcast.countKind(protocol.EventQuotaChanged))
	}

	// Without any cached snapshot the upstream error is returned.
	cold := newQuotaCoordFixture(t)
	cold.remote = &fakeQuotaRemote{snapErr: errors.New("upstream down")}
	if _, err := cold.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true}); err == nil || !strings.Contains(err.Error(), "upstream down") {
		t.Fatalf("cold error = %v, want upstream down", err)
	}
	if cold.broadcast.countKind(protocol.EventQuotaChanged) != 0 {
		t.Fatalf("cold error broadcasts = %d", cold.broadcast.countKind(protocol.EventQuotaChanged))
	}

	// A missing remote bridge returns an error and clears the cooldown.
	noBridge := newQuotaCoordFixture(t)
	noBridge.remote = nil
	if _, err := noBridge.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true}); err == nil {
		t.Fatal("expected nil remote bridge error")
	}
	if left := noBridge.coord.cooldownLeft("dev-server", noBridge.clock.Now()); left != 0 {
		t.Fatalf("cooldown after nil bridge error = %d, want 0", left)
	}
}

func TestQuotaSnapshotMergesStaleFallbackOnSuccess(t *testing.T) {
	f := newQuotaCoordFixture(t)
	ctx := context.Background()

	oldProvider := quotaTestProvider("p1", 20)
	f.remote.snapResp = quota.SnapshotResult{Providers: []quota.ProviderSnapshot{oldProvider}}
	if _, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true}); err != nil {
		t.Fatalf("initial remote snapshot: %v", err)
	}

	f.clock.Advance(6 * time.Second)
	f.remote.snapResp = quota.SnapshotResult{
		Providers: []quota.ProviderSnapshot{
			{ID: "p1", Kind: quota.KindNewAPI, Name: "p1", Status: quota.StatusError, Error: "429 rate limited"},
			quotaTestProvider("p2", 30),
		},
	}
	resp, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("merged remote snapshot: %v", err)
	}
	if resp.Cached || !resp.Fresh || resp.FetchError != "" || resp.CooldownSeconds != 0 {
		t.Fatalf("merged flags = %+v", resp)
	}
	if len(resp.Providers) != 2 {
		t.Fatalf("merged providers = %+v", resp.Providers)
	}
	var p1, p2 quota.ProviderSnapshot
	for _, prov := range resp.Providers {
		switch prov.ID {
		case "p1":
			p1 = prov
		case "p2":
			p2 = prov
		}
	}
	if !p1.Stale || p1.Status != quota.StatusError || len(p1.Windows) != 1 || p1.Windows[0].UsedPercent != 20 {
		t.Fatalf("merged p1 = %+v, want stale fallback windows preserved", p1)
	}
	if p2.Status != quota.StatusOK || len(p2.Windows) != 1 || p2.Windows[0].UsedPercent != 30 {
		t.Fatalf("merged p2 = %+v", p2)
	}
	if !resp.PeakKnown || resp.PeakPercent != 30 {
		t.Fatalf("merged peak = %v/%v, want 30/true", resp.PeakPercent, resp.PeakKnown)
	}
	// The merged result is written to the cache.
	cached, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{CachedOnly: true})
	if err != nil {
		t.Fatalf("cached merged snapshot: %v", err)
	}
	if !cached.Cached || len(cached.Providers) != 2 {
		t.Fatalf("cached merged = %+v", cached)
	}
}

func TestQuotaSnapshotDirectPassthrough(t *testing.T) {
	f := newQuotaCoordFixture(t)
	f.setLocal(70)
	ctx := context.Background()
	custom := []quota.CustomSource{{
		ID:       "legacy-1",
		Name:     "Legacy Relay",
		Protocol: quota.KindNewAPI,
		BaseURL:  "https://api.example.com",
		Secret:   "legacy-secret",
	}}

	resp, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{Custom: custom, Force: true})
	if err != nil {
		t.Fatalf("legacy direct snapshot: %v", err)
	}
	if resp.Cached || !resp.Fresh || resp.CooldownSeconds != 0 || resp.Host != "" {
		t.Fatalf("direct flags = %+v", resp)
	}
	if !reflect.DeepEqual(resp.Hosts, []string{""}) || len(resp.Sources) != 0 {
		t.Fatalf("direct hosts/sources = %v/%+v", resp.Hosts, resp.Sources)
	}
	if f.fetchCount() != 1 || !f.lastFetchForce() || !reflect.DeepEqual(f.lastFetchCustom(), custom) {
		t.Fatalf("direct fetch = count %d force %v custom %+v", f.fetchCount(), f.lastFetchForce(), f.lastFetchCustom())
	}
	if f.broadcast.countKind(protocol.EventQuotaChanged) != 0 {
		t.Fatalf("direct broadcast count = %d", f.broadcast.countKind(protocol.EventQuotaChanged))
	}
	if keys := f.cache.Keys(quotaCacheTable); len(keys) != 0 {
		t.Fatalf("direct cache keys = %v", keys)
	}

	// direct wins even when a host is set, forwards to the local service, and
	// never participates in the host cooldown or cache.
	f.remote.snapResp = quota.SnapshotResult{Providers: []quota.ProviderSnapshot{quotaTestProvider("remote-1", 30)}}
	directHost, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Direct: true, Force: true})
	if err != nil {
		t.Fatalf("direct host snapshot: %v", err)
	}
	if directHost.Host != "dev-server" || !reflect.DeepEqual(directHost.Hosts, []string{"dev-server"}) {
		t.Fatalf("direct host response = %+v", directHost)
	}
	if f.fetchCount() != 2 || f.remote.calls != 0 || len(f.cache.Keys(quotaCacheTable)) != 0 {
		t.Fatalf("direct host fetch=%d remoteCalls=%d cacheKeys=%v", f.fetchCount(), f.remote.calls, f.cache.Keys(quotaCacheTable))
	}
	if _, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Direct: true, Force: true}); err != nil {
		t.Fatalf("second direct host snapshot: %v", err)
	}
	if f.fetchCount() != 3 {
		t.Fatalf("direct force was throttled: fetches=%d", f.fetchCount())
	}
	if f.coord.cooldownLeft("dev-server", f.clock.Now()) != 0 {
		t.Fatalf("direct set a cooldown")
	}

	// cached_only suppresses the legacy direct shortcut and serves the daemon
	// cache instead.
	legacy := newQuotaCoordFixture(t)
	legacy.setLocal(15)
	if _, err := legacy.coord.snapshot(ctx, "", quotaSnapshotParams{}); err != nil {
		t.Fatalf("seed legacy cache: %v", err)
	}
	cached, err := legacy.coord.snapshot(ctx, "", quotaSnapshotParams{Custom: custom, CachedOnly: true})
	if err != nil {
		t.Fatalf("cached_only with custom: %v", err)
	}
	if !cached.Cached || !cached.Fresh || len(cached.Providers) != 1 {
		t.Fatalf("cached_only with custom = %+v", cached)
	}
	if legacy.fetchCount() != 1 {
		t.Fatalf("cached_only with custom fetched: %d", legacy.fetchCount())
	}
}

func TestQuotaSnapshotHostsAndStoredCustomMerge(t *testing.T) {
	f := newQuotaCoordFixture(t)
	f.setLocal(33)
	ctx := protocol.WithCaller(context.Background(), localCaller())

	if err := f.projects.Add(projects.Project{ID: "p-local", Name: "Local", Path: "/tmp/local"}); err != nil {
		t.Fatalf("add local project: %v", err)
	}
	if err := f.projects.Add(projects.Project{ID: "p-remote", Name: "Remote", Path: "/tmp/remote", Remote: "proj-host"}); err != nil {
		t.Fatalf("add remote project: %v", err)
	}
	if err := f.projects.Add(projects.Project{ID: "p-remote-2", Name: "Remote 2", Path: "/tmp/remote2", Remote: "proj-host"}); err != nil {
		t.Fatalf("add duplicate remote project: %v", err)
	}
	l1, err := f.store.Save(quota.CustomSource{Name: "Local Relay", Protocol: quota.KindNewAPI, BaseURL: "https://local.example.com"}, "local-secret-l1", false)
	if err != nil {
		t.Fatalf("save local source: %v", err)
	}
	r1, err := f.store.Save(quota.CustomSource{Name: "Remote Relay", Protocol: quota.KindNewAPI, BaseURL: "https://remote.example.com", RemoteHost: "dev-server"}, "remote-secret-r1", false)
	if err != nil {
		t.Fatalf("save remote source: %v", err)
	}
	if _, err := f.store.Save(quota.CustomSource{Name: "Other Relay", Protocol: quota.KindNewAPI, BaseURL: "https://other.example.com", RemoteHost: "other-host"}, "other-secret-o1", false); err != nil {
		t.Fatalf("save other source: %v", err)
	}
	f.remote.status = map[string]any{
		"ghost":   map[string]any{"host": "ghost-host", "connected": true},
		"down":    map[string]any{"host": "down-host", "connected": false},
		"keyonly": map[string]any{"connected": true},
	}

	explicit := []quota.CustomSource{
		{
			ID:       l1.ID,
			Name:     "Local Relay Updated",
			Protocol: quota.KindNewAPI,
			BaseURL:  "https://override.example.com",
			Secret:   "explicit-secret-l1",
		},
		{
			ID:       "unsaved-1",
			Name:     "Unsaved Relay",
			Protocol: quota.KindNewAPI,
			BaseURL:  "https://unsaved.example.com",
			Secret:   "unsaved-secret",
		},
	}
	resp, err := f.coord.snapshot(ctx, "", quotaSnapshotParams{Custom: explicit, UseStoredCustom: true, Force: true})
	if err != nil {
		t.Fatalf("merged local snapshot: %v", err)
	}
	wantHosts := []string{"", "dev-server", "ghost-host", "keyonly", "other-host", "proj-host"}
	if !reflect.DeepEqual(resp.Hosts, wantHosts) {
		t.Fatalf("hosts = %v, want %v", resp.Hosts, wantHosts)
	}
	wantCustom := []quota.CustomSource{
		{ID: l1.ID, Name: "Local Relay Updated", Protocol: quota.KindNewAPI, BaseURL: "https://override.example.com", Secret: "explicit-secret-l1"},
		{ID: "unsaved-1", Name: "Unsaved Relay", Protocol: quota.KindNewAPI, BaseURL: "https://unsaved.example.com", Secret: "unsaved-secret"},
	}
	if got := f.lastFetchCustom(); !reflect.DeepEqual(got, wantCustom) {
		t.Fatalf("effective custom = %+v, want %+v", got, wantCustom)
	}
	if len(resp.Sources) != 4 {
		t.Fatalf("source views = %+v, want stored + explicit merge", resp.Sources)
	}
	if resp.Sources[0].ID != l1.ID || resp.Sources[0].Name != "Local Relay Updated" || resp.Sources[0].BaseURL != "https://override.example.com" {
		t.Fatalf("overridden source view = %+v", resp.Sources[0])
	}
	if resp.Sources[1].ID != r1.ID || resp.Sources[3].ID != "unsaved-1" {
		t.Fatalf("source view order = %+v", resp.Sources)
	}
	for _, view := range resp.Sources {
		if !view.HasSecret {
			t.Fatalf("source view missing has_secret: %+v", view)
		}
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	for _, secret := range []string{"local-secret-l1", "remote-secret-r1", "explicit-secret-l1", "unsaved-secret"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("snapshot response leaked secret %q", secret)
		}
	}

	// Explicit custom sources on a remote host without use_stored_custom do not
	// merge stored sources.
	expRemote := []quota.CustomSource{{
		ID: "explicit-remote", Name: "Explicit Remote", Protocol: quota.KindNewAPI,
		BaseURL: "https://explicit.example.com", Secret: "explicit-remote-secret",
	}}
	f.remote.snapResp = quota.SnapshotResult{Providers: []quota.ProviderSnapshot{quotaTestProvider("remote-1", 45)}}
	remoteResp, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{Custom: expRemote, Force: true})
	if err != nil {
		t.Fatalf("explicit remote snapshot: %v", err)
	}
	if remoteResp.Host != "dev-server" || remoteResp.Cached || !remoteResp.Fresh {
		t.Fatalf("explicit remote response = %+v", remoteResp)
	}
	if f.remote.calls != 1 || !reflect.DeepEqual(f.remote.lastCustom, expRemote) {
		t.Fatalf("explicit remote forward = calls %d custom %+v", f.remote.calls, f.remote.lastCustom)
	}

	// With use_stored_custom, only sources scoped to the requested host are
	// merged; the stored secret is forwarded to the remote bridge.
	f.clock.Advance(6 * time.Second)
	f.remote.snapResp = quota.SnapshotResult{Providers: []quota.ProviderSnapshot{quotaTestProvider("remote-1", 50)}}
	storedResp, err := f.coord.snapshot(ctx, "dev-server", quotaSnapshotParams{UseStoredCustom: true, Force: true})
	if err != nil {
		t.Fatalf("stored remote snapshot: %v", err)
	}
	wantRemoteStored := []quota.CustomSource{{
		ID: r1.ID, Name: "Remote Relay", Protocol: quota.KindNewAPI,
		BaseURL: "https://remote.example.com", RemoteHost: "dev-server", Secret: "remote-secret-r1",
	}}
	if f.remote.calls != 2 || !reflect.DeepEqual(f.remote.lastCustom, wantRemoteStored) {
		t.Fatalf("stored remote forward = calls %d custom %+v", f.remote.calls, f.remote.lastCustom)
	}
	if storedResp.Host != "dev-server" || !reflect.DeepEqual(storedResp.Hosts, wantHosts) {
		t.Fatalf("stored remote hosts = %+v", storedResp)
	}
	encodedRemote, _ := json.Marshal(storedResp)
	if strings.Contains(string(encodedRemote), "remote-secret-r1") {
		t.Fatalf("remote snapshot response leaked stored secret")
	}
}

func TestQuotaSnapshotSourcesVisibilityByCaller(t *testing.T) {
	f := newQuotaCoordFixture(t)
	f.setLocal(30)
	localCtx := protocol.WithCaller(context.Background(), localCaller())
	optionalCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerOptionalToken})
	pairedCtx := protocol.WithCaller(context.Background(), pairedCaller("dev-1", protocol.ScopeQuotaRead))

	l1, err := f.store.Save(quota.CustomSource{Name: "Local Relay", Protocol: quota.KindNewAPI, BaseURL: "https://local.example.com"}, "local-secret", false)
	if err != nil {
		t.Fatalf("save local source: %v", err)
	}
	if _, err := f.store.Save(quota.CustomSource{Name: "Remote Relay", Protocol: quota.KindNewAPI, BaseURL: "https://remote.example.com", RemoteHost: "dev-server"}, "remote-secret", false); err != nil {
		t.Fatalf("save remote source: %v", err)
	}
	if _, err := f.store.Save(quota.CustomSource{Name: "Other Relay", Protocol: quota.KindNewAPI, BaseURL: "https://other.example.com", RemoteHost: "other-host"}, "other-secret", false); err != nil {
		t.Fatalf("save other source: %v", err)
	}

	// Local callers see every stored source view plus explicit overrides, never
	// secrets. With no explicit sources the stored local source is merged into
	// the fetch.
	localResp, err := f.coord.snapshot(localCtx, "", quotaSnapshotParams{Force: true})
	if err != nil {
		t.Fatalf("local snapshot: %v", err)
	}
	if len(localResp.Sources) != 3 {
		t.Fatalf("local source views = %+v", localResp.Sources)
	}
	for _, view := range localResp.Sources {
		if !view.HasSecret {
			t.Fatalf("local source view missing has_secret: %+v", view)
		}
	}
	if got := f.lastFetchCustom(); len(got) != 1 || got[0].ID != l1.ID || got[0].Secret != "local-secret" {
		t.Fatalf("default stored merge = %+v", got)
	}
	encoded, _ := json.Marshal(localResp)
	for _, secret := range []string{"local-secret", "remote-secret", "other-secret"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("local snapshot leaked secret %q", secret)
		}
	}

	// Optional-token callers see the same source views from cache.
	optionalResp, err := f.coord.snapshot(optionalCtx, "", quotaSnapshotParams{CachedOnly: true})
	if err != nil {
		t.Fatalf("optional snapshot: %v", err)
	}
	if len(optionalResp.Sources) != 3 || !optionalResp.Cached || !optionalResp.Fresh {
		t.Fatalf("optional snapshot = %+v", optionalResp)
	}

	// Paired devices receive an empty sources slice, never host credentials.
	pairedResp, err := f.coord.snapshot(pairedCtx, "", quotaSnapshotParams{CachedOnly: true})
	if err != nil {
		t.Fatalf("paired snapshot: %v", err)
	}
	if len(pairedResp.Sources) != 0 || pairedResp.Sources == nil {
		t.Fatalf("paired source views = %#v, want non-nil empty", pairedResp.Sources)
	}
	if len(pairedResp.Providers) != 1 {
		t.Fatalf("paired providers = %+v", pairedResp.Providers)
	}

	// Explicit sources are still visible to local callers (with override) and
	// remain secret-free.
	override := []quota.CustomSource{{
		ID: l1.ID, Name: "Local Override", Protocol: quota.KindNewAPI,
		BaseURL: "https://override.example.com", Secret: "explicit-secret",
	}, {
		ID: "new-source", Name: "New Source", Protocol: quota.KindNewAPI,
		BaseURL: "https://new.example.com", Secret: "new-secret",
	}}
	overrideResp, err := f.coord.snapshot(localCtx, "", quotaSnapshotParams{Custom: override, CachedOnly: true})
	if err != nil {
		t.Fatalf("local override snapshot: %v", err)
	}
	if len(overrideResp.Sources) != 4 {
		t.Fatalf("override source views = %+v", overrideResp.Sources)
	}
	if overrideResp.Sources[0].Name != "Local Override" || overrideResp.Sources[3].ID != "new-source" || !overrideResp.Sources[3].HasSecret {
		t.Fatalf("override source order = %+v", overrideResp.Sources)
	}
	encodedOverride, _ := json.Marshal(overrideResp)
	if strings.Contains(string(encodedOverride), "explicit-secret") || strings.Contains(string(encodedOverride), "new-secret") {
		t.Fatalf("override snapshot leaked explicit secret")
	}

	// Paired callers still get stored sources merged and fetched server-side
	// once the cache expires, while sources stay hidden.
	f.clock.Advance(6 * time.Minute)
	pairedFetch, err := f.coord.snapshot(pairedCtx, "", quotaSnapshotParams{})
	if err != nil {
		t.Fatalf("paired refresh: %v", err)
	}
	if pairedFetch.Cached || !pairedFetch.Fresh || len(pairedFetch.Sources) != 0 {
		t.Fatalf("paired refresh = %+v", pairedFetch)
	}
	if got := f.lastFetchCustom(); len(got) != 1 || got[0].ID != l1.ID || got[0].Secret != "local-secret" {
		t.Fatalf("paired refresh stored merge = %+v", got)
	}
	if f.fetchCount() != 2 {
		t.Fatalf("paired refresh fetch count = %d, want 2", f.fetchCount())
	}
}

func TestQuotaSourcesSaveDeleteCooldownCacheAndBroadcast(t *testing.T) {
	f := newQuotaCoordFixture(t)
	now := f.clock.Now()

	saved, err := f.coord.saveSource(quota.CustomSource{
		Name:       "Team Relay",
		Protocol:   quota.KindNewAPI,
		BaseURL:    "https://api.example.com",
		RemoteHost: "dev-server",
	}, "secret-one", false)
	if err != nil {
		t.Fatalf("save source: %v", err)
	}
	if saved.ID == "" || saved.Secret != "" {
		t.Fatalf("saved source = %+v", saved)
	}
	if got := f.store.Secret(saved.ID); got != "secret-one" {
		t.Fatalf("stored secret = %q", got)
	}
	if count := f.broadcast.countKind(protocol.EventQuotaChanged); count != 1 {
		t.Fatalf("save broadcasts = %d, want 1", count)
	}
	if got := f.broadcast.snapshot()[0]; !reflect.DeepEqual(got.Payload, map[string]any{"host": "dev-server", "reason": "source_saved"}) {
		t.Fatalf("save broadcast payload = %+v", got.Payload)
	}

	// Saving clears the cooldown only for the saved host, leaving other hosts
	// untouched.
	f.coord.claimForce("dev-server", now)
	f.coord.claimForce("other-host", now)
	if f.coord.cooldownLeft("dev-server", now) == 0 {
		t.Fatal("sanity: dev-server cooldown should be active")
	}
	if _, err := f.coord.saveSource(quota.CustomSource{
		ID:         saved.ID,
		Name:       "Team Relay",
		Protocol:   quota.KindNewAPI,
		BaseURL:    "https://api.example.com",
		RemoteHost: "other-host",
	}, "", false); err != nil {
		t.Fatalf("move source: %v", err)
	}
	if f.coord.cooldownLeft("dev-server", now) != 0 || f.coord.cooldownLeft("other-host", now) != 0 {
		t.Fatalf("move cooldowns: dev-server=%d other-host=%d, want both 0", f.coord.cooldownLeft("dev-server", now), f.coord.cooldownLeft("other-host", now))
	}
	if got := f.store.Secret(saved.ID); got != "secret-one" {
		t.Fatalf("secret after move = %q, want preserved", got)
	}
	events := f.broadcast.snapshot()
	if len(events) != 2 || !reflect.DeepEqual(events[1].Payload, map[string]any{"host": "other-host", "reason": "source_saved"}) {
		t.Fatalf("move broadcasts = %+v", events)
	}

	// Delete purges the source's cached providers from every host snapshot,
	// drops empty snapshots, clears all cooldowns, and broadcasts.
	del := newQuotaCoordFixture(t)
	target, err := del.coord.saveSource(quota.CustomSource{
		Name:       "Delete Me",
		Protocol:   quota.KindNewAPI,
		BaseURL:    "https://delete.example.com",
		RemoteHost: "dev-server",
	}, "secret-del", false)
	if err != nil {
		t.Fatalf("save delete target: %v", err)
	}
	putSnap := func(host string, providers ...quota.ProviderSnapshot) {
		raw, err := json.Marshal(quota.SnapshotResult{Host: host, Providers: providers})
		if err != nil {
			t.Fatalf("marshal snapshot %q: %v", host, err)
		}
		del.cache.Put(quotaCacheTable, host, string(raw))
	}
	customProvider := quota.ProviderSnapshot{
		ID:       "custom-" + target.ID,
		Kind:     quota.KindNewAPI,
		Name:     "Delete Me",
		Status:   quota.StatusOK,
		CustomID: target.ID,
	}
	putSnap("", quotaTestProvider("local-keep", 10), customProvider)
	putSnap("dev-server", customProvider)
	putSnap("keep-host", quotaTestProvider("keep", 10))
	del.cache.Put(quotaCacheTable, "invalid-json", "{not json")
	del.coord.claimForce("dev-server", del.clock.Now())
	del.coord.claimForce("keep-host", del.clock.Now())
	del.coord.claimForce("", del.clock.Now())

	if err := del.coord.deleteSource(target.ID); err != nil {
		t.Fatalf("delete source: %v", err)
	}
	if del.store.Secret(target.ID) != "" {
		t.Fatalf("secret not deleted")
	}
	list, err := del.store.List()
	if err != nil {
		t.Fatalf("list after delete: %v", err)
	}
	for _, src := range list {
		if src.ID == target.ID {
			t.Fatalf("source still listed after delete: %+v", src)
		}
	}
	wantKeys := []string{"", "invalid-json", "keep-host"}
	if keys := del.cache.Keys(quotaCacheTable); !reflect.DeepEqual(keys, wantKeys) {
		t.Fatalf("cache keys after delete = %v, want %v", keys, wantKeys)
	}
	rawLocal, ok := del.cache.Get(quotaCacheTable, "")
	if !ok {
		t.Fatal("local cache entry was dropped; expected remaining provider")
	}
	var localSnap quota.SnapshotResult
	if err := json.Unmarshal([]byte(rawLocal), &localSnap); err != nil {
		t.Fatalf("decode local cache: %v", err)
	}
	if len(localSnap.Providers) != 1 || localSnap.Providers[0].ID != "local-keep" {
		t.Fatalf("local cache providers after delete = %+v", localSnap.Providers)
	}
	if _, ok := del.cache.Get(quotaCacheTable, "dev-server"); ok {
		t.Fatal("empty host cache entry should have been deleted")
	}
	if got := del.coord.cooldownLeft("dev-server", del.clock.Now()); got != 0 {
		t.Fatalf("dev-server cooldown after delete = %d", got)
	}
	if got := del.coord.cooldownLeft("keep-host", del.clock.Now()); got != 0 {
		t.Fatalf("keep-host cooldown after delete = %d", got)
	}
	if got := del.coord.cooldownLeft("", del.clock.Now()); got != 0 {
		t.Fatalf("local cooldown after delete = %d", got)
	}
	delEvents := del.broadcast.snapshot()
	if len(delEvents) != 2 {
		t.Fatalf("delete broadcasts = %+v", delEvents)
	}
	if !reflect.DeepEqual(delEvents[1].Payload, map[string]any{"host": "dev-server", "reason": "source_deleted"}) {
		t.Fatalf("delete broadcast payload = %+v", delEvents[1].Payload)
	}
}

func TestQuotaCoordinatorConcurrentForceSingleFetch(t *testing.T) {
	f := newQuotaCoordFixture(t)
	f.setLocal(35)
	f.mu.Lock()
	f.fetchDelay = 40 * time.Millisecond
	f.mu.Unlock()

	const callers = 8
	var wg sync.WaitGroup
	responses := make([]quotaSnapshotResponse, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			responses[i], errs[i] = f.coord.snapshot(context.Background(), "", quotaSnapshotParams{Force: true})
		}(i)
	}
	wg.Wait()

	for i := range responses {
		if errs[i] != nil {
			t.Fatalf("caller %d error: %v", i, errs[i])
		}
	}
	if got := f.fetchCount(); got != 1 {
		t.Fatalf("concurrent forced refresh fetched %d times, want 1", got)
	}
	if got := f.broadcast.countKind(protocol.EventQuotaChanged); got != 1 {
		t.Fatalf("concurrent forced refresh broadcasts = %d, want 1", got)
	}
	freshResponses, throttled := 0, 0
	for _, resp := range responses {
		if !resp.Cached && resp.Fresh {
			freshResponses++
		}
		if resp.CooldownSeconds > 0 {
			throttled++
		}
	}
	if freshResponses != 1 || throttled != callers-1 {
		t.Fatalf("concurrent responses fresh=%d throttled=%d, want 1/%d", freshResponses, throttled, callers-1)
	}
}

func TestQuotaRPCMetadataAndEventPolicy(t *testing.T) {
	reg, _ := newQuotaRPCTestRegistry(t, quota.NewService(), quota.StoreIn(t.TempDir()), nil)

	snapMeta, ok := reg.MethodMeta(protocol.MethodQuotaSnapshot)
	if !ok {
		t.Fatalf("quota.snapshot metadata missing")
	}
	if snapMeta.LocalOnly || snapMeta.Public || snapMeta.Mutating || !snapMeta.Idempotent ||
		!reflect.DeepEqual(snapMeta.RequiredScopes, []string{protocol.ScopeQuotaRead}) {
		t.Fatalf("quota.snapshot metadata = %+v", snapMeta)
	}
	localOnly := []struct {
		method     string
		mutating   bool
		idempotent bool
	}{
		{protocol.MethodQuotaTest, true, false},
		{protocol.MethodQuotaSourcesList, false, true},
		{protocol.MethodQuotaSourcesSave, true, false},
		{protocol.MethodQuotaSourcesDelete, true, false},
	}
	for _, tc := range localOnly {
		meta, ok := reg.MethodMeta(tc.method)
		if !ok {
			t.Fatalf("%s metadata missing", tc.method)
		}
		if !meta.LocalOnly || meta.Public || len(meta.RequiredScopes) != 0 || meta.Mutating != tc.mutating || meta.Idempotent != tc.idempotent {
			t.Fatalf("%s metadata = %+v", tc.method, meta)
		}
	}

	if !slices.Contains(systemapi.Events, protocol.EventQuotaChanged) {
		t.Fatalf("systemapi.Events missing %q", protocol.EventQuotaChanged)
	}
	policy := protocol.EventPolicy(protocol.EventQuotaChanged)
	if !policy.Known || policy.LocalOnly || policy.DeviceScoped || policy.RequiredScope != protocol.ScopeQuotaRead {
		t.Fatalf("quota.changed policy = %+v", policy)
	}

	payload := json.RawMessage(`{"host":"dev-server","reason":"refreshed"}`)
	reader := pairedCaller("dev-2", protocol.ScopeQuotaRead)
	chatOnly := pairedCaller("dev-2", protocol.ScopeChatRead)
	cases := []struct {
		name   string
		caller *protocol.CallerContext
		want   bool
	}{
		{"local", localCaller(), true},
		{"optional token", &protocol.CallerContext{Kind: protocol.CallerOptionalToken}, true},
		{"paired with quota:read", reader, true},
		{"paired without scopes", pairedCaller("dev-2"), false},
		{"paired chat only", chatOnly, false},
		{"nil caller", nil, false},
	}
	for _, tc := range cases {
		if got := protocol.EventVisibleTo(tc.caller, protocol.EventQuotaChanged, payload); got != tc.want {
			t.Fatalf("%s visible = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestQuotaChangedBroadcastVisibility(t *testing.T) {
	h := newEventTestHandler("inst-quota")
	f := newQuotaCoordFixture(t)
	f.setLocal(42)
	f.coord.broadcast = h.broadcast

	if _, err := f.coord.snapshot(context.Background(), "", quotaSnapshotParams{Force: true}); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(h.evRing) != 1 {
		t.Fatalf("event ring = %d entries, want 1", len(h.evRing))
	}
	var ringEv protocol.Event
	if err := json.Unmarshal(h.evRing[0].body, &ringEv); err != nil {
		t.Fatalf("decode ring event: %v", err)
	}
	if ringEv.Type != protocol.EventQuotaChanged {
		t.Fatalf("ring event type = %q, want %q", ringEv.Type, protocol.EventQuotaChanged)
	}
	var ringPayload map[string]any
	if err := json.Unmarshal(ringEv.Payload, &ringPayload); err != nil {
		t.Fatalf("decode ring payload: %v", err)
	}
	if !reflect.DeepEqual(ringPayload, map[string]any{"host": "", "reason": "refreshed"}) {
		t.Fatalf("ring payload = %#v", ringPayload)
	}

	const params = `{"instance_id":"inst-quota","since_seq":0,"kinds":["quota.changed"]}`
	readers := []struct {
		name   string
		caller *protocol.CallerContext
		want   int
	}{
		{"local", localCaller(), 1},
		{"optional token", &protocol.CallerContext{Kind: protocol.CallerOptionalToken}, 1},
		{"paired with quota:read", pairedCaller("dev-1", protocol.ScopeQuotaRead), 1},
		{"paired without scope", pairedCaller("dev-1"), 0},
		{"paired chat only", pairedCaller("dev-2", protocol.ScopeChatRead), 0},
	}
	for _, tc := range readers {
		res := pollEventsForTest(t, h, tc.caller, params)
		if res.ResyncRequired {
			t.Fatalf("%s resync: %+v", tc.name, res)
		}
		if len(res.Events) != tc.want {
			t.Fatalf("%s events = %d, want %d", tc.name, len(res.Events), tc.want)
		}
		if tc.want == 1 {
			var ev protocol.Event
			if err := json.Unmarshal(res.Events[0], &ev); err != nil {
				t.Fatalf("%s decode event: %v", tc.name, err)
			}
			if ev.Type != protocol.EventQuotaChanged {
				t.Fatalf("%s event type = %q", tc.name, ev.Type)
			}
			var got map[string]any
			if err := json.Unmarshal(ev.Payload, &got); err != nil {
				t.Fatalf("%s decode payload: %v", tc.name, err)
			}
			if !reflect.DeepEqual(got, map[string]any{"host": "", "reason": "refreshed"}) {
				t.Fatalf("%s payload = %#v", tc.name, got)
			}
		}
	}

	// Removing quota:read from the same paired device hides the event.
	removed := pollEventsForTest(t, h, pairedCaller("dev-1"), params)
	if len(removed.Events) != 0 {
		t.Fatalf("scope-removed device received %d events, want 0", len(removed.Events))
	}
}
