// Package power prevents the host from entering idle system sleep while one
// or more AI agent turns, channel relays, or scheduled cron jobs are running.
package power

import (
	"sort"
	"sync"
	"time"
)

const defaultReleaseDebounce = 30 * time.Second

// Keeper is the platform-specific sleep-assertion primitive.
type Keeper interface {
	Acquire(reason string) error
	Release() error
}

// Status is a point-in-time snapshot of the sleep guard for diagnostics/UI.
type Status struct {
	Enabled         bool     `json:"enabled"`
	PreventingSleep bool     `json:"preventing_sleep"`
	ActiveSources   []string `json:"active_sources,omitempty"`
	LastError       string   `json:"last_error,omitempty"`
}

type keeperCloser interface {
	Close() error
}

// Guard aggregates active-work counts from multiple subsystems and holds a
// single OS sleep assertion while enabled and any source has count > 0.
// When all sources drop to zero, release is debounced so back-to-back agent
// relays do not thrash OS power assertions.
type Guard struct {
	keeper   Keeper
	reason   string
	debounce time.Duration

	mu        sync.Mutex
	enabled   bool
	held      bool
	closed    bool
	sources   map[string]int
	relTimer  *time.Timer
	relGen    uint64
	lastError string
}

// NewGuard constructs a Guard with the platform default Keeper.
func NewGuard(reason string) *Guard {
	return NewGuardWithKeeper(newPlatformKeeper(), reason, defaultReleaseDebounce)
}

// NewGuardWithKeeper constructs a Guard with an injectable Keeper (used by tests).
func NewGuardWithKeeper(keeper Keeper, reason string, debounce time.Duration) *Guard {
	if reason == "" {
		reason = "CodeBay Go agent turn running"
	}
	if debounce < 0 {
		debounce = 0
	}
	return &Guard{
		keeper:   keeper,
		reason:   reason,
		debounce: debounce,
		enabled:  true,
		sources:  map[string]int{},
	}
}

// SetEnabled toggles sleep prevention. Disabling releases any held assertion
// immediately; enabling acquires one right away if work is active.
func (g *Guard) SetEnabled(enabled bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.enabled == enabled {
		return
	}
	g.enabled = enabled
	g.reconcileLocked(true)
}

// SetActive updates the active job count for one named source (e.g. "acp",
// "channels", "cron").
func (g *Guard) SetActive(source string, count int) {
	if g == nil || source == "" {
		return
	}
	if count < 0 {
		count = 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	if count == 0 {
		delete(g.sources, source)
	} else {
		g.sources[source] = count
	}
	g.reconcileLocked(false)
}

// Status returns the current guard state.
func (g *Guard) Status() Status {
	if g == nil {
		return Status{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	sources := make([]string, 0, len(g.sources))
	for name, n := range g.sources {
		if n > 0 {
			sources = append(sources, name)
		}
	}
	sort.Strings(sources)
	return Status{
		Enabled:         g.enabled,
		PreventingSleep: g.held,
		ActiveSources:   sources,
		LastError:       g.lastError,
	}
}

// Close releases any held assertion synchronously and prevents future acquires.
func (g *Guard) Close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.closed = true
	g.stopTimerLocked()
	if g.held && g.keeper != nil {
		if err := g.keeper.Release(); err != nil {
			g.lastError = err.Error()
		}
		g.held = false
	}
	if c, ok := g.keeper.(keeperCloser); ok {
		_ = c.Close()
	}
}

func (g *Guard) hasActiveLocked() bool {
	for _, n := range g.sources {
		if n > 0 {
			return true
		}
	}
	return false
}

func (g *Guard) stopTimerLocked() {
	g.relGen++
	if g.relTimer != nil {
		g.relTimer.Stop()
		g.relTimer = nil
	}
}

func (g *Guard) reconcileLocked(immediateRelease bool) {
	want := g.enabled && g.hasActiveLocked()
	if want {
		g.stopTimerLocked()
		if !g.held && g.keeper != nil {
			if err := g.keeper.Acquire(g.reason); err != nil {
				g.lastError = err.Error()
				return
			}
			g.lastError = ""
			g.held = true
		}
		return
	}
	if !g.held {
		g.stopTimerLocked()
		return
	}
	if immediateRelease || g.debounce == 0 {
		g.stopTimerLocked()
		if g.keeper != nil {
			if err := g.keeper.Release(); err != nil {
				g.lastError = err.Error()
			} else {
				g.lastError = ""
			}
		}
		g.held = false
		return
	}
	if g.relTimer == nil {
		g.relGen++
		gen := g.relGen
		g.relTimer = time.AfterFunc(g.debounce, func() { g.releaseIfIdle(gen) })
	}
}

func (g *Guard) releaseIfIdle(gen uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.relGen != gen {
		return
	}
	g.relTimer = nil
	if !g.held {
		return
	}
	if g.enabled && g.hasActiveLocked() {
		return
	}
	if g.keeper != nil {
		if err := g.keeper.Release(); err != nil {
			g.lastError = err.Error()
		} else {
			g.lastError = ""
		}
	}
	g.held = false
}
