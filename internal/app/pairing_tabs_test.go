package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPairingPanelTabsSelectRoutesAndCopyLink(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	code := strings.Repeat("A", 43)
	relayURL := "https://relay.example.com"
	relayID := "device123456"
	fingerprint := strings.Repeat("b", 64)
	payload := `{"type":"codebay.chat.pair","v":3,"code":"` + code + `","fingerprint":"` + fingerprint + `","routes":{"t":"100.64.10.20:8787","r":"` + relayURL + "/r/" + relayID + `","l":["192.168.1.2:8788"]}}`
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
		t("Tailscale", "Tailscale"),
		t("中继", "Relay"),
		t("局域网", "LAN"),
	} {
		if !strings.Contains(joined, label) {
			tst.Fatalf("missing tab %q in %q", label, joined)
		}
	}
	if !strings.Contains(joined, t("Tailscale", "Tailscale")) {
		tst.Fatal("default tab should be Tailscale")
	}

	if err := tt.Click(t("中继", "Relay")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if st.tab != "relay" {
		tst.Fatalf("tab = %q, want relay", st.tab)
	}
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("中继服务器", "Relay server")) {
		tst.Fatal("missing relay settings")
	}
	if st.qr == qr || st.qrGen == gen {
		tst.Fatal("mode switch must update QR")
	}
	if err := tt.Click(t("复制配对链接", "Copy pairing link")); err != nil {
		tst.Fatal(err)
	}
	link := tt.Clipboard()
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, "codebay://pair#"))
	if err != nil || !strings.HasPrefix(link, "codebay://pair#") || !json.Valid(raw) || !strings.Contains(string(raw), relayID) || strings.Contains(string(raw), "100.64.") || !strings.Contains(string(raw), code) || !strings.Contains(string(raw), "192.168.") {
		tst.Fatal("invalid relay invite")
	}
	if err := tt.Click(t("局域网", "LAN")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if st.tab != "lan" || !strings.Contains(joined, t("局域网直连（mDNS）", "LAN direct (mDNS)")) {
		tst.Fatalf("LAN tab content missing: %q", joined)
	}
	if st.qr == nil || st.qrGen <= gen+1 {
		tst.Fatal("missing LAN QR")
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
	payload := `{"type":"codebay.chat.pair","v":3,"routes":{"r":"https://relay.example.com/r/relay123","l":["192.168.1.20:9443"]},"code":"` + strings.Repeat("A", 43) + `","fingerprint":"` + strings.Repeat("a", 64) + `"}`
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
	if err := tt.Click(t("Tailscale", "Tailscale")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if st.qr != nil || st.invite != "" {
		tst.Fatal("unavailable mode has invite")
	}
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("本机未检测到可用的 Tailscale 监听地址", "No Tailscale listen address is available")) {
		tst.Fatalf("standalone Tailscale copy missing: %q", joined)
	}
	if err := tt.Click(t("中继", "Relay")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("已连接 · 端到端加密 · 二维码将包含中继线路", "Connected · End-to-end encrypted · QR includes the relay route")) {
		tst.Fatalf("relay connected status missing: %q", joined)
	}
	if err := tt.Click(t("局域网", "LAN")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("已开启 · 端口 9443", "Active · port 9443")) {
		tst.Fatalf("LAN status missing: %q", joined)
	}
	snap.LanRunning = false
	snap.LanPort = 0
	snap.LanError = "lan certificate unavailable"
	snap.Payload = `{"type":"codebay.chat.pair","v":2,"endpoint":"https://relay.example.com/r/relay123","code":"` + strings.Repeat("A", 43) + `","fingerprint":"` + snap.RelayFingerprint + `"}`
	a.applyPairingSnapshot(st, snap)
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("无法加载本机证书", "Cannot load the certificate")) || !strings.Contains(joined, t("重试开启", "Retry")) || strings.Contains(joined, t("请先完成所选模式的配置", "Finish setup for this mode")) || strings.Contains(joined, t("复制配对链接", "Copy pairing link")) {
		tst.Fatal("LAN failure should show only the applicable diagnostic and retry action")
	}
	tt.Key(0, ui.KeyEscape)
	waitUntil(tst, tt, func() bool { return !st.open }, "close")
}
