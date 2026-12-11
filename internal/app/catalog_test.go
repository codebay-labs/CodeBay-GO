package app

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
)

// TestCatalogSkipsPreStartWhileFresh pins the openidea-style freshness: a fresh
// catalog fills the cover with no session, a stale one forces a pre-start, and
// a live session never reads the cache.
func TestCatalogSkipsPreStartWhileFresh(t *testing.T) {
	store, err := remotecache.Open(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := &App{remoteCache: store}
	tab := &Tab{remote: "vm121", AgentKind: "claude", WorkspacePath: "/w"}
	a.saveCatalog(tab, acpservice.MetaEvent{Config: []acp.ConfigOption{{ID: "model", CurrentValue: "opus"}}})
	if !a.coverFromCatalog(tab, "vm121", "claude", "/w") {
		t.Fatal("fresh catalog must fill the cover")
	}
	if tab.agentStatus != acpservice.StatusReady || len(tab.agentConfig) != 1 {
		t.Fatalf("cover not filled: %+v", tab)
	}
	if a.coverFromCatalog(tab, "vm121", "claude", "/w") {
		t.Fatal("a filled cover must not reload")
	}
	live := &Tab{remote: "vm121", AgentKind: "claude", WorkspacePath: "/w", agentSession: "s1"}
	if a.coverFromCatalog(live, "vm121", "claude", "/w") {
		t.Fatal("a live session must not read the cache")
	}
	raw, _ := store.Get("catalog", catalogKey("vm121", "claude", "/w"))
	var c agentCatalog
	if json.Unmarshal([]byte(raw), &c) != nil {
		t.Fatal("bad catalog json")
	}
	c.At = time.Now().Add(-2 * catalogFreshFor).Unix()
	stale, _ := json.Marshal(c)
	store.Put("catalog", catalogKey("vm121", "claude", "/w"), string(stale))
	fresh := &Tab{remote: "vm121", AgentKind: "claude", WorkspacePath: "/w"}
	if a.coverFromCatalog(fresh, "vm121", "claude", "/w") {
		t.Fatal("stale catalog must force a pre-start")
	}
}
