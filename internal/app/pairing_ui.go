package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	qrcode "github.com/skip2/go-qrcode"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	// Pairing RPC method names are part of the local daemon contract.
	pairingMethodStart    = "chat.pair.start"
	pairingMethodSnapshot = "chat.pair.snapshot"
	pairingMethodRefresh  = "chat.pair.refresh"
	pairingMethodStop     = "chat.pair.stop"
	pairingMethodLAN      = "chat.pair.lan"
	pairingMethodRelay    = "chat.pair.relay"

	defaultPairingPort = 8787
	minPairingPort     = 1
	maxPairingPort     = 65535

	pairingPopoverWidth float32 = 780
	pairingPopoverMaxH  float32 = 580
	pairingQRSize       float32 = 220

	pairingRPCStartTimeout    = 6 * time.Second
	pairingRPCRefreshTimeout  = 6 * time.Second
	pairingRPCSnapshotTimeout = 1200 * time.Millisecond
	pairingRPCStopTimeout     = 800 * time.Millisecond
	pairingQuitWaitTimeout    = 4 * time.Second
)

// daemonPairingSnapshot mirrors the snake_case snapshot returned by the local
// daemon's chat.pair.* RPC methods. Payload is transient: it is decoded into a
// QR bitmap and never logged or persisted. Code is only kept while active.
type daemonPairingSnapshot struct {
	Devices          []chatbridge.PairedDevice `json:"devices,omitempty"`
	State            string                    `json:"state"`
	Running          bool                      `json:"running"`
	Endpoint         string                    `json:"endpoint"`
	Payload          string                    `json:"payload"`
	Code             string                    `json:"code"`
	ExpiresAt        string                    `json:"expires_at"`
	RemainingMS      int64                     `json:"remaining_ms"`
	PairedDevices    int                       `json:"paired_devices"`
	LanEnabled       bool                      `json:"lan_enabled"`
	LanRunning       bool                      `json:"lan_running"`
	LanPort          int                       `json:"lan_port"`
	LanPasswordSet   bool                      `json:"lan_password_set"`
	LanError         string                    `json:"lan_error"`
	RelayURL         string                    `json:"relay_url"`
	RelayID          string                    `json:"relay_id"`
	RelayFingerprint string                    `json:"relay_fingerprint"`
	RelayConnected   bool                      `json:"relay_connected"`
	RelayError       string                    `json:"relay_error"`
}

type pairingUIState struct {
	scopeID, scopeBusy string
	confirmID          string
	removingID         string
	removeErr          string
	expandedPeers      map[string]bool
	unpairFn           func(context.Context, string) (daemonPairingSnapshot, error)
	open               bool
	settingsOwner      bool
	inviteRequested    bool
	loading            bool
	refreshing         bool
	port               int
	portDraft          string
	portErr            string
	errMsg             string

	lanPasswordDraft    string
	lanErr              string
	relayURLDraft       string
	relayURLInitialized bool
	relayKeyDraft       string
	relayErr            string
	extBusy             bool
	// tab selects the remote route allowed in the invite:
	// "tailscale", "relay" or "lan".
	tab        string
	modeChosen bool

	snap      daemonPairingSnapshot
	deadline  time.Time
	qr        *ui.Bitmap
	qrPayload string
	invite    string
	qrGen     int

	// everEngaged records whether this App resumed or opened phone pairing,
	// so quitting can always issue a final idempotent stop.
	everEngaged bool

	// epoch invalidates in-flight callbacks when the panel closes, reopens,
	// refreshes, or changes port.
	epoch atomic.Uint64

	// pollInterval lets tests shorten the snapshot poll delay.
	pollInterval time.Duration

	// Test hooks. When nil, the real local daemon RPC wrapper is used.
	startFn    func(context.Context, int) (daemonPairingSnapshot, error)
	snapshotFn func(context.Context) (daemonPairingSnapshot, error)
	refreshFn  func(context.Context) (daemonPairingSnapshot, error)
	stopFn     func(context.Context) error

	// qmu serializes start/stop/snapshot RPC calls in FIFO order so a close
	// stop always runs before a reopen start.
	qmu      sync.Mutex
	queue    []func()
	draining bool
}

func (st *pairingUIState) enqueue(fn func()) {
	st.qmu.Lock()
	st.queue = append(st.queue, fn)
	if st.draining {
		st.qmu.Unlock()
		return
	}
	st.draining = true
	st.qmu.Unlock()
	go st.drain()
}

func (st *pairingUIState) drain() {
	for {
		st.qmu.Lock()
		if len(st.queue) == 0 {
			st.draining = false
			st.qmu.Unlock()
			return
		}
		fn := st.queue[0]
		st.queue[0] = nil
		st.queue = st.queue[1:]
		st.qmu.Unlock()
		fn()
	}
}

// Pairing events refresh the owning native settings window as well as the main model.
func (a *App) pairingPost(fn func()) {
	a.post(func() {
		fn()
		if a.settingsWin != nil && a.settingsOpen {
			a.settingsWin.Invalidate()
		}
	})
}

func (a *App) pairingState() *pairingUIState {
	if a.pairingUI == nil {
		a.pairingUI = &pairingUIState{port: defaultPairingPort, portDraft: strconv.Itoa(defaultPairingPort)}
	}
	return a.pairingUI
}

func pairingErrorCode(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

// pairingErrorMessage maps a daemon error to local copy by code only. Raw
// daemon messages may carry paths or payloads and are never displayed.
func pairingErrorMessage(err error) string {
	switch pairingErrorCode(err) {
	case protocol.CodeInvalidParams:
		return t("端口需为 1–65535 之间的整数", "Port must be an integer between 1 and 65535")
	case protocol.CodeInvalidRequest:
		return t("仅本机 App 管理的后台服务支持手机配对", "Phone pairing requires the local daemon managed by this app")
	case protocol.CodeMethodNotFound:
		return t("当前后台服务不支持手机配对，请重启或更新后台服务", "This daemon does not support phone pairing; restart or update it")
	case protocol.CodeInternal, protocol.CodeBusy, protocol.CodeTimeout:
		return t("配对服务暂时不可用，请检查所选线路与端口", "Pairing unavailable. Check the selected route and port.")
	default:
		return t("无法连接本机后台服务，请确认后台服务正在运行", "Cannot reach the local daemon; make sure it is running")
	}
}

// pairingCall runs one chat.pair.* RPC against the local daemon socket.
func (a *App) pairingCall(ctx context.Context, method string, params any, out any) error {
	client, err := dialDaemon(ctx, a.socket())
	if err != nil {
		return err
	}
	defer client.Close()
	return client.rpc(ctx, method, params, out)
}

// A previous window may have stopped the listener without exiting the daemon.
// Serialize resume with panel actions and quit, capturing the socket on the UI thread.
func (a *App) resumePhonePairing(socket string) {
	st := a.pairingState()
	st.everEngaged = true
	st.enqueue(func() {
		ctx, cancel := context.WithTimeout(context.Background(), pairingRPCSnapshotTimeout)
		defer cancel()
		client, err := dialDaemon(ctx, socket)
		if err != nil {
			return
		}
		defer client.Close()
		_ = client.rpc(ctx, protocol.MethodChatPairResume, struct{}{}, nil)
	})
}

func (a *App) pairingStartRPC(ctx context.Context, port int) (daemonPairingSnapshot, error) {
	var snap daemonPairingSnapshot
	err := a.pairingCall(ctx, pairingMethodStart, map[string]any{"port": port, "lan_first": true}, &snap)
	return snap, err
}

func (a *App) pairingSnapshotRPC(ctx context.Context) (daemonPairingSnapshot, error) {
	var snap daemonPairingSnapshot
	err := a.pairingCall(ctx, pairingMethodSnapshot, map[string]any{}, &snap)
	return snap, err
}

func (a *App) pairingRefreshRPC(ctx context.Context) (daemonPairingSnapshot, error) {
	var snap daemonPairingSnapshot
	err := a.pairingCall(ctx, pairingMethodRefresh, map[string]any{}, &snap)
	return snap, err
}

func (a *App) pairingStopRPC(ctx context.Context) error {
	return a.pairingCall(ctx, pairingMethodStop, map[string]any{}, nil)
}

func (a *App) configuredPairingPort() int {
	port := settingsInt(a.settingsValues, defaultPairingPort, "pairing", "port")
	if port < minPairingPort || port > maxPairingPort {
		return defaultPairingPort
	}
	return port
}

func (a *App) savePairingPortSetting(port int) error {
	patch := settingsPatch([]string{"pairing", "port"}, port)
	if !a.daemonAvailable() {
		values := map[string]any{}
		for k, v := range a.settingsValues {
			values[k] = v
		}
		pairing := map[string]any{}
		if existing, ok := a.settingsValues["pairing"].(map[string]any); ok {
			for k, v := range existing {
				pairing[k] = v
			}
		}
		pairing["port"] = port
		values["pairing"] = pairing
		a.setSettingsValues(values)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	values, err := a.patchSettingsValues(ctx, patch)
	cancel()
	if err != nil {
		return err
	}
	a.setSettingsValues(values)
	return nil
}

func (a *App) clearPairingQR(st *pairingUIState) {
	if st.qr != nil || st.qrPayload != "" {
		st.qrGen++
	}
	st.qr = nil
	st.qrPayload = ""
	st.invite = ""
}

func renderPairingQR(payload string) (*ui.Bitmap, error) {
	code, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		return nil, errors.New("render pairing QR")
	}
	return ui.NewBitmap(code.Image(-8)), nil
}

// Keep the selected remote transport plus pinned LAN candidates. The code
// remains unchanged across tabs and is consumed once by the daemon.
func (st *pairingUIState) selectInvite() {
	st.qr = nil
	st.invite = ""
	st.qrGen++
	var payload map[string]json.RawMessage
	if json.Unmarshal([]byte(st.qrPayload), &payload) != nil {
		return
	}
	invite := st.qrPayload
	switch string(payload["v"]) {
	case "1":
		if st.tab != "tailscale" {
			return
		}
	case "2":
		if st.tab != "relay" {
			return
		}
	case "3":
		var routes map[string]json.RawMessage
		if json.Unmarshal(payload["routes"], &routes) != nil {
			return
		}
		key := map[string]string{"tailscale": "t", "relay": "r", "lan": "l"}[st.tab]
		if routes[key] == nil {
			return
		}
		for k := range routes {
			if k != key && k != "l" {
				delete(routes, k)
			}
		}
		payload["routes"], _ = json.Marshal(routes)
		data, _ := json.Marshal(payload)
		invite = string(data)
	default:
		return
	}
	bmp, err := renderPairingQR(invite)
	if err != nil {
		st.errMsg = t("二维码生成失败，请刷新重试", "Could not generate QR code. Refresh and retry.")
		return
	}
	st.qr = bmp
	st.invite = invite
}

// applyPairingSnapshot stores a sanitized snapshot and rebuilds the QR bitmap.
// Only an active snapshot keeps its payload and code, and only in memory.
func (a *App) applyPairingSnapshot(st *pairingUIState, snap daemonPairingSnapshot) {
	// Initialize once outside the render pass. Polls must not overwrite edits,
	// even when the user intentionally empties the input.
	if !st.inviteRequested && st.settingsOwner {
		// A management snapshot must never expose an invitation from another surface.
		snap.Payload, snap.Code, snap.ExpiresAt = "", "", ""
		snap.RemainingMS = 0
		if snap.State == "active" {
			snap.State = "empty"
		}
	}
	if !st.relayURLInitialized {
		st.relayURLDraft = snap.RelayURL
		st.relayURLInitialized = true
	}
	if st.loading && st.tab == "tailscale" && snap.Endpoint == "" && !st.modeChosen {
		if snap.RelayURL != "" {
			st.tab = "relay"
		} else if snap.LanRunning {
			st.tab = "lan"
		}
	}
	st.loading = false
	st.refreshing = false
	st.errMsg = ""
	if !snap.Running {
		snap.State = "empty"
		snap.Endpoint = ""
		snap.PairedDevices = len(snap.Devices)
	}
	if snap.State == "" {
		snap.State = "empty"
	}
	if !snap.Running || snap.State != "active" {
		snap.Payload = ""
		snap.Code = ""
		snap.ExpiresAt = ""
		snap.RemainingMS = 0
	}
	if snap.Running && snap.State == "active" {
		if snap.RemainingMS < 0 {
			snap.RemainingMS = 0
		}
		st.deadline = time.Now().Add(time.Duration(snap.RemainingMS) * time.Millisecond)
		switch {
		case snap.Payload == "":
			a.clearPairingQR(st)
			st.errMsg = t("配对服务未返回二维码，请刷新重试", "Pairing returned no QR code; refresh to retry")
		case snap.Payload != st.qrPayload:
			st.qrPayload = snap.Payload
			st.selectInvite()
		}
	} else {
		st.deadline = time.Time{}
		a.clearPairingQR(st)
	}
	// Keep transient invite data only until expiry or panel dismissal.
	snap.Payload = ""
	st.snap = snap
}

func (a *App) failPairingRequest(st *pairingUIState, err error) {
	st.loading = false
	st.refreshing = false
	st.deadline = time.Time{}
	a.clearPairingQR(st)
	st.snap = daemonPairingSnapshot{}
	st.errMsg = pairingErrorMessage(err)
}

func (a *App) openPairingPopover() {
	a.openPairingController(false, true, "")
}

func (a *App) openSettingsPairingPopover(invite bool, tab string) {
	a.openPairingController(true, invite, tab)
}

func (a *App) openPairingController(settingsOwner, invite bool, tab string) {
	st := a.pairingState()
	if st.open {
		return
	}
	if a.daemonUI != nil {
		a.daemonUI.open = false
		a.daemonUI.confirmRestart = false
	}
	if a.quota != nil {
		a.quota.open = false
		a.quota.editing = false
	}
	port := a.configuredPairingPort()
	st.open = true
	st.settingsOwner = settingsOwner
	st.inviteRequested = invite
	st.scopeID, st.scopeBusy = "", ""
	st.confirmID, st.removingID, st.removeErr = "", "", ""
	st.expandedPeers = nil
	if invite {
		st.everEngaged = true
	}
	st.port = port
	st.portDraft = strconv.Itoa(port)
	st.portErr = ""
	st.errMsg = ""
	st.loading = true
	st.refreshing = false
	st.extBusy = false
	st.deadline = time.Time{}
	st.snap = daemonPairingSnapshot{}
	st.lanErr, st.relayErr = "", ""
	st.lanPasswordDraft, st.relayKeyDraft, st.relayURLDraft = "", "", ""
	st.relayURLInitialized = false
	if tab != "" {
		st.tab = tab
		st.modeChosen = true
	} else if !st.modeChosen {
		st.tab = "tailscale"
	}
	a.clearPairingQR(st)
	epoch := st.epoch.Add(1)
	st.enqueue(func() {
		if invite {
			a.runPairingStart(st, epoch, port)
		} else {
			a.runPairingRead(st, epoch)
		}
	})
}

// Read device and connection state without issuing an invitation.
func (a *App) runPairingRead(st *pairingUIState, epoch uint64) {
	if st.epoch.Load() != epoch {
		return
	}
	fn := st.snapshotFn
	if fn == nil {
		fn = a.pairingSnapshotRPC
	}
	ctx, cancel := context.WithTimeout(context.Background(), pairingRPCSnapshotTimeout)
	snap, err := fn(ctx)
	cancel()
	a.pairingPost(func() {
		if !st.open || st.epoch.Load() != epoch {
			return
		}
		if err != nil {
			a.failPairingRequest(st, err)
			return
		}
		a.applyPairingSnapshot(st, snap)
	})
}

func (a *App) runPairingStart(st *pairingUIState, epoch uint64, port int) {
	if st.epoch.Load() != epoch {
		return
	}
	fn := st.startFn
	if fn == nil {
		fn = a.pairingStartRPC
	}
	ctx, cancel := context.WithTimeout(context.Background(), pairingRPCStartTimeout)
	defer cancel()
	snap, err := fn(ctx, port)
	// A local device can still be revoked when Tailscale cannot bind.
	if err != nil && st.startFn == nil {
		fallback, stop := context.WithTimeout(context.Background(), pairingRPCSnapshotTimeout)
		snap, _ = a.pairingSnapshotRPC(fallback)
		stop()
	}
	a.pairingPost(func() {
		if !st.open || st.epoch.Load() != epoch {
			return
		}
		if err != nil {
			a.failPairingRequest(st, err)
			st.snap.Devices = snap.Devices
			st.snap.PairedDevices = len(snap.Devices)
			return
		}
		a.applyPairingSnapshot(st, snap)
	})
}

func (a *App) refreshPairingCode() {
	st := a.pairingState()
	if !st.open || st.loading || st.refreshing {
		return
	}
	st.scopeBusy = ""
	firstInvite := st.settingsOwner && !st.inviteRequested
	st.inviteRequested = true
	st.everEngaged = true
	epoch := st.epoch.Add(1)
	st.refreshing = true
	st.errMsg = ""
	st.portErr = ""
	st.snap = daemonPairingSnapshot{}
	st.deadline = time.Time{}
	a.clearPairingQR(st)
	port := st.port
	st.enqueue(func() {
		if firstInvite {
			a.runPairingStart(st, epoch, port)
		} else {
			a.runPairingRefresh(st, epoch, port)
		}
	})
}

func (a *App) runPairingRefresh(st *pairingUIState, epoch uint64, port int) {
	if st.epoch.Load() != epoch {
		return
	}
	refreshFn := st.refreshFn
	if refreshFn == nil {
		refreshFn = a.pairingRefreshRPC
	}
	ctx, cancel := context.WithTimeout(context.Background(), pairingRPCRefreshTimeout)
	snap, err := refreshFn(ctx)
	cancel()
	if err != nil && pairingErrorCode(err) == protocol.CodeInvalidRequest && st.epoch.Load() == epoch {
		// The daemon may have restarted or pairing may have stopped while the
		// panel stayed open; refresh falls back to a fresh start.
		startFn := st.startFn
		if startFn == nil {
			startFn = a.pairingStartRPC
		}
		startCtx, startCancel := context.WithTimeout(context.Background(), pairingRPCStartTimeout)
		snap, err = startFn(startCtx, port)
		startCancel()
	}
	a.pairingPost(func() {
		if !st.open || st.epoch.Load() != epoch {
			return
		}
		if err != nil {
			a.failPairingRequest(st, err)
			return
		}
		a.applyPairingSnapshot(st, snap)
	})
}

func (a *App) pollPairingSnapshot() {
	st := a.pairingState()
	if !st.open || st.loading || st.refreshing {
		return
	}
	epoch := st.epoch.Load()
	st.enqueue(func() {
		if st.epoch.Load() != epoch {
			return
		}
		fn := st.snapshotFn
		if fn == nil {
			fn = a.pairingSnapshotRPC
		}
		ctx, cancel := context.WithTimeout(context.Background(), pairingRPCSnapshotTimeout)
		snap, err := fn(ctx)
		cancel()
		a.pairingPost(func() {
			if !st.open || st.epoch.Load() != epoch || st.loading || st.refreshing {
				return
			}
			if err != nil {
				a.failPairingRequest(st, err)
				return
			}
			a.applyPairingSnapshot(st, snap)
		})
	})
}

// closePairingPopover hides the panel immediately, clears any QR payload from
// UI memory, and revokes unused codes without disconnecting paired phones.
func (a *App) closePairingPopover() {
	st := a.pairingUI
	if st == nil || !st.open {
		return
	}
	st.epoch.Add(1)
	shouldRevoke := !st.settingsOwner || st.inviteRequested
	st.open = false
	st.settingsOwner = false
	st.inviteRequested = false
	st.scopeID, st.scopeBusy = "", ""
	st.loading = false
	st.refreshing = false
	st.extBusy = false
	st.errMsg = ""
	st.portErr = ""
	st.lanErr, st.relayErr = "", ""
	st.lanPasswordDraft, st.relayKeyDraft, st.relayURLDraft = "", "", ""
	st.relayURLInitialized = false
	st.deadline = time.Time{}
	st.snap = daemonPairingSnapshot{}
	a.clearPairingQR(st)
	if shouldRevoke {
		a.enqueuePairingStop(st)
	}
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
}

func (a *App) closeSettingsPairingPopover() {
	if a.pairingUI != nil && a.pairingUI.settingsOwner {
		a.closePairingPopover()
	}
}

func (a *App) enqueuePairingStop(st *pairingUIState) {
	st.enqueue(func() {
		fn := st.stopFn
		if fn == nil {
			fn = func(ctx context.Context) error {
				return a.pairingCall(ctx, pairingMethodStop, map[string]any{"keep_paired": true}, nil)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), pairingRPCStopTimeout)
		defer cancel()
		_ = fn(ctx)
	})
}

// stopPairingForQuit queues a final idempotent stop and waits briefly for the
// local daemon to revoke the code and close the listener before the app exits.
func (a *App) stopPairingForQuit() {
	st := a.pairingUI
	if st == nil || !st.everEngaged {
		return
	}
	st.epoch.Add(1)
	st.open = false
	st.scopeID, st.scopeBusy = "", ""
	st.loading = false
	st.refreshing = false
	st.deadline = time.Time{}
	st.snap = daemonPairingSnapshot{}
	a.clearPairingQR(st)

	done := make(chan struct{})
	st.enqueue(func() {
		defer close(done)
		fn := st.stopFn
		if fn == nil {
			fn = a.pairingStopRPC
		}
		ctx, cancel := context.WithTimeout(context.Background(), pairingRPCStopTimeout)
		defer cancel()
		_ = fn(ctx)
	})
	timer := time.NewTimer(pairingQuitWaitTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func (a *App) applyPairingPort() {
	st := a.pairingState()
	if !st.open || st.loading || st.refreshing {
		return
	}
	raw := strings.TrimSpace(st.portDraft)
	port, err := strconv.Atoi(raw)
	if err != nil || port < minPairingPort || port > maxPairingPort {
		st.portErr = t("端口需为 1–65535 之间的整数", "Port must be an integer between 1 and 65535")
		return
	}
	if err := a.savePairingPortSetting(port); err != nil {
		st.portErr = t("保存端口设置失败", "Could not save the port")
		return
	}
	st.portErr = ""
	st.port = port
	st.portDraft = strconv.Itoa(port)
	if st.settingsOwner && !st.inviteRequested {
		return
	}
	st.errMsg = ""
	st.loading = true
	st.refreshing = false
	st.deadline = time.Time{}
	st.snap = daemonPairingSnapshot{}
	a.clearPairingQR(st)
	st.scopeBusy = ""
	epoch := st.epoch.Add(1)
	st.enqueue(func() {
		a.runPairingStart(st, epoch, port)
	})
}

func (a *App) togglePairingPopover() {
	st := a.pairingState()
	if st.open {
		a.closePairingPopover()
		return
	}
	a.openPairingPopover()
}

func (a *App) pairingRailButton() {
	type railState struct {
		open, dark bool
	}
	watchUI(func() railState {
		return railState{a.settingsOpen && a.settingsPage == settingsPageIndex("pairing"), a.palette.Dark}
	}, func(railState) { a.pairingRailButtonView() })
}

func (a *App) pairingRailButtonView() {
	p := a.palette
	btn := ui.ButtonBase().Style(
		style.Width(36), style.Height(32), style.Radius(8), style.NoShrink(true),
		style.Justify(style.Center), style.Align(style.Center),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Shadow: true}),
	).Label(t("手机配对", "Phone pairing"))
	a.railTooltip(btn, t("手机配对", "Phone pairing"))
	if a.settingsOpen && a.settingsPage == settingsPageIndex("pairing") {
		btn.Style(style.Background(p.RailToolHover))
	}
	btn.Style(style.Hover(style.Background(p.RailToolHover)))
	btn.Children(func() {
		if svg := Chrome("smartphone"); svg != nil {
			ui.Icon(svg).Style(style.Width(20), style.Height(20), style.TextColor(p.RailToolGlyph))
		}
	})
	btn.OnClick(func() {
		a.openSettingsPage("pairing")
	})
}

func (a *App) pairingPopover() {
	a.bindUIContext()
	a.pairingPopoverSurface(false)
}

func (a *App) settingsPairingPopover() { a.pairingPopoverSurface(true) }

func (a *App) pairingPopoverSurface(settingsOwner bool) {
	watchUI(func() time.Duration {
		st := a.pairingState()
		if !st.open || st.settingsOwner != settingsOwner || st.loading || st.refreshing {
			return 0
		}
		if st.pollInterval > 0 {
			return st.pollInterval
		}
		if st.snap.Running && st.snap.State == "active" {
			return time.Second
		}
		return 2 * time.Second
	}, func(delay time.Duration) {
		if delay == 0 {
			return
		}
		ctx := ui.Current()
		var cancel func()
		var poll func()
		poll = func() {
			a.pollPairingSnapshot()
			cancel = ctx.After(delay, poll)
		}
		cancel = ctx.After(delay, poll)
		ui.OnCleanup(func() { cancel() })
	})
	watchUI(func() bool { st := a.pairingState(); return st.open && st.settingsOwner == settingsOwner }, func(show bool) {
		if show {
			a.pairingPopoverView(a.pairingState())
		}
	})
}

func (a *App) pairingPopoverKey() string {
	st := a.pairingState()
	if !st.open {
		return "closed"
	}
	var devices strings.Builder
	fmt.Fprintf(&devices, "%s|%s|", st.scopeID, st.scopeBusy)
	seenPeers := map[string]bool{}
	for _, d := range st.snap.Devices {
		fmt.Fprintf(&devices, "%d|%q|", d.ScopeRev, d.Scopes)
		devices.WriteString(d.ID + "|" + d.Peer + "|" + d.PairedAt.Local().Format("01-02 15:04:05") + "|" + d.LastSeen.Local().Format("01-02 15:04:05") + "|")
		if !seenPeers[d.Peer] {
			seenPeers[d.Peer] = true
			fmt.Fprintf(&devices, "expanded=%t;", st.expandedPeers[d.Peer])
		}
	}
	return fmt.Sprintf("%t|%t|", st.settingsOwner, st.inviteRequested) + devices.String() + "|" + st.tab + "|" + st.confirmID + "|" + st.removingID + "|" + st.removeErr + "|" + fmt.Sprintf("%t|%t|%t|%d|%t|%s|%s|%d|%s|%s|%t|%t|%t|%d|%t|%s|%s|%s|%t|%s|%s|%s|%t|%s",
		st.open, st.loading, st.refreshing, st.qrGen,
		st.snap.Running, st.snap.State, st.snap.Endpoint, st.snap.PairedDevices,
		st.errMsg, st.portErr, a.palette.Dark,
		st.snap.LanEnabled, st.snap.LanRunning, st.snap.LanPort, st.snap.LanPasswordSet, st.snap.LanError,
		st.snap.RelayURL, st.snap.RelayID, st.snap.RelayConnected, st.snap.RelayError,
		st.lanErr, st.relayErr, st.extBusy, st.snap.RelayFingerprint)
}

func (a *App) pairingPopoverView(st *pairingUIState) {
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, _ bool) {
		if !v && st.open {
			a.closePairingPopover()
		}
	})
	panelDialog(open, func(panel ui.Element) {
		// The wide form reuses the group dialog's exact surface and heading.
		panel.Key("pairing-popover").Style(style.MaxWidth(pairingPopoverWidth), style.Width(dialogWidth(pairingPopoverWidth, 48)), style.Overflow(style.Clip))
		panelForm(pairingPopoverWidth-40).Style(style.Width(style.Fill), style.Height(dialogHeight(pairingPopoverMaxH-40, dialogInsets))).Children(func() {
			a.desktopDialogHeader(t("手机配对", "Phone pairing"), t("关闭配对", "Close pairing"), func() { open.Set(false) })
			watchUI(a.pairingPopoverKey, func(string) { a.pairingPopoverBody(st); a.pairingPopoverFooter(st) })
		})
	})
}

func (a *App) pairingStatusPill(st *pairingUIState) (string, style.Color) {
	p := a.palette
	switch {
	case st.loading || st.refreshing:
		return t("处理中…", "Working…"), p.Amber
	case st.errMsg != "":
		return t("不可用", "Unavailable"), p.Red
	case !st.snap.Running:
		return t("未启动", "Stopped"), p.Muted
	case st.settingsOwner && !st.inviteRequested:
		return t("服务运行中", "Service running"), p.Green
	case st.tab == "lan" && st.snap.LanError != "":
		return t("局域网不可用", "LAN unavailable"), p.Red
	case st.snap.PairedDevices > 0:
		return fmt.Sprintf(t("已配对 %d 台", "%d paired"), st.snap.PairedDevices), p.Green
	case st.snap.State == "revoked":
		return t("未配对", "Not paired"), p.Muted
	case st.snap.State == "active" && st.qr == nil:
		return t("当前线路未就绪", "Route not ready"), p.Amber
	case st.snap.State == "active":
		return t("等待扫码", "Waiting for scan"), p.Green
	case st.snap.State == "expired":
		return t("已过期", "Expired"), p.Amber
	case st.snap.State == "paired":
		return t("已配对", "Paired"), p.Green
	default:
		return t("未启动", "Stopped"), p.Muted
	}
}

func (a *App) pairingPopoverHeader(st *pairingUIState) {
	p := a.palette
	label, color := a.pairingStatusPill(st)
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true), style.NoShrink(true)).Children(func() {
		ui.Text(t("选择连接模式，同网时优先局域网", "Choose a mode. LAN takes priority when available.")).Style(style.FontSize(12), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.Wrap(true))
		panelPill(p, label, color)
	})
}

func (a *App) pairingStateCopy(st *pairingUIState) (string, string) {
	if st.settingsOwner && !st.inviteRequested && !st.loading && st.errMsg == "" {
		return t("尚未生成邀请", "No invitation generated"), t("可管理设备及连接设置；需要新设备时点击生成二维码。", "Manage devices and connections; generate a QR when adding a new device.")
	}
	switch {
	case st.loading:
		return t("正在启动配对服务…", "Starting pairing…"),
			t("正在检查可用线路。", "Checking available routes.")
	case st.refreshing:
		return t("正在刷新二维码…", "Refreshing QR code…"),
			t("旧二维码已废止，正在生成新的一次性码。", "The old code is revoked; creating a new one.")
	case st.snap.Running && st.snap.State == "revoked":
		return t("已取消配对", "Unpaired"), t("刷新二维码即可重新配对。", "Refresh the code to pair again.")
	case st.snap.Running && st.snap.State == "active" && len(st.snap.Devices) > 0:
		return t("添加新设备", "Add a device"), t("已连接的手机无需重扫。手机提示配对失效时，请重新扫码。", "Connected phones need no scan. Scan again if your phone reports an expired pairing.")
	case st.snap.Running && st.snap.State == "active":
		return t("请用手机扫码配对", "Scan with your phone to pair"),
			t("在手机上扫码，或复制链接后在手机上粘贴。", "Scan with your phone or copy the link and paste it on your phone.")
	case st.snap.Running && st.snap.State == "expired":
		return t("二维码已过期", "QR code expired"),
			t("已配对的手机不受影响。添加设备时请刷新二维码。", "Paired phones are unaffected. Refresh the code to add a device.")
	case st.snap.Running && st.snap.State == "paired":
		return t("已配对", "Paired"),
			t("可以关闭面板继续聊天。添加设备时请刷新二维码。", "Close this panel to keep chatting. Refresh to add a device.")
	case st.errMsg != "":
		return t("配对服务不可用", "Pairing unavailable"),
			t("请检查本机后台服务和所选连接模式。", "Check the local daemon and selected connection mode.")
	default:
		return t("配对服务未启动", "Pairing stopped"),
			t("点击刷新二维码重新启动配对服务。", "Refresh the QR code to start pairing again.")
	}
}

func pairingRemainingSeconds(st *pairingUIState) int {
	if st.snap.State != "active" || st.deadline.IsZero() {
		return 0
	}
	remaining := time.Until(st.deadline)
	if remaining <= 0 {
		return 0
	}
	return int((remaining + time.Second - 1) / time.Second)
}

func (a *App) pairingQRCard(st *pairingUIState, compact bool) {
	p := a.palette
	title, detail := a.pairingStateCopy(st)
	active := st.snap.Running && st.snap.State == "active" && st.qr != nil
	missing := !st.loading && !st.refreshing && st.snap.Running && st.snap.State == "active" && st.qr == nil
	if missing {
		title = t("当前线路暂无二维码", "No QR for this route")
		detail = t("请检查右侧线路配置，连接就绪后刷新二维码。", "Check the route settings and refresh when connected.")
		if compact {
			detail = t("请检查下方线路配置，连接就绪后刷新二维码。", "Check the settings below and refresh when connected.")
		}
		if st.tab == "lan" {
			detail = t("请连接同一网络并开启局域网服务。", "Join the same network and enable LAN service.")
		}
	}
	qrSize := pairingQRSize
	if compact {
		qrSize = 144
	}
	size := ui.Current().Size()
	qrDimension := func() float32 {
		available := size.Get()
		if compact {
			return min(qrSize, max(100, min((available.Width-100)*.40, available.Height-320)))
		}
		return min(qrSize, max(120, available.Height-290))
	}
	qrVisual := func() {
		if active {
			bmp := st.qr
			ui.Image(func() ui.ImageSource { return bmp }).Fit(ui.Contain).Role(ui.RoleImage).Label(t("配对二维码", "Pairing QR code")).Style(
				style.Width(qrDimension), style.Height(qrDimension), style.NoShrink(true),
				style.Background(hex(0xFFFFFF)), style.Radius(8),
			)
			return
		}
		placeholder, color := "smartphone", p.Muted
		switch {
		case st.loading || st.refreshing:
		case st.errMsg != "" || missing:
			placeholder, color = "alert", p.Amber
		case st.snap.State == "expired":
			placeholder, color = "clock", p.Amber
		case st.snap.State == "paired":
			placeholder, color = "check", p.Green
		}
		ui.Column().Style(style.Width(48), style.Height(48), style.Radius(12), style.Background(p.DrawerWell), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			if st.loading || st.refreshing {
				ui.Spinner().Style(style.FontSize(20), style.TextColor(p.Muted))
			} else if svg := Chrome(placeholder); svg != nil {
				ui.Icon(svg).Style(style.Width(25), style.Height(25), style.TextColor(color))
			}
		})
	}
	copyDetails := func() {
		alignment := style.Center
		if compact {
			alignment = style.Start
		}
		column := ui.Column().Style(style.MinWidth(0), style.Gap(6), style.Align(alignment))
		if compact {
			column.Style(style.Grow(1))
		} else {
			column.Style(style.Width(style.Fill))
		}
		column.Children(func() {
			ui.Text(title).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Ink), style.TextAlign(alignment), style.Wrap(true))
			ui.Text(detail).Style(style.FontSize(11), style.TextColor(p.Muted), style.TextAlign(alignment), style.Wrap(true))
			if active {
				watchUI(func() int { return pairingRemainingSeconds(st) }, func(seconds int) {
					ui.Text(fmt.Sprintf(t("有效期剩余 %d 秒", "Expires in %ds"), seconds)).Style(style.FontSize(11), style.TextColor(p.Muted))
				})
				dialogSecondaryButton(p, t("复制配对链接", "Copy pairing link")).OnClick(func() {
					if st.invite != "" && pairingRemainingSeconds(st) > 0 {
						ui.Current().WriteClipboard("codebay://pair#" + base64.RawURLEncoding.EncodeToString([]byte(st.invite)))
					}
				})
			}
			ui.Text(fmt.Sprintf(t("已配对设备 %d", "Paired devices %d"), st.snap.PairedDevices)).Style(style.FontSize(10.5), style.TextColor(p.Muted))
		})
	}
	if compact {
		ui.Row().Style(style.Width(style.Fill), style.Padding(4, 0), style.Gap(12), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			qrVisual()
			copyDetails()
		})
	} else {
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 4), style.Gap(12), style.Align(style.Center)).Children(func() {
			qrVisual()
			copyDetails()
		})
	}
}

func wrapPairingDisplay(value string, width int) string {
	// Insert hard breaks for long unbroken values (addresses, fingerprints and
	// codes) so they never overflow the card; copy actions keep the raw value.
	if width <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= width {
		return value
	}
	var b strings.Builder
	b.Grow(len(value) + len(runes)/width)
	for i, r := range runes {
		if i > 0 && i%width == 0 {
			b.WriteByte('\n')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (a *App) pairingCopyValueRow(label, value, display string, width int) {
	p := a.palette
	if display == "" {
		display = value
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(label).Style(style.FontSize(10.5), style.TextColor(p.Muted))
			ui.Text(wrapPairingDisplay(display, width)).Style(
				style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Ink),
				style.Width(style.Fill), style.MinWidth(0), style.Wrap(true),
			)
		})
		wrapped := value
		a.settingsSmallButton(t("复制", "Copy"), "ghost").Style(style.NoShrink(true)).Tooltip(t("复制原值", "Copy raw value")).OnClick(func() {
			ui.Current().WriteClipboard(wrapped)
		})
	})
}

func (a *App) pairingTabBar(st *pairingUIState) {
	p := a.palette
	tabs := [][2]string{
		{"tailscale", t("Tailscale", "Tailscale")},
		{"relay", t("中继", "Relay")},
		{"lan", t("局域网", "LAN")},
	}
	panelSegmentGroup(p).Style(style.Width(style.Fill)).Children(func() {
		for _, item := range tabs {
			id, label := item[0], item[1]
			on := st.tab == id
			seg := panelChoice(p, label, on, compactChoice).Style(style.Width(0), style.MinWidth(0), style.Grow(1))
			seg.OnClick(func() {
				st.modeChosen = true
				if st.tab != id {
					st.tab = id
					if st.qrPayload != "" {
						st.selectInvite()
					}
				}
			})
		}
	})
}

type pairingPeerGroup struct {
	peer    string
	devices []chatbridge.PairedDevice
}

func groupPairingDevices(devices []chatbridge.PairedDevice) []pairingPeerGroup {
	index := map[string]int{}
	groups := make([]pairingPeerGroup, 0)
	for _, device := range devices {
		i, ok := index[device.Peer]
		if !ok {
			i = len(groups)
			index[device.Peer] = i
			groups = append(groups, pairingPeerGroup{peer: device.Peer})
		}
		groups[i].devices = append(groups[i].devices, device)
	}
	return groups
}

func shortPairingDeviceID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func (a *App) pairingDeviceRow(st *pairingUIState, device chatbridge.PairedDevice) {
	p := a.palette
	ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(device.Peer).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink))
			ui.Text(t("设备 ", "Device ")+shortPairingDeviceID(device.ID)).Style(style.FontSize(11), style.TextColor(p.Muted), style.Font(homeMonoFont)).Tooltip(device.ID)
			paired := t("配对 ", "Paired ") + device.PairedAt.Local().Format("01-02 15:04:05")
			last := t("最近访问 ", "Last seen ") + device.LastSeen.Local().Format("01-02 15:04:05")
			ui.Text(paired+" · "+last).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
		})
		id := device.ID
		switch {
		case st.removingID == id:
			ui.Spinner().Style(style.FontSize(14))
		case st.confirmID == id:
			a.settingsSmallButton(t("取消", "Cancel"), "ghost").OnClick(func() { st.confirmID = "" })
			a.settingsSmallButton(t("确认解除", "Confirm"), "danger").OnClick(func() { a.unpairDevice(st, id) })
		default:
			a.settingsSmallButton(t("权限", "Permissions"), "ghost").OnClick(func() {
				if st.scopeID == id {
					st.scopeID = ""
					return
				}
				if st.scopeBusy == "" {
					st.scopeID = id
					a.pairingScopes(st, id, nil, 0)
				}
			})
			a.settingsSmallButton(t("取消配对", "Unpair"), "plain").OnClick(func() { st.confirmID = id; st.removeErr = "" })
		}
	})

	if st.scopeID != device.ID {
		return
	}
	if st.scopeBusy != "" {
		ui.Spinner().Style(style.FontSize(14))
		return
	}
	a.pairingDivider()
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		ui.Text(t("设备权限", "Device permissions")).Style(style.FontSize(12), style.FontWeight(500), style.TextColor(p.Ink), style.Grow(1))
		a.settingsSmallButton(t("撤销全部权限", "Revoke all permissions"), "danger").OnClick(func() { a.pairingScopes(st, device.ID, []string{}, device.ScopeRev) })
	})
	labels := map[string]string{
		protocol.ScopeChatRead: t("查看聊天", "Read chats"), protocol.ScopeChatSend: t("发送消息", "Send messages"),
		protocol.ScopeMembersRead: t("查看成员", "View members"), protocol.ScopeMembersWrite: t("管理成员", "Manage members"),
		protocol.ScopeProfilesRead: t("查看档案", "View profiles"), protocol.ScopeProfilesWrite: t("管理档案", "Manage profiles"),
		protocol.ScopeFilesRead: t("读取文件", "Read files"), protocol.ScopeFilesWrite: t("写入文件", "Write files"),
		protocol.ScopeRuntimeControl: t("控制任务与审批", "Control and approve tasks"), protocol.ScopeRuntimeRead: t("查看运行状态", "View runtime"),
		protocol.ScopeWorkspaceRead: t("查看工作区", "View workspace"), protocol.ScopeQuotaRead: t("查看额度", "View quota"),
		protocol.ScopeTerminalUse: t("使用终端", "Use terminal"), protocol.ScopeGitRead: t("查看 Git", "Read Git"), protocol.ScopeGitWrite: t("修改 Git", "Write Git"),
	}
	for _, scope := range protocol.AllMobileScopes() {
		label := t("关闭", "Off")
		if device.HasScope(scope) {
			label = t("开启", "On")
		}
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
			ui.Text(labels[scope]).Tooltip(scope).Style(style.Grow(1), style.FontSize(12), style.TextColor(p.Ink))
			panelChoice(p, label, device.HasScope(scope), compactChoice).OnClick(func() {
				next := make([]string, 0, len(device.Scopes)+1)
				for _, v := range device.Scopes {
					if v != scope {
						next = append(next, v)
					}
				}
				if !device.HasScope(scope) {
					next = append(next, scope)
				}
				a.pairingScopes(st, device.ID, next, device.ScopeRev)
			})
		})
	}
}

// A nil slice loads the current grants. An empty slice revokes all grants.
func (a *App) pairingScopes(st *pairingUIState, id string, scopes []string, rev uint64) {
	if !st.open || st.scopeBusy != "" {
		return
	}
	st.scopeBusy = id
	st.removeErr = ""
	epoch := st.epoch.Load()
	st.enqueue(func() {
		ctx, cancel := context.WithTimeout(context.Background(), pairingRPCSnapshotTimeout)
		defer cancel()
		var result chatbridge.PairedDevice
		args := map[string]any{"device_id": id}
		var err error
		conflict := false
		if scopes != nil {
			err = a.pairingCall(ctx, protocol.MethodChatPairScopesSet, map[string]any{"device_id": id, "scopes": scopes, "expected_rev": rev}, &result)
			var coded *protocol.Error
			conflict = errors.As(err, &coded) && coded.Code == protocol.CodeConflict
		}
		if scopes == nil || conflict {
			err = a.pairingCall(ctx, protocol.MethodChatPairScopesGet, args, &result)
		}
		a.pairingPost(func() {
			if !st.open || st.epoch.Load() != epoch || st.scopeBusy != id {
				return
			}
			st.scopeBusy = ""
			if conflict {
				st.removeErr = t("权限已在其他窗口变更，已重新加载，请确认后再操作。", "Permissions changed in another window. Review the refreshed permissions.")
			}
			if err != nil {
				st.removeErr = t("权限同步失败，请重试。", "Permission sync failed. Try again.")
				st.scopeID = ""
				return
			}
			for i, d := range st.snap.Devices {
				if d.ID == id && result.ScopeRev >= d.ScopeRev {
					st.snap.Devices[i].Scopes = result.Scopes
					st.snap.Devices[i].ScopeRev = result.ScopeRev
				}
			}
		})
	})
}

func (a *App) pairingDevicesCard(st *pairingUIState) {
	if len(st.snap.Devices) == 0 {
		return
	}
	p := a.palette
	a.pairingDivider()
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Text(t("已配对设备", "Paired devices")).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Ink))
		for _, group := range groupPairingDevices(st.snap.Devices) {
			if len(group.devices) == 1 {
				a.pairingDeviceRow(st, group.devices[0])
				continue
			}
			peer := group.peer
			expanded := st.expandedPeers[peer]
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(fmt.Sprintf(t("%s · %d 台设备", "%s · %d devices"), peer, len(group.devices))).Style(
					style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1),
				)
				label := t("展开", "Show")
				if expanded {
					label = t("收起", "Hide")
				}
				a.settingsSmallButton(label, "ghost").OnClick(func() {
					if st.expandedPeers == nil {
						st.expandedPeers = map[string]bool{}
					}
					st.expandedPeers[peer] = !st.expandedPeers[peer]
				})
			})
			if expanded {
				for _, device := range group.devices {
					a.pairingDeviceRow(st, device)
				}
			}
		}
		if st.removeErr != "" {
			ui.Text(st.removeErr).Style(style.TextColor(p.Red), style.FontSize(11))
		}
	})
}

func (a *App) unpairDevice(st *pairingUIState, id string) {
	if !st.open || id == "" || st.removingID != "" {
		return
	}
	st.confirmID = ""
	st.removingID = id
	epoch := st.epoch.Load()
	fn := st.unpairFn
	st.enqueue(func() {
		ctx, cancel := context.WithTimeout(context.Background(), pairingRPCSnapshotTimeout)
		defer cancel()
		var snap daemonPairingSnapshot
		var err error
		if fn != nil {
			snap, err = fn(ctx, id)
		} else {
			err = a.pairingCall(ctx, protocol.MethodChatPairUnpair, map[string]string{"id": id}, &snap)
		}
		a.pairingPost(func() {
			if !st.open || st.removingID != id {
				return
			}
			st.removingID = ""
			if st.epoch.Load() != epoch {
				return
			}
			if err != nil {
				st.removeErr = t("取消配对失败，请重试。", "Could not unpair. Try again.")
				return
			}
			a.applyPairingSnapshot(st, snap)
		})
	})
}

func (a *App) pairingPortCard(st *pairingUIState) {
	p := a.palette
	busy := st.loading || st.refreshing
	ui.Column().Style(
		style.Width(style.Fill), style.Gap(7),
	).Children(func() {
		ui.Text(t("监听端口", "Listen port")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink))
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			v := bindUI(&st.portDraft)
			input := panelTextInput(p, v).OnChange(func() { st.portDraft = v.Peek() })
			input.Placeholder("8787").Style(style.Grow(1), style.MinWidth(0))
			input.OnSubmit(func() {
				a.applyPairingPort()
			})
			label := t("应用", "Apply")
			btn := dialogSecondaryButton(p, label).Style(panelPlainStyle(p)).Disabled(busy)
			btn.OnClick(func() {
				if !busy {
					a.applyPairingPort()
				}
			})
		})
		if st.portErr != "" {
			ui.Text(st.portErr).Style(style.FontSize(11), style.TextColor(p.Red))
		} else {
			note := t("默认 8787，范围 1–65535；修改后点击应用会重新启动配对服务。", "Default 8787, range 1–65535; applying restarts pairing.")
			if st.settingsOwner && !st.inviteRequested {
				note = t("默认 8787，范围 1–65535；保存后在下次生成邀请时生效。", "Default 8787, range 1–65535; applies when generating the next invitation.")
			}
			ui.Text(note).Style(
				style.FontSize(10.5), style.TextColor(p.Muted),
			)
		}
	})
}

func (a *App) runPairingExtension(st *pairingUIState, call func(context.Context) (daemonPairingSnapshot, error)) {
	if st.extBusy {
		return
	}
	st.extBusy = true
	port := st.port
	restartInvite := !st.settingsOwner || st.inviteRequested
	st.lanErr = ""
	st.relayErr = ""
	st.enqueue(func() {
		ctx, cancel := context.WithTimeout(context.Background(), pairingRPCStartTimeout)
		defer cancel()
		snap, err := call(ctx)
		if err == nil && restartInvite && !snap.Running && (snap.LanEnabled || snap.RelayURL != "") {
			snap, err = a.pairingStartRPC(ctx, port)
		}
		a.pairingPost(func() {
			st.extBusy = false
			if !st.open {
				return
			}
			if err != nil {
				msg := t("设置失败，请检查网络配置后重试。", "Could not apply network settings. Check them and retry.")
				st.lanErr = msg
				st.relayErr = msg
				return
			}
			a.applyPairingSnapshot(st, snap)
		})
	})
}

func (a *App) savePairingLAN(st *pairingUIState, enabled bool) {
	password := st.lanPasswordDraft
	if !enabled {
		password = ""
	}
	if enabled && st.snap.LanRunning && password == "" {
		st.lanErr = t("请先输入免扫码配对密码。", "Enter a password for pairing without a QR code.")
		return
	}
	if password != "" && (len(password) < 8 || len(password) > 128) {
		st.lanErr = t("密码长度需为 8–128 位。", "Password must be 8–128 characters.")
		return
	}
	params := map[string]any{"enabled": enabled}
	if password != "" {
		params["password"] = password
	}
	a.runPairingExtension(st, func(ctx context.Context) (daemonPairingSnapshot, error) {
		var snap daemonPairingSnapshot
		err := a.pairingCall(ctx, pairingMethodLAN, params, &snap)
		if err == nil {
			a.pairingPost(func() { st.lanPasswordDraft = "" })
		}
		return snap, err
	})
}

func (a *App) savePairingRelay(st *pairingUIState) {
	urlValue := strings.TrimSpace(st.relayURLDraft)
	keyValue := strings.TrimSpace(st.relayKeyDraft)
	if !strings.HasPrefix(urlValue, "https://") {
		st.relayErr = t("请填写 https:// 中继地址。", "Enter an https:// relay URL.")
		return
	}
	if keyValue == "" {
		st.relayErr = t("保存中继配置需重新输入服务器共享密钥，现有配置不会改变。", "Re-enter the server shared key to save. The existing configuration is unchanged.")
		return
	}
	a.runPairingExtension(st, func(ctx context.Context) (daemonPairingSnapshot, error) {
		var snap daemonPairingSnapshot
		err := a.pairingCall(ctx, pairingMethodRelay, map[string]string{"url": urlValue, "key": keyValue}, &snap)
		if err == nil {
			a.pairingPost(func() { st.relayKeyDraft = "" })
		}
		return snap, err
	})
}

func (a *App) pairingTailscaleCard(st *pairingUIState) {
	p := a.palette
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Text(t("Tailscale 使用说明", "Tailscale guide")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink))
		ui.Text(t("在电脑和手机上安装 Tailscale，登录同一网络并在两端开启连接。确认设备列表中能看到对方，再刷新二维码。", "Install Tailscale on both devices, join the same tailnet and connect. Check that each device sees the other, then refresh the QR code.")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
		if st.tab == "tailscale" && st.snap.Running && st.snap.Endpoint != "" {
			a.pairingCopyValueRow(t("监听地址", "Listen address"), st.snap.Endpoint, st.snap.Endpoint, 30)
		} else {
			ui.Text(t("本机未检测到可用的 Tailscale 监听地址；只要已连接中继或开启局域网，仍可扫码配对。", "No Tailscale listen address is available; scanning still works over a connected relay or LAN.")).Style(style.FontSize(10.5), style.TextColor(p.Muted))
		}
	})
}

func (a *App) pairingRelayCard(st *pairingUIState) {
	p := a.palette
	busy := st.loading || st.refreshing || st.extBusy
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Text(t("中继服务器", "Relay server")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink))
		relayStatus := t("未配置", "Not configured")
		if st.snap.RelayURL != "" {
			if st.snap.RelayConnected {
				relayStatus = t("已连接 · 端到端加密 · 二维码将包含中继线路", "Connected · End-to-end encrypted · QR includes the relay route")
			} else if st.snap.RelayError == "unauthorized" {
				relayStatus = t("注册失败，请核对服务器共享密钥后重新保存。", "Registration failed. Check the shared key and save again.")
			} else if st.snap.RelayError == "upgrade_required" {
				relayStatus = t("协议不兼容，请更新中继服务器。", "Protocol mismatch. Update the relay server.")
			} else if st.snap.RelayError != "" {
				relayStatus = t("重连中，请检查地址、证书和 WebSocket 转发。", "Reconnecting. Check the URL, certificate and WebSocket forwarding.")
			} else if st.snap.Running {
				relayStatus = t("正在连接中继…", "Connecting to relay…")
			} else {
				relayStatus = t("等待配对服务启动", "Waiting for pairing service")
			}
		}
		relayColor := p.Muted
		if st.snap.RelayConnected {
			relayColor = p.Green
		} else if st.snap.RelayError != "" {
			relayColor = p.Red
		}
		ui.Text(relayStatus).Style(style.FontSize(11), style.TextColor(relayColor), style.Wrap(true))
		urlLabel := t("公网 HTTPS 地址", "Public HTTPS URL")
		ui.Text(urlLabel).Style(style.FontSize(11.5), style.TextColor(p.Muted))
		urlV := bindUI(&st.relayURLDraft)
		panelTextInput(p, urlV).OnChange(func() { st.relayURLDraft = urlV.Peek() }).Label(urlLabel).Placeholder("https://relay.example.com").Style(style.Width(style.Fill))
		keyLabel := t("中继共享密钥", "Relay shared key")
		ui.Text(keyLabel).Style(style.FontSize(11.5), style.TextColor(p.Muted))
		keyV := bindUI(&st.relayKeyDraft)
		panelTextInput(p, keyV).OnChange(func() { st.relayKeyDraft = keyV.Peek() }).Password(true).Label(keyLabel).Placeholder(t("输入服务器共享密钥以保存", "Enter server shared key to save")).Style(style.Width(style.Fill))
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
			saveLabel := t("保存中继", "Save relay")
			saveBtn := dialogSecondaryButton(p, saveLabel).Style(panelPlainStyle(p)).Disabled(busy)
			saveBtn.OnClick(func() {
				if !busy {
					a.savePairingRelay(st)
				}
			})
			if st.snap.RelayURL != "" {
				clearLabel := t("清除中继", "Clear relay")
				clearBtn := dialogSecondaryButton(p, clearLabel).Disabled(busy)
				clearBtn.OnClick(func() {
					if busy {
						return
					}
					st.relayURLDraft = ""
					st.relayKeyDraft = ""
					a.runPairingExtension(st, func(ctx context.Context) (daemonPairingSnapshot, error) {
						var snap daemonPairingSnapshot
						err := a.pairingCall(ctx, pairingMethodRelay, map[string]string{"url": "", "key": ""}, &snap)
						if err == nil {
							a.pairingPost(func() { st.relayURLDraft = "" })
						}
						return snap, err
					})
				})
			}
		})
		if st.relayErr != "" {
			ui.Text(st.relayErr).Style(style.FontSize(11), style.TextColor(p.Red))
		}
		ui.Text(t("在服务器设置 CODEBAY_RELAY_KEY，启动 codebay relay（默认端口 8787）。用有效证书配置 HTTPS，反向代理须支持 WebSocket。下方填写公网 HTTPS 地址和相同密钥，保存后等到已连接。", "Set CODEBAY_RELAY_KEY on your server and run codebay relay (default port 8787). Configure HTTPS with a trusted certificate and WebSocket forwarding. Save the public HTTPS origin and matching key below, then wait for Connected.")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
		ui.Text(t("共享密钥只填在电脑端。中继只转发端到端加密的数据。", "Enter the shared key only on the computer. The relay forwards end-to-end encrypted data.")).Style(style.FontSize(10.5), style.TextColor(p.Muted), style.Wrap(true))
	})
}

func (a *App) pairingLANCard(st *pairingUIState) {
	p := a.palette
	busy := st.loading || st.refreshing || st.extBusy
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Text(t("局域网直连（mDNS）", "LAN direct (mDNS)")).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink))
		lanStatus := t("未开启", "Off")
		color := p.Muted
		switch {
		case st.snap.LanError != "":
			color = p.Red
			switch st.snap.LanError {
			case "lan port in use":
				lanStatus = t("监听端口已被占用，请释放端口后重试。", "The port is busy. Free it and retry.")
			case "invalid lan port":
				lanStatus = t("局域网端口无效，请检查端口设置。", "Invalid LAN port. Check the port settings.")
			case "lan certificate unavailable":
				lanStatus = t("无法加载本机证书，请检查应用数据目录权限。", "Cannot load the certificate. Check app data permissions.")
			default:
				lanStatus = t("无法启动局域网监听，请检查网络权限后重试。", "Cannot start the LAN listener. Check network permissions and retry.")
			}
		case st.snap.LanRunning && st.snap.State == "active" && st.qr == nil:
			lanStatus = t("未检测到可用的局域网地址，请连接 Wi-Fi 或有线网络后刷新。", "No LAN address available. Connect to Wi-Fi or Ethernet and refresh.")
		case st.snap.LanRunning:
			lanStatus = fmt.Sprintf(t("已开启 · 端口 %d", "Active · port %d"), st.snap.LanPort)
			color = p.Green
		case st.snap.LanEnabled:
			lanStatus = t("等待局域网服务启动", "Waiting for LAN service")
		}
		ui.Text(lanStatus).Style(style.FontSize(11), style.TextColor(color), style.Wrap(true))
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
			v := bindUI(&st.lanPasswordDraft)
			input := panelTextInput(p, v).OnChange(func() { st.lanPasswordDraft = v.Peek() })
			input.Password(true).Placeholder(t("可选密码（8–128 位）", "Optional password (8–128 characters)")).Style(style.Grow(1), style.MinWidth(0))
			input.OnSubmit(func() {
				if !busy {
					a.savePairingLAN(st, true)
				}
			})
			label := t("保存并开启", "Save & enable")
			if st.snap.LanError != "" {
				label = t("重试开启", "Retry")
			} else if st.snap.LanRunning {
				label = t("保存密码", "Save password")
			}
			btn := dialogSecondaryButton(p, label).Style(panelPlainStyle(p), style.NoShrink(true)).Disabled(busy)
			btn.OnClick(func() {
				if !busy {
					a.savePairingLAN(st, true)
				}
			})
		})
		if st.snap.LanEnabled {
			offLabel := t("关闭局域网", "Disable LAN")
			if !st.snap.LanRunning {
				offLabel = t("取消自动开启", "Disable automatic startup")
			}
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End)).Children(func() {
				dialogSecondaryButton(p, offLabel).Disabled(busy).OnClick(func() {
					if !busy {
						a.savePairingLAN(st, false)
					}
				})
			})
		}
		ui.Text(t("两端连接同一 Wi-Fi 或可互访的同一网段。扫码或粘贴链接无需密码。关闭后，其他模式也会停用局域网直连。", "Connect both devices to the same Wi-Fi or subnet. QR and link pairing need no password. Turning LAN off disables direct access in all modes.")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
		if st.lanErr != "" {
			ui.Text(st.lanErr).Style(style.FontSize(11), style.TextColor(p.Red))
		}
	})
}

func (a *App) pairingDivider() {
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(a.palette.Hairline), style.NoShrink(true))
}

func (a *App) pairingPopoverBody(st *pairingUIState) {
	width := ui.Current().Size()
	settings := func() {
		ui.ScrollView().TrackScroll(a.scrollState("pairing-panel:"+st.tab)).Style(style.Grow(1), style.Width(style.Fill), style.MinWidth(0), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(0, 4, 2, 0), style.Gap(12)).Children(func() {
				switch st.tab {
				case "relay":
					a.pairingRelayCard(st)
				case "lan":
					a.pairingLANCard(st)
				default:
					a.pairingTailscaleCard(st)
					a.pairingDivider()
					a.pairingPortCard(st)
				}
				a.pairingDevicesCard(st)
			})
		})
	}
	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Gap(12)).Children(func() {
		a.pairingPopoverHeader(st)
		a.pairingTabBar(st)
		if st.errMsg != "" {
			ui.Text(st.errMsg).Style(style.FontSize(12), style.TextColor(a.palette.Red), style.Wrap(true))
		}
		watchUI(func() bool { return width.Get().Width >= 740 }, func(wide bool) {
			if wide {
				ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Gap(18), style.Align(style.Stretch)).Children(func() {
					ui.Column().Style(style.Width(250), style.NoShrink(true), style.MinHeight(0)).Children(func() { a.pairingQRCard(st, false) })
					ui.Box().Style(style.Width(1), style.Height(style.Fill), style.NoShrink(true), style.Background(a.palette.Hairline))
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(settings)
				})
				return
			}
			ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Gap(10)).Children(func() { a.pairingQRCard(st, true); a.pairingDivider(); settings() })
		})
	})
}

func (a *App) pairingPopoverFooter(st *pairingUIState) {
	p := a.palette
	busy := st.loading || st.refreshing
	ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(8)).Children(func() {
		a.pairingDivider()
		ui.Text(t("关闭面板后二维码和链接失效，请勿转发。", "Closing this panel invalidates the QR and link. Keep both private.")).Style(style.FontSize(11), style.TextColor(p.Muted), style.Wrap(true))
		panelActions().Children(func() {
			dialogSecondaryButton(p, t("关闭", "Close")).OnClick(a.closePairingPopover)
			label := t("刷新二维码", "Refresh QR")
			if st.settingsOwner && !st.inviteRequested {
				label = t("生成二维码", "Generate QR")
			}
			if st.refreshing {
				label = t("刷新中…", "Refreshing…")
			}
			dialogPrimaryButton(label).Disabled(busy).OnClick(func() {
				if !busy {
					a.refreshPairingCode()
				}
			})
		})
	})
}
