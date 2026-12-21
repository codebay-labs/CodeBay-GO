package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
)

const (
	quotaCritical                = 90
	quotaWarning                 = 70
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

	tokenPeriods   map[string]string // providerID -> "today" | "7d" | "30d"
	agyExpanded    bool
	expandedModels map[string]bool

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
	if a.daemonUI != nil {
		a.daemonUI.open = false
		a.daemonUI.confirmRestart = false
	}
	st.open = true
	st.editing = false
	st.scopeHost = ""
	// Default scope follows the active project (local vs SSH remote host).
	if p, ok := a.project(a.activeProject); ok {
		st.scopeHost = strings.TrimSpace(p.Remote)
	}
	a.refreshQuota(st.scopeHost, false)
}

// The open panel previews the chosen host. Closing it restores project scope.
func (a *App) quotaScopeSnapshot() quota.SnapshotResult {
	st := a.quotaState()
	host := st.scopeHost
	if !st.open {
		host = ""
		if p, ok := a.project(a.activeProject); ok {
			host = strings.TrimSpace(p.Remote)
		}
	}
	a.hydrateQuotaCache(host)
	return st.snapshots[host].Current(time.Now())
}

func (a *App) quotaHighWater() float64 {
	return quota.HighWaterPercent(a.quotaScopeSnapshot().Providers)
}

// Token-only providers have no percentage. Do not report them as 0% used.
func quotaPeak(snap quota.SnapshotResult) (float64, bool) {
	for _, prov := range snap.Providers {
		if prov.Status != quota.StatusOK && !prov.Stale {
			continue
		}
		b := prov.Balance
		if len(prov.Windows) > 0 || (b != nil && b.Total > 0 && !b.Unlimited) {
			return quota.HighWaterPercent(snap.Providers), true
		}
	}
	return 0, false
}

func (a *App) quotaRailButton() {
	type railState struct {
		open, dark, known bool
		peak              float64
	}
	watchUI(func() railState {
		peak, known := quotaPeak(a.quotaScopeSnapshot())
		return railState{a.quota.open, a.palette.Dark, known, peak}
	}, func(v railState) { a.quotaRailButtonView(v.peak, v.known) })
}

func (a *App) quotaRailButtonView(peak float64, known bool) {
	p := a.palette
	open := a.quota.open
	tip := t("订阅与额度", "Subscriptions & Quota")
	if known {
		tip += fmt.Sprintf(t(" · 最高已用 %.0f%%", " · Peak usage %.0f%%"), peak)
	}
	btn := ui.ButtonBase().Style(style.Width(36), style.Height(32), style.Radius(8), style.NoShrink(true), style.Justify(style.Center), style.Align(style.Center), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Shadow: true})).Label(t("订阅与额度", "Quota"))

	a.railTooltip(btn, tip)
	btn.Style(style.Hover(style.Background(p.RailToolHover)))
	if open {
		btn.Style(style.Background(p.RailToolHover))
	}
	btn.Children(func() {
		quotaRing(p, peak, known)
	})
	btn.OnClick(func() {
		a.toggleQuotaPopover()
	})
}

// The ring shows used quota. A dashed track distinguishes missing data from zero.
func quotaRing(p Palette, peak float64, known bool) {
	const size = 18
	track := hexaAlpha(p.RailToolGlyph, 0.26)
	ink := mixColor(p.RailToolGlyph, quotaLevelColor(p, peak), 0.38)
	ui.Box().Style(style.Width(size), style.Height(size)).Draw(func(canvas *ui.Painter, r ui.Rect) {
		ring := new(ui.Path).Circle(r.X+r.W/2, r.Y+r.H/2, 7.5)
		if !known {
			canvas.StrokePath(ring.Dash(0, 2.6, 3.3), 1.7, hexaAlpha(p.RailToolGlyph, 0.7))
			return
		}
		canvas.StrokePath(ring, 2.4, track)
		if peak <= 0 {
			return
		}
		// Circle starts at three o'clock. Wrap the arc across its seam to start at noon.
		fraction := float32(min(peak, 100) / 100)
		// Keep the remaining gap visible near the limit.
		if fraction > 0.9 && fraction < 1 {
			ring.Cap(ui.ButtCap)
		}
		canvas.StrokePath(ring.Trim(0.75, min(1, 0.75+fraction)), 2.4, ink)
		if fraction > 0.25 {
			canvas.StrokePath(ring.Trim(0, fraction-0.25), 2.4, ink)
		}
	})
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
		if snap.Fresh(time.Now()) {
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
func (a *App) quotaPopover() {
	watchUI(a.quotaPopoverKey, func(string) {
		st := a.quotaState()
		if !st.open {
			return
		}
		a.quotaPopoverView(st)
	})
}

// quotaPopoverKey covers every plain field the popover reads while it builds.
// ponytail: JSON fingerprint while open; replace with quota signals if profiling shows churn.
func (a *App) quotaPopoverKey() string {
	st := a.quotaState()
	if !st.open && !st.editing {
		return "closed"
	}
	host := st.scopeHost
	snapshot, _ := json.Marshal(st.snapshots[host])
	sources, _ := json.Marshal(st.sources)
	testResult, _ := json.Marshal(st.testResult)
	periods, _ := json.Marshal(st.tokenPeriods)
	expanded, _ := json.Marshal(st.expandedModels)
	return fmt.Sprintf("%t|%t|%s|%t|%t|%s|%s|%s|%s|%s|%s|%s|%t|%s|%t|%s|%s|%s|%t",
		st.open, st.editing, host, st.loading[host], st.agyExpanded,
		st.fetchErr[host], snapshot, sources, testResult, periods,
		st.formErr, st.draftProtocol, st.testBusy, st.draftCurrency,
		st.editHasSecret, st.editID, st.draftHost, expanded, a.palette.Dark)
}

func (a *App) quotaPopoverView(st *quotaUIState) {
	p := a.palette

	shadow := hexa(0x000000, 0.22)
	if p.Dark {
		shadow = hexa(0x000000, 0.52)
	}
	ui.Overlay(func() {
		panel := ui.Column().Style(style.Position(style.Absolute), style.Left(activityRailWidth+10), style.Bottom(14), style.Width(quotaPopoverWidth), style.MaxHeight(quotaPopoverMaxH), style.Radius(21), style.Background(p.PopoverGround), style.BorderWidth(1), style.BorderColor(p.CardEdge), style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 34, Spread: 0, Color: shadow}), style.Overflow(style.Clip))
		// Make the panel itself a hit target in gaps between interactive children.
		panel.OnHover(func(bool) {})
		panel.Children(func() {
			if st.editing {
				a.quotaEditorView(st)
				return
			}
			a.quotaOverviewView(st)
		})
		panel.OnPressOutside(func() {
			st.open = false
			st.editing = false
		})
	})
}

func (a *App) quotaOverviewView(st *quotaUIState) {
	p := a.palette
	host := st.scopeHost
	a.hydrateQuotaCache(host)
	now := time.Now()
	snap := st.snapshots[host].Current(now)
	busy := st.loading[host]
	hosts := a.quotaScopeHosts()

	// Revalidate at the next visible reset, and cancel on dismissal or host change.
	var next int64
	for _, prov := range snap.Providers {
		for _, w := range prov.Windows {
			if w.ResetAt > now.Unix() && (next == 0 || w.ResetAt < next) {
				next = w.ResetAt
			}
		}
	}
	if next > 0 {
		ui.OnCleanup(ui.Current().After(time.Until(time.Unix(next, 0)), func() {
			if st.open && !st.editing && st.scopeHost == host {
				a.refreshQuota(host, false)
			}
		}))
	}

	// Header
	ui.Column().Style(style.Width(style.Fill), style.Padding(14, 15, 10, 15), style.Gap(10), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Text(t("订阅与额度", "Subscriptions & Quota")).Style(style.FontSize(15), style.FontWeight(600), style.TextColor(p.Ink))
					if peak, ok := quotaPeak(snap); ok {
						col := quotaLevelColor(p, peak)
						a.quotaPill(fmt.Sprintf(t("最高已用 %.0f%%", "Peak %.0f%%"), peak), hexaAlpha(col, 0.13), quotaInk(p, col))
					}
				})
				sub := quotaUpdatedLabel(snap.UpdatedAt, busy)
				if !busy {
					for _, prov := range snap.Providers {
						if prov.Stale {
							sub = t("部分额度待更新", "Some quotas pending")
							break
						}
					}
				}
				if errText := st.fetchErr[host]; errText != "" {
					sub = errText
				}
				subColor := p.Muted
				if st.fetchErr[host] != "" {
					subColor = p.Red
				}
				ui.Text(sub).Style(style.FontSize(10.5), style.TextColor(subColor), style.SingleLine(true), style.Ellipsis("…")).Tooltip(sub)
			})
			// Refresh icon button
			refreshBtn := ui.ButtonBase().Style(style.Width(30), style.Height(30), style.Radius(15), style.Background(statusCardColor(p)), style.Justify(style.Center), style.Align(style.Center)).
				Label(t("刷新额度", "Refresh quota")).Tooltip(t("立即刷新（5 秒冷却防限流）", "Refresh now (5s cooldown)"))
			refreshBtn.Style(style.Hover(style.Background(p.Hover)))
			refreshBtn.Children(func() {
				if busy {
					ui.Spinner().Style(style.FontSize(12))
				} else if svg := Chrome("refresh"); svg != nil {
					ui.Icon(svg).Style(style.Width(14), style.Height(14), style.TextColor(p.Muted))
				}
			})
			refreshBtn.OnClick(func() {
				if !busy {
					a.refreshQuota(host, true)
				}
			})
			// Add custom source button
			addBtn := ui.ButtonBase().Style(style.Width(30), style.Height(30), style.Radius(15), style.Background(p.Brand), style.Justify(style.Center), style.Align(style.Center)).
				Label(t("添加自定义额度", "Add custom quota")).Tooltip(t("添加 New-API 或自定义中转站", "Add New-API or custom relay"))
			addBtn.Style(style.Hover(style.Background(mixColor(p.Brand, p.Ink, 0.12))))
			addBtn.Children(func() {
				ui.Icon(Chrome("plus")).Style(style.Width(15), style.Height(15), style.TextColor(hex(0xFFFFFF)))
			})
			addBtn.OnClick(func() {
				a.openQuotaEditor(nil)
			})
		})

		// Scope switcher (only shown when SSH remote projects exist).
		if len(hosts) > 1 {
			ui.Row().Style(style.Width(style.Fill), style.Padding(3), style.Gap(2), style.Radius(16), style.Background(hexaAlpha(p.Ink, 0.055)), style.Align(style.Center)).Children(func() {
				for _, h := range hosts {
					h := h
					label := t("本机", "Local")
					if h != "" {
						label = h
					}
					on := st.scopeHost == h
					seg := ui.ButtonBase().Style(style.Height(25), style.Width(0), style.MinWidth(0), style.Grow(1), style.Padding(0, 5), style.Radius(13), style.Justify(style.Center), style.Align(style.Center)).Label(label).Tooltip(label)
					if on {
						seg.Style(style.Background(statusCardColor(p)), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: hexa(0x000000, 0.08)}))
					} else {
						seg.Style(style.Hover(style.Background(p.Hover)))
					}
					ink := p.Muted
					if on {
						ink = p.Brand
					}
					seg.Children(func() {
						txt := ui.Text(label).Style(style.FontSize(11.5), style.TextColor(ink), style.SingleLine(true), style.Ellipsis("…"))
						if on {
							txt.Style(style.FontWeight(600))
						}
					})
					seg.OnClick(func() {
						if !on {
							st.scopeHost = h
							a.refreshQuota(h, false)
						}
					})
				}
			})
		}
	})

	// Scrollable body
	ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(quotaPopoverMaxH-106)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(0, 12, 12, 12), style.Gap(9)).Children(func() {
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
				ui.Row().Style(style.Width(style.Fill), style.Padding(24, 12), style.Gap(8), style.Justify(style.Center), style.Align(style.Center)).Children(func() {
					ui.Spinner().Style(style.FontSize(13))
					ui.Text(t("正在查询订阅与额度…", "Checking subscriptions & balances…")).Style(style.FontSize(12), style.TextColor(p.Muted))
				})
				return
			}

			// Active built-in subscription cards.
			for _, prov := range activeBuiltins {
				a.quotaProviderCard(st, prov)
			}

			// Custom relay cards (New-API / One-API / API Key).
			a.quotaCustomSection(st, customCards, host)

			// Collapsed unconfigured built-ins footer so the popover stays clean.
			if len(unconfiguredBuiltins) > 0 {
				a.quotaUnconfiguredRow(unconfiguredBuiltins)
			}
		})
	})
}

func (a *App) quotaProviderCard(st *quotaUIState, prov quota.ProviderSnapshot) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(12, 15), style.Radius(16), style.Gap(9), style.Background(statusCardColor(p))).Children(func() {
		// Card header
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			a.agentMarkChip(prov.Kind, 24)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Text(prov.Name).Style(style.FontSize(12.5), style.FontWeight(600), style.TextColor(p.Ink))
					if prov.Plan != "" {
						plan := prov.Plan
						if plan == "Local" {
							plan = t("本地统计", "Local")
						}
						a.quotaPill(plan, hexaAlpha(p.Brand, 0.10), quotaInk(p, p.Brand))
					}
					if prov.Stale {
						tip := prov.Error
						if tip == "" {
							tip = t("额度窗口已到期，等待更新", "Quota window expired, awaiting refresh")
						}
						label := t("缓存", "Cached")
						if len(prov.Windows) == 0 && prov.Balance == nil {
							label = t("额度待更新", "Pending")
						}
						if prov.Status == quota.StatusRateLimited {
							label = t("限流", "Limited")
						}
						if prov.UpdatedAt > 0 {
							tip += " · " + time.Unix(prov.UpdatedAt, 0).Local().Format("01-02 15:04")
						}
						a.quotaPillTooltip(label, hexaAlpha(p.Amber, 0.14), quotaInk(p, p.Amber), tip)
					}
				})
			})
			if len(prov.Tokens) > 0 && (prov.Status == quota.StatusOK || prov.Stale) {
				a.quotaPeriodTabs(st, prov)
			}
		})

		// Error state (when no cached data exists).
		if prov.Status != quota.StatusOK && !prov.Stale {
			msg := prov.Error
			if msg == "" {
				msg = t("暂时无法获取数据", "Could not fetch usage")
			}
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				if svg := Chrome("alert"); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Amber))
				}
				ui.Text(msg).Style(style.FontSize(11), style.TextColor(p.Muted), style.Grow(1), style.MaxLines(2)).Tooltip(msg)
			})
			return
		}

		if prov.Stale && len(prov.Windows) == 0 && len(prov.Tokens) == 0 && prov.Balance == nil {
			ui.Text(t("额度待更新", "Awaiting quota update")).Style(style.FontSize(11), style.TextColor(p.Muted))
		}
		// Rolling windows (Claude / Codex / Antigravity).
		if len(prov.Windows) > 0 {
			limit := len(prov.Windows)
			canToggle := prov.Kind == quota.KindAgy && len(prov.Windows) > 4
			if canToggle && !st.agyExpanded {
				limit = 4
			}
			for i := 0; i < limit; i++ {
				a.quotaWindowBar(prov.Windows[i])
			}
			if canToggle {
				toggleLabel := fmt.Sprintf(t("展开全部 %d 项", "Show all %d"), len(prov.Windows))
				if st.agyExpanded {
					toggleLabel = t("收起", "Show less")
				}
				more := ui.ButtonBase().Style(style.Height(20), style.Padding(0, 4), style.Radius(5)).Label(toggleLabel)
				more.Style(style.Hover(style.Background(p.Hover)))
				more.Children(func() {
					ui.Text(toggleLabel).Style(style.FontSize(10.5), style.TextColor(p.Muted))
				})
				more.OnClick(func() {
					st.agyExpanded = !st.agyExpanded
				})
			}
		}

		// Local token & cost summary (OpenCode, or Claude setup-token / local log fallback).
		if len(prov.Tokens) > 0 {
			if len(prov.Windows) > 0 {
				ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
			}
			a.quotaTokenSummaryView(st, prov)
			if prov.Kind == quota.KindClaude && len(prov.Windows) == 0 && prov.Plan != "Local" {
				hint := t("来自本地会话日志估算", "Estimated from local session transcripts")
				if prov.Plan == "Setup Token" {
					hint = t("额度暂不可用，费用与用量来自会话日志", "Quota unavailable. Cost and usage are from session logs.")
				}
				ui.Text(hint).Style(style.FontSize(10), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…")).Tooltip(hint)
			}
		}

		// Optional balance footer (Claude Extra Usage / Codex Credits).
		if prov.Balance != nil {
			a.quotaSubBalanceRow(prov.Balance)
		}
	})
}

func (a *App) quotaWindowBar(w quota.QuotaWindow) {
	p := a.palette
	pct := w.UsedPercent
	barColor := quotaLevelColor(p, pct)
	resetStr := quota.FormatReset(w.ResetAt, time.Now(), isChinese())
	displayLabel := quotaWindowDisplayLabel(w.Label)

	col := ui.Column().Style(style.Width(style.Fill), style.Gap(4))
	if w.Detail != "" {
		col.Tooltip(w.Detail)
	}
	col.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(displayLabel).Style(style.FontSize(11.5), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			if resetStr != "" {
				ui.Text(resetStr).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.NoShrink(true))
			}
			ui.Textf("%.0f%%", pct).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(quotaInk(p, barColor)), style.NoShrink(true))
		})
		a.quotaProgressBar(pct, barColor)
	})
}

func (a *App) quotaProgressBar(pct float64, fill style.Color) {
	p := a.palette
	track := quotaTrackColor(p)
	ratio := float32(math.Max(0, math.Min(100, pct)) / 100.0)
	lightEnd := mixColor(fill, style.RGB(255, 255, 255), 0.18)
	ui.Box().Style(style.Width(style.Fill), style.Height(5)).Draw(func(pt *ui.Painter, r ui.Rect) {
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

func (a *App) quotaPeriodTabs(st *quotaUIState, prov quota.ProviderSnapshot) {
	p := a.palette
	active := st.periodFor(prov)
	periods := [][2]string{
		{"today", t("今日", "Today")},
		{"7d", t("7天", "7d")},
		{"30d", t("30天", "30d")},
	}
	ui.Row().Style(style.Padding(2), style.Gap(2), style.Radius(12), style.Background(hexaAlpha(p.Ink, 0.055)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		for _, item := range periods {
			id, lbl := item[0], item[1]
			on := active == id
			btn := ui.ButtonBase().Style(style.Height(20), style.Padding(0, 7), style.Radius(10), style.Justify(style.Center), style.Align(style.Center)).Label(lbl)
			if on {
				btn.Style(style.Background(statusCardColor(p)))
			} else {
				btn.Style(style.Hover(style.Background(p.Hover)))
			}
			ink := p.Muted
			if on {
				ink = quotaInk(p, p.Brand)
			}
			btn.Children(func() {
				txt := ui.Text(lbl).Style(style.FontSize(10.5), style.TextColor(ink))
				if on {
					txt.Style(style.FontWeight(600))
				}
			})
			btn.OnClick(func() {
				if st.tokenPeriods == nil {
					st.tokenPeriods = map[string]string{}
				}
				st.tokenPeriods[prov.ID] = id
			})
		}
	})
}

func (a *App) quotaTokenSummaryView(st *quotaUIState, prov quota.ProviderSnapshot) {
	p := a.palette
	sum := prov.Tokens[st.periodFor(prov)]
	key := st.scopeHost + "\x00" + prov.ID
	expanded := st.expandedModels[key]
	ui.Row().Style(style.Width(style.Fill), style.Gap(7), style.Align(style.Center)).Children(func() {
		ui.Textf("$%.2f", sum.TotalCostUSD).Style(style.FontSize(21), style.FontWeight(600), style.TextColor(p.Ink))
		if prov.Kind == quota.KindClaude && prov.Plan == "Local" {
			ui.Text(t("预估", "Est.")).Style(style.FontSize(10.5), style.TextColor(p.Muted)).Tooltip(t("来自本地会话日志估算", "Estimated from local session transcripts"))
		}
		ui.Textf(t("%d 次回复", "%d replies"), sum.Messages).Style(style.FontSize(11), style.TextColor(p.Muted))
		ui.Spacer()
		if len(sum.TopModels) > 0 {
			label := t("模型明细", "Models")
			btn := ui.ButtonBase().Style(style.Height(23), style.Gap(4), style.Align(style.Center), style.Radius(8), style.Padding(0, 4), style.Hover(style.Background(p.Hover))).Label(label)
			btn.Children(func() {
				ui.Text(label).Style(style.FontSize(11), style.TextColor(p.Muted))
				icon := "chevron-down"
				if expanded {
					icon = "chevron-up"
				}
				ui.Icon(Chrome(icon)).Style(style.Width(11), style.Height(11), style.TextColor(p.Muted))
			})
			btn.OnClick(func() {
				if st.expandedModels == nil {
					st.expandedModels = map[string]bool{}
				}
				st.expandedModels[key] = !expanded
			})
		}
	})
	ui.Row().Style(style.Width(style.Fill), style.Radius(11), style.Padding(8, 0), style.Align(style.Center), style.Background(hexaAlpha(p.Brand, 0.065))).Children(func() {
		for i, item := range []struct {
			label string
			n     int64
		}{
			{t("总 Token", "Tokens"), sum.InputTokens + sum.OutputTokens},
			{t("输入", "Input"), sum.InputTokens},
			{t("输出", "Output"), sum.OutputTokens},
			{t("缓存命中", "Cache"), sum.CacheReadTokens},
		} {
			if i > 0 {
				ui.Box().Style(style.Width(1), style.Height(21), style.Background(p.Hairline))
			}
			ui.Column().Style(style.Width(0), style.Grow(1), style.Align(style.Center), style.Gap(2)).Tooltip(fmt.Sprintf("%s · %d tokens", item.label, item.n)).Children(func() {
				ui.Text(formatCompactTokens(item.n)).Style(style.FontSize(12.5), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Text(item.label).Style(style.FontSize(10.5), style.TextColor(p.Muted))
			})
		}
	})
	if expanded && len(sum.TopModels) > 0 {
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			for _, m := range sum.TopModels {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Text(m.Model).Style(style.FontSize(11), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(m.Model)
					ui.Text(formatCompactTokens(m.Tokens)).Style(style.FontSize(11), style.TextColor(p.Muted), style.NoShrink(true))
					if m.CostUSD > 0 {
						ui.Textf("$%.2f", m.CostUSD).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.Ink), style.NoShrink(true))
					}
				})
			}
		})
	}
}

func (a *App) quotaSubBalanceRow(bal *quota.BalanceInfo) {
	p := a.palette
	ui.Row().Style(style.Width(style.Fill), style.Padding(4, 0, 0, 0), style.Gap(6), style.Align(style.Center)).Children(func() {
		label := bal.Group
		if label == "" {
			label = t("余额", "Balance")
		}
		ui.Text(label).Style(style.FontSize(10.5), style.TextColor(p.Faint), style.Grow(1))
		if bal.Unlimited {
			ui.Text(t("无限额度", "Unlimited")).Style(style.FontSize(10.5), style.TextColor(p.Green))
		} else if bal.Total > 0 {
			ui.Textf("%s%.2f / %s%.2f", bal.Currency, bal.Used, bal.Currency, bal.Total).
				Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Muted))
		} else {
			ui.Textf("%s%.2f", bal.Currency, bal.Remaining).
				Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Ink))
		}
	})
}

func (a *App) quotaCustomSection(st *quotaUIState, cards []quota.ProviderSnapshot, host string) {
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
		return
	}

	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(2, 2, 0, 2), style.Align(style.Center)).Children(func() {
			ui.Text(t("自定义中转站", "Custom Relays")).Style(style.FontSize(10.5), style.FontWeight(600), style.TextColor(p.Faint), style.Grow(1))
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
			a.quotaCustomCard(st, src, card)
		}
	})
}

func (a *App) quotaCustomCard(st *quotaUIState, src quota.CustomSource, card quota.ProviderSnapshot) {
	p := a.palette
	box := ui.Column().Style(style.Width(style.Fill), style.Padding(12, 15), style.Radius(16), style.Gap(9), style.Background(statusCardColor(p)))
	hovered := hoverSignal(box)
	box.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			// Badge
			ui.Box().Style(style.Width(24), style.Height(24), style.Radius(7), style.NoShrink(true), style.Background(hexaAlpha(p.Brand, 0.14)), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.Text(firstRune(src.Name)).Style(style.FontSize(11), style.FontWeight(style.Bold), style.TextColor(p.Brand))
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Text(src.Name).Style(style.FontSize(12.5), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
					proto := "New-API"
					if src.Protocol == quota.KindAPIKey {
						proto = "API Key"
					}
					a.quotaPill(proto, p.Chip, p.Muted)
				})
				if card.Subtitle != "" {
					ui.Text(card.Subtitle).Style(style.FontSize(10), style.TextColor(p.Faint), style.SingleLine(true), style.Ellipsis("…"))
				}
			})
			ui.Show(hovered, func() {
				editBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 6), style.Radius(6)).Label(t("编辑", "Edit"))
				editBtn.Style(style.Hover(style.Background(p.Hover)))
				editBtn.Children(func() {
					ui.Text(t("编辑", "Edit")).Style(style.FontSize(10.5), style.TextColor(p.Muted))
				})
				editBtn.OnClick(func() {
					copySrc := src
					a.openQuotaEditor(&copySrc)
				})
				delBtn := ui.ButtonBase().Style(style.Width(22), style.Height(22), style.Radius(6), style.Justify(style.Center), style.Align(style.Center)).Label(t("删除", "Delete"))
				delBtn.Style(style.Hover(style.Background(p.Hover)))
				delBtn.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Faint))
					}
				})
				delBtn.OnClick(func() {
					a.deleteQuotaSource(src.ID)
				})
			})
		})

		if card.Status != quota.StatusOK && !card.Stale {
			ui.Text(card.Error).Style(style.FontSize(11), style.TextColor(p.Red), style.MaxLines(2)).Tooltip(card.Error)
			return
		}
		if bal := card.Balance; bal != nil {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Baseline)).Children(func() {
				if bal.Unlimited {
					ui.Text(t("无限额度", "Unlimited")).Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(p.Green))
				} else {
					ui.Textf("%s%.2f", bal.Currency, bal.Remaining).
						Style(style.Font(homeMonoFont), style.FontSize(16), style.FontWeight(style.Bold), style.TextColor(p.Ink))
					ui.Text(t("剩余", "left")).Style(style.FontSize(10.5), style.TextColor(p.Faint))
				}
				ui.Spacer()
				if bal.Total > 0 && !bal.Unlimited {
					ui.Textf(t("已用 %s%.2f / %s%.2f", "Used %s%.2f / %s%.2f"),
						bal.Currency, bal.Used, bal.Currency, bal.Total).
						Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Muted))
				}
			})
			if bal.Total > 0 && !bal.Unlimited {
				pct := (bal.Used / bal.Total) * 100
				a.quotaProgressBar(pct, quotaLevelColor(p, pct))
			}
			var metaParts []string
			if bal.Group != "" {
				metaParts = append(metaParts, bal.Group)
			}
			if bal.RequestCount > 0 {
				metaParts = append(metaParts, fmt.Sprintf(t("%d 次请求", "%d requests"), bal.RequestCount))
			}
			if len(metaParts) > 0 {
				ui.Text(strings.Join(metaParts, " · ")).Style(style.FontSize(10), style.TextColor(p.Faint))
			}
		}
	})
}

func (a *App) quotaUnconfiguredRow(list []quota.ProviderSnapshot) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(4, 2, 0, 2), style.Gap(5)).Children(func() {
		ui.Text(t("未登录 / 未检测到的内置订阅", "Not signed in")).Style(style.FontSize(10), style.TextColor(p.Faint))
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6)).Children(func() {
			for _, prov := range list {
				tip := prov.Name
				if prov.LoginHint != "" {
					tip = fmt.Sprintf(t("在终端运行 `%s` 登录后即可查看", "Run `%s` to sign in"), prov.LoginHint)
				}
				ui.Row().Style(style.Height(24), style.Padding(0, 8), style.Gap(5), style.Radius(7), style.Background(p.Chip), style.Align(style.Center)).Tooltip(tip).Children(func() {
					AgentMark(prov.Kind, 12, agentColor(p, agentsession.AgentKind(prov.Kind)))
					ui.Text(prov.Name).Style(style.FontSize(10.5), style.TextColor(p.Muted))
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

func (a *App) quotaEditorView(st *quotaUIState) {
	p := a.palette
	title := t("添加自定义中转站", "Add Custom Relay")
	if st.editID != "" {
		title = t("编辑自定义中转站", "Edit Custom Relay")
	}

	// Header with Back button
	ui.Row().Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(8), style.Align(style.Center)).Children(func() {
		back := ui.ButtonBase().Style(style.Height(26), style.Padding(0, 8), style.Gap(4), style.Radius(7)).Label(t("返回", "Back"))
		back.Style(style.Hover(style.Background(p.Hover)))
		back.Children(func() {
			if svg := Chrome("chevron-left"); svg != nil {
				ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(p.Muted))
			}
			ui.Text(t("返回", "Back")).Style(style.FontSize(11.5), style.TextColor(p.Muted))
		})
		back.OnClick(func() {
			st.editing = false
		})
		ui.Text(title).Style(style.FontSize(13.5), style.FontWeight(style.Bold), style.TextColor(p.Ink), style.Grow(1))
	})
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))

	ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(quotaPopoverMaxH-110)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 16), style.Gap(10)).Children(func() {
			// Protocol switch
			ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
				ui.Text(t("接入协议", "Protocol")).Style(style.FontSize(11), style.TextColor(p.Muted))
				ui.Row().Style(style.Width(style.Fill), style.Padding(2), style.Gap(2), style.Radius(9), style.Background(p.Chip)).Children(func() {
					opts := [][2]string{
						{quota.KindNewAPI, t("New-API 系统令牌", "New-API Token")},
						{quota.KindAPIKey, t("API Key 余额", "API Key Balance")},
					}
					for _, opt := range opts {
						id, lbl := opt[0], opt[1]
						on := st.draftProtocol == id
						seg := ui.ButtonBase().Style(style.Height(26), style.Grow(1), style.Radius(7), style.Justify(style.Center), style.Align(style.Center)).Label(lbl)
						if on {
							seg.Style(style.Background(p.Surface))
						} else {
							seg.Style(style.Hover(style.Background(p.Hover)))
						}
						ink := p.Muted
						if on {
							ink = p.Ink
						}
						seg.Children(func() {
							txt := ui.Text(lbl).Style(style.FontSize(11), style.TextColor(ink))
							if on {
								txt.Style(style.FontWeight(600))
							}
						})
						seg.OnClick(func() {
							st.draftProtocol = id
							st.testResult = nil
							st.formErr = ""
						})
					}
				})
			})

			a.quotaInputField(t("名称", "Name"), t("例如：公司 New-API", "e.g. Company New-API"), &st.draftName, false)
			a.quotaInputField("Base URL", "https://api.example.com", &st.draftBaseURL, false)

			secretLabel := t("系统访问令牌（System Access Token）", "System Access Token")
			secretHint := t("个人设置中生成的系统令牌", "Generated in personal settings")
			if st.draftProtocol == quota.KindAPIKey {
				secretLabel = "API Key"
				secretHint = "sk-…"
			}
			if st.editHasSecret {
				secretHint = t("留空则保持已保存密钥不变", "Leave blank to keep existing token")
			}
			a.quotaInputField(secretLabel, secretHint, &st.draftSecret, true)

			if st.draftProtocol == quota.KindNewAPI {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
					ui.Column().Style(style.Grow(1), style.Gap(4)).Children(func() {
						ui.Text("User ID (New-Api-User)").Style(style.FontSize(11), style.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.draftUserID)).Placeholder("1").Style(style.Width(style.Fill))
					})
					ui.Column().Style(style.Grow(1), style.Gap(4)).Children(func() {
						ui.Text(t("额度倍率（每 1 单位）", "Quota per unit")).Style(style.FontSize(11), style.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.draftQuotaUnit)).Placeholder("500000").Style(style.Width(style.Fill))
					})
				})
			}

			// Currency & optional remote execution scope
			ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Gap(4)).Children(func() {
					ui.Text(t("货币符号", "Currency")).Style(style.FontSize(11), style.TextColor(p.Muted))
					ui.Row().Style(style.Padding(2), style.Gap(2), style.Radius(8), style.Background(p.Chip)).Children(func() {
						for _, cur := range []string{"$", "¥"} {
							cur := cur
							on := st.draftCurrency == cur
							b := ui.ButtonBase().Style(style.Width(36), style.Height(24), style.Radius(6), style.Justify(style.Center), style.Align(style.Center)).Label(cur)
							if on {
								b.Style(style.Background(p.Surface))
							}
							b.Children(func() {
								ui.Text(cur).Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(p.Ink))
							})
							b.OnClick(func() {
								st.draftCurrency = cur
							})
						}
					})
				})
				hosts := a.quotaScopeHosts()
				if len(hosts) > 1 {
					ui.Column().Style(style.Grow(1), style.Gap(4)).Children(func() {
						ui.Text(t("请求位置", "Fetch via")).Style(style.FontSize(11), style.TextColor(p.Muted))
						ui.Row().Style(style.Padding(2), style.Gap(2), style.Radius(8), style.Background(p.Chip)).Children(func() {
							for _, h := range hosts {
								h := h
								lbl := t("本机", "Local")
								if h != "" {
									lbl = h
								}
								on := st.draftHost == h
								b := ui.ButtonBase().Style(style.Height(24), style.Grow(1), style.Padding(0, 6), style.Radius(6), style.Justify(style.Center), style.Align(style.Center)).Label(lbl)
								if on {
									b.Style(style.Background(p.Surface))
								}
								b.Children(func() {
									ui.Text(lbl).Style(style.FontSize(10.5), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
								})
								b.OnClick(func() {
									st.draftHost = h
								})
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
				ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Background(mixColor(p.Surface, p.Green, 0.12)), style.BorderWidth(1), style.BorderColor(mixColor(p.Hairline, p.Green, 0.4))).Children(func() {
					ui.Text(msg).Style(style.FontSize(11), style.TextColor(p.Green))
				})
			}
			if st.formErr != "" {
				ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Background(mixColor(p.Surface, p.Red, 0.10)), style.BorderWidth(1), style.BorderColor(mixColor(p.Hairline, p.Red, 0.4))).Children(func() {
					ui.Text(st.formErr).Style(style.FontSize(11), style.TextColor(p.Red), style.MaxLines(3))
				})
			}
		})
	})

	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))

	// Footer actions
	ui.Row().Style(style.Width(style.Fill), style.Padding(10, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
		testLabel := t("测试连接", "Test")
		if st.testBusy {
			testLabel = t("测试中…", "Testing…")
		}
		ui.Button(testLabel).Style(style.FontSize(11.5)).OnClick(func() {
			if !st.testBusy {
				src := a.draftCustomSource(st)
				if src.BaseURL == "" || src.Secret == "" {
					st.formErr = t("请先填写 Base URL 与访问令牌", "Enter Base URL and token first")
				} else {
					a.testQuotaCustomSource(src)
				}
			}
		})
		ui.Spacer()
		ui.Button(t("取消", "Cancel")).Style(style.FontSize(11.5)).OnClick(func() {
			st.editing = false
		})
		saveBtn := ui.ButtonBase().Style(style.Height(28), style.Padding(0, 14), style.Radius(8), style.Background(p.Brand), style.Justify(style.Center), style.Align(style.Center)).Label(t("保存", "Save"))
		saveBtn.Children(func() {
			ui.Text(t("保存", "Save")).Style(style.FontSize(11.5), style.FontWeight(600), style.TextColor(style.RGB(255, 255, 255)))
		})
		saveBtn.OnClick(func() {
			a.saveQuotaEditor()
		})
	})
}

func (a *App) quotaInputField(label, placeholder string, value *string, password bool) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(p.Muted))
		inp := ui.TextInput(bindUI(value))
		inp.Placeholder(placeholder).Style(style.Width(style.Fill))
		if password {
			inp.Password(true)
		}
	})
}

func (a *App) quotaPill(label string, bg, fg style.Color) {
	ui.Row().Style(style.Height(19), style.Padding(0, 7), style.Radius(10), style.Background(bg), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Text(label).Style(style.FontSize(9.5), style.FontWeight(500), style.TextColor(fg))
	})
}

func (a *App) quotaPillTooltip(label string, bg, fg style.Color, tip string) {
	ui.Row().Style(style.Height(19), style.Padding(0, 7), style.Radius(10), style.Background(bg), style.Align(style.Center), style.NoShrink(true)).Tooltip(tip).Children(func() {
		ui.Text(label).Style(style.FontSize(9.5), style.FontWeight(500), style.TextColor(fg))
	})
}

func quotaInk(p Palette, c style.Color) style.Color {
	if p.Dark {
		return mixColor(c, hex(0xffffff), 0.22)
	}
	return mixColor(c, hex(0), 0.20)
}

// Hairline is translucent. Blend two opaque surfaces for the painted track.
func quotaTrackColor(p Palette) style.Color {
	if p.Dark {
		return mixColor(statusCardColor(p), p.Ink, 0.12)
	}
	return mixColor(statusCardColor(p), p.Ink, 0.075)
}

func quotaLevelColor(p Palette, pct float64) style.Color {
	switch {
	case pct >= quotaCritical:
		return p.Red
	case pct >= quotaWarning:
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
