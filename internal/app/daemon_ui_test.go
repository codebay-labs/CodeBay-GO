package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	codebay "github.com/codebay-labs/codebay-go"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func waitUntil(tst *testing.T, tt *ui.Tester, cond func() bool, desc string) {
	tst.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	tst.Fatalf("timed out waiting for %s", desc)
}

func TestDaemonPopoverRendersRunningVersionAndRemoteHosts(tst *testing.T) {
	if Chrome("daemon-badge") == nil {
		tst.Fatal("expected embedded daemon-badge.svg icon to parse")
	}
	a := New()
	a.palette = Light()
	st := a.daemonState()
	probed := make(chan struct{}, 1)
	st.probeFn = func(context.Context) daemonSnapshot {
		select {
		case probed <- struct{}{}:
		default:
		}
		return daemonSnapshot{
			Probed:           true,
			Running:          true,
			Socket:           paths.DaemonSocket(),
			DaemonVersion:    codebay.Version,
			AppVersion:       codebay.Version,
			DaemonBuild:      "1111222233334444",
			AppBuild:         "1111222233334444",
			PID:              4242,
			StartedAt:        time.Now().Add(-95 * time.Minute).Unix(),
			TerminalSessions: 2,
			AgentSessions:    1,
			ChannelRunning:   3,
			RemoteHosts: []daemonRemoteHostStatus{
				{Host: "devbox", Connected: true},
				{Host: "orb", Connected: false, Reconnecting: true},
				{Host: "staging", Connected: false, Error: "ssh handshake failed"},
			},
			UpdatedAt: time.Now().Unix(),
		}
	}

	tt := ui.NewTester(func() {
		ui.Shortcut(0, ui.KeyEscape, func() {
			if a.daemonUI != nil && a.daemonUI.open {
				a.daemonUI.open = false
				a.daemonUI.confirmRestart = false
			}
		})
		a.activityRail()
		a.daemonPopover()
	}, 1280, 820)
	tt.Frame()

	// The rail now reveals the canonical Settings page, while this test
	// directly exercises the still-available controller and its details.
	if err := tt.Click(t("后台服务", "Daemon")); err != nil {
		tst.Fatal(err)
	}
	if !a.settingsOpen || a.settingsPage != settingsPageIndex("daemon") || st.open {
		tst.Fatal("daemon shortcut did not reveal settings")
	}
	a.closeSettings()
	a.toggleDaemonPopover()
	select {
	case <-probed:
	case <-time.After(3 * time.Second):
		tst.Fatal("daemon probe did not complete")
	}
	waitUntil(tst, tt, func() bool { return !st.loading && st.snap.Probed }, "daemon probe completion")
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		t("后台服务", "Daemon"),
		t("运行中", "Running"),
		"v" + codebay.Version,
		"4242",
		t("版本一致", "Up to date"),
		"1 / 3",
		"devbox",
		"orb",
		t("重连中…", "Reconnecting…"),
		"staging",
		t("远端服务连接验证失败，请查看连接日志。", "Remote service handshake failed; check the connection log."),
	} {
		if !strings.Contains(joined, want) {
			tst.Errorf("daemon popover missing %q; texts = %q", want, joined)
		}
	}

	if tt.HasText("Socket") {
		tst.Fatal("service details should start collapsed")
	}
	if err := tt.Click(t("服务详情", "Service details")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Socket") || !strings.Contains(strings.Join(tt.Texts(), " "), "11112222") {
		tst.Fatal("service details did not expand")
	}
	// Pressing Escape closes the popover.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.open {
		tst.Fatal("expected Escape to close daemon popover")
	}
}

func TestDaemonPopoverStaleVersionAndActiveRestartConfirmation(tst *testing.T) {
	a := New()
	a.palette = Light()
	st := a.daemonState()
	st.open = true
	st.snap = daemonSnapshot{
		Probed:           true,
		Running:          true,
		Socket:           paths.DaemonSocket(),
		DaemonVersion:    "2.6.0",
		AppVersion:       codebay.Version,
		DaemonBuild:      "aaaa0000bbbb1111",
		AppBuild:         "cccc2222dddd3333",
		NeedsRestart:     true,
		StaleReason:      t("二进制版本与应用不一致，建议重启", "Binary differs from app; restart recommended"),
		CanShutdown:      true,
		PID:              1001,
		TerminalSessions: 2,
		AgentSessions:    1,
		UpdatedAt:        time.Now().Unix(),
	}

	called := 0
	var gotStartOnly bool
	restarted := make(chan struct{}, 1)
	st.restartFn = func(_ context.Context, startOnly bool) (daemonSnapshot, error) {
		called++
		gotStartOnly = startOnly
		defer func() {
			select {
			case restarted <- struct{}{}:
			default:
			}
		}()
		return daemonSnapshot{
			Probed:        true,
			Running:       true,
			Socket:        paths.DaemonSocket(),
			DaemonVersion: codebay.Version,
			AppVersion:    codebay.Version,
			DaemonBuild:   "cccc2222dddd3333",
			AppBuild:      "cccc2222dddd3333",
			PID:           2002,
			CanShutdown:   true,
			UpdatedAt:     time.Now().Unix(),
		}, nil
	}

	tt := ui.NewTester(func() {
		a.daemonPopover()
	}, 1280, 820)
	tt.Frame()

	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, t("需重启升级", "Restart needed")) {
		tst.Fatalf("expected stale status pill; texts = %q", texts)
	}

	// First click enters inline confirmation because active sessions exist.
	tt.Click(t("重启 Daemon", "Restart daemon"))
	tt.Frame()
	if called != 0 {
		tst.Fatalf("restartFn called %d times before confirmation, want 0", called)
	}
	if !st.confirmRestart {
		tst.Fatal("expected confirmRestart to be true when active sessions exist")
	}

	// Confirming triggers restartFn with startOnly=false.
	tt.Click(t("确认重启", "Confirm restart"))
	<-restarted
	waitUntil(tst, tt, func() bool { return !st.restarting && st.snap.PID == 2002 }, "daemon restart completion")
	tt.Frame()

	if called != 1 || gotStartOnly {
		tst.Fatalf("restartFn called=%d startOnly=%v, want 1 and false", called, gotStartOnly)
	}
	after := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(after, t("后台服务已重启", "Daemon restarted")) {
		tst.Fatalf("expected restarted banner; texts = %q", after)
	}
	if !strings.Contains(after, "2002") {
		tst.Fatalf("expected updated PID 2002; texts = %q", after)
	}
}

func TestDaemonPopoverOfflineStartAction(tst *testing.T) {
	a := New()
	a.palette = Light()
	st := a.daemonState()
	st.open = true
	st.snap = daemonSnapshot{
		Probed:     true,
		Running:    false,
		Socket:     paths.DaemonSocket(),
		AppVersion: codebay.Version,
		UpdatedAt:  time.Now().Unix(),
	}

	started := make(chan bool, 1)
	st.restartFn = func(_ context.Context, startOnly bool) (daemonSnapshot, error) {
		started <- startOnly
		return daemonSnapshot{
			Probed:        true,
			Running:       true,
			Socket:        paths.DaemonSocket(),
			DaemonVersion: codebay.Version,
			AppVersion:    codebay.Version,
			PID:           3003,
			CanShutdown:   true,
			UpdatedAt:     time.Now().Unix(),
		}, nil
	}

	tt := ui.NewTester(func() {
		a.daemonPopover()
	}, 1280, 820)
	tt.Frame()

	tt.Click(t("启动 Daemon", "Start daemon"))
	gotStartOnly := <-started
	waitUntil(tst, tt, func() bool { return !st.restarting && st.snap.Running }, "daemon start completion")
	tt.Frame()

	if !gotStartOnly {
		tst.Fatal("expected startOnly=true when starting offline daemon")
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), t("后台服务已启动", "Daemon started")) {
		tst.Fatalf("expected started banner; texts = %q", strings.Join(tt.Texts(), "\n"))
	}
}

func TestDaemonAndQuotaPopoversMutuallyExclusive(tst *testing.T) {
	a := New()
	a.palette = Light()
	a.daemonState().probeFn = func(context.Context) daemonSnapshot {
		return daemonSnapshot{Probed: true, Running: true, DaemonVersion: codebay.Version, AppVersion: codebay.Version}
	}
	// Pre-populate quota cache so toggleQuotaPopover does not trigger live network/CLI scans.
	qs := a.quotaState()
	qs.loading[""] = true

	tt := ui.NewTester(func() {
		a.activityRail()
		a.daemonPopover()
		a.quotaPopover()
	}, 1280, 820)
	tt.Frame()

	a.toggleDaemonPopover()
	waitUntil(tst, tt, func() bool { return !a.daemonState().loading }, "daemon probe")
	if !a.daemonState().open {
		tst.Fatal("expected daemon popover open")
	}

	a.toggleQuotaPopover()
	if !a.quotaState().open {
		tst.Fatal("expected quota popover open")
	}
	if a.daemonState().open {
		tst.Fatal("expected opening quota popover to close daemon popover")
	}

	a.toggleDaemonPopover()
	waitUntil(tst, tt, func() bool { return !a.daemonState().loading }, "daemon re-probe")
	if a.quotaState().open {
		tst.Fatal("expected opening daemon popover to close quota popover")
	}
	if !a.daemonState().open {
		tst.Fatal("expected daemon popover open again")
	}
}

func TestEvaluateDaemonStale(tst *testing.T) {
	fullMethods := append(append([]string(nil), localRequiredMethods...), protocol.MethodChannelsList, protocol.MethodChannelsRemoteStatus)
	fullMethods = append(fullMethods, channelDeliverableMethods...)
	defaultSock := paths.DaemonSocket()

	cases := []struct {
		name       string
		desc       protocol.DescribeResult
		appVersion string
		appBuild   string
		socket     string
		wantStale  bool
	}{
		{
			name:       "healthy match",
			desc:       protocol.DescribeResult{Version: "2.6.11", Build: "abc123", Methods: fullMethods},
			appVersion: "2.6.11",
			appBuild:   "abc123",
			socket:     defaultSock,
			wantStale:  false,
		},
		{
			name:       "build mismatch",
			desc:       protocol.DescribeResult{Version: "2.6.11", Build: "old999", Methods: fullMethods},
			appVersion: "2.6.11",
			appBuild:   "new111",
			socket:     defaultSock,
			wantStale:  true,
		},
		{
			name:       "version mismatch",
			desc:       protocol.DescribeResult{Version: "2.6.10", Build: "", Methods: fullMethods},
			appVersion: "2.6.11",
			appBuild:   "",
			socket:     defaultSock,
			wantStale:  true,
		},
		{
			name:       "missing methods",
			desc:       protocol.DescribeResult{Version: "2.6.11", Build: "abc123", Methods: []string{"describe"}},
			appVersion: "2.6.11",
			appBuild:   "abc123",
			socket:     defaultSock,
			wantStale:  true,
		},
		{
			name:       "fallback build socket",
			desc:       protocol.DescribeResult{Version: "2.6.11", Build: "abc123", Methods: fullMethods},
			appVersion: "2.6.11",
			appBuild:   "abc123",
			socket:     paths.BuildDaemonSocket(),
			wantStale:  true,
		},
	}

	for _, tc := range cases {
		tst.Run(tc.name, func(tst *testing.T) {
			got, reason := evaluateDaemonStale(tc.desc, tc.appVersion, tc.appBuild, tc.socket)
			if got != tc.wantStale {
				tst.Fatalf("evaluateDaemonStale() = (%v, %q), want %v", got, reason, tc.wantStale)
			}
		})
	}
}

func TestFormatDaemonUptime(tst *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	if got := formatDaemonUptime(0, now); got != "" {
		tst.Fatalf("zero startedAt got %q, want empty", got)
	}
	if got := formatDaemonUptime(now.Add(-20*time.Second).Unix(), now); got != t("<1 分钟", "<1m") {
		tst.Fatalf("20s got %q", got)
	}
	if got := formatDaemonUptime(now.Add(-15*time.Minute).Unix(), now); got == "" {
		tst.Fatal("15m got empty")
	}
	if got := formatDaemonUptime(now.Add(-3*time.Hour-20*time.Minute).Unix(), now); got == "" {
		tst.Fatal("3h20m got empty")
	}
	if got := formatDaemonUptime(now.Add(-26*time.Hour).Unix(), now); got == "" {
		tst.Fatal("26h got empty")
	}
}

func TestDaemonRailTracksSSHRecovery(tst *testing.T) {
	a := New()
	a.palette = Dark()
	st := a.daemonState()
	st.snap = daemonSnapshot{Probed: true, Running: true, RemoteHosts: []daemonRemoteHostStatus{{Host: "vm121", Reconnecting: true}}}
	st.probeFn = func(context.Context) daemonSnapshot {
		return daemonSnapshot{Probed: true, Running: true, RemoteHosts: []daemonRemoteHostStatus{{Host: "vm121", Connected: true}}}
	}
	tt := ui.NewTester(func() { a.daemonRailButton(); a.daemonPopover() }, 520, 600)
	tt.Frame()
	if mark := a.daemonIndicator(); mark.glyph != "alert" || !strings.Contains(mark.tip, "0/1") {
		tst.Fatalf("reconnecting: %+v", mark)
	}
	tt.Advance(5 * time.Second)
	waitUntil(tst, tt, func() bool { return !st.loading && st.snap.connectedHosts() == 1 }, "remote recovery")
	if mark := a.daemonIndicator(); mark.glyph != "check" || !strings.Contains(mark.tip, "1/1") {
		tst.Fatalf("connected: %+v", mark)
	}
	a.agentDisconnected = true
	tt.Frame()
	if a.daemonIndicator().glyph != "x" {
		tst.Fatal("disconnected daemon still looks healthy")
	}
}

func TestMergeWindowRemoteHostsFiltersDisabledAndIncludesConnected(tst *testing.T) {
	a := New()
	a.settingsValues = map[string]any{
		disabledMachineHostsKey: []any{"cem"},
	}
	a.remotes = map[string]*remoteBackend{
		"vm121": {host: "vm121"},
	}
	got := a.mergeWindowRemoteHosts([]daemonRemoteHostStatus{
		{Host: "cem", Connected: false, Reconnecting: true, Error: "timeout"},
	})
	if len(got) != 1 || got[0].Host != "vm121" || !got[0].Connected {
		tst.Fatalf("expected only connected vm121, got %+v", got)
	}
}

// The management sheet uses the same title band and footer hierarchy as the
// group form, even when a lengthy remote-host list must scroll.
func TestDaemonPopoverResponsiveDialogFamily(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			settingsTestHome(tst)
			a := New()
			a.palette = PaletteFor("", dark)
			st := a.daemonState()
			st.open = true
			st.snap = daemonSnapshot{Probed: true, Running: true, PID: 1234, StartedAt: time.Now().Add(-time.Hour).Unix(),
				DaemonVersion: codebay.Version, AppVersion: codebay.Version, NeedsRestart: true, AgentSessions: 1,
				StaleReason: t("检测到版本更新", "Version update detected"), UpdatedAt: time.Now().Unix(),
				RemoteHosts: []daemonRemoteHostStatus{{Host: "dev-server", Connected: true}, {Host: "test-server", Connected: true}, {Host: "build-server", Reconnecting: true}, {Host: "review-server", Connected: true}}}
			tt := ui.NewTester(func() { a.daemonPopoverView(st) }, 1120, 760)
			tt.SetDark(dark)
			check := func(width, height float32) {
				tst.Helper()
				tt.Frame()
				tt.Advance(250 * time.Millisecond)
				tt.Frame()
				title, ok := tt.Find(t("后台服务", "Daemon"))
				closeR, closeOK := tt.Find(t("关闭", "Close"))
				footer, footerOK := tt.Find(t("重启 Daemon", "Restart daemon"))
				if !ok || !closeOK || !footerOK || closeR.X <= title.X ||
					closeR.Y > title.Y+30 || footer.Y+footer.H > height-12 ||
					footer.X+footer.W > width-12 || footer.Y <= title.Y {
					tst.Fatalf("dialog title or footer clipped: %v / %v / %v", title, closeR, footer)
				}
			}
			check(1120, 760)
			captureSoft9ReviewTest(tst, tt, "round17-daemon-"+themeLabel(dark))
			tt.Resize(600, 520)
			check(600, 520)
			captureSoft9ReviewTest(tst, tt, "round17-daemon-narrow-"+themeLabel(dark))
			if err := tt.Click(t("关闭", "Close")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if st.open {
				tst.Fatal("close control did not dismiss daemon dialog")
			}
		})
	}
}
