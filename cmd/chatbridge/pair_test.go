package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
)

type pairStubAddr string

func (a pairStubAddr) Network() string { return "tcp4" }
func (a pairStubAddr) String() string  { return string(a) }

type pairStubListener struct {
	addr   net.Addr
	closed chan struct{}
	once   sync.Once
}

func newPairStubListener(addr string) *pairStubListener {
	return &pairStubListener{addr: pairStubAddr(addr), closed: make(chan struct{})}
}

func (l *pairStubListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, net.ErrClosed
}

func (l *pairStubListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pairStubListener) Addr() net.Addr { return l.addr }

func decodePairPayloadForTest(t *testing.T, payload string) (string, string) {
	t.Helper()
	if len(payload) == 0 || len(payload) > chatbridge.MaxPairPayloadBytes {
		t.Fatalf("payload length = %d", len(payload))
	}
	var parsed struct {
		Type     string `json:"type"`
		Version  int    `json:"v"`
		Endpoint string `json:"endpoint"`
		Code     string `json:"code"`
	}
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		t.Fatalf("payload is not JSON: %v", err)
	}
	if parsed.Type != chatbridge.PairProtocolType || parsed.Version != chatbridge.PairProtocolVersion {
		t.Fatalf("payload type/version = %q/%d", parsed.Type, parsed.Version)
	}
	if err := chatbridge.ValidatePairCode(parsed.Code); err != nil {
		t.Fatalf("payload code invalid: %v", err)
	}
	return parsed.Endpoint, parsed.Code
}

func TestPairRejectsUnsafeConfigurationBeforePreparing(t *testing.T) {
	dir := t.TempDir()
	ts := &stubTailscale{status: chatbridge.TailscaleStatus{
		Running: true,
		SelfIPs: []netip.Addr{netip.MustParseAddr("100.64.0.1")},
	}}
	cases := []struct {
		name string
		args []string
	}{
		{"wildcard listen", []string{"--listen", "0.0.0.0:8787"}},
		{"loopback listen", []string{"--listen", "127.0.0.1:8787"}},
		{"not local address", []string{"--listen", "100.64.0.9:8787"}},
		{"missing port", []string{"--listen", "100.64.0.1"}},
		{"zero port", []string{"--port", "0"}},
		{"port too large", []string{"--port", "70000"}},
		{"zero timeout", []string{"--upstream-timeout", "0s"}},
		{"positional argument", []string{"extra"}},
		{"unknown token flag", []string{"--token-file", dir + "/chatbridge.token"}},
		{"unknown code flag", []string{"--code", "abc"}},
		{"empty tailscale bin", []string{"--tailscale-bin", " "}},
	}
	for _, tc := range cases {
		listenCalled := false
		windowCalled := false
		deps := pairDeps{
			listen: func(network, address string) (net.Listener, error) {
				listenCalled = true
				return newPairStubListener(address), nil
			},
			showWindow: func(*pairWindow) error {
				windowCalled = true
				return nil
			},
		}
		var out bytes.Buffer
		err := runPairWith(tc.args, &out, ts, deps)
		if err == nil {
			t.Fatalf("%s: runPairWith succeeded", tc.name)
		}
		if listenCalled || windowCalled {
			t.Fatalf("%s: listen=%v window=%v", tc.name, listenCalled, windowCalled)
		}
		if strings.Contains(out.String(), "secret") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("%s: unexpected sensitive output", tc.name)
		}
	}

	// Tailscale failures happen before listening and never echo status details.
	for _, tc := range []struct {
		name string
		ts   *stubTailscale
		want error
	}{
		{
			name: "status error",
			ts:   &stubTailscale{err: errors.New("secret-node-name")},
			want: chatbridge.ErrTailscaleUnavailable,
		},
		{
			name: "stopped node",
			ts: &stubTailscale{status: chatbridge.TailscaleStatus{
				Running: false,
				SelfIPs: []netip.Addr{netip.MustParseAddr("100.64.0.1")},
			}},
			want: chatbridge.ErrNotTailscaleNode,
		},
		{
			name: "no IPv4",
			ts: &stubTailscale{status: chatbridge.TailscaleStatus{
				Running: true,
				SelfIPs: []netip.Addr{netip.MustParseAddr("fd7a:115c:a1e0::1")},
			}},
			want: chatbridge.ErrNotTailscaleNode,
		},
	} {
		listenCalled := false
		deps := pairDeps{
			listen: func(network, address string) (net.Listener, error) {
				listenCalled = true
				return newPairStubListener(address), nil
			},
			showWindow: func(*pairWindow) error { return nil },
		}
		var out bytes.Buffer
		err := runPairWith(nil, &out, tc.ts, deps)
		if err == nil || !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
		if listenCalled {
			t.Fatalf("%s: listened after Tailscale preflight failed", tc.name)
		}
		if strings.Contains(err.Error()+out.String(), "secret") {
			t.Fatalf("%s: leaked Tailscale details", tc.name)
		}
	}
}

func TestPairAutoDiscoversLocalAddressAndShowsQRWindow(t *testing.T) {
	ts := &stubTailscale{status: chatbridge.TailscaleStatus{
		Running: true,
		SelfIPs: []netip.Addr{
			netip.MustParseAddr("fd7a:115c:a1e0::1"),
			netip.MustParseAddr("100.64.0.42"),
		},
	}}
	var (
		listenNetwork, listenAddress string
		listener                     *pairStubListener
		windowCalled                 bool
		firstPayload, refreshed      string
		firstCode                    string
		windowSnapshot               chatbridge.PairingSnapshot
		pairingRef                   *chatbridge.Pairing
	)
	deps := pairDeps{
		listen: func(network, address string) (net.Listener, error) {
			listenNetwork, listenAddress = network, address
			listener = newPairStubListener(address)
			return listener, nil
		},
		showWindow: func(w *pairWindow) error {
			windowCalled = true
			pairingRef = w.pairing
			windowSnapshot = w.Snapshot()
			firstPayload = windowSnapshot.Payload
			_, firstCode = decodePairPayloadForTest(t, firstPayload)
			if err := w.Refresh(); err != nil {
				return err
			}
			refreshed = w.Snapshot().Payload
			return nil
		},
	}
	var errOut bytes.Buffer
	socket := t.TempDir() + "/daemon.sock"
	if err := runPairWith([]string{"--socket", socket}, &errOut, ts, deps); err != nil {
		t.Fatalf("runPairWith: %v", err)
	}
	if !windowCalled {
		t.Fatal("pair window was not shown")
	}
	if listenNetwork != "tcp4" || listenAddress != "100.64.0.42:8787" {
		t.Fatalf("listen = %s %s, want tcp4 100.64.0.42:8787", listenNetwork, listenAddress)
	}
	if windowSnapshot.State != chatbridge.PairStateActive {
		t.Fatalf("window state = %q", windowSnapshot.State)
	}
	if windowSnapshot.Remaining <= 0 || windowSnapshot.Remaining > chatbridge.PairCodeTTL {
		t.Fatalf("remaining = %v", windowSnapshot.Remaining)
	}
	endpoint, code := decodePairPayloadForTest(t, firstPayload)
	if endpoint != "100.64.0.42:8787" || code != firstCode {
		t.Fatalf("payload endpoint/code mismatch")
	}
	if refreshed == firstPayload || refreshed == "" {
		t.Fatal("refresh did not display a new QR payload")
	}
	if pairingRef.CheckPairCode(firstCode) {
		t.Fatal("refresh left the previous code usable")
	}
	if strings.Contains(errOut.String(), firstPayload) || strings.Contains(errOut.String(), refreshed) ||
		strings.Contains(errOut.String(), firstCode) {
		t.Fatal("terminal output leaked QR payload or code")
	}
	if !strings.Contains(errOut.String(), "100.64.0.42:8787") || !strings.Contains(errOut.String(), socket) {
		t.Fatalf("startup log missing address/socket: %s", errOut.String())
	}
	// Closing the window stops the service and revokes the unused code.
	if snap := pairingRef.Snapshot(); snap.State != chatbridge.PairStateRevoked || snap.Payload != "" {
		t.Fatalf("state after window close = %q", snap.State)
	}
	if pairingRef.CheckPairCode(firstCode) {
		t.Fatal("code survived window close")
	}
	select {
	case <-listener.closed:
	default:
		t.Fatal("listener was not closed after window close")
	}
}

func TestPairExplicitAddressAndPairedState(t *testing.T) {
	ts := &stubTailscale{status: chatbridge.TailscaleStatus{
		Running: true,
		SelfIPs: []netip.Addr{
			netip.MustParseAddr("100.64.0.1"),
			netip.MustParseAddr("100.64.0.2"),
		},
	}}
	var (
		listenAddress string
		pairedSnap    chatbridge.PairingSnapshot
		windowPairing *chatbridge.Pairing
	)
	deps := pairDeps{
		listen: func(network, address string) (net.Listener, error) {
			listenAddress = address
			return newPairStubListener(address), nil
		},
		showWindow: func(w *pairWindow) error {
			windowPairing = w.pairing
			_, code := decodePairPayloadForTest(t, w.Snapshot().Payload)
			if _, ok, err := w.pairing.ConsumePairCode(code); err != nil || !ok {
				return errors.New("simulated pair failed")
			}
			pairedSnap = w.Snapshot()
			return nil
		},
	}
	var errOut bytes.Buffer
	if err := runPairWith([]string{"--listen", "100.64.0.2:8899", "--upstream-timeout", "2s", "--socket", t.TempDir() + "/s.sock"}, &errOut, ts, deps); err != nil {
		t.Fatalf("runPairWith: %v", err)
	}
	if listenAddress != "100.64.0.2:8899" {
		t.Fatalf("listen address = %q", listenAddress)
	}
	if pairedSnap.State != chatbridge.PairStatePaired || pairedSnap.Payload != "" || pairedSnap.PairedDevices != 1 {
		t.Fatalf("paired snapshot = %+v", pairedSnap)
	}
	if windowPairing == nil || windowPairing.Snapshot().State != chatbridge.PairStatePaired {
		t.Fatal("session state was lost when the window closed")
	}
	for _, state := range []chatbridge.PairState{
		chatbridge.PairStateEmpty,
		chatbridge.PairStateActive,
		chatbridge.PairStateExpired,
		chatbridge.PairStatePaired,
		chatbridge.PairStateRevoked,
	} {
		if pairStateTitle(state) == "" || pairStateDetail(state, 12) == "" {
			t.Fatalf("missing bilingual state text for %q", state)
		}
	}
}

func TestPairListenFailureRevokesPreparedCode(t *testing.T) {
	ts := &stubTailscale{status: chatbridge.TailscaleStatus{
		Running: true,
		SelfIPs: []netip.Addr{netip.MustParseAddr("100.64.0.1")},
	}}
	deps := pairDeps{
		listen: func(network, address string) (net.Listener, error) {
			return nil, errors.New("listen denied")
		},
		showWindow: func(*pairWindow) error {
			t.Fatal("window shown after listen failure")
			return nil
		},
	}
	var errOut bytes.Buffer
	err := runPairWith([]string{"--socket", t.TempDir() + "/s.sock"}, &errOut, ts, deps)
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(errOut.String(), "secret") {
		t.Fatal("listen failure leaked node details")
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func containsASCIILetter(s string) bool {
	for _, r := range s {
		if r < unicode.MaxASCII && unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

func TestPairWindowTextsSingleLanguage(t *testing.T) {
	states := []chatbridge.PairState{
		chatbridge.PairStateEmpty,
		chatbridge.PairStateActive,
		chatbridge.PairStateExpired,
		chatbridge.PairStatePaired,
		chatbridge.PairStateRevoked,
	}
	wantTitles := map[string]map[chatbridge.PairState]string{
		"zh-Hans": {
			chatbridge.PairStateEmpty:   "准备中",
			chatbridge.PairStateActive:  "请用手机扫码配对",
			chatbridge.PairStateExpired: "二维码已过期",
			chatbridge.PairStatePaired:  "已配对",
			chatbridge.PairStateRevoked: "二维码已撤销",
		},
		"en": {
			chatbridge.PairStateEmpty:   "Preparing",
			chatbridge.PairStateActive:  "Scan with your phone to pair",
			chatbridge.PairStateExpired: "QR code expired",
			chatbridge.PairStatePaired:  "Paired",
			chatbridge.PairStateRevoked: "Code revoked",
		},
	}
	for _, lang := range []string{"zh-Hans", "en"} {
		t.Run(lang, func(t *testing.T) {
			setPairUILanguage(lang)
			if pairLangOverride.Load() == nil {
				t.Fatal("language override was not applied")
			}
			t.Cleanup(func() { setPairUILanguage("") })

			all := []string{
				pairAppName(),
				pairWindowTitle(),
				pairRefreshLabel(),
				pairCloseHint(),
			}
			for _, state := range states {
				title := pairStateTitle(state)
				if title != wantTitles[lang][state] {
					t.Fatalf("%s title %q, want %q", state, title, wantTitles[lang][state])
				}
				detail := pairStateDetail(state, 12)
				all = append(all, title, detail)
				if title == "" || detail == "" {
					t.Fatalf("%s has empty UI text", state)
				}
				if strings.Contains(title+detail, " / ") {
					t.Fatalf("%s mixed languages: %q / %q", state, title, detail)
				}
				if lang == "en" && containsHan(title+detail) {
					t.Fatalf("%s English state contains Chinese: %q / %q", state, title, detail)
				}
				if lang == "zh-Hans" && (containsASCIILetter(title) || containsASCIILetter(detail)) {
					t.Fatalf("%s Chinese state contains English letters: %q / %q", state, title, detail)
				}
			}
			for _, text := range all {
				if strings.Contains(text, " / ") {
					t.Fatalf("mixed bilingual text: %q", text)
				}
				if lang == "en" && containsHan(text) {
					t.Fatalf("English text contains Chinese: %q", text)
				}
				if lang == "zh-Hans" && !containsHan(text) {
					t.Fatalf("Chinese text missing Chinese: %q", text)
				}
			}
			if lang == "en" {
				if got := pairStateDetail(chatbridge.PairStateActive, 42); got != "Expires in 42s" {
					t.Fatalf("English countdown = %q", got)
				}
				if pairWindowTitle() != "CodeBay Chat · Pairing" || pairRefreshLabel() != "Refresh QR" ||
					pairAppName() != "CodeBay Chat Bridge" {
					t.Fatalf("English chrome texts = %q / %q / %q", pairWindowTitle(), pairRefreshLabel(), pairAppName())
				}
			} else {
				if got := pairStateDetail(chatbridge.PairStateActive, 42); got != "有效期剩余 42 秒" {
					t.Fatalf("Chinese countdown = %q", got)
				}
				if pairWindowTitle() != "CodeBay Chat · 扫码配对" || pairRefreshLabel() != "刷新二维码" ||
					pairAppName() != "CodeBay Chat 桥接" {
					t.Fatalf("Chinese chrome texts = %q / %q / %q", pairWindowTitle(), pairRefreshLabel(), pairAppName())
				}
			}
			// The active body shows the scan instruction exactly once.
			body := strings.Join([]string{
				pairStateTitle(chatbridge.PairStateActive),
				pairStateDetail(chatbridge.PairStateActive, 42),
				pairRefreshLabel(),
				pairCloseHint(),
			}, "\n")
			if strings.Count(body, "扫码") > 1 || (lang == "zh-Hans" && strings.Count(body, "扫码") != 1) {
				t.Fatalf("Chinese scan instruction duplicated or missing: %q", body)
			}
			if lang == "en" && strings.Count(body, "Scan") != 1 {
				t.Fatalf("English scan instruction duplicated or missing: %q", body)
			}
		})
	}
}

func TestPairLanguageFromEnvOverride(t *testing.T) {
	t.Setenv("CODEBAY_LANG", "en")
	if got := detectPairLanguage(); got != "en" {
		t.Fatalf("CODEBAY_LANG=en resolved to %q", got)
	}
	t.Setenv("CODEBAY_LANG", "zh-Hans")
	if got := detectPairLanguage(); got != "zh-Hans" {
		t.Fatalf("CODEBAY_LANG=zh-Hans resolved to %q", got)
	}
}
