package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo/ui"
)

func TestSettingsDaemonOperationsInline(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.palette = Light()
	a.setSettingsValues(map[string]any{})
	a.settingsOpen = true
	st := a.daemonState()
	st.snap = daemonSnapshot{Probed: true, Running: true, TerminalSessions: 2}
	var calls, starts, logs atomic.Int32
	st.restartFn = func(_ context.Context, startOnly bool) (daemonSnapshot, error) {
		calls.Add(1)
		if startOnly {
			starts.Add(1)
		}
		return daemonSnapshot{Probed: true, Running: true}, nil
	}
	st.openLogFn = func(string) { logs.Add(1) }
	st.probeFn = func(context.Context) daemonSnapshot { return daemonSnapshot{Probed: true, Running: false} }
	a.navigateSettingsPage(settingsPageIndex("daemon"))
	tt := ui.NewTester(a.settingsWindowView, 1060, 900)
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	tt.Frame()
	click(t("重启 Daemon", "Restart daemon"))
	if !st.confirmRestart || !tt.HasText(t("确认重启", "Confirm restart")) || calls.Load() != 0 || st.open || !a.settingsOpen {
		tst.Fatal("restart confirmation must stay inline and not run prematurely")
	}
	click(t("取消", "Cancel"))
	if st.confirmRestart || calls.Load() != 0 {
		tst.Fatal("cancel restarted service")
	}
	click(t("重启 Daemon", "Restart daemon"))
	a.navigateSettingsPage(settingsPageIndex("inbox"))
	tt.Frame()
	a.navigateSettingsPage(settingsPageIndex("daemon"))
	tt.Frame()
	if st.confirmRestart || calls.Load() != 0 {
		tst.Fatal("confirmation must not survive navigation")
	}
	click(t("重启 Daemon", "Restart daemon"))
	click(t("确认重启", "Confirm restart"))
	waitUntil(tst, tt, func() bool {
		return !st.restarting && calls.Load() == 1 && tt.HasText(t("后台服务已重启", "Daemon restarted"))
	}, "confirmed inline restart")
	click(t("查看日志", "View logs"))
	if logs.Load() != 1 {
		tst.Fatal("log action did not use existing handler")
	}
	click(t("刷新状态", "Refresh status"))
	waitUntil(tst, tt, func() bool { return tt.HasText(t("启动 Daemon", "Start daemon")) }, "refresh stopped state")
	click(t("启动 Daemon", "Start daemon"))
	waitUntil(tst, tt, func() bool {
		return !st.restarting && starts.Load() == 1 && tt.HasText(t("后台服务已启动", "Daemon started"))
	}, "inline service start")
	if st.open || !a.settingsOpen || calls.Load() != 2 {
		tst.Fatal("daemon operation escaped settings")
	}
}

func TestSettingsMeshOperationsInline(tst *testing.T) {
	settingsTestHome(tst)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	wireTestRPC(tst, a)
	if err := a.addMachine("fixture-mesh"); err != nil {
		tst.Fatal(err)
	}
	underlying := a.rpcFunc()
	var topologyReads, mutations atomic.Int32
	a.SetLocalRPC(func(ctx context.Context, method string, params, out any) error {
		switch method {
		case protocol.MethodMeshTopology:
			topologyReads.Add(1)
			*out.(*protocol.MeshTopology) = protocol.MeshTopology{Active: true, Nodes: []protocol.MeshTopologyNode{{Local: true, Slot: 1, State: "online"}, {Host: "fixture-mesh", Slot: 2, State: "online"}}}
			return nil
		case protocol.MethodSettingsPatch:
			mutations.Add(1)
		}
		return underlying(ctx, method, params, out)
	})
	a.settingsOpen = true
	a.navigateSettingsPage(settingsPageIndex("mesh"))
	tt := ui.NewTester(a.settingsWindowView, 1060, 1200)
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	tt.Frame()
	waitUntil(tst, tt, func() bool {
		return tt.HasText(t("组网拓扑", "Mesh topology")) && tt.HasText(t("加入组网", "Join mesh"))
	}, "inline mesh topology")
	if mutations.Load() != 0 || a.uiSt().machineMeshPage {
		tst.Fatal("opening settings elected a host or opened projects")
	}
	click(t("加入组网", "Join mesh"))
	waitUntil(tst, tt, func() bool {
		return a.meshRequested("fixture-mesh") && topologyReads.Load() >= 2 && !a.uiSt().meshTopologyBusy && tt.HasText(t("退出组网", "Leave mesh"))
	}, "inline join and refreshed topology")
	click(t("退出组网", "Leave mesh"))
	if !tt.HasText(t("确认退出", "Confirm leave")) || a.uiSt().meshRemoveOpen || mutations.Load() != 1 {
		tst.Fatal("leave confirmation must be isolated in Settings")
	}
	click(t("取消", "Cancel"))
	if !a.meshRequested("fixture-mesh") || mutations.Load() != 1 {
		tst.Fatal("cancel actually removed node")
	}
	click(t("退出组网", "Leave mesh"))
	a.navigateSettingsPage(settingsPageIndex("inbox"))
	tt.Frame()
	a.navigateSettingsPage(settingsPageIndex("mesh"))
	tt.Frame()
	if tt.HasText(t("确认退出", "Confirm leave")) || mutations.Load() != 1 {
		tst.Fatal("leave confirmation survived navigation")
	}
	click(t("退出组网", "Leave mesh"))
	click(t("确认退出", "Confirm leave"))
	waitUntil(tst, tt, func() bool {
		return !a.meshRequested("fixture-mesh") && topologyReads.Load() >= 3 && !a.uiSt().meshTopologyBusy
	}, "inline leave and refreshed topology")
	if mutations.Load() != 2 || a.uiSt().machineMeshPage || !a.settingsOpen {
		tst.Fatal("mesh operation escaped settings")
	}
}
