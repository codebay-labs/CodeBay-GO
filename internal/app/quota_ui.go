package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
)

const (
	quotaPopoverWidth    float32 = 420
	quotaPopoverMaxH     float32 = 576
	quotaRefreshCooldown         = 5 * time.Second
	quotaCacheNamespace          = "quota_snap_v4"
)

type quotaUIState struct {
	open         bool
	scopeHost    string // "" = local machine, otherwise SSH remote host
	loading      map[string]bool
	lastManualAt map[string]time.Time
	snapshots    map[string]quota.SnapshotResult
	fetchErr     map[string]string

	tokenPeriods map[string]string // providerID -> "today" | "7d" | "30d"
	agyExpanded  bool

	// Custom source editor (inline view inside the same popover).
	editing        bool
	editID         string
	editHasSecret  bool
	draftName      string
	draftProtocol  string
	draftBaseURL   string
	draftSecret    string
	draftUserID    string
	draftQuotaUnit string
	draftCurrency  string
	draftHost      string
	formErr        string
	testBusy       bool
	testResult     *quota.ProviderSnapshot

	service *quota.Service
	store   *quota.Store
	sources []quota.CustomSource
	loaded  bool
}

func (a *App) quotaState() *quotaUIState {
	if a.quota == nil {
		a.quota = &quotaUIState{
			loading:      map[string]bool{},
			lastManualAt: map[string]time.Time{},
			snapshots:    map[string]quota.SnapshotResult{},
			fetchErr:     map[string]string{},
			tokenPeriods: map[string]string{},
			service:      quota.NewService(),
			store:        quota.NewStore(),
		}
	}
	if !a.quota.loaded {
		a.quota.loaded = true
		if list, err := a.quota.store.List(); err == nil {
			a.quota.sources = list
		}
		a.restoreCachedQuotaSnapshots()
	}
	return a.quota
}

func (a *App) hydrateQuotaCache(host string) {
	if a.remoteCache == nil || a.quota == nil {
		return
	}
	if _, exists := a.quota.snapshots[host]; exists {
		return
	}
	if raw, ok := a.remoteCache.Get(quotaCacheNamespace, host); ok {
		var snap quota.SnapshotResult
		if json.Unmarshal([]byte(raw), &snap) == nil && len(snap.Providers) > 0 {
			a.quota.snapshots[host] = snap
		}
	}
}

func (a *App) restoreCachedQuotaSnapshots() {
	if a.remoteCache == nil || a.quota == nil {
		return
	}
	for _, h := range a.quotaScopeHosts() {
		a.hydrateQuotaCache(h)
	}
}

// hydrateAllQuotaCaches loads persisted local and remote quota snapshots into
// memory so the rail badge and popover open instantaneously without a spinner.
func (a *App) hydrateAllQuotaCaches() {
	if a.remoteCache == nil {
		return
	}
	_ = a.quotaState()
	a.restoreCachedQuotaSnapshots()
}

func (a *App) persistQuotaSnapshot(host string, snap quota.SnapshotResult) {
	if a.remoteCache == nil {
		return
	}
	if raw, err := json.Marshal(snap); err == nil {
		a.remoteCache.Put(quotaCacheNamespace, host, string(raw))
	}
}

// quotaScopeHosts returns "" (local) followed by every unique configured SSH host.
func (a *App) quotaScopeHosts() []string {
	hosts := []string{""}
	seen := map[string]bool{"": true}
	for _, p := range a.projectList {
		h := strings.TrimSpace(p.Remote)
		if h != "" && !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// toggleQuotaPopover opens or closes the bottom-left subscription usage popover.
func (a *App) toggleQuotaPopover() {
	st := a.quotaState()
	if st.open {
		st.open = false
		st.editing = false
		return
	}
	st.open = true
	st.editing = false
	// Default scope follows the active project (local vs SSH remote host).
	if p, ok := a.project(a.activeProject); ok {
		st.scopeHost = strings.TrimSpace(p.Remote)
	}
	a.refreshQuota(st.scopeHost, false)
}

// quotaHighWater returns the peak utilization across the active scope's cached
// snapshot, driving the subtle warning dot on the Activity Rail icon.
func (a *App) quotaHighWater() float64 {
	host := ""
	if p, ok := a.project(a.activeProject); ok {
		host = strings.TrimSpace(p.Remote)
	}
	if a.quota == nil && a.remoteCache != nil {
		a.hydrateAllQuotaCaches()
	}
	if a.quota == nil {
		return 0
	}
	a.hydrateQuotaCache(host)
	if snap, ok := a.quota.snapshots[host]; ok {
		return quota.HighWaterPercent(snap.Providers)
	}
	return 0
}

// quotaRailButton draws the subscription & usage gauge button directly above
// the theme switcher in the Activity Rail.
func (a *App) quotaRailButton(c *ui.Context) {
	p := a.palette
	open := a.quota != nil && a.quota.open
	peak := a.quotaHighWater()
	tip := t("订阅与额度", "Subscriptions & Quota")
	if peak >= 85 {
		tip += fmt.Sprintf(t("（最高已用 %.0f%%）", " (peak %.0f%% used)"), peak)
	}
	btn := ui.ButtonBase(c).Width(36).Height(32).Radius(8).Shrink(0).
		Justify(ui.Center).AlignItems(ui.Center).Label(t("订阅与额度", "Quota")).
		Transition(ui.ElementTransition{Duration: 140 * time.Millisecond, Colors: true, Shadows: true})
	a.railTooltip(c, btn, tip)
	colour := p.RailToolGlyph
	if open || btn.Hovered() {
		btn.Background(p.RailToolHover)
		colour = p.RailToolGlyphHover
	}
	btn.Children(func() {
		if svg := Chrome("gauge"); svg != nil {
			ui.Icon(c, svg).Size(18, 18).TextColor(colour)
		}
		if peak >= 85 {
			dot := p.Amber
			if peak >= 95 {
				dot = p.Red
			}
			ui.Box(c).Absolute().Top(6).Right(7).Width(5).Height(5).Radius(2.5).
				Background(dot).Shadow(0, 0, 0, 1.5, p.Rail)
		}
	})
	if btn.Clicked() {
		a.toggleQuotaPopover()
	}
}

// refreshQuota fetches built-in and custom quota snapshots for host ("" = local).
func (a *App) refreshQuota(host string, force bool) {
	st := a.quotaState()
	a.hydrateQuotaCache(host)
	if st.loading[host] {
		return
	}
	if force {
		if last, ok := st.lastManualAt[host]; ok && time.Since(last) < quotaRefreshCooldown {
			return
		}
		st.lastManualAt[host] = time.Now()
	} else if snap, ok := st.snapshots[host]; ok && snap.UpdatedAt > 0 {
		if time.Since(time.Unix(snap.UpdatedAt, 0)) < quota.SnapshotCacheTTL(snap) {
			return
		}
	}

	allCustom, _ := st.store.ListWithSecrets()
	var scopedCustom []quota.CustomSource
	for _, src := range allCustom {
		if strings.TrimSpace(src.RemoteHost) == host {
			scopedCustom = append(scopedCustom, src)
		}
	}

	st.loading[host] = true
	st.fetchErr[host] = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var result quota.SnapshotResult
		var fetchErr error
		if host == "" {
			result = st.service.Snapshot(ctx, scopedCustom, force)
		} else {
			result, fetchErr = a.fetchRemoteQuota(ctx, host, scopedCustom, force)
		}
		result.Host = host
		a.post(func() {
			st.loading[host] = false
			if fetchErr != nil {
				st.fetchErr[host] = fetchErr.Error()
				return
			}
			merged := quota.MergeStaleFallback(st.snapshots[host], result)
			st.snapshots[host] = merged
			a.persistQuotaSnapshot(host, merged)
		})
	}()
}

func (a *App) fetchRemoteQuota(ctx context.Context, host string, custom []quota.CustomSource, force bool) (quota.SnapshotResult, error) {
	b := a.remoteBackendFor(host)
	if b == nil {
		var err error
		b, err = a.ensureRemoteBackend(host)
		if err != nil {
			return quota.SnapshotResult{}, err
		}
		// ensureRemoteBackend may spend several seconds shipping an updated
		// remote daemon; give the RPC its own fresh budget once connected.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
	}
	var out quota.SnapshotResult
	err := b.transport.rpc(ctx, protocol.MethodQuotaSnapshot, map[string]any{
		"custom": custom,
		"force":  force,
	}, &out)
	return out, err
}

func (a *App) testQuotaCustomSource(src quota.CustomSource) {
	st := a.quotaState()
	if st.testBusy {
		return
	}
	st.testBusy = true
	st.formErr = ""
	st.testResult = nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var snap quota.ProviderSnapshot
		var err error
		if strings.TrimSpace(src.RemoteHost) == "" {
			snap = st.service.TestCustom(ctx, src)
		} else {
			b := a.remoteBackendFor(src.RemoteHost)
			if b == nil {
				b, err = a.ensureRemoteBackend(src.RemoteHost)
			}
			if err == nil {
				err = b.transport.rpc(ctx, protocol.MethodQuotaTest, map[string]any{"source": src}, &snap)
			}
		}
		a.post(func() {
			st.testBusy = false
			if err != nil {
				st.formErr = err.Error()
				return
			}
			st.testResult = &snap
			if snap.Status != quota.StatusOK && snap.Error != "" {
				st.formErr = snap.Error
			}
		})
	}()
}

// quotaPopover renders the floating bottom-left subscription & balance card.
func (a *App) quotaPopover(c *ui.Context) {
	if a.quota == nil || !a.quota.open {
		return
	}
	st := a.quotaState()
	p := a.palette

	shadow := hexa(0x000000, 0.22)
	if p.Dark {
		shadow = hexa(0x000000, 0.52)
	}
	ui.Overlay(c, func() {
		panel := ui.Column(c).Absolute().Left(activityRailWidth+10).Bottom(14).
			Width(quotaPopoverWidth).MaxHeight(quotaPopoverMaxH).
			Radius(16).Background(p.Surface).Border(1, p.CardEdge).
			Shadow(0, 12, 34, 0, shadow).Clip()
		panel.Children(func() {
			if st.editing {
				a.quotaEditorView(c, st)
				return
			}
			a.quotaOverviewView(c, st)
		})
		if panel.PressedOutside() {
			st.open = false
			st.editing = false
		}
	})
}

func (a *App) quotaOverviewView(c *ui.Context, st *quotaUIState) {
	p := a.palette
	host := st.scopeHost
	a.hydrateQuotaCache(host)
	snap := st.snapshots[host]
	busy := st.loading[host]
	hosts := a.quotaScopeHosts()

	// Header
	ui.Column(c).FillWidth().Padding(14, 16, 10, 16).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, t("订阅与额度", "Subscriptions & Quota")).FontSize(14).Bold().TextColor(p.Ink)
				sub := quotaUpdatedLabel(snap.UpdatedAt, busy)
				if errText := st.fetchErr[host]; errText != "" {
					sub = errText
				}
				subColor := p.Faint
				if st.fetchErr[host] != "" {
					subColor = p.Red
				}
				ui.Text(c, sub).FontSize(10.5).TextColor(subColor).SingleLine().Ellipsis("…")
			})
			// Refresh icon button
			refreshBtn := ui.ButtonBase(c).Width(28).Height(28).Radius(8).
				Justify(ui.Center).AlignItems(ui.Center).
				Label(t("刷新额度", "Refresh quota")).Tooltip(t("立即刷新（5 秒冷却防限流）", "Refresh now (5s cooldown)"))
			if refreshBtn.Hovered() {
				refreshBtn.Background(p.Hover)
			}
			refreshBtn.Children(func() {
				if busy {
					ui.Spinner(c).FontSize(12)
				} else if svg := Chrome("refresh"); svg != nil {
					ui.Icon(c, svg).Size(14, 14).TextColor(p.Muted)
				}
			})
			if refreshBtn.Clicked() && !busy {
				a.refreshQuota(host, true)
			}
			// Add custom source button
			addBtn := ui.ButtonBase(c).Height(28).Padding(0, 10).Gap(4).Radius(8).
				Background(p.Chip).Justify(ui.Center).AlignItems(ui.Center).
				Label(t("添加自定义额度", "Add custom quota"))
			if addBtn.Hovered() {
				addBtn.Background(p.ChipHover)
			}
			addBtn.Children(func() {
				if svg := Chrome("plus"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Ink)
				}
				ui.Text(c, t("添加", "Add")).FontSize(11.5).FontWeight(500).TextColor(p.Ink)
			})
			if addBtn.Clicked() {
				a.openQuotaEditor(nil)
			}
		})

		// Scope switcher (only shown when SSH remote projects exist).
		if len(hosts) > 1 {
			ui.Row(c).FillWidth().Padding(2).Gap(2).Radius(9).Background(p.Chip).AlignItems(ui.Center).Children(func() {
				for _, h := range hosts {
					h := h
					label := t("本机", "Local")
					if h != "" {
						label = h
					}
					on := st.scopeHost == h
					seg := ui.ButtonBase(c).Height(24).Grow(1).Padding(0, 8).Radius(7).
						Justify(ui.Center).AlignItems(ui.Center).Label(label)
					if on {
						seg.Background(p.Surface).Shadow(0, 1, 2, 0, hexa(0x000000, 0.08))
					} else if seg.Hovered() {
						seg.Background(p.Hover)
					}
					ink := p.Muted
					if on {
						ink = p.Ink
					}
					seg.Children(func() {
						txt := ui.Text(c, label).FontSize(11).TextColor(ink).SingleLine().Ellipsis("…")
						if on {
							txt.FontWeight(600)
						}
					})
					if seg.Clicked() && !on {
						st.scopeHost = h
						a.refreshQuota(h, false)
					}
				}
			})
		}
	})

	ui.Box(c).FillWidth().Height(1).Background(p.Hairline)

	// Scrollable body
	ui.Scroll(c).FillWidth().MaxHeight(quotaPopoverMaxH - 96).Children(func() {
		ui.Column(c).FillWidth().Padding(12, 14, 14, 14).Gap(10).Children(func() {
			var activeBuiltins, unconfiguredBuiltins, customCards []quota.ProviderSnapshot
			for _, prov := range snap.Providers {
				if prov.CustomID != "" {
					customCards = append(customCards, prov)
					continue
				}
				if prov.Status == quota.StatusNotConfigured {
					unconfiguredBuiltins = append(unconfiguredBuiltins, prov)
				} else {
					activeBuiltins = append(activeBuiltins, prov)
				}
			}

			if len(snap.Providers) == 0 && busy {
				ui.Row(c).FillWidth().Padding(24, 12).Gap(8).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).FontSize(13)
					ui.Text(c, t("正在查询订阅与额度…", "Checking subscriptions & balances…")).FontSize(12).TextColor(p.Muted)
				})
				return
			}

			// Active built-in subscription cards.
			for _, prov := range activeBuiltins {
				a.quotaProviderCard(c, st, prov)
			}

			// Custom relay cards (New-API / One-API / API Key).
			a.quotaCustomSection(c, st, customCards, host)

			// Collapsed unconfigured built-ins footer so the popover stays clean.
			if len(unconfiguredBuiltins) > 0 {
				a.quotaUnconfiguredRow(c, unconfiguredBuiltins)
			}
		})
	})
}

func (a *App) quotaProviderCard(c *ui.Context, st *quotaUIState, prov quota.ProviderSnapshot) {
	p := a.palette
	cardBg := p.Tile
	if p.Dark {
		cardBg = p.Raised
	}
	ui.Column(c).FillWidth().Padding(11, 13).Radius(12).Gap(8).
		Background(cardBg).Border(1, p.Hairline).Children(func() {
		// Card header
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			a.agentMarkChip(c, prov.Kind, 24)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, prov.Name).FontSize(12.5).FontWeight(600).TextColor(p.Ink)
					if prov.Plan != "" {
						a.quotaPill(c, prov.Plan, p.Chip, p.Muted)
					}
					if prov.Stale {
						tip := prov.Error
						if tip == "" {
							tip = t("接口限流或超时，当前展示上次缓存数据", "Rate limited or offline — showing cached data")
						}
						a.quotaPillTooltip(c, t("缓存", "Cached"), mixColor(p.Chip, p.Amber, 0.2), p.Amber, tip)
					}
				})
			})
			if len(prov.Tokens) > 0 && prov.Status == quota.StatusOK {
				a.quotaPeriodTabs(c, st, prov)
			}
		})

		// Error state (when no cached data exists).
		if prov.Status != quota.StatusOK && !prov.Stale {
			msg := prov.Error
			if msg == "" {
				msg = t("暂时无法获取数据", "Could not fetch usage")
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if svg := Chrome("alert"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Amber)
				}
				ui.Text(c, msg).FontSize(11).TextColor(p.Muted).Grow(1).MaxLines(2).Tooltip(msg)
			})
			return
		}

		// Rolling windows (Claude / Codex / Antigravity).
		if len(prov.Windows) > 0 {
			limit := len(prov.Windows)
			canToggle := prov.Kind == quota.KindAgy && len(prov.Windows) > 4
			if canToggle && !st.agyExpanded {
				limit = 4
			}
			for i := 0; i < limit; i++ {
				a.quotaWindowBar(c, prov.Windows[i])
			}
			if canToggle {
				toggleLabel := fmt.Sprintf(t("展开全部 %d 项", "Show all %d"), len(prov.Windows))
				if st.agyExpanded {
					toggleLabel = t("收起", "Show less")
				}
				more := ui.ButtonBase(c).Height(20).Padding(0, 4).Radius(5).Label(toggleLabel)
				if more.Hovered() {
					more.Background(p.Hover)
				}
				more.Children(func() {
					ui.Text(c, toggleLabel).FontSize(10.5).TextColor(p.Muted)
				})
				if more.Clicked() {
					st.agyExpanded = !st.agyExpanded
				}
			}
		}

		// Local token & cost summary (OpenCode, or Claude setup-token / local log fallback).
		if len(prov.Tokens) > 0 {
			if len(prov.Windows) > 0 {
				ui.Box(c).FillWidth().Height(1).Background(p.Hairline)
			}
			a.quotaTokenSummaryView(c, st, prov)
			if prov.Kind == quota.KindClaude && len(prov.Windows) == 0 {
				hint := t("来自本地会话日志估算", "Estimated from local session transcripts")
				if prov.Plan == "Setup Token" {
					hint = t("setup-token 窗口探测失败，已展示本地统计；完整权限可运行 claude auth login", "setup-token window probe unavailable — showing local logs; run claude auth login for full scope")
				}
				ui.Text(c, hint).FontSize(10).TextColor(p.Faint).SingleLine().Ellipsis("…").Tooltip(hint)
			}
		}

		// Optional balance footer (Claude Extra Usage / Codex Credits).
		if prov.Balance != nil {
			a.quotaSubBalanceRow(c, prov.Balance)
		}
	})
}

func (a *App) quotaWindowBar(c *ui.Context, w quota.QuotaWindow) {
	p := a.palette
	pct := w.UsedPercent
	barColor := quotaLevelColor(p, pct)
	resetStr := quota.FormatReset(w.ResetAt, time.Now(), isChinese())
	displayLabel := quotaWindowDisplayLabel(w.Label)

	col := ui.Column(c).FillWidth().Gap(4)
	if w.Detail != "" {
		col.Tooltip(w.Detail)
	}
	col.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, displayLabel).FontSize(11).TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…")
			if resetStr != "" {
				ui.Text(c, resetStr).FontSize(10).TextColor(p.Faint).Shrink(0)
			}
			ui.Text(c, fmt.Sprintf("%.0f%%", pct)).Font(homeMonoFont).FontSize(11.5).Bold().TextColor(barColor).Shrink(0)
		})
		a.quotaProgressBar(c, pct, barColor)
	})
}

func (a *App) quotaProgressBar(c *ui.Context, pct float64, fill ui.Color) {
	p := a.palette
	track := mixColor(p.Hairline, p.Ink, 0.08)
	if p.Dark {
		track = mixColor(p.Hairline, p.Ink, 0.14)
	}
	ratio := float32(math.Max(0, math.Min(100, pct)) / 100.0)
	lightEnd := mixColor(fill, ui.RGB(255, 255, 255), 0.18)
	ui.Box(c).FillWidth().Height(6).Draw(func(pt *ui.Painter, r ui.Rect) {
		rad := r.H / 2
		pt.Fill(r, track, rad)
		if ratio <= 0 {
			return
		}
		fw := r.W * ratio
		if fw < r.H {
			fw = r.H
		}
		if fw > r.W {
			fw = r.W
		}
		fr := ui.Rect{X: r.X, Y: r.Y, W: fw, H: r.H}
		pt.FillGradient(fr, ui.LinearGradient{
			From:  fill,
			To:    lightEnd,
			Angle: 90,
			Oklab: true,
		}, rad)
	})
}

func (st *quotaUIState) periodFor(prov quota.ProviderSnapshot) string {
	if st.tokenPeriods != nil {
		if p := st.tokenPeriods[prov.ID]; p != "" {
			return p
		}
	}
	// Default to the freshest non-empty period so remote hosts used yesterday
	// don't look blank on first open.
	for _, p := range []string{"today", "7d", "30d"} {
		if s, ok := prov.Tokens[p]; ok && s.Messages > 0 {
			return p
		}
	}
	return "today"
}

func (a *App) quotaPeriodTabs(c *ui.Context, st *quotaUIState, prov quota.ProviderSnapshot) {
	p := a.palette
	active := st.periodFor(prov)
	periods := [][2]string{
		{"today", t("今日", "Today")},
		{"7d", t("7天", "7d")},
		{"30d", t("30天", "30d")},
	}
	ui.Row(c).Padding(2).Gap(2).Radius(7).Background(p.Chip).AlignItems(ui.Center).Shrink(0).Children(func() {
		for _, item := range periods {
			id, lbl := item[0], item[1]
			on := active == id
			btn := ui.ButtonBase(c).Height(19).Padding(0, 6).Radius(5).
				Justify(ui.Center).AlignItems(ui.Center).Label(lbl)
			if on {
				btn.Background(p.Surface)
			} else if btn.Hovered() {
				btn.Background(p.Hover)
			}
			ink := p.Muted
			if on {
				ink = p.Ink
			}
			btn.Children(func() {
				txt := ui.Text(c, lbl).FontSize(10).TextColor(ink)
				if on {
					txt.FontWeight(600)
				}
			})
			if btn.Clicked() {
				if st.tokenPeriods == nil {
					st.tokenPeriods = map[string]string{}
				}
				st.tokenPeriods[prov.ID] = id
			}
		}
	})
}

func (a *App) quotaTokenSummaryView(c *ui.Context, st *quotaUIState, prov quota.ProviderSnapshot) {
	p := a.palette
	sum := prov.Tokens[st.periodFor(prov)]
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Baseline).Children(func() {
			ui.Text(c, fmt.Sprintf("$%.2f", sum.TotalCostUSD)).Font(homeMonoFont).FontSize(16).Bold().TextColor(p.Ink)
			ui.Text(c, fmt.Sprintf(t("%d 次回复", "%d replies"), sum.Messages)).FontSize(10.5).TextColor(p.Faint)
			ui.Spacer(c)
			ui.Text(c, formatCompactTokens(sum.InputTokens+sum.OutputTokens)+" tokens").Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted)
		})
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			a.quotaMiniStat(c, t("输入", "Input"), formatCompactTokens(sum.InputTokens))
			a.quotaMiniStat(c, t("输出", "Output"), formatCompactTokens(sum.OutputTokens))
			a.quotaMiniStat(c, t("缓存命中", "Cache"), formatCompactTokens(sum.CacheReadTokens))
		})
		if len(sum.TopModels) > 0 {
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				for idx, m := range sum.TopModels {
					if idx >= 2 {
						break
					}
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, m.Model).Font(homeMonoFont).FontSize(10).TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…")
						ui.Text(c, formatCompactTokens(m.Tokens)).Font(homeMonoFont).FontSize(10).TextColor(p.Faint)
						if m.CostUSD > 0 {
							ui.Text(c, fmt.Sprintf("$%.2f", m.CostUSD)).Font(homeMonoFont).FontSize(10).TextColor(p.Ink)
						}
					})
				}
			})
		}
	})
}

func (a *App) quotaMiniStat(c *ui.Context, label, value string) {
	p := a.palette
	ui.Column(c).Grow(1).Padding(5, 7).Radius(7).Background(p.Chip).Gap(1).Children(func() {
		ui.Text(c, label).FontSize(9.5).TextColor(p.Faint)
		ui.Text(c, value).Font(homeMonoFont).FontSize(11).FontWeight(600).TextColor(p.Ink)
	})
}

func (a *App) quotaSubBalanceRow(c *ui.Context, bal *quota.BalanceInfo) {
	p := a.palette
	ui.Row(c).FillWidth().Padding(4, 0, 0, 0).Gap(6).AlignItems(ui.Center).Children(func() {
		label := bal.Group
		if label == "" {
			label = t("余额", "Balance")
		}
		ui.Text(c, label).FontSize(10.5).TextColor(p.Faint).Grow(1)
		if bal.Unlimited {
			ui.Text(c, t("无限额度", "Unlimited")).FontSize(10.5).TextColor(p.Green)
		} else if bal.Total > 0 {
			ui.Text(c, fmt.Sprintf("%s%.2f / %s%.2f", bal.Currency, bal.Used, bal.Currency, bal.Total)).
				Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted)
		} else {
			ui.Text(c, fmt.Sprintf("%s%.2f", bal.Currency, bal.Remaining)).
				Font(homeMonoFont).FontSize(10.5).TextColor(p.Ink)
		}
	})
}

func (a *App) quotaCustomSection(c *ui.Context, st *quotaUIState, cards []quota.ProviderSnapshot, host string) {
	p := a.palette
	// Also surface saved custom sources for this host that haven't returned a snapshot yet.
	cardByID := map[string]quota.ProviderSnapshot{}
	for _, card := range cards {
		cardByID[card.CustomID] = card
	}
	var scoped []quota.CustomSource
	for _, src := range st.sources {
		if strings.TrimSpace(src.RemoteHost) == host {
			scoped = append(scoped, src)
		}
	}

	if len(scoped) == 0 {
		btn := ui.ButtonBase(c).FillWidth().Padding(10, 12).Radius(12).Gap(6).
			Justify(ui.Center).AlignItems(ui.Center).
			Background(p.Chip).Border(1, p.Hairline).
			Label(t("添加 New-API 或自定义中转站", "Add New-API or custom relay"))
		if btn.Hovered() {
			btn.Background(p.ChipHover)
		}
		btn.Children(func() {
			if svg := Chrome("plus"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
			}
			ui.Text(c, t("添加 New-API / 自定义中转站额度", "Add New-API / custom relay balance")).
				FontSize(11.5).TextColor(p.Muted)
		})
		if btn.Clicked() {
			a.openQuotaEditor(nil)
		}
		return
	}

	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Padding(2, 2, 0, 2).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("自定义中转站", "Custom Relays")).FontSize(10.5).FontWeight(600).TextColor(p.Faint).Grow(1)
		})
		for _, src := range scoped {
			src := src
			card, ok := cardByID[src.ID]
			if !ok {
				card = quota.ProviderSnapshot{
					ID: src.ID, CustomID: src.ID, Kind: src.Protocol,
					Name: src.Name, Subtitle: src.BaseURL, Status: quota.StatusError,
					Error: t("尚未刷新", "Not fetched yet"),
				}
			}
			a.quotaCustomCard(c, st, src, card)
		}
	})
}

func (a *App) quotaCustomCard(c *ui.Context, st *quotaUIState, src quota.CustomSource, card quota.ProviderSnapshot) {
	p := a.palette
	cardBg := p.Tile
	if p.Dark {
		cardBg = p.Raised
	}
	box := ui.Column(c).FillWidth().Padding(11, 13).Radius(12).Gap(8).
		Background(cardBg).Border(1, p.Hairline)
	hovered := box.Hovered()
	box.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			// Badge
			ui.Box(c).Width(24).Height(24).Radius(7).Shrink(0).
				Background(hexaAlpha(p.Brand, 0.14)).Center().Children(func() {
				ui.Text(c, firstRune(src.Name)).FontSize(11).Bold().TextColor(p.Brand)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, src.Name).FontSize(12.5).FontWeight(600).TextColor(p.Ink).SingleLine().Ellipsis("…")
					proto := "New-API"
					if src.Protocol == quota.KindAPIKey {
						proto = "API Key"
					}
					a.quotaPill(c, proto, p.Chip, p.Muted)
				})
				if card.Subtitle != "" {
					ui.Text(c, card.Subtitle).FontSize(10).TextColor(p.Faint).SingleLine().Ellipsis("…")
				}
			})
			if hovered {
				editBtn := ui.ButtonBase(c).Height(22).Padding(0, 6).Radius(6).Label(t("编辑", "Edit"))
				if editBtn.Hovered() {
					editBtn.Background(p.Hover)
				}
				editBtn.Children(func() {
					ui.Text(c, t("编辑", "Edit")).FontSize(10.5).TextColor(p.Muted)
				})
				if editBtn.Clicked() {
					copySrc := src
					a.openQuotaEditor(&copySrc)
				}
				delBtn := ui.ButtonBase(c).Width(22).Height(22).Radius(6).
					Justify(ui.Center).AlignItems(ui.Center).Label(t("删除", "Delete"))
				if delBtn.Hovered() {
					delBtn.Background(p.Hover)
				}
				delBtn.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
					}
				})
				if delBtn.Clicked() {
					a.deleteQuotaSource(src.ID)
				}
			}
		})

		if card.Status != quota.StatusOK && !card.Stale {
			ui.Text(c, card.Error).FontSize(11).TextColor(p.Red).MaxLines(2).Tooltip(card.Error)
			return
		}
		if bal := card.Balance; bal != nil {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Baseline).Children(func() {
				if bal.Unlimited {
					ui.Text(c, t("无限额度", "Unlimited")).FontSize(15).Bold().TextColor(p.Green)
				} else {
					ui.Text(c, fmt.Sprintf("%s%.2f", bal.Currency, bal.Remaining)).
						Font(homeMonoFont).FontSize(16).Bold().TextColor(p.Ink)
					ui.Text(c, t("剩余", "left")).FontSize(10.5).TextColor(p.Faint)
				}
				ui.Spacer(c)
				if bal.Total > 0 && !bal.Unlimited {
					ui.Text(c, fmt.Sprintf(t("已用 %s%.2f / %s%.2f", "Used %s%.2f / %s%.2f"),
						bal.Currency, bal.Used, bal.Currency, bal.Total)).
						Font(homeMonoFont).FontSize(10.5).TextColor(p.Muted)
				}
			})
			if bal.Total > 0 && !bal.Unlimited {
				pct := (bal.Used / bal.Total) * 100
				a.quotaProgressBar(c, pct, quotaLevelColor(p, pct))
			}
			var metaParts []string
			if bal.Group != "" {
				metaParts = append(metaParts, bal.Group)
			}
			if bal.RequestCount > 0 {
				metaParts = append(metaParts, fmt.Sprintf(t("%d 次请求", "%d requests"), bal.RequestCount))
			}
			if len(metaParts) > 0 {
				ui.Text(c, strings.Join(metaParts, " · ")).FontSize(10).TextColor(p.Faint)
			}
		}
	})
}

func (a *App) quotaUnconfiguredRow(c *ui.Context, list []quota.ProviderSnapshot) {
	p := a.palette
	ui.Column(c).FillWidth().Padding(4, 2, 0, 2).Gap(5).Children(func() {
		ui.Text(c, t("未登录 / 未检测到的内置订阅", "Not signed in")).FontSize(10).TextColor(p.Faint)
		ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
			for _, prov := range list {
				tip := prov.Name
				if prov.LoginHint != "" {
					tip = fmt.Sprintf(t("在终端运行 `%s` 登录后即可查看", "Run `%s` to sign in"), prov.LoginHint)
				}
				ui.Row(c).Height(24).Padding(0, 8).Gap(5).Radius(7).
					Background(p.Chip).AlignItems(ui.Center).Tooltip(tip).Children(func() {
					AgentMark(c, prov.Kind, 12, agentColor(p, agentsession.AgentKind(prov.Kind)))
					ui.Text(c, prov.Name).FontSize(10.5).TextColor(p.Muted)
				})
			}
		})
	})
}

// openQuotaEditor switches the popover to the inline add/edit custom source form.
func (a *App) openQuotaEditor(existing *quota.CustomSource) {
	st := a.quotaState()
	st.editing = true
	st.formErr = ""
	st.testResult = nil
	st.testBusy = false
	if existing == nil {
		st.editID = ""
		st.editHasSecret = false
		st.draftName = ""
		st.draftProtocol = quota.KindNewAPI
		st.draftBaseURL = ""
		st.draftSecret = ""
		st.draftUserID = ""
		st.draftQuotaUnit = "500000"
		st.draftCurrency = "$"
		st.draftHost = st.scopeHost
		return
	}
	st.editID = existing.ID
	st.editHasSecret = st.store.Secret(existing.ID) != ""
	st.draftName = existing.Name
	st.draftProtocol = existing.Protocol
	if st.draftProtocol == "" {
		st.draftProtocol = quota.KindNewAPI
	}
	st.draftBaseURL = existing.BaseURL
	st.draftSecret = ""
	st.draftUserID = existing.UserID
	if existing.QuotaPerUnit > 0 {
		st.draftQuotaUnit = strconv.FormatFloat(existing.QuotaPerUnit, 'f', -1, 64)
	} else {
		st.draftQuotaUnit = "500000"
	}
	st.draftCurrency = existing.EffectiveCurrency()
	st.draftHost = existing.RemoteHost
}

func (a *App) draftCustomSource(st *quotaUIState) quota.CustomSource {
	unit, _ := strconv.ParseFloat(strings.TrimSpace(st.draftQuotaUnit), 64)
	secret := strings.TrimSpace(st.draftSecret)
	if secret == "" && st.editID != "" {
		secret = st.store.Secret(st.editID)
	}
	return quota.CustomSource{
		ID:           st.editID,
		Name:         strings.TrimSpace(st.draftName),
		Protocol:     st.draftProtocol,
		BaseURL:      strings.TrimRight(strings.TrimSpace(st.draftBaseURL), "/"),
		UserID:       strings.TrimSpace(st.draftUserID),
		QuotaPerUnit: unit,
		Currency:     st.draftCurrency,
		RemoteHost:   strings.TrimSpace(st.draftHost),
		Secret:       secret,
	}
}

func (a *App) saveQuotaEditor() {
	st := a.quotaState()
	src := a.draftCustomSource(st)
	if src.Name == "" {
		st.formErr = t("请填写名称", "Name is required")
		return
	}
	if src.BaseURL == "" {
		st.formErr = t("请填写站点 Base URL", "Base URL is required")
		return
	}
	if src.Secret == "" {
		st.formErr = t("请填写访问令牌或 API Key", "Token or API key is required")
		return
	}
	saved, err := st.store.Save(src, st.draftSecret, st.editID == "")
	if err != nil {
		st.formErr = err.Error()
		return
	}
	if list, err := st.store.List(); err == nil {
		st.sources = list
	}
	st.editing = false
	st.scopeHost = saved.RemoteHost
	delete(st.lastManualAt, saved.RemoteHost)
	a.refreshQuota(saved.RemoteHost, true)
}

func (a *App) deleteQuotaSource(id string) {
	st := a.quotaState()
	_ = st.store.Delete(id)
	if list, err := st.store.List(); err == nil {
		st.sources = list
	}
	// Remove deleted card immediately from cached snapshots.
	for host, snap := range st.snapshots {
		filtered := make([]quota.ProviderSnapshot, 0, len(snap.Providers))
		for _, prov := range snap.Providers {
			if prov.CustomID != id {
				filtered = append(filtered, prov)
			}
		}
		snap.Providers = filtered
		st.snapshots[host] = snap
		a.persistQuotaSnapshot(host, snap)
	}
}

func (a *App) quotaEditorView(c *ui.Context, st *quotaUIState) {
	p := a.palette
	title := t("添加自定义中转站", "Add Custom Relay")
	if st.editID != "" {
		title = t("编辑自定义中转站", "Edit Custom Relay")
	}

	// Header with Back button
	ui.Row(c).FillWidth().Padding(12, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		back := ui.ButtonBase(c).Height(26).Padding(0, 8).Gap(4).Radius(7).Label(t("返回", "Back"))
		if back.Hovered() {
			back.Background(p.Hover)
		}
		back.Children(func() {
			if svg := Chrome("chevron-left"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
			}
			ui.Text(c, t("返回", "Back")).FontSize(11.5).TextColor(p.Muted)
		})
		if back.Clicked() {
			st.editing = false
		}
		ui.Text(c, title).FontSize(13.5).Bold().TextColor(p.Ink).Grow(1)
	})
	ui.Box(c).FillWidth().Height(1).Background(p.Hairline)

	ui.Scroll(c).FillWidth().MaxHeight(quotaPopoverMaxH - 110).Children(func() {
		ui.Column(c).FillWidth().Padding(12, 16).Gap(10).Children(func() {
			// Protocol switch
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, t("接入协议", "Protocol")).FontSize(11).TextColor(p.Muted)
				ui.Row(c).FillWidth().Padding(2).Gap(2).Radius(9).Background(p.Chip).Children(func() {
					opts := [][2]string{
						{quota.KindNewAPI, t("New-API 系统令牌", "New-API Token")},
						{quota.KindAPIKey, t("API Key 余额", "API Key Balance")},
					}
					for _, opt := range opts {
						id, lbl := opt[0], opt[1]
						on := st.draftProtocol == id
						seg := ui.ButtonBase(c).Height(26).Grow(1).Radius(7).
							Justify(ui.Center).AlignItems(ui.Center).Label(lbl)
						if on {
							seg.Background(p.Surface)
						} else if seg.Hovered() {
							seg.Background(p.Hover)
						}
						ink := p.Muted
						if on {
							ink = p.Ink
						}
						seg.Children(func() {
							txt := ui.Text(c, lbl).FontSize(11).TextColor(ink)
							if on {
								txt.FontWeight(600)
							}
						})
						if seg.Clicked() {
							st.draftProtocol = id
							st.testResult = nil
							st.formErr = ""
						}
					}
				})
			})

			a.quotaInputField(c, t("名称", "Name"), t("例如：公司 New-API", "e.g. Company New-API"), &st.draftName, false)
			a.quotaInputField(c, "Base URL", "https://api.example.com", &st.draftBaseURL, false)

			secretLabel := t("系统访问令牌（System Access Token）", "System Access Token")
			secretHint := t("个人设置中生成的系统令牌", "Generated in personal settings")
			if st.draftProtocol == quota.KindAPIKey {
				secretLabel = "API Key"
				secretHint = "sk-…"
			}
			if st.editHasSecret {
				secretHint = t("留空则保持已保存密钥不变", "Leave blank to keep existing token")
			}
			a.quotaInputField(c, secretLabel, secretHint, &st.draftSecret, true)

			if st.draftProtocol == quota.KindNewAPI {
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					ui.Column(c).Grow(1).Gap(4).Children(func() {
						ui.Text(c, "User ID (New-Api-User)").FontSize(11).TextColor(p.Muted)
						ui.TextInput(c, &st.draftUserID).Placeholder("1").FillWidth()
					})
					ui.Column(c).Grow(1).Gap(4).Children(func() {
						ui.Text(c, t("额度倍率（每 1 单位）", "Quota per unit")).FontSize(11).TextColor(p.Muted)
						ui.TextInput(c, &st.draftQuotaUnit).Placeholder("500000").FillWidth()
					})
				})
			}

			// Currency & optional remote execution scope
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, t("货币符号", "Currency")).FontSize(11).TextColor(p.Muted)
					ui.Row(c).Padding(2).Gap(2).Radius(8).Background(p.Chip).Children(func() {
						for _, cur := range []string{"$", "¥"} {
							cur := cur
							on := st.draftCurrency == cur
							b := ui.ButtonBase(c).Width(36).Height(24).Radius(6).
								Justify(ui.Center).AlignItems(ui.Center).Label(cur)
							if on {
								b.Background(p.Surface)
							}
							b.Children(func() { ui.Text(c, cur).FontSize(12).Bold().TextColor(p.Ink) })
							if b.Clicked() {
								st.draftCurrency = cur
							}
						}
					})
				})
				hosts := a.quotaScopeHosts()
				if len(hosts) > 1 {
					ui.Column(c).Grow(1).Gap(4).Children(func() {
						ui.Text(c, t("请求位置", "Fetch via")).FontSize(11).TextColor(p.Muted)
						ui.Row(c).Padding(2).Gap(2).Radius(8).Background(p.Chip).Children(func() {
							for _, h := range hosts {
								h := h
								lbl := t("本机", "Local")
								if h != "" {
									lbl = h
								}
								on := st.draftHost == h
								b := ui.ButtonBase(c).Height(24).Grow(1).Padding(0, 6).Radius(6).
									Justify(ui.Center).AlignItems(ui.Center).Label(lbl)
								if on {
									b.Background(p.Surface)
								}
								b.Children(func() {
									ui.Text(c, lbl).FontSize(10.5).TextColor(p.Ink).SingleLine().Ellipsis("…")
								})
								if b.Clicked() {
									st.draftHost = h
								}
							}
						})
					})
				}
			})

			// Test result / error feedback
			if st.testResult != nil && st.testResult.Status == quota.StatusOK && st.testResult.Balance != nil {
				bal := st.testResult.Balance
				msg := fmt.Sprintf(t("连接成功 · 剩余 %s%.2f（已用 %s%.2f）", "Connected · %s%.2f left (used %s%.2f)"),
					bal.Currency, bal.Remaining, bal.Currency, bal.Used)
				if bal.Unlimited {
					msg = t("连接成功 · 无限额度", "Connected · Unlimited quota")
				}
				ui.Row(c).FillWidth().Padding(8, 10).Radius(8).
					Background(mixColor(p.Surface, p.Green, 0.12)).Border(1, mixColor(p.Hairline, p.Green, 0.4)).Children(func() {
					ui.Text(c, msg).FontSize(11).TextColor(p.Green)
				})
			}
			if st.formErr != "" {
				ui.Row(c).FillWidth().Padding(8, 10).Radius(8).
					Background(mixColor(p.Surface, p.Red, 0.10)).Border(1, mixColor(p.Hairline, p.Red, 0.4)).Children(func() {
					ui.Text(c, st.formErr).FontSize(11).TextColor(p.Red).MaxLines(3)
				})
			}
		})
	})

	ui.Box(c).FillWidth().Height(1).Background(p.Hairline)

	// Footer actions
	ui.Row(c).FillWidth().Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		testLabel := t("测试连接", "Test")
		if st.testBusy {
			testLabel = t("测试中…", "Testing…")
		}
		if ui.Button(c, testLabel).FontSize(11.5).Clicked() && !st.testBusy {
			src := a.draftCustomSource(st)
			if src.BaseURL == "" || src.Secret == "" {
				st.formErr = t("请先填写 Base URL 与访问令牌", "Enter Base URL and token first")
			} else {
				a.testQuotaCustomSource(src)
			}
		}
		ui.Spacer(c)
		if ui.Button(c, t("取消", "Cancel")).FontSize(11.5).Clicked() {
			st.editing = false
		}
		saveBtn := ui.ButtonBase(c).Height(28).Padding(0, 14).Radius(8).
			Background(p.Brand).Justify(ui.Center).AlignItems(ui.Center).Label(t("保存", "Save"))
		saveBtn.Children(func() {
			ui.Text(c, t("保存", "Save")).FontSize(11.5).FontWeight(600).TextColor(ui.RGB(255, 255, 255))
		})
		if saveBtn.Clicked() {
			a.saveQuotaEditor()
		}
	})
}

func (a *App) quotaInputField(c *ui.Context, label, placeholder string, value *string, password bool) {
	p := a.palette
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(p.Muted)
		inp := ui.TextInput(c, value).Placeholder(placeholder).FillWidth()
		if password {
			inp.Password()
		}
	})
}

func (a *App) quotaPill(c *ui.Context, label string, bg, fg ui.Color) {
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).Background(bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(9.5).FontWeight(500).TextColor(fg)
	})
}

func (a *App) quotaPillTooltip(c *ui.Context, label string, bg, fg ui.Color, tip string) {
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).Background(bg).AlignItems(ui.Center).Shrink(0).Tooltip(tip).Children(func() {
		ui.Text(c, label).FontSize(9.5).FontWeight(500).TextColor(fg)
	})
}

func quotaLevelColor(p Palette, pct float64) ui.Color {
	switch {
	case pct >= 90:
		return p.Red
	case pct >= 70:
		return p.Amber
	default:
		return p.Brand
	}
}

func quotaWindowDisplayLabel(raw string) string {
	switch strings.ToLower(raw) {
	case "5h":
		return t("5 小时窗口", "5-hour window")
	case "7d":
		return t("7 天周限额", "7-day weekly")
	case "7d sonnet":
		return t("7 天 · Sonnet", "7-day · Sonnet")
	case "7d opus":
		return t("7 天 · Opus", "7-day · Opus")
	default:
		return raw
	}
}

func quotaUpdatedLabel(updatedAt int64, busy bool) string {
	if busy {
		return t("正在刷新…", "Refreshing…")
	}
	if updatedAt <= 0 {
		return t("尚未刷新", "Not yet refreshed")
	}
	d := time.Since(time.Unix(updatedAt, 0))
	switch {
	case d < 30*time.Second:
		return t("刚刚更新", "Updated just now")
	case d < time.Hour:
		return fmt.Sprintf(t("%d 分钟前更新", "Updated %dm ago"), max(1, int(d.Minutes())))
	default:
		return fmt.Sprintf(t("%d 小时前更新", "Updated %dh ago"), int(d.Hours()))
	}
}

func formatCompactTokens(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func isChinese() bool {
	return t("zh", "en") == "zh"
}
