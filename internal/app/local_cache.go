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
	a   *App
	mu  sync.RWMutex
	mem map[string]string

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
func (c *daemonCache) Get(tbl, key string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.RLock()
	val, ok := c.mem[cacheEntryKey(tbl, key)]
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
	if c.mem == nil {
		c.mem = map[string]string{}
	}
	c.mem[cacheEntryKey(tbl, key)] = out.Value
	c.mu.Unlock()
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
