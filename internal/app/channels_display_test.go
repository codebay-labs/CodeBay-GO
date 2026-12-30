package app

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestChannelIMSidebarOrderTimeAndHideInAll(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	mainTop, err := a.channels.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	now := time.Now().Truncate(time.Minute)
	aMainTime := now.Add(-5 * 24 * time.Hour)
	bMainTime := now.Add(-4 * 24 * time.Hour)
	dmTime := now.Add(-3 * 24 * time.Hour)

	// A newer resolved sub-topic message must not change the channel row's
	// displayed time or its sort position.
	resolvedTop, err := a.channels.store.CreateTopic(channels.Topic{
		ChannelID: ch.ID, Title: "已完成旧话题", Kind: channels.TopicBug, Status: channels.TopicOpen,
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: resolvedTop.ID, SenderType: channels.SenderUser,

		Text: "子话题新消息", CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}
	if err := a.channels.store.SetTopicStatus(resolvedTop.ID, channels.TopicResolved); err != nil {
		tst.Fatal(err)
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: mainTop.ID, SenderType: channels.SenderUser,
		Text: "主会话消息", CreatedAt: aMainTime,
	}); err != nil {
		tst.Fatal(err)
	}

	bCh, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "排序测试群"})
	if err != nil {
		tst.Fatal(err)
	}
	bMain := bCh.Topics[0].ID
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: bCh.ID, TopicID: bMain, SenderType: channels.SenderUser, SenderName: "Dev",
		Text: "排序测试群消息", CreatedAt: bMainTime,
	}); err != nil {
		tst.Fatal(err)
	}

	dm, err := a.channels.store.CreateDMChannel(channels.Member{
		Handle: "helper", DisplayName: "私聊助手", AgentKind: "claudeCode", WorkDir: tst.TempDir(), Enabled: true,
	}, "")
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: dm.ID, TopicID: dm.Topics[0].ID, SenderType: channels.SenderUser,
		Text: "私聊消息", CreatedAt: dmTime,
	}); err != nil {
		tst.Fatal(err)
	}

	a.channels.sidebarFilter = ""
	a.selectTopic(ch.ID, mainTop.ID)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	a.refreshChannelsCache(ch.ID, mainTop.ID)

	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// Each row's displayed time is the same timestamp used for sorting.
	dmLabel := feishuTimeLabel(dmTime)
	bLabel := feishuTimeLabel(bMainTime)
	chLabel := feishuTimeLabel(aMainTime)
	for _, label := range []string{dmLabel, bLabel, chLabel} {
		if label == "" {
			tst.Fatalf("empty time label for %v", label)
		}
	}
	dmRect, ok := tt.Find(dmLabel)
	if !ok {
		tst.Fatalf("DM time label %q missing; texts=%v", dmLabel, tt.Texts())
	}
	bRect, ok := tt.Find(bLabel)
	if !ok {
		tst.Fatalf("group B time label %q missing; texts=%v", bLabel, tt.Texts())
	}
	aRect, ok := tt.Find(chLabel)
	if !ok {
		tst.Fatalf("group A time label %q missing; texts=%v", chLabel, tt.Texts())
	}
	if !(dmRect.Y < bRect.Y && bRect.Y < aRect.Y) {
		tst.Fatalf("sidebar not sorted newest first: dm=%.0f b=%.0f a=%.0f", dmRect.Y, bRect.Y, aRect.Y)
	}
	if _, ok := tt.Find("已完成旧话题"); ok {
		tst.Fatalf("resolved topic should not appear in All: %v", tt.Texts())
	}

	// Hovering a group row in All exposes the quick hide check button.
	bPreview := "Dev: 排序测试群消息"
	groupRect, ok := tt.Find(bPreview)
	if !ok {
		tst.Fatalf("group B row missing; texts=%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: groupRect.X + groupRect.W/2, Y: groupRect.Y + groupRect.H/2})
	tt.Frame()
	hideLabel := t("从全部隐藏", "Hide from All") + " " + bCh.Name
	if _, ok := tt.Find(hideLabel); !ok {
		tst.Fatalf("hide button not visible on hover; texts=%v", tt.Texts())
	}
	if err := tt.Click(hideLabel); err != nil {
		tst.Fatalf("click hide button: %v", err)
	}
	tt.Frame()
	gotB, err := a.channels.store.GetChannel(bCh.ID)
	if err != nil || !gotB.HiddenInAll {
		tst.Fatalf("group B hidden_in_all = %v err=%v", gotB.HiddenInAll, err)
	}
	if a.channels.activeID != ch.ID || a.channels.activeTopicID != mainTop.ID {
		tst.Fatalf("hide changed active conversation: %q/%q", a.channels.activeID, a.channels.activeTopicID)
	}
	if _, ok := tt.Find(bPreview); ok {
		tst.Fatalf("hidden group B should leave All; texts=%v", tt.Texts())
	}

	// Groups tab ignores HiddenInAll and never shows the hide button.
	if err := tt.Click(t("群聊", "Groups")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	groupRect, ok = tt.Find(bPreview)
	if !ok {
		tst.Fatalf("hidden group B should stay visible in Groups tab; texts=%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: groupRect.X + groupRect.W/2, Y: groupRect.Y + groupRect.H/2})
	tt.Frame()
	if _, ok := tt.Find(hideLabel); ok {
		tst.Fatal("hide button must not show in Groups tab")
	}

	// Back to All, then a fresh main-topic message restores group B.
	if err := tt.Click(t("全部", "All")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find(bPreview); ok {
		tst.Fatalf("hidden group B reappeared without a message; texts=%v", tt.Texts())
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: bCh.ID, TopicID: bMain, SenderType: channels.SenderUser, SenderName: "Dev",
		Text: "排序测试群新消息", CreatedAt: now,
	}); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, mainTop.ID)
	tt.Frame()
	if gotB, _ := a.channels.store.GetChannel(bCh.ID); gotB.HiddenInAll {
		tst.Fatal("fresh message did not clear hidden_in_all")
	}
	if _, ok := tt.Find("Dev: 排序测试群新消息"); !ok {
		tst.Fatalf("restored group B missing from All; texts=%v", tt.Texts())
	}
}

func TestChannelSidebarTopicOrderUsesPreviewTime(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	mainTop, err := a.channels.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	now := time.Now().Truncate(time.Minute)
	olderTop, err := a.channels.store.CreateTopic(channels.Topic{
		ChannelID: ch.ID, Title: "较早创建但最新消息更新", Kind: channels.TopicBug, Status: channels.TopicOpen,
	})
	if err != nil {
		tst.Fatal(err)
	}
	newerTop, err := a.channels.store.CreateTopic(channels.Topic{
		ChannelID: ch.ID, Title: "较晚创建但最新消息更旧", Kind: channels.TopicBug, Status: channels.TopicOpen,
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: olderTop.ID, SenderType: channels.SenderUser,
		Text: "最新话题消息", CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: newerTop.ID, SenderType: channels.SenderUser,
		Text: "较旧话题消息", CreatedAt: now.Add(-4 * time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}
	a.selectTopic(ch.ID, mainTop.ID)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	a.refreshChannelsCache(ch.ID, mainTop.ID)

	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	oldRect, ok := tt.Find(olderTop.Title)
	if !ok {
		tst.Fatalf("older topic missing; texts=%v", tt.Texts())
	}
	newRect, ok := tt.Find(newerTop.Title)
	if !ok {
		tst.Fatalf("newer topic missing; texts=%v", tt.Texts())
	}
	if !(oldRect.Y < newRect.Y) {
		tst.Fatalf("topics not ordered by preview time: newer-message=%.0f newer-created=%.0f", oldRect.Y, newRect.Y)
	}
	// Status changes must not reorder or rewrite the activity timestamp.
	before, err := a.channels.store.GetTopic(newerTop.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if err := a.channelSetTopicStatus(ch.ID, newerTop.ID, channels.TopicResolved); err != nil {
		tst.Fatalf("resolve topic: %v", err)
	}
	after, err := a.channels.store.GetTopic(newerTop.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if after.Status != channels.TopicResolved || !after.UpdatedAt.Equal(before.UpdatedAt) {
		tst.Fatalf("status change polluted topic: before=%+v after=%+v", before, after)
	}
	if a.channels.activeID != ch.ID || a.channels.activeTopicID != mainTop.ID {
		tst.Fatalf("status change switched active conversation: %q/%q", a.channels.activeID, a.channels.activeTopicID)
	}
}

func TestChannelIMHubMessageRestoresHiddenChannelAndReorders(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	mainTop, err := a.channels.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	now := time.Now().Truncate(time.Minute)
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: mainTop.ID, SenderType: channels.SenderUser, SenderName: "Alice",
		Text: "主群较早消息", CreatedAt: now.Add(-2 * time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}
	bCh, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "事件排序群"})
	if err != nil {
		tst.Fatal(err)
	}
	bMain := bCh.Topics[0].ID
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: bCh.ID, TopicID: bMain, SenderType: channels.SenderUser, SenderName: "Dev",
		Text: "事件群旧消息", CreatedAt: now.Add(-3 * time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}

	a.channels.sidebarFilter = ""
	a.selectTopic(ch.ID, mainTop.ID)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	a.refreshChannelsCache(ch.ID, mainTop.ID)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	if err := a.channelSetHiddenInAll(bCh.ID, true); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Dev: 事件群旧消息") {
		tst.Fatalf("hidden group should leave All; texts=%v", tt.Texts())
	}

	// A fresh main-topic message clears hidden_in_all in storage; the hub event
	// must refresh previews, hidden state and row order without a full reload.
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: bCh.ID, TopicID: bMain, SenderType: channels.SenderUser, SenderName: "Dev",
		Text: "事件群新消息", CreatedAt: now,
	}); err != nil {
		tst.Fatal(err)
	}
	a.onChannelHubEvent(channels.ChangeEvent{
		Kind: channels.ChangeMessage, ChannelID: bCh.ID, TopicID: bMain,
	})
	waitForCondition(tst, tt, func() bool { return tt.HasText("Dev: 事件群新消息") }, "restored hidden group")
	if gotB, _ := a.channels.store.GetChannel(bCh.ID); gotB.HiddenInAll {
		tst.Fatal("fresh message did not clear hidden_in_all")
	}
	if a.channels.activeID != ch.ID || a.channels.activeTopicID != mainTop.ID {
		tst.Fatalf("hub message changed active conversation: %q/%q", a.channels.activeID, a.channels.activeTopicID)
	}
	bRect, ok := tt.Find("Dev: 事件群新消息")
	if !ok {
		tst.Fatalf("restored group row missing; texts=%v", tt.Texts())
	}
	aRect, ok := tt.Find("Alice: 主群较早消息")
	if !ok {
		tst.Fatalf("main group row missing; texts=%v", tt.Texts())
	}
	if !(bRect.Y < aRect.Y) {
		tst.Fatalf("hub message did not reorder sidebar: b=%.0f a=%.0f", bRect.Y, aRect.Y)
	}
}

func TestChannelIMHiddenGroupKeepsOpenSubtopicsAndSearchUnhide(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	mainTop, err := a.channels.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	now := time.Now().Truncate(time.Minute)
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: mainTop.ID, SenderType: channels.SenderUser,
		Text: "主群消息", CreatedAt: now.Add(-4 * time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}
	bCh, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "隐藏测试群"})
	if err != nil {
		tst.Fatal(err)
	}
	bMain := bCh.Topics[0].ID
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: bCh.ID, TopicID: bMain, SenderType: channels.SenderUser, SenderName: "Dev",
		Text: "隐藏群主消息", CreatedAt: now.Add(-2 * time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}
	subTop, err := a.channels.store.CreateTopic(channels.Topic{
		ChannelID: bCh.ID, Title: "隐藏群进行中话题", Kind: channels.TopicBug, Status: channels.TopicOpen,
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: bCh.ID, TopicID: subTop.ID, SenderType: channels.SenderUser,
		Text: "子话题消息", CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}

	a.channels.sidebarFilter = ""
	a.selectTopic(ch.ID, mainTop.ID)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	a.refreshChannelsCache(ch.ID, mainTop.ID)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	if err := a.channelSetHiddenInAll(bCh.ID, true); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Dev: 隐藏群主消息") {
		tst.Fatalf("hidden group main row should leave All; texts=%v", tt.Texts())
	}
	if !tt.HasText("隐藏群进行中话题") {
		tst.Fatalf("hidden group's open sub-topic should stay in All; texts=%v", tt.Texts())
	}

	// Searching surfaces the hidden group with a Show in All action.
	a.channels.search = "隐藏测试群"
	a.notifyChannelsUI()
	waitForCondition(tst, tt, func() bool { return tt.HasText("Dev: 隐藏群主消息") }, "hidden group in search")
	before, ok := tt.Find("Dev: 隐藏群主消息")
	if !ok {
		tst.Fatalf("hidden group row missing in search; texts=%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: before.X + before.W/2, Y: before.Y + before.H/2})
	tt.Frame()
	showLabel := t("在全部中显示", "Show in All") + " " + bCh.Name
	if _, ok := tt.Find(showLabel); !ok {
		tst.Fatalf("show button not visible on hidden group hover; texts=%v", tt.Texts())
	}
	after, ok := tt.Find("Dev: 隐藏群主消息")
	if !ok {
		tst.Fatalf("hidden group row vanished on hover; texts=%v", tt.Texts())
	}
	if math.Abs(float64(after.Y-before.Y)) > 0.5 || math.Abs(float64(after.H-before.H)) > 0.5 {
		tst.Fatalf("row jumped on hover: before=%+v after=%+v", before, after)
	}
	if err := tt.Click(showLabel); err != nil {
		tst.Fatalf("click show in all: %v", err)
	}
	waitForCondition(tst, tt, func() bool {
		got, err := a.channels.store.GetChannel(bCh.ID)
		return err == nil && !got.HiddenInAll
	}, "group shown in All")
	if a.channels.activeID != ch.ID || a.channels.activeTopicID != mainTop.ID {
		tst.Fatalf("unhide changed active conversation: %q/%q", a.channels.activeID, a.channels.activeTopicID)
	}
}

func TestChannelIMQuickTilesUseConversationTime(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	mainTop, err := a.channels.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	now := time.Now().Truncate(time.Minute)
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: mainTop.ID, SenderType: channels.SenderUser,
		Text: "主话题较新消息", CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}
	bCh, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "子话题热闹群"})
	if err != nil {
		tst.Fatal(err)
	}
	bMain := bCh.Topics[0].ID
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: bCh.ID, TopicID: bMain, SenderType: channels.SenderUser,
		Text: "主话题较旧消息", CreatedAt: now.Add(-5 * time.Hour),
	}); err != nil {
		tst.Fatal(err)
	}
	subTop, err := a.channels.store.CreateTopic(channels.Topic{
		ChannelID: bCh.ID, Title: "子话题", Kind: channels.TopicBug, Status: channels.TopicOpen,
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: bCh.ID, TopicID: subTop.ID, SenderType: channels.SenderUser,
		Text: "子话题最新消息", CreatedAt: now,
	}); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, mainTop.ID)
	tiles, _ := a.buildFeishuQuickTiles()
	if len(tiles) < 2 || tiles[0].name != ch.Name {
		names := make([]string, 0, len(tiles))
		for _, tile := range tiles {
			names = append(names, tile.name)
		}
		tst.Fatalf("quick tiles order = %v, want %q first", names, ch.Name)
	}
}

func TestDaemonBackedChannelDisplayWritesUseRPC(tst *testing.T) {
	settingsTestHome(tst)
	db := filepath.Join(tst.TempDir(), "channels.sqlite")
	svc, err := channelsapi.New(channelsapi.Options{DBPath: db})
	if err != nil {
		tst.Fatal(err)
	}
	defer svc.Close()

	a := New()
	a.initChannelsAt(db)
	defer a.closeChannels()

	registry := rpc.NewRegistry()
	svc.Register(registry)
	var mu sync.Mutex
	seenMethods := map[string]int{}
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		for {
			f, err := ipc.ReadFrame(server)
			if err != nil {
				return
			}
			var head struct {
				Method string `json:"method"`
			}
			if json.Unmarshal(f.Payload, &head) == nil && head.Method != "" {
				mu.Lock()
				seenMethods[head.Method]++
				mu.Unlock()
			}
			if err := ipc.WriteFrame(server, ipc.Frame{Type: ipc.TypeRPC, Payload: registry.Handle(context.Background(), f.Payload)}); err != nil {
				return
			}
		}
	}()
	defer func() { client.Close(); <-done }()

	a.agentRPC = newAgentClientForTest(ipc.NewClient(client))
	a.channels.daemonBacked = true
	a.channels.daemonMethods = map[string]bool{
		protocol.MethodChannelsSetHiddenInAll: true,
		protocol.MethodChannelsTopicSetStatus: true,
	}
	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "daemon-group"})
	if err != nil {
		tst.Fatal(err)
	}
	top, err := svc.Store().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "daemon-topic", Kind: channels.TopicBug, Status: channels.TopicOpen})
	if err != nil {
		tst.Fatal(err)
	}
	a.channels.activeID = ch.ID
	a.channels.activeTopicID = top.ID

	if err := a.channelSetHiddenInAll(ch.ID, true); err != nil {
		tst.Fatalf("channelSetHiddenInAll via RPC: %v", err)
	}
	gotCh, err := svc.Store().GetChannel(ch.ID)
	if err != nil || !gotCh.HiddenInAll {
		tst.Fatalf("channel hidden_in_all after RPC = %v err=%v", gotCh.HiddenInAll, err)
	}
	if err := a.channelSetTopicStatus(ch.ID, top.ID, channels.TopicResolved); err != nil {
		tst.Fatalf("channelSetTopicStatus via RPC: %v", err)
	}
	gotTop, err := svc.Store().GetTopic(top.ID)
	if err != nil || gotTop.Status != channels.TopicResolved {
		tst.Fatalf("topic status after RPC = %+v err=%v", gotTop, err)
	}
	if a.channels.activeID != ch.ID || a.channels.activeTopicID != top.ID {
		tst.Fatalf("RPC writes switched active conversation: %q/%q", a.channels.activeID, a.channels.activeTopicID)
	}

	// An older daemon that lacks these methods falls back to the local store.
	a.channels.daemonMethods = map[string]bool{}
	if err := a.channelSetHiddenInAll(ch.ID, false); err != nil {
		tst.Fatalf("channelSetHiddenInAll fallback: %v", err)
	}
	if err := a.channelSetTopicStatus(ch.ID, top.ID, channels.TopicOpen); err != nil {
		tst.Fatalf("channelSetTopicStatus fallback: %v", err)
	}
	if gotCh, _ := svc.Store().GetChannel(ch.ID); gotCh.HiddenInAll {
		tst.Fatal("fallback hide did not update local store")
	}
	if gotTop, _ := svc.Store().GetTopic(top.ID); gotTop.Status != channels.TopicOpen {
		tst.Fatalf("fallback topic status = %q", gotTop.Status)
	}

	mu.Lock()
	defer mu.Unlock()
	if seenMethods[protocol.MethodChannelsSetHiddenInAll] != 1 || seenMethods[protocol.MethodChannelsTopicSetStatus] != 1 {
		tst.Fatalf("expected one RPC per write, saw=%+v", seenMethods)
	}
}
