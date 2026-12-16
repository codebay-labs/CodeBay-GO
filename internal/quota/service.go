package quota

import (
	"context"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
)

const (
	// DefaultCacheTTL keeps Claude / Codex OAuth endpoints safe from 429 bursts.
	DefaultCacheTTL = 5 * time.Minute
	// claudeHeaderProbeTTL avoids repeating the 1-token Haiku probe on casual reopens.
	claudeHeaderProbeTTL = 10 * time.Minute
	providerTimeout      = 12 * time.Second
)

// SnapshotCacheTTL returns how long a cached SnapshotResult should be served
// without triggering an automatic background refresh.
func SnapshotCacheTTL(snap SnapshotResult) time.Duration {
	for _, p := range snap.Providers {
		if p.Kind == KindClaude && p.Plan == "Setup Token" && len(p.Windows) > 0 {
			return claudeHeaderProbeTTL
		}
	}
	return DefaultCacheTTL
}

// MergeStaleFallback preserves previously cached healthy provider data when a
// subsequent fetch hits a transient error or 429 after an app/daemon restart
// (when in-memory Service.lastGood is empty).
func MergeStaleFallback(prev, next SnapshotResult) SnapshotResult {
	if len(prev.Providers) == 0 {
		return next
	}
	prevByID := make(map[string]ProviderSnapshot, len(prev.Providers))
	for _, p := range prev.Providers {
		prevByID[p.ID] = p
	}
	merged := make([]ProviderSnapshot, len(next.Providers))
	for i, cur := range next.Providers {
		if (cur.Status == StatusError || cur.Status == StatusRateLimited) &&
			len(cur.Windows) == 0 && len(cur.Tokens) == 0 && cur.Balance == nil {
			if old, ok := prevByID[cur.ID]; ok && (len(old.Windows) > 0 || len(old.Tokens) > 0 || old.Balance != nil) {
				old.Stale = true
				old.Status = cur.Status
				old.Error = cur.Error
				merged[i] = old
				continue
			}
		}
		merged[i] = cur
	}
	next.Providers = merged
	return next
}

// Service orchestrates concurrent quota fetches with per-provider caching and
// graceful stale fallback on rate limits or transient network failures.
type Service struct {
	Client *http.Client
	Now    func() time.Time
	Home   string

	// Test / environment overrides for built-in providers.
	ClaudeEndpoint         string
	ClaudeMessagesEndpoint string
	ClaudeConfigDir        string
	CodexEndpoint          string
	OpenCodeDBPath         string
	ReadClaudeCreds        func(ctx context.Context) ([]byte, error)
	ReadCodexAuth          func() ([]byte, error)
	RunAgyUsage            func(ctx context.Context) ([]byte, bool, error)

	mu        sync.Mutex
	lastGood  map[string]ProviderSnapshot
	lastFetch map[string]time.Time
}

// NewService returns a quota Service using default system paths and endpoints.
func NewService() *Service {
	return &Service{
		Client:    &http.Client{Timeout: providerTimeout, Transport: proxyconfig.Transport()},
		Now:       time.Now,
		lastGood:  map[string]ProviderSnapshot{},
		lastFetch: map[string]time.Time{},
	}
}

func (s *Service) httpClient() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: providerTimeout, Transport: proxyconfig.Transport()}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) homeDir() string {
	if s.Home != "" {
		return s.Home
	}
	home, _ := os.UserHomeDir()
	return home
}

// Snapshot fetches the 4 built-in providers plus any custom sources for this
// host in parallel. When force is false and a cached snapshot is within
// DefaultCacheTTL, the cached entry is returned without hitting the network.
func (s *Service) Snapshot(ctx context.Context, custom []CustomSource, force bool) SnapshotResult {
	type task struct {
		id  string
		run func(context.Context) ProviderSnapshot
	}
	tasks := []task{
		{id: KindClaude, run: s.fetchClaude},
		{id: KindCodex, run: s.fetchCodex},
		{id: KindAgy, run: s.fetchAgy},
		{id: KindOpenCode, run: s.fetchOpenCode},
	}
	for _, src := range custom {
		src := src
		tasks = append(tasks, task{
			id:  src.ID,
			run: func(c context.Context) ProviderSnapshot { return s.fetchCustom(c, src) },
		})
	}

	out := make([]ProviderSnapshot, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		i, t := i, t
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !force {
				if cached, ok := s.freshCached(t.id); ok {
					out[i] = cached
					return
				}
			}
			pctx, cancel := context.WithTimeout(ctx, providerTimeout)
			defer cancel()
			snap := t.run(pctx)
			out[i] = s.recordAndFallback(t.id, snap)
		}()
	}
	wg.Wait()
	return SnapshotResult{
		UpdatedAt: s.now().Unix(),
		Providers: out,
	}
}

// TestCustom runs a live one-shot probe against one custom source without
// polluting the service cache.
func (s *Service) TestCustom(ctx context.Context, src CustomSource) ProviderSnapshot {
	pctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	return s.fetchCustom(pctx, src)
}

func (s *Service) freshCached(id string) (ProviderSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastFetch == nil || s.lastGood == nil {
		return ProviderSnapshot{}, false
	}
	at, ok := s.lastFetch[id]
	if !ok {
		return ProviderSnapshot{}, false
	}
	snap, ok := s.lastGood[id]
	if !ok {
		return ProviderSnapshot{}, false
	}
	ttl := DefaultCacheTTL
	if snap.Kind == KindClaude && snap.Plan == "Setup Token" && len(snap.Windows) > 0 {
		ttl = claudeHeaderProbeTTL
	}
	if s.now().Sub(at) >= ttl {
		return ProviderSnapshot{}, false
	}
	return snap, true
}

func (s *Service) recordAndFallback(id string, snap ProviderSnapshot) ProviderSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastGood == nil {
		s.lastGood = map[string]ProviderSnapshot{}
	}
	if s.lastFetch == nil {
		s.lastFetch = map[string]time.Time{}
	}
	if snap.Status == StatusOK {
		s.lastGood[id] = snap
		s.lastFetch[id] = s.now()
		return snap
	}
	if snap.Status == StatusNotConfigured {
		// Do not cache stale data over an explicit sign-out.
		delete(s.lastGood, id)
		s.lastFetch[id] = s.now()
		return snap
	}
	// On rate limit (429) or transient error, preserve the last healthy snapshot
	// and mark it stale so the UI stays useful instead of blanking out.
	if prev, ok := s.lastGood[id]; ok {
		prev.Stale = true
		prev.Error = snap.Error
		if snap.Status == StatusRateLimited {
			prev.Status = StatusRateLimited
		}
		return prev
	}
	return snap
}
