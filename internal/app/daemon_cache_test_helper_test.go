package app

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentopts"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// testCacheStub models the daemon-owned remote cache in memory. App tests use
// it to seed cached catalogs and verify that cache.* writes went through the
// daemon instead of a local sqlite file.
type testCacheStub struct {
	mu   sync.Mutex
	data map[string]string
}

func newTestCacheStub() *testCacheStub {
	return &testCacheStub{data: map[string]string{}}
}

func (s *testCacheStub) key(tbl, key string) string { return tbl + "\x00" + key }

func (s *testCacheStub) get(tbl, key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[s.key(tbl, key)]
	return v, ok
}

func (s *testCacheStub) put(tbl, key, val string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[s.key(tbl, key)] = val
}

func (s *testCacheStub) del(tbl, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, s.key(tbl, key))
}

func (s *testCacheStub) delPrefix(tbl, prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	head := s.key(tbl, prefix)
	deleted := 0
	for k := range s.data {
		if strings.HasPrefix(k, head) {
			delete(s.data, k)
			deleted++
		}
	}
	return deleted
}

func (s *testCacheStub) keys(tbl string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	head := tbl + "\x00"
	out := []string{}
	for k := range s.data {
		if strings.HasPrefix(k, head) {
			out = append(out, strings.TrimPrefix(k, head))
		}
	}
	sort.Strings(out)
	return out
}

func (s *testCacheStub) snapshot() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.data))
	for k, v := range s.data {
		out[k] = v
	}
	return out
}

func (d *testDaemon) cachePut(tbl, key, val string) { d.cache.put(tbl, key, val) }

func (d *testDaemon) cacheGet(tbl, key string) (string, bool) { return d.cache.get(tbl, key) }

func (d *testDaemon) cacheKeys(tbl string) []string { return d.cache.keys(tbl) }

func (d *testDaemon) cacheSnapshot() map[string]string { return d.cache.snapshot() }

// seedCatalog writes one catalog entry straight into the daemon cache, as a
// previous client or session would have left it.
func (d *testDaemon) seedCatalog(remote, kind, dir string, cat agentCatalog, cover bool) {
	raw, err := json.Marshal(cat)
	if err != nil {
		return
	}
	d.cache.put(agentopts.TableMemberOptions, agentopts.MemberOptionsKey(remote, kind), string(raw))
	if cover && strings.TrimSpace(dir) != "" {
		d.cache.put(agentopts.TableCatalog, agentopts.CatalogKey(remote, kind, dir), string(raw))
	}
}

func validCacheTable(tbl string) error {
	switch strings.TrimSpace(tbl) {
	case "":
		return protocol.Errorf(protocol.CodeInvalidParams, "tbl is required")
	case agentopts.TableQuotaSnapshot:
		return protocol.Errorf(protocol.CodeInvalidParams, "table %q is reserved for quota.* RPCs", tbl)
	}
	return nil
}

func decodeCacheParams(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "invalid params: %v", err)
	}
	return nil
}

func (d *testDaemon) registerCache(reg *rpc.Registry) {
	reg.RegisterWithMeta(protocol.MethodCacheGet, rpc.LocalOnlyMeta(false, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p agentopts.CacheGetParams
		if err := decodeCacheParams(raw, &p); err != nil {
			return nil, err
		}
		if err := validCacheTable(p.Table); err != nil {
			return nil, err
		}
		val, ok := d.cache.get(p.Table, p.Key)
		return agentopts.CacheGetResult{Value: val, Found: ok}, nil
	})
	reg.RegisterWithMeta(protocol.MethodCachePut, rpc.LocalOnlyMeta(true, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p agentopts.CachePutParams
		if err := decodeCacheParams(raw, &p); err != nil {
			return nil, err
		}
		if err := validCacheTable(p.Table); err != nil {
			return nil, err
		}
		if len(p.Value) > agentopts.MaxCacheValueBytes {
			return nil, protocol.Errorf(protocol.CodePayloadTooLarge, "cache value exceeds %d bytes", agentopts.MaxCacheValueBytes)
		}
		d.cache.put(p.Table, p.Key, p.Value)
		return agentopts.CacheOKResult{OK: true}, nil
	})
	reg.RegisterWithMeta(protocol.MethodCacheDelete, rpc.LocalOnlyMeta(true, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p agentopts.CacheDeleteParams
		if err := decodeCacheParams(raw, &p); err != nil {
			return nil, err
		}
		if err := validCacheTable(p.Table); err != nil {
			return nil, err
		}
		d.cache.del(p.Table, p.Key)
		return agentopts.CacheOKResult{OK: true}, nil
	})
	reg.RegisterWithMeta(protocol.MethodCacheDeletePrefix, rpc.LocalOnlyMeta(true, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		var p agentopts.CacheDeletePrefixParams
		if err := decodeCacheParams(raw, &p); err != nil {
			return nil, err
		}
		if err := validCacheTable(p.Table); err != nil {
			return nil, err
		}
		return agentopts.CacheDeletePrefixResult{Deleted: d.cache.delPrefix(p.Table, p.Prefix)}, nil
	})
	reg.RegisterWithMeta(protocol.MethodAgentCatalogGet, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), d.catalogGet)
	reg.RegisterWithMeta(protocol.MethodAgentCatalogSave, rpc.LocalOnlyMeta(true, true), d.catalogSave)
}

func (d *testDaemon) catalogGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.CatalogGetParams
	if err := decodeCacheParams(raw, &p); err != nil {
		return nil, err
	}
	kind := strings.TrimSpace(p.AgentKind)
	dir := strings.TrimSpace(p.WorkDir)
	if p.CoverOnly {
		if kind != "" && dir != "" {
			if rawVal, ok := d.cache.get(agentopts.TableCatalog, agentopts.CatalogKey(p.Remote, kind, dir)); ok {
				var cover agentCatalog
				if json.Unmarshal([]byte(rawVal), &cover) == nil && len(cover.Config) > 0 && cover.Fresh(time.Now()) {
					return agentopts.CatalogGetResult{Catalog: cover, Cached: true, Fresh: true}, nil
				}
			}
		}
		return agentopts.CatalogGetResult{Catalog: agentCatalog{}, Cached: false, Fresh: false}, nil
	}
	var member, cover agentCatalog
	memberOK, coverOK := false, false
	if kind != "" {
		if rawVal, ok := d.cache.get(agentopts.TableMemberOptions, agentopts.MemberOptionsKey(p.Remote, kind)); ok {
			if json.Unmarshal([]byte(rawVal), &member) == nil && member.Usable() {
				memberOK = true
			}
		}
		if dir != "" {
			if rawVal, ok := d.cache.get(agentopts.TableCatalog, agentopts.CatalogKey(p.Remote, kind, dir)); ok {
				if json.Unmarshal([]byte(rawVal), &cover) == nil && len(cover.Config) > 0 {
					coverOK = true
				}
			}
		}
	}
	merged, ok := agentopts.LoadMerged(member, memberOK, cover, coverOK)
	fresh := ok && merged.Fresh(time.Now())
	return agentopts.CatalogGetResult{Catalog: merged, Cached: ok, Fresh: fresh}, nil
}

func (d *testDaemon) catalogSave(_ context.Context, raw json.RawMessage) (any, error) {
	var p agentopts.CatalogSaveParams
	if err := decodeCacheParams(raw, &p); err != nil {
		return nil, err
	}
	kind := strings.TrimSpace(p.AgentKind)
	if kind == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "agent_kind is required")
	}
	if !p.Catalog.Usable() {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "catalog is empty")
	}
	cat := p.Catalog
	if cat.At == 0 {
		cat.At = time.Now().Unix()
	}
	var prev agentCatalog
	if rawVal, ok := d.cache.get(agentopts.TableMemberOptions, agentopts.MemberOptionsKey(p.Remote, kind)); ok {
		_ = json.Unmarshal([]byte(rawVal), &prev)
	}
	merged := agentopts.Merge(prev, cat)
	if merged.At == 0 {
		merged.At = time.Now().Unix()
	}
	if rawVal, err := json.Marshal(merged); err == nil {
		d.cache.put(agentopts.TableMemberOptions, agentopts.MemberOptionsKey(p.Remote, kind), string(rawVal))
	}
	if p.SaveCover && strings.TrimSpace(p.WorkDir) != "" {
		coverKey := agentopts.CatalogKey(p.Remote, kind, strings.TrimSpace(p.WorkDir))
		var prevCover agentCatalog
		if rawVal, ok := d.cache.get(agentopts.TableCatalog, coverKey); ok {
			_ = json.Unmarshal([]byte(rawVal), &prevCover)
		}
		if len(prevCover.Config) == 0 {
			prevCover = agentCatalog{}
		}
		coverMerged := agentopts.Merge(prevCover, cat)
		if coverMerged.At == 0 {
			coverMerged.At = time.Now().Unix()
		}
		if rawVal, err := json.Marshal(coverMerged); err == nil {
			d.cache.put(agentopts.TableCatalog, coverKey, string(rawVal))
		}
	}
	return agentopts.CatalogSaveResult{Catalog: merged}, nil
}
