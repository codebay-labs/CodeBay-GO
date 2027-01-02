package app

import (
	"context"
	"encoding/json"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/cron"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func headerBaseline(tst *testing.T, tt *ui.Tester, label string, width float32) {
	tst.Helper()
	r, ok := findInTopBar(tt, label, 0)
	if !ok || math.Abs(float64(rectCenter(r).Y-lightsRowHeight/2)) > 1 || r.X+r.W > width+.5 || r.W < 1 {
		tst.Fatalf("%s not centered in title band: %+v (window %.0f) texts=%v", label, r, width, tt.Texts())
	}
}

func TestDesktopHeaderAlignmentManagementAndDock(tst *testing.T) {
	a, ch, _, mem := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	// The channel-only daemon fixture does not register the scheduler API.
	// Supply the same successful empty response as the production handler.
	h.reg.RegisterWithMeta(protocol.MethodCronList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), func(context.Context, json.RawMessage) (any, error) {
		return map[string]any{"jobs": []cron.Job{}}, nil
	})
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	// Avoid empty sidebar fixtures: preserve real group/topic, but use synthetic messages.
	root, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: ch.Topics[0].ID, SenderType: channels.SenderMember, SenderID: mem.ID, SenderName: mem.Label(), Status: channels.MessageDone, Text: "请确认设计稿"})
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	a.palette = Dark()
	a.appearance = "dark"
	tt := ui.NewTester(a.View, 1440, 840)
	tt.SetDark(true)
	settle := func() { tt.Frame(); tt.Advance(300 * time.Millisecond); tt.Frame() }
	capture := func(name string) {
		if dir := os.Getenv("CODEBAY_HEADER_CAPTURE"); dir != "" {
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
	settle()
	for _, label := range []string{t("收起侧边栏", "Hide sidebar"), t("搜索当前话题 (⌘F)", "Search in topic (⌘F)"), t("收起右栏", "Collapse the dock")} {
		headerBaseline(tst, tt, label, 1440)
	}
	a.openOrCreateMessageThread(ch, root)
	settle()
	for _, label := range []string{t("关闭话题抽屉", "Close thread drawer"), t("在主区展开话题", "Open thread in main pane"), t("收起侧边栏", "Hide sidebar")} {
		headerBaseline(tst, tt, label, 1440)
	}
	capture("header-thread")
	a.closeThreadDrawer()
	settle()
	a.openCronDashboard(ch.ID)
	waitForCondition(tst, tt, func() bool { return a.channels.cron.loaded && !a.channels.cron.loading }, "scheduled tasks response")
	if a.channels.cron.err != "" || len(a.channels.cron.jobs) != 0 {
		tst.Fatalf("expected empty task list, got jobs=%v error=%q", a.channels.cron.jobs, a.channels.cron.err)
	}
	settle()
	for _, width := range []float32{1440, 760} {
		tt.Resize(width, 840)
		settle()
		for _, label := range []string{t("收起侧边栏", "Hide sidebar"), t("刷新任务列表", "Refresh scheduled tasks"), t("+ 新建定时任务", "+ New Task"), t("专注阅读", "Focus reading")} {
			headerBaseline(tst, tt, label, width)
		}
		if tt.HasText(t("切换成员与群聊设置", "Toggle members & settings")) {
			tst.Fatal("management page exposed nonexistent dock")
		}
		if width == 1440 {
			capture("header-cron")
		} else {
			capture("header-cron-compact")
		}
	}
	a.railCollapsed = true
	settle()
	for _, label := range []string{t("展开侧边栏", "Show sidebar"), t("刷新任务列表", "Refresh scheduled tasks"), t("+ 新建定时任务", "+ New Task")} {
		headerBaseline(tst, tt, label, 760)
	}
	a.openProfilesDMModal()
	settle()
	for _, label := range []string{t("展开侧边栏", "Show sidebar"), t("+ 新建", "+ New")} {
		headerBaseline(tst, tt, label, 760)
	}
	a.railCollapsed = false
	tt.Resize(1440, 840)
	settle()
	for _, label := range []string{t("收起侧边栏", "Hide sidebar"), t("+ 新建", "+ New")} {
		headerBaseline(tst, tt, label, 1440)
	}
	capture("header-bots")
}

func TestDesktopHeaderAlignmentProjectsAndMesh(tst *testing.T) {
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.navigate(workspace.Projects)
	a.railCollapsed = false
	tt := ui.NewTester(a.View, 1400, 840)
	settle := func() { tt.Frame(); tt.Advance(300 * time.Millisecond); tt.Frame() }
	settle()
	for _, label := range []string{t("收起侧边栏", "Hide sidebar"), t("配置指南", "Setup guide"), t("机器 Agent 设置", "Machine agent settings")} {
		headerBaseline(tst, tt, label, 1400)
	}
	a.openMeshTopology()
	settle()
	for _, label := range []string{t("收起侧边栏", "Hide sidebar"), t("刷新拓扑", "Refresh topology"), t("手机配对设置", "Phone pairing")} {
		headerBaseline(tst, tt, label, 1400)
	}
	a.railCollapsed = true
	tt.Resize(760, 840)
	settle()
	for _, label := range []string{t("展开侧边栏", "Show sidebar"), t("刷新拓扑", "Refresh topology")} {
		headerBaseline(tst, tt, label, 760)
	}
}
