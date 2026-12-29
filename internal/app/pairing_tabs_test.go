package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPairingPanelTabsKeepQRWrapLongValuesAndCopyRaw(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	payload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	const code = "LONGTABCODE-1234567890ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	longRelay := "https://relay-with-a-very-long-hostname-for-wrapping.example.com/r/relayrouteidentifier0123456789abcdef"
	relayURL := strings.TrimSuffix(longRelay, "/r/relayrouteidentifier0123456789abcdef")
	const relayID = "relayrouteidentifier0123456789abcdef"
	const fingerprint = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	snap := activePairSnapshot(payload, 120000, 1)
	snap.RelayURL = relayURL
	snap.RelayID = relayID
	snap.RelayFingerprint = fingerprint
	snap.RelayConnected = true
	snap.Code = code
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) { return snap, nil }
	st.stopFn = func(context.Context) error { return nil }
	tt := newPairingTester(a)
	if err := tt.Click(t("手机配对", "Phone pairing")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "pairing QR")
	tt.Frame()
	qr := st.qr
	gen := st.qrGen
	joined := strings.Join(tt.Texts(), "\n")
	for _, label := range []string{
		t("Tailscale 使用说明", "Tailscale guide"),
		t("中继配置", "Relay setup"),
		t("局域网使用", "LAN setup"),
	} {
		if !strings.Contains(joined, label) {
			tst.Fatalf("missing tab %q in %q", label, joined)
		}
	}
	if !strings.Contains(joined, t("Tailscale 使用说明", "Tailscale guide")) {
		tst.Fatal("default tab should be Tailscale")
	}

	if err := tt.Click(t("中继配置", "Relay setup")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if st.tab != "relay" {
		tst.Fatalf("tab = %q, want relay", st.tab)
	}
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("中继服务器", "Relay server")) || !strings.Contains(joined, t("手动复制连接信息", "Copy connection details")) {
		tst.Fatalf("relay tab content missing: %q", joined)
	}
	if st.qr != qr || st.qrGen != gen {
		tst.Fatal("switching tabs must not reset or rebuild the QR code")
	}
	// Long values wrap within the panel instead of pushing controls outside it.
	displayRelay := wrapPairingDisplay(longRelay, 34)
	if strings.Count(displayRelay, "\n") == 0 {
		tst.Fatal("long relay address should wrap across lines")
	}
	if rect, ok := tt.Find(displayRelay); ok {
		if rect.X+rect.W > 484 {
			tst.Fatalf("long relay value overflows panel: %+v", rect)
		}
	} else {
		tst.Fatalf("wrapped long relay value not shown: %q", displayRelay)
	}
	if err := tt.Click(t("复制", "Copy")); err != nil {
		tst.Fatalf("copy long relay: %v", err)
	}
	if got := tt.Clipboard(); got != longRelay {
		tst.Fatalf("relay clipboard = %q, want raw %q", got, longRelay)
	}
	// Copy raw fingerprint remains intact even though displayed across lines.
	displayFP := wrapPairingDisplay(fingerprint, 28)
	if strings.Count(displayFP, "\n") < 2 {
		tst.Fatalf("fingerprint should wrap to multiple lines: %q", displayFP)
	}
	fpRect, ok := tt.Find(displayFP)
	if !ok {
		tst.Fatal("wrapped fingerprint value not shown")
	}
	if fpRect.X+fpRect.W > 484 {
		tst.Fatalf("fingerprint overflows panel: %+v", fpRect)
	}
	labelRect, ok := tt.Find(t("证书指纹（SHA-256）", "Certificate fingerprint (SHA-256)"))
	if !ok {
		tst.Fatal("fingerprint label not shown")
	}
	if fpRect.H <= labelRect.H*2 {
		tst.Fatalf("fingerprint text height %v should span multiple lines (label height %v)", fpRect.H, labelRect.H)
	}
	clip := ui.Point{X: fpRect.X + fpRect.W + 32, Y: fpRect.Y + fpRect.H/2}
	tt.ClickAt(clip)
	tt.Frame()
	if got := tt.Clipboard(); got != fingerprint {
		tst.Fatalf("fingerprint clipboard = %q, want raw %q", got, fingerprint)
	}

	if err := tt.Click(t("局域网使用", "LAN setup")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if st.tab != "lan" || !strings.Contains(joined, t("局域网直连（mDNS）", "LAN direct (mDNS)")) {
		tst.Fatalf("LAN tab content missing: %q", joined)
	}
	if st.qr != qr || st.qrGen != gen {
		tst.Fatal("switching to LAN tab must preserve the QR code")
	}

	// Expired snapshots clear the code and QR without leaking stale values.
	a.applyPairingSnapshot(st, daemonPairingSnapshot{
		State: "expired", Running: true, Endpoint: "100.64.10.20:8787",
		Payload: payload, Code: code, RemainingMS: 0,
		RelayURL: relayURL, RelayID: relayID, RelayFingerprint: fingerprint,
	})
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if st.qr != nil || st.qrPayload != "" || st.snap.Code != "" || st.snap.Payload != "" {
		tst.Fatal("expired snapshot retained QR or code")
	}
	if strings.Contains(joined, code) {
		tst.Fatalf("expired UI leaked stale code: %q", joined)
	}
	tt.Key(0, ui.KeyEscape)
	waitUntil(tst, tt, func() bool { return !st.open }, "close after expiry")
}

func TestPairingPanelShowsStandaloneRelayLANStatus(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	payload := testPairPayload("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB")
	snap := activePairSnapshot(payload, 60000, 0)
	snap.Endpoint = ""
	snap.RelayURL = "https://relay.example.com"
	snap.RelayID = "relay123"
	snap.RelayFingerprint = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	snap.RelayConnected = true
	snap.LanEnabled = true
	snap.LanRunning = true
	snap.LanPort = 9443
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) { return snap, nil }
	st.stopFn = func(context.Context) error { return nil }
	tt := newPairingTester(a)
	if err := tt.Click(t("手机配对", "Phone pairing")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "standalone QR")
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("本机未检测到可用的 Tailscale 监听地址", "No Tailscale listen address is available")) {
		tst.Fatalf("standalone Tailscale copy missing: %q", joined)
	}
	if err := tt.Click(t("中继配置", "Relay setup")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("已连接 · 端到端加密 · 二维码将包含中继线路", "Connected · End-to-end encrypted · QR includes the relay route")) {
		tst.Fatalf("relay connected status missing: %q", joined)
	}
	if err := tt.Click(t("局域网使用", "LAN setup")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, "已广播 · 端口 9443") {
		tst.Fatalf("LAN status missing: %q", joined)
	}
	tt.Key(0, ui.KeyEscape)
	waitUntil(tst, tt, func() bool { return !st.open }, "close")
}
