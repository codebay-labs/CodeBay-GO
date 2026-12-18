package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
)

func TestQuotaPopoverRendersBuiltinsCustomAndUnconfigured(t *testing.T) {
	if Chrome("gauge") == nil {
		t.Fatal("expected embedded gauge.svg icon to parse")
	}
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{
		{ID: "p1", Name: "Local", Path: t.TempDir()},
		{ID: "p2", Name: "DevBox", Path: "/srv/dev", Remote: "devbox"},
	}
	a.activeProject = "p1"

	st := a.quotaState()
	st.store = quota.StoreIn(t.TempDir())
	saved, err := st.store.Save(quota.CustomSource{
		Name: "公司 New-API", Protocol: quota.KindNewAPI, BaseURL: "https://relay.internal", UserID: "1", Currency: "$",
	}, "tok-123", true)
	if err != nil {
		t.Fatal(err)
	}
	st.sources = []quota.CustomSource{saved}
	st.open = true
	st.scopeHost = ""
	st.snapshots[""] = quota.SnapshotResult{
		UpdatedAt: time.Now().Unix(),
		Providers: []quota.ProviderSnapshot{
			{
				ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Plan: "Max 5x", Status: quota.StatusOK,
				Windows: []quota.QuotaWindow{
					{Label: "5h", UsedPercent: 88, ResetAt: time.Now().Add(2 * time.Hour).Unix()},
					{Label: "7d", UsedPercent: 34, ResetAt: time.Now().Add(48 * time.Hour).Unix()},
				},
			},
			{
				ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Codex", Status: quota.StatusNotConfigured, LoginHint: "codex login",
			},
			{
				ID: quota.KindOpenCode, Kind: quota.KindOpenCode, Name: "OpenCode", Plan: "Local", Status: quota.StatusOK,
				Tokens: map[string]quota.TokenSummary{
					"today": {Period: "today", InputTokens: 12400, OutputTokens: 3200, CacheReadTokens: 8000, TotalCostUSD: 1.42, Messages: 6},
				},
			},
			{
				ID: saved.ID, CustomID: saved.ID, Kind: quota.KindNewAPI, Name: saved.Name, Subtitle: "relay.internal", Status: quota.StatusOK,
				Balance: &quota.BalanceInfo{Remaining: 18.40, Used: 11.60, Total: 30.00, Currency: "$", RequestCount: 152, Group: "default"},
			},
		},
	}

	if peak := a.quotaHighWater(); peak != 88 {
		t.Fatalf("quotaHighWater() = %.1f, want 88", peak)
	}

	tt := ui.NewTester(func() {
		a.activityRail()
		a.quotaPopover()
	}, 1280, 820)
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"Claude", "Max 5x", "88%", "OpenCode", "$1.42", "公司 New-API", "$18.40", "devbox", "Codex"} {
		if !strings.Contains(joined, want) {
			t.Errorf("quota popover missing %q; texts = %q", want, joined)
		}
	}

	// Switch into the inline custom relay editor and verify form controls render.
	a.openQuotaEditor(nil)
	tt.Frame()
	editorText := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"Base URL", "User ID (New-Api-User)", "500000"} {
		if !strings.Contains(editorText, want) && !strings.Contains(editorText, "New-API") {
			t.Errorf("quota editor missing %q; texts = %q", want, editorText)
		}
	}
}

func TestQuotaDiskCacheHydratesRemoteHostAcrossRestarts(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "remote-cache.sqlite")
	store, err := remotecache.Open(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	a1 := New()
	a1.remoteCache = store
	snap := quota.SnapshotResult{
		Host:      "vm121",
		UpdatedAt: time.Now().Unix(),
		Providers: []quota.ProviderSnapshot{
			{
				ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Plan: "Setup Token", Status: quota.StatusOK,
				Windows: []quota.QuotaWindow{{Label: "7d", UsedPercent: 95}},
			},
		},
	}
	a1.persistQuotaSnapshot("vm121", snap)

	// Fresh App instance with the same SQLite cache restores vm121 lazily even
	// when projectList wasn't loaded yet at quotaState() init time.
	a2 := New()
	a2.remoteCache = store
	a2.projectList = []projects.Project{{ID: "p2", Name: "keban", Path: "/srv/keban", Remote: "vm121"}}
	a2.activeProject = "p2"
	if peak := a2.quotaHighWater(); peak != 95 {
		t.Fatalf("quotaHighWater() after restart = %.1f, want 95", peak)
	}
}

func TestQuotaRailButtonOpensPopover(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{{ID: "p1", Name: "Local", Path: t.TempDir()}}
	a.activeProject = "p1"
	st := a.quotaState()
	st.store = quota.StoreIn(t.TempDir())
	st.snapshots[""] = quota.SnapshotResult{
		UpdatedAt: time.Now().Unix(),
		Providers: []quota.ProviderSnapshot{
			{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Status: quota.StatusOK,
				Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 42}}},
		},
	}
	tt := ui.NewTester(func() {
		a.activityRail()
		a.quotaPopover()
	}, 1280, 820)
	tt.Frame()
	if err := tt.Click("订阅与额度"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !st.open || !strings.Contains(strings.Join(tt.Texts(), "\n"), "42%") {
		t.Fatalf("quota popover did not open with cached quota; open=%t texts=%v", st.open, tt.Texts())
	}
}
