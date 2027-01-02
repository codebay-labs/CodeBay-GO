package app

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/egoist/mygo/ui"
)

func TestPairingResponsiveLayoutAndRelayDraft(tst *testing.T) {
	a := newPairingTestApp(tst)
	dark := os.Getenv("CODEBAY_PAIRING_LIGHT_CAPTURE") == ""
	if dark {
		a.palette = Dark()
	}
	st := a.pairingState()
	st.pollInterval = time.Hour
	url := "https://relay.example.com"
	payload := `{"type":"codebay.chat.pair","v":3,"routes":{"t":"100.64.10.20:8787","r":"` + url + `/r/fixture","l":["192.168.1.20:9443"]},"code":"` + strings.Repeat("T", 43) + `","fingerprint":"` + strings.Repeat("a", 64) + `"}`
	snap := activePairSnapshot(payload, 120000, 1)
	snap.RelayURL, snap.RelayID, snap.RelayConnected = url, "fixture", true
	snap.LanEnabled, snap.LanRunning, snap.LanPort = true, true, 9443
	snap.Devices = []chatbridge.PairedDevice{{ID: "fixture-device", Peer: "Example phone", PairedAt: time.Now()}}
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) { return snap, nil }
	st.stopFn = func(context.Context) error { return nil }
	st.snapshotFn = func(context.Context) (daemonPairingSnapshot, error) { return snap, nil }
	a.openSettingsPage("pairing")
	tt := ui.NewTester(a.SettingsViewForRender(), 1280, 820)
	tt.SetDark(dark)
	tt.Frame()
	if err := tt.Click(t("打开配对 · 生成二维码", "Open pairing · Generate QR")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "pairing ready")
	settle := func() { tt.Frame(); tt.Advance(240 * time.Millisecond); tt.Frame() }
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		settle()
	}
	capture := func(name string) {
		if dir := os.Getenv("CODEBAY_PAIRING_CAPTURE"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				tst.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				tst.Fatal(err)
			}
		}
	}
	qrBounds := func(width, height float32) ui.Rect {
		tst.Helper()
		qr, ok := tt.AccessByRole(ui.RoleImage, t("配对二维码", "Pairing QR code"))
		if !ok || qr.Bounds.W < 100 || qr.Bounds.H < 100 || qr.Bounds.X < 0 || qr.Bounds.Y < 0 || qr.Bounds.X+qr.Bounds.W > width || qr.Bounds.Y+qr.Bounds.H > height {
			tst.Fatalf("QR absent or clipped: %v, %v", ok, qr.Bounds)
		}
		// Verify the actual rendered bitmap contains black/white QR modules.
		img := tt.Image()
		var black, white int
		for y := int(qr.Bounds.Y) + 5; y < int(qr.Bounds.Y+qr.Bounds.H)-5; y += 3 {
			for x := int(qr.Bounds.X) + 5; x < int(qr.Bounds.X+qr.Bounds.W)-5; x += 3 {
				r, g, b, _ := img.At(x, y).RGBA()
				if r < 0x2000 && g < 0x2000 && b < 0x2000 {
					black++
				}
				if r > 0xe000 && g > 0xe000 && b > 0xe000 {
					white++
				}
			}
		}
		if black < 25 || white < 25 {
			tst.Fatalf("QR bitmap blank: black=%d, white=%d", black, white)
		}
		return qr.Bounds
	}
	settle()
	qrBounds(1280, 820)
	capture("pairing-tailscale")
	click(t("中继", "Relay"))
	qr := qrBounds(1280, 820)
	urls := 0
	for _, field := range tt.AccessAll() {
		if field.Role == ui.RoleTextField && field.Placeholder == "https://relay.example.com" {
			urls++
		}
	}
	if urls != 1 || st.relayURLDraft != url {
		tst.Fatalf("expected one populated relay URL; fields=%d draft=%q", urls, st.relayURLDraft)
	}
	if !tt.HasText(t("公网 HTTPS 地址", "Public HTTPS URL")) || !tt.HasText(t("中继共享密钥", "Relay shared key")) {
		tst.Fatal("missing field labels")
	}
	capture("pairing-relay")
	// A saved URL with no new key is not a request to clear or overwrite it.
	a.savePairingRelay(st)
	if st.relayErr == "" || st.extBusy || st.snap.RelayURL != url {
		tst.Fatal("blank key attempted relay mutation")
	}
	st.relayErr = ""
	st.relayURLDraft = ""
	a.savePairingRelay(st)
	if st.relayErr == "" || st.extBusy || st.snap.RelayURL != url {
		tst.Fatal("blank URL attempted implicit clear")
	}
	st.relayErr = ""
	a.applyPairingSnapshot(st, snap)
	settle()
	if st.relayURLDraft != "" {
		tst.Fatal("poll rewrote intentionally emptied relay URL")
	}
	// Reset for visual comparison (the fake daemon fixture is never saved).
	st.relayURLDraft = url
	settle()
	tt.Scroll(ui.Point{X: qr.X + qr.W + 100, Y: qr.Y + 180}, 0, 350)
	settle()
	if after := qrBounds(1280, 820); after != qr {
		tst.Fatalf("right pane scroll moved QR: %v -> %v", qr, after)
	}
	click(t("局域网", "LAN"))
	qrBounds(1280, 820)
	capture("pairing-lan")
	click(t("中继", "Relay"))
	tt.Resize(600, 650)
	settle()
	qrBounds(600, 650)
	capture("pairing-relay-narrow")
	// Route missing: no QR image and no countdown or copy action.
	snap.Payload = testPairPayload(strings.Repeat("B", 43))
	a.applyPairingSnapshot(st, snap)
	settle()
	if _, ok := tt.AccessByRole(ui.RoleImage, t("配对二维码", "Pairing QR code")); ok || tt.HasText(t("有效期剩余", "Expires in")) || tt.HasText(t("复制配对链接", "Copy pairing link")) || !tt.HasText(t("当前线路暂无二维码", "No QR for this route")) {
		tst.Fatalf("missing route falsely presents invitation: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	waitUntil(tst, tt, func() bool { return !st.open }, "pairing closed")
}
