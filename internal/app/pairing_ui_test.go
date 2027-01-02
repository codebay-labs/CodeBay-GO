package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func newPairingTestApp(t *testing.T) *App {
	t.Helper()
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	return a
}

func newPairingTester(a *App) *ui.Tester {
	tt := ui.NewTester(func() {
		a.activityRail()
		a.pairingPopover()
	}, 1280, 820)
	tt.Frame()
	return tt
}

func testPairPayload(code string) string {
	if len(code) > 43 {
		code = code[:43]
	}
	if len(code) < 43 {
		code += strings.Repeat("x", 43-len(code))
	}
	return fmt.Sprintf(`{"type":"codebay.chat.pair","v":1,"endpoint":"100.64.10.20:8787","code":%q}`, code)
}

func activePairSnapshot(payload string, remainingMS int64, devices int) daemonPairingSnapshot {
	return daemonPairingSnapshot{
		State:         "active",
		Running:       true,
		Endpoint:      "100.64.10.20:8787",
		Payload:       payload,
		ExpiresAt:     time.Now().Add(time.Duration(remainingMS) * time.Millisecond).UTC().Format(time.RFC3339),
		RemainingMS:   remainingMS,
		PairedDevices: devices,
	}
}

type pairingRPCCall struct {
	method string
	params map[string]any
}

type pairingRPCServer struct {
	mu    sync.Mutex
	calls []pairingRPCCall
	reply func(method string, params map[string]any) (any, error)
}

func (s *pairingRPCServer) Handle(_ string, f ipc.Frame) ([]ipc.Frame, error) {
	switch f.Type {
	case ipc.TypeHello:
		body, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: body}}, nil
	case ipc.TypeRPC:
		var req protocol.Request
		if err := json.Unmarshal(f.Payload, &req); err != nil {
			return nil, nil
		}
		params := map[string]any{}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		s.mu.Lock()
		s.calls = append(s.calls, pairingRPCCall{method: req.Method, params: params})
		s.mu.Unlock()
		result, err := s.reply(req.Method, params)
		return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, err)}}, nil
	}
	return nil, nil
}

func TestPairingRPCContractWrappers(t *testing.T) {
	a := newPairingTestApp(t)
	socket := testSocket(t)
	payload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	server := &pairingRPCServer{reply: func(method string, params map[string]any) (any, error) {
		switch method {
		case pairingMethodStart:
			return activePairSnapshot(payload, 119000, 2), nil
		case pairingMethodSnapshot:
			return daemonPairingSnapshot{State: "paired", Running: true, Endpoint: "100.64.10.20:9000", PairedDevices: 2}, nil
		case pairingMethodRefresh:
			return activePairSnapshot(payload, 120000, 2), nil
		case pairingMethodStop:
			return daemonPairingSnapshot{State: "empty", Running: false}, nil
		}
		return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unknown")
	}}
	listener, err := ipc.Listen(socket, server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	a.daemonSocket = socket
	ctx := context.Background()

	started, err := a.pairingStartRPC(ctx, 9000)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if started.State != "active" || !started.Running || started.Payload != payload || started.RemainingMS != 119000 || started.PairedDevices != 2 {
		t.Fatalf("start snapshot = %+v", started)
	}
	snap, err := a.pairingSnapshotRPC(ctx)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.State != "paired" || !snap.Running || snap.PairedDevices != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}
	refreshed, err := a.pairingRefreshRPC(ctx)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if refreshed.State != "active" || refreshed.Payload != payload || refreshed.RemainingMS != 120000 {
		t.Fatalf("refresh snapshot = %+v", refreshed)
	}
	if err := a.pairingStopRPC(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}

	server.mu.Lock()
	calls := append([]pairingRPCCall(nil), server.calls...)
	server.mu.Unlock()
	if len(calls) != 4 {
		t.Fatalf("calls = %+v, want 4", calls)
	}
	for i, want := range []string{pairingMethodStart, pairingMethodSnapshot, pairingMethodRefresh, pairingMethodStop} {
		if calls[i].method != want {
			t.Fatalf("call %d method = %q, want %q", i, calls[i].method, want)
		}
	}
	if got, ok := calls[0].params["port"].(float64); !ok || int(got) != 9000 {
		t.Fatalf("start params = %+v, want port 9000", calls[0].params)
	}
	for i := 1; i < len(calls); i++ {
		if len(calls[i].params) != 0 {
			t.Fatalf("%s params = %+v, want {}", calls[i].method, calls[i].params)
		}
	}

	server.mu.Lock()
	server.reply = func(string, map[string]any) (any, error) {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid port; payload=%s token=secret /opt/example/a", payload)
	}
	server.mu.Unlock()
	if _, err := a.pairingStartRPC(ctx, 0); err == nil || pairingErrorCode(err) != protocol.CodeInvalidParams {
		t.Fatalf("start error = %v, want invalid_params", err)
	}
}

func TestPairingErrorMessageSanitizesDaemonText(tst *testing.T) {
	const secret = "secret payload /opt/example/code token=abc"
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"invalid_params", protocol.Errorf(protocol.CodeInvalidParams, secret), t("1–65535", "1 and 65535")},
		{"invalid_request", protocol.Errorf(protocol.CodeInvalidRequest, secret), t("仅本机", "local daemon")},
		{"internal", protocol.Errorf(protocol.CodeInternal, secret), t("端口", "port")},
		{"busy", protocol.Errorf(protocol.CodeBusy, secret), t("端口", "port")},
		{"timeout", protocol.Errorf(protocol.CodeTimeout, secret), t("端口", "port")},
		{"method_not_found", protocol.Errorf(protocol.CodeMethodNotFound, secret), t("不支持", "support")},
		{"plain", errors.New(secret), t("无法连接", "Cannot reach")},
	}
	for _, tc := range cases {
		tst.Run(tc.name, func(tst *testing.T) {
			got := pairingErrorMessage(tc.err)
			if !strings.Contains(got, tc.want) {
				tst.Fatalf("message = %q, want it to contain %q", got, tc.want)
			}
			for _, forbidden := range []string{"secret", "payload", "token", "/opt/example"} {
				if strings.Contains(got, forbidden) {
					tst.Fatalf("message leaked %q: %q", forbidden, got)
				}
			}
		})
	}
}

func TestPairingPortSettingDefaultBoundsAndPersistence(t *testing.T) {
	a := newPairingTestApp(t)
	if got := a.configuredPairingPort(); got != defaultPairingPort {
		t.Fatalf("default port = %d, want %d", got, defaultPairingPort)
	}
	for _, bad := range []any{0, -1, 65536, "9000", 8787.5} {
		a.settingsValues = map[string]any{"pairing": map[string]any{"port": bad}}
		if got := a.configuredPairingPort(); got != defaultPairingPort {
			t.Fatalf("configured port from %v = %d, want default %d", bad, got, defaultPairingPort)
		}
	}
	a.settingsValues = map[string]any{"pairing": map[string]any{"port": 9123}}
	if got := a.configuredPairingPort(); got != 9123 {
		t.Fatalf("configured port = %d, want 9123", got)
	}
	if err := a.savePairingPortSetting(9123); err != nil {
		t.Fatalf("save port: %v", err)
	}
	raw, err := json.Marshal(a.settingsValues)
	if err != nil {
		t.Fatal(err)
	}
	values := loadTestSettings(t)
	if got := settingsInt(values, 0, "pairing", "port"); got != 9123 {
		t.Fatalf("persisted pairing.port = %d, want 9123", got)
	}
	stored := string(raw)
	for _, forbidden := range []string{"payload", "codebay.chat.pair", "token", "endpoint", "100.64."} {
		if strings.Contains(stored, forbidden) {
			t.Fatalf("settings leaked %q: %s", forbidden, stored)
		}
	}
}

func TestPairingPopoverStartsWithConfiguredPortShowsQRAndStopsOnEscape(tst *testing.T) {
	a := newPairingTestApp(tst)
	if err := a.savePairingPortSetting(9123); err != nil {
		tst.Fatal(err)
	}
	a.settingsValues = loadTestSettings(tst)

	st := a.pairingState()
	st.pollInterval = time.Hour
	payload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	startedPort := make(chan int, 1)
	st.startFn = func(_ context.Context, port int) (daemonPairingSnapshot, error) {
		startedPort <- port
		return activePairSnapshot(payload, 119000, 1), nil
	}
	var stops atomic.Int32
	st.stopFn = func(context.Context) error {
		stops.Add(1)
		return nil
	}
	tt := newPairingTester(a)
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "pairing QR active")
	select {
	case port := <-startedPort:
		if port != 9123 {
			tst.Fatalf("start port = %d, want configured 9123", port)
		}
	default:
		tst.Fatal("start RPC was not called with the configured port")
	}
	if st.qrPayload != payload {
		tst.Fatal("QR payload not kept transiently for dedupe")
	}
	if st.snap.Payload != "" {
		tst.Fatal("raw payload must be dropped from the snapshot after rendering")
	}
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		t("手机配对", "Phone pairing"),
		t("请用手机扫码配对", "Scan with your phone to pair"),
		t("监听地址", "Listen address"),
		"100.64.10.20:8787",
		t("已配对设备", "Paired devices"),
		t("有效期剩余", "Expires in"),
	} {
		if !strings.Contains(joined, want) {
			tst.Errorf("pairing popover missing %q; texts = %q", want, joined)
		}
	}
	for _, forbidden := range []string{payload, "codebay.chat.pair", "AAAA"} {
		if strings.Contains(joined, forbidden) {
			tst.Fatalf("pairing UI leaked %q; texts = %q", forbidden, joined)
		}
	}

	tt.Key(0, ui.KeyEscape)
	waitUntil(tst, tt, func() bool { return stops.Load() >= 1 }, "stop after Escape")
	if st.open {
		tst.Fatal("Escape must close the pairing popover")
	}
	if st.qr != nil || st.qrPayload != "" || st.snap.Payload != "" || st.snap.Running {
		tst.Fatalf("close must clear QR/payload/snapshot: %+v", st)
	}
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), t("请用手机扫码配对", "Scan with your phone to pair")) {
		tst.Fatal("pairing popover remained visible after Escape")
	}
}

func TestPairingPopoverClosePathsStopService(tst *testing.T) {
	cases := []struct {
		name  string
		close func(tst *testing.T, tt *ui.Tester, a *App)
	}{
		{
			name: "close button",
			close: func(tst *testing.T, tt *ui.Tester, a *App) {
				if err := tt.Click(t("关闭", "Close")); err != nil {
					tst.Fatalf("click close: %v", err)
				}
			},
		},
		{
			name: "click outside",
			close: func(_ *testing.T, tt *ui.Tester, _ *App) {
				tt.ClickAt(ui.Point{X: 1150, Y: 400})
			},
		},
	}
	for _, tc := range cases {
		tst.Run(tc.name, func(tst *testing.T) {
			a := newPairingTestApp(tst)
			st := a.pairingState()
			st.pollInterval = time.Hour
			payload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
			st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
				return activePairSnapshot(payload, 120000, 0), nil
			}
			var stops atomic.Int32
			st.stopFn = func(context.Context) error {
				stops.Add(1)
				return nil
			}
			tt := newPairingTester(a)
			a.openPairingPopover()
			waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "pairing QR active")
			tc.close(tst, tt, a)
			waitUntil(tst, tt, func() bool { return stops.Load() >= 1 }, "stop RPC")
			if st.open || st.qr != nil || st.qrPayload != "" {
				tst.Fatalf("close path %q left state open or QR retained: %+v", tc.name, st)
			}
		})
	}
}

func TestPairingPopoverMutualExclusionWithDaemonAndQuota(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	payload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	var starts atomic.Int32
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		starts.Add(1)
		return activePairSnapshot(payload, 120000, 0), nil
	}
	var stops atomic.Int32
	st.stopFn = func(context.Context) error {
		stops.Add(1)
		return nil
	}
	ds := a.daemonState()
	ds.probeFn = func(context.Context) daemonSnapshot {
		return daemonSnapshot{Probed: true, Running: true}
	}
	qs := a.quotaState()
	qs.loading[""] = true
	tt := newPairingTester(a)

	if err := tt.Click(t("管理与设置", "Management & settings")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("手机配对", "Mobile pairing")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if !a.settingsOpen || a.settingsPage != settingsPageIndex("pairing") || st.open || starts.Load() != 0 {
		tst.Fatal("public pairing entry must route to settings without an invite")
	}
	// Exercise the retained invitation controller explicitly, independent from the settings entry.
	a.closeSettings()
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "pairing active")

	a.toggleDaemonPopover()
	waitUntil(tst, tt, func() bool { return stops.Load() >= 1 && !st.open && ds.open }, "daemon opens and pairing stops")
	if st.qr != nil {
		tst.Fatal("switching to daemon must clear pairing QR")
	}

	a.togglePairingPopover()
	waitUntil(tst, tt, func() bool { return ds.open == false && st.open && !st.loading && st.qr != nil }, "pairing reopens after daemon")
	if starts.Load() < 2 {
		tst.Fatalf("reopening pairing should start again, starts=%d", starts.Load())
	}

	a.toggleQuotaPopover()
	waitUntil(tst, tt, func() bool { return stops.Load() >= 2 && !st.open && qs.open }, "quota opens and pairing stops")

	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return !qs.open && st.open && !st.loading && st.qr != nil }, "pairing opens over quota")
}

func TestPairingStaleStartDoesNotOverwriteNewQR(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	oldPayload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	newPayload := testPairPayload("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB")
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	tst.Cleanup(release)
	var starts atomic.Int32
	var eventsMu sync.Mutex
	var events []string
	record := func(event string) {
		eventsMu.Lock()
		events = append(events, event)
		eventsMu.Unlock()
	}
	st.startFn = func(ctx context.Context, port int) (daemonPairingSnapshot, error) {
		n := starts.Add(1)
		if n == 1 {
			record("start1")
			close(firstEntered)
			select {
			case <-releaseFirst:
			case <-ctx.Done():
				return daemonPairingSnapshot{}, ctx.Err()
			}
			return activePairSnapshot(oldPayload, 120000, 0), nil
		}
		record("start2")
		return activePairSnapshot(newPayload, 119000, 1), nil
	}
	st.stopFn = func(context.Context) error {
		record("stop")
		return nil
	}
	tt := newPairingTester(a)
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool {
		select {
		case <-firstEntered:
			return true
		default:
			return false
		}
	}, "first start in flight")
	a.closePairingPopover()
	a.openPairingPopover()
	release()
	waitUntil(tst, tt, func() bool {
		return st.open && !st.loading && st.qr != nil && st.qrPayload == newPayload && st.snap.PairedDevices == 1
	}, "new QR after stale start")
	if st.qrPayload == oldPayload {
		tst.Fatal("stale start callback overwrote the new QR")
	}
	eventsMu.Lock()
	order := strings.Join(events, ">")
	eventsMu.Unlock()
	if order != "start1>stop>start2" {
		tst.Fatalf("RPC order = %q, want start1>stop>start2", order)
	}
	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, oldPayload) || strings.Contains(joined, newPayload) {
		tst.Fatalf("QR payload leaked into rendered text: %q", joined)
	}
}

func TestPairingStaleRefreshDoesNotOverwriteNewQR(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	oldPayload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	newPayload := testPairPayload("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB")
	refreshEntered := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseRefresh) }) }
	tst.Cleanup(release)
	var starts atomic.Int32
	var eventsMu sync.Mutex
	var events []string
	record := func(event string) {
		eventsMu.Lock()
		events = append(events, event)
		eventsMu.Unlock()
	}
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		n := starts.Add(1)
		record(fmt.Sprintf("start%d", n))
		if n == 1 {
			return activePairSnapshot(oldPayload, 120000, 0), nil
		}
		return activePairSnapshot(newPayload, 119000, 0), nil
	}
	st.refreshFn = func(ctx context.Context) (daemonPairingSnapshot, error) {
		record("refresh")
		close(refreshEntered)
		select {
		case <-releaseRefresh:
		case <-ctx.Done():
			return daemonPairingSnapshot{}, ctx.Err()
		}
		return activePairSnapshot(oldPayload, 120000, 0), nil
	}
	st.stopFn = func(context.Context) error {
		record("stop")
		return nil
	}
	tt := newPairingTester(a)
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qrPayload == oldPayload }, "initial QR")
	if err := tt.Click(t("刷新二维码", "Refresh QR")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool {
		select {
		case <-refreshEntered:
			return true
		default:
			return false
		}
	}, "refresh in flight")
	if st.qr != nil || st.qrPayload != "" {
		tst.Fatal("refresh must clear the old QR while in flight")
	}
	a.closePairingPopover()
	a.openPairingPopover()
	release()
	waitUntil(tst, tt, func() bool {
		return st.open && !st.loading && st.qrPayload == newPayload && st.qr != nil
	}, "new QR after stale refresh")
	if st.qrPayload == oldPayload {
		tst.Fatal("stale refresh callback overwrote the new QR")
	}
	eventsMu.Lock()
	order := strings.Join(events, ">")
	eventsMu.Unlock()
	if order != "start1>refresh>stop>start2" {
		tst.Fatalf("RPC order = %q, want start1>refresh>stop>start2", order)
	}
}

func TestPairingPopoverPollingTransitions(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = 15 * time.Millisecond
	payload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	var phase atomic.Int32
	var snapshots atomic.Int32
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return activePairSnapshot(payload, 5000, 0), nil
	}
	st.snapshotFn = func(context.Context) (daemonPairingSnapshot, error) {
		snapshots.Add(1)
		switch phase.Load() {
		case 0:
			return activePairSnapshot(payload, 4000, 1), nil
		case 1:
			return daemonPairingSnapshot{State: "expired", Running: true, Endpoint: "100.64.10.20:8787"}, nil
		case 2:
			return daemonPairingSnapshot{State: "paired", Running: true, Endpoint: "100.64.10.20:8787", PairedDevices: 2}, nil
		default:
			return daemonPairingSnapshot{State: "empty", Running: false}, nil
		}
	}
	tt := newPairingTester(a)
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return snapshots.Load() >= 1 && st.snap.PairedDevices == 1 && st.qr != nil }, "active snapshot poll")
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("有效期剩余", "Expires in")) {
		tst.Fatalf("active countdown missing: %q", joined)
	}

	phase.Store(1)
	waitUntil(tst, tt, func() bool { return st.snap.State == "expired" && st.qr == nil && st.qrPayload == "" }, "expired snapshot")
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("二维码已过期", "QR code expired")) {
		tst.Fatalf("expired copy missing: %q", joined)
	}
	if st.snap.Payload != "" {
		tst.Fatal("expired snapshot must not carry a payload")
	}

	phase.Store(2)
	waitUntil(tst, tt, func() bool { return st.snap.State == "paired" && st.snap.PairedDevices == 2 }, "paired snapshot")
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("已配对", "Paired")) || !strings.Contains(joined, "100.64.10.20:8787") {
		tst.Fatalf("paired copy/endpoint missing: %q", joined)
	}

	phase.Store(3)
	waitUntil(tst, tt, func() bool { return !st.snap.Running && st.snap.Endpoint == "" && st.qr == nil }, "stopped snapshot")
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("配对服务未启动", "Pairing stopped")) {
		tst.Fatalf("stopped copy missing: %q", joined)
	}
}

func TestPairingPopoverPortValidationAndApply(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	payloadA := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	payloadB := testPairPayload("CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	var portsMu sync.Mutex
	var ports []int
	st.startFn = func(_ context.Context, port int) (daemonPairingSnapshot, error) {
		portsMu.Lock()
		ports = append(ports, port)
		n := len(ports)
		portsMu.Unlock()
		payload := payloadA
		if n > 1 {
			payload = payloadB
		}
		return activePairSnapshot(payload, 120000, 0), nil
	}
	tt := newPairingTester(a)
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qrPayload == payloadA }, "initial default-port QR")

	portsMu.Lock()
	gotPorts := append([]int(nil), ports...)
	portsMu.Unlock()
	if len(gotPorts) != 1 || gotPorts[0] != 8787 {
		tst.Fatalf("initial start ports = %v, want [8787]", gotPorts)
	}

	scrollToPort := func() {
		tt.Scroll(ui.Point{X: 640, Y: 620}, 0, 600)
		tt.Frame()
	}
	for _, bad := range []string{"0", "70000"} {
		scrollToPort()
		clickTesterTextField(tst, tt, "8787")
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type(bad)
		tt.Frame()
		if err := tt.Click(t("应用", "Apply")); err != nil {
			tst.Fatalf("click apply for %q: %v", bad, err)
		}
		waitUntil(tst, tt, func() bool { return st.portErr != "" }, "invalid port error")
		tt.Frame()
		if !strings.Contains(strings.Join(tt.Texts(), "\n"), t("端口需为 1–65535 之间的整数", "Port must be an integer between 1 and 65535")) {
			tst.Fatalf("invalid port %q did not show the localized error: %q", bad, tt.Texts())
		}
		portsMu.Lock()
		n := len(ports)
		portsMu.Unlock()
		if n != 1 {
			tst.Fatalf("invalid port %q triggered start RPC (ports=%d)", bad, n)
		}
	}

	scrollToPort()
	clickTesterTextField(tst, tt, "8787")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("9123")
	tt.Frame()
	if err := tt.Click(t("应用", "Apply")); err != nil {
		tst.Fatalf("click apply for valid port: %v", err)
	}
	waitUntil(tst, tt, func() bool {
		return st.port == 9123 && !st.loading && st.portErr == "" && st.qrPayload == payloadB && st.qr != nil
	}, "QR regenerated on new port")
	portsMu.Lock()
	gotPorts = append([]int(nil), ports...)
	portsMu.Unlock()
	if len(gotPorts) != 2 || gotPorts[0] != 8787 || gotPorts[1] != 9123 {
		tst.Fatalf("start ports = %v, want [8787 9123]", gotPorts)
	}
	values := loadTestSettings(tst)
	if got := settingsInt(values, 0, "pairing", "port"); got != 9123 {
		tst.Fatalf("persisted pairing.port = %d, want 9123", got)
	}
	raw, err := json.Marshal(values)
	if err != nil {
		tst.Fatal(err)
	}
	for _, forbidden := range []string{payloadA, payloadB, "codebay.chat.pair", "100.64.10.20", "token"} {
		if strings.Contains(string(raw), forbidden) {
			tst.Fatalf("settings leaked pairing secret %q: %s", forbidden, raw)
		}
	}
}

func TestPairingRefreshFallsBackToStart(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	payloadA := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	payloadB := testPairPayload("CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	var starts atomic.Int32
	var refreshes atomic.Int32
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		if starts.Add(1) == 1 {
			return activePairSnapshot(payloadA, 120000, 0), nil
		}
		return activePairSnapshot(payloadB, 119000, 0), nil
	}
	st.refreshFn = func(context.Context) (daemonPairingSnapshot, error) {
		refreshes.Add(1)
		return daemonPairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidRequest, "pairing not running")
	}
	tt := newPairingTester(a)
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qrPayload == payloadA }, "initial QR")
	if err := tt.Click(t("刷新二维码", "Refresh QR")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool {
		return !st.refreshing && !st.loading && st.errMsg == "" && st.qrPayload == payloadB && st.qr != nil
	}, "refresh fallback to start")
	if refreshes.Load() != 1 || starts.Load() != 2 {
		tst.Fatalf("refresh=%d starts=%d, want 1 and 2", refreshes.Load(), starts.Load())
	}
}

func TestPairingPopoverSanitizesStartError(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	payload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return daemonPairingSnapshot{}, protocol.Errorf(protocol.CodeInternal, "secret payload=%s /opt/example/code token=abc", payload)
	}
	tt := newPairingTester(a)
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.errMsg != "" }, "start error")
	tt.Frame()
	if st.qr != nil || st.qrPayload != "" {
		tst.Fatal("failed start must not show a QR")
	}
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("配对服务暂时不可用，请检查所选线路与端口", "Pairing unavailable. Check the selected route and port.")) {
		tst.Fatalf("localized error missing: %q", joined)
	}
	for _, forbidden := range []string{"secret", payload, "/opt/example", "token=abc"} {
		if strings.Contains(joined, forbidden) {
			tst.Fatalf("error banner leaked %q: %q", forbidden, joined)
		}
	}
}

func TestPairingQuitStopsAndWaitsForStop(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	payload := testPairPayload("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return activePairSnapshot(payload, 120000, 0), nil
	}
	var stops atomic.Int32
	st.stopFn = func(context.Context) error {
		stops.Add(1)
		return nil
	}
	tt := newPairingTester(a)
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.qr != nil }, "pairing active")
	var quits atomic.Int32
	a.quitApp = func() {
		if stops.Load() < 1 {
			tst.Errorf("stop RPC must complete before the quit hook; stops=%d", stops.Load())
		}
		quits.Add(1)
	}
	a.requestAppQuit()
	if quits.Load() != 1 {
		tst.Fatalf("quit hook calls = %d, want 1", quits.Load())
	}
	if stops.Load() != 1 {
		tst.Fatalf("stop calls at quit = %d, want 1", stops.Load())
	}
	if st.open || st.qr != nil || st.qrPayload != "" || st.snap.Payload != "" {
		tst.Fatalf("quit left pairing state behind: %+v", st)
	}

	never := newPairingTestApp(tst)
	never.quitApp = func() {}
	never.requestAppQuit()
	if never.pairingUI != nil {
		tst.Fatal("quitting an app that never opened pairing must not create pairing state")
	}
}

func TestPairingPopoverUnpairDevice(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return daemonPairingSnapshot{Running: true, State: "paired", PairedDevices: 1, Devices: []chatbridge.PairedDevice{{ID: "device", Peer: "100.64.0.10", PairedAt: time.Now(), LastSeen: time.Now()}}}, nil
	}
	st.stopFn = func(context.Context) error { return nil }
	st.unpairFn = func(_ context.Context, id string) (daemonPairingSnapshot, error) {
		if id != "device" {
			return daemonPairingSnapshot{}, errors.New("wrong device")
		}
		return daemonPairingSnapshot{State: "revoked", Running: true}, nil
	}
	tt := newPairingTester(a)
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
	}
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.snap.PairedDevices == 1 }, "paired device")
	tt.Frame()
	click(t("取消配对", "Unpair"))
	tt.Frame()
	click(t("取消", "Cancel"))
	tt.Frame()
	if st.snap.PairedDevices != 1 || st.confirmID != "" {
		tst.Fatal("cancel removed device")
	}
	click(t("取消配对", "Unpair"))
	tt.Frame()
	click(t("确认解除", "Confirm"))
	waitUntil(tst, tt, func() bool { return st.snap.PairedDevices == 0 && st.removingID == "" }, "unpaired device")
}

func TestPairingWindowResumeWithoutPopover(t *testing.T) {
	a := newPairingTestApp(t)
	server := &pairingRPCServer{reply: func(string, map[string]any) (any, error) { return struct{}{}, nil }}
	a.daemonSocket = testSocket(t)
	listener, err := ipc.Listen(a.daemonSocket, server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	a.resumePhonePairing(a.daemonSocket)
	a.stopPairingForQuit()
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.calls) != 2 || server.calls[0].method != protocol.MethodChatPairResume || server.calls[1].method != pairingMethodStop {
		t.Fatal("expected resume followed by stop without requesting a QR code")
	}
}

func TestPairingPopoverGroupsSamePeerAndUnpairsOne(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	now := time.Now()
	first := chatbridge.PairedDevice{ID: "deviceaa-1111-2222", Peer: "100.64.0.10", PairedAt: now.Add(-time.Hour), LastSeen: now.Add(-2 * time.Minute)}
	second := chatbridge.PairedDevice{ID: "devicebb-3333-4444", Peer: "100.64.0.10", PairedAt: now.Add(-30 * time.Minute), LastSeen: now.Add(-time.Minute)}
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return daemonPairingSnapshot{Running: true, State: "paired", PairedDevices: 2, Devices: []chatbridge.PairedDevice{first, second}}, nil
	}
	st.stopFn = func(context.Context) error { return nil }
	var unpairedID string
	st.unpairFn = func(_ context.Context, id string) (daemonPairingSnapshot, error) {
		unpairedID = id
		remaining := second
		if id == second.ID {
			remaining = first
		}
		return daemonPairingSnapshot{Running: true, State: "paired", PairedDevices: 1, Devices: []chatbridge.PairedDevice{remaining}}, nil
	}
	tt := newPairingTester(a)
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
	}
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && st.snap.PairedDevices == 2 }, "paired devices")
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, "100.64.0.10 · 2") || strings.Contains(joined, "deviceaa") {
		tst.Fatalf("duplicate peer was not collapsed into a group: %q", joined)
	}
	click(t("展开", "Show"))
	tt.Frame()
	joined = strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, t("设备 ", "Device ")+"deviceaa") || !strings.Contains(joined, t("设备 ", "Device ")+"devicebb") {
		tst.Fatalf("expanded group did not show short device ids: %q", joined)
	}
	if strings.Contains(joined, first.ID) {
		tst.Fatalf("full device id should only be a tooltip: %q", joined)
	}
	click(t("取消配对", "Unpair"))
	tt.Frame()
	if st.confirmID != first.ID {
		tst.Fatalf("confirm target = %q, want %q", st.confirmID, first.ID)
	}
	click(t("确认解除", "Confirm"))
	waitUntil(tst, tt, func() bool { return st.snap.PairedDevices == 1 && st.removingID == "" }, "one device remaining")
	if unpairedID != first.ID {
		tst.Fatalf("unpaired id = %q, want %q", unpairedID, first.ID)
	}
	if len(st.snap.Devices) != 1 || st.snap.Devices[0].ID != second.ID {
		tst.Fatalf("remaining devices = %+v", st.snap.Devices)
	}
}

func TestPairingScopeKey(t *testing.T) {
	a := new(App)
	st := a.pairingState()
	st.open = true
	st.snap.Devices = []chatbridge.PairedDevice{{ID: "phone", ScopeRev: 1}}
	before := a.pairingPopoverKey()
	st.snap.Devices[0].ScopeRev++
	if before == a.pairingPopoverKey() {
		t.Fatal("permission changes must refresh the device row")
	}
}

func TestPairingPermissionsRPC(tst *testing.T) {
	a := newPairingTestApp(tst)
	a.daemonSocket = testSocket(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return daemonPairingSnapshot{Running: true, State: "paired", PairedDevices: 1, Devices: []chatbridge.PairedDevice{{ID: "phone", Peer: "phone", ScopeRev: 1}}}, nil
	}
	st.stopFn = func(context.Context) error { return nil }
	server := &pairingRPCServer{reply: func(method string, args map[string]any) (any, error) {
		if args["device_id"] != "phone" {
			return nil, errors.New("wrong device")
		}
		if method == protocol.MethodChatPairScopesGet {
			return map[string]any{"scopes": []string{"chat:read"}, "scope_rev": 2}, nil
		}
		if method == protocol.MethodChatPairScopesSet && fmt.Sprint(args["scopes"]) == "[]" {
			return map[string]any{"scope_rev": 3, "scopes": []string{}}, nil
		}
		return nil, errors.New("unexpected request")
	}}
	ln, err := ipc.Listen(a.daemonSocket, server)
	if err != nil {
		tst.Fatal(err)
	}
	defer ln.Close()
	tt := newPairingTester(a)
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
	}
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && len(st.snap.Devices) == 1 }, "paired")
	click(t("权限", "Permissions"))
	waitUntil(tst, tt, func() bool { return st.snap.Devices[0].HasScope("chat:read") }, "grants")
	click(t("撤销全部权限", "Revoke all permissions"))
	waitUntil(tst, tt, func() bool { return st.snap.Devices[0].ScopeRev == 3 && len(st.snap.Devices[0].Scopes) == 0 }, "revoke")
}

func TestPairingScopesConflictReload(tst *testing.T) {
	a := newPairingTestApp(tst)
	a.daemonSocket = testSocket(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
		return daemonPairingSnapshot{Running: true, State: "paired", PairedDevices: 1, Devices: []chatbridge.PairedDevice{{ID: "phone", Peer: "phone", ScopeRev: 1}}}, nil
	}
	st.stopFn = func(context.Context) error { return nil }
	server := &pairingRPCServer{reply: func(method string, args map[string]any) (any, error) {
		if method == protocol.MethodChatPairScopesSet {
			return nil, protocol.Errorf(protocol.CodeConflict, "changed")
		}
		if method == protocol.MethodChatPairScopesGet {
			return map[string]any{"scope_rev": 5, "scopes": []string{"chat:read"}}, nil
		}
		return nil, errors.New("unexpected call")
	}}
	ln, err := ipc.Listen(a.daemonSocket, server)
	if err != nil {
		tst.Fatal(err)
	}
	defer ln.Close()
	tt := newPairingTester(a)
	st.scopeID, st.scopeBusy = "stale", "stale"
	a.openPairingPopover()
	waitUntil(tst, tt, func() bool { return st.open && !st.loading && len(st.snap.Devices) == 1 }, "open")
	if st.scopeID != "" || st.scopeBusy != "" {
		tst.Fatal("stale permissions on open")
	}
	st.scopeID = "phone"
	a.pairingScopes(st, "phone", []string{}, 1)
	waitUntil(tst, tt, func() bool { return st.scopeBusy == "" }, "conflict")
	if st.scopeID != "phone" || st.removeErr == "" || st.snap.Devices[0].ScopeRev != 5 {
		tst.Fatal("conflict did not reload grants")
	}
	before := a.pairingPopoverKey()
	st.snap.Devices[0].Scopes = nil
	if before == a.pairingPopoverKey() {
		tst.Fatal("grants absent from key")
	}
	a.closePairingPopover()
	if st.scopeID != "" || st.scopeBusy != "" {
		tst.Fatal("stale permissions on close")
	}
}

func TestSettingsPairingOwnsExplicitInviteAndReadOnlyManagement(tst *testing.T) {
	a := newPairingTestApp(tst)
	st := a.pairingState()
	st.pollInterval = time.Hour
	var starts, stops, reads atomic.Int32
	snapshot := activePairSnapshot(testPairPayload("fixture"), 120000, 1)
	snapshot.Devices = []chatbridge.PairedDevice{{ID: "fixture-phone", Peer: "Fixture phone"}}
	st.snapshotFn = func(context.Context) (daemonPairingSnapshot, error) { reads.Add(1); return snapshot, nil }
	st.startFn = func(context.Context, int) (daemonPairingSnapshot, error) { starts.Add(1); return snapshot, nil }
	st.stopFn = func(context.Context) error { stops.Add(1); return nil }
	a.openSettingsPage("pairing")
	tt := ui.NewTester(a.SettingsViewForRender(), 1060, 720)
	tt.Frame()
	waitUntil(tst, tt, func() bool { return tt.HasText("Fixture phone") }, "overview reads devices")
	if starts.Load() != 0 || st.open {
		tst.Fatal("overview created a pairing invitation")
	}
	if err := tt.Click(t("权限与解除配对", "Permissions & unpair")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return st.settingsOwner && st.open && !st.loading }, "settings management opened")
	if starts.Load() != 0 || st.inviteRequested || st.qr != nil || st.snap.Code != "" || st.snap.Payload != "" {
		tst.Fatal("management opened or exposed an invitation")
	}
	if !a.settingsOpen || !tt.HasText(t("尚未生成邀请", "No invitation generated")) {
		tst.Fatalf("management not rendered in settings: %v", tt.Texts())
	}
	a.closeSettingsPairingPopover()
	tt.Frame()
	if stops.Load() != 0 {
		tst.Fatal("read-only close revoked existing pairing")
	}
	if err := tt.Click(t("打开配对 · 生成二维码", "Open pairing · Generate QR")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return starts.Load() == 1 && st.settingsOwner && st.open && st.qr != nil }, "explicit invite rendered in settings")
	main := ui.NewTester(func() { a.pairingPopover() }, 1060, 720)
	main.Frame()
	if main.HasText(t("复制配对链接", "Copy pairing link")) {
		tst.Fatal("duplicate pairing controller on main window")
	}
	a.closeSettings()
	tt.Frame()
	waitUntil(tst, tt, func() bool { return stops.Load() == 1 && !st.open }, "settings close revoked invite")
	if st.qr != nil || st.invite != "" || st.snap.Payload != "" {
		tst.Fatal("closing settings retained an invite")
	}
}
