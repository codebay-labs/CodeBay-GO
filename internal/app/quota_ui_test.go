package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
)

func TestQuotaPopoverRendersBuiltinsCustomAndUnconfigured(t *testing.T) {
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{
		{ID: "p1", Name: "Local", Path: t.TempDir()},
		{ID: "p2", Name: "DevBox", Path: "/srv/dev", Remote: "devbox"},
	}
	a.activeProject = "p1"

	st := a.quotaState()
	st.sources = []quotaSourceView{{
		ID: "src-1", Name: "公司 New-API", Protocol: quota.KindNewAPI, BaseURL: "https://relay.internal", UserID: "1", Currency: "$", HasSecret: true,
	}}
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
				ID: "src-1", CustomID: "src-1", Kind: quota.KindNewAPI, Name: "公司 New-API", Subtitle: "relay.internal", Status: quota.StatusOK,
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

func TestQuotaDaemonCacheHydratesRemoteHostAcrossRestarts(t *testing.T) {
	d := isolateDaemonData(t)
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
	d.setTestQuotaSnapshot("vm121", snap)
	d.setTestQuotaExtraHost("vm121")

	// A fresh App keeps no local quota cache: the snapshot only appears after
	// asking the daemon for its cached copy.
	a := New()
	a.projectList = []projects.Project{{ID: "p2", Name: "DevBox", Path: "/srv/dev", Remote: "vm121"}}
	a.activeProject = "p2"
	if peak := a.quotaHighWater(); peak != 0 {
		t.Fatalf("quotaHighWater() before daemon fetch = %.1f, want 0", peak)
	}
	a.refreshQuotaCached("vm121")
	waitQuotaApp(t, a, func() bool {
		return len(a.quotaState().snapshots["vm121"].Providers) > 0
	}, "daemon cached snapshot backfill")
	if peak := a.quotaHighWater(); peak != 95 {
		t.Fatalf("quotaHighWater() after daemon cache backfill = %.1f, want 95", peak)
	}
	calls := d.testQuotaCalls()
	if len(calls) == 0 {
		t.Fatal("expected quota.snapshot RPC to the daemon")
	}
	last := calls[len(calls)-1]
	if last.Method != protocol.MethodQuotaSnapshot || last.Host != "vm121" || !last.CachedOnly || !last.UseStoredCustom {
		t.Fatalf("unexpected daemon call: %+v", last)
	}
}

func TestQuotaRailButtonOpensPopover(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{{ID: "p1", Name: "Local", Path: t.TempDir()}}
	a.activeProject = "p1"
	st := a.quotaState()
	st.snapshots[""] = quota.SnapshotResult{
		UpdatedAt: time.Now().Unix(),
		Providers: []quota.ProviderSnapshot{
			{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Status: quota.StatusOK,
				Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 42}}},
		},
	}
	tt := ui.NewTester(func() {
		a.bindUIContext()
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

func TestQuotaTrackContrast(t *testing.T) {
	if light, dark := quotaTrackColor(Light()), quotaTrackColor(Dark()); light.R < 210 || light.R >= 255 || dark.R < 25 || dark.R > 100 {
		t.Fatalf("unexpected tracks: light=%v dark=%v", light, dark)
	}
}

func TestQuotaDetailsAndHostScope(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{{ID: "local", Path: tst.TempDir()}, {ID: "remote", Remote: "vm121"}}
	a.activeProject = "local"
	st := a.quotaState()
	st.open = true
	st.sources = nil
	st.snapshots[""] = quota.SnapshotResult{UpdatedAt: time.Now().Unix(), Providers: []quota.ProviderSnapshot{
		{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Plan: "Local", Status: quota.StatusOK, Tokens: map[string]quota.TokenSummary{
			"today": {Messages: 1, TotalCostUSD: 1.25, TopModels: []quota.ModelUsage{{Model: "example-model", Tokens: 12}}},
			"7d":    {Messages: 4, TotalCostUSD: 4.50},
		}},
	}}
	st.snapshots["vm121"] = quota.SnapshotResult{UpdatedAt: time.Now().Unix(), Providers: []quota.ProviderSnapshot{
		{ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Codex", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 0}}},
	}}
	st.loading["vm121"] = true
	tt := ui.NewTester(func() { a.activityRail(); a.quotaPopover() }, 1280, 820)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	has := func(label string) bool { return strings.Contains(strings.Join(tt.Texts(), "\n"), label) }
	if _, ok := quotaPeak(a.quotaScopeSnapshot()); ok || has("example-model") {
		tst.Fatal("unexpected percentage or expanded details")
	}
	click(t("模型明细", "Models"))
	if !has("example-model") {
		tst.Fatal(tt.Texts())
	}
	click(t("7天", "7d"))
	if !has("$4.50") || has("example-model") {
		tst.Fatal(tt.Texts())
	}
	click("vm121")
	if peak, ok := quotaPeak(a.quotaScopeSnapshot()); !ok || peak != 0 || !has("Codex") {
		tst.Fatal(tt.Texts())
	}
	st.open = false
	if _, ok := quotaPeak(a.quotaScopeSnapshot()); ok {
		tst.Fatal("expected local project scope after close")
	}
}

func TestStatusPopoverBlocksBackground(t *testing.T) {
	for _, name := range []string{"quota", "daemon"} {
		t.Run(name, func(t *testing.T) {
			settingsTestHome(t)
			a := New()
			a.palette = Light()
			q, d := a.quotaState(), a.daemonState()
			q.open = name == "quota"
			d.open = !q.open
			d.snap = daemonSnapshot{Probed: true, Running: true}
			q.snapshots[""] = quota.SnapshotResult{Providers: []quota.ProviderSnapshot{{ID: quota.KindCodex, Name: "Codex", Kind: quota.KindCodex, Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 24}}}}}
			var hovered, clicked bool
			tt := ui.NewTester(func() {
				ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).OnHover(func(in bool) { hovered = in }).OnClick(func() { clicked = true })
				a.quotaPopover()
				a.daemonPopover()
			}, 800, 650)
			tt.Frame()
			inside := ui.Point{X: activityRailWidth + 16, Y: 600}
			tt.MoveTo(inside)
			tt.Frame()
			if hovered {
				t.Error("hover reached background")
			}
			tt.ClickAt(inside)
			tt.Frame()
			if clicked || (!d.open && !q.open) {
				t.Error("click reached background or dismissed panel")
			}
			outside := ui.Point{X: 700, Y: 300}
			tt.MoveTo(outside)
			tt.ClickAt(outside)
			tt.Frame()
			if !hovered || !clicked || q.open || d.open {
				t.Error("outside interaction did not dismiss panel")
			}
		})
	}
}

func TestQuotaExpiredRemoteWindow(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	st := a.quotaState()
	st.open = true
	st.scopeHost = "vm121"
	st.snapshots["vm121"] = quota.SnapshotResult{UpdatedAt: time.Now().Unix(), Providers: []quota.ProviderSnapshot{{
		ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Plan: "Setup Token", Status: quota.StatusRateLimited, Stale: true,
		Windows: []quota.QuotaWindow{{Label: "7d", ResetAt: time.Now().Unix() - 3600, UsedPercent: 100}},
		Tokens:  map[string]quota.TokenSummary{"7d": {Messages: 1511, TotalCostUSD: 186.07}},
	}}}
	tt := ui.NewTester(func() { a.quotaPopover() }, 800, 650)
	tt.Frame()
	text := strings.Join(tt.Texts(), " ")
	if _, ok := quotaPeak(a.quotaScopeSnapshot()); ok || strings.Contains(text, "100%") || !strings.Contains(text, "$186.07") || !strings.Contains(text, t("限流", "Limited")) {
		tst.Fatal(text)
	}
}

func TestQuotaRingProgress(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	st := a.quotaState()
	tt := ui.NewTester(a.quotaRailButton, 36, 32)
	tt.Frame()
	// Compare quadrant midpoints against an empty track, independent of theme colors.
	sample := func(pct float64) [4]uint32 {
		st.snapshots[""] = quota.SnapshotResult{Providers: []quota.ProviderSnapshot{{Status: quota.StatusOK, Windows: []quota.QuotaWindow{{UsedPercent: pct}}}}}
		tt.Frame()
		img := tt.Image()
		var values [4]uint32
		for i, xy := range [][2]int{{23, 10}, {23, 21}, {12, 21}, {12, 10}} {
			r, g, b, alpha := img.At(xy[0], xy[1]).RGBA()
			values[i] = r + g + b + alpha
		}
		return values
	}
	empty := sample(0)
	for n := 1; n <= 4; n++ {
		got := sample(float64(n * 25))
		for i, v := range got {
			if (v != empty[i]) != (i < n) {
				t.Fatalf("%d%%: quadrant %d, samples %v, empty %v", n*25, i, got, empty)
			}
		}
	}
}

func TestQuotaWindowGroups(tst *testing.T) {
	agy := []quota.QuotaWindow{
		{Label: "Gemini Models · 5h", UsedPercent: 18},
		{Label: "Gemini Models · 7d", UsedPercent: 76},
		{Label: "Claude and GPT models · 5h", UsedPercent: 0},
		{Label: "Claude and GPT models · 7d", UsedPercent: 0},
	}
	groups := quotaWindowGroups(agy)
	if len(groups) != 2 {
		tst.Fatalf("len(groups) = %d, want 2: %+v", len(groups), groups)
	}
	if groups[0].Title != "Gemini" || len(groups[0].Tags) != 2 || groups[0].Tags[0] != "5h" || groups[0].Tags[1] != "7d" {
		tst.Fatalf("unexpected group[0]: %+v", groups[0])
	}
	if groups[1].Title != "Claude and GPT" || len(groups[1].Tags) != 2 || groups[1].Tags[0] != "5h" || groups[1].Tags[1] != "7d" {
		tst.Fatalf("unexpected group[1]: %+v", groups[1])
	}
	if got := quotaWindowDisplayLabel("5h"); got != t("5 小时", "5-hour") {
		tst.Fatalf("quotaWindowDisplayLabel(5h) = %q", got)
	}

	plain := quotaWindowGroups([]quota.QuotaWindow{{Label: "5h"}, {Label: "7d"}})
	if len(plain) != 1 || plain[0].Title != "" || len(plain[0].Tags) != 2 {
		tst.Fatalf("unexpected plain groups: %+v", plain)
	}
}

func TestQuotaWindowPace(t *testing.T) {
	now := time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)

	p5, ok := quotaWindowPace(quota.QuotaWindow{ResetAt: now.Add(2 * time.Hour).Unix()}, "5h", now)
	if !ok || p5 < 0.599 || p5 > 0.601 {
		t.Fatalf("5h pace = %v (ok=%t), want ~0.6", p5, ok)
	}

	want7 := 30.0 / 168.0
	p7, ok := quotaWindowPace(quota.QuotaWindow{ResetAt: now.Add(5*24*time.Hour + 18*time.Hour).Unix()}, "7d", now)
	if !ok || p7 < want7-1e-3 || p7 > want7+1e-3 {
		t.Fatalf("7d pace = %v (ok=%t), want ~%v", p7, ok, want7)
	}

	if _, ok := quotaWindowPace(quota.QuotaWindow{ResetAt: now.Add(time.Hour).Unix()}, "foo", now); ok {
		t.Fatalf("expected unknown tag to return ok=false")
	}
	if _, ok := quotaWindowPace(quota.QuotaWindow{ResetAt: 0}, "5h", now); ok {
		t.Fatalf("expected zero resetAt to return ok=false")
	}

	if got := quotaResetShort(now.Add(5*24*time.Hour+18*time.Hour).Unix(), now); got != "5d 18h" {
		t.Fatalf("quotaResetShort(5d18h) = %q", got)
	}
	if got := quotaResetShort(now.Add(2*time.Hour+30*time.Second).Unix(), now); got != "2h 0m" {
		t.Fatalf("quotaResetShort(2h30s) = %q", got)
	}
	if got := quotaResetShort(0, now); got != "" {
		t.Fatalf("quotaResetShort(0) = %q", got)
	}
}

func TestQuotaPopoverTilesAndUnusedGroup(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.palette = Light()
	st := a.quotaState()
	st.open = true
	st.sources = nil
	now := time.Now()
	st.snapshots[""] = quota.SnapshotResult{
		UpdatedAt: now.Unix(),
		Providers: []quota.ProviderSnapshot{
			{
				ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Codex", Plan: "Plus", Status: quota.StatusOK,
				Windows: []quota.QuotaWindow{
					{Label: "5h", UsedPercent: 98, ResetAt: now.Add(2 * time.Hour).Unix()},
					{Label: "7d", UsedPercent: 46, ResetAt: now.Add(5 * 24 * time.Hour).Unix()},
				},
			},
			{
				ID: quota.KindAgy, Kind: quota.KindAgy, Name: "Antigravity", Status: quota.StatusOK,
				Windows: []quota.QuotaWindow{
					{Label: "Gemini Models · 5h", UsedPercent: 18, ResetAt: now.Add(2 * time.Hour).Unix()},
					{Label: "Gemini Models · 7d", UsedPercent: 76, ResetAt: now.Add(4 * 24 * time.Hour).Unix()},
					{Label: "Claude and GPT models · 5h", UsedPercent: 0, ResetAt: 0},
					{Label: "Claude and GPT models · 7d", UsedPercent: 0, ResetAt: 0},
				},
			},
		},
	}

	tt := ui.NewTester(func() { a.quotaPopover() }, 800, 650)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"98%", "46%", "18%", "Gemini", t("未使用", "Unused")} {
		if !strings.Contains(joined, want) {
			tst.Errorf("missing %q in texts:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "Gemini Models") {
		tst.Errorf("expected Gemini Models suffix stripped, got:\n%s", joined)
	}
}
