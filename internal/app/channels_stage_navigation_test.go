package app

import (
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestStageNavigationSamplingAndScope(tst *testing.T) {
	var marks []channelStageMark
	for i := int64(1); i <= 211; i++ {
		marks = append(marks, channelStageMark{id: i})
	}
	for _, active := range []int64{1, 2, 49, 97, 210, 211} {
		sampled := sampleStageNavigation(marks, 17, active)
		if len(sampled) != 17 || sampled[0].id != 1 || sampled[len(sampled)-1].id != 211 {
			tst.Fatal("sampling lost endpoints", sampled)
		}
		found := false
		for i, m := range sampled {
			if m.id == active {
				found = true
			}
			if i > 0 && m.id <= sampled[i-1].id {
				tst.Fatal("nonascending markers", sampled)
			}
		}
		if !found {
			tst.Fatal("active stage lost", active)
		}
	}
	if activeStageNavigation(marks, 198) != 198 || activeStageNavigation(marks, 0) != 0 {
		tst.Fatal("bad active marker")
	}
	if stageRailPrompt(channels.Message{ID: 2, SenderType: channels.SenderUser, WorkAction: "artifact_publish"}) {
		tst.Fatal("file publication became a request")
	}
	if stageNavigationEligible([]channels.Message{{ID: 1, SenderType: channels.SenderUser}}, false) {
		tst.Fatal("short chat has a rail")
	}
}

func TestDesktopStageNavigationRealHistoricalJump(tst *testing.T) {
	a, ch, _, dev := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "原型方案演进"})
	if err != nil {
		tst.Fatal(err)
	}
	const oldText = "初版设计：搜索结果为空时增加提示，保留用户输入的关键词，提供直接修改入口。需要对比两种方案，并确认键盘焦点、空结果提示与深浅主题表现，最终交付可预览的原型。"

	old, err := h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, oldText, []string{dev.ID}, nil)
	if err != nil {
		tst.Fatal(err)
	}
	h.settle()
	ticket := channelmcp.Ticket{ID: channels.SessionKey(ch.ID, top.ID, dev.ID), Turn: h.hub.MemberStatus(ch.ID, top.ID, dev.ID).ActiveMsgID}
	result := h.hub.ChannelTool("", ticket, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Path: "prototype.html"}, Data: []byte("<h1>prototype</h1>")})
	if result.Error != "" {
		tst.Fatal(result.Error)
	}
	h.hub.OnTurnDone(context.Background(), ch.ID, top.ID, dev.ID, "已完成初版设计")
	h.settle()
	// Seven genuine historical reply records per user request push the
	// initial stage beyond the most recent 200 messages.
	for i := 1; i <= 31; i++ {
		root, e := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Text: fmt.Sprintf("第 %02d 版设计：确认配色与交互", i), Status: channels.MessageDone})
		if e != nil {
			tst.Fatal(e)
		}
		for j := 0; j < 7; j++ {
			_, e = h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: dev.Label(), Status: channels.MessageDone, TriggerID: root.ID, Text: fmt.Sprintf("第 %02d 版 · 处理记录 %d", i, j)})
			if e != nil {
				tst.Fatal(e)
			}
		}
	}
	h.refreshChannelsCache(ch.ID, top.ID)
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	a.palette = Dark()
	a.appearance = "dark"
	tt := ui.NewTester(a.View, 1440, 840)
	tt.SetDark(true)
	tt.Frame()
	if !a.channels.older[top.ID] || channelRowIndexForMessage(a.channelRowsForTopic(top.ID, a.channels.messages[top.ID]), old.ID) >= 0 {
		tst.Fatal("fixture did not put initial prompt into old history")
	}
	label := fmt.Sprintf(t("跳到阶段 #%d", "Jump to stage #%d"), old.ID)
	waitForCondition(tst, tt, func() bool {
		n := a.channels.stageNavigation
		if n == nil || n.loading || !n.metaStarted {
			return false
		}
		m, ok := n.stages[old.ID]
		return ok && m.countKnown && m.artifacts == 1 && tt.HasText(label)
	}, "real stage projection including old prompt and artifact count")
	rect, ok := tt.Find(label)
	if !ok || rect.X < 1250 || rect.X+rect.W > 1440 || rect.W > stageRailWidth+1 {
		tst.Fatal("rail should only occupy the transcript edge", rect, tt.Texts())
	}
	// Marker hit targets do not move while neighboring visual ticks
	// grow/shrink. Compare the actually painted slice before and during hover.
	idlePixels := tt.Image()
	if err := tt.Hover(label); err != nil {
		tst.Fatal(err)
	}
	tt.Advance(65 * time.Millisecond)
	tt.Frame()
	midPixels := tt.Image()
	tt.Advance(180 * time.Millisecond)
	tt.Frame()
	tip := strings.Join(tt.Texts(), " ")
	hoverPixels := tt.Image()
	for _, phase := range []struct {
		name          string
		before, after image.Image
	}{{"ease-in", idlePixels, midPixels}, {"settle", midPixels, hoverPixels}} {
		if !stageRailPixelsChanged(phase.before, phase.after, rect) {
			tst.Fatalf("hover did not animate ticks during %s", phase.name)
		}
	}
	if after, ok := tt.Find(label); !ok || after != rect {
		tst.Fatalf("magnification moved the hit area: %v -> %v", rect, after)
	}
	if !strings.Contains(tip, oldText) || !strings.Contains(tip, t("1 份成果", "1 artifacts")) || !strings.Contains(tip, "已完成初版设计") {
		tst.Fatal("hover preview missing real excerpt/count", tip)
	}
	capture := func(name string) {
		if dir := os.Getenv("CODEBAY_SAGE_CAPTURE"); dir != "" {
			f, e := os.Create(filepath.Join(dir, name+".png"))
			if e != nil {
				tst.Fatal(e)
			}
			defer f.Close()
			if e = png.Encode(f, tt.Image()); e != nil {
				tst.Fatal(e)
			}
		}
	}
	capture("stage-rail-dark-hover")
	// A subsequent marker opens its preview promptly without waiting out
	// a second cold tooltip delay. The hover region stays fixed.
	marks := a.stageNavigationMarks(a.channels.stageNavigation)
	sampled := sampleStageNavigation(marks, stageRailMaxMarks-1, marks[len(marks)-1].id)
	nextLabel := fmt.Sprintf(t("跳到阶段 #%d", "Jump to stage #%d"), sampled[1].id)
	if err := tt.Hover(nextLabel); err != nil {
		tst.Fatal(err)
	}
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(sampled[1].title) || tt.HasText(oldText) {
		tst.Fatal("adjacent hover card did not switch promptly", tt.Texts())
	}
	capture("stage-rail-dark-hover-next")
	// Model-only updates do not reset a live hover lens.
	a.channels.revision++
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(sampled[1].title) {
		tst.Fatal("unrelated model revision closed active preview")
	}
	tt.MoveTo(ui.Point{X: rect.X - 80, Y: rect.Y + rect.H/2})
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if stageRailPixelsChanged(idlePixels, tt.Image(), rect) {
		tst.Fatal("leaving the rail did not restore idle ticks")
	}
	capture("stage-rail-dark-idle")
	if dir := os.Getenv("CODEBAY_SAGE_CAPTURE"); dir != "" {
		counter := 0
		snap := func() {
			im := tt.Image()
			crop := image.NewRGBA(image.Rect(0, 0, 440, 460))
			draw.Draw(crop, crop.Bounds(), im, image.Pt(1000, 120), draw.Src)
			f, e := os.Create(filepath.Join(dir, fmt.Sprintf("motion-%02d.png", counter)))
			if e != nil {
				tst.Fatal(e)
			}
			if e = png.Encode(f, crop); e != nil {
				f.Close()
				tst.Fatal(e)
			}
			f.Close()
			counter++
		}
		snap()
		for _, mark := range sampled[:4] {
			if err := tt.Hover(fmt.Sprintf(t("跳到阶段 #%d", "Jump to stage #%d"), mark.id)); err != nil {
				tst.Fatal(err)
			}
			for j := 0; j < 5; j++ {
				tt.Advance(35 * time.Millisecond)
				tt.Frame()
				snap()
			}
		}
		tt.MoveTo(ui.Point{X: rect.X - 80, Y: rect.Y + rect.H/2})
		for j := 0; j < 5; j++ {
			tt.Advance(35 * time.Millisecond)
			tt.Frame()
			snap()
		}
	}
	// Native keyboard/click path stays intact after the animation.

	if err := tt.Click(label); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool {
		return a.channels.highlightMsgID == old.ID && a.channels.history.topic == top.ID && tt.HasText(oldText)
	}, "jump to unloaded historical prompt")
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	v := a.channels.timelineViewport
	el, ok := v.rows[old.ID]
	if !ok || el.Bounds().Y >= v.list.Bounds().Y+v.list.Bounds().H || el.Bounds().Y+el.Bounds().H <= v.list.Bounds().Y || !tt.HasText(oldText) || !tt.HasText("已完成初版设计") {
		tst.Fatal("jump did not hold initial stage plus its following reply", tt.Texts())
	}
	if v.list.AtEnd() {
		tst.Fatal("jump fell through to page tail")
	}
	capture("stage-rail-dark-jump")
	// Open right inspector, rail follows the real transcript boundary.
	if err := tt.Click(t("切换成员与群聊设置", "Toggle members & settings")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	r, ok := tt.Find(label)
	if !ok || r.X >= rect.X-100 {
		tst.Fatal("rail failed to follow right pane", rect, r)
	}
	capture("stage-rail-dark-dock")
	a.palette = Light()
	a.appearance = "light"
	tt.SetDark(false)
	a.refreshModel()
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	capture("stage-rail-light-dock")
	// System Reduce Motion is respected by native Animated values. The
	// magnified state and the light preview remain usable in inspector mode.
	tt.SetReduceMotion(true)
	if err := tt.Hover(label); err != nil {
		tst.Fatal(err)
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(oldText) || !tt.HasText("已完成初版设计") {
		tst.Fatal("light inspector preview missing", tt.Texts())
	}
	capture("stage-rail-light-hover")
}

func TestDesktopStageNavigationLegacyCompactPaging(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	var first channels.Message
	for i := 0; i < 225; i++ {
		m, e := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Text: fmt.Sprintf("独立历史提问 %03d", i), Status: channels.MessageDone})
		if e != nil {
			tst.Fatal(e)
		}
		if i == 0 {
			first = m
		}
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	tt := ui.NewTester(a.View, 1440, 840)
	tt.Frame()
	waitForCondition(tst, tt, func() bool { n := a.channels.stageNavigation; return n != nil && n.metaStarted && !n.loading }, "initial stage projection")
	if n := a.channels.stageNavigation; n.stages[first.ID].id != 0 {
		tst.Fatal("legacy empty stage unexpectedly exists")
	}
	if err := tt.Click(t("加载更早阶段", "Load earlier stages")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	label := fmt.Sprintf(t("跳到阶段 #%d", "Jump to stage #%d"), first.ID)
	waitForCondition(tst, tt, func() bool {
		n := a.channels.stageNavigation
		return n.prompts[first.ID].id == first.ID && tt.HasText(label)
	}, "bounded legacy compact fallback")
	if err := tt.Click(label); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool { return a.channels.highlightMsgID == first.ID && tt.HasText(first.Text) }, "jump legacy historical prompt")
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(first.Text) || a.channels.timelineViewport.list.AtEnd() {
		tst.Fatal("legacy stage jumped again after layout")
	}
}

func stageRailPixelsChanged(a, b image.Image, rect ui.Rect) bool {
	// Only sample the right edge tick and neighbors, outside the preview card.
	for y := int(rect.Y) - 2; y < int(rect.Y+rect.H)+2; y++ {
		for x := int(rect.X); x < int(rect.X+rect.W); x++ {
			if a.At(x, y) != b.At(x, y) {
				return true
			}
		}
	}
	return false
}

func TestStageNavigationLensAndPreviewMetadata(t *testing.T) {
	if stageRailMagnification(4, 4) != 1 ||
		stageRailMagnification(4, 5) <= stageRailMagnification(4, 6) ||
		stageRailMagnification(4, 7) != 0 || stageRailMagnification(0, -10) != 0 {
		t.Fatal("lens must peak at hover and decay smoothly")
	}
	long := strings.Repeat("需求内容 ", 80)
	m := stageRailProjection(protocol.Deliverable{RequestMessageID: 5, RequestExcerpt: long, TaskResult: "原型已验收", TaskStatus: "completed", ReplyCount: 3, ArtifactCount: 2})
	if len([]rune(m.title)) > 361 || m.result != "原型已验收" || m.replies != 3 || m.artifacts != 2 || !m.countKnown {
		t.Fatal(m)
	}
	merged := stageRailMergePrompt(m, channelStageMark{id: 5, title: "完整需求"})
	if merged.title != "完整需求" || merged.result != m.result || merged.artifacts != 2 {
		t.Fatal(merged)
	}
}
