package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// daemonCacheRPCTimeout bounds cache RPCs made from the UI path so an
// unresponsive daemon can never freeze the window.
const daemonCacheRPCTimeout = 2 * time.Second

// daemonCache is the desktop mirror of the daemon-owned remote cache. The
// daemon is the only process that opens remote-cache.sqlite; this adapter keeps
// an in-memory copy for instant reads and persists writes through cache.* RPCs.
type daemonCache struct {
	a        *App
	mu       sync.RWMutex
	mem      map[string]string
	revision uint64
	warming  map[string]time.Time

	// writeMu guards the FIFO write queue. Asynchronous writes run one at a
	// time in enqueue order so a fast delete can never overtake an earlier put.
	writeMu  sync.Mutex
	writes   []func()
	draining bool
	// asyncWrites forces the asynchronous write path in tests; production
	// windows enable it implicitly.
	asyncWrites bool
}

func newDaemonCache(a *App) *daemonCache {
	return &daemonCache{a: a, mem: map[string]string{}}
}

func cacheEntryKey(tbl, key string) string { return tbl + "\x00" + key }

// Get returns a cached value from the in-memory mirror, falling back to the
// daemon's cache. It fails closed when no daemon link is available.
// Peek is the only cache read allowed on a render/action path: it never does IPC.
func (c *daemonCache) Peek(tbl, key string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	val, ok := c.mem[cacheEntryKey(tbl, key)]
	return val, ok
}
func (c *daemonCache) Get(tbl, key string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.RLock()
	k := cacheEntryKey(tbl, key)
	val, ok := c.mem[k]
	rev := c.revision
	c.mu.RUnlock()
	if ok {
		return val, true
	}
	call := c.call()
	if call == nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), daemonCacheRPCTimeout)
	defer cancel()
	var out agentopts.CacheGetResult
	if err := call(ctx, protocol.MethodCacheGet, agentopts.CacheGetParams{Table: tbl, Key: key}, &out); err != nil || !out.Found {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revision != rev {
		val, ok := c.mem[k]
		return val, ok
	}
	if c.mem == nil {
		c.mem = map[string]string{}
	}
	c.mem[k] = out.Value
	return out.Value, true
}

// Put updates the mirror and persists the value through the daemon. Test and
// headless links persist synchronously so fixtures stay deterministic; a real
// window persists in the background to keep the UI thread free.
func (c *daemonCache) Put(tbl, key, val string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.mem == nil {
		c.mem = map[string]string{}
	}
	c.revision++
	c.mem[cacheEntryKey(tbl, key)] = val
	c.mu.Unlock()
	params := agentopts.CachePutParams{Table: tbl, Key: key, Value: val}
	c.persist(func(ctx context.Context, call localRPCFunc) error {
		return call(ctx, protocol.MethodCachePut, params, nil)
	})
}

// Delete drops one exact key from the mirror and the daemon cache.
func (c *daemonCache) Delete(tbl, key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.revision++
	delete(c.mem, cacheEntryKey(tbl, key))
	c.mu.Unlock()
	params := agentopts.CacheDeleteParams{Table: tbl, Key: key}
	c.persist(func(ctx context.Context, call localRPCFunc) error {
		return call(ctx, protocol.MethodCacheDelete, params, nil)
	})
}

// DeletePrefix drops every key under a prefix from the mirror and daemon cache.
func (c *daemonCache) DeletePrefix(tbl, prefix string) {
	if c == nil {
		return
	}
	memPrefix := cacheEntryKey(tbl, prefix)
	c.mu.Lock()
	c.revision++
	for k := range c.mem {
		if strings.HasPrefix(k, memPrefix) {
			delete(c.mem, k)
		}
	}
	c.mu.Unlock()
	params := agentopts.CacheDeletePrefixParams{Table: tbl, Prefix: prefix}
	c.persist(func(ctx context.Context, call localRPCFunc) error {
		return call(ctx, protocol.MethodCacheDeletePrefix, params, nil)
	})
}

func (c *daemonCache) call() localRPCFunc {
	if c == nil || c.a == nil {
		return nil
	}
	return c.a.rpcFunc()
}

// useAsyncWrites reports whether cache writes should be queued for a
// background drain instead of blocking the caller.
func (c *daemonCache) useAsyncWrites() bool {
	if c.asyncWrites {
		return true
	}
	return c.a != nil && c.a.win != nil && c.a.localRPCFn == nil
}

// persist runs one cache write RPC without holding any App state lock. The
// caller resolves the link on its own goroutine so background writers never
// race with daemon lifecycle updates. Asynchronous writes are serialized in
// FIFO order by a single drain goroutine that exits once the queue is empty.
func (c *daemonCache) persist(fn func(ctx context.Context, call localRPCFunc) error) {
	call := c.call()
	if call == nil {
		return
	}
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonCacheRPCTimeout)
		defer cancel()
		_ = fn(ctx, call)
	}
	if !c.useAsyncWrites() {
		run()
		return
	}
	c.writeMu.Lock()
	c.writes = append(c.writes, run)
	start := !c.draining
	if start {
		c.draining = true
	}
	c.writeMu.Unlock()
	if start {
		go c.drainWrites()
	}
}

// drainWrites executes queued writes in FIFO order until the queue is empty
// and then exits, so no goroutine lingers while the cache is idle.
func (c *daemonCache) drainWrites() {
	for {
		c.writeMu.Lock()
		if len(c.writes) == 0 {
			c.writes = nil
			c.draining = false
			c.writeMu.Unlock()
			return
		}
		task := c.writes[0]
		c.writes = c.writes[1:]
		c.writeMu.Unlock()
		task()
	}
}

// WarmAsync starts at most one cold read per key per short retry window.
// Render-time callers can use the current memory answer while this completes.
func (c *daemonCache) WarmAsync(tbl, key string) {
	if c == nil {
		return
	}
	k := cacheEntryKey(tbl, key)
	c.mu.Lock()
	if _, ok := c.mem[k]; ok {
		c.mu.Unlock()
		return
	}
	if c.warming == nil {
		c.warming = map[string]time.Time{}
	}
	if until := c.warming[k]; time.Now().Before(until) {
		c.mu.Unlock()
		return
	}
	c.warming[k] = time.Now().Add(10 * time.Second)
	c.mu.Unlock()
	go func() {
		_, ok := c.Get(tbl, key)
		if ok && c.a != nil {
			c.a.post(func() { c.a.refreshModel() })
		}
	}()
}
