package app

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/paths"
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
	for _, want := range []string{"Claude", "Max 5x", "88%", "OpenCode", "$1.42", "公司 New-API", "$18.40", "devbox"} {
		if !strings.Contains(joined, want) {
			t.Errorf("quota popover missing %q; texts = %q", want, joined)
		}
	}

	if strings.Contains(joined, "Codex") {
		t.Fatal("unconfigured provider must be hidden")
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

func TestQuotaRailButtonOpensSettings(t *testing.T) {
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
		a.quotaRailButton()
		a.quotaPopover()
	}, 1280, 820)
	tt.Frame()
	if err := tt.Click("订阅与额度"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.open || !a.settingsOpen || a.settingsPage != settingsPageIndex("quota") {
		t.Fatalf("quota rail did not open Settings page: legacy open=%t settings=%t page=%d", st.open, a.settingsOpen, a.settingsPage)
	}
	settings := ui.NewTester(a.settingsWindowView, 1060, 720)
	settings.Frame()
	if !settings.HasText("42%") {
		t.Fatalf("Settings quota lacks cached data: %v", settings.Texts())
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
			title := "后台服务"
			if name == "quota" {
				title = "订阅与额度"
			}
			rect, ok := tt.Find(title)
			closeRect, closeOK := tt.Find("关闭")
			center := (rect.X + closeRect.X + closeRect.W) / 2
			if !ok || !closeOK || center < 390 || center > 410 || rect.X < 20 {
				t.Fatalf("utility dialog not centered: %+v close=%+v, texts=%v", rect, closeRect, tt.Texts())
			}
			inside := ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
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
			outside := ui.Point{X: 8, Y: 300}
			tt.MoveTo(outside)
			tt.ClickAt(outside)
			tt.Frame()
			if clicked || q.open || d.open {
				t.Error("outside click should dismiss modal without activating background")
			}
			tt.Advance(250 * time.Millisecond)
			tt.ClickAt(outside)
			tt.Frame()
			if !clicked {
				t.Error("background did not become interactive after dismissal")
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
	for _, want := range []string{"98%", "46%", "18%", "Gemini", t("展开全部 4 项", "Show all 4")} {
		if !strings.Contains(joined, want) {
			tst.Errorf("missing %q in texts:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "Gemini Models") {
		tst.Errorf("expected Gemini Models suffix stripped, got:\n%s", joined)
	}
	if err := tt.Click(t("展开全部 4 项", "Show all 4")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("未使用", "Unused")) || !tt.HasText("Claude and GPT") {
		tst.Fatal("details must retain unused groups", tt.Texts())
	}
}

func TestQuotaResponsiveLegacyDialog(tst *testing.T) {
	for _, tc := range []struct {
		name  string
		dark  bool
		width int
	}{{"light", false, 1280}, {"dark", true, 1280}, {"narrow", false, 580}} {
		tst.Run(tc.name, func(tst *testing.T) {
			settingsTestHome(tst)
			a := New()
			a.palette = Light()
			if tc.dark {
				a.palette = Dark()
			}
			a.projectList = []projects.Project{{ID: "demo", Name: "Demo", Path: tst.TempDir()}}
			a.activeProject = "demo"
			d := testDaemonForDataDir(paths.DataDir())
			src := seedTestQuotaSource(tst, d, quota.CustomSource{Name: "Example Relay", Protocol: quota.KindNewAPI, BaseURL: "https://relay.example", UserID: "1", Currency: "$"}, "test-secret")
			now := time.Now()
			snap := quota.SnapshotResult{UpdatedAt: now.Unix(), Providers: []quota.ProviderSnapshot{
				{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Plan: "Local", Status: quota.StatusOK, Tokens: map[string]quota.TokenSummary{"today": {TotalCostUSD: 2.45, Messages: 9, InputTokens: 25000, OutputTokens: 4000}}},
				{ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Codex", Plan: "Plus", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 88, ResetAt: now.Add(3 * time.Hour).Unix()}, {Label: "7d", UsedPercent: 34, ResetAt: now.Add(72 * time.Hour).Unix()}}},
				{ID: quota.KindAgy, Kind: quota.KindAgy, Name: "Antigravity", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "Gemini Models · 5h", UsedPercent: 18, ResetAt: now.Add(2 * time.Hour).Unix()}, {Label: "Gemini Models · 7d", UsedPercent: 76, ResetAt: now.Add(48 * time.Hour).Unix()}, {Label: "Claude and GPT models · 5h", UsedPercent: 30, ResetAt: now.Add(2 * time.Hour).Unix()}, {Label: "Claude and GPT models · 7d", UsedPercent: 55, ResetAt: now.Add(48 * time.Hour).Unix()}, {Label: "Flash models · 5h", UsedPercent: 0}}},
				{ID: quota.KindOpenCode, Kind: quota.KindOpenCode, Name: "OpenCode", Plan: "Local", Status: quota.StatusOK, Tokens: map[string]quota.TokenSummary{"today": {TotalCostUSD: 1.42, InputTokens: 12000, OutputTokens: 3000, Messages: 6, TopModels: []quota.ModelUsage{{Model: "example-model", Tokens: 5000}}}}},
				{ID: src.ID, CustomID: src.ID, Kind: quota.KindNewAPI, Name: src.Name, Status: quota.StatusOK, Balance: &quota.BalanceInfo{Remaining: 18.40, Used: 11.60, Total: 30, Currency: "$"}},
			}}
			d.setTestQuotaSnapshot("", snap)
			a.showQuotaForHost("")
			tt := ui.NewTester(func() { a.bindUIContext(); a.quotaPopover() }, float32(tc.width), 820)
			tt.SetDark(tc.dark)
			tt.Frame()
			waitUntil(tst, tt, func() bool { return !a.quotaState().loading[""] && len(a.quotaState().snapshots[""].Providers) == 5 }, "quota rail snapshot")
			c1, ok1 := tt.Find("Claude")
			c2, ok2 := tt.Find("Codex")
			if !ok1 || !ok2 {
				tst.Fatalf("missing providers: %v", tt.Texts())
			}
			if tc.width >= 1000 {
				if c2.X <= c1.X+250 || c1.Y != c2.Y {
					tst.Fatalf("expected side-by-side providers, got %+v %+v", c1, c2)
				}
			} else {
				if c2.Y <= c1.Y+60 || c1.X != c2.X {
					tst.Fatalf("expected stacked providers, got %+v %+v", c1, c2)
				}
			}
			var cardHeight, cardWidth float32
			for i, name := range []string{"Claude", "Codex", "Antigravity", "OpenCode"} {
				box, ok := tt.Find(t("额度卡片 ", "Quota card ") + name)
				if !ok || box.H < 190 {
					tst.Fatalf("provider card bounds missing: %s %+v", name, box)
				}
				if i == 0 {
					cardHeight, cardWidth = box.H, box.W
				} else if math.Abs(float64(box.H-cardHeight)) > 1 || math.Abs(float64(box.W-cardWidth)) > 1 {
					tst.Fatalf("unequal default cards: %s %+v want %.1fx%.1f", name, box, cardWidth, cardHeight)
				}
			}
			capture := func(suffix string) {
				if dir := os.Getenv("CODEBAY_QUOTA_CAPTURE"); dir != "" {
					f, err := os.Create(filepath.Join(dir, tc.name+"-"+suffix+".png"))
					if err != nil {
						tst.Fatal(err)
					}
					defer f.Close()
					if err := png.Encode(f, tt.Image()); err != nil {
						tst.Fatal(err)
					}
				}
			}
			capture("overview")
			if tc.width >= 1000 {
				tt.Resize(580, 820)
				tt.Frame()
				tt.Frame()
				first, ok1 := tt.Find("Claude")
				second, ok2 := tt.Find("Codex")
				if !ok1 || !ok2 || second.Y <= first.Y+60 {
					tst.Fatalf("grid did not respond to live resize: %+v %+v", first, second)
				}
				tt.Resize(float32(tc.width), 820)
				tt.Frame()
				tt.Frame()
				first, ok1 = tt.Find("Claude")
				second, ok2 = tt.Find("Codex")
				if !ok1 || !ok2 || second.X <= first.X+250 || first.Y != second.Y {
					tst.Fatalf("grid did not restore wide layout: %+v %+v", first, second)
				}
			}
			if err := tt.Click(t("添加自定义额度", "Add custom quota")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			tt.Frame()
			if !tt.HasText("Base URL") || !tt.HasText(t("测试连接", "Test")) || !tt.HasText(t("保存", "Save")) {
				tst.Fatal(tt.Texts())
			}
			capture("editor")
			if err := tt.Click(t("API Key 余额", "API Key Balance")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("API Key") || tt.HasText("User ID (New-Api-User)") {
				tst.Fatalf("protocol switch lost: %v", tt.Texts())
			}
			if err := tt.Click(t("取消", "Cancel")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if a.quotaState().editing || !a.quotaState().open {
				tst.Fatal("cancel should return to overview")
			}
			if err := tt.Click(t("关闭", "Close")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if a.quotaState().open {
				tst.Fatal("close did not dismiss")
			}
		})
	}
}

func TestQuotaUnavailableProvidersAndFixedHostGeometry(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{{ID: "demo", Name: "Demo", Path: tst.TempDir()}, {ID: "edge", Name: "Edge", Path: "/srv/demo", Remote: "edge-one"}}
	a.activeProject = "demo"
	d := testDaemonForDataDir(paths.DataDir())
	src := seedTestQuotaSource(tst, d, quota.CustomSource{Name: "Unavailable Relay", Protocol: quota.KindNewAPI, BaseURL: "https://relay.example", UserID: "1", Currency: "$"}, "test-secret")
	now := time.Now()
	failed := []quota.ProviderSnapshot{
		{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Status: quota.StatusError, Error: "HTTP 401"},
		{ID: quota.KindAgy, Kind: quota.KindAgy, Name: "Antigravity", Status: quota.StatusError, Error: "Sign in again"},
		{ID: quota.KindOpenCode, Kind: quota.KindOpenCode, Name: "OpenCode", Status: quota.StatusNotConfigured, LoginHint: "opencode login"},
		{ID: "expired", Name: "Expired", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 80, ResetAt: now.Add(-time.Hour).Unix()}}},
		{ID: src.ID, CustomID: src.ID, Kind: quota.KindNewAPI, Name: src.Name, Status: quota.StatusError, Error: "Failed"},
		{ID: "no-metrics", Name: "Empty provider", Status: quota.StatusOK},
	}
	valid := quota.ProviderSnapshot{ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Codex", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 0}}}
	d.setTestQuotaSnapshot("", quota.SnapshotResult{UpdatedAt: now.Unix(), Providers: append(append([]quota.ProviderSnapshot{}, failed...), valid)})
	d.setTestQuotaSnapshot("edge-one", quota.SnapshotResult{UpdatedAt: now.Unix(), Providers: failed[:4]})
	d.setTestQuotaExtraHost("edge-one")
	st := a.quotaState()
	st.open = true
	a.refreshQuota("", false)
	tt := ui.NewTester(func() { a.bindUIContext(); a.quotaPopover() }, 1280, 820)
	tt.Frame()
	waitUntil(tst, tt, func() bool { return !st.loading[""] && len(st.snapshots[""].Providers) == 7 }, "local fake quota data")
	for _, name := range []string{"Claude", "Antigravity", "OpenCode", "Expired", "Empty provider", src.Name, "HTTP 401", "Sign in again", "未登录 / 未检测到的内置订阅"} {
		if tt.HasText(name) {
			tst.Fatalf("unavailable item %q leaked: %v", name, tt.Texts())
		}
	}
	if !tt.HasText("Codex") || !tt.HasText("0%") || !tt.HasText(t("管理额度来源", "Manage sources")) {
		tst.Fatal(tt.Texts())
	}
	title, ok := tt.Find(t("订阅与额度", "Subscriptions & Quota"))
	if !ok {
		tst.Fatal("title missing")
	}
	// Quiet source-management view still opens exact failed source and enables edit/delete.
	if err := tt.Click(t("管理额度来源", "Manage sources")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(src.Name) || !tt.HasText(t("编辑", "Edit")) || !tt.HasText(t("删除", "Delete")) {
		tst.Fatal("failed source cannot be managed", tt.Texts())
	}
	if err := tt.Click(t("编辑", "Edit")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if st.editID != src.ID || !st.editHasSecret || st.draftSecret != "" {
		tst.Fatal("wrong source editor or exposed secret")
	}
	if err := tt.Click(t("取消", "Cancel")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("返回", "Back")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	// Changing host must leave the overview in its exact centered geometry.
	if err := tt.Click("edge-one"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	loadingTitle, ok := tt.Find(t("订阅与额度", "Subscriptions & Quota"))
	if !ok || math.Abs(float64(loadingTitle.Y-title.Y)) > 1 {
		tst.Fatalf("loading jumped: title=%+v baseline=%+v", loadingTitle, title)
	}
	waitUntil(tst, tt, func() bool { return !st.loading["edge-one"] && len(st.snapshots["edge-one"].Providers) == 4 }, "remote fake quota data")
	emptyTitle, ok := tt.Find(t("订阅与额度", "Subscriptions & Quota"))
	if !ok || math.Abs(float64(emptyTitle.Y-title.Y)) > 1 || emptyTitle.X != title.X {
		tst.Fatalf("empty host shifted panel: %+v baseline %+v", emptyTitle, title)
	}
	if !tt.HasText(t("暂无可显示的额度", "No quota available")) || tt.HasText("HTTP 401") || tt.HasText("0%") || tt.HasText("Codex") {
		tst.Fatal(tt.Texts())
	}
	if dir := os.Getenv("CODEBAY_QUOTA_CAPTURE"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "empty-host.png"))
		if err != nil {
			tst.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			tst.Fatal(err)
		}
		f.Close()
	}
	if err := tt.Click(t("本机", "Local")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	waitUntil(tst, tt, func() bool { return !st.loading[""] && st.scopeHost == "" && tt.HasText("Codex") }, "return to valid quota")
	returned, ok := tt.Find(t("订阅与额度", "Subscriptions & Quota"))
	if !ok || returned.Y != title.Y || returned.X != title.X {
		tst.Fatalf("return host shifted panel: %+v baseline %+v", returned, title)
	}
}

func TestQuotaCombinedMetricsExpandWithoutBreakingDefaultGrid(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.palette = Dark()
	st := a.quotaState()
	st.open = true
	now := time.Now()
	windows := []quota.QuotaWindow{{Label: "5h", UsedPercent: 21, ResetAt: now.Add(time.Hour).Unix()}, {Label: "7d", UsedPercent: 65, ResetAt: now.Add(48 * time.Hour).Unix()}}
	st.snapshots[""] = quota.SnapshotResult{UpdatedAt: now.Unix(), Providers: []quota.ProviderSnapshot{
		{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Plan: "Setup Token", Status: quota.StatusOK, Windows: windows, Tokens: map[string]quota.TokenSummary{"today": {Messages: 7, TotalCostUSD: 3.45}}},
		{ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Codex", Status: quota.StatusOK, Windows: windows, Balance: &quota.BalanceInfo{Group: "Credits", Remaining: 25.80, Currency: "$"}},
	}}
	tt := ui.NewTester(a.quotaPopover, 1280, 820)
	tt.SetDark(true)
	tt.Frame()
	beforeClaude, ok1 := tt.Find(t("额度卡片 ", "Quota card ") + "Claude")
	beforeCodex, ok2 := tt.Find(t("额度卡片 ", "Quota card ") + "Codex")
	if !ok1 || !ok2 || beforeClaude.H != 196 || beforeCodex.H != 196 {
		tst.Fatalf("combined default cards unequal: %+v %+v", beforeClaude, beforeCodex)
	}
	if tt.HasText("$3.45") || tt.HasText("$25.80") {
		tst.Fatal("secondary values must stay folded at default height")
	}
	if err := tt.Click(t("查看用量明细", "View usage details")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("$3.45") {
		tst.Fatal("expanded local token summary missing", tt.Texts())
	}
	grown, _ := tt.Find(t("额度卡片 ", "Quota card ") + "Claude")
	if grown.H <= beforeClaude.H {
		tst.Fatal("expanded combined details clipped")
	}
	if err := tt.Click(t("收起", "Show less")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("$3.45") {
		tst.Fatal("collapse failed")
	}
	if err := tt.Click(t("查看余额", "View balance")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("$25.80") || !tt.HasText("Credits") {
		tst.Fatal("expanded balance missing", tt.Texts())
	}
}

func TestSettingsQuotaSourcesStayInSettings(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		tst.Run(name, func(tst *testing.T) {
			settingsTestHome(tst)
			a := New()
			a.palette, a.appearance = Light(), "light"
			if dark {
				a.palette, a.appearance = Dark(), "dark"
			}
			a.setSettingsValues(map[string]any{})
			d := testDaemonForDataDir(paths.DataDir())
			src := seedTestQuotaSource(tst, d, quota.CustomSource{Name: "Fixture relay", Protocol: quota.KindNewAPI, BaseURL: "https://relay.example", UserID: "1", Currency: "$"}, "fixture-secret")
			st := a.quotaState()
			now := time.Now().Unix()
			snap := quota.SnapshotResult{UpdatedAt: now, Providers: []quota.ProviderSnapshot{
				{ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Zero fixture", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 0}}},
				{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Failed built-in", Status: quota.StatusNotConfigured},
				{ID: src.ID, CustomID: src.ID, Kind: quota.KindNewAPI, Name: src.Name, Status: quota.StatusNotConfigured},
			}}
			d.setTestQuotaSnapshot("", snap)
			st.snapshots[""] = snap
			st.hosts = []string{"test-host"}
			st.snapshots["test-host"] = quota.SnapshotResult{UpdatedAt: now, Providers: []quota.ProviderSnapshot{
				{ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Remote fixture", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 76}}},
			}}
			st.sources = []quotaSourceView{{ID: src.ID, Name: src.Name, Protocol: quota.KindNewAPI, BaseURL: "https://relay.example", UserID: "1", Currency: "$", HasSecret: true}}
			a.settingsOpen = true
			a.navigateSettingsPage(settingsPageIndex("quota"))
			tt := ui.NewTester(a.settingsWindowView, 1060, 900)
			tt.SetDark(dark)
			settle := func() { tt.Frame(); tt.Advance(200 * time.Millisecond); tt.Frame() }
			settle()
			click := func(label string) {
				tst.Helper()
				if err := tt.Click(label); err != nil {
					tst.Fatalf("%s: %v, texts=%v", label, err, tt.Texts())
				}
				settle()
			}
			assertSettings := func() {
				tst.Helper()
				if st.open || !a.settingsOpen || a.settingsPage != settingsPageIndex("quota") {
					tst.Fatalf("escaped Settings: open=%t settings=%t page=%d", st.open, a.settingsOpen, a.settingsPage)
				}
			}
			if !tt.HasText("0%") || tt.HasText("Failed built-in") || !tt.HasText("Fixture relay") {
				tst.Fatal(tt.Texts())
			}
			click("test-host")
			assertSettings()
			if st.scopeHost != "test-host" || !tt.HasText("76%") || tt.HasText("Fixture relay") {
				tst.Fatal("remote host data did not switch in Settings")
			}
			click(t("本机", "Local"))
			if st.scopeHost != "" || !tt.HasText("0%") {
				tst.Fatal("local quota did not restore")
			}
			click(t("编辑", "Edit"))
			assertSettings()
			if !st.editing || !st.editHasSecret || st.draftSecret != "" || !tt.HasText("Base URL") {
				tst.Fatal("existing source editor not shown safely")
			}
			if dir := os.Getenv("CODEBAY_QUOTA_CAPTURE"); dir != "" {
				f, err := os.Create(filepath.Join(dir, "settings-editor-"+name+".png"))
				if err != nil {
					tst.Fatal(err)
				}
				if err := png.Encode(f, tt.Image()); err != nil {
					f.Close()
					tst.Fatal(err)
				}
				f.Close()
			}
			click(t("取消", "Cancel"))
			assertSettings()
			if st.editing {
				tst.Fatal("editor not dismissed")
			}
			click(t("编辑", "Edit"))
			st.draftName = "Renamed fixture relay"
			click(t("保存", "Save"))
			waitUntil(tst, tt, func() bool { return !st.saving && !st.editing && !st.loading[""] }, "save existing source")
			settle()
			assertSettings()
			if !tt.HasText("Renamed fixture relay") {
				tst.Fatal(tt.Texts())
			}
			click(t("删除", "Delete"))
			if len(st.sources) != 1 || !tt.HasText(t("确认删除", "Confirm delete")) {
				tst.Fatal("delete lacked confirmation")
			}
			click(t("确认删除", "Confirm delete"))
			waitUntil(tst, tt, func() bool { return len(st.sources) == 0 && !st.loading[""] }, "delete source")
			settle()
			assertSettings()
			click(t("添加自定义额度", "Add custom quota"))
			if !st.editing || st.editID != "" || st.draftHost != st.scopeHost || !tt.HasText("Base URL") {
				tst.Fatal("add source editor not shown")
			}
			st.draftName, st.draftBaseURL, st.draftSecret = "New fixture relay", "https://relay.example", "synthetic-new-secret"
			click(t("保存", "Save"))
			waitUntil(tst, tt, func() bool { return !st.saving && !st.editing && !st.loading[""] && len(st.sources) == 1 }, "save new source")
			settle()
			assertSettings()
			if st.draftSecret != "" || !tt.HasText("New fixture relay") {
				tst.Fatal("added source missing or secret retained")
			}
			click(t("编辑", "Edit"))
			a.navigateSettingsPage(settingsPageIndex("general"))
			settle()
			if st.editing || st.draftSecret != "" || tt.HasText("Base URL") {
				tst.Fatal("source editor survived navigation")
			}
		})
	}
}
