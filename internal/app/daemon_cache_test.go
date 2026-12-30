package app

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestDaemonCachePersistsAcrossAppRestart proves the daemon is the single
// writer of the remote cache: every app cache write lands in the daemon stub,
// and a brand new App with a cold mirror restores all of it through RPCs.
func TestDaemonCachePersistsAcrossAppRestart(t *testing.T) {
	daemon := isolateDaemonData(t)

	a1 := &App{}
	wireTestRPC(t, a1)
	a1.remoteCache.Put("panels", "p1", `{"root":"/work/my-app"}`)
	a1.cacheRemoteMemberAgents("ssh:devbox", map[string]string{"codex": "/usr/bin/codex"})
	tab := &Tab{remote: "devbox", AgentKind: "claude", WorkspacePath: "/work/my-app"}
	a1.saveCatalog(tab, acpservice.MetaEvent{
		Config: []acp.ConfigOption{{ID: "model", Category: "model", CurrentValue: "opus"}},
		Modes:  []acp.ModeOption{{ID: "ask", Name: "Ask"}},
	})

	if raw, ok := daemon.cacheGet("panels", "p1"); !ok || raw != `{"root":"/work/my-app"}` {
		t.Fatalf("panels write did not reach daemon cache: ok=%v raw=%q", ok, raw)
	}
	if _, ok := daemon.cacheGet(agentopts.TableCatalog, agentopts.CatalogKey("devbox", "claude", "/work/my-app")); !ok {
		t.Fatal("catalog save did not reach daemon cache")
	}
	if _, ok := daemon.cacheGet(agentopts.TableMemberOptions, agentopts.MemberOptionsKey("devbox", "claude")); !ok {
		t.Fatal("member options did not reach daemon cache")
	}

	// A fresh App with an empty in-memory mirror simulates an app restart.
	a2 := &App{}
	wireTestRPC(t, a2)
	if raw, ok := a2.remoteCache.Get("panels", "p1"); !ok || raw != `{"root":"/work/my-app"}` {
		t.Fatalf("panels not restored after restart: ok=%v raw=%q", ok, raw)
	}
	if got := a2.cachedRemoteMemberAgents("ssh:devbox"); got["codex"] != "/usr/bin/codex" {
		t.Fatalf("member agents not restored after restart: %+v", got)
	}
	cat, ok := a2.loadCatalog("devbox", "claude", "/work/my-app")
	if !ok || len(cat.Config) != 1 || len(cat.Modes) != 1 {
		t.Fatalf("catalog not restored after restart: ok=%v cat=%+v", ok, cat)
	}
	merged, ok := a2.loadMergedCatalog("devbox", "claude", "")
	if !ok || len(merged.Config) != 1 || len(merged.Modes) != 1 {
		t.Fatalf("merged catalog not restored after restart: ok=%v cat=%+v", ok, merged)
	}
}

// TestDaemonCacheFailsClosedWithoutDaemon pins that a cold cache read never
// invents cached state when the daemon link is unavailable or failing, and
// that cache writes degrade quietly instead of panicking.
func TestDaemonCacheFailsClosedWithoutDaemon(t *testing.T) {
	// No link at all: rpcFunc returns nil.
	a := &App{}
	a.remoteCache = newDaemonCache(a)
	if raw, ok := a.remoteCache.Get("panels", "p1"); ok || raw != "" {
		t.Fatalf("cold read without link = (%q, %v), want miss", raw, ok)
	}
	if _, ok := a.loadCatalog("", "claude", "/w"); ok {
		t.Fatal("loadCatalog succeeded without a daemon link")
	}
	if _, ok := a.loadMergedCatalog("", "claude", ""); ok {
		t.Fatal("loadMergedCatalog succeeded without a daemon link")
	}
	if _, ok := a.loadPermissionPref("", "claude"); ok {
		t.Fatal("loadPermissionPref succeeded without a daemon link")
	}

	// Failing link: cache.* RPC returns an error.
	a2 := &App{}
	a2.localRPCFn = func(context.Context, string, any, any) error {
		return errors.New("daemon unavailable")
	}
	a2.remoteCache = newDaemonCache(a2)
	if raw, ok := a2.remoteCache.Get("panels", "p1"); ok || raw != "" {
		t.Fatalf("cold read with failing daemon = (%q, %v), want miss", raw, ok)
	}
	if _, ok := a2.loadCatalog("devbox", "claude", "/w"); ok {
		t.Fatal("loadCatalog succeeded with a failing daemon")
	}
	if _, ok := a2.loadMergedCatalog("devbox", "claude", ""); ok {
		t.Fatal("loadMergedCatalog succeeded with a failing daemon")
	}
	// Writes must not panic and must stay fail-closed for other readers.
	a2.remoteCache.Put("panels", "p1", "v")
	a2.remoteCache.Delete("panels", "p1")
	a2.remoteCache.DeletePrefix("panels", "p")
	a2.saveCatalog(&Tab{remote: "devbox", AgentKind: "claude", WorkspacePath: "/w"}, acpservice.MetaEvent{
		Config: []acp.ConfigOption{{ID: "model", CurrentValue: "opus"}},
	})
	if _, ok := a.loadCatalog("devbox", "claude", "/w"); ok {
		t.Fatal("catalog saved against a failing daemon must not read back")
	}
}

// cacheCallLog records cache RPC completions in the order the daemon applies
// them. It is safe for concurrent use by async drain goroutines.
type cacheCallLog struct {
	mu      sync.Mutex
	methods []string
}

func (l *cacheCallLog) add(method string) {
	l.mu.Lock()
	l.methods = append(l.methods, method)
	l.mu.Unlock()
}

func (l *cacheCallLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.methods...)
}

func (l *cacheCallLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.methods)
}

// newAsyncCacheTestApp builds an App whose cache writes take the asynchronous
// FIFO path while still talking to the in-process daemon stub. slowFirstPut
// delays the first cache.put so an unordered implementation would let a later
// write overtake it.
func newAsyncCacheTestApp(t *testing.T, daemon *testDaemon, slowFirstPut bool) (*App, *cacheCallLog) {
	t.Helper()
	a := &App{}
	a.remoteCache = newDaemonCache(a)
	a.remoteCache.asyncWrites = true
	log := &cacheCallLog{}
	var delayMu sync.Mutex
	firstPut := true
	a.localRPCFn = func(ctx context.Context, method string, params, out any) error {
		if slowFirstPut && method == protocol.MethodCachePut {
			delayMu.Lock()
			slow := firstPut
			firstPut = false
			delayMu.Unlock()
			if slow {
				time.Sleep(120 * time.Millisecond)
			}
		}
		err := daemon.call(ctx, method, params, out)
		log.add(method)
		return err
	}
	return a, log
}

func waitCacheCalls(t *testing.T, log *cacheCallLog, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if log.count() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d cache calls, got %v", want, log.snapshot())
}

func waitCacheDrainIdle(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.remoteCache.writeMu.Lock()
		idle := !a.remoteCache.draining && len(a.remoteCache.writes) == 0
		a.remoteCache.writeMu.Unlock()
		if idle {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("async cache drain did not become idle")
}

// TestDaemonCacheAsyncWritesPreserveFIFOOrder pins that async writes execute
// strictly in enqueue order: a delayed put must finish before a later
// deletePrefix or overwrite reaches the daemon, so deletes cannot be overtaken.
func TestDaemonCacheAsyncWritesPreserveFIFOOrder(t *testing.T) {
	t.Run("put then deletePrefix", func(t *testing.T) {
		daemon := isolateDaemonData(t)
		a, log := newAsyncCacheTestApp(t, daemon, true)
		a.remoteCache.Put("file", "p1:a.go", "v1")
		a.remoteCache.DeletePrefix("file", "p1:")
		waitCacheCalls(t, log, 2)
		waitCacheDrainIdle(t, a)

		if raw, ok := daemon.cacheGet("file", "p1:a.go"); ok {
			t.Fatalf("deletePrefix was overtaken by an earlier put; stale key resurrected: %q", raw)
		}
		want := []string{protocol.MethodCachePut, protocol.MethodCacheDeletePrefix}
		if got := log.snapshot(); !reflect.DeepEqual(got, want) {
			t.Fatalf("daemon call order = %v, want %v", got, want)
		}
	})

	t.Run("put then overwrite", func(t *testing.T) {
		daemon := isolateDaemonData(t)
		a, log := newAsyncCacheTestApp(t, daemon, true)
		a.remoteCache.Put("panels", "p1", "v1")
		a.remoteCache.Put("panels", "p1", "v2")
		waitCacheCalls(t, log, 2)
		waitCacheDrainIdle(t, a)

		if raw, ok := daemon.cacheGet("panels", "p1"); !ok || raw != "v2" {
			t.Fatalf("daemon panels/p1 = (%q, %v), want v2 (later overwrite must win)", raw, ok)
		}
		want := []string{protocol.MethodCachePut, protocol.MethodCachePut}
		if got := log.snapshot(); !reflect.DeepEqual(got, want) {
			t.Fatalf("daemon call order = %v, want %v", got, want)
		}
	})
}
