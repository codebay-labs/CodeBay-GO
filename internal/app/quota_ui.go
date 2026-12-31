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
	quotaCritical             = 90
	quotaWarning              = 70
	quotaPopoverWidth float32 = 420
	quotaPopoverMaxH  float32 = 576
	quotaRPCTimeout           = 25 * time.Second
	quotaTestTimeout          = 12 * time.Second
)

// quotaSourceView mirrors the secret-free custom source metadata returned by
// the daemon; secrets never leave the daemon process.
type quotaSourceView struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Protocol     string  `json:"protocol"`
	BaseURL      string  `json:"base_url"`
	UserID       string  `json:"user_id,omitempty"`
	QuotaPerUnit float64 `json:"quota_per_unit,omitempty"`
	Currency     string  `json:"currency,omitempty"`
	RemoteHost   string  `json:"remote_host,omitempty"`
	HasSecret    bool    `json:"has_secret"`
}

// quotaSnapshotResponse is the aggregated quota.snapshot RPC response: the
// authoritative snapshot for the requested host plus host and source metadata.
type quotaSnapshotResponse struct {
	quota.SnapshotResult
	Hosts           []string          `json:"hosts"`
	Sources         []quotaSourceView `json:"sources"`
	PeakPercent     float64           `json:"peak_percent"`
	PeakKnown       bool              `json:"peak_known"`
	Cached          bool              `json:"cached"`
	Fresh           bool              `json:"fresh"`
	CooldownSeconds int               `json:"cooldown_seconds"`
	FetchError      string            `json:"fetch_error"`
}

type quotaUIState struct {
	open        bool
	scopeHost   string // "" = local machine, otherwise SSH remote host
	hosts       []string
	sources     []quotaSourceView
	loading     map[string]bool
	cooldownSec map[string]int
	snapshots   map[string]quota.SnapshotResult
	fetchErr    map[string]string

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
	saving         bool
	loaded         bool
}

func (a *App) quotaState() *quotaUIState {
	if a.quota == nil {
		a.quota = &quotaUIState{
			loading:      map[string]bool{},
			cooldownSec:  map[string]int{},
			snapshots:    map[string]quota.SnapshotResult{},
			fetchErr:     map[string]string{},
			tokenPeriods: map[string]string{},
		}
	}
	a.quota.loaded = true
	return a.quota
}

// quotaScopeHosts returns "" (local) followed by every unique configured SSH host.
func (a *App) quotaScopeHosts() []string {
	hosts := []string{""}
	seen := map[string]bool{"": true}
	add := func(h string) {
		h = strings.TrimSpace(h)
		if h != "" && !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	for _, p := range a.activeProjects() {
		add(p.Remote)
	}
	if st := a.quota; st != nil {
		for _, h := range st.hosts {
			add(h)
		}
		for _, src := range st.sources {
			add(src.RemoteHost)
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
	a.closePairingPopover()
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

func quotaSnapshotParams(host string, force, cachedOnly bool) map[string]any {
	return map[string]any{
		"host":              host,
		"force":             force,
		"cached_only":       cachedOnly,
		"use_stored_custom": true,
	}
}

// quotaEventHost extracts the host carried by a quota.changed event payload.
func quotaEventHost(ev protocol.Event) string {
	var payload struct {
		Host string `json:"host"`
	}
	if len(ev.Payload) > 0 {
		_ = json.Unmarshal(ev.Payload, &payload)
	}
	return strings.TrimSpace(payload.Host)
}

// refreshQuota fetches built-in and custom quota snapshots for host ("" = local)
// through the local daemon. The daemon owns cache, cooldown and upstream I/O.
func (a *App) refreshQuota(host string, force bool) {
	a.refreshQuotaWith(host, force, false)
}

// refreshQuotaCached loads the daemon-cached snapshot for host without touching
// upstream providers.
func (a *App) refreshQuotaCached(host string) {
	a.refreshQuotaWith(host, false, true)
}

// refreshQuotaCaches warms cached snapshots for every known host so the rail
// badge and popover open instantaneously without a spinner.
func (a *App) refreshQuotaCaches() {
	for _, h := range a.quotaScopeHosts() {
		a.refreshQuotaCached(h)
	}
}

func (a *App) refreshQuotaWith(host string, force, cachedOnly bool) {
	host = strings.TrimSpace(host)
	st := a.quotaState()
	call := a.rpcFunc()
	if call == nil {
		st.fetchErr[host] = errLocalDaemonUnavailable.Error()
		return
	}
	if st.loading[host] {
		return
	}
	st.loading[host] = true
	st.fetchErr[host] = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), quotaRPCTimeout)
		defer cancel()
		var resp quotaSnapshotResponse
		err := call(ctx, protocol.MethodQuotaSnapshot, quotaSnapshotParams(host, force, cachedOnly), &resp)
		a.post(func() {
			st.loading[host] = false
			if err != nil {
				st.fetchErr[host] = err.Error()
				return
			}
			a.applyQuotaResponse(host, resp)
			if cachedOnly && host == "" {
				for _, h := range resp.Hosts {
					if h == "" || st.snapshots[h].UpdatedAt > 0 || st.loading[h] {
						continue
					}
					a.refreshQuotaCached(h)
				}
			}
		})
	}()
}

// applyQuotaResponse installs the daemon response into the UI state.
func (a *App) applyQuotaResponse(host string, resp quotaSnapshotResponse) {
	st := a.quotaState()
	if len(resp.Hosts) > 0 {
		st.hosts = resp.Hosts
	}
	if resp.Sources != nil {
		st.sources = resp.Sources
	}
	if resp.FetchError != "" {
		st.fetchErr[host] = resp.FetchError
	} else {
		st.fetchErr[host] = ""
	}
	st.cooldownSec[host] = resp.CooldownSeconds
	snap := resp.SnapshotResult
	snap.Host = host
	if len(snap.Providers) > 0 || snap.UpdatedAt > 0 {
		st.snapshots[host] = quota.MergeStaleFallback(st.snapshots[host], snap)
	}
}

// refreshQuotaFromEvent applies a cached quota.changed refresh synchronously.
func (a *App) refreshQuotaFromEvent(host string) error {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	var resp quotaSnapshotResponse
	if err := a.daemonCall(ctx, protocol.MethodQuotaSnapshot, quotaSnapshotParams(host, false, true), &resp); err != nil {
		return err
	}
	a.applyQuotaResponse(host, resp)
	return nil
}

func quotaUpsertSourceView(list []quotaSourceView, saved quotaSourceView) []quotaSourceView {
	out := make([]quotaSourceView, 0, len(list)+1)
	replaced := false
	for _, item := range list {
		if item.ID == saved.ID {
			out = append(out, saved)
			replaced = true
			continue
		}
		out = append(out, item)
	}
	if !replaced {
		out = append(out, saved)
	}
	return out
}

func quotaRemoveSourceView(list []quotaSourceView, id string) []quotaSourceView {
	out := make([]quotaSourceView, 0, len(list))
	for _, item := range list {
		if item.ID != id {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) testQuotaCustomSource(src quota.CustomSource, useStoredSecret bool) {
	st := a.quotaState()
	if st.testBusy {
		return
	}
	call := a.rpcFunc()
	if call == nil {
		st.formErr = errLocalDaemonUnavailable.Error()
		return
	}
	st.testBusy = true
	st.formErr = ""
	st.testResult = nil
	params := map[string]any{
		"source":            src,
		"use_stored_secret": useStoredSecret,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), quotaTestTimeout)
		defer cancel()
		var snap quota.ProviderSnapshot
		err := call(ctx, protocol.MethodQuotaTest, params, &snap)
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

// quotaPopover renders the floating bottom-left subscription & balance popover.
func (a *App) quotaPopover() {
	watchUI(a.quotaPopoverKey, func(string) {
		st := a.quotaState()
		if !st.open {
			return
		}
		a.quotaPopoverView(st)
	})
}

func (a *App) quotaPopoverView(st *quotaUIState) {
	p := a.palette
	ui.Overlay(func() {
		panel := ui.Column().Key("quota-popover").Style(
			style.Position(style.Absolute),
			style.Left(activityRailWidth+10), style.Bottom(14),
			style.Width(dialogWidth(quotaPopoverWidth, activityRailWidth+24)),
			style.MaxHeight(dialogHeight(quotaPopoverMaxH, 28)),
			floatingPanel(p),
			style.Background(p.PopoverGround),
			style.Overflow(style.Clip),
		)
		// Make the panel itself a hit target in gaps between interactive children.
		panel.OnHover(func(bool) {})
		panel.OverlayShortcut(0, ui.KeyEscape, func() {
			if st.editing {
				st.editing = false
				return
			}
			st.open = false
			st.editing = false
		})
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
	hosts, _ := json.Marshal(a.quotaScopeHosts())
	testResult, _ := json.Marshal(st.testResult)
	periods, _ := json.Marshal(st.tokenPeriods)
	expanded, _ := json.Marshal(st.expandedModels)
	return fmt.Sprintf("%t|%t|%s|%t|%t|%t|%t|%d|%s|%s|%s|%s|%s|%s|%s|%t|%s|%s|%s|%t|%s|%s",
		st.open, st.editing, host, st.loading[host], st.agyExpanded, st.testBusy, st.saving,
		st.cooldownSec[host], st.fetchErr[host], snapshot, sources, hosts,
		testResult, periods, st.formErr, st.editHasSecret, st.editID, st.draftProtocol,
		st.draftCurrency, a.palette.Dark, expanded, st.draftHost)
}

func (a *App) quotaOverviewView(st *quotaUIState) {
	p := a.palette
	host := st.scopeHost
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
					ui.Text(t("订阅与额度", "Subscriptions & Quota")).Style(panelTitle(p.Ink))
					if peak, ok := quotaPeak(snap); ok {
						lv := quotaLevel(peak)
						a.quotaPill(fmt.Sprintf(t("最高已用 %.0f%%", "Peak %.0f%%"), peak), quotaToneColor(p, lv), quotaToneInk(p, lv))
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
				ui.Text(sub).Style(style.FontSize(metaFont), style.TextColor(subColor), style.SingleLine(true), style.Ellipsis("…")).Tooltip(sub)
			})
			// Refresh icon button
			refreshTip := t("立即刷新（5 秒冷却防限流）", "Refresh now (5s cooldown)")
			if cd := st.cooldownSec[host]; cd > 0 {
				refreshTip = fmt.Sprintf(t("刷新冷却中（%d 秒后可重试）", "Refresh cooling down (%ds)"), cd)
			}
			refreshBtn := ui.ButtonBase().Style(style.Width(30), style.Height(30), style.Radius(panelControlRadius), style.Background(statusCardColor(p)), style.Justify(style.Center), style.Align(style.Center)).
				Label(t("刷新额度", "Refresh quota")).Tooltip(refreshTip)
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
			addBtn := ui.ButtonBase().Style(style.Width(panelControlHeight), style.Height(panelControlHeight), panelPrimaryStyle(p), style.Justify(style.Center), style.Align(style.Center)).
				Label(t("添加自定义额度", "Add custom quota")).Tooltip(t("添加 New-API 或自定义中转站", "Add New-API or custom relay"))

			addBtn.Children(func() {
				ui.Icon(Chrome("plus")).Style(style.Width(15), style.Height(15), style.TextColor(p.primaryInk()))
			})
			addBtn.OnClick(func() {
				a.openQuotaEditor(nil)
			})
		})

		// Scope switcher (only shown when SSH remote projects exist).
		if len(hosts) > 1 {
			panelSegmentGroup(p).Style(style.Width(style.Fill)).Children(func() {
				for _, h := range hosts {
					h := h
					label := t("本机", "Local")
					if h != "" {
						label = h
					}
					on := st.scopeHost == h
					seg := panelChoice(p, label, on, regularChoice).Style(style.Width(0), style.MinWidth(0), style.Grow(1)).Tooltip(label)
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
	ui.ScrollView().TrackScroll(a.scrollState("quota-overview:"+st.scopeHost)).Style(style.Width(style.Fill), style.MaxHeight(dialogHeight(quotaPopoverMaxH-106, 28+106))).Children(func() {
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
	ui.Column().Style(quotaCardStyle(p)).Children(func() {
		// Card header
		ui.Row().Style(style.Width(style.Fill), style.Gap(9), style.Align(style.Center)).Children(func() {
			quotaMarkChip(p, prov.Kind)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Text(prov.Name).Style(style.FontSize(13), style.FontWeight(600), style.LetterSpacing(-0.13), style.TextColor(p.Ink))
					if prov.Plan != "" {
						plan := prov.Plan
						if plan == "Local" {
							plan = t("本地统计", "Local")
						}
						a.quotaPill(plan, quotaToneColor(p, quotaLevelNormal), quotaToneInk(p, quotaLevelNormal))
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
						a.quotaPillTooltip(label, quotaToneColor(p, quotaLevelWarning), quotaToneInk(p, quotaLevelWarning), tip)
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
			canToggle := prov.Kind == quota.KindAgy && len(prov.Windows) > 4
			budget := len(prov.Windows)
			if canToggle && !st.agyExpanded {
				budget = 4
			}
			now := time.Now()
			groups := quotaWindowGroups(prov.Windows)
			ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
				for _, g := range groups {
					if budget <= 0 {
						break
					}
					if len(g.Windows) > budget {
						g.Windows = g.Windows[:budget]
						g.Tags = g.Tags[:budget]
					}
					budget -= len(g.Windows)
					a.quotaWindowGroupView(g, now)
				}
			})
			if canToggle {
				toggleLabel := fmt.Sprintf(t("展开全部 %d 项", "Show all %d"), len(prov.Windows))
				if st.agyExpanded {
					toggleLabel = t("收起", "Show less")
				}
				more := ui.ButtonBase().Style(style.Height(20), style.Padding(0, 4), style.Radius(5)).Label(toggleLabel)
				more.Style(style.Hover(style.Background(p.Hover)))
				more.Children(func() {
					ui.Text(toggleLabel).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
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
				ui.Text(hint).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…")).Tooltip(hint)
			}
		}

		// Optional balance footer (Claude Extra Usage / Codex Credits).
		if prov.Balance != nil {
			a.quotaSubBalanceRow(prov.Balance)
		}
	})
}

type quotaWindowGroup struct {
	Title   string
	Windows []quota.QuotaWindow
	Tags    []string
}

func quotaGroupTitle(raw string) string {
	title := strings.TrimSpace(raw)
	if len(title) >= len(" models") && strings.EqualFold(title[len(title)-len(" models"):], " models") {
		title = strings.TrimSpace(title[:len(title)-len(" models")])
	}
	return title
}

func quotaWindowGroups(ws []quota.QuotaWindow) []quotaWindowGroup {
	var groups []quotaWindowGroup
	for _, w := range ws {
		title := ""
		tag := w.Label
		if idx := strings.LastIndex(w.Label, " · "); idx >= 0 {
			title = quotaGroupTitle(w.Label[:idx])
			tag = strings.TrimSpace(w.Label[idx+len(" · "):])
		}
		if len(groups) > 0 && groups[len(groups)-1].Title == title {
			g := &groups[len(groups)-1]
			g.Windows = append(g.Windows, w)
			g.Tags = append(g.Tags, tag)
			continue
		}
		groups = append(groups, quotaWindowGroup{
			Title:   title,
			Windows: []quota.QuotaWindow{w},
			Tags:    []string{tag},
		})
	}
	return groups
}

func quotaWindowSpan(tag string) time.Duration {
	head := strings.ToLower(strings.TrimSpace(tag))
	if sp := strings.IndexByte(head, ' '); sp >= 0 {
		head = head[:sp]
	}
	if len(head) < 2 {
		return 0
	}
	unit := head[len(head)-1]
	n, err := strconv.Atoi(head[:len(head)-1])
	if err != nil || n <= 0 {
		return 0
	}
	switch unit {
	case 'h':
		return time.Duration(n) * time.Hour
	case 'd':
		return time.Duration(n) * 24 * time.Hour
	default:
		return 0
	}
}

func quotaWindowPace(w quota.QuotaWindow, tag string, now time.Time) (float64, bool) {
	span := quotaWindowSpan(tag)
	if span <= 0 || w.ResetAt <= 0 {
		return 0, false
	}
	remaining := time.Unix(w.ResetAt, 0).Sub(now)
	if remaining <= 0 {
		return 0, false
	}
	pace := 1 - float64(remaining)/float64(span)
	if pace < 0 {
		pace = 0
	} else if pace > 1 {
		pace = 1
	}
	return pace, true
}

func quotaResetShort(resetAt int64, now time.Time) string {
	if resetAt <= 0 {
		return ""
	}
	d := time.Unix(resetAt, 0).Sub(now)
	if d <= 0 {
		return t("即将重置", "soon")
	}
	if d < time.Minute {
		return "<1m"
	}
	totalMins := int(d.Minutes())
	days := totalMins / (60 * 24)
	hours := (totalMins % (60 * 24)) / 60
	mins := totalMins % 60
	if days >= 1 {
		if hours > 0 {
			return fmt.Sprintf("%dd %dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}
	if hours >= 1 {
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}

func (a *App) quotaWindowGroupView(g quotaWindowGroup, now time.Time) {
	p := a.palette
	allUnused := len(g.Windows) > 0
	for _, w := range g.Windows {
		if w.UsedPercent != 0 || w.ResetAt > 0 {
			allUnused = false
			break
		}
	}
	if allUnused {
		bg, edge := quotaTileColors(p, quotaLevelNormal)
		title := g.Title
		if title == "" {
			title = t("其他", "Other")
		}
		parts := make([]string, 0, len(g.Windows))
		for i := range g.Windows {
			parts = append(parts, quotaWindowDisplayLabel(g.Tags[i])+" 0%")
		}
		summary := strings.Join(parts, " · ") + "  " + t("未使用", "Unused")
		ui.Row().Style(style.Width(style.Fill), style.Height(34), style.Radius(10), style.Padding(0, 12), style.Align(style.Center), style.Gap(10), style.Background(bg), style.BorderWidth(1), style.BorderColor(edge)).Children(func() {
			ui.Text(title).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			ui.Text(summary).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.NoShrink(true))
		})
		return
	}

	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		if g.Title != "" {
			ui.Text(g.Title).Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(p.Muted), style.LetterSpacing(0.2))
		}
		for i := 0; i < len(g.Windows); i += 2 {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				a.quotaWindowTile(g.Windows[i], g.Tags[i], now)
				if i+1 < len(g.Windows) {
					a.quotaWindowTile(g.Windows[i+1], g.Tags[i+1], now)
				} else {
					ui.Box().Style(style.Grow(1), style.Basis(0))
				}
			})
		}
	})
}

func (a *App) quotaWindowTile(w quota.QuotaWindow, tag string, now time.Time) {
	p := a.palette
	pct := w.UsedPercent
	unused := pct == 0 && w.ResetAt <= 0
	lv := quotaLevel(pct)
	bg, edge := quotaTileColors(p, lv)
	tone := quotaToneColor(p, lv)
	num := p.Ink
	switch {
	case unused:
		num = p.Muted
	case lv != quotaLevelNormal:
		num = quotaToneInk(p, lv)
	}
	trackAlpha := float32(0.075)
	if p.Dark {
		trackAlpha = 0.12
	}
	track := mixColor(bg, p.Ink, trackAlpha)
	pace, hasPace := quotaWindowPace(w, tag, now)

	tile := ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Padding(11, 12), style.Radius(12), style.Gap(7), style.Background(bg), style.BorderWidth(1), style.BorderColor(edge))
	if w.Detail != "" {
		tile.Tooltip(w.Detail)
	}
	tile.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			if lv != quotaLevelNormal {
				ui.Box().Style(style.Width(5), style.Height(5), style.Radius(2.5), style.Background(tone), style.NoShrink(true))
			}
			ui.Text(quotaWindowDisplayLabel(tag)).Style(style.FontSize(11), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			switch {
			case unused:
				ui.Text(t("未使用", "Unused")).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.NoShrink(true))
			case w.ResetAt > 0:
				short := quotaResetShort(w.ResetAt, now)
				full := quota.FormatReset(w.ResetAt, now, isChinese())
				resetRow := ui.Row().Style(style.Gap(3), style.Align(style.Center), style.NoShrink(true))
				if full != "" {
					resetRow.Tooltip(full)
				}
				resetRow.Children(func() {
					if svg := Chrome("clock"); svg != nil {
						ui.Icon(svg).Style(style.Width(10), style.Height(10), style.TextColor(p.Muted))
					}
					ui.Text(short).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				})
			}
		})

		ui.Spans([]ui.Span{
			{Text: fmt.Sprintf("%.0f", pct), Style: style.Of(style.FontSize(22), style.FontWeight(600), style.LetterSpacing(-0.44), style.TextColor(num))},
			{Text: "%", Style: style.Of(style.FontSize(13), style.FontWeight(500), style.TextColor(hexaAlpha(num, 0.7)))},
			{Text: " " + t("已用", "used"), Style: style.Of(style.FontSize(metaFont), style.FontWeight(400), style.TextColor(p.Muted))},
		})

		a.quotaTileBar(pct, tone, track, bg, pace, hasPace)
	})
}

func (a *App) quotaTileBar(pct float64, fill, track, halo style.Color, pace float64, hasPace bool) {
	p := a.palette
	ratio := float32(math.Max(0, math.Min(100, pct)) / 100.0)
	tickColor := hexa(0x1F2329, 0.32)
	if p.Dark {
		tickColor = hexa(0xE8E8EA, 0.38)
	}
	bar := ui.Box().Style(style.Width(style.Fill), style.Height(10))
	if hasPace {
		state := t("正常", "on pace")
		if pct > pace*100 {
			state = t("偏快", "ahead of pace")
		}
		bar.Tooltip(fmt.Sprintf(t("时间已过 %.0f%% · 已用 %.0f%%（%s）", "%.0f%% of window elapsed · %.0f%% used (%s)"), pace*100, pct, state))
	}
	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		const barH float32 = 5
		barR := ui.Rect{X: r.X, Y: r.Y + (r.H-barH)/2, W: r.W, H: barH}
		rad := barH / 2
		pt.Fill(barR, track, rad)
		if ratio > 0 {
			fw := barR.W * ratio
			if fw < barR.H {
				fw = barR.H
			}
			if fw > barR.W {
				fw = barR.W
			}
			pt.Fill(ui.Rect{X: barR.X, Y: barR.Y, W: fw, H: barR.H}, fill, rad)
		}
		if hasPace {
			cx := r.X + r.W*float32(pace)
			hx := cx - 2
			if hx < r.X {
				hx = r.X
			}
			if hx+4 > r.X+r.W {
				hx = r.X + r.W - 4
			}
			pt.Fill(ui.Rect{X: hx, Y: r.Y, W: 4, H: r.H}, halo, 2)

			tx := cx - 1
			if tx < r.X {
				tx = r.X
			}
			if tx+2 > r.X+r.W {
				tx = r.X + r.W - 2
			}
			pt.Fill(ui.Rect{X: tx, Y: r.Y, W: 2, H: r.H}, tickColor, 1)
		}
	})
}

func (a *App) quotaProgressBar(pct float64, fill style.Color) {
	p := a.palette
	track := quotaTrackColor(p)
	ratio := float32(math.Max(0, math.Min(100, pct)) / 100.0)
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
		pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: fw, H: r.H}, fill, rad)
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
	panelSegmentGroup(p).Style(style.NoShrink(true)).Children(func() {
		for _, item := range periods {
			id, lbl := item[0], item[1]
			on := active == id
			btn := panelChoice(p, lbl, on, compactChoice)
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
			ui.Text(t("预估", "Est.")).Style(style.FontSize(metaFont), style.TextColor(p.Muted)).Tooltip(t("来自本地会话日志估算", "Estimated from local session transcripts"))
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
				ui.Text(item.label).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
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
		ui.Text(label).Style(style.FontSize(metaFont), style.TextColor(p.Faint), style.Grow(1))
		if bal.Unlimited {
			ui.Text(t("无限额度", "Unlimited")).Style(style.FontSize(metaFont), style.TextColor(p.Green))
		} else if bal.Total > 0 {
			ui.Textf("%s%.2f / %s%.2f", bal.Currency, bal.Used, bal.Currency, bal.Total).
				Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Muted))
		} else {
			ui.Textf("%s%.2f", bal.Currency, bal.Remaining).
				Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Ink))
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
	var scoped []quotaSourceView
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
			ui.Text(t("自定义中转站", "Custom Relays")).Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(p.Faint), style.Grow(1))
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

func (a *App) quotaCustomCard(st *quotaUIState, src quotaSourceView, card quota.ProviderSnapshot) {
	p := a.palette
	box := ui.Column().Style(quotaCardStyle(p))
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
					a.quotaPill(proto, p.Muted, p.Muted)
				})
				if card.Subtitle != "" {
					ui.Text(card.Subtitle).Style(style.FontSize(metaFont), style.TextColor(p.Faint), style.SingleLine(true), style.Ellipsis("…"))
				}
			})
			ui.Show(hovered, func() {
				editBtn := ui.ButtonBase().Style(style.Height(22), style.Padding(0, 6), style.Radius(6)).Label(t("编辑", "Edit"))
				editBtn.Style(style.Hover(style.Background(p.Hover)))
				editBtn.Children(func() {
					ui.Text(t("编辑", "Edit")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				})
				editBtn.OnClick(func() {
					copySrc := src
					a.openQuotaEditor(&copySrc)
				})
				confirming := ui.NewSignal(false)
				ui.Show(func() bool { return !confirming.Get() }, func() {
					delBtn := ui.ButtonBase().Style(style.Width(24), style.Height(24), style.Radius(panelControlRadius), style.Justify(style.Center), style.Align(style.Center)).Label(t("删除", "Delete")).Tooltip(t("删除自定义中转站", "Delete custom relay"))
					delBtn.Style(style.Hover(style.Background(p.Hover)))
					delBtn.Children(func() {
						if svg := Chrome("x"); svg != nil {
							ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(p.Faint))
						}
					})
					delBtn.OnClick(func() {
						confirming.Set(true)
					})
				}, func() {
					confirmBtn := ui.ButtonBase().Style(style.Height(24), style.Padding(0, 8), style.Radius(panelControlRadius)).Label(t("确认删除", "Confirm delete")).Tooltip(t("再次点击确认删除", "Click again to confirm delete"))
					confirmBtn.Style(style.Hover(style.Background(p.Hover)))
					confirmBtn.Children(func() {
						ui.Text(t("确认删除", "Confirm delete")).Style(style.FontSize(metaFont), style.TextColor(p.Red))
					})
					confirmBtn.OnClick(func() {
						a.deleteQuotaSource(src.ID)
					})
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
					ui.Text(t("剩余", "left")).Style(style.FontSize(metaFont), style.TextColor(p.Faint))
				}
				ui.Spacer()
				if bal.Total > 0 && !bal.Unlimited {
					ui.Textf(t("已用 %s%.2f / %s%.2f", "Used %s%.2f / %s%.2f"),
						bal.Currency, bal.Used, bal.Currency, bal.Total).
						Style(style.Font(homeMonoFont), style.FontSize(metaFont), style.TextColor(p.Muted))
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
				ui.Text(strings.Join(metaParts, " · ")).Style(style.FontSize(metaFont), style.TextColor(p.Faint))
			}
		}
	})
}

func (a *App) quotaUnconfiguredRow(list []quota.ProviderSnapshot) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Padding(4, 2, 0, 2), style.Gap(5)).Children(func() {
		ui.Text(t("未登录 / 未检测到的内置订阅", "Not signed in")).Style(style.FontSize(metaFont), style.TextColor(p.Faint))
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6)).Children(func() {
			for _, prov := range list {
				tip := prov.Name
				if prov.LoginHint != "" {
					tip = fmt.Sprintf(t("在终端运行 `%s` 登录后即可查看", "Run `%s` to sign in"), prov.LoginHint)
				}
				ui.Row().Style(style.Height(24), style.Padding(0, 8), style.Gap(5), style.Radius(7), style.Background(p.Chip), style.Align(style.Center)).Tooltip(tip).Children(func() {
					AgentMark(prov.Kind, 12, agentColor(p, agentsession.AgentKind(prov.Kind)))
					ui.Text(prov.Name).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
				})
			}
		})
	})
}

// openQuotaEditor switches the popover to the inline add/edit custom source form.
func (a *App) openQuotaEditor(existing *quotaSourceView) {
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
	st.editHasSecret = existing.HasSecret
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
	st.draftCurrency = existing.Currency
	if st.draftCurrency == "" {
		st.draftCurrency = "$"
	}
	st.draftHost = existing.RemoteHost
}

func (a *App) draftCustomSource(st *quotaUIState) quota.CustomSource {
	unit, _ := strconv.ParseFloat(strings.TrimSpace(st.draftQuotaUnit), 64)
	secret := strings.TrimSpace(st.draftSecret)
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

// saveQuotaEditor persists the custom source through the local daemon. Editing
// an existing source with a blank secret keeps the stored secret unchanged.
func (a *App) saveQuotaEditor() {
	st := a.quotaState()
	if st.saving {
		return
	}
	src := a.draftCustomSource(st)
	if src.Name == "" {
		st.formErr = t("请填写名称", "Name is required")
		return
	}
	if src.BaseURL == "" {
		st.formErr = t("请填写站点 Base URL", "Base URL is required")
		return
	}
	if strings.TrimSpace(st.draftSecret) == "" && !(st.editID != "" && st.editHasSecret) {
		st.formErr = t("请填写访问令牌或 API Key", "Token or API key is required")
		return
	}
	call := a.rpcFunc()
	if call == nil {
		st.formErr = errLocalDaemonUnavailable.Error()
		return
	}
	params := map[string]any{
		"source":         src,
		"secret":         strings.TrimSpace(st.draftSecret),
		"replace_secret": st.editID == "",
	}
	st.saving = true
	st.formErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
		defer cancel()
		var resp struct {
			Source quotaSourceView `json:"source"`
		}
		err := call(ctx, protocol.MethodQuotaSourcesSave, params, &resp)
		a.post(func() {
			st.saving = false
			if err != nil {
				st.formErr = err.Error()
				return
			}
			saved := resp.Source
			if saved.ID == "" {
				saved.ID = src.ID
			}
			st.sources = quotaUpsertSourceView(st.sources, saved)
			st.editing = false
			st.scopeHost = strings.TrimSpace(saved.RemoteHost)
			a.refreshQuota(st.scopeHost, true)
		})
	}()
}

// deleteQuotaSource removes a custom source through the local daemon and
// drops its cached cards; the daemon also cleans its cached snapshots.
func (a *App) deleteQuotaSource(id string) {
	st := a.quotaState()
	call := a.rpcFunc()
	if call == nil {
		st.fetchErr[st.scopeHost] = errLocalDaemonUnavailable.Error()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
		defer cancel()
		var resp struct {
			OK bool `json:"ok"`
		}
		err := call(ctx, protocol.MethodQuotaSourcesDelete, map[string]any{"id": id}, &resp)
		a.post(func() {
			if err != nil {
				st.fetchErr[st.scopeHost] = err.Error()
				return
			}
			st.sources = quotaRemoveSourceView(st.sources, id)
			// Remove the deleted card immediately from cached snapshots.
			for host, snap := range st.snapshots {
				filtered := make([]quota.ProviderSnapshot, 0, len(snap.Providers))
				for _, prov := range snap.Providers {
					if prov.CustomID != id {
						filtered = append(filtered, prov)
					}
				}
				if len(filtered) == len(snap.Providers) {
					continue
				}
				snap.Providers = filtered
				st.snapshots[host] = snap
			}
			a.refreshQuotaCached(st.scopeHost)
		})
	}()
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
		ui.Text(title).Style(panelTitle(p.Ink), style.Grow(1))
	})
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))

	ui.ScrollView().TrackScroll(a.scrollState("quota-editor:"+st.editID)).Style(style.Width(style.Fill), style.MaxHeight(dialogHeight(quotaPopoverMaxH-110, 28+110))).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 16), style.Gap(10)).Children(func() {
			// Protocol switch
			ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
				ui.Text(t("接入协议", "Protocol")).Style(style.FontSize(11), style.TextColor(p.Muted))
				panelSegmentGroup(p).Style(style.Width(style.Fill)).Children(func() {
					opts := [][2]string{
						{quota.KindNewAPI, t("New-API 系统令牌", "New-API Token")},
						{quota.KindAPIKey, t("API Key 余额", "API Key Balance")},
					}
					for _, opt := range opts {
						id, lbl := opt[0], opt[1]
						on := st.draftProtocol == id
						seg := panelChoice(p, lbl, on, regularChoice).Style(style.Grow(1))
						seg.OnClick(func() {
							st.draftProtocol = id
							st.testResult = nil
							st.formErr = ""
						})
					}
				})
			})

			a.quotaInputField(t("名称", "Name"), t("例如：公司 New-API", "e.g. Company New-API"), &st.draftName, false, a.saveQuotaEditor)
			a.quotaInputField("Base URL", "https://api.example.com", &st.draftBaseURL, false, a.saveQuotaEditor)

			secretLabel := t("系统访问令牌（System Access Token）", "System Access Token")
			secretHint := t("个人设置中生成的系统令牌", "Generated in personal settings")
			if st.draftProtocol == quota.KindAPIKey {
				secretLabel = "API Key"
				secretHint = "sk-…"
			}
			if st.editHasSecret {
				secretHint = t("留空则保持已保存密钥不变", "Leave blank to keep existing token")
			}
			a.quotaInputField(secretLabel, secretHint, &st.draftSecret, true, a.saveQuotaEditor)

			if st.draftProtocol == quota.KindNewAPI {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
					ui.Column().Style(style.Grow(1), style.Gap(4)).Children(func() {
						ui.Text("User ID (New-Api-User)").Style(style.FontSize(11), style.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.draftUserID)).Placeholder("1").OnSubmit(a.saveQuotaEditor).Style(style.Width(style.Fill))
					})
					ui.Column().Style(style.Grow(1), style.Gap(4)).Children(func() {
						ui.Text(t("额度倍率（每 1 单位）", "Quota per unit")).Style(style.FontSize(11), style.TextColor(p.Muted))
						ui.TextInput(bindUI(&st.draftQuotaUnit)).Placeholder("500000").OnSubmit(a.saveQuotaEditor).Style(style.Width(style.Fill))
					})
				})
			}

			// Currency & optional remote execution scope
			ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Gap(4)).Children(func() {
					ui.Text(t("货币符号", "Currency")).Style(style.FontSize(11), style.TextColor(p.Muted))
					panelSegmentGroup(p).Children(func() {
						for _, cur := range []string{"$", "¥"} {
							cur := cur
							on := st.draftCurrency == cur
							b := panelChoice(p, cur, on, compactChoice).Style(style.Width(36))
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
						panelSegmentGroup(p).Style(style.Width(style.Fill)).Children(func() {
							for _, h := range hosts {
								h := h
								lbl := t("本机", "Local")
								if h != "" {
									lbl = h
								}
								on := st.draftHost == h
								b := panelChoice(p, lbl, on, compactChoice).Style(style.Grow(1), style.MinWidth(0))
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
				hasStoredSecret := st.editID != "" && st.editHasSecret
				if src.BaseURL == "" || (src.Secret == "" && !hasStoredSecret) {
					st.formErr = t("请先填写 Base URL 与访问令牌", "Enter Base URL and token first")
				} else {
					a.testQuotaCustomSource(src, src.Secret == "" && hasStoredSecret)
				}
			}
		})
		ui.Spacer()
		ui.Button(t("取消", "Cancel")).Style(style.FontSize(11.5)).OnClick(func() {
			st.editing = false
		})
		saveLabel := t("保存", "Save")
		if st.saving {
			saveLabel = t("保存中…", "Saving…")
		}
		saveBtn := panelPrimaryButton(saveLabel).Style(style.FontSize(11.5))
		saveBtn.OnClick(func() {
			a.saveQuotaEditor()
		})
	})
}

func (a *App) quotaInputField(label, placeholder string, value *string, password bool, onSubmit ...func()) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(p.Muted))
		inp := ui.TextInput(bindUI(value))
		inp.Placeholder(placeholder).Style(style.Width(style.Fill))
		if password {
			inp.Password(true)
		}
		if len(onSubmit) > 0 && onSubmit[0] != nil {
			inp.OnSubmit(onSubmit[0])
		}
	})
}

const (
	quotaLevelNormal = iota
	quotaLevelWarning
	quotaLevelCritical
)

func quotaLevel(pct float64) int {
	switch {
	case pct >= quotaCritical:
		return quotaLevelCritical
	case pct >= quotaWarning:
		return quotaLevelWarning
	default:
		return quotaLevelNormal
	}
}

func quotaToneColor(p Palette, level int) style.Color {
	switch level {
	case quotaLevelCritical:
		if p.Dark {
			return hex(0xEE8B83)
		}
		return hex(0xE57A72)
	case quotaLevelWarning:
		if p.Dark {
			return hex(0xE6B066)
		}
		return hex(0xE2A651)
	default:
		if p.Dark {
			return hex(0x6FBAB1)
		}
		return hex(0x5FA8A0)
	}
}

func quotaToneInk(p Palette, level int) style.Color {
	switch level {
	case quotaLevelCritical:
		if p.Dark {
			return hex(0xF29C95)
		}
		return hex(0xC24E46)
	case quotaLevelWarning:
		if p.Dark {
			return hex(0xEBBE7D)
		}
		return hex(0xA8701F)
	default:
		if p.Dark {
			return hex(0x92D1C9)
		}
		return hex(0x3C7E77)
	}
}

func quotaTileColors(p Palette, level int) (bg, edge style.Color) {
	if level == quotaLevelNormal {
		if p.Dark {
			return mixColor(statusCardColor(p), hex(0xFFFFFF), 0.035), hexa(0xFFFFFF, 0.04)
		}
		return hex(0xF6F7F9), hexa(0x0F172A, 0.035)
	}
	tone := quotaToneColor(p, level)
	amt := float32(0.10)
	if p.Dark {
		amt = 0.11
	}
	return mixColor(statusCardColor(p), tone, amt), hexaAlpha(tone, 0.14)
}

func quotaCardStyle(p Palette) style.Attr {
	return style.Of(panelCardStyle(p), style.Width(style.Fill), style.Padding(14, 16), style.Gap(12))
}

func quotaMarkChip(p Palette, kind string) {
	c := agentColor(p, agentsession.AgentKind(kind))
	bgAlpha, edgeAlpha := float32(0.10), float32(0.16)
	if p.Dark {
		bgAlpha, edgeAlpha = 0.13, 0.22
	}
	ui.Box().Style(
		style.Width(28),
		style.Height(28),
		style.Radius(8),
		style.NoShrink(true),
		style.Background(hexaAlpha(c, bgAlpha)),
		style.BorderWidth(1),
		style.BorderColor(hexaAlpha(c, edgeAlpha)),
		style.Align(style.Center),
		style.Justify(style.Center),
	).Children(func() {
		AgentMark(kind, 16, c)
	})
}

func (a *App) quotaPill(label string, tone, fg style.Color) {
	p := a.palette
	bgAlpha, edgeAlpha := float32(0.10), float32(0.18)
	if p.Dark {
		bgAlpha, edgeAlpha = 0.12, 0.22
	}
	ui.Row().Style(style.Height(18), style.Padding(0, 7), style.Radius(9), style.Background(hexaAlpha(tone, bgAlpha)), style.BorderWidth(1), style.BorderColor(hexaAlpha(tone, edgeAlpha)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Text(label).Style(style.FontSize(badgeFont), style.FontWeight(550), style.TextColor(fg))
	})
}

func (a *App) quotaPillTooltip(label string, tone, fg style.Color, tip string) {
	p := a.palette
	bgAlpha, edgeAlpha := float32(0.10), float32(0.18)
	if p.Dark {
		bgAlpha, edgeAlpha = 0.12, 0.22
	}
	ui.Row().Style(style.Height(18), style.Padding(0, 7), style.Radius(9), style.Background(hexaAlpha(tone, bgAlpha)), style.BorderWidth(1), style.BorderColor(hexaAlpha(tone, edgeAlpha)), style.Align(style.Center), style.NoShrink(true)).Tooltip(tip).Children(func() {
		ui.Text(label).Style(style.FontSize(badgeFont), style.FontWeight(550), style.TextColor(fg))
	})
}

// Hairline is translucent. Blend two opaque surfaces for the painted track.
func quotaTrackColor(p Palette) style.Color {
	if p.Dark {
		return mixColor(statusCardColor(p), p.Ink, 0.12)
	}
	return mixColor(statusCardColor(p), p.Ink, 0.075)
}

func quotaLevelColor(p Palette, pct float64) style.Color {
	return quotaToneColor(p, quotaLevel(pct))
}

func quotaWindowDisplayLabel(raw string) string {
	switch strings.ToLower(raw) {
	case "5h":
		return t("5 小时", "5-hour")
	case "7d":
		return t("本周", "Weekly")
	case "7d sonnet":
		return t("本周 · Sonnet", "Weekly · Sonnet")
	case "7d opus":
		return t("本周 · Opus", "Weekly · Opus")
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
