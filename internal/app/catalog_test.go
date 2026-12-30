package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
)

// TestCatalogSkipsPreStartWhileFresh pins the openidea-style freshness: a fresh
// catalog fills the cover with no session, a stale one forces a pre-start, and
// a live session never reads the cache.
func TestCatalogSkipsPreStartWhileFresh(t *testing.T) {
	daemon := isolateDaemonData(t)
	a := &App{}
	wireTestRPC(t, a)
	tab := &Tab{remote: "devbox", AgentKind: "claude", WorkspacePath: "/w"}
	a.saveCatalog(tab, acpservice.MetaEvent{Config: []acp.ConfigOption{{ID: "model", CurrentValue: "opus"}}})
	if !a.coverFromCatalog(tab, "devbox", "claude", "/w") {
		t.Fatal("fresh catalog must fill the cover")
	}
	if tab.agentStatus != acpservice.StatusReady || len(tab.agentConfig) != 1 {
		t.Fatalf("cover not filled: %+v", tab)
	}
	if a.coverFromCatalog(tab, "devbox", "claude", "/w") {
		t.Fatal("a filled cover must not reload")
	}
	live := &Tab{remote: "devbox", AgentKind: "claude", WorkspacePath: "/w", agentSession: "s1"}
	if a.coverFromCatalog(live, "devbox", "claude", "/w") {
		t.Fatal("a live session must not read the cache")
	}
	if _, ok := daemon.cacheGet("catalog", catalogKey("devbox", "claude", "/w")); !ok {
		t.Fatal("catalog save did not store the cover catalog in the daemon cache")
	}
	// Pre-start reads only the per-workspace cover catalog, so aging that one
	// entry must force a pre-start even while the member options stay fresh.
	raw, ok := daemon.cacheGet("catalog", catalogKey("devbox", "claude", "/w"))
	if !ok {
		t.Fatal("missing cached cover catalog")
	}
	var c agentCatalog
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("bad cover catalog json: %v", err)
	}
	c.At = time.Now().Add(-2 * catalogFreshFor).Unix()
	stale, _ := json.Marshal(c)
	daemon.cachePut("catalog", catalogKey("devbox", "claude", "/w"), string(stale))
	fresh := &Tab{remote: "devbox", AgentKind: "claude", WorkspacePath: "/w"}
	if a.coverFromCatalog(fresh, "devbox", "claude", "/w") {
		t.Fatal("stale catalog must force a pre-start")
	}
}

// TestCatalogCoverDoesNotLeakAcrossWorkspaces pins that the cover catalog is
// strictly per workspace: learning menus in one workspace must never let a
// different workspace skip its pre-start, while the merged member options
// remain shared across workspaces.
func TestCatalogCoverDoesNotLeakAcrossWorkspaces(t *testing.T) {
	daemon := isolateDaemonData(t)
	a := &App{}
	wireTestRPC(t, a)

	tabA := &Tab{remote: "devbox", AgentKind: "claude", WorkspacePath: "/work/a"}
	a.saveCatalog(tabA, acpservice.MetaEvent{
		Config:   []acp.ConfigOption{{ID: "model", CurrentValue: "opus"}},
		Commands: []acp.Command{{Name: "compact-a", Description: "Commands learned in workspace A"}},
	})
	if _, ok := daemon.cacheGet("catalog", catalogKey("devbox", "claude", "/work/a")); !ok {
		t.Fatal("cover catalog for /work/a was not stored")
	}
	if _, ok := daemon.cacheGet("member-options", memberOptionsCacheKey("devbox", "claude")); !ok {
		t.Fatal("member options were not stored")
	}

	// A new workspace B must not read workspace A's cover catalog.
	if cat, ok := a.loadCatalog("devbox", "claude", "/work/b"); ok || len(cat.Commands) != 0 {
		t.Fatalf("loadCatalog leaked workspace A cover into /work/b: ok=%v cat=%+v", ok, cat)
	}
	tabB := &Tab{remote: "devbox", AgentKind: "claude", WorkspacePath: "/work/b"}
	if a.coverFromCatalog(tabB, "devbox", "claude", "/work/b") {
		t.Fatal("workspace B cover skipped pre-start using workspace A menus")
	}

	// The merged view still reads the shared member options for workspace B.
	merged, ok := a.loadMergedCatalog("devbox", "claude", "/work/b")
	if !ok {
		t.Fatal("loadMergedCatalog lost shared member options for /work/b")
	}
	if modelCfg, found := acp.FindConfig(merged.Config, "model"); !found || modelCfg.CurrentValue != "opus" {
		t.Fatalf("merged member model = %+v, want opus", modelCfg)
	}

	// Workspace A still reads its own fresh cover catalog.
	catA, ok := a.loadCatalog("devbox", "claude", "/work/a")
	if !ok || len(catA.Commands) != 1 || catA.Commands[0].Name != "compact-a" {
		t.Fatalf("workspace A cover = ok=%v cat=%+v", ok, catA)
	}

	// Saving a distinct cover for workspace B must not inherit A's commands.
	a.saveCatalog(tabB, acpservice.MetaEvent{
		Config: []acp.ConfigOption{{ID: "model", CurrentValue: "sonnet"}},
	})
	catB, ok := a.loadCatalog("devbox", "claude", "/work/b")
	if !ok {
		t.Fatal("workspace B cover missing after save")
	}
	modelB, found := acp.FindConfig(catB.Config, "model")
	if !found || modelB.CurrentValue != "sonnet" {
		t.Fatalf("workspace B model = %+v, want sonnet", modelB)
	}
	if len(catB.Commands) != 0 {
		t.Fatalf("workspace B inherited commands from workspace A: %+v", catB.Commands)
	}
	if catA2, ok := a.loadCatalog("devbox", "claude", "/work/a"); !ok || len(catA2.Commands) != 1 {
		t.Fatalf("workspace A cover changed after workspace B save: ok=%v cat=%+v", ok, catA2)
	}
}
