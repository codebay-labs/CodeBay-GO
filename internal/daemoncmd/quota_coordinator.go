package daemoncmd

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

const (
	// quotaCacheTable is the remote-cache table shared with older quota
	// readers and in-process caches. Keys are host names ("" for local).
	quotaCacheTable = "quota_snap_v4"
	// quotaForceCooldown throttles forced refreshes per host so repeated taps
	// cannot fan out into provider requests or SSH round trips.
	quotaForceCooldown = 5 * time.Second
)

type quotaSnapshotParams struct {
	Host            string               `json:"host,omitempty"`
	Custom          []quota.CustomSource `json:"custom,omitempty"`
	Force           bool                 `json:"force,omitempty"`
	CachedOnly      bool                 `json:"cached_only,omitempty"`
	UseStoredCustom bool                 `json:"use_stored_custom,omitempty"`
	Direct          bool                 `json:"direct,omitempty"`
}

// quotaSnapshotResponse is the single authoritative quota response returned by
// the daemon, the desktop app, and the HTTP bridge.
type quotaSnapshotResponse struct {
	Host            string                   `json:"host"`
	Hosts           []string                 `json:"hosts"`
	UpdatedAt       int64                    `json:"updated_at"`
	Providers       []quota.ProviderSnapshot `json:"providers"`
	Sources         []quotaSourceView        `json:"sources"`
	PeakPercent     float64                  `json:"peak_percent"`
	PeakKnown       bool                     `json:"peak_known"`
	Cached          bool                     `json:"cached"`
	Fresh           bool                     `json:"fresh"`
	CooldownSeconds int                      `json:"cooldown_seconds"`
	FetchError      string                   `json:"fetch_error"`
}

// quotaCoordinator is the daemon-owned single source of truth for quota
// snapshots: it merges stored and explicit custom sources, owns the snapshot
// cache and per-host force cooldown, and broadcasts quota.changed after
// refreshes or source mutations. The mutex only guards the cooldown map; it is
// never held across network or SSH I/O.
type quotaCoordinator struct {
	svc       *quota.Service
	store     *quota.Store
	cache     *remotecache.Store
	settings  *settings.Store
	projects  *projects.Store
	remoteFn  func() quotaRemoteBridge
	broadcast func(kind string, payload any)
	nowFn     func() time.Time
	cooldown  time.Duration

	// fetchLocal is an optional test hook; when nil the coordinator calls the
	// real quota.Service.
	fetchLocal func(ctx context.Context, custom []quota.CustomSource, force bool) quota.SnapshotResult

	mu      sync.Mutex
	forceAt map[string]time.Time
	// ownsCache records whether this coordinator is responsible for closing
	// the shared remote cache. The daemon handler owns the cache and clears
	// this flag after handing it over; standalone test fixtures keep it true.
	ownsCache bool
	closed    bool
}

func newQuotaCoordinator(
	svc *quota.Service,
	store *quota.Store,
	cache *remotecache.Store,
	settingsStore *settings.Store,
	projectsStore *projects.Store,
	remoteFn func() quotaRemoteBridge,
	broadcast func(kind string, payload any),
	nowFn func() time.Time,
) *quotaCoordinator {
	if svc == nil {
		svc = quota.NewService()
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &quotaCoordinator{
		svc:       svc,
		store:     store,
		cache:     cache,
		settings:  settingsStore,
		projects:  projectsStore,
		remoteFn:  remoteFn,
		broadcast: broadcast,
		nowFn:     nowFn,
		cooldown:  quotaForceCooldown,
		forceAt:   map[string]time.Time{},
		ownsCache: true,
	}
}

// releaseCacheOwnership marks the shared cache as owned by the caller, so
// Close only stops coordinator activity and leaves closing the store to the
// host. It is safe to call before any concurrent Close.
func (c *quotaCoordinator) releaseCacheOwnership() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.ownsCache = false
	c.mu.Unlock()
}

// Close stops quota activity and, when the coordinator owns the cache, closes
// it. It is idempotent.
func (c *quotaCoordinator) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	ownsCache := c.ownsCache
	c.mu.Unlock()
	if ownsCache && c.cache != nil {
		return c.cache.Close()
	}
	return nil
}

func (c *quotaCoordinator) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *quotaCoordinator) remoteBridge() quotaRemoteBridge {
	if c.remoteFn == nil {
		return nil
	}
	return c.remoteFn()
}

func (c *quotaCoordinator) localSnapshot(ctx context.Context, custom []quota.CustomSource, force bool) quota.SnapshotResult {
	if c.fetchLocal != nil {
		return c.fetchLocal(ctx, custom, force)
	}
	return c.svc.Snapshot(ctx, custom, force)
}

func (c *quotaCoordinator) emit(payload map[string]any) {
	if c.broadcast != nil {
		c.broadcast(protocol.EventQuotaChanged, payload)
	}
}

func cooldownSeconds(rem time.Duration) int {
	sec := int(math.Ceil(rem.Seconds()))
	if sec < 1 {
		return 1
	}
	return sec
}

func (c *quotaCoordinator) cooldownLeft(host string, now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cooldownRemainingLocked(host, now)
}

func (c *quotaCoordinator) cooldownRemainingLocked(host string, now time.Time) int {
	last, ok := c.forceAt[host]
	if !ok {
		return 0
	}
	rem := c.cooldown - now.Sub(last)
	if rem <= 0 {
		return 0
	}
	return cooldownSeconds(rem)
}

// claimForce atomically checks the per-host cooldown and records the refresh
// attempt when the window has elapsed. It returns the remaining cooldown and
// false while the cooldown is still active.
func (c *quotaCoordinator) claimForce(host string, now time.Time) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if rem := c.cooldownRemainingLocked(host, now); rem > 0 {
		return rem, false
	}
	if c.forceAt == nil {
		c.forceAt = map[string]time.Time{}
	}
	c.forceAt[host] = now
	return 0, true
}

func (c *quotaCoordinator) clearCooldown(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.forceAt, host)
}

func (c *quotaCoordinator) clearAllCooldowns() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.forceAt)
}

func (c *quotaCoordinator) loadCached(host string) (quota.SnapshotResult, bool) {
	if c.cache == nil {
		return quota.SnapshotResult{}, false
	}
	raw, ok := c.cache.Get(quotaCacheTable, host)
	if !ok || strings.TrimSpace(raw) == "" {
		return quota.SnapshotResult{}, false
	}
	var snap quota.SnapshotResult
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return quota.SnapshotResult{}, false
	}
	if len(snap.Providers) == 0 {
		return quota.SnapshotResult{}, false
	}
	snap.Host = host
	return snap, true
}

func (c *quotaCoordinator) saveCached(host string, snap quota.SnapshotResult) {
	if c.cache == nil {
		return
	}
	snap.Host = host
	raw, err := json.Marshal(snap)
	if err != nil {
		return
	}
	c.cache.Put(quotaCacheTable, host, string(raw))
}

// quotaRemoteStatus is implemented by the SSH bridge: Status reports every
// known remote host with its connection state. It is matched structurally to
// avoid coupling the quota coordinator to the bridge package.
type quotaRemoteStatus interface {
	Status() any
}

// hostsFor returns "" followed by the sorted unique remote hosts configured on
// projects, connected through the SSH bridge, or named by custom sources.
func (c *quotaCoordinator) hostsFor(extra ...string) []string {
	set := map[string]struct{}{"": {}}
	add := func(raw string) {
		if h := strings.TrimSpace(raw); h != "" {
			set[h] = struct{}{}
		}
	}
	if c.projects != nil {
		if list, err := c.projects.Load(); err == nil {
			for _, p := range list {
				add(p.Remote)
			}
		}
	}
	if rb := c.remoteBridge(); rb != nil {
		if st, ok := rb.(quotaRemoteStatus); ok {
			addConnectedRemoteHosts(set, st.Status())
		}
	}
	for _, h := range extra {
		add(h)
	}
	out := make([]string, 0, len(set))
	for h := range set {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

func addConnectedRemoteHosts(set map[string]struct{}, status any) {
	if status == nil {
		return
	}
	raw, err := json.Marshal(status)
	if err != nil {
		return
	}
	var hosts map[string]struct {
		Host      string `json:"host"`
		Connected bool   `json:"connected"`
	}
	if json.Unmarshal(raw, &hosts) != nil {
		return
	}
	for key, st := range hosts {
		if !st.Connected {
			continue
		}
		name := strings.TrimSpace(st.Host)
		if name == "" {
			name = strings.TrimSpace(key)
		}
		if name != "" {
			set[name] = struct{}{}
		}
	}
}

func (c *quotaCoordinator) storedSources() ([]quota.CustomSource, error) {
	if c.store == nil {
		return nil, nil
	}
	return c.store.ListWithSecrets()
}

func quotaSourceHosts(list []quota.CustomSource) []string {
	out := make([]string, 0, len(list))
	for _, src := range list {
		if h := strings.TrimSpace(src.RemoteHost); h != "" {
			out = append(out, h)
		}
	}
	return out
}

// mergeQuotaCustomSources builds the effective custom source list for host.
// Stored sources scoped to host form the base when requested (or when no
// explicit custom sources were sent); explicit sources then override stored
// entries with the same ID and append unsaved ones.
func mergeQuotaCustomSources(stored, explicit []quota.CustomSource, host string, useStored bool) []quota.CustomSource {
	out := make([]quota.CustomSource, 0, len(stored)+len(explicit))
	index := make(map[string]int, len(stored)+len(explicit))
	if useStored {
		for _, src := range stored {
			if strings.TrimSpace(src.RemoteHost) != host {
				continue
			}
			if src.ID != "" {
				if _, dup := index[src.ID]; dup {
					continue
				}
				index[src.ID] = len(out)
			}
			out = append(out, src)
		}
	}
	for _, src := range explicit {
		if src.ID != "" {
			if i, ok := index[src.ID]; ok {
				out[i] = src
				continue
			}
			index[src.ID] = len(out)
		}
		out = append(out, src)
	}
	return out
}

// quotaSourceViews returns the source views visible to caller. Secrets never
// leave the daemon; paired devices receive an empty slice because source
// management is a host-only credential surface.
func quotaSourceViews(caller *protocol.CallerContext, stored, explicit []quota.CustomSource) []quotaSourceView {
	views := make([]quotaSourceView, 0, len(stored)+len(explicit))
	if caller == nil {
		return views
	}
	switch caller.Kind {
	case protocol.CallerLocalIPC, protocol.CallerOptionalToken:
	default:
		return views
	}
	all := append([]quota.CustomSource(nil), stored...)
	index := make(map[string]int, len(all))
	for i, src := range all {
		if src.ID != "" {
			index[src.ID] = i
		}
	}
	for _, src := range explicit {
		if src.ID != "" {
			if i, ok := index[src.ID]; ok {
				all[i] = src
				continue
			}
			index[src.ID] = len(all)
		}
		all = append(all, src)
	}
	for _, src := range all {
		views = append(views, toQuotaSourceView(src, src.Secret != ""))
	}
	return views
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

func buildQuotaSnapshotResponse(host string, hosts []string, sources []quotaSourceView, snap quota.SnapshotResult, cached, fresh bool, cooldown int, fetchErr string) quotaSnapshotResponse {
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
	return quotaSnapshotResponse{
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
		FetchError:      strings.TrimSpace(fetchErr),
	}
}

// snapshot implements the quota.snapshot contract: direct passthrough for
// legacy callers, cached reads, forced refreshes with a per-host cooldown,
// stale fallback on fetch errors, and quota.changed broadcast on refresh.
func (c *quotaCoordinator) snapshot(ctx context.Context, host string, p quotaSnapshotParams) (quotaSnapshotResponse, error) {
	// Legacy clients and forwarded SSH requests ask for a raw provider snapshot
	// without daemon cache or cooldown participation.
	if p.Direct || (len(p.Custom) > 0 && !p.UseStoredCustom && !p.CachedOnly && host == "") {
		res := c.localSnapshot(ctx, p.Custom, p.Force)
		res.Host = host
		hosts := []string{""}
		if host != "" {
			hosts = []string{host}
		}
		return buildQuotaSnapshotResponse(host, hosts, []quotaSourceView{}, res, false, true, 0, ""), nil
	}

	now := c.now()
	stored, err := c.storedSources()
	if err != nil {
		return quotaSnapshotResponse{}, err
	}
	useStored := p.UseStoredCustom || len(p.Custom) == 0
	custom := mergeQuotaCustomSources(stored, p.Custom, host, useStored)
	extraHosts := append(quotaSourceHosts(stored), quotaSourceHosts(p.Custom)...)
	hosts := c.hostsFor(extraHosts...)
	caller, _ := protocol.CallerFromContext(ctx)
	sources := quotaSourceViews(caller, stored, p.Custom)

	prev, hasCache := c.loadCached(host)
	current := prev.Current(now)
	fresh := hasCache && prev.Fresh(now)

	if p.CachedOnly {
		return buildQuotaSnapshotResponse(host, hosts, sources, current, true, fresh, 0, ""), nil
	}
	if !p.Force && fresh {
		return buildQuotaSnapshotResponse(host, hosts, sources, current, true, true, 0, ""), nil
	}
	if p.Force {
		if rem, ok := c.claimForce(host, now); !ok {
			return buildQuotaSnapshotResponse(host, hosts, sources, current, hasCache, fresh, rem, ""), nil
		}
	}

	var fetched quota.SnapshotResult
	var fetchErr error
	if host == "" {
		fetched = c.localSnapshot(ctx, custom, p.Force)
	} else if rb := c.remoteBridge(); rb == nil {
		fetchErr = protocol.Errorf(protocol.CodeInternal, "remote bridge unavailable")
	} else {
		fetched, fetchErr = rb.QuotaSnapshot(ctx, host, custom, p.Force)
	}
	if fetchErr != nil {
		c.clearCooldown(host)
		if hasCache {
			return buildQuotaSnapshotResponse(host, hosts, sources, current, true, false, 0, fetchErr.Error()), nil
		}
		return quotaSnapshotResponse{}, fetchErr
	}
	fetched.Host = host
	merged := quota.MergeStaleFallback(prev, fetched)
	merged.Host = host
	c.saveCached(host, merged)
	c.emit(map[string]any{"host": host, "reason": "refreshed"})
	return buildQuotaSnapshotResponse(host, hosts, sources, merged.Current(now), false, true, 0, ""), nil
}

// saveSource persists one custom source, clears the affected host cooldown,
// and announces the change.
func (c *quotaCoordinator) saveSource(src quota.CustomSource, secret string, replaceSecret bool) (quota.CustomSource, error) {
	if c.store == nil {
		return quota.CustomSource{}, protocol.Errorf(protocol.CodeInternal, "quota store unavailable")
	}
	prevHost := ""
	if src.ID != "" {
		if list, err := c.store.List(); err == nil {
			for _, existing := range list {
				if existing.ID == src.ID {
					prevHost = strings.TrimSpace(existing.RemoteHost)
					break
				}
			}
		}
	}
	saved, err := c.store.Save(src, secret, replaceSecret)
	if err != nil {
		return quota.CustomSource{}, err
	}
	host := strings.TrimSpace(saved.RemoteHost)
	c.clearCooldown(host)
	if prevHost != host {
		c.clearCooldown(prevHost)
	}
	c.emit(map[string]any{"host": host, "reason": "source_saved"})
	return saved, nil
}

// deleteSource removes one custom source, clears cooldowns, purges its cached
// providers from every host snapshot, and announces the change.
func (c *quotaCoordinator) deleteSource(id string) error {
	if c.store == nil {
		return protocol.Errorf(protocol.CodeInternal, "quota store unavailable")
	}
	host := ""
	if list, err := c.store.List(); err == nil {
		for _, existing := range list {
			if existing.ID == id {
				host = strings.TrimSpace(existing.RemoteHost)
				break
			}
		}
	}
	if err := c.store.Delete(id); err != nil {
		return err
	}
	c.clearAllCooldowns()
	c.removeCustomFromCaches(id)
	c.emit(map[string]any{"host": host, "reason": "source_deleted"})
	return nil
}

func (c *quotaCoordinator) removeCustomFromCaches(id string) {
	if c.cache == nil || id == "" {
		return
	}
	for _, host := range c.cache.Keys(quotaCacheTable) {
		raw, ok := c.cache.Get(quotaCacheTable, host)
		if !ok {
			continue
		}
		var snap quota.SnapshotResult
		if json.Unmarshal([]byte(raw), &snap) != nil {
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
		if !changed {
			continue
		}
		if len(filtered) == 0 {
			c.cache.Delete(quotaCacheTable, host)
			continue
		}
		snap.Providers = filtered
		snap.Host = host
		if encoded, err := json.Marshal(snap); err == nil {
			c.cache.Put(quotaCacheTable, host, string(encoded))
		}
	}
}
