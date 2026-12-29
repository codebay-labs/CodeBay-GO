package app

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPairingPopoverCopiesOnlyActiveLink(tst *testing.T) {
	for _, relay := range []bool{false, true} {
		a := newPairingTestApp(tst)
		st := a.pairingState()
		st.pollInterval = time.Hour
		code := strings.Repeat("A", 43)
		snap := activePairSnapshot(testPairPayload(code), 120000, 0)
		if relay {
			snap.Endpoint = ""
			snap.RelayURL = "https://relay.example.com"
			snap.RelayID = "relay123"
			snap.RelayFingerprint = strings.Repeat("c", 64)
			snap.RelayConnected = true
			snap.Payload = `{"type":"codebay.chat.pair","v":2,"endpoint":"https://relay.example.com/r/relay123","code":"` + code + `","fingerprint":"` + snap.RelayFingerprint + `"}`
		}
		snap.Code = code
		st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) { return snap, nil }
		st.stopFn = func(context.Context) error { return nil }
		tt := newPairingTester(a)
		if err := tt.Click(t("手机配对", "Phone pairing")); err != nil {
			tst.Fatal(err)
		}
		waitUntil(tst, tt, func() bool { return st.qr != nil }, "active QR")
		if strings.Contains(strings.Join(tt.Texts(), " "), code) {
			tst.Fatal("raw code exposed")
		}
		if err := tt.Click(t("复制配对链接", "Copy pairing link")); err != nil {
			tst.Fatal(err)
		}
		if tt.Clipboard() != "codebay://pair#"+base64.RawURLEncoding.EncodeToString([]byte(snap.Payload)) {
			tst.Fatal("clipboard does not match QR")
		}
		tt.Key(0, ui.KeyEscape)
		waitUntil(tst, tt, func() bool { return !st.open && st.invite == "" }, "cleared invite")
	}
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
	if strings.Contains(joined, t("复制配对链接", "Copy pairing link")) {
		tst.Fatalf("inactive link shown; texts = %q", joined)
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
