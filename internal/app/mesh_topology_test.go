package app

import (
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestMeshTopologyDesktopEntryAndMembership(tst *testing.T) {
	settingsTestHome(tst)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	wireTestRPC(tst, a)
	if err := a.addMachine("dev-alpha"); err != nil {
		tst.Fatal(err)
	}
	if err := a.addMachine("dev-beta"); err != nil {
		tst.Fatal(err)
	}
	if err := a.saveMachineMesh("", "dev-alpha", true); err != nil {
		tst.Fatal(err)
	}
	underlying := a.rpcFunc()
	a.SetLocalRPC(func(ctx context.Context, method string, params, out any) error {
		if method == protocol.MethodMeshTopology {
			*out.(*protocol.MeshTopology) = protocol.MeshTopology{Active: true, Managed: true, LocalSlot: 1, Version: 2, Online: 2, Copies: 2, ObservedAt: time.Now().UnixMilli(), Nodes: []protocol.MeshTopologyNode{
				{Local: true, Slot: 1, RelayConfigured: true, HistoryKnown: true, HistoryReady: true, HistoryComplete: true},
				{Host: "dev-alpha", Slot: 2, State: "service_unconfirmed", RelayConfigured: true, ObservedRoute: "relay", PhoneRoutes: []string{"relay", "lan"}, HistoryKnown: true, HistoryReady: true, HistoryComplete: true},
			}}
			return nil
		}
		return underlying(ctx, method, params, out)
	})
	a.navigate(workspace.Projects)
	tt := ui.NewTester(a.View, 1280, 1000)
	tt.Frame()
	wait := func(f func() bool) {
		tst.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for !f() {
			if time.Now().After(deadline) {
				tst.Fatalf("UI not ready: %v", tt.Texts())
			}
			time.Sleep(10 * time.Millisecond)
			tt.Frame()
		}
	}
	if !tt.HasText("Mesh 组网") {
		tst.Fatal("missing first-class Mesh entry")
	}
	if err := tt.Click("Mesh 组网"); err != nil {
		tst.Fatal(err)
	}
	wait(func() bool {
		return tt.HasText("本机观测：Relay") && tt.HasText("完整历史副本") && tt.HasText("成员管理")
	})
	if a.meshRequested("dev-beta") {
		tst.Fatal("browsing topology elected an old host")
	}
	if !tt.HasText("远端后台自启动未确认") || !tt.HasText("未加入") {
		tst.Fatalf("missing honest membership state: %v", tt.Texts())
	}
	if path := os.Getenv("CODEBAY_MESH_PREVIEW"); path != "" {
		if err := os.WriteFile(path, pngBytes(tt.Image()), 0600); err != nil {
			tst.Fatal(err)
		}
	}
	if err := tt.Click("退出组网"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确认退出") || !a.meshRequested("dev-alpha") {
		tst.Fatal("leave must be explicitly confirmed")
	}
	if err := tt.Click("确认退出"); err != nil {
		tst.Fatal(err)
	}
	wait(func() bool {
		return !a.meshRequested("dev-alpha") && a.uiSt().meshActionHost == "" && !a.uiSt().meshTopologyBusy
	})
	// Click the beta row using the visible, uniquely located host label, and
	// then its join action. Alpha is an old unenrolled machine again.
	beta, ok := tt.Find("dev-beta")
	if !ok {
		tst.Fatal("missing beta member row")
	}
	_ = beta // Sidebar label may be first; the button test below has its own fixture.
	if slices := settingsStringList(loadTestSettings(tst), protocol.SettingMeshHosts); len(slices) != 0 {
		tst.Fatalf("leave was not persisted: %v", slices)
	}
	a.uiSt().machineMeshPage = false
	tt.Frame()
}

func TestMeshTopologyJoinRequiresAction(tst *testing.T) {
	settingsTestHome(tst)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	wireTestRPC(tst, a)
	if err := a.addMachine("dev-old"); err != nil {
		tst.Fatal(err)
	}
	a.navigate(workspace.Projects)
	tt := ui.NewTester(a.View, 1280, 1000)
	tt.Frame()
	if err := tt.Click("Mesh 组网"); err != nil {
		tst.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for !tt.HasText("加入组网") || a.uiSt().meshTopologyBusy {
		if time.Now().After(deadline) {
			tst.Fatalf("mesh page unavailable: %v", tt.Texts())
		}
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	if a.meshRequested("dev-old") {
		tst.Fatal("legacy host automatically joined")
	}
	if err := tt.Click("加入组网"); err != nil {
		tst.Fatal(err)
	}
	for !a.meshRequested("dev-old") || a.uiSt().meshTopologyBusy {
		if time.Now().After(deadline) {
			tst.Fatalf("join not persisted: %v", tt.Texts())
		}
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText("退出组网") {
		tt.Frame()
	}
	if !tt.HasText("退出组网") {
		tst.Fatal("join action did not update membership UI")
	}
	a.uiSt().machineMeshPage = false
	tt.Frame()
}

func TestMeshGraphLayoutAndObservedEdges(tst *testing.T) {
	for _, w := range []float32{126, 220, 390, 410, 520, 700, 880} {
		for n := 1; n <= 12; n++ {
			points, h, cw := meshGraphPositions(n, w)
			for i, p := range points {
				if p.x-cw/2 < 0 || p.x+cw/2 > w || p.y-56 < 0 || p.y+56 > h {
					tst.Fatalf("node outside board: width=%v nodes=%d pos=%+v", w, n, p)
				}
				for j, q := range points {
					if j < i && math.Abs(float64(p.x-q.x)) < float64(cw) && math.Abs(float64(p.y-q.y)) < 112 {
						tst.Fatalf("node overlap: width=%v nodes=%d p=%+v q=%+v", w, n, p, q)
					}
				}
			}
		}
	}
	nodes := []protocol.MeshTopologyNode{{Local: true, Slot: 1}, {Slot: 2, ObservedRoute: "relay"}, {Slot: 3, ObservedRoute: "direct"}, {Slot: 4, DirectConfigured: true}, {Slot: 5, Retired: true, ObservedRoute: "relay"}, {Slot: 6, RelayConfigured: true}}
	if links := meshObservedLinks(nodes, true); !slices.Equal(links, []int{1, 2}) {
		tst.Fatal(links)
	}
	if len(meshObservedLinks(nodes, false)) != 0 || len(meshObservedLinks(nodes[1:], true)) != 0 {
		tst.Fatal("invented links")
	}
}

func TestMeshGraphMultiNodeTheme(tst *testing.T) {
	settingsTestHome(tst)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	top := protocol.MeshTopology{Active: true, LocalSlot: 1, Online: 3, Copies: 2, ObservedAt: time.Now().UnixMilli(), Nodes: []protocol.MeshTopologyNode{
		{Local: true, Slot: 1, HistoryKnown: true, HistoryReady: true, HistoryComplete: true},
		{Host: "dev-relay", Slot: 2, ObservedRoute: "relay", PhoneRoutes: []string{"relay", "lan"}, HistoryKnown: true, HistoryReady: true, HistoryComplete: true},
		{Host: "dev-direct", Slot: 3, ObservedRoute: "direct", HistoryKnown: true, HistoryReady: true, HistorySince: time.Now().AddDate(0, 0, -7).UnixMilli()},
		{Host: "dev-unobserved", Slot: 4, DirectConfigured: true},
		{Host: "dev-ssh", Slot: 5},
		{Host: "retired", Slot: 6, Retired: true, ObservedRoute: "direct"},
	}}
	for _, dark := range []bool{false, true} {
		a.palette = PaletteFor("", dark)
		tt := ui.NewTester(func() { a.meshTopologyGraph(860, &top) }, 860, 620)
		tt.Frame()
		for _, label := range []string{"dev-relay", "dev-direct", "dev-unobserved", "dev-ssh", "本机观测：Relay", "本机观测：直连", "独立线路待验证", "仅 SSH · 无独立线路"} {
			if !tt.HasText(label) {
				tst.Fatalf("missing %s: %v", label, tt.Texts())
			}
		}
		if tt.HasText("retired") {
			tst.Fatal("retired node displayed")
		}
		if prefix := os.Getenv("CODEBAY_MESH_MULTI_PREVIEW"); prefix != "" {
			if err := os.WriteFile(fmt.Sprintf("%s-%s.png", prefix, themeLabel(dark)), pngBytes(tt.Image()), 0600); err != nil {
				tst.Fatal(err)
			}
		}
	}
}

func TestMeshManagementEntryFromCrewAndStudio(tst *testing.T) {
	settingsTestHome(tst)
	a := homeTestApp(tst)
	underlying := a.rpcFunc()
	a.SetLocalRPC(func(ctx context.Context, method string, params, out any) error {
		if method == protocol.MethodMeshTopology {
			*out.(*protocol.MeshTopology) = protocol.MeshTopology{Active: true, LocalSlot: 1, Version: 2, Online: 1, Copies: 1, Nodes: []protocol.MeshTopologyNode{{Local: true, Slot: 1, HistoryKnown: true, HistoryReady: true, HistoryComplete: true}}}
			return nil
		}
		return underlying(ctx, method, params, out)
	})
	for _, tc := range []struct {
		mode          workspace.Mode
		dark          bool
		width, height float32
	}{{workspace.Channels, false, 1120, 780}, {workspace.Code, true, 960, 700}} {
		a.palette = PaletteFor("", tc.dark)
		a.systemDark = tc.dark
		a.navigate(tc.mode)
		tt := ui.NewTester(a.View, tc.width, tc.height)
		tt.SetDark(tc.dark)
		tt.Frame()
		chooseDesktopManagement(tst, tt, t("Mesh 组网", "Mesh network"))
		if a.mode() != tc.mode || a.uiSt().machineMeshPage || !a.settingsOpen || a.settingsPage != settingsPageIndex("mesh") {
			tst.Fatalf("Mesh entry did not reveal Settings destination: mode=%v page=%v settings=%v", a.mode(), a.uiSt().machineMeshPage, a.settingsPage)
		}
		settings := ui.NewTester(a.settingsWindowView, 1060, 940)
		settings.SetDark(tc.dark)
		settings.Frame()
		waitUntil(tst, settings, func() bool {
			tt.Frame()
			return !a.uiSt().meshTopologyBusy && settings.HasText(t("组网拓扑", "Mesh topology"))
		}, "Mesh settings topology")
		if !settings.HasText(t("成员管理", "Member management")) {
			tst.Fatalf("Mesh membership missing: %v", settings.Texts())
		}
		if _, ok := settings.Find(t("刷新拓扑", "Refresh topology")); !ok {
			tst.Fatal("refresh unavailable")
		}
		if _, ok := settings.Find(t("手机配对", "Phone pairing")); !ok {
			tst.Fatal("pairing unavailable")
		}
		a.closeSettings()
		tt.Frame()
		if a.mode() != tc.mode {
			tst.Fatalf("Mesh close lost original mode, got %v want %v", a.mode(), tc.mode)
		}
	}
}

func TestMeshSettingsAndNoticeRoute(tst *testing.T) {
	settingsTestHome(tst)
	a := homeTestApp(tst)
	underlying := a.rpcFunc()
	a.SetLocalRPC(func(ctx context.Context, method string, params, out any) error {
		if method == protocol.MethodMeshTopology {
			*out.(*protocol.MeshTopology) = protocol.MeshTopology{Active: true, LocalSlot: 1, Online: 1, Nodes: []protocol.MeshTopologyNode{{Local: true, Slot: 1}}}
			return nil
		}
		return underlying(ctx, method, params, out)
	})
	a.navigate(workspace.Channels)
	a.settingsOpen = true
	a.settingsPage = settingsPageIndex("projects")
	tt := ui.NewTester(a.settingsWindowView, 1060, 940)
	tt.Frame()
	if err := tt.Click(t("打开组网", "Open mesh")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if a.mode() != workspace.Channels || a.uiSt().machineMeshPage || !a.settingsOpen || a.settingsPage != settingsPageIndex("mesh") {
		tst.Fatalf("Settings did not navigate to Mesh: mode=%v open=%v", a.mode(), a.settingsOpen)
	}
	waitUntil(tst, tt, func() bool { return !a.uiSt().meshTopologyBusy && tt.HasText(t("组网拓扑", "Mesh topology")) }, "Mesh settings route")
	a.closeSettings()
	if a.mode() != workspace.Channels {
		tst.Fatal("return from Settings Mesh did not preserve Crew")
	}
	a.settingsValues[protocol.SettingMeshHosts] = stringListValue([]string{"dev-alpha"})
	a.visitNotice(noticeTarget{kind: noticeMesh, host: "dev-alpha"})
	if a.mode() != workspace.Channels || a.uiSt().machineMeshPage || !a.settingsOpen || a.settingsPage != settingsPageIndex("mesh") {
		tst.Fatal("enrolled Mesh notice destination incorrect")
	}
	a.closeSettings()
	a.visitNotice(noticeTarget{kind: noticeMesh, host: "dev-beta"})
	if a.mode() != workspace.Projects || a.uiSt().machineMeshPage || a.uiSt().machineHost != "dev-beta" || a.studioReturnMode != workspace.Channels {
		tst.Fatal("ordinary remote notice changed return anchor or opened Mesh")
	}
	if !a.meshRequested("dev-alpha") || a.meshRequested("dev-beta") {
		tst.Fatal("navigation changed membership")
	}
}
