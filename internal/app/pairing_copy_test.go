package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPairingPopoverCopiesRelayAddressAndShowsCode(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	const code = "MANUAL-CODE-1234"
	payload := testPairPayload("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB")
	snap := activePairSnapshot(payload, 120000, 0)
	snap.RelayURL = "https://relay.example.com/"
	snap.RelayID = "relay123"
	snap.RelayFingerprint = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	snap.Code = code
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return snap, nil
	}
	st.stopFn = func(context.Context) error { return nil }
	tt := newPairingTester(a)
	if err := tt.Click(t("手机配对", "Phone pairing")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "pairing copy card")
	fullRelay := "https://relay.example.com/r/relay123"
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		wrapPairingDisplay(fullRelay, 34),
		wrapPairingDisplay(code, 28),
		t("中继地址", "Relay address"),
		t("证书指纹（SHA-256）", "Certificate fingerprint (SHA-256)"),
		wrapPairingDisplay(snap.RelayFingerprint, 28),
		t("一次性配对码", "One-time pairing code"),
		t("手动复制连接信息", "Copy connection details"),
	} {
		if !strings.Contains(joined, want) {
			tst.Errorf("pairing copy card missing %q; texts = %q", want, joined)
		}
	}
	for _, forbidden := range []string{payload, "codebay.chat.pair", "BBBB"} {
		if strings.Contains(joined, forbidden) {
			tst.Fatalf("pairing UI leaked %q; texts = %q", forbidden, joined)
		}
	}
	tt.Scroll(ui.Point{X: 260, Y: 500}, 0, 200)
	tt.Frame()
	if err := tt.Click(t("复制", "Copy")); err != nil {
		tst.Fatalf("copy relay address: %v", err)
	}
	if got := tt.Clipboard(); got != fullRelay {
		tst.Fatalf("relay clipboard = %q, want %q", got, fullRelay)
	}
	tt.Key(0, ui.KeyEscape)
	waitUntil(tst, tt, func() bool { return !st.open }, "pairing closed")
}

func TestPairingPopoverCopiesCodeWithoutRelay(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	const code = "MANUAL-CODE-5678"
	payload := testPairPayload("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB")
	snap := activePairSnapshot(payload, 120000, 0)
	snap.Code = code
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return snap, nil
	}
	st.stopFn = func(context.Context) error { return nil }
	tt := newPairingTester(a)
	if err := tt.Click(t("手机配对", "Phone pairing")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "pairing code copy")
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		code,
		t("尚未配置中继地址", "No relay address configured"),
		t("一次性配对码", "One-time pairing code"),
	} {
		if !strings.Contains(joined, want) {
			tst.Errorf("pairing copy card missing %q; texts = %q", want, joined)
		}
	}
	if strings.Contains(joined, "https://relay.example.com/r/") {
		tst.Fatalf("unexpected relay address in texts = %q", joined)
	}
	tt.Scroll(ui.Point{X: 260, Y: 500}, 0, 200)
	tt.Frame()
	if err := tt.Click(t("复制", "Copy")); err != nil {
		tst.Fatalf("copy pairing code: %v", err)
	}
	if got := tt.Clipboard(); got != code {
		tst.Fatalf("code clipboard = %q, want %q", got, code)
	}
	tt.Key(0, ui.KeyEscape)
	waitUntil(tst, tt, func() bool { return !st.open }, "pairing closed")
}

func TestPairingPopoverHidesCodeWhenNotActive(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	const staleCode = "STALE-CODE-1234"
	snap := daemonPairingSnapshot{
		State:     "paired",
		Running:   true,
		RelayURL:  "https://relay.example.com",
		RelayID:   "relay123",
		Code:      staleCode,
		Devices:   nil,
		ExpiresAt: time.Now().UTC().Format(time.RFC3339),
	}
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return snap, nil
	}
	st.stopFn = func(context.Context) error { return nil }
	tt := newPairingTester(a)
	if err := tt.Click(t("手机配对", "Phone pairing")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.snap.State == "paired" }, "paired snapshot")
	if st.snap.Code != "" {
		tst.Fatalf("inactive snapshot retained pairing code (len=%d)", len(st.snap.Code))
	}
	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, staleCode) {
		tst.Fatalf("pairing UI rendered stale code; texts = %q", joined)
	}
	for _, text := range tt.Texts() {
		if text == t("一次性配对码", "One-time pairing code") {
			tst.Fatalf("pairing UI rendered code label while inactive; texts = %q", joined)
		}
	}
	if !strings.Contains(joined, wrapPairingDisplay("https://relay.example.com/r/relay123", 34)) {
		tst.Fatalf("pairing UI missing relay address; texts = %q", joined)
	}
	tt.Key(0, ui.KeyEscape)
	waitUntil(tst, tt, func() bool { return !st.open }, "pairing closed")
}

func TestApplyPairingSnapshotKeepsCodeOnlyWhileActive(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()

	a.applyPairingSnapshot(st, daemonPairingSnapshot{
		State:    "paired",
		Running:  true,
		Code:     "STALE-CODE-1234",
		Payload:  testPairPayload("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"),
		RelayURL: "https://relay.example.com",
		RelayID:  "relay123",
	})
	if st.snap.Code != "" || st.snap.Payload != "" {
		tst.Fatalf("inactive snapshot kept secret material: codeLen=%d payloadLen=%d", len(st.snap.Code), len(st.snap.Payload))
	}

	code := "LIVE-CODE-5678"
	a.applyPairingSnapshot(st, daemonPairingSnapshot{
		State:       "active",
		Running:     true,
		Code:        code,
		Payload:     testPairPayload("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"),
		RemainingMS: 120000,
	})
	if st.snap.Code != code {
		tst.Fatal("active snapshot did not keep pairing code")
	}
	if st.snap.Payload != "" {
		tst.Fatal("active snapshot must still drop raw payload")
	}

	a.applyPairingSnapshot(st, daemonPairingSnapshot{
		State:   "active",
		Running: false,
		Code:    code,
	})
	if st.snap.Code != "" {
		tst.Fatal("stopped snapshot retained pairing code")
	}
}
