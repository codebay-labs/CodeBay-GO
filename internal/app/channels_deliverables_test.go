package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image/png"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelDeliverablesDockAndImmutableDiff(tst *testing.T) {
	a, ch, dev, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	main, ok := ch.MainTopic()
	if !ok {
		tst.Fatal("group main topic missing")
	}
	other, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "接口设计"})
	if err != nil {
		tst.Fatal(err)
	}
	seed := func(topic, title, path string, when int64) channels.Deliverable {
		msg, e := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: "开发主力", Text: title, Status: channels.MessageDone})
		if e != nil {
			tst.Fatal(e)
		}
		diff := []byte("diff --git a/" + path + " b/" + path + "\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-old\n+new\n")
		hash := fmt.Sprintf("%x", sha256.Sum256(diff))
		d := channels.Deliverable{ID: fmt.Sprintf("turn-%d", msg.ID), ChannelID: ch.ID, TopicID: topic, MessageID: msg.ID, MemberID: dev.ID, Author: "开发主力", Node: "node-a", Host: "dev-server", Kind: "turn", Status: "done", Title: title, Coverage: "complete", CreatedAt: when, Version: 1, Changes: []channels.DeliverableChange{{Path: path, Operation: "modified", Added: 1, Removed: 1, PatchBlob: hash, Attribution: "observed"}}, Tests: []channels.DeliverableTest{{Name: "go test", Status: "passed"}}}
		if e = h.store.PutDeliverable(d, map[string][]byte{hash: diff}); e != nil {
			tst.Fatal(e)
		}
		return d
	}
	now := time.Now().UnixMilli()
	first := seed(main.ID, "完成基础结构", "backend/api.go", now-1000)
	second := seed(other.ID, "完成接口验证", "backend/contract.go", now)
	h.refreshChannelsCache(ch.ID, main.ID)
	h.selectTopic(ch.ID, main.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 420
	a.dockSt().widthRestored = true
	tt := ui.NewTester(a.View, 1400, 1120)
	tt.Frame()
	if err = tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.loaded && len(d.items) == 2 && tt.HasText(second.Title) && tt.HasText(first.Title)
	}, "both group results")
	if !tt.HasText(t("全部话题 · 需求阶段", "All topics · request stages")) {
		tst.Fatal(tt.Texts())
	}
	if capture := os.Getenv("CODEBAY_DELIVERABLE_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
	h.selectTopic(ch.ID, other.ID)
	tt.Frame()
	if err = tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.loaded && len(d.items) == 1 && d.items[0].ID == second.ID && tt.HasText(second.Title)
	}, "topic result")
	if a.channels.dock.deliverables.items[0].ID != second.ID || !tt.HasText(t("当前话题 · 需求阶段", "This topic · request stages")) {
		tst.Fatal(tt.Texts())
	}
	if err = tt.Click(t("查看详情", "Details")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(second.Changes[0].Path) {
		tst.Fatal(tt.Texts())
	}
	if err = tt.Click("Diff"); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { d := a.channels.dock.deliverables.detail; return d != nil && !d.loading && d.diff != nil }, "immutable snapshot")
	if a.channels.dock.deliverables.detail.err != "" {
		tst.Fatal(a.channels.dock.deliverables.detail.err)
	}
	if !tt.HasText(t("不可变快照 · 只读", "Immutable snapshot · read only")) {
		tst.Fatal(tt.Texts())
	}
	if capture := os.Getenv("CODEBAY_DELIVERABLE_DIFF_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
	_ = second
}

func TestChannelDeliverableScopeDM(tst *testing.T) {
	ch := channels.Channel{}
	top := channels.Topic{ID: "main", IsMain: true}
	if deliverableScope(ch, top) != "" {
		tst.Fatal("group should aggregate")
	}
	top.IsMain = false
	if deliverableScope(ch, top) != "main" {
		tst.Fatal("topic should remain scoped")
	}
}

func TestChannelDeliverablesHistoricalDMDemo(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	dm, err := h.store.CreateDMChannel(channels.Member{Handle: "helper", DisplayName: "测试助手", AgentKind: "claudeCode", WorkDir: tst.TempDir(), Enabled: true}, "")
	if err != nil {
		tst.Fatal(err)
	}
	topic := dm.Topics[0].ID
	if err = h.hub.PublishFile(topic, "demo.html", []byte("<!doctype html><title>Test Demo</title><h1>Immutable v1</h1>")); err != nil {
		tst.Fatal(err)
	}
	if err = h.hub.PublishFile(topic, "demo.html", []byte("<!doctype html><title>Test Demo</title><h1>Immutable v2</h1>")); err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(dm.ID, topic)
	h.selectTopic(dm.ID, topic)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 420
	a.dockSt().widthRestored = true
	tt := ui.NewTester(a.View, 1400, 1120)
	tt.Frame()
	if err = tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { d := a.channels.dock.deliverables; return d != nil && d.loaded && len(d.items) == 2 }, "private message artifact history")
	if !tt.HasText(t("当前私聊 · 需求阶段", "This DM · request stages")) {
		tst.Fatal(tt.Texts())
	}
	d := a.channels.dock.deliverables
	if d.items[0].Artifacts[0].Version != 2 || d.items[1].Artifacts[0].Version != 1 {
		tst.Fatalf("unexpected version history %+v", d.items)
	}
	if tt.HasText(t("创建阶段里程碑", "Create milestone")) || !tt.HasText(t("上传文件", "Share file")) {
		tst.Fatal("manual stage creation remains or upload missing", tt.Texts())
	}
	old := d.items[1].Artifacts[0]
	a.openDeliverableHTML(topic, channels.Artifact{ID: old.ID, Version: old.Version, Name: old.Name, Mime: old.Mime, Digest: old.Digest, Size: old.Size, SourceOnly: old.SourceOnly, SourceNode: old.SourceNode})
	waitForCondition(tst, tt, func() bool { x := a.channels.dock.demo; return x != nil && !x.loading && x.preview != nil }, "isolated demo")
	if !tt.HasText(t("隔离预览已准备就绪", "Isolated preview ready")) {
		tst.Fatal(tt.Texts())
	}
	previewURL := a.channels.dock.demo.preview.URL
	resp, err := http.Get(previewURL)
	if err != nil {
		tst.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		tst.Fatal(resp.StatusCode, resp.Header)
	}
	if err = tt.Click(t("关闭", "Close")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { return a.channels.dock.demo == nil }, "preview closed")
	cli := http.Client{Timeout: time.Second}
	if resp, err = cli.Get(previewURL); err == nil {
		resp.Body.Close()
		tst.Fatal("preview capability still active")
	}
}

func TestChannelDeliverablesSourceRoutingAndLargeChunkRead(tst *testing.T) {
	topology := protocol.MeshTopology{Active: true, LocalSlot: 1, Nodes: []protocol.MeshTopologyNode{{Slot: 1, Local: true}, {Slot: 2, Host: "dev-server"}, {Slot: 3, Retired: true, Host: "retired-server"}}}
	if host, err := sourceHostFromTopology(topology, 1); err != nil || host != "" {
		tst.Fatal(host, err)
	}
	if host, err := sourceHostFromTopology(topology, 2); err != nil || host != "dev-server" {
		tst.Fatal(host, err)
	}
	if _, err := sourceHostFromTopology(topology, 3); err == nil {
		tst.Fatal("retired source accepted")
	}
	topology.Nodes = append(topology.Nodes, protocol.MeshTopologyNode{Slot: 2, Host: "another-server"})
	if _, err := sourceHostFromTopology(topology, 2); err == nil {
		tst.Fatal("ambiguous source accepted")
	}
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	topic := ch.Topics[0].ID
	data := bytes.Repeat([]byte("large immutable artifact\n"), 90000)
	if len(data) <= 2<<20 {
		tst.Fatal("fixture too small")
	}
	if err := h.hub.PublishFile(topic, "large.txt", data); err != nil {
		tst.Fatal(err)
	}
	items, err := h.store.Artifacts(topic, false)
	if err != nil || len(items) != 1 {
		tst.Fatal(items, err)
	}
	meta, got, err := a.channelGW().readDeliverableArtifact(ch.ID, topic, items[0])
	if err != nil || meta.Digest != items[0].Digest || !bytes.Equal(got, data) {
		tst.Fatal(meta, err, len(got))
	}
	bad := items[0]
	bad.Digest = strings.Repeat("a", 64)
	if _, _, err = a.channelGW().readDeliverableArtifact(ch.ID, topic, bad); err == nil {
		tst.Fatal("incorrect immutable digest accepted")
	}
}

func TestChannelDeliverableRequestStageAndHandoff(tst *testing.T) {
	a, ch, dev, review := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	topic := ch.Topics[0]
	req, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: channels.SenderUser, Text: "实现接口并完成回归验证"})
	if err != nil {
		tst.Fatal(err)
	}
	seed := func(trigger int64, member channels.Member, title, path string) channels.Deliverable {
		msg, e := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: channels.SenderMember, SenderID: member.ID, SenderName: member.Label(), TriggerID: trigger, Text: title, Status: channels.MessageDone})
		if e != nil {
			tst.Fatal(e)
		}
		patch := []byte("diff --git a/" + path + " b/" + path + "\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-old\n+new\n")
		digest := fmt.Sprintf("%x", sha256.Sum256(patch))
		d := channels.Deliverable{ID: fmt.Sprintf("stage-turn-%d", msg.ID), ChannelID: ch.ID, TopicID: topic.ID, MessageID: msg.ID, RequestMessageID: req.ID, RequestTitle: req.Text, RequestCreatedAt: req.CreatedAt.UnixMilli(), MemberID: member.ID, Author: member.Label(), Host: "dev-server", Kind: "turn", Status: "done", Title: title, Summary: title, Coverage: "complete", Version: 1, Changes: []channels.DeliverableChange{{Path: path, Operation: "modified", Added: 1, Removed: 1, PatchBlob: digest, Attribution: "observed"}}, Tests: []channels.DeliverableTest{{Name: "go test", Status: "passed"}}}
		if e = h.store.PutDeliverable(d, map[string][]byte{digest: patch}); e != nil {
			tst.Fatal(e)
		}
		return d
	}
	first := seed(req.ID, dev, "接口开发完成", "backend/api.go")
	second := seed(first.MessageID, review, "回归测试通过", "backend/api_test.go")
	h.refreshChannelsCache(ch.ID, topic.ID)
	h.selectTopic(ch.ID, topic.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 460
	a.dockSt().widthRestored = true
	tt := ui.NewTester(a.View, 1440, 1120)
	tt.Frame()
	if err = tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.loaded && len(d.items) == 1 && d.items[0].Kind == "stage"
	}, "one user request stage")
	d := a.channels.dock.deliverables
	stage := d.items[0]
	if stage.RequestMessageID != req.ID || stage.TurnCount != 2 || stage.FileCount != 2 || stage.TestCount != 2 {
		tst.Fatalf("bad stage aggregate: %+v", stage)
	}
	if !tt.HasText(t("需求阶段", "Request stages")) || !tt.HasText(t("2 轮协作", "2 turns")) || !tt.HasText(t("上传文件", "Share file")) {
		tst.Fatal(tt.Texts())
	}
	if capture := os.Getenv("CODEBAY_STAGE_LIST_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
	if err = tt.Click(t("查看阶段", "Open stage")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { return d.stage != nil && d.stage.loaded && len(d.stage.items) == 2 }, "stage collaboration records")
	if !tt.HasText(first.Title) || !tt.HasText(second.Title) {
		tst.Fatal(tt.Texts())
	}
	d.expanded[first.ID] = true
	d.expanded[second.ID] = true
	a.notifyChannelsUI()
	tt.Frame()
	if !tt.HasText("backend/api.go") || !tt.HasText("backend/api_test.go") || !tt.HasText("go test") {
		tst.Fatal(tt.Texts())
	}
	if capture := os.Getenv("CODEBAY_STAGE_DETAIL_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
	if err = tt.Click("Diff"); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { return d.detail != nil && !d.detail.loading && d.detail.diff != nil }, "child immutable diff")
}

func TestChannelCurrentTaskOpensExactStageAndOriginalRequest(tst *testing.T) {
	a, ch, dev, review := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	topic := ch.Topics[0]
	// A manual upload is not a synthetic request stage.
	if err := h.hub.PublishFile(topic.ID, "prototype.html", []byte("<h1>Prototype</h1>")); err != nil {
		tst.Fatal(err)
	}
	long := "请在现有开发工作台完善消息列表和交互体验。\n" + strings.Repeat("保留现场数据，先调查再修改，并记录验证结果。\n", 26) + "最终验收：完整显示原始需求。"
	root, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: channels.SenderUser, Text: long})
	if err != nil {
		tst.Fatal(err)
	}
	first, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: dev.Label(), TriggerID: root.ID, Text: "第一位成员完成设计", Status: channels.MessageDone})
	if err != nil {
		tst.Fatal(err)
	}
	_, err = h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: channels.SenderMember, SenderID: review.ID, SenderName: review.Label(), TriggerID: first.ID, Text: "第二位成员完成验证", Status: channels.MessageDone})
	if err != nil {
		tst.Fatal(err)
	}
	next, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: channels.SenderUser, TriggerID: first.ID, Text: "另外检查版本历史"})
	if err != nil {
		tst.Fatal(err)
	}
	_, err = h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: dev.Label(), TriggerID: next.ID, Text: "版本历史已检查", Status: channels.MessageDone})
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, topic.ID)
	h.selectTopic(ch.ID, topic.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 450
	a.dockSt().widthRestored = true
	tt := ui.NewTester(a.View, 1440, 1120)
	tt.Frame()
	if tt.HasText(t("当前任务", "Current tasks")) {
		tst.Fatal("duplicate task overview", tt.Texts())
	}
	if err := tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool { d := a.channels.dock.deliverables; return d != nil && d.loaded && len(d.items) == 3 }, "canonical two stages and standalone upload")
	var chosen protocol.Deliverable
	for _, item := range a.channels.dock.deliverables.items {
		if item.RequestMessageID == root.ID {
			chosen = item
		}
	}
	if chosen.ID == "" || chosen.AuditCount != 0 || chosen.ReplyCount != 2 {
		tst.Fatalf("wrong stage preview %+v", chosen)
	}
	if capture := os.Getenv("CODEBAY_UNIFIED_TOPIC_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
	a.openDeliverableTask(ch, topic, chosen.RequestMessageID, chosen.Title)
	waitForCondition(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.focus != nil && d.focus.item != nil && d.stage != nil && d.stage.loaded && len(d.stage.items) >= 2
	}, "direct focused stage")
	d := a.channels.dock.deliverables
	if d.focus.item.RequestMessageID != root.ID || d.stage.id != chosen.StageID || tt.HasText("话题工作区") || !tt.HasText(t("未采集文件差异", "File diff not captured")) {
		tst.Fatal(d.focus, tt.Texts())
	}
	if !tt.HasText(t("原始需求", "Original request")) || !tt.HasText(t("处理结果", "Result")) {
		tst.Fatal(tt.Texts())
	}
	if capture := os.Getenv("CODEBAY_UNIFIED_FOCUS_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
	if err = tt.Click(t("展开原需求", "Expand original request")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool {
		view := d.requests[chosen.StageID]
		return view != nil && view.loaded && view.text == long
	}, "exact original requirement")
	// Use state after the exact read, then collapse before navigating to all stages.
	if err = tt.Click(t("收起原需求", "Collapse request")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	if err = tt.Click(t("全部阶段", "All stages")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool { return d.focus == nil && d.loaded && len(d.items) == 3 }, "same tab all stages and standalone upload")
	count := 0
	for _, item := range d.items {
		if item.Kind == "stage" {
			count++
		}
	}
	if count != 2 || tt.HasText("话题工作区") {
		tst.Fatal(d.items, tt.Texts())
	}
	if capture := os.Getenv("CODEBAY_UNIFIED_LIST_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
}

func TestChannelStageConsolidatesPublishedFiles(tst *testing.T) {
	a, ch, _, dev := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	_, err := h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "完善五种配色设计原型", []string{dev.ID}, nil)
	if err != nil {
		tst.Fatal(err)
	}
	h.settle()
	ticket := channelmcp.Ticket{ID: channels.SessionKey(ch.ID, top.ID, dev.ID), Turn: h.hub.MemberStatus(ch.ID, top.ID, dev.ID).ActiveMsgID}
	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	entry, zipErr := zw.Create("index.html")
	if zipErr != nil {
		tst.Fatal(zipErr)
	}
	if _, zipErr = entry.Write([]byte("<h1>Prototype</h1>")); zipErr != nil {
		tst.Fatal(zipErr)
	}
	if zipErr = zw.Close(); zipErr != nil {
		tst.Fatal(zipErr)
	}
	for _, name := range []string{"prototype.html", "prototype.zip"} {
		body := []byte("<h1>Prototype</h1>")
		if strings.HasSuffix(name, ".zip") {
			body = zipped.Bytes()
		}
		result := h.hub.ChannelTool("", ticket, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Path: name}, Data: body})
		if result.Error != "" {
			tst.Fatal(result.Error)
		}
	}
	h.hub.OnTurnDone(context.Background(), ch.ID, top.ID, dev.ID, "完成工作台原型与完整资源包。\n\n### 交付内容\n\n| 方案 | 主色 | 设计方向 |\n|---|---|---|\n| 海盐蓝 | #356B8C | 专注、清爽 |\n| 松墨绿 | #28705A | 沉静、耐看 |\n| 赤陶色 | #B86444 | 温暖、活力 |\n\n- 保留顶部任务入口与消息列表。\n- HTML 支持切换配色；ZIP 包含完整资源。\n- 可直接在阶段成果中预览文件，保留原始版本与来源。")
	h.settle()
	h.refreshChannelsCache(ch.ID, top.ID)
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	a.dockWidth = 450
	a.dockSt().widthRestored = true
	tt := ui.NewTester(a.View, 1440, 1120)
	tt.Frame()
	if err = tt.Click(t("阶段成果", "Deliverables")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool {
		d := a.channels.dock.deliverables
		return d != nil && d.loaded && len(d.items) == 1 && d.items[0].Kind == "stage" && len(d.items[0].Artifacts) == 2
	}, "one stage with two files")
	for _, name := range []string{"prototype.html", "prototype.zip", t("打开 Demo", "Open demo"), t("交付文件", "Delivered files")} {
		if !tt.HasText(name) {
			tst.Fatal(name, tt.Texts())
		}
	}
	for _, label := range []string{"本节点可读取", "共享版本", "仅共享文件记录", "v1", "其他记录"} {
		if tt.HasText(label) {
			tst.Fatal(label, tt.Texts())
		}
	}
	if capture := os.Getenv("CODEBAY_STAGE_FILES_CAPTURE"); capture != "" {
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}
	if err = tt.Click(t("查看阶段", "Open stage")); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { d := a.channels.dock.deliverables; return d.stage != nil && d.stage.loaded }, "expanded stage")
	for _, name := range []string{"prototype.html", "prototype.zip"} {
		count := 0
		for _, label := range tt.Texts() {
			if label == name {
				count++
			}
		}
		if count != 1 {
			tst.Fatalf("%s rendered %d times", name, count)
		}
	}
	if capture := os.Getenv("CODEBAY_CHANNEL_CAPTURE"); capture != "" {
		if err := tt.Click(t("话题详情", "Topic details")); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
		f, e := os.Create(capture)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		f.Close()
	}

}
